package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"

	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// ImportOptions says how to import.
type ImportOptions struct {
	// Secrets are the files that may be secrets and got a yes of their own, as LookImport gave
	// them. The yes is for that content only: one that changed since needs another.
	Secrets  []importer.Item
	CopyOnly bool   // leave the originals, and link nothing
	Extra    bool   // use the package on this machine, also when nothing in the home leads to its files
	Profile  string // also put the package in this profile of andre.yml, when the change is applied
	OnStep   func(done, total int, path string)
}

// allows says whether every file to copy that may be a secret has its yes.
func (o ImportOptions) allows(p *importer.Preview) bool {
	return !slices.ContainsFunc(p.Items, func(it importer.Item) bool {
		return it.Verdict == importer.ToCopy && it.Secret != "" &&
			!slices.ContainsFunc(o.Secrets, func(yes importer.Item) bool { return SameItem(yes, it) })
	})
}

// SameItem says whether two looks saw the same file with the same content.
func SameItem(a, b importer.Item) bool { return reflect.DeepEqual(a, b) }

// repoMarks are what a dotfiles repo has in its folder.
var repoMarks = []string{".git", ".stowrc", repo.File}

// CopyOnly says why the originals of an import must stay as they are, "" when links may take their
// place: they are in another repo, which is never changed. The home and ~/.config can be a repo
// themselves.
func (a App) CopyOnly(src importer.Source, p *importer.Preview) string {
	home := filepath.Clean(a.Paths.Home)
	if !src.Home && filepath.Clean(a.Paths.Expand(src.Dir)) != home {
		return ""
	}
	seen := map[string]bool{home: true, filepath.Join(home, ".config"): true}
	for _, it := range p.Items {
		if it.Verdict == importer.Skip || it.Verdict == importer.Refuse {
			continue
		}
		for dir := filepath.Dir(it.From); within(home, dir); dir = filepath.Dir(dir) {
			if seen[dir] {
				continue
			}
			seen[dir] = true
			for _, mark := range repoMarks {
				if exists(filepath.Join(dir, mark)) {
					return a.Paths.Short(dir) + " is a repo of its own, so its files are only copied"
				}
			}
		}
	}
	return ""
}

// LookImport says what an import would do. pkg can be a new package.
func (a App) LookImport(ctx context.Context, s *Snapshot, src importer.Source, chosen []string, pkg string) (_ *importer.Preview, err error) {
	defer a.short(&err)
	src, dest, err := a.importTo(s, src, pkg)
	if err != nil {
		return nil, err
	}
	if len(chosen) == 0 {
		return nil, errors.New("no file is chosen: mark one first")
	}
	var all []link.Package
	for _, name := range s.Repo.Packages {
		all = append(all, link.Package{Name: name, Dir: filepath.Join(s.Repo.PackagesDir, name)})
	}
	p, err := importer.Look(ctx, src, chosen, dest, all, a.importOptions(s, nil))
	if err != nil {
		return nil, err
	}
	p.Items = slices.DeleteFunc(p.Items, func(it importer.Item) bool { return a.isOwn(it.From) })
	return p, nil
}

func (a App) importOptions(s *Snapshot, onStep func(done, total int, path string)) importer.Options {
	return importer.Options{Home: a.Paths.Home, Root: s.Repo.PackagesDir, State: a.Paths.State,
		ConfigFile: a.Paths.File(), Ignore: s.Repo.Ignore, Now: a.now(), OnStep: onStep, Whole: true}
}

// importTo checks the package of an import and fills in the source.
func (a App) importTo(s *Snapshot, src importer.Source, pkg string) (importer.Source, link.Package, error) {
	if err := s.ready(); err != nil {
		return src, link.Package{}, err
	}
	if s.pkg(pkg) == nil {
		if err := s.Repo.FreeName(pkg, ""); err != nil {
			return src, link.Package{}, err
		}
	} else if !exists(filepath.Join(s.Repo.PackagesDir, pkg)) {
		return src, link.Package{}, fmt.Errorf("the package %s is not there any more: %w", pkg, link.ErrChanged)
	}
	src.Dir = filepath.Clean(a.Paths.Expand(src.Dir))
	src.Home = src.Home || src.Dir == filepath.Clean(a.Paths.Home)
	return src, link.Package{Name: pkg, Dir: filepath.Join(s.Repo.PackagesDir, pkg)}, nil
}

