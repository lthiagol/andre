package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// snap lists everything in the home, the repo included: links by text, files by mode and content.
// git's own files and andre's state are left out.
func snap(t *testing.T, a App) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(a.Paths.Home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == filepath.Join(a.Paths.Home, ".local") || d.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(a.Paths.Home, path)
		switch {
		case d.IsDir():
			out[rel] = "folder"
		case d.Type()&fs.ModeSymlink != 0:
			dest, err := os.Readlink(path)
			out[rel] = "-> " + dest
			return err
		default:
			fi, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			out[rel] = fmt.Sprintf("%v %q", fi.Mode(), data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// diff lists what is different: "- path" gone, "+ path" new, "~ path" changed; links with their text.
func diff(before, after map[string]string) []string {
	var out []string
	text := func(m map[string]string, k string) string {
		if strings.HasPrefix(m[k], "-> ") {
			return k + " " + m[k]
		}
		return k
	}
	all := maps.Clone(before)
	maps.Copy(all, after)
	for _, k := range slices.Sorted(maps.Keys(all)) {
		_, was := before[k]
		_, is := after[k]
		switch {
		case !is:
			out = append(out, "- "+text(before, k))
		case !was:
			out = append(out, "+ "+text(after, k))
		case before[k] != after[k]:
			out = append(out, "~ "+text(after, k))
		}
	}
	return out
}

func sameTree(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	if d := diff(before, after); len(d) > 0 {
		t.Errorf("%s: %q", what, d)
	}
}

func apply(t *testing.T, a App, c *Change, err error) *Change {
	t.Helper()
	if err == nil {
		_, err = a.Apply(c, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type action struct {
	name    string
	prepare func(t *testing.T, w world.World, a App)
	plan    func(a App, s *Snapshot) (*Change, error)
	steps   []string
	diff    []string
	extras  []string
	trash   []string // paths in the trash of this run
	yml     string   // a line of andre.yml after it
}

// still is what a user would mark: the files that the package has now.
func still(s *Snapshot, pkg string, rels ...string) []string {
	return slices.DeleteFunc(rels, func(rel string) bool {
		return !slices.ContainsFunc(s.pkg(pkg).Files, func(f link.File) bool { return f.Rel == rel })
	})
}

var repoActions = []action{
	{name: "rename a package of a profile",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.RenamePackage(s, "bash", "shell") },
		steps: []string{"replace shell .bashrc", "replace shell .profile"},
		diff: []string{"~ .bashrc -> dotfiles/shell/.bashrc", "~ .profile -> dotfiles/shell/.profile", "~ dotfiles/andre.yml",
			"- dotfiles/bash", "- dotfiles/bash/.bashrc", "- dotfiles/bash/.profile",
			"+ dotfiles/shell", "+ dotfiles/shell/.bashrc", "+ dotfiles/shell/.profile"},
		extras: []string{"btop"}, yml: "base:      { packages: [shell, git, ssh, nvim] }"},
	{name: "rename an extra",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.RenamePackage(s, "btop", "top") },
		steps: []string{"replace top .config/btop/btop.conf"},
		diff: []string{"~ .config/andre/config.yml", "~ .config/btop/btop.conf -> ../../dotfiles/top/.config/btop/btop.conf",
			"- dotfiles/btop", "- dotfiles/btop/.config", "- dotfiles/btop/.config/btop", "- dotfiles/btop/.config/btop/btop.conf",
			"+ dotfiles/top", "+ dotfiles/top/.config", "+ dotfiles/top/.config/btop", "+ dotfiles/top/.config/btop/btop.conf"},
		extras: []string{"top"}},
	{name: "delete a package of two profiles",
		prepare: func(t *testing.T, w world.World, a App) {
			editRepo(t, w, world.Workbench, "packages: [aerospace]", "packages: [aerospace, bash]")
		},
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.DeletePackage(s, "bash") },
		steps: []string{"remove bash .bashrc", "remove bash .profile"},
		diff: []string{"- .bashrc -> dotfiles/bash/.bashrc", "- .profile -> dotfiles/bash/.profile", "~ dotfiles/andre.yml",
			"- dotfiles/bash", "- dotfiles/bash/.bashrc", "- dotfiles/bash/.profile"},
		extras: []string{"btop"}, trash: []string{"bash", "bash/.bashrc", "bash/.profile"}, yml: "packages: [aerospace] }"},
	{name: "delete an extra",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.DeletePackage(s, "btop") },
		steps: []string{"remove btop .config/btop/btop.conf"},
		diff: []string{"~ .config/andre/config.yml", "- .config/btop/btop.conf -> ../../dotfiles/btop/.config/btop/btop.conf",
			"- dotfiles/btop", "- dotfiles/btop/.config", "- dotfiles/btop/.config/btop", "- dotfiles/btop/.config/btop/btop.conf"},
		trash: []string{"btop", "btop/.config", "btop/.config/btop", "btop/.config/btop/btop.conf"}},
	{name: "take out",
		plan: func(a App, s *Snapshot) (*Change, error) {
			return a.TakeOut(s, "nvim", still(s, "nvim", ".config/nvim/lua/plugins/lsp.lua", ".config/nvim/init.lua"))
		},
		steps: []string{"copy out nvim .config/nvim/init.lua", "copy out nvim .config/nvim/lua/plugins/lsp.lua"},
		diff: []string{"~ .config/nvim/init.lua", "~ .config/nvim/lua/plugins/lsp.lua",
			"- dotfiles/nvim/.config/nvim/init.lua", "- dotfiles/nvim/.config/nvim/lua/plugins", "- dotfiles/nvim/.config/nvim/lua/plugins/lsp.lua"},
		extras: []string{"btop"}, trash: []string{"nvim", "nvim/.config", "nvim/.config/nvim", "nvim/.config/nvim/init.lua",
			"nvim/.config/nvim/lua", "nvim/.config/nvim/lua/plugins", "nvim/.config/nvim/lua/plugins/lsp.lua"}},
	{name: "move to a package of the profile",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.MoveFiles(s, "bash", "git", []string{".profile"}) },
		steps: []string{"replace git .profile"},
		diff:  []string{"~ .profile -> dotfiles/git/.profile", "- dotfiles/bash/.profile", "+ dotfiles/git/.profile"}, extras: []string{"btop"}},
	{name: "move to a new package, with a file that the home does not have yet",
		prepare: func(t *testing.T, w world.World, a App) {
			write(t, filepath.Join(w.Repo(world.Workbench), "shell", ".new", "rc"), "new\n")
		},
		plan: func(a App, s *Snapshot) (*Change, error) {
			return a.MoveFiles(s, "bash", "shell", still(s, "bash", ".profile", ".bashrc"))
		},
		steps: []string{"replace shell .bashrc", "link shell .new/rc", "replace shell .profile"},
		diff: []string{"~ .bashrc -> dotfiles/shell/.bashrc", "~ .config/andre/config.yml", "+ .new", "+ .new/rc -> ../dotfiles/shell/.new/rc",
			"~ .profile -> dotfiles/shell/.profile", "- dotfiles/bash/.bashrc", "- dotfiles/bash/.profile",
			"+ dotfiles/shell/.bashrc", "+ dotfiles/shell/.profile"},
		extras: []string{"btop", "shell"}},
}

func (x action) setup(t *testing.T) (world.World, App) {
	t.Helper()
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	if x.prepare != nil {
		x.prepare(t, w, a)
	}
	return w, a
}

func TestRepoActions(t *testing.T) {
	for _, x := range actions {
		t.Run(x.name, func(t *testing.T) {
			w, a := x.setup(t)
			before := snap(t, a)
			c, err := x.plan(a, load(t, a))
			if err != nil {
				t.Fatal(err)
			}
			sameTree(t, "planning wrote", before, snap(t, a))
			equal(t, "steps", steps(c), x.steps)
			if len(c.Repo) == 0 || c.Empty() {
				t.Errorf("the review says nothing about the repo: %+v", c)
			}
			apply(t, a, c, nil)
			equal(t, "diff", diff(before, snap(t, a)), x.diff)
			s := load(t, a)
			if !s.InSync {
				t.Errorf("not in sync: %q", problems(a, s))
			}
			equal(t, "extras", s.Config.Extras, x.extras)
			yml, _ := os.ReadFile(filepath.Join(w.Repo(world.Workbench), repo.File))
			if !strings.Contains(string(yml), x.yml) {
				t.Errorf("andre.yml has no %q:\n%s", x.yml, yml)
			}
			var trash []string
			if c.Trash != "" {
				top := filepath.Dir(c.Trash)
				if filepath.Dir(top) != filepath.Join(a.Paths.State, "trash") {
					t.Errorf("trash is %s", c.Trash)
				}
				filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
					if path == top {
						return err
					}
					rel, _ := filepath.Rel(top, path)
					trash = append(trash, rel)
					// What was in the repo is in the trash, byte for byte.
					if !d.IsDir() {
						fi, _ := d.Info()
						data, _ := os.ReadFile(path)
						if got := fmt.Sprintf("%v %q", fi.Mode(), data); got != before["dotfiles/"+rel] {
							t.Errorf("trash/%s is %s, want %s", rel, got, before["dotfiles/"+rel])
						}
					}
					return err
				})
			}
			equal(t, "trash", trash, x.trash)
		})
	}
}

