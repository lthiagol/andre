package app

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"andre/e2e/world"
	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

func onStep(name string, do func()) func(string) error {
	return func(step string) error {
		if step == name {
			do()
		}
		return nil
	}
}

func failAt(name string) func(string) error {
	return func(step string) error {
		if step == name {
			return errors.New("boom")
		}
		return nil
	}
}

// killAt applies a change and stops at a step without any undo.
func killAt(t *testing.T, a App, step string, plan func(a App) (*Change, error)) {
	t.Helper()
	a.hook = onStep(step, func() { panic("killed") })
	c, err := plan(a)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() != "killed" {
			t.Fatalf("it never came to %s", step)
		}
	}()
	a.Apply(c, nil)
}

func wantErr(t *testing.T, what string, err error, is error, texts ...string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", what)
		return
	}
	if is != nil && !errors.Is(err, is) {
		t.Errorf("%s: got %v, want %v", what, err, is)
	}
	for _, x := range texts {
		if !strings.Contains(err.Error(), x) {
			t.Errorf("%s: %q does not say %q", what, err, x)
		}
	}
}

func folder(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return string(data)
}

// TestRenameKeepsEmptyFolders: a package without files, and empty folders in one with files.
func TestRenameKeepsEmptyFolders(t *testing.T) {
	for _, listed := range []bool{false, true} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		if err := a.NewPackage(load(t, a), "fresh"); err != nil {
			t.Fatal(err)
		}
		want := []string{"- dotfiles/fresh", "+ dotfiles/newer"}
		if listed {
			editRepo(t, w, world.Workbench, "packages: [aerospace]", "packages: [aerospace, fresh]")
			want = []string{"~ dotfiles/andre.yml", "- dotfiles/fresh", "+ dotfiles/newer"}
		}
		before := snap(t, a)
		c, err := a.RenamePackage(load(t, a), "fresh", "newer")
		apply(t, a, c, err)
		equal(t, "diff", diff(before, snap(t, a)), want)
		if s := load(t, a); !s.InSync {
			t.Errorf("not in sync: %q", problems(a, s))
		}
	}

	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	folder(t, filepath.Join(w.Repo(world.Workbench), "bash", "plugin", ".git", "refs", "tags"))
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	apply(t, a, c, err)
	if !exists(filepath.Join(w.Repo(world.Workbench), "shell", "plugin", ".git", "refs", "tags")) {
		t.Error("an empty folder of the package is lost")
	}
	if exists(filepath.Join(w.Repo(world.Workbench), "bash")) {
		t.Error("the old folder is still there")
	}
}

