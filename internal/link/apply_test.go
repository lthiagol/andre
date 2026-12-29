package link

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

const stamp = "2026-01-02T03-04-05"

// tree lists everything under root by relative path: kind, mode and, for a file, mtime and
// bytes or, for a link, where it leads. Paths in skip are left out with all they hold.
func tree(t *testing.T, root string, mtimes bool, skip ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if slices.Contains(skip, rel) {
			return filepath.SkipDir
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			out[rel] = "-> " + to
			return err
		case fi.Mode().IsRegular():
			data, err := os.ReadFile(path)
			out[rel] = fmt.Sprintf("%v %q", fi.Mode(), data)
			if mtimes {
				out[rel] += fmt.Sprint(" ", fi.ModTime().UnixNano())
			}
			return err
		}
		out[rel] = fi.Mode().String()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, got, want map[string]string) {
	t.Helper()
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if got[k] != want[k] {
			t.Errorf("%s is %q, want %q", k, got[k], want[k])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[k]; !ok {
			t.Errorf("%s is there (%s), want nothing", k, got[k])
		}
	}
}

func mustApply(t *testing.T, home string, p *Plan, state string) Report {
	t.Helper()
	rep, err := Apply(home, p, Options{State: state, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func answerAll(t *testing.T, p *Plan, a Answer) {
	t.Helper()
	for i := range p.Conflicts {
		if err := p.Answer(i, a); err != nil {
			t.Fatal(err)
		}
	}
}

func TestApplyLinksAnEmptyHome(t *testing.T) {
	synced, _ := buildWorld(t, "synced")
	_, repo := buildWorld(t, "synced")
	home := filepath.Join(filepath.Dir(repo), "..", "fresh") // beside the machine's home
	mustMkdirAll(t, home)
	p := planFor(t, home, repo, Wish{Want: workbench})
	var seen []string
	state := t.TempDir()
	rep, err := Apply(home, p, Options{State: state, Now: now, OnStep: func(done, total int, s Step) {
		seen = append(seen, fmt.Sprintf("%d/%d %s", done, total, s.Rel))
	}})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Backup != "" || len(rep.Done) != len(p.Steps) || len(seen) != len(p.Steps) || seen[0] != fmt.Sprintf("1/%d .aerospace.toml", len(p.Steps)) {
		t.Errorf("report %+v, steps seen %v", rep, seen)
	}
	if _, err := os.Lstat(filepath.Join(state, "backup")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a backup folder was made for nothing: %v", err)
	}
	// Every link of the synced machine, one folder further from the repo.
	want := map[string]string{}
	for rel, what := range tree(t, synced, false, "dotfiles", "old-dotfiles") {
		if to, ok := strings.CutPrefix(what, "-> "); ok {
			want[rel] = "-> " + strings.Replace(to, "dotfiles/", "../workbench/dotfiles/", 1)
		}
	}
	got := tree(t, home, false)
	for rel, what := range got {
		if strings.HasPrefix(what, "d") {
			mode := "drwxr-xr-x"
			if rel == ".ssh" {
				mode = "drwx------"
			}
			if what != mode {
				t.Errorf("folder %s is %s, want %s", rel, what, mode)
			}
			delete(got, rel)
		}
	}
	sameTree(t, got, want)
}

func TestApplyConflictAnswers(t *testing.T) {
	const mine = `"font-family = OpenMono\nfont-size = 18\n"`
	const ghostty = ".config/ghostty/config"
	for _, a := range []Answer{KeepRepo, KeepMine, Skip} {
		t.Run(a.String(), func(t *testing.T) {
			home, repo := buildWorld(t, "conflict")
			if err := os.Chmod(filepath.Join(home, ghostty), 0o600); err != nil {
				t.Fatal(err)
			}
			before := tree(t, home, true)
			state := t.TempDir()
			p := planFor(t, home, repo, Wish{Want: workbench})
			if _, err := Apply(home, p, Options{State: state, Now: now}); err == nil {
				t.Fatal("a plan with an open conflict ran")
			}
			sameTree(t, tree(t, home, true), before)

			answerAll(t, p, a)
			rep := mustApply(t, home, p, state)
			backup := filepath.Join(state, "backup", stamp)
			if rep.Backup != backup {
				t.Errorf("backup = %q, want %q", rep.Backup, backup)
			}
			pkgFile := "dotfiles/ghostty/" + ghostty
			want := maps.Clone(before)
			want[".gitconfig"] = "-> dotfiles/git/.gitconfig"
			want[".config/nvim/lua/plugins/lsp.lua"] = "-> ../../../../dotfiles/nvim/.config/nvim/lua/plugins/lsp.lua"
			saved := map[string]string{
				".": "drwx------", "home": "drwx------", "home/.gitconfig": before[".gitconfig"],
			}
			if a != Skip {
				want[ghostty] = "-> ../../dotfiles/ghostty/.config/ghostty/config"
				saved["home/.config"], saved["home/.config/ghostty"] = "drwx------", "drwx------"
				saved["home/"+ghostty] = before[ghostty]
			}
			if a == KeepMine {
				want[pkgFile] = before[ghostty]
				if !strings.HasPrefix(want[pkgFile], "-rw------- "+mine) {
					t.Fatalf("the live file is %s", want[pkgFile])
				}
				for _, dir := range []string{"repo", "repo/ghostty", "repo/ghostty/.config", "repo/ghostty/.config/ghostty"} {
					saved[dir] = "drwx------"
				}
				saved["repo/ghostty/"+ghostty] = before[pkgFile]
			}
			sameTree(t, tree(t, home, true), want)
			sameTree(t, tree(t, backup, true), saved)
			if skipped := len(rep.Skipped); skipped != map[bool]int{true: 1}[a == Skip] {
				t.Errorf("%d skipped", skipped)
			}
			if a != Skip {
				if p := planFor(t, home, repo, Wish{Want: workbench}); !p.Empty() {
					t.Errorf("still to do: %v", told(p))
				}
			}
		})
	}
}

func TestApplyUnfoldsAndRemovesStale(t *testing.T) {
	synced, _ := buildWorld(t, "synced")
	home, repo := buildWorld(t, "links")
	p := planFor(t, home, repo, Wish{Want: workbench})
	vimrc := tree(t, home, true, "dotfiles")[".vimrc"]
	repoBefore := tree(t, repo, true)
	mustApply(t, home, p, t.TempDir())
	want := tree(t, synced, false, "dotfiles", "old-dotfiles")
	want[".vimrc"] = vimrc
	sameTree(t, tree(t, home, false, "dotfiles", "old-dotfiles"), want)
	sameTree(t, tree(t, repo, true), repoBefore)
}

func TestApplyAnotherProfile(t *testing.T) {
	home, repo := buildWorld(t, "synced")
	want := tree(t, home, true)
	p := planFor(t, home, repo, Wish{
		Want: []string{"bash", "git", "ssh", "nvim", "starship-lite", "tmux"},
		Drop: []string{"starship", "ghostty", "aerospace"},
	})
	wantSteps(t, p,
		"remove .aerospace.toml (a link to aerospace/.aerospace.toml)",
		"remove .config/ghostty/config (a link to ghostty/.config/ghostty/config)",
		"remove .config/ghostty/themes/night (a link to ghostty/.config/ghostty/themes/night)",
		"replace .config/starship.toml (a link to starship/.config/starship.toml)",
		"link .tmux.conf (missing)")
	mustApply(t, home, p, t.TempDir())
	delete(want, ".aerospace.toml")
	delete(want, ".config/ghostty/config")
	delete(want, ".config/ghostty/themes/night") // the emptied folders stay
	want[".config/starship.toml"] = "-> ../dotfiles/starship-lite/.config/starship.toml"
	want[".tmux.conf"] = "-> dotfiles/tmux/.tmux.conf"
	sameTree(t, tree(t, home, true), want)
}

func TestApplyCopyOut(t *testing.T) {
	home, repo := buildWorld(t, "links")
	if err := os.Chmod(filepath.Join(repo, "bash/.profile"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := tree(t, home, true)
	p := planFor(t, home, repo, Wish{Drop: []string{"nvim", "bash"}, CopyOut: true})
	mustApply(t, home, p, t.TempDir())
	for _, rel := range []string{".bashrc", ".profile"} {
		want[rel] = want["dotfiles/bash/"+rel]
	}
	for rel, what := range maps.Clone(want) {
		if in, ok := strings.CutPrefix(rel, "dotfiles/nvim/"); ok && in != ".config" {
			want[in] = what
		}
	}
	sameTree(t, tree(t, home, true), want)
}

func TestCopyOutOfAPackageLink(t *testing.T) {
	f := newFixture(t)
	mustMkdirAll(t, filepath.Join(f.pkg, ".config/app/sub"))
	mustLink(t, filepath.Join(f.pkg, ".config/app/subalias"), "sub")
	mustApply(t, f.home, planFor(t, f.home, f.root, Wish{Want: []string{"app"}}), t.TempDir())
	mustApply(t, f.home, planFor(t, f.home, f.root, Wish{Drop: []string{"app"}, CopyOut: true}), t.TempDir())
	got := tree(t, filepath.Join(f.home, ".config/app"), false)
	sameTree(t, got, map[string]string{
		".": "drwxr-xr-x", "rc": `-rw-r--r-- "one\n"`, "alias": `-rw-r--r-- "one\n"`,
		"subalias": "-> " + filepath.Join(f.pkg, ".config/app/sub"),
	})
}

// TestAFolderLinkMakesRoomForOthers: a linked folder or a stale link that this plan takes away
// is not in the way of the other wanted files under it.
func TestAFolderLinkMakesRoomForOthers(t *testing.T) {
	cases := []struct {
		name, link string
		wish       Wish
		steps      []string
		app        map[string]string // what is in .config/app afterwards
	}{
		{"shared by two wanted packages", "app/.config/app", Wish{Want: []string{"app", "more"}},
			[]string{"unfold .config/app (a link to app/.config/app)"},
			map[string]string{"rc": "app", "alias": "app", "extra": "more"}},
		{"of a dropped package", "app/.config/app", Wish{Want: []string{"more"}, Drop: []string{"app"}},
			[]string{"replace .config/app (a link to app/.config/app)"},
			map[string]string{"extra": "more"}},
		{"stale", "gone/.config/app", Wish{Want: []string{"more"}},
			[]string{"replace .config/app (a link to gone/.config/app)"},
			map[string]string{"extra": "more"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			mustWrite(t, filepath.Join(f.root, "more/.config/app/extra"), "extra\n")
			mustLink(t, filepath.Join(f.home, ".config/app"), "../../dotfiles/"+c.link)
			p := planFor(t, f.home, f.root, c.wish)
			wantSteps(t, p, c.steps...)
			if len(p.Conflicts) != 0 {
				t.Fatalf("conflicts: %+v", p.Conflicts)
			}
			mustApply(t, f.home, p, t.TempDir())
			want := map[string]string{".": "drwxr-xr-x"}
			for name, pkg := range c.app {
				want[name] = "-> ../../../dotfiles/" + pkg + "/.config/app/" + name
			}
			sameTree(t, tree(t, filepath.Join(f.home, ".config/app"), false), want)
		})
	}
}

func TestLinksWhenTheHomeIsReachedThroughALink(t *testing.T) {
	f := newFixture(t)
	real := filepath.Join(f.base, "disk/users/me")
	mustMkdirAll(t, real)
	if err := os.Remove(f.home); err != nil {
		t.Fatal(err)
	}
	mustLink(t, f.home, real)
	mustApply(t, f.home, planFor(t, f.home, f.root, Wish{Want: []string{"app"}}), t.TempDir())
	if got, want := tree(t, real, false)[".config/app/rc"], "-> ../../../../../dotfiles/app/.config/app/rc"; got != want {
		t.Errorf("rc is %q, want %q", got, want)
	}
}

// mixed is a home where one plan needs every kind of step.
type mixed struct {
	home, repo, state string
	wish              Wish
}

// mixedIn says where a mixed home in base has its parts.
func mixedIn(base string, copyOut bool) mixed {
	return mixed{
		home: filepath.Join(base, "home"), repo: filepath.Join(base, "home/dotfiles"), state: filepath.Join(base, "state"),
		wish: Wish{Want: []string{"app", "keys", "new"}, Drop: []string{"old", "oldfold"}, CopyOut: copyOut},
	}
}

func newMixed(t *testing.T, copyOut bool) mixed {
	t.Helper()
	m := mixedIn(t.TempDir(), copyOut)
	for rel, text := range map[string]string{
		"app/.fold/a": "a\n", "app/.fold/sub/b": "b\n", "app/.same": "same\n", "app/.mine": "repo\n",
		"app/.theirs": "repo\n", "app/.foreign": "repo\n", "keys/.ssh/deep/config": "ssh\n",
		"new/.shared": "new\n", "old/.shared": "old\n", "old/.gone": "gone\n", "oldfold/.oldfold/x/y": "y\n",
	} {
		mustWrite(t, filepath.Join(m.repo, rel), text)
	}
	mustLink(t, filepath.Join(m.home, ".fold"), "dotfiles/app/.fold")
	mustLink(t, filepath.Join(m.home, ".oldfold"), "dotfiles/oldfold/.oldfold")
	mustLink(t, filepath.Join(m.home, ".shared"), filepath.Join(m.repo, "old/.shared")) // absolute, to restore as such
	mustLink(t, filepath.Join(m.home, ".gone"), "dotfiles/old/.gone")
	mustLink(t, filepath.Join(m.home, ".stale"), "dotfiles/old/.stale")
	mustLink(t, filepath.Join(m.home, ".foreign"), "/nowhere/else")
	mustWrite(t, filepath.Join(m.home, ".same"), "same\n")
	mustWrite(t, filepath.Join(m.home, ".mine"), "mine\n")
	mustWrite(t, filepath.Join(m.home, ".theirs"), "live\n")
	for i, rel := range []string{".same", ".mine", ".theirs", "dotfiles/app/.mine"} {
		path := filepath.Join(m.home, rel)
		if err := os.Chmod(path, []fs.FileMode{0o600, 0o755, 0o444, 0o640}[i]); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now.Add(time.Duration(i)*time.Hour+7)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func (m mixed) plan(t *testing.T) *Plan {
	t.Helper()
	p := planFor(t, m.home, m.repo, m.wish)
	for i, c := range p.Conflicts {
		a := KeepRepo
		if c.File.Rel == ".mine" {
			a = KeepMine
		}
		if err := p.Answer(i, a); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestApplyMixedPlan(t *testing.T) {
	m := newMixed(t, false)
	want := tree(t, m.home, true)
	rep := mustApply(t, m.home, m.plan(t), m.state)
	kinds := map[Kind]bool{}
	for _, s := range rep.Done {
		kinds[s.Kind] = true
	}
	if len(kinds) != 7 { // all but copy out
		t.Errorf("kinds run: %v, want 7", kinds)
	}
	want["dotfiles/app/.mine"] = want[".mine"]
	for _, rel := range []string{".gone", ".stale", ".oldfold"} {
		delete(want, rel)
	}
	for _, rel := range []string{".same", ".mine", ".theirs", ".foreign"} {
		want[rel] = "-> dotfiles/app/" + rel
	}
	want[".shared"] = "-> dotfiles/new/.shared"
	want[".fold"], want[".fold/sub"] = "drwxr-xr-x", "drwxr-xr-x"
	want[".fold/a"], want[".fold/sub/b"] = "-> ../dotfiles/app/.fold/a", "-> ../../dotfiles/app/.fold/sub/b"
	want[".ssh"], want[".ssh/deep"] = "drwx------", "drwxr-xr-x"
	want[".ssh/deep/config"] = "-> ../../dotfiles/keys/.ssh/deep/config"
	sameTree(t, tree(t, m.home, true), want)
	if got := tree(t, rep.Backup, false)["home/.foreign"]; got != "-> /nowhere/else" {
		t.Errorf("the foreign link in the backup is %q", got)
	}
}

// atUndo are the hook points of an undo, atClean the ones after the last step.
var atUndo, atClean = []string{"undo", "undo link", "undo look", "swap back"}, []string{"clean"}

// TestFailureAnywhereIsUndone fails at the first change, then at the second, and so on.
func TestFailureAnywhereIsUndone(t *testing.T) {
	for _, c := range []struct {
		name            string
		copyOut, noSwap bool
	}{{"swap", false, false}, {"swap, copy out", true, false}, {"no swap", false, true}, {"no swap, copy out", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			boom := errors.New("boom")
			points := map[string]bool{}
			for at := 0; ; at++ {
				m := newMixed(t, c.copyOut)
				before := tree(t, m.home, true)
				n, last := 0, ""
				rep, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, noSwap: c.noSwap, hook: func(what, path string) error {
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
					if at < 20 {
						t.Errorf("only %d places to fail", at)
					}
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
			want := []string{"step", "link", "folder", "temp", "replace", "swap", "remove", "backup", "move away", "done", "done written"}
			if c.noSwap {
				want = append(want, "move in")
			}
			for _, what := range want {
				if !points[what] {
					t.Errorf("never failed at %q", what)
				}
			}
		})
	}
}

// takeTemps removes the temp files from a tree and returns what they were, by path.
func takeTemps(tree map[string]string) map[string]string {
	out := map[string]string{}
	for rel, what := range tree {
		if isTemp(filepath.Base(rel)) {
			out[rel] = what
			delete(tree, rel)
		}
	}
	return out
}

func TestUndoThatFails(t *testing.T) {
	m := newMixed(t, false)
	want := tree(t, m.home, true)
	mine, shared := filepath.Join(m.home, ".mine"), filepath.Join(m.home, ".shared")
	// .theirs is the last step: by then .mine and .shared are done.
	rep, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, path string) error {
		if (what == "step" && path == filepath.Join(m.home, ".theirs")) || (what == "undo" && (path == mine || path == shared)) {
			return errors.New("boom at " + what)
		}
		return nil
	}})
	if err == nil {
		t.Fatal("no error")
	}
	got := tree(t, m.home, true)
	temps := takeTemps(got)
	texts := []string{"not everything was put back", mine, shared, filepath.Join(m.state, "backup", stamp, "home/.mine")}
	for rel := range temps {
		texts = append(texts, filepath.Join(m.home, rel))
	}
	for _, text := range texts {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("the error does not say %q:\n%v", text, err)
		}
	}
	if strings.Contains(err.Error(), "everything was put back)") {
		t.Errorf("the error says that all is well:\n%v", err)
	}
	var left []string
	for _, s := range rep.Done {
		left = append(left, s.Rel)
	}
	if !slices.Equal(left, []string{".shared", ".mine"}) {
		t.Errorf("left changed: %v", left)
	}
	// The two originals wait beside their places.
	kept := slices.Sorted(maps.Values(temps))
	if originals := []string{want[".shared"], want[".mine"]}; !slices.Equal(kept, originals) {
		t.Errorf("left over: %q, want %q", kept, originals)
	}
	want[".mine"], want[".shared"] = "-> dotfiles/app/.mine", "-> dotfiles/new/.shared"
	sameTree(t, got, want)
}

// TestUndoKeepsWhatOthersWrote: what somebody puts in our place during the run is not undone over.
func TestUndoKeepsWhatOthersWrote(t *testing.T) {
	m := newMixed(t, false)
	shared := filepath.Join(m.home, ".shared")
	_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, path string) error {
		if what == "step" && path == filepath.Join(m.home, ".theirs") {
			if err := os.Remove(shared); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, shared, "theirs\n")
			return errors.New("boom")
		}
		return nil
	}})
	if err == nil || !strings.Contains(err.Error(), "not everything was put back") {
		t.Errorf("err = %v", err)
	}
	if got := tree(t, m.home, false)[".shared"]; got != `-rw-r--r-- "theirs\n"` {
		t.Errorf(".shared is %s", got)
	}
}

// changes are things that happen to a mixed home after its plan was made.
var changes = []struct {
	name, names string // names: what the error must name
	do          func(t *testing.T, m mixed)
}{
	{"a live file has new bytes", ".mine", func(t *testing.T, m mixed) { mustWrite(t, filepath.Join(m.home, ".mine"), "newer\n") }},
	{"a live file has a new mode", ".theirs", func(t *testing.T, m mixed) {
		if err := os.Chmod(filepath.Join(m.home, ".theirs"), 0o600); err != nil {
			t.Fatal(err)
		}
	}},
	{"a link leads elsewhere", ".foreign", func(t *testing.T, m mixed) {
		path := filepath.Join(m.home, ".foreign")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		mustLink(t, path, "/other")
	}},
	{"a file is where nothing was", ".ssh/deep/config", func(t *testing.T, m mixed) {
		mustWrite(t, filepath.Join(m.home, ".ssh/deep/config"), "mine\n")
	}},
	{"a parent is a link now", ".ssh", func(t *testing.T, m mixed) {
		mustMkdirAll(t, filepath.Join(m.home, "elsewhere"))
		mustLink(t, filepath.Join(m.home, ".ssh"), "elsewhere")
	}},
	{"the package's file is gone", "keys/.ssh/deep/config", func(t *testing.T, m mixed) {
		if err := os.Remove(filepath.Join(m.repo, "keys/.ssh/deep/config")); err != nil {
			t.Fatal(err)
		}
	}},
	{"the package's file that keep mine replaces is new", "app/.mine", func(t *testing.T, m mixed) {
		mustWrite(t, filepath.Join(m.repo, "app/.mine"), "pulled\n")
	}},
	{"a new file in a linked folder", "app/.fold", func(t *testing.T, m mixed) {
		mustWrite(t, filepath.Join(m.home, ".fold/fresh"), "fresh\n")
	}},
	{"a stale link leads to a file again", ".stale", func(t *testing.T, m mixed) {
		mustWrite(t, filepath.Join(m.repo, "old/.stale"), "back\n")
	}},
}

func TestAChangeAfterThePlanStopsIt(t *testing.T) {
	for _, c := range changes {
		t.Run(c.name, func(t *testing.T) {
			m := newMixed(t, false)
			p := m.plan(t)
			c.do(t, m)
			before := tree(t, m.home, true)
			_, err := Apply(m.home, p, Options{State: m.state, Now: now, hook: func(what, path string) error {
				t.Errorf("reached %s %s", what, path)
				return nil
			}})
			if !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), c.names) || !strings.Contains(err.Error(), "nothing was changed") {
				t.Errorf("err = %v, want a change at %s", err, c.names)
			}
			sameTree(t, tree(t, m.home, true), before)
		})
	}
}

