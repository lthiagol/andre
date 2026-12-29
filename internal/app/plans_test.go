package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// laptop is a new profile with an include and a package of its own.
var laptop = ProfileEdit{Name: "laptop", Includes: []string{"base"}, Packages: []string{"tmux"}}

// idPlan is a plan of the repo that a test can make again on a snapshot. pkg is its package, file a
// file of it (relative to the repo) and link a link in the home that it takes: each may be "".
type idPlan struct {
	name string
	plan func(a App, s *Snapshot) (*Change, error)
	pkg  string
	file string
	link string
}

var idPlans = []idPlan{
	{name: "rename", plan: func(a App, s *Snapshot) (*Change, error) { return a.RenamePackage(s, "bash", "shell") },
		pkg: "bash", file: "bash/.bashrc", link: ".bashrc"},
	{name: "delete", plan: func(a App, s *Snapshot) (*Change, error) { return a.DeletePackage(s, "btop") },
		pkg: "btop", file: "btop/.config/btop/btop.conf", link: ".config/btop/btop.conf"},
	{name: "move", plan: func(a App, s *Snapshot) (*Change, error) { return a.MoveFiles(s, "bash", "git", []string{".profile"}) },
		pkg: "bash", file: "bash/.profile", link: ".profile"},
	{name: "take out", plan: func(a App, s *Snapshot) (*Change, error) {
		return a.TakeOut(s, "nvim", []string{".config/nvim/init.lua"})
	}, pkg: "nvim", file: "nvim/.config/nvim/init.lua", link: ".config/nvim/init.lua"},
	{name: "new package", plan: func(a App, s *Snapshot) (*Change, error) { return a.PlanNewPackage(s, "fresh") }},
	{name: "save profile", plan: func(a App, s *Snapshot) (*Change, error) { return a.PlanSaveProfile(s, "", laptop) }},
	{name: "delete profile", plan: func(a App, s *Snapshot) (*Change, error) { return a.PlanDeleteProfile(s, "notebook") }},
}

func planOf(t *testing.T, a App, p idPlan) *Change {
	t.Helper()
	c, err := p.plan(a, load(t, a))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func editYML(t *testing.T, w world.World, text string) {
	t.Helper()
	yml := filepath.Join(w.Repo(world.Workbench), repo.File)
	old, _ := os.ReadFile(yml)
	write(t, yml, string(old)+text)
}

// TestPlanIDs: a plan has the same id when it is made again, and another id after each change that
// makes it do something else.
func TestPlanIDs(t *testing.T) {
	changes := []struct {
		name string
		do   func(t *testing.T, w world.World, a App, p idPlan) bool // false when it does not apply
	}{
		{"a file changed in the package", func(t *testing.T, w world.World, a App, p idPlan) bool {
			if p.file == "" {
				return false
			}
			write(t, filepath.Join(w.Repo(world.Workbench), p.file), "changed\n")
			return true
		}},
		{"a file added to the package", func(t *testing.T, w world.World, a App, p idPlan) bool {
			if p.pkg == "" {
				return false
			}
			write(t, filepath.Join(w.Repo(world.Workbench), p.pkg, ".added"), "new\n")
			return true
		}},
		{"andre.yml edited", func(t *testing.T, w world.World, a App, p idPlan) bool {
			editYML(t, w, "# a note\n")
			return true
		}},
		{"another profile active", func(t *testing.T, w world.World, a App, p idPlan) bool {
			setConfig(t, a, func(c *machine.Config) { c.Profile = "server" })
			return true
		}},
		{"a link removed", func(t *testing.T, w world.World, a App, p idPlan) bool {
			if p.link == "" {
				return false
			}
			remove(t, filepath.Join(a.Paths.Home, p.link))
			return true
		}},
	}
	for _, p := range idPlans {
		t.Run(p.name, func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			id := planOf(t, a, p).ID()
			if len(id) != 16 {
				t.Fatalf("id %q, want 16 hex characters", id)
			}
			if again := planOf(t, a, p).ID(); again != id {
				t.Errorf("the same plan gives id %q, was %q", again, id)
			}
			for _, x := range changes {
				t.Run(x.name, func(t *testing.T) {
					w := newWorld(t, "synced")
					a := appOn(t, w, world.Workbench)
					before := planOf(t, a, p).ID()
					if !x.do(t, w, a, p) {
						t.Skip("not part of this plan")
					}
					if after := planOf(t, a, p).ID(); after == before {
						t.Errorf("the id stays %q", after)
					}
				})
			}
		})
	}
}

