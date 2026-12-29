package link

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
)

// planFor scans the named packages of a repo and plans the wish, which must work.
func planFor(t *testing.T, home, repo string, w Wish) *Plan {
	t.Helper()
	p, err := tryPlan(t, home, repo, w)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func tryPlan(t *testing.T, home, repo string, w Wish) (*Plan, error) {
	t.Helper()
	res, err := Scan(home, repo, packagesIn(repo, append(slices.Clone(w.Want), w.Drop...)...), extra)
	if err != nil {
		t.Fatal(err)
	}
	return NewPlan(home, repo, res, w)
}

// told lists the steps as "kind rel (was)".
func told(p *Plan) []string {
	var out []string
	for _, s := range p.Steps {
		out = append(out, s.Kind.String()+" "+s.Rel+" ("+s.Was+")")
	}
	return out
}

func wantSteps(t *testing.T, p *Plan, want ...string) {
	t.Helper()
	if got := told(p); !slices.Equal(got, want) {
		t.Errorf("steps:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func buildWorld(t *testing.T, scenario string) (home, repo string) {
	t.Helper()
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	return w.Home(world.Workbench), w.Repo(world.Workbench)
}

func TestPlanOfASyncedWorldIsEmpty(t *testing.T) {
	home, repo := buildWorld(t, "synced")
	p := planFor(t, home, repo, Wish{Want: workbench})
	if !p.Empty() || !p.Ready() || len(p.Left) != 0 {
		t.Errorf("steps %v, conflicts %v, left %v: want nothing", told(p), p.Conflicts, p.Left)
	}
}

func TestPlanConflictWorld(t *testing.T) {
	home, repo := buildWorld(t, "conflict")
	p := planFor(t, home, repo, Wish{Want: workbench})
	wantSteps(t, p,
		"link .config/nvim/lua/plugins/lsp.lua (missing)",
		"back up and link .gitconfig (a real file)")
	if len(p.Conflicts) != 1 || p.Conflicts[0].File.Rel != ".config/ghostty/config" || !p.Conflicts[0].CanKeepMine {
		t.Fatalf("conflicts = %+v, want the ghostty config", p.Conflicts)
	}
	if p.Ready() || p.Empty() {
		t.Errorf("ready %v, empty %v before the answer", p.Ready(), p.Empty())
	}
	if err := p.Answer(0, KeepMine); err != nil || !p.Ready() {
		t.Errorf("keep mine: err %v, ready %v", err, p.Ready())
	}
	if err := p.Answer(1, Skip); err == nil {
		t.Error("an answer to a conflict that does not exist was accepted")
	}
}

func TestPlanDropAndCopyOut(t *testing.T) {
	home, repo := buildWorld(t, "links")
	drop := Wish{Want: []string{"btop"}, Drop: []string{"nvim", "bash"}}
	stale := "remove stale .config/btop/gone.theme (a link to btop/.config/btop/gone.theme)"
	p := planFor(t, home, repo, drop)
	wantSteps(t, p,
		"remove .bashrc (a link to bash/.bashrc)",
		stale,
		"remove .config/nvim (a link to nvim/.config/nvim)",
		"remove .profile (a link to bash/.profile)")
	drop.CopyOut = true
	p = planFor(t, home, repo, drop)
	wantSteps(t, p,
		"copy out .bashrc (a link to bash/.bashrc)",
		stale,
		"copy out .profile (a link to bash/.profile)",
		"copy out .config/nvim (a link to nvim/.config/nvim)")
}

func TestPlanLeavesRealFilesOfDroppedPackages(t *testing.T) {
	home, repo := buildWorld(t, "conflict")
	p := planFor(t, home, repo, Wish{Drop: []string{"git", "ghostty"}})
	wantSteps(t, p, "remove .config/ghostty/themes/night (a link to ghostty/.config/ghostty/themes/night)")
	var left []string
	for _, f := range p.Left {
		left = append(left, f.Rel)
	}
	if want := []string{".gitconfig", ".config/ghostty/config"}; !slices.Equal(left, want) || len(p.Conflicts) != 0 {
		t.Errorf("left %v, conflicts %v; want %v and none", left, p.Conflicts, want)
	}
}

func TestClash(t *testing.T) {
	cases := []struct {
		name       string
		one, other string // the file in each package
		clash      bool
	}{
		{"the same file", ".config/x", ".config/x", true},
		{"a file where the other has a folder", ".config/x", ".config/x/y/z", true},
		{"a folder where the other has a file", ".config/x/y", ".config/x", true},
		{"names that only start the same", ".config/x", ".config/xy/z", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := t.TempDir()
			home, repo := filepath.Join(base, "home"), filepath.Join(base, "dotfiles")
			mustMkdirAll(t, home)
			mustWrite(t, filepath.Join(repo, "one", c.one), "1\n")
			mustWrite(t, filepath.Join(repo, "other", c.other), "2\n")
			_, err := tryPlan(t, home, repo, Wish{Want: []string{"one", "other"}})
			if errors.Is(err, ErrClash) != c.clash || (!c.clash && err != nil) {
				t.Fatalf("err = %v, want a clash: %v", err, c.clash)
			}
			if c.clash {
				for _, name := range []string{"one", "other", ".config/x"} {
					if !strings.Contains(err.Error(), name) {
						t.Errorf("%q does not name %s", err, name)
					}
				}
			}
			if _, err := tryPlan(t, home, repo, Wish{Want: []string{"one"}, Drop: []string{"other"}}); err != nil {
				t.Errorf("a dropped package clashed: %v", err)
			}
		})
	}
}

func TestWantedAndDroppedIsRefused(t *testing.T) {
	f := newFixture(t)
	_, err := NewPlan(f.home, f.root, f.scan(t), Wish{Want: []string{"app"}, Drop: []string{"app"}})
	if err == nil || err.Error() != "package app is both wanted and dropped" {
		t.Errorf("err = %v", err)
	}
}

func TestAllowedAnswers(t *testing.T) {
	all := []Answer{KeepRepo, KeepMine, Skip}
	cases := []struct {
		name  string
		setup func(t *testing.T, f fixture)
		want  map[string][]Answer // by rel
	}{
		{"real files", func(t *testing.T, f fixture) {
			mustWrite(t, filepath.Join(f.home, ".config/app/rc"), "mine\n")
			mustWrite(t, filepath.Join(f.home, ".config/app/alias"), "mine\n")
		}, map[string][]Answer{".config/app/rc": all, ".config/app/alias": {KeepRepo, Skip}}},
		{"a foreign link", func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/rc"), "/nowhere/rc")
		}, map[string][]Answer{".config/app/rc": {KeepRepo, Skip}}},
		{"a folder", func(t *testing.T, f fixture) {
			mustMkdirAll(t, filepath.Join(f.home, ".config/app/rc"))
		}, map[string][]Answer{".config/app/rc": {Skip}}},
		{"a parent that is a file", func(t *testing.T, f fixture) {
			mustWrite(t, filepath.Join(f.home, ".config"), "x\n")
		}, map[string][]Answer{".config/app/rc": {Skip}, ".config/app/alias": {Skip}}},
		{"a parent that is a foreign link", func(t *testing.T, f fixture) {
			mustMkdirAll(t, filepath.Join(f.base, "elsewhere"))
			mustLink(t, filepath.Join(f.home, ".config"), filepath.Join(f.base, "elsewhere"))
		}, map[string][]Answer{".config/app/rc": {Skip}, ".config/app/alias": {Skip}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.setup(t, f)
			p := planFor(t, f.home, f.root, Wish{Want: []string{"app"}})
			if len(p.Conflicts) != len(c.want) {
				t.Fatalf("%d conflicts, want %d", len(p.Conflicts), len(c.want))
			}
			for i, q := range p.Conflicts {
				want := c.want[q.File.Rel]
				if got := p.Allowed(i); !slices.Equal(got, want) {
					t.Errorf("%s allows %v, want %v", q.File.Rel, got, want)
				}
				if q.CanKeepMine != slices.Contains(want, KeepMine) {
					t.Errorf("%s: CanKeepMine = %v", q.File.Rel, q.CanKeepMine)
				}
				for _, a := range all {
					q.Answer = Unanswered
					ok := slices.Contains(want, a)
					if err := p.Answer(i, a); (err == nil) != ok {
						t.Errorf("%s: answer %v gave %v", q.File.Rel, a, err)
					}
					if (q.Answer == a) != ok {
						t.Errorf("%s: after answer %v it is %v", q.File.Rel, a, q.Answer)
					}
				}
			}
			// Set by hand, past Answer: still not ready.
			for _, q := range p.Conflicts {
				q.Answer = KeepMine
			}
			if ready := p.Ready(); ready {
				t.Error("ready with an answer that is not allowed")
			}
		})
	}
}

func TestUnfoldNamesWhatIsNotLinked(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.pkg, ".config/app/.DS_Store"), "junk\n")
	mustWrite(t, filepath.Join(f.pkg, ".config/app/__pycache__/a.pyc"), "junk\n")
	mustWrite(t, filepath.Join(f.pkg, ".config/app/sub/ok"), "ok\n")
	mustWrite(t, filepath.Join(f.pkg, ".config/app/sub/.DS_Store"), "junk\n")
	mustLink(t, filepath.Join(f.home, ".config/app"), "../../dotfiles/app/.config/app")
	p := planFor(t, f.home, f.root, Wish{Want: []string{"app"}})
	wantSteps(t, p, "unfold .config/app (a link to app/.config/app)")
	want := []string{".config/app/.DS_Store", ".config/app/__pycache__/", ".config/app/sub/.DS_Store"}
	if got := p.Steps[0].NotLinked; !slices.Equal(got, want) {
		t.Errorf("not linked = %v, want %v", got, want)
	}
}

