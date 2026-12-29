package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

var logTime = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

// undoCase is a change that Undo puts back: prepare sets up the world, do makes the change.
type undoCase struct {
	name    string
	prepare func(t *testing.T, w world.World)
	do      func(t *testing.T, a App)
}

var undoCases = []undoCase{
	{name: "unstow the profile", do: func(t *testing.T, a App) {
		c, err := a.UnstowProfile(load(t, a))
		apply(t, a, c, err)
	}},
	{name: "unstow an extra with copies", do: func(t *testing.T, a App) {
		c, err := a.Unstow(load(t, a), true, "btop")
		apply(t, a, c, err)
	}},
	{name: "rename a package of a profile", do: func(t *testing.T, a App) {
		c, err := a.RenamePackage(load(t, a), "bash", "shell")
		apply(t, a, c, err)
	}},
	{name: "rename an extra", do: func(t *testing.T, a App) {
		c, err := a.RenamePackage(load(t, a), "btop", "top")
		apply(t, a, c, err)
	}},
	{name: "move a file to a package of the profile", do: func(t *testing.T, a App) {
		c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile"})
		apply(t, a, c, err)
	}},
	{name: "move the last files out of a package", do: func(t *testing.T, a App) {
		s := load(t, a)
		c, err := a.MoveFiles(s, "bash", "git", still(s, "bash", ".profile", ".bashrc"))
		apply(t, a, c, err)
	}},
	{name: "move files into an empty package", prepare: func(t *testing.T, w world.World) {
		folder(t, filepath.Join(w.Repo(world.Workbench), "shell"))
	}, do: func(t *testing.T, a App) {
		c, err := a.MoveFiles(load(t, a), "bash", "shell", []string{".profile", ".bashrc"})
		apply(t, a, c, err)
	}},
	{name: "a new package", do: func(t *testing.T, a App) {
		if err := a.NewPackage(load(t, a), "fresh"); err != nil {
			t.Fatal(err)
		}
	}},
	{name: "a new profile", do: func(t *testing.T, a App) {
		if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "fresh", Packages: []string{"git"}}); err != nil {
			t.Fatal(err)
		}
	}},
	{name: "change the packages of a profile", do: func(t *testing.T, a App) {
		e := ProfileEdit{Name: "workbench", Includes: []string{"desktop"}, Packages: []string{"aerospace", "git"}}
		if err := a.SaveProfile(load(t, a), "workbench", e); err != nil {
			t.Fatal(err)
		}
	}},
	{name: "rename the active profile", do: func(t *testing.T, a App) {
		e := ProfileEdit{Name: "studio", Includes: []string{"desktop"}, Packages: []string{"aerospace"}}
		if err := a.SaveProfile(load(t, a), "workbench", e); err != nil {
			t.Fatal(err)
		}
	}},
}

// start makes the change of x in a new world. It returns the app, the ID of the change's entry, the
// tree before the change and the tree after it.
func (x undoCase) start(t *testing.T) (a App, id string, before, after map[string]string) {
	t.Helper()
	w := newWorld(t, "synced")
	a = appOn(t, w, world.Workbench)
	if x.prepare != nil {
		x.prepare(t, w)
	}
	before = snap(t, a)
	x.do(t, a)
	return a, newest(t, a).ID, before, snap(t, a)
}

// sameSettings is sameTree, except for the order of the lines of config.yml: machine.Save puts a key
// that a change took out back at the end, so the same settings can read in another order.
func sameSettings(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	sameTree(t, what, unordered(before), unordered(after))
}

// unordered is the tree with the lines of config.yml sorted.
func unordered(tree map[string]string) map[string]string {
	out := maps.Clone(tree)
	const key = ".config/andre/config.yml"
	mode, quoted, ok := strings.Cut(out[key], " ")
	if !ok {
		return out
	}
	text, err := strconv.Unquote(quoted)
	if err != nil {
		panic(err)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	slices.Sort(lines)
	out[key] = mode + " " + strconv.Quote(strings.Join(lines, "\n")+"\n")
	return out
}

// TestUndoPutsBack: each change is put back, and the home, the repo and both config files are as they
// were before it, byte for byte. The log has the undo, and says what it does.
func TestUndoPutsBack(t *testing.T) {
	for _, x := range undoCases {
		t.Run(x.name, func(t *testing.T) {
			a, id, before, _ := x.start(t)
			orig := newest(t, a)
			c, err := a.Undo(load(t, a), id)
			apply(t, a, c, err)
			sameSettings(t, "after the undo", before, snap(t, a))
			got := newest(t, a)
			switch {
			case got.Do != "undo" || got.Undoes != id || got.Partial:
				t.Errorf("the log has %+v, want an undo of %s", got, id)
			case got.Summary() != "put back" || got.Title != "Undo: "+orig.Title:
				t.Errorf("summary %q, title %q", got.Summary(), got.Title)
			case !sameChosen(got.Before, orig.After) || !sameChosen(got.After, orig.Before):
				t.Errorf("config %+v -> %+v, want %+v -> %+v", got.Before, got.After, orig.After, orig.Before)
			}
			if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "it was undone on") {
				t.Errorf("the second undo: %v", err)
			}
			if _, err := a.Undo(load(t, a), got.ID); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "make the change again instead") {
				t.Errorf("an undo of an undo: %v", err)
			}
		})
	}
}

