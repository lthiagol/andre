package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// replaceBashrc makes ~/.bashrc a real file with this text, and the repo's bash/.bashrc this text:
// the home file is a conflict with the repo's, two regular files.
func replaceBashrc(t *testing.T, w world.World, home, repo string) {
	t.Helper()
	if err := os.Remove(filepath.Join(w.Home(world.Workbench), ".bashrc")); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(w.Home(world.Workbench), ".bashrc"), home, 0o644)
	writeText(t, filepath.Join(w.Repo(world.Workbench), "bash/.bashrc"), repo, 0o644)
}

// bashrcHeader is the first two lines of a diff of .bashrc: the repo first, then the home.
const bashrcHeader = "--- ~/dotfiles/bash/.bashrc\n+++ ~/.bashrc\n"

// TestDiffShowsAConflict: the difference is as diff -u shows it, the repo first and the home second,
// for the home path and for the repo path alike. Exit 1 when something differs.
func TestDiffShowsAConflict(t *testing.T) {
	w := newWorld(t, "synced")
	replaceBashrc(t, w, "one\n2\nthree\n", "one\ntwo\nthree\n")
	want := bashrcHeader + "@@ -1,3 +1,3 @@\n one\n-two\n+2\n three\n"
	for _, path := range []string{"~/.bashrc", filepath.Join(w.Repo(world.Workbench), "bash/.bashrc")} {
		code, out, errOut := runIn(t, w, "", "diff", path)
		if code != 1 || errOut != "" || out != want {
			t.Errorf("%s: exit %d, err %q, out:\n%s", path, code, errOut, out)
		}
	}
	// With no path, every conflict is shown.
	if code, out, _ := runIn(t, w, "", "diff"); code != 1 || out != want {
		t.Errorf("no path: exit %d, out:\n%s", code, out)
	}
	var o diffOut
	jsonRun(t, w, &o, "diff", "~/.bashrc")
	if len(o.Files) != 1 || o.Files[0].Equal || o.Files[0].Package != "bash" || o.Files[0].State != "conflict" ||
		o.Files[0].Source != w.Repo(world.Workbench)+"/bash/.bashrc" || o.Files[0].Diff != want {
		t.Errorf("json: %+v", o.Files)
	}
}

// TestDiffSame: files that are the same show nothing and exit 0; a folder compares each of its files.
func TestDiffSame(t *testing.T) {
	w := newWorld(t, "synced")
	if code, out, errOut := runIn(t, w, "", "diff", "~/.gitconfig"); code != 0 || out != "" || errOut != "" {
		t.Errorf("a linked file: exit %d, out %q, err %q", code, out, errOut)
	}
	if code, out, _ := runIn(t, w, "", "diff", "~/.config/nvim"); code != 0 || out != "" {
		t.Errorf("a folder: exit %d, out %q", code, out)
	}
	if code, out, _ := runIn(t, w, "", "diff"); code != 0 || out != "No conflicts.\n" {
		t.Errorf("no conflicts: exit %d, out %q", code, out)
	}
	var o diffOut
	if code, _, _ := jsonRun(t, w, &o, "diff", "~/.gitconfig"); code != 0 || len(o.Files) != 1 || !o.Files[0].Equal || o.Files[0].Diff != "" {
		t.Errorf("json of a linked file: exit %d, %+v", code, o.Files)
	}
}

// TestDiffTheLines: a file with no newline at its end, CRLF line ends, tabs and escape codes; the
// lines are shown as plain text.
func TestDiffTheLines(t *testing.T) {
	for _, c := range []struct{ repo, home, want string }{
		{"x", "x\n", bashrcHeader + "@@ -1 +1 @@\n-x\n\\ No newline at end of file\n+x\n"},
		{"a\r\nb\r\n", "a\r\nc\r\n", bashrcHeader + "@@ -1,2 +1,2 @@\n a^M\n-b^M\n+c^M\n"},
		{"a\tb\n", "a\x1b[31mred\n", bashrcHeader + "@@ -1 +1 @@\n-a\tb\n+a?[31mred\n"},
	} {
		w := newWorld(t, "synced")
		replaceBashrc(t, w, c.home, c.repo)
		code, out, _ := runIn(t, w, "", "diff", "~/.bashrc")
		if code != 1 || out != c.want {
			t.Errorf("%q against %q: exit %d, out %q; want %q", c.repo, c.home, code, out, c.want)
		}
	}
}

// TestDiffBinaryAndLarge: a binary file and a very large one are not compared: only their sizes are given.
func TestDiffBinaryAndLarge(t *testing.T) {
	w := newWorld(t, "synced")
	replaceBashrc(t, w, "\x00\x01\x02\x00", "x\n")
	code, out, _ := runIn(t, w, "", "diff", "~/.bashrc")
	if code != 1 || out != "~/.bashrc: binary: not compared, here 4 bytes, in the repo 2 bytes\n" {
		t.Errorf("binary: exit %d, out %q", code, out)
	}
	w = newWorld(t, "synced")
	big := strings.Repeat("a", 1<<20+10)
	replaceBashrc(t, w, big, "x\n")
	code, out, _ = runIn(t, w, "", "diff", "~/.bashrc")
	if want := fmt.Sprintf("~/.bashrc: very large: not compared, here %d bytes, in the repo 2 bytes\n", len(big)); code != 1 || out != want {
		t.Errorf("large: exit %d, out %q", code, out)
	}
}

