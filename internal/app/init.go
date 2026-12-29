package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"andre/internal/git"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// newSettings is the andre.yml of a new repo.
const newSettings = `# The profiles of this repo. Every folder here is a package: a mirror of your home, usually for one app.
# A profile lists packages, and can include other profiles.
packages: .
ignore: [.DS_Store, __pycache__, "*.swp"]
profiles:
  base: { packages: [] }
`

// newGitignore keeps secrets and caches out of a new repo.
const newGitignore = `# Secrets
.env
.env.*
*.key
*.pem
**/.ssh/id_*
!**/.ssh/id_*.pub

# Caches and leftovers
.DS_Store
.cache/
__pycache__/
*.swp
*~
`

// firstProfile is the profile in newSettings.
const firstProfile = "base"

// InitOptions says how to set this machine up.
type InitOptions struct {
	Folder  string // absolute, or starts with ~/; "" is the repo in config.yml, or ~/dotfiles
	Clone   string // clone this URL into Folder
	Remote  string // a new repo only: the URL of origin
	Profile string // the active profile; it must exist. "" is the first one of a new repo
	Force   bool   // also when this machine is already set up
}

// How Init got its repo.
const (
	Created = "created"
	Cloned  = "cloned"
	Opened  = "opened"
)

// InitReport is what Init did, or for PlanInit what it would do.
type InitReport struct {
	How    string     // Created, Cloned or Opened
	Dir    string     // the folder of the repo, absolute
	Repo   *repo.Repo // nil when a dry run has no repo yet: a new one, a clone, or a fresh repo
	Config machine.Config

	Added     []string // the starter files it wrote in the repo
	Uncovered []string // patterns for secrets that a .gitignore of the user lacks; only with Added
	OldRepo   string   // the repo that Forgot is about, as shown to people
	Forgot    []string // "profile x", "extra y": names of the old repo that config.yml no longer has
	Linked    []string // packages with links in this home already
	Leftover  []string // those of Linked that are not in the profile or the extras
	Clashing  []string // the same, but they cannot be extras: a package of the profile has the same file

	DryRun  bool   // from PlanInit: nothing was done, and the lists are what would be done
	Clone   string // a dry run of a clone: the URL, without user name or password
	Unknown bool   // a dry run of a clone: what the clone holds, and the checks on it, come after it
}

// urlLike is a URL, or the host:path form of git, with or without a user.
var urlLike = regexp.MustCompile(`://|^[^/~.][^/]*:`)

