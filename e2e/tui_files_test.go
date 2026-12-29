//go:build e2e

package e2e

import (
	"strings"
	"testing"

	"andre/e2e/world"
)

func TestTUIImportsFromTheHome(t *testing.T) {
	const live = ".config/zed/settings.json"
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home)

	x := openTUI(t, w, world.Workbench).see("in sync")
	x.send("4").see("FROM home  ~", "in no package", "PREVIEW  ~/.config")
	x.send(enter).see("starship.toml").send("/zed").see("⌕ zed").send(enter).see("esc clears it")
	x.see("PREVIEW  ~/.config/zed").send(" n").see("NEW PACKAGE FROM THE MARKED FILES")
	x.send(enter).see("IMPORT INTO ZED", "1 file, ", "+ "+live, "Link back after copying", "✓ in profile workbench")
	x.send(enter).see("enter apply", "zed goes into profile workbench")

	// Leaving the review takes the copy out again.
	x.send("\x1b").see("Cancelled: the copies are out of zed again.")
	if after := tree(t, home); after["dotfiles/zed/"+live] != "" || after[live] != before[live] {
		t.Errorf("after cancelling the repo has %q and the home %q", after["dotfiles/zed/"+live], after[live])
	}

	x.send("i").see("IMPORT INTO ZED").send(enter).see("enter apply").send(enter).see("in sync", "1 in zed").quit()
	after := tree(t, home)
	if got, want := after[live], "-> ../../dotfiles/zed/"+live; got != want {
		t.Errorf("%s is %q, want %q", live, got, want)
	}
	if got := after["dotfiles/zed/"+live]; got != before[live] {
		t.Errorf("the package has %q, want %q", got, before[live])
	}
	if got, want := after["dotfiles/andre.yml"], strings.Replace(before["dotfiles/andre.yml"], "[aerospace]", "[aerospace, zed]", 1); got != want {
		t.Errorf("andre.yml is %q, want %q", got, want)
	}
	must(t, w, 0, []string{"in sync"}, "status")
}

func TestTUIImportsAPackageOfAnOldRepo(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home)
	x := openTUI(t, w, world.Workbench).see("in sync").send("4").see("FROM home  ~")
	x.send("f").see("WHERE FILES COME FROM").send("~/old").see("▸ ~/old-dotfiles").send(enter)
	x.see("FROM old repo  ~/old-dotfiles", "a package").click("vim").see("▸   ▸ vim").send(" ")
	x.see("TO vim", "+ .vimrc", "will be copied").click(" Import  ").see("IMPORT INTO VIM").click("only on this machine").see("✓ only on this machine")
	x.send(enter).see("enter apply").send(enter).see("in sync", "Linked 1 file").quit()
	after := tree(t, home)
	if got := after[".vimrc"]; got != "-> dotfiles/vim/.vimrc" {
		t.Errorf(".vimrc is %q", got)
	}
	if got, want := after["dotfiles/vim/.vimrc"], before["old-dotfiles/vim/.vimrc"]; got != want || got != after["old-dotfiles/vim/.vimrc"] {
		t.Errorf("the copy is %q, want %q, and the old one stays", got, want)
	}
}

// TestTUIFilesByMouse does the whole job without a key, on the smallest usual terminal.
func TestTUIFilesByMouse(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home)
	x := openTUI(t, w, world.Workbench).see("in sync")
	x.resize(80, 24)
	x.click(" Files").see("FROM home  ~", "no package")
	x.click(".inputrc").see("PREVIEW  ~/.inputrc").click("space mark").see("■ · .inputrc")
	x.click("New package").see("NEW PACKAGE FROM").click(" Choose ").see("IMPORT INTO INPUTRC", "+ .inputrc", "✓ in profile workbench")
	x.click("only on this machine").see("✓ only on this machine").click(" Cancel ")
	x.see("1 to copy", "space mark").click(" Import ").see("✓ in profile workbench")
	x.click("⇣ Import  ").see("enter apply", "1 file becomes a link").click(" Apply  ").see("in sync", "No package is chosen yet")

	x.click("FROM home").see("WHERE FILES COME FROM", "  ~/old-dotfiles").click("  ~/old-dotfiles").see("▸ ~/old-dotfiles").click("▸ ~/old-dotfiles")
	x.see("FROM old repo", "a package").click("vim").see("▸   ▸ vim").click("space mark").see("TO vim", "+ .vimrc").click(" Import ")
	x.see("IMPORT INTO VIM", "Link it in the home").click("⇣ Import  ").see("enter apply", "1 link to make").click(" Apply  ").see("in sync", "✓ .vimrc")

	x.click("TO vim").see("part of a name").click("inputrc").see("▸ inputrc").click("▸ inputrc").see("TO inputrc", "✓ .inputrc")
	x.click("✓ .inputrc").click("Take out").see("enter apply", "a real copy stays").click(" Apply  ").see("in sync", "No files yet").quit()
	after := tree(t, home)
	if after[".inputrc"] != before[".inputrc"] || after["dotfiles/inputrc/.inputrc"] != "" {
		t.Errorf(".inputrc is %q, and %q in the package", after[".inputrc"], after["dotfiles/inputrc/.inputrc"])
	}
	if got := after[".vimrc"]; got != "-> dotfiles/vim/.vimrc" {
		t.Errorf(".vimrc is %q", got)
	}
	if got := after["old-dotfiles/vim/.vimrc"]; got != before["old-dotfiles/vim/.vimrc"] {
		t.Errorf("the old repo has %q", got)
	}
}

// TestTUIKilledDuringAReview: the copies wait in the package, and andre says so until they are out.
func TestTUIKilledDuringAReview(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	x := openTUI(t, w, world.Workbench).see("in sync").send("4").see("FROM home  ~").click(".inputrc").send(" n")
	x.see("NEW PACKAGE FROM").send(enter).see("IMPORT INTO INPUTRC").send(enter).see("enter apply")
	must(t, w, 0, []string{"in sync"}, "status") // the review is open
	if err := x.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = x.cmd.Wait() // it was killed
	must(t, w, 1, []string{"out of sync", "import    inputrc: a stopped import left .inputrc in the package: import the files again to go on, or take them out, with andre fix inputrc"}, "status")

	x = openTUI(t, w, world.Workbench).see("NEEDS YOU 1", "inputrc · import").send(enter).see("enter apply", "TAKE OUT OF INPUTRC", "the folder inputrc moves to the trash")
	x.send(enter).see("Nothing needs you").quit()
	must(t, w, 0, []string{"in sync"}, "status")
	after := tree(t, home, ".local")
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s is %q, want %q", path, after[path], was)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d paths, want %d", len(after), len(before))
	}
}
