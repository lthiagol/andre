package link

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"andre/e2e/world"
)

// The workbench profile (base, desktop, aerospace) plus the btop extra.
var workbench = []string{"bash", "git", "ssh", "nvim", "starship", "ghostty", "aerospace", "btop"}

// extra is the repo's own ignore list, as in the mocked andre.yml.
var extra = []string{".DS_Store", "__pycache__"}

func mustWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustLink(t *testing.T, at, to string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

// packagesIn lists the named packages of a repo folder.
func packagesIn(repo string, names ...string) []Package {
	var out []Package
	for _, n := range names {
		out = append(out, Package{Name: n, Dir: filepath.Join(repo, n)})
	}
	return out
}

func scanWorld(t *testing.T, scenario string, names ...string) (world.World, Result) {
	t.Helper()
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Scan(w.Home(world.Workbench), w.Repo(world.Workbench), packagesIn(w.Repo(world.Workbench), names...), extra)
	if err != nil {
		t.Fatal(err)
	}
	return w, res
}

// find returns the file of a package at rel.
func find(t *testing.T, res Result, pkg, rel string) File {
	t.Helper()
	for _, f := range res.Files {
		if f.Package == pkg && f.Rel == rel {
			return f
		}
	}
	t.Fatalf("no file %s in %s", rel, pkg)
	return File{}
}

// snapshot lists everything under root: path, mode, mtime and, for links, where they lead.
func snapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v %d", path, fi.Mode(), fi.ModTime().UnixNano())
		if fi.Mode()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(path)
			if err != nil {
				return err
			}
			line += " -> " + to
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSyncedWorld(t *testing.T) {
	names := append(slices.Clone(workbench), "starship-lite", "tmux")
	w, res := scanWorld(t, "synced", names...)
	states := map[string]State{}
	for _, p := range names {
		var files []File
		for _, f := range res.Files {
			if f.Package == p {
				files = append(files, f)
			}
		}
		states[p] = PackageState(files)
	}
	want := map[string]State{"starship-lite": Conflict, "tmux": Missing}
	for _, p := range names {
		if _, ok := want[p]; !ok {
			want[p] = Linked
		}
		if states[p] != want[p] {
			t.Errorf("package %s is %v, want %v", p, states[p], want[p])
		}
	}
	// The one file of starship-lite is in the way: the starship link leads to the other package.
	sl := find(t, res, "starship-lite", ".config/starship.toml")
	dest, err := os.Readlink(filepath.Join(w.Home(world.Workbench), ".config/starship.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if sl.State != Conflict || sl.At != sl.Target || sl.Why != "a link to "+dest {
		t.Errorf("starship-lite: %+v, want a conflict on the link to %s", sl, dest)
	}
	if tmux := find(t, res, "tmux", ".tmux.conf"); tmux.State != Missing {
		t.Errorf("tmux: %v, want missing", tmux.State)
	}
	if len(res.Stale) != 0 {
		t.Errorf("stale = %v, want none", res.Stale)
	}
}

func TestConflictWorld(t *testing.T) {
	w, res := scanWorld(t, "conflict", workbench...)
	home := w.Home(world.Workbench)
	ghostty := find(t, res, "ghostty", ".config/ghostty/config")
	if ghostty.State != Conflict || ghostty.At != ghostty.Target || ghostty.Why != "a different file" {
		t.Errorf("ghostty config: %+v, want a different file in the way", ghostty)
	}
	if got := find(t, res, "git", ".gitconfig"); got.State != Same {
		t.Errorf(".gitconfig: %v, want same", got.State)
	}
	if got := find(t, res, "nvim", ".config/nvim/lua/plugins/lsp.lua"); got.State != Missing {
		t.Errorf("lsp.lua: %v, want missing", got.State)
	}
	if got := find(t, res, "ghostty", ".config/ghostty/themes/night"); got.Target != filepath.Join(home, ".config/ghostty/themes/night") || got.State != Linked {
		t.Errorf("themes/night: %+v, want linked", got)
	}
}

func TestLinksWorld(t *testing.T) {
	w, res := scanWorld(t, "links", workbench...)
	home := w.Home(world.Workbench)
	nvimFolder := filepath.Join(home, ".config/nvim")
	nvim := 0
	for _, f := range res.Files {
		if f.Package != "nvim" {
			continue
		}
		nvim++
		if f.State != Folded || f.At != nvimFolder {
			t.Errorf("%s: %v at %s, want folded at %s", f.Rel, f.State, f.At, nvimFolder)
		}
	}
	if nvim == 0 {
		t.Fatal("no nvim files scanned")
	}
	want := []Stale{{
		Path: filepath.Join(home, ".config/btop/gone.theme"),
		Dest: filepath.Join(w.Repo(world.Workbench), "btop/.config/btop/gone.theme"),
	}}
	if !reflect.DeepEqual(res.Stale, want) {
		t.Errorf("stale = %+v, want %+v", res.Stale, want)
	}
}

func TestConflictStates(t *testing.T) {
	cases := []struct {
		name string
		// setup makes the home state; the package has .config/app/rc and .config/app/alias.
		setup func(t *testing.T, f fixture)
		rel   string // default .config/app/rc
		want  State
		at    string // home-relative
		why   string
	}{
		{name: "nothing there", want: Missing},
		{name: "a parent is a file", setup: func(t *testing.T, f fixture) {
			mustWrite(t, filepath.Join(f.home, ".config"), "not a folder\n")
		}, want: Conflict, at: ".config", why: "a file where a folder is needed"},
		{name: "a parent is a link elsewhere", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config"), f.base+"/elsewhere")
		}, want: Conflict, at: ".config", why: "a link to " + "%BASE%/elsewhere"},
		{name: "a parent is a link to the package's folder", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config"), "../dotfiles/app/.config")
		}, want: Folded, at: ".config"},
		{name: "the target is a folder", setup: func(t *testing.T, f fixture) {
			if err := os.MkdirAll(filepath.Join(f.home, ".config/app/rc"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, want: Conflict, at: ".config/app/rc", why: "a folder"},
		{name: "a link to the source, absolute", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/rc"), filepath.Join(f.pkg, ".config/app/rc"))
		}, want: Linked},
		{name: "a link to the source, relative", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/rc"), "../../../dotfiles/app/.config/app/rc")
		}, want: Linked},
		{name: "a link to the same file by another path", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.base, "dotalias"), f.root)
			mustLink(t, filepath.Join(f.home, ".config/app/rc"), filepath.Join(f.base, "dotalias/app/.config/app/rc"))
		}, want: Linked},
		{name: "a link to nothing", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/rc"), "/nowhere/rc")
		}, want: Conflict, at: ".config/app/rc", why: "a link to /nowhere/rc"},
		{name: "a copy with the same bytes", setup: func(t *testing.T, f fixture) {
			mustWrite(t, filepath.Join(f.home, ".config/app/rc"), "one\n")
		}, want: Same},
		{name: "a copy with other bytes of the same size", setup: func(t *testing.T, f fixture) {
			mustWrite(t, filepath.Join(f.home, ".config/app/rc"), "two\n")
		}, want: Conflict, at: ".config/app/rc", why: "a different file"},
		{name: "a copy of another size", setup: func(t *testing.T, f fixture) {
			mustWrite(t, filepath.Join(f.home, ".config/app/rc"), "longer\n")
		}, want: Conflict, at: ".config/app/rc", why: "a different file"},
		{name: "a fifo", setup: func(t *testing.T, f fixture) {
			mustMkdirAll(t, filepath.Join(f.home, ".config/app"))
			if err := syscall.Mkfifo(filepath.Join(f.home, ".config/app/rc"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: Conflict, at: ".config/app/rc", why: "a special file"},
		{name: "a package link, through its own path", rel: ".config/app/alias", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/alias"), filepath.Join(f.pkg, ".config/app/alias"))
		}, want: Linked},
		{name: "a package link, copied", rel: ".config/app/alias", setup: func(t *testing.T, f fixture) {
			mustWrite(t, filepath.Join(f.home, ".config/app/alias"), "one\n")
		}, want: Conflict, at: ".config/app/alias", why: "a different file"},
		{name: "a package link, via a link to the file it points to", rel: ".config/app/alias", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/alias"), filepath.Join(f.pkg, ".config/app/rc"))
		}, want: Conflict, at: ".config/app/alias", why: "a link to " + "%PKG%/.config/app/rc"},
		{name: "a package link, relative", rel: ".config/app/alias", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/alias"), "../../../dotfiles/app/.config/app/alias")
		}, want: Linked},
		{name: "a link that loops", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config/app/rc"), "rc")
		}, want: Conflict, at: ".config/app/rc", why: "a link to rc"},
		{name: "a parent that loops", setup: func(t *testing.T, f fixture) {
			mustLink(t, filepath.Join(f.home, ".config"), ".config")
		}, want: Conflict, at: ".config", why: "a link to .config"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			if c.setup != nil {
				c.setup(t, f)
			}
			rel := c.rel
			if rel == "" {
				rel = ".config/app/rc"
			}
			got := find(t, f.scan(t), "app", rel)
			want := strings.NewReplacer("%BASE%", f.base, "%PKG%", f.pkg).Replace(c.why)
			if got.State != c.want {
				t.Fatalf("state = %v, want %v", got.State, c.want)
			}
			if c.at != "" && got.At != filepath.Join(f.home, c.at) {
				t.Errorf("at = %s, want %s", got.At, filepath.Join(f.home, c.at))
			}
			if want != "" && got.Why != want {
				t.Errorf("why = %q, want %q", got.Why, want)
			}
		})
	}
}

