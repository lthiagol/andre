//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"andre/e2e/world"
)

// planLast is the plan id that a dry run shows as its last line.
func planLast(t *testing.T, out string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	id, ok := strings.CutPrefix(lines[len(lines)-1], "plan     ")
	if !ok || len(id) != 16 {
		t.Fatalf("the last line is not a plan id:\n%s", out)
	}
	return id
}

// newestID is the id of the newest change of the log, which log shows first.
func newestID(t *testing.T, w world.World) string {
	t.Helper()
	out := must(t, w, 0, nil, "log", "-n", "1")
	fields := strings.Fields(out)
	if len(fields) == 0 {
		t.Fatalf("the log is empty:\n%s", out)
	}
	return fields[0]
}

// TestUndoPutsBackAUse: undo shows the plan of the newest change, a wrong plan changes nothing, and the
// plan that dry run showed puts the home back as it was before the use.
func TestUndoPutsBackAUse(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	must(t, w, 0, []string{"profile: workbench → server"}, "use", "server", "--yes")
	after := tree(t, home, ".local")

	out := must(t, w, 0, []string{"Undoes ", "Undo: Use server", "to remove"}, "undo", "--dry-run")
	id := planLast(t, out)
	must(t, w, 2, []string{"the plan is no longer 0123456789abcdef", "Nothing was changed."}, "undo", "--plan", "0123456789abcdef")
	sameTree(t, tree(t, home, ".local"), after)

	must(t, w, 0, []string{"Done"}, "undo", "--plan", id)
	sameTree(t, tree(t, home, ".local"), before)
	must(t, w, 0, []string{"profile  workbench\n"}, "status")
	must(t, w, 2, []string{"there is no change to undo in the log"}, "undo")
}

// TestUndoTakesTheNewestFirst: each undo takes the newest change that was not undone, so a second undo
// goes to the change before the first.
func TestUndoTakesTheNewestFirst(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	must(t, w, 0, []string{"Done"}, "unstow", "nvim", "--yes")
	afterUnstow := tree(t, home, ".local")
	must(t, w, 0, nil, "use", "server", "--yes")

	must(t, w, 0, []string{"Done"}, "undo", "--yes")
	sameTree(t, tree(t, home, ".local"), afterUnstow)
	must(t, w, 0, []string{"Done"}, "undo", "--yes")
	sameTree(t, tree(t, home, ".local"), before)
}

// TestUndoPutsBackTheUsersFile: a stow that replaced the user's file with a link is undone with the file
// back in its place.
func TestUndoPutsBackTheUsersFile(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	must(t, w, 0, []string{"Done"}, "stow", "--yes", "--conflicts=repo")
	if got := tree(t, home)[".config/ghostty/config"]; !strings.HasPrefix(got, "-> ") {
		t.Fatalf("the stow did not link the file: %q", got)
	}
	must(t, w, 0, []string{"Done"}, "undo", "--yes")
	sameTree(t, tree(t, home, ".local"), before)
}

// TestUndoRefusesASyncByItsID: no id skips a sync, so the newest change that can be undone is taken. By
// its id, a sync is refused with the reason, and nothing changes.
func TestUndoRefusesASyncByItsID(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	must(t, w, 0, []string{"Done"}, "unstow", "nvim", "--yes")
	unstow := newestID(t, w)
	serverPushes(t, w, "nvim/.config/nvim/new.lua", "-- new\n")
	must(t, w, 1, []string{"Pulled 1 commit."}, "sync", "--yes")
	sync := newestID(t, w)
	before := tree(t, home, ".local")

	must(t, w, 0, []string{"Undoes " + unstow}, "undo", "--dry-run")
	must(t, w, 2, []string{"cannot undo: a sync is in git: use git revert in the repo"}, "undo", sync)
	sameTree(t, tree(t, home, ".local"), before)
}

// TestUndoRefusesAnInit: an init is not undone, and says to run andre init again for another repo.
func TestUndoRefusesAnInit(t *testing.T) {
	w := newWorld(t, "empty")
	home := w.Home(world.Workbench)
	must(t, w, 0, nil, "init", "--remote", w.Remote())
	init := newestID(t, w)
	before := tree(t, home, ".local")

	must(t, w, 2, []string{"cannot undo: run andre init again for another repo"}, "undo", init)
	sameTree(t, tree(t, home, ".local"), before)
}
