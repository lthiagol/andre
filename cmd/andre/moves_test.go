package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// stopImport leaves what an import into pkg copied, when its review never ended: the copy in the
// package, and the note of the import.
func stopImport(t *testing.T, w world.World, pkg, rel string) {
	t.Helper()
	real, err := filepath.EvalSymlinks(w.Repo(world.Workbench))
	if err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(w.Repo(world.Workbench), pkg, rel), "set -o vi\n", 0o644)
	state := filepath.Join(w.Home(world.Workbench), ".local/state/andre")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	note := `{"Repo":"` + real + `","Package":"` + pkg + `","Files":["` + rel + `"]}`
	writeText(t, filepath.Join(state, "import-demo"), note, 0o600)
}

// TestMoveAndUndo: a file moves to another package, its link follows, and undo puts it back.
func TestMoveAndUndo(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	code, out, errOut := runIn(t, w, "", "move", "~/.bashrc", "--from", "bash", "--to", "git", "--dry-run")
	if code != 0 || errOut != "" || !strings.HasPrefix(out, "Move from bash to git\n") || !strings.Contains(out, "\nplan     ") {
		t.Fatalf("dry run: exit %d, err %q, out:\n%s", code, errOut, out)
	}
	if _, err := os.Stat(filepath.Join(repo, "bash/.bashrc")); err != nil {
		t.Fatalf("a dry run moved the file: %v", err)
	}
	if code, out, errOut := runIn(t, w, "", "move", "~/.bashrc", "--to", "git", "--yes"); code != 0 || errOut != "" || !strings.Contains(out, "Done:") {
		t.Fatalf("move: exit %d, err %q, out %q", code, errOut, out)
	}
	if _, err := os.Stat(filepath.Join(repo, "git/.bashrc")); err != nil {
		t.Errorf("the file is not in git: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "bash/.bashrc")); !os.IsNotExist(err) {
		t.Errorf("the file is still in bash: %v", err)
	}
	if to, err := os.Readlink(filepath.Join(home, ".bashrc")); err != nil || !strings.HasSuffix(to, "/git/.bashrc") {
		t.Errorf("the link leads to %q, %v", to, err)
	}
	if code, _, errOut := runIn(t, w, "", "undo", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("undo: exit %d, err %q", code, errOut)
	}
	if to, err := os.Readlink(filepath.Join(home, ".bashrc")); err != nil || !strings.HasSuffix(to, "/bash/.bashrc") {
		t.Errorf("after undo the link leads to %q, %v", to, err)
	}
}

// TestMoveRefusals: the flags are needed, a path that no package has is refused by name, and a path
// in two packages needs the package named: nothing is changed.
func TestMoveRefusals(t *testing.T) {
	w := newWorld(t, "clash")
	repo := w.Repo(world.Workbench)
	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"move", "~/.bashrc"}, "usage: andre move <path...> [--from <package>] --to <package>"},
		{[]string{"move", "--to", "git"}, "usage: andre move <path...>"},
		{[]string{"move", "~/nothing", "--to", "git"}, "~/nothing is in no package"},
		{[]string{"move", "~/.config/starship.toml", "--to", "ssh"}, "in more than one package: starship, starship-lite; name one with --from <package>"},
		{[]string{"move", "~/.bashrc", "--to", "bash"}, "the files are in bash already: choose another package"},
	} {
		code, out, errOut := runIn(t, w, "", c.args...)
		if code != 2 || out != "" || !strings.Contains(errOut, c.err) {
			t.Errorf("%q: exit %d, out %q, err %q", c.args, code, out, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "starship/.config/starship.toml")); err != nil {
		t.Errorf("a refused move changed the repo: %v", err)
	}
}

