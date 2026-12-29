package app

import (
	"fmt"
	"slices"
	"strings"

	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// ProfileEdit is a profile as the user is making it. Nothing is saved until SaveProfile.
type ProfileEdit struct {
	Name     string
	Includes []string
	Packages []string // its own, not the inherited ones
}

// CheckProfile says which packages a profile would lead to, and where each comes from. The error is
// an include that cannot be, or two packages with the same file; the entries come with the latter.
func (a App) CheckProfile(s *Snapshot, e ProfileEdit) (_ []repo.Entry, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	r := *s.Repo
	r.Profiles = slices.Clone(r.Profiles)
	p := repo.Profile{Name: e.Name, Includes: unique(e.Includes), Packages: unique(e.Packages)}
	if i := slices.IndexFunc(r.Profiles, func(q repo.Profile) bool { return q.Name == e.Name }); i >= 0 {
		r.Profiles[i] = p
	} else {
		r.Profiles = append(r.Profiles, p)
	}
	entries, err := r.Resolve(e.Name)
	if err != nil {
		return nil, fmt.Errorf("%w: take that include out", err)
	}
	if found := s.clashes(names(entries)); len(found) > 0 {
		return entries, found[0].err(originIn(entries))
	}
	return entries, s.newProfileClash(&r, e.Name, e.Name)
}

// newProfileClash is the first pair of packages with the same file that a profile has in after, and
// did not have before. The profiles that include the edited one count too, and the extras of this
// machine for its active profile. A pair that clashed already is no reason to refuse, or a profile
// could not be mended bit by bit. old and name are the edited profile, before and after.
func (s *Snapshot) newProfileClash(after *repo.Repo, old, name string) error {
	for _, p := range after.Profiles {
		was := p.Name
		if p.Name == name {
			was = old
		}
		entries, err := after.Resolve(p.Name)
		if err != nil {
			continue
		}
		before, _ := s.Repo.Resolve(was)
		if was != "" && was == s.Config.Profile {
			entries, before = s.withExtras(entries, s.Config.Extras), s.withExtras(before, s.Config.Extras)
		}
		found := newClashes(s.clashes(names(before)), s.clashes(names(entries)))
		if len(found) == 0 {
			continue
		}
		if err = found[0].err(originIn(entries)); p.Name != name {
			err = fmt.Errorf("profile %s: %w", p.Name, err)
		}
		return err
	}
	return nil
}

// SaveProfile writes a profile to andre.yml; old is its name until now, "" for a new one. It
// links nothing: that is a Stow. When the active profile gets another name, config.yml follows, or
// this machine would have a profile that is not there.
func (a App) SaveProfile(s *Snapshot, old string, e ProfileEdit) (err error) {
	defer a.short(&err)
	c, err := a.PlanSaveProfile(s, old, e)
	if err != nil {
		return err
	}
	if _, err = a.Apply(c, nil); err == nil {
		return nil
	}
	// What was put back is what a save leaves: nothing. The error keeps its own chain.
	for _, end := range []string{"(everything was put back)", "(nothing was changed)"} {
		if text, ok := strings.CutSuffix(err.Error(), end); ok {
			return shortErr{err, text + "(nothing was saved)"}
		}
	}
	return err
}

// PlanSaveProfile plans the save of a profile, as SaveProfile does it. An edit that changes nothing
// is an empty change.
func (a App) PlanSaveProfile(s *Snapshot, old string, e ProfileEdit) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	e.Includes, e.Packages = unique(e.Includes), unique(e.Packages)
	var was Profile
	if old != "" {
		i := slices.IndexFunc(s.Profiles, func(p Profile) bool { return p.Name == old })
		if i < 0 {
			return nil, fmt.Errorf("%w: %q (the repo has: %s)", repo.ErrNoProfile, old, list(s.profileNames()))
		}
		was = s.Profiles[i]
	}
	// A name that was listed already may stay: the package can be on another branch.
	for _, name := range without(e.Packages, was.Packages) {
		if s.pkg(name) == nil {
			return nil, s.noPackage(name)
		}
	}
	c := &Change{Title: "Save profile " + e.Name, Plan: &link.Plan{}, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root}
	var prev *ProfileEdit
	if old != "" {
		prev = &ProfileEdit{Name: was.Name, Includes: was.Includes, Packages: was.Packages}
	}
	next := ProfileEdit{Name: e.Name, Includes: e.Includes, Packages: e.Packages}
	if prev != nil && sameEdit(prev, &next) {
		return c, nil
	}
	ops := func(edit *repo.Edit) error {
		var err error
		if old == "" {
			err = edit.AddProfile(e.Name)
		} else {
			err = edit.RenameProfile(old, e.Name)
		}
		if err == nil {
			err = edit.SetIncludes(e.Name, e.Includes)
		}
		if err == nil {
			err = edit.SetPackages(e.Name, e.Packages)
		}
		return err
	}
	edit := s.Repo.Edit()
	if err := ops(edit); err != nil {
		return nil, err
	}
	after, err := edit.Preview()
	if err != nil {
		return nil, err
	}
	clash := func(cfg machine.Config) error {
		now := *s
		now.Config = cfg
		if err := now.newProfileClash(after, old, e.Name); err != nil {
			return fmt.Errorf("%w (nothing was saved)", err)
		}
		return nil
	}
	if err := clash(s.Config); err != nil {
		return nil, err
	}

	c.choiceFree, c.refuse = true, clash // another andre may have added an extra since
	c.logged = Activity{Do: "save-profile", ProfileBefore: prev, ProfileAfter: &next}
	c.Repo = profileLines(prev, next)
	c.parts = []part{listsPart(s, ops)}
	if old != "" && old != e.Name { // config.yml follows when it uses the profile, as it is under the lock
		if s.Config.Profile == old {
			c.now.Profile = e.Name
		}
		c.follows = [2]string{old, e.Name}
		c.parts = append(c.parts, a.followPart(old, e.Name))
		if len(was.Users) > 0 {
			c.Repo = append(c.Repo, fmt.Sprintf("%s: %s in the includes of %s becomes %s", repo.File, old, list(was.Users), e.Name))
		}
	}
	c.Notes = append(c.Saves(), s.saveEffect(after, old, e.Name)...)
	c.looks, c.yml = a.repoFiles(s), s.Repo.Raw()
	return c, nil
}

