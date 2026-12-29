package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/importer"
	"andre/internal/link"
)

// replaced is what a program does when it saves a file: it writes the new file beside the path and
// renames it over the path, so that a link there is gone.
func replaced(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// keepBtop is the file of the btop package that the synced world links, under the home.
const keepBtop = ".config/btop/btop.conf"

// keepSetUp makes the link of rel that andre left, by unstowing the package and stowing it again.
func keepSetUp(t *testing.T, a App, pkg string) {
	t.Helper()
	ch, err := a.Unstow(load(t, a), false, pkg)
	apply(t, a, ch, err)
	ch, err = a.Stow(load(t, a), pkg)
	apply(t, a, ch, err)
}

// TestChangedDetection: a file is changed when the log says that andre left a link of the package there,
// and a program put its own file in the place. A plain conflict is one that the log does not show.
func TestChangedDetection(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(t *testing.T, a App)
		file string // under the home
		want []string
	}{
		{name: "no log", file: keepBtop,
			want: []string{"conflict btop ~/.config/btop/btop.conf"}},
		{name: "a stow", do: func(t *testing.T, a App) { keepSetUp(t, a, "btop") }, file: keepBtop,
			want: []string{"changed btop ~/.config/btop/btop.conf"}},
		{name: "a use", do: func(t *testing.T, a App) {
			ch, err := a.Use(load(t, a), "server")
			apply(t, a, ch, err)
			ch, err = a.Use(load(t, a), world.Workbench)
			apply(t, a, ch, err)
		}, file: ".config/ghostty/config",
			want: []string{"changed ghostty ~/.config/ghostty/config"}},
		{name: "keep mine, then the program again", do: func(t *testing.T, a App) {
			keepSetUp(t, a, "btop")
			replaced(t, filepath.Join(a.Paths.Home, keepBtop), "first\n", 0o644)
			ch, err := a.Keep(load(t, a), filepath.Join(a.Paths.Home, keepBtop))
			apply(t, a, ch, err)
		}, file: keepBtop,
			want: []string{"changed btop ~/.config/btop/btop.conf"}},
		{name: "a rename of the package", do: func(t *testing.T, a App) {
			keepSetUp(t, a, "btop")
			ch, err := a.RenamePackage(load(t, a), "btop", "top")
			apply(t, a, ch, err)
		}, file: keepBtop,
			want: []string{"changed top ~/.config/btop/btop.conf"}},
		{name: "a rename while the file was replaced already", do: func(t *testing.T, a App) {
			keepSetUp(t, a, "btop")
			replaced(t, filepath.Join(a.Paths.Home, keepBtop), "first\n", 0o644)
			ch, err := a.RenamePackage(load(t, a), "btop", "top")
			apply(t, a, ch, err)
		}, file: keepBtop,
			want: []string{"changed top ~/.config/btop/btop.conf"}},
		{name: "an undo of a keep", do: func(t *testing.T, a App) {
			keepSetUp(t, a, "btop")
			replaced(t, filepath.Join(a.Paths.Home, keepBtop), "first\n", 0o644)
			ch, err := a.Keep(load(t, a))
			apply(t, a, ch, err)
			ch, err = a.Undo(load(t, a), newest(t, a).ID)
			apply(t, a, ch, err)
		}, file: keepBtop,
			want: []string{"changed btop ~/.config/btop/btop.conf"}},
		{name: "links that init found", do: func(t *testing.T, a App) {
			if _, err := a.Init(t.Context(), InitOptions{Folder: "~/dotfiles", Profile: "server", Force: true}); err != nil {
				t.Fatal(err)
			}
		}, file: ".bashrc",
			want: []string{"changed bash ~/.bashrc", "missing starship-lite ~/.config/starship.toml", "missing tmux ~/.tmux.conf",
				"leftover aerospace", "leftover ghostty", "leftover starship"}},
		{name: "an undo of an unstow", do: func(t *testing.T, a App) {
			ch, err := a.Unstow(load(t, a), false, "btop")
			apply(t, a, ch, err)
			ch, err = a.Undo(load(t, a), newest(t, a).ID)
			apply(t, a, ch, err)
		}, file: keepBtop,
			want: []string{"changed btop ~/.config/btop/btop.conf"}},
		{name: "a broken line in the log", do: func(t *testing.T, a App) {
			keepSetUp(t, a, "btop")
			appendLine(t, a.activityFile(), "{not an entry")
		}, file: keepBtop,
			want: []string{"changed btop ~/.config/btop/btop.conf"}},
		{name: "unstow, then a file of its own", do: func(t *testing.T, a App) {
			ch, err := a.Unstow(load(t, a), false, "ghostty")
			apply(t, a, ch, err)
		}, file: ".config/ghostty/config",
			want: []string{"conflict ghostty ~/.config/ghostty/config", "missing ghostty ~/.config/ghostty/themes/night"}},
		{name: "a log of another repo", do: func(t *testing.T, a App) {
			x := Activity{Do: "links", Repo: "/elsewhere/dotfiles", Title: "Stow btop",
				Steps: []ActivityStep{{Kind: "link", Package: "btop", Target: filepath.Join(a.Paths.Home, keepBtop)}}}
			if err := a.appendActivity(x); err != nil {
				t.Fatal(err)
			}
		}, file: keepBtop,
			want: []string{"conflict btop ~/.config/btop/btop.conf"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			if c.do != nil {
				c.do(t, a)
			}
			replaced(t, filepath.Join(a.Paths.Home, c.file), "my own\n", 0o644)
			equal(t, "problems", problems(a, load(t, a)), c.want)
		})
	}
}

