package link

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// D14: the undo of a new link has a file that was just saved in its hands, and cannot put it back.
func TestTheUndoOfALinkNeverLosesASave(t *testing.T) {
	m := newMixed(t, false)
	path := filepath.Join(m.home, ".ssh/deep/config")
	first := once("undo link", path, func() { saveOver(t, path, "first\n") })
	second := once("undo look", path, func() { saveOver(t, path, "second\n") })
	_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, p string) error {
		if what == "step" && p == filepath.Join(m.home, ".theirs") {
			return errors.New("boom")
		}
		return errors.Join(first(what, p), second(what, p))
	}})
	temps := takeTemps(tree(t, m.home, false))
	if len(temps) != 1 {
		t.Fatalf("left over: %v", temps)
	}
	for rel, what := range temps {
		if what != `-rw-r--r-- "first\n"` {
			t.Errorf("%s is %s", rel, what)
		}
		if err == nil || !strings.Contains(err.Error(), filepath.Join(m.home, rel)) {
			t.Errorf("the error does not name %s: %v", rel, err)
		}
	}
	rep, err := CleanUp(m.home, Options{State: m.state, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Moved) != 1 || filepath.Dir(rep.Moved[0]) != filepath.Join(rep.Backup, "home/.ssh/deep") {
		t.Fatalf("moved %v, backup %s", rep.Moved, rep.Backup)
	}
	if got, err := os.ReadFile(rep.Moved[0]); err != nil || string(got) != "first\n" {
		t.Errorf("the first save is %q, %v", got, err)
	}
	if got := tree(t, m.home, false)[".ssh/deep/config"]; got != `-rw-r--r-- "second\n"` {
		t.Errorf("the second save is %s", got)
	}
}

// D15: after the last step, a clean-up without a plan only finishes.
func TestCleanUpFinishesADoneRun(t *testing.T) {
	whole := newMixed(t, false)
	mustApply(t, whole.home, whole.plan(t), whole.state)
	want := tree(t, whole.home, false)

	m := newMixed(t, false)
	o := Options{State: m.state, Now: now}
	if Interrupted(m.state) {
		t.Error("interrupted before the first run")
	}
	if rep, err := CleanUp(m.home, o); err != nil || rep.Backup != "" {
		t.Errorf("nothing to clean: %+v, %v", rep, err)
	}
	if now, _ := take(m.state); now.exists {
		t.Error("a clean-up without work made the state folder")
	}
	stop := o
	stop.hook = func(what, _ string) error {
		if what == "clean" {
			return errors.New("boom")
		}
		return nil
	}
	if _, err := Apply(m.home, m.plan(t), stop); err == nil || !strings.Contains(err.Error(), "every step is done") {
		t.Fatalf("err = %v", err)
	}
	if p := m.plan(t); !p.Empty() || !Interrupted(m.state) {
		t.Errorf("to do %v, interrupted %v", told(p), Interrupted(m.state))
	}
	// One original was written to after the last look.
	temps := takeTemps(tree(t, m.home, false))
	for rel, what := range temps {
		if strings.Contains(what, `"live\n"`) {
			path := filepath.Join(m.home, rel)
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, path, "more\n")
		}
	}
	rep, err := CleanUp(m.home, o)
	if err != nil {
		t.Fatal(err)
	}
	sameTree(t, tree(t, m.home, false), want)
	if saved := filepath.Join(m.state, "backup", stamp+"-2", "home/.theirs"); !slices.Equal(rep.Moved, []string{saved}) {
		t.Errorf("moved %v, want %s", rep.Moved, saved)
	} else if got, _ := os.ReadFile(saved); string(got) != "more\n" {
		t.Errorf("the changed original is %q", got)
	}
	if Interrupted(m.state) {
		t.Error("still interrupted")
	}
}

// D15: a write to an original between the last look and its removal is kept, in the run itself.
func TestAWriteDuringTheRemovalIsKept(t *testing.T) {
	m := newMixed(t, false)
	open, err := os.OpenFile(filepath.Join(m.home, ".mine"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	rep, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: once("clean", filepath.Join(m.home, ".mine"), func() {
		if _, err := open.WriteString("more\n"); err != nil {
			t.Error(err)
		}
	})})
	if err != nil || len(rep.Moved) != 1 {
		t.Fatalf("moved %v, %v", rep.Moved, err)
	}
	if got, _ := os.ReadFile(rep.Moved[0]); string(got) != "mine\nmore\n" {
		t.Errorf("%s is %q", rep.Moved[0], got)
	}
}

// D15: when the undo comes after the done line, that line no longer counts.
func TestAnUndoneRunIsNotDone(t *testing.T) {
	m := newMixed(t, false)
	want := tree(t, m.home, false)
	gone := filepath.Join(m.home, ".gone")
	_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, path string) error {
		if what == "done written" || (what == "undo" && path == gone) {
			return errors.New("boom")
		}
		return nil
	}})
	if err == nil || !strings.Contains(err.Error(), "not everything was put back") {
		t.Fatalf("err = %v", err)
	}
	if _, err := CleanUp(m.home, Options{State: m.state, Now: now}); err != nil {
		t.Fatal(err)
	}
	sameTree(t, tree(t, m.home, false), want)
}