func TestHomeThatIsALink(t *testing.T) {
	f := newFixture(t)
	target := f.home + "-real"
	mustLink(t, filepath.Join(target, ".config/app/rc"), filepath.Join(f.pkg, ".config/app/rc"))
	if err := os.RemoveAll(f.home); err != nil {
		t.Fatal(err)
	}
	mustLink(t, f.home, target)
	if got := find(t, f.scan(t), "app", ".config/app/rc"); got.State != Linked {
		t.Errorf("rc through a linked home: %v, want linked", got.State)
	}
}

func TestUnreadableFolderIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every folder")
	}
	f := newFixture(t)
	mustWrite(t, filepath.Join(f.home, ".config/app/rc"), "one\n")
	locked := filepath.Join(f.home, ".config")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	_, err := Scan(f.home, f.root, []Package{{Name: "app", Dir: f.pkg}}, nil)
	if err == nil || !strings.Contains(err.Error(), locked) {
		t.Fatalf("err = %v, want one naming %s", err, locked)
	}
}

func TestStaleLinks(t *testing.T) {
	f := newFixture(t)
	// Into the repo, to nothing: stale. Outside the repo, to nothing: not ours to report.
	mustLink(t, filepath.Join(f.home, ".config/app/gone"), filepath.Join(f.root, "app/.config/app/gone"))
	mustLink(t, filepath.Join(f.home, ".config/app/outside"), filepath.Join(f.base, "missing-elsewhere"))
	mustLink(t, filepath.Join(f.home, ".config/app/inside-link"), filepath.Join(f.root, "app/.config/app/rc"))
	res := f.scan(t)
	want := []Stale{{
		Path: filepath.Join(f.home, ".config/app/gone"),
		Dest: filepath.Join(f.root, "app/.config/app/gone"),
	}}
	if !reflect.DeepEqual(res.Stale, want) {
		t.Errorf("stale = %+v, want %+v", res.Stale, want)
	}
}