// TestUndoStepsPutBack: an undo that fails at any of its steps puts back what it did; the same undo
// then ends as the one that ran through. A kill at each step does the same, after the next lock.
func TestUndoStepsPutBack(t *testing.T) {
	for _, x := range undoCases {
		t.Run(x.name, func(t *testing.T) {
			a, id, _, _ := x.start(t)
			n := 0
			a.hook = func(string) error { n++; return nil }
			c, err := a.Undo(load(t, a), id)
			apply(t, a, c, err)
			undone := snap(t, a)
			for i := range n {
				t.Run(fmt.Sprintf("fails at %d", i), func(t *testing.T) {
					a, id, _, made := x.start(t)
					at := 0
					boom := errors.New("boom")
					a.hook = func(string) error {
						at++
						if at == i+1 {
							return boom
						}
						return nil
					}
					c, err := a.Undo(load(t, a), id)
					if err != nil {
						t.Fatal(err)
					}
					_, err = a.Apply(c, nil)
					if !errors.Is(err, boom) || !strings.HasSuffix(err.Error(), "(everything was put back)") {
						t.Fatalf("err %v", err)
					}
					sameSettings(t, "put back", made, snap(t, a))
					a.hook = nil
					c, err = a.Undo(load(t, a), id)
					apply(t, a, c, err)
					sameSettings(t, "the second try", undone, snap(t, a))
				})
				t.Run(fmt.Sprintf("killed at %d", i), func(t *testing.T) {
					a, id, _, _ := x.start(t)
					at := 0
					a.hook = func(string) error {
						at++
						if at == i+1 {
							panic("killed")
						}
						return nil
					}
					c, err := a.Undo(load(t, a), id)
					if err != nil {
						t.Fatal(err)
					}
					func() {
						defer func() { recover() }()
						a.Apply(c, nil)
					}()
					a.hook = nil
					c, err = a.Undo(load(t, a), id)
					apply(t, a, c, err)
					sameSettings(t, "the second try", undone, snap(t, a))
				})
			}
		})
	}
}

