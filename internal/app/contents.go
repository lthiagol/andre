package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/ignore"
	"andre/internal/link"
)

// twin is a file of a package and its second copy: in the trash, or in another package.
type twin struct {
	from, to string
	folder   bool // a folder: it is made, so that one without files is not lost
}

// madeCopy is a copy as andre made it.
type madeCopy struct {
	twin
	was fs.FileInfo
}

func (m madeCopy) untouched() (bool, error) {
	now, err := os.Lstat(m.to)
	if err != nil {
		return false, err
	}
	return os.SameFile(now, m.was) && now.Mode() == m.was.Mode() && now.Size() == m.was.Size() && now.ModTime().Equal(m.was.ModTime()), nil
}

// takeBack removes the copy. It stays when somebody edited it, or when it is the only one.
func (m madeCopy) takeBack(keep bool) error {
	if ours, err := m.untouched(); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !ours {
		return fmt.Errorf("%s was edited, so it is kept: compare it with %s", m.to, m.from)
	}
	if keep || !exists(m.from) {
		return fmt.Errorf("%s is kept, since not everything of %s is as it was", m.to, m.from)
	}
	return os.Remove(m.to)
}

// copiesPart makes the second copy of each file. The first one stays until the links have changed,
// so there is no moment at which a link leads to nothing.
func copiesPart(twins func(j *job) ([]twin, error), undone func(j *job)) part {
	var made []madeCopy
	var folders []string
	return part{name: "the copies",
		do: func(j *job) error {
			folders = nil
			all, err := twins(j)
			if err != nil {
				return err
			}
			for _, t := range all {
				if t.folder {
					dirs, err := makeFolders(t.to, t.from)
					folders = append(folders, dirs...)
					if err != nil {
						return err
					}
					continue
				}
				if err := j.hook("copy"); err != nil {
					return err
				}
				if err := j.stopped(); err != nil {
					return err
				}
				if exists(t.to) { // the other package has the same file; checked when it was planned
					if same, err := sameEntry(t.from, t.to); err != nil {
						return err
					} else if !same {
						return fmt.Errorf("%s: %w", t.to, link.ErrChanged)
					}
					continue
				}
				dirs, err := makeFolders(filepath.Dir(t.to), filepath.Dir(t.from))
				folders = append(folders, dirs...)
				if err != nil {
					return err
				}
				if err := copyEntry(t.from, t.to); err != nil {
					return err
				}
				was, err := os.Lstat(t.to)
				if err != nil {
					return err
				}
				made = append(made, madeCopy{t, was})
			}
			return nil
		},
		undo: func(j *job) error {
			var errs []error
			var left []madeCopy
			for _, m := range slices.Backward(made) {
				if err := m.takeBack(j.keep[m.to] != ""); err != nil {
					left = append(left, m)
					errs = append(errs, err)
				}
			}
			slices.Reverse(left)
			made = left
			removeEmpty(folders)
			if len(errs) == 0 && undone != nil {
				undone(j)
			}
			return errors.Join(errs...)
		},
	}
}

// originalsPart takes the files out of the package. Each one goes only while its copy is equal to
// it. With whole, the package folder goes too.
func originalsPart(dir string, whole bool, twins func(j *job) ([]twin, error)) part {
	var gone []twin
	return part{name: "the package",
		do: func(j *job) error {
			all, err := twins(j)
			if err != nil {
				return err
			}
			for _, t := range all {
				if t.folder {
					continue
				}
				if err := j.hook("remove"); err != nil {
					return err
				}
				if same, err := sameEntry(t.from, t.to); err != nil {
					return err
				} else if !same {
					return fmt.Errorf("%s: %w", t.from, link.ErrChanged)
				}
				if err := os.Remove(t.from); err != nil {
					return err
				}
				gone = append(gone, t)
			}
			// git keeps no empty folders, so neither does the package.
			j.last = append(j.last, func() {
				if whole {
					removeEmptyTree(dir)
					return
				}
				for _, t := range all {
					for at := filepath.Dir(t.from); within(dir, at) && os.Remove(at) == nil; at = filepath.Dir(at) {
					}
				}
			})
			return nil
		},
		undo: func(j *job) error {
			var errs []error
			var left []twin
			for _, t := range gone {
				err := copyEntry(t.to, t.from)
				j.needs("the package", t.to, err != nil)
				if err != nil {
					left = append(left, t)
					errs = append(errs, fmt.Errorf("%s (a copy is in %s): %w", t.from, t.to, err))
				}
			}
			gone = left
			return errors.Join(errs...)
		},
	}
}

