package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/link"
)

const btopConf = ".config/btop/btop.conf"

// TestTheUsersOwnLinkIsNotLeftDead: the home reaches a file by a link that andre does not change.
func TestTheUsersOwnLinkIsNotLeftDead(t *testing.T) {
	for _, c := range []struct {
		name     string
		at, dest string // the user's link in the home
		mine     string // what ~/mine leads to, in the repo
		want     string
	}{
		{"a file", btopConf, "../../mine", "btop/" + btopConf,
			"~/.config/btop/btop.conf is your own link to ~/mine, and would lead to nothing: remove it first, and look at ~/mine, which leads into the package too"},
		{"a folder", ".config/btop", "../mine", "btop/.config/btop",
			"~/.config/btop is your own link to ~/mine, and would lead to nothing: remove it first, and look at ~/mine, which leads into the package too"},
		{"through the package", btopConf, "../../mine/" + btopConf, "btop",
			"~/.config/btop/btop.conf is your own link to ~/mine/.config/btop/btop.conf, and would lead to nothing: remove it first, and look at ~/mine, which leads into the package too"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			at := filepath.Join(a.Paths.Home, c.at)
			if err := os.RemoveAll(at); err != nil {
				t.Fatal(err)
			}
			symlink(t, "dotfiles/"+c.mine, filepath.Join(a.Paths.Home, "mine"))
			symlink(t, c.dest, at)
			before := snap(t, a)
			plans := map[string]func(s *Snapshot) (*Change, error){
				"take out": func(s *Snapshot) (*Change, error) { return a.TakeOut(s, "btop", []string{btopConf}) },
				"rename":   func(s *Snapshot) (*Change, error) { return a.RenamePackage(s, "btop", "top") },
				"move":     func(s *Snapshot) (*Change, error) { return a.MoveFiles(s, "btop", "git", []string{btopConf}) },
				"delete":   func(s *Snapshot) (*Change, error) { return a.DeletePackage(s, "btop") },
			}
			for name, plan := range plans {
				if _, err := plan(load(t, a)); err == nil || err.Error() != c.want {
					t.Errorf("%s: got %v\nwant %s", name, err, c.want)
				}
			}
			sameTree(t, "a refused action wrote", before, snap(t, a))
			// The advice ends it.
			remove(t, at)
			for name, plan := range plans {
				if _, err := plan(load(t, a)); err != nil {
					t.Errorf("%s, without the link: %v", name, err)
				}
			}
		})
	}
}

// killAtNth is killAt for the nth time that a step comes.
func killAtNth(t *testing.T, a App, step string, n int, plan func(a App) (*Change, error)) {
	t.Helper()
	c, err := plan(a)
	if err != nil {
		t.Fatal(err)
	}
	a.hook = onStep(step, func() {
		if n--; n == 0 {
			panic("killed")
		}
	})
	defer func() {
		if recover() != "killed" {
			t.Fatalf("it never came to %s", step)
		}
	}()
	a.Apply(c, nil)
}

// stoppedMove is a machine on which a move of two files of bash to a new package was killed after
// the first one had left bash.
func stoppedMove(t *testing.T) (a App, before map[string]string, plan func(App) (*Change, error)) {
	t.Helper()
	w := newWorld(t, "synced")
	a = appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Workbench), "shell/.new"), "new\n")
	before = snap(t, a)
	plan = func(a App) (*Change, error) {
		return a.MoveFiles(load(t, a), "bash", "shell", []string{".bashrc", ".profile"})
	}
	killAtNth(t, a, "remove", 2, plan)
	return a, before, plan
}

// moved is what the whole move changes.
var moved = []string{"~ .bashrc -> dotfiles/shell/.bashrc", "~ .config/andre/config.yml", "+ .new -> dotfiles/shell/.new", "~ .profile -> dotfiles/shell/.profile",
	"- dotfiles/bash/.bashrc", "- dotfiles/bash/.profile", "+ dotfiles/shell/.bashrc", "+ dotfiles/shell/.profile"}