// TestPlanStaleIsRefused: a change that another andre made since the plan is refused, and nothing
// is changed.
func TestPlanStaleIsRefused(t *testing.T) {
	t.Run("andre.yml changed for a new profile", func(t *testing.T) {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		c := planOf(t, a, idPlans[5])
		editYML(t, w, "# a note\n")
		before := snap(t, a)
		if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrChanged) {
			t.Fatalf("got %v, want ErrChanged", err)
		}
		sameTree(t, "a refused save wrote", before, snap(t, a))
		if _, ok := load(t, a).Repo.Profile("laptop"); ok {
			t.Error("the profile is in andre.yml")
		}
	})
	t.Run("andre.yml changed for a profile to delete", func(t *testing.T) {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		c := planOf(t, a, idPlans[6])
		editYML(t, w, "# a note\n")
		if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrChanged) {
			t.Fatalf("got %v, want ErrChanged", err)
		}
		if _, ok := load(t, a).Repo.Profile("notebook"); !ok {
			t.Error("the profile was deleted")
		}
	})
	t.Run("a folder with the name made meanwhile", func(t *testing.T) {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		c := planOf(t, a, idPlans[4])
		write(t, filepath.Join(w.Repo(world.Workbench), "fresh", "x"), "x\n")
		before := snap(t, a)
		if _, err := a.Apply(c, nil); err == nil || !strings.Contains(err.Error(), "exists") {
			t.Fatalf("got %v, want a folder that exists", err)
		}
		sameTree(t, "a refused package changed the folder", before, snap(t, a))
	})
}

// TestPlansApply: each plan, applied, gives the tree and the log entry that the action always gave.
func TestPlansApply(t *testing.T) {
	t.Run("new package", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		before := snap(t, a)
		apply(t, a, planOf(t, a, idPlans[4]), nil)
		equal(t, "diff", diff(before, snap(t, a)), []string{"+ dotfiles/fresh"})
		if got := logged(t, a); got.Do != "new-package" || got.Package != "fresh" || got.Title != "New package fresh" {
			t.Errorf("entry %+v", got)
		}
	})
	t.Run("save the active profile under another name", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		before := snap(t, a)
		e := ProfileEdit{Name: "studio", Includes: []string{"desktop"}, Packages: []string{"aerospace"}}
		c, err := a.PlanSaveProfile(load(t, a), "workbench", e)
		apply(t, a, c, err)
		equal(t, "diff", diff(before, snap(t, a)), []string{"~ .config/andre/config.yml", "~ dotfiles/andre.yml"})
		if s := load(t, a); s.Config.Profile != "studio" || !s.InSync {
			t.Errorf("profile %q, in sync %v", s.Config.Profile, s.InSync)
		}
		if got := logged(t, a); got.Do != "save-profile" || got.ProfileBefore.Name != "workbench" || got.ProfileAfter.Name != "studio" {
			t.Errorf("entry %+v", got)
		}
	})
	t.Run("delete a profile", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		before := snap(t, a)
		c := planOf(t, a, idPlans[6])
		apply(t, a, c, nil)
		equal(t, "diff", diff(before, snap(t, a)), []string{"~ dotfiles/andre.yml"})
		if got := logged(t, a); got.Do != "delete-profile" || got.ProfileBefore.Name != "notebook" {
			t.Errorf("entry %+v", got)
		}
	})
}

