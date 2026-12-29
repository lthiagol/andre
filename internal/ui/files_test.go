package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/importer"
	"andre/internal/machine"
	"andre/internal/ui/kit"
)

func (f *fake) Home() string { return f.Paths.Home }

// List is not noted: the tab lists folders after every load, whatever is tested.
func (f *fake) List(ctx context.Context, s *app.Snapshot, dir string, all bool) ([]app.Entry, error) {
	f.mu.Lock()
	err, wait := f.fail["list "+filepath.Base(dir)], f.wait["list "+filepath.Base(dir)]
	f.mu.Unlock()
	if wait != nil {
		<-wait
	}
	if err != nil {
		return nil, err
	}
	return f.App.List(ctx, s, dir, all)
}

// Names is not noted either; "names x" makes it slow.
func (f *fake) Names(dir string, each func(string, bool) bool) error {
	f.mu.Lock()
	wait := f.wait["names "+filepath.Base(dir)]
	f.mu.Unlock()
	if wait != nil {
		<-wait
	}
	return f.App.Names(dir, each)
}

func (f *fake) Preview(path string, limit int) (app.Preview, error) {
	if err := f.call("read", "preview "+filepath.Base(path)); err != nil {
		return app.Preview{}, err
	}
	return f.App.Preview(path, limit)
}

func (f *fake) FolderSize(ctx context.Context, dir string) (files int, bytes int64, more bool, err error) {
	return f.App.FolderSize(ctx, dir, 20_000)
}

func (f *fake) Import(ctx context.Context, s *app.Snapshot, p *importer.Preview, src importer.Source, pkg string, o app.ImportOptions) (*app.Change, []string, error) {
	if err := f.call("import", pkg, importWords(o)); err != nil {
		return nil, nil, err
	}
	c, files, err := f.App.Import(ctx, s, p, src, pkg, o)
	f.mu.Lock()
	wait := f.wait["imported"] // it is done, but the screen does not know yet
	f.mu.Unlock()
	if wait != nil {
		<-wait
	}
	return c, files, err
}

// importWords is what an import was asked to do.
func importWords(o app.ImportOptions) string {
	var out []string
	for _, it := range o.Secrets {
		out = append(out, "yes="+it.Rel)
	}
	for _, x := range []struct {
		on   bool
		word string
	}{{o.CopyOnly, "copyonly"}, {o.Extra, "extra"}, {o.Profile != "", "profile=" + o.Profile}} {
		if x.on {
			out = append(out, x.word)
		}
	}
	return strings.Join(out, " ")
}

func (f *fake) UndoImport(c *app.Change) error {
	if err := f.call("undoimport"); err != nil {
		return err
	}
	return f.App.UndoImport(c)
}

// filesRig is the Files tab on its first screen.
func filesRig(t *testing.T, scenario string, w, h int, prepare ...func(*fake, world.World)) (*rig, *filesTab) {
	t.Helper()
	r := newRig(t, scenario, w, h, prepare...).settle().press("4")
	r.shows("FROM home  ~")
	return r, r.m.tabs[3].(*filesTab)
}

// goTo opens the folders on the way and selects a path of the home.
func (r *rig) goTo(rel string) *rig {
	r.t.Helper()
	f := r.m.tabs[3].(*filesTab)
	path := f.from.root.Path
	parts := strings.Split(rel, "/")
	for i, name := range parts {
		path = filepath.Join(path, name)
		if !f.from.list.pick(fromRow + path) {
			r.t.Fatalf("no row for %s:\n%s", path, r.text())
		}
		if n := f.from.selected(); i < len(parts)-1 && !n.open {
			r.press("right")
		}
	}
	return r
}

// see lets the preview read.
func (r *rig) see() *rig {
	r.t.Helper()
	r.fire(previewWait)
	return r.settle()
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFilesSayWhatTheyAre(t *testing.T) {
	r, f := filesRig(t, "conflict", 200, 50)
	r.shows("6 in packages", "✓ bash", "= git", "in no package").hides("Documents", ".cache")
	r.goTo(".config/ghostty/config").shows("≠ ghostty", "2 in ghostty")
	r.press("left", "left").hides("≠ ghostty")
	if n := f.from.selected(); n.Name != "ghostty" || n.open {
		t.Errorf("after ← twice: %s, open %v", n.Name, n.open)
	}
	r.press(".").shows("Documents", "all files", ".cache").press(".").hides("Documents")
	r, _ = filesRig(t, "secret", 200, 50)
	r.goTo(".ssh/id_demo").shows("id_demo  ! secret?")
}

func TestFilesMarks(t *testing.T) {
	r, f := filesRig(t, "conflict", 200, 50)
	home := r.w.Home(world.Workbench)
	marks := func() string {
		var out []string
		for _, p := range f.from.chosen() {
			rel, _ := filepath.Rel(home, p)
			out = append(out, rel)
		}
		return strings.Join(out, " ")
	}
	config := filepath.Join(home, ".config")
	r.goTo(".config").press("space")
	if got := marks(); got != ".config" || f.from.marking(config) != marked {
		t.Fatalf("a folder: %s", got)
	}
	r.goTo(".config/zed").press("space")
	if got := marks(); f.from.marking(config) != partly || strings.Contains(got, "zed") || !strings.Contains(got, ".config/nvim") {
		t.Fatalf("without one: %s", got)
	}
	r.shows("▣")
	r.press("space")
	if got := marks(); got != ".config" {
		t.Fatalf("all marked again: %s", got)
	}
	r.goTo(".config").press("space")
	if got := marks(); got != "" || len(f.from.marks) != 0 {
		t.Fatalf("unmarked: %s, %v", got, f.from.marks)
	}
	// A file moves the cursor on, and * clears.
	r.goTo(".inputrc").press("space")
	if n := f.from.selected(); n.Name != ".profile" || marks() != ".inputrc" {
		t.Errorf("selected %s, marked %s", n.Name, marks())
	}
	r.press("*")
	if marks() != "" {
		t.Errorf("after *: %s", marks())
	}
}

func TestFilesSelectionSurvivesAReload(t *testing.T) {
	r, f := filesRig(t, "conflict", 120, 40)
	r.goTo(".config/zed/settings.json")
	put(t, filepath.Join(r.w.Home(world.Workbench), ".config/aaa"), "x")
	r.press("r").shows("aaa")
	if n := f.from.selected(); n == nil || n.Name != "settings.json" {
		t.Fatalf("selected %+v", n)
	}
	if err := os.Remove(filepath.Join(r.w.Home(world.Workbench), ".config/zed/settings.json")); err != nil {
		t.Fatal(err)
	}
	r.press("r")
	if n := f.from.selected(); n.Name != "zed" {
		t.Errorf("its folder is not selected but %s", n.Name)
	}
}

func TestFilesFilter(t *testing.T) {
	r, _ := filesRig(t, "conflict", 200, 50)
	r.goTo(".config/zed").press("/", "z", "e").shows("zed").hides(".bashrc", "nvim")
	r.press("enter").shows("esc clears it").press("esc").shows(".bashrc")
	r.press("/", "q", "q", "q").shows("No open file has").press("esc").shows(".bashrc")
}

func TestFilesImport(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50)
	home, repo := r.w.Home(world.Workbench), r.w.Repo(world.Workbench)
	live, copied := filepath.Join(home, ".config/zed/settings.json"), filepath.Join(repo, "zed/.config/zed/settings.json")
	before, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	r.goTo(".config/zed").press("space", "n").shows("NEW PACKAGE FROM THE MARKED FILES", "zed", "new")
	r.press("enter").shows("IMPORT INTO ZED", "1 file, "+size(int64(len(before)))+" to copy into zed", "+ .config/zed/settings.json", "■ Link back", "✓ in profile workbench", "only on this machine")
	if _, err := os.Stat(copied); err == nil {
		t.Fatal("copied before the yes")
	}
	r.press("enter").shows("enter apply", "IMPORT INTO ZED").hides("Copied")
	if got, _ := os.ReadFile(copied); string(got) != string(before) {
		t.Fatalf("the copy is %q", got)
	}

	// Cancelling takes the copy back and says so; the marks stay.
	r.press("esc").shows("Cancelled: the copies are out of zed again.", "+ settings.json", "will be copied")
	if _, err := os.Stat(filepath.Join(repo, "zed")); err == nil {
		t.Error("the package stayed after cancelling")
	}
	if fi, err := os.Lstat(live); err != nil || !fi.Mode().IsRegular() {
		t.Error("the original changed")
	}

	r.press("i", "enter", "enter").shows("in sync", "1 in zed")
	if to, err := os.Readlink(live); err != nil || to != "../../dotfiles/zed/.config/zed/settings.json" {
		t.Errorf("the original is %q, %v", to, err)
	}
	if len(f.from.marks) != 0 {
		t.Error("the marks stayed after the import")
	}
	want := "import zed profile=workbench; undoimport; import zed profile=workbench; apply"
	if got := r.be.called(); got != want {
		t.Errorf("called %s\nwant   %s", got, want)
	}
}