// TestLinksToWhatLeaves: another file of the repo is a link to the one that leaves.
func TestLinksToWhatLeaves(t *testing.T) {
	rename := func(a App, s *Snapshot) (*Change, error) { return a.RenamePackage(s, "bash", "shell") }
	remove := func(a App, s *Snapshot) (*Change, error) { return a.DeletePackage(s, "bash") }
	takeOut := func(a App, s *Snapshot) (*Change, error) { return a.TakeOut(s, "bash", []string{".bashrc"}) }
	move := func(a App, s *Snapshot) (*Change, error) { return a.MoveFiles(s, "bash", "git", []string{".bashrc"}) }
	both := func(a App, s *Snapshot) (*Change, error) {
		return a.MoveFiles(s, "bash", "git", []string{".alias", ".bashrc"})
	}
	other := func(a App, s *Snapshot) (*Change, error) { return a.TakeOut(s, "bash", []string{".profile"}) }
	for _, c := range []struct {
		name     string
		at, dest string // a link in the repo; %repo is its path
		plan     func(a App, s *Snapshot) (*Change, error)
		want     string // "" when it may go on
	}{
		{"rename, from another package", "git/.alias", "../bash/.bashrc", rename, ".alias of the package git is a link to bash"},
		{"delete, from another package", "git/.alias", "../bash/.bashrc", remove, ".alias of the package git is a link to bash"},
		{"take out, from another package", "git/.alias", "../bash/.bashrc", takeOut, ".alias of the package git is a link to bash/.bashrc"},
		{"move, from another package", "git/.alias", "../bash/.bashrc", move, ".alias of the package git is a link to bash/.bashrc"},
		{"through a package that nobody uses", "tmux/.alias", "%repo/bash/.bashrc", takeOut, ".alias of the package tmux"},
		{"a link to the folder", "git/.all", "../bash", takeOut, ".all of the package git"},
		{"rename, from inside", "bash/.alias", ".bashrc", rename, ""},
		{"rename, from inside by its whole path", "bash/.alias", "%repo/bash/.bashrc", rename, ".alias of the package bash"},
		{"delete, from inside", "bash/.alias", ".bashrc", remove, ""},
		{"take out, from inside", "bash/.alias", ".bashrc", takeOut, ".alias of the package bash is a link to bash/.bashrc"},
		{"move, from inside", "bash/.alias", ".bashrc", move, ".alias of the package bash is a link to bash/.bashrc"},
		{"move both", "bash/.alias", ".bashrc", both, ""},
		{"move both, by its whole path", "bash/.alias", "%repo/bash/.bashrc", both, ".alias of the package bash"},
		{"another file leaves", "git/.alias", "../bash/.bashrc", other, ""},
		{"dead already", "git/.alias", "../bash/.nothing", rename, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			dots := w.Repo(world.Workbench)
			symlink(t, strings.ReplaceAll(c.dest, "%repo", dots), filepath.Join(dots, c.at))
			before := snap(t, a)
			ch, err := c.plan(a, load(t, a))
			if c.want != "" {
				wantErr(t, "plan", err, nil, c.want, "would lead to nothing")
				sameTree(t, "a refused action wrote", before, snap(t, a))
				return
			}
			apply(t, a, ch, err)
		})
	}

	// A link that is itself on the way counts too: .far leads to bash/.near, and that to .bashrc.
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	symlink(t, ".bashrc", filepath.Join(dots, "bash/.near"))
	symlink(t, "../bash/.near", filepath.Join(dots, "git/.far"))
	_, err := a.TakeOut(load(t, a), "bash", []string{".near"})
	wantErr(t, "a link on the way", err, nil, ".far of the package git is a link to bash/.near")
}

