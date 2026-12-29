package link

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ErrLocked means that another andre is applying a plan.
var ErrLocked = errors.New("another andre is changing links: try again when it is done")

// Options says how to apply a plan.
type Options struct {
	State string    // andre's state folder: the lock, the journal and the backups go there
	Repo  string    // the repo's root, which State must not be in; empty is the packages folder
	Now   time.Time // names the backup folder; zero is the current time

	// Context stops the run before its next step, and what was done is undone. Wait for Apply to
	// return before the program ends. Nil: the run cannot be stopped.
	Context context.Context

	// OnStep and OnUndo run in Apply's goroutine: a slow one slows the run. OnUndo gets the
	// number of steps still to undo.
	OnStep func(done, total int, s Step)
	OnUndo func(left int)

	// hook runs before each change with what comes next and its path; tests fail there.
	hook func(what, path string) error
	// noSwap acts as if the filesystem cannot swap two names, for tests.
	noSwap bool
}

// Report is what Apply did. After an error, Done has only what could not be put back.
type Report struct {
	Done    []Step
	Skipped []File
	Backup  string // the folder used, "" when none

	// Moved are files that had no place to go back to, or that somebody changed at the last moment:
	// their paths in a backup folder. Most are from an earlier run that was interrupted.
	Moved []string
	// BadJournal is the copy kept of an interrupted run's journal that could not be read in full:
	// files at names like .andre-*.tmp may be left. "" when there is none.
	BadJournal string
	// Saved are the originals that this run copied to the backup folder, with their copies. After an
	// undo, only those of Done are left.
	Saved []Saved
}

// Saved is an original that was copied to the backup folder before a step changed it.
type Saved struct {
	Path, Copy string
}

// KeepSaved returns the saved originals whose step is still in done.
func KeepSaved(saved []Saved, done []Step) []Saved {
	var out []Saved
	for _, sv := range saved {
		if slices.ContainsFunc(done, func(s Step) bool { return sv.Path == s.Target || sv.Path == s.Source }) {
			out = append(out, sv)
		}
	}
	return out
}

