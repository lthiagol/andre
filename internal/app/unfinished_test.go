package app

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/git"
	"andre/internal/importer"
	"andre/internal/machine"
)

// twoEntries is the log of a change that was killed and of its finish: the first is the older one.
func twoEntries(t *testing.T, a App) (first, rest Activity) {
	t.Helper()
	list, bad, err := a.Activities()
	if err != nil || bad != 0 || len(list) != 2 {
		t.Fatalf("the log has %d entries and %d bad lines (%v), want two", len(list), bad, err)
	}
	return list[1], list[0]
}

// unfinishedGone fails when the note of a change that was not killed is still there.
func unfinishedGone(t *testing.T, a App) {
	t.Helper()
	if _, err := os.Stat(a.unfinishedFile()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the note of the change is still there: %v", err)
	}
}

// configChoice is the profile and the extras of config.yml now.
func configChoice(t *testing.T, a App) Choice {
	t.Helper()
	cfg, err := machine.Load(a.Paths)
	if err != nil {
		t.Fatal(err)
	}
	return choiceOf(cfg)
}

// TestUnfinishedRestOfEachKind: a rename, move, delete or take-out that a kill stopped is an entry of
// its own, Partial, with the config of its run. The finish is the rest: it says so, and its config is
// the one of its own run, also when the user changed the profile in between.
func TestUnfinishedRestOfEachKind(t *testing.T) {
	cases := []struct {
		kind, step string
		n          int // the kill is at the nth time that the step comes
		plan       func(t *testing.T, a App) (*Change, error)
	}{
		{"rename", "the package", 1, func(t *testing.T, a App) (*Change, error) {
			return a.RenamePackage(load(t, a), "bash", "zsh")
		}},
		{"move", "remove", 2, func(t *testing.T, a App) (*Change, error) {
			return a.MoveFiles(load(t, a), "bash", "git", []string{".bashrc", ".profile"})
		}},
		{"delete", "the trash", 1, func(t *testing.T, a App) (*Change, error) {
			return a.DeletePackage(load(t, a), "btop")
		}},
		{"take-out", "the package", 1, func(t *testing.T, a App) (*Change, error) {
			s := load(t, a)
			return a.TakeOut(s, "bash", still(s, "bash", ".profile"))
		}},
	}
	for _, x := range cases {
		t.Run(x.kind, func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			a.From = "tui"
			killed := configChoice(t, a)
			plan := func(a App) (*Change, error) { return x.plan(t, a) }
			killAtNth(t, a, x.step, x.n, plan)
			setConfig(t, a, func(c *machine.Config) { c.Profile = "server" })
			finished := configChoice(t, a)

			c, err := plan(a)
			apply(t, a, c, err)
			first, rest := twoEntries(t, a)
			if first.Do != x.kind || !first.Partial || first.Rest || !sameChoiceOf(first.Before, killed) {
				t.Errorf("the stopped %s: %+v, want partial, with the config before it: %+v", x.kind, first, killed)
			}
			if rest.Do != x.kind || rest.Partial || !rest.Rest || !sameChoiceOf(rest.Before, finished) {
				t.Errorf("the finish of the %s: %+v, want the rest, with the config of its run: %+v", x.kind, rest, finished)
			}
			unfinishedGone(t, a)
		})
	}
}

// sameChoiceOf says whether two choices are the same profile and extras.
func sameChoiceOf(x, y Choice) bool {
	return x.Profile == y.Profile && slices.Equal(x.Extras, y.Extras)
}

// TestUnfinishedWithoutItsLogIsStillTheRest: a note of a stopped rename or move that has no
// unfinished note, as a v2.0.0 run left it, makes its finish the rest, and it is the one entry.
func TestUnfinishedWithoutItsLogIsStillTheRest(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	plan := func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "zsh") }
	killAt(t, a, "the package", plan)
	if err := os.Remove(a.unfinishedFile()); err != nil {
		t.Fatal(err)
	}
	c, err := plan(a)
	apply(t, a, c, err)
	got := logged(t, a)
	if got.Do != "rename" || got.Partial || !got.Rest {
		t.Errorf("finish entry %+v, want the rest of a rename that is not in the log", got)
	}
}

