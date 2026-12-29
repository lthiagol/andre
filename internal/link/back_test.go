package link

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// backWorldIn is the world of the undo tests in base. app keeps a copy of a file, a live file that
// the repo keeps and one that it takes; old's link goes, and a folder of app is linked.
func backWorldIn(t *testing.T, base string) mixed {
	t.Helper()
	m := mixedIn(base, false)
	m.wish = Wish{Want: []string{"app"}, Drop: []string{"old"}}
	for rel, text := range map[string]string{"app/.same": "same\n", "app/.mine": "repo\n", "app/.theirs": "repo\n", "app/.keep": "keep\n", "app/.d/x": "x\n", "old/.gone": "gone\n"} {
		mustWrite(t, filepath.Join(m.repo, rel), text)
	}
	for i, f := range []struct {
		rel, text string
		mode      fs.FileMode
	}{{".same", "same\n", 0o600}, {".mine", "mine\n", 0o755}, {".theirs", "live\n", 0o444}} {
		path := filepath.Join(m.home, f.rel)
		mustWrite(t, path, f.text)
		if err := os.Chmod(path, f.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now.Add(time.Duration(i+1)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	mustLink(t, filepath.Join(m.home, ".gone"), "dotfiles/old/.gone")
	if err := os.Mkdir(filepath.Join(m.home, ".d"), 0o755); err != nil {
		t.Fatal(err)
	}
	return m
}

// backsOf is what undo gets from a report, as the app builds it: each step with the backups of
// what it changed.
func backsOf(rep Report) []Back {
	var out []Back
	for _, s := range rep.Done {
		b := Back{Kind: s.Kind, Package: s.Package, Rel: s.Rel, Source: s.Source, Target: s.Target, WasLink: s.WasLink()}
		for _, sv := range rep.Saved {
			if sv.Path == s.Target {
				b.Saved = sv.Copy
			}
			if s.Source != "" && sv.Path == s.Source {
				b.SavedSource = sv.Copy
			}
		}
		out = append(out, b)
	}
	return out
}

// forward applies the plan of m and returns the report, with what undo needs from it.
func forward(t *testing.T, m mixed, noSwap bool) (Report, []Back) {
	t.Helper()
	rep, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, noSwap: noSwap})
	if err != nil {
		t.Fatal(err)
	}
	return rep, backsOf(rep)
}

func backOf(t *testing.T, backs []Back, rel string) Back {
	t.Helper()
	for _, b := range backs {
		if b.Rel == rel {
			return b
		}
	}
	t.Fatalf("no step for %s", rel)
	return Back{}
}

func replaceWithLink(t *testing.T, path, to string) {
	t.Helper()
	mustRemove(t, path)
	mustLink(t, path, to)
}

// TestUndoPutsEachKindBack applies a plan, plans what puts it back from its report, applies that,
// and compares the home, the repo included, with what it was before the first apply.
func TestUndoPutsEachKindBack(t *testing.T) {
	wantApp := Wish{Want: []string{"app"}}
	dropOld := Wish{Want: []string{"app"}, Drop: []string{"old"}}
	rows := []struct {
		name  string
		kind  Kind
		wish  Wish
		setup func(t *testing.T, m mixed)
		stays bool // the step leaves what it made: undo has no step
	}{
		{name: "link", kind: KindLink, wish: wantApp},
		{name: "replace", kind: KindReplace, wish: wantApp, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "old/.x"), "old\n")
			mustWrite(t, filepath.Join(m.repo, "app/.x"), "new\n")
			mustLink(t, filepath.Join(m.home, ".x"), "dotfiles/old/.x")
		}},
		{name: "back up and link", kind: KindBackUp, wish: wantApp, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "app/.same"), "same\n")
			mustWrite(t, filepath.Join(m.home, ".same"), "same\n")
			if err := os.Chmod(filepath.Join(m.home, ".same"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "back up a link", kind: KindBackUp, wish: wantApp, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "app/.foreign"), "repo\n")
			mustLink(t, filepath.Join(m.home, ".foreign"), "/nowhere/else")
		}},
		{name: "back up a file that differs", kind: KindBackUp, wish: wantApp, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "app/.theirs"), "repo\n")
			mustWrite(t, filepath.Join(m.home, ".theirs"), "live\n")
		}},
		{name: "keep mine", kind: KindKeepMine, wish: wantApp, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "app/.mine"), "repo\n")
			mustWrite(t, filepath.Join(m.home, ".mine"), "mine\n")
			if err := os.Chmod(filepath.Join(m.home, ".mine"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "remove", kind: KindRemove, wish: dropOld, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "old/.gone"), "gone\n")
			mustLink(t, filepath.Join(m.home, ".gone"), "dotfiles/old/.gone")
		}},
		{name: "copy out", kind: KindCopyOut, wish: Wish{Want: []string{"app"}, Drop: []string{"old"}, CopyOut: true}, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "old/.gone"), "gone\n")
			mustLink(t, filepath.Join(m.home, ".gone"), "dotfiles/old/.gone")
		}},
		{name: "remove stale", kind: KindRemoveStale, wish: wantApp, stays: true, setup: func(t *testing.T, m mixed) {
			mustLink(t, filepath.Join(m.home, ".stale"), "dotfiles/old/.stale")
		}},
		{name: "unfold", kind: KindUnfold, wish: wantApp, stays: true, setup: func(t *testing.T, m mixed) {
			mustWrite(t, filepath.Join(m.repo, "app/.fold/a"), "a\n")
			mustLink(t, filepath.Join(m.home, ".fold"), "dotfiles/app/.fold")
		}},
	}
	for _, row := range rows {
		for _, noSwap := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, no swap %v", row.name, noSwap), func(t *testing.T) {
				base := t.TempDir()
				m := mixed{home: filepath.Join(base, "home"), repo: filepath.Join(base, "home/dotfiles"), state: filepath.Join(base, "state"), wish: row.wish}
				mustWrite(t, filepath.Join(m.repo, "app/.keep"), "keep\n")
				mustWrite(t, filepath.Join(m.repo, "old/.keep"), "keep\n")
				if row.setup != nil {
					row.setup(t, m)
				}
				pre := tree(t, m.home, true)
				rep, backs := forward(t, m, noSwap)
				if !slices.ContainsFunc(rep.Done, func(s Step) bool { return s.Kind == row.kind }) {
					t.Fatalf("the plan has no %s step: %v", row.kind, rep.Done)
				}
				after := tree(t, m.home, true)
				p, err := PlanBack(m.home, m.repo, backs)
				if err != nil {
					t.Fatal(err)
				}
				if row.stays {
					// Only the common link goes back; what the row's step made stays.
					wantSteps(t, p, "remove .keep (a link to app/.keep)")
					mustApply(t, m.home, p, m.state)
					want := maps.Clone(after)
					delete(want, ".keep")
					sameTree(t, tree(t, m.home, true), want)
					return
				}
				if _, err := Apply(m.home, p, Options{State: m.state, Now: now, noSwap: noSwap}); err != nil {
					t.Fatal(err)
				}
				sameTree(t, tree(t, m.home, true), pre)
			})
		}
	}
}

