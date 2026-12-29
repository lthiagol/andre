package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/git"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

func newWorld(t *testing.T, scenario string) world.World {
	t.Helper()
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func appOn(t *testing.T, w world.World, name string) App {
	t.Helper()
	return appIn(t, w.Env(name, ""))
}

// appIn is the app that the environment env of a world gives.
func appIn(t *testing.T, env []string) App {
	t.Helper()
	paths, err := machine.FindPaths(func(key string) string {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				return v
			}
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return App{Paths: paths, Git: git.Git{Env: env}, Now: func() time.Time { return time.Unix(0, 0) }}
}

func load(t *testing.T, a App) *Snapshot {
	t.Helper()
	s, err := a.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// setConfig changes config.yml, as the user or another machine's state would.
func setConfig(t *testing.T, a App, do func(*machine.Config)) {
	t.Helper()
	c, err := machine.Load(a.Paths)
	if err == nil {
		do(&c)
		err = machine.Save(a.Paths, c)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// editRepo replaces text in the machine's andre.yml.
func editRepo(t *testing.T, w world.World, name, old, text string) {
	t.Helper()
	path := filepath.Join(w.Repo(name), repo.File)
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), old) {
		t.Fatalf("%s: err %v, has no %q", path, err, old)
	}
	write(t, path, strings.Replace(string(data), old, text, 1))
}

// problems lists them as "kind package path", with the path under the home.
func problems(a App, s *Snapshot) []string {
	var out []string
	for _, p := range s.Problems {
		out = append(out, strings.Join(strings.Fields(p.Kind+" "+p.Package+" "+a.Paths.Short(p.Path)), " "))
	}
	return out
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func TestLoadScenarios(t *testing.T) {
	for _, c := range []struct {
		scenario, machine string
		want              []string
	}{
		{"synced", world.Workbench, nil},
		{"synced", world.Server, nil},
		{"conflict", world.Workbench, []string{
			"conflict ghostty ~/.config/ghostty/config",
			"missing nvim ~/.config/nvim/lua/plugins/lsp.lua",
			"same git ~/.gitconfig",
		}},
		{"links", world.Workbench, []string{"folded nvim ~/.config/nvim", "stale ~/.config/btop/gone.theme"}},
		{"clash", world.Workbench, []string{"clash starship-lite"}},
		{"clash", world.Server, nil},
		{"secret", world.Workbench, []string{"same ssh ~/.ssh/id_demo"}},
		{"git-conflict", world.Workbench, nil},
		{"git-conflict", world.Server, nil},
	} {
		t.Run(c.scenario+"/"+c.machine, func(t *testing.T) {
			a := appOn(t, newWorld(t, c.scenario), c.machine)
			s := load(t, a)
			equal(t, "problems", problems(a, s), c.want)
			if want := len(c.want) == 0; s.InSync != want || !s.SetUp || s.GitErr != nil || !s.Git.Repo {
				t.Errorf("InSync %v (want %v), SetUp %v, git %+v, %v", s.InSync, want, s.SetUp, s.Git, s.GitErr)
			}
		})
	}
}

func TestLoadNotSetUp(t *testing.T) {
	a := appOn(t, newWorld(t, "empty"), world.Workbench)
	s := load(t, a)
	if s.SetUp || s.InSync || s.Repo != nil {
		t.Errorf("got %+v, want an empty snapshot", s)
	}
	_, errUse := a.Use(s, "base")
	_, errAll := a.StowAll(s)
	_, errStow := a.Stow(s, "bash")
	_, errUnstow := a.Unstow(s, false, "bash")
	_, errProfile := a.UnstowProfile(s)
	for i, err := range []error{errUse, errAll, errStow, errUnstow, errProfile} {
		if !errors.Is(err, machine.ErrNoConfig) {
			t.Errorf("action %d: %v, want ErrNoConfig", i, err)
		}
	}
}

func TestLoadProblems(t *testing.T) {
	for _, c := range []struct {
		name   string
		do     func(t *testing.T, w world.World, a App)
		want   []string
		inSync bool
	}{
		{"a leftover package", func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Extras = nil })
		}, []string{"leftover btop"}, false},
		{"another profile in config.yml", func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Profile = "server" })
		}, []string{"missing starship-lite ~/.config/starship.toml", "missing tmux ~/.tmux.conf",
			"leftover aerospace", "leftover ghostty", "leftover starship"}, false},
		{"gone packages", func(t *testing.T, w world.World, a App) {
			editRepo(t, w, world.Workbench, "[aerospace]", "[aerospace, nope]")
			setConfig(t, a, func(c *machine.Config) { c.Extras = append(c.Extras, "old") })
		}, []string{"gone nope", "gone old"}, false},
		{"a profile that is not there", func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Profile = "nope" })
		}, []string{"profile"}, false},
		{"a loop in the active profile", func(t *testing.T, w world.World, a App) {
			editRepo(t, w, world.Workbench, "base:      {", "base:      { includes: [workbench],")
		}, []string{"profile"}, false},
		{"a loop in another profile", func(t *testing.T, w world.World, a App) {
			editRepo(t, w, world.Workbench, "server:    { includes: [base]", "server:    { includes: [base, server]")
		}, nil, true},
		{"a folder with a bad name", func(t *testing.T, w world.World, a App) {
			write(t, filepath.Join(w.Repo(world.Workbench), "-bad", ".x"), "")
		}, []string{"name"}, true},
		{"many missing files are one problem", func(t *testing.T, w world.World, a App) {
			remove(t, filepath.Join(a.Paths.Home, ".config/nvim"))
		}, []string{"missing nvim"}, false},
		{"one link in the way of many files", func(t *testing.T, w world.World, a App) {
			remove(t, filepath.Join(a.Paths.Home, ".config/nvim"))
			if err := os.Symlink("../old-dotfiles", filepath.Join(a.Paths.Home, ".config/nvim")); err != nil {
				t.Fatal(err)
			}
		}, []string{"conflict nvim ~/.config/nvim"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			c.do(t, w, a)
			s := load(t, a)
			equal(t, "problems", problems(a, s), c.want)
			if s.InSync != c.inSync {
				t.Errorf("InSync %v, want %v", s.InSync, c.inSync)
			}
		})
	}
}

