package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// Change is a planned action: show it, answer its conflicts, apply it.
type Change struct {
	Title string
	Plan  *link.Plan
	Notes []string // for people: what changes in config.yml, and what the plan leaves out

	// Repo says, for people, what applying changes in the repo itself; nil when only links change.
	Repo []string
	// LocalFile is the file of this machine that andre local makes, for the user to fill in; "" otherwise.
	LocalFile string
	// Trash is where Apply put what left the repo, "" when nothing did.
	Trash string
	// SecretsOK is the separate yes to KeepMine for the files that SecretFor names.
	SecretsOK bool

	was, now machine.Config
	root     string            // the packages folder of the repo
	repo     string            // the repo itself
	parts    []part            // the steps of a change to the repo, in order; nil when only links change
	tidy     []string          // package folders in which a killed run of parts can have left half a copy
	secrets  map[string]string // by Rel: why the live file of a conflict may be a secret
	imported *importer.Result  // what UndoImport takes out again
	note     *importNote       // says so on disk while the review is open; nil when there is none

	importedTo   string   // the package of the import
	importedRels []string // all of its files, also the ones that were there already
	kept         bool     // an import that was kept without a review: UndoImport takes it back in the log

	logged  Activity // what the activity log says: its structured facts, set where the change is planned
	partial bool     // applyParts could not put back a part that it had done
	id      string   // of its entry in the activity log, once it is noted as unfinished; "" before
	resumes bool     // a note of a stopped rename, move or import was there: this change is the rest of it
	undoes  string   // an undo: the ID of the entry that it puts back
	looks   []string // the paths its ID is of besides the plan: what it reads or writes on disk, see ID
	yml     []byte   // andre.yml as the plan read it, for the ID: a stat does not see each edit of it
	// choiceFree: the change does not use the profile and the extras (a new package, a profile): Apply
	// takes them as config.yml has them under the lock, and logs those.
	choiceFree bool
	// follows is the old and the new name of a profile: a choiceFree change that renames it makes
	// config.yml follow, when that uses the profile under the lock.
	follows [2]string
	// refuse is checked under the lock, on config.yml as it is then: an error refuses the change.
	refuse func(cfg machine.Config) error
}

// Empty reports whether applying would do nothing: no links or repo to change and no config to save.
func (c *Change) Empty() bool { return c.Plan.Empty() && !c.saves() && len(c.parts) == 0 }

func (c *Change) saves() bool { return !sameChoice(c.was, c.now) }

