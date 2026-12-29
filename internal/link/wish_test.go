package link

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// D4, first case: the link's text looks like ours, but the system opens the user's own file.
func TestALinkThatOnlyLooksLikeOursIsAConflict(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	mustMkdirAll(t, filepath.Join(base, "deep/x/home"))
	mustLink(t, home, "deep/x/home")
	mustWrite(t, filepath.Join(base, "dot/app/.bashrc"), "repo\n")
	mustWrite(t, filepath.Join(base, "deep/x/dot/app/.bashrc"), "mine\n")
	mustLink(t, filepath.Join(home, ".bashrc"), "../dot/app/.bashrc")
	p := planFor(t, home, filepath.Join(base, "dot"), Wish{Want: []string{"app"}})
	if len(p.Steps) != 0 || len(p.Conflicts) != 1 || p.Conflicts[0].step.Was != "a link to ../dot/app/.bashrc" {
		t.Errorf("steps %v, conflicts %+v", told(p), p.Conflicts)
	}
}

// D5: the scan can be old.
func TestAChangeAfterTheScanStopsThePlan(t *testing.T) {
	rc := ".config/app/rc"
	link := func(t *testing.T, f fixture) {
		mustLink(t, filepath.Join(f.home, rc), "../../../dotfiles/app/"+rc)
	}
	relink := func(to string) func(*testing.T, fixture) {
		return func(t *testing.T, f fixture) {
			mustRemove(t, filepath.Join(f.home, rc))
			mustLink(t, filepath.Join(f.home, rc), to)
		}
	}
	want, drop := Wish{Want: []string{"app"}}, Wish{Drop: []string{"app"}}
	cases := []struct {
		name          string
		before, after func(t *testing.T, f fixture)
		wish          Wish
	}{
		{"a linked file is the user's link now", link, relink("/my/own"), drop},
		{"a same file is edited", func(t *testing.T, f fixture) { mustWrite(t, filepath.Join(f.home, rc), "one\n") },
			func(t *testing.T, f fixture) { mustWrite(t, filepath.Join(f.home, rc), "two\n") }, want},
		{"a foreign link leads elsewhere", func(t *testing.T, f fixture) { mustLink(t, filepath.Join(f.home, rc), "/one") }, relink("/two"), want},
		{"a stale link is the user's now", func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".old"), "../dotfiles/app/.old")
		}, func(t *testing.T, f fixture) {
			mustRemove(t, filepath.Join(f.home, ".old"))
			mustLink(t, filepath.Join(f.home, ".old"), "/my/own")
		}, want},
		{"the package's file is gone", link, func(t *testing.T, f fixture) { mustRemove(t, filepath.Join(f.pkg, rc)) }, drop},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.before(t, f)
			res := f.scan(t)
			c.after(t, f)
			if _, err := NewPlan(f.home, f.root, res, c.wish); !errors.Is(err, ErrChanged) {
				t.Errorf("err = %v, want ErrChanged", err)
			}
		})
	}
}

// D9: a folder step says what is in it, also of another package.
func TestAFolderStepNamesItsContent(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.root, "more/.config/app/sub/three"), "3\n")
	mustLink(t, filepath.Join(f.home, ".config/app"), "../../dotfiles/app/.config/app")
	p := planFor(t, f.home, f.root, Wish{Want: []string{"more"}, Drop: []string{"app"}, CopyOut: true})
	wantSteps(t, p, "copy out .config/app (a link to app/.config/app)")
	want := []Inner{{"app", ".config/app/alias", true}, {"app", ".config/app/rc", true}, {"more", ".config/app/sub/three", false}}
	if got := p.Steps[0].Inside; !slices.Equal(got, want) {
		t.Errorf("inside = %+v, want %+v", got, want)
	}
}

func TestFinalIsWhatRuns(t *testing.T) {
	m := newMixed(t, false)
	p := planFor(t, m.home, m.repo, m.wish)
	if got := p.Final(); len(got) != len(p.Steps) {
		t.Errorf("%d steps before the answers, want %d", len(got), len(p.Steps))
	}
	p = m.plan(t)
	if err := p.Answer(0, Skip); err != nil {
		t.Fatal(err)
	}
	var want, got []string
	for _, s := range p.Final() {
		want = append(want, s.Kind.String()+" "+s.Rel)
	}
	for _, s := range mustApply(t, m.home, p, m.state).Done {
		got = append(got, s.Kind.String()+" "+s.Rel)
	}
	if !slices.Equal(got, want) || len(want) != len(p.Steps)+2 || !slices.Contains(want, "keep mine .mine") {
		t.Errorf("final %v\nran %v", want, got)
	}
}

