package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/repo"
)

func symlink(t *testing.T, dest, path string) {
	t.Helper()
	if err := os.Symlink(dest, path); err != nil {
		t.Fatal(err)
	}
}

func fifo(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatal(err)
	}
}

// entries lists as "name package state", with a slash after a folder and the junk and secret.
func entries(t *testing.T, a App, s *Snapshot, dir string, all bool) []string {
	t.Helper()
	found, err := a.List(context.Background(), s, dir, all)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range found {
		text := e.Name
		if e.Dir {
			text += "/"
		}
		if e.Link {
			text += "@"
		}
		if e.Package != "" {
			text += " " + e.Package + " " + e.State.String()
		}
		for _, x := range []string{e.Junk, e.Secret} {
			if x != "" {
				text += " (" + x + ")"
			}
		}
		out = append(out, text)
	}
	return out
}

func TestList(t *testing.T) {
	w := newWorld(t, "conflict")
	a := appOn(t, w, world.Workbench)
	home := a.Paths.Home
	fifo(t, filepath.Join(home, ".pipe"))
	symlink(t, ".loop", filepath.Join(home, ".loop"))
	symlink(t, "old-dotfiles/vim", filepath.Join(home, ".vimstuff"))
	write(t, filepath.Join(home, ".env"), "A=1\n")
	s := load(t, a)
	equal(t, "the home", entries(t, a, s, "~", false), []string{".config/", ".ssh/", ".vimstuff/@",
		".aerospace.toml@ aerospace linked", ".bashrc@ bash linked", ".env (an .env file)", ".gitconfig git same", ".inputrc", ".loop@", ".profile@ bash linked"})
	all := entries(t, a, s, home, true)
	for _, want := range []string{".cache/ (a cache)", "Documents/", "dotfiles/", ".pipe (a socket, pipe or device)"} {
		if !slices.Contains(all, want) {
			t.Errorf("all: no %q in %q", want, all)
		}
	}
	if !slices.ContainsFunc(all, func(e string) bool { return strings.HasPrefix(e, ".bash_history (a history file)") }) {
		t.Errorf("all: no history in %q", all)
	}
	equal(t, "a folder in the home", entries(t, a, s, "~/.config/ghostty", false), []string{"themes/", "config ghostty conflict"})
	equal(t, "an old package", entries(t, a, s, "~/old-dotfiles/misc", false), []string{".config/"})
	equal(t, "a package", entries(t, a, s, "~/dotfiles/git", false), []string{".gitconfig git same"})

	found, err := a.List(context.Background(), s, "~/.config/ghostty", false)
	if err != nil {
		t.Fatal(err)
	}
	e := found[1]
	fi, _ := os.Stat(filepath.Join(home, ".config/ghostty/config"))
	if e.Rel != ".config/ghostty/config" || e.Path != filepath.Join(home, e.Rel) || e.Size != fi.Size() || !e.Mod.Equal(fi.ModTime()) {
		t.Errorf("got %+v", e)
	}

	s = load(t, appOn(t, newWorld(t, "links"), world.Workbench))
	a = s.app
	if got := entries(t, a, s, "~/.config", false); !slices.Contains(got, "nvim/@ nvim folded") {
		t.Errorf("a linked folder: %q", got)
	}
	equal(t, "inside it", entries(t, a, s, "~/.config/nvim", false), []string{"lua/", "init.lua nvim folded"})
}