func TestSnapshotPackagesAndProfiles(t *testing.T) {
	a := appOn(t, newWorld(t, "clash"), world.Workbench)
	s := load(t, a)
	here := map[string]string{}
	for _, p := range s.Packages {
		here[p.Name] = p.Here
	}
	for name, want := range map[string]string{"bash": "base", "ghostty": "desktop", "aerospace": "workbench", "btop": Extra, "tmux": ""} {
		if here[name] != want {
			t.Errorf("%s is here for %q, want %q", name, here[name], want)
		}
	}
	lite := s.pkg("starship-lite")
	equal(t, "starship-lite is in", lite.In, []string{"desktop", "server"})
	if nvim := s.pkg("nvim"); nvim.Linked != 3 || len(nvim.Files) != 3 || nvim.Partial() || nvim.State != link.Linked {
		t.Errorf("nvim: %d of %d linked, %v", nvim.Linked, len(nvim.Files), nvim.State)
	}
	for _, p := range s.Profiles {
		clash := p.Name == "desktop" || p.Name == "workbench" || p.Name == "notebook"
		if errors.Is(p.Clash, link.ErrClash) != clash || p.Active != (p.Name == "workbench") || p.Err != nil {
			t.Errorf("%s: clash %v, active %v, err %v", p.Name, p.Clash, p.Active, p.Err)
		}
		if p.Name == "desktop" {
			equal(t, "users of desktop", p.Users, []string{"workbench", "notebook"})
		}
	}

	p := load(t, appOn(t, newWorld(t, "conflict"), world.Workbench)).pkg("nvim")
	if !p.Partial() || p.Linked != 2 || p.State != link.Missing {
		t.Errorf("nvim with one link missing: partial %v, %d linked, %v", p.Partial(), p.Linked, p.State)
	}
}

func TestClashOfFileAndFolder(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Workbench), "odd", ".config", "nvim"), "a file\n")
	_, err := a.Stow(load(t, a), "odd")
	if !errors.Is(err, link.ErrClash) || !strings.Contains(err.Error(), "odd and nvim both have .config/nvim") {
		t.Errorf("got %v", err)
	}
}

// steps lists a plan as "kind package rel".
func steps(c *Change) []string {
	var out []string
	for _, s := range c.Plan.Steps {
		out = append(out, strings.Join(strings.Fields(s.Kind.String()+" "+s.Package+" "+s.Rel), " "))
	}
	return out
}