// Init gives this machine a repo and a config.yml: a new repo, a clone, or a folder that already
// holds packages. It never links anything. PlanInit says what it would do.
func (a App) Init(ctx context.Context, o InitOptions) (_ InitReport, err error) {
	defer a.short(&err)
	s, err := a.checkSetUp(o)
	if err != nil {
		return InitReport{}, err
	}
	unlock, err := a.lock(s.dir)
	if err != nil {
		return InitReport{}, fmt.Errorf("%w (nothing was made)", err)
	}
	var linked *Snapshot // the new repo on this machine, once it is set up
	defer func() {
		unlock()
		a.RememberLinks(linked) // those that stow made; it takes the lock itself
	}()
	if now, err := machine.Load(a.Paths); !reflect.DeepEqual(now, s.old) {
		return InitReport{}, fmt.Errorf("%s changed just now: try again (nothing was made)", a.Paths.File())
	} else if err != nil && !errors.Is(err, machine.ErrNoConfig) {
		return InitReport{}, fmt.Errorf("%w (nothing was made)", err)
	}

	how := Cloned
	if o.Clone == "" {
		if how, err = a.newOrOpen(ctx, s.dir, o); err != nil {
			return InitReport{}, err
		}
	}
	rep := InitReport{How: how, Dir: s.dir}
	made := false // the folder was made or cloned: a failure after that leaves it, and the log says so
	defer func() {
		if err != nil && (made || len(rep.Added) > 0) {
			a.logChange(&Change{Title: "Set up " + a.Paths.Short(s.dir), logged: Activity{Do: "init", How: rep.How, RepoBefore: s.repoBefore},
				was: s.old, now: s.old, repo: s.dir}, link.Report{}, true)
		}
	}()
	switch how {
	case Cloned:
		err = a.Git.Clone(ctx, o.Clone, s.dir)
	case Created:
		err = a.Git.Init(ctx, s.dir, o.Remote)
	}
	if err != nil {
		return InitReport{}, err
	}
	made = how != Opened
	d, err := a.decide(ctx, s, o, how)
	if err != nil {
		return InitReport{}, notSetUp(o, how, s.dir, err)
	}
	rep.Config, rep.OldRepo, rep.Forgot = d.cfg, d.oldRepo, d.forgot
	if d.fresh {
		if rep.Added, rep.Uncovered, err = addStarter(s.dir, false); err != nil {
			return InitReport{}, notSetUp(o, how, s.dir, err)
		}
		if rep.Repo, err = repo.Open(s.dir); err != nil {
			return InitReport{}, notSetUp(o, how, s.dir, err)
		}
	} else {
		rep.Repo = d.repo
	}
	if err := machine.Save(a.Paths, rep.Config); err != nil {
		return InitReport{}, notSetUp(o, how, s.dir, err)
	}
	// The machine is set up: what stops this look is for status to say.
	cur, err := a.Load(ctx)
	if how != Opened || d.fresh || !reflect.DeepEqual(rep.Config, s.old) || err == nil && cur.unknownLinks() {
		x := Activity{Do: "init", How: how, RepoBefore: s.repoBefore}
		if err == nil {
			x.Found = cur.linkedFiles()
		}
		a.logChange(&Change{Title: "Set up " + rep.Config.Repo, logged: x, was: s.old, now: rep.Config, repo: s.dir}, link.Report{}, false)
	}
	if err == nil {
		linked = cur
		rep.linkedIn(cur)
	}
	return rep, nil
}

// PlanInit says what Init would do, and changes nothing: no lock, no folder, no git write, no log
// entry, no state folder, and no clone. It makes the same checks as Init, so it refuses what Init
// refuses. The checks that need a clone come after it: a dry run of one says so.
func (a App) PlanInit(ctx context.Context, o InitOptions) (_ InitReport, err error) {
	defer a.short(&err)
	s, err := a.checkSetUp(o)
	if err == nil {
		if err = a.stateOutside(s.dir); err != nil {
			err = fmt.Errorf("%w (nothing was made)", err)
		}
	}
	if err != nil {
		return InitReport{}, err
	}
	how := Cloned
	if o.Clone == "" {
		how, err = a.newOrOpen(ctx, s.dir, o)
	}
	switch {
	case err != nil:
	case how == Cloned:
		err = a.Git.CheckClone(o.Clone, s.dir)
	case how == Created:
		err = a.Git.CheckInit(s.dir, o.Remote)
	}
	if err != nil {
		return InitReport{}, err
	}
	places := []string{a.Paths.State, filepath.Dir(a.Paths.File())}
	if how != Opened {
		places = append(places, filepath.Dir(realPlace(s.dir)))
	}
	if err := canWrite(places...); err != nil {
		return InitReport{}, err
	}
	rep := InitReport{How: how, Dir: s.dir, DryRun: true}
	if how == Cloned {
		rep.Clone, rep.Unknown = git.RemoteWithoutUser(o.Clone), true
		rep.Config, rep.OldRepo, rep.Forgot = a.settle(s, o, false)
		return rep, nil
	}
	d, err := a.decide(ctx, s, o, how)
	if err != nil {
		return InitReport{}, err
	}
	rep.Repo, rep.Config, rep.OldRepo, rep.Forgot = d.repo, d.cfg, d.oldRepo, d.forgot
	if d.fresh {
		if how == Opened {
			if err := canWrite(s.dir); err != nil {
				return InitReport{}, err
			}
		}
		if rep.Added, rep.Uncovered, err = addStarter(s.dir, true); err != nil {
			return InitReport{}, err
		}
	} else if snap, err := a.snapshot(ctx, d.cfg); err == nil {
		rep.linkedIn(snap)
	}
	return rep, nil
}