// Apply carries out a plan. It first puts right what a killed run left behind. Then it checks
// every step before the first change and each one again before it runs. When a step fails, or the
// context is cancelled, the finished ones are undone; the error says whether everything was put back.
func Apply(home string, p *Plan, o Options) (Report, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return Report{}, err
	}
	if home != p.home {
		return Report{}, fmt.Errorf("the plan is for %s, not for %s: nothing was changed", p.home, home)
	}
	if !p.Ready() {
		return Report{}, errors.New("the plan has a conflict without an answer: nothing was changed")
	}
	if o.State == "" {
		return Report{}, errors.New("no state folder for the backups: nothing was changed")
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.Context == nil {
		o.Context = context.Background()
	}
	for _, root := range []string{p.root, o.Repo} {
		if err := checkState(o.State, root); err != nil {
			return Report{}, fmt.Errorf("%w (nothing was changed)", err)
		}
	}
	state, unlock, err := lock(o.State)
	if err != nil {
		return Report{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	defer unlock()

	nothing := "nothing was changed"
	rest, err := recoverRun(home, state, o)
	if rest.found {
		nothing = "only what an interrupted run left behind was put right"
	}
	before := Report{Moved: rest.moved, BadJournal: rest.badJournal}
	if err != nil {
		return before, fmt.Errorf("clean up after an interrupted run: %w", err)
	}
	r := &run{home: home, state: state, o: o}
	steps, skipped := p.steps()
	for _, s := range steps {
		if err := r.check(s); err != nil {
			return before, fmt.Errorf("%w (%s)", err, nothing)
		}
	}
	if len(steps) == 0 {
		before.Skipped = skipped
		return before, nil
	}
	if err := remember(state, steps); err != nil {
		return before, fmt.Errorf("%w (%s)", err, nothing)
	}
	if err := r.prepare(steps); err != nil {
		return before, fmt.Errorf("%w (%s)", err, nothing)
	}
	defer r.journal.close()
	rep, err := r.all(steps)
	rep.Skipped, rep.Moved, rep.BadJournal = skipped, append(before.Moved, rep.Moved...), before.BadJournal
	return rep, err
}

// all runs the steps, and undoes them when one fails.
func (r *run) all(steps []Step) (Report, error) {
	settled := false
	defer func() {
		if !settled { // OnStep panicked, and the panic goes on after this
			r.undo()
		}
	}()
	var rep Report
	var err error
	for i, s := range steps {
		if err = r.o.Context.Err(); err != nil {
			err = fmt.Errorf("stopped: %w", err)
			break
		}
		r.marks = append(r.marks, len(r.undos))
		if err = r.step(s, r.temps[i]); err != nil {
			err = fmt.Errorf("%s %s: %w", s.Kind, s.Rel, err)
			break
		}
		rep.Done = append(rep.Done, s)
		if r.o.OnStep != nil {
			r.o.OnStep(i+1, len(steps), s)
		}
	}
	if err == nil {
		err = r.checkKept()
	}
	if err == nil {
		err = r.writeDone()
	}
	settled = true
	if err == nil {
		rep.Moved, err = r.dropKept()
		rep.Backup, rep.Saved = r.backup, r.saved
		return rep, err
	}
	rep.Backup = r.backup
	rep.Done, rep.Saved = nil, nil
	failed := r.undo()
	if len(failed) == 0 {
		return rep, fmt.Errorf("%w (everything was put back)", err)
	}
	for i, s := range steps {
		if slices.ContainsFunc(failed, func(f failedUndo) bool { return f.step == i }) {
			rep.Done = append(rep.Done, s)
		}
	}
	rep.Saved = KeepSaved(r.saved, rep.Done)
	return rep, notPutBack(err, failed)
}

// checkState refuses a state folder inside root, the repo or its packages folder: the backups,
// which may hold secrets, would go into the repo, and the lock would become a package's file.
func checkState(state, root string) error {
	if root == "" {
		return nil
	}
	state, err := filepath.Abs(state)
	if err != nil {
		return err
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("repo: %w", err)
	}
	inRoot := func(path string) (bool, error) {
		real, ok, err := resolvePath(path)
		if err != nil || !ok {
			return false, err // a loop: making the folder gives the error
		}
		return within(real, rootInfo)
	}
	if in, err := inRoot(state); err != nil || !in {
		return err
	}
	at := string(filepath.Separator)
	for _, name := range strings.Split(state[1:], "/") {
		at = filepath.Join(at, name)
		if now, err := take(at); err != nil {
			return err
		} else if !now.isLink() {
			continue
		}
		if in, err := inRoot(at); err != nil {
			return err
		} else if in {
			return fmt.Errorf("the backups would go into the repo: %s is a linked folder that leads there, and %s is in it: make it a real folder, or set XDG_STATE_HOME to a folder outside the repo", at, state)
		}
	}
	return fmt.Errorf("the backups would go into the repo: %s is in it: set XDG_STATE_HOME to a folder outside the repo", state)
}

// lock takes <state>/lock for this process and returns the state folder's real path: the plan
// may replace a linked folder on the way to it.
func lock(state string) (string, func(), error) {
	state, err := filepath.Abs(state)
	if err != nil {
		return "", nil, err
	}
	if err := makeFolders(state); err != nil {
		return "", nil, fmt.Errorf("make the state folder: %w", err)
	}
	if state, err = filepath.EvalSymlinks(state); err != nil {
		return "", nil, fmt.Errorf("state folder: %w", err)
	}
	path := filepath.Join(state, "lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", nil, fmt.Errorf("open the lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return "", nil, fmt.Errorf("%w: %s", ErrLocked, path)
		}
		return "", nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return state, func() { f.Close() }, nil
}

// run is one Apply. Every change adds its undo right after it is made. An undo needs no space on
// the disk, since a full one may be why it runs.
type run struct {
	home, state string
	o           Options
	backup      string
	journal     *journal
	temps       []temps // by step
	kept        []kept
	undos       []undo
	marks       []int // where each step starts in undos
	saved       []Saved
}

// kept is an original that waits beside its target until the run ends.
type kept struct {
	t   *temp
	was snap
}

type undo struct {
	path   string // for people: the path that stays changed when do fails
	backup string // where the earlier file is, if there was one
	do     func() error
}

type failedUndo struct {
	undo
	step int
	err  error
}

func (r *run) hook(what, path string) error {
	if r.o.hook == nil {
		return nil
	}
	return r.o.hook(what, path)
}

func (r *run) onUndo(path, backup string, do func() error) {
	r.undos = append(r.undos, undo{path, backup, do})
}

// undo puts everything back, last change first, and goes on when one fails. When all is back
// the journal has no more use.
func (r *run) undo() []failedUndo {
	var failed []failedUndo
	for step, mark := range slices.Backward(r.marks) {
		for _, u := range slices.Backward(r.undos[mark:]) {
			err := r.hook("undo", u.path)
			if err == nil {
				err = u.do()
			}
			if err != nil {
				failed = append(failed, failedUndo{u, step, err})
			}
		}
		r.undos = r.undos[:mark]
		if r.o.OnUndo != nil {
			r.o.OnUndo(step)
		}
	}
	if len(failed) == 0 {
		// One that stays names only temp files that are gone: the next run removes it.
		r.journal.remove()
	}
	return failed
}

func notPutBack(err error, failed []failedUndo) error {
	var text strings.Builder
	seen := map[string]bool{}
	for _, f := range failed {
		if seen[f.path] {
			continue
		}
		seen[f.path] = true
		fmt.Fprintf(&text, "\n  %s: %v", f.path, f.err)
		if f.backup != "" {
			fmt.Fprintf(&text, " (the earlier file is in %s)", f.backup)
		}
	}
	return fmt.Errorf("%w\nnot everything was put back; these are left changed:%s", err, text.String())
}

// checkKept looks at the originals before they go: a program that still had one open may have
// written to it after the swap.
func (r *run) checkKept() error {
	for _, k := range r.kept {
		if err := r.beside(k.t, func(d *folderAt) error { return d.unchanged(k.t.name, k.was, k.t.path()) }); err != nil {
			return err
		}
	}
	return nil
}

// writeDone writes down that every step is done. From here on a clean-up removes the originals;
// before, it puts them back.
func (r *run) writeDone() error {
	if err := r.hook("done", r.journal.path); err != nil {
		return err
	}
	fi, err := r.journal.f.Stat()
	if err != nil {
		return err
	}
	if err = r.journal.done(r.kept); err == nil {
		err = r.hook("done written", r.journal.path)
	}
	if err != nil {
		// The undo comes now. If it fails too, the line must not say that the originals can go.
		return errors.Join(err, r.journal.f.Truncate(fi.Size()), syncFile(r.journal.f))
	}
	return nil
}

// dropKept removes the originals, and returns the ones that somebody changed and that it moved to
// the backup folder. The steps are done by then, so a failure undoes nothing.
func (r *run) dropKept() ([]string, error) {
	l := &leftovers{state: r.state, o: r.o, backup: r.backup}
	var errs []error
	for _, k := range r.kept {
		err := r.hook("clean", k.t.path())
		if err == nil {
			err = r.beside(k.t, func(d *folderAt) error { return l.drop(d, k.t, k.was) })
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.t.tempPath(), err))
		}
	}
	r.backup = l.backup
	if len(errs) > 0 {
		return l.moved, fmt.Errorf("every step is done, but these temporary files are left until the next clean-up: %w", errors.Join(errs...))
	}
	return l.moved, r.journal.remove()
}

// check says whether a step can still run: nothing changed at its target or on the way to it,
// and its sources exist.
func (r *run) check(s Step) error {
	if err := checkParents(r.home, s.Rel); err != nil {
		return err
	}
	if err := unchanged(s.Target, s.was); err != nil {
		return err
	}
	sources := []string{s.Source}
	for _, e := range s.inside {
		sources = append(sources, e.source)
	}
	for _, src := range sources {
		if src == "" {
			continue
		}
		if now, err := take(src); err != nil {
			return err
		} else if !now.exists {
			return fmt.Errorf("%s is gone: %w", src, ErrChanged)
		}
	}
	if s.rels != nil {
		// A file that appeared in the linked folder would lose its place in the home.
		now, err := notLinked(s.Source, s.Rel, s.rels)
		if err != nil {
			return err
		}
		if !slices.Equal(now, s.NotLinked) {
			return fmt.Errorf("the files in %s: %w", s.Source, ErrChanged)
		}
	}
	if s.Kind == KindRemoveStale {
		if _, err := os.Stat(s.Target); err == nil || !missing(err) {
			return fmt.Errorf("%s leads to a file again: %w", s.Target, ErrChanged)
		}
	}
	if s.Kind == KindKeepMine || s.Kind == KindGiveBack {
		if err := checkParents(packageDir(s), s.Rel); err != nil {
			return err
		}
		if err := unchanged(s.Source, s.src); err != nil {
			return err
		}
	}
	if s.back != "" {
		return unchanged(s.back, s.backWas)
	}
	return nil
}

// packageDir is the folder of the step's package.
func packageDir(s Step) string {
	return strings.TrimSuffix(s.Source, string(filepath.Separator)+filepath.FromSlash(s.Rel))
}

// checkParents refuses a path that goes through a link: a change there would land elsewhere.
func checkParents(base, rel string) error {
	names := strings.Split(rel, "/")
	at := base
	for _, name := range names[:len(names)-1] {
		at = filepath.Join(at, name)
		now, err := take(at)
		if err != nil {
			return err
		}
		if !now.exists {
			return nil
		}
		if !now.mode.IsDir() {
			return fmt.Errorf("%s: %w", at, ErrChanged)
		}
	}
	return nil
}

func unchanged(path string, was snap) error {
	now, err := take(path)
	if err != nil {
		return err
	}
	if now != was {
		return fmt.Errorf("%s: %w", path, ErrChanged)
	}
	return nil
}

func (r *run) step(s Step, t temps) error {
	if err := r.hook("step", s.Target); err != nil {
		return err
	}
	if err := r.check(s); err != nil {
		return err
	}
	if s.folder {
		saved := ""
		if s.Kind == KindBackUp {
			var err error
			if saved, err = r.save(s.Target, t.own.save, s.was); err != nil {
				return err
			}
		}
		if err := r.make(t.own, func(d *folderAt) error { return fill(d, t.own, s) }); err != nil {
			return err
		}
		return r.over(t.own, t.aside, saved, s.was)
	}
	switch s.Kind {
	case KindLink:
		return r.newLink(s, t.aside)
	case KindReplace:
		return r.linkOver(s, t.own, "")
	case KindBackUp, KindKeepMine:
		saved, err := r.save(s.Target, t.own.save, s.was)
		if err != nil {
			return err
		}
		if s.Kind == KindKeepMine {
			if err := r.intoPackage(s, t.repo); err != nil {
				return err
			}
		}
		return r.linkOver(s, t.own, saved)
	case KindRemove, KindRemoveStale:
		return r.removeLink(t.aside, s.was)
	case KindCopyOut:
		err := r.make(t.own, func(d *folderAt) error { return copyOut(s.Source, d.root, t.own.name) })
		if err != nil {
			return err
		}
		return r.over(t.own, nil, "", s.was)
	case KindPutBack:
		err := r.make(t.own, func(d *folderAt) error { return putCopy(s.back, s.backWas, d.root, t.own.name) })
		if err != nil {
			return err
		}
		return r.over(t.own, nil, "", s.was)
	case KindGiveBack:
		if !s.packageOnly {
			err := r.make(t.own, func(d *folderAt) error { return copyOut(s.Source, d.root, t.own.name) })
			if err != nil {
				return err
			}
			if err := r.over(t.own, nil, "", s.was); err != nil {
				return err
			}
		}
		return r.replacePackage(s, t.repo, func(d *folderAt) error {
			return putCopy(s.back, s.backWas, d.root, t.repo.name)
		})
	}
	return fmt.Errorf("unknown step %v", s.Kind)
}

// beside runs do in the folder that holds t and its target.
func (r *run) beside(t *temp, do func(d *folderAt) error) error {
	return inParent(t.base, t.rel, r.o.noSwap, do)
}

// newLink makes a link where nothing is. No swap here: Symlink refuses to replace a file that
// appeared in the meantime. The undo moves what is there to aside: that name is for an original, so
// a clean-up does not delete a file that somebody saved over the link.
func (r *run) newLink(s Step, aside *temp) error {
	if err := r.makeParents(s.Rel); err != nil {
		return err
	}
	if err := r.hook("link", s.Target); err != nil {
		return err
	}
	if err := r.beside(aside, func(d *folderAt) error { return d.root.Symlink(s.link, aside.target()) }); err != nil {
		return fmt.Errorf("%s: %w", s.Target, err)
	}
	r.onUndo(s.Target, "", func() error {
		return r.beside(aside, func(d *folderAt) error {
			ours := func(name string) error {
				now, err := d.take(name)
				if err == nil && (!now.isLink() || now.dest != s.link) {
					err = errElse
				}
				return err
			}
			if err := ours(aside.target()); err != nil {
				return err
			}
			// Moved first and looked at again: a file saved over the link just now is not removed.
			if err := r.hook("undo link", s.Target); err != nil {
				return err
			}
			if err := d.moveToFree(aside.target(), aside.name); err != nil {
				return err
			}
			if err := r.hook("undo look", s.Target); err != nil {
				return err
			}
			if err := ours(aside.name); err != nil {
				if back := d.moveToFree(aside.name, aside.target()); back != nil {
					return fmt.Errorf("%w; what was there before is in %s: %w", err, aside.tempPath(), back)
				}
				return err
			}
			return d.root.Remove(aside.name)
		})
	})
	return nil
}

// errElse is an undo that would touch what somebody else put there.
var errElse = errors.New("something else is there now")

func (r *run) makeParents(rel string) error {
	for i, c := range rel {
		if c != '/' {
			continue
		}
		dir := rel[:i]
		at, name := filepath.Join(r.home, filepath.FromSlash(dir)), path.Base(dir)
		now, err := take(at)
		if err != nil {
			return err
		}
		if now.exists {
			continue // opening the parents checks that it is a real folder
		}
		if err := r.hook("folder", at); err != nil {
			return err
		}
		var made snap
		err = inParent(r.home, dir, r.o.noSwap, func(d *folderAt) error {
			if err := d.root.Mkdir(name, folderMode(name)); err != nil {
				return err
			}
			made, err = d.take(name)
			return err
		})
		if err != nil {
			return fmt.Errorf("make %s: %w", at, err)
		}
		r.onUndo(at, "", func() error {
			err := inParent(r.home, dir, r.o.noSwap, func(d *folderAt) error {
				if now, err := d.take(name); err != nil || !now.same(made) {
					return err // no longer our folder
				}
				return d.removeFolder(name)
			})
			// Somebody put a file there, or a link in place of a parent: the folder is theirs now.
			if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, fs.ErrExist) || errors.Is(err, ErrChanged) {
				return nil
			}
			return err
		})
	}
	return nil
}

