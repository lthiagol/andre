// Package app is what the commands and the TUI share: one snapshot of this machine, and one way
// to plan and apply each action.
package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"andre/internal/git"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// App knows where this machine keeps its things. It holds no state: Load reads it again.
type App struct {
	Paths machine.Paths
	Git   git.Git
	Now   func() time.Time // names the backup folder; nil is the current time

	// From says where a change comes from, for the activity log: "tui" or "command".
	From string
	// Warn gets what did not make the change fail, such as a change that is not in the activity log.
	// Nil: dropped.
	Warn func(error)

	// Stop ends a running Apply before its next copy, link or part, and what was done is undone.
	// Nil: never.
	Stop context.Context

	// hook runs before each step of a change to the repo; tests fail or stop there.
	hook func(step string) error
}

// Extra is Package.Here for a package that the machine has on top of its profile.
const Extra = "extra"

// Package is a package of the repo and how it stands on this machine.
type Package struct {
	Name   string
	Files  []link.File
	State  link.State // the worst of its files
	Linked int        // files that are Linked or Folded; when Here is "", only links that unstow removes
	Here   string     // why it belongs here: the profile that lists it, Extra, or "" when it does not
	In     []string   // profiles that list it directly, in file order
}

// Partial reports whether some files are linked, but not all.
func (p Package) Partial() bool { return p.Linked > 0 && p.Linked < len(p.Files) }

// Profile is a profile of the repo with what it leads to.
type Profile struct {
	repo.Profile
	Entries []repo.Entry
	Err     error // it does not resolve: an include loop, or an include that is not there
	Active  bool
	Clash   error    // two of its packages have the same file; wraps link.ErrClash
	Users   []string // profiles that include it directly
}

// Snapshot is this machine at one moment.
type Snapshot struct {
	SetUp    bool // false: there is no config.yml, and the rest is empty
	Config   machine.Config
	Repo     *repo.Repo
	Packages []Package // every package of the repo, by name
	Profiles []Profile // in file order
	Problems []Problem // what needs the user, worst first
	Stale    []link.Stale
	InSync   bool // the profile and the extras are all linked, and nothing else is
	Git      git.Status
	GitErr   error
	// Waiting is what a sync would send, from Git, and when the repo was last synced from here.
	Waiting struct {
		Changed, Ahead int
		Last           time.Time // zero: not known
	}

	scan       link.Result
	wanted     []repo.Entry        // the profile's packages, then the extras; gone ones too
	profileErr error               // why the active profile does not resolve
	stops      []stop              // the renames and moves that a kill stopped halfway
	waiting    map[string][]string // by package, the copies of imports whose review never ended
	changed    map[filed]bool      // a program replaced andre's link there with its own file, see keep.go
	app        App
	notes      *noteMemo // what Notes worked out
}

// gitWait is how long Load waits for git: the links don't need it.
var gitWait = 5 * time.Second

// Load reads this machine. One that is not set up is not an error: SetUp is false.
func (a App) Load(ctx context.Context) (_ *Snapshot, err error) {
	defer a.short(&err)
	cfg, err := machine.Load(a.Paths)
	if errors.Is(err, machine.ErrNoConfig) {
		return &Snapshot{}, nil
	}
	if err != nil {
		return nil, err
	}
	return a.snapshot(ctx, cfg)
}

