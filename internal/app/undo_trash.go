package app

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/link"
	"andre/internal/repo"
)

// undoDelete puts a package back from the trash, as a copy: the trash keeps its own. The order, and
// how each part is undone:
//  1. The folder is copied from the trash to the repo. Undo: the copies go, what was there already stays.
//  2. andre.yml gets the package back in its profiles. Undo: the old bytes.
//  3. config.yml comes before the links, as in the other changes.
//  4. The links are made again. Undo: the same links, as the usual undo of links.
//
// The links go last: they need the files in the repo, which are there by then.
func (a App) undoDelete(s *Snapshot, x Activity, killed bool) (*Change, error) {
	if x.Trash == "" {
		return nil, fmt.Errorf("%w: the log does not say where the package is in the trash", ErrNoUndo)
	}
	if err := a.trashFolder(x.Trash); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.Repo.PackagesDir, x.Package)
	if ours, err := copyOfTrash(x.Trash, dir); err != nil {
		return nil, err
	} else if !ours {
		return nil, fmt.Errorf("%w: there is a package %s now", ErrNoUndo, x.Package)
	}
	if !(killed && exists(dir)) { // else it is the half copy of a killed undo
		if err := s.Repo.FreeName(x.Package, x.Package); err != nil {
			return nil, fmt.Errorf("%w: %s, or a name that differs only in case, is in the repo now", ErrNoUndo, x.Package)
		}
	}
	twins, err := treeTwins(x.Trash, dir)
	if err != nil {
		return nil, err
	}
	if err := readableTwins(twins); err != nil {
		return nil, err
	}
	var incoming []link.File
	for _, t := range twins {
		if t.folder {
			continue
		}
		rel, err := filepath.Rel(dir, t.to)
		if err != nil {
			return nil, err
		}
		incoming = append(incoming, link.File{Package: x.Package, Rel: filepath.ToSlash(rel), Source: t.to})
	}
	backs, notes, err := a.backsOf(x, func(ActivityStep) bool { return true })
	if err != nil {
		return nil, err
	}
	if killed {
		backs = doneLinks(backs)
	}
	review, seen, err := a.reviewBacks(x, s, backs)
	if err != nil {
		return nil, err
	}
	secrets, err := liveSecrets(review)
	if err != nil {
		return nil, err
	}
	notes = append(notes, deadNotes(a, review)...)

	var lists []profileList
	for _, p := range x.Places {
		prof, ok := s.Repo.Profile(p.Profile)
		switch {
		case !ok:
			notes = append(notes, fmt.Sprintf("profile %s is gone, so %s is not put back in it", p.Profile, x.Package))
		case slices.Contains(prof.Packages, x.Package):
			notes = append(notes, fmt.Sprintf("profile %s lists %s already", p.Profile, x.Package))
		default:
			packages := slices.Clone(prof.Packages)
			packages = slices.Insert(packages, min(p.Index, len(packages)), x.Package)
			lists = append(lists, profileList{p.Profile, packages})
		}
	}
	edit := s.Repo.Edit()
	if err := setLists(edit, lists); err != nil {
		return nil, err
	}
	after, err := edit.Preview()
	if err != nil {
		return nil, err
	}
	clashes, err := s.undoClash(after, x.Package, incoming)
	if err != nil {
		return nil, err
	}

	c := &Change{Plan: review, secrets: secrets, Notes: append(notes, clashes...), was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root, tidy: []string{dir}}
	c.Repo = []string{fmt.Sprintf("the folder %s comes back from the trash, with %s", x.Package, count(len(incoming), "file"))}
	c.parts = []part{copiesPart(func(*job) ([]twin, error) { return twins, nil }, nil)}
	if len(lists) > 0 {
		for _, l := range lists {
			c.Repo = append(c.Repo, fmt.Sprintf("%s: %s comes back in profile %s", repo.File, x.Package, l.profile))
		}
		c.parts = append(c.parts, listsPart(s, func(e *repo.Edit) error { return setLists(e, lists) }))
	}
	if len(backs) > 0 {
		c.parts = append(c.parts, a.linksPart(func() (*link.Plan, error) { return a.backTo(s, backs, review, seen) }))
	}
	return c, nil
}

// trashFolder refuses when the folder of a delete is not a folder in the trash any more: a link, a file
// or nothing is there now.
func (a App) trashFolder(path string) error {
	if fi, err := os.Lstat(path); err != nil || !fi.IsDir() {
		return fmt.Errorf("%w: %s is not a folder any more", ErrNoUndo, a.Paths.Short(path))
	}
	return nil
}

