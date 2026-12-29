package link

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// once gives a hook that runs do the first time that what comes at path.
func once(what, path string, do func()) func(string, string) error {
	done := false
	return func(w, p string) error {
		if w == what && p == path && !done {
			done = true
			do()
		}
		return nil
	}
}

// saveOver writes a file the way editors do: beside it, then renamed over it.
func saveOver(t *testing.T, path, text string) {
	t.Helper()
	mustWrite(t, path+"~", text)
	if err := os.Rename(path+"~", path); err != nil {
		t.Fatal(err)
	}
}

func mustRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	s, err := take(path)
	if err != nil || !s.exists {
		t.Fatalf("%s: %+v, %v", path, s, err)
	}
	return s.ino
}

// D1: with the state folder inside the repo, backups would be committed.
func TestStateInsideTheRepoIsRefused(t *testing.T) {
	f := newFixture(t)
	mustMkdirAll(t, filepath.Join(f.pkg, ".local"))
	local := filepath.Join(f.home, ".local")
	mustLink(t, local, "../dotfiles/app/.local")
	mustWrite(t, filepath.Join(f.home, ".config/app/rc"), "secret\n")
	p := planFor(t, f.home, f.root, Wish{Want: []string{"app"}})
	answerAll(t, p, KeepRepo)
	before := tree(t, f.base, true)
	for state, names := range map[string][]string{
		filepath.Join(local, "state/andre"):      {local + " is a linked folder", "make it a real folder", "XDG_STATE_HOME"},
		filepath.Join(f.pkg, ".local/state/new"): {"XDG_STATE_HOME"},
	} {
		_, err := Apply(f.home, p, Options{State: state, Now: now})
		if err == nil {
			t.Fatalf("applied with the state in %s", state)
		}
		for _, text := range append(names, "nothing was changed") {
			if !strings.Contains(err.Error(), text) {
				t.Errorf("the error does not say %q: %v", text, err)
			}
		}
		sameTree(t, tree(t, f.base, true), before)
	}
}

// D18: with a packages folder inside the repo, the rest of the repo is no place for backups either.
func TestStateInTheRepoBesideThePackagesIsRefused(t *testing.T) {
	base := t.TempDir()
	home, repo := filepath.Join(base, "home"), filepath.Join(base, "dot")
	mustMkdirAll(t, home)
	mustMkdirAll(t, filepath.Join(repo, "local"))
	mustWrite(t, filepath.Join(repo, "packages/app/.a"), "repo\n")
	mustWrite(t, filepath.Join(home, ".a"), "secret\n")
	mustLink(t, filepath.Join(home, ".local"), "../dot/local")
	p := planFor(t, home, filepath.Join(repo, "packages"), Wish{Want: []string{"app"}})
	answerAll(t, p, KeepRepo)
	before := tree(t, base, true)
	o := Options{State: filepath.Join(home, ".local/state/andre"), Now: now, Repo: repo}
	_, err := Apply(home, p, o)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(home, ".local")+" is a linked folder") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("err = %v", err)
	}
	sameTree(t, tree(t, base, true), before)

	mustWrite(t, filepath.Join(o.State, "journal"), "")
	if _, err := CleanUp(home, o); err == nil || !strings.Contains(err.Error(), "XDG_STATE_HOME") {
		t.Errorf("the clean-up: err = %v", err)
	}
}

func TestLockIsRealAndNeverALink(t *testing.T) {
	base := t.TempDir()
	mustMkdirAll(t, filepath.Join(base, "real"))
	mustLink(t, filepath.Join(base, "state"), "real")
	state, unlock, err := lock(filepath.Join(base, "state"))
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if want, _ := filepath.EvalSymlinks(filepath.Join(base, "real")); state != want {
		t.Errorf("state = %s, want %s", state, want)
	}
	mustRemove(t, filepath.Join(base, "real/lock"))
	mustLink(t, filepath.Join(base, "real/lock"), "../elsewhere")
	if _, _, err := lock(state); !errors.Is(err, syscall.ELOOP) {
		t.Errorf("err = %v, want ELOOP", err)
	}
	if now, _ := take(filepath.Join(base, "elsewhere")); now.exists {
		t.Error("the lock was made through a link")
	}
}

