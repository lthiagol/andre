package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// ErrNoUndo is the refusal to undo an entry of the log. The error says why, in words for people.
var ErrNoUndo = errors.New("cannot undo")

// CanUndo says why Undo cannot put back x, or "" when it may try. list is the log, the newest first.
// It reads nothing but its arguments, so that the interface can ask it too.
//
// The rule: x waits while a newer entry of the same repo touches what x touches. That entry is undone
// first. Its own reason is baseReason, which does not look at the entries newer than it.
func (a App) CanUndo(x Activity, list []Activity) string {
	if reason := baseReason(x, list); reason != "" {
		return reason
	}
	mine := touchesOf(x)
	for _, y := range newer(x, list) {
		if y.Repo != x.Repo || !counts(y, x, list) || !intersects(touches(y, list), mine) {
			continue
		}
		if w, ok := entry(y.Undoes, list); y.Do == "undo" && y.Partial && ok && baseReason(w, list) == "" {
			return fmt.Sprintf("the undo of %q was stopped: undo that again first", w.Title)
		}
		if baseReason(y, list) == "" {
			return fmt.Sprintf("%q came after it: undo that first", y.Title)
		}
		return fmt.Sprintf("%q came after it, and that cannot be undone: %s", y.Title, baseReason(y, list))
	}
	return ""
}

// baseReason is why x cannot be undone, whatever the entries after it.
func baseReason(x Activity, list []Activity) string {
	switch {
	case x.Partial:
		return "it was not finished, so its facts are not whole"
	case x.Rest:
		return "it finished a change that was stopped before"
	case x.Do == "sync":
		return "a sync is in git: use git revert in the repo"
	case x.Do == "init":
		return "run andre init again for another repo"
	case x.Do == "skill":
		return "remove the file: " + strings.Join(x.Files, " ")
	case x.Do == "undo":
		return "make the change again instead"
	case len(x.Imported) > 0:
		return "it ended a stopped import: take the files out instead"
	case x.Do == "move" && len(x.Had) > 0:
		return fmt.Sprintf("%s had %s already, so the move cannot be told apart from it", x.To, x.Had[0])
	case x.Do == "move" && len(x.Files) == 0:
		return "the move put no file in " + x.To
	case x.Do == "move" && linksOther(x):
		return fmt.Sprintf("the move also made links in %s: that is not undone yet", x.To)
	case x.Do == "take-out" && x.Deleted:
		return "its files were deleted, so they are not in the trash"
	}
	if y, ok := undoneBy(x, list); ok {
		return "it was undone on " + y.Time.Format("2006-01-02")
	}
	return ""
}

// linksOther says whether a move made links of files that it did not move, in the package it went to.
func linksOther(x Activity) bool {
	for _, st := range x.Steps {
		if st.Package == x.To && !slices.Contains(x.Files, st.Rel) {
			return true
		}
	}
	return false
}

// newer is the entries of list that are newer than x. list is the log, the newest first.
func newer(x Activity, list []Activity) []Activity {
	if i := slices.IndexFunc(list, func(y Activity) bool { return y.ID == x.ID }); i >= 0 {
		return list[:i]
	}
	return nil
}

// entry is the entry of list with that ID.
func entry(id string, list []Activity) (Activity, bool) {
	i := slices.IndexFunc(list, func(y Activity) bool { return y.ID == id })
	if i < 0 {
		return Activity{}, false
	}
	return list[i], true
}

// undoneBy is the whole undo of x in the log, when there is one.
func undoneBy(x Activity, list []Activity) (Activity, bool) {
	i := slices.IndexFunc(list, func(y Activity) bool { return y.Do == "undo" && y.Undoes == x.ID && !y.Partial })
	if i < 0 {
		return Activity{}, false
	}
	return list[i], true
}

// counts says whether the newer entry y can keep x from being undone. An entry that was undone does
// not, nor a whole undo (the pair cancels out), nor a partial undo of x itself, nor a partial undo of
// an entry that has a whole undo in the list.
func counts(y, x Activity, list []Activity) bool {
	if _, ok := undoneBy(y, list); ok {
		return false
	}
	if y.Do != "undo" {
		return true
	}
	if !y.Partial || y.Undoes == x.ID {
		return false
	}
	_, whole := undoneBy(Activity{ID: y.Undoes}, list)
	return !whole
}