// D10: a dropped file makes room for a wanted folder in one plan.
func TestADroppedFileMakesRoomForAFolder(t *testing.T) {
	for _, copyOut := range []bool{false, true} {
		t.Run(fmt.Sprintf("copy out %v", copyOut), func(t *testing.T) {
			f := newFixture(t)
			mustWrite(t, filepath.Join(f.root, "a/.foo"), "a\n")
			mustWrite(t, filepath.Join(f.root, "b/.foo/bar"), "b\n")
			mustLink(t, filepath.Join(f.home, ".foo"), "../dotfiles/a/.foo")
			p := planFor(t, f.home, f.root, Wish{Want: []string{"b"}, Drop: []string{"a"}, CopyOut: copyOut})
			wantSteps(t, p, "replace .foo (a link to a/.foo)")
			var stays []string
			if copyOut {
				stays = []string{".foo"}
			}
			if len(p.Conflicts) != 0 || !slices.Equal(p.Steps[0].NotLinked, stays) {
				t.Errorf("conflicts %+v, not linked %v", p.Conflicts, p.Steps[0].NotLinked)
			}
			mustApply(t, f.home, p, t.TempDir())
			sameTree(t, tree(t, f.home, false), map[string]string{".": "drwxr-xr-x", ".foo": "drwxr-xr-x", ".foo/bar": "-> ../../dotfiles/b/.foo/bar"})
			if p := planFor(t, f.home, f.root, Wish{Want: []string{"b"}}); !p.Empty() {
				t.Errorf("still to do: %v, %+v", told(p), p.Conflicts)
			}
		})
	}
}

// D12: a repo that is a folder of the home which a package also uses.
func TestALinkInsideTheRepoIsRefused(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	root := filepath.Join(home, ".config")
	mustWrite(t, filepath.Join(root, "nvim/.config/nvim/init.lua"), "x\n")
	_, err := tryPlan(t, home, root, Wish{Want: []string{"nvim"}})
	if err == nil || !strings.Contains(err.Error(), ".config/nvim/init.lua of package nvim would be linked inside the packages folder") {
		t.Errorf("err = %v", err)
	}
}

func TestAPackageThatWasNotScanned(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.root, "empty/.DS_Store"), "junk\n")
	res, err := Scan(f.home, f.root, packagesIn(f.root, "app", "empty"), extra)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Packages, []string{"app", "empty"}) {
		t.Errorf("packages = %v", res.Packages)
	}
	byHand := Result{Files: res.Files}
	for _, c := range []struct {
		res  Result
		name string
		ok   bool
	}{{res, "app", true}, {res, "empty", true}, {res, "typo", false}, {byHand, "app", true}, {byHand, "empty", false}} {
		for _, w := range []Wish{{Want: []string{c.name}}, {Drop: []string{c.name}}} {
			_, err := NewPlan(f.home, f.root, c.res, w)
			if (err == nil) != c.ok || (err != nil && !strings.Contains(err.Error(), `no package "`+c.name+`"`)) {
				t.Errorf("%+v: err = %v", w, err)
			}
		}
	}
}

func TestFilesSkipsLeftovers(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.pkg, ".config/app/.andre-X.tmp"), "partial\n")
	mustWrite(t, filepath.Join(f.pkg, ".andre-Y.tmp/file"), "partial\n")
	mustWrite(t, filepath.Join(f.pkg, ".andre-notes"), "mine\n")
	got, err := Files(Package{Name: "app", Dir: f.pkg}, f.home, nil)
	if want := []string{".andre-notes", ".config/app/alias", ".config/app/rc"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("files = %v, %v; want %v", got, err, want)
	}
	// Nor does one in a linked folder count as a file that loses its place.
	mustLink(t, filepath.Join(f.home, ".config"), "../dotfiles/app/.config")
	if p := planFor(t, f.home, f.root, Wish{Want: []string{"app"}}); len(p.Steps[0].NotLinked) != 0 {
		t.Errorf("not linked = %v", p.Steps[0].NotLinked)
	}
}

