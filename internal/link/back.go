package link

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNotAsLeft means that a path is not as the earlier step left it, so putting it back would
// change what andre did not make.
var ErrNotAsLeft = errors.New("not as the earlier step left it")

// Back is one path of the home as an earlier step left it, and what was there before that step.
type Back struct {
	Kind           Kind   // the kind of the earlier step
	Package, Rel   string // Rel relative to the home, "/" as in Step
	Source, Target string // absolute, as in the step
	WasLink        string // the target of the link that was there before, "" when none
	Saved          string // the backup's copy of the home's original, "" when none
	SavedSource    string // keep mine: the backup's copy of the package's own file
}

// PlanBack plans to put each path back as it was. root is the packages folder.
// A path that is not as the earlier step left it is in the error (ErrNotAsLeft), all of them at once.
// One that is as it was before that step already needs nothing: so an undo that was stopped halfway
// can be made again. Folders that were made for a link stay, also when they are empty then.
func PlanBack(home, root string, all []Back) (*Plan, error) {
	b, err := backPlanner(home, root)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, k := range all {
		errs = append(errs, b.back(k))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	sortSteps(b.plan.Steps)
	return b.plan, nil
}

// backPlanner is a planner for undo: it knows the home and the repo, but scans no package.
func backPlanner(home, root string) (*planner, error) {
	b := &planner{}
	var err error
	if b.home, err = filepath.Abs(home); err != nil {
		return nil, err
	}
	if b.root, err = filepath.Abs(root); err != nil {
		return nil, err
	}
	if b.realHome, err = filepath.EvalSymlinks(b.home); err != nil {
		return nil, fmt.Errorf("home %s: %w", home, err)
	}
	if b.realRoot, err = filepath.EvalSymlinks(b.root); err != nil {
		return nil, fmt.Errorf("packages folder %s: %w", root, err)
	}
	b.plan = &Plan{home: b.home, root: b.realRoot}
	return b, nil
}

// back adds the step that puts k's path back, when it needs one.
func (b *planner) back(k Back) error {
	if k.Kind == KindUnfold || k.Kind == KindRemoveStale {
		return nil // what they left stays: a real folder with its links, or nothing
	}
	if filepath.Join(b.home, filepath.FromSlash(k.Rel)) != k.Target || k.Source != "" && !inside(b.root, k.Source) {
		return fmt.Errorf("%s of package %s was made in another home or repo", k.Rel, k.Package)
	}
	now, err := take(k.Target)
	if err != nil {
		return err
	}
	if k.Source == "" || now.mode.IsDir() { // no Source: the step made a folder
		return fmt.Errorf("%s: %w: a folder is there now", k.Target, ErrNotAsLeft)
	}
	if now.exists { // behind a folder that is a link now, it is not the path that the step changed
		if err := checkParents(b.home, k.Rel); errors.Is(err, ErrChanged) {
			return fmt.Errorf("%s: %w: now a folder above it changed", k.Target, ErrNotAsLeft)
		} else if err != nil {
			return err
		}
	}
	if done, err := isBack(k, now); err != nil || done {
		return err
	}
	f := File{Package: k.Package, Rel: k.Rel, Source: k.Source, Target: k.Target}
	src, err := take(k.Source)
	if err != nil {
		return err
	}
	if !src.exists {
		return fmt.Errorf("%s: %w: its package file %s is gone", k.Target, ErrNotAsLeft, k.Source)
	}
	if err := classify(&f, packageDir(Step{Source: k.Source, Rel: k.Rel}), b.home, b.realRoot); err != nil {
		return err
	}
	// A link of the user, or of another package, that leads to the same file is not the one we made.
	ours := f.State == Linked && !f.Foreign && f.Via == ""
	add := func(s Step) { b.plan.Steps = append(b.plan.Steps, s) }
	switch k.Kind {
	case KindLink, KindReplace, KindBackUp:
		if !ours {
			return b.notLeft(f, now)
		}
	}
	switch k.Kind {
	case KindLink:
		add(b.backStep(f, KindRemove, now, ""))
	case KindReplace:
		if k.WasLink == "" {
			return fmt.Errorf("%s: %w: the link it replaced is not known", k.Target, ErrNotAsLeft)
		}
		if leadsNowhere(k.Target, k.WasLink) {
			b.plan.Dead = append(b.plan.Dead, k.Rel)
			add(b.backStep(f, KindRemove, now, ""))
			return nil
		}
		s := b.backStep(f, KindReplace, now, k.WasLink)
		s.Back = strings.TrimPrefix(b.describe(k.Target, snap{exists: true, mode: fs.ModeSymlink, dest: k.WasLink}), "a link to ")
		add(s)
	case KindBackUp:
		return b.putBack(f, now, k.Saved)
	case KindKeepMine:
		theirs, err := hasBackupText(k.Source, src, k.SavedSource)
		if err != nil {
			return err
		}
		switch {
		case ours && theirs: // the package has its own file again, so the user's is only in the backup
			return b.putBack(f, now, k.Saved)
		case !ours && !(now.exists && now.mode.IsRegular()):
			return b.notLeft(f, now)
		}
		saved, err := backupOf(k.SavedSource, k.Target)
		if err != nil {
			return err
		}
		s := b.backStep(f, KindGiveBack, now, "")
		s.src, s.back, s.backWas = src, k.SavedSource, saved
		s.packageOnly = !ours // a stopped undo gave the home its file already
		add(s)
	case KindCopyOut:
		if f.State == Linked {
			return nil
		}
		same, err := sameAsCopyOut(k.Target, now, k.Source)
		if err != nil {
			return err
		}
		if !same && (!now.exists || !now.mode.IsRegular() || f.State != Conflict || f.At != f.Target) {
			return b.notLeft(f, now)
		}
		link, err := b.linkTo(f)
		if err != nil {
			return err
		}
		s := b.backStep(f, KindBackUp, now, link)
		s.src = src
		if same {
			add(s)
			return nil
		}
		// The copy was changed: its answers are the usual ones for a file in the way.
		c := &Choice{File: f, step: s, allowed: []Answer{KeepRepo, Skip}}
		if src.mode.IsRegular() {
			c.CanKeepMine = true
			c.allowed = []Answer{KeepRepo, KeepMine, Skip}
		}
		b.plan.Conflicts = append(b.plan.Conflicts, c)
	case KindRemove:
		if f.State == Linked {
			return nil
		}
		if f.State != Missing {
			return b.notLeft(f, now)
		}
		link, err := b.linkTo(f)
		if err != nil {
			return err
		}
		add(b.backStep(f, KindLink, now, link))
	default:
		return fmt.Errorf("%s: %w: a %s step is not undone", k.Target, ErrNotAsLeft, k.Kind)
	}
	return nil
}

// putBack adds the step that puts the backup at saved over our link at f.
func (b *planner) putBack(f File, now snap, saved string) error {
	was, err := backupOf(saved, f.Target)
	if err != nil {
		return err
	}
	s := b.backStep(f, KindPutBack, now, "")
	s.back, s.backWas = saved, was
	b.plan.Steps = append(b.plan.Steps, s)
	return nil
}

// isBack reports whether k's path, seen as now, is as it was before the earlier step, or as an undo
// leaves it.
func isBack(k Back, now snap) (bool, error) {
	switch k.Kind {
	case KindLink:
		return !now.exists, nil
	case KindReplace:
		if !now.exists { // the undo of a link that leads nowhere puts nothing back
			return k.WasLink != "" && leadsNowhere(k.Target, k.WasLink), nil
		}
		return k.WasLink != "" && now.isLink() && now.dest == k.WasLink, nil
	case KindBackUp:
		return sameAsBackup(k.Target, now, k.Saved)
	case KindKeepMine: // the home has a real file again, and the package its own
		if !now.exists || !now.mode.IsRegular() {
			return false, nil
		}
		src, err := take(k.Source)
		if err != nil {
			return false, err
		}
		return hasBackupText(k.Source, src, k.SavedSource)
	}
	return false, nil
}

// sameAsBackup reports whether what is at path, seen as now, is what its backup at saved has.
func sameAsBackup(path string, now snap, saved string) (bool, error) {
	if saved == "" || !now.exists {
		return false, nil
	}
	was, err := take(saved)
	switch {
	case err != nil:
		return false, err
	case !was.exists:
		return false, nil
	case was.isLink() || now.isLink():
		return was.isLink() && now.isLink() && was.dest == now.dest, nil
	case !was.mode.IsRegular() || !now.mode.IsRegular() || was.mode != now.mode:
		return false, nil
	}
	return sameBytes(path, saved)
}

// hasBackupText is sameAsBackup for a file of the package: only the text counts, as git does not keep
// every mode.
func hasBackupText(path string, now snap, saved string) (bool, error) {
	if was, err := take(saved); err == nil && was.mode.IsRegular() && now.mode.IsRegular() {
		now.mode = was.mode
	}
	return sameAsBackup(path, now, saved)
}

// sameAsCopyOut reports whether what is at target, seen as now, is what a copy out of source makes.
func sameAsCopyOut(target string, now snap, source string) (bool, error) {
	if !now.exists {
		return false, nil
	}
	if real, err := filepath.EvalSymlinks(source); err == nil {
		fi, err := os.Lstat(real)
		if err != nil {
			return false, err
		}
		if fi.Mode().IsRegular() {
			if !now.mode.IsRegular() {
				return false, nil
			}
			return sameBytes(target, real)
		}
	}
	dest, err := os.Readlink(source)
	if err != nil {
		return false, err
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(source), dest)
	}
	return now.isLink() && now.dest == dest, nil
}

