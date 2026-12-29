package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/repo"
)

// Where an import puts a package: the answers of the import dialog to Use it.
const (
	UseProfile = "profile" // the active profile: on every machine that has it
	UseExtra   = "extra"   // only on this machine
	UseNowhere = "nowhere" // copied, and no machine uses it yet
)

// ImportPlan is what an import would do, said before anything is copied: PlanImport. Items are the
// files as Import sees them. A file that the package has with other content is refused here, and
// stays as it is.
type ImportPlan struct {
	Package    string
	NewPackage bool
	From       importer.Source
	Items      []importer.Item // by Rel
	Bytes      int64           // to copy
	Use        string          // UseProfile, UseExtra or UseNowhere
	Profile    string          // the active profile, with UseProfile
	Here       string          // why the package is here already: a profile, or Extra; "" when it is not
	Links      bool            // the originals become links after the copy
	CopyOnly   string          // why the originals stay as they are; "" when they can become links
	Secrets    []importer.Item // files that may be secrets; the import refuses them without Allow
	Ready      bool            // there is something to copy or to link
	// Change is what follows the copies: the links, the questions and what is saved, made by the code
	// that the import itself uses. Answer its conflicts before ImportPlanned. It cannot be applied.
	Change *Change

	allowed bool
	chosen  []string
}

// Allow says that the files that may be secrets go into the repo too, as --allow-secrets says: those
// to copy, and those of the home that the answers keep. Only the ID of the plan changes.
func (p *ImportPlan) Allow() { p.allowed, p.Change.SecretsOK = true, true }

// CheckSecrets refuses the answers that would put a possible secret of the home in the repo.
func (p *ImportPlan) CheckSecrets() error { return p.Change.checkSecrets() }