func TestPlans(t *testing.T) {
	toServer := []string{
		"remove aerospace .aerospace.toml",
		"remove ghostty .config/ghostty/config",
		"remove ghostty .config/ghostty/themes/night",
		"replace starship-lite .config/starship.toml",
		"link tmux .tmux.conf",
	}
	for _, c := range []struct {
		name    string
		config  func(*machine.Config)
		plan    func(App, *Snapshot) (*Change, error)
		steps   []string
		profile string
		extras  []string
	}{
		{"use drops what the profile does not have", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Use(s, "server") }, toServer, "server", []string{"btop"}},
		{"use drops leftovers too", func(c *machine.Config) { c.Extras = nil },
			func(a App, s *Snapshot) (*Change, error) { return a.Use(s, "workbench") },
			[]string{"remove btop .config/btop/btop.conf"}, "workbench", nil},
		{"use forgets an extra that the profile has", func(c *machine.Config) { c.Extras = []string{"tmux", "btop"} },
			func(a App, s *Snapshot) (*Change, error) { return a.Use(s, "server") }, toServer, "server", []string{"btop"}},
		{"stow all is use with the current profile", func(c *machine.Config) { c.Profile = "server" },
			App.StowAll, toServer, "server", []string{"btop"}},
		{"stow all with only extras", func(c *machine.Config) {
			c.Profile, c.Extras = "", []string{"bash", "git", "ssh", "nvim", "starship", "aerospace", "tmux"}
		},
			App.StowAll, []string{"link tmux .tmux.conf"},
			"", []string{"bash", "git", "ssh", "nvim", "starship", "aerospace", "tmux"}},
		{"stow drops nothing and adds an extra", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Stow(s, "tmux", "tmux", "bash") },
			[]string{"link tmux .tmux.conf"}, "workbench", []string{"btop", "tmux"}},
		{"stow of a leftover only makes it an extra", func(c *machine.Config) { c.Extras = nil },
			func(a App, s *Snapshot) (*Change, error) { return a.Stow(s, "btop") }, nil, "workbench", []string{"btop"}},
		{"unstow forgets an extra", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Unstow(s, false, "btop") },
			[]string{"remove btop .config/btop/btop.conf"}, "workbench", nil},
		{"unstow with a copy", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Unstow(s, true, "bash") },
			[]string{"copy out bash .bashrc", "copy out bash .profile"}, "workbench", []string{"btop"}},
		{"unstow forgets an extra that is gone", func(c *machine.Config) { c.Extras = []string{"btop", "old"} },
			func(a App, s *Snapshot) (*Change, error) { return a.Unstow(s, false, "old") }, nil, "workbench", []string{"btop"}},
		{"unstow the profile keeps the extras", nil, App.UnstowProfile, []string{
			"remove aerospace .aerospace.toml", "remove bash .bashrc",
			"remove ghostty .config/ghostty/config", "remove ghostty .config/ghostty/themes/night",
			"remove nvim .config/nvim/init.lua", "remove nvim .config/nvim/lua/config/options.lua", "remove nvim .config/nvim/lua/plugins/lsp.lua",
			"remove starship .config/starship.toml", "remove git .gitconfig", "remove bash .profile", "remove ssh .ssh/config",
		}, "", []string{"btop"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			if c.config != nil {
				setConfig(t, a, c.config)
			}
			ch, err := c.plan(a, load(t, a))
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "steps", steps(ch), c.steps)
			if _, err := a.Apply(ch, nil); err != nil {
				t.Fatal(err)
			}
			cfg, err := machine.Load(a.Paths)
			if err != nil || cfg.Profile != c.profile || cfg.Theme != "catppuccin-macchiato" {
				t.Errorf("config %+v, err %v; want profile %q and the old theme", cfg, err, c.profile)
			}
			equal(t, "extras", cfg.Extras, c.extras)
		})
	}
}

func TestPlanErrors(t *testing.T) {
	for _, c := range []struct {
		name, scenario string
		do             func(*testing.T, world.World, App)
		plan           func(App, *Snapshot) (*Change, error)
		want           []string // parts of the error
	}{
		{"use of an unknown profile", "synced", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Use(s, "nope") }, []string{`"nope"`, "workbench, notebook, server"}},
		{"use of a profile with a clash", "clash", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Use(s, "notebook") }, []string{"starship and starship-lite", ".config/starship.toml"}},
		{"a clash with an extra", "synced", func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Extras = []string{"starship-lite"} })
		}, App.StowAll, []string{"starship and starship-lite"}},
		{"stow clashes with a linked package", "synced", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Stow(s, "starship-lite") }, []string{"starship-lite and starship"}},
		{"stow of an unknown package", "synced", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Stow(s, "nope") }, []string{`"nope"`, "aerospace, bash"}},
		{"unstow of an unknown package", "synced", nil,
			func(a App, s *Snapshot) (*Change, error) { return a.Unstow(s, false, "nope") }, []string{`"nope"`}},
		{"stow all with nothing chosen", "synced", func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Profile, c.Extras = "", nil })
		}, App.StowAll, []string{"choose a profile"}},
		{"unstow profile without one", "synced", func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Profile = "" })
		}, App.UnstowProfile, []string{"no active profile"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.scenario)
			a := appOn(t, w, world.Workbench)
			if c.do != nil {
				c.do(t, w, a)
			}
			_, err := c.plan(a, load(t, a))
			if err == nil {
				t.Fatal("no error")
			}
			for _, part := range c.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%q does not say %q", err, part)
				}
			}
		})
	}
}