func TestKindAndAnswerNames(t *testing.T) {
	var got []string
	for k := KindLink; k <= KindGiveBack+1; k++ {
		got = append(got, k.String())
	}
	want := []string{"link", "replace", "back up and link", "keep mine", "unfold", "remove", "remove stale", "copy out", "put back", "give back", "Kind(10)"}
	if !slices.Equal(got, want) {
		t.Errorf("kinds = %v, want %v", got, want)
	}
	if s := Skip.String() + ", " + Answer(7).String(); s != "skip, Answer(7)" {
		t.Errorf("answers = %s", s)
	}
}

// put writes a file and its folders, in place of what is at the top one.
func put(t *testing.T, path, text string) {
	t.Helper()
	dir := filepath.Dir(path)
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The package's own files count when the plan names them.
func TestFingerprintOfPackageFiles(t *testing.T) {
	for _, c := range []struct {
		file string
		own  string // a path of the home that is the user's own link
		same bool
	}{
		{file: "nvim/.config/nvim/lua/plugins/lsp.lua"}, // not linked yet
		{file: "ghostty/.config/ghostty/config"},        // a conflict with a file
		{file: "bash/.bashrc", own: ".bashrc"},          // a conflict with a link
		{file: "bash/.bashrc", same: true},              // linked, so the home shows it already
	} {
		home, repo := buildWorld(t, "conflict")
		if c.own != "" {
			if err := os.Remove(filepath.Join(home, c.own)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/etc/hostname", filepath.Join(home, c.own)); err != nil {
				t.Fatal(err)
			}
		}
		before := planFor(t, home, repo, Wish{Want: workbench}).Fingerprint()
		f, err := os.OpenFile(filepath.Join(repo, c.file), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("more\n"); err != nil {
			t.Fatal(err)
		}
		f.Close()
		if got := planFor(t, home, repo, Wish{Want: workbench}).Fingerprint(); (got == before) != c.same {
			t.Errorf("%s, own link %q: same id %v, want %v", c.file, c.own, got == before, c.same)
		}
	}
}

// Every package file that a plan names counts, also one that only comes with a folder or is a link itself.
func TestFingerprintFollowsWhatGoesLive(t *testing.T) {
	const more, plugin = "more/.config/nvim/more.lua", "nvim/.config/nvim/lua/plugins/lsp.lua"
	relink := func(t *testing.T, path, to string) {
		t.Helper()
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, path); err != nil {
			t.Fatal(err)
		}
	}
	wish := Wish{Want: append(slices.Clone(workbench), "more")}
	for _, c := range []struct {
		name  string
		first func(t *testing.T, home, repo, other string)
		edit  string // relative to the repo, or "other"
	}{
		{"a folder of the repo made real", func(t *testing.T, home, repo, _ string) {
			relink(t, filepath.Join(home, ".config/nvim"), filepath.Join(repo, "nvim/.config/nvim"))
		}, more},
		{"the user's own link to a folder", func(t *testing.T, home, repo, other string) {
			relink(t, other, filepath.Join(repo, "nvim/.config/nvim"))
			relink(t, filepath.Join(home, ".config/nvim"), other)
		}, more},
		{"a package file that is a link", func(t *testing.T, _, repo, other string) {
			put(t, other, "one\n")
			relink(t, filepath.Join(repo, plugin), other)
		}, "other"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, repo := buildWorld(t, "conflict")
			other := filepath.Join(t.TempDir(), "other")
			put(t, filepath.Join(repo, more), "one\n")
			c.first(t, home, repo, other)
			before := planFor(t, home, repo, wish).Fingerprint()
			if again := planFor(t, home, repo, wish).Fingerprint(); again != before {
				t.Fatal("the same state gives another id")
			}
			path := filepath.Join(repo, c.edit)
			if c.edit == "other" {
				path = other
			}
			if err := os.WriteFile(path, []byte("another text\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if planFor(t, home, repo, wish).Fingerprint() == before {
				t.Error("the new content has the old id")
			}
		})
	}
}

// TestFingerprint: a plan made again from the same home has the same id. Each change to what the
// plan is made of gives another, and a file that no step touches gives the same one.
func TestFingerprint(t *testing.T) {
	const live = ".config/ghostty/config"
	home, repo := buildWorld(t, "conflict")
	base := planFor(t, home, repo, Wish{Want: workbench})
	if again := planFor(t, home, repo, Wish{Want: workbench}); again.Fingerprint() != base.Fingerprint() {
		t.Fatal("the same scan gives another id")
	}
	fp := base.Fingerprint()
	answered := planFor(t, home, repo, Wish{Want: workbench})
	if err := answered.Answer(0, KeepMine); err != nil {
		t.Fatal(err)
	}
	if answered.Fingerprint() == fp {
		t.Error("an answer to a conflict gives the same id")
	}
	for _, c := range []struct {
		name  string
		first func(t *testing.T, home string) // before the first plan
		setup func(t *testing.T, home string)
		want  []string // the packages wanted instead of workbench
		same  bool
	}{
		{name: "a live file's size", setup: func(t *testing.T, home string) {
			if err := os.WriteFile(filepath.Join(home, live), []byte("a longer live file\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a live file's mtime alone", setup: func(t *testing.T, home string) {
			when := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
			if err := os.Chtimes(filepath.Join(home, live), when, when); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a link's destination", setup: func(t *testing.T, home string) {
			link := filepath.Join(home, ".config/ghostty/themes/night")
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere"), link); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a package more", want: append(slices.Clone(workbench), "tmux")},
		{name: "a file in a real folder that no step touches", same: true, setup: func(t *testing.T, home string) {
			if err := os.WriteFile(filepath.Join(home, ".config/ghostty/notes.txt"), []byte("notes\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "a file in a folder that is in the way", same: true, first: func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".bashrc/mine"), "a\n")
		}, setup: func(t *testing.T, home string) {
			put(t, filepath.Join(home, ".bashrc/more"), "b\n")
			later := time.Now().Add(time.Hour) // the clock of the disk can be too coarse to show it
			if err := os.Chtimes(filepath.Join(home, ".bashrc"), later, later); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home, repo := buildWorld(t, "conflict")
			if c.first != nil {
				c.first(t, home)
			}
			before := planFor(t, home, repo, Wish{Want: workbench}).Fingerprint()
			if c.setup != nil {
				c.setup(t, home)
			}
			wish := Wish{Want: workbench}
			if c.want != nil {
				wish.Want = c.want
			}
			got := planFor(t, home, repo, wish).Fingerprint()
			if (got == before) != c.same {
				t.Errorf("same id %v, want %v", got == before, c.same)
			}
		})
	}
}