// hooks counts the points at which an action can stop.
func (x action) hooks(t *testing.T) (n int, end map[string]string) {
	t.Helper()
	_, a := x.setup(t)
	a.hook = func(string) error { n++; return nil }
	c, err := x.plan(a, load(t, a))
	apply(t, a, c, err)
	return n, snap(t, a)
}

func TestRepoActionsUndo(t *testing.T) {
	for _, x := range actions {
		n, end := x.hooks(t)
		if n < 3 {
			t.Errorf("%s: only %d steps", x.name, n)
		}
		for i := range n {
			t.Run(fmt.Sprintf("%s/%d", x.name, i), func(t *testing.T) {
				_, a := x.setup(t)
				before := snap(t, a)
				boom := errors.New("boom")
				at := 0
				a.hook = func(string) error {
					at++
					if at == i+1 {
						return boom
					}
					return nil
				}
				c, err := x.plan(a, load(t, a))
				if err != nil {
					t.Fatal(err)
				}
				rep, err := a.Apply(c, nil)
				if !errors.Is(err, boom) || !strings.HasSuffix(err.Error(), "(everything was put back)") || len(rep.Done) != 0 || c.Trash != "" {
					t.Fatalf("err %v, %d steps done, trash %q", err, len(rep.Done), c.Trash)
				}
				sameTree(t, "not put back", before, snap(t, a))
				if left, _ := os.ReadDir(filepath.Join(a.Paths.State, "trash")); len(left) > 0 {
					t.Errorf("%d folders in the trash", len(left))
				}
				s := load(t, a)
				if x.prepare == nil && !s.InSync {
					t.Errorf("not in sync: %q", problems(a, s))
				}
				a.hook = nil
				c, err = x.plan(a, s)
				apply(t, a, c, err)
				sameTree(t, "the second try", end, snap(t, a))
			})
		}
	}
}