// D2: a save between the last check and the swap goes back to its place.
func TestASaveBetweenCheckAndSwapSurvives(t *testing.T) {
	for _, c := range []struct{ at, rel string }{
		{"swap", ".mine"}, {"swap", ".theirs"}, {"swap", ".foreign"}, {"swap", ".fold"}, {"swap", "dotfiles/app/.mine"}, {"move away", ".stale"},
	} {
		t.Run(c.at+" "+c.rel, func(t *testing.T) {
			m := newMixed(t, false)
			want := tree(t, m.home, true)
			path := filepath.Join(m.home, c.rel)
			rep, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: once(c.at, path, func() { saveOver(t, path, "newer\n") })})
			if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "everything was put back") || len(rep.Done) != 0 {
				t.Errorf("err = %v, done %d", err, len(rep.Done))
			}
			got := tree(t, m.home, true)
			if !strings.HasPrefix(got[c.rel], `-rw-r--r-- "newer\n"`) {
				t.Errorf("%s is %s", c.rel, got[c.rel])
			}
			want[c.rel] = got[c.rel]
			sameTree(t, got, want)
		})
	}
}

// The same for the undo: it does not replace or remove what came between its check and its change.
func TestASaveDuringTheUndoSurvives(t *testing.T) {
	for _, c := range []struct{ at, rel string }{{"swap back", ".mine"}, {"undo link", ".ssh/deep/config"}} {
		t.Run(c.at, func(t *testing.T) {
			m := newMixed(t, false)
			path := filepath.Join(m.home, c.rel)
			save := once(c.at, path, func() { saveOver(t, path, "newer\n") })
			_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, p string) error {
				if what == "step" && p == filepath.Join(m.home, ".theirs") {
					return errors.New("boom")
				}
				return save(what, p)
			}})
			if err == nil || !strings.Contains(err.Error(), path+": something else is there now") {
				t.Errorf("err = %v", err)
			}
			if got := tree(t, m.home, false)[c.rel]; got != `-rw-r--r-- "newer\n"` {
				t.Errorf("%s is %s", c.rel, got)
			}
		})
	}
}

// A program that had the file open writes to it after the swap: that is a change as well.
func TestAWriteThroughAnOpenFileSurvives(t *testing.T) {
	m := newMixed(t, false)
	mine := filepath.Join(m.home, ".mine")
	open, err := os.OpenFile(mine, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	_, err = Apply(m.home, m.plan(t), Options{State: m.state, Now: now, OnStep: func(_, _ int, s Step) {
		if s.Rel == ".mine" {
			if _, err := open.WriteString("more\n"); err != nil {
				t.Error(err)
			}
		}
	}})
	if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "everything was put back") {
		t.Errorf("err = %v", err)
	}
	if got := tree(t, m.home, false)[".mine"]; got != `-rwxr-xr-x "mine\nmore\n"` {
		t.Errorf(".mine is %s", got)
	}
}

// D3: the originals come back by a rename. Neither the backup nor space on the disk is needed.
func TestUndoMovesTheOriginalsBack(t *testing.T) {
	m := newMixed(t, false)
	want := tree(t, m.home, true)
	rels := []string{".mine", ".same", ".shared", ".foreign", ".fold", ".gone", "dotfiles/app/.mine"}
	inodes := map[string]uint64{}
	for _, rel := range rels {
		inodes[rel] = inode(t, filepath.Join(m.home, rel))
	}
	_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, path string) error {
		if what == "step" && path == filepath.Join(m.home, ".theirs") {
			if err := os.RemoveAll(filepath.Join(m.state, "backup")); err != nil {
				t.Fatal(err)
			}
			return errors.New("disk full")
		}
		return nil
	}})
	if err == nil || !strings.Contains(err.Error(), "everything was put back") {
		t.Errorf("err = %v", err)
	}
	sameTree(t, tree(t, m.home, true), want)
	for _, rel := range rels {
		if got := inode(t, filepath.Join(m.home, rel)); got != inodes[rel] {
			t.Errorf("%s is a copy, not the original", rel)
		}
	}
}

// D4, second case: a stale link that works again by way of a linked home.
func TestAStaleLinkIsJudgedByWhereItLeads(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "me")
	mustMkdirAll(t, filepath.Join(base, "data/x/me"))
	mustLink(t, home, "data/x/me")
	mustWrite(t, filepath.Join(base, "dot/app/.rc"), "rc\n")
	mustLink(t, filepath.Join(home, ".old"), "../../../dot/app/.old")
	p := planFor(t, home, filepath.Join(base, "dot"), Wish{Want: []string{"app"}})
	wantSteps(t, p, "remove stale .old (a link to app/.old)", "link .rc (missing)")
	mustWrite(t, filepath.Join(base, "dot/app/.old"), "back\n")
	if _, err := Apply(home, p, Options{State: t.TempDir(), Now: now}); !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("err = %v", err)
	}
	sameTree(t, tree(t, filepath.Join(base, "data/x/me"), false), map[string]string{".": "drwxr-xr-x", ".old": "-> ../../../dot/app/.old"})
}