// wrapped are the actions of the three plans, each called on a snapshot that the test loads.
var wrapped = []struct {
	name string
	do   func(t *testing.T, a App) error
	want string // the end of the error when a part failed
}{
	{"new package", func(t *testing.T, a App) error { return a.NewPackage(load(t, a), "fresh") }, "(everything was put back)"},
	{"save profile", func(t *testing.T, a App) error { return a.SaveProfile(load(t, a), "", laptop) }, "(nothing was saved)"},
	{"save profile under another name", func(t *testing.T, a App) error {
		return a.SaveProfile(load(t, a), "workbench", ProfileEdit{Name: "studio", Includes: []string{"desktop"}})
	}, "(nothing was saved)"},
	{"delete profile", func(t *testing.T, a App) error { return a.DeleteProfile(load(t, a), "notebook") }, "(everything was put back)"},
}

// hookCount runs do once and counts its steps; end is the tree after it.
func hookCount(t *testing.T, do func(t *testing.T, a App) error) (n int, end map[string]string) {
	t.Helper()
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.hook = func(string) error { n++; return nil }
	if err := do(t, a); err != nil {
		t.Fatal(err)
	}
	return n, snap(t, a)
}

// TestPlansFailAtEachPart: a failure at any step puts back what was done, and the same action then
// gives the end state.
func TestPlansFailAtEachPart(t *testing.T) {
	for _, x := range wrapped {
		t.Run(x.name, func(t *testing.T) {
			n, end := hookCount(t, x.do)
			if n < 1 {
				t.Fatalf("only %d steps", n)
			}
			for i := range n {
				t.Run(fmt.Sprint(i), func(t *testing.T) {
					a := appOn(t, newWorld(t, "synced"), world.Workbench)
					before := snap(t, a)
					boom := errors.New("boom")
					at := 0
					a.hook = func(string) error {
						at++
						if at == i+1 {
							return boom
						}
						return nil
					}
					err := x.do(t, a)
					if !errors.Is(err, boom) || !strings.HasSuffix(err.Error(), x.want) {
						t.Fatalf("err %v, want the end %q", err, x.want)
					}
					sameTree(t, "not put back", before, snap(t, a))
					if n := logCount(t, a); n != 0 {
						t.Errorf("%d entries for a change that was put back", n)
					}
					a.hook = nil
					if err := x.do(t, a); err != nil {
						t.Fatal(err)
					}
					sameTree(t, "the second try", end, snap(t, a))
				})
			}
		})
	}
}

// TestPlansKilled: a kill at any step leaves the repo readable, and the note of the change is the
// entry of the log that the next lock writes. A kill before the first write can be done again.
func TestPlansKilled(t *testing.T) {
	for _, x := range wrapped {
		t.Run(x.name, func(t *testing.T) {
			n, end := hookCount(t, x.do)
			for i := range n {
				t.Run(fmt.Sprint(i), func(t *testing.T) {
					a := appOn(t, newWorld(t, "synced"), world.Workbench)
					at := 0
					a.hook = func(string) error {
						at++
						if at == i+1 {
							panic("killed")
						}
						return nil
					}
					func() {
						defer func() { recover() }()
						x.do(t, a)
					}()
					a.hook = nil
					if unlock, err := a.lock(""); err == nil {
						unlock()
					}
					if x.name == "save profile under another name" && i > 0 {
						// andre.yml is saved and config.yml is not: the log says so, and nothing is done again.
						if got := logged(t, a); got.Do != "save-profile" || !got.Partial {
							t.Errorf("entry after the kill %+v", got)
						}
						return
					}
					if err := x.do(t, a); err != nil {
						t.Fatal(err)
					}
					sameTree(t, "the second try", end, snap(t, a))
				})
			}
		})
	}
}