// Import copies the files of a preview into a package, and lists them. The Change, still to be
// reviewed, swaps the originals for links; it is empty when there is nothing to link. A package
// that gets links here and is not wanted yet becomes an extra, unless ImportOptions.Profile brings
// it here: that one is written to andre.yml by Apply. When the review is cancelled, call UndoImport.
// After an error the package is as it was.
func (a App) Import(ctx context.Context, s *Snapshot, p *importer.Preview, src importer.Source, pkg string, o ImportOptions) (_ *Change, copied []string, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, nil, err
	}
	cfg, unlock, err := a.begin(s)
	if err != nil {
		return nil, nil, fmt.Errorf("%w (nothing was copied)", err)
	}
	defer unlock()
	if !sameChoice(cfg, s.Config) { // the change would be planned for another config
		return nil, nil, fmt.Errorf("%s: %w (nothing was copied)", a.Paths.File(), link.ErrChanged)
	}
	newPkg := s.pkg(pkg) == nil
	src, dest, err := a.importTo(s, src, pkg)
	if err != nil {
		return nil, nil, err
	}
	rels, notes, joins, err := a.checkImport(s, p, src, pkg, o)
	if err != nil {
		return nil, nil, err
	}
	var note *importNote
	if copies := toCopy(p); len(copies) > 0 && !(o.CopyOnly && joins.profile == "") { // that has no review
		if note, err = a.noteImport(waiting{realFolder(s.Repo.PackagesDir), pkg, copies}); err != nil {
			return nil, nil, fmt.Errorf("%w (nothing was copied)", err)
		}
	}
	r, err := importer.Copy(ctx, p, src, dest, o.allows(p), o.CopyOnly, a.importOptions(s, o.OnStep))
	if err != nil {
		note.end(a.Paths.Home)
		return nil, nil, err
	}
	c, err := a.swap(s, r.Plan, nil, dest, rels, notes, src.Home, joins, o)
	if err != nil {
		left := r.Undo()
		note.end(a.Paths.Home)
		if left != nil {
			return nil, nil, fmt.Errorf("%w\nnot every copy was taken out of the package:\n%w", err, left)
		}
		return nil, nil, fmt.Errorf("%w (the package is as it was)", err)
	}
	files, had := importedFiles(r.Copied, rels, s.waiting[pkg])
	c.imported, c.note, c.importedTo, c.importedRels = r, note, pkg, rels
	c.resumes = overlap(rels, s.waiting[pkg]) // it goes on with copies that a stopped import left
	c.logged = Activity{Do: "import", Package: pkg, Files: files, Had: had, Joined: joins.profile, NewPackage: newPkg, FromHome: src.Home}
	if c.Empty() { // nothing to review: the import is kept now
		a.reviewed(c)
		c.imported = r // UndoImport can still take it back
		c.kept = true
		if len(files) > 0 { // what nothing was copied for is no change
			c.id = freshID(nil) // UndoImport names it
			a.logChange(c, link.Report{}, false)
		}
	}
	return c, r.Copied, nil
}

// checkImport refuses an import that cannot be done, before anything is copied. rels are the files
// that it is about, and j is how the package goes into a profile.
func (a App) checkImport(s *Snapshot, p *importer.Preview, src importer.Source, pkg string, o ImportOptions) (rels, notes []string, j joining, err error) {
	for _, it := range p.Items {
		if it.Verdict == importer.Skip || it.Verdict == importer.Refuse {
			continue
		}
		rels = append(rels, it.Rel)
		if it.Verdict == importer.Differs && !src.Home {
			notes = append(notes, fmt.Sprintf("%s has another %s already, which stays: compare them", pkg, it.Rel))
		}
	}
	if len(rels) == 0 {
		return nil, nil, j, errors.New("nothing to import: every file was left out, for the reasons shown")
	}
	if why := a.CopyOnly(src, p); why != "" {
		if !o.CopyOnly {
			return nil, nil, j, fmt.Errorf("%s: import without linking back (nothing was copied)", why)
		}
		notes = append(notes, "stowing "+pkg+" later replaces these files by links")
	}
	if j, err = s.joining(pkg, rels, o.Profile); err != nil {
		return nil, nil, j, fmt.Errorf("%w (nothing was copied)", err)
	}
	return rels, notes, j, nil
}

// importedFiles splits the chosen files of an import into those that it put in the package, and
// those that the package had already. A copy that a stopped import left, and that this one goes on
// with, is one of the first: the log has to know that this import keeps it.
func importedFiles(copied, chosen, stopped []string) (files, had []string) {
	for _, rel := range chosen {
		if slices.Contains(copied, rel) || slices.Contains(stopped, rel) {
			files = append(files, rel)
		} else {
			had = append(had, rel)
		}
	}
	return sorted(files), sorted(had)
}

