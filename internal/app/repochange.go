package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// part is one step of a change to the repo. undo also runs when do failed halfway, and puts back
// whatever was done. It forgets what it put back: it can run twice, and the same Change can be
// applied again. The parts run in an order in which every file stays reachable at each point, also
// when andre is killed there; each action says why its order does that.
type part struct {
	name string // "the links": for errors and tests
	do   func(j *job) error
	undo func(j *job) error
}

// job is one run of the parts.
type job struct {
	a      App
	c      *Change
	onStep func(done, total int, s link.Step)
	rep    link.Report
	keep   map[string]string // copies that an undo must leave, by the part whose undo failed and needs them
	last   []func()          // tidying up once all is done; a failure there harms nothing
}

// needs says whether the undo of a part failed, so that the copy at path must stay.
func (j *job) needs(part, path string, failed bool) {
	if failed {
		j.keep[path] = part
	} else if j.keep[path] == part {
		delete(j.keep, path)
	}
}

func (j *job) hook(step string) error {
	if j.a.hook == nil {
		return nil
	}
	return j.a.hook(step)
}

// stopped is the error of a run that has to end, nil when it goes on.
func (j *job) stopped() error {
	if j.a.Stop == nil {
		return nil
	}
	return j.a.Stop.Err()
}

// undo puts parts back, last one first, and says what is left. What failed gets a second try after
// the others: when the disk was full, there is space again once the copies are gone.
func (j *job) undo(parts []part) (left []string) {
	for range 2 {
		var failed []part
		left = nil
		for _, p := range slices.Backward(parts) {
			err := j.hook("undo " + p.name)
			if err == nil {
				err = p.undo(j)
			}
			if err != nil {
				failed, left = append(failed, p), append(left, p.name+": "+err.Error())
			}
		}
		slices.Reverse(failed)
		parts = failed
	}
	return left
}