// TestOneLock: nothing writes while another andre does, and nobody waits.
func TestOneLock(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	ctx := context.Background()
	src := importer.Source{Dir: "~/old-dotfiles/vim"}
	s := load(t, a)
	stow, err := a.Stow(s, "tmux")
	if err != nil {
		t.Fatal(err)
	}
	look, err := a.LookImport(ctx, s, src, []string{"."}, "vim")
	if err != nil {
		t.Fatal(err)
	}
	copied, _, err := a.Import(ctx, s, look, src, "vim", ImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s = load(t, a)
	if look, err = a.LookImport(ctx, s, importer.Source{Dir: "~"}, []string{".inputrc"}, "bash"); err != nil {
		t.Fatal(err)
	}
	before := snap(t, a)
	unlock, err := lockRepo(a.Paths.State)
	if err != nil {
		t.Fatal(err)
	}
	for name, do := range map[string]func() error{
		"stow":           func() error { _, err := a.Apply(stow, nil); return err },
		"new package":    func() error { return a.NewPackage(s, "fresh") },
		"save profile":   func() error { return a.SaveProfile(s, "", ProfileEdit{Name: "x"}) },
		"delete profile": func() error { return a.DeleteProfile(s, "server") },
		"import": func() error {
			_, _, err := a.Import(ctx, s, look, importer.Source{Dir: "~"}, "bash", ImportOptions{})
			return err
		},
		"undo import": func() error { return a.UndoImport(copied) },
		"init":        func() error { _, err := a.Init(ctx, InitOptions{Force: true}); return err },
	} {
		wantErr(t, name, do(), link.ErrLocked, "another andre is working")
	}
	sameTree(t, "a locked out action wrote", before, snap(t, a))
	unlock()
	// The lock is free after each of them.
	if err := a.UndoImport(copied); err != nil {
		t.Error(err)
	}
	apply(t, a, stow, nil)
	if err := a.NewPackage(s, "fresh"); err != nil {
		t.Error(err)
	}
}

// TestActionsMeet: another andre acts, and a theme is saved, in the middle of a change.
func TestActionsMeet(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	remove(t, filepath.Join(a.Paths.Home, ".profile"))
	b := a
	stow, err := b.Stow(load(t, b), "bash")
	if err != nil {
		t.Fatal(err)
	}
	a.hook = onStep("the package", func() {
		_, err := b.Apply(stow, nil)
		wantErr(t, "stow during a rename", err, link.ErrLocked)
	})
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	apply(t, a, c, err)
	if _, err := b.Apply(stow, nil); err == nil {
		t.Error("a stow of the old package went on after the rename")
	}
	if exists(filepath.Join(a.Paths.Home, ".profile")) {
		t.Error("a link to the old package was made")
	}

	theme := func() { setConfig(t, a, func(c *machine.Config) { c.Theme = "nord" }) }
	a.hook = onStep("the links", theme)
	c, err = a.DeletePackage(load(t, a), "btop")
	apply(t, a, c, err)
	if s := load(t, a); s.Config.Theme != "nord" || len(s.Config.Extras) != 0 {
		t.Errorf("config is %+v", s.Config)
	}
	a.hook = nil
	setConfig(t, a, func(c *machine.Config) { c.Theme = "" })
	c, err = a.Stow(load(t, a), "tmux")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Apply(c, func(done, total int, _ link.Step) { theme() }); err != nil {
		t.Fatal(err)
	}
	s := load(t, a)
	if s.Config.Theme != "nord" {
		t.Errorf("theme %q after a stow", s.Config.Theme)
	}
	equal(t, "extras", s.Config.Extras, []string{"tmux"})

	// A hand edit of the choice itself is not written over.
	before := snap(t, a)
	c, err = a.DeletePackage(s, "tmux")
	if err != nil {
		t.Fatal(err)
	}
	a.hook = onStep("config.yml", func() { setConfig(t, a, func(c *machine.Config) { c.Profile = "server" }) })
	_, err = a.Apply(c, nil)
	wantErr(t, "a new profile meanwhile", err, link.ErrChanged, "(everything was put back)")
	equal(t, "diff", diff(before, snap(t, a)), []string{"~ .config/andre/config.yml"})
	if p := load(t, a).Config.Profile; p != "server" {
		t.Errorf("profile %q", p)
	}
}

// TestProfileOfNow: the snapshot is older than the profile that this machine uses.
func TestProfileOfNow(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	setConfig(t, a, func(c *machine.Config) { c.Profile = "server" })
	wantErr(t, "delete", a.DeleteProfile(s, "server"), nil, "active on this machine")
	if err := a.SaveProfile(s, "server", ProfileEdit{Name: "srv", Includes: []string{"base"}, Packages: []string{"tmux"}}); err != nil {
		t.Fatal(err)
	}
	if p := load(t, a).Config.Profile; p != "srv" {
		t.Errorf("profile %q, want srv", p)
	}
	setConfig(t, a, func(c *machine.Config) { c.Repo = "~/old-dotfiles" })
	wantErr(t, "another repo", a.NewPackage(s, "fresh"), link.ErrChanged)
}

func TestLockRefusesAStateFolderInTheRepo(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.Stow(load(t, a), "tmux")
	if err != nil {
		t.Fatal(err)
	}
	a.Paths.State = filepath.Join(w.Repo(world.Workbench), "state", "andre")
	_, err = a.Apply(c, nil)
	wantErr(t, "apply", err, nil, "is in the repo", "nothing was changed")
	if exists(filepath.Join(w.Repo(world.Workbench), "state")) {
		t.Error("the lock went into the repo")
	}
}

// TestDeleteOfWhatChanged: a file came into the package, or a link to it, that no review named.
func TestDeleteOfWhatChanged(t *testing.T) {
	for _, linked := range []bool{true, false} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		c, err := a.DeletePackage(load(t, a), "bash")
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(w.Repo(world.Workbench), "bash/.pulled"), "x\n")
		if linked {
			stow, err := a.Stow(load(t, a), "bash")
			apply(t, a, stow, err)
		}
		before := snap(t, a)
		_, err = a.Apply(c, func(int, int, link.Step) { t.Error("a link went before the check") })
		wantErr(t, "delete", err, link.ErrChanged, "the files of bash")
		sameTree(t, "a refused delete wrote", before, snap(t, a))
	}
	// The same right before the folder goes.
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	for name, do := range map[string]func(){
		"a file": func() { write(t, filepath.Join(dots, "bash/.pulled"), "x\n") },
		"a link": func() { symlink(t, "dotfiles/bash/.bashrc", filepath.Join(a.Paths.Home, ".bashrc")) },
	} {
		remove(t, filepath.Join(dots, "bash/.pulled"))
		a.hook = onStep("the trash", do)
		c, err := a.DeletePackage(load(t, a), "bash")
		if err != nil {
			t.Fatal(err)
		}
		_, err = a.Apply(c, nil)
		wantErr(t, name, err, link.ErrChanged, "the trash: the files of bash")
		if got := content(t, filepath.Join(a.Paths.Home, ".bashrc")); got == "" {
			t.Errorf("%s: .bashrc is empty", name)
		}
	}
}