// TestUndoRefusals: what cannot be put back is refused, with the reason, and nothing is changed.
func TestUndoRefusals(t *testing.T) {
	t.Run("unknown id", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		if _, err := a.Undo(load(t, a), "nope"); !errors.Is(err, ErrNoUndo) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("an unstow after it", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		c, err := a.UnstowProfile(load(t, a))
		apply(t, a, c, err)
		id := newest(t, a).ID
		c, err = a.Unstow(load(t, a), false, "btop")
		apply(t, a, c, err)
		before := snap(t, a)
		if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Unstow btop" came after it: undo that first`) {
			t.Fatalf("got %v", err)
		}
		sameSettings(t, "refused", before, snap(t, a))
	})
	t.Run("a new package with files", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		if err := a.NewPackage(load(t, a), "fresh"); err != nil {
			t.Fatal(err)
		}
		id := newest(t, a).ID
		write(t, filepath.Join(a.Paths.Home, "dotfiles", "fresh", "x"), "x\n")
		if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "it has files now: delete it instead") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a profile saved again", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "fresh", Packages: []string{"git"}}); err != nil {
			t.Fatal(err)
		}
		id := newest(t, a).ID
		if err := a.SaveProfile(load(t, a), "fresh", ProfileEdit{Name: "fresh", Packages: []string{"ssh"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Save profile fresh" came after it: undo that first`) {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a move that also linked other files", func(t *testing.T) {
		a, id, _, _ := undoCase{prepare: func(t *testing.T, w world.World) {
			write(t, filepath.Join(w.Repo(world.Workbench), "shell", ".new", "rc"), "new\n")
		}, do: func(t *testing.T, a App) {
			c, err := a.MoveFiles(load(t, a), "bash", "shell", []string{".profile"})
			apply(t, a, c, err)
		}}.start(t)
		if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "not undone yet") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("another repo", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		a.record(Activity{Do: "new-package", Package: "x", Repo: "/elsewhere"})
		if _, err := a.Undo(load(t, a), newest(t, a).ID); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "not in this one") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("stopped with ctrl+c", func(t *testing.T) {
		a, id, _, before := undoCases[2].start(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		a.Stop = ctx
		c, err := a.Undo(load(t, a), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Apply(c, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
		sameSettings(t, "stopped", before, snap(t, a))
		a.Stop = nil
		c, err = a.Undo(load(t, a), id)
		apply(t, a, c, err)
	})
}

// TestCanUndo: the reasons that the interface shows, from the entry and the log alone.
func TestCanUndo(t *testing.T) {
	a := App{}
	undone := Activity{ID: "u1", Do: "undo", Undoes: "a1", Time: logTime}
	// x is the rename that the rows undo: the newer entries of a row are before it in its list.
	x := Activity{ID: "a1", Do: "rename", Title: "Rename bash to shell", Package: "bash", To: "shell"}
	move := Activity{ID: "b1", Do: "move", Title: "Move .profile to git", Package: "shell", To: "git", Files: []string{".profile"}}
	for _, c := range []struct {
		name string
		x    Activity
		list []Activity
		want string
	}{
		{"plain", Activity{ID: "a1", Do: "rename"}, nil, ""},
		{"partial", Activity{ID: "a1", Do: "rename", Partial: true}, nil, "it was not finished, so its facts are not whole"},
		{"rest", Activity{ID: "a1", Do: "rename", Rest: true}, nil, "it finished a change that was stopped before"},
		{"sync", Activity{ID: "a1", Do: "sync"}, nil, "a sync is in git: use git revert in the repo"},
		{"init", Activity{ID: "a1", Do: "init"}, nil, "run andre init again for another repo"},
		{"skill", Activity{ID: "a1", Do: "skill", Files: []string{"/h/.skill"}}, nil, "remove the file: /h/.skill"},
		{"an undo", Activity{ID: "u1", Do: "undo", Undoes: "a0"}, nil, "make the change again instead"},
		{"an import that ended", Activity{ID: "a1", Do: "links", Imported: []ImportedFiles{{Package: "p"}}}, nil,
			"it ended a stopped import: take the files out instead"},
		{"undone", Activity{ID: "a1", Do: "rename"}, []Activity{undone}, "it was undone on " + logTime.Format("2006-01-02")},
		{"undone partly", Activity{ID: "a1", Do: "rename"}, []Activity{{ID: "u2", Do: "undo", Undoes: "a1", Partial: true}}, ""},
		{"the same package", x, []Activity{move, x}, `"Move .profile to git" came after it: undo that first`},
		{"another package", x, []Activity{{ID: "b1", Do: "rename", Title: "Rename btop to top", Package: "btop", To: "top"}, x}, ""},
		{"a sync between", x, []Activity{{ID: "s1", Do: "sync", Package: "shell"}, x}, ""},
		{"undone since", x, []Activity{{ID: "u1", Do: "undo", Undoes: "b1", Time: logTime}, move, x}, ""},
		{"undone and made again", x, []Activity{{ID: "b2", Do: "move", Title: "Move .bashrc to git", Package: "shell", To: "git", Files: []string{".bashrc"}}, {ID: "u1", Do: "undo", Undoes: "b1", Time: logTime}, move, x},
			`"Move .bashrc to git" came after it: undo that first`},
		{"a partial undo of another", x, []Activity{{ID: "u2", Do: "undo", Undoes: "b1", Title: "Undo: Move .profile to git", Partial: true}, move, x},
			`the undo of "Move .profile to git" was stopped: undo that again first`},
		{"a partial undo of another that cannot be undone", x, []Activity{{ID: "u2", Do: "undo", Undoes: "b1", Title: "Undo: Move .profile to git", Partial: true}, {ID: "b1", Do: "move", Title: "Move .profile to git", Package: "shell", To: "git", Partial: true}, x},
			`"Undo: Move .profile to git" came after it, and that cannot be undone: it was not finished, so its facts are not whole`},
		{"a partial undo of a rename whose whole undo is made", move, []Activity{{ID: "u3", Do: "undo", Undoes: "a1", Time: logTime}, {ID: "u2", Do: "undo", Undoes: "a1", Partial: true}, x, move}, ""},
		{"a partial undo that is not whole yet", move, []Activity{{ID: "u2", Do: "undo", Undoes: "a1", Partial: true}, x, move}, `the undo of "Rename bash to shell" was stopped: undo that again first`},
		{"the move without files", Activity{ID: "a1", Do: "move", Title: "Move .profile to git", Package: "shell", To: "git"}, nil, "the move put no file in git"},
		{"a move that had files in git", Activity{ID: "a1", Do: "move", Title: "Move .profile to git", Package: "shell", To: "git", Files: []string{".profile"}, Had: []string{".bashrc"}}, nil,
			"git had .bashrc already, so the move cannot be told apart from it"},
		{"a move that also made links in git", Activity{ID: "a1", Do: "move", Package: "shell", To: "git", Files: []string{".profile"},
			Steps: []ActivityStep{{Kind: "link", Package: "git", Rel: ".bashrc"}}}, nil, "the move also made links in git: that is not undone yet"},
		{"a take-out that deleted its files", Activity{ID: "a1", Do: "take-out", Package: "bash", Files: []string{".profile"}, Deleted: true}, nil,
			"its files were deleted, so they are not in the trash"},
		{"a package under another case", Activity{ID: "a1", Do: "delete", Package: "bash"},
			[]Activity{{ID: "b1", Do: "new-package", Title: "New package Bash", Package: "Bash"}, {ID: "a1", Do: "delete", Package: "bash"}},
			`"New package Bash" came after it: undo that first`},
		{"a profile renamed that a delete listed", Activity{ID: "a1", Do: "delete", Title: "Delete tmux", Package: "tmux", Lists: []string{"server"}},
			[]Activity{{ID: "b1", Do: "save-profile", Title: "Rename profile server to srv", ProfileBefore: &ProfileEdit{Name: "server"}, ProfileAfter: &ProfileEdit{Name: "srv"}},
				{ID: "a1", Do: "delete", Title: "Delete tmux", Package: "tmux", Lists: []string{"server"}}}, `"Rename profile server to srv" came after it: undo that first`},
		{"two deletes from one profile", Activity{ID: "a1", Do: "delete", Title: "Delete starship-lite", Package: "starship-lite", Lists: []string{"server"}},
			[]Activity{{ID: "b1", Do: "delete", Title: "Delete tmux", Package: "tmux", Lists: []string{"server"}},
				{ID: "a1", Do: "delete", Title: "Delete starship-lite", Package: "starship-lite", Lists: []string{"server"}}}, `"Delete tmux" came after it: undo that first`},
		{"a rename of a package that a save listed", Activity{ID: "a1", Do: "save-profile", Title: "Save profile workbench", ProfileBefore: &ProfileEdit{Name: "workbench"}, ProfileAfter: &ProfileEdit{Name: "workbench", Packages: []string{"aerospace", "tmux"}}},
			[]Activity{{ID: "b1", Do: "rename", Title: "Rename aerospace to space", Package: "aerospace", To: "space", Lists: []string{"workbench"}},
				{ID: "a1", Do: "save-profile", Title: "Save profile workbench", ProfileBefore: &ProfileEdit{Name: "workbench"}, ProfileAfter: &ProfileEdit{Name: "workbench", Packages: []string{"aerospace", "tmux"}}}},
			`"Rename aerospace to space" came after it: undo that first`},
		{"a package renamed that a link of an older use led to", Activity{ID: "a1", Do: "links", Title: "Use server", Before: Choice{Profile: "workbench"}, After: Choice{Profile: "server"},
			Steps: []ActivityStep{{Kind: "replace", Package: "starship-lite", Rel: ".config/starship.toml", Source: "/r/packages/starship-lite/.config/starship.toml",
				Target: "/h/.config/starship.toml", WasPackage: "starship"}}},
			[]Activity{{ID: "b1", Do: "rename", Title: "Rename starship to star", Package: "starship", To: "star"},
				{ID: "a1", Do: "links", Title: "Use server", Before: Choice{Profile: "workbench"}, After: Choice{Profile: "server"},
					Steps: []ActivityStep{{Kind: "replace", Package: "starship-lite", Rel: ".config/starship.toml", Source: "/r/packages/starship-lite/.config/starship.toml",
						Target: "/h/.config/starship.toml", WasPackage: "starship"}}}},
			`"Rename starship to star" came after it: undo that first`},
		{"a link that led outside the packages", Activity{ID: "a1", Do: "links", Title: "Use server", Before: Choice{Profile: "workbench"}, After: Choice{Profile: "server"},
			Steps: []ActivityStep{{Kind: "replace", Package: "starship-lite", Rel: ".config/starship.toml", Source: "/r/packages/starship-lite/.config/starship.toml",
				Target: "/h/.config/starship.toml", WasLink: "/elsewhere/starship.toml"}}},
			[]Activity{{ID: "b1", Do: "rename", Title: "Rename starship to star", Package: "starship", To: "star"},
				{ID: "a1", Do: "links", Title: "Use server", Before: Choice{Profile: "workbench"}, After: Choice{Profile: "server"},
					Steps: []ActivityStep{{Kind: "replace", Package: "starship-lite", Rel: ".config/starship.toml", Source: "/r/packages/starship-lite/.config/starship.toml",
						Target: "/h/.config/starship.toml", WasLink: "/elsewhere/starship.toml"}}}}, ""},
		{"a stow does not block the undo of a save", Activity{ID: "a1", Do: "save-profile", ProfileAfter: &ProfileEdit{Name: "notebook", Packages: []string{"tmux"}}},
			[]Activity{{ID: "b1", Do: "links", Title: "Stow tmux", Before: Choice{}, After: Choice{Extras: []string{"tmux"}}},
				{ID: "a1", Do: "save-profile", ProfileAfter: &ProfileEdit{Name: "notebook", Packages: []string{"tmux"}}}}, ""},
		{"another repo", x, []Activity{{ID: "b1", Do: "move", Title: "Move .profile to git", Repo: "/elsewhere", Package: "shell", To: "git"}, x}, ""},
		{"a name of a profile is not a package", Activity{ID: "a1", Do: "save-profile", ProfileAfter: &ProfileEdit{Name: "shell"}},
			[]Activity{move, {ID: "a1", Do: "save-profile", ProfileAfter: &ProfileEdit{Name: "shell"}}}, ""},
		{"a profile saved again", Activity{ID: "a1", Do: "save-profile", ProfileAfter: &ProfileEdit{Name: "fresh", Packages: []string{"git"}}},
			[]Activity{{ID: "b1", Do: "save-profile", Title: "Save profile fresh", ProfileBefore: &ProfileEdit{Name: "fresh", Packages: []string{"git"}}, ProfileAfter: &ProfileEdit{Name: "fresh", Packages: []string{"ssh"}}},
				{ID: "a1", Do: "save-profile", ProfileAfter: &ProfileEdit{Name: "fresh", Packages: []string{"git"}}}}, `"Save profile fresh" came after it: undo that first`},
		{"a use after it", Activity{ID: "a1", Do: "links", Before: Choice{Profile: "workbench"}, After: Choice{Profile: "notebook"}},
			[]Activity{{ID: "b1", Do: "links", Title: "Use server", Before: Choice{Profile: "notebook"}, After: Choice{Profile: "server"}},
				{ID: "a1", Do: "links", Before: Choice{Profile: "workbench"}, After: Choice{Profile: "notebook"}}}, `"Use server" came after it: undo that first`},
		{"another extra after it", Activity{ID: "a1", Do: "links", After: Choice{Extras: []string{"btop"}}},
			[]Activity{{ID: "b1", Do: "links", Title: "Stow tmux", Before: Choice{Extras: []string{"btop"}}, After: Choice{Extras: []string{"btop", "tmux"}}},
				{ID: "a1", Do: "links", After: Choice{Extras: []string{"btop"}}}}, `"Stow tmux" came after it: undo that first`},
		{"a newer change that cannot be undone", x, []Activity{{ID: "b1", Do: "move", Title: "Move .profile to git", Package: "shell", To: "git", Partial: true}, x},
			`"Move .profile to git" came after it, and that cannot be undone: it was not finished, so its facts are not whole`},
	} {
		if got := a.CanUndo(c.x, c.list); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestUndoIDIsOfItsEntryAndFiles: the ID of an undo is the same when it is planned again, and
// changes when a file it names changes; so --plan can tell that the review is out of date.
func TestUndoIDIsOfItsEntryAndFiles(t *testing.T) {
	a, id, _, _ := undoCases[2].start(t)
	c, err := a.Undo(load(t, a), id)
	if err != nil || c.ID() == "" {
		t.Fatalf("undo: %v, id %q", err, c.ID())
	}
	again, err := a.Undo(load(t, a), id)
	if err != nil || again.ID() != c.ID() {
		t.Fatalf("planned again: %v, id %q, want %q", err, again.ID(), c.ID())
	}
	want := c.ID()
	write(t, filepath.Join(a.Paths.Home, "dotfiles", "shell", "new"), "x\n")
	changed, err := a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if changed.ID() == want {
		t.Errorf("the ID did not change with a file of the package")
	}
}

// TestUndoTwoInARow: two changes are put back newest first, and the home is as it was before both.
func TestUndoTwoInARow(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	apply(t, a, c, err)
	first := newest(t, a).ID
	c, err = a.RenamePackage(load(t, a), "btop", "top")
	apply(t, a, c, err)
	second := newest(t, a).ID
	c, err = a.Undo(load(t, a), second)
	apply(t, a, c, err)
	c, err = a.Undo(load(t, a), first)
	apply(t, a, c, err)
	sameSettings(t, "after both undos", before, snap(t, a))
	if list, _, _ := a.Activities(); len(list) != 4 || list[0].Undoes != first || list[1].Undoes != second {
		t.Errorf("the log has %d entries, newest undoes %q and %q", len(list), list[0].Undoes, list[1].Undoes)
	}
}

// TestUndoDeletedProfileComesBack: a deleted profile is back with its includes and packages. andre.yml
// keeps neither the place nor the comments of the profile, so only the profile itself is compared.
func TestUndoDeletedProfileComesBack(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	was, ok := s.Repo.Profile("notebook")
	if !ok {
		t.Fatal("the world has no profile notebook")
	}
	if err := a.DeleteProfile(s, "notebook"); err != nil {
		t.Fatal(err)
	}
	id := newest(t, a).ID
	if _, ok := load(t, a).Repo.Profile("notebook"); ok {
		t.Fatal("the profile is still there")
	}
	c, err := a.Undo(load(t, a), id)
	if err == nil && !slices.Equal(c.Repo, []string{"andre.yml: profile notebook comes back"}) {
		t.Errorf("the review says %q", c.Repo)
	}
	apply(t, a, c, err)
	got, ok := load(t, a).Repo.Profile("notebook")
	if !ok || !slices.Equal(got.Includes, was.Includes) || !slices.Equal(got.Packages, was.Packages) {
		t.Errorf("the profile is %+v, want %+v", got, was)
	}
}

// An empty folder is not in git, so the package that a move emptied can be gone when the move is undone.
func TestUndoOfAMoveMakesThePackageAgain(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile", ".bashrc"})
	apply(t, a, c, err)
	dir := filepath.Join(load(t, a).Repo.PackagesDir, "bash")
	if err := os.Remove(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	c, err = a.Undo(load(t, a), newest(t, a).ID)
	apply(t, a, c, err)
	sameSettings(t, "after the undo", before, snap(t, a))
}

// As in the other changes, config.yml is saved before the links.
func TestUndoSavesTheConfigBeforeTheLinks(t *testing.T) {
	for _, x := range undoCases {
		a, id, _, _ := x.start(t)
		c, err := a.Undo(load(t, a), id)
		if err != nil {
			t.Fatal(err)
		}
		at := func(name string) int {
			return slices.IndexFunc(c.parts, func(p part) bool { return p.name == name })
		}
		if cfg, links := at("config.yml"), at("the links"); cfg >= 0 && links >= 0 && cfg > links {
			t.Errorf("%s: config.yml is part %d, after the links, part %d", x.name, cfg, links)
		}
	}
}

// TestUndoTwoOnOnePackage: two changes of one package are put back newest first, and the home is as
// it was before both. The older one waits for the newer.
func TestUndoTwoOnOnePackage(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile"})
	apply(t, a, c, err)
	first := newest(t, a).ID
	c, err = a.MoveFiles(load(t, a), "bash", "git", []string{".bashrc"})
	apply(t, a, c, err)
	second := newest(t, a).ID
	if _, err := a.Undo(load(t, a), first); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Move from bash to git" came after it: undo that first`) {
		t.Fatalf("got %v", err)
	}
	c, err = a.Undo(load(t, a), second)
	apply(t, a, c, err)
	c, err = a.Undo(load(t, a), first)
	apply(t, a, c, err)
	sameSettings(t, "after both undos", before, snap(t, a))
}

// TestUndoKeepMineOfASecret: a copy that an unstow left, edited into a secret, goes back into the repo
// only with the separate yes, as a stow asks for it.
func TestUndoKeepMineOfASecret(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.Unstow(load(t, a), true, "btop")
	apply(t, a, c, err)
	id := newest(t, a).ID
	write(t, filepath.Join(a.Paths.Home, ".config/btop/btop.conf"), "api_key = abcdefghijklmnop\n")
	c, err = a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Plan.Conflicts) != 1 || c.SecretFor(0) == "" {
		t.Fatalf("conflicts %d, secret %q", len(c.Plan.Conflicts), c.SecretFor(0))
	}
	if err := c.Plan.Answer(0, link.KeepMine); err != nil {
		t.Fatal(err)
	}
	before := snap(t, a)
	if _, err := a.Apply(c, nil); err == nil || !strings.Contains(err.Error(), "keep mine would put") {
		t.Fatalf("got %v, want the secret refused", err)
	}
	sameTree(t, "a refused answer wrote", before, snap(t, a))
	c.SecretsOK = true
	apply(t, a, c, nil)
	if data, _ := os.ReadFile(filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/btop.conf")); string(data) != "api_key = abcdefghijklmnop\n" {
		t.Errorf("the package has %q", data)
	}
}

// TestUndoOfARenameThatAProfileUsedSince: a profile that was renamed, and then used, is put back
// after the use is undone.
func TestUndoOfARenameThatAProfileUsedSince(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	if err := a.SaveProfile(load(t, a), "notebook", ProfileEdit{Name: "leo", Includes: []string{"desktop"}}); err != nil {
		t.Fatal(err)
	}
	id := newest(t, a).ID
	c, err := a.Use(load(t, a), "leo")
	apply(t, a, c, err)
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Use leo" came after it: undo that first`) {
		t.Errorf("got %v", err)
	}
}

// TestUndoOfWhatChangedOutside: what a pull or an editor changed, without an entry, is refused with
// the reason, and nothing is changed.
func TestUndoOfWhatChangedOutside(t *testing.T) {
	type outside func(t *testing.T, a App)
	edit := func(t *testing.T, a App, change func(e *repo.Edit) error) {
		t.Helper()
		e := load(t, a).Repo.Edit()
		if err := change(e); err != nil {
			t.Fatal(err)
		}
		if err := e.Save(); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		start func(t *testing.T, a App) // the change that is undone
		by    outside
		want  string
	}{
		{"a profile deleted by hand",
			func(t *testing.T, a App) { c, err := a.Use(load(t, a), "notebook"); apply(t, a, c, err) },
			func(t *testing.T, a App) {
				edit(t, a, func(e *repo.Edit) error { return e.DeleteProfile("workbench") })
			}, "profile workbench is not in the repo now"},
		{"an extra deleted by hand",
			func(t *testing.T, a App) { c, err := a.Unstow(load(t, a), false, "btop"); apply(t, a, c, err) },
			func(t *testing.T, a App) { remove(t, filepath.Join(load(t, a).Repo.PackagesDir, "btop")) },
			"btop is not in the repo now"},
		{"config.yml changed by hand",
			func(t *testing.T, a App) { c, err := a.Use(load(t, a), "notebook"); apply(t, a, c, err) },
			func(t *testing.T, a App) {
				cfg, err := machine.Load(a.Paths)
				if err != nil {
					t.Fatal(err)
				}
				cfg.Profile = "server"
				if err := machine.Save(a.Paths, cfg); err != nil {
					t.Fatal(err)
				}
			}, "config.yml was changed since, not by andre: change it by hand"},
		{"a profile put back by hand",
			func(t *testing.T, a App) {
				if err := a.SaveProfile(load(t, a), "notebook", ProfileEdit{Name: "leo", Includes: []string{"desktop"}}); err != nil {
					t.Fatal(err)
				}
			},
			func(t *testing.T, a App) {
				edit(t, a, func(e *repo.Edit) error { return e.RenameProfile("leo", "notebook") })
			}, "andre.yml was changed since, not by andre: change it by hand"},
		{"a new profile saved by hand",
			func(t *testing.T, a App) {
				if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "fresh", Packages: []string{"git"}}); err != nil {
					t.Fatal(err)
				}
			},
			func(t *testing.T, a App) {
				edit(t, a, func(e *repo.Edit) error { return e.SetPackages("fresh", []string{"ssh"}) })
			}, "andre.yml was changed since, not by andre: change it by hand"},
		{"a new package with an ignored file",
			func(t *testing.T, a App) {
				if err := a.NewPackage(load(t, a), "fresh"); err != nil {
					t.Fatal(err)
				}
			},
			func(t *testing.T, a App) {
				write(t, filepath.Join(load(t, a).Repo.PackagesDir, "fresh", ".DS_Store"), "x\n")
			},
			"it has files now: delete it instead"},
		{"the name of a package is taken again",
			func(t *testing.T, a App) { c, err := a.RenamePackage(load(t, a), "bash", "shell"); apply(t, a, c, err) },
			func(t *testing.T, a App) {
				if err := load(t, a).Repo.NewPackage("bash"); err != nil {
					t.Fatal(err)
				}
			}, "bash is in the repo again"},
		{"the new name of a package is gone",
			func(t *testing.T, a App) { c, err := a.RenamePackage(load(t, a), "bash", "shell"); apply(t, a, c, err) },
			func(t *testing.T, a App) { remove(t, filepath.Join(load(t, a).Repo.PackagesDir, "shell")) },
			"shell is not in the repo now"},
		{"a file of a move is gone",
			func(t *testing.T, a App) {
				c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile"})
				apply(t, a, c, err)
			},
			func(t *testing.T, a App) { remove(t, filepath.Join(load(t, a).Repo.PackagesDir, "git", ".profile")) },
			".profile is not in git now"},
		{"the old name of a profile is taken again",
			func(t *testing.T, a App) {
				if err := a.SaveProfile(load(t, a), "notebook", ProfileEdit{Name: "leo", Includes: []string{"desktop"}}); err != nil {
					t.Fatal(err)
				}
			},
			func(t *testing.T, a App) {
				edit(t, a, func(e *repo.Edit) error { return e.AddProfile("notebook") })
			}, "profile notebook is in the repo again"},
		{"a profile that lists the new name of a package",
			func(t *testing.T, a App) { c, err := a.RenamePackage(load(t, a), "bash", "shell"); apply(t, a, c, err) },
			func(t *testing.T, a App) {
				edit(t, a, func(e *repo.Edit) error { return e.SetPackages("server", []string{"starship-lite", "tmux", "shell"}) })
			}, "profile server lists shell too: rename it by hand"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			c.start(t, a)
			id := newest(t, a).ID
			c.by(t, a)
			before := snap(t, a)
			if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want %q", err, c.want)
			}
			sameSettings(t, "refused", before, snap(t, a))
		})
	}
}

// TestUndoOfAMoveOfFilesThatTheOtherHas: a file that the other package has already is not put back
// by the undo, so the undo is refused whole.
func TestUndoOfAMoveOfFilesThatTheOtherHas(t *testing.T) {
	x := undoCase{prepare: func(t *testing.T, w world.World) {
		data, err := os.ReadFile(filepath.Join(w.Repo(world.Workbench), "bash/.profile"))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(w.Repo(world.Workbench), "git/.profile"), string(data))
	}, do: func(t *testing.T, a App) {
		c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile", ".bashrc"})
		apply(t, a, c, err)
	}}
	a, id, _, _ := x.start(t)
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "git had .profile already, so the move cannot be told apart from it") {
		t.Errorf("got %v", err)
	}
}

