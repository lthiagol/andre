package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/importer"
	"andre/internal/link"
)

// importCase is an import that Undo takes out again: prepare sets up the world, and do makes the
// import and applies it. scenario is the world, synced when empty.
type importCase struct {
	name     string
	scenario string
	prepare  func(t *testing.T, w world.World)
	do       func(t *testing.T, a App)
}

var fromHome = importer.Source{Dir: "~"}

// oldRepo is the source of an import from ~/old-dotfiles.
func oldRepo(pkg string) importer.Source { return importer.Source{Dir: "~/old-dotfiles/" + pkg} }

// importApplied makes the import and applies it.
func importApplied(t *testing.T, a App, src importer.Source, chosen []string, pkg string, o ImportOptions) {
	t.Helper()
	c, _, err := imported(t, a, src, chosen, pkg, o)
	apply(t, a, c, err)
}

var importCases = []importCase{
	{name: "one file into a package of the profile", do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".inputrc"}, "bash", ImportOptions{})
	}},
	{name: "several files into a new package", do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".inputrc", "Documents"}, "shell", ImportOptions{})
	}},
	{name: "into a new package of a profile", do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{Profile: "workbench"})
	}},
	{name: "an extra moves to a profile, so the config changes too", do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".inputrc"}, "btop", ImportOptions{Profile: "workbench"})
	}},
	{name: "a folder of the old repo, as an extra", do: func(t *testing.T, a App) {
		importApplied(t, a, oldRepo("vim"), []string{"."}, "vim", ImportOptions{Extra: true})
	}},
	{name: "a file of the old repo into a package of the profile", do: func(t *testing.T, a App) {
		importApplied(t, a, oldRepo("vim"), []string{".vimrc"}, "nvim", ImportOptions{})
	}},
	{name: "a file that was a link to the old repo", scenario: "links", do: func(t *testing.T, a App) {
		importApplied(t, a, oldRepo("vim"), []string{".vimrc"}, "vim", ImportOptions{})
	}},
	{name: "the package came to this machine with the rest of it", prepare: func(t *testing.T, w world.World) {
		write(t, filepath.Join(w.Repo(world.Workbench), "vim", ".vimrc-extra"), "extra\n")
	}, do: func(t *testing.T, a App) {
		importApplied(t, a, oldRepo("vim"), []string{".vimrc"}, "vim", ImportOptions{Extra: true})
	}},
	{name: "all kinds at once: a copy, a link taken off and a link put back", scenario: "links", prepare: func(t *testing.T, w world.World) {
		write(t, filepath.Join(w.Repo(world.Workbench), "vim", ".vimrc-extra"), "extra\n")
	}, do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".vimrc", ".inputrc"}, "vim", ImportOptions{Extra: true})
	}},
	{name: "a file the package had already, which stays", prepare: func(t *testing.T, w world.World) {
		write(t, filepath.Join(w.Repo(world.Workbench), "readline", ".inputrc"), "the repo's\n")
	}, do: func(t *testing.T, a App) {
		c, _, err := imported(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{})
		if err == nil {
			for i := range c.Plan.Conflicts {
				c.Plan.Answer(i, link.KeepRepo)
			}
		}
		apply(t, a, c, err)
	}},
	{name: "a package that was there, but empty, stays", prepare: func(t *testing.T, w world.World) {
		folder(t, filepath.Join(w.Repo(world.Workbench), "readline"))
	}, do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{Profile: "workbench"})
	}},
	{name: "a copy only", do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{CopyOnly: true})
	}},
	{name: "a copy only into the profile of another machine", do: func(t *testing.T, a App) {
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{CopyOnly: true, Profile: "server"})
	}},
}

// start makes the import of x in a new world. It returns the app, the ID of the import's entry, the
// tree before the import and the tree after it.
func (x importCase) start(t *testing.T) (a App, id string, before, after map[string]string) {
	t.Helper()
	scenario := x.scenario
	if scenario == "" {
		scenario = "synced"
	}
	w := newWorld(t, scenario)
	a = appOn(t, w, world.Workbench)
	if x.prepare != nil {
		x.prepare(t, w)
	}
	before = snap(t, a)
	x.do(t, a)
	return a, newest(t, a).ID, before, snap(t, a)
}