// ID is the short id that --plan takes: of the files to copy, the options, and the Change with its
// answers. That one looks at the originals, the files of the package and of the home, andre.yml and
// config.yml. As for every change, an edit that keeps mode, size, time and inode is not seen.
func (p *ImportPlan) ID() string {
	h := sha256.New()
	fmt.Fprintf(h, "%q\n%q\n%v\n%q\n", p.Package, p.From.Dir, p.From.Home, p.chosen)
	fmt.Fprintf(h, "%q\n%q\n%q\n%q\n%v\n%v\n", p.Use, p.Profile, p.Here, p.CopyOnly, p.Links, p.allowed)
	for _, it := range p.Items {
		fmt.Fprintf(h, "%q %d %v %q %q %q %q\n", it.Rel, it.Size, it.Verdict, it.Why, it.Secret, it.LinkInto, it.Others)
	}
	fmt.Fprintln(h, p.Change.ID())
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// options are the options that Import is called with.
func (p *ImportPlan) options() ImportOptions {
	o := ImportOptions{CopyOnly: !p.Links, Extra: p.Use == UseExtra && p.Links}
	if p.Use == UseProfile {
		o.Profile = p.Profile
	}
	if p.allowed {
		o.Secrets = p.Secrets
	}
	return o
}

// ImportPlanned copies the files of a plan, and gives the change that follows, answered as the plan
// is. When it does or asks more than the plan showed, or ctx has ended, the copies are taken out again.
func (a App) ImportPlanned(ctx context.Context, s *Snapshot, p *ImportPlan) (*Change, []string, error) {
	pre := &importer.Preview{Items: p.Items, Bytes: p.Bytes}
	c, copied, err := a.Import(ctx, s, pre, p.From, p.Package, p.options())
	if err != nil {
		return nil, nil, err
	}
	if err = ctx.Err(); err == nil && !c.Plan.Within(p.Change.Plan) {
		err = link.ErrChanged
	}
	answers := map[string]link.Answer{}
	for _, x := range p.Change.Plan.Conflicts {
		answers[x.File.Target] = x.Answer
	}
	for i, x := range c.Plan.Conflicts {
		if err == nil {
			err = c.Plan.Answer(i, answers[x.File.Target])
		}
	}
	if err != nil {
		if left := a.UndoImport(c); left != nil {
			return nil, nil, fmt.Errorf("%w\nnot every copy was taken out of the package:\n%w", err, left)
		}
		return nil, nil, fmt.Errorf("%w (the package is as it was)", err)
	}
	c.SecretsOK = p.allowed
	return c, copied, nil
}

// PlanImport says what an import of the chosen files would do, and what it would ask. It changes
// nothing. ImportOptions.Profile is the active profile, when the package goes into it, and Extra makes
// it an extra. With neither, the package goes where the import dialog would put it.
func (a App) PlanImport(ctx context.Context, s *Snapshot, src importer.Source, chosen []string, pkg string, o ImportOptions) (_ *ImportPlan, err error) {
	defer a.short(&err)
	if o.Profile != "" && o.Extra {
		return nil, errors.New("a package goes into a profile or is an extra, not both")
	}
	if o.Extra && o.CopyOnly {
		return nil, errors.New("an extra is linked, and this import only copies")
	}
	src, dest, err := a.importTo(s, src, pkg)
	if err != nil {
		return nil, err
	}
	p, err := a.LookImport(ctx, s, src, chosen, pkg)
	if err != nil {
		return nil, err
	}
	plan := &ImportPlan{Package: pkg, NewPackage: s.pkg(pkg) == nil, From: src, chosen: slices.Clone(chosen)}
	for _, it := range p.Items {
		if it.Verdict == importer.Differs {
			it.Verdict, it.Why = importer.Refuse, "the package has another version, which stays"
		}
		if it.Verdict == importer.ToCopy && it.Secret == "" && it.Size > importer.HeadSize { // Look read only its start
			if it.Secret, err = secretAt(ctx, it.Rel, it.From); err != nil {
				return nil, err
			}
		}
		plan.Items = append(plan.Items, it)
		if it.Verdict == importer.ToCopy {
			plan.Bytes += it.Size
			if it.Secret != "" {
				plan.Secrets = append(plan.Secrets, it)
			}
		}
	}
	plan.CopyOnly = a.CopyOnly(src, p)
	var in []string
	if old := s.pkg(pkg); old != nil {
		plan.Here, in = old.Here, old.In
	}
	noLinks := plan.CopyOnly
	if o.CopyOnly && noLinks == "" {
		noLinks = "asked for"
	}
	uses := s.importUses(plan.Here, noLinks)
	plan.Use = usualUse(uses, plan.Here, in, noLinks, src.Home)
	if o.Profile != "" && o.Profile != s.Config.Profile {
		return nil, fmt.Errorf("%s is not the active profile", o.Profile)
	}
	switch {
	case o.Profile != "":
		plan.Use = UseProfile
	case o.Extra:
		plan.Use = UseExtra
	}
	if (o.Profile != "" || o.Extra) && !slices.Contains(uses, plan.Use) {
		switch {
		case plan.Here != "" && plan.Here != Extra:
			return nil, fmt.Errorf("%s is used here already, through profile %s", pkg, plan.Here)
		case plan.CopyOnly != "":
			return nil, fmt.Errorf("%s cannot be linked: %s", pkg, plan.CopyOnly)
		case plan.Use == UseProfile && s.Config.Profile == "":
			return nil, fmt.Errorf("there is no active profile for %s: use one first", pkg)
		}
		return nil, errors.New("the active profile does not resolve: fix it first")
	}
	if plan.Use == UseProfile {
		plan.Profile = s.Config.Profile
	}
	plan.Links = !o.CopyOnly && plan.CopyOnly == "" && (plan.Here != "" || plan.Use != UseNowhere)
	copies, already := 0, 0
	for _, it := range plan.Items {
		switch it.Verdict {
		case importer.ToCopy:
			copies++
		case importer.Already:
			already++
		}
	}
	plan.Ready = copies > 0 || already > 0 && (plan.Links || plan.Use == UseProfile)
	plan.Change, err = a.importChange(ctx, s, plan, src, dest)
	return plan, err
}

// importChange is the change that Import will give for a plan, made before anything is copied.
func (a App) importChange(ctx context.Context, s *Snapshot, plan *ImportPlan, src importer.Source, dest link.Package) (*Change, error) {
	c := &Change{Title: "Import into " + plan.Package, Plan: &link.Plan{}, was: s.Config, now: s.Config}
	if plan.Ready {
		p, o := &importer.Preview{Items: plan.Items, Bytes: plan.Bytes}, plan.options()
		rels, notes, joins, err := a.checkImport(s, p, src, plan.Package, o)
		if err != nil {
			return nil, err
		}
		known, copies, err := importer.PlanCopies(ctx, p, src, dest, a.importOptions(s, nil))
		if err != nil {
			return nil, err
		}
		if o.CopyOnly {
			known = nil
		}
		if c, err = a.swap(s, known, copies, dest, rels, notes, src.Home, joins, o); err != nil {
			return nil, err
		}
	}
	c.yml = s.Repo.Raw()
	c.looks = a.importLooks(s, dest.Dir, plan.Items)
	return c, nil
}

// importUses are the answers the import dialog offers for a package: none when a profile brings it
// here already. UseNowhere is always last.
func (s *Snapshot) importUses(here, copyOnly string) []string {
	active := slices.ContainsFunc(s.Profiles, func(p Profile) bool { return p.Active && p.Err == nil })
	broken := s.Config.Profile != "" && !active // nothing new can be linked before that is mended
	if here != "" && here != Extra {
		return nil
	}
	var out []string
	if active {
		out = append(out, UseProfile)
	}
	if here == Extra {
		return append(out, UseExtra)
	}
	if !broken && copyOnly == "" {
		out = append(out, UseExtra)
	}
	return append(out, UseNowhere)
}

// usualUse is the answer that the import dialog starts with. A file that cannot become a link is
// used nowhere at first, since a profile would make it a copy to fix.
func usualUse(uses []string, here string, in []string, copyOnly string, home bool) string {
	switch {
	case here == Extra:
		return UseExtra
	case copyOnly != "":
		return UseNowhere
	case len(in) == 0 && slices.Contains(uses, UseProfile):
		return UseProfile
	case slices.Contains(uses, UseExtra) && (home || len(in) == 0):
		return UseExtra
	}
	return UseNowhere
}

// importLooks are the paths that an import reads: the originals, the files that the package would get,
// its folder, andre.yml and config.yml.
func (a App) importLooks(s *Snapshot, pkgDir string, items []importer.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.From)
		if it.Verdict != importer.Skip && it.Verdict != importer.Refuse {
			out = append(out, filepath.Join(pkgDir, filepath.FromSlash(it.Rel)))
		}
	}
	return append(out, pkgDir, filepath.Join(s.Repo.Root, repo.File), a.Paths.File())
}