func TestListErrors(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	closed := filepath.Join(a.Paths.Home, "closed")
	if err := os.Mkdir(closed, 0); err != nil {
		t.Fatal(err)
	}
	symlink(t, "loop", filepath.Join(a.Paths.Home, "loop"))
	for dir, want := range map[string]string{
		"~/nope": "~/nope is not there", "~/.bashrc": "is not a folder", "~/loop": "leads back to itself", "x": "not a full path", "~/closed": "no permission",
	} {
		if dir == "~/closed" && os.Getuid() == 0 {
			continue
		}
		if _, err := a.List(context.Background(), s, dir, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", dir, err, want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.List(ctx, s, "~", false); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestPreview(t *testing.T) {
	home := t.TempDir()
	a := App{}
	a.Paths.Home = home
	write(t, filepath.Join(home, "text"), "héllo\n")
	write(t, filepath.Join(home, "zero"), "ab\x00cd")
	write(t, filepath.Join(home, "latin"), "h\xe9llo\n")
	write(t, filepath.Join(home, "huge"), strings.Repeat("x", 1<<20))
	symlink(t, "text", filepath.Join(home, "link"))
	symlink(t, "loop", filepath.Join(home, "loop"))
	symlink(t, "nowhere", filepath.Join(home, "dead"))
	fifo(t, filepath.Join(home, "pipe"))
	symlink(t, "pipe", filepath.Join(home, "topipe"))
	l, err := net.Listen("unix", filepath.Join(home, "s"))
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	for _, c := range []struct {
		name   string
		max    int
		text   string
		binary bool
		cut    bool
		link   string
		kind   fs.FileMode
		size   int64
	}{
		{"text", 100, "héllo\n", false, false, "", 0, 7},
		{"text", 7, "héllo\n", false, false, "", 0, 7},
		{"text", 2, "h", false, true, "", 0, 7}, // not half of the é
		{"text", 3, "hé", false, true, "", 0, 7},
		{"text", -1, "", false, true, "", 0, 7},
		{"zero", 100, "", true, false, "", 0, 5},
		{"latin", 100, "", true, false, "", 0, 6},
		{"huge", 10, "xxxxxxxxxx", false, true, "", 0, 1 << 20},
		{"link", 100, "héllo\n", false, false, "text", 0, 7},
		{"loop", 100, "", false, false, "loop", fs.ModeSymlink, 4},
		{"dead", 100, "", false, false, "nowhere", fs.ModeSymlink, 7},
		{"pipe", 100, "", false, false, "", fs.ModeNamedPipe, 0},
		{"topipe", 100, "", false, false, "pipe", fs.ModeNamedPipe, 0},
		{"s", 100, "", false, false, "", fs.ModeSocket, 0},
	} {
		t.Run(fmt.Sprintf("%s/%d", c.name, c.max), func(t *testing.T) {
			type result struct {
				p   Preview
				err error
			}
			done := make(chan result, 1)
			go func() {
				p, err := a.Preview("~/"+c.name, c.max)
				done <- result{p, err}
			}()
			select {
			case r := <-done:
				p := r.p
				if r.err != nil || !bytes.Equal(p.Text, []byte(c.text)) || p.Binary != c.binary || p.Cut != c.cut ||
					p.Link != c.link || p.Mode.Type() != c.kind || p.Size != c.size || p.Path != filepath.Join(home, c.name) {
					t.Errorf("got %+v, %v", p, r.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("it waits")
			}
		})
	}
	if _, err := a.Preview("~/nope", 1); err == nil || !strings.Contains(err.Error(), "~/nope is not there") {
		t.Errorf("got %v", err)
	}
	if os.Getuid() != 0 {
		if err := os.Chmod(filepath.Join(home, "text"), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Preview("~/text", 1); !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "no permission to open ~/text") {
			t.Errorf("got %v", err)
		}
	}
}

func TestNotes(t *testing.T) {
	w := newWorld(t, "secret")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	if err := os.Mkdir(filepath.Join(dots, "hollow"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dots, "git", ".config", "cache", "x"), "x\n")
	notes := func(s *Snapshot) []string {
		var out []string
		for _, n := range s.Notes() {
			out = append(out, n.Package+": "+n.Text)
		}
		return out
	}
	want := []string{
		"btop: in no profile, only an extra here: add it to a profile, so that other machines get it",
		"git: .config/cache/x is junk (a cache): take it out",
		"hollow: empty: import files into it, or delete it",
		"hollow: in no profile: add it to one, or delete it",
		"ssh: .ssh/id_demo may be a secret (an SSH key by its name): take it out, unless the repo is private",
	}
	equal(t, "notes", notes(load(t, a)), want)

	// Only a file with another size or time is read again.
	rc := filepath.Join(dots, "bash", ".bashrc")
	fi, err := os.Stat(rc)
	if err != nil {
		t.Fatal(err)
	}
	token := "TOKEN=abc123def456\n"
	write(t, rc, token+strings.Repeat("#", int(fi.Size())-len(token)))
	if err := os.Chtimes(rc, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	equal(t, "notes of a file that looks the same", notes(load(t, a)), want)
	if err := os.Chtimes(rc, fi.ModTime(), fi.ModTime().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	equal(t, "notes of a changed file", notes(load(t, a)),
		append([]string{"bash: .bashrc may be a secret (line 1: a value for a token): take it out, unless the repo is private"}, want...))
}

// TestJunkIsTheImporters: what an import skips as junk is junk here too.
func TestJunkIsTheImporters(t *testing.T) {
	base := t.TempDir()
	src, root := filepath.Join(base, "src"), filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, j := range junkNames {
		name := strings.ReplaceAll(j.pattern, "*", "a")
		if j.folder {
			name += "/f"
		}
		write(t, filepath.Join(src, name), "x\n")
	}
	write(t, filepath.Join(src, "fine"), "x\n")
	p, err := importer.Look(context.Background(), importer.Source{Dir: src}, []string{"."}, link.Package{Name: "p", Dir: filepath.Join(root, "p")}, nil,
		importer.Options{Home: base, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, it := range p.Items {
		if strings.HasPrefix(it.Why, "junk") {
			found++
			if junkOnTheWay(it.Rel) == "" && junk(it.Rel, true) == "" {
				t.Errorf("%s is junk for the importer only", it.Rel)
			}
		}
	}
	if found < 10 || junkOnTheWay("fine") != "" {
		t.Errorf("%d kinds of junk", found)
	}
}

func imported(t *testing.T, a App, src importer.Source, chosen []string, pkg string, o ImportOptions) (*Change, []string, error) {
	t.Helper()
	s := load(t, a)
	p, err := a.LookImport(context.Background(), s, src, chosen, pkg)
	if err != nil {
		t.Fatal(err)
	}
	return a.Import(context.Background(), s, p, src, pkg, o)
}

func TestImport(t *testing.T) {
	old := func(pkg string) importer.Source { return importer.Source{Dir: "~/old-dotfiles/" + pkg} }
	home := importer.Source{Dir: "~"}
	for _, c := range []struct {
		name, scenario string
		prepare        func(t *testing.T, w world.World, a App)
		src            importer.Source
		chosen         []string
		pkg            string
		o              ImportOptions
		copied, steps  []string
		diff           []string // after the swap
		extras         []string
		repo           []string
		out            bool // the machine was out of sync before, and still is
	}{
		{name: "from home into a new package, on a new machine", scenario: "empty",
			prepare: func(t *testing.T, w world.World, a App) {
				if _, err := a.Init(context.Background(), InitOptions{Profile: "base"}); err != nil {
					t.Fatal(err)
				}
			},
			src: home, chosen: []string{".bashrc", ".profile"}, pkg: "bash",
			copied: []string{".bashrc", ".profile"}, steps: []string{"back up and link bash .bashrc", "back up and link bash .profile"},
			diff: []string{"~ .bashrc -> dotfiles/bash/.bashrc", "~ .config/andre/config.yml", "~ .profile -> dotfiles/bash/.profile",
				"+ dotfiles/bash", "+ dotfiles/bash/.bashrc", "+ dotfiles/bash/.profile"},
			extras: []string{"bash"}},
		{name: "from home into a package of the profile", scenario: "synced",
			src: home, chosen: []string{".inputrc"}, pkg: "bash", copied: []string{".inputrc"},
			steps:  []string{"back up and link bash .inputrc"},
			diff:   []string{"~ .inputrc -> dotfiles/bash/.inputrc", "+ dotfiles/bash/.inputrc"},
			extras: []string{"btop"}},
		{name: "from the old repo, not used here", scenario: "synced",
			src: old("vim"), chosen: []string{"."}, pkg: "vim", copied: []string{".vimrc"},
			diff: []string{"+ dotfiles/vim", "+ dotfiles/vim/.vimrc"}, extras: []string{"btop"}},
		{name: "from the old repo, as an extra", scenario: "synced",
			src: old("vim"), chosen: []string{"."}, pkg: "vim", o: ImportOptions{Extra: true}, copied: []string{".vimrc"},
			steps: []string{"link vim .vimrc"},
			diff: []string{"~ .config/andre/config.yml", "+ .vimrc -> dotfiles/vim/.vimrc",
				"+ dotfiles/vim", "+ dotfiles/vim/.vimrc"},
			extras: []string{"btop", "vim"}},
		{name: "from the old repo, into a package of the profile", scenario: "synced",
			src: old("vim"), chosen: []string{".vimrc"}, pkg: "nvim", copied: []string{".vimrc"},
			steps: []string{"link nvim .vimrc"},
			diff:  []string{"+ .vimrc -> dotfiles/nvim/.vimrc", "+ dotfiles/nvim/.vimrc"}, extras: []string{"btop"}},
		{name: "from the old repo, where the home still links to it", scenario: "links",
			src: old("vim"), chosen: []string{".vimrc"}, pkg: "vim", copied: []string{".vimrc"},
			steps: nil, // one conflict, answered: the content is in the package
			diff: []string{"~ .config/andre/config.yml", "~ .vimrc -> dotfiles/vim/.vimrc",
				"+ dotfiles/vim", "+ dotfiles/vim/.vimrc"},
			extras: []string{"btop", "vim"}, out: true},
		{name: "from home into a new package of the active profile", scenario: "synced",
			src: home, chosen: []string{".inputrc"}, pkg: "readline", o: ImportOptions{Profile: "workbench"}, copied: []string{".inputrc"},
			steps: []string{"back up and link readline .inputrc"},
			diff: []string{"~ .inputrc -> dotfiles/readline/.inputrc", "~ dotfiles/andre.yml",
				"+ dotfiles/readline", "+ dotfiles/readline/.inputrc"},
			extras: []string{"btop"}, repo: []string{"readline goes into profile workbench, for every machine that has it"}},
		{name: "from the old repo into a profile that the active one includes", scenario: "synced",
			src: old("vim"), chosen: []string{"."}, pkg: "vim", o: ImportOptions{Profile: "base", Extra: true}, copied: []string{".vimrc"},
			steps:  []string{"link vim .vimrc"},
			diff:   []string{"+ .vimrc -> dotfiles/vim/.vimrc", "~ dotfiles/andre.yml", "+ dotfiles/vim", "+ dotfiles/vim/.vimrc"},
			extras: []string{"btop"}, repo: []string{"vim goes into profile base, for every machine that has it"}},
		{name: "an extra moves to the profile", scenario: "synced",
			src: home, chosen: []string{".inputrc"}, pkg: "btop", o: ImportOptions{Profile: "workbench"}, copied: []string{".inputrc"},
			steps: []string{"back up and link btop .inputrc"},
			diff: []string{"~ .config/andre/config.yml", "~ .inputrc -> dotfiles/btop/.inputrc", "~ dotfiles/andre.yml",
				"+ dotfiles/btop/.inputrc"},
			extras: nil, repo: []string{"btop goes into profile workbench, for every machine that has it"}},
		{name: "in the profile already", scenario: "synced",
			src: home, chosen: []string{".inputrc"}, pkg: "bash", o: ImportOptions{Profile: "base"}, copied: []string{".inputrc"},
			steps:  []string{"back up and link bash .inputrc"},
			diff:   []string{"~ .inputrc -> dotfiles/bash/.inputrc", "+ dotfiles/bash/.inputrc"},
			extras: []string{"btop"}},
		{name: "copy only, into another machine's profile", scenario: "synced",
			src: home, chosen: []string{".inputrc"}, pkg: "readline", o: ImportOptions{CopyOnly: true, Profile: "server"}, copied: []string{".inputrc"},
			diff:   []string{"~ dotfiles/andre.yml", "+ dotfiles/readline", "+ dotfiles/readline/.inputrc"},
			extras: []string{"btop"}, repo: []string{"readline goes into profile server, for every machine that has it"}},
		{name: "copy only", scenario: "synced",
			src: home, chosen: []string{".inputrc"}, pkg: "readline", o: ImportOptions{CopyOnly: true}, copied: []string{".inputrc"},
			diff: []string{"+ dotfiles/readline", "+ dotfiles/readline/.inputrc"}, extras: []string{"btop"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.scenario)
			a := appOn(t, w, world.Workbench)
			if c.prepare != nil {
				c.prepare(t, w, a)
			}
			before := snap(t, a)
			for range 2 { // a cancelled review first
				ch, copied, err := imported(t, a, c.src, c.chosen, c.pkg, c.o)
				if err != nil {
					t.Fatal(err)
				}
				equal(t, "copied", copied, c.copied)
				if err := a.UndoImport(ch); err != nil {
					t.Fatal(err)
				}
				sameTree(t, "after a cancelled review", before, snap(t, a))
			}
			ch, _, err := imported(t, a, c.src, c.chosen, c.pkg, c.o)
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "steps", steps(ch), c.steps)
			equal(t, "in the repo", ch.Repo, c.repo)
			if !ch.Plan.Ready() {
				t.Error("there is a question")
			}
			if len(c.extras) > 1 && c.extras[1] == c.pkg && !slices.Contains(ch.Notes, c.pkg+" becomes an extra") {
				t.Errorf("notes %q", ch.Notes)
			}
			apply(t, a, ch, nil)
			after := snap(t, a)
			equal(t, "diff", diff(before, after), c.diff)
			if err := a.UndoImport(ch); err != nil {
				t.Errorf("undo after the swap: %v", err)
			}
			sameTree(t, "undo after the swap", after, snap(t, a))
			s := load(t, a)
			equal(t, "extras", s.Config.Extras, c.extras)
			if s.InSync == c.out {
				t.Errorf("in sync %v: %q", s.InSync, problems(a, s))
			}
			if c.out && len(s.Problems) != 2 { // the folded and the stale link of the scenario
				t.Errorf("problems %q", problems(a, s))
			}
		})
	}
}

func TestImportRefusals(t *testing.T) {
	w := newWorld(t, "secret")
	a := appOn(t, w, world.Workbench)
	home := importer.Source{Dir: "~"}
	before := snap(t, a)
	_, _, err := imported(t, a, home, []string{".config/demo/.env"}, "demo", ImportOptions{})
	if !errors.Is(err, importer.ErrSecret) {
		t.Errorf("a secret: %v", err)
	}
	_, _, err = imported(t, a, importer.Source{Dir: "~/old-dotfiles"}, []string{"vim/.vim"}, "demo", ImportOptions{Extra: true})
	if err == nil || !strings.Contains(err.Error(), "nothing to import") {
		t.Errorf("only junk: %v", err)
	}
	// bash of the profile has .bashrc as well, so the new package cannot be used beside it.
	_, _, err = imported(t, a, importer.Source{Dir: "~/old-dotfiles/shell"}, []string{"."}, "shell", ImportOptions{Extra: true})
	if !errors.Is(err, link.ErrClash) || !strings.Contains(err.Error(), ".bashrc") {
		t.Errorf("a clash: %v", err)
	}
	if _, err := a.LookImport(context.Background(), load(t, a), home, nil, "x"); err == nil || !strings.Contains(err.Error(), "mark one") {
		t.Errorf("nothing chosen: %v", err)
	}
	if _, err := a.LookImport(context.Background(), load(t, a), home, []string{".inputrc"}, "Bash"); err == nil || !strings.Contains(err.Error(), "choose another name") {
		t.Errorf("a taken name: %v", err)
	}
	if err := a.UndoImport(nil); err != nil {
		t.Error(err)
	}
	sameTree(t, "a refused import wrote", before, snap(t, a))
}

// TestKeepMineOfASecret: the live file has a secret, and the package has another version.
func TestKeepMineOfASecret(t *testing.T) {
	w := newWorld(t, "conflict")
	a := appOn(t, w, world.Workbench)
	live := filepath.Join(a.Paths.Home, ".config/ghostty/config")
	write(t, live, "api_key = abcdefghijklmnop\n")
	c, copied, err := imported(t, a, importer.Source{Dir: "~"}, []string{".config/ghostty/config"}, "ghostty", ImportOptions{})
	if err != nil || len(copied) != 0 || len(c.Plan.Conflicts) != 1 {
		t.Fatalf("%v, copied %q, %+v", err, copied, c)
	}
	if why := c.SecretFor(0); !strings.Contains(why, "api_key") || c.SecretFor(1) != "" {
		t.Errorf("secret %q", why)
	}
	if err := c.Plan.Answer(0, link.KeepMine); err != nil {
		t.Fatal(err)
	}
	before := snap(t, a)
	if _, err := a.Apply(c, nil); !errors.Is(err, importer.ErrSecret) || !strings.Contains(err.Error(), ".config/ghostty/config") {
		t.Fatalf("got %v, want ErrSecret", err)
	}
	sameTree(t, "a refused answer wrote", before, snap(t, a))
	c.SecretsOK = true
	apply(t, a, c, nil)
	if data, _ := os.ReadFile(filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/config")); string(data) != "api_key = abcdefghijklmnop\n" {
		t.Errorf("the package has %q", data)
	}
}

// TestImportIntoAProfileUndoes: when a step of the apply fails, andre.yml and config.yml are as they
// were and only the copies are left, which the end of the review takes out.
func TestImportIntoAProfileUndoes(t *testing.T) {
	for _, step := range []string{repo.File, "config.yml", "the links"} {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		before := snap(t, a)
		c, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".inputrc"}, "btop", ImportOptions{Profile: "workbench"})
		if err != nil {
			t.Fatal(err)
		}
		copied := snap(t, a)
		equal(t, "the review wrote", diff(before, copied), []string{"+ dotfiles/btop/.inputrc"})
		a.hook = failAt(step)
		if _, err := a.Apply(c, nil); err == nil {
			t.Fatalf("%s did not fail", step)
		}
		a.hook = nil
		sameTree(t, step+" failed", copied, snap(t, a))
		if err := a.UndoImport(c); err != nil {
			t.Error(err)
		}
		sameTree(t, "after the undo", before, snap(t, a))
	}
}

func TestImportIntoAProfileRefusals(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	before := snap(t, a)
	refused := func(what string, src importer.Source, chosen []string, pkg, profile string, is error, texts ...string) {
		t.Helper()
		copies := 0
		_, _, err := imported(t, a, src, chosen, pkg, ImportOptions{Profile: profile, OnStep: func(int, int, string) { copies++ }})
		wantErr(t, what, err, is, append(texts, "nothing was copied")...)
		if copies != 0 {
			t.Errorf("%s: %d files were copied first", what, copies)
		}
		sameTree(t, what, before, snap(t, a))
	}
	refused("a clash in the active profile", importer.Source{Dir: "~/old-dotfiles/shell"}, []string{".bashrc"}, "shell", "workbench", link.ErrClash, "bash", ".bashrc")
	refused("a clash in a profile that includes it", importer.Source{Dir: "~/dotfiles/starship"}, []string{".config"}, "prompt", "base", link.ErrClash, "starship.toml")
	refused("no such profile", importer.Source{Dir: "~"}, []string{".inputrc"}, "readline", "nope", repo.ErrNoProfile, "workbench")
}

// TestImportNeverLinksIntoAnotherRepo: the originals in an old repo stay as they are, whatever the
// caller took the folder for.
func TestImportNeverLinksIntoAnotherRepo(t *testing.T) {
	for mark, kind := range map[string]string{".git/HEAD": "x", ".git": "gitdir: x\n", ".stowrc": "", "andre.yml": ""} {
		a := appOn(t, newWorld(t, "synced"), world.Workbench)
		write(t, filepath.Join(a.Paths.Home, ".dots/vim/.vimrc"), "set nu\n")
		write(t, filepath.Join(a.Paths.Home, ".dots", mark), kind)
		before := snap(t, a)
		_, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".dots/vim"}, "dots", ImportOptions{})
		wantErr(t, mark, err, nil, "~/.dots is a repo of its own", "nothing was copied")
		sameTree(t, mark, before, snap(t, a))
		if _, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".dots/vim"}, "dots", ImportOptions{CopyOnly: true}); err != nil {
			t.Errorf("%s, copy only: %v", mark, err)
		}
		equal(t, mark, diff(before, snap(t, a)), []string{"+ dotfiles/dots", "+ dotfiles/dots/.dots", "+ dotfiles/dots/.dots/vim", "+ dotfiles/dots/.dots/vim/.vimrc"})
	}
	// The home and ~/.config may be repos themselves.
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".git/HEAD"), "x")
	write(t, filepath.Join(a.Paths.Home, ".config/.git/HEAD"), "x")
	c, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".config/zed"}, "zed", ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "steps", steps(c), []string{"back up and link zed .config/zed/settings.json"})
}

