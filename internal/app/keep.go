package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/link"
)

// A changed file is a file of a package here that a program replaced: andre left a link of the package
// at its place, and now a regular file is there. The activity log says what andre left. keep takes
// that file into the repo, as keep mine does, and links it again.

// filed is a file of a package: two packages can have a file for the same place in the home.
type filed struct{ pkg, target string }

// readChanged finds the changed files of the snapshot, by package and path. The log is read once, and only when a
// file is a candidate. Without a log that can be read, no file is changed.
func (s *Snapshot) readChanged() {
	s.changed = map[filed]bool{}
	var list []Activity
	read := false
	for _, f := range s.scan.Files {
		if !s.candidate(f) {
			continue
		}
		if !read {
			list, _, _ = s.app.Activities()
			read = true
		}
		if s.leftHere(list, f.Package, f.Target) {
			s.changed[filed{f.Package, f.Target}] = true
		}
	}
}

// leftHere says whether the log knows of a link at path that leads to the package pkg.
func (s *Snapshot) leftHere(list []Activity, pkg, path string) bool {
	left, ok := leftPackage(list, s.Repo.Root, s.app.Paths.Home, path, func(name string) bool { return s.pkg(name) != nil })
	return ok && left == pkg
}

// unknownLinks says whether the home has a link into the repo that the log does not know, such as one of
// stow, or of an init that was killed before its entry.
func (s *Snapshot) unknownLinks() bool {
	list, _, err := s.app.Activities()
	return err == nil && slices.ContainsFunc(s.linkedFiles(), func(f FoundLink) bool { return !s.leftHere(list, f.Package, f.Target) })
}

// candidate says whether f is a plain conflict of a package here, where both the home and the package
// have a regular file.
func (s *Snapshot) candidate(f link.File) bool {
	return s.wantedHere(f.Package) && f.State == link.Conflict && f.At == f.Target && regular(f.Target) && regular(f.Source)
}

// wantedHere says whether the package belongs on this machine.
func (s *Snapshot) wantedHere(name string) bool {
	p := s.pkg(name)
	return p != nil && p.Here != ""
}

// regular says whether path is a regular file: a link or a folder is not.
func regular(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// linkedFiles are the links of the home that lead to a file of a package.
func (s *Snapshot) linkedFiles() []FoundLink {
	var out []FoundLink
	for _, f := range s.scan.Files {
		if f.State == link.Linked && f.Via == "" {
			out = append(out, FoundLink{Package: f.Package, Target: f.Target})
		}
	}
	return out
}

// leftPackage is the package that the link which andre left, or init found, at path leads to. The
// newest entry of the log of the repo that says something of path counts; ok is false when it left no
// link into a package, or when there is none, or when another repo had the place since. A rename of the
// package, or a move of the file, after that entry is followed. An undo that left no link put back what
// was there before the entry that it undoes, so the two are passed over. list is the log, the newest
// first; has says whether the repo has a package now.
func leftPackage(list []Activity, repo, home, path string, has func(pkg string) bool) (pkg string, ok bool) {
	var moved []Activity // the renames, and the moves of this file, that came after that entry, newest first
	undone := map[string]bool{}
	for _, x := range list {
		if undone[x.ID] {
			continue
		}
		pkg, said := leftBy(x, path, list)
		switch {
		case x.Do == "undo" && pkg == "":
			old, known := entry(x.Undoes, list)
			st, _ := lastStep(old, path)
			switch {
			case said && known && st.Kind == link.KindLink.String():
				return "", false // nothing was there before that link
			case said, !x.Partial && (old.Do == "rename" || old.Do == "move"):
				undone[x.Undoes] = true
			}
		case x.Repo != repo && said:
			return "", false
		case x.Repo != repo:
		case pkg != "":
			for _, m := range slices.Backward(moved) {
				// One that was stopped may have been put back: then the package is there by its old name.
				if pkg == m.Package && !(m.Partial && has(pkg)) {
					pkg = m.To
				}
			}
			return pkg, true
		case said:
			return "", false
		case x.Do == "rename", x.Do == "move" && slices.ContainsFunc(x.Files, func(rel string) bool { return filepath.Join(home, rel) == path }):
			moved = append(moved, x)
		}
	}
	return "", false
}

// lastStep is the last step of x at path.
func lastStep(x Activity, path string) (st ActivityStep, ok bool) {
	for _, s := range x.Steps {
		if s.Target == path {
			st, ok = s, true
		}
	}
	return st, ok
}

// leftBy is the package that the link which x left at path leads to, "" when it left none there; said
// is whether x says anything of path. An undo that puts back a link leads where that one led.
func leftBy(x Activity, path string, list []Activity) (pkg string, said bool) {
	if i := slices.IndexFunc(x.Found, func(f FoundLink) bool { return f.Target == path }); i >= 0 {
		return x.Found[i].Package, true
	}
	st, ok := lastStep(x, path)
	if !ok {
		return leftInside(x, path)
	}
	switch k, known := kindOf(st.Kind); {
	case !known:
	case k == link.KindReplace && x.Do == "undo":
		if old, ok := entry(x.Undoes, list); ok {
			back, _ := lastStep(old, path)
			return back.WasPackage, true
		}
	case k == link.KindLink, k == link.KindReplace, k == link.KindBackUp, k == link.KindKeepMine:
		return st.Package, true
	}
	return "", true
}

// leftInside is leftBy for a file in a folder that x made: the step is of the folder, and has its files.
func leftInside(x Activity, path string) (pkg string, said bool) {
	for _, s := range x.Steps {
		inside, ok := strings.CutPrefix(path, s.Target+string(filepath.Separator))
		if !ok || !s.Folder || !slices.Contains(s.Inside, filepath.ToSlash(filepath.Join(filepath.FromSlash(s.Rel), inside))) {
			continue
		}
		pkg, said = "", true // a real copy, or an entry that does not say
		if i := slices.IndexFunc(s.Links, func(f FoundLink) bool { return f.Target == path }); i >= 0 {
			pkg = s.Links[i].Package
		}
	}
	return pkg, said
}

// Keep takes changed files into the repo, and links them again. The repo's version goes to the backup,
// as with keep mine. paths are absolute; none means every changed file. A path that is not a changed
// file is refused by name, and then nothing is planned.
func (a App) Keep(s *Snapshot, paths ...string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	files, err := s.keepFiles(a, paths)
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for _, f := range files {
		pkgs = append(pkgs, f.Package)
	}
	title := "Keep " + a.Paths.Short(files[0].Target)
	if len(files) > 1 {
		title = fmt.Sprintf("Keep %d changed files", len(files))
	}
	var notes []string
	for _, f := range files {
		if emptied(f) {
			notes = append(notes, fmt.Sprintf("%s: your file is empty, and the repo's is not: look at both first", a.Paths.Short(f.Target)))
		}
		if repoNewer(f) {
			notes = append(notes, fmt.Sprintf(
				"%s: the repo's version is newer than yours, and keep replaces it: look at both first", a.Paths.Short(f.Target)))
		}
	}
	c, err := a.changeOf(s, link.Result{Files: files}, title, link.Wish{Want: unique(pkgs)}, s.Config, notes...)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		c.Repo = append(c.Repo, fmt.Sprintf("with keep mine, %s becomes your file, for every machine with %s; the version of the repo goes to the backup", a.Paths.Short(f.Source), f.Package))
	}
	for i := range c.Plan.Conflicts {
		if c.SecretFor(i) == "" { // a file that may be a secret stays for the user to answer
			if err := c.Plan.Answer(i, link.KeepMine); err != nil {
				return nil, err
			}
		}
	}
	return c, nil
}