// followPart makes config.yml follow the rename of a profile, when this machine uses that profile
// under the lock. The other settings stay as they are, also when they changed since the plan.
func (a App) followPart(old, name string) part {
	follow := filePart("config.yml", a.Paths.File(), func(*job) error {
		cfg, err := machine.Load(a.Paths)
		if err == nil && cfg.Profile == old {
			cfg.Profile = name
			err = machine.Save(a.Paths, cfg)
		}
		return err
	})
	do := follow.do
	follow.do = func(j *job) error {
		if err := j.hook("the config"); err != nil { // a test stops here, or changes andre.yml, to see the undo
			return err
		}
		return do(j)
	}
	return follow
}

// profileLines says, for people, what saving a profile does to andre.yml. was is nil for a new profile.
func profileLines(was *ProfileEdit, will ProfileEdit) []string {
	pre := repo.File + ": "
	var out []string
	if was == nil {
		out = append(out, pre+"new profile "+will.Name)
		was = &ProfileEdit{Name: will.Name}
	} else if was.Name != will.Name {
		out = append(out, fmt.Sprintf("%sprofile %s is now called %s", pre, was.Name, will.Name))
	}
	for _, n := range without(will.Includes, was.Includes) {
		out = append(out, fmt.Sprintf("%sprofile %s also includes %s", pre, will.Name, n))
	}
	for _, n := range without(was.Includes, will.Includes) {
		out = append(out, fmt.Sprintf("%sprofile %s no longer includes %s", pre, will.Name, n))
	}
	for _, n := range without(will.Packages, was.Packages) {
		out = append(out, fmt.Sprintf("%sprofile %s also has %s", pre, will.Name, n))
	}
	for _, n := range without(was.Packages, will.Packages) {
		out = append(out, fmt.Sprintf("%sprofile %s no longer has %s", pre, will.Name, n))
	}
	if common := without(will.Includes, without(will.Includes, was.Includes)); !slices.Equal(common, without(was.Includes, without(was.Includes, will.Includes))) {
		out = append(out, fmt.Sprintf("%sprofile %s has its includes in another order: %s", pre, will.Name, strings.Join(will.Includes, ", ")))
	}
	if common := without(will.Packages, without(will.Packages, was.Packages)); !slices.Equal(common, without(was.Packages, without(was.Packages, will.Packages))) {
		out = append(out, fmt.Sprintf("%sprofile %s has its packages in another order: %s", pre, will.Name, strings.Join(will.Packages, ", ")))
	}
	return out
}

