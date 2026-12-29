//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestStatusReminderUntilASync: a changed linked file makes status say what waits, and a sync takes
// the line away.
func TestStatusReminderUntilASync(t *testing.T) {
	w := newWorld(t, "synced")
	live := filepath.Join(w.Home(world.Workbench), ".bashrc") // a link into the repo
	if err := os.WriteFile(live, []byte("export A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(t, w, 0, []string{"\nsync     1 file changed; never synced from here\n"}, "status")
	must(t, w, 0, []string{"Committed 1 file, pushed 1 commit."}, "sync", "--yes")
	if out := must(t, w, 0, nil, "status"); strings.Contains(out, "\nsync     ") {
		t.Errorf("status still says a sync waits:\n%s", out)
	}
}
