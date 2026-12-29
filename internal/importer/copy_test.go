package importer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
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

// imported adds the package's copies of rels to a tree of the home, with their folders.
func imported(want map[string]string, pkg string, rels ...string) {
	for _, rel := range rels {
		at := "dotfiles/" + pkg + "/" + rel
		want[at] = want[rel]
		for dir := filepath.Dir(at); want[dir] == ""; dir = filepath.Dir(dir) {
			want[dir] = "drwxr-xr-x"
		}
	}
}

func TestImportFromTheEmptyWorld(t *testing.T) {
	for _, c := range []struct {
		name, pkg string
		chosen    []string
		links     map[string]string
	}{
		{"one file", "starship", []string{".config/starship.toml"}, map[string]string{
			".config/starship.toml": "../dotfiles/starship/.config/starship.toml",
		}},
		{"folder and files", "shell", []string{".config/lazygit", ".bashrc", ".profile"}, map[string]string{
			".bashrc": "dotfiles/shell/.bashrc", ".profile": "dotfiles/shell/.profile",
			".config/lazygit/config.yml": "../../dotfiles/shell/.config/lazygit/config.yml",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, p := worldPlace(t, "empty", c.pkg)
			rels := slices.Sorted(maps.Keys(c.links))
			for _, rel := range rels {
				mustDo(t, os.Chmod(filepath.Join(p.home, rel), 0o600))
				mustDo(t, os.Chtimes(filepath.Join(p.home, rel), old, old))
			}
			want := tree(t, p.home)
			maps.DeleteFunc(want, func(rel, _ string) bool { return strings.HasPrefix(rel, ".local") })
			pre := p.look(t, c.chosen...)
			var steps []string
			p.o.OnStep = func(done, total int, path string) {
				steps = append(steps, fmt.Sprintf("%d/%d %s", done, total, path))
			}
			res, err := p.copy(pre)
			mustDo(t, err)
			if !slices.Equal(res.Copied, rels) || len(steps) != len(rels) || steps[0] != fmt.Sprintf("1/%d %s", len(rels), rels[0]) {
				t.Errorf("copied %v, steps %v", res.Copied, steps)
			}
			originals := maps.Clone(want)
			imported(want, c.pkg, rels...)
			got := tree(t, p.home)
			maps.DeleteFunc(got, func(rel, _ string) bool { return strings.HasPrefix(rel, ".local") })
			sameTree(t, got, want)

			if len(res.Plan.Steps) != len(rels) || !res.Plan.Ready() {
				t.Fatalf("plan %+v", res.Plan)
			}
			rep := p.apply(t, res.Plan)
			for rel, to := range c.links {
				want[rel] = "-> " + to
				if got := tree(t, filepath.Join(rep.Backup, "home"))[rel]; got != originals[rel] {
					t.Errorf("the backup of %s is %q, want %q", rel, got, originals[rel])
				}
			}
			got = tree(t, p.home)
			maps.DeleteFunc(got, func(rel, _ string) bool { return strings.HasPrefix(rel, ".local") })
			sameTree(t, got, want)

			// The only copy left in the home's reach is the package's: undo keeps it.
			if err := res.Undo(); err == nil || !strings.Contains(err.Error(), "your home is linked to it") {
				t.Errorf("undo after apply: %v", err)
			}
			got = tree(t, p.home)
			maps.DeleteFunc(got, func(rel, _ string) bool { return strings.HasPrefix(rel, ".local") })
			sameTree(t, got, want)
		})
	}
}

func TestCopyOnlyAndUndo(t *testing.T) {
	p := threeFiles(t)
	before := tree(t, p.home)
	res, err := Copy(context.Background(), p.look(t, ".config"), p.src, p.pkg, false, true, p.o)
	mustDo(t, err)
	if res.Plan != nil || len(res.Copied) != 3 {
		t.Errorf("result %+v", res)
	}
	want := maps.Clone(before)
	imported(want, "nvim", ".config/a", ".config/b", ".config/d/c")
	sameTree(t, tree(t, p.home), want)
	mustDo(t, res.Undo())
	sameTree(t, tree(t, p.home), before)
	mustDo(t, res.Undo())
}