// TestUndoProfileNotesWhatChanges: the review says which links of the active profile change, and
// which packages of it are not in the repo.
func TestUndoProfileNotesWhatChanges(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	if err := a.SaveProfile(load(t, a), "workbench", ProfileEdit{Name: "workbench", Includes: []string{"desktop"}}); err != nil {
		t.Fatal(err)
	}
	c, err := a.Undo(load(t, a), newest(t, a).ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Repo, []string{"andre.yml: profile workbench: aerospace comes back"}) || !slices.Equal(c.Notes, []string{"stow to link or unlink what changed: aerospace"}) {
		t.Errorf("repo %q, notes %q", c.Repo, c.Notes)
	}
	apply(t, a, c, nil)

	a = appOn(t, newWorld(t, "synced"), world.Workbench)
	if err := a.SaveProfile(load(t, a), "workbench", ProfileEdit{Name: "workbench", Includes: []string{"desktop"}}); err != nil {
		t.Fatal(err)
	}
	id := newest(t, a).ID
	if err := os.Rename(filepath.Join(load(t, a).Repo.PackagesDir, "aerospace"), filepath.Join(load(t, a).Repo.PackagesDir, "aero")); err != nil {
		t.Fatal(err)
	}
	c, err = a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Notes, []string{"stow to link or unlink what changed: aerospace", "aerospace is not in the repo now"}) {
		t.Errorf("notes %q", c.Notes)
	}
}