func TestStaleSkipsFoldersReachedThroughLinks(t *testing.T) {
	f := newFixture(t)
	// .config/app is one link to the package's folder; the dead link inside it is not entered.
	mustLink(t, filepath.Join(f.home, ".config/app"), filepath.Join(f.pkg, ".config/app"))
	mustLink(t, filepath.Join(f.pkg, ".config/app/dead"), filepath.Join(f.root, "nowhere"))
	if res := f.scan(t); len(res.Stale) != 0 {
		t.Errorf("stale = %+v, want none", res.Stale)
	}
}

func TestFilesSkipsIgnoredAndOtherKinds(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{"README.md", "docs/README.md", ".DS_Store", ".git/config", "skip/x", "sub/x"} {
		mustWrite(t, filepath.Join(dir, rel), "x\n")
	}
	mustLink(t, filepath.Join(dir, "link"), "sub/x")
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := Files(Package{Name: "app", Dir: dir}, t.TempDir(), []string{".DS_Store", "skip/"})
	if err != nil {
		t.Fatal(err)
	}
	// README.md is ignored at the top only; the fifo and the empty folder give nothing.
	want := []string{"docs/README.md", "link", "sub/x"}
	if !slices.Equal(got, want) {
		t.Errorf("Files = %v, want %v", got, want)
	}
}