func TestUndoKeepsWhatIsNotItsOwn(t *testing.T) {
	p := threeFiles(t)
	res, err := p.copy(p.look(t, ".config"))
	mustDo(t, err)
	want := tree(t, p.home)
	edited := filepath.Join(p.pkg.Dir, ".config/a")
	write(t, edited, "file A") // the same size and time as the copy
	mustDo(t, os.Remove(filepath.Join(p.home, ".config/b")))
	err = res.Undo()
	if err == nil || !strings.Contains(err.Error(), edited+": it was edited since") ||
		!strings.Contains(err.Error(), ".config/b: the original cannot be found") {
		t.Errorf("undo: %v", err)
	}
	want["dotfiles/nvim/.config/a"] = strings.Replace(want["dotfiles/nvim/.config/a"], "file a", "file A", 1)
	delete(want, ".config/b")
	delete(want, "dotfiles/nvim/.config/d")
	delete(want, "dotfiles/nvim/.config/d/c")
	sameTree(t, tree(t, p.home), want)
}

// threeFiles is a place with .config/a, .config/b and .config/d/c to import.
func threeFiles(t *testing.T) place {
	t.Helper()
	p := newPlace(t)
	for rel, text := range map[string]string{"a": "file a", "b": "file b", "d/c": "file c"} {
		write(t, filepath.Join(p.home, ".config", rel), text)
	}
	p.makeLock(t)
	return p
}

func TestCopyFailsAtEachPlace(t *testing.T) {
	boom := errors.New("boom")
	for _, rel := range []string{".config/a", ".config/b", ".config/d/c"} {
		for _, what := range []string{"copy", "check", "place"} {
			for _, how := range []string{"error", "cancel"} {
				t.Run(what+" "+rel+" "+how, func(t *testing.T) {
					p := threeFiles(t)
					pre := p.look(t, ".config")
					before := tree(t, p.home)
					ctx, cancel := context.WithCancel(context.Background())
					defer cancel()
					want := boom
					p.o.hook = func(w, path string) error {
						if w != what || path != rel {
							return nil
						}
						if how == "cancel" {
							want = context.Canceled
							cancel()
							return nil
						}
						return boom
					}
					res, err := Copy(ctx, pre, p.src, p.pkg, false, false, p.o)
					if res != nil || !errors.Is(err, want) || !strings.HasSuffix(err.Error(), "(the package is as it was)") {
						t.Errorf("result %v, error %v", res, err)
					}
					sameTree(t, tree(t, p.home), before)
				})
			}
		}
	}
}

func TestCopyRefusesAChangedSource(t *testing.T) {
	for _, c := range []struct{ name, at, text string }{
		{"since the look", "", "file B, longer"},
		{"during the copy", "check", "file B, longer"},
		{"same size and time", "check", "file B"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := threeFiles(t)
			pre := p.look(t, ".config")
			before := tree(t, p.home)
			file := filepath.Join(p.home, ".config/b")
			change := func() { write(t, file, c.text) }
			if c.at == "" {
				change()
			}
			p.o.hook = func(what, path string) error {
				if what == c.at && path == ".config/b" {
					change()
				}
				return nil
			}
			if _, err := p.copy(pre); !errors.Is(err, ErrChanged) {
				t.Errorf("error %v", err)
			}
			before[".config/b"] = strings.Replace(before[".config/b"], "file b", c.text, 1)
			sameTree(t, tree(t, p.home), before)
		})
	}
}

func TestCopyNeverReplacesAFileOfThePackage(t *testing.T) {
	p := threeFiles(t)
	pre := p.look(t, ".config")
	want := tree(t, p.home)
	p.o.hook = func(what, path string) error {
		if what == "place" && path == ".config/b" {
			write(t, filepath.Join(p.pkg.Dir, path), "somebody else's")
		}
		return nil
	}
	if _, err := p.copy(pre); !errors.Is(err, ErrChanged) {
		t.Errorf("error %v", err)
	}
	write(t, filepath.Join(p.home, "model"), "somebody else's")
	want["dotfiles/nvim"], want["dotfiles/nvim/.config"] = "drwxr-xr-x", "drwxr-xr-x"
	want["dotfiles/nvim/.config/b"] = tree(t, p.home)["model"]
	mustDo(t, os.Remove(filepath.Join(p.home, "model")))
	sameTree(t, tree(t, p.home), want)
}