// readable reads every file of the home outside the repo, through its link.
func readable(a App, tree map[string]string) map[string]string {
	out := map[string]string{}
	for rel, what := range tree {
		if what == "folder" || strings.HasPrefix(rel, "dotfiles/") || strings.HasPrefix(rel, ".config/andre/") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(a.Paths.Home, rel))
		out[rel] = fmt.Sprintf("%q %v", data, err)
	}
	return out
}

// TestRepoActionsKilled stops without any undo: no file of the home may be out of reach, and the
// action can be done again.
func TestRepoActionsKilled(t *testing.T) {
	for _, x := range actions {
		n, end := x.hooks(t)
		for i := range n {
			t.Run(fmt.Sprintf("%s/%d", x.name, i), func(t *testing.T) {
				_, a := x.setup(t)
				before := snap(t, a)
				was := readable(a, before)
				at := 0
				a.hook = func(string) error {
					at++
					if at == i+1 {
						panic("killed")
					}
					return nil
				}
				c, err := x.plan(a, load(t, a))
				if err != nil {
					t.Fatal(err)
				}
				func() {
					defer func() { recover() }()
					a.Apply(c, nil)
				}()
				// A delete takes the files out of the home, which the review says.
				deleted := strings.HasPrefix(x.name, "delete")
				if now := readable(a, before); !deleted {
					sameTree(t, "out of reach", was, now)
				}
				a.hook = nil
				s := load(t, a)
				c, err = x.plan(a, s)
				apply(t, a, c, err)
				if s = load(t, a); !s.InSync {
					t.Errorf("not in sync: %q", problems(a, s))
				}
				for _, note := range []string{renamesFile(a.Paths.State), movesFile(a.Paths.State)} {
					if exists(note) {
						t.Errorf("%s stays", note)
					}
				}
				now := snap(t, a)
				maps.DeleteFunc(now, func(k, what string) bool { // git keeps no empty folder either
					return what == "folder" && end[k] == ""
				})
				sameTree(t, "after the second try", end, now)
			})
		}
	}
}