// TestNothingToDo: an edit that changes nothing is an empty change: applying it writes nothing and
// logs nothing.
func TestNothingToDo(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	p := s.Profiles[slices.IndexFunc(s.Profiles, func(p Profile) bool { return p.Name == "workbench" })]
	c, err := a.PlanSaveProfile(s, "workbench", ProfileEdit{Name: p.Name, Includes: p.Includes, Packages: p.Packages})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Empty() {
		t.Fatalf("an edit that changes nothing is not empty: %+v", c.Repo)
	}
	before := snap(t, a)
	apply(t, a, c, nil)
	sameTree(t, "nothing to do wrote", before, snap(t, a))
	if n := logCount(t, a); n != 0 {
		t.Errorf("%d entries for nothing", n)
	}
}

// TestProfileLines: what a save says about andre.yml, for the review.
func TestProfileLines(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.PlanSaveProfile(load(t, a), "", laptop)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "a new profile", c.Repo, []string{
		"andre.yml: new profile laptop", "andre.yml: profile laptop also includes base", "andre.yml: profile laptop also has tmux"})
	apply(t, a, c, nil)
	c, err = a.PlanSaveProfile(load(t, a), "laptop", ProfileEdit{Name: "work", Packages: []string{"nvim"}})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "a profile edited", c.Repo, []string{
		"andre.yml: profile laptop is now called work", "andre.yml: profile work no longer includes base",
		"andre.yml: profile work also has nvim", "andre.yml: profile work no longer has tmux"})
}

// TestSaveEffect: what a save means for this machine, when it uses the profile: the packages that
// it wants or does not want, and how to get them.
func TestSaveEffect(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	p, _ := s.Repo.Profile("workbench")
	c, err := a.PlanSaveProfile(s, "workbench", ProfileEdit{Name: "workbench", Includes: p.Includes, Packages: append(slices.Clone(p.Packages), "tmux")})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "notes", c.Notes, []string{"this machine then wants tmux too: andre stow links it"})
}

