package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/link"
)

var now = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// old is the mtime of the files that tests write, so that a copy with a new one shows.
var old = time.Date(2025, 6, 7, 8, 9, 10, 0, time.UTC)

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	mustDo(t, os.MkdirAll(filepath.Dir(path), 0o755))
	mustDo(t, os.WriteFile(path, []byte(text), 0o644))
	mustDo(t, os.Chtimes(path, old, old))
}

func symlink(t *testing.T, to, at string) {
	t.Helper()
	mustDo(t, os.MkdirAll(filepath.Dir(at), 0o755))
	mustDo(t, os.Symlink(to, at))
}

// tree lists everything under root: mode, bytes and mtime of a file, where a link leads.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	mustDo(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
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
			out[rel] = fmt.Sprintf("%v %q %d", fi.Mode(), data, fi.ModTime().UnixNano())
			return err
		}
		out[rel] = fi.Mode().String()
		return nil
	}))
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

// place is a home with a repo in it, as an import sees them.
type place struct {
	home, repo string
	pkg        link.Package
	all        []link.Package
	src        Source
	o          Options
}

func placeAt(home, pkg string) place {
	p := place{home: home, repo: filepath.Join(home, "dotfiles"), src: Source{Dir: home, Home: true}}
	p.pkg = p.packageNamed(pkg)
	p.all = []link.Package{p.pkg}
	p.o = Options{
		Home: home, Root: p.repo, State: filepath.Join(home, ".local/state/andre"),
		ConfigFile: filepath.Join(home, ".config/andre/config.yml"),
		Ignore:     []string{".DS_Store", "__pycache__", "private/"}, Now: now,
	}
	return p
}

func (p place) packageNamed(name string) link.Package {
	return link.Package{Name: name, Dir: filepath.Join(p.repo, name)}
}

// newPlace is a small home with an empty repo and no package folder yet.
func newPlace(t *testing.T) place {
	t.Helper()
	p := placeAt(filepath.Join(t.TempDir(), "home"), "nvim")
	write(t, filepath.Join(p.repo, "andre.yml"), "packages: .\n")
	return p
}

func worldPlace(t *testing.T, scenario, pkg string) (world.World, place) {
	t.Helper()
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	mustDo(t, err)
	p := placeAt(w.Home(world.Workbench), pkg)
	mustDo(t, os.MkdirAll(p.repo, 0o755)) // the empty scenario has none
	p.makeLock(t)
	return w, p
}

// makeLock makes the lock before the test looks at the home: a copy makes it when it is missing.
func (p place) makeLock(t *testing.T) { write(t, filepath.Join(p.o.State, "lock"), "") }

func (p place) look(t *testing.T, chosen ...string) *Preview {
	t.Helper()
	pre, err := Look(context.Background(), p.src, chosen, p.pkg, p.all, p.o)
	mustDo(t, err)
	return pre
}

func (p place) copy(pre *Preview) (*Result, error) {
	return Copy(context.Background(), pre, p.src, p.pkg, false, false, p.o)
}

func (p place) apply(t *testing.T, plan *link.Plan) link.Report {
	t.Helper()
	rep, err := link.Apply(p.home, plan, link.Options{State: p.o.State, Now: now})
	mustDo(t, err)
	return rep
}

// told is each item as "verdict rel: why".
func told(pre *Preview) []string {
	var out []string
	for _, it := range pre.Items {
		s := it.Verdict.String() + " " + it.Rel
		if it.Why != "" {
			s += ": " + it.Why
		}
		out = append(out, s)
	}
	return out
}