func TestSecretWorldNeedsAYes(t *testing.T) {
	_, p := worldPlace(t, "secret", "demo")
	pre := p.look(t, ".ssh/id_demo", ".config/demo", ".config/zed")
	wantTold(t, pre, "copy .config/demo/.env", "copy .config/zed/settings.json", "copy .ssh/id_demo")
	before := tree(t, p.home)
	_, err := p.copy(pre)
	if !errors.Is(err, ErrSecret) || !strings.Contains(err.Error(), ".config/demo/.env: an .env file") ||
		!strings.Contains(err.Error(), ".ssh/id_demo: an SSH key by its name") || strings.Contains(err.Error(), "zed") {
		t.Errorf("error %v", err)
	}
	sameTree(t, tree(t, p.home), before)

	res, err := Copy(context.Background(), pre, p.src, p.pkg, true, true, p.o)
	mustDo(t, err)
	imported(before, "demo", res.Copied...)
	if len(res.Copied) != 3 {
		t.Errorf("copied %v", res.Copied)
	}
	sameTree(t, tree(t, p.home), before)
}

func TestPlanCoversOnlyTheImport(t *testing.T) {
	p := threeFiles(t)
	// Not chosen: a missing link, a different file and a stale link of the same package.
	write(t, filepath.Join(p.pkg.Dir, ".missing"), "x")
	write(t, filepath.Join(p.pkg.Dir, ".other"), "x")
	write(t, filepath.Join(p.home, ".other"), "y")
	symlink(t, "dotfiles/nvim/.gone", filepath.Join(p.home, ".gone"))
	// Chosen: the same content, and another version.
	write(t, filepath.Join(p.pkg.Dir, ".config/a"), "file a")
	write(t, filepath.Join(p.pkg.Dir, ".config/b"), "theirs")
	res, err := p.copy(p.look(t, ".config"))
	mustDo(t, err)
	var steps []string
	for _, s := range res.Plan.Steps {
		steps = append(steps, s.Kind.String()+" "+s.Rel)
	}
	if want := []string{"back up and link .config/a", "back up and link .config/d/c"}; !slices.Equal(steps, want) {
		t.Errorf("steps %v, want %v", steps, want)
	}
	if len(res.Plan.Conflicts) != 1 || res.Plan.Conflicts[0].File.Rel != ".config/b" ||
		res.Plan.Conflicts[0].Answer != link.Unanswered || !res.Plan.Conflicts[0].CanKeepMine {
		t.Errorf("conflicts %+v", res.Plan.Conflicts)
	}
	if !slices.Equal(res.Copied, []string{".config/d/c"}) {
		t.Errorf("copied %v", res.Copied)
	}
}

// The links world has ~/.vimrc as a link into the old repo.
func TestImportTheFileOfAnOldRepo(t *testing.T) {
	for _, from := range []string{"home", "old repo"} {
		t.Run(from, func(t *testing.T) {
			w, p := worldPlace(t, "links", "vim")
			oldRepo := filepath.Join(w.Home(world.Workbench), "old-dotfiles")
			before := tree(t, oldRepo)
			dest, err := os.Readlink(filepath.Join(p.home, ".vimrc"))
			mustDo(t, err)
			chosen := ".vimrc"
			if from == "old repo" {
				p.src = Source{Dir: filepath.Join(oldRepo, "vim")}
				chosen = "."
			}
			pre := p.look(t, chosen)
			if from == "home" {
				wantTold(t, pre, "copy .vimrc")
				if pre.Items[0].LinkInto != filepath.Join(oldRepo, "vim/.vimrc") {
					t.Errorf("the link leads to %q", pre.Items[0].LinkInto)
				}
			} else {
				wantTold(t, pre, "skip .vim/__pycache__: junk: a cache folder", "copy .vimrc")
			}
			want := tree(t, p.home)
			res, err := p.copy(pre)
			mustDo(t, err)
			if res.Plan == nil || len(res.Plan.Conflicts) != 1 || res.Plan.Conflicts[0].Answer != link.KeepRepo || len(res.Plan.Steps) != 0 {
				t.Fatalf("plan %+v", res.Plan)
			}
			rep := p.apply(t, res.Plan)
			if got := tree(t, filepath.Join(rep.Backup, "home"))[".vimrc"]; got != "-> "+dest {
				t.Errorf("the backup is %q", got)
			}
			want["dotfiles/vim"] = "drwxr-xr-x"
			want["dotfiles/vim/.vimrc"] = want["old-dotfiles/vim/.vimrc"]
			want[".vimrc"] = "-> dotfiles/vim/.vimrc"
			got := tree(t, p.home)
			maps.DeleteFunc(got, func(rel, _ string) bool { return strings.HasPrefix(rel, ".local/state") })
			maps.DeleteFunc(want, func(rel, _ string) bool { return strings.HasPrefix(rel, ".local/state") })
			delete(got, ".local")
			delete(want, ".local")
			sameTree(t, got, want)
			sameTree(t, tree(t, oldRepo), before)
		})
	}
}