// TestTheYesToASecretIsForOneFile: another file, or other content, needs its own.
func TestTheYesToASecretIsForOneFile(t *testing.T) {
	a := appOn(t, newWorld(t, "secret"), world.Workbench)
	src, chosen, ctx := importer.Source{Dir: "~"}, []string{".config/demo"}, context.Background()
	s := load(t, a)
	look := func() *importer.Preview {
		t.Helper()
		p, err := a.LookImport(ctx, s, src, chosen, "demo")
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	yes := look().Items
	if len(yes) != 1 || yes[0].Secret == "" {
		t.Fatalf("%+v", yes)
	}
	before := snap(t, a)
	key := filepath.Join(a.Paths.Home, ".config/demo/id_rsa")
	write(t, key, "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n")
	_, _, err := a.Import(ctx, s, look(), src, "demo", ImportOptions{Secrets: yes})
	wantErr(t, "a second secret", err, importer.ErrSecret)
	remove(t, key)
	sameTree(t, "a second secret", before, snap(t, a))

	env := filepath.Join(a.Paths.Home, ".config/demo/.env")
	write(t, env, "API_TOKEN=another-one-for-tests\n")
	_, _, err = a.Import(ctx, s, look(), src, "demo", ImportOptions{Secrets: yes})
	wantErr(t, "other content", err, importer.ErrSecret)
	c, copied, err := a.Import(ctx, s, look(), src, "demo", ImportOptions{Secrets: look().Items})
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "copied", copied, []string{".config/demo/.env"})
	if c.SecretsOK {
		t.Error("the yes to the copy also counts for keep mine")
	}
}