func wantTold(t *testing.T, pre *Preview, want ...string) {
	t.Helper()
	if got := told(pre); !slices.Equal(got, want) {
		t.Errorf("items:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

func TestLookListsEachFileOnce(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, ".config/nvim/init.lua"), "12345")
	write(t, filepath.Join(p.home, ".config/nvim/lua/a.lua"), "123")
	write(t, filepath.Join(p.home, ".vimrc"), "1")
	write(t, filepath.Join(p.home, "old/real"), "1234567")
	symlink(t, "../../old/real", filepath.Join(p.home, ".config/nvim/linked"))
	write(t, filepath.Join(p.pkg.Dir, ".vimrc"), "1")
	write(t, filepath.Join(p.pkg.Dir, ".config/nvim/init.lua"), "other")
	write(t, filepath.Join(p.repo, "vim/.vimrc"), "x")
	p.all = append(p.all, p.packageNamed("vim"))
	before := tree(t, p.home)

	pre := p.look(t, ".vimrc", ".config/nvim/lua", ".config/nvim/", ".config/nvim/lua/a.lua", ".vimrc")
	wantTold(t, pre, "differs .config/nvim/init.lua", "copy .config/nvim/linked: a link to ../../old/real: it becomes its own copy", "copy .config/nvim/lua/a.lua", "already there .vimrc")
	if pre.Bytes != 10 {
		t.Errorf("%d bytes to copy, want 10", pre.Bytes)
	}
	if it := pre.Items[1]; it.LinkInto != filepath.Join(p.home, "old/real") || it.Size != 7 {
		t.Errorf("the link is %+v", it)
	}
	if got := pre.Items[3].Others; !slices.Equal(got, []string{"vim"}) {
		t.Errorf("other packages with .vimrc: %v", got)
	}
	if got := pre.Items[2]; got.Others != nil || got.LinkInto != "" || got.From != filepath.Join(p.home, ".config/nvim/lua/a.lua") {
		t.Errorf("a.lua is %+v", got)
	}
	sameTree(t, tree(t, p.home), before)
}

func TestLookRefuses(t *testing.T) {
	const f = ".config/x"
	home := func(p place, rel string) string { return filepath.Join(p.home, rel) }
	for _, c := range []struct {
		name   string
		make   func(t *testing.T, p place)
		chosen string
		want   func(p place) string // after "refuse "; one item
	}{
		{"pipe", func(t *testing.T, p place) {
			mustDo(t, os.MkdirAll(home(p, ".config"), 0o755))
			mustDo(t, syscall.Mkfifo(home(p, f), 0o644))
		}, ".config", func(place) string { return f + ": a pipe, not a file" }},
		{"socket", func(t *testing.T, p place) {
			mustDo(t, os.MkdirAll(home(p, ".config"), 0o755))
			t.Chdir(home(p, ".config")) // a socket's path has a short limit
			s, err := net.Listen("unix", "x")
			mustDo(t, err)
			t.Cleanup(func() { s.Close() })
		}, f, func(place) string { return f + ": a socket, not a file" }},
		{"device", func(t *testing.T, p place) { symlink(t, "/dev/null", home(p, f)) }, f,
			func(place) string { return f + ": a device, not a file" }},
		{"config", func(t *testing.T, p place) { write(t, p.o.ConfigFile, "repo: x\n") }, ".config",
			func(place) string {
				return ".config/andre/config.yml: andre's own config: it belongs to this machine only"
			}},
		{"link to config", func(t *testing.T, p place) {
			write(t, p.o.ConfigFile, "repo: x\n")
			symlink(t, "andre/config.yml", home(p, f))
		}, f, func(place) string { return f + ": andre's own config: it belongs to this machine only" }},
		{"state", func(t *testing.T, p place) { write(t, filepath.Join(p.o.State, "backup/x"), "x") }, ".local",
			func(place) string {
				return ".local/state/andre: andre's own state folder: it belongs to this machine only"
			}},
		{"in the state", func(t *testing.T, p place) { write(t, filepath.Join(p.o.State, "backup/x"), "x") }, ".local/state/andre/backup/x",
			func(place) string {
				return ".local/state/andre/backup/x: andre's own state folder: it belongs to this machine only"
			}},
		{"the repo", func(*testing.T, place) {}, ".", func(place) string { return "dotfiles: the dotfiles repo itself" }},
		{"in the repo", func(*testing.T, place) {}, "dotfiles/andre.yml",
			func(p place) string {
				return "dotfiles/andre.yml: it is already in the repo: " + p.repo + "/andre.yml"
			}},
		{"link into another package", func(t *testing.T, p place) {
			write(t, filepath.Join(p.repo, "zed", f), "x")
			symlink(t, "../dotfiles/zed/"+f, home(p, f))
		}, f, func(p place) string { return f + ": it is already in the repo: " + p.repo + "/zed/" + f }},
		{"folder link into another package", func(t *testing.T, p place) {
			write(t, filepath.Join(p.repo, "zed", f), "x")
			symlink(t, "dotfiles/zed/.config", home(p, ".config"))
		}, f, func(p place) string { return f + ": it is already in the repo: " + p.repo + "/zed/" + f }},
		{"up", func(t *testing.T, p place) { write(t, filepath.Join(p.home, "../secret"), "x") }, ".config/../../secret",
			func(p place) string { return ".config/../../secret: it is not a path inside " + p.home }},
		{"absolute", func(*testing.T, place) {}, "/etc/passwd",
			func(p place) string { return "/etc/passwd: it is not a path inside " + p.home }},
		{"empty", func(*testing.T, place) {}, "", func(p place) string { return ": it is not a path inside " + p.home }},
		{"behind a link", func(t *testing.T, p place) {
			write(t, home(p, "old/x"), "x")
			symlink(t, "old", home(p, ".config"))
		}, f, func(place) string {
			return f + ": it is behind the link .config: import it from the folder that leads to"
		}},
		{"link to a folder", func(t *testing.T, p place) {
			write(t, home(p, "old/x"), "x")
			symlink(t, "../old", home(p, f))
		}, f, func(p place) string {
			return f + ": a link to the folder " + home(p, "old") + ": import the files from there"
		}},
		{"dangling", func(t *testing.T, p place) { symlink(t, "gone", home(p, f)) }, f,
			func(place) string { return f + ": a link that leads nowhere: gone" }},
		{"missing", func(*testing.T, place) {}, f, func(place) string { return f + ": it is not there" }},
		{"package has a file for a folder", func(t *testing.T, p place) {
			write(t, home(p, f), "x")
			write(t, filepath.Join(p.pkg.Dir, ".config"), "x")
		}, f, func(place) string { return f + ": nvim has a file at .config, where a folder is needed" }},
		{"package has a folder for a file", func(t *testing.T, p place) {
			write(t, home(p, f), "x")
			write(t, filepath.Join(p.pkg.Dir, f, "y"), "x")
		}, f, func(place) string { return f + ": nvim has a folder there" }},
		{"unreadable", func(t *testing.T, p place) {
			if os.Geteuid() == 0 {
				t.Skip("root reads everything")
			}
			write(t, home(p, f), "x")
			mustDo(t, os.Chmod(home(p, f), 0))
		}, f, func(place) string { return f + ": it cannot be read: permission denied" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := newPlace(t)
			c.make(t, p)
			pre := p.look(t, c.chosen)
			wantTold(t, pre, "refuse "+c.want(p))
			res, err := p.copy(pre)
			mustDo(t, err)
			if len(res.Copied) != 0 || !res.Plan.Empty() || exists(filepath.Join(p.pkg.Dir, f)) && !strings.HasPrefix(c.name, "package") {
				t.Errorf("something was imported: %+v", res)
			}
		})
	}
}

func TestLookSkips(t *testing.T) {
	p := newPlace(t)
	dir := filepath.Join(p.home, ".config/nvim")
	for _, rel := range []string{
		".DS_Store", "a.swp", "a.lua~", "x.log", ".bash_history", ".zsh_history", ".python_history", ".lesshst", "agent.sock",
		".git/HEAD", "node_modules/m/i.js", "__pycache__/a.pyc", "cache/x", "m/Cache/x", ".cache/x",
		"private/x", ".gitignore", "lazy-lock.json", "init.lua",
	} {
		write(t, filepath.Join(dir, rel), "x")
	}
	write(t, filepath.Join(p.pkg.Dir, ".config/nvim/linked"), "x")
	symlink(t, "../../dotfiles/nvim/.config/nvim/linked", filepath.Join(dir, "linked"))
	const n = " .config/nvim/"
	wantTold(t, p.look(t, ".config"),
		"skip"+n+".DS_Store: junk: Finder's own file",
		"skip"+n+".bash_history: junk: a history file",
		"skip"+n+".cache: junk: a cache folder",
		"skip"+n+".git: junk: a git folder",
		"skip"+n+".gitignore: stow's built-in ignore list leaves it out",
		"skip"+n+".lesshst: junk: a history file",
		"skip"+n+".python_history: junk: a history file",
		"skip"+n+".zsh_history: junk: a history file",
		"skip"+n+"__pycache__: junk: a cache folder",
		"skip"+n+"a.lua~: junk: an editor's backup file",
		"skip"+n+"a.swp: junk: an editor's swap file",
		"skip"+n+"agent.sock: junk: a socket",
		"skip"+n+"cache: junk: a cache folder",
		"copy"+n+"init.lua",
		"copy"+n+"lazy-lock.json",
		"skip"+n+"linked: already linked to nvim",
		"skip"+n+"m/Cache: junk: a cache folder",
		"skip"+n+"node_modules: junk: installed packages",
		"skip"+n+"private: andre.yml ignores \"private/\"",
		"skip"+n+"x.log: junk: a log",
	)

	// By its own path junk is copied, also beside its folder; what the package ignores never is.
	wantTold(t, p.look(t, ".config/nvim/x.log", ".config/nvim/cache", ".config/nvim/.DS_Store", ".config/nvim/lua"),
		"skip"+n+".DS_Store: andre.yml ignores \".DS_Store\"",
		"copy"+n+"cache/x: junk: a cache folder",
		"refuse"+n+"lua: it is not there",
		"copy"+n+"x.log: junk: a log",
	)
	if got := told(p.look(t, ".config", ".config/nvim/x.log")); !slices.Contains(got, "copy"+n+"x.log: junk: a log") {
		t.Errorf("x.log was chosen by name and with its folder: %v", got)
	}

	write(t, filepath.Join(p.pkg.Dir, ".stow-local-ignore"), "init.*\n")
	wantTold(t, p.look(t, ".config/nvim/init.lua"), "skip"+n+"init.lua: the .stow-local-ignore of nvim leaves it out")
}

func TestLookSkipsAFoldedFolder(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.pkg.Dir, ".config/nvim/init.lua"), "x")
	symlink(t, "../dotfiles/nvim/.config/nvim", filepath.Join(p.home, ".config/nvim"))
	wantTold(t, p.look(t, ".config/nvim"), "skip .config/nvim: already linked to nvim")
	wantTold(t, p.look(t, ".config/nvim/init.lua"), "skip .config/nvim/init.lua: already linked to nvim")
}

