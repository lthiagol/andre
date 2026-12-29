package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"andre/e2e/world"
	"andre/internal/link"
)

// trashDeletes are the packages that a delete takes out of the repo, and that the undo puts back.
var trashDeletes = []undoCase{
	{name: "a package of the profile", do: func(t *testing.T, a App) {
		c, err := a.DeletePackage(load(t, a), "bash")
		apply(t, a, c, err)
	}},
	{name: "an extra", do: func(t *testing.T, a App) {
		c, err := a.DeletePackage(load(t, a), "btop")
		apply(t, a, c, err)
	}},
	{name: "a package that is not linked here", do: func(t *testing.T, a App) {
		c, err := a.DeletePackage(load(t, a), "tmux")
		apply(t, a, c, err)
	}},
	{name: "in two profiles", prepare: func(t *testing.T, w world.World) {
		a := appOn(t, w, world.Workbench)
		if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "second", Packages: []string{"git", "bash"}}); err != nil {
			t.Fatal(err)
		}
	}, do: func(t *testing.T, a App) {
		c, err := a.DeletePackage(load(t, a), "bash")
		apply(t, a, c, err)
	}},
	{name: "with an ignored file, a link inside and an executable", prepare: func(t *testing.T, w world.World) {
		dir := filepath.Join(w.Repo(world.Workbench), "bash")
		write(t, filepath.Join(dir, ".DS_Store"), "ignored\n")
		write(t, filepath.Join(dir, ".config/tool/run"), "#!/bin/sh\n")
		if err := os.Chmod(filepath.Join(dir, ".config/tool/run"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(".profile", filepath.Join(dir, ".profile-alias")); err != nil {
			t.Fatal(err)
		}
	}, do: func(t *testing.T, a App) {
		c, err := a.DeletePackage(load(t, a), "bash")
		apply(t, a, c, err)
	}},
}

// trashTakeOuts are the take-outs that the undo puts back: the files come back into the package.
var trashTakeOuts = []undoCase{
	{name: "one file", do: func(t *testing.T, a App) {
		c, err := a.TakeOut(load(t, a), "bash", []string{".profile"})
		apply(t, a, c, err)
	}},
	{name: "several files", do: func(t *testing.T, a App) {
		c, err := a.TakeOut(load(t, a), "bash", []string{".profile", ".bashrc"})
		apply(t, a, c, err)
	}},
	{name: "the folder becomes empty", do: func(t *testing.T, a App) {
		s := load(t, a)
		c, err := a.TakeOut(s, "git", allFiles(s, "git"))
		apply(t, a, c, err)
	}},
}

// allFiles are all the files of a package now.
func allFiles(s *Snapshot, pkg string) []string {
	var out []string
	for _, f := range s.pkg(pkg).Files {
		out = append(out, f.Rel)
	}
	return out
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestUndoDeleteComesBack: a deleted package is back as it was, in the repo, the profiles and the
// extras, and the links; the trash keeps its copy.
func TestUndoDeleteComesBack(t *testing.T) {
	for _, x := range trashDeletes {
		t.Run(x.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			if x.prepare != nil {
				x.prepare(t, w)
			}
			before := snap(t, a)
			x.do(t, a)
			c, err := a.Undo(load(t, a), newest(t, a).ID)
			apply(t, a, c, err)
			sameSettings(t, "after the undo", before, snap(t, a))
		})
	}
}

// TestUndoTakeOutComesBack: the files taken out come back into the package, and their links too.
func TestUndoTakeOutComesBack(t *testing.T) {
	for _, x := range trashTakeOuts {
		t.Run(x.name, func(t *testing.T) {
			a, id, before, _ := x.start(t)
			c, err := a.Undo(load(t, a), id)
			apply(t, a, c, err)
			sameSettings(t, "after the undo", before, snap(t, a))
		})
	}
}

// TestUndoTakeOutAnswers: a home file edited since the take-out is the question of the review, and
// the answer is what happens to it.
func TestUndoTakeOutAnswers(t *testing.T) {
	edited := func(t *testing.T) (App, string) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		c, err := a.TakeOut(load(t, a), "bash", []string{".profile"})
		apply(t, a, c, err)
		id := newest(t, a).ID
		write(t, filepath.Join(a.Paths.Home, ".profile"), "edited\n")
		return a, id
	}
	pkgFile := func(a App) string {
		return mustRead(t, filepath.Join(load(t, a).Repo.PackagesDir, "bash", ".profile"))
	}
	t.Run("keep the repo's: the edited file is backed up, then linked", func(t *testing.T) {
		a, id := edited(t)
		c, err := a.Undo(load(t, a), id)
		if err != nil || len(c.Plan.Conflicts) != 1 {
			t.Fatalf("%v, conflicts %d", err, len(c.Plan.Conflicts))
		}
		if err := c.Plan.Answer(0, link.KeepRepo); err != nil {
			t.Fatal(err)
		}
		apply(t, a, c, nil)
		if dest, err := os.Readlink(filepath.Join(a.Paths.Home, ".profile")); err != nil || !strings.HasSuffix(dest, "bash/.profile") {
			t.Errorf("the home has no link to the package: %q, %v", dest, err)
		}
		if got := pkgFile(a); got == "edited\n" || got == "" {
			t.Errorf("the package has %q", got)
		}
	})
	t.Run("keep mine: the edited file goes into the package", func(t *testing.T) {
		a, id := edited(t)
		c, err := a.Undo(load(t, a), id)
		if err != nil || len(c.Plan.Conflicts) != 1 {
			t.Fatalf("%v, conflicts %d", err, len(c.Plan.Conflicts))
		}
		if err := c.Plan.Answer(0, link.KeepMine); err != nil {
			t.Fatal(err)
		}
		apply(t, a, c, nil)
		if got := pkgFile(a); got != "edited\n" {
			t.Errorf("the package has %q", got)
		}
	})
	t.Run("a private key needs a yes of its own", func(t *testing.T) {
		a, id := edited(t)
		write(t, filepath.Join(a.Paths.Home, ".profile"), "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n")
		c, err := a.Undo(load(t, a), id)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Plan.Answer(0, link.KeepMine); err != nil {
			t.Fatal(err)
		}
		before := snap(t, a)
		if _, err := a.Apply(c, nil); err == nil || c.SecretFor(0) == "" {
			t.Fatalf("err %v, secret %q", err, c.SecretFor(0))
		}
		sameTree(t, "refused", before, snap(t, a))
		c.SecretsOK = true
		apply(t, a, c, nil)
	})
	t.Run("edited after the review: nothing is changed", func(t *testing.T) {
		a, id := edited(t)
		c, err := a.Undo(load(t, a), id)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Plan.Answer(0, link.KeepMine); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(a.Paths.Home, ".profile"), "edited again\n")
		before := snap(t, a)
		if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrChanged) {
			t.Fatalf("err %v, want changed", err)
		}
		sameTree(t, "changed since", before, snap(t, a))
	})
	t.Run("the review names the package, not the trash", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		c, err := a.TakeOut(load(t, a), "bash", []string{".profile"})
		apply(t, a, c, err)
		s := load(t, a)
		c, err = a.Undo(s, newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(s.Repo.PackagesDir, "bash", ".profile"); len(c.Plan.Steps) != 1 || c.Plan.Steps[0].Source != want {
			t.Errorf("steps %+v, want one from %s", c.Plan.Steps, want)
		}
	})
	t.Run("skip: the edited file stays, the package gets the one from the trash", func(t *testing.T) {
		a, id := edited(t)
		c, err := a.Undo(load(t, a), id)
		if err != nil || len(c.Plan.Conflicts) != 1 {
			t.Fatalf("%v, conflicts %d", err, len(c.Plan.Conflicts))
		}
		if err := c.Plan.Answer(0, link.Skip); err != nil {
			t.Fatal(err)
		}
		apply(t, a, c, nil)
		if got := mustRead(t, filepath.Join(a.Paths.Home, ".profile")); got != "edited\n" {
			t.Errorf("the home has %q", got)
		}
		if got := pkgFile(a); got == "edited\n" || got == "" {
			t.Errorf("the package has %q", got)
		}
	})
	t.Run("not answered: nothing is changed", func(t *testing.T) {
		a, id := edited(t)
		before := snap(t, a)
		c, err := a.Undo(load(t, a), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Apply(c, nil); err == nil || !strings.HasSuffix(err.Error(), "without an answer (nothing was changed)") {
			t.Fatalf("an unanswered question: %v", err)
		}
		sameTree(t, "unanswered", before, snap(t, a))
	})
}