// TestLinksFailInARename: link.Apply itself fails, after the copies and andre.yml.
func TestLinksFailInARename(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	a.hook = func(step string) error {
		if step == "the links" {
			remove(t, filepath.Join(a.Paths.Home, ".bashrc"))
			write(t, filepath.Join(a.Paths.Home, ".bashrc"), "mine now\n")
		}
		return nil
	}
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrChanged) {
		t.Fatalf("got %v, want ErrChanged", err)
	}
	equal(t, "diff", diff(before, snap(t, a)), []string{"~ .bashrc"})
}

// TestUndoKeepsWhatSomebodyChanged: a file edited while the action ran is never overwritten.
func TestUndoKeepsWhatSomebodyChanged(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	rc := filepath.Join(a.Paths.Home, ".bashrc")
	a.hook = func(step string) error {
		if step == "the package" {
			write(t, rc, "edited\n")
			return errors.New("boom")
		}
		return nil
	}
	c, err := a.TakeOut(load(t, a), "bash", []string{".bashrc", ".profile"})
	if err != nil {
		t.Fatal(err)
	}
	rep, err := a.Apply(c, nil)
	if err == nil || !strings.Contains(err.Error(), "not everything was put back") || !strings.Contains(err.Error(), "~/.bashrc") || len(rep.Done) != 1 {
		t.Errorf("err %v, done %d", err, len(rep.Done))
	}
	if data, _ := os.ReadFile(rc); string(data) != "edited\n" {
		t.Errorf(".bashrc is %q", data)
	}
	if dest, _ := os.Readlink(filepath.Join(a.Paths.Home, ".profile")); dest != "dotfiles/bash/.profile" {
		t.Errorf(".profile -> %q", dest)
	}
}

func TestAndreYMLChangedSinceThePlan(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	for _, plan := range []func(*Snapshot) (*Change, error){
		func(s *Snapshot) (*Change, error) { return a.RenamePackage(s, "bash", "shell") },
		func(s *Snapshot) (*Change, error) { return a.DeletePackage(s, "bash") },
	} {
		c, err := plan(load(t, a))
		if err != nil {
			t.Fatal(err)
		}
		editRepo(t, w, world.Workbench, "# The profiles", "# My profiles")
		before := snap(t, a)
		rep, err := a.Apply(c, nil)
		if !errors.Is(err, repo.ErrChanged) || !errors.Is(err, link.ErrChanged) || len(rep.Done) != 0 {
			t.Errorf("got %v, %d done", err, len(rep.Done))
		}
		sameTree(t, "not put back", before, snap(t, a))
		editRepo(t, w, world.Workbench, "# My profiles", "# The profiles")
	}
}