func TestStoppedMove(t *testing.T) {
	const text = "a move of .profile from bash to shell was stopped: move the files again"
	a, before, plan := stoppedMove(t)
	s := load(t, a)
	if len(s.Problems) != 1 || s.Problems[0] != (Problem{Kind: KindStopped, Package: "bash", Text: text}) || s.InSync {
		t.Errorf("in sync %v, problems %+v", s.InSync, s.Problems)
	}
	_, err := a.StowAll(s)
	wantErr(t, "stow", err, link.ErrClash, text)
	_, err = a.Stow(s, "bash")
	wantErr(t, "stow bash", err, link.ErrClash, text)

	// The same files, although one of them has moved: one change ends it.
	c, err := plan(a)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "steps", steps(c), nil)
	equal(t, "repo", c.Repo, []string{".profile moves from bash to shell"})
	if notes := strings.Join(c.Notes, "\n"); strings.Contains(notes, "stays as it is") {
		t.Errorf("a link that has moved already is in the way: %q", c.Notes)
	}
	apply(t, a, c, nil)
	equal(t, "diff", diff(before, snap(t, a)), moved)
	if s := load(t, a); !s.InSync {
		t.Errorf("not in sync: %q", problems(a, s))
	}
	if exists(movesFile(a.Paths.State)) {
		t.Error("the note stays after the move")
	}
}

// TestStoppedMoveAfterAnUnstow: the links of the other package are gone, and moving again makes them.
func TestStoppedMoveAfterAnUnstow(t *testing.T) {
	a, before, plan := stoppedMove(t)
	c, err := a.Unstow(load(t, a), false, "shell")
	apply(t, a, c, err)
	c, err = a.StowAll(load(t, a))
	apply(t, a, c, err)
	if s := load(t, a); s.InSync {
		t.Error("in sync, while .bashrc is out of the home")
	}
	c, err = plan(a)
	apply(t, a, c, err)
	equal(t, "diff", diff(before, snap(t, a)), moved)
	if s := load(t, a); !s.InSync {
		t.Errorf("not in sync: %q", problems(a, s))
	}
}

// TestStoppedMoveBeforeTheLinks: the other files of a new extra get their links too.
func TestStoppedMoveBeforeTheLinks(t *testing.T) {
	for _, step := range []string{"config.yml", "the links"} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		write(t, filepath.Join(w.Repo(world.Workbench), "shell/.new"), "new\n")
		before := snap(t, a)
		plan := func(a App) (*Change, error) {
			return a.MoveFiles(load(t, a), "bash", "shell", []string{".bashrc", ".profile"})
		}
		killAt(t, a, step, plan)
		s := load(t, a)
		if s.InSync || s.Problems[0].Text != "a move of .bashrc, .profile from bash to shell was stopped: move the files again" {
			t.Errorf("%s: problems %+v", step, s.Problems)
		}
		c, err := plan(a)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, step, steps(c), []string{"replace shell .bashrc", "link shell .new", "replace shell .profile"})
		apply(t, a, c, nil)
		equal(t, step, diff(before, snap(t, a)), moved)
	}
}

