//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestTUIKeepsAProgramsFile: a program saves over andre's link. Machine names it as changed, enter
// reviews it with keep mine chosen, and enter applies: the repo has the file and the link is back.
func TestTUIKeepsAProgramsFile(t *testing.T) {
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

	x := openTUI(t, w, world.Workbench).see("1 to fix", "changed", "a program replaced the link with its own file")
	x.send(enter).see("KEEP ~/.CONFIG/BTOP/BTOP.CONF", "keep mine", "enter apply")
	x.send(enter).see("Linked 1 file.", "Nothing needs you")
	x.quit()

	if got := readFile(t, filepath.Join(repo, "btop/.config/btop/btop.conf")); got != "theme = 2\n" {
		t.Errorf("the repo has %q", got)
	}
	out, code := on(t, w, world.Workbench, "git", "-C", repo, "status", "--porcelain")
	if code != 0 || strings.TrimSpace(out) != "M btop/.config/btop/btop.conf" {
		t.Errorf("git status: exit %d\n%s", code, out)
	}
	must(t, w, 0, []string{"in sync"}, "status")
	if fi, err := os.Lstat(file); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the file is not a link again: %v", err)
	}
}