func TestFoldedPackages(t *testing.T) {
	a := appOn(t, newWorld(t, "links"), world.Workbench)
	s := load(t, a)
	_, errOut := a.TakeOut(s, "nvim", []string{".config/nvim/init.lua"})
	_, errMove := a.MoveFiles(s, "nvim", "git", []string{".config/nvim/init.lua"})
	_, errRename := a.RenamePackage(s, "nvim", "vim")
	for _, err := range []error{errOut, errMove, errRename} {
		if err == nil || !strings.Contains(err.Error(), "~/.config/nvim is one link") || !strings.Contains(err.Error(), "stow nvim first") {
			t.Errorf("got %v", err)
		}
	}
	// Undoing a delete gives the one link back.
	a = appOn(t, newWorld(t, "links"), world.Workbench)
	before := snap(t, a)
	a.hook = func(step string) error {
		if step == "the trash" {
			return errors.New("boom")
		}
		return nil
	}
	c, err := a.DeletePackage(load(t, a), "nvim")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apply(c, nil); err == nil {
		t.Fatal("no error")
	}
	sameTree(t, "not put back", before, snap(t, a))
}

func TestRepoActionErrors(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	write(t, filepath.Join(dots, "other", ".profile"), "another\n")
	write(t, filepath.Join(dots, "odd", ".config"), "a file\n")
	write(t, filepath.Join(dots, "picky", ".stow-local-ignore"), "\\.bashrc\n")
	write(t, filepath.Join(dots, "own", ".real"), "x\n")
	if err := os.Symlink(".real", filepath.Join(dots, "own", ".alias")); err != nil {
		t.Fatal(err)
	}
	s := load(t, a)
	before := snap(t, a)
	for _, c := range []struct {
		name string
		do   func() error
		want string
	}{
		{"new with a taken name", func() error { return a.NewPackage(s, "BASH") }, "choose another name"},
		{"new with a bad name", func() error { return a.NewPackage(s, "-x") }, "bad package name"},
		{"rename to a taken name", func() error { _, err := a.RenamePackage(s, "bash", "Git"); return err }, "choose another name"},
		{"rename to another package", func() error { _, err := a.RenamePackage(s, "bash", "git"); return err }, "choose another name"},
		{"rename to itself", func() error { _, err := a.RenamePackage(s, "bash", "bash"); return err }, "another name"},
		{"rename of nothing", func() error { _, err := a.RenamePackage(s, "nope", "x"); return err }, `no package "nope"`},
		{"delete of nothing", func() error { _, err := a.DeletePackage(s, "nope"); return err }, `no package "nope"`},
		{"take out nothing", func() error { _, err := a.TakeOut(s, "bash", nil); return err }, "mark one first"},
		{"take out a file it has not", func() error { _, err := a.TakeOut(s, "bash", []string{".x"}); return err }, "bash has no file .x"},
		{"move to itself", func() error { _, err := a.MoveFiles(s, "bash", "bash", []string{".profile"}); return err }, "another package"},
		{"move over another file", func() error { _, err := a.MoveFiles(s, "bash", "other", []string{".profile"}); return err }, "other has another .profile"},
		{"move under a file", func() error {
			_, err := a.MoveFiles(s, "btop", "odd", []string{".config/btop/btop.conf"})
			return err
		}, "odd has a file .config"},
		{"move to where it is ignored", func() error { _, err := a.MoveFiles(s, "bash", "picky", []string{".bashrc"}); return err }, "picky ignores .bashrc"},
		{"move half of a pair", func() error { _, err := a.MoveFiles(s, "own", "git", []string{".alias"}); return err }, "move both"},
		{"move into a clash", func() error {
			_, err := a.MoveFiles(s, "ssh", "starship-lite", []string{".ssh/config"})
			return err
		}, "starship and starship-lite both have"},
	} {
		if err := c.do(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	sameTree(t, "a refused action wrote", before, snap(t, a))

	if err := a.NewPackage(s, "fresh"); err != nil {
		t.Fatal(err)
	}
	equal(t, "new package", diff(before, snap(t, a)), []string{"+ dotfiles/fresh"})
	c, err := a.DeletePackage(load(t, a), "fresh")
	apply(t, a, c, err)
	sameTree(t, "after deleting it", before, snap(t, a))
}

// TestMoveKeepsWhatIsNotALink: a real file in the home is backed up when equal, and left when not.
func TestMoveKeepsWhatIsNotALink(t *testing.T) {
	a := appOn(t, newWorld(t, "conflict"), world.Workbench)
	before := snap(t, a)
	c, err := a.MoveFiles(load(t, a), "ghostty", "bash", []string{".config/ghostty/config", ".config/ghostty/themes/night"})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "steps", steps(c), []string{"replace bash .config/ghostty/themes/night"})
	if !strings.Contains(strings.Join(c.Notes, "\n"), "~/.config/ghostty/config is a different file, so it stays") {
		t.Errorf("notes %q", c.Notes)
	}
	apply(t, a, c, nil)
	if snap(t, a)[".config/ghostty/config"] != before[".config/ghostty/config"] {
		t.Error("the user's own file changed")
	}
	c, err = a.MoveFiles(load(t, a), "git", "bash", []string{".gitconfig"})
	apply(t, a, c, err)
	if dest, _ := os.Readlink(filepath.Join(a.Paths.Home, ".gitconfig")); dest != "dotfiles/bash/.gitconfig" {
		t.Errorf(".gitconfig -> %q", dest)
	}
}

func TestProfiles(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	entries, err := a.CheckProfile(s, ProfileEdit{Name: "laptop", Includes: []string{"base"}, Packages: []string{"tmux", "nope"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, fmt.Sprintf("%s %s %v", e.Package, e.From, e.Missing))
	}
	equal(t, "entries", got, []string{"tmux laptop false", "nope laptop true", "bash base false", "git base false", "ssh base false", "nvim base false"})
	for _, c := range []struct {
		name, old string
		e         ProfileEdit
		check     string // "" when CheckProfile has nothing against it
		save      string
	}{
		{"a clash", "", ProfileEdit{Name: "x", Packages: []string{"starship", "starship-lite"}}, "starship and starship-lite", "starship and starship-lite"},
		{"an unknown include", "", ProfileEdit{Name: "x", Includes: []string{"nope"}}, "take that include out", `"nope"`},
		{"a circle", "base", ProfileEdit{Name: "base", Includes: []string{"desktop"}}, "include each other", "include each other"},
		{"a taken name", "", ProfileEdit{Name: "base"}, "", "exists"},
		{"an unknown package", "", ProfileEdit{Name: "x", Packages: []string{"nope"}}, "", `no package "nope"`},
		{"an unknown profile", "nope", ProfileEdit{Name: "x"}, "", `"nope"`},
	} {
		if _, err := a.CheckProfile(s, c.e); (err == nil) != (c.check == "") || err != nil && !strings.Contains(err.Error(), c.check) {
			t.Errorf("%s: check says %v, want %q", c.name, err, c.check)
		}
		if err := a.SaveProfile(s, c.old, c.e); err == nil || !strings.Contains(err.Error(), c.save) {
			t.Errorf("%s: save says %v, want %q", c.name, err, c.save)
		}
	}
	for name, want := range map[string]string{"workbench": "active on this machine", "desktop": "workbench, notebook", "nope": "the repo has: base"} {
		if err := a.DeleteProfile(s, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("delete %s: %v, want %q", name, err, want)
		}
	}
	yml := filepath.Join(w.Repo(world.Workbench), repo.File)
	was, _ := os.ReadFile(yml)
	before := snap(t, a)
	if err := a.SaveProfile(s, "", ProfileEdit{Name: "laptop", Includes: []string{"base"}, Packages: []string{"tmux", "tmux"}}); err != nil {
		t.Fatal(err)
	}
	equal(t, "a new profile changes", diff(before, snap(t, a)), []string{"~ dotfiles/andre.yml"})
	p, _ := load(t, a).Repo.Profile("laptop")
	equal(t, "its packages", p.Packages, []string{"tmux"})
	equal(t, "its includes", p.Includes, []string{"base"})
	if err := a.DeleteProfile(load(t, a), "laptop"); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(yml); string(now) != string(was) {
		t.Errorf("andre.yml after a delete:\n%s", now)
	}
}

func TestRenameOfTheActiveProfile(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	e := ProfileEdit{Name: "studio", Includes: []string{"desktop"}, Packages: []string{"aerospace"}}
	before := snap(t, a)
	// config.yml cannot be written through a link: nothing may be saved then.
	file := a.Paths.File()
	if err := os.Rename(file, file+".real"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file+".real", file); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveProfile(load(t, a), "workbench", e); err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Fatalf("got %v", err)
	}
	if err := os.Rename(file+".real", file); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "not put back", before, snap(t, a))

	if err := a.SaveProfile(load(t, a), "workbench", e); err != nil {
		t.Fatal(err)
	}
	if s := load(t, a); s.Config.Profile != "studio" || !s.InSync {
		t.Errorf("profile %q, in sync %v", s.Config.Profile, s.InSync)
	}
}