// chosen finds the files rels of a package.
func (a App) chosen(s *Snapshot, name string, rels []string) (*Package, []link.File, error) {
	p := s.pkg(name)
	if p == nil {
		return nil, nil, s.noPackage(name)
	}
	if len(rels) == 0 {
		return nil, nil, errors.New("no file is chosen: mark one first")
	}
	var out []link.File
	for _, rel := range unique(rels) {
		i := slices.IndexFunc(p.Files, func(f link.File) bool { return f.Rel == rel })
		if i < 0 {
			return nil, nil, fmt.Errorf("%s has no file %s: look at the package again", name, rel)
		}
		if err := a.checkOwnLinks(s, p.Files[i:i+1]); err != nil {
			return nil, nil, err
		}
		if err := a.notFolded(p.Files[i : i+1]); err != nil {
			return nil, nil, err
		}
		out = append(out, p.Files[i])
	}
	return p, out, nil
}

// notFolded refuses files behind a linked folder: what happens to one of them happens to all.
func (a App) notFolded(files []link.File) error {
	for _, f := range files {
		if f.State == link.Folded {
			return fmt.Errorf("%s is one link to a folder of %s: stow %s first, which makes it a real folder with a link per file",
				a.Paths.Short(f.At), f.Package, f.Package)
		}
	}
	return nil
}

// TakeOut takes files out of a package. The home gets a real file in the place of each link, and
// the package's file goes to the trash.
//
// The order, and how each step is undone:
//  1. Each file is copied to the trash. Undo: the copies go.
//  2. Each link becomes a real copy. Undo: the same links again.
//  3. Each file leaves the package, while the trash has an equal one. Undo: it comes back from there.
//
// Stopped at any point, the home has its file, as a link or a real one, and the rest can be taken
// out again.
func (a App) TakeOut(s *Snapshot, pkg string, rels []string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	p, files, err := a.chosen(s, pkg, rels)
	if err != nil {
		return nil, err
	}
	if err := s.checkLinksTo(pkg, unique(rels), false); err != nil {
		return nil, err
	}
	c, err := a.changeOf(s, link.Result{Files: files}, "Take out of "+pkg, link.Wish{Drop: []string{pkg}, CopyOut: true}, s.Config)
	if err != nil {
		return nil, err
	}
	c.logged = Activity{Do: "take-out", Package: pkg, Files: rels}
	for _, f := range files {
		c.Repo = append(c.Repo, fmt.Sprintf("%s leaves %s and goes to the trash, in %s", f.Rel, pkg, a.Paths.Short(filepath.Join(a.Paths.State, "trash"))))
		if f.State == link.Missing {
			c.Notes = append(c.Notes, fmt.Sprintf("%s is not linked here, so your home does not get it: it is only in the trash", f.Rel))
		}
	}
	if len(p.In) > 0 {
		c.Notes = append(c.Notes, fmt.Sprintf("other machines with %s lose the link to it when they stow", pkg))
	}
	dir := filepath.Join(s.Repo.PackagesDir, pkg)
	twins := func(j *job) ([]twin, error) {
		if j.c.Trash == "" {
			made, err := a.trash()
			if err != nil {
				return nil, err
			}
			j.c.Trash = filepath.Join(made, pkg)
		}
		var out []twin
		for _, f := range files {
			out = append(out, twin{from: f.Source, to: filepath.Join(j.c.Trash, filepath.FromSlash(f.Rel))})
		}
		return out, nil
	}
	plan := c.Plan
	c.tidy = []string{dir}
	c.parts = []part{
		copiesPart(twins, func(j *job) {
			if j.c.Trash != "" {
				dropTrash(filepath.Dir(j.c.Trash))
			}
		}),
		a.linksPart(func() (*link.Plan, error) { return plan, nil }),
		originalsPart(dir, false, twins),
	}
	c.looks = append([]string{dir}, linkPaths(files)...)
	for _, f := range files {
		c.looks = append(c.looks, f.Source)
	}
	c.looks, c.yml = append(c.looks, a.repoFiles(s)...), s.Repo.Raw()
	return c, nil
}