// TestTrashUndoRefusals: what cannot be put back is refused with the reason, and nothing changes.
func TestTrashUndoRefusals(t *testing.T) {
	refused := func(t *testing.T, a App, id, want string) {
		t.Helper()
		before := snap(t, a)
		if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), want) {
			t.Fatalf("got %v, want %q", err, want)
		}
		sameTree(t, "refused", before, snap(t, a))
	}
	t.Run("take-out with the files deleted", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		a.record(Activity{Do: "take-out", Package: "bash", Files: []string{".profile"}, Deleted: true, Repo: load(t, a).Repo.Root})
		refused(t, a, newest(t, a).ID, "its files were deleted, so they are not in the trash")
	})
	t.Run("the trash folder is gone", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		id := takeOutProfile(t, a)
		if err := os.RemoveAll(newestWith(t, a, id).Trash); err != nil {
			t.Fatal(err)
		}
		refused(t, a, id, "is not in the trash any more")
	})
	t.Run("a file of the trash is gone", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		id := takeOutProfile(t, a)
		if err := os.Remove(filepath.Join(newestWith(t, a, id).Trash, ".profile")); err != nil {
			t.Fatal(err)
		}
		refused(t, a, id, ".profile is not in the trash any more")
	})
	t.Run("a delete whose package is there again", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		c, err := a.DeletePackage(load(t, a), "bash")
		apply(t, a, c, err)
		id := newest(t, a).ID
		write(t, filepath.Join(load(t, a).Repo.PackagesDir, "bash", "new"), "x\n")
		refused(t, a, id, "there is a package bash now")
	})
	t.Run("a take-out whose package is gone", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		id := takeOutProfile(t, a)
		c, err := a.DeletePackage(load(t, a), "bash")
		apply(t, a, c, err)
		refused(t, a, id, `"Delete bash" came after it: undo that first`)
	})
	t.Run("a take-out whose file is in the package again", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		id := takeOutProfile(t, a)
		write(t, filepath.Join(load(t, a).Repo.PackagesDir, "bash", ".profile"), "other\n")
		refused(t, a, id, ".profile is in bash again")
	})
}