// TestUseSkipsAGonePackage: a profile that lists a package the repo does not have links the rest.
func TestUseSkipsAGonePackage(t *testing.T) {
	w := newWorld(t, "synced")
	editRepo(t, w, world.Workbench, "tmux]", "tmux, nope]")
	a := appOn(t, w, world.Workbench)
	ch, err := a.Use(load(t, a), "server")
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "steps", steps(ch), []string{
		"remove aerospace .aerospace.toml",
		"remove ghostty .config/ghostty/config",
		"remove ghostty .config/ghostty/themes/night",
		"replace starship-lite .config/starship.toml",
		"link tmux .tmux.conf",
	})
	if !slices.Contains(ch.Notes, "the package nope of profile server is not in the repo: skipped") {
		t.Errorf("notes %q", ch.Notes)
	}
	apply(t, a, ch, nil)
	s := load(t, a)
	for _, name := range []string{"starship-lite", "tmux", "bash", "git", "ssh", "nvim"} {
		if p := s.pkg(name); p == nil || p.State != link.Linked {
			t.Errorf("%s is not linked: %+v", name, p)
		}
	}
	equal(t, "problems", problems(a, s), []string{"gone nope"})
}

// TestProfileOfGonePackagesIsRefused: a repo on the wrong branch must not unlink the home.
func TestProfileOfGonePackagesIsRefused(t *testing.T) {
	w := newWorld(t, "synced")
	editRepo(t, w, world.Workbench, "includes: [base], packages: [starship-lite, tmux]", "packages: [nope]")
	a := appOn(t, w, world.Workbench)
	setConfig(t, a, func(c *machine.Config) { c.Profile = "server" })
	before := snap(t, a)
	const want = "none of the packages of profile server are in the repo: fix andre.yml, or bring the folders back"
	for _, c := range []struct {
		name string
		plan func(App, *Snapshot) (*Change, error)
	}{
		{"use", func(a App, s *Snapshot) (*Change, error) { return a.Use(s, "server") }},
		{"stow all", App.StowAll},
	} {
		if _, err := c.plan(a, load(t, a)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", c.name, err, want)
		}
	}
	sameTree(t, "home", before, snap(t, a))
}

// TestAPackageUnderAnotherNameIsNotGone: its links work, so stow must not take them for left over.
func TestAPackageUnderAnotherNameIsNotGone(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	if err := os.Rename(filepath.Join(dots, "bash"), filepath.Join(dots, "shell")); err != nil {
		t.Fatal(err)
	}
	symlink(t, "shell", filepath.Join(dots, "bash"))
	before := snap(t, a)
	_, err := a.StowAll(load(t, a))
	wantErr(t, "stow", err, nil, "the package bash of profile base is in the repo under another name, or as a link")
	_, err = a.Use(load(t, a), "server")
	wantErr(t, "use", err, nil, "the package bash of profile base is in the repo under another name, or as a link")
	sameTree(t, "a refused stow wrote", before, snap(t, a))
}

func TestAGoneExtraIsSkipped(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	setConfig(t, a, func(c *machine.Config) { c.Extras = append(c.Extras, "nope") })
	c, err := a.StowAll(load(t, a))
	if err != nil || !slices.Contains(c.Notes, "the extra nope is not in the repo: skipped") {
		t.Errorf("%+v, %v", c, err)
	}
}

// TestStowInAClashingProfile: the package that is linked already can be stowed again; the other cannot.
func TestStowInAClashingProfile(t *testing.T) {
	a := appOn(t, newWorld(t, "clash"), world.Workbench)
	s := load(t, a)
	if c, err := a.Stow(s, "starship"); err != nil || !c.Empty() {
		t.Errorf("starship: %v, err %v; want an empty change", c, err)
	}
	if _, err := a.Stow(s, "starship-lite"); !errors.Is(err, link.ErrClash) {
		t.Errorf("starship-lite: %v, want ErrClash", err)
	}
}

func TestApplySkippedConflictStillSavesTheConfig(t *testing.T) {
	a := appOn(t, newWorld(t, "conflict"), world.Workbench)
	ch, err := a.Use(load(t, a), "notebook")
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.Plan.Answer(0, link.Skip); err != nil {
		t.Fatal(err)
	}
	calls := 0
	rep, err := a.Apply(ch, func(done, total int, s link.Step) { calls++ })
	if err != nil || len(rep.Skipped) != 1 || calls != len(rep.Done) || calls != 3 {
		t.Fatalf("err %v, skipped %d, %d calls for %d steps", err, len(rep.Skipped), calls, len(rep.Done))
	}
	s := load(t, a)
	equal(t, "problems", problems(a, s), []string{"conflict ghostty ~/.config/ghostty/config"})
	if s.Config.Profile != "notebook" {
		t.Errorf("profile %q, want notebook", s.Config.Profile)
	}
}

