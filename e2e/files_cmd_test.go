//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestMoveAndTakeOutAreUndone: a file moved to another package, and one taken out of its package,
// are put back by undo: the links, the repo and the home are as they were.
func TestMoveAndTakeOutAreUndone(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	homeBefore, repoBefore := tree(t, home, ".local"), tree(t, repo, ".git")

	must(t, w, 0, []string{"Move from bash to git", "Done:"}, "move", "~/.bashrc", "--to", "git", "--yes")
	if to, err := os.Readlink(filepath.Join(home, ".bashrc")); err != nil || !strings.HasSuffix(to, "/git/.bashrc") {
		t.Fatalf("after the move the link leads to %q, %v", to, err)
	}
	must(t, w, 0, []string{"Undoes"}, "undo", "--yes")
	sameTree(t, tree(t, home, ".local"), homeBefore)
	sameTree(t, tree(t, repo, ".git"), repoBefore)

	must(t, w, 0, []string{"Take out of bash", "Done:"}, "take-out", "~/.bashrc", "--yes")
	if info, err := os.Lstat(filepath.Join(home, ".bashrc")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("after the take-out the home has no real file: %v", err)
	}
	must(t, w, 0, []string{"Undoes"}, "undo", "--yes")
	sameTree(t, tree(t, home, ".local"), homeBefore)
	sameTree(t, tree(t, repo, ".git"), repoBefore)
}