func TestFilesImportDialogStaysOverAReload(t *testing.T) {
	r, f := filesRig(t, "synced", 120, 40)
	r.goTo(".config/zed").press("space", "n", "enter").shows("1 file, ")
	r.send(snapMsg{r.m.snap}) // the marked files are being looked at again
	if f.lookStop == nil {
		t.Fatal("they are not looked at again")
	}
	r.shows("1 file, ").hides("Looking at").press("enter").shows("enter apply")
}

func TestFilesImportWithoutLinks(t *testing.T) {
	r, _ := filesRig(t, "synced", 200, 50)
	live := filepath.Join(r.w.Home(world.Workbench), ".inputrc")
	r.goTo(".inputrc").press("space", "p", "b", "a", "s", "h", "enter").shows("+ .inputrc", "will be copied")
	r.press("i", "space").shows("□ Link back").press("enter").shows("Copied 1 file into bash.")
	if fi, err := os.Lstat(live); err != nil || !fi.Mode().IsRegular() {
		t.Error("the original is not left alone")
	}
	if _, err := os.Stat(filepath.Join(r.w.Repo(world.Workbench), "bash/.inputrc")); err != nil {
		t.Error(err)
	}
	if got := r.be.called(); got != "import bash copyonly" {
		t.Errorf("called %s", got)
	}
}

func TestFilesSecretsNeedTheirOwnYes(t *testing.T) {
	r, _ := filesRig(t, "secret", 200, 50, func(_ *fake, w world.World) {
		put(t, filepath.Join(w.Home(world.Workbench), ".config/demo/plain"), "a\n")
	})
	env := filepath.Join(r.w.Repo(world.Workbench), "demo/.config/demo/.env")
	r.goTo(".config/demo").press("space", "n", "enter").shows("MAY BE A SECRET", ".config/demo/.env", "□ Copy this one too", "1 file, 2 bytes to copy")
	r.hides("fake-for-tests-only").press("enter").shows("enter apply")
	if _, err := os.Stat(env); err == nil {
		t.Fatal("the secret was copied without a yes")
	}
	r.press("esc", "i", "space").shows("■ Copy this one too", "2 files").press("enter")
	if _, err := os.Stat(env); err != nil {
		t.Errorf("with a yes: %v", err)
	}
	if got := r.be.called(); !strings.HasSuffix(got, "import demo yes=.config/demo/.env profile=workbench") {
		t.Errorf("called %s", got)
	}
}

// Who types fast presses enter before the folders of the text are found.
func TestFilesSourceEnterBeforeTheFolders(t *testing.T) {
	r, _ := filesRig(t, "synced", 200, 50)
	r.press("f")
	r.send(tea.PasteMsg{Content: "~/old"})
	r.send(press("enter"))
	r.shows("WHERE FILES COME FROM").settle().shows("FROM old repo  ~/old-dotfiles").hides("WHERE FILES COME FROM")

	// Any key after it takes it back, and a text that nothing fits stays.
	r.press("f")
	r.send(tea.PasteMsg{Content: "~/old"})
	r.send(press("enter"))
	r.send(press("-"))
	r.settle().shows("WHERE FILES COME FROM", "~/old-dotfiles")
	r.send(tea.PasteMsg{Content: "nothing"})
	r.send(press("enter"))
	r.settle().shows("WHERE FILES COME FROM", "Nothing fits: change the text.")
}

func TestFilesOldRepo(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50)
	r.press("f")
	r.send(tea.PasteMsg{Content: "~/old"})
	r.settle().shows("~/old-dotfiles").press("enter").shows("FROM old repo  ~/old-dotfiles", "a package", "Makefile")
	r.goTo("Makefile").press("space").shows("this file is in none")
	r.goTo("vim").press("space").shows("TO vim", "new package", "+ .vimrc")
	r.goTo("shell").press("space").shows("One package at a time: import vim first")
	r.press("i").shows("IMPORT INTO VIM", "■ Link it in the home", "✓ in profile workbench").press("up").press("space").shows("✓ nowhere yet", "□ Link it in the home")
	r.press("enter").shows("Copied 1 file into vim.", "vim is in no profile yet")
	old, _ := os.ReadFile(filepath.Join(r.w.Home(world.Workbench), "old-dotfiles/vim/.vimrc"))
	if got, err := os.ReadFile(filepath.Join(r.w.Repo(world.Workbench), "vim/.vimrc")); err != nil || string(got) != string(old) {
		t.Errorf("the copy is %q, %v", got, err)
	}
	r.goTo("shell/.zshrc").press("space").shows("TO shell")
	r.press("~").shows("FROM home  ~").press("f").shows("~/old-dotfiles", "used before").press("esc")
	if len(f.from.marks) != 0 {
		t.Error("marks of another source stayed")
	}
}