// backStep is a step for f, with what is at its target now.
func (b *planner) backStep(f File, kind Kind, was snap, link string) Step {
	return Step{Kind: kind, Package: f.Package, Rel: f.Rel, Source: f.Source, Target: f.Target,
		Was: b.describe(f.Target, was), link: link, was: was}
}

// notLeft is the error for a path that is not as the earlier step left it.
func (b *planner) notLeft(f File, now snap) error {
	what := b.describe(f.Target, now)
	if f.At != "" && f.At != f.Target {
		what = "a folder above it changed"
	}
	return fmt.Errorf("%s: %w: now %s", f.Target, ErrNotAsLeft, what)
}

// backupOf reads the backup that a step puts back over target: a file or a link.
func backupOf(path, target string) (snap, error) {
	if path == "" {
		return snap{}, fmt.Errorf("%s: %w: its backup is gone", target, ErrNotAsLeft)
	}
	s, err := take(path)
	if err != nil {
		return snap{}, err
	}
	if !s.exists || !(s.isLink() || s.mode.IsRegular()) {
		return snap{}, fmt.Errorf("%s: %w: its backup is gone", target, ErrNotAsLeft)
	}
	return s, nil
}

// leadsNowhere reports whether the link at at, written as text, leads to nothing now.
func leadsNowhere(at, text string) bool {
	if !filepath.IsAbs(text) {
		text = filepath.Join(filepath.Dir(at), text)
	}
	_, err := os.Stat(text)
	return gone(err)
}

// putCopy makes name in to what the backup at from was: a link with the same text, or a file with
// the same bytes, mode and time.
func putCopy(from string, was snap, to *os.Root, name string) error {
	if was.isLink() {
		return to.Symlink(was.dest, name)
	}
	return copyFile(from, to, name, was.mode, time.Unix(0, was.mtime))
}