// TestUnfinishedIsRemovedWhenTheRunEnds: the note is gone when the run is done, put back, partly put
// back or stopped with ctrl+c. A kill leaves it.
func TestUnfinishedIsRemovedWhenTheRunEnds(t *testing.T) {
	rename := func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "zsh") }
	fail := func(steps ...string) func(string) error {
		return func(step string) error {
			for _, s := range steps {
				if step == s {
					return errors.New("stopped by the test at " + step)
				}
			}
			return nil
		}
	}
	t.Run("done", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		a.From = "tui"
		c, err := rename(a)
		apply(t, a, c, err)
		unfinishedGone(t, a)
		if n := logCount(t, a); n != 1 {
			t.Errorf("%d entries, want the rename", n)
		}
	})
	t.Run("put back", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		a.From = "tui"
		c, err := rename(a)
		if err != nil {
			t.Fatal(err)
		}
		a.hook = fail("the package")
		if _, err := a.Apply(c, nil); err == nil {
			t.Fatal("the rename did not fail")
		}
		unfinishedGone(t, a)
		if n := logCount(t, a); n != 0 {
			t.Errorf("%d entries for a rename that was put back, want 0", n)
		}
	})
	t.Run("partly put back", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		a.From = "tui"
		c, err := rename(a)
		if err != nil {
			t.Fatal(err)
		}
		a.hook = fail("the package", "undo the links")
		if _, err := a.Apply(c, nil); err == nil {
			t.Fatal("the rename did not fail")
		}
		unfinishedGone(t, a)
		if got := logged(t, a); !got.Partial {
			t.Errorf("entry %+v, want partial", got)
		}
	})
	t.Run("ctrl+c", func(t *testing.T) {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		a.From = "tui"
		c, err := rename(a)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		a.Stop = ctx
		a.hook = func(step string) error {
			if step == "the package" {
				cancel()
			}
			return nil
		}
		if _, err := a.Apply(c, nil); err == nil || !strings.Contains(err.Error(), "stopped") {
			t.Fatalf("the rename was not stopped: %v", err)
		}
		unfinishedGone(t, a)
		if n := logCount(t, a); n != 0 {
			t.Errorf("%d entries for a rename that was stopped and put back, want 0", n)
		}
	})
}

// TestUnfinishedKilledStaysUntilTheNextLock: after a kill the note is there, and the next lock logs it
// as partial, once.
func TestUnfinishedKilledStaysUntilTheNextLock(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	killAt(t, a, "the package", func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "zsh") })
	if _, err := os.Stat(a.unfinishedFile()); err != nil {
		t.Fatalf("after a kill: %v", err)
	}
	if n := logCount(t, a); n != 0 {
		t.Fatalf("%d entries before the next lock, want 0", n)
	}
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	unfinishedGone(t, a)
	if got := logged(t, a); got.Do != "rename" || !got.Partial || got.Package != "bash" || got.To != "zsh" {
		t.Errorf("entry %+v, want the stopped rename as partial", got)
	}
	unlock, err = a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if n := logCount(t, a); n != 1 {
		t.Errorf("%d entries after a second lock, want 1", n)
	}
}