// D13: a copy is not promised for a place that a wanted file takes.
func TestCopyOutLeavesTakenPlaces(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.pkg, ".config/app/dir"), "file\n")
	mustWrite(t, filepath.Join(f.pkg, ".config/app/deep/x"), "x\n")
	for _, rel := range []string{"rc", "dir/under", "deep"} {
		mustWrite(t, filepath.Join(f.root, "more/.config/app", rel), "more\n")
	}
	mustLink(t, filepath.Join(f.home, ".config/app"), "../../dotfiles/app/.config/app")
	p := planFor(t, f.home, f.root, Wish{Want: []string{"more"}, Drop: []string{"app"}, CopyOut: true})
	mustApply(t, f.home, p, t.TempDir())
	sameTree(t, tree(t, filepath.Join(f.home, ".config/app"), false), map[string]string{
		".": "drwxr-xr-x", "alias": `-rw-r--r-- "one\n"`, "dir": "drwxr-xr-x",
		"rc": "-> ../../../dotfiles/more/.config/app/rc", "deep": "-> ../../../dotfiles/more/.config/app/deep",
		"dir/under": "-> ../../../../dotfiles/more/.config/app/dir/under",
	})
}

// D13: a dropped file behind a link that this plan takes away is not left there.
func TestLeftHasNothingBehindALinkThatGoes(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.root, "more/.config/app/two"), "2\n")
	mustLink(t, filepath.Join(f.home, ".config/app"), "../../dotfiles/app/.config/app")
	p := planFor(t, f.home, f.root, Wish{Drop: []string{"app", "more"}})
	wantSteps(t, p, "remove .config/app (a link to app/.config/app)")
	if len(p.Left) != 0 {
		t.Errorf("left = %+v", p.Left)
	}
}

// D13: the link names the repo's real folder, and the repo is given by a link to it.
func TestOursThroughALinkedRepo(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.root, "other/.config/app/rc"), "other\n")
	linked := filepath.Join(f.base, "linked")
	mustLink(t, linked, "dotfiles")
	mustLink(t, filepath.Join(f.home, ".config/app/rc"), "../../../dotfiles/other/.config/app/rc")
	p := planFor(t, f.home, linked, Wish{Want: []string{"app"}})
	wantSteps(t, p, "link .config/app/alias (missing)", "replace .config/app/rc (a link to other/.config/app/rc)")
}

// Addition A: dead links in folders that no package uses any more.
func TestStaleInFoldersThatPackagesLeft(t *testing.T) {
	stalePaths := func(t *testing.T, f fixture, dirs ...string) []string {
		t.Helper()
		res, err := ScanWith(f.home, f.root, packagesIn(f.root, "app"), nil, dirs)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range res.Stale {
			rel, _ := filepath.Rel(f.home, s.Path)
			out = append(out, rel)
		}
		return out
	}
	f := newFixture(t)
	mustMkdirAll(t, filepath.Join(f.home, ".config/app"))
	mustLink(t, filepath.Join(f.home, ".config/app/lua/deep/x"), "../../../../../dotfiles/app/.config/app/lua/deep/x")
	mustLink(t, filepath.Join(f.home, ".config/gone/y"), "../../../dotfiles/gone/.config/gone/y")
	mustLink(t, filepath.Join(f.home, ".config/gone/moved"), "../../../dotfiles/gone/.config/gone/elsewhere") // not the exact place
	outside := filepath.Join(f.base, "outside")
	mustLink(t, filepath.Join(outside, "z"), "../dotfiles/app/.config/app/away/z")
	mustLink(t, filepath.Join(f.home, ".config/app/away"), outside)

	below := ".config/app/lua/deep/x"
	if got := stalePaths(t, f); !slices.Equal(got, []string{below}) {
		t.Errorf("stale = %v, want only %s: .config is one level deep", got, below)
	}
	gone := filepath.Join(f.home, ".config/gone")
	got := stalePaths(t, f, gone, filepath.Join(f.home, "missing"), outside, filepath.Join(f.home, ".config/app/away"))
	if !slices.Equal(got, []string{below, ".config/gone/y"}) {
		t.Errorf("stale with the remembered folders = %v", got)
	}
}