// takeOutProfile takes .profile out of bash, and returns the ID of the entry.
func takeOutProfile(t *testing.T, a App) string {
	t.Helper()
	c, err := a.TakeOut(load(t, a), "bash", []string{".profile"})
	apply(t, a, c, err)
	return newest(t, a).ID
}

// newestWith is the entry of the log with that ID.
func newestWith(t *testing.T, a App, id string) Activity {
	t.Helper()
	list, _, err := a.Activities()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.ID == id {
			return x
		}
	}
	t.Fatalf("no entry %s", id)
	return Activity{}
}

// TestTrashUndoStepsPutBack: an undo of a delete or a take-out that fails at any of its hooks puts
// back what it did; the same undo then ends as the one that ran through. A kill at each hook does the
// same, after the next lock.
func TestTrashUndoStepsPutBack(t *testing.T) {
	cases := slices.Concat(trashDeletes, trashTakeOuts)
	for _, x := range cases {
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

// TestKeptInUndo: an undo of a take-out or a delete that put a copy back keeps it in the package, as
// the log says; a take-out that was not undone takes it out.
func TestKeptInUndo(t *testing.T) {
	imported := Activity{ID: "i1", Do: "import", Package: "p", Files: []string{"x"}, Repo: "/r"}
	takeOut := Activity{ID: "t1", Do: "take-out", Package: "p", Files: []string{"x"}, Repo: "/r"}
	undoTake := Activity{ID: "u1", Do: "undo", Undoes: "t1", Repo: "/r"}
	undoPartly := Activity{ID: "u3", Do: "undo", Undoes: "t1", Partial: true, Repo: "/r"}
	deleted := Activity{ID: "d1", Do: "delete", Package: "p", Repo: "/r"}
	undoDelete := Activity{ID: "u2", Do: "undo", Undoes: "d1", Repo: "/r"}
	for _, c := range []struct {
		name string
		list []Activity
		want bool
	}{
		{"imported and taken out", []Activity{takeOut, imported}, false},
		{"taken out, then the take-out is undone", []Activity{undoTake, takeOut, imported}, true},
		{"taken out, and the undo did not finish", []Activity{undoPartly, takeOut, imported}, false},
		{"taken out twice, and the first undone", []Activity{takeOut, {ID: "u0", Do: "undo", Undoes: "t0", Repo: "/r"}, {ID: "t0", Do: "take-out", Package: "p", Files: []string{"x"}, Repo: "/r"}, imported}, false},
		{"never kept, deleted, then the delete is undone", []Activity{undoDelete, deleted}, false},
		{"the import is undone", []Activity{{ID: "u4", Do: "undo", Undoes: "i1", Repo: "/r"}, imported}, false},
		{"deleted", []Activity{deleted, imported}, false},
		{"deleted, then the delete is undone", []Activity{undoDelete, deleted, imported}, true},
	} {
		if got := keptIn(c.list, "/r", "p", "x"); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestUndoNotesOfLinks: a folder that a link made stays as it is, and a link that leads nowhere
// goes alone: each says so in the review.
func TestUndoNotesOfLinks(t *testing.T) {
	t.Run("a folder that a step made", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		home := a.Paths.Home
		a.record(Activity{Do: "links", Repo: load(t, a).Repo.Root, Steps: []ActivityStep{
			{Kind: link.KindLink.String(), Package: "bash", Rel: "made/x", Target: filepath.Join(home, "made"), Folder: true},
		}})
		c, err := a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		want := a.Paths.Short(filepath.Join(home, "made")) + " stays a real folder; its files are the same"
		if !slices.Contains(c.Notes, want) {
			t.Errorf("the notes are %q, want %q", c.Notes, want)
		}
	})
	t.Run("a link that leads nowhere", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		home := a.Paths.Home
		repo := load(t, a).Repo.PackagesDir
		target := filepath.Join(home, ".profile")
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(repo, "bash", ".profile"), target); err != nil {
			t.Fatal(err)
		}
		a.record(Activity{Do: "links", Repo: load(t, a).Repo.Root, Steps: []ActivityStep{
			{Kind: link.KindReplace.String(), Package: "bash", Rel: ".profile", Source: filepath.Join(repo, "bash", ".profile"),
				Target: target, WasLink: filepath.Join(home, "gone")},
		}})
		c, err := a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		want := a.Paths.Short(target) + " leads nowhere now, so only its link goes"
		if !slices.Contains(c.Notes, want) {
			t.Errorf("the notes are %q, want %q", c.Notes, want)
		}
	})
}

// TestPutBackAfterTheLinks: the links of an undo are put back when a part after them fails. A link
// that was put back by the step is put back again only while it is as the step left it.
func TestPutBackAfterTheLinks(t *testing.T) {
	keepMine := func(t *testing.T) (App, Activity) {
		w := newWorld(t, "conflict")
		a := appOn(t, w, world.Workbench)
		write(t, filepath.Join(a.Paths.Home, ".config/ghostty/config"), "mine\n")
		c, err := a.Use(load(t, a), "workbench")
		if err != nil {
			t.Fatal(err)
		}
		answered := false
		for i := range c.Plan.Conflicts {
			if c.Plan.Allowed(i) != nil && slices.Contains(c.Plan.Allowed(i), link.KeepMine) {
				if err := c.Plan.Answer(i, link.KeepMine); err != nil {
					t.Fatal(err)
				}
				answered = true
			}
		}
		if !answered {
			t.Fatal("the world has no conflict that keeps mine")
		}
		apply(t, a, c, nil)
		return a, newest(t, a)
	}
	// boom is a part after the links: it fails, and the links must go back.
	after := func(t *testing.T, a App, c *Change, touch string) *Change {
		boom := errors.New("boom")
		fail := part{name: "after the links",
			do: func(*job) error {
				if touch != "" {
					write(t, touch, "touched\n")
				}
				return boom
			},
			undo: func(*job) error { return nil },
		}
		c.parts = []part{a.linksPart(func() (*link.Plan, error) { return c.Plan, nil }), fail}
		return c
	}
	t.Run("the links are put back as they were", func(t *testing.T) {
		a, _ := keepMine(t)
		before := snap(t, a)
		c, err := a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(c.Plan.Steps, func(st link.Step) bool { return st.Kind == link.KindPutBack }) {
			t.Fatalf("the undo has no put back: %v", steps(c))
		}
		c = after(t, a, c, "")
		_, err = a.Apply(c, nil)
		if err == nil || !strings.HasSuffix(err.Error(), "(everything was put back)") {
			t.Fatalf("err %v", err)
		}
		sameTree(t, "put back", before, snap(t, a))
	})
	t.Run("a link that changed since is left as it is", func(t *testing.T) {
		a, _ := keepMine(t)
		c, err := a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		c = after(t, a, c, filepath.Join(a.Paths.Home, ".config/ghostty/config"))
		_, err = a.Apply(c, nil)
		if err == nil || !strings.Contains(err.Error(), "not everything was put back") {
			t.Fatalf("err %v", err)
		}
	})
}

// TestTrashUndoClash: a file that comes back into a package that is used here must not clash with
// the same file of another package that is used here.
func TestTrashUndoClash(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	id := takeOutProfile(t, a)
	write(t, filepath.Join(load(t, a).Repo.PackagesDir, "git", ".profile"), "git\n")
	before := snap(t, a)
	_, err := a.Undo(load(t, a), id)
	if err == nil || !strings.Contains(err.Error(), ".profile") {
		t.Fatalf("got %v, want a clash of .profile", err)
	}
	sameTree(t, "refused", before, snap(t, a))
}

// TestTrashUndoAgainAndAgain: a take-out, its undo, the same take-out again and its undo again work
// as the first time, and the log has four entries.
func TestTrashUndoAgainAndAgain(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	for range 2 {
		id := takeOutProfile(t, a)
		c, err := a.Undo(load(t, a), id)
		apply(t, a, c, err)
		sameSettings(t, "after the undo", before, snap(t, a))
	}
	if n := logCount(t, a); n != 4 {
		t.Errorf("the log has %d entries, want 4", n)
	}
}

// TestTrashUndoStopped: ctrl+c stops an undo of a delete or a take-out, and nothing is changed; the
// undo then goes on as usual.
func TestTrashUndoStopped(t *testing.T) {
	for _, x := range slices.Concat(trashDeletes[:1], trashTakeOuts[:1]) {
		t.Run(x.name, func(t *testing.T) {
			a, id, _, made := x.start(t)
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
			sameSettings(t, "stopped", made, snap(t, a))
			a.Stop = nil
			c, err = a.Undo(load(t, a), id)
			apply(t, a, c, err)
		})
	}
}

// TestTrashUndoOrder: the files come back first, then andre.yml, config.yml and the links: each step
// needs the one before it. A config.yml that is not changed by the undo is not a part.
func TestTrashUndoOrder(t *testing.T) {
	partNames := func(c *Change) []string {
		var names []string
		for _, p := range c.parts {
			names = append(names, p.name)
		}
		return names
	}
	t.Run("the profiles change", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "second", Packages: []string{"git", "bash"}}); err != nil {
			t.Fatal(err)
		}
		c, err := a.DeletePackage(load(t, a), "bash")
		apply(t, a, c, err)
		c, err = a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"the copies", "andre.yml", "the links"}; !slices.Equal(partNames(c), want) {
			t.Errorf("the parts are %q, want %q", partNames(c), want)
		}
	})
	t.Run("the extras change", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		c, err := a.DeletePackage(load(t, a), "btop")
		apply(t, a, c, err)
		c, err = a.Undo(load(t, a), newest(t, a).ID)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"the copies", "config.yml", "the links"}; !slices.Equal(partNames(c), want) {
			t.Errorf("the parts are %q, want %q", partNames(c), want)
		}
	})
}