func TestApplyWhenTheConfigChanged(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	ch, err := a.Use(load(t, a), "server")
	if err != nil {
		t.Fatal(err)
	}
	setConfig(t, a, func(c *machine.Config) { c.Extras = nil })
	if _, err := a.Apply(ch, nil); !errors.Is(err, link.ErrChanged) {
		t.Fatalf("got %v, want ErrChanged", err)
	}
	if _, err := os.Lstat(filepath.Join(a.Paths.Home, ".tmux.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("links were changed: %v", err)
	}

	// A theme is not part of the plan: it stays.
	ch, err = a.Use(load(t, a), "server")
	if err != nil {
		t.Fatal(err)
	}
	setConfig(t, a, func(c *machine.Config) { c.Theme = "nord" })
	if _, err := a.Apply(ch, nil); err != nil {
		t.Fatal(err)
	}
	if c := load(t, a).Config; c.Theme != "nord" || c.Profile != "server" {
		t.Errorf("config %+v, want nord and server", c)
	}
}

func TestApplySaysWhenOnlyTheConfigFails(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	// Save refuses a symlink, and Load follows it.
	file := a.Paths.File()
	if err := os.Rename(file, file+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file+".real", file); err != nil {
		t.Fatal(err)
	}
	ch, err := a.Stow(load(t, a), "tmux")
	if err != nil {
		t.Fatal(err)
	}
	rep, err := a.Apply(ch, nil)
	if err == nil || !strings.Contains(err.Error(), "the links are done, but the config is not saved") || len(rep.Done) != 1 {
		t.Errorf("err %v, done %d", err, len(rep.Done))
	}
}

func TestInitRefusals(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "empty")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(a.Paths.Home, "stuff", "note.txt"), "mine\n")
	for _, c := range []struct {
		name string
		o    InitOptions
		want string
	}{
		{"the home", InitOptions{Folder: "~"}, "is your home"},
		{"a folder that holds the home", InitOptions{Folder: w.Dir}, "is your home"},
		{"a folder with other things", InitOptions{Folder: "~/stuff"}, "holds no packages"},
		{"a profile a new repo does not have", InitOptions{Profile: "server"}, `"server"`},
		{"clone and remote", InitOptions{Clone: "x", Remote: "y"}, "not both"},
		{"remote for a folder that is there", InitOptions{Folder: "~/old-dotfiles", Remote: "y"}, "set its remote with git"},
		{"a profile the folder does not have", InitOptions{Folder: "~/old-dotfiles", Profile: "x"}, `"x"`},
	} {
		if _, err := a.Init(ctx, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	for _, path := range []string{a.Paths.File(), filepath.Join(a.Paths.Home, "dotfiles")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was made: %v", path, err)
		}
	}
}

func TestInitAgain(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	if _, err := a.Init(ctx, InitOptions{}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("got %v, want a refusal that names --force", err)
	}
	for _, c := range []struct {
		folder, repo, profile string
		extras                []string
	}{
		{"", "~/dotfiles", "workbench", []string{"btop"}},
		{"~/old-dotfiles", "~/old-dotfiles", "", nil}, // names of the other repo mean nothing here
	} {
		if _, err := a.Init(ctx, InitOptions{Folder: c.folder, Force: true}); err != nil {
			t.Fatal(err)
		}
		cfg, err := machine.Load(a.Paths)
		if err != nil || cfg.Repo != c.repo || cfg.Profile != c.profile || cfg.Icons != "unicode" {
			t.Errorf("config %+v, err %v; want %+v", cfg, err, c)
		}
		equal(t, "extras", cfg.Extras, c.extras)
		// The links that stow made are known from the first day.
		if known := link.Remembered(a.Paths.State); !slices.Contains(known, filepath.Join(a.Paths.Home, ".config/nvim")) {
			t.Errorf("remembers links in %v", known)
		}
	}
}