// TestTheNoteOfAMove: it goes with the last file that both packages have, and a file that both had
// before an undone move is an ordinary clash.
func TestTheNoteOfAMove(t *testing.T) {
	a, _, _ := stoppedMove(t)
	dots := filepath.Join(a.Paths.Home, "dotfiles")
	remove(t, filepath.Join(dots, "bash/.profile"))
	if s := load(t, a); !s.InSync {
		t.Errorf("without a double: %q", problems(a, s))
	}
	a.dropped(t)

	// An undo of the second try keeps the note of the first.
	a, _, plan := stoppedMove(t)
	note := content(t, movesFile(a.Paths.State))
	failing := a
	failing.hook = failAt("the links")
	c, err := plan(failing)
	if err != nil {
		t.Fatal(err)
	}
	_, err = failing.Apply(c, nil)
	wantErr(t, "the second try", err, nil, "(everything was put back)")
	if got := content(t, movesFile(a.Paths.State)); got != note {
		t.Errorf("the note is %s, was %s", got, note)
	}

	w := newWorld(t, "synced")
	a = appOn(t, w, world.Workbench)
	dots = w.Repo(world.Workbench)
	write(t, filepath.Join(dots, "git/.profile"), content(t, filepath.Join(dots, "bash/.profile")))
	a.hook = failAt("the links")
	c, err = a.MoveFiles(load(t, a), "bash", "git", []string{".profile"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Apply(c, nil)
	wantErr(t, "undone", err, nil, "(everything was put back)")
	equal(t, "problems", problems(a, load(t, a)), []string{"clash git"})
	a.dropped(t)
}

// dropped checks that the next action leaves no note of a move.
func (a App) dropped(t *testing.T) {
	t.Helper()
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if exists(movesFile(a.Paths.State)) {
		t.Errorf("the note stays: %s", content(t, movesFile(a.Paths.State)))
	}
}

func TestStoppedRename(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	plan := func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "shell") }
	killAt(t, a, "the package", plan)
	want := Problem{Kind: KindStopped, Package: "bash", Text: "a rename of bash to shell was stopped: rename bash to shell again"}
	if s := load(t, a); len(s.Problems) != 1 || s.Problems[0] != want || s.InSync {
		t.Errorf("in sync %v, problems %+v", s.InSync, s.Problems)
	}
	c, err := plan(a)
	apply(t, a, c, err)
	if s := load(t, a); !s.InSync {
		t.Errorf("not in sync: %q", problems(a, s))
	}
}

// stoppedRename is a rename of bash to shell that was killed at the note of the rename.
func stoppedRename(t *testing.T) (App, map[string]string, func(App) (*Change, error)) {
	t.Helper()
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	plan := func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "shell") }
	killAt(t, a, "the package", plan)
	return a, before, plan
}

// halfCopiedMove is stoppedMove, but killed when only the first file was copied.
func halfCopiedMove(t *testing.T) (App, map[string]string, func(App) (*Change, error)) {
	t.Helper()
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Workbench), "shell/.new"), "new\n")
	before := snap(t, a)
	plan := func(a App) (*Change, error) {
		return a.MoveFiles(load(t, a), "bash", "shell", []string{".bashrc", ".profile"})
	}
	killAtNth(t, a, "copy", 2, plan)
	return a, before, plan
}

// onlyStop is the one problem of a stopped rename or move.
func onlyStop(t *testing.T, s *Snapshot) Problem {
	t.Helper()
	var out []Problem
	for _, p := range s.Problems {
		if p.Kind == KindStopped {
			out = append(out, p)
		}
	}
	if len(out) != 1 {
		t.Fatalf("stopped problems %+v", out)
	}
	return out[0]
}

// TestFinishIsDoingItAgain: Finish ends a stop with the same end as the action done again.
func TestFinishIsDoingItAgain(t *testing.T) {
	for _, c := range []struct {
		name    string
		stop    func(t *testing.T) (App, map[string]string, func(App) (*Change, error))
		between func(t *testing.T, a App) // what happens to the machine after the stop
		want    []string
	}{
		{name: "a rename", stop: stoppedRename, want: []string{"~ .bashrc -> dotfiles/shell/.bashrc", "~ .profile -> dotfiles/shell/.profile", "~ dotfiles/andre.yml",
			"- dotfiles/bash", "- dotfiles/bash/.bashrc", "- dotfiles/bash/.profile", "+ dotfiles/shell", "+ dotfiles/shell/.bashrc", "+ dotfiles/shell/.profile"}},
		{name: "a move", stop: stoppedMove, want: moved},
		{name: "a move killed between its copies", stop: halfCopiedMove, want: moved}, // .profile is only in bash
		{name: "a move after an unstow of shell", stop: stoppedMove, want: moved, between: func(t *testing.T, a App) {
			c, err := a.Unstow(load(t, a), false, "shell")
			apply(t, a, c, err)
			c, err = a.StowAll(load(t, a))
			apply(t, a, c, err)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var ends [2][]string
			for i, finish := range []bool{true, false} {
				a, before, plan := c.stop(t)
				if c.between != nil {
					c.between(t, a)
				}
				var ch *Change
				var err error
				if finish {
					s := load(t, a)
					ch, err = a.Finish(s, onlyStop(t, s))
				} else {
					ch, err = plan(a)
				}
				apply(t, a, ch, err)
				ends[i] = diff(before, snap(t, a))
				if s := load(t, a); !s.InSync {
					t.Errorf("finish %v: not in sync: %q", finish, problems(a, s))
				}
				if exists(renamesFile(a.Paths.State)) || exists(movesFile(a.Paths.State)) {
					t.Errorf("finish %v: a note stays", finish)
				}
			}
			equal(t, "finish against again", ends[0], ends[1])
			equal(t, "end", ends[0], c.want)
		})
	}
}