// appendLine adds a line to a file of the state folder, as a killed write would leave it.
func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestKeepTakesTheFileIn: keep puts the program's file in the repo, links the home to it again, and
// keeps the repo's old version in the backup, which the entry names.
func TestKeepTakesTheFileIn(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	keepSetUp(t, a, "btop")
	file := filepath.Join(a.Paths.Home, keepBtop)
	source := filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/btop.conf")
	old := content(t, source)
	replaced(t, file, "new = true\n", 0o644)

	s := load(t, a)
	c, err := a.Keep(s, file, file) // a path given twice is one file
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Keep ~/"+keepBtop {
		t.Errorf("title %q", c.Title)
	}
	if c.saves() || len(c.parts) > 0 { // the profile and the extras stay as they are
		t.Error("keep changes config.yml")
	}
	equal(t, "repo lines", c.Repo, []string{"with keep mine, ~/dotfiles/btop/.config/btop/btop.conf becomes your file, for every machine with btop; the version of the repo goes to the backup"})
	apply(t, a, c, nil)

	if got := content(t, source); got != "new = true\n" {
		t.Errorf("the repo has %q", got)
	}
	if target, err := os.Readlink(file); err != nil || filepath.Join(filepath.Dir(file), target) != source {
		t.Errorf("the home has a link to %q (%v), want %q", target, err, source)
	}
	// The backup has the repo's old version, and the program's file that the link replaced.
	var backedUp string
	for _, sv := range newest(t, a).Saved {
		if sv.Path == source {
			backedUp = content(t, sv.Copy)
		}
	}
	if backedUp != old {
		t.Errorf("the backup has %q for the repo's old version, want %q", backedUp, old)
	}
	equal(t, "problems after", problems(a, load(t, a)), nil)
}

// TestChangedAfterASyncPulledIt: a file that a pull brought in, and that a stow then linked, is changed
// when a program replaces the link.
func TestChangedAfterASyncPulledIt(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Server), "nvim/.config/nvim/new.lua"), "x\n")
	serverPushes(t, w, a, "from the server")
	s := load(t, a)
	if rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m"}); err != nil || !rep.Relink {
		t.Fatalf("sync: %+v, %v", rep, err)
	}
	ch, err := a.StowAll(load(t, a))
	apply(t, a, ch, err)
	replaced(t, filepath.Join(a.Paths.Home, ".config/nvim/new.lua"), "mine\n", 0o644)
	equal(t, "problems", problems(a, load(t, a)), []string{"changed nvim ~/.config/nvim/new.lua"})
}