func TestScanChangesNothing(t *testing.T) {
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), "links")
	if err != nil {
		t.Fatal(err)
	}
	home := w.Home(world.Workbench)
	before := snapshot(t, home)
	res, err := Scan(home, w.Repo(world.Workbench), packagesIn(w.Repo(world.Workbench), workbench...), extra)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) == 0 {
		t.Fatal("nothing was scanned")
	}
	if after := snapshot(t, home); !reflect.DeepEqual(before, after) {
		t.Errorf("the home changed:\nbefore %v\nafter  %v", before, after)
	}
}

func TestPackageStateIsTheWorst(t *testing.T) {
	cases := []struct {
		name   string
		states []State
		want   State
	}{
		{"no files", nil, Linked},
		{"linked and folded", []State{Linked, Folded}, Folded},
		{"same and missing", []State{Same, Missing}, Missing},
		{"folded and conflict", []State{Folded, Conflict}, Conflict},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var files []File
			for _, s := range c.states {
				files = append(files, File{State: s})
			}
			if got := PackageState(files); got != c.want {
				t.Errorf("PackageState = %v, want %v", got, c.want)
			}
		})
	}
}

func TestStateNames(t *testing.T) {
	want := map[State]string{Linked: "linked", Folded: "folded", Same: "same", Missing: "missing", Conflict: "conflict", 9: "State(9)"}
	for s, name := range want {
		if got := s.String(); got != name {
			t.Errorf("State(%d).String() = %q, want %q", int(s), got, name)
		}
	}
}

