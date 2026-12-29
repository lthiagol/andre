package app

import (
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"

	"andre/internal/link"
	"andre/internal/repo"
)

// undoImport takes the files of an import out of its package again, as a take-out does: they go to
// the trash. The home gets back what it had, and the lists too. The order, and how each part is undone:
//  1. Each file of the package is copied to the trash. Undo: the copies go.
//  2. andre.yml takes the package out of the profile that the import put it in. Undo: the old bytes.
//  3. config.yml comes before the links, as in the other changes.
//  4. The links are put back. A file that the home had as a real file gets a copy of the package's
//     file as it is now; the other links are put back as PlanBack does. Undo: the usual undo of links.
//  5. Each file leaves the package, and the package folder too when the import made it and nothing is
//     in it. Undo: the file comes back from the trash.
//
// The copies and the links come before the files leave the package, so the home reaches each file
// at every point, also when andre is killed there. Each part can run again: a killed undo is put
// right by the same undo.
func (a App) undoImport(s *Snapshot, x Activity, killed bool) (*Change, error) {
	pkg := x.Package
	if s.pkg(pkg) == nil {
		if killed && x.NewPackage { // the folder went with the last part
			return a.logOnly(s), nil
		}
		return nil, fmt.Errorf("%w: package %s is not in the repo now", ErrNoUndo, pkg)
	}
	if len(x.Files) > 0 { // with no files, checkLinksTo would mean the whole package
		if err := s.checkLinksTo(pkg, x.Files, false); err != nil {
			return nil, refusal(err)
		}
	}
	var present []string // the files that are in the package now
	for _, rel := range x.Files {
		switch {
		case s.hasFile(pkg, rel):
			present = append(present, rel)
		case !killed: // a killed undo has taken some out already
			return nil, fmt.Errorf("%w: %s is not in %s now", ErrNoUndo, rel, pkg)
		}
	}
	var files []link.File
	if len(present) > 0 {
		var err error
		if _, files, err = a.chosen(s, pkg, present); err != nil {
			return nil, refusal(err)
		}
	}
	backs, notes, err := a.backsOf(x, func(st ActivityStep) bool { return !copiedStep(x, st) })
	if err != nil {
		return nil, err
	}
	for _, f := range files { // a file that the import made no step for must not be linked now: someone did it by hand
		if !copiedRel(x, f.Rel) && !hasStep(x, f.Rel) && f.State == link.Linked {
			return nil, fmt.Errorf("%w: %s is linked to %s now, so it is not undone: change it by hand", ErrNoUndo, f.Rel, pkg)
		}
	}
	links := len(backs) > 0 || slices.ContainsFunc(x.Files, func(rel string) bool { return copiedRel(x, rel) })
	plan, err := a.importLinks(s, x, backs)
	if err != nil {
		return nil, refusal(err)
	}
	secrets, err := liveSecrets(plan)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(s.Repo.PackagesDir, pkg)
	empty := emptyAfter(dir, x.Files)
	if x.NewPackage && empty {
		if err := s.notListed(pkg, x.Joined); err != nil {
			return nil, err
		}
	}
	for _, st := range x.Steps {
		if !x.FromHome && st.Kind == link.KindBackUp.String() && st.WasLink == "" && slices.Contains(x.Files, st.Rel) {
			notes = append(notes, a.Paths.Short(st.Target)+" gets back what it had before the import")
		}
	}
	var lists []profileList
	if prof, ok := s.Repo.Profile(x.Joined); x.Joined != "" && ok && slices.Contains(prof.Packages, pkg) {
		lists = []profileList{{x.Joined, slices.DeleteFunc(slices.Clone(prof.Packages), func(p string) bool { return p == pkg })}}
	}
	edit := func(e *repo.Edit) error { return setLists(e, lists) }
	if lists != nil {
		if err := edit(s.Repo.Edit()); err != nil {
			return nil, err
		}
	}

	c := &Change{Plan: plan, secrets: secrets, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root, tidy: []string{dir}}
	c.Notes = append(notes, deadNotes(a, plan)...)
	for _, f := range files {
		c.Repo = append(c.Repo, fmt.Sprintf("%s leaves %s and goes to the trash, in %s", f.Rel, pkg, a.Paths.Short(filepath.Join(a.Paths.State, "trash"))))
	}
	if lists != nil {
		c.Repo = append(c.Repo, fmt.Sprintf("%s: %s leaves profile %s", repo.File, pkg, x.Joined))
	}
	twins := func(j *job) ([]twin, error) {
		if len(files) > 0 && j.c.Trash == "" {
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
	c.parts = []part{copiesPart(twins, func(j *job) {
		if j.c.Trash != "" {
			dropTrash(filepath.Dir(j.c.Trash))
		}
	})}
	if lists != nil {
		c.parts = append(c.parts, listsPart(s, edit))
	}
	if links {
		// What the review showed must be what the links are made of: the same paths, in the same state.
		want := planned(plan)
		slices.Sort(want)
		seen := statesAt(want)
		c.parts = append(c.parts, a.linksPart(func() (*link.Plan, error) {
			now, err := a.importLinks(s, x, backs)
			if err != nil {
				return nil, refusal(err)
			}
			got := planned(now)
			slices.Sort(got)
			if !slices.Equal(got, want) || !maps.Equal(seen, statesAt(got)) {
				return nil, fmt.Errorf("the links in your home: %w", link.ErrChanged)
			}
			return now, nil
		}))
	}
	c.parts = append(c.parts, originalsPart(dir, x.NewPackage && empty, twins))
	return c, nil
}

// copiedStep says whether the step st of x began with a real file of the user, which an undo gives
// back as a copy of the package's file: the file came from the home, or "keep mine" put it in the
// package. Else the home had another file, which comes back from the backup. A link that was there
// before comes back as it was.
func copiedStep(x Activity, st ActivityStep) bool {
	return st.Package == x.Package && slices.Contains(x.Files, st.Rel) && !st.Folder && st.WasLink == "" &&
		(st.Kind == link.KindBackUp.String() && x.FromHome || st.Kind == link.KindKeepMine.String())
}

// copiedRel says whether the file rel of x has a step that copiedStep names.
func copiedRel(x Activity, rel string) bool {
	return slices.Contains(x.Files, rel) && slices.ContainsFunc(x.Steps, func(st ActivityStep) bool {
		return st.Rel == rel && copiedStep(x, st)
	})
}

// hasStep says whether the import made any step on the file rel of its package.
func hasStep(x Activity, rel string) bool {
	return slices.ContainsFunc(x.Steps, func(st ActivityStep) bool { return st.Package == x.Package && st.Rel == rel })
}

// importLinks plans the links of an undo of x as the disk is now: one plan, the copies first. backs
// are the steps that PlanBack puts back; a copy is made for each file of copiedRel that is still
// linked to the package.
func (a App) importLinks(s *Snapshot, x Activity, backs []link.Back) (*link.Plan, error) {
	plan, err := link.PlanBack(a.Paths.Home, s.Repo.PackagesDir, backs)
	if err != nil {
		return nil, err
	}
	scan, err := a.scanAgain(s, x.Package)
	if err != nil {
		return nil, err
	}
	files := slices.DeleteFunc(scan.Files, func(f link.File) bool { return !copiedRel(x, f.Rel) || f.State != link.Linked })
	if len(files) == 0 {
		return plan, nil
	}
	copies, err := link.NewPlan(a.Paths.Home, s.Repo.PackagesDir, link.Result{Files: files}, link.Wish{Drop: []string{x.Package}, CopyOut: true})
	if err != nil {
		return nil, err
	}
	if len(copies.Conflicts) > 0 {
		return nil, fmt.Errorf("%s needs a question that the undo does not ask: change it by hand", copies.Conflicts[0].File.Rel)
	}
	plan.Steps = append(slices.Clone(copies.Steps), plan.Steps...) // copies run first, as in TakeOut
	return plan, nil
}

// emptyAfter says whether the package folder dir has no file in it but the ones that gone names. An
// ignored file counts as a file.
func emptyAfter(dir string, gone []string) bool {
	empty := true
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || !slices.Contains(gone, filepath.ToSlash(rel)) {
			empty = false
		}
		return nil
	})
	return empty
}