func TestFilesPlaces(t *testing.T) {
	r, f := filesRig(t, "synced", 120, 40, func(_ *fake, w world.World) {
		for _, name := range []string{"backup/.vimrc", "code/app/.gitignore", "code/app/main.go", "code/app/.git/HEAD",
			".dotfiles/vim/.vimrc", ".dotfiles/.git/HEAD", ".plain/vim/.vimrc", "flat/zsh/zshrc", "flat/.git/HEAD", "flat/deep/x",
			".emacs.d/.git/HEAD", ".emacs.d/lisp/x.el", ".oh/.git/HEAD", ".oh/conf", ".MyDots/.git/HEAD", ".MyDots/zsh/zshrc",
			".mixed/.git/HEAD", ".mixed/.vimrc", ".rc/.stowrc", ".rc/x", "mine/andre.yml", ".vim/colors/x", ".config/nvim/.git/HEAD", ".config/.git/HEAD", ".config/a/.env"} {
			put(t, filepath.Join(w.Home(world.Workbench), name), "x")
		}
	})
	home := r.w.Home(world.Workbench)
	for dir, want := range map[string]place{
		"": atHome, ".config": atHome, ".config/nvim": atHome, "code": atHome, ".vim": atHome, "backup": mirror,
		"old-dotfiles": oldRepo, "old-dotfiles/vim": mirror, "dotfiles": oldRepo, "code/app": mirror,
		".emacs.d": atHome, ".emacs.d/lisp": atHome, ".oh": atHome, ".MyDots": oldRepo, ".MyDots/zsh": mirror, ".mixed": mirror,
		".dotfiles": oldRepo, ".dotfiles/vim": mirror, ".plain": oldRepo, "flat": oldRepo, "flat/zsh": mirror, ".rc": mirror, "mine": mirror,
	} {
		if got, err := placeOf(r.be, filepath.Join(home, dir), home); got != want || err != nil {
			t.Errorf("%q is %v, want %v, %v", dir, got, want, err)
		}
	}
	// One up keeps what was open and marked.
	r.run(f.open(filepath.Join(home, ".config")))
	r.settle().goTo("zed/settings.json").press("space", "left", "backspace").shows("FROM home  ~", "settings.json")
	if got := f.from.chosen(); !slices.Equal(got, []string{filepath.Join(home, ".config/zed")}) {
		t.Errorf("the marks are %v", got)
	}
	r.press("backspace").shows("This is the top")
}

func TestFilesOfThePackage(t *testing.T) {
	r, _ := filesRig(t, "synced", 200, 50)
	r.press("p", "b", "a", "s", "h", "enter", "tab").shows("TO bash", "✓ .bashrc", "Take out")
	r.press("x").shows("enter apply", ".bashrc").press("esc")
	r.press("m").shows("MOVE 1 FILE OF BASH TO").press("n", "v", "enter").shows("enter apply", "MOVE FROM BASH TO NVIM")
	r.press("enter").shows("TO bash", "✓ nvim")
	if to, err := os.Readlink(filepath.Join(r.w.Home(world.Workbench), ".bashrc")); err != nil || to != "dotfiles/nvim/.bashrc" {
		t.Errorf("the link leads to %q, %v", to, err)
	}
}

func TestFilesPreview(t *testing.T) {
	r, f := filesRig(t, "conflict", 200, 50, func(_ *fake, w world.World) {
		home := w.Home(world.Workbench)
		put(t, filepath.Join(home, ".config/t/a.sh"), "#!/bin/sh\n# hello\necho 1\n")
		put(t, filepath.Join(home, ".config/t/b.bin"), "a\x00b")
		put(t, filepath.Join(home, ".config/t/big"), strings.Repeat("line\n", previewMax))
		put(t, filepath.Join(home, ".config/t/empty"), "")
		if err := os.Symlink("nowhere", filepath.Join(home, ".config/t/dead")); err != nil {
			t.Fatal(err)
		}
	})
	r.see()
	for name, want := range map[string][]string{
		"a.sh": {"1  #!/bin/sh", "3  echo 1", "3 lines"}, "b.bin": {"A binary file, 3 bytes"},
		"big": {"Too large to show whole"}, "empty": {"An empty file."}, "dead": {"a link to nowhere", "It leads to nothing."},
	} {
		r.goTo(".config/t/" + name).send(nil)
		r.run(f.follow())
		r.settle().see().shows(append(want, "PREVIEW  ~/.config/t/"+name)...)
	}
	r.goTo(".config/t").press("up", "down").see().shows("5 files", "b.bin")
	r.goTo(".config/t/big").press("up", "down").see().press("enter").shows("Too large").press("end")
	if f.view.offset == 0 {
		t.Error("the large preview does not scroll")
	}
	r.press("esc").shows("FROM home")
}

func TestFilesPreviewWaitsAndDropsStale(t *testing.T) {
	r, f := filesRig(t, "conflict", 200, 50)
	r.see()
	reads := func(name string) int {
		n := 0
		for _, c := range r.be.calls {
			if c == "read preview "+name {
				n++
			}
		}
		return n
	}
	r.goTo(".aerospace.toml").press("down", "down", "down").see()
	if reads(".bashrc") != 0 || reads(".gitconfig") != 0 || reads(".inputrc") != 1 {
		t.Fatalf("running through the list read %v", r.be.calls)
	}
	// An answer that comes after the cursor went on is not shown, and the cached one is not read again.
	old := previewReadMsg{want: want{path: "/old"}, seq: f.view.seq - 1, gen: f.view.gen, got: &shown{}}
	r.send(old)
	if f.view.at.path == "/old" {
		t.Error("a stale answer is shown")
	}
	r.press("down").see().press("up")
	if !strings.HasSuffix(f.view.at.path, ".inputrc") || reads(".inputrc") != 1 {
		t.Errorf("shows %s after %d reads", f.view.at.path, reads(".inputrc"))
	}
	for i := range previewCache + 10 {
		f.view.read(previewReadMsg{want: want{path: fmt.Sprint(i)}, gen: f.view.gen, got: &shown{}})
	}
	if len(f.view.cache) != previewCache || len(f.view.order) != previewCache {
		t.Errorf("%d are cached", len(f.view.cache))
	}
}

func TestFilesSecretIsNotShownUntilEnter(t *testing.T) {
	r, _ := filesRig(t, "secret", 200, 50)
	r.goTo(".config/demo/.env").press("up", "down").see().shows("may be a secret", "Enter shows it.").hides("fake-for-tests-only")
	r.press("enter").shows("fake-for-tests-only")
}

func TestFilesDiff(t *testing.T) {
	r, _ := filesRig(t, "conflict", 200, 50)
	r.goTo(".config/ghostty/config").press("d").see().shows("DIFF  ~/.config/ghostty/config", "here   font-size = 18", "repo   font-size = 14")
	r.press("d").shows("PREVIEW")
	r.goTo(".bashrc").press("d").shows("through a link: there is no difference").hides("DIFF")
}

func TestInkUsesRolesOnly(t *testing.T) {
	lines := inked("/x/a.toml", "# c\nkey = \"v\"\nn = 12\n\x1b[41mz = 1\n")
	if len(lines) != 4 || lines[0][0].ink != inkDim {
		t.Fatalf("%+v", lines)
	}
	inks := map[ink]bool{}
	for _, l := range lines {
		for _, s := range l {
			inks[s.ink] = true
			if strings.ContainsRune(s.text, '\x1b') {
				t.Errorf("a file brings its own colours: %q", s.text)
			}
		}
	}
	if !inks[inkString] || !inks[inkNumber] {
		t.Errorf("the inks are %v", inks)
	}
	if got := inked("/x/none", "just words\nhere"); len(got) != 2 || got[1][0] != (span{inkText, "here"}) {
		t.Errorf("without a language: %+v", got)
	}
}

func TestShortSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 999: "999 B", 1000: "1.0 K", 10240: "10 K", 1023 << 10: "1.0 M", 5 << 30: "5.0 G"} {
		if got := shortSize(n); got != want {
			t.Errorf("%d is %s, want %s", n, got, want)
		}
	}
}

// TestFilesOpensAFolderBesideTheScreen: a slow folder holds nothing up, and of 20,000 rows only the
// visible ones are drawn.
func TestFilesOpensAFolderBesideTheScreen(t *testing.T) {
	r, f := filesRig(t, "conflict", 120, 40)
	hold := make(chan struct{})
	r.be.wait["list zed"] = hold
	f.from.list.pick(fromRow + filepath.Join(r.w.Home(world.Workbench), ".config"))
	r.press("right").goToNoOpen(".config/zed")
	r.send(press("right"))
	r.send(press("down"))
	if n := f.from.selected(); n == nil || n.Name == "zed" {
		t.Fatal("the cursor waits for the folder")
	}
	close(hold)
	r.settle().shows("settings.json")

	n := f.from.find(filepath.Join(r.w.Home(world.Workbench), ".config/zed"))
	entries := make([]app.Entry, 20_000)
	for i := range entries {
		name := fmt.Sprintf("f%05d", i)
		entries[i] = app.Entry{Name: name, Path: filepath.Join(n.Path, name)}
	}
	r.send(listedMsg{tree: f.from, dir: n.Path, seq: n.asked, kids: entries})
	r.settle()
	if len(f.from.rows) < 20_000 {
		t.Fatalf("%d rows", len(f.from.rows))
	}
	asked := 0
	f.from.list.view(r.m.shell, 60, 20, true, func(i int, _ bool) kit.Row { asked++; return f.fromRow(f.from.rows[i], 60) })
	if asked != 20 {
		t.Errorf("drawing asked for %d rows", asked)
	}
}

func (r *rig) goToNoOpen(rel string) *rig {
	r.t.Helper()
	f := r.m.tabs[3].(*filesTab)
	if !f.from.list.pick(fromRow + filepath.Join(f.from.root.Path, rel)) {
		r.t.Fatalf("no row for %s:\n%s", rel, r.text())
	}
	return r
}

func TestFilesErrors(t *testing.T) {
	r, _ := filesRig(t, "conflict", 120, 40)
	r.be.fail["list zed"] = errTest
	r.goTo(".config/zed").press("right").shows("the disk is on fire")
	r.press("i").shows("Mark files with space first.")
	r.goTo(".inputrc").press("space", "i").shows("PACKAGE").press(".", "x").shows("This cannot be a package's name").press("enter").shows("PACKAGE").
		press("backspace", "backspace", "x", ",").shows("This cannot be a package's name")
	r.press("esc")
	r.be.fail["import"] = errTest
	r.press("p", "b", "a", "s", "h", "enter", "i", "enter").shows("IT DID NOT WORK", "the disk is on fire")
	if r.m.applying != nil || r.m.over != nil {
		t.Error("the progress stays after an error")
	}
}

func TestFilesQuitDuringAnImportTakesTheCopiesBack(t *testing.T) {
	r, _ := filesRig(t, "synced", 120, 40)
	hold := make(chan struct{})
	r.be.wait["import"] = hold
	r.goTo(".config/zed").press("space", "n", "enter")
	r.send(press("enter"))
	r.shows("IMPORT INTO ZED").send(press("ctrl+c"))
	close(hold)
	if r.settle(); !r.quit {
		t.Fatal("it did not quit")
	}
	if err := r.m.end(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.w.Repo(world.Workbench), "zed")); err == nil {
		t.Error("the copies stayed")
	}
}

func TestAFilesButtonIsItsKey(t *testing.T) {
	mark := func(r *rig) { r.goTo(".inputrc").press("space") }
	for _, c := range []struct {
		key    string
		clicks []string
		before func(*rig)
		shows  string
	}{
		{"i", []string{" Import  ", "i import"}, func(r *rig) { mark(r); r.press("p", "b", "a", "s", "h", "enter") }, "IMPORT INTO BASH"},
		{"p", []string{"▾ Choose package", "p package"}, mark, "part of a name, or a new one"},
		{"n", []string{"+ New", "n new package"}, mark, "NEW PACKAGE FROM"},
		{"f", []string{"f source"}, mark, "WHERE FILES COME FROM"},
		{"space", []string{"space mark"}, func(r *rig) { r.goTo(".profile") }, "■"},
		{".", []string{". show all"}, mark, "Documents"},
		{"/", []string{"/ filter"}, mark, "part of a name"},
		{"d", []string{"d diff"}, func(r *rig) { r.goTo(".config/ghostty/config") }, "DIFF"},
		{"m", []string{"Move to…", "m move to"}, func(r *rig) { r.press("p", "b", "a", "s", "h", "enter", "tab") }, "MOVE 1 FILE OF BASH"},
		{"x", []string{"Take out", "x take out"}, func(r *rig) { r.press("p", "b", "a", "s", "h", "enter", "tab") }, "enter apply"},
	} {
		byKey, _ := filesRig(t, "conflict", 200, 50)
		c.before(byKey)
		byKey.press(c.key).shows(c.shows)
		for _, text := range c.clicks {
			r, _ := filesRig(t, "conflict", 200, 50)
			c.before(r)
			r.click(text).shows(c.shows)
			if got, want := r.be.called(), byKey.be.called(); got != want {
				t.Errorf("a click on %q called %q, want %q", text, got, want)
			}
		}
	}
	// Without marks Import and New are not hits, and their keys say why.
	r, _ := filesRig(t, "conflict", 200, 50)
	r.click(" Import  ").hides("IMPORT INTO").press("n").shows("Mark the files for it with space first.")
}

func TestFilesFillEverySize(t *testing.T) {
	for name, keys := range map[string][]string{
		"marked":  {"down", "space", "p", "z", "z", "enter"},
		"import":  {"down", "space", "p", "z", "z", "enter", "i"},
		"package": {"p", "n", "v", "enter", "tab"},
		"preview": {"tab", "tab"},
		"zoom":    {"end", "enter"},
		"source":  {"f"},
		"filter":  {"/", "x"},
	} {
		r, _ := filesRig(t, "secret", 120, 40)
		r.press(keys...).see()
		for _, size := range sizes {
			r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			r.full("files, " + name)
		}
	}
}

func TestFilesNarrow(t *testing.T) {
	r, _ := filesRig(t, "conflict", 60, 24)
	r.hides("PREVIEW", "TO ").goTo(".inputrc").press("space", "p", "b", "a", "s", "h", "enter").shows("1 to copy", "Import")
	r.press("tab").shows("TO bash", "+ .inputrc").hides("FROM").press("esc").shows("FROM home")
	r.goTo(".bashrc").press("enter").shows("PREVIEW").hides("FROM").press("esc").shows("FROM home")
}