// D6: a cancelled run puts everything back, and OnUndo counts down.
func TestCancelUndoes(t *testing.T) {
	m := newMixed(t, false)
	want := tree(t, m.home, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var left []int
	rep, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, Context: ctx,
		OnStep: func(done, _ int, _ Step) {
			if done == 3 {
				cancel()
			}
		},
		OnUndo: func(n int) { left = append(left, n) },
	})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "everything was put back") || len(rep.Done) != 0 {
		t.Errorf("err = %v, done %d", err, len(rep.Done))
	}
	if !slices.Equal(left, []int{2, 1, 0}) {
		t.Errorf("OnUndo got %v", left)
	}
	sameTree(t, tree(t, m.home, true), want)
}

func TestAPanicInOnStepUndoes(t *testing.T) {
	m := newMixed(t, false)
	want := tree(t, m.home, true)
	func() {
		defer func() {
			if got := recover(); got != "boom" {
				t.Errorf("recovered %v, want the panic to go on", got)
			}
		}()
		Apply(m.home, m.plan(t), Options{State: m.state, Now: now, OnStep: func(done, _ int, _ Step) {
			if done == 5 {
				panic("boom")
			}
		}})
	}()
	sameTree(t, tree(t, m.home, true), want)
	mustApply(t, m.home, m.plan(t), m.state) // the lock is free, the journal gone
}

// killed is one way to run a mixed plan that gets a SIGKILL.
type killed struct {
	name            string
	copyOut, noSwap bool
	undo            bool // the last step fails, and the kill comes during the undo
}

// TestKilledHelper is the process that TestAKilledRunIsCleanedUp kills.
func TestKilledHelper(t *testing.T) {
	base := os.Getenv("ANDRE_TEST_KILL")
	if base == "" {
		t.Skip("only for TestAKilledRunIsCleanedUp")
	}
	at, err := strconv.Atoi(os.Getenv("ANDRE_TEST_AT"))
	if err != nil {
		t.Fatal(err)
	}
	flag := func(name string) bool { return os.Getenv("ANDRE_TEST_"+name) == "true" }
	m := mixedIn(base, flag("COPYOUT"))
	undo, n := flag("UNDO"), 0
	_, err = Apply(m.home, m.plan(t), Options{State: m.state, Now: now, noSwap: flag("NOSWAP"), hook: func(what, path string) error {
		if undo && !slices.Contains(atUndo, what) {
			if what == "step" && path == filepath.Join(m.home, ".theirs") {
				return errors.New("boom")
			}
			return nil
		}
		if n == at {
			fmt.Printf("killed at %s\n", what)
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
		n++
		return nil
	}})
	if (err != nil) != undo {
		t.Fatal(err)
	}
}

// TestAKilledRunIsCleanedUp kills a run at each hook point: no content is lost. One plan and apply
// later nothing is left over, and each path is as before the run or as after it; when every step was
// done, all are as after it. Going on ends as if nothing had happened.
func TestAKilledRunIsCleanedUp(t *testing.T) {
	for _, k := range []killed{
		{name: "swap"}, {name: "copy out", copyOut: true}, {name: "no swap", noSwap: true}, {name: "no swap, copy out", noSwap: true, copyOut: true},
		{name: "undo", undo: true}, {name: "undo, no swap", undo: true, noSwap: true},
	} {
		t.Run(k.name, func(t *testing.T) {
			whole := newMixed(t, k.copyOut)
			mustApply(t, whole.home, whole.plan(t), whole.state)
			want := tree(t, whole.home, false)
			phases := map[bool]bool{}
			for at := 0; ; at++ {
				m := newMixed(t, k.copyOut)
				before := tree(t, m.home, false)
				cmd := exec.Command(os.Args[0], "-test.run=^TestKilledHelper$")
				cmd.Env = append(os.Environ(), "ANDRE_TEST_KILL="+filepath.Dir(m.home), "ANDRE_TEST_AT="+strconv.Itoa(at),
					fmt.Sprintf("ANDRE_TEST_COPYOUT=%v", k.copyOut), fmt.Sprintf("ANDRE_TEST_NOSWAP=%v", k.noSwap), fmt.Sprintf("ANDRE_TEST_UNDO=%v", k.undo))
				out, err := cmd.CombinedOutput()
				if err == nil {
					if at < 15 {
						t.Errorf("only %d places to be killed", at)
					}
					if !phases[false] || phases[true] == k.undo {
						t.Errorf("killed before the end and after it: %v", phases)
					}
					return
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
					t.Fatalf("at %d: %v\n%s", at, err, out)
				}
				all := strings.Join(slices.Collect(maps.Values(tree(t, filepath.Dir(m.home), false))), "\n")
				for _, text := range []string{`"mine\n"`, `"live\n"`, `"same\n"`, `"repo\n"`, "-> /nowhere/else"} {
					if !strings.Contains(all, text) {
						t.Errorf("%s is gone", text)
					}
				}
				if !Interrupted(m.state) {
					t.Errorf("at %d: not reported as interrupted", at)
				}
				done := strings.Contains(string(out), "killed at done written") || strings.Contains(string(out), "killed at clean")
				phases[done] = true
				p := m.plan(t)
				if done && !p.Empty() {
					t.Errorf("every step was done, but still to do: %v", told(p))
				}
				_, err = Apply(m.home, p, Options{State: m.state, Now: now, noSwap: k.noSwap})
				if err != nil && (done || !errors.Is(err, ErrChanged)) {
					t.Errorf("the first apply: %v", err)
				}
				if Interrupted(m.state) {
					t.Error("still interrupted after one apply")
				}
				once := tree(t, m.home, false)
				if done {
					sameTree(t, once, want)
				}
				for _, trees := range []map[string]string{once, before, want} {
					for path := range trees {
						if got := once[path]; got != before[path] && got != want[path] {
							t.Errorf("after one apply %s is %q, want %q or %q", path, got, before[path], want[path])
						}
					}
				}
				// That Apply may have put links back that its plan did not know of.
				for range 2 {
					if _, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, noSwap: k.noSwap}); err != nil && !errors.Is(err, ErrChanged) {
						t.Fatalf("at %d: %v", at, err)
					}
				}
				if p := m.plan(t); !p.Empty() {
					t.Errorf("still to do: %v", told(p))
				}
				sameTree(t, tree(t, m.home, false), want)
				if left := tree(t, m.state, false)["journal"]; left != "" {
					t.Errorf("the journal is still there: %s", left)
				}
				if t.Failed() {
					t.Fatalf("after a kill at point %d", at)
				}
			}
		})
	}
}