// TestUndoIDOfARenameIsOfItsNestedFiles: the ID of an undo of a rename changes when a file under the
// renamed folder changes, however deep.
func TestUndoIDOfARenameIsOfItsNestedFiles(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.RenamePackage(load(t, a), "nvim", "vim")
	apply(t, a, c, err)
	id := newest(t, a).ID
	dir := load(t, a).Repo.PackagesDir
	c, err = a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	want := c.ID()
	write(t, filepath.Join(dir, "vim/.config/nvim/lua/plugins/new.lua"), "x\n")
	c, err = a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID() == want {
		t.Fatalf("a new nested file did not change the ID")
	}
	want = c.ID()
	write(t, filepath.Join(dir, "vim/.config/nvim/lua/plugins/lsp.lua"), "edited\n")
	c, err = a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID() == want {
		t.Errorf("an edited nested file did not change the ID")
	}
}

// TestUndoOfAMoveAfterADelete: a package that was deleted since the move is not made again by the
// undo: the delete is undone first.
func TestUndoOfAMoveAfterADelete(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile", ".bashrc"})
	apply(t, a, c, err)
	moved := newest(t, a).ID
	c, err = a.DeletePackage(load(t, a), "bash")
	apply(t, a, c, err)
	if _, err := a.Undo(load(t, a), moved); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Delete bash" came after it: undo that first`) {
		t.Errorf("got %v", err)
	}
}