// TestSaveProfileThatBreaksAnother looks at the profiles that include the saved one, and the extras.
func TestSaveProfileThatBreaksAnother(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	base := ProfileEdit{Name: "base", Packages: []string{"bash", "git", "ssh", "nvim", "starship-lite"}}
	write(t, filepath.Join(w.Repo(world.Workbench), "btop-lite/.config/btop/btop.conf"), "x\n")
	mac := ProfileEdit{Name: "workbench", Includes: []string{"desktop"}, Packages: []string{"aerospace", "btop-lite"}}
	s := load(t, a)
	before := snap(t, a)
	for _, c := range []struct {
		name  string
		e     ProfileEdit
		texts []string
	}{
		{"an include", base, []string{"profile desktop: ", "starship and starship-lite both have"}},
		{"an extra", mac, []string{"btop-lite and btop both have", "btop is an extra"}},
	} {
		entries, err := a.CheckProfile(s, c.e)
		wantErr(t, "check, "+c.name, err, link.ErrClash, c.texts...)
		if len(entries) == 0 {
			t.Errorf("%s: no entries with the clash", c.name)
		}
		wantErr(t, "save, "+c.name, a.SaveProfile(s, c.e.Name, c.e), link.ErrClash, append(c.texts, "nothing was saved")...)
	}
	sameTree(t, "a refused profile was saved", before, snap(t, a))

	// What clashed before does not stop another edit, of the profile or of one it includes.
	editRepo(t, w, world.Workbench, "packages: [starship, ghostty]", "packages: [starship, starship-lite, ghostty]")
	for _, e := range []ProfileEdit{
		{Name: "desktop", Includes: []string{"base"}, Packages: []string{"starship", "starship-lite"}},
		{Name: "base", Packages: []string{"bash", "git", "ssh", "nvim", "tmux"}},
	} {
		if err := a.SaveProfile(load(t, a), e.Name, e); err != nil {
			t.Errorf("mending %s: %v", e.Name, err)
		}
	}
}

func TestMoveNotesAClashElsewhere(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.MoveFiles(load(t, a), "starship", "tmux", []string{".config/starship.toml"})
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Join(c.Notes, "\n")
	if !strings.Contains(notes, "in profile server, starship-lite and tmux will both have .config/starship.toml") {
		t.Errorf("notes %q", c.Notes)
	}
	if strings.Contains(notes, "in profile workbench") || strings.Contains(notes, "in profile desktop") {
		t.Errorf("a note about a profile without tmux: %q", c.Notes)
	}
}