// canWrite refuses a dry run when init could not write one of the places, or make it: no permission.
// A place that is not there yet is made in the nearest folder that is.
func canWrite(places ...string) error {
	for _, at := range places {
		for {
			_, err := os.Stat(at)
			if err == nil {
				break
			}
			if !errors.Is(err, fs.ErrNotExist) || at == filepath.Dir(at) {
				return fmt.Errorf("%w (nothing was made)", err)
			}
			at = filepath.Dir(at)
		}
		const writeAndEnter = 2 | 1 // W_OK | X_OK
		if err := syscall.Access(at, writeAndEnter); err != nil {
			return fmt.Errorf("%s cannot be written: %w (nothing was made)", at, err)
		}
	}
	return nil
}

// setUp is what Init and PlanInit start from: the folder, and config.yml as it is now.
type setUp struct {
	dir        string // absolute
	old        machine.Config
	repoBefore string // what config.yml named, for the log
}

// checkSetUp refuses what Init refuses before it takes the lock: it reads and writes nothing.
func (a App) checkSetUp(o InitOptions) (setUp, error) {
	if o.Clone != "" && o.Remote != "" {
		return setUp{}, errors.New("a clone has its own remote: use a clone URL or a remote, not both")
	}
	if urlLike.MatchString(o.Folder) {
		// The URL is not repeated: it can hold a password.
		return setUp{}, errors.New("that is a URL, not a folder: clone it with andre init --clone <url>")
	}
	old, err := machine.Load(a.Paths)
	switch {
	case errors.Is(err, machine.ErrNoConfig):
	case err != nil:
		return setUp{}, err
	case !o.Force:
		return setUp{}, fmt.Errorf("this machine is already set up with %s: use --force to set it up again", old.Repo)
	}
	if o.Folder == "" {
		if o.Folder = old.Repo; o.Folder == "" {
			o.Folder = "~/dotfiles"
		}
	}
	dir, err := filepath.Abs(a.Paths.Expand(o.Folder))
	if err != nil {
		return setUp{}, err
	}
	s := setUp{dir: dir, old: old}
	if old.Repo != "" {
		s.repoBefore = filepath.Clean(a.Paths.Expand(old.Repo))
	}
	// Every folder of the repo is a package, and the links go into the home.
	if rel, err := filepath.Rel(resolved(dir), resolved(a.Paths.Home)); err == nil && filepath.IsLocal(rel) {
		return setUp{}, fmt.Errorf("%s is your home or holds it: choose a folder inside your home", dir)
	}
	if err := machine.CheckWritable(a.Paths, dir); err != nil {
		return setUp{}, fmt.Errorf("%w (nothing was made)", err)
	}
	return s, nil
}

// decision is what Init decides before it writes the starter files and the config.
type decision struct {
	repo    *repo.Repo // the repo as it is, when it is not fresh; nil otherwise
	fresh   bool       // nobody started to use the repo: the starter files go in
	cfg     machine.Config
	oldRepo string   // see InitReport
	forgot  []string // see InitReport
}

// decide makes the checks on the repo that Init needs, and the config it would save. It writes
// nothing. Init and PlanInit both call it, so they decide alike.
func (a App) decide(ctx context.Context, s setUp, o InitOptions, how string) (decision, error) {
	r, fresh, err := a.checkRepo(ctx, s.dir, o, how)
	if err != nil {
		return decision{}, err
	}
	d := decision{fresh: fresh}
	if fresh {
		o.Profile = firstProfile // what is imported then has a place to go
	} else {
		d.repo = r
		if o.Profile != "" {
			if err := checkProfile(r, o.Profile); err != nil {
				return decision{}, err
			}
		}
	}
	d.cfg, d.oldRepo, d.forgot = a.settle(s, o, fresh)
	return d, nil
}