// saveEffect says what a save of the profile old (now named name, or "" for a new one) means on this
// machine: the packages that the active profile wants or does not want any more, extras counted. It
// names only those that a stow would change: not linked yet, or with links that go. after is andre.yml as it will be.
func (s *Snapshot) saveEffect(after *repo.Repo, old, name string) []string {
	active := s.Config.Profile
	if active == "" {
		return nil
	}
	now := active
	if active == old {
		now = name
	}
	was, broken := s.Repo.Resolve(active)
	will, err := after.Resolve(now)
	if err != nil {
		return nil
	}
	wasNames := names(s.withExtras(was, s.Config.Extras))
	willNames := names(s.withExtras(will, s.Config.Extras))
	var out []string
	if broken != nil {
		out = append(out, fmt.Sprintf("profile %s resolves again", now))
	}
	var gain, lose, missing []string
	for _, n := range without(willNames, wasNames) {
		switch p := s.pkg(n); {
		case p == nil:
			missing = append(missing, n)
		case len(p.Files) > 0 && p.Linked < len(p.Files):
			gain = append(gain, n)
		}
	}
	for _, n := range without(wasNames, willNames) {
		if p := s.pkg(n); p != nil && p.Linked > 0 {
			lose = append(lose, n)
		}
	}
	if len(missing) > 0 {
		out = append(out, fmt.Sprintf("the profile then lists %s, which the repo does not have", list(missing)))
	}
	if len(gain) > 0 {
		out = append(out, fmt.Sprintf("this machine then wants %s too: andre stow links it", list(gain)))
	}
	if len(lose) > 0 {
		out = append(out, fmt.Sprintf("this machine then does not want %s: andre stow removes its links", list(lose)))
	}
	return out
}

// DeleteProfile takes a profile out of andre.yml. Its packages stay in the repo.
func (a App) DeleteProfile(s *Snapshot, name string) (err error) {
	defer a.short(&err)
	c, err := a.PlanDeleteProfile(s, name)
	if err != nil {
		return err
	}
	_, err = a.Apply(c, nil)
	return err
}

// PlanDeleteProfile plans the take-out of a profile from andre.yml.
func (a App) PlanDeleteProfile(s *Snapshot, name string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	p, ok := s.Repo.Profile(name)
	if !ok {
		return nil, fmt.Errorf("%w: %q (the repo has: %s)", repo.ErrNoProfile, name, list(s.profileNames()))
	}
	active := func(cfg machine.Config) error {
		if cfg.Profile == name {
			return fmt.Errorf("profile %s is active on this machine: use another profile or unstow it first", name)
		}
		return nil
	}
	if err := active(s.Config); err != nil {
		return nil, err
	}
	if err := s.Repo.Edit().DeleteProfile(name); err != nil {
		return nil, err
	}
	c := &Change{Title: "Delete profile " + name, Plan: &link.Plan{}, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root,
		logged:     Activity{Do: "delete-profile", ProfileBefore: &ProfileEdit{Name: p.Name, Includes: p.Includes, Packages: p.Packages}},
		choiceFree: true, refuse: active}
	c.Repo = []string{fmt.Sprintf("%s: profile %s is deleted", repo.File, name)}
	c.parts = []part{listsPart(s, func(e *repo.Edit) error { return e.DeleteProfile(name) })}
	c.looks, c.yml = a.repoFiles(s), s.Repo.Raw()
	return c, nil
}

// sameEdit says whether two profiles are the same, and two that are gone are too.
func sameEdit(x, y *ProfileEdit) bool {
	if x == nil || y == nil {
		return x == y
	}
	return x.Name == y.Name && slices.Equal(x.Includes, y.Includes) && slices.Equal(x.Packages, y.Packages)
}