// TestFinishTakesTheStopAsked: two moves of bash were stopped, one to shell and one to git. Each
// Finish ends its own.
func TestFinishTakesTheStopAsked(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Workbench), "shell/.new"), "new\n")
	killAt(t, a, "remove", func(a App) (*Change, error) {
		return a.MoveFiles(load(t, a), "bash", "shell", []string{".bashrc"})
	})
	killAt(t, a, "remove", func(a App) (*Change, error) {
		return a.MoveFiles(load(t, a), "bash", "git", []string{".profile"})
	})
	s := load(t, a)
	shell := Problem{Kind: KindStopped, Package: "bash", Text: "a move of .bashrc from bash to shell was stopped: move the files again"}
	git := Problem{Kind: KindStopped, Package: "bash", Text: "a move of .profile from bash to git was stopped: move the files again"}
	if len(s.Problems) != 2 || !slices.Contains(s.Problems, shell) || !slices.Contains(s.Problems, git) {
		t.Fatalf("problems %+v", s.Problems)
	}
	c, err := a.Finish(s, git)
	apply(t, a, c, err)
	if s := load(t, a); len(s.Problems) != 1 || s.Problems[0] != shell {
		t.Errorf("after the git move: %+v", s.Problems)
	}
	c, err = a.Finish(load(t, a), shell)
	apply(t, a, c, err)
	if s := load(t, a); !s.InSync {
		t.Errorf("not in sync: %q", problems(a, s))
	}
}

// TestFinishOfAProblemThatIsGone: a problem that the snapshot does not have any more is refused
// and writes nothing, as is one that was finished already.
func TestFinishOfAProblemThatIsGone(t *testing.T) {
	a, _, plan := stoppedMove(t)
	mid := snap(t, a)
	s := load(t, a)
	gone := Problem{Kind: KindStopped, Package: "bash", Text: "a move of .profile from bash to git was stopped: move the files again"}
	_, err := a.Finish(s, gone)
	wantErr(t, "a stop that is not there", err, nil, "nothing of bash was stopped: it may be finished already")
	sameTree(t, "a refused finish wrote", mid, snap(t, a))
	note := content(t, movesFile(a.Paths.State))

	done := onlyStop(t, s)
	c, err := plan(a)
	apply(t, a, c, err)
	_, err = a.Finish(load(t, a), done)
	wantErr(t, "a stop that is finished", err, nil, "nothing of bash was stopped: it may be finished already")
	if exists(movesFile(a.Paths.State)) {
		t.Errorf("the note stays: %s", note)
	}
}

// TestFinishWhenAFileIsGone: a file that both packages had is deleted from both since the stop. The
// rest of the move is finished.
func TestFinishWhenAFileIsGone(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Workbench), "shell/.new"), "new\n")
	killAt(t, a, "the links", func(a App) (*Change, error) {
		return a.MoveFiles(load(t, a), "bash", "shell", []string{".bashrc", ".profile"})
	})
	dots := filepath.Join(a.Paths.Home, "dotfiles")
	remove(t, filepath.Join(dots, "bash/.bashrc"))
	remove(t, filepath.Join(dots, "shell/.bashrc"))
	s := load(t, a)
	c, err := a.Finish(s, onlyStop(t, s))
	apply(t, a, c, err)
	if exists(movesFile(a.Paths.State)) {
		t.Error("the note stays")
	}
	if exists(filepath.Join(dots, "bash/.profile")) || !exists(filepath.Join(dots, "shell/.profile")) {
		t.Error(".profile did not move to shell")
	}
}