// A line that cannot be used stops nothing, touches nothing and is not forgotten.
func TestADamagedJournalIsKept(t *testing.T) {
	const name = ".andre-X.tmp"
	made := []madePath{{"../precious", snap{exists: true}}}
	for _, c := range []struct {
		name string
		line func(t *testing.T, f fixture, good temp) *temp // nil: no entry but text
		text string
	}{
		{"not JSON", nil, "{\"Base\": oops}\n"},
		{"a save outside the backup folder", func(_ *testing.T, _ fixture, x temp) *temp { x.save = "../../../escaped"; return &x }, ""},
		{"a rel that climbs", func(_ *testing.T, _ fixture, x temp) *temp { x.rel = "a/../../.rc"; return &x }, ""},
		{"a made path that climbs", func(_ *testing.T, _ fixture, x temp) *temp { x.aside, x.made = false, made; return &x }, ""},
		{"a base that is a file", func(t *testing.T, f fixture, x temp) *temp {
			x.base = filepath.Join(f.base, "file")
			mustWrite(t, x.base, "x\n")
			return &x
		}, ""},
		{"a base that is gone", func(_ *testing.T, f fixture, x temp) *temp { x.base = filepath.Join(f.base, "none"); return &x }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			state := t.TempDir()
			mustWrite(t, filepath.Join(f.home, name), "mine\n")
			mustWrite(t, filepath.Join(f.home, ".rc"), "new\n") // so an original would go to the backup
			mustWrite(t, filepath.Join(f.home, ".andre-Y.tmp"), "other\n")
			mustWrite(t, filepath.Join(state, "journal.bad"), "older\n")
			j := &journal{path: journalPath(state)}
			var err error
			if j.f, err = os.Create(j.path); err != nil {
				t.Fatal(err)
			}
			defer j.close()
			if c.line != nil {
				err = j.add(c.line(t, f, temp{base: f.home, rel: ".rc", name: name, save: "home/.rc", aside: true}))
			} else {
				_, err = j.f.WriteString(c.text)
			}
			// The good line after it still counts.
			err = errors.Join(err, j.add(&temp{base: f.home, rel: ".other", name: ".andre-Y.tmp", save: "home/.other", aside: true}))
			if err != nil {
				t.Fatal(err)
			}
			text, _ := os.ReadFile(j.path)

			rep := mustApply(t, f.home, planFor(t, f.home, f.root, Wish{Want: []string{"app"}}), state)
			if want := filepath.Join(state, "journal.bad-2"); rep.BadJournal != want {
				t.Errorf("bad journal %q, want %q", rep.BadJournal, want)
			}
			got := tree(t, state, false)
			if kept, _ := os.ReadFile(rep.BadJournal); string(kept) != string(text) || got["journal.bad"] != `-rw-r--r-- "older\n"` || got["journal"] != "" {
				t.Errorf("kept %q; the state folder is %v", kept, got)
			}
			home := tree(t, f.home, false)
			if home[name] != `-rw-r--r-- "mine\n"` || home[".other"] != `-rw-r--r-- "other\n"` || home[".config/app/rc"] != "-> ../../../dotfiles/app/.config/app/rc" {
				t.Errorf("the home is %v", home)
			}
			if rep, err := Apply(f.home, planFor(t, f.home, f.root, Wish{}), Options{State: state, Now: now}); err != nil || rep.BadJournal != "" {
				t.Errorf("the next run: %+v, %v", rep, err)
			}
		})
	}
}