// TestUndoNamesWhatIsNotAsLeft changes one path, or the backups, after the forward run: the undo
// refuses, and names each path that it would have had to change.
func TestUndoNamesWhatIsNotAsLeft(t *testing.T) {
	cases := []struct {
		name   string
		change func(t *testing.T, m mixed, backs []Back)
		want   []string
	}{
		{"a real file where a link was", func(t *testing.T, m mixed, _ []Back) {
			mustWrite(t, filepath.Join(m.home, ".gone"), "new\n")
		}, []string{"/.gone", "now a real file"}},
		{"a link to elsewhere", func(t *testing.T, m mixed, _ []Back) {
			replaceWithLink(t, filepath.Join(m.home, ".keep"), "/nowhere")
		}, []string{"/.keep", "now a link to /nowhere"}},
		{"a folder where a link was", func(t *testing.T, m mixed, _ []Back) {
			mustRemove(t, filepath.Join(m.home, ".same"))
			if err := os.Mkdir(filepath.Join(m.home, ".same"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, []string{"/.same", "a folder is there now"}},
		{"a folder above it linked to the package", func(t *testing.T, m mixed, _ []Back) {
			if err := os.RemoveAll(filepath.Join(m.home, ".d")); err != nil {
				t.Fatal(err)
			}
			mustLink(t, filepath.Join(m.home, ".d"), filepath.Join(m.repo, "app/.d"))
		}, []string{"/.d/x", "a folder above it changed"}},
		{"a package file that is gone", func(t *testing.T, m mixed, _ []Back) {
			mustRemove(t, filepath.Join(m.repo, "app/.mine"))
		}, []string{"/.mine", "its package file", "is gone"}},
		{"a backup that is gone", func(t *testing.T, m mixed, backs []Back) {
			mustRemove(t, backOf(t, backs, ".same").Saved)
		}, []string{"/.same", "its backup is gone"}},
		{"a package backup that is gone", func(t *testing.T, m mixed, backs []Back) {
			mustRemove(t, backOf(t, backs, ".mine").SavedSource)
		}, []string{"/.mine", "its backup is gone"}},
		{"two at once", func(t *testing.T, m mixed, _ []Back) {
			mustWrite(t, filepath.Join(m.home, ".gone"), "new\n")
			mustRemove(t, filepath.Join(m.repo, "app/.mine"))
		}, []string{"/.gone", "now a real file", "/.mine", "is gone"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := backWorldIn(t, t.TempDir())
			_, backs := forward(t, m, false)
			c.change(t, m, backs)
			_, err := PlanBack(m.home, m.repo, backs)
			if !errors.Is(err, ErrNotAsLeft) {
				t.Fatalf("err = %v, want not as left", err)
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err %q has no %q", err, want)
				}
			}
		})
	}
}

// TestUndoOfAStepThatIsNotUndone refuses a step kind that an earlier run never leaves.
func TestUndoOfAStepThatIsNotUndone(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, err := PlanBack(m.home, m.repo, []Back{{Kind: KindGiveBack, Package: "app", Rel: ".keep", Source: filepath.Join(m.repo, "app/.keep"), Target: filepath.Join(m.home, ".keep")}})
	if !errors.Is(err, ErrNotAsLeft) || !strings.Contains(err.Error(), "give back step is not undone") {
		t.Errorf("err = %v", err)
	}
}

// TestUndoOfAReplacedLinkThatLeadsNowhere removes the link, since what it replaced is gone for good.
func TestUndoOfAReplacedLinkThatLeadsNowhere(t *testing.T) {
	base := t.TempDir()
	m := mixedIn(base, false)
	m.wish = Wish{Want: []string{"app"}}
	mustWrite(t, filepath.Join(m.repo, "old/.x"), "old\n")
	mustWrite(t, filepath.Join(m.repo, "app/.x"), "new\n")
	mustLink(t, filepath.Join(m.home, ".x"), "dotfiles/old/.x")
	_, backs := forward(t, m, false)
	mustRemove(t, filepath.Join(m.repo, "old/.x"))
	p, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Dead, []string{".x"}) {
		t.Errorf("dead = %v, want .x", p.Dead)
	}
	wantSteps(t, p, "remove .x (a link to app/.x)")
	mustApply(t, m.home, p, m.state)
	if _, err := os.Lstat(filepath.Join(m.home, ".x")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".x is there: %v", err)
	}
}

