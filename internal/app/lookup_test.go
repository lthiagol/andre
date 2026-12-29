package app

import (
	"errors"
	"slices"
	"testing"

	"andre/e2e/world"
	"andre/internal/machine"
)

// TestLookup: a path names the file in the home, the file in the repo, a folder of either, or the
// linked folder that makes a file; the package is the one that has it.
func TestLookup(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	for _, c := range []struct {
		name  string
		paths []string
		pkg   string
		want  string   // the package
		rels  []string // sorted
	}{
		{"a file in the home", []string{home + "/.bashrc"}, "", "bash", []string{".bashrc"}},
		{"the file in the repo", []string{repo + "/bash/.bashrc"}, "", "bash", []string{".bashrc"}},
		{"a folder of the home", []string{home + "/.config/nvim"}, "", "nvim", []string{
			".config/nvim/init.lua", ".config/nvim/lua/config/options.lua", ".config/nvim/lua/plugins/lsp.lua"}},
		{"a folder of the repo", []string{repo + "/nvim/.config"}, "", "nvim", []string{
			".config/nvim/init.lua", ".config/nvim/lua/config/options.lua", ".config/nvim/lua/plugins/lsp.lua"}},
		{"a tilde path", []string{"~/.bashrc"}, "", "bash", []string{".bashrc"}},
		{"the package named", []string{home + "/.bashrc"}, "bash", "bash", []string{".bashrc"}},
		{"the same file twice", []string{home + "/.bashrc", repo + "/bash/.bashrc"}, "", "bash", []string{".bashrc"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			name, files, err := a.Lookup(s, c.paths, c.pkg)
			if err != nil {
				t.Fatal(err)
			}
			var rels []string
			for _, f := range files {
				rels = append(rels, f.Rel)
			}
			slices.Sort(rels)
			if name != c.want || !slices.Equal(rels, c.rels) {
				t.Errorf("got %s %q, want %s %q", name, rels, c.want, c.rels)
			}
		})
	}
}

// A linked folder is one link to the repo's folder: the folder is all its files, and a file under it is one.
func TestLookupLinkedFolder(t *testing.T) {
	w := newWorld(t, "links")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	home := w.Home(world.Workbench)
	for path, n := range map[string]int{home + "/.config/nvim": 3, home + "/.config/nvim/init.lua": 1} {
		name, files, err := a.Lookup(s, []string{path}, "")
		if err != nil || name != "nvim" || len(files) != n {
			t.Errorf("%s: %s, %d files, %v; want %d", path, name, len(files), err, n)
		}
	}
}

// TestLookupRefusals: a path that no package has is refused by name, one bad path refuses all, and
// a path in more than one package needs the package named.
func TestLookupRefusals(t *testing.T) {
	w := newWorld(t, "clash")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	for _, c := range []struct {
		name  string
		paths []string
		pkg   string
		is    error
		text  string
	}{
		{"in no package", []string{home + "/nothing.txt"}, "", nil, "~/nothing.txt is in no package"},
		{"one bad path", []string{home + "/.bashrc", home + "/nothing.txt"}, "", nil, "~/nothing.txt is in no package"},
		{"not in the package named", []string{home + "/.bashrc"}, "git", nil, "~/.bashrc is not in git"},
		{"no such package", []string{home + "/.bashrc"}, "nope", nil, "nope"},
		{"a relative path", []string{"bashrc"}, "", nil, "bashrc is not a full path"},
		{"paths of two packages", []string{home + "/.bashrc", repo + "/git/.gitconfig"}, "", nil,
			"the paths are in more than one package: bash, git"},
		{"a path in two packages", []string{home + "/.config/starship.toml"}, "", ErrSeveral,
			"~/.config/starship.toml is in more than one package: starship, starship-lite"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := a.Lookup(s, c.paths, c.pkg)
			wantErr(t, c.name, err, c.is, c.text)
		})
	}
	// Named, the one package has it.
	if name, files, err := a.Lookup(s, []string{home + "/.config/starship.toml"}, "starship-lite"); err != nil || name != "starship-lite" || len(files) != 1 {
		t.Errorf("named: %s, %v, %v", name, files, err)
	}
	// A machine that is not set up has no packages to look in.
	unset := appOn(t, newWorld(t, "empty"), world.Workbench)
	if _, _, err := unset.Lookup(load(t, unset), []string{home + "/.bashrc"}, ""); !errors.Is(err, machine.ErrNoConfig) {
		t.Errorf("not set up: %v", err)
	}
}