func gone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err == nil {
		t.Errorf("%s is there", path)
	}
}

// from opens a folder of the home as the source, by its dialog.
func (r *rig) from(folder string, keys ...string) *rig {
	r.t.Helper()
	r.press("f")
	r.send(tea.PasteMsg{Content: folder + "/"})
	return r.settle().press(keys...).press("enter")
}

// TestFilesAnOldRepoIsNeverLinked: ~/.dotfiles is an old repo, and stays one for the import also
// when the user says that it is a part of the home.
func TestFilesAnOldRepoIsNeverLinked(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50, func(_ *fake, w world.World) {
		put(t, filepath.Join(w.Home(world.Workbench), ".dotfiles/.git/HEAD"), "x")
		put(t, filepath.Join(w.Home(world.Workbench), ".dotfiles/vim/.vimrc"), "set nu\n")
	})
	old := filepath.Join(r.w.Home(world.Workbench), ".dotfiles/vim/.vimrc")
	r.from("~/.dotfiles").shows("FROM old repo  ~/.dotfiles", "a package")
	r.goTo("vim").press("space").shows("TO vim", "+ .vimrc")

	r.press("f", "down").shows("the source now", "Taken as", "▸ automatic")
	r.click("old repo").shows("▸ old repo", "Each folder in it is a package")
	r.press("shift+tab", "shift+tab", "shift+tab").shows("▸ home", "A part of the home").press("enter").shows("FROM home  ~/.dotfiles", "The marks are cleared")
	r.goTo("vim").press("space", "n", "enter").shows("~/.dotfiles is a repo of its own", "+ .dotfiles/vim/.vimrc", "✓ nowhere yet",
		"Stowing dotfiles later replaces these files by links.").hides("Link back", "an extra")
	r.press("space").shows("✓ in profile workbench").press("enter", "enter")
	if got := r.be.called(); got != "import dotfiles copyonly profile=workbench; apply" {
		t.Errorf("called %s", got)
	}
	if fi, err := os.Lstat(old); err != nil || !fi.Mode().IsRegular() {
		t.Error("the old repo changed")
	}
	// The chosen kind stays for this folder, and a folder outside the home cannot be a part of it.
	r.press("~", "f").shows("used before").press("esc")
	r.run(f.open(filepath.Dir(filepath.Dir(old))))
	r.settle().shows("FROM home  ~/.dotfiles")
	r.press("f")
	r.send(tea.PasteMsg{Content: r.w.Dir + "/"})
	r.settle().press("shift+tab").shows("This folder is not in your home").press("enter").shows("WHERE FILES COME FROM")
	r.press("shift+tab", "shift+tab").shows("▸ folder").hides("This folder is not").press("enter").shows("FROM folder  ")
}

// TestFilesKindComesAfterTheListing: a slow look at the folders does not hold the listing up, and
// nothing is marked before the kind is known. It is asked once.
func TestFilesKindComesAfterTheListing(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50)
	hold := make(chan struct{})
	r.be.wait["names misc"], r.be.wait["names shell"], r.be.wait["names vim"] = hold, hold, hold
	r.send(press("f"))
	r.send(tea.PasteMsg{Content: "~/old-dotfiles/"})
	r.send(press("enter"))
	r.until("the listing", func() bool { return strings.Contains(r.text(), "Makefile") })
	r.shows("FROM  ~/old-dotfiles").hides("a package")
	r.send(press("space"))
	r.shows("Still finding out")
	if len(f.from.marks) != 0 {
		t.Error("marked before the kind is known")
	}
	close(hold)
	r.settle().shows("FROM old repo")
	r.be.wait["names misc"], r.be.wait["names old-dotfiles"] = make(chan struct{}), make(chan struct{}) // for ever
	r.press("r").shows("FROM old repo")
}

func TestFilesTheYesIsForTheSecretsThatWereShown(t *testing.T) {
	rigged := func() (*rig, string, string) {
		r, _ := filesRig(t, "secret", 200, 50, func(_ *fake, w world.World) {
			put(t, filepath.Join(w.Home(world.Workbench), ".config/demo/plain"), "a\n")
		})
		r.goTo(".config/demo").press("space", "n", "enter", "space").shows("■ Copy this one too", "2 files, ")
		return r, filepath.Join(r.w.Home(world.Workbench), ".config/demo"), filepath.Join(r.w.Repo(world.Workbench), "demo/.config/demo")
	}
	const key = "-----BEGIN OPENSSH PRIVATE KEY-----\nx\n"

	// Another one is found while the dialog is open.
	r, live, repo := rigged()
	put(t, filepath.Join(live, "id_rsa"), key)
	r.run(r.m.reload())
	r.settle().shows("□ Copy these 2 too", "1 file, 2 bytes").press("enter")
	gone(t, filepath.Join(repo, ".env"))
	gone(t, filepath.Join(repo, "id_rsa"))
	r.shows("2 files may be a secret and got no yes", ".config/demo/id_rsa")

	// The one with the yes gets other content.
	r, live, _ = rigged()
	put(t, filepath.Join(live, ".env"), "API_TOKEN=another-one-for-tests\n")
	r.run(r.m.reload())
	r.settle().shows("□ Copy this one too")

	// Another one is found when the import is planned again.
	r, live, repo = rigged()
	r.press("enter").shows("enter apply")
	put(t, filepath.Join(live, "id_rsa"), key)
	put(t, filepath.Join(live, "plain"), "b\n")
	r.press("enter").shows("Plan again").press("enter").shows("enter apply", "1 file may be a secret and got no yes", "id_rsa")
	if got, _ := os.ReadFile(filepath.Join(repo, "plain")); string(got) != "b\n" {
		t.Errorf("not planned again: %q", got)
	}
	if _, err := os.Stat(filepath.Join(repo, ".env")); err != nil {
		t.Error("the yes was forgotten")
	}
	gone(t, filepath.Join(repo, "id_rsa"))
}

