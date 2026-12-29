package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/importer"
)

// killedImport is a machine on which andre was killed while the review of an import was open: the
// lock on the note ends, and nothing else.
func killedImport(t *testing.T, chosen []string, pkg string, o ImportOptions) (a App, before map[string]string) {
	t.Helper()
	a = appOn(t, newWorld(t, "synced"), world.Workbench)
	before = snap(t, a)
	c, _, err := imported(t, a, importer.Source{Dir: "~"}, chosen, pkg, o)
	if err != nil {
		t.Fatal(err)
	}
	if s := load(t, a); len(s.waiting) != 0 {
		t.Errorf("while the review is open: %q", problems(a, s))
	}
	c.note.file.Close()
	return a, before
}

func notes(t *testing.T, a App) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(a.Paths.State, waitingPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestAStoppedImportIsAProblem(t *testing.T) {
	a, before := killedImport(t, []string{".inputrc"}, "readline", ImportOptions{Profile: "workbench"})
	s := load(t, a)
	want := Problem{Kind: KindImport, Package: "readline",
		Text: "a stopped import left .inputrc in the package: import the files again to go on, or take them out"}
	if len(s.Problems) != 1 || s.Problems[0] != want || s.InSync {
		t.Fatalf("in sync %v, %+v", s.InSync, s.Problems)
	}

	// The package has nothing else, so it goes too.
	c, err := a.DropImport(s, "readline")
	apply(t, a, c, err)
	sameTree(t, "after taking it out", before, snap(t, a))
	if got := content(t, filepath.Join(c.Trash, ".inputrc")); got != content(t, filepath.Join(a.Paths.Home, ".inputrc")) {
		t.Errorf("the trash has %q", got)
	}
	s = load(t, a)
	equal(t, "problems", problems(a, s), nil)
	_, err = a.DropImport(s, "readline")
	wantErr(t, "again", err, nil, "no import into readline was stopped")
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	equal(t, "notes", notes(t, a), nil)
}

func TestAStoppedImportIntoAUsedPackage(t *testing.T) {
	a, before := killedImport(t, []string{".inputrc"}, "bash", ImportOptions{})
	c, err := a.DropImport(load(t, a), "bash")
	apply(t, a, c, err)
	sameTree(t, "only the copy goes", before, snap(t, a))
	equal(t, "problems", problems(a, load(t, a)), nil)
}

// TestDropImportTitle: a stopped import that takes its package whole is reviewed as a take out, and
// the package's own delete keeps its title.
func TestDropImportTitle(t *testing.T) {
	a, _ := killedImport(t, []string{".inputrc"}, "readline", ImportOptions{Profile: "workbench"})
	s := load(t, a)
	c, err := a.DropImport(s, "readline")
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Take out of readline" {
		t.Errorf("take out: title %q", c.Title)
	}
	c, err = a.DeletePackage(s, "readline")
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Delete readline" {
		t.Errorf("delete: title %q", c.Title)
	}
}

// TestAStoppedImportGoesOn: the same import again ends it, once it is applied and not before.
func TestAStoppedImportGoesOn(t *testing.T) {
	o := ImportOptions{Profile: "workbench"}
	a, _ := killedImport(t, []string{".inputrc", ".config/zed"}, "mix", o)
	again := func(chosen ...string) *Change {
		t.Helper()
		c, copied, err := imported(t, a, importer.Source{Dir: "~"}, chosen, "mix", o)
		if err != nil || len(copied) != 0 {
			t.Fatalf("copied %q, %v", copied, err)
		}
		return c
	}
	if err := a.UndoImport(again(".inputrc", ".config/zed")); err != nil {
		t.Fatal(err)
	}
	if s := load(t, a); len(s.waiting["mix"]) != 2 {
		t.Errorf("after a cancelled review: %q", problems(a, s))
	}
	apply(t, a, again(".inputrc", ".config/zed"), nil)
	equal(t, "problems", problems(a, load(t, a)), nil)
	equal(t, "notes", notes(t, a), nil)
}

