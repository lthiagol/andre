//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"

	"andre/e2e/world"
)

// TestTUIUndoesAnUnstowFromHistory: an unstow made by a command is undone from History. Enter reviews
// the undo, and applying it links the file again and brings the entry back to History as undone.
func TestTUIUndoesAnUnstowFromHistory(t *testing.T) {
	w := newWorld(t, "synced")
	link := filepath.Join(w.Home(world.Workbench), ".config/nvim/init.lua")
	must(t, w, 0, []string{"Done"}, "unstow", "nvim", "--yes")

	x := openTUI(t, w, world.Workbench).see("THIS MACHINE")
	x.send("h").see("HISTORY 1", "enter: undo")
	x.send(enter).see("enter apply")
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("the review changed the home before it was applied: %v", err)
	}
	x.send(enter).see("HISTORY 2", "put back", "undone")
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is not back: %v", err)
	}
	x.quit()
	must(t, w, 0, []string{"in sync"}, "status")
}