func TestFilesHideSecretsEverywhere(t *testing.T) {
	const live, own = "ghp_live_for_tests", "ghp_repo_for_tests"
	r, f := filesRig(t, "conflict", 200, 50, func(_ *fake, w world.World) {
		put(t, filepath.Join(w.Home(world.Workbench), ".config/ghostty/z.env"), "API_KEY="+live+"\n")
		put(t, filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/z.env"), "API_KEY="+own+"\n")
		// Only the package's version of this one looks like a secret.
		put(t, filepath.Join(w.Home(world.Workbench), ".config/ghostty/zz"), "none\n")
		put(t, filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/zz"), "api_key = "+own+"\n")
		// Only the live one.
		put(t, filepath.Join(w.Home(world.Workbench), ".config/ghostty/zzz"), "api_key = "+live+"\n")
		put(t, filepath.Join(w.Repo(world.Workbench), "ghostty/.config/ghostty/zzz"), "none\n")
	})
	r.goTo(".config/ghostty/config").press("d").see().shows("font-size = 18")
	for range 2 {
		r.press("down").see().shows("DIFF", "may be a secret", "Enter shows it.").hides(live, own)
	}
	r.press("enter").shows(own, "here   none").press("esc").hides(own)

	// In the package.
	r.press("d", "p", "g", "h", "o", "enter", "tab")
	f.to.pick(toRowID + ".config/ghostty/z.env")
	r.run(f.follow())
	r.see().shows("PREVIEW  ~/dotfiles/ghostty/.config/ghostty/z.env", "Enter shows it.").hides(own)
	// Enter also shows it when the preview has the focus.
	r.click("Enter shows it.").hides(own).press("enter").shows(own).press("esc")
	// The live file beside a harmless one of the package.
	f.at, f.list = onTo, onTo
	f.to.pick(toRowID + ".config/ghostty/zzz")
	r.run(f.follow())
	r.press("d").see().shows("DIFF", "Enter shows it.").hides(live)
}

func TestFilesFilterMarksWhatItShows(t *testing.T) {
	r, f := filesRig(t, "conflict", 200, 50)
	home := r.w.Home(world.Workbench)
	r.goTo(".config/zed/settings.json").goTo(".config").press("/", "s", "e", "t", "t")
	if n := f.from.selected(); n.Name != "settings.json" {
		t.Errorf("the cursor is on %s, not on the match", n.Name)
	}
	r.press("enter", "up", "up", "space").shows("Only what the filter shows is marked.")
	want := []string{filepath.Join(home, ".config/zed")} // all in it is marked
	if got := f.from.chosen(); !slices.Equal(got, want) {
		t.Errorf("marked %v", got)
	}
	r.press("space")
	if got := f.from.chosen(); len(got) != 0 {
		t.Errorf("still marked: %v", got)
	}
	// A folder that was found itself shows and marks all that is in it.
	r.press("esc", "/", "z", "e", "d").shows("settings.json").press("enter", "space")
	if got := f.from.chosen(); !slices.Equal(got, want) {
		t.Errorf("marked %v", got)
	}
}

func TestFilesTargetFollowsTheSource(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50)
	// An import into a chosen package leaves that only as a proposal.
	r.goTo(".inputrc").press("space", "p", "b", "a", "s", "h", "enter", "i", "enter", "enter").shows("TO bash")
	r.from("~/old-dotfiles").hides("TO bash").goTo("vim").press("space").shows("TO vim")
	r.press("i", "enter", "enter").goTo("misc").press("space").shows("TO misc")
	r.press("~").hides("TO misc")
	// A package that was chosen for this source stays.
	r.from("~/old-dotfiles").press("p", "n", "v", "enter").goTo("misc").press("space").shows("TO nvim")
	if f.target != "nvim" {
		t.Errorf("the target is %s", f.target)
	}
}

func TestFilesSayWhichMarksAreHidden(t *testing.T) {
	r, _ := filesRig(t, "synced", 200, 50)
	r.press(".").goTo("Documents").press("space").goTo(".inputrc").press("space").hides("not shown")
	r.press(".").shows("2 marked, 1 not shown")
	r.press("n", "x", "enter").shows("+ .inputrc", "+ Documents/notes.txt").press("esc", "*").hides("not shown")
}

func TestFilesWhereThePackageIsUsed(t *testing.T) {
	setUp := func(profile string, extras ...string) func(*fake, world.World) {
		return func(f *fake, w world.World) {
			c, err := machine.Load(f.Paths)
			if err == nil {
				c.Profile, c.Extras = profile, extras
				err = machine.Save(f.Paths, c)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name, profile, pkg string
		extras, keys       []string // in the dialog
		shows, hides       []string
		called             string
	}{
		{"new", "workbench", "zz", nil, nil, []string{"■ Link back", "✓ in profile workbench, on every machine that has it"}, nil, "profile=workbench"},
		{"new, as an extra", "workbench", "zz", nil, []string{"down", "down", "space"}, []string{"■ Link back", "✓ only on this machine"}, nil, "extra"},
		{"new, nowhere", "workbench", "zz", nil, []string{"up", "space"}, []string{"□ Link back", "✓ nowhere yet"}, nil, "copyonly"},
		{"nowhere, then links after all", "workbench", "zz", nil, []string{"up", "space", "down", "space"}, []string{"■ Link back", "✓ in profile"}, nil, "profile=workbench"},
		{"in the profile without links", "workbench", "zz", nil, []string{"space"}, []string{"□ Link back", "✓ in profile"}, nil, "copyonly profile=workbench"},
		{"an extra without links is nowhere", "workbench", "zz", nil, []string{"down", "down", "space", "up", "up", "space"}, []string{"□ Link back", "✓ nowhere yet"}, nil, "copyonly"},
		{"an extra brings the links back", "workbench", "zz", nil, []string{"space", "down", "down", "space"}, []string{"■ Link back", "✓ only on this machine"}, nil, "extra"},
		{"without a profile", "", "zz", nil, nil, []string{"✓ only on this machine"}, []string{"in profile"}, "extra"},
		{"a broken profile", "gone", "zz", nil, nil, []string{"□ Link back", "✓ nowhere yet"}, []string{"in profile", "only on this"}, "copyonly"},
		{"an extra already", "workbench", "btop", []string{"btop"}, nil, []string{"✓ only on this machine"}, []string{"nowhere yet"}, "extra"},
		{"in the profile already", "workbench", "bash", nil, nil, []string{"Used here already, through profile base."}, []string{"in profile workbench", "nowhere"}, ""},
		{"of another machine", "workbench", "tmux", nil, nil, []string{"✓ only on this machine"}, nil, "extra"},
	} {
		r, _ := filesRig(t, "synced", 200, 50, setUp(c.profile, c.extras...))
		r.goTo(".inputrc").press("space", "p")
		r.send(tea.PasteMsg{Content: c.pkg})
		r.press("enter", "i").press(c.keys...).shows(c.shows...).hides(c.hides...).press("enter")
		if got, want := r.be.called(), strings.TrimSpace("import "+c.pkg+" "+c.called); got != want {
			t.Errorf("%s: called %q, want %q", c.name, got, want)
		}
	}
	// It ends with the package in andre.yml, and the review says so before.
	r, _ := filesRig(t, "synced", 200, 50)
	yml := filepath.Join(r.w.Repo(world.Workbench), "andre.yml")
	before, _ := os.ReadFile(yml)
	r.goTo(".inputrc").press("space", "n").press("enter", "enter").shows("IN THE REPO", "inputrc goes into profile workbench")
	if now, _ := os.ReadFile(yml); string(now) != string(before) {
		t.Error("andre.yml changed before the yes")
	}
	r.press("enter").shows("in sync")
	want := strings.Replace(string(before), "packages: [aerospace]", "packages: [aerospace, inputrc]", 1)
	if now, _ := os.ReadFile(yml); string(now) != want {
		t.Errorf("andre.yml is\n%s", now)
	}
}

func TestFilesStopACopy(t *testing.T) {
	for _, stop := range []func(*rig){
		func(r *rig) { r.send(press("esc")) },
		func(r *rig) { x, y := r.find("Stop "); r.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}) },
	} {
		r, f := filesRig(t, "synced", 120, 40)
		hold := make(chan struct{})
		r.be.wait["import"] = hold
		r.goTo(".config/zed").press("space", "n", "enter")
		r.send(press("enter"))
		r.shows("0 of 1", ".config/zed/settings.json  ")
		stop(r)
		r.shows("Stopping.")
		close(hold)
		r.settle().shows("Stopped: zed is as it was.", "+ settings.json")
		gone(t, filepath.Join(r.w.Repo(world.Workbench), "zed"))
		if len(f.from.marks) == 0 || r.m.over != nil || r.m.applying != nil {
			t.Error("the marks went, or something is still open")
		}
	}
}

func TestFilesSayThatTheCopiesGoOut(t *testing.T) {
	r, _ := filesRig(t, "synced", 120, 40)
	r.goTo(".config/zed").press("space", "n", "enter", "enter").shows("enter apply")
	hold := make(chan struct{})
	r.be.wait["undoimport"] = hold
	r.send(press("esc"))
	r.shows("Taking the copies out…")
	close(hold)
	r.settle().shows("Cancelled: the copies are out of zed again.")
}

func TestFilesByMouseAtEverySize(t *testing.T) {
	for _, w := range []int{60, 80, 120, 200} {
		at := func() *rig { r, _ := filesRig(t, "conflict", w, 24); return r }
		at().click("FROM home").shows("WHERE FILES COME FROM")
		at().click("⌕ filter").shows("part of a name")
		if w >= 80 {
			at().click("TO ▾").shows("part of a name, or a new one")
		} else {
			at().click("Package files").shows("TO ▾").click("Source").shows("FROM home")
		}
		all := "show all"
		if w == 80 { // there the names need the room
			all = "≡ all"
		}
		at().click(all).shows("Documents", "≡ hide")
		r := at().goTo(".config/ghostty/config")
		if w < 80 {
			r.press("enter")
		}
		r.see().click("diff").shows("DIFF", "content")
	}
}

func TestFilesAClickEndsTheFilter(t *testing.T) {
	r, f := filesRig(t, "conflict", 200, 50)
	r.goTo(".inputrc").press("space", "p", "b", "a", "s", "h", "enter", "/", "r", "c")
	r.click(" Import  ").shows("IMPORT INTO BASH")
	if f.input != nil || f.from.words != "rc" {
		t.Errorf("typing %v, the filter is %q", f.input != nil, f.from.words)
	}
	r.press("esc", "/").click(".inputrc")
	if f.input != nil {
		t.Error("a click on a row does not end the typing")
	}
	r.press("/").click("keep filter").shows("⌕ rc")
	r.press("/").click("esc clear").shows(".config")
}

func TestFilesNothingToImport(t *testing.T) {
	r, f := filesRig(t, "conflict", 200, 50)
	r.goTo(".config/ghostty/config").press("space", "p", "g", "h", "o", "enter", "i").shows("the review asks which to keep")
	r.shows("1 file differs from the package's: ").press("space").shows("□ Link back", "1 file differs from the package's, which stays as it is.", "So there is nothing to do.").press("enter").shows("IMPORT INTO GHOSTTY")
	if got := r.be.called(); got != "" || len(f.from.marks) == 0 {
		t.Errorf("called %q, %d marks", got, len(f.from.marks))
	}
}

func TestFilesShortWords(t *testing.T) {
	r, _ := filesRig(t, "conflict", 80, 24)
	r.shows("no package", "6 in repo").hides("in packa")
}

func TestFilesRememberTheSources(t *testing.T) {
	r, _ := filesRig(t, "synced", 200, 50)
	r.from("~/old-dotfiles")
	again := rigIn(t, r.w, world.Workbench, 200, 50).settle().press("4", "f")
	again.shows("~/old-dotfiles", "used before")
}

// TestFilesDropStaleAnswers: the listing and the look at the marks that were asked for last count.
func TestFilesDropStaleAnswers(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50)
	root := f.from.root
	r.send(listedMsg{tree: f.from, dir: root.Path, seq: root.asked - 1})
	r.shows(".inputrc")
	r.goTo(".inputrc").press("space", "p", "b", "a", "s", "h", "enter").shows("+ .inputrc")
	r.send(importLookMsg{seq: f.lookSeq - 1, err: errTest})
	r.shows("+ .inputrc").hides("the disk is on fire")
}