// Stowing is another action: what the home has at the other places is not in the plan.
func TestOldRepoLeavesTheRestOfTheHome(t *testing.T) {
	w, p := worldPlace(t, "empty", "shell")
	oldRepo := filepath.Join(w.Home(world.Workbench), "old-dotfiles")
	p.src = Source{Dir: filepath.Join(oldRepo, "shell")} // .bashrc is another file in the home, .zshrc is not there
	want := tree(t, p.home)
	res, err := p.copy(p.look(t, "."))
	mustDo(t, err)
	if res.Plan != nil {
		t.Errorf("plan %+v", res.Plan)
	}
	want["dotfiles/shell"] = "drwxr-xr-x"
	for _, rel := range []string{".bashrc", ".zshrc"} {
		want["dotfiles/shell/"+rel] = want["old-dotfiles/shell/"+rel]
	}
	sameTree(t, tree(t, p.home), want)
}

// at runs do once, before the part what of the file rel.
func (p *place) at(what, rel string, do func()) {
	done := false
	p.o.hook = func(w, path string) error {
		if w == what && path == rel && !done {
			done = true
			do()
		}
		return nil
	}
}

func wantErr(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Errorf("error %v, want %q in it", err, text)
	}
}

func TestUndoKeepsAnEditSavedMeanwhile(t *testing.T) {
	const rel = ".config/a"
	// An edit after the reading shows only in the file's time.
	late := func(t *testing.T, _ string, open *os.File) {
		_, err := open.WriteAt([]byte("file A"), 0)
		mustDo(t, err)
		at := syscall.NsecToTimeval(old.Add(time.Hour).UnixNano())
		mustDo(t, syscall.Futimes(int(open.Fd()), []syscall.Timeval{at, at}))
	}
	for _, c := range []struct {
		name, at string
		save     func(t *testing.T, file string, open *os.File)
	}{
		{"by rename, before the first check", "undo", func(t *testing.T, file string, _ *os.File) {
			write(t, file+".new", "file A")
			mustDo(t, os.Rename(file+".new", file))
		}},
		{"in place, before the first check", "undo", func(t *testing.T, file string, _ *os.File) { write(t, file, "file A") }},
		{"in an open file, after the first reading", "undo read", late},
		{"by rename, before the move", "undo move", func(t *testing.T, file string, _ *os.File) {
			write(t, file+".new", "file A")
			mustDo(t, os.Rename(file+".new", file))
		}},
		{"in place, before the move", "undo move", func(t *testing.T, file string, _ *os.File) { write(t, file, "file A") }},
		{"new file, after the move", "undo check", func(t *testing.T, file string, _ *os.File) { write(t, file, "file A") }},
		{"in an open file, after the move", "undo check", func(t *testing.T, _ string, open *os.File) {
			_, err := open.WriteAt([]byte("file A"), 0)
			mustDo(t, err)
			at := syscall.NsecToTimeval(old.UnixNano())
			mustDo(t, syscall.Futimes(int(open.Fd()), []syscall.Timeval{at, at}))
		}},
		{"in an open file, after the second reading", "undo checked", late},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := threeFiles(t)
			want := tree(t, p.home)
			file := filepath.Join(p.pkg.Dir, rel)
			var open *os.File
			p.at(c.at, rel, func() { c.save(t, file, open) })
			res, err := p.copy(p.look(t, ".config"))
			mustDo(t, err)
			open, err = os.OpenFile(file, os.O_WRONLY, 0)
			mustDo(t, err)
			defer open.Close()
			wantErr(t, res.Undo(), file+": it was edited since, so it is kept")
			imported(want, "nvim", rel)
			want["dotfiles/nvim/"+rel] = strings.Replace(want[rel], "file a", "file A", 1)
			if c.at == "undo read" || c.at == "undo checked" {
				want["dotfiles/nvim/"+rel] = strings.Replace(want["dotfiles/nvim/"+rel],
					fmt.Sprint(old.UnixNano()), fmt.Sprint(old.Add(time.Hour).UnixNano()), 1)
			}
			sameTree(t, tree(t, p.home), want)
		})
	}
}