// TestTakeOutAndUndo: a file leaves its package for the home as a real file, and undo links it again.
func TestTakeOutAndUndo(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	code, out, _ := runIn(t, w, "", "take-out", "~/.bashrc", "--dry-run")
	if code != 0 || !strings.HasPrefix(out, "Take out of bash\n") || !strings.Contains(out, "\nplan     ") {
		t.Fatalf("dry run: exit %d, out:\n%s", code, out)
	}
	if to, err := os.Readlink(filepath.Join(home, ".bashrc")); err != nil || !strings.HasSuffix(to, "/bash/.bashrc") {
		t.Fatalf("a dry run changed the link: %q, %v", to, err)
	}
	if code, _, errOut := runIn(t, w, "", "take-out", "~/.bashrc", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("take-out: exit %d, err %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(repo, "bash/.bashrc")); !os.IsNotExist(err) {
		t.Errorf("the file is still in the package: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(home, ".bashrc")); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the home has no real file: %v", err)
	}
	if code, _, errOut := runIn(t, w, "", "undo", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("undo: exit %d, err %q", code, errOut)
	}
	if to, err := os.Readlink(filepath.Join(home, ".bashrc")); err != nil || !strings.HasSuffix(to, "/bash/.bashrc") {
		t.Errorf("after undo the link leads to %q, %v", to, err)
	}
}

// TestTakeOutPackageNamed: a path in two packages is taken out of the one named.
func TestTakeOutPackageNamed(t *testing.T) {
	w := newWorld(t, "clash")
	if code, _, errOut := runIn(t, w, "", "take-out", "~/.config/starship.toml"); code != 2 || !strings.Contains(errOut, "name one with --package <package>") {
		t.Errorf("no package: exit %d, err %q", code, errOut)
	}
	if code, out, errOut := runIn(t, w, "", "take-out", "~/.config/starship.toml", "--package", "starship-lite", "--dry-run"); code != 0 || errOut != "" || !strings.HasPrefix(out, "Take out of starship-lite\n") {
		t.Errorf("named: exit %d, err %q, out %q", code, errOut, out)
	}
}

// TestFix: nothing stopped is said, a stopped rename goes on, and with several the names are given.
func TestFix(t *testing.T) {
	w := newWorld(t, "synced")
	if code, out, errOut := runIn(t, w, "", "fix"); code != 0 || out != "Nothing was stopped.\n" || errOut != "" {
		t.Errorf("nothing stopped: exit %d, out %q, err %q", code, out, errOut)
	}
	if code, _, errOut := runIn(t, w, "", "fix", "bash"); code != 2 || errOut != "andre: nothing of bash was stopped\n" {
		t.Errorf("a package not stopped: exit %d, err %q", code, errOut)
	}
	stopRename(t, w)
	code, out, _ := runIn(t, w, "", "fix", "--dry-run")
	if code != 0 || !strings.HasPrefix(out, "Goes on with the stopped change of bash.\nRename bash to shell") || !strings.Contains(out, "\nplan     ") {
		t.Errorf("dry run: exit %d, out:\n%s", code, out)
	}
	stopImport(t, w, "git", ".inputrc")
	if code, _, errOut := runIn(t, w, "", "fix"); code != 2 || !strings.Contains(errOut, "2 changes were stopped, in bash, git: name one with andre fix <package>") {
		t.Errorf("several: exit %d, err %q", code, errOut)
	}
	if code, out, _ := runIn(t, w, "", "fix", "git", "--dry-run"); code != 0 || !strings.HasPrefix(out, "Takes the copies of the stopped import out of git.\n") {
		t.Errorf("the import: exit %d, out %q", code, out)
	}
}

// TestFixAStoppedMove: a move that was stopped with its copy in the other package goes on with fix.
func TestFixAStoppedMove(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	content, err := os.ReadFile(filepath.Join(repo, "git/.gitconfig"))
	if err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(repo, "bash/.gitconfig"), string(content), 0o644)
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(home, ".local/state/andre")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(state, "moves"), `[{"Repo":"`+real+`","From":"git","To":"bash","Files":[".gitconfig"]}]`, 0o600)
	code, out, _ := runIn(t, w, "", "fix", "git", "--dry-run")
	if code != 0 || !strings.HasPrefix(out, "Goes on with the stopped change of git.\nMove from git to bash\n") {
		t.Fatalf("dry run: exit %d, out:\n%s", code, out)
	}
	if code, _, errOut := runIn(t, w, "", "fix", "git", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("fix: exit %d, err %q", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(repo, "git/.gitconfig")); !os.IsNotExist(err) {
		t.Errorf("the file is still in git: %v", err)
	}
	if to, err := os.Readlink(filepath.Join(home, ".gitconfig")); err != nil || !strings.HasSuffix(to, "/bash/.gitconfig") {
		t.Errorf("the link leads to %q, %v", to, err)
	}
}

// TestFixTwoOfOnePackage: with two stopped moves of a package, fix does one and says that one waits.
func TestFixTwoOfOnePackage(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	gitconfig, err := os.ReadFile(filepath.Join(repo, "git/.gitconfig"))
	if err != nil {
		t.Fatal(err)
	}
	// Each was stopped with its copy in the other package.
	writeText(t, filepath.Join(repo, "bash/.gitconfig"), string(gitconfig), 0o644)
	writeText(t, filepath.Join(repo, "git/.two"), "two\n", 0o644)
	writeText(t, filepath.Join(repo, "ghostty/.two"), "two\n", 0o644)
	if err := os.MkdirAll(filepath.Join(home, ".local/state/andre"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(home, ".local/state/andre/moves"),
		`[{"Repo":"`+real+`","From":"git","To":"bash","Files":[".gitconfig"]},{"Repo":"`+real+`","From":"git","To":"ghostty","Files":[".two"]}]`, 0o600)
	code, out, errOut := runIn(t, w, "", "fix", "--yes")
	if code != 0 || !strings.HasPrefix(out, "1 more change of git waits after this one: run andre fix again.\n") {
		t.Fatalf("exit %d, err %q, out:\n%s", code, errOut, out)
	}
	if code, out, errOut := runIn(t, w, "", "fix", "--yes"); code != 0 || strings.Contains(out, "waits") {
		t.Errorf("the second: exit %d, err %q, out:\n%s", code, errOut, out)
	}
	if _, out, _ := runIn(t, w, "", "fix"); out != "Nothing was stopped.\n" {
		t.Errorf("after both: %q", out)
	}
}

// TestMoveFrom: --from chooses between two packages that have the path.
func TestMoveFrom(t *testing.T) {
	w := newWorld(t, "synced")
	path := "~/.config/starship.toml"
	if code, _, errOut := runIn(t, w, "", "move", path, "--to", "git", "--dry-run"); code != 2 || !strings.Contains(errOut, "starship, starship-lite") {
		t.Errorf("without --from: exit %d, err %q", code, errOut)
	}
	for from, want := range map[string]string{
		"starship":      "Move from starship to btop\n",
		"starship-lite": "starship and btop both have .config/starship.toml", // starship keeps its own
	} {
		_, out, errOut := runIn(t, w, "", "move", path, "--from", from, "--to", "btop", "--dry-run")
		if !strings.Contains(out+errOut, want) {
			t.Errorf("--from %s: out:\n%s%s", from, out, errOut)
		}
	}
}
