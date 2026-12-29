package app

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/link"
	"andre/internal/repo"
)

// NewPackage makes an empty package.
func (a App) NewPackage(s *Snapshot, name string) (err error) {
	defer a.short(&err)
	c, err := a.PlanNewPackage(s, name)
	if err != nil {
		return err
	}
	_, err = a.Apply(c, nil)
	return err
}

// PlanNewPackage plans an empty package: its folder is made when the change is applied.
func (a App) PlanNewPackage(s *Snapshot, name string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	if err := s.Repo.FreeName(name, ""); err != nil {
		return nil, err
	}
	c := &Change{Title: "New package " + name, Plan: &link.Plan{}, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root,
		logged: Activity{Do: "new-package", Package: name}, choiceFree: true}
	c.Repo = []string{fmt.Sprintf("a new folder %s in the packages", name)}
	c.parts = []part{newFolderPart(s, name)}
	c.looks = treeOf(filepath.Join(s.Repo.PackagesDir, name))
	c.looks, c.yml = append(c.looks, a.repoFiles(s)...), s.Repo.Raw()
	return c, nil
}

// newFolderPart makes the folder of a package. The name is checked again under the lock. Its undo
// removes the folder, when this part made it.
func newFolderPart(s *Snapshot, name string) part {
	made := false
	return part{name: "the new package",
		do: func(*job) error {
			made = false
			if err := s.Repo.NewPackage(name); err != nil {
				return err
			}
			made = true
			return nil
		},
		undo: func(*job) error {
			if !made {
				return nil
			}
			return os.Remove(filepath.Join(s.Repo.PackagesDir, name))
		},
	}
}