// A kill can come at any step, so an edited copy has to be at its name in all of them.
func TestUndoNeverMovesAnEditedCopy(t *testing.T) {
	p := threeFiles(t)
	file := filepath.Join(p.pkg.Dir, ".config/a")
	res, err := p.copy(p.look(t, ".config"))
	mustDo(t, err)
	write(t, file, "file A")
	var steps []string
	res.hook = func(what, path string) error {
		if path == ".config/a" {
			steps = append(steps, what)
			if got, err := os.ReadFile(file); string(got) != "file A" {
				t.Errorf("at %q the edit is not at its name: %q, %v", what, got, err)
			}
		}
		return nil
	}
	wantErr(t, res.Undo(), file+": it was edited since, so it is kept")
	if want := []string{"undo", "undo read"}; !slices.Equal(steps, want) {
		t.Errorf("steps %q, want %q", steps, want)
	}
}

func TestUndoLeavesBothWhenTheNameIsTaken(t *testing.T) {
	p := threeFiles(t)
	file := filepath.Join(p.pkg.Dir, ".config/a")
	res, err := p.copy(p.look(t, ".config"))
	mustDo(t, err)
	res.hook = func(what, path string) error {
		if path != ".config/a" {
			return nil
		}
		if what == "undo move" {
			write(t, file, "first edit")
		}
		if what == "undo check" {
			write(t, file, "second edit")
		}
		return nil
	}
	wantErr(t, res.Undo(), "it is now "+filepath.Join(p.pkg.Dir, ".config", asidePrefix))
	aside, _ := filepath.Glob(filepath.Join(p.pkg.Dir, ".config", asidePrefix+"*"))
	if len(aside) != 1 {
		t.Fatalf("set aside: %v", aside)
	}
	for path, want := range map[string]string{file: "second edit", aside[0]: "first edit"} {
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("%s has %q, want %q", path, got, want)
		}
	}
	// The next import does not take the edit for a leftover.
	p.o.hook = nil
	p.later(time.Hour + time.Minute)
	before := tree(t, p.home)
	_, err = p.copy(p.look(t, ".config/b"))
	wantErr(t, err, aside[0]+" is an edited file that an interrupted undo set aside")
	sameTree(t, tree(t, p.home), before)
}

func TestUndoLeavesWhatTookAFoldersPlace(t *testing.T) {
	for _, c := range []struct {
		name, err string
		make      func(t *testing.T, d, home string)
		want      map[string]string
	}{
		{"file", "", func(t *testing.T, d, _ string) { mustDo(t, os.RemoveAll(d)); write(t, d, "mine") },
			map[string]string{"dotfiles/nvim/.config/d": fmt.Sprintf("-rw-r--r-- %q %d", "mine", old.UnixNano())}},
		{"link", "its folder was replaced by a link", func(t *testing.T, d, home string) {
			mustDo(t, os.Rename(d, filepath.Join(home, "moved")))
			symlink(t, filepath.Join(home, "moved"), d)
		}, map[string]string{"moved": "drwxr-xr-x", "moved/c": fmt.Sprintf("-rw-r--r-- %q %d", "file c", old.UnixNano()),
			"dotfiles/nvim/.config/d": "-> HOME/moved"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := threeFiles(t)
			want := tree(t, p.home)
			res, err := p.copy(p.look(t, ".config"))
			mustDo(t, err)
			c.make(t, filepath.Join(p.pkg.Dir, ".config/d"), p.home)
			if err := res.Undo(); c.err == "" {
				mustDo(t, err)
			} else {
				wantErr(t, err, c.err)
			}
			want["dotfiles/nvim"], want["dotfiles/nvim/.config"] = "drwxr-xr-x", "drwxr-xr-x"
			for rel, what := range c.want {
				want[rel] = strings.Replace(what, "HOME", p.home, 1)
			}
			sameTree(t, tree(t, p.home), want)
		})
	}
}

