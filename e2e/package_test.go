//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestPackageLifecycle: a package is made, gets a file, joins a profile and is stowed. It is renamed,
// deleted and the delete is undone: then the home and the repo are as they were after the rename.
func TestPackageLifecycle(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	repo := w.Repo(world.Workbench)

	// The dry run shows the plan, and the plan id applies it.
	out := must(t, w, 0, []string{"New package tools", "a new folder tools in the packages"}, "package", "new", "tools", "--dry-run")
	must(t, w, 0, []string{"Done: no link changes, only the repo."}, "package", "new", "tools", "--plan", planLast(t, out))
	if fi, err := os.Stat(filepath.Join(repo, "tools")); err != nil || !fi.IsDir() {
		t.Fatalf("the folder of the package: %v", err)
	}

	write(t, filepath.Join(repo, "tools/.config/tools/tools.conf"), "set tools\n")
	must(t, w, 0, []string{"Next: andre stow"}, "profile", "edit", "workbench", "--add-package", "tools", "--yes")
	must(t, w, 0, []string{"Done"}, "stow", "--yes")
	must(t, w, 0, []string{"in sync"}, "status")
	if target, err := os.Readlink(filepath.Join(home, ".config/tools/tools.conf")); err != nil || !strings.HasSuffix(target, "/tools/.config/tools/tools.conf") {
		t.Fatalf("the file is not linked: %q, %v", target, err)
	}

	must(t, w, 0, []string{"Done"}, "package", "rename", "tools", "kit", "--yes")
	if target, err := os.Readlink(filepath.Join(home, ".config/tools/tools.conf")); err != nil || !strings.HasSuffix(target, "/kit/.config/tools/tools.conf") {
		t.Fatalf("the rename did not move the link: %q, %v", target, err)
	}
	homeAfterRename, repoAfterRename := tree(t, home, ".local"), tree(t, repo, ".git")

	// A delete is planned first, and its links go with it.
	must(t, w, 0, []string{"Delete kit", "1 to remove"}, "package", "delete", "kit", "--dry-run")
	must(t, w, 0, []string{"Done"}, "package", "delete", "kit", "--yes")
	if _, err := os.Lstat(filepath.Join(home, ".config/tools/tools.conf")); !os.IsNotExist(err) {
		t.Fatalf("the delete left the link: %v", err)
	}
	must(t, w, 0, []string{"Done"}, "undo", "--yes")

	sameTree(t, tree(t, home, ".local"), homeAfterRename)
	sameTree(t, tree(t, repo, ".git"), repoAfterRename)
	must(t, w, 0, []string{"kit", "workbench"}, "package", "show", "kit")
}