// TestCandidateIsAPlainFileInItsPlace: only a regular file where the link of a package goes is changed.
// A folder, a link, or a file behind a folder that is linked is a plain conflict.
func TestCandidateIsAPlainFileInItsPlace(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "repo", "btop.conf")
	write(t, src, "repo\n")
	live := filepath.Join(dir, "home", "btop.conf")
	write(t, live, "mine\n")
	s := &Snapshot{Packages: []Package{{Name: "btop", Here: Extra}}}
	f := link.File{Package: "btop", State: link.Conflict, Source: src, Target: live, At: live}
	if !s.candidate(f) {
		t.Fatal("a regular file in the place of the link is not a candidate")
	}
	behind := f
	behind.At = filepath.Dir(live)
	if s.candidate(behind) {
		t.Error("a file behind a linked folder is a candidate")
	}
	inTheWay := filepath.Join(dir, "home", "folder")
	folder(t, inTheWay)
	if g := (link.File{Package: "btop", State: link.Conflict, Source: src, Target: inTheWay, At: inTheWay}); s.candidate(g) {
		t.Error("a folder in the place of the link is a candidate")
	}
	foreign := filepath.Join(dir, "home", "foreign")
	if err := os.Symlink(src, foreign); err != nil {
		t.Fatal(err)
	}
	if g := (link.File{Package: "btop", State: link.Conflict, Source: src, Target: foreign, At: foreign}); s.candidate(g) {
		t.Error("a link that is not andre's is a candidate")
	}
}

// TestKeepAllChangedFiles: with no path, every changed file is kept, in one change.
func TestKeepAllChangedFiles(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	keepSetUp(t, a, "btop")
	ch, err := a.Use(load(t, a), "server")
	apply(t, a, ch, err)
	ch, err = a.Use(load(t, a), world.Workbench)
	apply(t, a, ch, err)
	replaced(t, filepath.Join(a.Paths.Home, keepBtop), "btop\n", 0o644)
	replaced(t, filepath.Join(a.Paths.Home, ".config/ghostty/config"), "ghostty\n", 0o644)

	c, err := a.Keep(load(t, a))
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Keep 2 changed files" {
		t.Errorf("title %q", c.Title)
	}
	apply(t, a, c, nil)
	if got := content(t, filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/btop.conf")); got != "btop\n" {
		t.Errorf("btop in the repo: %q", got)
	}
	if got := content(t, filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/config")); got != "ghostty\n" {
		t.Errorf("ghostty in the repo: %q", got)
	}
	equal(t, "problems after", problems(a, load(t, a)), nil)
}

// TestKeepRefusesWhatIsNotChanged: each path that is not a changed file is named with its reason, and
// one such path refuses all of them: nothing is changed.
func TestKeepRefusesWhatIsNotChanged(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	keepSetUp(t, a, "btop")
	home := a.Paths.Home
	replaced(t, filepath.Join(home, keepBtop), "btop\n", 0o644)
	replaced(t, filepath.Join(home, ".config/ghostty/config"), "own\n", 0o644)
	gitconfig := filepath.Join(home, ".gitconfig")
	remove(t, gitconfig)
	write(t, gitconfig, content(t, filepath.Join(w.Repo(world.Workbench), "git/.gitconfig")))
	before := snap(t, a)
	logged := logCount(t, a)

	starship := filepath.Join(home, ".config/starship.toml")
	notes := filepath.Join(home, "notes.txt")
	_, err := a.Keep(load(t, a), filepath.Join(home, keepBtop), starship, filepath.Join(home, ".config/ghostty/config"), gitconfig, notes, starship)
	want := "~/.config/starship.toml: linked already\n" +
		"~/.config/ghostty/config: a plain conflict: andre stow ghostty asks which one to keep\n" +
		"~/.gitconfig: the same content as the repo: andre stow git\n" +
		"~/notes.txt: not a file of a package here"
	if err == nil || err.Error() != want {
		t.Errorf("err %v\nwant %q", err, want)
	}
	sameTree(t, "the home", before, snap(t, a))
	if n := logCount(t, a); n != logged {
		t.Errorf("the log has %d entries, want %d", n, logged)
	}
}

// TestKeepNothingToKeep: with no path and no changed file, and with a path that is not changed, Keep says so.
func TestKeepNothingToKeep(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	if _, err := a.Keep(load(t, a)); err == nil || err.Error() != "no file of this machine was replaced by a program: nothing to keep" {
		t.Errorf("err %v", err)
	}
	btop := filepath.Join(a.Paths.Home, keepBtop)
	if _, err := a.Keep(load(t, a), btop, btop); err == nil || err.Error() != "~/"+keepBtop+": linked already" {
		t.Errorf("err %v", err)
	}
}