func TestStaleSearchHasALimit(t *testing.T) {
	f := newFixture(t)
	for i := range maxWalk + 1 {
		mustMkdirAll(t, filepath.Join(f.home, fmt.Sprintf(".config/app/d%04d", i)))
	}
	for _, i := range []int{maxWalk - 1, maxWalk} {
		dir := fmt.Sprintf(".config/app/d%04d", i)
		mustLink(t, filepath.Join(f.home, dir, "x"), "../../../../dotfiles/app/"+dir+"/x")
	}
	res := f.scan(t)
	if len(res.Stale) != 1 || filepath.Base(filepath.Dir(res.Stale[0].Path)) != "d0999" {
		t.Errorf("stale = %+v, want only the one in folder number %d", res.Stale, maxWalk)
	}
}

// Addition B: a package file that is a link to another package's file.
func TestAFileSharedThroughALinkInTheRepo(t *testing.T) {
	const rel = ".config/star"
	cases := []struct {
		name  string
		wish  Wish
		steps []string
		left  int
		after string // where the home's link leads; "" is gone
	}{
		{"drop the one behind", Wish{Drop: []string{"star"}}, nil, 1, "star2"},
		{"drop the one behind, want the other", Wish{Want: []string{"star2"}, Drop: []string{"star"}}, nil, 0, "star2"},
		{"want both", Wish{Want: []string{"star", "star2"}}, nil, 0, "star2"},
		{"want both, the other way round", Wish{Want: []string{"star2", "star"}}, nil, 0, "star2"},
		{"want the one behind", Wish{Want: []string{"star"}}, []string{"replace .config/star (a link to star2/.config/star)"}, 0, "star"},
		{"swap them", Wish{Want: []string{"star"}, Drop: []string{"star2"}}, []string{"replace .config/star (a link to star2/.config/star)"}, 0, "star"},
		{"drop both", Wish{Drop: []string{"star", "star2"}}, []string{"remove .config/star (a link to star2/.config/star)"}, 0, ""},
	}
	for _, folder := range []bool{false, true} {
		for _, c := range cases {
			if folder && c.after == "star" {
				continue // TestASharedFolderLinkIsUnfolded
			}
			t.Run(fmt.Sprintf("%s, folder %v", c.name, folder), func(t *testing.T) {
				f := newFixture(t)
				if folder {
					mustWrite(t, filepath.Join(f.root, "star", rel, "init"), "s\n")
				} else {
					mustWrite(t, filepath.Join(f.root, "star", rel), "s\n")
				}
				mustLink(t, filepath.Join(f.root, "star2", rel), "../../star/"+rel)
				mustLink(t, filepath.Join(f.home, rel), "../../dotfiles/star2/"+rel)
				p := planFor(t, f.home, f.root, c.wish)
				wantSteps(t, p, c.steps...)
				if len(p.Left) != c.left || len(p.Conflicts) != 0 {
					t.Errorf("left %+v, conflicts %+v", p.Left, p.Conflicts)
				}
				mustApply(t, f.home, p, t.TempDir())
				got, _ := os.Readlink(filepath.Join(f.home, rel))
				want := ""
				if c.after != "" {
					want = "../../dotfiles/" + c.after + "/" + rel
				}
				if got != want {
					t.Errorf("the link leads to %q, want %q", got, want)
				}
			})
		}
	}
}

// The package behind a shared folder link gets a folder of its own when it is the only one wanted.
func TestASharedFolderLinkIsUnfolded(t *testing.T) {
	for _, drop := range [][]string{nil, {"star2"}} {
		f := newFixture(t)
		mustWrite(t, filepath.Join(f.root, "star/.config/star/init"), "s\n")
		mustLink(t, filepath.Join(f.root, "star2/.config/star"), "../../star/.config/star")
		mustLink(t, filepath.Join(f.home, ".config/star"), "../../dotfiles/star2/.config/star")
		p := planFor(t, f.home, f.root, Wish{Want: []string{"star"}, Drop: drop})
		wantSteps(t, p, "unfold .config/star (a link to star2/.config/star)")
		mustApply(t, f.home, p, t.TempDir())
		sameTree(t, tree(t, filepath.Join(f.home, ".config/star"), false), map[string]string{
			".": "drwxr-xr-x", "init": "-> ../../../dotfiles/star/.config/star/init",
		})
	}
}