func folderMode(name string) fs.FileMode {
	if name == ".ssh" || name == ".gnupg" {
		return 0o700
	}
	return 0o755
}

// linkOver puts the step's link in the place of what is at its target.
func (r *run) linkOver(s Step, t *temp, saved string) error {
	if err := r.make(t, func(d *folderAt) error { return d.root.Symlink(s.link, t.name) }); err != nil {
		return err
	}
	return r.over(t, nil, saved, s.was)
}

// make puts something new at t beside its target, and writes down what it is. It is removed when
// the step fails.
func (r *run) make(t *temp, do func(d *folderAt) error) error {
	if err := r.hook("temp", t.path()); err != nil {
		return err
	}
	r.onUndo(t.tempPath(), "", func() error {
		return r.beside(t, func(d *folderAt) error {
			now, err := d.take(t.name)
			if err != nil || !now.exists {
				return err
			}
			if !t.isOurs(now) {
				return errors.New("this is what was there before the run")
			}
			return t.removeMade(d)
		})
	})
	err := r.beside(t, func(d *folderAt) error {
		if err := do(d); err != nil {
			return err
		}
		if t.made == nil {
			return t.note(d, "")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return r.journal.add(t)
}

// over swaps what was made at t with t's target, which still has to be as it was. The original
// stays at t.name until the run ends. saved is the backup of a real file. aside is for a folder
// where the filesystem cannot swap.
func (r *run) over(t, aside *temp, saved string, was snap) error {
	mine := t.made[0].What
	if err := r.hook("replace", t.path()); err != nil {
		return err
	}
	return r.beside(t, func(d *folderAt) error {
		if err := d.unchanged(t.target(), was, t.path()); err != nil {
			return err
		}
		if err := r.hook("swap", t.path()); err != nil {
			return err
		}
		err := d.swap(t.name, t.target())
		if errors.Is(err, errNoSwap) {
			if mine.mode.IsDir() {
				return r.moveIn(d, t, aside, was)
			}
			return r.renameOver(d, t, saved, was)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", t.path(), err)
		}
		r.onUndo(t.path(), saved, func() error { return r.swapBack(t) })
		// What came out decides: a file saved after the last look goes back with the undo.
		if err := d.unchanged(t.name, was, t.path()); err != nil {
			return err
		}
		r.kept = append(r.kept, kept{t, was})
		return nil
	})
}

// swapBack undoes a swap.
func (r *run) swapBack(t *temp) error {
	mine := t.made[0].What
	return r.beside(t, func(d *folderAt) error {
		if now, err := d.take(t.target()); err != nil {
			return err
		} else if !now.same(mine) {
			return errElse
		}
		if err := r.hook("swap back", t.path()); err != nil {
			return err
		}
		if err := d.swap(t.name, t.target()); err != nil {
			return err
		}
		out, err := d.take(t.name)
		if err == nil && !out.same(mine) {
			err = errElse
		}
		if err != nil {
			return errors.Join(err, d.swap(t.name, t.target()))
		}
		return nil
	})
}

// renameOver is over for a filesystem that cannot swap. A file saved between the last look and the
// rename is lost, and the undo copies the backup.
func (r *run) renameOver(d *folderAt, t *temp, saved string, was snap) error {
	mine := t.made[0].What
	if err := d.root.Rename(t.name, t.target()); err != nil {
		return err
	}
	r.onUndo(t.path(), saved, func() error {
		return r.beside(t, func(d *folderAt) error {
			if now, err := d.take(t.target()); err != nil {
				return err
			} else if now != mine {
				return errElse
			}
			// The name is used again, for something that is not finished. On a full disk the note
			// fails, and the undo of a link still works.
			t.made = nil
			r.journal.add(t)
			var err error
			if was.isLink() {
				err = d.root.Symlink(was.dest, t.name)
			} else {
				err = copyFile(saved, d.root, t.name, was.mode, time.Unix(0, was.mtime))
			}
			if err == nil {
				err = t.note(d, "")
			}
			if err != nil {
				return err
			}
			return d.root.Rename(t.name, t.target())
		})
	})
	return nil
}

// moveIn is over for a folder on a filesystem that cannot swap: no rename puts a folder over a
// link, so the link moves away first.
func (r *run) moveIn(d *folderAt, t, aside *temp, was snap) error {
	if err := r.moveAway(d, aside, was); err != nil {
		return err
	}
	if err := r.hook("move in", t.path()); err != nil {
		return err
	}
	if err := d.moveToFree(t.name, t.target()); err != nil {
		return err
	}
	r.onUndo(t.path(), "", func() error {
		return r.beside(t, func(d *folderAt) error {
			if now, err := d.take(t.target()); err != nil {
				return err
			} else if !now.same(t.made[0].What) {
				return errElse
			}
			return d.moveToFree(t.target(), t.name)
		})
	})
	return nil
}

// moveAway moves the target to aside, where it stays until the run ends.
func (r *run) moveAway(d *folderAt, aside *temp, was snap) error {
	if err := r.hook("move away", aside.path()); err != nil {
		return err
	}
	if err := d.moveToFree(aside.target(), aside.name); err != nil {
		return err
	}
	r.onUndo(aside.path(), "", func() error {
		return r.beside(aside, func(d *folderAt) error { return d.moveToFree(aside.name, aside.target()) })
	})
	if err := d.unchanged(aside.name, was, aside.path()); err != nil {
		return err
	}
	r.kept = append(r.kept, kept{aside, was})
	return nil
}

func (r *run) removeLink(aside *temp, was snap) error {
	if err := r.hook("remove", aside.path()); err != nil {
		return err
	}
	return r.beside(aside, func(d *folderAt) error {
		if err := d.unchanged(aside.target(), was, aside.path()); err != nil {
			return err
		}
		return r.moveAway(d, aside, was)
	})
}

// save copies what is at path to rel in the backup folder and returns the copy's path.
func (r *run) save(path, rel string, was snap) (string, error) {
	if err := r.hook("backup", path); err != nil {
		return "", err
	}
	if r.backup == "" {
		dir, err := newBackup(r.state, r.o.Now)
		if err != nil {
			return "", err
		}
		r.backup = dir
	}
	to := filepath.Join(r.backup, rel)
	if err := saveCopy(path, to, was); err != nil {
		return "", fmt.Errorf("back up %s: %w", path, err)
	}
	r.saved = append(r.saved, Saved{Path: path, Copy: to})
	return to, nil
}

// saveCopy copies a file or a link to a new path in a backup folder.
func saveCopy(from, to string, was snap) error {
	if err := makeFolders(filepath.Dir(to)); err != nil {
		return err
	}
	folder, err := os.OpenRoot(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer folder.Close()
	if was.isLink() {
		err = folder.Symlink(was.dest, filepath.Base(to))
	} else {
		err = copyFile(from, folder, filepath.Base(to), was.mode, time.Unix(0, was.mtime))
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(to))
}

// newBackup makes a backup folder that no earlier run used.
func newBackup(state string, now time.Time) (string, error) {
	parent := filepath.Join(state, "backup")
	if err := makeFolders(parent); err != nil {
		return "", fmt.Errorf("make the backup folder: %w", err)
	}
	base := filepath.Join(parent, now.Format("2006-01-02T15-04-05"))
	dir := base
	for n := 2; ; n++ {
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			err = syncDir(parent)
		}
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("make the backup folder: %w", err)
		}
		dir = fmt.Sprintf("%s-%d", base, n)
	}
}

// makeFolders makes a private folder and the ones above it, and flushes each to disk: a synced
// backup in a folder that a power loss takes away is no backup.
func makeFolders(dir string) error {
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		return nil
	}
	if up := filepath.Dir(dir); up != dir {
		if err := makeFolders(up); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if fi, statErr := os.Stat(dir); errors.Is(err, fs.ErrExist) && statErr == nil && fi.IsDir() {
			return nil // another andre was faster
		}
		return err
	}
	return syncDir(filepath.Dir(dir))
}

// intoPackage copies the live file over the package's file, which is backed up first.
func (r *run) intoPackage(s Step, t *temp) error {
	return r.replacePackage(s, t, func(d *folderAt) error {
		return copyFile(s.Target, d.root, t.name, s.was.mode, time.Unix(0, s.was.mtime))
	})
}

// replacePackage puts what do makes at t over the package's file, which is backed up first.
func (r *run) replacePackage(s Step, t *temp, do func(d *folderAt) error) error {
	saved, err := r.save(s.Source, t.save, s.src)
	if err != nil {
		return err
	}
	err = r.make(t, do)
	if err != nil {
		return err
	}
	if err := r.over(t, nil, saved, s.src); err != nil {
		return err
	}
	return syncDir(filepath.Dir(s.Source))
}

// fill makes the folder of a step at t, with everything in it.
func fill(d *folderAt, t *temp, s Step) error {
	made := map[string]bool{}
	folder := func(rel, name string) error {
		if made[rel] {
			return nil
		}
		made[rel] = true
		if err := d.root.Mkdir(path.Join(t.name, rel), folderMode(name)); err != nil {
			return err
		}
		return t.note(d, rel)
	}
	if err := folder("", path.Base(s.Rel)); err != nil {
		return err
	}
	for _, e := range s.inside {
		rel := strings.TrimPrefix(e.rel, s.Rel+"/")
		names := strings.Split(rel, "/")
		for i := 1; i < len(names); i++ {
			if err := folder(strings.Join(names[:i], "/"), names[i-1]); err != nil {
				return err
			}
		}
		var err error
		if at := path.Join(t.name, rel); e.link != "" {
			err = d.root.Symlink(e.link, at)
		} else {
			err = copyOut(e.source, d.root, at)
		}
		if err == nil {
			err = t.note(d, rel)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// copyOut makes a real copy of a package's file, through a link if it is one. A link to a
// folder or to nothing has no bytes to copy: it stays a link to the same place.
func copyOut(source string, to *os.Root, name string) error {
	real, err := filepath.EvalSymlinks(source)
	if err == nil {
		fi, err := os.Lstat(real)
		if err != nil {
			return err
		}
		if fi.Mode().IsRegular() {
			return copyFile(real, to, name, fi.Mode(), fi.ModTime())
		}
	}
	dest, err := os.Readlink(source)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(source), dest)
	}
	return to.Symlink(dest, name)
}

// copyFile copies a regular file to a new name in a folder, checks the bytes and flushes them to
// disk. After an error nothing is left at the name.
func copyFile(from string, to *os.Root, name string, mode fs.FileMode, mtime time.Time) (err error) {
	// NONBLOCK: opening a pipe that took the file's place would wait for ever.
	in, err := os.OpenFile(from, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if fi, err := in.Stat(); err != nil {
		return err
	} else if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", from)
	}
	out, err := to.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, to.Remove(name))
		}
	}()
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	for _, f := range []*os.File{in, out} {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	same, err := sameContent(in, out)
	if err != nil {
		return err
	}
	if !same {
		return fmt.Errorf("%s changed while it was copied", from)
	}
	if err := out.Chmod(mode & (fs.ModePerm | fs.ModeSetuid | fs.ModeSetgid | fs.ModeSticky)); err != nil {
		return err
	}
	if err := to.Chtimes(name, mtime, mtime); err != nil {
		return err
	}
	return syncFile(out)
}

// syncFile flushes a file to disk. Most tests turn both of these off: they flush thousands of
// times, which takes minutes on a real disk, and a killed process loses nothing it wrote.
var syncFile = (*os.File).Sync

// syncDir flushes a folder's names to disk; tests watch it.
var syncDir = func(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