// TestStowAllWithoutAProfileDropsNothing: what is linked and not an extra is reported.
func TestStowAllWithoutAProfileDropsNothing(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	// starship-lite takes the only file of starship, so starship is not reported as left.
	setConfig(t, a, func(c *machine.Config) { c.Profile, c.Extras = "", []string{"bash", "nvim", "starship-lite"} })
	ch, err := a.StowAll(load(t, a))
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "steps", steps(ch), []string{"replace starship-lite .config/starship.toml"})
	equal(t, "notes", ch.Notes, []string{"linked, but not an extra, and left as it is: aerospace, btop, ghostty, git, ssh " +
		"(andre stow <package> makes it an extra, andre unstow <package> removes its links)"})
}

func TestLeftoverNamesBothWaysOut(t *testing.T) {
	for profile, want := range map[string]string{
		"workbench": "linked here, but not in the profile or the extras: andre stow btop keeps it, andre stow removes its links",
		"":          "linked here, but not in the profile or the extras: andre stow btop keeps it, andre unstow btop removes its links",
	} {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		setConfig(t, a, func(c *machine.Config) { c.Profile, c.Extras = profile, nil })
		got := ""
		for _, p := range load(t, a).Problems {
			if p.Kind == KindLeftover && p.Package == "btop" {
				got = p.Text
			}
		}
		if got != want {
			t.Errorf("profile %q: %q, want %q", profile, got, want)
		}
	}
}

// TestClashOfFolderAndFile: the package of the profile has the file, the new one needs a folder.
func TestClashOfFolderAndFile(t *testing.T) {
	for _, linked := range []bool{false, true} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		write(t, filepath.Join(w.Repo(world.Workbench), "wfile", ".config", "foo"), "a file\n")
		write(t, filepath.Join(w.Repo(world.Workbench), "pdir", ".config", "foo", "bar"), "in a folder\n")
		editRepo(t, w, world.Workbench, "[aerospace]", "[aerospace, wfile]")
		if linked {
			ch, err := a.StowAll(load(t, a))
			if err == nil {
				_, err = a.Apply(ch, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		_, err := a.Stow(load(t, a), "pdir")
		want := "two packages have the same file: pdir and wfile both have .config/foo: wfile is in profile workbench, take it out in andre.yml first"
		if !errors.Is(err, link.ErrClash) || err.Error() != want {
			t.Errorf("linked %v: %v\nwant %s", linked, err, want)
		}
	}
}

func TestClashSaysWhatToDo(t *testing.T) {
	from := map[string]string{"p": "base", "q": "desktop", "x": Extra}
	for _, c := range []struct{ a, b, want string }{
		{"p", "q", "take one of them out of its profile in andre.yml"},
		{"p", "x", "x is an extra, andre unstow x takes it away"},
		{"x", "new", "x is an extra, andre unstow x takes it away"},
		{"new", "p", "p is in profile base, take it out in andre.yml first"},
		{"q", "new", "q is in profile desktop, take it out in andre.yml first"},
		{"new", "newer", "stow only one of them"},
	} {
		got := clash{a: c.a, b: c.b, rel: ".f"}.text(func(n string) string { return from[n] })
		if want := c.a + " and " + c.b + " both have .f: " + c.want; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestShortErr(t *testing.T) {
	a := App{Paths: machine.Paths{Home: "/h/me"}}
	for text, want := range map[string]string{
		"open /h/me/x: gone":            "open ~/x: gone",
		"/h/me: bad, \"/h/me/y\"":       "~: bad, \"~/y\"",
		"/h/me2/x and /srv/h/me/x stay": "/h/me2/x and /srv/h/me/x stay",
	} {
		if got := a.ShortErr(errors.New(text)).Error(); got != want {
			t.Errorf("%q becomes %q, want %q", text, got, want)
		}
	}
	if a.ShortErr(nil) != nil {
		t.Error("nil became an error")
	}
	w := newWorld(t, "synced")
	a = appOn(t, w, world.Workbench)
	write(t, a.Paths.File(), "repo: ~/dotfiles\nbad: 1\n")
	if _, err := a.Load(context.Background()); err == nil || err.Error() != "~/.config/andre/config.yml: line 2: unknown key bad" {
		t.Errorf("got %v", err)
	}
}

func TestInitForceAndTheOldNames(t *testing.T) {
	both := []string{"profile workbench", "extra btop"}
	for _, c := range []struct {
		name      string
		do        func(t *testing.T, w world.World, a App)
		folder    string
		how, repo string
		forgot    []string
		kept      bool
	}{
		{"the same repo", func(*testing.T, world.World, App) {}, "", Opened, "~/dotfiles", nil, true},
		{"a trailing slash in config.yml", func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Repo = w.Repo(world.Workbench) + "/" })
		}, "~/dotfiles", Opened, "~/dotfiles", nil, true},
		{"reached through a link", func(t *testing.T, w world.World, a App) {
			if err := os.Symlink("dotfiles", filepath.Join(a.Paths.Home, "dots")); err != nil {
				t.Fatal(err)
			}
		}, "~/dots", Opened, "~/dots", nil, true},
		{"no folder is the configured repo", func(t *testing.T, w world.World, a App) {
			if err := os.Rename(w.Repo(world.Workbench), filepath.Join(a.Paths.Home, "dots")); err != nil {
				t.Fatal(err)
			}
			setConfig(t, a, func(c *machine.Config) { c.Repo = "~/dots" })
		}, "", Opened, "~/dots", nil, true},
		{"a moved repo", func(t *testing.T, w world.World, a App) {
			if err := os.Rename(w.Repo(world.Workbench), filepath.Join(a.Paths.Home, "dots")); err != nil {
				t.Fatal(err)
			}
		}, "~/dots", Opened, "~/dots", both, false},
		{"a new repo in the old place", func(t *testing.T, w world.World, a App) {
			remove(t, w.Repo(world.Workbench))
		}, "", Created, "~/dotfiles", both, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			c.do(t, w, a)
			rep, err := a.Init(context.Background(), InitOptions{Folder: c.folder, Force: true})
			if err != nil {
				t.Fatal(err)
			}
			want := machine.Config{Repo: c.repo}
			if c.kept {
				want.Profile, want.Extras = "workbench", []string{"btop"}
			}
			if c.how == Created {
				want.Profile = "base" // the one it was made with
			}
			cfg, err := machine.Load(a.Paths)
			if err != nil || !sameChoice(cfg, want) || rep.How != c.how {
				t.Errorf("%s, config %+v, err %v; want %s, %+v", rep.How, cfg, err, c.how, want)
			}
			equal(t, "forgot", rep.Forgot, c.forgot)
			if len(c.forgot) > 0 && rep.OldRepo != "~/dotfiles" {
				t.Errorf("old repo %q", rep.OldRepo)
			}
		})
	}
}

