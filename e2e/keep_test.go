//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestKeepTakesAProgramsFile: a program saves over a link that andre made. status names it, keep takes
// the file into the repo and links it again, and git shows the one changed file.
func TestKeepTakesAProgramsFile(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	repo := w.Repo(world.Workbench)
	must(t, w, 0, []string{"Done"}, "unstow", "btop", "--yes")
	must(t, w, 0, []string{"Done"}, "stow", "btop", "--yes")

	file := filepath.Join(home, ".config/btop/btop.conf")
	if err := os.WriteFile(file+".new", []byte("theme = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file+".new", file); err != nil {
		t.Fatal(err)
	}
	must(t, w, 1, []string{"~/.config/btop/btop.conf", "a program replaced the link with its own file", "andre keep"}, "status")

	must(t, w, 0, []string{"Keep ~/.config/btop/btop.conf", "Done"}, "keep", "~/.config/btop/btop.conf", "--yes")
	if got := readFile(t, filepath.Join(repo, "btop/.config/btop/btop.conf")); got != "theme = 2\n" {
		t.Errorf("the repo has %q", got)
	}
	must(t, w, 0, []string{"in sync"}, "status")
	must(t, w, 2, []string{"nothing to keep"}, "keep")

	out, code := on(t, w, world.Workbench, "git", "-C", repo, "status", "--porcelain")
	if code != 0 || strings.TrimSpace(out) != "M btop/.config/btop/btop.conf" {
		t.Errorf("git status: exit %d\n%s", code, out)
	}
}