func TestBadNameCanBeRenamed(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Workbench), "-bad", ".x"), "x\n")
	c, err := a.RenamePackage(load(t, a), "-bad", "good")
	apply(t, a, c, err)
	if s := load(t, a); len(s.Repo.BadNames) != 0 || s.pkg("good") == nil {
		t.Errorf("bad names %q", s.Repo.BadNames)
	}
}

func TestSecondAndreWaits(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	unlock, err := lockRepo(a.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrLocked) {
		t.Errorf("got %v, want ErrLocked", err)
	}
	unlock()
	apply(t, a, c, nil)
}

func TestRepoActionsNotSetUp(t *testing.T) {
	a := appOn(t, newWorld(t, "empty"), world.Workbench)
	s := load(t, a)
	_, errRename := a.RenamePackage(s, "a", "b")
	_, errDelete := a.DeletePackage(s, "a")
	_, errCheck := a.CheckProfile(s, ProfileEdit{})
	_, errList := a.List(context.Background(), s, "~", false)
	_, errOut := a.TakeOut(s, "a", []string{"b"})
	_, errMove := a.MoveFiles(s, "a", "b", []string{"c"})
	for i, err := range []error{errRename, errDelete, errCheck, errList, errOut, errMove, a.NewPackage(s, "a"),
		a.SaveProfile(s, "", ProfileEdit{Name: "a"}), a.DeleteProfile(s, "a")} {
		if !errors.Is(err, machine.ErrNoConfig) {
			t.Errorf("action %d: %v", i, err)
		}
	}
	if s.Notes() != nil {
		t.Error("notes without a repo")
	}
}