// MoveFiles moves files from one package to another, and their links with them. When the other
// package is not wanted here, it becomes an extra and is linked: a home never loses a file it uses.
//
// The order, and how each step is undone:
//  1. Each file is copied into the other package. Undo: the copies go.
//  2. config.yml gets the extra. Undo: the old bytes.
//  3. The links change to the copies. Undo: the same links again.
//  4. Each file leaves its package, while the copy is equal. Undo: it comes back from there.
//
// Stopped at any point, each link leads to one of the two copies. Moving the files again goes on
// from there: an equal file in the other package is not in the way. A note in the state folder says
// which files those are, so that they do not look like a clash.
func (a App) MoveFiles(s *Snapshot, from, to string, rels []string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	if from == to {
		return nil, fmt.Errorf("the files are in %s already: choose another package", to)
	}
	dest := s.pkg(to)
	if dest == nil {
		return nil, s.noPackage(to)
	}
	note := moving{Repo: realFolder(s.Repo.PackagesDir), From: from, To: to}
	before := note.saved(a.Paths.State)
	rels = slices.DeleteFunc(unique(rels), func(rel string) bool {
		has := func(p *Package) bool {
			return p != nil && slices.ContainsFunc(p.Files, func(f link.File) bool { return f.Rel == rel })
		}
		return slices.Contains(before.Files, rel) && !has(s.pkg(from)) && has(dest)
	})
	p, files, err := a.chosen(s, from, rels)
	if err != nil {
		return nil, err
	}
	// What left before the stop is there for a link that comes now. What is still here must come along.
	along := slices.Clone(rels)
	for _, f := range dest.Files {
		if slices.Contains(before.Files, f.Rel) && !exists(filepath.Join(s.Repo.PackagesDir, from, filepath.FromSlash(f.Rel))) {
			along = append(along, f.Rel)
		}
	}
	toDir := filepath.Join(s.Repo.PackagesDir, to)
	rules, err := ignore.Load(toDir, a.Paths.Home, s.Repo.Ignore)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", to, err)
	}
	linked := false
	var twins []twin
	var had []string // the files that the other package has already, equal
	for _, f := range files {
		t := twin{from: f.Source, to: filepath.Join(toDir, filepath.FromSlash(f.Rel))}
		if err := placeFor(t, to, f.Rel); err != nil {
			return nil, err
		}
		if exists(t.to) && !slices.Contains(before.Files, f.Rel) { // a copy that a stopped move left is its own
			had = append(had, f.Rel)
		}
		if err := staysWhole(f, along); err != nil {
			return nil, err
		}
		if rules.Excluded(f.Rel) {
			return nil, fmt.Errorf("%s ignores %s, so it would lose its link: change the ignore rules first", to, f.Rel)
		}
		linked = linked || f.State == link.Linked
		twins = append(twins, t)
	}
	if err := s.checkLinksTo(from, rels, true); err != nil {
		return nil, err
	}

	wanted := names(s.wanted)
	here := slices.Contains(wanted, to)
	now := s.Config
	fromDir := filepath.Join(s.Repo.PackagesDir, from)
	c := &Change{Title: "Move from " + from + " to " + to, was: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root, tidy: []string{fromDir, toDir},
		logged: Activity{Do: "move", Package: from, To: to, Files: sorted(without(rels, had)), Had: sorted(had)}, resumes: len(before.Files) > 0}
	incoming := make([]link.File, len(files)) // the files as they will be in the other package
	for i, f := range files {
		incoming[i] = f
		incoming[i].Package, incoming[i].Source = to, twins[i].to
	}
	stays := slices.DeleteFunc(slices.Clone(dest.Files), func(f link.File) bool { return slices.Contains(rels, f.Rel) })
	todo := incoming
	note.Extra = !here && linked || before.Extra && slices.Contains(s.Config.Extras, to)
	if note.Extra {
		if s.profileErr != nil {
			return nil, fmt.Errorf("the active profile is broken, fix that first: %w", s.brokenProfile(s.profileErr))
		}
		if err := a.notFolded(dest.Files); err != nil {
			return nil, err
		}
		if !here {
			now.Extras = append(slices.Clone(now.Extras), to)
			wanted, here = append(wanted, to), true
		}
		todo = append(slices.Clone(incoming), stays...)
	}
	left := slices.DeleteFunc(slices.Clone(p.Files), func(f link.File) bool { return slices.Contains(rels, f.Rel) })
	after := s.withFiles(from, left).withFiles(to, append(slices.Clone(stays), incoming...))
	if here {
		if err := s.newClash(after, wanted, to); err != nil {
			return nil, err
		}
	}
	c.now = now
	c.Notes = c.Saves()

	// The steps are for the review only: link plans the real ones when the copies are there.
	steps, links := []link.Step{}, []string{}
	for _, f := range todo {
		st := link.Step{Package: to, Rel: f.Rel, Source: f.Source, Target: f.Target}
		switch {
		case !here:
			continue
		case f.State == link.Missing:
			st.Kind, st.Was = link.KindLink, "missing"
		case f.State == link.Same:
			st.Kind, st.Was = link.KindBackUp, "a real file"
		case f.State == link.Conflict && textOf(f.Target) == realPath(f.Source):
			continue // the move that was stopped came this far
		case f.State == link.Conflict:
			c.Notes = append(c.Notes, fmt.Sprintf("%s is %s, so it stays as it is: stow %s afterwards to decide", a.Paths.Short(f.At), f.Why, to))
			continue
		case slices.Contains(rels, f.Rel):
			st.Kind, st.Was = link.KindReplace, "a link to "+from+"/"+f.Rel
		default:
			continue // linked already
		}
		steps, links = append(steps, st), append(links, f.Rel)
	}
	slices.SortFunc(steps, func(x, y link.Step) int { return strings.Compare(x.Target, y.Target) })
	c.Plan = &link.Plan{Steps: steps}
	for _, f := range files {
		c.Repo = append(c.Repo, fmt.Sprintf("%s moves from %s to %s", f.Rel, from, to))
	}
	if len(files) == len(p.Files) {
		c.Notes = append(c.Notes, from+" has no files left: delete it when you do not need it")
	}
	c.Notes = append(c.Notes, s.lostBy(from, to)...)
	for _, prof := range s.Profiles {
		all := names(prof.Entries)
		for _, x := range newClashes(s.clashes(all), after.clashes(all)) {
			c.Notes = append(c.Notes, clashNote(prof.Name, x))
		}
	}

	targets := planned(c.Plan)
	list := func(*job) ([]twin, error) { return twins, nil }
	note.Files = rels
	c.parts = append(c.parts, a.movingPart(note), copiesPart(list, nil))
	if c.saves() {
		c.parts = append(c.parts, a.configPart())
	}
	c.parts = append(c.parts,
		a.linksPart(func() (*link.Plan, error) { return a.linkTo(s, to, links, targets) }),
		originalsPart(fromDir, false, list))
	c.looks = append([]string{fromDir, toDir}, linkPaths(files)...)
	for i, f := range files {
		c.looks = append(c.looks, f.Source, twins[i].to)
	}
	c.looks, c.yml = append(c.looks, a.repoFiles(s)...), s.Repo.Raw()
	return c, nil
}