func TestLookStopsWhenCancelled(t *testing.T) {
	p := newPlace(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Look(ctx, p.src, []string{"."}, p.pkg, p.all, p.o); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v", err)
	}
}

func TestLookLeavesTheRepoOut(t *testing.T) {
	p := newPlace(t)
	p.o.Root = filepath.Join(p.repo, "packages")
	p.pkg = link.Package{Name: "nvim", Dir: filepath.Join(p.o.Root, "nvim")}
	p.all = nil
	mustDo(t, os.MkdirAll(p.o.Root, 0o755))
	write(t, filepath.Join(p.repo, "notes/plan.md"), "x")
	write(t, filepath.Join(p.repo, "vim/.env"), "x")
	write(t, filepath.Join(p.home, "mine"), "x")

	// The home: also what is beside the packages folder is the repo's.
	wantTold(t, p.look(t, "dotfiles/notes/plan.md"),
		"refuse dotfiles/notes/plan.md: it is already in the repo: "+p.repo+"/notes/plan.md")

	// Another source with the repo in it.
	p.src = Source{Dir: filepath.Dir(p.home)}
	wantTold(t, p.look(t, "."), "skip home/dotfiles: the dotfiles repo itself", "copy home/mine")
	wantTold(t, p.look(t, "home/dotfiles/notes"), "skip home/dotfiles/notes: the dotfiles repo itself")
	pre := p.look(t, "home/dotfiles/vim/.env")
	wantTold(t, pre, "skip home/dotfiles/vim/.env: it is already in the repo: "+p.repo+"/vim/.env")
	// internal/app looks at the repo's own files this way to find secrets.
	if pre.Items[0].Secret != "an .env file" {
		t.Errorf("secret %q", pre.Items[0].Secret)
	}
}