// snapshot reads this machine as cfg sets it up. It only reads: a dry run asks for a config that is
// not saved, and nothing is locked or written.
func (a App) snapshot(ctx context.Context, cfg machine.Config) (*Snapshot, error) {
	r, err := repo.Open(a.Paths.Expand(cfg.Repo))
	if err != nil {
		return nil, fmt.Errorf("%w (the repo is set in %s)", err, a.Paths.Short(a.Paths.File()))
	}
	s := &Snapshot{SetUp: true, Config: cfg, Repo: r, app: a, notes: &noteMemo{}}

	gitDone := make(chan struct{})
	go func() {
		defer close(gitDone)
		limited, cancel := context.WithTimeout(ctx, gitWait)
		defer cancel()
		if s.Git, s.GitErr = a.Git.Status(limited, r.Root); s.GitErr != nil && limited.Err() != nil {
			s.Git, s.GitErr = git.Status{}, fmt.Errorf("git status in %s gave no answer in %s", r.Root, gitWait)
		}
	}()
	pkgs := make([]link.Package, len(r.Packages))
	for i, name := range r.Packages {
		pkgs[i] = link.Package{Name: name, Dir: filepath.Join(r.PackagesDir, name)}
	}
	s.scan, err = link.ScanWith(a.Paths.Home, r.PackagesDir, pkgs, r.Ignore, link.Remembered(a.Paths.State))
	<-gitDone
	s.GitErr = a.ShortErr(s.GitErr)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	s.Stale = s.scan.Stale
	s.Waiting.Changed, s.Waiting.Ahead, s.Waiting.Last = len(s.Git.Changes), s.Git.Ahead, a.lastSync(r.Root)
	s.readPackages()
	s.stops = readStops(a.Paths.State, r.PackagesDir)
	s.readWaiting()
	s.readProfiles()
	s.readWanted()
	s.readChanged()
	s.countLeftovers()
	s.findProblems()
	return s, nil
}

func (s *Snapshot) readPackages() {
	files := map[string][]link.File{}
	for _, f := range s.scan.Files {
		files[f.Package] = append(files[f.Package], f)
	}
	for _, name := range s.Repo.Packages {
		p := Package{Name: name, Files: files[name], State: link.PackageState(files[name])}
		for _, f := range p.Files {
			if f.State == link.Linked || f.State == link.Folded {
				p.Linked++
			}
		}
		for _, prof := range s.Repo.Profiles {
			if slices.Contains(prof.Packages, name) {
				p.In = append(p.In, prof.Name)
			}
		}
		s.Packages = append(s.Packages, p)
	}
}

// countLeftovers leaves out what unstow does not remove: a link that names another package, and the
// user's own link that reaches this one. A package with only those is no leftover.
func (s *Snapshot) countLeftovers() {
	for i := range s.Packages {
		p := &s.Packages[i]
		if p.Here != "" {
			continue
		}
		for _, f := range p.Files {
			if (f.State == link.Linked || f.State == link.Folded) && (f.Via != "" || f.Foreign) {
				p.Linked--
			}
		}
	}
}

func (s *Snapshot) readProfiles() {
	for _, rp := range s.Repo.Profiles {
		p := Profile{Profile: rp, Active: rp.Name == s.Config.Profile}
		p.Entries, p.Err = s.Repo.Resolve(rp.Name)
		if found := s.clashes(names(p.Entries)); len(found) > 0 {
			p.Clash = found[0].err(originIn(p.Entries))
		}
		for _, other := range s.Repo.Profiles {
			if slices.Contains(other.Includes, rp.Name) {
				p.Users = append(p.Users, other.Name)
			}
		}
		s.Profiles = append(s.Profiles, p)
	}
}

// readWanted works out what belongs here: the active profile, then the extras.
func (s *Snapshot) readWanted() {
	if s.Config.Profile != "" {
		s.wanted, s.profileErr = s.Repo.Resolve(s.Config.Profile)
	}
	s.wanted = s.withExtras(s.wanted, s.Config.Extras)
	for _, e := range s.wanted {
		if p := s.pkg(e.Package); p != nil {
			p.Here = e.From
		}
	}
}

// withExtras adds the extras that entries does not have yet.
func (s *Snapshot) withExtras(entries []repo.Entry, extras []string) []repo.Entry {
	out := slices.Clone(entries)
	for _, x := range extras {
		if !slices.Contains(names(out), x) {
			out = append(out, repo.Entry{Package: x, From: Extra, Missing: s.pkg(x) == nil})
		}
	}
	return out
}