// TestUndoOfACopyThatWasEdited: a copy out that was not changed goes back as a link; one that was
// changed is a conflict, answered as a file in the way is.
func TestUndoOfACopyThatWasEdited(t *testing.T) {
	gone := func(m mixed) string { return filepath.Join(m.home, ".gone") }
	for _, c := range []struct {
		name   string
		answer Answer
		fresh  bool // the copy is not edited: no answer is needed
		check  func(t *testing.T, m mixed, rep Report)
	}{
		{name: "unchanged", fresh: true, check: func(t *testing.T, m mixed, _ Report) {
			if tree(t, m.home, false)[".gone"] != "-> dotfiles/old/.gone" {
				t.Errorf(".gone is %q", tree(t, m.home, false)[".gone"])
			}
		}},
		{name: "keep repo", answer: KeepRepo, check: func(t *testing.T, m mixed, rep Report) {
			if got := tree(t, m.home, false)[".gone"]; got != "-> dotfiles/old/.gone" {
				t.Errorf(".gone is %q", got)
			}
			if got := tree(t, rep.Backup, false)["home/.gone"]; got != `-rw-r--r-- "edit\n"` {
				t.Errorf("the edit in the backup is %q", got)
			}
		}},
		{name: "keep mine", answer: KeepMine, check: func(t *testing.T, m mixed, _ Report) {
			if got := tree(t, m.home, false)[".gone"]; got != "-> dotfiles/old/.gone" {
				t.Errorf(".gone is %q", got)
			}
			if got := tree(t, m.repo, false)["old/.gone"]; got != `-rw-r--r-- "edit\n"` {
				t.Errorf("the package has %q", got)
			}
		}},
		{name: "skip", answer: Skip, check: func(t *testing.T, m mixed, _ Report) {
			if got := tree(t, m.home, false)[".gone"]; got != `-rw-r--r-- "edit\n"` {
				t.Errorf(".gone is %q", got)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := backWorldIn(t, t.TempDir())
			m.wish.CopyOut = true
			_, backs := forward(t, m, false)
			if !c.fresh {
				mustWrite(t, gone(m), "edit\n")
			}
			p, err := PlanBack(m.home, m.repo, backs)
			if err != nil {
				t.Fatal(err)
			}
			if c.fresh {
				if len(p.Conflicts) != 0 || !slices.Contains(told(p), "back up and link .gone (a real file)") {
					t.Fatalf("steps %v, conflicts %d", told(p), len(p.Conflicts))
				}
			} else {
				if len(p.Conflicts) != 1 {
					t.Fatalf("conflicts %d, want 1", len(p.Conflicts))
				}
				if got := p.Allowed(0); !slices.Equal(got, []Answer{KeepRepo, KeepMine, Skip}) {
					t.Errorf("allowed = %v", got)
				}
				if p.Ready() {
					t.Error("ready without an answer")
				}
				if err := p.Answer(0, c.answer); err != nil {
					t.Fatal(err)
				}
			}
			rep, err := Apply(m.home, p, Options{State: m.state, Now: now})
			if err != nil {
				t.Fatal(err)
			}
			c.check(t, m, rep)
		})
	}
}

// TestUndoFingerprintFollowsTheBackups: a plan made twice is the same; a backup that changed is
// another plan, since its content goes back with it.
func TestUndoFingerprintFollowsTheBackups(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	p1, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Fingerprint() != p2.Fingerprint() {
		t.Fatal("the same undo has two fingerprints")
	}
	if err := os.WriteFile(backOf(t, backs, ".same").Saved, []byte("changed!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p3, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	if p3.Fingerprint() == p1.Fingerprint() {
		t.Error("a changed backup has the same fingerprint")
	}
}

// TestUndoFailureAnywhereIsUndone fails the undo at each of its points: the forward run is put back.
func TestUndoFailureAnywhereIsUndone(t *testing.T) {
	for _, noSwap := range []bool{false, true} {
		t.Run(fmt.Sprintf("no swap %v", noSwap), func(t *testing.T) {
			boom := errors.New("boom")
			points := map[string]bool{}
			for at := 0; ; at++ {
				m := backWorldIn(t, t.TempDir())
				pre := tree(t, m.home, true)
				_, backs := forward(t, m, noSwap)
				before := tree(t, m.home, true)
				p, err := PlanBack(m.home, m.repo, backs)
				if err != nil {
					t.Fatal(err)
				}
				n, last := 0, ""
				rep, err := Apply(m.home, p, Options{State: m.state, Now: now, noSwap: noSwap, hook: func(what, path string) error {
					if slices.Contains(atUndo, what) || slices.Contains(atClean, what) {
						return nil
					}
					n++
					if n-1 == at {
						last = what + " " + path
						points[what] = true
						return boom
					}
					return nil
				}})
				if err == nil {
					if at < 15 {
						t.Errorf("only %d places to fail", at)
					}
					sameTree(t, tree(t, m.home, true), pre)
					break
				}
				if !errors.Is(err, boom) || !strings.Contains(err.Error(), "everything was put back") || len(rep.Done) != 0 {
					t.Errorf("at %s: err %v, done %v", last, err, rep.Done)
				}
				sameTree(t, tree(t, m.home, true), before)
				if left := tree(t, m.state, false)["journal"]; left != "" {
					t.Errorf("the journal is still there: %s", left)
				}
				if t.Failed() {
					t.Fatalf("after a failure at %s", last)
				}
			}
			for _, what := range []string{"step", "link", "temp", "replace", "swap", "remove", "move away", "backup", "done", "done written"} {
				if !points[what] {
					t.Errorf("never failed at %q", what)
				}
			}
		})
	}
}

// TestKilledUndoHelper is the process that TestAKilledUndoIsCleanedUp kills while it puts back.
func TestKilledUndoHelper(t *testing.T) {
	base := os.Getenv("ANDRE_TEST_UNDO_KILL")
	if base == "" {
		t.Skip("only for TestAKilledUndoIsCleanedUp")
	}
	at, err := strconv.Atoi(os.Getenv("ANDRE_TEST_AT"))
	if err != nil {
		t.Fatal(err)
	}
	m := mixedIn(base, false)
	data, err := os.ReadFile(filepath.Join(base, "backs.json"))
	if err != nil {
		t.Fatal(err)
	}
	var backs []Back
	if err := json.Unmarshal(data, &backs); err != nil {
		t.Fatal(err)
	}
	p, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	_, err = Apply(m.home, p, Options{State: m.state, Now: now, noSwap: os.Getenv("ANDRE_TEST_NOSWAP") == "true", hook: func(what, path string) error {
		if n == at {
			fmt.Printf("killed at %s\n", what)
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
		n++
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
}

// TestAKilledUndoIsCleanedUp kills the undo at each hook point. After CleanUp each path is as the
// forward run left it or as before the undo, and no content is lost; a run that got to its end
// leaves everything as before the forward run.
func TestAKilledUndoIsCleanedUp(t *testing.T) {
	for _, noSwap := range []bool{false, true} {
		t.Run(fmt.Sprintf("no swap %v", noSwap), func(t *testing.T) {
			phases := map[bool]bool{}
			for at := 0; ; at++ {
				base := t.TempDir()
				m := backWorldIn(t, base)
				pre := tree(t, m.home, false)
				_, backs := forward(t, m, noSwap)
				fwd := tree(t, m.home, false)
				data, err := json.Marshal(backs)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(base, "backs.json"), data, 0o600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(os.Args[0], "-test.run=^TestKilledUndoHelper$")
				cmd.Env = append(os.Environ(), "ANDRE_TEST_UNDO_KILL="+base, "ANDRE_TEST_AT="+strconv.Itoa(at), fmt.Sprintf("ANDRE_TEST_NOSWAP=%v", noSwap))
				out, err := cmd.CombinedOutput()
				if err == nil {
					if at < 10 {
						t.Errorf("only %d places to be killed", at)
					}
					if !phases[false] || !phases[true] {
						t.Errorf("killed before the end and after it: %v", phases)
					}
					sameTree(t, tree(t, m.home, false), pre)
					return
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
					t.Fatalf("at %d: %v\n%s", at, err, out)
				}
				done := strings.Contains(string(out), "killed at done written") || strings.Contains(string(out), "killed at clean")
				phases[done] = true
				if !Interrupted(m.state) {
					t.Errorf("at %d: not reported as interrupted", at)
				}
				if _, err := CleanUp(m.home, Options{State: m.state, Repo: m.repo, Now: now}); err != nil {
					t.Fatalf("at %d: clean up: %v", at, err)
				}
				got := tree(t, m.home, false)
				if done {
					sameTree(t, got, pre)
				} else {
					// Each path is as the forward run left it or as before the undo.
					for path := range got {
						if got[path] != fwd[path] && got[path] != pre[path] {
							t.Errorf("after the clean-up %s is %q, want %q or %q", path, got[path], fwd[path], pre[path])
						}
					}
					all := strings.Join(slices.Collect(maps.Values(tree(t, base, false))), "\n")
					for _, text := range []string{`"mine\n"`, `"repo\n"`, `"same\n"`, `"live\n"`, `"keep\n"`, `"gone\n"`} {
						if !strings.Contains(all, text) {
							t.Errorf("%s is gone", text)
						}
					}
					// The same undo again ends where the first one would have.
					plan, err := PlanBack(m.home, m.repo, backs)
					if err != nil {
						t.Fatalf("at %d: the undo cannot run again: %v", at, err)
					}
					if _, err := Apply(m.home, plan, Options{State: m.state, Now: now.Add(time.Hour), noSwap: noSwap}); err != nil {
						t.Fatalf("at %d: the undo again: %v", at, err)
					}
					sameTree(t, tree(t, m.home, false), pre)
				}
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

// TestUndoRefusesWhatItCannotTell: a replaced link whose text is not known, and a path that is not
// in the home the undo is for.
func TestUndoRefusesWhatItCannotTell(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	noText := backOf(t, backs, ".same")
	noText.Kind, noText.WasLink = KindReplace, ""
	if _, err := PlanBack(m.home, m.repo, []Back{noText}); !errors.Is(err, ErrNotAsLeft) || !strings.Contains(err.Error(), "not known") {
		t.Errorf("no link text: err = %v", err)
	}
	elsewhere := backOf(t, backs, ".same")
	elsewhere.Target = filepath.Join(t.TempDir(), ".same")
	if _, err := PlanBack(m.home, m.repo, []Back{elsewhere}); err == nil || errors.Is(err, ErrNotAsLeft) || !strings.Contains(err.Error(), "another home or repo") {
		t.Errorf("another home: err = %v", err)
	}
}

// TestUndoRefusesAChangedBackup: a backup that changed after the plan stops the undo before any change.
func TestUndoRefusesAChangedBackup(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	p, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	before := tree(t, m.home, true)
	if err := os.WriteFile(backOf(t, backs, ".same").Saved, []byte("changed!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Apply(m.home, p, Options{State: m.state, Now: now})
	if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("err = %v", err)
	}
	sameTree(t, tree(t, m.home, true), before)
}

// TestUndoGiveBackPutsTheCopyFirst: the home gets its copy of the package's file before the package's
// file is replaced, so the content is never only in a backup.
func TestUndoGiveBackPutsTheCopyFirst(t *testing.T) {
	for _, noSwap := range []bool{false, true} {
		t.Run(fmt.Sprintf("no swap %v", noSwap), func(t *testing.T) {
			m := backWorldIn(t, t.TempDir())
			_, backs := forward(t, m, noSwap)
			p, err := PlanBack(m.home, m.repo, backs)
			if err != nil {
				t.Fatal(err)
			}
			pkgFile := filepath.Join(m.repo, "app/.mine")
			replaced, copyFirst := false, false
			_, err = Apply(m.home, p, Options{State: m.state, Now: now, noSwap: noSwap, hook: func(what, path string) error {
				if what == "replace" && path == pkgFile {
					replaced = true
					copyFirst = tree(t, m.home, false)[".mine"] == `-rwxr-xr-x "mine\n"`
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			if !replaced || !copyFirst {
				t.Errorf("the package file replaced: %v, the home copy there before it: %v", replaced, copyFirst)
			}
		})
	}
}

// An undo that ran already, or in part, needs nothing where the path is as it was before.
func TestUndoOfWhatIsBackAlreadyNeedsNothing(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	plan, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) < 4 {
		t.Fatalf("only %d steps: the test needs more", len(plan.Steps))
	}
	if _, err := Apply(m.home, plan, Options{State: m.state, Now: now}); err != nil {
		t.Fatal(err)
	}
	again, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Empty() {
		t.Errorf("a second undo has steps: %+v", again.Steps)
	}
}

// undone plans and applies the undo of backs.
func undone(t *testing.T, m mixed, backs []Back) *Plan {
	t.Helper()
	plan, err := PlanBack(m.home, m.repo, backs)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Ready() {
		t.Fatalf("the undo asks something: %+v", plan.Conflicts[0].File)
	}
	if _, err := Apply(m.home, plan, Options{State: m.state, Now: now}); err != nil {
		t.Fatal(err)
	}
	return plan
}

func textAt(t *testing.T, path string) string {
	t.Helper()
	if to, err := os.Readlink(path); err == nil {
		return "-> " + to
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A link that leads to our file by way of a link of the user, or that another package made, is not
// the one we made.
func TestUndoLeavesALinkThatIsNotOurs(t *testing.T) {
	for _, rel := range []string{".keep", ".theirs", ".mine"} {
		t.Run("the user's "+rel, func(t *testing.T) {
			m := backWorldIn(t, t.TempDir())
			_, backs := forward(t, m, false)
			mustLink(t, filepath.Join(m.home, "mylink"), "dotfiles/app/"+rel)
			replaceWithLink(t, filepath.Join(m.home, rel), "mylink")
			if _, err := PlanBack(m.home, m.repo, []Back{backOf(t, backs, rel)}); !errors.Is(err, ErrNotAsLeft) {
				t.Errorf("err = %v, want not as left", err)
			}
		})
	}
	t.Run("another package's", func(t *testing.T) {
		m := backWorldIn(t, t.TempDir())
		_, backs := forward(t, m, false)
		mustLink(t, filepath.Join(m.repo, "other/.keep"), "../app/.keep")
		replaceWithLink(t, filepath.Join(m.home, ".keep"), "dotfiles/other/.keep")
		if _, err := PlanBack(m.home, m.repo, []Back{backOf(t, backs, ".keep")}); !errors.Is(err, ErrNotAsLeft) {
			t.Errorf("err = %v, want not as left", err)
		}
	})
}

// A file that is missing is not one that is back.
func TestUndoDoesNotTakeAMissingFileForOneThatIsBack(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	mustRemove(t, filepath.Join(m.home, ".mine"))
	pkg := filepath.Join(m.repo, "app/.mine") // as it was, also its mode
	mustRemove(t, pkg)
	if err := os.Link(backOf(t, backs, ".mine").SavedSource, pkg); err != nil {
		t.Fatal(err)
	}
	theirs := backOf(t, backs, ".theirs")
	mustRemove(t, filepath.Join(m.home, ".theirs"))
	mustRemove(t, theirs.Saved)
	for _, k := range []Back{backOf(t, backs, ".mine"), theirs} {
		if plan, err := PlanBack(m.home, m.repo, []Back{k}); !errors.Is(err, ErrNotAsLeft) {
			t.Errorf("%s: plan %+v, err %v, want not as left", k.Rel, plan, err)
		}
	}
}

// The repo has its own text again, so the user's is only in the backup: that is what comes back.
func TestUndoOfAKeepMineThatGitReverted(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	k := backOf(t, backs, ".mine")
	data, err := os.ReadFile(k.SavedSource)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(k.Source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	undone(t, m, []Back{k})
	if home, pkg := textAt(t, k.Target), textAt(t, k.Source); home != "mine\n" || pkg != "repo\n" {
		t.Errorf("home %q, package %q", home, pkg)
	}
	if plan := undone(t, m, []Back{k}); !plan.Empty() { // the mode of the package's file is another one
		t.Errorf("a second undo has steps: %+v", plan.Steps)
	}
}

// The folder of the path became a link to another place: the file there is not the one that was linked.
func TestUndoBehindAFolderThatIsALinkNow(t *testing.T) {
	for _, reverted := range []bool{false, true} {
		m := backWorldIn(t, t.TempDir())
		mustWrite(t, filepath.Join(m.repo, "app/.d/.mine"), "repo\n")
		mustWrite(t, filepath.Join(m.home, ".d/.mine"), "mine\n")
		plan := m.plan(t)
		for i, c := range plan.Conflicts {
			if c.File.Rel == ".d/.mine" {
				if err := plan.Answer(i, KeepMine); err != nil {
					t.Fatal(err)
				}
			}
		}
		rep, err := Apply(m.home, plan, Options{State: m.state, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		k := backOf(t, backsOf(rep), ".d/.mine")
		if reverted {
			mustRemove(t, k.Source)
			mustWrite(t, k.Source, "repo\n")
		}
		if err := os.Rename(filepath.Join(m.home, ".d"), filepath.Join(m.home, "was.d")); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(m.home, "other/.mine"), "unrelated\n")
		mustLink(t, filepath.Join(m.home, ".d"), "other")
		if plan, err := PlanBack(m.home, m.repo, []Back{k}); !errors.Is(err, ErrNotAsLeft) {
			t.Errorf("reverted %v: plan %+v, err %v, want not as left", reverted, plan, err)
		}
	}
}

// A program that saved a real file over the link: it stays, and the package gets its own back.
func TestUndoOfAKeepMineWithARealFileInTheHome(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	k := backOf(t, backs, ".mine")
	mustRemove(t, k.Target)
	mustWrite(t, k.Target, "newer\n")
	undone(t, m, []Back{k})
	if home, pkg := textAt(t, k.Target), textAt(t, k.Source); home != "newer\n" || pkg != "repo\n" {
		t.Errorf("home %q, package %q", home, pkg)
	}
}

func TestUndoOfADeadLinkCanRunAgain(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	k := backOf(t, backs, ".keep")
	k.Kind, k.WasLink = KindReplace, "dotfiles/nowhere/.keep"
	if plan := undone(t, m, []Back{k}); len(plan.Dead) != 1 {
		t.Errorf("dead %q", plan.Dead)
	}
	if plan := undone(t, m, []Back{k}); !plan.Empty() {
		t.Errorf("a second undo has steps: %+v", plan.Steps)
	}
}

// A package file that is a link itself: its copy out is a link to the same folder, or a copy of the file.
func TestUndoOfACopyOutOfALink(t *testing.T) {
	m := mixedIn(t.TempDir(), true)
	m.wish = Wish{Drop: []string{"old"}, CopyOut: true}
	mustWrite(t, filepath.Join(m.repo, "old/.real"), "real\n")
	mustLink(t, filepath.Join(m.repo, "old/.tofile"), ".real")
	mustLink(t, filepath.Join(m.repo, "old/.todir"), "/usr")
	for _, rel := range []string{".real", ".tofile", ".todir"} {
		mustLink(t, filepath.Join(m.home, rel), "dotfiles/old/"+rel)
	}
	pre := tree(t, m.home, false)
	_, backs := forward(t, m, false)
	if got := textAt(t, filepath.Join(m.home, ".todir")); got != "-> /usr" {
		t.Fatalf(".todir is %q", got)
	}
	undone(t, m, backs)
	sameTree(t, tree(t, m.home, false), pre)
}

// The user's own link to a folder, which made room for a file of the package.
func TestUndoPutsALinkToAFolderBack(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	if err := os.Mkdir(filepath.Join(m.home, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	replaceWithLink(t, filepath.Join(m.home, ".theirs"), "data")
	_, backs := forward(t, m, false)
	undone(t, m, []Back{backOf(t, backs, ".theirs")})
	if got := textAt(t, filepath.Join(m.home, ".theirs")); got != "-> data" {
		t.Errorf(".theirs is %q", got)
	}
}

// A step that made a folder is refused for what it is, and a folder made for a link stays.
func TestUndoAndFolders(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, err := PlanBack(m.home, m.repo, []Back{{Kind: KindReplace, Package: "app", Rel: ".f", Target: filepath.Join(m.home, ".f")}})
	if !errors.Is(err, ErrNotAsLeft) || !strings.Contains(err.Error(), "a folder is there now") {
		t.Errorf("err = %v", err)
	}
	mustWrite(t, filepath.Join(m.repo, "app/.new/a/b"), "b\n")
	_, backs := forward(t, m, false)
	undone(t, m, []Back{backOf(t, backs, ".new/a/b")})
	if left, err := os.ReadDir(filepath.Join(m.home, ".new/a")); err != nil || len(left) != 0 {
		t.Errorf("%v, %v: want the empty folder", left, err)
	}
}

// The review of an undo says where a link goes back to, not only where it leads now.
func TestUndoOfAReplacedLinkSaysWhereItGoes(t *testing.T) {
	m := backWorldIn(t, t.TempDir())
	_, backs := forward(t, m, false)
	k := backOf(t, backs, ".keep")
	k.Kind, k.WasLink = KindReplace, "dotfiles/old/.keep"
	mustWrite(t, filepath.Join(m.repo, "old/.keep"), "old\n")
	plan, err := PlanBack(m.home, m.repo, []Back{k})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Steps) != 1 || plan.Steps[0].Was != "a link to app/.keep" || plan.Steps[0].Back != "old/.keep" {
		t.Errorf("steps %+v", plan.Steps)
	}
}