// interrupted leaves a journal with one entry for .rc, and text at its temp name.
func interrupted(t *testing.T, f fixture, state string, tmp *temp) {
	t.Helper()
	j := &journal{path: journalPath(state)}
	var err error
	if j.f, err = os.Create(j.path); err != nil {
		t.Fatal(err)
	}
	defer j.close()
	if err := j.add(tmp); err != nil {
		t.Fatal(err)
	}
}

// D7: where an original goes, and what is never touched.
func TestCleanUpAfterAnInterruptedRun(t *testing.T) {
	odd := ".r\xffc" // not valid UTF-8, as a file name may be
	if runtime.GOOS == "darwin" {
		odd = ".r\u00e7" // a Mac refuses the other one
	}
	cases := []struct {
		name, tmp string
		taken     bool
		want      map[string]string // the home
		saved     string            // home/<odd> in the backup
	}{
		{"the place is free", ".andre-X.tmp", false, map[string]string{odd: `-rw-r--r-- "mine\n"`}, ""},
		{"the place is taken", ".andre-X.tmp", true, map[string]string{odd: `-rw-r--r-- "new\n"`}, `-rw-r--r-- "mine\n"`},
		{"not a temp name", "precious", false, map[string]string{"precious": `-rw-r--r-- "mine\n"`}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			state := t.TempDir()
			mustWrite(t, filepath.Join(f.home, c.tmp), "mine\n")
			mustWrite(t, filepath.Join(f.home, ".andre-other.tmp"), "not in the journal\n")
			if c.taken {
				mustWrite(t, filepath.Join(f.home, odd), "new\n")
			}
			interrupted(t, f, state, &temp{base: f.home, rel: odd, name: c.tmp, save: "home/" + odd, aside: true})
			mustApply(t, f.home, planFor(t, f.home, f.root, Wish{}), state)
			c.want["."], c.want[".andre-other.tmp"] = "drwxr-xr-x", `-rw-r--r-- "not in the journal\n"`
			sameTree(t, tree(t, f.home, false), c.want)
			got := tree(t, state, false)
			if saved := got["backup/"+stamp+"/home/"+odd]; saved != c.saved {
				t.Errorf("saved %q, want %q", saved, c.saved)
			}
			if got["journal"] != "" {
				t.Error("the journal is still there")
			}
		})
	}
}