// TestAChangeDuringTheRunIsUndone makes the change at each place that a run stops at, for the
// live file of "keep mine": whenever it comes, the newer file survives.
func TestAChangeDuringTheRunIsUndone(t *testing.T) {
	path := func(m mixed) string { return filepath.Join(m.home, ".mine") }
	for _, at := range []string{"step", "backup", "temp", "replace"} {
		t.Run(at, func(t *testing.T) {
			m := newMixed(t, false)
			want := tree(t, m.home, false)
			done := false
			_, err := Apply(m.home, m.plan(t), Options{State: m.state, Now: now, hook: func(what, p string) error {
				if what == at && p == path(m) && !done {
					done = true
					mustWrite(t, path(m), "newer\n")
				}
				return nil
			}})
			if !done || !errors.Is(err, ErrChanged) || !strings.Contains(err.Error(), "everything was put back") {
				t.Errorf("changed %v, err = %v", done, err)
			}
			want[".mine"] = `-rwxr-xr-x "newer\n"`
			sameTree(t, tree(t, m.home, false), want)
		})
	}
}

func TestAFileThatAppearsIsNotReplaced(t *testing.T) {
	f := newFixture(t)
	p := planFor(t, f.home, f.root, Wish{Want: []string{"app"}})
	rc := filepath.Join(f.home, ".config/app/rc")
	_, err := Apply(f.home, p, Options{State: t.TempDir(), Now: now, hook: func(what, path string) error {
		if what == "link" && path == rc {
			mustWrite(t, rc, "mine\n")
		}
		return nil
	}})
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("err = %v", err)
	}
	sameTree(t, tree(t, f.home, false), map[string]string{
		".": "drwxr-xr-x", ".config": "drwxr-xr-x", ".config/app": "drwxr-xr-x", ".config/app/rc": `-rw-r--r-- "mine\n"`,
	})
}