// TestPutBackGiveBackAfterTheLinks: a keep mine whose package file was edited since is undone with a
// give back: the home gets a copy of the package's file, and the package gets its own back. A part
// after the links that fails puts all of it back.
func TestPutBackGiveBackAfterTheLinks(t *testing.T) {
	w := newWorld(t, "conflict")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".config/ghostty/config"), "mine\n")
	c, err := a.Use(load(t, a), "workbench")
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.Plan.Conflicts {
		if slices.Contains(c.Plan.Allowed(i), link.KeepMine) {
			if err := c.Plan.Answer(i, link.KeepMine); err != nil {
				t.Fatal(err)
			}
		}
	}
	apply(t, a, c, nil)
	write(t, filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/config"), "edited in the repo\n")
	before := snap(t, a)
	c, err = a.Undo(load(t, a), newest(t, a).ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(c.Plan.Steps, func(st link.Step) bool { return st.Kind == link.KindGiveBack }) {
		t.Fatalf("the undo has no give back: %v", steps(c))
	}
	boom := errors.New("boom")
	c.parts = []part{a.linksPart(func() (*link.Plan, error) { return c.Plan, nil }),
		{name: "after the links", do: func(*job) error { return boom }, undo: func(*job) error { return nil }}}
	if _, err := a.Apply(c, nil); !errors.Is(err, boom) || !strings.HasSuffix(err.Error(), "(everything was put back)") {
		t.Fatalf("err %v", err)
	}
	sameTree(t, "put back", before, snap(t, a))
}

// TestPutBackGiveBackAfterAFailedTry: the undo of a give back that fails at one of its two files is
// tried again, and goes on from there: the package's file goes first, and may be back already.
func TestPutBackGiveBackAfterAFailedTry(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a folder that is read only")
	}
	for _, inHome := range []bool{false, true} {
		t.Run(fmt.Sprintf("in the home %v", inHome), func(t *testing.T) { giveBackAgain(t, inHome) })
	}
}