// toCopy lists the files that an import copies.
func toCopy(p *importer.Preview) []string {
	var out []string
	for _, it := range p.Items {
		if it.Verdict == importer.ToCopy {
			out = append(out, it.Rel)
		}
	}
	return out
}

// joining is a package that goes into a profile with an import.
type joining struct {
	profile string   // "" when it does not, or is in there already
	before  []string // the packages that the profile lists now
	wanted  []string // what the active profile leads to afterwards
}

func (j joining) edit(pkg string) func(*repo.Edit) error {
	return func(e *repo.Edit) error { return e.SetPackages(j.profile, append(slices.Clone(j.before), pkg)) }
}

// joining checks, before anything is copied, that a package can go into a profile together with the
// new files rels.
func (s *Snapshot) joining(pkg string, rels []string, profile string) (j joining, err error) {
	if profile == "" {
		return j, nil
	}
	p, ok := s.Repo.Profile(profile)
	if !ok {
		return j, fmt.Errorf("%w: %q (the repo has: %s)", repo.ErrNoProfile, profile, list(s.profileNames()))
	}
	if s.profileErr != nil {
		return j, fmt.Errorf("the active profile is broken, fix that first: %w", s.brokenProfile(s.profileErr))
	}
	if slices.Contains(p.Packages, pkg) {
		return j, nil
	}
	j.profile, j.before = profile, p.Packages
	edit := s.Repo.Edit()
	if err := j.edit(pkg)(edit); err != nil {
		return j, err
	}
	after, err := edit.Preview()
	if err != nil {
		return j, err
	}
	if err := s.withRels(pkg, rels).newProfileClash(after, profile, profile); err != nil {
		return j, err
	}
	if s.Config.Profile != "" {
		entries, err := after.Resolve(s.Config.Profile)
		if err != nil {
			return j, err
		}
		j.wanted = names(entries)
	}
	return j, nil
}

// withRels is the snapshot as if a package also had the files rels. It is only for finding clashes.
func (s *Snapshot) withRels(pkg string, rels []string) *Snapshot {
	var files []link.File
	has := map[string]bool{}
	if p := s.pkg(pkg); p != nil {
		files = slices.Clone(p.Files)
	}
	for _, f := range files {
		has[f.Rel] = true
	}
	for _, rel := range rels {
		if !has[rel] {
			files = append(files, link.File{Package: pkg, Rel: rel})
		}
	}
	return s.withFiles(pkg, files)
}

// swap plans the links after the files were copied, or, with copies, before that: then it is only to
// be shown. known is what the importer planned for the chosen files.
func (a App) swap(s *Snapshot, known *link.Plan, copies map[string]string, pkg link.Package, rels, notes []string, home bool, j joining, o ImportOptions) (*Change, error) {
	title := "Import into " + pkg.Name
	wanted, now := names(s.wanted), s.Config
	here := slices.Contains(wanted, pkg.Name)
	comes := slices.Contains(j.wanted, pkg.Name) // the profile brings it to this machine
	if comes {
		now.Extras = without(now.Extras, []string{pkg.Name})
	}
	if j.profile == "" && !slices.ContainsFunc(s.Profiles, func(p Profile) bool { return slices.Contains(p.Packages, pkg.Name) }) {
		notes = append(notes, pkg.Name+" is in no profile yet: add it to one, so that other machines get it")
	}
	if o.CopyOnly || (!here && !comes && !home && !o.Extra && known == nil) {
		switch {
		case !o.CopyOnly:
			notes = append(notes, fmt.Sprintf("%s is not used on this machine, so nothing is linked: stow it to use it", pkg.Name))
		case comes && !here:
			notes = append(notes, fmt.Sprintf("nothing is linked now: stow %s to link it here", pkg.Name))
		}
		c, err := a.changeOf(s, link.Result{}, title, link.Wish{}, now, notes...)
		if err != nil {
			return nil, err
		}
		return a.join(c, s, pkg.Name, j), nil
	}
	// A package that comes to this machine is linked whole, or the machine would be out of sync.
	chosen := func(string) bool { return true }
	if here {
		chosen = func(rel string) bool { _, ok := slices.BinarySearch(rels, rel); return ok }
	}
	rels = slices.Sorted(slices.Values(rels))
	scan, err := link.ScanCopies(a.Paths.Home, s.Repo.PackagesDir, pkg, s.Repo.Ignore, chosen, copies)
	if err != nil {
		return nil, err
	}
	files := scan.Files
	if !here {
		if s.profileErr != nil {
			return nil, fmt.Errorf("the active profile is broken, fix that first: %w", s.brokenProfile(s.profileErr))
		}
		if !comes {
			now.Extras = append(slices.Clone(now.Extras), pkg.Name)
		}
		wanted = append(wanted, pkg.Name)
	}
	if err := s.newClash(s.withRels(pkg.Name, rels), wanted, pkg.Name); err != nil {
		return nil, err
	}
	c, err := a.changeOf(s, link.Result{Files: files}, title, link.Wish{Want: []string{pkg.Name}}, now, notes...)
	if err != nil {
		return nil, err
	}
	for i, x := range c.Plan.Conflicts {
		// The importer has answered for the links whose content is in the package now.
		if known != nil && slices.ContainsFunc(known.Conflicts, func(y *link.Choice) bool {
			return y.File.Rel == x.File.Rel && y.Answer == link.KeepRepo
		}) {
			if err := c.Plan.Answer(i, link.KeepRepo); err != nil {
				return nil, err
			}
		}
	}
	return a.join(c, s, pkg.Name, j), nil
}

