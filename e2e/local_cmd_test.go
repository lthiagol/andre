//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestLocalFileOfThisMachine: local makes the file of tower, git reads its value, and the sync sends it.
// The server syncs without the file, then makes its own. Undo puts tower's back.
func TestLocalFileOfThisMachine(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local", "dotfiles") // the repo is synced: its commits stay
	plan := planLast(t, must(t, w, 0, []string{"Local git on tower", "+ ~/.gitconfig.local"}, "local", "git", "--name", "tower", "--dry-run"))
	must(t, w, 0, []string{"Now put what only this machine needs in ~/dotfiles/git-tower/.gitconfig.local."}, "local", "git", "--name", "tower", "--plan", plan)
	must(t, w, 0, []string{"in sync"}, "status")

	file := filepath.Join(w.Repo(world.Workbench), "git-tower", ".gitconfig.local")
	write(t, file, "[user]\n\tname = Tower\n")
	if got, code := on(t, w, world.Workbench, "git", "config", "--get", "user.name"); strings.TrimSpace(got) != "Tower" || code != 0 {
		t.Errorf("tower: user.name is %q, exit %d", got, code)
	}

	must(t, w, 0, []string{"Committed"}, "sync", "--yes", "-m", "git for tower")
	if out, code := on(t, w, world.Server, "andre", "sync", "--yes"); code != 0 {
		t.Fatalf("the server syncs: exit %d\n%s", code, out)
	}
	if got, code := on(t, w, world.Server, "git", "config", "--get", "user.name"); strings.TrimSpace(got) != "Demo User" || code != 0 {
		t.Errorf("server without the file: user.name is %q, exit %d", got, code)
	}
	if out, code := on(t, w, world.Server, "andre", "status"); code != 0 {
		t.Errorf("the server is out of sync: exit %d\n%s", code, out)
	}
	if out, code := on(t, w, world.Server, "andre", "local", "git", "--name", "server", "--yes"); code != 0 || !strings.Contains(out, "Now put what only this machine needs in ~/dotfiles/git-server/.gitconfig.local.") {
		t.Errorf("the server's own file: exit %d\n%s", code, out)
	}
	if got, code := on(t, w, world.Server, "git", "config", "--get", "user.name"); strings.TrimSpace(got) != "Demo User" || code != 0 {
		t.Errorf("server with its own file: user.name is %q, exit %d", got, code)
	}

	must(t, w, 0, nil, "undo", "--yes")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("tower's file is still in the repo: %v", err)
	}
	sameTree(t, tree(t, home, ".local", "dotfiles"), before)
	if got, code := on(t, w, world.Workbench, "git", "config", "--get", "user.name"); strings.TrimSpace(got) != "Demo User" || code != 0 {
		t.Errorf("after the undo: user.name is %q, exit %d", got, code)
	}
}