// readableTwins refuses a file that cannot be read: the copy of it would fail halfway through the undo.
func readableTwins(twins []twin) error {
	for _, t := range twins {
		if t.folder {
			continue
		}
		if fi, err := os.Lstat(t.from); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		f, err := os.Open(t.from)
		if err != nil {
			return err
		}
		f.Close()
	}
	return nil
}

// undoClash is the clash check of the files that a delete brings back, as the profiles of after have
// them: the package is in its lists there. A clash in the active profile refuses the undo; one in
// another profile is a note, as MoveFiles says it.
func (s *Snapshot) undoClash(after *repo.Repo, pkg string, incoming []link.File) (notes []string, err error) {
	with := s.withFiles(pkg, incoming)
	for _, p := range after.Profiles {
		entries, err := after.Resolve(p.Name)
		if err != nil {
			continue
		}
		before, _ := s.Repo.Resolve(p.Name)
		active := p.Name == s.Config.Profile
		if active {
			entries, before = with.withExtras(entries, s.Config.Extras), s.withExtras(before, s.Config.Extras)
		}
		found := newClashes(s.clashes(names(before)), with.clashes(names(entries)))
		if active && len(found) > 0 {
			return nil, found[0].err(originIn(entries))
		}
		for _, c := range found {
			notes = append(notes, clashNote(p.Name, c))
		}
	}
	return notes, nil
}

// doneLinks leaves out the links that a killed undo made already: each one leads to the file in the
// repo, where the review had it in the trash. Nothing is left to do for them.
func doneLinks(backs []link.Back) []link.Back {
	return slices.DeleteFunc(slices.Clone(backs), func(b link.Back) bool {
		return b.Source != "" && textOf(b.Target) == realPath(b.Source)
	})
}

// undoTakeOut puts the files of a take-out back into the package, from the trash, as copies. The
// order, and how each part is undone:
//  1. The files are copied from the trash to the package, folders made as needed. Undo: the copies go.
//  2. The links are made again for the copies that equal the home's files. Undo: the usual undo of links.
func (a App) undoTakeOut(s *Snapshot, x Activity, killed bool) (*Change, error) {
	if x.Trash == "" {
		return nil, fmt.Errorf("%w: the log does not say where the files are in the trash", ErrNoUndo)
	}
	if err := a.trashGone(x.Trash); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.Repo.PackagesDir, x.Package)
	var twins []twin
	var incoming []link.File
	for _, rel := range x.Files {
		from := filepath.Join(x.Trash, filepath.FromSlash(rel))
		if err := a.trashGone(from); err != nil {
			return nil, err
		}
		to := filepath.Join(dir, filepath.FromSlash(rel))
		if exists(to) {
			if same, err := sameEntry(from, to); err != nil || !same {
				return nil, fmt.Errorf("%w: %s is in %s again", ErrNoUndo, rel, x.Package)
			}
		}
		twins = append(twins, twin{from: from, to: to})
		incoming = append(incoming, link.File{Package: x.Package, Rel: rel, Source: to})
	}
	if err := a.checkClash(s, x.Package, incoming); err != nil {
		return nil, err
	}
	backs, notes, err := a.backsOf(x, func(ActivityStep) bool { return true })
	if err != nil {
		return nil, err
	}
	if killed {
		backs = doneLinks(backs)
	}
	review, seen, err := a.reviewBacks(x, s, backs)
	if err != nil {
		return nil, err
	}
	secrets, err := liveSecrets(review)
	if err != nil {
		return nil, err
	}
	notes = append(notes, deadNotes(a, review)...)

	c := &Change{Plan: review, secrets: secrets, Notes: notes, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root, tidy: []string{dir}}
	for _, rel := range x.Files {
		c.Repo = append(c.Repo, fmt.Sprintf("%s comes back to %s from the trash", rel, x.Package))
	}
	c.parts = []part{copiesPart(func(*job) ([]twin, error) { return twins, nil }, nil)}
	if len(backs) > 0 {
		c.parts = append(c.parts, a.linksPart(func() (*link.Plan, error) { return a.backTo(s, backs, review, seen) }))
	}
	return c, nil
}

// profileList is the packages of a profile that an undo gives back.
type profileList struct {
	profile  string
	packages []string
}

func setLists(e *repo.Edit, lists []profileList) error {
	for _, l := range lists {
		if err := e.SetPackages(l.profile, l.packages); err != nil {
			return err
		}
	}
	return nil
}