func giveBackAgain(t *testing.T, inHome bool) {
	w := newWorld(t, "conflict")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".config/ghostty/config"), "mine\n")
	c, err := a.Use(load(t, a), "workbench")
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.Plan.Conflicts {
		if slices.Contains(c.Plan.Allowed(i), link.KeepMine) {
			if err := c.Plan.Answer(i, link.KeepMine); err != nil {
				t.Fatal(err)
			}
		}
	}
	apply(t, a, c, nil)
	write(t, filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/config"), "edited in the repo\n")
	before := snap(t, a)
	c, err = a.Undo(load(t, a), newest(t, a).ID)
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	c.parts = []part{a.linksPart(func() (*link.Plan, error) { return c.Plan, nil }),
		{name: "after the links", do: func(*job) error { return boom }, undo: func(*job) error { return nil }}}
	dir := filepath.Dir(filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/config"))
	if inHome {
		dir = filepath.Join(a.Paths.Home, ".config/ghostty")
	}
	defer os.Chmod(dir, 0o755)
	tries := 0
	a.hook = func(step string) error {
		if step == "undo the links" {
			tries++
			if tries == 1 {
				return os.Chmod(dir, 0o555) // nothing can be written there: the first try fails
			}
			return os.Chmod(dir, 0o755)
		}
		return nil
	}
	if _, err := a.Apply(c, nil); !errors.Is(err, boom) || !strings.HasSuffix(err.Error(), "(everything was put back)") {
		t.Fatalf("err %v", err)
	}
	if tries != 2 {
		t.Errorf("the links were undone %d times, want 2", tries)
	}
	sameTree(t, "put back", before, snap(t, a))
}

// TestTrashUndoKilledAtTheLinks: a kill in the links of an undo of a delete or a take-out, after each
// step and after the last one before the entry is logged, leaves an undo that goes on from there: the
// links that were made are not planned again.
func TestTrashUndoKilledAtTheLinks(t *testing.T) {
	for _, x := range []undoCase{trashDeletes[0], trashDeletes[1], trashTakeOuts[1]} {
		t.Run(x.name, func(t *testing.T) {
			a, id, _, _ := x.start(t)
			steps := 0
			c, err := a.Undo(load(t, a), id)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Apply(c, func(int, int, link.Step) { steps++ }); err != nil {
				t.Fatal(err)
			}
			undone := snap(t, a)
			for i := range steps {
				t.Run(fmt.Sprintf("killed after step %d", i+1), func(t *testing.T) {
					a, id, _, _ := x.start(t)
					at := 0
					c, err := a.Undo(load(t, a), id)
					if err != nil {
						t.Fatal(err)
					}
					func() {
						defer func() { recover() }()
						a.Apply(c, func(int, int, link.Step) {
							if at == i {
								panic("killed")
							}
							at++
						})
					}()
					c, err = a.Undo(load(t, a), id)
					apply(t, a, c, err)
					sameSettings(t, "the second try", undone, snap(t, a))
				})
			}
			t.Run("killed after the last step, before the entry", func(t *testing.T) {
				a, id, _, _ := x.start(t)
				c, err := a.Undo(load(t, a), id)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := a.applyHeld(c, nil); err != nil {
					t.Fatal(err)
				}
				c, err = a.Undo(load(t, a), id)
				apply(t, a, c, err)
				sameSettings(t, "the second try", undone, snap(t, a))
			})
		})
	}
}

// TestUndoKilledInTheLinksIsUndoneAgain acts out a SIGKILL in the links of an undo of a delete: each
// kill point is tried in a child process. After CleanUp, the same undo goes on from there.
func TestUndoKilledInTheLinksIsUndoneAgain(t *testing.T) {
	x := trashDeletes[0]
	ref, id, _, _ := x.start(t)
	c, err := ref.Undo(load(t, ref), id)
	apply(t, ref, c, err)
	undone := snap(t, ref)
	for at := 0; ; at++ {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		x.do(t, a)
		id := newest(t, a).ID
		env, err := json.Marshal(w.Env(world.Workbench, ""))
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestUndoKilledHelper$")
		cmd.Env = append(os.Environ(), "ANDRE_TEST_UNDO_ENV="+string(env), "ANDRE_TEST_UNDO_ID="+id, "ANDRE_TEST_UNDO_AT="+strconv.Itoa(at))
		out, err := cmd.CombinedOutput()
		if err == nil { // the undo went through: no kill point is left
			if at < 2 {
				t.Errorf("only %d places to be killed", at)
			}
			sameSettings(t, "the undo of the child", undone, snap(t, a))
			return
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Fatalf("at %d: %v\n%s", at, err, out)
		}
		if _, err := a.CleanUp(); err != nil {
			t.Fatalf("at %d: clean up: %v", at, err)
		}
		c, err := a.Undo(load(t, a), id)
		apply(t, a, c, err)
		sameSettings(t, fmt.Sprintf("killed at %d, the second try", at), undone, snap(t, a))
	}
}

// TestUndoKilledHelper is the child of TestUndoKilledInTheLinksIsUndoneAgain: it undoes the entry that
// the environment names, and is killed with SIGKILL before the step that the environment gives.
func TestUndoKilledHelper(t *testing.T) {
	raw := os.Getenv("ANDRE_TEST_UNDO_ENV")
	if raw == "" {
		t.Skip("only for TestUndoKilledInTheLinksIsUndoneAgain")
	}
	var env []string
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		t.Fatal(err)
	}
	at, err := strconv.Atoi(os.Getenv("ANDRE_TEST_UNDO_AT"))
	if err != nil {
		t.Fatal(err)
	}
	a := appIn(t, env)
	c, err := a.Undo(load(t, a), os.Getenv("ANDRE_TEST_UNDO_ID"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	a.Apply(c, func(int, int, link.Step) {
		if n == at {
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
		n++
	})
}

// TestTrashUndoClashesInTheActiveProfile: a file that the active profile gets from another package
// refuses the undo of a delete, as a stow would: the package is back in that profile after the undo.
func TestTrashUndoClashesInTheActiveProfile(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.DeletePackage(load(t, a), "bash")
	apply(t, a, c, err)
	id := newest(t, a).ID
	write(t, filepath.Join(w.Repo(world.Workbench), "git", ".bashrc"), "git\n")
	before := snap(t, a)
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "bash and git both have .bashrc") {
		t.Fatalf("got %v", err)
	}
	sameTree(t, "refused", before, snap(t, a))
}

// TestTrashUndoNotesAClashInAnotherProfile: a profile that is not active gets the package back too; a
// clash there is a note, in the words of a move.
func TestTrashUndoNotesAClashInAnotherProfile(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "second", Packages: []string{"bash", "tmux"}}); err != nil {
		t.Fatal(err)
	}
	c, err := a.DeletePackage(load(t, a), "bash")
	apply(t, a, c, err)
	write(t, filepath.Join(w.Repo(world.Workbench), "tmux", ".bashrc"), "tmux\n")
	c, err = a.Undo(load(t, a), newest(t, a).ID)
	if err != nil {
		t.Fatal(err)
	}
	want := "in profile second, bash and tmux will both have .bashrc: machines with it cannot stow until one of them leaves the profile"
	if !slices.Contains(c.Notes, want) {
		t.Errorf("the notes are %q, want %q", c.Notes, want)
	}
	apply(t, a, c, nil)
}