// TestUndoAfterALastKill: a kill after the last step of an undo, before its entry is logged, is put
// right by the next undo: the tree is as the undo left it, and the log says it was undone.
func TestUndoAfterALastKill(t *testing.T) {
	for _, x := range undoCases {
		t.Run(x.name, func(t *testing.T) {
			a, id, before, _ := x.start(t)
			c, err := a.Undo(load(t, a), id)
			apply(t, a, c, err)
			note, err := json.Marshal(toWire(newest(t, a)))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(a.unfinishedFile(), note, 0o600); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(a.activityFile())
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			if err := os.WriteFile(a.activityFile(), []byte(strings.Join(lines[:len(lines)-1], "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			c, err = a.Undo(load(t, a), id)
			apply(t, a, c, err)
			sameSettings(t, "after the second undo", before, snap(t, a))
			if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "it was undone on") {
				t.Errorf("the third undo: %v", err)
			}
		})
	}
}

// TestUndoOfALaterChangeOfTheSameLinks: a link that a later change made is not taken away by the undo
// of an earlier one: the later change is undone first.
func TestUndoOfALaterChangeOfTheSameLinks(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.Unstow(load(t, a), false, "btop")
	apply(t, a, c, err)
	unstowed := newest(t, a).ID
	c, err = a.Stow(load(t, a), "btop")
	apply(t, a, c, err)
	if _, err := a.Undo(load(t, a), unstowed); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Stow btop" came after it: undo that first`) {
		t.Errorf("got %v", err)
	}
}

// TestUndoOfACreatedProfileRenamedSince: a profile saved as new, then renamed, is not deleted by the
// undo of its creation: the rename is undone first.
func TestUndoOfACreatedProfileRenamedSince(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "fresh", Packages: []string{"git"}}); err != nil {
		t.Fatal(err)
	}
	created := newest(t, a).ID
	if err := a.SaveProfile(load(t, a), "fresh", ProfileEdit{Name: "fresh2", Packages: []string{"git"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Undo(load(t, a), created); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Save profile fresh2" came after it: undo that first`) {
		t.Errorf("got %v", err)
	}
}

// TestUndoOfAMoveThatMadeAnExtraWithLinksSince: a move into a package that became an extra is not
// undone while a stow since has linked more of that package.
func TestUndoOfAMoveThatMadeAnExtraWithLinksSince(t *testing.T) {
	x := undoCase{prepare: func(t *testing.T, w world.World) {
		folder(t, filepath.Join(w.Repo(world.Workbench), "shell"))
	}, do: func(t *testing.T, a App) {
		c, err := a.MoveFiles(load(t, a), "bash", "shell", []string{".profile"})
		apply(t, a, c, err)
	}}
	a, id, _, _ := x.start(t)
	write(t, filepath.Join(load(t, a).Repo.PackagesDir, "shell", ".foo"), "x\n")
	c, err := a.Stow(load(t, a), "shell")
	apply(t, a, c, err)
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), `"Stow shell" came after it: undo that first`) {
		t.Errorf("got %v", err)
	}
}

