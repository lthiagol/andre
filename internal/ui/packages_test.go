package ui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/importer"
	"andre/internal/link"
)

func (f *fake) Editor(path string) (*exec.Cmd, error) {
	if err := f.call("editor", f.Short(path)); err != nil {
		return nil, err
	}
	return exec.Command("true"), nil
}

func (f *fake) NewPackage(s *app.Snapshot, name string) error {
	if err := f.call("new", name); err != nil {
		return err
	}
	return f.App.NewPackage(s, name)
}

func (f *fake) RenamePackage(s *app.Snapshot, old, new string) (*app.Change, error) {
	if err := f.call("rename", old, new); err != nil {
		return nil, err
	}
	return f.App.RenamePackage(s, old, new)
}

func (f *fake) DeletePackage(s *app.Snapshot, name string) (*app.Change, error) {
	if err := f.call("delete", name); err != nil {
		return nil, err
	}
	return f.App.DeletePackage(s, name)
}

// onPackage opens the tab with a package selected.
func onPackage(t *testing.T, scenario, name string, w, h int) (*rig, *packagesTab) {
	t.Helper()
	r := newRig(t, scenario, w, h).settle().press("2")
	p := r.m.tabs[1].(*packagesTab)
	if !p.list.pick(pkgKey(name)) {
		t.Fatalf("no package %s", name)
	}
	p.syncFiles()
	r.send(nil)
	return r.settle(), p
}

func (r *rig) typeText(text string) *rig {
	r.t.Helper()
	for _, c := range text {
		r.press(string(c))
	}
	return r
}

func TestPackagesFillEverySize(t *testing.T) {
	for _, sc := range world.Scenarios {
		if sc.Name == "empty" {
			continue // the first run
		}
		for _, keys := range [][]string{{}, {"tab"}, {"/", "s"}, {"/", "z", "z"}, {"space", "down", "space"}, {"n", "n"}, {"R"}, {"D"}, {"u"}, {"end"}} {
			r := newRig(t, sc.Name, 80, 24).settle().press("2").press(keys...)
			for _, size := range sizes {
				r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				r.settle().full(sc.Name + ", packages " + strings.Join(keys, " "))
			}
		}
	}
	r := newRig(t, "synced", 80, 24).settle().press("2")
	none := *r.m.snap
	none.Packages = nil
	r.be.load = func() (*app.Snapshot, error) { return &none, nil }
	r.press("r").shows("PACKAGES 0", "No packages yet", "New")
	for _, size := range sizes {
		r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		r.full("no packages")
	}
	for _, key := range []string{"s", "u", "i", "e", "R", "D"} {
		r.press(key).shows(pkgActions[key].word + ": no package is selected.")
	}
}