// join adds the edit of andre.yml to an import. The links go last: nothing can fail after them, so
// an answer such as keep mine never has to be taken back here.
func (a App) join(c *Change, s *Snapshot, pkg string, j joining) *Change {
	if j.profile == "" {
		return c
	}
	c.Repo = append(c.Repo, fmt.Sprintf("%s goes into profile %s, for every machine that has it", pkg, j.profile))
	c.parts = []part{listsPart(s, j.edit(pkg))}
	if c.saves() {
		c.parts = append(c.parts, a.configPart())
	}
	if !c.Plan.Empty() {
		c.parts = append(c.parts, a.linksPart(func() (*link.Plan, error) { return c.Plan, nil }))
	}
	return c
}

// SecretFor says why the live file of conflict i may be a secret; "" when it does not look like
// one. KeepMine would put it in the repo, so Apply refuses that until SecretsOK is set.
func (c *Change) SecretFor(i int) string {
	if i < 0 || i >= len(c.Plan.Conflicts) {
		return ""
	}
	return c.secrets[c.Plan.Conflicts[i].File.Rel]
}

func (c *Change) checkSecrets() error {
	if c.SecretsOK {
		return nil
	}
	for i, x := range c.Plan.Conflicts {
		if why := c.SecretFor(i); why != "" && x.Answer == link.KeepMine {
			return fmt.Errorf("%w (nothing was changed): keep mine would put %s in the repo: %s", importer.ErrSecret, x.File.Rel, why)
		}
	}
	return nil
}

// UndoImport takes the copies of an import out of the package again, when its review was
// cancelled. A copy that was edited or that the home uses stays, and the error names it. It does
// nothing after the change was applied.
func (a App) UndoImport(c *Change) (err error) {
	defer a.short(&err)
	if c == nil || c.imported == nil {
		return nil
	}
	unlock, err := a.lock(c.repo)
	if err != nil {
		return fmt.Errorf("the copies are still in the package: %w", err)
	}
	defer unlock()
	if cfg, err := machine.Load(a.Paths); err == nil { // the config as it is now, for the log
		c.was, c.now = cfg, cfg
	}
	there := func(rel string) bool { return exists(filepath.Join(c.root, c.importedTo, filepath.FromSlash(rel))) }
	var before []string // the copies that are there before this call
	for _, rel := range c.logged.Files {
		if there(rel) {
			before = append(before, rel)
		}
	}
	undone := c.imported.Undo()
	if c.kept { // the import was kept: what this call took out is taken out of the log
		var gone []string
		for _, rel := range before {
			if !there(rel) {
				gone = append(gone, rel)
			}
		}
		if len(gone) > 0 {
			took := *c
			took.resumes, took.id = false, ""
			took.Title = "Take back the import into " + c.importedTo
			took.logged = Activity{Do: "undo", Undoes: c.id, Package: c.importedTo, Files: gone, Deleted: true}
			a.logChange(&took, link.Report{}, undone != nil)
		}
		c.kept = undone != nil
	}
	if undone != nil {
		return fmt.Errorf("not every copy was taken out of the package: %w", undone)
	}
	c.imported = nil
	c.note.end(a.Paths.Home)
	c.note = nil
	return nil
}