// TestTrashUndoIDIsOfTheTrashFiles: the ID of an undo of a delete or a take-out changes when a file in
// the trash changes, so that a review shown before is out of date.
func TestTrashUndoIDIsOfTheTrashFiles(t *testing.T) {
	for _, x := range []undoCase{trashDeletes[0], trashTakeOuts[0]} {
		t.Run(x.name, func(t *testing.T) {
			a, id, _, _ := x.start(t)
			trash := newestWith(t, a, id).Trash
			first, err := a.Undo(load(t, a), id)
			if err != nil {
				t.Fatal(err)
			}
			idBefore := first.ID()
			write(t, filepath.Join(trash, ".profile"), "edited in the trash\n")
			second, err := a.Undo(load(t, a), id)
			if err != nil {
				t.Fatal(err)
			}
			if second.ID() == idBefore {
				t.Errorf("the ID is %s after the trash file changed", idBefore)
			}
		})
	}
}

// TestTrashUndoRefusesAPackageUnderAnotherCase: on a Mac, bash and Bash are one folder. An undo of a
// delete does not put bash back beside a Bash that is there already.
func TestTrashUndoRefusesAPackageUnderAnotherCase(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.DeletePackage(load(t, a), "bash")
	apply(t, a, c, err)
	id := newest(t, a).ID
	folder(t, filepath.Join(w.Repo(world.Workbench), "Bash"))
	before := snap(t, a)
	if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "bash, or a name that differs only in case, is in the repo now") {
		t.Fatalf("got %v", err)
	}
	sameTree(t, "refused", before, snap(t, a))
}