func TestLockIsHeld(t *testing.T) {
	m := newMixed(t, false)
	p := m.plan(t)
	before := tree(t, m.home, true)
	_, unlock, err := lock(m.state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(m.home, p, Options{State: m.state, Now: now}); !errors.Is(err, ErrLocked) {
		t.Errorf("err = %v, want ErrLocked", err)
	}
	sameTree(t, tree(t, m.home, true), before)
	unlock()
	mustApply(t, m.home, p, m.state)
}

func TestBackupFoldersAreNeverShared(t *testing.T) {
	f := newFixture(t)
	state := t.TempDir()
	rc := filepath.Join(f.home, ".config/app/rc")
	for i, name := range []string{stamp, stamp + "-2", stamp + "-3"} {
		if err := os.RemoveAll(rc); err != nil {
			t.Fatal(err)
		}
		text := fmt.Sprintf("mine %d\n", i)
		mustWrite(t, rc, text)
		p := planFor(t, f.home, f.root, Wish{Want: []string{"app"}})
		answerAll(t, p, KeepRepo)
		rep := mustApply(t, f.home, p, state)
		if want := filepath.Join(state, "backup", name); rep.Backup != want {
			t.Errorf("backup = %s, want %s", rep.Backup, want)
		}
		if got := tree(t, rep.Backup, false)["home/.config/app/rc"]; got != fmt.Sprintf("-rw-r--r-- %q", text) {
			t.Errorf("run %d saved %s", i, got)
		}
	}
}

func TestAPlanIsForItsHome(t *testing.T) {
	m := newMixed(t, false)
	if _, err := Apply(t.TempDir(), m.plan(t), Options{State: m.state}); err == nil {
		t.Error("a plan ran in another home")
	}
}

// TestACopyThatFailsHalfwayLeavesNothing: the new folder already holds one copy when the next one fails.
func TestACopyThatFailsHalfwayLeavesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	f := newFixture(t)
	mustLink(t, filepath.Join(f.home, ".config"), "../dotfiles/app/.config")
	before := tree(t, f.home, true)
	mustWrite(t, filepath.Join(f.pkg, ".config/app/sub/secret"), "x\n")
	p := planFor(t, f.home, f.root, Wish{Drop: []string{"app"}, CopyOut: true})
	if err := os.Chmod(filepath.Join(f.pkg, ".config/app/sub/secret"), 0); err != nil {
		t.Fatal(err)
	}
	_, err := Apply(f.home, p, Options{State: t.TempDir(), Now: now})
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "everything was put back") {
		t.Errorf("err = %v", err)
	}
	sameTree(t, tree(t, f.home, true), before)
}