// TestUndoImportPutsBack: an import is taken out again. The home, the repo, andre.yml and config.yml
// are as they were before it, and the files are in the trash.
func TestUndoImportPutsBack(t *testing.T) {
	for _, x := range importCases {
		t.Run(x.name, func(t *testing.T) {
			a, id, before, _ := x.start(t)
			c, err := a.Undo(load(t, a), id)
			apply(t, a, c, err)
			sameSettings(t, "after the undo", before, snap(t, a))
			if got := notes(t, a); len(got) != 0 {
				t.Errorf("stopped imports left: %q", got)
			}
		})
	}
}

// TestUndoImportEdited: an edit of the home since the import is the user's: the home keeps it, and
// the trash has the file as it was taken out.
func TestUndoImportEdited(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{})
	id := newest(t, a).ID
	write(t, filepath.Join(a.Paths.Home, ".inputrc"), "edited\n") // the home's link: the edit goes to the package's file
	c, err := a.Undo(load(t, a), id)
	apply(t, a, c, err)
	if got := mustRead(t, filepath.Join(a.Paths.Home, ".inputrc")); got != "edited\n" {
		t.Errorf("the home has %q", got)
	}
	if fi, err := os.Lstat(filepath.Join(a.Paths.Home, ".inputrc")); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the home's file is not a real file: %v, %v", fi, err)
	}
	if got := mustRead(t, filepath.Join(c.Trash, ".inputrc")); got != "edited\n" {
		t.Errorf("the trash has %q", got)
	}
	if exists(filepath.Join(load(t, a).Repo.PackagesDir, "readline")) {
		t.Errorf("readline is still in the repo")
	}
}

// TestUndoImportNewestFirst: two imports into one package are taken out newest first: the older one
// waits for the newer one.
func TestUndoImportNewestFirst(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{})
	first := newest(t, a).ID
	importApplied(t, a, fromHome, []string{"Documents"}, "readline", ImportOptions{})
	second := newest(t, a).ID
	if _, err := a.Undo(load(t, a), first); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "came after it: undo that first") {
		t.Fatalf("the older import: %v", err)
	}
	c, err := a.Undo(load(t, a), second)
	apply(t, a, c, err)
	c, err = a.Undo(load(t, a), first)
	apply(t, a, c, err)
	sameSettings(t, "after both undos", before, snap(t, a))
}

// TestUndoImportRefusals: what cannot be taken out is refused with the reason, and nothing changes.
func TestUndoImportRefusals(t *testing.T) {
	refused := func(t *testing.T, a App, id, want string) {
		t.Helper()
		before := snap(t, a)
		if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
		sameTree(t, "refused", before, snap(t, a))
	}
	repoOf := func(a App) string { return load(t, a).Repo.PackagesDir }
	t.Run("a file is not in the package now", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{})
		id := newest(t, a).ID
		if err := os.Remove(filepath.Join(repoOf(a), "readline", ".inputrc")); err != nil {
			t.Fatal(err)
		}
		refused(t, a, id, ".inputrc is not in readline now")
	})
	t.Run("the package is gone", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		importApplied(t, a, fromHome, []string{".inputrc"}, "shell", ImportOptions{})
		id := newest(t, a).ID
		if err := os.RemoveAll(filepath.Join(repoOf(a), "shell")); err != nil {
			t.Fatal(err)
		}
		refused(t, a, id, "package shell is not in the repo now")
	})
	t.Run("a link of another package leads to a file that leaves", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{})
		id := newest(t, a).ID
		alias := filepath.Join(repoOf(a), "bash", ".inputrc-alias")
		if err := os.Symlink(filepath.Join(repoOf(a), "readline", ".inputrc"), alias); err != nil {
			t.Fatal(err)
		}
		refused(t, a, id, "is a link to readline/.inputrc")
	})
	t.Run("a file that is linked by hand now", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{CopyOnly: true})
		id := newest(t, a).ID
		home := filepath.Join(a.Paths.Home, ".inputrc")
		if err := os.Remove(home); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(repoOf(a), "readline", ".inputrc"), home); err != nil {
			t.Fatal(err)
		}
		refused(t, a, id, ".inputrc is linked to readline now")
	})
}