// TestUndoRefusedByAPlanner: a refusal of the planner that does the undo is a refusal of ErrNoUndo too,
// with its reason.
func TestUndoRefusedByAPlanner(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.Unstow(load(t, a), true, "btop")
	apply(t, a, c, err)
	id := newest(t, a).ID
	remove(t, filepath.Join(load(t, a).Repo.PackagesDir, "btop/.config/btop/btop.conf"))
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("got %v", err)
	}
}

// renameProfile renames the profile old to name, with the packages and includes it has now.
func renameProfile(t *testing.T, a App, old, name string) {
	t.Helper()
	p, ok := load(t, a).Repo.Profile(old)
	if !ok {
		t.Fatalf("no profile %s", old)
	}
	if err := a.SaveProfile(load(t, a), old, ProfileEdit{Name: name, Includes: p.Includes, Packages: p.Packages}); err != nil {
		t.Fatal(err)
	}
}

// TestUndoOfAMoveAfterAKilledUndoOfARename: a rename whose undo was killed at its links, and undone
// again, is no reason to refuse the undo of an older move of the same package.
func TestUndoOfAMoveAfterAKilledUndoOfARename(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile"})
	apply(t, a, c, err)
	move := newest(t, a).ID
	c, err = a.RenamePackage(load(t, a), "bash", "shell")
	apply(t, a, c, err)
	rename := newest(t, a).ID
	killAt(t, a, "the links", func(a App) (*Change, error) { return a.Undo(load(t, a), rename) })
	c, err = a.Undo(load(t, a), rename)
	apply(t, a, c, err)
	c, err = a.Undo(load(t, a), move)
	apply(t, a, c, err)
	sameSettings(t, "back before the move", before, snap(t, a))
}