// touches is what the entry y of list changes, by name, for CanUndo. A partial undo changes what the
// entry that it puts back changes.
func touches(y Activity, list []Activity) map[string]bool {
	if y.Do == "undo" && y.Partial {
		if i := slices.IndexFunc(list, func(w Activity) bool { return w.ID == y.Undoes }); i >= 0 {
			return touchesOf(list[i])
		}
	}
	return touchesOf(y)
}

// touchesOf is what x changes: "package NAME" for a package, "profile NAME" for a profile, "config.yml"
// for config.yml and "andre.yml" for the profiles file. A package is named in lower case: a disk can
// have one folder under two spellings. The packages and includes of a profile edit are not in it: the
// andre.yml part is, coarse on purpose.
func touchesOf(x Activity) map[string]bool {
	out := map[string]bool{}
	switch x.Do {
	case "sync", "init", "skill":
		return out
	}
	pkg := func(name string) {
		if name != "" {
			out["package "+strings.ToLower(name)] = true
		}
	}
	profile := func(name string) {
		if name != "" {
			out["profile "+name] = true
		}
	}
	pkg(x.Package)
	pkg(x.To)
	if x.Local != nil {
		pkg(x.Local.Base)
	}
	for _, st := range x.Steps {
		pkg(st.Package)
		pkg(st.WasPackage)
	}
	for _, im := range x.Imported {
		pkg(im.Package)
	}
	if x.Before.Profile != x.After.Profile {
		profile(x.Before.Profile)
		profile(x.After.Profile)
	}
	for _, name := range onlyIn(x.Before.Extras, x.After.Extras) {
		pkg(name)
	}
	if !sameChosen(x.Before, x.After) {
		out["config.yml"] = true
	}
	for _, p := range []*ProfileEdit{x.ProfileBefore, x.ProfileAfter} {
		if p != nil {
			profile(p.Name)
		}
	}
	if x.Do == "save-profile" || x.Do == "delete-profile" || len(x.Lists) > 0 || len(x.Places) > 0 || x.Joined != "" {
		out["andre.yml"] = true
	}
	return out
}

// onlyIn is the names that are in one of a and b, but not in both.
func onlyIn(a, b []string) []string {
	return append(without(a, b), without(b, a)...)
}

// intersects says whether a and b have a name in common.
func intersects(a, b map[string]bool) bool {
	for k := range a {
		if b[k] {
			return true
		}
	}
	return false
}

// Undo plans the opposite of the entry id of the activity log, as a change for the review: Apply
// carries it out like any other. What cannot be put back is refused with ErrNoUndo, all of it or
// nothing: an undo that would put back only a part of the entry is not planned.
func (a App) Undo(s *Snapshot, id string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	list, _, err := a.Activities()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(list, func(x Activity) bool { return x.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("%w: there is no change %s in the log", ErrNoUndo, id)
	}
	x := list[i]
	if reason := a.CanUndo(x, list); reason != "" {
		return nil, fmt.Errorf("%w: %s", ErrNoUndo, reason)
	}
	if x.Repo != s.Repo.Root {
		return nil, fmt.Errorf("%w: it was made in the repo %s, not in this one", ErrNoUndo, x.Repo)
	}
	// A part is put back already only when a killed undo of x left it so: nothing else may be.
	killed := a.undoKilled(x, list)
	changed := !sameChosen(x.Before, x.After)
	if changed {
		now := choiceOf(s.Config)
		if !sameChosen(now, x.After) && !(killed && sameChosen(now, x.Before)) {
			return nil, fmt.Errorf("%w: config.yml was changed since, not by andre: change it by hand", ErrNoUndo)
		}
		// What the undo brings back itself, a renamed package or profile, is not in the repo yet.
		brought := func(name string) bool {
			return name == x.Package || x.ProfileBefore != nil && name == x.ProfileBefore.Name
		}
		if p := x.Before.Profile; p != "" && p != now.Profile && !hasProfile(s, p) && !brought(p) {
			return nil, fmt.Errorf("%w: profile %s is not in the repo now", ErrNoUndo, p)
		}
		for _, name := range without(x.Before.Extras, now.Extras) {
			if s.pkg(name) == nil && !brought(name) {
				return nil, fmt.Errorf("%w: %s is not in the repo now", ErrNoUndo, name)
			}
		}
	}

	var c *Change
	switch x.Do {
	case "links":
		c, err = a.undoLinks(s, x)
	case "rename":
		c, err = a.undoRename(s, x, killed)
	case "move":
		c, err = a.undoMove(s, x, killed)
	case "new-package":
		c, err = a.undoNewPackage(s, x, killed)
	case "delete":
		c, err = a.undoDelete(s, x, killed)
	case "take-out":
		c, err = a.undoTakeOut(s, x, killed)
	case "import":
		c, err = a.undoImport(s, x, killed)
	case "local":
		c, err = a.undoLocal(s, x, killed)
	case "save-profile", "delete-profile":
		c, err = a.undoProfile(s, x, killed)
	default:
		return nil, fmt.Errorf("the undo of %s is not made yet", x.Do)
	}
	if err != nil {
		return nil, refusal(err)
	}
	if changed {
		now := s.Config
		now.Profile, now.Extras = x.Before.Profile, x.Before.Extras
		a.setConfig(c, now)
	}
	c.Title = "Undo: " + x.Title
	c.logged = Activity{Do: "undo", Undoes: x.ID}
	c.undoes = x.ID
	c.looks, c.yml = a.looksOf(s, x), s.Repo.Raw()
	return c, nil
}

// refusal makes an error of a planner the refusal of an undo, with its reason. An I/O error is no
// refusal, and stays as it is.
func refusal(err error) error {
	var path *fs.PathError
	if err == nil || errors.Is(err, ErrNoUndo) || errors.As(err, &path) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrNoUndo, err)
}