// TestAnImportOfAPartEndsThatPart: without links, only the note itself can say which part it was.
func TestAnImportOfAPartEndsThatPart(t *testing.T) {
	o := ImportOptions{Profile: "server", CopyOnly: true}
	a, _ := killedImport(t, []string{".inputrc", ".config/zed"}, "mix", o)
	c, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".inputrc"}, "mix", o)
	apply(t, a, c, err)
	equal(t, "left", load(t, a).waiting["mix"], []string{".config/zed/settings.json"})
}

func TestTheNoteOfAnImport(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	home := importer.Source{Dir: "~"}
	c, _, err := imported(t, a, home, []string{".inputrc"}, "readline", ImportOptions{Extra: true})
	if err != nil || len(notes(t, a)) != 1 {
		t.Fatalf("%v, notes %q", err, notes(t, a))
	}
	if err := a.UndoImport(c); err != nil {
		t.Fatal(err)
	}
	equal(t, "after a cancelled review", notes(t, a), nil)

	// A copy that was edited stays, and so does the note that says why it is there.
	c, _, err = imported(t, a, home, []string{".inputrc"}, "readline", ImportOptions{Extra: true})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(load(t, a).Repo.PackagesDir, "readline/.inputrc"), "edited\n")
	if err := a.UndoImport(c); err == nil {
		t.Error("an edited copy was taken out")
	}
	c.note.file.Close()
	if got := problems(a, load(t, a)); len(got) != 1 || !strings.HasPrefix(got[0], KindImport+" readline") {
		t.Errorf("problems %q", got)
	}

	// Copies that nothing waits for need no note: that import has no review.
	a = appOn(t, newWorld(t, "synced"), world.Workbench)
	if _, _, err := imported(t, a, home, []string{".inputrc"}, "readline", ImportOptions{CopyOnly: true}); err != nil {
		t.Fatal(err)
	}
	equal(t, "copy only", notes(t, a), nil)

	// One that was killed while it was written is none, and goes with the next action.
	write(t, filepath.Join(a.Paths.State, waitingPrefix+"x"), `{"Repo":`)
	equal(t, "half a note", problems(a, load(t, a)), nil)
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	equal(t, "half a note", notes(t, a), nil)
}

// TestAReviewSaysThatAnotherRepoGetsLinks: a cloned ~/.config/nv is not the user's dotfiles alone.
func TestAReviewSaysThatAnotherRepoGetsLinks(t *testing.T) {
	for _, c := range []struct {
		name, git, live string // what the home has in place of the package's file
		want            []string
	}{
		{"a repo of its own", ".config/nv/.git/HEAD", "x\n", []string{"~/.config/nv is a git repo of its own: 1 of its files becomes a link"}},
		{"a worktree", ".config/nv/.git", "x\n", []string{"~/.config/nv is a git repo of its own: 1 of its files becomes a link"}},
		{"another version", ".config/nv/.git/HEAD", "y\n", []string{"~/.config/nv is a git repo of its own: 1 of its files becomes a link, except what you skip"}},
		{"the home", ".git/HEAD", "x\n", nil},
		{"~/.config", ".config/.git/HEAD", "x\n", nil},
		{"no file there", ".config/nv/.git/HEAD", "", nil},
	} {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		write(t, filepath.Join(load(t, a).Repo.PackagesDir, "nv/.config/nv/lua/init.lua"), "x\n")
		write(t, filepath.Join(a.Paths.Home, c.git), "x")
		if c.live != "" {
			write(t, filepath.Join(a.Paths.Home, ".config/nv/lua/init.lua"), c.live)
		}
		ch, err := a.Stow(load(t, a), "nv")
		if err != nil {
			t.Fatal(err)
		}
		equal(t, c.name, ch.Notes, append([]string{"nv becomes an extra"}, c.want...))
	}
}

func TestACopyOnlyImportSaysWhatStowingDoes(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".config/nv/.git/HEAD"), "x")
	write(t, filepath.Join(a.Paths.Home, ".config/nv/init.lua"), "x\n")
	c, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".config/nv"}, "nv", ImportOptions{CopyOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(c.Notes, "\n"), "stowing nv later replaces these files by links") {
		t.Errorf("notes %q", c.Notes)
	}
	equal(t, "problems", problems(a, load(t, a)), nil)
	if fi, err := os.Lstat(filepath.Join(a.Paths.Home, ".config/nv/init.lua")); err != nil || !fi.Mode().IsRegular() {
		t.Error("the original changed")
	}
}