// TestUndoOfListsAndLinksWaitsForTheNewer: two changes that touch the same profile lists, packages or
// links wait for each other in the order of the log. The older one is refused while the newer is
// there, and both are undone newest first, which ends as before.
func TestUndoOfListsAndLinksWaitsForTheNewer(t *testing.T) {
	cases := []struct {
		name string
		do   []func(t *testing.T, a App)
	}{
		{"a delete of a package, and a rename of its profile", []func(*testing.T, App){
			func(t *testing.T, a App) {
				c, err := a.DeletePackage(load(t, a), "tmux")
				apply(t, a, c, err)
			},
			func(t *testing.T, a App) { renameProfile(t, a, "server", "srv") },
		}},
		{"two deletes from one profile", []func(*testing.T, App){
			func(t *testing.T, a App) {
				c, err := a.DeletePackage(load(t, a), "starship-lite")
				apply(t, a, c, err)
			},
			func(t *testing.T, a App) {
				c, err := a.DeletePackage(load(t, a), "tmux")
				apply(t, a, c, err)
			},
		}},
		{"a profile saved with a package, and a rename of that package", []func(*testing.T, App){
			func(t *testing.T, a App) {
				e := ProfileEdit{Name: "workbench", Includes: []string{"desktop"}, Packages: []string{"aerospace", "tmux"}}
				if err := a.SaveProfile(load(t, a), "workbench", e); err != nil {
					t.Fatal(err)
				}
			},
			func(t *testing.T, a App) {
				c, err := a.RenamePackage(load(t, a), "aerospace", "space")
				apply(t, a, c, err)
			},
		}},
		{"a rename of a package, and a rename of its profile", []func(*testing.T, App){
			func(t *testing.T, a App) {
				c, err := a.RenamePackage(load(t, a), "tmux", "mux")
				apply(t, a, c, err)
			},
			func(t *testing.T, a App) { renameProfile(t, a, "server", "srv") },
		}},
		{"a use of a profile, and a rename of a package it links", []func(*testing.T, App){
			func(t *testing.T, a App) {
				c, err := a.Use(load(t, a), "server")
				apply(t, a, c, err)
			},
			func(t *testing.T, a App) {
				c, err := a.RenamePackage(load(t, a), "starship", "star")
				apply(t, a, c, err)
			},
		}},
	}
	for _, x := range cases {
		t.Run(x.name, func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			before := snap(t, a)
			var ids []string
			for _, do := range x.do {
				do(t, a)
				ids = append(ids, newest(t, a).ID)
			}
			older := ids[0]
			if _, err := a.Undo(load(t, a), older); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "undo that first") {
				t.Errorf("the older one: %v", err)
			}
			for i := len(ids) - 1; i >= 0; i-- {
				c, err := a.Undo(load(t, a), ids[i])
				apply(t, a, c, err)
			}
			sameSettings(t, "undone newest first", before, snap(t, a))
		})
	}
}

// TestUndoOfLinksKilledBeforeItsEntry: an undo of links that is killed after its last part, before its
// entry is logged, is undone again: the config.yml that it saved is taken as the killed undo left it.
func TestUndoOfLinksKilledBeforeItsEntry(t *testing.T) {
	a, id, before, _ := undoCases[1].start(t)
	c, err := a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.applyHeld(c, nil); err != nil {
		t.Fatal(err)
	}
	c, err = a.Undo(load(t, a), id)
	apply(t, a, c, err)
	sameSettings(t, "the second try", before, snap(t, a))
}

// TestUndoOfLinksWithNothingToDoIsLogged: an undo of links that finds nothing to do is still logged, so
// the older entry that it undid does not wait for it.
func TestUndoOfLinksWithNothingToDoIsLogged(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.TakeOut(load(t, a), "bash", []string{".bashrc"})
	apply(t, a, c, err)
	take := newest(t, a).ID
	c, err = a.Unstow(load(t, a), false, "bash")
	apply(t, a, c, err)
	unstow := newest(t, a).ID
	// .profile is linked again by hand: the undo of the unstow has nothing left to do
	profile := filepath.Join(a.Paths.Home, ".profile")
	if err := os.Symlink(filepath.Join(w.Repo(world.Workbench), "bash", ".profile"), profile); err != nil {
		t.Fatal(err)
	}
	c, err = a.Undo(load(t, a), unstow)
	apply(t, a, c, err)
	if got := newest(t, a); got.Do != "undo" || got.Undoes != unstow {
		t.Fatalf("the log has %+v, want the undo of the unstow", got)
	}
	c, err = a.Undo(load(t, a), take)
	if err != nil {
		t.Fatalf("the take-out is not undone: %v", err)
	}
	apply(t, a, c, nil)
}

// TestUndoProfileNotesTheActiveProfile: a change of a profile that the active one includes changes what
// the active one links, so the note says that a stow is needed, whichever profile changed.
func TestUndoProfileNotesTheActiveProfile(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	if err := a.SaveProfile(load(t, a), "desktop", ProfileEdit{Name: "desktop", Includes: []string{"base"}, Packages: []string{"starship"}}); err != nil {
		t.Fatal(err)
	}
	c, err := a.Undo(load(t, a), newest(t, a).ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := "stow to link or unlink what changed: ghostty"; !slices.Contains(c.Notes, want) {
		t.Errorf("the notes are %q, want %q", c.Notes, want)
	}
}

// The folder of the repo can be reached by a link: the package that a link of the home led to is found
// by the real path too.
func TestPackageOfALinkBehindALinkedRepo(t *testing.T) {
	dir := t.TempDir()
	folder(t, filepath.Join(dir, "src/dots/star/.config"))
	if err := os.Symlink("src/dots", filepath.Join(dir, "dotfiles")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ dest, want string }{
		{"src/dots/star/.config/x", "star"},
		{"dotfiles/star/.config/x", "star"},
		{filepath.Join(dir, "src/dots/star/.config/x"), "star"},
		{"elsewhere/x", ""},
		{"", ""},
	} {
		if got := packageOf(filepath.Join(dir, "dotfiles"), filepath.Join(dir, ".x"), c.dest); got != c.want {
			t.Errorf("%s: %q, want %q", c.dest, got, c.want)
		}
	}
}

// A new package that a profile lists by now is not taken away under it.
func TestUndoOfANewPackageThatAProfileLists(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	if err := a.NewPackage(load(t, a), "fresh"); err != nil {
		t.Fatal(err)
	}
	id := newest(t, a).ID
	s := load(t, a)
	p, _ := s.Repo.Profile("server")
	if err := a.SaveProfile(s, "server", ProfileEdit{Name: "server", Includes: p.Includes, Packages: append(slices.Clone(p.Packages), "fresh")}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "profile server lists fresh now: take it out there first") {
		t.Errorf("err %v", err)
	}
}