// checkRepo reads the repo in dir, and says whether it is fresh. A repo that is made now is fresh,
// and there is nothing to read in it yet.
func (a App) checkRepo(ctx context.Context, dir string, o InitOptions, how string) (*repo.Repo, bool, error) {
	if how == Created {
		return nil, true, nil
	}
	r, err := repo.Open(dir)
	if err != nil {
		return nil, false, err
	}
	fresh, err := a.isFresh(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	if fresh {
		return r, true, checkFirstProfile(o.Profile)
	}
	return r, false, nil
}

// checkProfile refuses a profile that the repo does not have.
func checkProfile(r *repo.Repo, name string) error {
	if _, err := r.Resolve(name); err != nil {
		s := Snapshot{Repo: r}
		return fmt.Errorf("%w (the repo has: %s)", err, list(s.profileNames()))
	}
	return nil
}

// settle is the config that Init saves, and what the old repo's names become. The profile and the
// extras are names in one repo: they only stay with the same one, and a repo that was just started
// has no such names.
func (a App) settle(s setUp, o InitOptions, fresh bool) (cfg machine.Config, oldRepo string, forgot []string) {
	cfg = machine.Config{Repo: a.Paths.Short(s.dir), Profile: o.Profile, Theme: s.old.Theme, Icons: s.old.Icons}
	oldDir := a.Paths.Expand(s.old.Repo)
	switch {
	case s.old.Repo != "" && !fresh && resolved(oldDir) == resolved(s.dir):
		cfg.Extras = s.old.Extras
		if o.Profile == "" {
			cfg.Profile = s.old.Profile
		}
	case s.old.Repo != "":
		oldRepo = a.Paths.Short(filepath.Clean(oldDir))
		if s.old.Profile != "" {
			forgot = append(forgot, "profile "+s.old.Profile)
		}
		for _, x := range s.old.Extras {
			forgot = append(forgot, "extra "+x)
		}
	}
	return cfg, oldRepo, forgot
}

// linkedIn says which packages have links in this home, and which of them cannot stay: see InitReport.
func (rep *InitReport) linkedIn(s *Snapshot) {
	for _, p := range s.Packages {
		if p.Linked == 0 {
			continue
		}
		rep.Linked = append(rep.Linked, p.Name)
		switch {
		case p.Here != "":
		case s.sharesPlaceWithWanted(p):
			rep.Clashing = append(rep.Clashing, p.Name)
		default:
			rep.Leftover = append(rep.Leftover, p.Name)
		}
	}
}

// notSetUp is an error that comes after the folder was made: it says that the folder is there.
// A machine that was set up before still is, so init needs --force again.
func notSetUp(o InitOptions, how, dir string, err error) error {
	if how == Opened {
		return err
	}
	again := "andre init "
	if o.Force {
		again += "--force "
	}
	return fmt.Errorf("%s was %s, but this machine is not set up with it: %w. To finish, run %s%s", dir, how, err, again, dir)
}

// newOrOpen says how a folder gets its repo: a new one in a missing or empty folder, or the repo
// that is there. It accepts one that holds packages or is a fresh git repo. It writes nothing.
func (a App) newOrOpen(ctx context.Context, dir string, o InitOptions) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if len(entries) == 0 {
		if err := checkFirstProfile(o.Profile); err != nil {
			return "", err
		}
		return Created, nil
	}
	r, err := repo.Open(dir)
	if err != nil {
		return "", err
	}
	fresh, err := a.isFresh(ctx, dir)
	if err != nil {
		return "", err
	}
	_, noFile := os.Lstat(filepath.Join(dir, repo.File))
	switch {
	case noFile != nil && len(r.Packages) == 0 && !fresh:
		return "", fmt.Errorf("%s is not empty, and holds no packages and no %s: choose an empty or new folder, or put its files in one folder per app first", dir, repo.File)
	case o.Remote != "":
		return "", fmt.Errorf("%s already holds a repo: leave --remote out, and set its remote with git", dir)
	}
	return Opened, nil
}

// starterFiles are what a repo may hold before anybody uses it, as made on a git host.
var starterFiles = regexp.MustCompile(`(?i)^(readme|license|licence|copying)([.-].*)?$|^\.(gitignore|gitattributes|editorconfig)$`)