// sorted is a copy of all in order, so that a log reads the same each time.
func sorted(all []string) []string { return slices.Sorted(slices.Values(all)) }

// placeFor checks that a package can take a file. An equal one that is there already is fine.
func placeFor(t twin, pkg, rel string) error {
	base := strings.TrimSuffix(t.to, string(filepath.Separator)+filepath.FromSlash(rel))
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		if fi, err := os.Lstat(filepath.Join(base, filepath.FromSlash(dir))); err == nil && !fi.IsDir() {
			return fmt.Errorf("%s has a file %s, where %s needs a folder: choose another package", pkg, dir, rel)
		}
	}
	fi, err := os.Lstat(t.to)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		if same, err := sameEntry(t.from, t.to); err != nil {
			return err
		} else if same {
			return nil
		}
	}
	return fmt.Errorf("%s has another %s already: take one of them out first", pkg, rel)
}

// staysWhole refuses a file that is itself a link to a file that does not move along.
func staysWhole(f link.File, rels []string) error {
	dest, err := os.Readlink(f.Source)
	if err != nil || filepath.IsAbs(dest) {
		return nil // not a link, or one that leads to the same place from anywhere
	}
	at := path.Join(path.Dir(f.Rel), filepath.ToSlash(dest))
	if at == ".." || strings.HasPrefix(at, "../") || slices.Contains(rels, at) {
		return nil
	}
	return fmt.Errorf("%s is a link to %s in the same package, and would lead to nothing: move both", f.Rel, at)
}

