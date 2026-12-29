//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestImportIntoANewPackage: a dry run names the plan, its run copies .inputrc into a new package and
// links it back, status is in sync, and undo puts the home as it was.
func TestImportIntoANewPackage(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	plan := planLast(t, must(t, w, 0, []string{"Import into readline, a new package", "+ .inputrc"}, "import", "~/.inputrc", "--to", "readline", "--dry-run"))
	must(t, w, 0, []string{"Done: 1 file copied into readline, 1 link change."}, "import", "~/.inputrc", "--to", "readline", "--plan", plan)
	must(t, w, 0, []string{"in sync"}, "status")
	if got := tree(t, home, ".local")[".inputrc"]; !strings.HasPrefix(got, "-> ") {
		t.Errorf("the home's .inputrc is not a link: %q", got)
	}
	must(t, w, 0, []string{"Done"}, "undo", "--yes")
	sameTree(t, tree(t, home, ".local"), before)
}

// TestImportRefusesASecretByItsName: a file that may be a secret is named with its reason, and nothing
// is copied until the user allows it.
func TestImportRefusesASecretByItsName(t *testing.T) {
	w := newWorld(t, "secret")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	must(t, w, 2, []string{"may be a secret: .config/demo/.env (an .env file). Nothing was copied."}, "import", "~/.config/demo/.env", "--to", "demo", "--yes")
	sameTree(t, tree(t, home, ".local"), before)
}