// pkg finds a package of the repo; nil when there is none with that name.
func (s *Snapshot) pkg(name string) *Package {
	i := slices.IndexFunc(s.Packages, func(p Package) bool { return p.Name == name })
	if i < 0 {
		return nil
	}
	return &s.Packages[i]
}

// PackageNamed is the package with that name, for showing it. Its error is the one that a change gives.
func (a App) PackageNamed(s *Snapshot, name string) (_ Package, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return Package{}, err
	}
	p := s.pkg(name)
	if p == nil {
		return Package{}, s.noPackage(name)
	}
	return *p, nil
}

// ProfileNamed is the profile with that name, for showing it or for editing it.
func (a App) ProfileNamed(s *Snapshot, name string) (_ Profile, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return Profile{}, err
	}
	i := slices.IndexFunc(s.Profiles, func(p Profile) bool { return p.Name == name })
	if i < 0 {
		return Profile{}, fmt.Errorf("%w: %q (the repo has: %s)", repo.ErrNoProfile, name, list(s.profileNames()))
	}
	return s.Profiles[i], nil
}

func names(entries []repo.Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Package
	}
	return out
}

// clash is a pair of packages that cannot both be linked. rel is the path they both claim.
type clash struct {
	a, b, rel string
	stopped   string // not a real clash: what was stopped halfway between the two, and what to do
}

// err says what clashes and what to do; from is why a package belongs here, as in Package.Here.
func (c clash) err(from func(name string) string) error {
	return fmt.Errorf("%w: %s", link.ErrClash, c.text(from))
}

func (c clash) text(from func(name string) string) string {
	if c.stopped != "" {
		return c.stopped
	}
	a, b := from(c.a), from(c.b)
	next := "take one of them out of its profile in " + repo.File
	switch {
	case a == Extra:
		next = fmt.Sprintf("%s is an extra, andre unstow %s takes it away", c.a, c.a)
	case b == Extra:
		next = fmt.Sprintf("%s is an extra, andre unstow %s takes it away", c.b, c.b)
	case a == "" && b == "":
		next = "stow only one of them"
	case a == "":
		next = fmt.Sprintf("%s is in profile %s, take it out in %s first", c.b, b, repo.File)
	case b == "":
		next = fmt.Sprintf("%s is in profile %s, take it out in %s first", c.a, a, repo.File)
	}
	return fmt.Sprintf("%s and %s both have %s: %s", c.a, c.b, c.rel, next)
}

// originIn looks up which profile of entries lists a package, or Extra.
func originIn(entries []repo.Entry) func(string) string {
	return func(name string) string {
		for _, e := range entries {
			if e.Package == name {
				return e.From
			}
		}
		return ""
	}
}

// clashes finds the pairs of packages with the same file, or with a file where the other needs
// a folder. Each pair is listed once, with the first path.
func (s *Snapshot) clashes(packages []string) []clash {
	owner := map[string]string{} // rel to the first package that has it
	seen := map[[2]string]bool{}
	var out []clash
	add := func(a, b, rel string) {
		if a == b || seen[[2]string{a, b}] || seen[[2]string{b, a}] {
			return
		}
		seen[[2]string{a, b}] = true
		c := clash{a: a, b: b, rel: rel}
		for _, x := range s.stops {
			if x.from == a && x.to == b || x.from == b && x.to == a {
				c.stopped = x.text()
			}
		}
		out = append(out, c)
	}
	each := func(do func(f link.File)) {
		for _, name := range packages {
			if p := s.pkg(name); p != nil {
				for _, f := range p.Files {
					do(f)
				}
			}
		}
	}
	each(func(f link.File) {
		if first, ok := owner[f.Rel]; ok {
			add(first, f.Package, f.Rel)
			return
		}
		owner[f.Rel] = f.Package
	})
	each(func(f link.File) {
		for i, c := range f.Rel {
			if c != '/' {
				continue
			}
			if first, ok := owner[f.Rel[:i]]; ok {
				add(first, f.Package, f.Rel[:i])
			}
		}
	})
	return out
}

// list joins names for a message; "none" when there are none.
func list(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