// TestTrashUndoOfATrashThatChanged: the trash is looked at before an undo of a delete. The Repo line says
// how many files come back; a folder that is a link now, or a pipe in it, is refused.
func TestTrashUndoOfATrashThatChanged(t *testing.T) {
	x := trashDeletes[0]
	t.Run("the files that come back", func(t *testing.T) {
		a, id, _, _ := x.start(t)
		c, err := a.Undo(load(t, a), id)
		if err != nil {
			t.Fatal(err)
		}
		if want := "the folder bash comes back from the trash, with 2 files"; c.Repo[0] != want {
			t.Errorf("the Repo line is %q, want %q", c.Repo[0], want)
		}
	})
	t.Run("a link in place of the folder", func(t *testing.T) {
		a, id, _, _ := x.start(t)
		trash := newestWith(t, a, id).Trash
		if err := os.Rename(trash, trash+"-moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(trash+"-moved", trash); err != nil {
			t.Fatal(err)
		}
		before := snap(t, a)
		if _, err := a.Undo(load(t, a), id); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "is not a folder any more") {
			t.Fatalf("got %v", err)
		}
		sameTree(t, "refused", before, snap(t, a))
	})
	t.Run("a pipe in the folder", func(t *testing.T) {
		a, id, _, _ := x.start(t)
		trash := newestWith(t, a, id).Trash
		if err := syscall.Mkfifo(filepath.Join(trash, "pipe"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := snap(t, a)
		if _, err := a.Undo(load(t, a), id); err == nil || !strings.Contains(err.Error(), "is not a file, folder or link") {
			t.Fatalf("got %v", err)
		}
		sameTree(t, "refused", before, snap(t, a))
	})
	t.Run("a file that cannot be read", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root reads every file")
		}
		a, id, _, _ := x.start(t)
		file := filepath.Join(newestWith(t, a, id).Trash, ".profile")
		if err := os.Chmod(file, 0); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(file, 0o600)
		before := snap(t, a)
		if _, err := a.Undo(load(t, a), id); err == nil {
			t.Fatal("the undo of a file that cannot be read was planned")
		}
		sameTree(t, "refused", before, snap(t, a))
	})
}