// RenamePackage renames a package: its folder, every list in andre.yml, the extras of this
// machine, and the links in this home.
//
// A folder that moves first leaves every link dead until it has changed, also when andre is killed
// there. So the new folder is filled first, and the old one goes last. The order, and how each step
// is undone:
//  1. Each file is copied to the new folder. Undo: the copies go.
//  2. andre.yml and config.yml get the new name. Undo: the old bytes.
//  3. The links change to the new folder. Undo: the same links again.
//  4. Each file leaves the old folder, while the copy is equal. Undo: it comes back from there.
//
// Stopped at any point, each link leads to one of two equal files. The same rename goes on from
// there: a note in the state folder says that the new folder is ours.
func (a App) RenamePackage(s *Snapshot, old, new string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	p := s.pkg(old)
	moved := false // the folder has the new spelling already: a rename was stopped after that step
	if p == nil {
		p = &Package{Name: old} // a rename is the way to fix a bad name
		if !slices.Contains(s.Repo.BadNames, old) {
			for _, prof := range s.Repo.Profiles {
				if slices.Contains(prof.Packages, old) {
					p.In = append(p.In, prof.Name)
				}
			}
			listed := len(p.In) > 0 || slices.Contains(s.Config.Extras, old)
			if moved = listed && old != new && strings.EqualFold(old, new) && s.pkg(new) != nil; !moved {
				return nil, s.noPackage(old)
			}
		}
	}
	if old == new {
		return nil, fmt.Errorf("the package is called %s already: type another name", old)
	}
	from, to := filepath.Join(s.Repo.PackagesDir, old), filepath.Join(s.Repo.PackagesDir, new)
	// Where Bash and bash are one name, the folder only changes its spelling, and the links work on.
	spelling := moved || sameFolder(from, to)
	var twins []twin
	if !spelling {
		if twins, err = treeTwins(from, to); err != nil {
			return nil, err
		}
	}
	note := renaming{Repo: realFolder(s.Repo.PackagesDir), Old: old, New: new}
	stopped := slices.Contains(readRenames(a.Paths.State), note)
	if fi, err := os.Lstat(to); err == nil && fi.IsDir() && !spelling && stopped {
		if t, found := otherTwin(twins); found {
			return nil, fmt.Errorf("this rename was stopped before, and since then %s is not the same as %s: remove the one that you do not want, then rename again", t.to, t.from)
		}
	} else if !moved {
		if err := s.Repo.FreeName(new, old); err != nil {
			return nil, err
		}
	}
	if !spelling {
		if err := a.checkOwnLinks(s, p.Files); err != nil {
			return nil, err
		}
	}
	if err := a.notFolded(p.Files); err != nil {
		return nil, err
	}
	if !spelling {
		if err := s.checkLinksTo(old, nil, true); err != nil {
			return nil, err
		}
	}

	c := &Change{Title: "Rename " + old + " to " + new, Plan: &link.Plan{}, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root,
		logged: Activity{Do: "rename", Package: old, To: new, Lists: p.In}, resumes: moved || stopped}
	var rels []string
	for _, f := range p.Files {
		// A link that comes here by way of another package is not for this one to change.
		if spelling || f.State != link.Linked || f.Via != "" {
			continue
		}
		rels = append(rels, f.Rel)
		// For the review only: link plans the real steps when the copies are there.
		c.Plan.Steps = append(c.Plan.Steps, link.Step{Kind: link.KindReplace, Package: new, Rel: f.Rel, Target: f.Target,
			Source: filepath.Join(to, filepath.FromSlash(f.Rel)), Was: "a link to " + old + "/" + f.Rel})
	}
	c.now.Extras = nil
	for _, x := range s.Config.Extras {
		if x == old {
			x = new
		}
		c.now.Extras = append(c.now.Extras, x)
	}
	c.now.Extras = unique(c.now.Extras)
	c.Notes = c.Saves()
	if !moved {
		c.Repo = []string{fmt.Sprintf("the folder %s becomes %s", old, new)}
	}

	// A file that is new since the review would stay behind in the old folder.
	copies := func(*job) ([]twin, error) {
		now, err := treeTwins(from, to)
		if err == nil && !slices.Equal(now, twins) {
			err = fmt.Errorf("the files of %s: %w", old, link.ErrChanged)
		}
		return now, err
	}
	switch {
	case moved:
	case spelling:
		c.parts = []part{spellingPart(from, to)}
	default:
		c.tidy = []string{from, to}
		c.parts = []part{a.renamingPart(s, note), copiesPart(copies, nil)}
	}
	if len(p.In) > 0 {
		rename := func(e *repo.Edit) error { return e.RenamePackage(old, new) }
		if err := rename(s.Repo.Edit()); err != nil {
			return nil, err
		}
		c.Repo = append(c.Repo, fmt.Sprintf("%s: %s becomes %s in %s", repo.File, old, new, list(p.In)))
		c.parts = append(c.parts, listsPart(s, rename))
	}
	if c.saves() {
		c.parts = append(c.parts, a.configPart())
	}
	if !spelling {
		targets := planned(c.Plan)
		c.parts = append(c.parts,
			a.linksPart(func() (*link.Plan, error) { return a.linkTo(s, new, rels, targets) }),
			originalsPart(from, true, copies))
	}
	c.looks = append(treeOf(from), treeOf(to)...)
	c.looks = append(c.looks, linkPaths(p.Files)...)
	c.looks, c.yml = append(c.looks, a.repoFiles(s)...), s.Repo.Raw()
	return c, nil
}

// treeTwins pairs every file and folder of a folder with its place in another one, the ignored files
// too. What a killed copy left is not listed: it goes before the parts run.
func treeTwins(from, to string) ([]twin, error) {
	var out []twin
	err := filepath.WalkDir(from, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			out = append(out, twin{path, to + strings.TrimPrefix(path, from), true})
			return nil
		}
		if d.Type().IsRegular() && ourTemp.MatchString(d.Name()) {
			return nil
		}
		if d.Type() != 0 && d.Type() != fs.ModeSymlink {
			return fmt.Errorf("%s is not a file, folder or link: remove it first", path)
		}
		out = append(out, twin{path, to + strings.TrimPrefix(path, from), false})
		return nil
	})
	return out, err
}

// otherTwin finds a file whose place is taken by something that is not a copy of it.
func otherTwin(twins []twin) (twin, bool) {
	for _, t := range twins {
		if !exists(t.to) {
			continue
		}
		if t.folder {
			if fi, err := os.Lstat(t.to); err != nil || !fi.IsDir() {
				return t, true
			}
		} else if same, err := sameEntry(t.from, t.to); err != nil || !same {
			return t, true
		}
	}
	return twin{}, false
}

// spellingPart renames a folder to the same name in other letters.
func spellingPart(from, to string) part {
	moved := false
	return part{name: "the folder",
		do: func(*job) error {
			moved = false
			err := os.Rename(from, to)
			moved = err == nil
			return err
		},
		undo: func(*job) error {
			if !moved {
				return nil
			}
			if err := os.Rename(to, from); err != nil {
				return err
			}
			moved = false
			return nil
		},
	}
}