func TestInitFreshGitRepo(t *testing.T) {
	ctx := context.Background()
	secrets := []string{".env", ".env.*", "*.key", "*.pem", "**/.ssh/id_*", "!**/.ssh/id_*.pub"}
	for _, c := range []struct {
		name             string
		files            map[string]string
		added, uncovered []string
	}{
		{"only .git, as after an interrupted init", nil, []string{".gitignore", "andre.yml"}, nil},
		{"a README", map[string]string{"README.md": "hi\n"}, []string{".gitignore", "andre.yml"}, nil},
		{"a .gitignore of the user", map[string]string{".gitignore": "*.log\n"}, []string{"andre.yml"}, secrets},
		{"a .gitignore with some of it", map[string]string{".gitignore": ".env\n*.key\n"}, []string{"andre.yml"},
			[]string{".env.*", "*.pem", "**/.ssh/id_*", "!**/.ssh/id_*.pub"}},
		{"our own .gitignore", map[string]string{".gitignore": newGitignore}, []string{"andre.yml"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "empty")
			a := appOn(t, w, world.Workbench)
			dir := w.Repo(world.Workbench)
			if err := a.Git.Init(ctx, dir, ""); err != nil {
				t.Fatal(err)
			}
			for name, text := range c.files {
				write(t, filepath.Join(dir, name), text)
			}
			if _, err := a.Init(ctx, InitOptions{Profile: "nope"}); !errors.Is(err, repo.ErrNoProfile) {
				t.Fatalf("got %v, want ErrNoProfile", err)
			}
			if _, err := os.Lstat(filepath.Join(dir, repo.File)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a refused init wrote andre.yml: %v", err)
			}
			rep, err := a.Init(ctx, InitOptions{}) // the first profile is this machine's
			if err != nil || rep.How != Opened || rep.Config.Profile != "base" {
				t.Fatalf("%+v, %v", rep, err)
			}
			equal(t, "added", rep.Added, c.added)
			equal(t, "uncovered", rep.Uncovered, c.uncovered)
			want := map[string]string{repo.File: newSettings, ".gitignore": newGitignore}
			for name, text := range c.files {
				want[name] = text
			}
			for name, text := range want {
				if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != text {
					t.Errorf("%s is %q, err %v", name, got, err)
				}
			}
		})
	}
}

// TestInitLeavesOtherReposAlone: a repo with packages gets no starter files.
func TestInitLeavesOtherReposAlone(t *testing.T) {
	w := newWorld(t, "empty")
	a := appOn(t, w, world.Workbench)
	rep, err := a.Init(context.Background(), InitOptions{Folder: "~/old-dotfiles"})
	if err != nil || rep.Added != nil {
		t.Fatalf("added %q, err %v", rep.Added, err)
	}
	if _, err := os.Lstat(filepath.Join(a.Paths.Home, "old-dotfiles", repo.File)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("andre.yml: %v", err)
	}
}

