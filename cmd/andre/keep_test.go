package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// saveOver is what a program does on save: the new file is renamed over the path, so a link there is gone.
func saveOver(t *testing.T, path, text string) {
	t.Helper()
	tmp := path + ".new"
	writeText(t, tmp, text, 0o644)
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// linkBtopAgain makes the links of btop with andre, so that the log has them.
func linkBtopAgain(t *testing.T, w world.World) {
	t.Helper()
	if code, out, _ := runIn(t, w, "", "unstow", "btop", "--yes"); code != exitOK {
		t.Fatalf("unstow: %d\n%s", code, out)
	}
	if code, out, _ := runIn(t, w, "", "stow", "btop", "--yes"); code != exitOK {
		t.Fatalf("stow: %d\n%s", code, out)
	}
}

// replacedBtop is the world after a program replaced the link of btop's config.
func replacedBtop(t *testing.T, w world.World) {
	t.Helper()
	linkBtopAgain(t, w)
	saveOver(t, filepath.Join(w.Home(world.Workbench), ".config/btop/btop.conf"), "theme = 1\n")
}

// TestKeepPlansThenKeeps: keep shows its plan with a '~' path, the plan id applies it, and the repo has
// the program's file.
func TestKeepPlansThenKeeps(t *testing.T) {
	w := newWorld(t, "synced")
	replacedBtop(t, w)
	code, out, _ := runIn(t, w, "", "keep", "--dry-run", "~/.config/btop/btop.conf")
	id := ""
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) > 0 {
		id = strings.TrimPrefix(lines[len(lines)-1], "plan     ")
	}
	if code != exitOK || !strings.Contains(out, "Keep ~/.config/btop/btop.conf") || len(id) != 16 {
		t.Fatalf("dry run: exit %d\n%s", code, out)
	}
	if code, out, errOut := runIn(t, w, "", "keep", "--plan", id, "~/.config/btop/btop.conf"); code != exitOK {
		t.Fatalf("keep: exit %d\n%s%s", code, out, errOut)
	}
	if got := readFileText(t, filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/btop.conf")); got != "theme = 1\n" {
		t.Errorf("the repo has %q", got)
	}
	if code, out, _ := runIn(t, w, "", "status"); code != exitOK {
		t.Errorf("status after keep: exit %d\n%s", code, out)
	}
}

// TestKeepNamesAPathThatIsNotChanged: a linked file is refused by name, and nothing is changed.
func TestKeepNamesAPathThatIsNotChanged(t *testing.T) {
	w := newWorld(t, "synced")
	code, _, errOut := runIn(t, w, "", "keep", "~/.config/starship.toml")
	if code != exitError || errOut != "andre: ~/.config/starship.toml: linked already\n" {
		t.Errorf("exit %d, error %q", code, errOut)
	}
}

// TestKeepNothingToKeep: with no changed file, keep says so.
func TestKeepNothingToKeep(t *testing.T) {
	w := newWorld(t, "synced")
	code, _, errOut := runIn(t, w, "", "keep")
	if code != exitError || !strings.Contains(errOut, "nothing to keep") {
		t.Errorf("exit %d, error %q", code, errOut)
	}
}

// TestKeepSecretNeedsAllowSecrets: a changed file that may be a secret is refused until --allow-secrets.
func TestKeepSecretNeedsAllowSecrets(t *testing.T) {
	w := newWorld(t, "secret")
	if code, out, _ := runIn(t, w, "", "stow", "ssh", "--yes"); code != exitOK {
		t.Fatalf("stow ssh: %d\n%s", code, out)
	}
	key := filepath.Join(w.Home(world.Workbench), ".ssh/id_demo")
	saveOver(t, key, "-----BEGIN OPENSSH PRIVATE KEY-----\nTOKEN-9c1e, fake, for tests only\n-----END OPENSSH PRIVATE KEY-----\n")
	code, _, errOut := runIn(t, w, "", "keep", "--yes", "~/.ssh/id_demo")
	if code != exitError || !strings.Contains(errOut, "--allow-secrets") {
		t.Fatalf("exit %d, error %q", code, errOut)
	}
	if code, out, errOut := runIn(t, w, "", "keep", "--yes", "--allow-secrets", "~/.ssh/id_demo"); code != exitOK {
		t.Fatalf("with --allow-secrets: exit %d\n%s%s", code, out, errOut)
	}
}

// TestKeepHasNoConflicts: keep answers for the user, so it takes no --conflicts.
func TestKeepHasNoConflicts(t *testing.T) {
	w := newWorld(t, "synced")
	code, _, stderr := runIn(t, w, "", "keep", "--conflicts=repo")
	if code != exitError || !strings.Contains(stderr, "-conflicts") {
		t.Errorf("exit %d, want %d; %s", code, exitError, stderr)
	}
}

// readFileText is the content of a file, for a test.
func readFileText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