// TestFolderSizeBehindALink: andre's own files do not count, also when the home is reached through a
// link, as a temporary folder is on a Mac.
func TestFolderSizeBehindALink(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(a.Paths.Home, link); err != nil {
		t.Fatal(err)
	}
	a.Paths.State = strings.Replace(a.Paths.State, a.Paths.Home, link, 1)
	a.Paths.Config = strings.Replace(a.Paths.Config, a.Paths.Home, link, 1)
	a.Paths.Home = link
	if err := a.UsedSource("/x"); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(link, ".local/share/x"), "12345")
	files, size, _, err := a.FolderSize(context.Background(), filepath.Join(link, ".local"), 10)
	if files != 1 || size != 5 || err != nil {
		t.Errorf("%d files, %d bytes, %v", files, size, err)
	}
}

func TestListNeverShowsAndresOwn(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	if err := a.UsedSource("/x"); err != nil {
		t.Fatal(err)
	}
	s := load(t, a)
	has := func(dir, name string) bool {
		t.Helper()
		return slices.Contains(entries(t, a, s, dir, true), name)
	}
	if has("~/.config", "andre/") || !has("~/.config", "zed/") {
		t.Error("the config folder")
	}
	if has("~", ".local/") {
		t.Error(".local shows, with nothing in it but the state folder")
	}
	write(t, filepath.Join(a.Paths.Home, ".local/share/x"), "12345")
	if !has("~", ".local/") || has("~/.local", "state/") || !has("~/.local", "share/") {
		t.Error("a folder beside the state folder")
	}
	files, size, more, err := a.FolderSize(context.Background(), filepath.Join(a.Paths.Home, ".local"), 10)
	if files != 1 || size != 5 || more || err != nil {
		t.Errorf("%d files, %d bytes, %v, %v", files, size, more, err)
	}
	p, err := a.LookImport(context.Background(), s, importer.Source{Dir: "~"}, []string{".config/andre", ".config/zed"}, "x")
	if err != nil || len(p.Items) != 1 || p.Items[0].Rel != ".config/zed/settings.json" {
		t.Errorf("%+v, %v", p, err)
	}
}

func TestSources(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	if got := a.Sources(); got != nil {
		t.Errorf("before the first: %q", got)
	}
	for _, dir := range []string{"/a", "/b", "/c", "/d", "/b", "/e", "/f"} {
		if err := a.UsedSource(dir); err != nil {
			t.Fatal(err)
		}
	}
	equal(t, "sources", a.Sources(), []string{"/f", "/e", "/b", "/d", "/c"})
	for _, broken := range []string{"", "{", "[1]", `["x", "../y"]`} {
		write(t, filepath.Join(a.Paths.State, "sources"), broken)
		equal(t, broken, a.Sources(), nil)
	}
	if err := a.UsedSource("/a"); err != nil {
		t.Error(err)
	}
	equal(t, "after a broken one", a.Sources(), []string{"/a"})
}