// clashNote says that a profile has a clash that a change makes: the words of a move and of an undo.
func clashNote(profile string, c clash) string {
	return fmt.Sprintf("in profile %s, %s and %s will both have %s: machines with it cannot stow until one of them leaves the profile", profile, c.a, c.b, c.rel)
}

// withFiles is the snapshot as if a package had these files. It is only for finding clashes.
func (s *Snapshot) withFiles(name string, files []link.File) *Snapshot {
	out := *s
	out.Packages = slices.Clone(s.Packages)
	i := slices.IndexFunc(out.Packages, func(p Package) bool { return p.Name == name })
	if i < 0 {
		out.Packages = append(out.Packages, Package{Name: name})
		i = len(out.Packages) - 1
	}
	out.Packages[i].Files = files
	return &out
}

// newClash is the first clash of pkg with a wanted package that is there after a change, and was
// not before.
func (s *Snapshot) newClash(after *Snapshot, wanted []string, pkg string) error {
	for _, c := range newClashes(s.clashes(names(s.wanted)), after.clashes(wanted)) {
		if c.a == pkg || c.b == pkg {
			return c.err(originIn(s.wanted))
		}
	}
	return nil
}

// newClashes lists the pairs of after that before does not have.
func newClashes(before, after []clash) []clash {
	return slices.DeleteFunc(after, func(c clash) bool {
		return slices.ContainsFunc(before, func(b clash) bool {
			return (b.a == c.a && b.b == c.b) || (b.a == c.b && b.b == c.a)
		})
	})
}

// lostBy says which profiles have one package but not the other: their machines lose the files.
func (s *Snapshot) lostBy(from, to string) []string {
	var out []string
	for _, p := range s.Profiles {
		if has := names(p.Entries); slices.Contains(has, from) && !slices.Contains(has, to) {
			out = append(out, p.Name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s is not in every profile that has %s: add it to %s, or machines with it lose these files", to, from, list(out))}
}