func TestLookRefusesAndresOwnFromAnotherSource(t *testing.T) {
	p := newPlace(t)
	p.src = Source{Dir: filepath.Join(p.home, "old")}
	write(t, filepath.Join(p.src.Dir, ".config/andre/config.yml"), "x")
	write(t, filepath.Join(p.src.Dir, ".local/state/andre/lock"), "x")
	wantTold(t, p.look(t, "."),
		"refuse .config/andre/config.yml: andre's own config: it belongs to this machine only",
		"refuse .local/state/andre: andre's own state folder: it belongs to this machine only")
}

func TestLookRefusesAPackageOutsideThePackagesFolder(t *testing.T) {
	p := newPlace(t)
	for _, dir := range []string{p.repo, filepath.Join(p.home, "elsewhere"), p.repo + "-2/nvim"} {
		p.pkg.Dir = dir
		_, err := Look(context.Background(), p.src, []string{"."}, p.pkg, p.all, p.o)
		wantErr(t, err, "is not in the packages folder")
	}
}

func TestLookSkipsStowsIgnoreList(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, ".stow-local-ignore"), "x")
	wantTold(t, p.look(t, ".stow-local-ignore"),
		"skip .stow-local-ignore: stow's ignore list, not a dotfile: copy it by hand to use its rules")
}