// TestDiffSecretIsNotShown: a file that may be a secret is named as one, and its text is not shown.
func TestDiffSecretIsNotShown(t *testing.T) {
	w := newWorld(t, "secret")
	otherKeyInHome(t, w)
	code, out, _ := runIn(t, w, "", "diff", "~/.ssh/id_demo")
	if code != 1 || !strings.HasPrefix(out, "~/.ssh/id_demo may be a secret (") || !strings.Contains(out, "): its content is not shown\n") ||
		strings.Contains(out, "TOKEN") {
		t.Errorf("exit %d, out %q", code, out)
	}
	var o diffOut
	jsonRun(t, w, &o, "diff", "~/.ssh/id_demo")
	if len(o.Files) != 1 || o.Files[0].Secret == "" || o.Files[0].Diff != "" || strings.Contains(o.Files[0].Diff, "TOKEN") {
		t.Errorf("json: %+v", o.Files)
	}
}

// TestDiffRefusals: a path that no package has, a path in two packages, and more than one path.
func TestDiffRefusals(t *testing.T) {
	w := newWorld(t, "synced")
	if code, out, errOut := runIn(t, w, "", "diff", "~/nothing"); code != 2 || out != "" || !strings.Contains(errOut, "~/nothing is in no package") {
		t.Errorf("no package: exit %d, out %q, err %q", code, out, errOut)
	}
	if code, _, errOut := runIn(t, w, "", "diff", "a", "b"); code != 2 || errOut != "usage: andre diff [path] [--package <name>]\n" {
		t.Errorf("two paths: exit %d, err %q", code, errOut)
	}
	clash := newWorld(t, "clash")
	code, out, errOut := runIn(t, clash, "", "diff", "~/.config/starship.toml")
	if code != 2 || out != "" || !strings.Contains(errOut, "in more than one package: starship, starship-lite; name one with --package <package>") {
		t.Errorf("two packages: exit %d, out %q, err %q", code, out, errOut)
	}
}

// TestDiffOfASharedPath: two packages have the path, and the one that this machine uses is compared.
func TestDiffOfASharedPath(t *testing.T) {
	w := newWorld(t, "synced")
	path := filepath.Join(w.Home(world.Workbench), ".config/starship.toml")
	var got diffOut
	if code, _, _ := jsonRun(t, w, &got, "diff", path); code != 0 || len(got.Files) != 1 || got.Files[0].Package != "starship" {
		t.Errorf("exit %d, files %+v, error %q", code, got.Files, got.Error)
	}
}

// TestDiffSecretLateInAFile: all that could be shown is searched, on both sides.
func TestDiffSecretLateInAFile(t *testing.T) {
	long := strings.Repeat(strings.Repeat("x", 3000)+"\n", 100)
	for _, c := range [][2]string{{long + "password = hunter2hunter2\n", long}, {long, long + "password = hunter2hunter2\n"}} {
		w := newWorld(t, "synced")
		replaceBashrc(t, w, c[0], c[1])
		if code, out, _ := runIn(t, w, "", "diff", "~/.bashrc"); code != 1 || strings.Contains(out, "hunter2") || !strings.Contains(out, "may be a secret") {
			t.Errorf("exit %d, %d bytes shown", code, len(out))
		}
	}
}

// TestDiffKeepsTabs: a tab and spaces are not the same line.
func TestDiffKeepsTabs(t *testing.T) {
	w := newWorld(t, "synced")
	replaceBashrc(t, w, "a    b\x1b\n", "a\tb\n")
	if _, out, _ := runIn(t, w, "", "diff", "~/.bashrc"); !strings.Contains(out, "\n-a\tb\n+a    b?\n") {
		t.Errorf("out %q", out)
	}
}

// TestDiffNamesWhatCannotBeCompared: a conflict with something else than a file is said, and of a
// folder the other files are still compared.
func TestDiffNamesWhatCannotBeCompared(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	path := filepath.Join(home, ".gitconfig")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nowhere", path); err != nil {
		t.Fatal(err)
	}
	replaceBashrc(t, w, "mine\n", "theirs\n")
	code, out, errOut := runIn(t, w, "", "diff")
	if code != 1 || errOut != "" || !strings.Contains(out, "~/.gitconfig: not compared: ") || !strings.Contains(out, "\n+mine\n") {
		t.Errorf("exit %d, err %q, out:\n%s", code, errOut, out)
	}
}

// TestDiffOfARealPath: the path that readlink -f gives is found when the repo is behind a link.
func TestDiffOfARealPath(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	real := filepath.Join(home, "realrepo")
	if err := os.Rename(repo, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("realrepo", repo); err != nil {
		t.Fatal(err)
	}
	at, err := filepath.EvalSymlinks(filepath.Join(home, ".bashrc"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{at, repo + "/bash/../bash/.bashrc", home + "/.bashrc/"} {
		if code, _, errOut := runIn(t, w, "", "diff", path); code != 0 {
			t.Errorf("%s: exit %d, err %q", path, code, errOut)
		}
	}
}

// TestDiffContext: three equal lines around a change, as diff -u has.
func TestDiffContext(t *testing.T) {
	w := newWorld(t, "synced")
	replaceBashrc(t, w, "1\n2\n3\n4\nx\n6\n7\n8\n9\n", "1\n2\n3\n4\n5\n6\n7\n8\n9\n")
	if _, out, _ := runIn(t, w, "", "diff", "~/.bashrc"); out != bashrcHeader+"@@ -2,7 +2,7 @@\n 2\n 3\n 4\n-5\n+x\n 6\n 7\n 8\n" {
		t.Errorf("out:\n%s", out)
	}
}
