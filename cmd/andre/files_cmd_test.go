package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestFilesLists: a folder is listed with its package and state; what is junk is hidden until --all.
func TestFilesLists(t *testing.T) {
	w := newWorld(t, "synced")
	code, out, errOut := runIn(t, w, "", "files")
	want := `.config          folder
.ssh             folder
.aerospace.toml  link        22 B  aerospace  linked
.bashrc          link        52 B  bash       linked
.gitconfig       link        73 B  git        linked
.inputrc         file        30 B
.profile         link        32 B  bash       linked
`
	if code != 0 || errOut != "" || out != want {
		t.Errorf("exit %d, err %q, out:\n%s", code, errOut, out)
	}
	code, out, _ = runIn(t, w, "", "files", "--all")
	for _, line := range []string{
		".cache           folder                                      junk: a cache",
		".bash_history    file         3 B                            junk: a history file; may be a secret: a history file: commands can hold passwords",
	} {
		if code != 0 || !strings.Contains(out, line+"\n") {
			t.Errorf("--all: exit %d, no %q in:\n%s", code, line, out)
		}
	}
	code, out, _ = runIn(t, w, "", "files", "~/.config/nvim")
	if code != 0 || out != "lua       folder\ninit.lua  link        49 B  nvim  linked\n" {
		t.Errorf("a folder: exit %d, out %q", code, out)
	}
	empty := filepath.Join(w.Home(world.Workbench), "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runIn(t, w, "", "files", "~/empty"); code != 0 || out != "Nothing in ~/empty.\n" {
		t.Errorf("an empty folder: exit %d, out %q", code, out)
	}
}

// TestFilesJSON: each entry names its kind, its package and its state.
func TestFilesJSON(t *testing.T) {
	w := newWorld(t, "synced")
	var o filesOut
	code, _, _ := jsonRun(t, w, &o, "files")
	if code != 0 || o.Command != "files" || len(o.Files) != 7 {
		t.Fatalf("exit %d: %+v", code, o)
	}
	byName := map[string]jsonFolderEntry{}
	for _, e := range o.Files {
		byName[e.Name] = e
	}
	if e := byName[".bashrc"]; e.Kind != "link" || e.Package != "bash" || e.State != "linked" || e.Path != w.Home(world.Workbench)+"/.bashrc" {
		t.Errorf(".bashrc: %+v", e)
	}
	if e := byName[".inputrc"]; e.Kind != "file" || e.Package != "" || e.State != "" || e.Size != 30 {
		t.Errorf(".inputrc: %+v", e)
	}
	if e := byName[".config"]; e.Kind != "folder" || e.Size != 0 {
		t.Errorf(".config: %+v", e)
	}
}

// TestFilesRefusals: more than one folder, a folder that is not there, and a machine that is not set up.
func TestFilesRefusals(t *testing.T) {
	w := newWorld(t, "synced")
	if code, out, errOut := runIn(t, w, "", "files", "a", "b"); code != 2 || out != "" || errOut != "usage: andre files [folder] [--all]\n" {
		t.Errorf("two folders: exit %d, out %q, err %q", code, out, errOut)
	}
	if code, out, errOut := runIn(t, w, "", "files", "~/nope"); code != 2 || out != "" || !strings.Contains(errOut, "~/nope is not there") {
		t.Errorf("a folder not there: exit %d, out %q, err %q", code, out, errOut)
	}
	unset := newWorld(t, "empty")
	if code, _, errOut := runIn(t, unset, "", "files"); code != 2 || !strings.Contains(errOut, "andre init") {
		t.Errorf("not set up: exit %d, err %q", code, errOut)
	}
}