// applyParts runs the parts. When one fails, they are undone. The change is noted first, as unfinished,
// so that a kill leaves its entry. The caller holds the lock.
func (a App) applyParts(c *Change, onStep func(done, total int, s link.Step)) (link.Report, error) {
	defer dropOldNotes(a.Paths.State)
	for _, dir := range c.tidy {
		if err := removeTemps(a.Paths.State, dir); err != nil {
			return link.Report{}, fmt.Errorf("remove what an interrupted run left behind: %w (nothing was changed)", err)
		}
	}
	c.Trash, c.partial = "", false
	if err := a.noteUnfinished(c); err != nil {
		return link.Report{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	j := &job{a: a, c: c, onStep: onStep, keep: map[string]string{}}
	for i, p := range c.parts {
		begun := i
		err := j.hook(p.name)
		if err == nil {
			err = j.stopped()
		}
		if err == nil {
			begun = i + 1
			err = p.do(j)
		}
		var done finished
		if errors.As(err, &done) {
			return j.rep, err
		}
		if err == nil {
			continue
		}
		if errors.Is(err, repo.ErrChanged) {
			err = outOfDate{err}
		}
		if errors.Is(err, context.Canceled) {
			err = shortErr{err, "stopped"} // what is left, if anything, is said below
		} else {
			err = fmt.Errorf("%s: %w", p.name, err)
		}
		if left := j.undo(c.parts[:begun]); len(left) > 0 {
			c.partial = true
			return j.rep, fmt.Errorf("%w\nnot everything was put back; look at these:\n  %s", err, strings.Join(left, "\n  "))
		}
		c.Trash = ""
		if !strings.Contains(err.Error(), "put back") {
			err = fmt.Errorf("%w (everything was put back)", err)
		}
		return j.rep, err
	}
	for _, do := range j.last {
		do()
	}
	return j.rep, nil
}

// finished is the error of a last part that did its work, but left something to tidy by hand.
type finished struct{ error }

func (f finished) Unwrap() error { return f.error }

// outOfDate makes a changed andre.yml count as a plan that is out of date.
type outOfDate struct{ error }

func (o outOfDate) Unwrap() []error { return []error{o.error, link.ErrChanged} }

func (s *Snapshot) repoFile() string { return filepath.Join(s.Repo.Root, repo.File) }

// listsPart changes andre.yml. Its undo writes the old bytes back.
func listsPart(s *Snapshot, edit func(*repo.Edit) error) part {
	return filePart(repo.File, s.repoFile(), func(*job) error {
		e := s.Repo.Edit()
		if err := edit(e); err != nil {
			return err
		}
		return e.Save()
	})
}

// configPart saves the profile and the extras of the change in config.yml.
func (a App) configPart() part {
	return filePart("config.yml", a.Paths.File(), func(j *job) error {
		return a.saveChoice(j.c)
	})
}

// saveChoice saves the profile and the extras of a change on top of what config.yml has now, so
// that a theme set in the meantime stays.
func (a App) saveChoice(c *Change) error {
	cfg, err := machine.Load(a.Paths)
	if err != nil {
		return err
	}
	if !sameChoice(cfg, c.was) {
		return fmt.Errorf("%s: %w", a.Paths.File(), link.ErrChanged)
	}
	cfg.Profile, cfg.Extras = c.now.Profile, c.now.Extras
	return machine.Save(a.Paths, cfg)
}

// filePart is a part that rewrites one file in one step.
func filePart(name, path string, save func(*job) error) part {
	var undo func() error
	return part{name: name,
		do: func(j *job) (err error) {
			undo = nil
			undo, err = rewrite(path, func() error { return save(j) })
			return err
		},
		undo: func(*job) error {
			if undo == nil {
				return nil
			}
			err := undo()
			if err == nil {
				undo = nil
			}
			return err
		},
	}
}

// rewrite runs save, which writes the file at path, and returns how to put the old bytes back. The
// undo leaves a file alone that somebody edited after save.
func rewrite(path string, save func() error) (undo func() error, err error) {
	before, err := os.ReadFile(path)
	was := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := save(); err != nil {
		return nil, err
	}
	after, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return func() error {
		now, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(now) != string(after) {
			return fmt.Errorf("%s was edited in the meantime, so it is left as it is: check it", path)
		}
		if !was {
			return os.Remove(path)
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		fi, err := os.Stat(real)
		if err != nil {
			return err
		}
		tmp := tempName(real)
		if err := writeFresh(tmp, strings.NewReader(string(before)), fi.Mode().Perm()); err != nil {
			return err
		}
		if err := os.Rename(tmp, real); err != nil {
			return errors.Join(err, os.Remove(tmp))
		}
		return nil
	}, nil
}

// linksPart applies the plan that makePlan gives when it is the turn of the links.
func (a App) linksPart(makePlan func() (*link.Plan, error)) part {
	var before map[string]place
	var after map[string]os.FileInfo // what the undo steps left at their paths
	return part{name: "the links",
		do: func(j *job) error {
			before = map[string]place{}
			after = map[string]os.FileInfo{}
			plan, err := makePlan()
			if err != nil {
				return err
			}
			for _, s := range plan.Steps {
				if before[s.Target], err = lookAt(s.Target); err != nil {
					return err
				}
			}
			for _, c := range plan.Conflicts {
				if before[c.File.Target], err = lookAt(c.File.Target); err != nil {
					return err
				}
			}
			j.rep, err = link.Apply(a.Paths.Home, plan, j.a.linkOptions(j.c.repo, j.onStep))
			for _, s := range j.rep.Done {
				if s.Kind == link.KindPutBack || s.Kind == link.KindGiveBack {
					after[s.Target] = stateOfPath(s.Target)
					if s.Kind == link.KindGiveBack {
						after[s.Source] = stateOfPath(s.Source)
					}
				}
			}
			return err
		},
		undo: func(j *job) error {
			// After an error of link.Apply, Done has only what it could not undo itself.
			var left []link.Step
			var errs []error
			for _, s := range slices.Backward(j.rep.Done) {
				var err error
				if s.Kind == link.KindPutBack || s.Kind == link.KindGiveBack {
					err = putBackCopy(s, before[s.Target], after, j.rep.Saved)
				} else {
					err = putBack(s, before[s.Target], j.rep.Backup)
				}
				j.needs("the links", s.Source, err != nil)
				if err != nil {
					left = append(left, s)
					errs = append(errs, fmt.Errorf("%s: %w", s.Target, err))
				}
			}
			slices.Reverse(left)
			j.rep.Done = left
			j.rep.Saved = link.KeepSaved(j.rep.Saved, left)
			return errors.Join(errs...)
		},
	}
}

// place is what was at a path of the home before the links changed.
type place struct {
	exists  bool
	dest    string   // a link's text; "" for a real file
	parents []string // folders that were not there, outermost first
}

func lookAt(path string) (place, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		var p place
		for dir := filepath.Dir(path); !exists(dir); dir = filepath.Dir(dir) {
			p.parents = append([]string{dir}, p.parents...)
		}
		return p, nil
	}
	if err != nil {
		return place{}, err
	}
	p := place{exists: true}
	if fi.Mode()&fs.ModeSymlink != 0 {
		p.dest, err = os.Readlink(path)
	}
	return p, err
}

// errTaken means that somebody put something else at a path that is to be put back.
var errTaken = errors.New("something else is there now, so it is left as it is")

// putBack undoes one finished step of link.Apply. It changes the path only when it is still as
// the step left it.
func putBack(s link.Step, was place, backup string) error {
	switch s.Kind {
	case link.KindRemove, link.KindRemoveStale:
		if exists(s.Target) {
			return errTaken
		}
		return os.Symlink(was.dest, s.Target)
	case link.KindCopyOut:
		if same, err := sameEntry(s.Target, s.Source); err != nil {
			return err
		} else if !same && !sameEnd(s.Target, s.Source) {
			return errTaken
		}
	default:
		if textOf(s.Target) != realPath(s.Source) {
			return errTaken
		}
	}
	if !was.exists {
		if err := os.Remove(s.Target); err != nil {
			return err
		}
		removeEmpty(was.parents)
		return nil
	}
	tmp := tempName(s.Target)
	var err error
	if was.dest != "" {
		err = os.Symlink(was.dest, tmp)
	} else {
		err = copyEntry(filepath.Join(backup, "home", filepath.FromSlash(s.Rel)), tmp)
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Target); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// putBackCopy undoes a finished step of an undo of links: KindPutBack put a copy of a backup in the
// home, and KindGiveBack put a real file there and the user's file in the package. The step changes
// nothing that is not as it left it, and the link that was there goes back. GiveBack puts the
// package's file back from the copy that this run kept of it.
func putBackCopy(s link.Step, was place, after map[string]os.FileInfo, saved []link.Saved) error {
	var kept string // GiveBack: the copy of the package's file that this run took before the step
	if s.Kind == link.KindGiveBack {
		i := slices.IndexFunc(saved, func(x link.Saved) bool { return x.Path == s.Source })
		if i < 0 {
			return fmt.Errorf("%s: the copy of the package's file is gone", s.Source)
		}
		kept = saved[i].Copy
	}
	// A real file that was in the home before stays: only the package's file goes back.
	homeToo := !(s.Kind == link.KindGiveBack && was.exists && was.dest == "")
	// The package's file goes back first, and the home after it: when that fails, the home is still as
	// the step left it, and the next try finds it so. A copy that is back already is not put back again.
	back := kept != ""
	if back {
		if err := leftAsStep(s.Source, after); err != nil {
			if same, serr := sameEntry(s.Source, kept); serr != nil || !same {
				return err
			}
			back = false
		}
	}
	if homeToo {
		if err := leftAsStep(s.Target, after); err != nil {
			return err
		}
	}
	if back {
		tmp := tempName(s.Source)
		if err := copyEntry(kept, tmp); err != nil {
			return err
		}
		if err := os.Rename(tmp, s.Source); err != nil {
			return errors.Join(err, os.Remove(tmp))
		}
	}
	if homeToo {
		switch {
		case !was.exists:
			if err := os.Remove(s.Target); err != nil {
				return err
			}
			removeEmpty(was.parents)
		case was.dest == "":
			return fmt.Errorf("%s: a real file was there before, so it is not put back", s.Target)
		default:
			tmp := tempName(s.Target)
			if err := os.Symlink(was.dest, tmp); err != nil {
				return err
			}
			if err := os.Rename(tmp, s.Target); err != nil {
				return errors.Join(err, os.Remove(tmp))
			}
		}
	}
	return nil
}

// leftAsStep is errTaken unless the path is as it was after the step: its file or link, and its mode,
// size and time.
func leftAsStep(path string, after map[string]os.FileInfo) error {
	was := after[path]
	if was == nil {
		return errTaken
	}
	now, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errTaken
	} else if err != nil {
		return err
	}
	if !os.SameFile(now, was) || now.Mode() != was.Mode() || now.Size() != was.Size() || !now.ModTime().Equal(was.ModTime()) {
		return errTaken
	}
	return nil
}

// stateOfPath is what is at path now, or nil when nothing is.
func stateOfPath(path string) os.FileInfo {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil
	}
	return fi
}

// scanAgain reads one package as it is on disk now.
func (a App) scanAgain(s *Snapshot, pkg string) (link.Result, error) {
	root := s.Repo.PackagesDir
	return link.Scan(a.Paths.Home, root, []link.Package{{Name: pkg, Dir: filepath.Join(root, pkg)}}, s.Repo.Ignore)
}

// linkTo plans the links of the files rels of a package as it is on disk now. The steps must be
// at exactly the paths that the review showed.
func (a App) linkTo(s *Snapshot, pkg string, rels, targets []string) (*link.Plan, error) {
	home, root := a.Paths.Home, s.Repo.PackagesDir
	if len(targets) == 0 {
		return link.NewPlan(home, root, link.Result{}, link.Wish{})
	}
	scan, err := a.scanAgain(s, pkg)
	if err != nil {
		return nil, err
	}
	files := slices.DeleteFunc(scan.Files, func(f link.File) bool { return !slices.Contains(rels, f.Rel) })
	if len(files) == 0 {
		return nil, link.ErrChanged
	}
	plan, err := link.NewPlan(home, root, link.Result{Files: files}, link.Wish{Want: []string{pkg}})
	if err != nil {
		return nil, err
	}
	for i, c := range plan.Conflicts {
		// Only a link is replaced without a question: the file behind it is in the package.
		if was, err := lookAt(c.File.Target); err != nil {
			return nil, err
		} else if was.dest == "" || c.File.At != c.File.Target {
			return nil, fmt.Errorf("%s: %w", c.File.Target, link.ErrChanged)
		}
		if err := plan.Answer(i, link.KeepRepo); err != nil {
			return nil, err
		}
	}
	got := planned(plan)
	slices.Sort(got)
	want := slices.Sorted(slices.Values(targets))
	if !slices.Equal(got, want) {
		return nil, fmt.Errorf("the links in your home: %w", link.ErrChanged)
	}
	return plan, nil
}

// planned lists the paths that a plan has a step or a question for.
func planned(p *link.Plan) []string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, s.Target)
	}
	for _, c := range p.Conflicts {
		out = append(out, c.File.Target)
	}
	return out
}

// treeOf is dir and every path under it, for the ID of a change.
func treeOf(dir string) []string { return append([]string{dir}, treePaths(dir)...) }

// linkPaths are the links in the home of files, for the ID of a change.
func linkPaths(files []link.File) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Target)
	}
	return out
}

// repoFiles are andre.yml and config.yml, for the ID of a change of the repo: it reads the profiles
// of andre.yml, and it writes one or both of the files when it has parts that do.
func (a App) repoFiles(s *Snapshot) []string { return []string{s.repoFile(), a.Paths.File()} }

// trash makes a new folder State/trash/<time>, which nothing else uses.
func (a App) trash() (string, error) {
	parent := filepath.Join(a.Paths.State, "trash")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("make the trash folder: %w", err)
	}
	base := filepath.Join(parent, a.now().Format("2006-01-02T15-04-05"))
	dir := base
	for n := 2; ; n++ {
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("make the trash folder: %w", err)
		}
		dir = fmt.Sprintf("%s-%d", base, n)
	}
}

// dropTrash removes a trash folder that nothing went into.
func dropTrash(dir string) { removeEmpty([]string{filepath.Dir(dir), dir}) }
