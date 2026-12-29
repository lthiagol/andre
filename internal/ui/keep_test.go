package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/app"
)

// replacement is a file of a package that a program wrote over andre's link.
type replacement struct{ pkg, rel, text string }

const btopConf = ".config/btop/btop.conf"

// secretText is a private key, which the importer says may be a secret by its content.
const secretText = "-----BEGIN OPENSSH PRIVATE KEY-----\nfake, for tests only\n-----END OPENSSH PRIVATE KEY-----\n"

// replaced makes the replacements before the TUI reads the world. The package is unstowed and
// stowed again first, so that the activity log says andre left the link.
func replaced(t *testing.T, list ...replacement) func(*fake, world.World) {
	return func(f *fake, w world.World) {
		ctx := context.Background()
		done := map[string]bool{}
		for _, x := range list {
			if done[x.pkg] {
				continue
			}
			done[x.pkg] = true
			for _, step := range []func(*app.Snapshot) (*app.Change, error){
				func(s *app.Snapshot) (*app.Change, error) { return f.App.Unstow(s, false, x.pkg) },
				func(s *app.Snapshot) (*app.Change, error) { return f.App.Stow(s, x.pkg) },
			} {
				s, err := f.App.Load(ctx)
				if err != nil {
					t.Fatal(err)
				}
				c, err := step(s)
				if err == nil {
					_, err = f.App.Apply(c, nil)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		home := w.Home(world.Workbench)
		for _, x := range list {
			file := filepath.Join(home, x.rel)
			if err := os.WriteFile(file+".new", []byte(x.text), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(file+".new", file); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// keepPaths are the home file and the repo file of btop's config.
func keepPaths(r *rig) (home, repo string) {
	return filepath.Join(r.w.Home(world.Workbench), btopConf), filepath.Join(r.w.Repo(world.Workbench), "btop", btopConf)
}

// sameFile says whether the link at home leads to the file in the repo.
func sameFile(t *testing.T, home, repo string) bool {
	t.Helper()
	fi, err := os.Lstat(home)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return false
	}
	a, errA := os.Stat(home)
	b, errB := os.Stat(repo)
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	return os.SameFile(a, b)
}

func TestAReplacedFileIsItsOwnProblem(t *testing.T) {
	r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
	r.shows("NEEDS YOU 1", "✗ btop  changed", "~/.config/btop/btop.conf: a program replaced the link with its own file", "enter keep")
	r.shows(" Keep ").hides("andre keep", "andre stow")
	r.press("enter").shows("KEEP ~/.CONFIG/BTOP/BTOP.CONF", "keep mine", "enter apply")
}

// TestTheSelectedReplacedFileShowsBothSides: the selected file says what each side holds, and the review
// shows the lines: the repo's on the left, the one of the home on the right.
func TestTheSelectedReplacedFileShowsBothSides(t *testing.T) {
	r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
	r.shows("repo      1 line, 21 bytes", "here      1 line, 10 bytes")
	r.press("enter").shows("DIFF", "here   theme = 2", "repo   color_theme")
}

func TestKeepTakesTheUsersFileAndLinksItAgain(t *testing.T) {
	r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
	home, repo := keepPaths(r)
	r.press("enter").shows("keep mine")
	r.press("enter")
	if got := r.be.called(); got != "keep ~/.config/btop/btop.conf; apply "+btopConf+"=keep mine" {
		t.Errorf("called %q", got)
	}
	if data, err := os.ReadFile(repo); err != nil || string(data) != "theme = 2\n" {
		t.Errorf("the repo has %q, %v", data, err)
	}
	if !sameFile(t, home, repo) {
		t.Error("the home file is not a link to the repo")
	}
	r.shows("Linked 1 file.")
	r.settle().press("s").shows("Nothing to change")
}

func TestKeepRepoKeepsTheReposVersion(t *testing.T) {
	r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
	home, repo := keepPaths(r)
	before, _ := os.ReadFile(repo)
	r.press("enter", "r").shows("keep repo")
	r.press("enter")
	if got := r.be.called(); !strings.Contains(got, "keep ~/"+btopConf) || !strings.HasSuffix(got, "; apply "+btopConf+"=keep repo") {
		t.Errorf("called %q", got)
	}
	if data, _ := os.ReadFile(repo); string(data) != string(before) {
		t.Errorf("the repo has %q, want %q", data, before)
	}
	if !sameFile(t, home, repo) {
		t.Error("the home file is not a link to the repo")
	}
}

// TestPlanAgainKeepsTheAnswer: the file changes again under the review. The next review has the answer
// that the user gave, and not the one that keep starts with.
func TestPlanAgainKeepsTheAnswer(t *testing.T) {
	for key, want := range map[string]string{"r": "keep repo", "": "keep mine"} {
		r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
		home, _ := keepPaths(r)
		r.press("enter")
		if key != "" {
			r.press(key)
		}
		if err := os.WriteFile(home, []byte("theme = 33\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r.press("enter").shows("THE PLAN IS OUT OF DATE")
		r.press("enter").shows("enter apply")
		r.press("enter")
		if got := r.be.called(); !strings.HasSuffix(got, "apply "+btopConf+"="+want) {
			t.Errorf("key %q: called %q, want it to end with %s", key, got, want)
		}
	}
}

// TestKeepIsOnEnterAndOnItsButton: the key and the button open the same review, of the same file.
func TestKeepIsOnEnterAndOnItsButton(t *testing.T) {
	for _, click := range []bool{false, true} {
		r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
		if click {
			r.click(" Keep  ")
		} else {
			r.press("enter")
		}
		r.shows("KEEP ~/.CONFIG/BTOP/BTOP.CONF", "keep mine")
		if got := r.be.called(); got != "keep ~/.config/btop/btop.conf" {
			t.Errorf("click %v: called %q", click, got)
		}
	}
}

// TestKeepAsksAboutASecret: the file may be a secret, so keep mine is not answered for it.
func TestKeepAsksAboutASecret(t *testing.T) {
	r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, secretText})).settle()
	home, repo := keepPaths(r)
	r.press("enter").shows("may be a secret", "no answer yet")
	r.press("enter")
	if got := r.be.called(); strings.Contains(got, "apply") {
		t.Errorf("enter applied with a secret unanswered: %q", got)
	}
	r.press("m").shows("THIS MAY BE A SECRET")
	r.press("y").shows("keep mine")
	r.press("enter")
	if data, _ := os.ReadFile(repo); string(data) != secretText {
		t.Errorf("the repo has %q", data)
	}
	if !sameFile(t, home, repo) {
		t.Error("the home file is not a link to the repo")
	}
}

func TestEscChangesNothing(t *testing.T) {
	r := newRig(t, "synced", 120, 40, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
	home, repo := keepPaths(r)
	before, _ := os.ReadFile(repo)
	r.press("enter").shows("KEEP ~/.CONFIG/BTOP").press("esc").shows("THIS MACHINE", "changed  ~/.config/btop/btop.conf")
	if got := r.be.called(); strings.Contains(got, "apply") {
		t.Errorf("called %q", got)
	}
	if data, _ := os.ReadFile(home); string(data) != "theme = 2\n" || sameFile(t, home, repo) {
		t.Errorf("the home file is %q", data)
	}
	if data, _ := os.ReadFile(repo); string(data) != string(before) {
		t.Errorf("the repo has %q", data)
	}
}

// TestKeepFitsSmallWindows: the row, the review and its answer fit 80x24 and 60x20.
func TestKeepFitsSmallWindows(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {60, 20}} {
		r := newRig(t, "synced", size[0], size[1], replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
		r.shows("NEEDS YOU 1", "btop")
		r.press("enter")
		if size[0] < narrowW { // one column: the first enter opens the selected one
			r.shows("keep").press("enter")
		}
		r.shows("keep mine", "enter apply")
	}
}

// TestEveryReplacedFileIsARow: each file has its own row, and Stow all asks about each as a conflict.
func TestEveryReplacedFileIsARow(t *testing.T) {
	r := newRig(t, "synced", 120, 40, replaced(t,
		replacement{"btop", btopConf, "theme = 2\n"},
		replacement{"bash", ".bashrc", "alias x=y\n"},
	)).settle()
	r.shows("NEEDS YOU 2", "changed  ~/.config/btop/btop.conf", "changed  ~/.bashrc")
	r.press("s").shows("2 conflicts to answer")
}