// trashGone refuses when a path of an entry of the log is not in the trash any more.
func (a App) trashGone(path string) error {
	if !exists(path) {
		return fmt.Errorf("%w: %s is not in the trash any more", ErrNoUndo, a.Paths.Short(path))
	}
	return nil
}

// checkClash is the usual check for files that come into a package that is used here.
func (a App) checkClash(s *Snapshot, pkg string, incoming []link.File) error {
	wanted := names(s.wanted)
	if !slices.Contains(wanted, pkg) {
		return nil
	}
	var have []link.File
	if p := s.pkg(pkg); p != nil {
		have = slices.DeleteFunc(slices.Clone(p.Files), func(f link.File) bool {
			return slices.ContainsFunc(incoming, func(g link.File) bool { return g.Rel == f.Rel })
		})
	}
	after := s.withFiles(pkg, append(have, incoming...))
	return s.newClash(after, wanted, pkg)
}

// reviewBacks plans the links of backs against the copies in the trash, which have the text that
// comes back. The review shows that plan, with the steps as they will be; backTo plans them again once
// the files are in the repo. seen is what is at each path of the plan now.
func (a App) reviewBacks(x Activity, s *Snapshot, backs []link.Back) (_ *link.Plan, seen map[string]string, err error) {
	pkgDir := filepath.Join(s.Repo.PackagesDir, x.Package)
	out := slices.Clone(backs)
	for i := range out {
		if out[i].Source == "" {
			continue
		}
		rel, err := filepath.Rel(pkgDir, out[i].Source)
		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			return nil, nil, fmt.Errorf("%w: %s is not in %s", ErrNoUndo, a.Paths.Short(out[i].Source), x.Package)
		}
		out[i].Source = filepath.Join(x.Trash, rel)
		if err := a.trashGone(out[i].Source); err != nil {
			return nil, nil, err
		}
	}
	plan, err := link.PlanBack(a.Paths.Home, filepath.Dir(x.Trash), out)
	if err != nil {
		return nil, nil, err
	}
	for i, st := range plan.Steps {
		if rel, err := filepath.Rel(x.Trash, st.Source); err == nil && st.Source != "" {
			plan.Steps[i].Source = filepath.Join(pkgDir, rel)
		}
	}
	return plan, statesAt(planned(plan)), nil
}

// statesAt is what is at each of paths now.
func statesAt(paths []string) map[string]string {
	out := map[string]string{}
	for _, p := range paths {
		out[p] = stateOf(p)
	}
	return out
}

// backTo plans the links of backs as now that the files are in the repo. It must be the plan that
// was shown: the same paths, as seen, and the answers that were given. Otherwise the links are not undone.
func (a App) backTo(s *Snapshot, backs []link.Back, shown *link.Plan, seen map[string]string) (*link.Plan, error) {
	plan, err := link.PlanBack(a.Paths.Home, s.Repo.PackagesDir, backs)
	if err != nil {
		return nil, err
	}
	got, want := planned(plan), planned(shown)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || !maps.Equal(seen, statesAt(got)) {
		return nil, fmt.Errorf("the links in your home: %w", link.ErrChanged)
	}
	for i, c := range plan.Conflicts {
		j := slices.IndexFunc(shown.Conflicts, func(o *link.Choice) bool { return o.File.Target == c.File.Target })
		if j < 0 {
			return nil, fmt.Errorf("%s: %w", c.File.Target, link.ErrChanged)
		}
		if err := plan.Answer(i, shown.Conflicts[j].Answer); err != nil {
			return nil, err
		}
	}
	return plan, nil
}

// deadNotes says, for the links that lead nowhere now, that only their link goes.
func deadNotes(a App, plan *link.Plan) []string {
	var out []string
	for _, rel := range plan.Dead {
		out = append(out, fmt.Sprintf("%s leads nowhere now, so only its link goes", a.Paths.Short(filepath.Join(a.Paths.Home, filepath.FromSlash(rel)))))
	}
	return out
}

// copyOfTrash says whether the folder dir is, as far as it is there, a copy of the folder trash. A
// killed undo leaves such a copy: the undo goes on from there. Half copies have temporary names.
func copyOfTrash(trash, dir string) (bool, error) {
	ours := true
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && ourTemp.MatchString(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		other := filepath.Join(trash, rel)
		if d.IsDir() {
			if fi, err := os.Lstat(other); err != nil || !fi.IsDir() {
				ours = false
			}
		} else if same, err := sameEntry(path, other); err != nil || !same {
			ours = false
		}
		return nil
	})
	return ours, err
}