// undoKilled says whether a killed undo of x left its change put back in part: the newest undo of x
// in the log is Partial, or the note of a change that was running is an undo of x.
func (a App) undoKilled(x Activity, list []Activity) bool {
	for _, y := range list {
		if y.Do == "undo" && y.Undoes == x.ID {
			return y.Partial
		}
	}
	return a.unfinishedUndoes(x.ID)
}

// sameChosen says whether two profiles and their extras are the same.
func sameChosen(x, y Choice) bool {
	return x.Profile == y.Profile && slices.Equal(x.Extras, y.Extras)
}

// kindOf is the kind of a step, by its name in the log.
func kindOf(name string) (link.Kind, bool) {
	for k := link.KindLink; k <= link.KindGiveBack; k++ {
		if k.String() == name {
			return k, true
		}
	}
	return 0, false
}

// logOnly is the change of an undo that finds nothing to do: everything is put back already, by a kill
// after its last step, or it never had a link to change. Nothing is done, and the entry of the undo
// goes in the log.
func (a App) logOnly(s *Snapshot) *Change {
	nothing := part{name: "the log", do: func(*job) error { return nil }, undo: func(*job) error { return nil }}
	return &Change{Plan: &link.Plan{}, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root, parts: []part{nothing}}
}

// undoLinks plans each link of x the other way, as link.PlanBack does. The links are a part of their
// own, so a kill in them leaves the note of the undo. When there is nothing to do, only the entry goes
// in the log.
func (a App) undoLinks(s *Snapshot, x Activity) (*Change, error) {
	backs, notes, err := a.backsOf(x, func(ActivityStep) bool { return true })
	if err != nil {
		return nil, err
	}
	plan, err := link.PlanBack(a.Paths.Home, s.Repo.PackagesDir, backs)
	if err != nil {
		return nil, err
	}
	if plan.Empty() {
		c := a.logOnly(s)
		c.Notes = notes
		return c, nil
	}
	secrets, err := liveSecrets(plan)
	if err != nil {
		return nil, err
	}
	for _, rel := range plan.Dead {
		notes = append(notes, fmt.Sprintf("%s leads nowhere now, so only its link goes", a.Paths.Short(filepath.Join(a.Paths.Home, filepath.FromSlash(rel)))))
	}
	c := &Change{Plan: plan, Notes: notes, secrets: secrets, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root}
	c.parts = []part{a.linksPart(func() (*link.Plan, error) { return c.Plan, nil })} // with the answers given to the review
	return c, nil
}

// backsOf is what puts back the steps of x that keep says. A folder that a step made stays, since its
// files are the same and it is not andre's to take apart: that is a note.
func (a App) backsOf(x Activity, keep func(ActivityStep) bool) (backs []link.Back, notes []string, err error) {
	saved := func(path string) string {
		if i := slices.IndexFunc(x.Saved, func(sv link.Saved) bool { return sv.Path == path }); i >= 0 && path != "" {
			return x.Saved[i].Copy
		}
		return ""
	}
	for _, st := range x.Steps {
		if !keep(st) {
			continue
		}
		kind, ok := kindOf(st.Kind)
		if !ok {
			return nil, nil, fmt.Errorf("the step %q of the log is not known", st.Kind)
		}
		if st.Folder {
			notes = append(notes, fmt.Sprintf("%s stays a real folder; its files are the same", a.Paths.Short(st.Target)))
			continue
		}
		backs = append(backs, link.Back{Kind: kind, Package: st.Package, Rel: st.Rel, Source: st.Source, Target: st.Target,
			WasLink: st.WasLink, Saved: saved(st.Target), SavedSource: saved(st.Source)})
	}
	return backs, notes, nil
}

