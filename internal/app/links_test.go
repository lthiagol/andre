package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/link"
	"andre/internal/machine"
)

// TestLoadFindsDeadLinksOfAGonePackage: no package leads to the folder any more.
func TestLoadFindsDeadLinksOfAGonePackage(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	conf := filepath.Join(w.Home(world.Workbench), ".config/btop/btop.conf")
	if err := os.Remove(conf); err != nil {
		t.Fatal(err)
	}
	c, err := a.StowAll(load(t, a)) // now andre made the link
	if err == nil {
		_, err = a.Apply(c, nil)
	}
	if err == nil {
		err = os.RemoveAll(filepath.Join(w.Repo(world.Workbench), "btop"))
	}
	if err != nil {
		t.Fatal(err)
	}
	setConfig(t, a, func(c *machine.Config) { c.Extras = nil })
	s := load(t, a)
	if len(s.Stale) != 1 || s.Stale[0].Path != conf || s.InSync {
		t.Errorf("stale %v, in sync %v", s.Stale, s.InSync)
	}
}

// TestTheUsersOwnLinkIsNoLeftover: unstow leaves such a link, so the advice would never end.
func TestTheUsersOwnLinkIsNoLeftover(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	home := w.Home(world.Workbench)
	conf, mine := filepath.Join(home, ".config/btop/btop.conf"), filepath.Join(home, "mine")
	for _, err := range []error{
		os.Symlink(filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/btop.conf"), mine),
		os.Remove(conf),
		os.Symlink(mine, conf),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	setConfig(t, a, func(c *machine.Config) { c.Extras = nil })
	s := load(t, a)
	if p := s.pkg("btop"); p.Linked != 0 || !s.InSync {
		t.Errorf("linked %d, problems %v", p.Linked, s.Problems)
	}
}

func TestStopUndoesTheLinks(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.UnstowProfile(load(t, a))
	if err != nil {
		t.Fatal(err)
	}
	stop, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Stop = stop
	_, err = a.Apply(c, func(done, _ int, _ link.Step) {
		if done == 2 {
			cancel()
		}
	})
	wantErr(t, "apply", err, context.Canceled)
	if got := err.Error(); got != "stopped (everything was put back)" {
		t.Errorf("the error says %q", got)
	}
	a.Stop = nil
	if s := load(t, a); !s.InSync || s.Config.Profile == "" {
		t.Errorf("profile %q, problems %v", s.Config.Profile, s.Problems)
	}
}

func TestCleanUp(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	if rep, err := a.CleanUp(); err != nil || rep.BadJournal != "" || exists(a.Paths.State) {
		t.Errorf("with nothing to do: %+v, %v", rep, err)
	}
	write(t, filepath.Join(a.Paths.State, "journal"), "\n{\"Base\": 7}\n")
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.CleanUp()
	wantErr(t, "while another works", err, link.ErrLocked)
	unlock()
	rep, err := a.CleanUp()
	if err != nil || rep.BadJournal == "" || link.Interrupted(a.Paths.State) {
		t.Errorf("after a killed run: %+v, %v", rep, err)
	}
}

// The packages can be in a folder of the repo: the state folder may not be next to it either.
func TestStateFolderBesideThePackages(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	root := s.Repo.Root
	names := slices.Clone(s.Repo.Packages)
	if err := os.Mkdir(filepath.Join(root, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if err := os.Rename(filepath.Join(root, name), filepath.Join(root, "home", name)); err != nil {
			t.Fatal(err)
		}
	}
	yml, err := os.ReadFile(filepath.Join(root, "andre.yml"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "andre.yml"), strings.Replace(string(yml), "\npackages: .", "\npackages: home", 1))
	c, err := a.StowAll(load(t, a))
	if err != nil {
		t.Fatal(err)
	}
	a.Paths.State = filepath.Join(root, "state")
	_, err = a.Apply(c, nil)
	wantErr(t, "apply", err, nil, "is in the repo", "nothing was changed")
}

func TestSetTheme(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	was := load(t, a).Config
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	wantErr(t, "while another works", a.SetTheme("nord"), link.ErrLocked, "the theme is not saved")
	unlock()
	if err := a.SetTheme("nord"); err != nil {
		t.Fatal(err)
	}
	if now := load(t, a).Config; now.Theme != "nord" || now.Profile != was.Profile || len(now.Extras) != len(was.Extras) {
		t.Errorf("config is %+v, was %+v", now, was)
	}
}

// TestKeepMineReadsTheWholeFile: a key can be at the end of a long file.
func TestKeepMineReadsTheWholeFile(t *testing.T) {
	w := newWorld(t, "conflict")
	a := appOn(t, w, world.Workbench)
	live := filepath.Join(a.Paths.Home, ".config/ghostty/config")
	write(t, live, strings.Repeat("# a long comment\n", 30_000)+"api_key = abcdefghijklmnop\n")
	c, err := a.StowAll(load(t, a))
	if err != nil {
		t.Fatal(err)
	}
	if why := c.SecretFor(0); !strings.Contains(why, "api_key") {
		t.Errorf("secret %q in %s", why, c.Plan.Conflicts[0].File.Target)
	}
}