func TestViaAndOurs(t *testing.T) {
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.root, "star/.star"), "s\n")
	mustLink(t, filepath.Join(f.root, "star2/.star"), "../star/.star")
	mustLink(t, filepath.Join(f.home, ".star"), "../dotfiles/star2/.star")
	for _, rel := range []string{".live", ".dead", ".foreign", ".real", ".place/x"} {
		mustWrite(t, filepath.Join(f.root, "new", rel), "new\n")
	}
	mustWrite(t, filepath.Join(f.root, "star/.live"), "old\n")
	mustLink(t, filepath.Join(f.home, ".live"), "../dotfiles/star/.live")
	mustLink(t, filepath.Join(f.home, ".dead"), "../dotfiles/renamed/.dead")
	mustLink(t, filepath.Join(f.home, ".foreign"), "/nowhere/else")
	mustWrite(t, filepath.Join(f.home, ".real"), "mine\n")
	mustLink(t, filepath.Join(f.home, ".place"), "../dotfiles/renamed/.place")
	res, err := Scan(f.home, f.root, packagesIn(f.root, "star", "star2", "new"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if one, two := find(t, res, "star", ".star"), find(t, res, "star2", ".star"); one.State != Linked || one.Via != "star2" || two.State != Linked || two.Via != "" {
		t.Errorf("star %+v\nstar2 %+v", one, two)
	}
	for rel, ours := range map[string]bool{".live": true, ".dead": true, ".foreign": false, ".real": false, ".place/x": true} {
		if got := find(t, res, "new", rel); got.State != Conflict || got.Ours != ours {
			t.Errorf("%s: %+v, want ours %v", rel, got, ours)
		}
	}
	// Ours is exactly what the plan does without a question.
	p, err := NewPlan(f.home, f.root, res, Wish{Want: []string{"new"}})
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	for _, c := range p.Conflicts {
		asked = append(asked, c.File.Rel)
	}
	if !slices.Equal(asked, []string{".foreign", ".real"}) {
		t.Errorf("asked about %v", asked)
	}
}

// D18: on a Mac, bash and Bash are one folder, and the links keep the old spelling. Hard links act
// out the files that have both names.
func TestALinkByAnotherSpellingIsOurs(t *testing.T) {
	was := sameFolder
	t.Cleanup(func() { sameFolder = was })
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.root, "Bash/.rc"), "rc\n")
	mustMkdirAll(t, filepath.Join(f.root, "bash"))
	act := []bool{false, true}
	if sameFolder(filepath.Join(f.root, "Bash"), filepath.Join(f.root, "bash")) {
		act = act[1:] // the disk does it itself
	} else if err := os.Link(filepath.Join(f.root, "Bash/.rc"), filepath.Join(f.root, "bash/.rc")); err != nil {
		t.Fatal(err)
	}
	mustLink(t, filepath.Join(f.home, ".rc"), "../dotfiles/bash/.rc")
	for _, one := range act {
		if one {
			sameFolder = strings.EqualFold
		}
		res, err := Scan(f.home, f.root, packagesIn(f.root, "Bash"), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := find(t, res, "Bash", ".rc"); got.State != Linked || (got.Via == "") != one {
			t.Errorf("one folder %v: %+v", one, got)
		}
	}
	p := planFor(t, f.home, f.root, Wish{Drop: []string{"Bash"}})
	wantSteps(t, p, "remove .rc (a link to bash/.rc)")
	mustApply(t, f.home, p, t.TempDir())
	sameTree(t, tree(t, f.home, false), map[string]string{".": "drwxr-xr-x"})
}

func TestSameFolder(t *testing.T) {
	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "a"))
	mustMkdirAll(t, filepath.Join(root, "b"))
	mustLink(t, filepath.Join(root, "link"), "a")
	for other, want := range map[string]bool{"b/../a": true, "b": false, "link": false, "none": false} {
		if got := sameFolder(filepath.Join(root, "a"), root+"/"+other); got != want {
			t.Errorf("a and %s: %v", other, got)
		}
	}
}