func TestLookComparesWithThePackage(t *testing.T) {
	p := newPlace(t)
	for _, rel := range []string{"hard", "soft", "sized", "sized2"} {
		write(t, filepath.Join(p.home, rel), "1234")
	}
	mustDo(t, os.MkdirAll(p.pkg.Dir, 0o755))
	mustDo(t, os.Link(filepath.Join(p.home, "hard"), filepath.Join(p.pkg.Dir, "hard")))
	write(t, filepath.Join(p.pkg.Dir, "soft.real"), "1234")
	symlink(t, "soft.real", filepath.Join(p.pkg.Dir, "soft"))
	want := []string{"already there hard", "differs soft"}
	chosen := []string{"hard", "soft"}
	if os.Geteuid() != 0 {
		// Unreadable, so only a look at the size can tell.
		write(t, filepath.Join(p.pkg.Dir, "sized"), "12345")
		write(t, filepath.Join(p.pkg.Dir, "sized2"), "1234")
		mustDo(t, os.Chmod(filepath.Join(p.pkg.Dir, "sized"), 0))
		mustDo(t, os.Chmod(filepath.Join(p.pkg.Dir, "sized2"), 0))
		want = []string{"already there hard", "differs sized", "refuse sized2: it cannot be read: permission denied", "differs soft"}
		chosen = append(chosen, "sized", "sized2")
	}
	wantTold(t, p.look(t, chosen...), want...)
}

func TestLookTellsEachItem(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, ".config/a"), "x")
	write(t, filepath.Join(p.home, ".config/b.log"), "x")
	var steps []string
	p.o.OnStep = func(done, total int, path string) {
		steps = append(steps, fmt.Sprintf("%d/%d %s", done, total, path))
	}
	p.look(t, ".config", "gone")
	if want := []string{"1/0 .config/a", "2/0 .config/b.log", "3/0 gone"}; !slices.Equal(steps, want) {
		t.Errorf("steps %v, want %v", steps, want)
	}
}