// TestChangeID: the same change has the same id, and what the id is made of gives another: the
// profile, and the title. SecretsOK is not in it, and a change with parts has none.
func TestChangeID(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.Stow(load(t, a), "tmux")
	if err != nil {
		t.Fatal(err)
	}
	id := c.ID()
	if len(id) != 16 {
		t.Fatalf("id %q, want 16 hex characters", id)
	}
	again, err := a.Stow(load(t, a), "tmux")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID() != id {
		t.Errorf("the same change gives id %q, was %q", again.ID(), id)
	}
	other := *c
	other.now.Profile = "laptop"
	if other.ID() == id {
		t.Error("another profile with the same links gives the same id")
	}
	titled := *c
	titled.Title = "Stow tmux, later"
	if titled.ID() == id {
		t.Error("another title gives the same id")
	}
	warned := *c
	warned.Notes = append(slices.Clone(c.Notes), "a new warning")
	if warned.ID() == id {
		t.Error("another warning gives the same id")
	}
	extra := *c
	extra.now.Extras = append(slices.Clone(c.now.Extras), "vim")
	if extra.ID() == id {
		t.Error("another extra gives the same id")
	}
	secret := *c
	secret.SecretsOK = true
	if secret.ID() != id {
		t.Errorf("SecretsOK changes the id: %q, was %q", secret.ID(), id)
	}
	parts := *c
	parts.parts = make([]part, 1)
	if parts.ID() != "" {
		t.Errorf("a change with parts has id %q, want none", parts.ID())
	}
}