// TestUndoImportStepsPutBack: an undo of an import that fails at any of its hooks puts back what it
// did; the same undo then ends as the one that ran through. A kill at each hook does the same, after
// the next lock.
func TestUndoImportStepsPutBack(t *testing.T) {
	for _, x := range importCases {
		t.Run(x.name, func(t *testing.T) {
			a, id, _, _ := x.start(t)
			n := 0
			a.hook = func(string) error { n++; return nil }
			c, err := a.Undo(load(t, a), id)
			apply(t, a, c, err)
			undone := snap(t, a)
			for i := range n {
				t.Run(fmt.Sprintf("fails at %d", i), func(t *testing.T) {
					a, id, _, made := x.start(t)
					at := 0
					boom := errors.New("boom")
					a.hook = func(string) error {
						at++
						if at == i+1 {
							return boom
						}
						return nil
					}
					c, err := a.Undo(load(t, a), id)
					if err != nil {
						t.Fatal(err)
					}
					_, err = a.Apply(c, nil)
					if !errors.Is(err, boom) || !strings.HasSuffix(err.Error(), "(everything was put back)") {
						t.Fatalf("err %v", err)
					}
					sameSettings(t, "put back", made, snap(t, a))
					a.hook = nil
					c, err = a.Undo(load(t, a), id)
					apply(t, a, c, err)
					sameSettings(t, "the second try", undone, snap(t, a))
				})
				t.Run(fmt.Sprintf("killed at %d", i), func(t *testing.T) {
					a, id, _, _ := x.start(t)
					at := 0
					a.hook = func(string) error {
						at++
						if at == i+1 {
							panic("killed")
						}
						return nil
					}
					c, err := a.Undo(load(t, a), id)
					if err != nil {
						t.Fatal(err)
					}
					func() {
						defer func() { recover() }()
						a.Apply(c, nil)
					}()
					a.hook = nil
					c, err = a.Undo(load(t, a), id)
					apply(t, a, c, err)
					sameSettings(t, "the second try", undone, snap(t, a))
					if got := notes(t, a); len(got) != 0 {
						t.Errorf("stopped imports left: %q", got)
					}
				})
			}
		})
	}
}

// TestUndoImportStopped: a stop before the first part leaves the home as it was, and the undo goes on
// when it is asked again.
func TestUndoImportStopped(t *testing.T) {
	for _, x := range importCases {
		t.Run(x.name, func(t *testing.T) {
			a, id, _, made := x.start(t)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			a.Stop = ctx
			c, err := a.Undo(load(t, a), id)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Apply(c, nil); !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
			sameSettings(t, "stopped", made, snap(t, a))
			a.Stop = nil
			c, err = a.Undo(load(t, a), id)
			apply(t, a, c, err)
		})
	}
}

// TestUndoImportOrder: the copies go to the trash first, then andre.yml, config.yml, the links, and
// the files leave the package last. A part that the undo does not need is not there.
func TestUndoImportOrder(t *testing.T) {
	partNames := func(c *Change) []string {
		var out []string
		for _, p := range c.parts {
			out = append(out, p.name)
		}
		return out
	}
	t.Run("a new package in a profile", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{Profile: "workbench"})
		c, err := a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "parts", partNames(c), []string{"the copies", "andre.yml", "the links", "the package"})
	})
	t.Run("an extra that moves to a profile: config.yml too", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		importApplied(t, a, fromHome, []string{".inputrc"}, "btop", ImportOptions{Profile: "workbench"})
		c, err := a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "parts", partNames(c), []string{"the copies", "andre.yml", "config.yml", "the links", "the package"})
		equal(t, "notes", c.Notes, []string{"btop becomes an extra"})
	})
}

// TestUndoImportKeptIn: a copy that an import kept is in the log as kept, until the import is undone.
// A kept import that is undone does not keep its copy any more, and one made again does.
func TestUndoImportKeptIn(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{CopyOnly: true})
	id := newest(t, a).ID
	root := load(t, a).Repo.Root
	kept := func() bool {
		list, _, err := a.Activities()
		if err != nil {
			t.Fatal(err)
		}
		return keptIn(list, root, "readline", ".inputrc")
	}
	if !kept() {
		t.Fatal("the copy is not kept in the log")
	}
	c, err := a.Undo(load(t, a), id)
	apply(t, a, c, err)
	if kept() {
		t.Error("the undone import still keeps its copy")
	}
	importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{CopyOnly: true})
	if !kept() {
		t.Error("the import made again does not keep its copy")
	}
}

// TestUndoImportSteps: each kind of step of an import is undone the way it was made: a real file of
// the user comes back as a copy of the package's file, and the other links as they were.
func TestUndoImportSteps(t *testing.T) {
	want := map[string][]string{
		"one file into a package of the profile":                          {"copy out .inputrc"},
		"a file of the old repo into a package of the profile":            {"remove .vimrc"},
		"a file that was a link to the old repo":                          {"put back .vimrc"},
		"the package came to this machine with the rest of it":            {"remove .vimrc", "remove .vimrc-extra"},
		"all kinds at once: a copy, a link taken off and a link put back": {"copy out .inputrc", "remove .vimrc-extra", "put back .vimrc"},
		"a file the package had already, which stays":                     {"put back .inputrc"},
	}
	for _, x := range importCases {
		kinds, ok := want[x.name]
		if !ok {
			continue
		}
		t.Run(x.name, func(t *testing.T) {
			a, id, _, _ := x.start(t)
			c, err := a.Undo(load(t, a), id)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, st := range c.Plan.Steps {
				got = append(got, st.Kind.String()+" "+st.Rel)
			}
			equal(t, "steps", got, kinds)
		})
	}
}