func TestUndoKeepsWhatIsNoLongerAFile(t *testing.T) {
	p := threeFiles(t)
	res, err := p.copy(p.look(t, ".config/a"))
	mustDo(t, err)
	at := filepath.Join(p.pkg.Dir, ".config/a")
	mustDo(t, os.Remove(at))
	symlink(t, "a.real", at)
	write(t, at+".real", "file a")
	before := tree(t, p.home)
	wantErr(t, res.Undo(), at+": something else is there now")
	sameTree(t, tree(t, p.home), before)
}

func TestCopyNeverLandsOutsideThePackage(t *testing.T) {
	for _, what := range []string{"check", "place", "placed"} {
		t.Run(what, func(t *testing.T) {
			p := threeFiles(t)
			want := tree(t, p.home)
			d, moved := filepath.Join(p.pkg.Dir, ".config/d"), filepath.Join(p.home, "moved")
			p.at(what, ".config/d/c", func() {
				mustDo(t, os.Rename(d, moved))
				symlink(t, moved, d)
			})
			res, err := Copy(context.Background(), p.look(t, ".config"), p.src, p.pkg, false, true, p.o)
			if res != nil || !errors.Is(err, ErrChanged) {
				t.Errorf("result %v, error %v", res, err)
			}
			for _, dir := range []string{"dotfiles/nvim", "dotfiles/nvim/.config", "moved"} {
				want[dir] = "drwxr-xr-x"
			}
			want["dotfiles/nvim/.config/d"] = "-> " + moved
			sameTree(t, tree(t, p.home), want)
		})
	}
}

func TestCopyRefusesALinkOnTheWay(t *testing.T) {
	p := threeFiles(t)
	pre := p.look(t, ".config")
	write(t, filepath.Join(p.repo, "other/x"), "x")
	symlink(t, "../other", filepath.Join(p.pkg.Dir, ".config"))
	before := tree(t, p.home)
	if _, err := p.copy(pre); !errors.Is(err, ErrChanged) {
		t.Errorf("error %v", err)
	}
	sameTree(t, tree(t, p.home), before)
}

func TestCopyRefusesAPathOutsideTheSource(t *testing.T) {
	p := threeFiles(t)
	write(t, filepath.Join(p.home, "../x"), "x")
	pre := &Preview{Items: []Item{{Rel: "../x", From: filepath.Join(p.home, "../x")}}}
	_, err := p.copy(pre)
	wantErr(t, err, "../x was looked at in another folder")
}

func TestCopySyncsTheParentOfEachNewFolder(t *testing.T) {
	p := threeFiles(t)
	var synced []string
	p.o.hook = func(what, path string) error {
		if what == "sync" {
			synced = append(synced, path)
		}
		return nil
	}
	_, err := p.copy(p.look(t, ".config/d"))
	mustDo(t, err)
	if want := []string{p.repo, p.pkg.Dir, p.pkg.Dir + "/.config", p.pkg.Dir + "/.config/d"}; !slices.Equal(synced, want) {
		t.Errorf("synced %v, want %v", synced, want)
	}
}

// later moves the clock of the clean-up on by d.
func (p *place) later(d time.Duration) {
	p.o.clock = func() time.Time { return time.Now().Add(d) }
}

func tempFile() string { return ".andre-" + rand.Text() + ".tmp" }