// TestEveryPlanHasAnID: a change that the public functions return with parts has an id, so that
// --plan can take it.
func TestEveryPlanHasAnID(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	entries := []struct {
		name string
		plan func() (*Change, error)
	}{
		{"Use", func() (*Change, error) { return a.Use(s, "server") }},
		{"StowAll", func() (*Change, error) { return a.StowAll(s) }},
		{"Stow", func() (*Change, error) { return a.Stow(s, "tmux") }},
		{"Unstow", func() (*Change, error) { return a.Unstow(s, false, "btop") }},
		{"UnstowProfile", func() (*Change, error) { return a.UnstowProfile(s) }},
		{"RenamePackage", func() (*Change, error) { return a.RenamePackage(s, "bash", "shell") }},
		{"DeletePackage", func() (*Change, error) { return a.DeletePackage(s, "btop") }},
		{"TakeOut", func() (*Change, error) { return a.TakeOut(s, "nvim", []string{".config/nvim/init.lua"}) }},
		{"MoveFiles", func() (*Change, error) { return a.MoveFiles(s, "bash", "git", []string{".profile"}) }},
		{"PlanNewPackage", func() (*Change, error) { return a.PlanNewPackage(s, "fresh") }},
		{"PlanLocal", func() (*Change, error) { return a.PlanLocal(s, "git", "tower") }},
		{"PlanSaveProfile", func() (*Change, error) { return a.PlanSaveProfile(s, "", laptop) }},
		{"PlanDeleteProfile", func() (*Change, error) { return a.PlanDeleteProfile(s, "notebook") }},
	}
	// Below, and the two without: the id of an import is that of its ImportPlan.
	covered := []string{"Finish", "Undo", "DropImport", "Keep", "Import", "ImportPlanned"}
	for _, e := range entries {
		covered = append(covered, e.name)
	}
	for m, i := reflect.TypeFor[App](), 0; i < m.NumMethod(); i++ {
		f := m.Method(i)
		if f.Type.NumOut() > 0 && f.Type.Out(0) == reflect.TypeFor[*Change]() && !slices.Contains(covered, f.Name) {
			t.Errorf("App.%s returns a change and has no case here", f.Name)
		}
	}
	for _, e := range entries {
		t.Run(e.name, func(t *testing.T) {
			c, err := e.plan()
			if err != nil {
				t.Fatal(err)
			}
			if len(c.parts) > 0 && c.ID() == "" {
				t.Errorf("a change with %d parts has no id", len(c.parts))
			}
		})
	}
	t.Run("Finish", func(t *testing.T) {
		a, _, _ := stoppedRename(t)
		s := load(t, a)
		c, err := a.Finish(s, onlyStop(t, s))
		if err != nil {
			t.Fatal(err)
		}
		if len(c.parts) > 0 && c.ID() == "" {
			t.Errorf("a change with %d parts has no id", len(c.parts))
		}
	})
	t.Run("Keep", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		keepSetUp(t, a, "btop")
		replaced(t, filepath.Join(a.Paths.Home, keepBtop), "my own\n", 0o644)
		if mustPlanKeep(t, a).ID() == "" {
			t.Error("a keep has no id")
		}
	})
	t.Run("DropImport", func(t *testing.T) {
		a, _ := killedImport(t, []string{".inputrc"}, "readline", ImportOptions{})
		c, err := a.DropImport(load(t, a), "readline")
		if err != nil {
			t.Fatal(err)
		}
		if len(c.parts) > 0 && c.ID() == "" {
			t.Errorf("a change with %d parts has no id", len(c.parts))
		}
	})
	t.Run("Undo", func(t *testing.T) {
		c, err := a.RenamePackage(s, "bash", "shell")
		apply(t, a, c, err)
		list, _, err := a.Activities()
		if err != nil {
			t.Fatal(err)
		}
		u, err := a.Undo(load(t, a), list[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(u.parts) > 0 && u.ID() == "" {
			t.Errorf("an undo with %d parts has no id", len(u.parts))
		}
	})
}

// An extra that another andre added after the plan can clash with what the profile gets: the save is
// refused under the lock.
func TestSaveChecksTheClashWithTheConfigUnderTheLock(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	p, _ := s.Repo.Profile("base")
	twin := filepath.Join(s.Repo.PackagesDir, "bash2")
	write(t, filepath.Join(twin, ".bashrc.d/x"), "x\n")
	write(t, filepath.Join(s.Repo.PackagesDir, "other/.bashrc.d/x"), "y\n")
	s = load(t, a)
	c, err := a.PlanSaveProfile(s, "base", ProfileEdit{Name: "base", Includes: p.Includes, Packages: append(slices.Clone(p.Packages), "bash2")})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := machine.Load(a.Paths)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Extras = append(cfg.Extras, "other")
	if err := machine.Save(a.Paths, cfg); err != nil {
		t.Fatal(err)
	}
	before := snap(t, a)
	if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrClash) || !strings.Contains(err.Error(), "(nothing was saved)") {
		t.Fatalf("err %v, want a clash", err)
	}
	sameTree(t, "refused", before, snap(t, a))
}

// The rename of the active profile is a change of config.yml too: after the apply, and in the entry
// of one that was killed.
func TestRenameOfTheActiveProfileSaysSo(t *testing.T) {
	w := newWorld(t, "synced")
	plan := func(a App) (*Change, error) {
		s := load(t, a)
		p, _ := s.Repo.Profile("workbench")
		return a.PlanSaveProfile(s, "workbench", ProfileEdit{Name: "studio", Includes: p.Includes, Packages: p.Packages})
	}
	a := appOn(t, w, world.Workbench)
	c, err := plan(a)
	apply(t, a, c, err)
	equal(t, "saves", c.Saves(), []string{"profile: workbench → studio"})

	a = appOn(t, newWorld(t, "synced"), world.Workbench)
	killAt(t, a, "the config", plan)
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if x := logged(t, a); !x.Partial || x.Before.Profile != "workbench" || x.After.Profile != "studio" {
		t.Errorf("the entry of the killed rename: partial %v, before %q, after %q", x.Partial, x.Before.Profile, x.After.Profile)
	}
}