// TestUnfinishedHoldsThePlan: the note has the activity as planned, with the config under the lock,
// and only its owner can read it.
func TestUnfinishedHoldsThePlan(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	a.Now = func() time.Time { return time.Unix(100, 0) }
	s := load(t, a)
	c, err := a.RenamePackage(s, "bash", "zsh")
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := a.lock(c.repo)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if err := a.noteUnfinished(c); err != nil {
		t.Fatal(err)
	}
	defer a.dropUnfinished()
	fi, err := os.Stat(a.unfinishedFile())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the note: %v, mode %v, want 0600", err, fi.Mode().Perm())
	}
	data, err := os.ReadFile(a.unfinishedFile())
	if err != nil {
		t.Fatal(err)
	}
	var w activityWire
	if err := json.Unmarshal(data, &w); err != nil {
		t.Fatal(err)
	}
	x := w.activity()
	if x.Do != "rename" || x.Package != "bash" || x.To != "zsh" || x.Title != "Rename bash to zsh" || x.Repo != c.repo ||
		x.From != "tui" || !x.Time.Equal(time.Unix(100, 0)) || !slices.Equal(x.Lists, []string{"base"}) ||
		!sameChoiceOf(x.Before, choiceOf(s.Config)) || x.Partial || x.Rest {
		t.Errorf("the note %+v, want the rename as planned", x)
	}
}

// TestUnfinishedThatCannotBeWrittenStopsTheChange: when the note cannot be written nothing starts.
func TestUnfinishedThatCannotBeWrittenStopsTheChange(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	c, err := a.RenamePackage(load(t, a), "bash", "zsh")
	if err != nil {
		t.Fatal(err)
	}
	// A folder with a file in it where the note goes: neither can be written over nor removed.
	if err := os.MkdirAll(a.unfinishedFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(a.unfinishedFile(), "x"), "x\n")
	if _, err := a.Apply(c, nil); err == nil || !strings.Contains(err.Error(), "(nothing was changed)") {
		t.Fatalf("apply: %v, want nothing changed", err)
	}
	if !exists(filepath.Join(load(t, a).Repo.PackagesDir, "bash")) || exists(filepath.Join(load(t, a).Repo.PackagesDir, "zsh")) {
		t.Errorf("the package was renamed")
	}
	if n := logCount(t, a); n != 0 {
		t.Errorf("%d entries, want 0", n)
	}
}