// TestRenameOntoAnotherPackage: only a rename that was stopped may find its new folder there.
func TestRenameOntoAnotherPackage(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	write(t, filepath.Join(dots, "one/.x"), "x\n")
	write(t, filepath.Join(dots, "two/.x"), "x\n")
	write(t, filepath.Join(dots, "two/.y"), "y\n")
	folder(t, filepath.Join(dots, "none"))
	before := snap(t, a)
	for _, to := range []string{"two", "none"} {
		_, err := a.RenamePackage(load(t, a), "one", to)
		wantErr(t, "rename to "+to, err, nil, "choose another name")
	}
	// The name is taken after the review.
	c, err := a.RenamePackage(load(t, a), "one", "three")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dots, "three/.x"), "x\n")
	_, err = a.Apply(c, nil)
	wantErr(t, "taken since", err, nil, "choose another name", "(everything was put back)")
	remove(t, filepath.Join(dots, "three"))
	sameTree(t, "a refused rename wrote", before, snap(t, a))

	// Stopped halfway: the same rename goes on, another one does not take the folder.
	killAt(t, a, "the links", func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "one", "three") })
	_, err = a.RenamePackage(load(t, a), "bash", "three")
	wantErr(t, "another rename", err, nil, "choose another name")
	note := content(t, renamesFile(a.Paths.State))
	remove(t, renamesFile(a.Paths.State))
	_, err = a.RenamePackage(load(t, a), "one", "three")
	wantErr(t, "without the note", err, nil, "choose another name")
	write(t, renamesFile(a.Paths.State), note)
	write(t, filepath.Join(dots, "three/.x"), "edited\n")
	_, err = a.RenamePackage(load(t, a), "one", "three")
	wantErr(t, "edited since", err, nil, "stopped before", "three/.x is not the same as")
	write(t, filepath.Join(dots, "three/.x"), "x\n")
	c, err = a.RenamePackage(load(t, a), "one", "three")
	apply(t, a, c, err)
	equal(t, "diff", diff(before, snap(t, a)), []string{"- dotfiles/one", "- dotfiles/one/.x", "+ dotfiles/three", "+ dotfiles/three/.x"})
	if exists(renamesFile(a.Paths.State)) {
		t.Error("the note stays after the rename")
	}

	// An undone rename leaves no note either.
	a.hook = failAt("the links")
	c, err = a.RenamePackage(load(t, a), "three", "four")
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Apply(c, nil)
	wantErr(t, "undone", err, nil, "(everything was put back)")
	if exists(renamesFile(a.Paths.State)) {
		t.Error("the note stays after the undo")
	}
}

func TestNamesOfAndreYML(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	remove(t, filepath.Join(w.Repo(world.Workbench), repo.File))
	setConfig(t, a, func(c *machine.Config) { c.Profile = "" })
	s := load(t, a)
	for _, name := range []string{"andre.yml", "andre.yaml", "Andre.yml"} {
		_, err := a.RenamePackage(s, "tmux", name)
		wantErr(t, "rename to "+name, err, nil, "andre's own file")
		_, err = a.LookImport(context.Background(), s, importer.Source{Dir: "~"}, []string{".inputrc"}, name)
		wantErr(t, "import into "+name, err, nil, "andre's own file")
	}
}

// TestEditDuringARename: the user saves a file through its link after the copies were made.
func TestEditDuringARename(t *testing.T) {
	for name, plan := range map[string]func(a App) (*Change, error){
		"rename": func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "shell") },
		"move":   func(a App) (*Change, error) { return a.MoveFiles(load(t, a), "bash", "git", []string{".profile"}) },
	} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		before := snap(t, a)
		live := filepath.Join(a.Paths.Home, ".profile")
		a.hook = onStep("the links", func() { write(t, live, "edited\n") })
		c, err := plan(a)
		if err != nil {
			t.Fatal(err)
		}
		_, err = a.Apply(c, nil)
		wantErr(t, name, err, link.ErrChanged, "(everything was put back)")
		equal(t, name, diff(before, snap(t, a)), []string{"~ dotfiles/bash/.profile"})
		a.hook = nil
		c, err = plan(a)
		apply(t, a, c, err)
		if got := content(t, live); got != "edited\n" {
			t.Errorf("%s: .profile is %q", name, got)
		}
	}

	// The copy itself was edited: that is the user's, and stays.
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	copied := filepath.Join(w.Repo(world.Workbench), "shell/.profile")
	before := snap(t, a)
	a.hook = onStep("the package", func() { write(t, copied, "edited\n") })
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Apply(c, nil)
	wantErr(t, "an edited copy", err, link.ErrChanged, "not everything was put back", "shell/.profile was edited, so it is kept")
	equal(t, "an edited copy", diff(before, snap(t, a)), []string{"+ dotfiles/shell", "+ dotfiles/shell/.profile"})
}