// D13: a copy that somebody edited during the run is not deleted by the undo, nor by the next run.
func TestAnEditedCopyIsKept(t *testing.T) {
	m := newMixed(t, true)
	copied := filepath.Join(m.home, ".oldfold/x/y")
	_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: once("step", filepath.Join(m.home, ".theirs"), func() {
		mustWrite(t, copied, "edited\n")
		saveOver(t, filepath.Join(m.home, ".theirs"), "newer\n") // the run fails here
	})})
	if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "x/y was changed, so it is kept") {
		t.Errorf("err = %v", err)
	}
	got := tree(t, m.home, false)
	if got[".oldfold"] != "-> dotfiles/oldfold/.oldfold" {
		t.Errorf(".oldfold is %s", got[".oldfold"])
	}
	kept := false
	for _, what := range takeTemps(got) {
		kept = kept || strings.HasPrefix(what, "drwx")
	}
	if !kept {
		t.Error("the folder with the edited copy is gone")
	}
	mustApply(t, m.home, m.plan(t), m.state)
	if temps := takeTemps(tree(t, m.home, false)); len(temps) != 0 {
		t.Errorf("left over: %v", temps)
	}
	if got := tree(t, filepath.Join(m.state, "backup", stamp+"-2"), false)["home/.oldfold/x/y"]; got != `-rw-r--r-- "edited\n"` {
		t.Errorf("the edited copy in the backup is %q", got)
	}
}

// D11: a parent that becomes a link in the middle of a step does not lead the link outside.
func TestALinkIsNeverMadeThroughALink(t *testing.T) {
	m := newMixed(t, false)
	outside := filepath.Join(filepath.Dir(m.home), "outside")
	mustMkdirAll(t, outside)
	deep := filepath.Join(m.home, ".ssh/deep")
	_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: once("link", filepath.Join(deep, "config"), func() {
		if err := os.Rename(deep, deep+"-moved"); err != nil {
			t.Fatal(err)
		}
		mustLink(t, deep, outside)
	})})
	if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), deep) {
		t.Errorf("err = %v", err)
	}
	sameTree(t, tree(t, outside, false), map[string]string{".": "drwxr-xr-x"})
	if got := tree(t, m.home, false)[".ssh/deep"]; got != "-> "+outside {
		t.Errorf(".ssh/deep is %s", got)
	}
}

// A synced backup in a folder that a power loss takes away is no backup.
func TestNewBackupFoldersAreSynced(t *testing.T) {
	real := syncDir
	defer func() { syncDir = real }()
	synced := map[string]bool{}
	syncDir = func(dir string) error {
		synced[dir] = true
		return real(dir)
	}
	m := newMixed(t, false)
	rep := mustApply(t, m.home, m.plan(t), m.state)
	for _, dir := range []string{filepath.Dir(m.state), m.state, filepath.Join(m.state, "backup"), rep.Backup,
		filepath.Join(rep.Backup, "home"), filepath.Join(rep.Backup, "repo"), filepath.Join(rep.Backup, "repo/app")} {
		if !synced[dir] {
			t.Errorf("%s was not synced", dir)
		}
	}
}

// Addition A: the folders of the links are written down, without those that are gone.
func TestRemembered(t *testing.T) {
	m := newMixed(t, false)
	if got := Remembered(m.state); got != nil {
		t.Errorf("before the first run: %v", got)
	}
	mustApply(t, m.home, m.plan(t), m.state)
	want := []string{m.home, filepath.Join(m.home, ".fold"), filepath.Join(m.home, ".fold/sub"), filepath.Join(m.home, ".ssh/deep")}
	if got := Remembered(m.state); !slices.Equal(got, want) {
		t.Errorf("remembered %q, want %q", got, want)
	}
	if err := os.RemoveAll(filepath.Join(m.home, ".fold")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(m.repo, "new/.new/file"), "new\n")
	mustApply(t, m.home, planFor(t, m.home, m.repo, Wish{Want: []string{"new"}}), m.state)
	want = []string{m.home, filepath.Join(m.home, ".new"), filepath.Join(m.home, ".ssh/deep")}
	if got := Remembered(m.state); !slices.Equal(got, want) {
		t.Errorf("remembered %q, want %q", got, want)
	}
}
