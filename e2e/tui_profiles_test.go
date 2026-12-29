//go:build e2e

package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

func TestTUIEditsAProfileAndStowsIt(t *testing.T) {
	w := newWorld(t, "synced")
	yml := filepath.Join(w.Repo(world.Workbench), "andre.yml")
	was := readFile(t, yml)
	x := openTUI(t, w, world.Workbench).see("in sync").send("3").see("PROFILES 5", "active on this machine")
	// Marking is only an edit, and q does not lose it.
	x.send("\tG").see("▸ □ tmux").send(" ").see("workbench · unsaved", "■ tmux", "added")
	x.send("q").see("SAVE WORKBENCH FIRST?", "packages added: tmux").click(" Stay  ")
	if got := readFile(t, yml); got != was {
		t.Fatalf("andre.yml was written:\n%s", got)
	}
	x.send("w").see("Saved. 1 package to link here: s stows it.")
	if got, want := readFile(t, yml), strings.Replace(was, "packages: [aerospace]", "packages: [aerospace, tmux]", 1); got != want {
		t.Errorf("andre.yml is\n%s\nwant\n%s", got, want)
	}
	x.click(" Stow all  ").see("USE WORKBENCH", "~/.tmux.conf", "1 link to make", "enter apply").send(enter).see("Linked 1 file.", "in sync").quit()
	if got := tree(t, w.Home(world.Workbench))[".tmux.conf"]; got != "-> dotfiles/tmux/.tmux.conf" {
		t.Errorf(".tmux.conf is %q", got)
	}
	must(t, w, 0, []string{"in sync"}, "status")
}

func TestTUIMakesRenamesAndDeletesAProfile(t *testing.T) {
	w := newWorld(t, "synced")
	yml := filepath.Join(w.Repo(world.Workbench), "andre.yml")
	was := readFile(t, yml)
	x := openTUI(t, w, world.Workbench).see("in sync").send("3").see("PROFILES 5")
	x.click("New  ").see("NEW PROFILE").send("work").see("work").send(down).see("▸ same as workbench").send(enter)
	x.see("Made work.", "PROFILES 6", "PACKAGES 7").send("R").see("RENAME WORK").send("2" + enter).see("Renamed work to work2.")
	if got := readFile(t, yml); !strings.HasPrefix(got, was) || !strings.Contains(got[len(was):], "work2") {
		t.Errorf("andre.yml is\n%s", got)
	}
	x.send("D").see("DELETE WORK2").send("d").see("Deleted work2.", "PROFILES 5").quit()
	if got := readFile(t, yml); got != was {
		t.Errorf("andre.yml is\n%s\nwant\n%s", got, was)
	}
}