func TestFilesASecretToCopyIsNotShown(t *testing.T) {
	r, f := filesRig(t, "secret", 200, 50)
	r.goTo(".config/demo").press("space", "p", "z", "z", "enter", "tab")
	f.to.pick(toRowID + ".config/demo/.env")
	r.run(f.follow())
	r.see().shows("PREVIEW  ~/.config/demo/.env", "Enter shows it.").hides("fake-for-tests-only")
}

func TestFilesUseItFitsANarrowDialog(t *testing.T) {
	r, _ := filesRig(t, "synced", 56, 30)
	r.goTo(".inputrc").press("space").shows("+ New package").press("n", "enter").shows("✓ in profile workbench ").hides("on every machine")
}

// TestFilesStopTooLate: a stop that comes when all is copied takes the copies out as well.
func TestFilesStopTooLate(t *testing.T) {
	r, _ := filesRig(t, "synced", 120, 40)
	hold := make(chan struct{})
	r.be.wait["imported"] = hold
	r.goTo(".config/zed").press("space", "n", "enter")
	r.send(press("enter"))
	copied := filepath.Join(r.w.Repo(world.Workbench), "zed/.config/zed/settings.json")
	done := make(chan struct{}) // the batch hands the copying over as a message
	go func() {
		defer close(done)
		for range 4000 {
			if _, err := os.Stat(copied); err == nil {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	for wait := true; wait; {
		select {
		case msg := <-r.msgs:
			r.take(msg)
		case <-done:
			wait = false
		}
	}
	if _, err := os.Stat(copied); err != nil {
		t.Fatal("nothing was copied")
	}
	r.send(press("esc"))
	close(hold)
	r.settle().shows("Stopped: zed is as it was.")
	gone(t, filepath.Join(r.w.Repo(world.Workbench), "zed"))
}

// TestFilesAnImportEndsTheFilter: the imported file may be the only match, and is done now.
func TestFilesAnImportEndsTheFilter(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50)
	r.press("/", "i", "n", "p", "u", "t", "enter", "space", "n", "enter").hides(".bashrc").press("enter", "enter").shows("in sync", ".bashrc")
	if f.from.words != "" {
		t.Errorf("the filter is still %q", f.from.words)
	}
}

// TestFilesARepoInTheHomeStartsNowhere: in a profile its files would be copies to fix at once, and
// Stow all would replace them by links.
func TestFilesARepoInTheHomeStartsNowhere(t *testing.T) {
	r, _ := filesRig(t, "synced", 200, 50, func(_ *fake, w world.World) {
		put(t, filepath.Join(w.Home(world.Workbench), ".config/nv/.git/HEAD"), "x")
		put(t, filepath.Join(w.Home(world.Workbench), ".config/nv/init.lua"), "x\n")
	})
	r.goTo(".config/nv").press("space", "n", "enter").shows("✓ nowhere yet", "Stowing nv later").hides("✓ in profile")
	// An answer of the user stays when the files are looked at again.
	r.press("space").shows("✓ in profile workbench")
	r.run(r.m.reload())
	r.settle().shows("✓ in profile workbench").press("down", "space").shows("✓ nowhere yet")
	r.press("enter").shows("Copied 1 file into nv.", "stowing nv later replaces these files by links", "workbench · in sync")
	if got := r.be.called(); got != "import nv copyonly" {
		t.Errorf("called %s", got)
	}
}

// TestFilesOfARepoThatLivesInTheHome: ~/.vim is no store of dotfiles, so its files keep their path.
func TestFilesOfARepoThatLivesInTheHome(t *testing.T) {
	r, _ := filesRig(t, "synced", 200, 50, func(_ *fake, w world.World) {
		for _, name := range []string{".git/HEAD", "vimrc", "colors/a.vim"} {
			put(t, filepath.Join(w.Home(world.Workbench), ".vim", name), "x")
		}
	})
	r.from("~/.vim").shows("FROM home  ~/.vim").goTo("colors").press("space", "n", "enter")
	r.shows("+ .vim/colors/a.vim", "~/.vim is a repo of its own", "✓ nowhere yet").hides("→ ~/")
	// Taken as a folder, the dialog says where each file lands.
	r.press("esc")
	r.from("~/.vim", "shift+tab", "shift+tab", "shift+tab").shows("FROM folder  ~/.vim").goTo("colors").press("space", "n", "enter")
	r.shows("+ colors/a.vim → ~/colors/a.vim")
}

func TestFilesAnImportFromTheHomeClearsTheTarget(t *testing.T) {
	r, f := filesRig(t, "synced", 200, 50)
	r.goTo(".inputrc").press("space", "n", "enter", "enter", "enter").shows("in sync", "No package is chosen yet.").hides("TO inputrc")
	if f.target != "" {
		t.Errorf("the target is %s", f.target)
	}
	r.goTo(".config/zed").press("space", "i").shows("part of a name, or a new one")
	// One that was picked by hand stays, for more of the same.
	r.press("b", "a", "s", "h", "enter", "enter", "enter").shows("in sync", "TO bash")
	r.goTo(".ssh").press("space", "i").shows("IMPORT INTO BASH")
}

func TestFilesTheBorderIsReachableAt80Columns(t *testing.T) {
	at := func() *rig {
		r, _ := filesRig(t, "synced", 80, 24)
		return r.from("~/old-dotfiles").shows("FROM old repo  …", "⌕  ≡ ")
	}
	at().click("⌕  ≡").shows("part of a name")
	r := at()
	x, y := r.find("⌕  ≡")
	r.clickAt(x+3, y).shows("Showing everything")
	at().click("FROM old repo").shows("WHERE FILES COME FROM")
}

func TestFilesTheSourceHintIsAField(t *testing.T) {
	r, _ := filesRig(t, "synced", 120, 40)
	r.press("f").shows("Folder: ", "a folder, such as ~/old-dotfiles").hides("▸ a folder")
	r.click("a folder, such as").shows("Folder: ~/", "this folder", "~/old-dotfiles")
	r.press("o", "l", "d").shows("Folder: ~/old", "▸ ~/old-dotfiles")
	r.click("Folder: ").shows("Folder: ~/old") // what is typed stays
	r.press("enter").shows("FROM old repo")
}

func TestFilesTheStateShrinksBeforeTheName(t *testing.T) {
	const long = ".a-name-of-29-cells-for-tests"
	for _, c := range []struct {
		pkg, name string
		shows     string
	}{
		{"zz", ".inputrc", "+ .inputrc         will be copied"},
		{"zz", ".a-name-of-20-cells.", "+ .a-name-of-20-cells.        new"},
		{"zz", long, "+ " + long + " "},
	} {
		r, f := filesRig(t, "synced", 80, 24, func(_ *fake, w world.World) {
			put(t, filepath.Join(w.Home(world.Workbench), c.name), "x\n")
		})
		r.goTo(c.name).press("space", "p")
		r.send(tea.PasteMsg{Content: c.pkg})
		r.press("enter").shows(c.shows)
		if row := f.toRow(f.toRows[0], 36); c.name == long && row.Right != "" {
			t.Errorf("the right side has %q", row.Right)
		}
	}
	// The mark of a possible secret is not only in the icon before the name, so it stays.
	r, f := filesRig(t, "secret", 200, 50)
	r.goTo(".config/demo").press("space", "p", "z", "z", "enter").shows("! secret?")
	if row := f.toRow(f.toRows[len(f.toRows)-1], 20); !strings.Contains(row.Right, "!") || strings.Contains(row.Right, "secret") {
		t.Errorf("the right side has %q", row.Right)
	}
}

// TestAStoppedImportOnMachine: andre was killed during the review, and says so at its next start.
func TestAStoppedImportOnMachine(t *testing.T) {
	const rel = ".config/zed/settings.json"
	stopped := func() (r *rig, copied, note string) {
		r = newRig(t, "synced", 200, 40, func(f *fake, w world.World) {
			live, err := os.ReadFile(filepath.Join(w.Home(world.Workbench), rel))
			if err != nil {
				t.Fatal(err)
			}
			copied = filepath.Join(w.Repo(world.Workbench), "zed", rel)
			note = filepath.Join(f.Paths.State, "import-1")
			put(t, copied, string(live))
			repo, err := filepath.EvalSymlinks(w.Repo(world.Workbench))
			if err != nil {
				t.Fatal(err)
			}
			put(t, note, fmt.Sprintf(`{"Repo":%q,"Package":"zed","Files":[%q]}`, repo, rel))
		}).settle()
		return r, copied, note
	}
	r, copied, _ := stopped()
	r.shows("NEEDS YOU 1", "✗ zed  import  a stopped import left "+rel+" in the package ", "Take out moves the copies to the trash")
	r.press("tab", "tab").click("Take out  ").shows("TAKE OUT OF ZED", "enter apply", "the folder zed moves to the trash").hides("in sync")
	r.press("enter").shows("in sync")
	gone(t, filepath.Dir(filepath.Dir(filepath.Dir(copied))))

	// Or it goes on.
	r, copied, note := stopped()
	r.press("4").goTo(".config/zed").press("space", "n", "enter").shows("1 file there already", "✓ in profile workbench")
	r.press("enter").shows("enter apply").press("esc").shows("Cancelled: nothing was copied", "1 to fix")
	r.press("i", "enter", "enter").shows("in sync")
	if to, err := os.Readlink(filepath.Join(r.w.Home(world.Workbench), rel)); err != nil || to != "../../dotfiles/zed/"+rel {
		t.Errorf("the original is %q, %v", to, err)
	}
	if _, err := os.Stat(copied); err != nil {
		t.Error(err)
	}
	gone(t, note)
}