// TestLoadDoesNotWaitForGit: the links are read also when git hangs, and git does not go on alone.
func TestLoadDoesNotWaitForGit(t *testing.T) {
	was := gitWait
	gitWait = 2 * time.Second // a busy Mac takes a while to start the script
	t.Cleanup(func() { gitWait = was })
	bin := t.TempDir()
	pid := filepath.Join(bin, "pid")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho $$ > "+pid+"\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	a.Git.Env = append(slices.Clone(a.Git.Env), "PATH="+os.Getenv("PATH"))
	start := time.Now()
	s, err := a.Load(context.Background())
	if err != nil || len(s.Packages) == 0 {
		t.Fatalf("%v", err)
	}
	if s.GitErr == nil || !strings.Contains(s.GitErr.Error(), "gave no answer") || time.Since(start) > 10*time.Second {
		t.Errorf("GitErr is %v after %s", s.GitErr, time.Since(start))
	}
	id, err := os.ReadFile(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("kill", "-0", strings.TrimSpace(string(id))).Run(); err == nil {
		t.Error("git still runs")
	}
}

// TestInitWritesNothingIntoAUsedRepo: a git repo is only new when its history says so too.
func TestInitWritesNothingIntoAUsedRepo(t *testing.T) {
	git := func(t *testing.T, w world.World, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir, cmd.Env = dir, w.Env(world.Workbench, "")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	for _, c := range []struct {
		name string
		make func(t *testing.T, w world.World, dir string) InitOptions
		want string
	}{
		{"not checked out", func(t *testing.T, w world.World, dir string) InitOptions {
			git(t, w, w.Home(world.Workbench), "clone", "-q", "--no-checkout", w.Remote(), dir)
			return InitOptions{}
		}, "files of its last commit are missing here: run git restore . in it first"},
		{"a clone on an empty branch", func(t *testing.T, w world.World, dir string) InitOptions {
			git(t, w, w.Remote(), "symbolic-ref", "HEAD", "refs/heads/master")
			return InitOptions{Clone: w.Remote()}
		}, "its branch master is empty, but origin/main is not: run git checkout main in it first"},
		{"a code project", func(t *testing.T, w world.World, dir string) InitOptions {
			git(t, w, w.Home(world.Workbench), "init", "-q", dir)
			write(t, filepath.Join(dir, "README.md"), "x\n")
			write(t, filepath.Join(dir, "main.go"), "package main\n")
			return InitOptions{}
		}, "is not empty, and holds no packages"},
		{"a submodule or worktree", func(t *testing.T, w world.World, dir string) InitOptions {
			write(t, filepath.Join(dir, ".git"), "gitdir: ../x\n")
			write(t, filepath.Join(dir, "README"), "x\n")
			return InitOptions{}
		}, "is not empty, and holds no packages"},
		{"an empty .git folder", func(t *testing.T, w world.World, dir string) InitOptions {
			if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			return InitOptions{}
		}, "not a git repository"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "empty")
			a := appOn(t, w, world.Workbench)
			dir := w.Repo(world.Workbench)
			_, err := a.Init(context.Background(), c.make(t, w, dir))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			for _, name := range []string{repo.File, ".gitignore"} {
				if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s was written: %v", name, err)
				}
			}
		})
	}
}

// TestInitSaysWhichLinkedPackagesCannotStay: starship has the same file as starship-lite of server.
func TestInitSaysWhichLinkedPackagesCannotStay(t *testing.T) {
	w := newWorld(t, "synced")
	rep, err := appOn(t, w, world.Workbench).Init(context.Background(), InitOptions{Profile: "server", Force: true})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "leftover", rep.Leftover, []string{"aerospace", "ghostty"}) // btop is an extra already
	equal(t, "clashing", rep.Clashing, []string{"starship"})
}

func TestInitRefusesURLs(t *testing.T) {
	a := appOn(t, newWorld(t, "empty"), world.Workbench)
	for _, url := range []string{"https://me:pass@example.com/x/y", "git@example.com:x/y", "ssh://example.com/x", "github.com:x/y"} {
		_, err := a.Init(context.Background(), InitOptions{Folder: url})
		if err == nil || err.Error() != "that is a URL, not a folder: clone it with andre init --clone <url>" {
			t.Errorf("%s: %v", url, err)
		}
	}
	for _, folder := range []string{"~/a@b:c", "/srv/a@b:c", "./a@b:c", "a@b", "dots"} {
		if urlLike.MatchString(folder) {
			t.Errorf("%s counts as a URL", folder)
		}
	}
}