// TestFinishALinkWhoseFileHasMoved: .bashrc is in shell already when its neighbour's turn comes.
func TestFinishALinkWhoseFileHasMoved(t *testing.T) {
	for _, n := range []int{2, 3} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		dots := w.Repo(world.Workbench)
		write(t, filepath.Join(dots, "shell/.new"), "new\n")
		symlink(t, ".bashrc", filepath.Join(dots, "bash/.zlink"))
		killAtNth(t, a, "remove", n, func(a App) (*Change, error) {
			return a.MoveFiles(load(t, a), "bash", "shell", []string{".bashrc", ".profile", ".zlink"})
		})
		s := load(t, a)
		c, err := a.Finish(s, onlyStop(t, s))
		apply(t, a, c, err)
		if s := load(t, a); !s.InSync {
			t.Errorf("killed at %d: not in sync: %q", n, problems(a, s))
		}
		if got, err := os.Readlink(filepath.Join(dots, "shell/.zlink")); err != nil || got != ".bashrc" || exists(filepath.Join(dots, "bash/.zlink")) {
			t.Errorf("killed at %d: the link is %q, %v", n, got, err)
		}
	}
}

// TestMoveOfALinkAloneAfterAStop: its file is copied but did not leave, so the link cannot go alone.
func TestMoveOfALinkAloneAfterAStop(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	write(t, filepath.Join(dots, "shell/.new"), "new\n")
	c, err := a.Stow(load(t, a), "shell")
	apply(t, a, c, err)
	symlink(t, ".bashrc", filepath.Join(dots, "bash/.zlink"))
	killAt(t, a, "the links", func(a App) (*Change, error) {
		return a.MoveFiles(load(t, a), "bash", "shell", []string{".bashrc", ".zlink"})
	})
	before := snap(t, a)
	_, err = a.MoveFiles(load(t, a), "bash", "shell", []string{".zlink"})
	wantErr(t, "the link alone", err, nil, ".zlink is a link to .bashrc", "move both")
	sameTree(t, "a refused move wrote", before, snap(t, a))
}

// TestFinishOfAnIgnoredFile: the refusal names the file, and nothing is written.
func TestFinishOfAnIgnoredFile(t *testing.T) {
	a, _, _ := stoppedMove(t)
	write(t, filepath.Join(a.Paths.Home, "dotfiles/bash/.stow-local-ignore"), "\\.profile\n")
	before := snap(t, a)
	s := load(t, a)
	_, err := a.Finish(s, onlyStop(t, s))
	wantErr(t, "an ignored file", err, nil, ".profile is in bash and in shell, but bash ignores it now: change the ignore rules first")
	sameTree(t, "a refused finish wrote", before, snap(t, a))
}

func TestStopText(t *testing.T) {
	x := stop{from: "a", to: "b", files: []string{".1", ".2", ".3", ".4"}}
	if got := x.text(); got != "a move of .1 and 3 more files from a to b was stopped: move the files again" {
		t.Error(got)
	}
}

// TestStopInARepoAction cancels at every point: nothing more is done, and all is put back.
func TestStopInARepoAction(t *testing.T) {
	for _, x := range actions {
		n, end := x.hooks(t)
		for i := range n {
			t.Run(fmt.Sprintf("%s/%d", x.name, i), func(t *testing.T) {
				_, a := x.setup(t)
				before := snap(t, a)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				a.Stop = ctx
				at := 0
				var after []string // the steps that came although it was stopped
				a.hook = func(step string) error {
					at++
					if at == i+1 {
						cancel()
						if step == "remove" {
							at = -1000 // the last part ends what it does
						}
					} else if at > i+1 && !strings.HasPrefix(step, "undo ") {
						after = append(after, step)
					}
					return nil
				}
				c, err := x.plan(a, load(t, a))
				if err != nil {
					t.Fatal(err)
				}
				_, err = a.Apply(c, nil)
				if at < 0 {
					if err != nil {
						t.Fatal(err)
					}
					sameTree(t, "the end", end, snap(t, a))
					return
				}
				if err == nil || err.Error() != "stopped (everything was put back)" || !errors.Is(err, context.Canceled) {
					t.Errorf("got %v", err)
				}
				equal(t, "after the stop", after, nil)
				sameTree(t, "not put back", before, snap(t, a))
			})
		}
	}
}