// The ID is of the text of andre.yml: a stat does not see an edit behind a link, or one that keeps
// the size and the time.
func TestIDFollowsTheTextOfAndreYml(t *testing.T) {
	for _, linked := range []bool{false, true} {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		yml := load(t, a).repoFile()
		if linked {
			if err := os.Rename(yml, yml+".real"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(yml+".real", yml); err != nil {
				t.Fatal(err)
			}
		}
		id := func() string {
			c, err := a.PlanDeleteProfile(load(t, a), "notebook")
			if err != nil {
				t.Fatal(err)
			}
			return c.ID()
		}
		before := id()
		fi, err := os.Stat(yml)
		if err != nil {
			t.Fatal(err)
		}
		text := content(t, yml)
		edited := strings.Replace(text, "tmux", "btop", 1)
		if edited == text {
			t.Fatal("andre.yml has no tmux: the test looks at nothing")
		}
		if err := os.WriteFile(yml, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(yml, fi.ModTime(), fi.ModTime()); err != nil {
			t.Fatal(err)
		}
		if id() == before {
			t.Errorf("linked %v: the same id after an edit", linked)
		}
	}
}

func TestSaveProfileOrder(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	ids := map[string]bool{}
	for _, order := range []string{"git bash ssh nvim", "nvim ssh git bash", "tmux bash git ssh nvim", "bash git ssh nvim tmux"} {
		c, err := a.PlanSaveProfile(s, "base", ProfileEdit{Name: "base", Packages: strings.Fields(order)})
		if err != nil {
			t.Fatal(err)
		}
		want := "andre.yml: profile base has its packages in another order: " + strings.ReplaceAll(order, " ", ", ")
		if strings.Contains(order, "tmux") {
			want = "andre.yml: profile base also has tmux"
		}
		equal(t, order, c.Repo, []string{want})
		ids[c.ID()] = true
	}
	if len(ids) != 4 {
		t.Errorf("%d ids for 4 orders", len(ids))
	}
}

func TestSaveProfileNamesWhoIncludesIt(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	p, _ := s.Repo.Profile("base")
	c, err := a.PlanSaveProfile(s, "base", ProfileEdit{Name: "root", Packages: p.Packages})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "repo", c.Repo, []string{"andre.yml: profile base is now called root", "andre.yml: base in the includes of desktop, server becomes root"})
}

// The notes for this machine are true for a package that is not in the repo, and for a save that
// mends the active profile.
func TestSaveEffectOfMissingAndBroken(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	yml := load(t, a).repoFile()
	text := content(t, yml)
	write(t, yml, text+"  ghosts:\n    packages: [ghost]\n")
	s := load(t, a)
	p, _ := s.Repo.Profile("workbench")
	c, err := a.PlanSaveProfile(s, "workbench", ProfileEdit{Name: "workbench", Includes: append(slices.Clone(p.Includes), "ghosts"), Packages: p.Packages})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "missing", c.Notes, []string{"the profile then lists ghost, which the repo does not have"})

	broken := strings.Replace(text, "desktop]", "desktop, nope]", 1)
	if i := strings.Index(text, "workbench:"); broken == text {
		broken = text[:i] + strings.Replace(text[i:], "- desktop", "- desktop\n      - nope", 1)
	}
	write(t, yml, broken)
	s = load(t, a)
	c, err = a.PlanSaveProfile(s, "workbench", ProfileEdit{Name: "workbench", Includes: p.Includes, Packages: p.Packages})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "mended", c.Notes, []string{"profile workbench resolves again"})
}

// A save that is refused under the lock says that nothing was saved, like any other.
func TestSaveProfileOnAnotherRepo(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	cfg := s.Config
	cfg.Repo += "-other"
	if err := machine.Save(a.Paths, cfg); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProfile(s, "", laptop); !errors.Is(err, link.ErrChanged) || !strings.HasSuffix(err.Error(), "(nothing was saved)") {
		t.Errorf("err %v", err)
	}
}