// TestKeepSecretIsTheUsersToAnswer: a file that may be a secret stays unanswered, and Apply refuses to
// put it in the repo until the user says so.
func TestKeepSecretIsTheUsersToAnswer(t *testing.T) {
	w := newWorld(t, "secret")
	a := appOn(t, w, world.Workbench)
	key := filepath.Join(a.Paths.Home, ".ssh/id_demo")
	ch, err := a.Stow(load(t, a), "ssh")
	apply(t, a, ch, err)
	replaced(t, key, "-----BEGIN OPENSSH PRIVATE KEY-----\nTOKEN-9c1e, fake, for tests only\n-----END OPENSSH PRIVATE KEY-----\n", 0o600)
	source := filepath.Join(w.Repo(world.Workbench), "ssh/.ssh/id_demo")
	was := content(t, source)

	c, err := a.Keep(load(t, a), key)
	if err != nil {
		t.Fatal(err)
	}
	if c.SecretFor(0) == "" || c.Plan.Conflicts[0].Answer != link.Unanswered {
		t.Fatalf("the secret is not left to the user: why %q, answer %v", c.SecretFor(0), c.Plan.Conflicts[0].Answer)
	}
	if err := c.Plan.Answer(0, link.KeepMine); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apply(c, nil); !errors.Is(err, importer.ErrSecret) {
		t.Fatalf("apply: %v, want the secret refusal", err)
	}
	if content(t, source) != was {
		t.Error("the repo changed after the refusal")
	}
	c.SecretsOK = true
	apply(t, a, c, nil)
	if content(t, source) == was {
		t.Error("the repo has the old key")
	}
}

// TestKeepNotesANewerRepoFile: when the repo's file is newer than the live one, the plan says to look at
// both first, since keep would take back a change that someone pulled.
func TestKeepNotesANewerRepoFile(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	keepSetUp(t, a, "btop")
	file := filepath.Join(a.Paths.Home, keepBtop)
	replaced(t, file, "mine\n", 0o644)
	source := filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/btop.conf")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(source, later, later); err != nil {
		t.Fatal(err)
	}
	c, err := a.Keep(load(t, a), file)
	if err != nil {
		t.Fatal(err)
	}
	note := "~/" + keepBtop + ": the repo's version is newer than yours, and keep replaces it: look at both first"
	if !contains(c.Notes, note) {
		t.Errorf("notes %q, want %q", c.Notes, note)
	}
}

// TestKeepRefusesAFileChangedAgain: a file that changes after the plan is refused by Apply, and nothing
// is changed.
func TestKeepRefusesAFileChangedAgain(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	keepSetUp(t, a, "btop")
	file := filepath.Join(a.Paths.Home, keepBtop)
	replaced(t, file, "first\n", 0o644)
	c, err := a.Keep(load(t, a), file)
	if err != nil {
		t.Fatal(err)
	}
	replaced(t, file, "second\n", 0o644)
	before := snap(t, a)
	if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrChanged) {
		t.Fatalf("apply: %v, want ErrChanged", err)
	}
	sameTree(t, "the home and the repo", before, snap(t, a))
}

// TestKeepKeepsTheExecBit: the file's mode goes into the repo with it, so a script stays a script.
func TestKeepKeepsTheExecBit(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	keepSetUp(t, a, "btop")
	file := filepath.Join(a.Paths.Home, keepBtop)
	replaced(t, file, "#!/bin/sh\n", 0o755)
	apply(t, a, mustKeep(t, a, file), nil)
	fi, err := os.Stat(filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/btop.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("the repo has mode %v, want 0755", fi.Mode().Perm())
	}
}

// TestUndoOfKeep: undo puts the home and the repo back as they were before the keep.
func TestUndoOfKeep(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	keepSetUp(t, a, "btop")
	file := filepath.Join(a.Paths.Home, keepBtop)
	replaced(t, file, "new = true\n", 0o644)
	before := snap(t, a)
	apply(t, a, mustKeep(t, a, file), nil)
	apply(t, a, mustUndo(t, a, newest(t, a).ID), nil)
	sameTree(t, "the home and the repo", before, snap(t, a))
}