func TestCopyCleansUpAfterAKilledRun(t *testing.T) {
	p := threeFiles(t)
	p.later(time.Hour + time.Minute)
	in := func(rel string) string { return filepath.Join(p.pkg.Dir, rel) }
	journalled := tempFile()
	for _, rel := range []string{"sub/" + tempFile() + "/x", "sub/" + journalled, "../vim/" + tempFile(),
		"sub/.andre-notes.txt", "sub/.andre-notes.tmp", "sub/.andre-undo-notes.tmp", "sub/.andre-NOTES.tmp"} {
		write(t, in(rel), "x")
	}
	symlink(t, "x", in("sub/"+tempFile()))
	write(t, filepath.Join(p.o.State, "journal"), fmt.Sprintf(`{"Name":"\"%s\""}`+"\n", journalled))
	want := tree(t, p.home)
	write(t, in(tempFile()), "half a file")
	write(t, in("sub/"+tempFile()), "half a file")
	write(t, in("sub/"+asideName(sha256.Sum256([]byte("a copy")))), "a copy")

	pre := p.look(t, ".config/a")
	unlock, err := lock(p.o.State, p.o.Root)
	mustDo(t, err)
	before := tree(t, p.home)
	if _, err := p.copy(pre); !errors.Is(err, link.ErrLocked) {
		t.Errorf("while another andre runs: %v", err)
	}
	sameTree(t, tree(t, p.home), before)
	unlock()

	p.at("place", ".config/a", func() {
		if _, err := lock(p.o.State, p.o.Root); !errors.Is(err, link.ErrLocked) {
			t.Errorf("a copy does not hold the lock: %v", err)
		}
	})
	res, err := p.copy(pre)
	mustDo(t, err)
	imported(want, "nvim", ".config/a")
	sameTree(t, tree(t, p.home), want)

	unlock, err = lock(p.o.State, p.o.Root)
	mustDo(t, err)
	if err := res.Undo(); !errors.Is(err, link.ErrLocked) {
		t.Errorf("undo while another andre runs: %v", err)
	}
	unlock()
	mustDo(t, res.Undo())
}

// An andre with another State folder may be using them. They have the old time of their originals.
func TestCopyLeavesYoungTempFiles(t *testing.T) {
	p := threeFiles(t)
	copying, undoing := filepath.Join(p.pkg.Dir, tempFile()), filepath.Join(p.pkg.Dir, asideName(sha256.Sum256([]byte("a copy"))))
	write(t, copying, "half a file")
	write(t, undoing, "an edited copy")
	want := tree(t, p.home)
	p.later(time.Hour - time.Minute)
	_, err := p.copy(p.look(t, ".config/a"))
	mustDo(t, err)
	imported(want, "nvim", ".config/a")
	sameTree(t, tree(t, p.home), want)

	p.later(time.Hour + time.Minute)
	mustDo(t, os.Remove(undoing))
	_, err = p.copy(p.look(t, ".config/b"))
	mustDo(t, err)
	delete(want, "dotfiles/nvim/"+filepath.Base(copying))
	delete(want, "dotfiles/nvim/"+filepath.Base(undoing))
	imported(want, "nvim", ".config/b")
	sameTree(t, tree(t, p.home), want)
}

// An undo that is killed after it put an edit back leaves the edit under both names.
func TestCopyCleansUpAnEditThatIsBack(t *testing.T) {
	p := threeFiles(t)
	p.later(time.Hour + time.Minute)
	file := filepath.Join(p.pkg.Dir, ".config/x")
	write(t, file, "an edit")
	want := tree(t, p.home)
	mustDo(t, os.Link(file, filepath.Join(p.pkg.Dir, ".config", asideName(sha256.Sum256([]byte("a copy"))))))
	_, err := p.copy(p.look(t, ".config/a"))
	mustDo(t, err)
	imported(want, "nvim", ".config/a")
	sameTree(t, tree(t, p.home), want)
}

func TestTheLockIsTheOneOfLink(t *testing.T) {
	p := threeFiles(t)
	res, err := p.copy(p.look(t, ".config"))
	mustDo(t, err)
	unlock, err := lock(p.o.State, p.o.Root)
	mustDo(t, err)
	defer unlock()
	if _, err := link.Apply(p.home, res.Plan, link.Options{State: p.o.State, Now: now}); !errors.Is(err, link.ErrLocked) {
		t.Errorf("apply during an import: %v", err)
	}
}