// The damaged line may be the one that says that an original is at a name now.
func TestADamagedJournalDeletesNothingUnknown(t *testing.T) {
	f := newFixture(t)
	state := t.TempDir()
	mustWrite(t, filepath.Join(f.home, ".andre-X.tmp"), "mine\n")
	interrupted(t, f, state, &temp{base: f.home, rel: ".rc", name: ".andre-X.tmp", save: "home/.rc"})
	j, err := os.OpenFile(journalPath(state), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = j.WriteString("{\"Base\": oops}\n")
	if err = errors.Join(err, j.Close()); err != nil {
		t.Fatal(err)
	}
	rep, err := CleanUp(f.home, Options{State: state, Now: now})
	saved := filepath.Join(state, "backup", stamp, "home/.rc")
	if err != nil || !slices.Equal(rep.Moved, []string{saved}) || rep.BadJournal != filepath.Join(state, "journal.bad") {
		t.Fatalf("%+v, %v", rep, err)
	}
	if got, _ := os.ReadFile(saved); string(got) != "mine\n" {
		t.Errorf("%s is %q", saved, got)
	}
}

// A line without its end is what a kill leaves: the run did not use it yet.
func TestALineCutShortIsNoDamage(t *testing.T) {
	f := newFixture(t)
	state := t.TempDir()
	mustWrite(t, journalPath(state), "\n{\"Base\": \"\\\"/ho")
	if rep, err := CleanUp(f.home, Options{State: state, Now: now}); err != nil || rep.BadJournal != "" || Interrupted(state) {
		t.Errorf("%+v, %v", rep, err)
	}
}

// Without the home every original looks gone: the journal must wait for it.
func TestCleanUpNeedsTheHome(t *testing.T) {
	f := newFixture(t)
	state := t.TempDir()
	mustWrite(t, filepath.Join(f.home, ".andre-X.tmp"), "mine\n")
	interrupted(t, f, state, &temp{base: f.home, rel: ".rc", name: ".andre-X.tmp", save: "home/.rc", aside: true})
	away := f.home + "-away"
	if err := os.Rename(f.home, away); err != nil {
		t.Fatal(err)
	}
	if _, err := CleanUp(f.home, Options{State: state, Now: now}); err == nil || !strings.Contains(err.Error(), f.home+" is not there") || !Interrupted(state) {
		t.Fatalf("err = %v, interrupted %v", err, Interrupted(state))
	}
	if err := os.Rename(away, f.home); err != nil {
		t.Fatal(err)
	}
	if _, err := CleanUp(f.home, Options{State: state, Now: now}); err != nil {
		t.Fatal(err)
	}
	sameTree(t, tree(t, f.home, false), map[string]string{".": "drwxr-xr-x", ".rc": `-rw-r--r-- "mine\n"`})
}

// Apply names what its clean-up moved to a backup, also when the plan then does not run.
func TestApplyReportsWhatTheCleanUpMoved(t *testing.T) {
	for _, changed := range []bool{false, true} {
		f := newFixture(t)
		state := t.TempDir()
		mustWrite(t, filepath.Join(f.home, ".andre-X.tmp"), "mine\n")
		mustWrite(t, filepath.Join(f.home, ".rc"), "new\n")
		interrupted(t, f, state, &temp{base: f.home, rel: ".rc", name: ".andre-X.tmp", save: "home/.rc", aside: true})
		p := planFor(t, f.home, f.root, Wish{Want: []string{"app"}})
		if changed {
			mustWrite(t, filepath.Join(f.home, ".config/app/rc"), "sudden\n")
		}
		rep, err := Apply(f.home, p, Options{State: state, Now: now})
		if errors.Is(err, ErrChanged) != changed || (err != nil) != changed {
			t.Errorf("err = %v", err)
		}
		if want := filepath.Join(state, "backup", stamp, "home/.rc"); !slices.Equal(rep.Moved, []string{want}) {
			t.Errorf("moved %v, want %s", rep.Moved, want)
		}
	}
}

// D22: a run that stopped with its new links in place. Its old links are not files that had no
// place to go: only what the user would miss is kept and named.
func TestCleanUpNamesOnlyWhatTheUserWouldMiss(t *testing.T) {
	m := newMixed(t, false)
	_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, _ string) error {
		if what == "done" || what == "undo" { // as after a kill: nothing is put back
			return errors.New("boom")
		}
		return nil
	}})
	if err == nil || !Interrupted(m.state) {
		t.Fatalf("err = %v, interrupted %v", err, Interrupted(m.state))
	}
	rep, err := CleanUp(m.home, Options{State: m.state, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	var moved []string
	for _, path := range rep.Moved {
		moved = append(moved, strings.TrimPrefix(path, rep.Backup+"/"))
	}
	slices.Sort(moved)
	// .shared and .fold were links of andre; .foreign is the user's own.
	if want := []string{"home/.foreign", "home/.mine", "home/.same", "home/.theirs", "repo/app/.mine"}; !slices.Equal(moved, want) {
		t.Errorf("moved %q, want %q", moved, want)
	}
	home := tree(t, m.home, false)
	if temps := takeTemps(home); len(temps) != 0 {
		t.Errorf("left over: %v", temps)
	}
	if home[".shared"] != "-> dotfiles/new/.shared" || home[".fold"] != "drwxr-xr-x" || home[".gone"] != "-> dotfiles/old/.gone" {
		t.Errorf("the home is %v", home)
	}
}

// D22: at the name of an old link somebody else's link is kept.
func TestCleanUpKeepsALinkThatIsNotTheOldOne(t *testing.T) {
	for dest, kept := range map[string]bool{"dotfiles/old/.rc": false, "/my/own": true} {
		f := newFixture(t)
		state := t.TempDir()
		mustLink(t, filepath.Join(f.home, ".andre-X.tmp"), dest)
		mustLink(t, filepath.Join(f.home, ".rc"), "new")
		interrupted(t, f, state, &temp{base: f.home, rel: ".rc", name: ".andre-X.tmp", save: "home/.rc", old: "dotfiles/old/.rc", aside: true})
		rep, err := CleanUp(f.home, Options{State: state, Now: now})
		if err != nil || (len(rep.Moved) == 1) != kept || (rep.Backup != "") != kept {
			t.Errorf("%s: %+v, %v", dest, rep, err)
		}
		sameTree(t, tree(t, f.home, false), map[string]string{".": "drwxr-xr-x", ".rc": "-> new"})
	}
}