// The home is a link, so ../dot/app/.bashrc from it opens deep/x/dot/app/.bashrc, the user's
// own file, not the package's file; the note link opens the user's own note.
func TestLinkIsJudgedByWhereItLeads(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "dot")
	mustWrite(t, filepath.Join(root, "app/.bashrc"), "one\n")
	mustWrite(t, filepath.Join(base, "deep/x/dot/app/.bashrc"), "mine\n")
	mustWrite(t, filepath.Join(base, "deep/x/dot/old/n"), "note\n")
	mustMkdirAll(t, filepath.Join(base, "deep/x/home"))
	mustLink(t, filepath.Join(base, "home"), "deep/x/home")
	mustLink(t, filepath.Join(base, "deep/x/home/.bashrc"), "../dot/app/.bashrc")
	mustLink(t, filepath.Join(base, "deep/x/home/note"), "../dot/old/n")
	res, err := Scan(filepath.Join(base, "home"), root, []Package{{Name: "app", Dir: filepath.Join(root, "app")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := find(t, res, "app", ".bashrc"); got.State != Conflict || got.Why != "a link to ../dot/app/.bashrc" {
		t.Errorf(".bashrc: %v %q, want a conflict on its link", got.State, got.Why)
	}
	if len(res.Stale) != 0 {
		t.Errorf("stale = %+v, want none: both links open the user's own files", res.Stale)
	}
}

// Without a linked home, the ".." after base/sl (a link to far/sub) goes to base/far, so the
// link opens base/far/dot/app/.bashrc and the dead link opens base/far/dot/app/gone.
func TestDotDotAfterALinkIsResolvedLikeTheSystem(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "dot")
	mustWrite(t, filepath.Join(root, "app/.bashrc"), "one\n")
	mustWrite(t, filepath.Join(base, "far/dot/app/.bashrc"), "mine\n")
	mustMkdirAll(t, filepath.Join(base, "far/sub"))
	mustLink(t, filepath.Join(base, "sl"), "far/sub")
	home := filepath.Join(base, "home")
	mustMkdirAll(t, home)
	// Not filepath.Join: it would clean the ".." away before the link is followed.
	mustLink(t, filepath.Join(home, ".bashrc"), base+"/sl/../dot/app/.bashrc")
	mustLink(t, filepath.Join(home, ".vimrc"), base+"/sl/../dot/app/gone")
	res, err := Scan(home, root, []Package{{Name: "app", Dir: filepath.Join(root, "app")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := find(t, res, "app", ".bashrc"); got.State != Conflict {
		t.Errorf(".bashrc: %v, want conflict: it opens far/dot/app/.bashrc", got.State)
	}
	if len(res.Stale) != 0 {
		t.Errorf("stale = %+v, want none: the dead link is outside the repo", res.Stale)
	}
}

// A package file that is a link is linked when it is named by another path to the same link.
func TestPackageLinkNamedThroughAFolderLink(t *testing.T) {
	f := newFixture(t)
	mustLink(t, filepath.Join(f.base, "appalias"), f.pkg)
	mustLink(t, filepath.Join(f.home, ".config/app/alias"), filepath.Join(f.base, "appalias/.config/app/alias"))
	if got := find(t, f.scan(t), "app", ".config/app/alias"); got.State != Linked {
		t.Errorf("alias: %v %q, want linked: it names the package's link by another path", got.State, got.Why)
	}
}

// The repo is reached through a link, and the dead link is into the real folder.
func TestStaleThroughALinkedRepo(t *testing.T) {
	base := t.TempDir()
	mustWrite(t, filepath.Join(base, "realdot/app/.config/app/rc"), "one\n")
	mustLink(t, filepath.Join(base, "dot"), "realdot")
	home := filepath.Join(base, "home")
	mustMkdirAll(t, home)
	mustLink(t, filepath.Join(home, ".config/app/gone"), "../../../realdot/app/.config/app/gone")
	res, err := Scan(home, filepath.Join(base, "dot"), []Package{{Name: "app", Dir: filepath.Join(base, "dot/app")}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Stale{{
		Path: filepath.Join(home, ".config/app/gone"),
		Dest: filepath.Join(base, "realdot/app/.config/app/gone"),
	}}
	if !reflect.DeepEqual(res.Stale, want) {
		t.Errorf("stale = %+v, want %+v", res.Stale, want)
	}
}

// Stale is only a link that andre or stow would have made: root/<package>/<its path in the
// home>. A package folder that is gone still counts.
func TestStaleIsOnlyWhatStowMade(t *testing.T) {
	f := newFixture(t)
	mustLink(t, filepath.Join(f.home, "tool"), filepath.Join(f.root, "app/scripts/gone.sh"))
	mustLink(t, filepath.Join(f.home, ".vimrc"), filepath.Join(f.root, "app/old/vimrc"))
	mustLink(t, filepath.Join(f.home, "todo"), filepath.Join(f.root, "TODO"))
	mustLink(t, filepath.Join(f.root, "ext"), filepath.Join(f.base, "unmounted"))
	mustLink(t, filepath.Join(f.home, ".config/app/usb"), filepath.Join(f.root, "ext/usb"))
	mustLink(t, filepath.Join(f.home, ".config/app/gone"), filepath.Join(f.root, "gone-pkg/.config/app/gone"))
	res := f.scan(t)
	want := []Stale{{
		Path: filepath.Join(f.home, ".config/app/gone"),
		Dest: filepath.Join(f.root, "gone-pkg/.config/app/gone"),
	}}
	if !reflect.DeepEqual(res.Stale, want) {
		t.Errorf("stale = %+v, want %+v", res.Stale, want)
	}
}

func TestStaleIgnoresSiblingFolderNamedLikeTheRoot(t *testing.T) {
	f := newFixture(t)
	mustLink(t, filepath.Join(f.home, ".config/app/old"), filepath.Join(f.base, "dotfiles-old/app/.config/app/old"))
	if res := f.scan(t); len(res.Stale) != 0 {
		t.Errorf("stale = %+v, want none: dotfiles-old is not in the repo", res.Stale)
	}
}

// A dead link at a package file's place is that file's Conflict, not also a stale link.
func TestDeadLinkAtAPackageFileIsOnlyAConflict(t *testing.T) {
	f := newFixture(t)
	dest := filepath.Join(f.root, "gone-pkg/.config/app/rc")
	mustLink(t, filepath.Join(f.home, ".config/app/rc"), dest)
	res := f.scan(t)
	if got := find(t, res, "app", ".config/app/rc"); got.State != Conflict || got.Why != "a link to "+dest {
		t.Errorf("rc: %v %q, want a conflict on the link", got.State, got.Why)
	}
	if len(res.Stale) != 0 {
		t.Errorf("stale = %+v, want none: the scan reports this file once", res.Stale)
	}
}

func TestLoopingLinkInTheHomeIsNotStale(t *testing.T) {
	f := newFixture(t)
	mustLink(t, filepath.Join(f.home, ".config/app/loop"), "loop")
	if res := f.scan(t); len(res.Stale) != 0 {
		t.Errorf("stale = %+v, want none: a loop is a conflict, not a dead link", res.Stale)
	}
}

// The home may hold any link; one that cannot be followed says nothing about the packages.
func TestUnreadableLinkDoesNotStopTheScan(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read everything")
	}
	f := newFixture(t)
	locked := filepath.Join(f.base, "locked")
	mustMkdirAll(t, locked)
	mustLink(t, filepath.Join(f.home, "myfiles"), filepath.Join(locked, "x/f"))
	mustLink(t, filepath.Join(f.home, "long"), strings.Repeat("n", 300))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	if res := f.scan(t); len(res.Stale) != 0 || len(res.Files) == 0 {
		t.Errorf("stale = %+v, %d files; want none stale and the files listed", res.Stale, len(res.Files))
	}
}

func TestScanRefusesHomeInTheRepo(t *testing.T) {
	f := newFixture(t)
	mustMkdirAll(t, filepath.Join(f.root, "home"))
	mustLink(t, filepath.Join(f.base, "homelink"), f.root)
	elsewhere := filepath.Join(f.base, "elsewhere")
	mustMkdirAll(t, elsewhere)
	app := []Package{{Name: "app", Dir: f.pkg}}
	cases := []struct {
		name string
		home string
		pkgs []Package
		ok   bool
	}{
		{"the home is the packages folder", f.root, app, false},
		{"the home is a link to the packages folder", filepath.Join(f.base, "homelink"), app, false},
		{"the home is inside the packages folder", filepath.Join(f.root, "home"), app, false},
		{"the home is a package folder", elsewhere, []Package{{Name: "elsewhere", Dir: elsewhere}}, false},
		{"the packages folder is inside the home", f.base, app, true},
		{"the home beside the packages folder", f.home, app, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Scan(c.home, f.root, c.pkgs, nil)
			if c.ok && err != nil {
				t.Errorf("Scan: %v, want no error", err)
			}
			if !c.ok && err == nil {
				t.Error("Scan returned no error, want one: links would be made in the repo")
			}
		})
	}
}

// fixture is one package with .config/app/rc and a link alias to it, and an empty home.
type fixture struct {
	base, root, pkg, home string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	base := t.TempDir()
	f := fixture{base: base, root: filepath.Join(base, "dotfiles"), home: filepath.Join(base, "home")}
	f.pkg = filepath.Join(f.root, "app")
	mustWrite(t, filepath.Join(f.pkg, ".config/app/rc"), "one\n")
	mustLink(t, filepath.Join(f.pkg, ".config/app/alias"), "rc")
	mustMkdirAll(t, f.home)
	return f
}

func (f fixture) scan(t *testing.T) Result {
	t.Helper()
	res, err := Scan(f.home, f.root, []Package{{Name: "app", Dir: f.pkg}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}