func TestStateInTheRepoIsRefused(t *testing.T) {
	p := threeFiles(t)
	p.o.State = filepath.Join(p.repo, "state")
	before := tree(t, p.home)
	_, err := p.copy(p.look(t, ".config"))
	wantErr(t, err, "is in the repo")
	sameTree(t, tree(t, p.home), before)
}

func TestLinkHidesEachTempName(t *testing.T) {
	p := newPlace(t)
	x := rand.Text()
	for name, want := range map[string]bool{
		".andre-" + x + ".tmp": true, ".andre-" + x + "A7.tmp": true, asideName([sha256.Size]byte{}): true,
		".andre-" + x: false, "andre-" + x + ".tmp": false, ".andre-" + x + ".tmp.lua": false, ".andre.tmp": false,
		".andre-notes.tmp": false, ".andre-" + x[1:] + ".tmp": false, ".andre-" + strings.ToLower(x) + "x.tmp": false,
		".andre-undo-" + x + ".tmp": false, ".andre-undo-0a1b-" + x + ".tmp": false,
	} {
		write(t, filepath.Join(p.pkg.Dir, name), "x")
		listed, err := link.Files(p.pkg, p.home, nil)
		mustDo(t, err)
		if got := tempName.MatchString(name); got != want || got && slices.Contains(listed, name) {
			t.Errorf("%s: temporary %v, listed by link %v", name, got, slices.Contains(listed, name))
		}
	}
}

func TestAnUnreadableFileOfTheHomeIsNoReasonToStop(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	p := threeFiles(t)
	write(t, filepath.Join(p.pkg.Dir, ".other"), "x")
	write(t, filepath.Join(p.home, ".other"), "y")
	mustDo(t, os.Chmod(filepath.Join(p.home, ".other"), 0))
	res, err := p.copy(p.look(t, ".config"))
	mustDo(t, err)
	if len(res.Plan.Steps) != 3 || len(res.Plan.Conflicts) != 0 {
		t.Errorf("plan %+v", res.Plan)
	}
}

func TestALinkInTheHomeIsNotAnsweredInAdvance(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, ".config/x/AGENTS.md"), "rules")
	symlink(t, "AGENTS.md", filepath.Join(p.home, ".config/x/CLAUDE.md"))
	pre := p.look(t, ".config/x")
	wantTold(t, pre, "copy .config/x/AGENTS.md", "copy .config/x/CLAUDE.md: a link to AGENTS.md: it becomes its own copy")
	res, err := p.copy(pre)
	mustDo(t, err)
	if c := res.Plan.Conflicts; len(c) != 1 || c[0].File.Rel != ".config/x/CLAUDE.md" || c[0].Answer != link.Unanswered {
		t.Errorf("conflicts %+v", c)
	}
}

func TestALinkIsAnsweredOnlyForEqualContent(t *testing.T) {
	p := newPlace(t)
	oldFile := filepath.Join(p.home, "old/vim/.vimrc")
	write(t, oldFile, "x")
	write(t, filepath.Join(p.home, "old/.git/HEAD"), "x")
	symlink(t, "old/vim/.vimrc", filepath.Join(p.home, ".vimrc"))
	pre := p.look(t, ".vimrc")
	wantTold(t, pre, "copy .vimrc")
	p.o.OnStep = func(int, int, string) { write(t, oldFile, "edited after the copy") }
	res, err := p.copy(pre)
	mustDo(t, err)
	if c := res.Plan.Conflicts; len(c) != 1 || c[0].Answer != link.Unanswered {
		t.Errorf("conflicts %+v", c)
	}
}

func TestPlanNeedsEveryFile(t *testing.T) {
	p := threeFiles(t)
	pre := p.look(t, ".config")
	before := tree(t, p.home)
	p.o.OnStep = func(done, total int, _ string) {
		if done == total {
			mustDo(t, os.Remove(filepath.Join(p.pkg.Dir, ".config/b")))
		}
	}
	if _, err := p.copy(pre); !errors.Is(err, ErrChanged) {
		t.Errorf("error %v", err)
	}
	sameTree(t, tree(t, p.home), before)
}