// TestUnfinishedThatCannotBeReadIsDropped: a note that cannot be read is removed, and Warn is told.
func TestUnfinishedThatCannotBeReadIsDropped(t *testing.T) {
	a := logApp(t)
	var warned []error
	a.Warn = func(err error) { warned = append(warned, err) }
	if err := os.WriteFile(a.unfinishedFile(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.recoverUnfinished()
	if len(warned) != 1 {
		t.Errorf("%d warnings, want one: %v", len(warned), warned)
	}
	unfinishedGone(t, a)
	if n := logCount(t, a); n != 0 {
		t.Errorf("%d entries from a note that cannot be read, want 0", n)
	}
}

// TestUnfinishedWithoutATraceSaysNotFinished: a note whose run left nothing else is an entry that says
// it was not finished.
func TestUnfinishedWithoutATraceSaysNotFinished(t *testing.T) {
	a := logApp(t)
	data, err := json.Marshal(toWire(Activity{Do: "rename", Package: "bash", To: "zsh", Repo: "/r"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.unfinishedFile(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	a.recoverUnfinished()
	got := logged(t, a)
	if !got.Partial || got.Summary() != "bash to zsh, not finished" {
		t.Errorf("entry %+v, summary %q", got, got.Summary())
	}
	unfinishedGone(t, a)
}

// TestUnfinishedStaysWhenTheLogCannotTakeIt: the next lock tries again.
func TestUnfinishedStaysWhenTheLogCannotTakeIt(t *testing.T) {
	a := logApp(t)
	var warned []error
	a.Warn = func(err error) { warned = append(warned, err) }
	data, err := json.Marshal(toWire(Activity{Do: "rename", Package: "bash", To: "zsh", Repo: "/r"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.unfinishedFile(), data, 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, a.activityFile()); err != nil {
		t.Fatal(err)
	}
	a.recoverUnfinished()
	if len(warned) != 1 {
		t.Errorf("%d warnings, want one: %v", len(warned), warned)
	}
	if _, err := os.Stat(a.unfinishedFile()); err != nil {
		t.Errorf("the note is gone though the log did not take it: %v", err)
	}
	if err := os.Remove(a.activityFile()); err != nil {
		t.Fatal(err)
	}
	a.recoverUnfinished()
	if got := logged(t, a); !got.Partial {
		t.Errorf("entry %+v, want partial", got)
	}
	unfinishedGone(t, a)
}

// TestUnfinishedIsNotLeftByAnImport: an import whose review is cancelled, or that is applied, leaves
// no note.
func TestUnfinishedIsNotLeftByAnImport(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".importme8"), "x\n")
	src := importer.Source{Dir: "~"}
	c, _, err := imported(t, a, src, []string{".importme8"}, "readline", ImportOptions{Profile: "workbench"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.UndoImport(c); err != nil {
		t.Fatal(err)
	}
	unfinishedGone(t, a)

	write(t, filepath.Join(a.Paths.Home, ".importme9"), "x\n")
	c, _, err = imported(t, a, src, []string{".importme9"}, "readline", ImportOptions{Profile: "workbench"})
	apply(t, a, c, err)
	unfinishedGone(t, a)
}

// TestRestIsNotGivenToAWholeChange: a rename that was done whole, and the rename back after it, are
// not the rest of anything.
func TestRestIsNotGivenToAWholeChange(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	c, err := a.RenamePackage(load(t, a), "bash", "zsh")
	apply(t, a, c, err)
	c, err = a.RenamePackage(load(t, a), "zsh", "bash")
	apply(t, a, c, err)
	list, _, _ := a.Activities()
	if len(list) != 2 || list[0].Rest || list[1].Rest {
		t.Errorf("entries %+v, want no rest", list)
	}
}

// TestRestAfterAStoppedImport: an import that goes on after a stop is the rest of it, and it made no
// package this time.
func TestRestAfterAStoppedImport(t *testing.T) {
	a, _ := killedImport(t, []string{".inputrc"}, "readline", ImportOptions{})
	c, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".inputrc"}, "readline", ImportOptions{})
	apply(t, a, c, err)
	got := logged(t, a)
	if got.Do != "import" || !got.Rest || got.NewPackage || !slices.Equal(got.Files, []string{".inputrc"}) {
		t.Errorf("import entry %+v, want the rest of the stopped one", got)
	}
}

// TestTakeOutKeepsAKeptCopyAfterAPartialTakeOut: a take-out that was killed does not say that the copy
// was taken out, so the copy is still kept.
func TestTakeOutKeepsAKeptCopyAfterAPartialTakeOut(t *testing.T) {
	a := logApp(t)
	repo := "/repo"
	a.record(Activity{Do: "import", Repo: repo, Package: "p", Files: []string{".inputrc"}})
	a.record(Activity{Do: "take-out", Repo: repo, Package: "p", Files: []string{".inputrc"}, Partial: true})
	if c := a.onlyKept(&Change{}, repo, "p", []string{".inputrc"}); c.logged.Do != "take-out" {
		t.Errorf("a copy whose take-out was killed is not kept: %+v", c.logged)
	}
}

// TestActivitySyncSaysWhatWasSent: a sync that sent its commits and then failed says so.
func TestActivitySyncSaysWhatWasSent(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	rep := SyncReport{SyncResult: git.SyncResult{Committed: "abc", Pulled: 2, Pushed: 1}}
	a.logSync(s, s.Config, rep, errors.New("this machine cannot be read"))
	if got := logged(t, a); got.Summary() != "1 commit sent, 2 received, then stopped" {
		t.Errorf("summary %q", got.Summary())
	}
	if got := (Activity{Do: "sync", Partial: true, Pulled: 2}).Summary(); got != "2 received, then stopped" {
		t.Errorf("summary %q", got)
	}
}

// D26: the rest is the same action again, not the next change that names the package.
func TestRestIsTheSameActionAgain(t *testing.T) {
	stopped := Activity{Do: "delete", Repo: "/repo", Package: "bash", Partial: true}
	took := Activity{Do: "take-out", Repo: "/repo", Package: "bash", Files: []string{".profile"}, Partial: true}
	back := took
	back.Deleted = true
	for _, c := range []struct {
		name string
		log  []Activity
		x    Activity
		want bool
	}{
		{"the same delete, after an import", []Activity{stopped, {Do: "import", Repo: "/repo", Package: "bash", Files: []string{".q"}}}, Activity{Do: "delete", Package: "bash"}, true},
		{"after it was done", []Activity{stopped, {Do: "delete", Repo: "/repo", Package: "bash"}}, Activity{Do: "delete", Package: "bash"}, false},
		{"another action", []Activity{stopped}, Activity{Do: "rename", Package: "bash", To: "zsh"}, false},
		{"other files", []Activity{took}, Activity{Do: "take-out", Package: "bash", Files: []string{".bashrc"}}, false},
		{"the same file", []Activity{took}, Activity{Do: "take-out", Package: "bash", Files: []string{".profile"}}, true},
		{"an import that was taken back", []Activity{back}, Activity{Do: "take-out", Package: "bash", Files: []string{".profile"}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := logApp(t)
			for _, x := range c.log {
				a.record(x)
			}
			c.x.Repo = "/repo"
			a.record(c.x)
			if list, _, _ := a.Activities(); list[0].Rest != c.want {
				t.Errorf("rest %v, want %v", !c.want, c.want)
			}
		})
	}
}

// D27: a stopped import into the package does not make an import of other files the rest.
func TestRestIsNotAnImportOfOtherFiles(t *testing.T) {
	a, _ := killedImport(t, []string{".inputrc"}, "readline", ImportOptions{})
	write(t, filepath.Join(a.Paths.Home, ".other"), "x\n")
	c, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".other"}, "readline", ImportOptions{})
	apply(t, a, c, err)
	if got := logged(t, a); got.Do != "import" || got.Rest {
		t.Errorf("%+v, want a whole import", got)
	}
}

// D28: a kill after the entry and before the note is removed does not log the change twice.
func TestUnfinishedThatIsLoggedAlreadyIsDropped(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.RenamePackage(load(t, a), "bash", "zsh")
	apply(t, a, c, err)
	if err := a.noteUnfinished(&Change{}); err != nil { // no Do: nothing is noted
		t.Fatal(err)
	}
	data, err := json.Marshal(toWire(logged(t, a)))
	if err != nil {
		t.Fatal(err)
	}
	write(t, a.unfinishedFile(), string(data))
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if list, _, _ := a.Activities(); len(list) != 1 || list[0].Partial {
		t.Errorf("the log has %+v, want the one rename", list)
	}
	unfinishedGone(t, a)
}

// A change that was killed is on top of the list before a lock logs it, once, and a look changes nothing.
func TestActivitiesHaveAChangeThatWasKilled(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.Stow(load(t, a), "tmux")
	apply(t, a, c, err)
	killed := Activity{ID: "k1", Do: "delete", Package: "tmux", Title: "Delete tmux", Repo: load(t, a).Repo.Root}
	data, err := json.Marshal(toWire(killed))
	if err != nil {
		t.Fatal(err)
	}
	write(t, a.unfinishedFile(), string(data))
	list, _, err := a.Activities()
	if err != nil || len(list) != 2 || list[0].ID != "k1" || !list[0].Partial {
		t.Fatalf("%v, %+v", err, list)
	}
	if reason := a.CanUndo(list[1], list); !strings.Contains(reason, `"Delete tmux" came after it`) {
		t.Errorf("the stow before it: %q", reason)
	}
	if !exists(a.unfinishedFile()) {
		t.Error("the note is gone")
	}
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if list, _, _ := a.Activities(); len(list) != 2 || list[0].ID != "k1" || !list[0].Partial {
		t.Errorf("after the lock: %+v", list)
	}
}