// TestUndoKeepsTheOnlyCopy: the original cannot come back, so its copy is not taken away.
func TestUndoKeepsTheOnlyCopy(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	old := content(t, filepath.Join(dots, "bash/.bashrc"))
	removed := 0
	a.hook = func(step string) error {
		if step == "remove" {
			if removed++; removed == 2 { // .bashrc is gone, and somebody makes another one
				write(t, filepath.Join(dots, "bash/.bashrc"), "new\n")
				return errors.New("boom")
			}
		}
		return nil
	}
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Apply(c, nil)
	wantErr(t, "undo", err, nil, "not everything was put back", "shell/.bashrc is kept")
	if a, b := content(t, filepath.Join(dots, "bash/.bashrc")), content(t, filepath.Join(dots, "shell/.bashrc")); a != "new\n" || b != old {
		t.Errorf("bash has %q, shell has %q", a, b)
	}
}

// TestTempFilesOfAKilledCopy: they go before the next copy, and never into the other package.
func TestTempFilesOfAKilledCopy(t *testing.T) {
	const half, theirs = ".andre-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp", ".andre-undo-00-ABC.tmp"
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	before := snap(t, a)
	plan := func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "shell") }
	killAt(t, a, "the links", plan)
	write(t, filepath.Join(dots, "shell", half), "half a key\n")
	write(t, filepath.Join(dots, "bash", half), "half a key\n")
	write(t, filepath.Join(dots, "bash", theirs), "an edited file\n")
	c, err := plan(a)
	apply(t, a, c, err)
	equal(t, "rename", diff(before, snap(t, a)), []string{"~ .bashrc -> dotfiles/shell/.bashrc", "~ .profile -> dotfiles/shell/.profile", "~ dotfiles/andre.yml",
		"- dotfiles/bash", "- dotfiles/bash/.bashrc", "- dotfiles/bash/.profile",
		"+ dotfiles/shell", "+ dotfiles/shell/" + theirs, "+ dotfiles/shell/.bashrc", "+ dotfiles/shell/.profile"})

	write(t, filepath.Join(dots, "git", half), "half a key\n")
	c, err = a.MoveFiles(load(t, a), "shell", "git", []string{".profile"})
	apply(t, a, c, err)
	if exists(filepath.Join(dots, "git", half)) {
		t.Error("a move leaves the temp file")
	}

	// One in link's journal can be an original.
	write(t, filepath.Join(dots, "git", half), "an original\n")
	write(t, filepath.Join(a.Paths.State, "journal"), `{"Name":"`+half+`"}`)
	if err := removeTemps(a.Paths.State, filepath.Join(dots, "git")); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(dots, "git", half)) {
		t.Error("a file of link's journal was removed")
	}
}

// TestUndoOnAFullDisk: there is no space for the old andre.yml until the copies are gone.
func TestUndoOnAFullDisk(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	before := snap(t, a)
	a.hook = func(step string) error {
		if step == "the links" || step == "undo "+repo.File && exists(filepath.Join(w.Repo(world.Workbench), "shell/.bashrc")) {
			return syscall.ENOSPC
		}
		return nil
	}
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Apply(c, nil)
	wantErr(t, "rename", err, syscall.ENOSPC, "(everything was put back)")
	sameTree(t, "not put back", before, snap(t, a))
}

func TestRenameOfWhatChanged(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.RenamePackage(load(t, a), "bash", "shell")
	if err != nil {
		t.Fatal(err)
	}
	pulled := filepath.Join(w.Repo(world.Workbench), "bash/.pulled")
	write(t, pulled, "x\n")
	before := snap(t, a)
	_, err = a.Apply(c, nil)
	wantErr(t, "a new file", err, link.ErrChanged, "the files of bash")
	sameTree(t, "not put back", before, snap(t, a))

	remove(t, pulled)
	before = snap(t, a)
	a.hook = onStep("the package", func() { write(t, pulled, "x\n") })
	_, err = a.Apply(c, nil)
	wantErr(t, "a new file at the end", err, link.ErrChanged, "(everything was put back)")
	equal(t, "diff", diff(before, snap(t, a)), []string{"+ dotfiles/bash/.pulled"})
}