// isFresh reports whether dir is a git repo that nobody started to use: it holds at most files
// such as a README, and so does its last commit. An interrupted Init leaves one too. A repo with
// commits that are not checked out here is an error: starter files would hide what is in them.
// It reads the repo the way status does, so the repo is not written.
func (a App) isFresh(ctx context.Context, dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	isGit := false
	for _, e := range entries {
		switch {
		case e.Name() == ".git" && e.IsDir(): // a file in a worktree or a submodule
			isGit = true
		case !e.Type().IsRegular() || !starterFiles.MatchString(e.Name()):
			return false, nil
		}
	}
	if !isGit {
		return false, nil
	}
	st, err := a.Git.Status(ctx, dir)
	if err != nil || !st.Repo {
		return false, err
	}
	branches, err := a.Git.Branches(ctx, dir)
	if err != nil || len(branches) == 0 {
		return err == nil, err
	}
	if st.Branch != "" && !slices.Contains(branches, st.Branch) {
		return false, fmt.Errorf("its branch %s is empty, but %s is not: run git checkout %s in it first",
			st.Branch, list(branches), withoutRemote(dir, branches[0]))
	}
	if slices.ContainsFunc(st.Changes, func(c git.Change) bool { return c.Code == "D" }) {
		return false, errors.New("files of its last commit are missing here: run git restore . in it first")
	}
	return true, nil
}

// remoteName finds the names of remotes in a repo's .git/config.
var remoteName = regexp.MustCompile(`(?m)^[ \t]*\[remote "(.+)"\]`)

// withoutRemote is what to check out for a branch: main for origin/main. A local branch can have a
// slash as well, so only the name of a remote is cut.
func withoutRemote(dir, branch string) string {
	config, _ := os.ReadFile(filepath.Join(dir, ".git", "config"))
	for _, m := range remoteName.FindAllSubmatch(config, -1) {
		if rest, ok := strings.CutPrefix(branch, string(m[1])+"/"); ok {
			return rest
		}
	}
	return branch
}

// checkFirstProfile refuses a profile that a new repo does not have.
func checkFirstProfile(name string) error {
	if name != "" && name != firstProfile {
		return fmt.Errorf("%w: %q (a new repo has: %s)", repo.ErrNoProfile, name, firstProfile)
	}
	return nil
}

// addStarter writes the first files of a repo and never replaces one. uncovered lists the
// patterns for secrets that a .gitignore that was there lacks. What was written stays in added
// when it fails. With dry, nothing is written, and added is what would be.
func addStarter(dir string, dry bool) (added, uncovered []string, err error) {
	put := writeNew
	if dry {
		put = wouldWrite
	}
	// andre.yml goes last: without it, a next Init still sees a fresh repo and goes on.
	for _, f := range []struct{ name, text string }{{".gitignore", newGitignore}, {repo.File, newSettings}} {
		path := filepath.Join(dir, f.name)
		err := put(path, f.text)
		switch {
		case err == nil:
			added = append(added, f.name)
		case !errors.Is(err, fs.ErrExist):
			return added, nil, err
		case f.name == ".gitignore":
			if uncovered, err = missingSecrets(path); err != nil {
				return added, nil, err
			}
		}
	}
	return added, uncovered, nil
}

// writeNew makes a file that is not there yet, whole or not at all.
func writeNew(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(path)
	}
	return err
}

// wouldWrite is writeNew without the write: it fails with fs.ErrExist when the file is there.
func wouldWrite(path, _ string) error {
	if _, err := os.Lstat(path); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// missingSecrets lists the patterns under "# Secrets" in newGitignore that the file does not have.
func missingSecrets(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	has := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		has[strings.TrimSpace(l)] = true
	}
	secrets, _, _ := strings.Cut(newGitignore, "\n\n")
	var out []string
	for _, l := range strings.Split(secrets, "\n")[1:] {
		if !has[l] {
			out = append(out, l)
		}
	}
	return out, nil
}

// resolved is path with its links followed, or path itself, cleaned, when it is not there.
func resolved(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return filepath.Clean(path)
}