// TestUndoImportAllKinds: the plan of an undo with a copy, a link taken off and a link put back is one
// plan: its paths are the ones the review names, its fingerprint and ID are the same when it is made
// again, and applying it puts back the home.
func TestUndoImportAllKinds(t *testing.T) {
	var x importCase
	for _, y := range importCases {
		if strings.HasPrefix(y.name, "all kinds") {
			x = y
		}
	}
	a, id, before, _ := x.start(t)
	c, err := a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	again, err := a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Plan.Fingerprint() != again.Plan.Fingerprint() || c.ID() != again.ID() {
		t.Errorf("the same undo is not the same plan: %s and %s", c.ID(), again.ID())
	}
	var want []string
	for _, rel := range []string{".inputrc", ".vimrc", ".vimrc-extra"} {
		want = append(want, filepath.Join(a.Paths.Home, rel))
	}
	slices.Sort(want)
	got := planned(c.Plan)
	slices.Sort(got)
	equal(t, "planned", got, want)
	apply(t, a, c, nil)
	sameSettings(t, "after the undo", before, snap(t, a))
}

// TestUndoImportChangedAfterTheReview: a home file that changed after the review is not put back
// over: nothing is changed, and the review has to be made again.
func TestUndoImportChangedAfterTheReview(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{})
	c, err := a.Undo(load(t, a), newest(t, a).ID)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(a.Paths.Home, ".inputrc")
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	write(t, home, "replaced\n")
	before := snap(t, a)
	if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrChanged) {
		t.Fatalf("err %v, want changed", err)
	}
	sameTree(t, "changed since the review", before, snap(t, a))
}

// An import from another folder over a file that the home has: the undo gives the home its own file
// back, not the one that was imported, and says so.
func TestUndoImportOverAFileOfTheHome(t *testing.T) {
	for _, answer := range []link.Answer{link.KeepRepo, link.KeepMine} {
		t.Run(fmt.Sprint(answer), func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			write(t, filepath.Join(a.Paths.Home, ".vimrc"), "the user's own\n")
			before := snap(t, a)
			c, _, err := imported(t, a, oldRepo("vim"), []string{".vimrc"}, "nvim", ImportOptions{})
			if err != nil || len(c.Plan.Conflicts) != 1 {
				t.Fatalf("%v, %+v", err, c)
			}
			if err := c.Plan.Answer(0, answer); err != nil {
				t.Fatal(err)
			}
			apply(t, a, c, nil)
			c, err = a.Undo(load(t, a), newest(t, a).ID)
			if err == nil && slices.Contains(c.Notes, "~/.vimrc gets back what it had before the import") != (answer == link.KeepRepo) {
				t.Errorf("notes %q", c.Notes)
			}
			apply(t, a, c, err)
			sameSettings(t, "after the undo", before, snap(t, a))
		})
	}
}

// The package that an import made stays while a profile lists it.
func TestUndoImportOfAPackageThatAProfileLists(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	importApplied(t, a, fromHome, []string{".inputrc"}, "readline", ImportOptions{})
	id := newest(t, a).ID
	s := load(t, a)
	p, _ := s.Repo.Profile("server")
	if err := a.SaveProfile(s, "server", ProfileEdit{Name: "server", Includes: p.Includes, Packages: append(slices.Clone(p.Packages), "readline")}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "profile server lists readline now") {
		t.Errorf("err %v", err)
	}
}

// An import that was cancelled at once is an entry and its undo: it holds up nothing older.
func TestUndoAfterAnImportThatWasCancelled(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.TakeOut(load(t, a), "bash", []string{".bashrc"})
	apply(t, a, c, err)
	id := newest(t, a).ID
	c, _, err = imported(t, a, fromHome, []string{".inputrc"}, "bash", ImportOptions{CopyOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.UndoImport(c); err != nil {
		t.Fatal(err)
	}
	c, err = a.Undo(load(t, a), id)
	apply(t, a, c, err)
}
