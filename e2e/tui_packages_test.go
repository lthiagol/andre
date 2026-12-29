//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

func TestTUIRenamesAndDeletesAPackage(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	bashrc := readFile(t, filepath.Join(home, "dotfiles/bash/.bashrc"))

	x := openTUI(t, w, world.Workbench).see("in sync")
	x.send("2").see("PACKAGES 10", "NOT ON THIS MACHINE").send("/bash").see("PACKAGES 1 of 10").send(enter)
	x.send("R").see("RENAME BASH").send("2").see("bash2").send(enter)
	x.see("RENAME BASH TO BASH2", "IN THE REPO", "the folder bash becomes bash2", "enter apply")
	x.send(enter).see("Done: Rename bash to bash2.", "~/dotfiles/bash2", "in sync")
	after := tree(t, home)
	if got := after[".bashrc"]; got != "-> dotfiles/bash2/.bashrc" {
		t.Errorf(".bashrc is %q", got)
	}
	if _, err := os.Lstat(filepath.Join(home, "dotfiles/bash")); !os.IsNotExist(err) {
		t.Errorf("the old folder: %v", err)
	}
	if yml := readFile(t, filepath.Join(home, "dotfiles/andre.yml")); !strings.Contains(yml, "bash2") {
		t.Errorf("andre.yml is\n%s", yml)
	}

	x.click(" Delete  ").see("DELETE BASH2", "Profiles that lose it:").send("d").see("moves to the trash", "enter apply")
	x.send(enter).see("Trash: ~/.local/state/andre/trash/", "PACKAGES 9").quit()
	if _, err := os.Lstat(filepath.Join(home, ".bashrc")); !os.IsNotExist(err) {
		t.Errorf("the link: %v", err)
	}
	trashed, err := filepath.Glob(filepath.Join(home, ".local/state/andre/trash/*/bash2/.bashrc"))
	if err != nil || len(trashed) != 1 || readFile(t, trashed[0]) != bashrc {
		t.Errorf("in the trash: %v, %v", trashed, err)
	}
	must(t, w, 0, []string{"in sync"}, "status")
}

// TestTUIFinishesAStoppedRename: a rename was killed after its note was written. Enter on the
// stopped problem reviews the rest of it, and applying that ends it.
func TestTUIFinishesAStoppedRename(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	state, dots := filepath.Join(home, ".local/state/andre"), w.Repo(world.Workbench)
	for _, dir := range []string{state, filepath.Join(dots, "shell")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(dots)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "renames"), []byte(`[{"Repo":"`+real+`","Old":"bash","New":"shell"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	x := openTUI(t, w, world.Workbench).see("bash · stopped")
	x.send(enter).see("RENAME BASH TO SHELL", "enter apply")
	x.send(enter).see("Done: Rename bash to shell.", "Nothing needs you").quit()
	must(t, w, 0, []string{"in sync"}, "status")
	after := tree(t, home)
	if got := after[".bashrc"]; got != "-> dotfiles/shell/.bashrc" {
		t.Errorf(".bashrc is %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dots, "bash")); !os.IsNotExist(err) {
		t.Errorf("the old folder: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(state, "renames")); !os.IsNotExist(err) {
		t.Errorf("the note: %v", err)
	}
}

func TestTUIOpensTheEditor(t *testing.T) {
	w := newWorld(t, "synced")
	editor := filepath.Join(t.TempDir(), "my editor")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\necho \"$1 -- edited\" >> \"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	x := openTUI(t, w, world.Workbench, "EDITOR='"+editor+"' -w").see("in sync")
	x.send("2").see("PACKAGES 10").send("/nvim").see("PACKAGES 1 of 10").send(enter).send("e")
	x.see("changed in git", "PACKAGES 1 of 10").quit() // back, and it read the repo again
	if got := readFile(t, filepath.Join(w.Repo(world.Workbench), "nvim/.config/nvim/init.lua")); !strings.HasSuffix(got, "-w -- edited\n") {
		t.Errorf("the file is %q", got)
	}

	x = openTUI(t, w, world.Workbench, "EDITOR=").see("Machine")
	x.send("2").see("PACKAGES 10").send("e").see("$EDITOR is not set").quit()
}