// mustKeep is Keep of the snapshot as it is now, for a test that does not look at the plan.
func mustKeep(t *testing.T, a App, paths ...string) *Change {
	t.Helper()
	c, err := a.Keep(load(t, a), paths...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// mustUndo is Undo of the snapshot as it is now.
func mustUndo(t *testing.T, a App, id string) *Change {
	t.Helper()
	c, err := a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// contains says whether list has s.
func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// What leftPackage takes from entries that no test above makes.
func TestLeftPackageOfOddEntries(t *testing.T) {
	step := func(kind string) []ActivityStep { return []ActivityStep{{Kind: kind, Package: "a", Target: "/h/x"}} }
	made := Activity{ID: "1", Repo: "/r", Do: "links", Steps: step("link")}
	for _, c := range []struct {
		name string
		list []Activity // newest first
		want string
	}{
		{"a kind of a later andre", []Activity{{ID: "1", Repo: "/r", Do: "links", Steps: step("new kind")}}, ""},
		{"found by init, unlinked since", []Activity{{ID: "2", Repo: "/r", Do: "links", Steps: step(link.KindRemove.String())},
			{ID: "1", Repo: "/r", Do: "init", Found: []FoundLink{{"a", "/h/x"}}}}, ""},
		{"found by init, unlinked, and that undone in vain", []Activity{{ID: "3", Repo: "/r", Do: "undo", Undoes: "2", Steps: step(link.KindRemove.String())},
			{ID: "2", Repo: "/r", Do: "links", Steps: step(link.KindRemove.String())},
			{ID: "1", Repo: "/r", Do: "init", Found: []FoundLink{{"a", "/h/x"}}}}, "a"},
		{"another repo had the place since", []Activity{{ID: "2", Repo: "/other", Do: "links", Steps: step("link")}, made}, ""},
		{"another repo renamed a package", []Activity{{ID: "2", Repo: "/other", Do: "rename", Package: "a", To: "b"}, made}, "a"},
		{"a rename", []Activity{{ID: "2", Repo: "/r", Do: "rename", Package: "a", To: "b"}, made}, "b"},
		{"a rename that was undone", []Activity{{ID: "3", Repo: "/r", Do: "undo", Undoes: "2"}, {ID: "2", Repo: "/r", Do: "rename", Package: "a", To: "b"}, made}, "a"},
		{"a rename with the link, undone when a program had replaced it", []Activity{{ID: "3", Repo: "/r", Do: "undo", Undoes: "2"},
			{ID: "2", Repo: "/r", Do: "rename", Package: "a", To: "b", Steps: []ActivityStep{{Kind: "replace", Package: "b", Target: "/h/x"}}}, made}, "a"},
		{"a rename that was undone in part", []Activity{{ID: "3", Repo: "/r", Do: "undo", Undoes: "2", Partial: true},
			{ID: "2", Repo: "/r", Do: "rename", Package: "a", To: "b"}, made}, "b"},
		{"a rename that was stopped, and put back", []Activity{{ID: "2", Repo: "/r", Do: "rename", Package: "a", To: "gone", Partial: true}, made}, "a"},
		{"a rename that was stopped after the folder", []Activity{{ID: "2", Repo: "/r", Do: "rename", Package: "old", To: "a", Partial: true},
			{ID: "1", Repo: "/r", Do: "links", Steps: []ActivityStep{{Kind: "link", Package: "old", Target: "/h/x"}}}}, "a"},
		{"a move", []Activity{{ID: "2", Repo: "/r", Do: "move", Package: "a", To: "b", Files: []string{"x"}}, made}, "b"},
		{"a move of another file", []Activity{{ID: "2", Repo: "/r", Do: "move", Package: "a", To: "b", Files: []string{"y"}}, made}, "a"},
		{"a first link that was undone", []Activity{{ID: "3", Repo: "/r", Do: "undo", Undoes: "2", Steps: step(link.KindRemove.String())},
			{ID: "2", Repo: "/r", Do: "links", Steps: step("link")}, made}, ""},
		{"a link in a folder", []Activity{{ID: "2", Repo: "/r", Do: "links", Steps: []ActivityStep{{Kind: "replace", Target: "/h", Folder: true, Inside: []string{"x", "y"},
			Links: []FoundLink{{"b", "/h/x"}}}}}, made}, "b"},
		{"a copy in a folder", []Activity{{ID: "2", Repo: "/r", Do: "links", Steps: []ActivityStep{{Kind: "copy out", Target: "/h", Folder: true, Inside: []string{"x", "y"}}}}, made}, ""},
		{"a folder without the file", []Activity{{ID: "2", Repo: "/r", Do: "links", Steps: []ActivityStep{{Kind: "copy out", Target: "/h", Folder: true, Inside: []string{"y"}}}}, made}, "a"},
	} {
		if got, _ := leftPackage(c.list, "/r", "/h", "/h/x", func(name string) bool { return name == "a" }); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Two packages can have a file for the same place: only the one whose link was replaced has changed.
func TestKeepTakesTheFileOfTheRightPackage(t *testing.T) {
	const rel = ".config/starship.toml"
	for _, both := range []bool{false, true} { // whether starship-lite is wanted too, which is a clash
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		keepSetUp(t, a, "starship")
		if both {
			yml := load(t, a).repoFile()
			write(t, yml, strings.Replace(content(t, yml), "aerospace", "aaa, aerospace", 1))
			write(t, filepath.Join(load(t, a).Repo.PackagesDir, "aaa", rel), "of aaa\n")
		}
		path := filepath.Join(a.Paths.Home, rel)
		replaced(t, path, "my own\n", 0o644)
		for _, paths := range [][]string{nil, {path}} {
			c, err := a.Keep(load(t, a), paths...)
			if err != nil {
				t.Fatalf("both %v, paths %v: %v", both, paths, err)
			}
			if len(c.Plan.Conflicts) != 1 || c.Plan.Conflicts[0].File.Package != "starship" {
				t.Errorf("both %v, paths %v: %+v", both, paths, c.Plan.Conflicts)
			}
		}
	}
}

// A folder that stow linked whole becomes a real one with a link for each file: a file that a program
// replaces there later has changed.
func TestChangedInAFolderThatWasOneLink(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	path := filepath.Join(a.Paths.Home, keepBtop)
	dir := filepath.Dir(path)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(load(t, a).Repo.PackagesDir, "btop/.config/btop"), dir); err != nil {
		t.Fatal(err)
	}
	c, err := a.Stow(load(t, a), "btop")
	if err == nil {
		for i := range c.Plan.Conflicts {
			err = errors.Join(err, c.Plan.Answer(i, link.KeepRepo))
		}
	}
	apply(t, a, c, err)
	replaced(t, path, "my own\n", 0o644)
	equal(t, "problems", problems(a, load(t, a)), []string{"changed btop ~/.config/btop/btop.conf"})
}

// The undo of an unfold leaves the links in the real folder: a file that is replaced there is changed.
func TestChangedAfterTheUndoOfAnUnfold(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	path := filepath.Join(a.Paths.Home, keepBtop)
	dir := filepath.Dir(path)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../dotfiles/btop/.config/btop", dir); err != nil {
		t.Fatal(err)
	}
	c, err := a.Stow(load(t, a), "btop")
	apply(t, a, c, err)
	c, err = a.Undo(load(t, a), newest(t, a).ID)
	apply(t, a, c, err)
	replaced(t, path, "my own\n", 0o644)
	equal(t, "problems", problems(a, load(t, a)), []string{"changed btop ~/.config/btop/btop.conf"})
}

// A second init on the same repo writes down the links that the log does not know, once.
func TestInitAgainFindsTheLinks(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	for _, want := range []int{1, 1} {
		if _, err := a.Init(t.Context(), InitOptions{Folder: "~/dotfiles", Profile: "workbench", Force: true}); err != nil {
			t.Fatal(err)
		}
		if n := logCount(t, a); n != want {
			t.Fatalf("%d entries, want %d", n, want)
		}
	}
	replaced(t, filepath.Join(a.Paths.Home, keepBtop), "my own\n", 0o644)
	equal(t, "problems", problems(a, load(t, a)), []string{"changed btop ~/.config/btop/btop.conf"})
}

func TestKeepNotesAnEmptyFile(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	keepSetUp(t, a, "btop")
	replaced(t, filepath.Join(a.Paths.Home, keepBtop), "", 0o644)
	equal(t, "notes", mustPlanKeep(t, a).Notes, []string{"~/.config/btop/btop.conf: your file is empty, and the repo's is not: look at both first"})
}

func mustPlanKeep(t *testing.T, a App) *Change {
	t.Helper()
	c, err := a.Keep(load(t, a))
	if err != nil {
		t.Fatal(err)
	}
	return c
}