func TestPackagesShowWhatTheyAre(t *testing.T) {
	r, _ := onPackage(t, "conflict", "nvim", 120, 40)
	r.shows("PACKAGES 10", "NOT ON THIS MACHINE", "◐ nvim", "2/3", "partly linked · 2 of 3 files", "from base",
		"base → ", "~/dotfiles/nvim", "FILES 3", "○ ~/.config/nvim/")
	r, _ = onPackage(t, "synced", "tmux", 120, 40)
	r.shows("not linked", "not wanted; stow makes it an extra", "server", "Unstow: no file is linked here.")
	r, _ = onPackage(t, "synced", "btop", 120, 40)
	r.shows("an extra, on top of the profile", "in no profile, only an extra here")

	// A file that git sees as changed.
	r, _ = onPackage(t, "synced", "nvim", 120, 40)
	r.hides("changed in git")
	if err := os.WriteFile(filepath.Join(r.w.Repo(world.Workbench), "nvim/.config/nvim/init.lua"), []byte("-- new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.press("r")
	for _, line := range strings.Split(r.text(), "\n") {
		if strings.Contains(line, "changed in git") != strings.Contains(line, "nvim/init.lua") {
			t.Errorf("the wrong line: %s", line)
		}
	}
	r.shows("changed in git")
}

func TestPackageButtonsAreTheirKeys(t *testing.T) {
	for _, c := range []struct {
		scenario, pkg, key, button string
		calls, shows               string
	}{
		{"conflict", "nvim", "s", " Stow  ", "stow nvim", "STOW NVIM"},
		{"synced", "nvim", "u", " Unstow  ", "", "UNSTOW NVIM"},
		{"synced", "nvim", "i", " Add files  ", "", "▌Files"},
		{"synced", "nvim", "e", " Edit  ", "editor ~/dotfiles/nvim/.config/nvim/init.lua", "PACKAGES 10"},
		{"synced", "nvim", "R", " Rename  ", "", "RENAME NVIM"},
		{"synced", "nvim", "D", " Delete  ", "", "DELETE NVIM"},
		{"synced", "nvim", "n", " New  ", "", "NEW PACKAGE"},
		{"synced", "nvim", "space", " Mark  ", "", "1 marked"},
		{"synced", "nvim", "/", " Filter  ", "", "PACKAGES 10 of 10"},
	} {
		byKey, _ := onPackage(t, c.scenario, c.pkg, 120, 40)
		byClick, _ := onPackage(t, c.scenario, c.pkg, 120, 40)
		byKey.press(c.key)
		byClick.click(c.button)
		for how, r := range map[string]*rig{"key": byKey, "click": byClick} {
			if c.key == "i" {
				if r.m.tab != filesTabAt {
					t.Errorf("i by %s: tab %d", how, r.m.tab)
				}
				if got := r.m.tabs[filesTabAt].(*filesTab).target; got != "nvim" {
					t.Errorf("i by %s: files go to %q", how, got)
				}
			} else {
				r.shows(c.shows)
			}
			if got := r.be.called(); got != c.calls {
				t.Errorf("%s by %s called %q, want %q", c.key, how, got, c.calls)
			}
		}
	}
}

func TestPackageButtonsThatAreOff(t *testing.T) {
	for _, c := range []struct{ pkg, key, button, why string }{
		{"nvim", "s", " Stow  ", "Stow: everything is linked already."},
		{"tmux", "u", " Unstow  ", "Unstow: no file is linked here."},
	} {
		r, _ := onPackage(t, "synced", c.pkg, 120, 40)
		r.shows(c.why) // in the detail
		r.click(c.button)
		if r.m.msg.text != "" || r.m.dlg != nil || r.m.over != nil {
			t.Errorf("%s: the button is not off", c.button)
		}
		r.press(c.key)
		if r.m.msg.text != c.why || r.be.called() != "" {
			t.Errorf("%s said %q and called %q", c.key, r.m.msg.text, r.be.called())
		}
	}
	r, _ := onPackage(t, "synced", "nvim", 120, 40)
	r.be.fail["editor"] = errors.New("$EDITOR is not set")
	r.press("e").shows("$EDITOR is not set")
}

func TestMarkedPackages(t *testing.T) {
	r, p := onPackage(t, "synced", "bash", 120, 40)
	r.press("space")
	p.list.pick(pkgKey("nvim"))
	r.press("space").shows("2 marked", "Marked: bash, nvim").press("/", "t", "m", "enter") // the filter hides them
	r.press("r").shows("2 marked")
	r.press("u").shows("UNSTOW BASH, NVIM").press("enter").shows("UNSTOW BASH, NVIM", "links to remove")
	r.apply()
	if got := r.be.called(); got != "unstow bash nvim; apply" {
		t.Fatalf("called %q", got)
	}
	if len(p.marked) != 0 {
		t.Errorf("still marked: %v", p.marked)
	}
	for _, rel := range []string{".bashrc", ".config/nvim/init.lua"} {
		if _, err := os.Lstat(filepath.Join(r.w.Home(world.Workbench), rel)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", rel, err)
		}
	}
}

// TestMarksAreForStowAndUnstow: the rest does what the screen shows, also with a mark elsewhere.
func TestMarksAreForStowAndUnstow(t *testing.T) {
	for _, marked := range [][]string{{"bash"}, {"bash", "btop"}} {
		for key, shows := range map[string]string{
			"R": "RENAME NVIM", "D": "DELETE NVIM", "e": "PACKAGES 10", "i": "▌Files", "u": "UNSTOW " + strings.ToUpper(strings.Join(marked, ", ")),
		} {
			r, p := onPackage(t, "synced", "nvim", 120, 40)
			for _, name := range marked {
				p.marked[name] = true
			}
			r.press(key)
			if key != "i" {
				r.shows(shows)
			} else if got := r.m.tabs[filesTabAt].(*filesTab).target; r.m.tab != filesTabAt || got != "nvim" {
				t.Errorf("i: tab %d, files go to %q", r.m.tab, got)
			}
			if key == "e" && r.be.called() != "editor ~/dotfiles/nvim/.config/nvim/init.lua" {
				t.Errorf("e called %q", r.be.called())
			}
		}
	}
}

// TestButtonsWhileFiltering: a click on a button ends the typing, and is no letter of the filter.
func TestButtonsWhileFiltering(t *testing.T) {
	open := func() (*rig, *packagesTab) {
		r, p := onPackage(t, "synced", "nvim", 120, 40)
		return r.press("/", "n", "v"), p
	}
	r, _ := open()
	seen := map[string]bool{}
	for _, hit := range r.m.screenBlock().Hits {
		key, ok := strings.CutPrefix(hit.ID, "key:")
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		r, p := open()
		before := r.text()
		r.clickAt(hit.X, hit.Y)
		want := map[string]string{"esc": ""}
		if text, ok := want[key]; !ok {
			text = "nv"
			if p.filter.Value() != text {
				t.Errorf("a click on %s made the filter %q", key, p.filter.Value())
			}
		} else if p.filter.Value() != text {
			t.Errorf("esc left the filter %q", p.filter.Value())
		}
		if p.typing && key != "/" {
			t.Errorf("after a click on %s it still types", key)
		}
		if key != "/" && r.text() == before && !r.quit {
			t.Errorf("a click on %s did nothing", key)
		}
	}
	for _, key := range []string{"n", "space", "/", "u", "i", "e", "R", "D", "enter", "esc", "ctrl+c"} {
		if !seen[key] {
			t.Errorf("%s was not on screen", key)
		}
	}
	r, _ = open()
	r.click(" Unstow  ").shows("UNSTOW NVIM")
}

func TestFoldersThatCannotBeAPackage(t *testing.T) {
	bad := func(_ *fake, w world.World) {
		if err := os.Mkdir(filepath.Join(w.Repo(world.Workbench), "-old"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w.Repo(world.Workbench), "-old", ".oldrc"), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := newRig(t, "synced", 120, 40, bad).settle().press("2", "end")
	r.shows("PACKAGES 10", "NOT A NAME FOR A PACKAGE", "! -old", "~/dotfiles/-old", "Rename gives it another one")
	p := r.m.tabs[1].(*packagesTab)
	for _, size := range sizes {
		r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		r.full("a bad name")
	}
	r.hides("Add files brings some in") // it cannot be done here
	r.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	for _, hit := range r.m.screenBlock().Hits {
		if slices.Contains([]string{"key:s", "key:u", "key:i", "key:e", "key:D", "key:space"}, hit.ID) {
			t.Errorf("%s can be clicked", hit.ID)
		}
	}
	for _, key := range []string{"s", "u", "i", "e", "D"} {
		if r.press(key); r.m.msg.text != pkgActions[key].word+": it needs another name first." {
			t.Errorf("%s said %q", key, r.m.msg.text)
		}
	}
	if r.press("space").shows("press R to give it another name"); len(p.marked) != 0 || r.be.called() != "" {
		t.Errorf("marked %v, called %q", p.marked, r.be.called())
	}
	r.press("R").shows("RENAME -OLD", "it is a package").press("home")
	r.send(tea.KeyPressMsg{Code: tea.KeyDelete})
	r.press("enter").shows("RENAME -OLD TO OLD", "the folder -old becomes old")
	r.apply().shows("PACKAGES 11").hides("NOT A NAME FOR A PACKAGE")
	if p.list.key != pkgKey("old") {
		t.Errorf("selected %s", p.list.key)
	}
	if got, err := os.ReadFile(filepath.Join(r.w.Repo(world.Workbench), "old/.oldrc")); string(got) != "x\n" {
		t.Errorf("the file is %q, %v", got, err)
	}
}

func TestPreviewOfASecretWaitsForEnter(t *testing.T) {
	const value = "abcdefghijklmnop"
	r := newRig(t, "synced", 200, 50, func(_ *fake, w world.World) {
		if err := os.WriteFile(filepath.Join(w.Repo(world.Workbench), "bash/.bashrc"), []byte("api_key = "+value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}).settle().press("2")
	p := r.m.tabs[1].(*packagesTab)
	p.list.pick(pkgKey("bash"))
	p.syncFiles()
	r.press("tab")
	p.files.pick("packages:file:bash/.bashrc")
	r.send(nil)
	r.settle().shows("may be a secret: ", "Enter shows it.", "enter show").hides(value)
	r.press("r").hides(value) // a reload does not open it
	r.press("enter").shows(value, "may be a secret: ").hides("Enter shows it.", "enter show")
	r.press("esc").shows("Enter shows it.").hides(value)
	// When nobody can tell, it is not shown.
	r.send(pkgPreviewMsg{path: p.file.path, gen: p.file.gen, file: File{Text: value}, err: errTest})
	r.shows(errTest.Error()).hides(value)
}

// TestLongPackageNames: the list is as wide as its names need.
func TestLongPackageNames(t *testing.T) {
	r, _ := onPackage(t, "synced", "starship", 80, 24)
	r.shows("aerospace      workbench ", "starship-lite ")
}

// apply waits until the review takes enter, and applies.
func (r *rig) apply() *rig {
	r.t.Helper()
	if !r.m.reviewing() {
		r.t.Fatalf("no review:\n%s", r.text())
	}
	r.settle().press("enter")
	if r.m.reviewing() {
		r.t.Fatalf("not applied:\n%s", r.text())
	}
	return r
}

func TestUnstowLeavesCopies(t *testing.T) {
	r, _ := onPackage(t, "synced", "bash", 120, 40)
	live := filepath.Join(r.w.Home(world.Workbench), ".bashrc")
	want, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	r.press("u", "right", "enter").shows("a real copy stays")
	r.apply()
	fi, err := os.Lstat(live)
	if err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("%v, %v", fi, err)
	}
	if got, _ := os.ReadFile(live); string(got) != string(want) {
		t.Errorf("the copy is %q", got)
	}
}

func TestPackageSelectionIsAName(t *testing.T) {
	r, p := onPackage(t, "synced", "nvim", 120, 40)
	p.files.nav("end")
	file := p.files.key
	next := *r.m.snap
	next.Packages = append([]app.Package{{Name: "aaa"}}, r.m.snap.Packages[1:]...)
	r.be.load = func() (*app.Snapshot, error) { return &next, nil }
	if r.press("r"); p.list.key != pkgKey("nvim") || p.files.key != file {
		t.Errorf("selected %s and %s", p.list.key, p.files.key)
	}
}

func TestPackageFilter(t *testing.T) {
	r, p := onPackage(t, "synced", "bash", 120, 40)
	r.press("/").typeText("Star").shows("PACKAGES 2 of 10", "starship-lite").hides("ghostty")
	r.typeText("q").shows("No name has this in it")
	if r.quit {
		t.Fatal("q quit while typing")
	}
	r.press("backspace", "enter", "down")
	if p.list.key != pkgKey("starship-lite") {
		t.Errorf("selected %s", p.list.key)
	}
	r.press("esc").shows("PACKAGES 10", "ghostty")
	r.press("/")
	r.send(tea.PasteMsg{Content: "nv"})
	r.shows("PACKAGES 1 of 10").press("esc").shows("PACKAGES 10")
}

func TestNewPackage(t *testing.T) {
	r, p := onPackage(t, "synced", "bash", 120, 40)
	r.press("n", "enter") // no name yet
	if r.m.dlg == nil {
		t.Fatal("it took an empty name")
	}
	r.typeText("Nvim").shows("There is a package nvim already.").press("enter")
	for range 4 {
		r.press("backspace")
	}
	r.typeText(".q").shows("Use up to 64 characters").press("enter")
	if got := r.be.called(); got != "" {
		t.Fatalf("called %q for a bad name", got)
	}
	r.press("backspace", "backspace")
	r.send(tea.PasteMsg{Content: "zed"})
	r.press("enter").shows("Made the package zed.", "PACKAGES 11", "no files yet", "Edit: there is no file to open.")
	if p.list.key != pkgKey("zed") {
		t.Errorf("selected %s", p.list.key)
	}
	if fi, err := os.Stat(filepath.Join(r.w.Repo(world.Workbench), "zed")); err != nil || !fi.IsDir() {
		t.Errorf("%v, %v", fi, err)
	}
	r.be.fail["new"] = errTest
	r.press("n").typeText("x").press("enter").shows(errTest.Error())
}

func TestRenamePackage(t *testing.T) {
	r, p := onPackage(t, "synced", "bash", 120, 40)
	r.press("R").shows("The profiles and the links here follow.").press("enter").typeText("2").press("enter")
	r.shows("RENAME BASH TO BASH2", "IN THE REPO", "the folder bash becomes bash2", "andre.yml: bash becomes bash2 in base")
	r.apply().shows("Done: Rename bash to bash2.", "in sync")
	if p.list.key != pkgKey("bash2") {
		t.Errorf("selected %s", p.list.key)
	}
	if to, err := os.Readlink(filepath.Join(r.w.Home(world.Workbench), ".bashrc")); to != "dotfiles/bash2/.bashrc" {
		t.Errorf("the link leads to %q, %v", to, err)
	}
}

func TestDeletePackage(t *testing.T) {
	r, _ := onPackage(t, "synced", "bash", 120, 40)
	r.press("D").shows("Profiles that lose it:", "base → ", "goes to andre's trash").press("enter")
	if r.m.dlg != nil || r.be.called() != "" {
		t.Fatalf("enter is not Cancel: called %q", r.be.called())
	}
	r.press("D", "d").shows("DELETE BASH", "IN THE REPO", "moves to the trash")
	r.apply().shows("Trash: ~/.local/state/andre/trash/", "PACKAGES 9")
	home := r.w.Home(world.Workbench)
	if found, _ := filepath.Glob(filepath.Join(home, ".local/state/andre/trash/*/bash/.bashrc")); len(found) != 1 {
		t.Errorf("in the trash: %v", found)
	}
	for _, path := range []string{".bashrc", "dotfiles/bash"} {
		if _, err := os.Lstat(filepath.Join(home, path)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestDeleteAPackageWithoutLinks(t *testing.T) {
	r, _ := onPackage(t, "synced", "tmux", 120, 40)
	r.press("D", "left", "enter").shows("no links change", "the folder tmux moves to the trash")
	r.apply().shows("PACKAGES 9")
	if _, err := os.Lstat(filepath.Join(r.w.Repo(world.Workbench), "tmux")); !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
}

func TestPackagePreview(t *testing.T) {
	r, p := onPackage(t, "synced", "nvim", 120, 40)
	r.hides("PREVIEW")
	r.send(tea.WindowSizeMsg{Width: 200, Height: 50}) // no key: the resize asks for it
	data, err := os.ReadFile(filepath.Join(r.w.Repo(world.Workbench), "nvim/.config/nvim/init.lua"))
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(string(data), "\n")
	r.settle().shows("PREVIEW  init.lua", line)
	r.press("tab", "down").shows("PREVIEW  " + filepath.Base(p.files.key))
	// An answer about another file is not shown.
	r.send(pkgPreviewMsg{path: "/else", gen: r.m.seq, file: File{Text: "not this"}})
	r.hides("not this")
}

func TestPackagesNarrow(t *testing.T) {
	r, _ := onPackage(t, "synced", "nvim", 60, 24)
	r.shows("PACKAGES 10").hides("FILES").press("enter").shows("FILES 3", "init.lua").hides("PACKAGES 10")
	r.press("esc").shows("PACKAGES 10")
}

// The review.

// importing opens the review of an import with a package of its own, as the Files tab does.
func importing(r *rig, rel, pkg string) *app.Change {
	r.t.Helper()
	var made *app.Change
	src := importer.Source{Dir: "~"}
	r.run(r.m.planUndo(func(s *app.Snapshot) (*app.Change, error) {
		look, err := r.be.LookImport(context.Background(), s, src, []string{rel}, pkg)
		if err != nil {
			return nil, err
		}
		c, _, err := r.be.Import(context.Background(), s, look, src, pkg, app.ImportOptions{Extra: true})
		made = c
		return c, err
	}, func(c *app.Change) (string, error) {
		_ = r.be.call("undo")
		return "Taken out again.", r.be.App.UndoImport(c)
	}))
	r.settle()
	return made
}

func TestACancelledReviewIsTakenBack(t *testing.T) {
	const rel = ".inputrc"
	for name, leave := range map[string]func(*rig){
		"esc":          func(r *rig) { r.press("esc").shows("Taken out again.") },
		"another tab":  func(r *rig) { r.press("3").shows("Taken out again.") },
		"quit":         func(r *rig) { r.press("q") },
		"ctrl+c":       func(r *rig) { r.press("ctrl+c") },
		"failed":       func(r *rig) { r.be.fail["apply"] = errTest; r.apply().shows("IT DID NOT WORK") },
		"never opened": nil,
	} {
		r := newRig(t, "synced", 120, 40).settle()
		if err := os.WriteFile(filepath.Join(r.w.Home(world.Workbench), rel), []byte("set bell-style none\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if leave == nil {
			r.m.over = newReview(r.m.shell, must(r.be.App.StowAll(r.m.snap)), nil)
			importing(r, rel, "readline")
		} else {
			importing(r, rel, "readline")
			if !r.m.reviewing() {
				t.Fatalf("%s: no review:\n%s", name, r.text())
			}
			if _, err := os.Stat(filepath.Join(r.w.Repo(world.Workbench), "readline", rel)); err != nil {
				t.Fatal(err)
			}
			leave(r)
		}
		if err := r.m.end(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(r.w.Repo(world.Workbench), "readline", rel)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the copy is still there: %v", name, err)
		}
		if n := strings.Count(r.be.called(), "undo"); n != 1 {
			t.Errorf("%s: undone %d times", name, n)
		}
	}
}

func must(c *app.Change, err error) *app.Change {
	if err != nil {
		panic(err)
	}
	return c
}

func TestAnAppliedReviewIsNotTakenBack(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	if err := os.WriteFile(filepath.Join(r.w.Home(world.Workbench), ".inputrc"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	importing(r, ".inputrc", "readline")
	r.press("r")
	r.apply()
	if err := r.m.end(); err != nil || strings.Contains(r.be.called(), "undo") {
		t.Errorf("%v, called %q", err, r.be.called())
	}
}

func TestAnUndoThatFailsIsShown(t *testing.T) {
	open := func() *rig {
		r := newRig(t, "conflict", 120, 40).settle()
		r.run(r.m.planUndo(r.be.App.StowAll, func(*app.Change) (string, error) { return "", errTest }))
		return r.settle()
	}
	open().press("esc").shows(errTest.Error())
	if err := open().press("q").m.end(); !errors.Is(err, errTest) {
		t.Errorf("after quitting: %v", err)
	}
	// The end tries it once more, and says nothing when that works.
	for fails, want := range map[int]error{1: nil, 2: errTest} {
		r, n := newRig(t, "conflict", 120, 40).settle(), 0
		r.run(r.m.planUndo(r.be.App.StowAll, func(*app.Change) (string, error) {
			if n++; n <= fails {
				return "", errTest
			}
			return "", nil
		}))
		r.settle().press("esc").shows(errTest.Error())
		if err := r.m.end(); !errors.Is(err, want) || n != 2 {
			t.Errorf("failing %d times: undone %d times, the end says %v", fails, n, err)
		}
	}
}

func TestKeepMineOfASecretAsks(t *testing.T) {
	const value = "abcdefghijklmnop"
	r := newRig(t, "conflict", 120, 40).settle()
	if err := os.WriteFile(filepath.Join(r.w.Home(world.Workbench), ghostty), []byte("api_key = "+value+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := importing(r, ghostty, "ghostty")
	r.shows("may be a secret", "no answer yet")
	answer := func() link.Answer { return c.Plan.Conflicts[0].Answer }
	if r.press("M").shows("1 file may be a secret"); answer() != link.Unanswered || r.m.dlg != nil {
		t.Fatalf("M answered %s", answer())
	}
	r.press("m").shows("THIS MAY BE A SECRET", "api_key")
	if d := r.m.dlg.(*choice); strings.Contains(strings.Join(d.lines, "\n"), value) {
		t.Error("the dialog shows the secret")
	}
	if r.press("enter"); answer() != link.Unanswered || c.SecretsOK || r.m.dlg != nil {
		t.Fatalf("enter is a yes: %s", answer())
	}
	if r.press("m", "y"); answer() != link.KeepMine || !c.SecretsOK {
		t.Fatalf("after the yes: %s, %v", answer(), c.SecretsOK)
	}
	r.apply()
	if got, _ := os.ReadFile(filepath.Join(r.w.Repo(world.Workbench), "ghostty", ghostty)); string(got) != "api_key = "+value+"\n" {
		t.Errorf("the package has %q", got)
	}
}

func TestAReviewWithOnlyRepoLines(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	r.run(r.m.plan(func(s *app.Snapshot) (*app.Change, error) {
		c, err := r.be.App.StowAll(s)
		if err == nil {
			c.Repo = []string{"something in the repo"}
		}
		return c, err
	}))
	r.settle().shows("IN THE REPO", "something in the repo", "Apply").hides("Nothing to change")
	if r.apply(); r.be.called() != "apply" {
		t.Errorf("called %q", r.be.called())
	}
}