// undoRename renames the package back. Once the last step of a killed undo is done, only the entry
// is left to log.
func (a App) undoRename(s *Snapshot, x Activity, killed bool) (*Change, error) {
	to, from := s.pkg(x.To) != nil, s.pkg(x.Package) != nil
	switch {
	case !to && from && killed:
		return a.logOnly(s), nil
	case !to:
		return nil, fmt.Errorf("%w: %s is not in the repo now", ErrNoUndo, x.To)
	case from && !killed:
		return nil, fmt.Errorf("%w: %s is in the repo again", ErrNoUndo, x.Package)
	}
	// A profile that lists the new name, and did not when the package was renamed, would have it renamed too.
	for _, p := range s.Repo.Profiles {
		if slices.Contains(p.Packages, x.To) && !slices.Contains(x.Lists, p.Name) {
			return nil, fmt.Errorf("%w: profile %s lists %s too: rename it by hand", ErrNoUndo, p.Name, x.To)
		}
	}
	return a.RenamePackage(s, x.To, x.Package)
}

// undoMove moves the files back. A package that the move emptied is gone from the repo: the files
// make it again, as a move into a new package does. The moves that baseReason refuses are not here.
func (a App) undoMove(s *Snapshot, x Activity, killed bool) (*Change, error) {
	back := true
	for _, rel := range x.Files {
		back = back && s.hasFile(x.Package, rel) && !s.hasFile(x.To, rel)
	}
	if killed && back {
		return a.logOnly(s), nil
	}
	if !killed {
		for _, rel := range x.Files {
			if !s.hasFile(x.To, rel) {
				return nil, fmt.Errorf("%w: %s is not in %s now", ErrNoUndo, rel, x.To)
			}
		}
	}
	if s.pkg(x.Package) == nil {
		s = s.withFiles(x.Package, nil)
	}
	return a.MoveFiles(s, x.To, x.Package, x.Files)
}

// hasFile says whether the package pkg has the file rel.
func (s *Snapshot) hasFile(pkg, rel string) bool {
	p := s.pkg(pkg)
	return p != nil && slices.ContainsFunc(p.Files, func(f link.File) bool { return f.Rel == rel })
}

// notListed refuses to take a package away while a profile lists it, but for the profile that the undo
// takes it out of: other machines would miss it.
func (s *Snapshot) notListed(pkg, but string) error {
	for _, p := range s.Repo.Profiles {
		if p.Name != but && slices.Contains(p.Packages, pkg) {
			return fmt.Errorf("%w: profile %s lists %s now: take it out there first", ErrNoUndo, p.Name, pkg)
		}
	}
	return nil
}

// undoNewPackage deletes the package again, while it is still empty. A file that is ignored counts too.
func (a App) undoNewPackage(s *Snapshot, x Activity, killed bool) (*Change, error) {
	if err := s.notListed(x.Package, ""); err != nil {
		return nil, err
	}
	p := s.pkg(x.Package)
	switch {
	case p == nil && killed:
		return a.logOnly(s), nil
	case p == nil:
		return nil, fmt.Errorf("%w: %s is not in the repo now", ErrNoUndo, x.Package)
	case len(p.Files) > 0:
		return nil, fmt.Errorf("%w: it has files now: delete it instead", ErrNoUndo)
	}
	entries, err := os.ReadDir(filepath.Join(s.Repo.PackagesDir, x.Package))
	if err != nil {
		return nil, err
	}
	if len(entries) > 0 {
		return nil, fmt.Errorf("%w: it has files now: delete it instead", ErrNoUndo)
	}
	return a.DeletePackage(s, x.Package)
}