// DeletePackage takes a package out of the repo. Its folder goes to the trash.
//
// The order, and how each step is undone:
//  1. The links in this home go. Undo: the same links again.
//  2. config.yml and andre.yml forget the package. Undo: the old bytes.
//  3. The folder moves to the trash. It is the last step, and no link leads to it by then.
//
// Stopped at any point, the files are in the package or in the trash, and the package can be
// deleted again.
func (a App) DeletePackage(s *Snapshot, name string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	p := s.pkg(name)
	if p == nil {
		return nil, s.noPackage(name)
	}
	if err := s.checkLinksTo(name, nil, false); err != nil {
		return nil, err
	}
	if err := a.checkOwnLinks(s, p.Files); err != nil {
		return nil, err
	}
	now := s.Config
	now.Extras = without(now.Extras, []string{name})
	wish := link.Wish{Drop: []string{name}}
	if len(p.Files) == 0 {
		wish = link.Wish{}
	}
	c, err := a.changeOf(s, link.Result{Files: p.Files}, "Delete "+name, wish, now)
	if err != nil {
		return nil, err
	}
	var places []ListPlace
	for _, prof := range s.Repo.Profiles {
		if i := slices.Index(prof.Packages, name); i >= 0 {
			places = append(places, ListPlace{Profile: prof.Name, Index: i})
		}
	}
	c.logged = Activity{Do: "delete", Package: name, Lists: p.In, Places: places}
	plan := c.Plan
	c.parts = append(c.parts, a.linksPart(func() (*link.Plan, error) {
		now, err := a.scanAgain(s, name)
		if err == nil && !slices.Equal(now.Files, p.Files) {
			err = fmt.Errorf("the files of %s or their links: %w", name, link.ErrChanged)
		}
		return plan, err
	}))
	if c.saves() {
		c.parts = append(c.parts, a.configPart())
	}
	if len(p.In) > 0 {
		drop := func(e *repo.Edit) error { return e.DropPackage(name) }
		if err := drop(s.Repo.Edit()); err != nil {
			return nil, err
		}
		c.Repo = append(c.Repo, fmt.Sprintf("%s: %s leaves %s", repo.File, name, list(p.In)))
		c.parts = append(c.parts, listsPart(s, drop))
	}
	c.Repo = append(c.Repo, fmt.Sprintf("the folder %s moves to the trash, in %s", name, a.Paths.Short(filepath.Join(a.Paths.State, "trash"))))
	c.parts = append(c.parts, a.deletePart(s, p))
	c.looks = append(treeOf(filepath.Join(s.Repo.PackagesDir, name)), linkPaths(p.Files)...)
	c.looks, c.yml = append(c.looks, a.repoFiles(s)...), s.Repo.Raw()
	return c, nil
}

func (a App) deletePart(s *Snapshot, p *Package) part {
	return part{name: "the trash",
		do: func(j *job) error {
			// The links are gone by now. A new file or link was in no review.
			now, err := a.scanAgain(s, p.Name)
			if err != nil {
				return err
			}
			if !slices.EqualFunc(now.Files, p.Files, func(x, y link.File) bool {
				return x.Rel == y.Rel && (x.State != link.Linked && x.State != link.Folded || x.Via != "")
			}) {
				return fmt.Errorf("the files of %s or their links: %w", p.Name, link.ErrChanged)
			}
			dir, err := a.trash()
			if err != nil {
				return err
			}
			j.c.Trash = filepath.Join(dir, p.Name)
			err = s.Repo.DeletePackageDir(p.Name, j.c.Trash)
			if err == nil {
				return nil
			}
			// To another disk the folder is copied first. Once files of it are gone, the copy is
			// complete, and there is no way back.
			if slices.ContainsFunc(p.Files, func(f link.File) bool { return !exists(f.Source) }) && exists(j.c.Trash) {
				return finished{fmt.Errorf("%s is deleted, but its folder is not empty yet, so remove it by hand: %w", p.Name, err)}
			}
			return err
		},
		undo: func(j *job) error {
			if j.c.Trash != "" {
				dropTrash(filepath.Dir(j.c.Trash))
			}
			return nil
		},
	}
}