// keepFiles is the files that Keep takes: every changed file when paths is empty. Otherwise each path
// must be a changed file; the ones that are not are all named in the error, and nothing is taken.
func (s *Snapshot) keepFiles(a App, paths []string) ([]link.File, error) {
	var out []link.File
	if len(paths) == 0 {
		for _, f := range s.scan.Files {
			if s.changed[filed{f.Package, f.Target}] {
				out = append(out, f)
			}
		}
		if len(out) == 0 {
			return nil, errors.New("no file of this machine was replaced by a program: nothing to keep")
		}
		return out, nil
	}
	var refused []string
	for _, path := range unique(paths) {
		if i := slices.IndexFunc(s.scan.Files, func(f link.File) bool { return s.changed[filed{f.Package, path}] && f.Target == path }); i >= 0 {
			out = append(out, s.scan.Files[i])
			continue
		}
		i := slices.IndexFunc(s.scan.Files, func(f link.File) bool { return f.Target == path && s.wantedHere(f.Package) })
		switch {
		case i < 0:
			refused = append(refused, a.Paths.Short(path)+": not a file of a package here")
		default:
			refused = append(refused, a.notKeepable(s.scan.Files[i]))
		}
	}
	if len(refused) > 0 {
		return nil, errors.New(strings.Join(refused, "\n"))
	}
	return out, nil
}

// notKeepable says why the file f is not a changed one.
func (a App) notKeepable(f link.File) string {
	at := a.Paths.Short(f.Target)
	switch f.State {
	case link.Linked:
		return at + ": linked already"
	case link.Folded:
		return at + ": in a linked folder"
	case link.Conflict:
		return fmt.Sprintf("%s: a plain conflict: andre stow %s asks which one to keep", at, f.Package)
	case link.Same:
		return fmt.Sprintf("%s: the same content as the repo: andre stow %s", at, f.Package)
	}
	return fmt.Sprintf("%s: nothing is there to keep: andre stow %s", at, f.Package)
}

// emptied says whether the live file of f is empty and the repo's is not: a program that was stopped
// while it saved, or a full disk, leaves that.
func emptied(f link.File) bool {
	src, errSrc := os.Stat(f.Source)
	live, errLive := os.Stat(f.Target)
	return errSrc == nil && errLive == nil && live.Size() == 0 && src.Size() > 0
}

// repoNewer says whether the repo's file of f is newer than the live one: someone may have pulled a
// change since, and keep would take that back.
func repoNewer(f link.File) bool {
	src, errSrc := os.Stat(f.Source)
	live, errLive := os.Stat(f.Target)
	return errSrc == nil && errLive == nil && src.ModTime().After(live.ModTime())
}