// undoProfile puts a profile back as the entry has it before. The profile must be as the entry left
// it, or as a killed undo left it, which is then put back already. The parts are andre.yml, then
// config.yml, as in SaveProfile.
func (a App) undoProfile(s *Snapshot, x Activity, killed bool) (*Change, error) {
	nothing := func(*repo.Edit) error { return nil }
	var ops func(e *repo.Edit) error
	var old, name string     // the profile now, and the one it goes back to: "" when there is no check
	var label, target string // the name of the profile now, and after the undo: "" for a new one
	var line string          // what andre.yml does, for the review
	switch x.Do {
	case "save-profile":
		now, before := x.ProfileAfter, x.ProfileBefore
		if now == nil {
			return nil, fmt.Errorf("%w: the log does not say what the profile was", ErrNoUndo)
		}
		old, label = now.Name, now.Name
		switch {
		case isProfile(s, now) && before == nil:
			if s.Config.Profile == now.Name {
				return nil, fmt.Errorf("%w: profile %s is active on this machine: use another profile or unstow it first", ErrNoUndo, now.Name)
			}
			for _, p := range s.Repo.Profiles {
				if p.Name != now.Name && slices.Contains(p.Includes, now.Name) {
					return nil, fmt.Errorf("%w: profile %s is included by %s: take it out there first", ErrNoUndo, now.Name, p.Name)
				}
			}
			ops, line = func(e *repo.Edit) error { return e.DeleteProfile(now.Name) }, "profile "+now.Name+" leaves"
		case isProfile(s, now):
			if before.Name != now.Name && hasProfile(s, before.Name) {
				return nil, fmt.Errorf("%w: profile %s is in the repo again", ErrNoUndo, before.Name)
			}
			name, target = before.Name, before.Name
			ops = func(e *repo.Edit) error {
				if before.Name != now.Name {
					if err := e.RenameProfile(now.Name, before.Name); err != nil {
						return err
					}
				}
				if err := e.SetIncludes(before.Name, before.Includes); err != nil {
					return err
				}
				return e.SetPackages(before.Name, before.Packages)
			}
			line = profileChange(*now, *before)
		case killed && before == nil && !hasProfile(s, now.Name):
			ops, line = nothing, "profile "+now.Name+" leaves" // a killed undo has done this already
		case killed && before != nil && isProfile(s, before):
			target = before.Name
			ops, line = nothing, profileChange(*before, *before) // a killed undo has done this already
		default:
			return nil, fmt.Errorf("%w: %s was changed since, not by andre: change it by hand", ErrNoUndo, repo.File)
		}
	case "delete-profile":
		before := x.ProfileBefore
		if before == nil {
			return nil, fmt.Errorf("%w: the log does not say what the profile was", ErrNoUndo)
		}
		label, target = before.Name, before.Name
		switch {
		case killed && isProfile(s, before):
			ops, line = nothing, profileChange(*before, *before) // a killed undo has done this already
		case hasProfile(s, before.Name):
			return nil, fmt.Errorf("%w: %s was changed since, not by andre: change it by hand", ErrNoUndo, repo.File)
		default:
			name, line = before.Name, "profile "+before.Name+" comes back"
			ops = func(e *repo.Edit) error {
				if err := e.AddProfile(before.Name); err != nil {
					return err
				}
				if err := e.SetIncludes(before.Name, before.Includes); err != nil {
					return err
				}
				return e.SetPackages(before.Name, before.Packages)
			}
		}
	}
	e := s.Repo.Edit()
	if err := ops(e); err != nil {
		return nil, err
	}
	after, err := e.Preview()
	if err != nil {
		return nil, err
	}
	if name != "" {
		if err := s.newProfileClash(after, old, name); err != nil {
			return nil, err
		}
	}
	c := &Change{Plan: &link.Plan{}, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root}
	c.Repo = []string{fmt.Sprintf("%s: %s", repo.File, line)}
	c.Notes = s.profileNotes(after, label, target)
	c.parts = []part{listsPart(s, ops)}
	return c, nil
}

// profileChange says what a change of a profile does to andre.yml, for the review: its name, and the
// packages and includes that leave, or come back.
func profileChange(was, will ProfileEdit) string {
	text := "profile " + was.Name
	if was.Name != will.Name {
		text = fmt.Sprintf("profile %s becomes %s", was.Name, will.Name)
	}
	var parts []string
	for _, n := range without(was.Packages, will.Packages) {
		parts = append(parts, n+" leaves")
	}
	for _, n := range without(will.Packages, was.Packages) {
		parts = append(parts, n+" comes back")
	}
	for _, n := range without(was.Includes, will.Includes) {
		parts = append(parts, "include "+n+" leaves")
	}
	for _, n := range without(will.Includes, was.Includes) {
		parts = append(parts, "include "+n+" comes back")
	}
	if len(parts) == 0 {
		if was.Name == will.Name {
			text += " is as it was"
		}
		return text
	}
	return text + ": " + strings.Join(parts, ", ")
}