// TestApplyAgain: the undo of a second run has nothing to do with the first one.
func TestApplyAgain(t *testing.T) {
	for _, x := range actions {
		t.Run(x.name, func(t *testing.T) {
			_, a := x.setup(t)
			before := snap(t, a)
			step := "remove"
			if strings.HasPrefix(x.name, "delete") {
				step = "the trash"
			}
			if strings.HasPrefix(x.name, "local") { // a local change removes no link: its links part is the one that fails
				step = "the links"
			}
			failAt := 0 // which one of these steps fails
			a.hook = func(s string) error {
				if s == step {
					if failAt--; failAt == 0 {
						return errors.New("boom")
					}
				}
				return nil
			}
			c, err := x.plan(a, load(t, a))
			if err != nil {
				t.Fatal(err)
			}
			// After one file is gone, when there are two; then before that.
			for _, failAt = range []int{min(2, len(x.steps)), 1} {
				if step == "the trash" {
					failAt = 1
				}
				_, err := a.Apply(c, nil)
				wantErr(t, "apply", err, nil, "(everything was put back)")
				sameTree(t, "not put back", before, snap(t, a))
			}
			if _, err := a.Apply(c, nil); errors.Is(err, link.ErrChanged) {
				return // link compares the links with the review, and these are made again
			} else if err != nil {
				t.Fatal(err)
			}
			equal(t, "diff", diff(before, snap(t, a)), x.diff)
		})
	}
}

// TestBranchToCheckOut: only the name of a remote is cut from a branch.
func TestBranchToCheckOut(t *testing.T) {
	w := newWorld(t, "empty")
	a := appOn(t, w, world.Workbench)
	dir := w.Repo(world.Workbench)
	for _, args := range [][]string{
		{"init", "-q", "-b", "feat/login", dir},
		{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "x"},
		{"-C", dir, "symbolic-ref", "HEAD", "refs/heads/main"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Env = w.Env(world.Workbench, "")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	_, err := a.Init(context.Background(), InitOptions{})
	wantErr(t, "init", err, nil, "run git checkout feat/login in it first")
}

// listed gives the names in a folder as they are spelled on the disk.
func listed(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// TestStoppedSpelling acts out a disk where bash and Bash are one name.
func TestStoppedSpelling(t *testing.T) {
	was := sameFolder
	sameFolder = func(a, b string) bool { return strings.EqualFold(a, b) }
	t.Cleanup(func() { sameFolder = was })
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dots := w.Repo(world.Workbench)
	for _, c := range []struct{ old, new, stop string }{{"bash", "Bash", repo.File}, {"btop", "Btop", "config.yml"}} {
		plan := func(a App) (*Change, error) { return a.RenamePackage(load(t, a), c.old, c.new) }
		killAt(t, a, c.stop, plan)
		if names := listed(t, dots); slices.Contains(names, c.old) || !slices.Contains(names, c.new) {
			t.Fatal("the folder has not moved")
		}
		ch, err := plan(a)
		apply(t, a, ch, err)
	}
	s := load(t, a)
	equal(t, "extras", s.Config.Extras, []string{"Btop"})
	if yml := content(t, filepath.Join(dots, repo.File)); !strings.Contains(yml, "base:      { packages: [Bash, git, ssh, nvim] }") {
		t.Errorf("andre.yml:\n%s", yml)
	}
	_, err := a.RenamePackage(s, "bash", "Bash")
	wantErr(t, "nothing lists it any more", err, nil, `no package "bash"`)
}

// TestApplyAgainOverAnotherFile: the file at the place of the first copy is not that copy.
func TestApplyAgainOverAnotherFile(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	a.hook = failAt("the links")
	c, err := a.MoveFiles(load(t, a), "bash", "git", []string{".profile"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Apply(c, nil)
	wantErr(t, "the first time", err, nil, "(everything was put back)")
	write(t, filepath.Join(w.Repo(world.Workbench), "git/.profile"), "another\n")
	before := snap(t, a)
	_, err = a.Apply(c, nil)
	wantErr(t, "the second time", err, link.ErrChanged, "(everything was put back)")
	sameTree(t, "not put back", before, snap(t, a))
}