// ID is the short id that --plan takes: the same for the same change, so that a plan that was shown
// is applied only while nothing has changed. It is of what the change says (Title, Repo, Notes, the
// plan, the profile and extras before and after), of its entry when it is an undo, and of looks: the
// paths on disk that it reads or writes, by stateOf, and the text of andre.yml. stateOf is mode, size, time and inode, not the
// content of a file: an edit that keeps all four is not seen. A change with parts and no looks (an
// import, which has its own id later) has no id yet, so it is "".
func (c *Change) ID() string {
	if len(c.parts) > 0 && c.undoes == "" && len(c.looks) == 0 {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "%q\n%q\n%q\n", c.Title, c.repo, c.root)
	for _, cfg := range []machine.Config{c.was, c.now} {
		fmt.Fprintf(h, "%q\n%q\n%q\n", cfg.Repo, cfg.Profile, cfg.Extras)
	}
	fmt.Fprintf(h, "%d\n", len(c.Plan.Conflicts))
	for _, x := range c.Plan.Conflicts {
		fmt.Fprintf(h, "%q\n", c.secrets[x.File.Rel])
	}
	fmt.Fprintf(h, "%q\n", c.Notes) // a warning that was not shown is another plan
	fmt.Fprintln(h, c.Plan.Fingerprint())
	fmt.Fprintf(h, "%q\n%q\n", c.undoes, c.Repo)
	for _, p := range []*ProfileEdit{c.logged.ProfileBefore, c.logged.ProfileAfter} {
		if p != nil { // all of it, also what Repo sums up
			fmt.Fprintf(h, "%q\n", *p)
		}
	}
	fmt.Fprintf(h, "%q\n", c.yml)
	for _, p := range c.looks {
		fmt.Fprintln(h, stateOf(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// sameChoice compares what an action can change, and the repo that it was planned for.
func sameChoice(a, b machine.Config) bool {
	return a.Repo == b.Repo && a.Profile == b.Profile && slices.Equal(a.Extras, b.Extras)
}

// Use makes a profile the active one: its packages and the extras are linked, all others go.
func (a App) Use(s *Snapshot, profile string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	if _, ok := s.Repo.Profile(profile); !ok {
		return nil, s.brokenProfile(fmt.Errorf("%w: %q", repo.ErrNoProfile, profile))
	}
	return a.bringIn(s, "Use "+profile, profile)
}

// StowAll brings the machine in line with its profile and extras. Without a profile it only links
// the extras: nobody said yet that the other packages must go.
func (a App) StowAll(s *Snapshot) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.Config.Profile == "" && len(s.Config.Extras) == 0 {
		return nil, errors.New("this machine has no profile and no extras: " + s.chooseProfile())
	}
	title := "Stow the extras"
	if s.Config.Profile != "" {
		title = "Stow " + s.Config.Profile
	}
	return a.bringIn(s, title, s.Config.Profile)
}

func (a App) bringIn(s *Snapshot, title, profile string) (*Change, error) {
	now := s.Config
	now.Profile = profile
	var entries []repo.Entry
	if profile != "" {
		var err error
		if entries, err = s.Repo.Resolve(profile); err != nil {
			return nil, s.brokenProfile(err)
		}
	}
	// A profile whose packages are all gone is a repo on the wrong branch: refuse, rather than unlink all.
	if len(entries) > 0 && !slices.ContainsFunc(entries, func(e repo.Entry) bool { return !e.Missing }) {
		return nil, fmt.Errorf("none of the packages of profile %s are in the repo: fix %s, or bring the folders back", profile, repo.File)
	}
	now.Extras = without(s.Config.Extras, names(entries))
	var want, notes []string
	all := s.withExtras(entries, now.Extras)
	for _, e := range all {
		if e.Missing {
			what := "the package " + e.Package + " of profile " + e.From
			if e.From == Extra {
				what = "the extra " + e.Package
			}
			// Bash for bash on a Mac, or a link to it: its links work, and would go as left over.
			if fi, err := os.Stat(filepath.Join(s.Repo.PackagesDir, e.Package)); err == nil && fi.IsDir() {
				return nil, fmt.Errorf("%s is in the repo under another name, or as a link: list it by the name of its folder first", what)
			}
			notes = append(notes, what+" is not in the repo: skipped")
			continue
		}
		want = append(want, e.Package)
	}
	if found := s.clashes(want); len(found) > 0 {
		return nil, found[0].err(originIn(all))
	}
	others := s.linkedExcept(want)
	if profile != "" {
		return a.change(s, title, link.Wish{Want: want, Drop: others}, now, notes...)
	}
	c, err := a.change(s, title, link.Wish{Want: want}, now, notes...)
	if err != nil {
		return nil, err
	}
	if left := s.staysLinked(others, c.Plan); len(left) > 0 {
		c.Notes = append(c.Notes, fmt.Sprintf(
			"linked, but not an extra, and left as it is: %s (andre stow <package> makes it an extra, andre unstow <package> removes its links)", list(left)))
	}
	return c, nil
}

// staysLinked lists the packages that keep a link when the plan runs: an extra can take the place
// of a file.
func (s *Snapshot) staysLinked(packages []string, plan *link.Plan) []string {
	return slices.DeleteFunc(packages, func(name string) bool {
		return !slices.ContainsFunc(s.pkg(name).Files, func(f link.File) bool {
			return (f.State == link.Linked || f.State == link.Folded) &&
				!slices.ContainsFunc(plan.Steps, func(st link.Step) bool { return st.Target == f.Target })
		})
	})
}

// Stow links packages. One outside the profile becomes an extra.
func (a App) Stow(s *Snapshot, packages ...string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	packages = unique(packages)
	if len(packages) == 0 {
		return nil, errors.New("stow: name a package")
	}
	if s.profileErr != nil {
		return nil, fmt.Errorf("the active profile is broken, fix that first: %w", s.brokenProfile(s.profileErr))
	}
	for _, name := range packages {
		if s.pkg(name) == nil {
			return nil, s.noPackage(name)
		}
	}
	origin := func(name string) string { return s.pkg(name).Here }
	for _, c := range s.clashes(unique(append(slices.Clone(packages), names(s.wanted)...))) {
		// clashes puts the package with the file first, so the named one can be on either side.
		if !slices.Contains(packages, c.a) {
			c.a, c.b = c.b, c.a
		}
		if !slices.Contains(packages, c.a) {
			continue
		}
		// Two packages of the profile may clash already: the one that is linked can stay.
		if slices.Contains(packages, c.b) || s.pkg(c.b).Linked > 0 || s.pkg(c.a).Here == "" {
			return nil, c.err(origin)
		}
	}
	now := s.Config
	now.Extras = slices.Clone(now.Extras)
	for _, name := range packages {
		if s.pkg(name).Here == "" {
			now.Extras = append(now.Extras, name)
		}
	}
	return a.change(s, "Stow "+strings.Join(packages, ", "), link.Wish{Want: packages}, now)
}

// Unstow removes the links of packages; with copyOut a real copy of each file stays. An extra
// is forgotten, also when the repo no longer has it.
func (a App) Unstow(s *Snapshot, copyOut bool, packages ...string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	packages = unique(packages)
	if len(packages) == 0 {
		return nil, errors.New("unstow: name a package")
	}
	var drop, notes []string
	for _, name := range packages {
		p := s.pkg(name)
		if p == nil {
			if !slices.Contains(s.Config.Extras, name) {
				return nil, s.noPackage(name)
			}
			continue
		}
		drop = append(drop, name)
		if p.Here != "" && p.Here != Extra {
			notes = append(notes, fmt.Sprintf("%s stays in profile %s: this machine will be out of sync", name, p.Here))
		}
	}
	now := s.Config
	now.Extras = without(now.Extras, packages)
	return a.change(s, "Unstow "+strings.Join(packages, ", "), link.Wish{Drop: drop, CopyOut: copyOut}, now, notes...)
}

// UnstowProfile leaves the machine without an active profile. Only the extras stay linked, so a
// profile that no longer resolves can be left too.
func (a App) UnstowProfile(s *Snapshot) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.Config.Profile == "" {
		return nil, errors.New("this machine has no active profile")
	}
	now := s.Config
	now.Profile = ""
	return a.change(s, "Unstow profile "+s.Config.Profile, link.Wish{Drop: s.linkedExcept(now.Extras)}, now)
}

// Apply carries out a change: the links first, then config.yml. Files skipped at a conflict do
// not stop the config: the machine then shows as out of sync, which is true.
func (a App) Apply(c *Change, onStep func(done, total int, s link.Step)) (_ link.Report, err error) {
	defer a.short(&err)
	if err := c.checkSecrets(); err != nil {
		return link.Report{}, err
	}
	if c.undoes != "" && !c.Plan.Ready() { // its parts would run first, and say that they were put back
		return link.Report{}, errors.New("the plan has a conflict without an answer (nothing was changed)")
	}
	unlock, err := a.lock(c.repo)
	if err != nil {
		return link.Report{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	defer unlock()
	cfg, err := machine.Load(a.Paths)
	if err != nil {
		return link.Report{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	if cfg.Repo != c.was.Repo || !c.choiceFree && !sameChoice(cfg, c.was) {
		return link.Report{}, fmt.Errorf("%s: %w (nothing was changed)", a.Paths.File(), link.ErrChanged)
	}
	if c.refuse != nil {
		if err := c.refuse(cfg); err != nil {
			return link.Report{}, err
		}
	}
	if c.choiceFree {
		c.was, c.now = cfg, cfg
		if c.follows[0] != "" && cfg.Profile == c.follows[0] {
			c.now.Profile = c.follows[1]
		}
	}
	pending := a.waitingNow(c.root)
	rep, err := a.applyHeld(c, onStep)
	if c.logged.Do == "links" {
		c.logged.Imported = endedImports(pending, a.waitingNow(c.root))
	}
	a.recordApply(c, rep, err)
	if len(c.parts) > 0 {
		a.dropUnfinished() // after the entry: a kill before it would lose the partial one
	}
	return rep, err
}

// applyHeld is Apply after the lock: the caller holds it.
func (a App) applyHeld(c *Change, onStep func(done, total int, s link.Step)) (link.Report, error) {
	if len(c.parts) > 0 {
		rep, err := a.applyParts(c, onStep)
		if err == nil {
			a.reviewed(c)
		}
		return rep, err
	}
	if c.Empty() { // nothing to link or save; its plan has no home, so link.Apply would refuse it
		a.reviewed(c)
		return link.Report{}, nil
	}
	rep, err := link.Apply(a.Paths.Home, c.Plan, a.linkOptions(c.repo, onStep))
	if err != nil {
		return rep, plainStop(err)
	}
	a.reviewed(c) // the home uses the files now
	if !c.saves() {
		return rep, nil
	}
	if err := a.saveChoice(c); err != nil {
		return rep, fmt.Errorf("the links are done, but the config is not saved: %w", err)
	}
	return rep, nil
}

// recordApply writes an Apply to the activity log: a change that was made, or that was made in
// part. Nothing that was put back is written. The caller holds the lock.
func (a App) recordApply(c *Change, rep link.Report, err error) {
	var done finished
	if errors.As(err, &done) { // the change is made; only a folder is left to remove by hand
		err = nil
	}
	partial := c.partial || len(rep.Done) > 0
	switch {
	case err == nil && c.Empty():
		return
	case err == nil:
		partial = false
	case !partial:
		return
	}
	a.logChange(c, rep, partial)
}

// facts is what the log says of c as it is planned: the entry, without what was done.
func (a App) facts(c *Change) Activity {
	x := c.logged
	x.ID, x.From, x.Time, x.Title, x.Repo = c.id, a.From, a.now(), c.Title, c.repo
	x.Before, x.After, x.Rest = choiceOf(c.was), choiceOf(c.now), c.resumes
	return x
}

// logChange writes the change c, which was made, or left partly done when partial is set.
func (a App) logChange(c *Change, rep link.Report, partial bool) {
	x := a.facts(c)
	if x.Do == "" {
		return
	}
	x.Partial = partial
	if cfg, err := machine.Load(a.Paths); err == nil { // what config.yml holds, also when it could not follow
		x.After = choiceOf(cfg)
	}
	x.Steps = nil
	for _, s := range rep.Done {
		step := ActivityStep{Kind: s.Kind.String(), Package: s.Package, Rel: s.Rel, Source: s.Source, Target: s.Target, WasLink: s.WasLink(), WasPackage: packageOf(c.root, s.Target, s.WasLink()), Folder: s.Folder()}
		for _, in := range s.Inside {
			step.Inside = append(step.Inside, in.Rel)
			if !in.Copy {
				step.Links = append(step.Links, FoundLink{in.Package, filepath.Join(a.Paths.Home, in.Rel)})
			}
		}
		x.Steps = append(x.Steps, step)
	}
	x.Saved, x.Backup, x.Trash = rep.Saved, rep.Backup, c.Trash
	a.record(x)
}

// packageOf is the package in the packages folder root that a link at target with the text dest leads to;
// "" when it leads elsewhere. The folder can be reached by a link, so the real paths count too.
func packageOf(root, target, dest string) string {
	if root == "" || dest == "" {
		return ""
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(realPath(target)), dest)
	}
	for _, dir := range []string{root, realFolder(root)} {
		for _, path := range []string{filepath.Clean(dest), realPath(dest)} {
			if rel, err := filepath.Rel(dir, path); err == nil && within(dir, path) {
				first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
				return first
			}
		}
	}
	return ""
}

// choiceOf is the profile and the extras of a config.
func choiceOf(cfg machine.Config) Choice {
	return Choice{Profile: cfg.Profile, Extras: cfg.Extras}
}

// linkOptions are the options of every link.Apply. repo is its root.
func (a App) linkOptions(repo string, onStep func(done, total int, s link.Step)) link.Options {
	return link.Options{State: a.Paths.State, Repo: repo, Now: a.now(), Context: a.Stop, OnStep: onStep}
}

// plainStop takes Go's own words out of the error of a stopped run.
func plainStop(err error) error {
	if !errors.Is(err, context.Canceled) {
		return err
	}
	return shortErr{err, strings.Replace(err.Error(), "stopped: "+context.Canceled.Error(), "stopped", 1)}
}

// CleanUp puts right what a killed run left in the home and the packages. It does nothing when
// there is nothing left. Load again after it.
func (a App) CleanUp() (_ link.Report, err error) {
	defer a.short(&err)
	if !link.Interrupted(a.Paths.State) {
		return link.Report{}, nil
	}
	unlock, err := a.lock("")
	if err != nil {
		return link.Report{}, err
	}
	defer unlock()
	return link.CleanUp(a.Paths.Home, link.Options{State: a.Paths.State, Now: a.now()})
}

// SetTheme saves the theme in config.yml.
func (a App) SetTheme(name string) error {
	unlock, err := a.lock("")
	if err != nil {
		return a.ShortErr(fmt.Errorf("the theme is not saved: %w", err))
	}
	defer unlock()
	cfg, err := machine.Load(a.Paths)
	if err == nil {
		cfg.Theme = name
		err = machine.Save(a.Paths, cfg)
	}
	if err != nil {
		return a.ShortErr(fmt.Errorf("the theme is not saved: %w", err))
	}
	return nil
}

func (a App) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a App) change(s *Snapshot, title string, w link.Wish, now machine.Config, notes ...string) (*Change, error) {
	return a.changeOf(s, s.scan, title, w, now, notes...)
}

// changeOf is change for a part of the scan, or for a newer one.
func (a App) changeOf(s *Snapshot, scan link.Result, title string, w link.Wish, now machine.Config, notes ...string) (*Change, error) {
	plan, err := link.NewPlan(a.Paths.Home, s.Repo.PackagesDir, scan, w)
	if err != nil {
		return nil, err
	}
	secrets, err := liveSecrets(plan)
	if err != nil {
		return nil, err
	}
	c := &Change{Title: title, Plan: plan, secrets: secrets, was: s.Config, now: now, root: s.Repo.PackagesDir, repo: s.Repo.Root, logged: Activity{Do: "links"}}
	c.Notes = append(c.Saves(), notes...)
	c.Notes = append(c.Notes, a.behindFolders(s, plan)...)
	c.Notes = append(c.Notes, a.otherRepos(plan)...)
	return c, nil
}

// otherRepos names the git repos in the home that lose files to the backup: whoever cloned one
// there may not expect links in it. The home and ~/.config can be a repo themselves.
func (a App) otherRepos(plan *link.Plan) []string {
	home := filepath.Clean(a.Paths.Home)
	repoOf := map[string]string{home: "", filepath.Join(home, ".config"): ""} // one look per folder
	var find func(dir string) string
	find = func(dir string) string {
		at, seen := repoOf[dir]
		switch {
		case seen:
			return at
		case exists(filepath.Join(dir, ".git")):
			at = dir
		case within(home, dir):
			at = find(filepath.Dir(dir))
		}
		repoOf[dir] = at
		return at
	}
	files, asked := map[string]int{}, map[string]bool{}
	for _, st := range plan.Steps {
		if st.Kind == link.KindBackUp {
			files[find(filepath.Dir(st.Target))]++
		}
	}
	for _, c := range plan.Conflicts {
		at := find(filepath.Dir(c.File.At))
		files[at]++
		asked[at] = true
	}
	delete(files, "")
	var out []string
	for _, at := range slices.Sorted(maps.Keys(files)) {
		text := fmt.Sprintf("%s is a git repo of its own: %d of its files ", a.Paths.Short(at), files[at])
		if files[at] == 1 {
			text += "becomes a link"
		} else {
			text += "become links"
		}
		if asked[at] {
			text += ", except what you skip"
		}
		out = append(out, text)
	}
	return out
}

// liveSecrets says, by Rel, why the live files that KeepMine would put in the repo may be secrets.
// It reads all of each file: the repo keeps for ever what goes in.
func liveSecrets(plan *link.Plan) (map[string]string, error) {
	out := map[string]string{}
	for _, x := range plan.Conflicts {
		if !x.CanKeepMine {
			continue
		}
		why, err := secretAt(context.Background(), x.File.Rel, x.File.Target)
		if err != nil {
			return nil, err
		}
		out[x.File.Rel] = why
	}
	return out, nil
}

// Saves says, for people, what applying changes in config.yml; nil when nothing.
func (c *Change) Saves() []string {
	var out []string
	if c.was.Profile != c.now.Profile {
		out = append(out, fmt.Sprintf("profile: %s → %s", orNone(c.was.Profile), orNone(c.now.Profile)))
	}
	for _, x := range without(c.now.Extras, c.was.Extras) {
		out = append(out, x+" becomes an extra")
	}
	for _, x := range without(c.was.Extras, c.now.Extras) {
		out = append(out, x+" is no longer an extra")
	}
	return out
}

// behindFolders explains the conflicts with a folder that is one link to another package: they go
// away when that package is stowed.
func (a App) behindFolders(s *Snapshot, plan *link.Plan) []string {
	var out []string
	for _, c := range plan.Conflicts {
		for _, f := range s.scan.Files {
			if f.State == link.Folded && !f.Foreign && f.At == c.File.At {
				out = append(out, fmt.Sprintf("%s is one link to the package %s: run andre stow %s first, which makes it a real folder",
					a.Paths.Short(f.At), f.Package, f.Package))
				break
			}
		}
	}
	return unique(out)
}

func (s *Snapshot) ready() error {
	if !s.SetUp {
		return fmt.Errorf("%w: run andre init first", machine.ErrNoConfig)
	}
	return nil
}

func (s *Snapshot) profileNames() []string {
	var out []string
	for _, p := range s.Repo.Profiles {
		out = append(out, p.Name)
	}
	return out
}

func (s *Snapshot) noPackage(name string) error {
	return fmt.Errorf("no package %q in %s (it has: %s)", name, s.Repo.PackagesDir, list(s.Repo.Packages))
}

// linkedExcept lists the packages with a link in the home that are not in keep.
func (s *Snapshot) linkedExcept(keep []string) []string {
	var out []string
	for _, p := range s.Packages {
		if p.Linked > 0 && !slices.Contains(keep, p.Name) {
			out = append(out, p.Name)
		}
	}
	return out
}

// without is all minus the names in drop, in the same order.
func without(all, drop []string) []string {
	return slices.DeleteFunc(slices.Clone(all), func(n string) bool { return slices.Contains(drop, n) })
}

// unique drops the repeats and keeps the order.
func unique(all []string) []string {
	var out []string
	for _, n := range all {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func orNone(name string) string {
	if name == "" {
		return "none"
	}
	return name
}