// profileNotes says what a change of a profile means on this machine: the packages that the active
// profile must link or unlink, whichever profile changed, and the ones that come back but are not in
// the repo. label is the profile now, and target the one after the change; "" is none.
func (s *Snapshot) profileNotes(after *repo.Repo, label, target string) []string {
	var out []string
	if active := s.Config.Profile; active != "" {
		now := active
		if active == label && target != "" {
			now = target // the active profile was renamed
		}
		if moved := onlyIn(profileNames(s.Repo, active), profileNames(after, now)); len(moved) > 0 {
			out = append(out, "stow to link or unlink what changed: "+list(moved))
		}
	}
	if target != "" {
		for _, n := range without(profileNames(after, target), profileNames(s.Repo, label)) {
			if s.pkg(n) == nil {
				out = append(out, n+" is not in the repo now")
			}
		}
	}
	return out
}

// profileNames are the packages that the profile name of r has, its includes too; none when there is
// no such profile.
func profileNames(r *repo.Repo, name string) []string {
	entries, _ := r.Resolve(name)
	return names(entries)
}

// isProfile says whether andre.yml has the profile e says: its name, includes and packages.
func isProfile(s *Snapshot, e *ProfileEdit) bool {
	p, ok := s.Repo.Profile(e.Name)
	return ok && sameEdit(&ProfileEdit{Name: p.Name, Includes: p.Includes, Packages: p.Packages}, e)
}

// hasProfile says whether andre.yml has a profile of that name.
func hasProfile(s *Snapshot, name string) bool {
	_, ok := s.Repo.Profile(name)
	return ok
}

// setConfig makes c save config.yml as now says. Its part goes before the links, as in the other
// changes, and last when there are no links. A change of links alone saves the config after them.
// The note of what is saved stays the first line of the notes.
func (a App) setConfig(c *Change, now machine.Config) {
	was := len(c.Saves())
	c.now = now
	c.Notes = append(c.Saves(), c.Notes[min(was, len(c.Notes)):]...)
	has := slices.IndexFunc(c.parts, func(p part) bool { return p.name == "config.yml" })
	switch {
	case !c.saves() && has >= 0:
		c.parts = slices.Delete(c.parts, has, has+1)
	case c.saves() && has < 0 && len(c.parts) > 0:
		at := len(c.parts)
		for i, p := range c.parts {
			if p.name == "the links" {
				at = i // the last links part: the config is saved before it
			}
		}
		c.parts = slices.Insert(c.parts, at, a.configPart())
	}
}

// looksOf are the paths that an undo of x names besides its plan: its backup copies, its trash and
// the files of its packages, so that the ID of the undo changes when one of them does. A rename has
// no list of files, so every path under its package folder counts.
func (a App) looksOf(s *Snapshot, x Activity) []string {
	var out []string
	for _, sv := range x.Saved {
		out = append(out, sv.Copy)
	}
	if x.Trash != "" {
		out = append(out, x.Trash)
		switch x.Do {
		case "delete":
			out = append(out, treePaths(x.Trash)...)
		case "take-out":
			for _, rel := range x.Files {
				out = append(out, filepath.Join(x.Trash, filepath.FromSlash(rel)))
			}
		}
	}
	if x.Local != nil {
		out = append(out, filepath.Join(s.Repo.PackagesDir, x.Local.Base, filepath.FromSlash(x.Local.Shared)))
	}
	for _, pkg := range []string{x.Package, x.To} {
		if pkg == "" {
			continue
		}
		dir := filepath.Join(s.Repo.PackagesDir, pkg)
		out = append(out, dir)
		for _, rel := range x.Files {
			out = append(out, filepath.Join(dir, filepath.FromSlash(rel)))
		}
		if x.Do == "rename" && pkg == x.To {
			out = append(out, treePaths(dir)...)
		}
	}
	return out
}

// treePaths is every path under dir, the folders too and the nested ones. What cannot be read is left out.
func treePaths(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && path != dir {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// stateOf is what is at path on disk now, for the ID of a change: its mode, size, time and inode.
func stateOf(path string) string {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Sprintf("%q gone", path)
	}
	var ino uint64
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		ino = uint64(st.Ino)
	}
	return fmt.Sprintf("%q %v %d %d %d", path, fi.Mode(), fi.Size(), fi.ModTime().UnixNano(), ino)
}
