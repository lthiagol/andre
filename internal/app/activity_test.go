package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/git"
	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/machine"
	"andre/internal/repo"
)

// logged is the one entry of the log, the newest; the test fails when there is not exactly one.
func logged(t *testing.T, a App) Activity {
	t.Helper()
	list, bad, err := a.Activities()
	if err != nil || bad != 0 || len(list) != 1 {
		t.Fatalf("the log has %d entries and %d bad lines (%v), want one", len(list), bad, err)
	}
	return list[0]
}

// newest is the newest entry of the log.
func newest(t *testing.T, a App) Activity {
	t.Helper()
	list, _, err := a.Activities()
	if err != nil || len(list) == 0 {
		t.Fatalf("no entry in the log (%v)", err)
	}
	return list[0]
}

// logCount is how many entries the log has.
func logCount(t *testing.T, a App) int {
	t.Helper()
	list, _, err := a.readActivities()
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

var idText = regexp.MustCompile(`^[0-9a-f]{8}$`)

func TestActivityEntries(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, a App, s *Snapshot)
		want func(s *Snapshot) Activity // the facts the entry has, and Partial false
	}{
		{name: "links",
			run: func(t *testing.T, a App, s *Snapshot) {
				c, err := a.Unstow(s, false, "btop")
				apply(t, a, c, err)
			},
			want: func(*Snapshot) Activity { return Activity{Do: "links"} }},
		{name: "rename",
			run: func(t *testing.T, a App, s *Snapshot) {
				c, err := a.RenamePackage(s, "bash", "zsh")
				apply(t, a, c, err)
			},
			want: func(s *Snapshot) Activity {
				return Activity{Do: "rename", Package: "bash", To: "zsh", Lists: s.pkg("bash").In}
			}},
		{name: "delete",
			run: func(t *testing.T, a App, s *Snapshot) {
				c, err := a.DeletePackage(s, "btop")
				apply(t, a, c, err)
			},
			want: func(s *Snapshot) Activity { return Activity{Do: "delete", Package: "btop", Lists: s.pkg("btop").In} }},
		{name: "take-out",
			run: func(t *testing.T, a App, s *Snapshot) {
				c, err := a.TakeOut(s, "bash", still(s, "bash", ".profile"))
				apply(t, a, c, err)
			},
			want: func(s *Snapshot) Activity {
				return Activity{Do: "take-out", Package: "bash", Files: []string{".profile"}}
			}},
		{name: "move",
			run: func(t *testing.T, a App, s *Snapshot) {
				c, err := a.MoveFiles(s, "bash", "git", still(s, "bash", ".profile"))
				apply(t, a, c, err)
			},
			want: func(s *Snapshot) Activity {
				return Activity{Do: "move", Package: "bash", To: "git", Files: []string{".profile"}}
			}},
		{name: "new-package",
			run: func(t *testing.T, a App, s *Snapshot) {
				if err := a.NewPackage(s, "fresh"); err != nil {
					t.Fatal(err)
				}
			},
			want: func(*Snapshot) Activity { return Activity{Do: "new-package", Package: "fresh"} }},
	}
	for _, x := range cases {
		t.Run(x.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			a.From = "tui"
			before := load(t, a)
			x.run(t, a, before)
			got := logged(t, a)
			want := x.want(before)
			if got.Do != want.Do || got.Package != want.Package || got.To != want.To ||
				!slices.Equal(got.Files, want.Files) || !slices.Equal(got.Lists, want.Lists) {
				t.Errorf("entry is %+v, want %+v", got, want)
			}
			after := load(t, a)
			if got.Partial || got.From != "tui" || got.Title == "" || got.Repo != after.Repo.Root || !idText.MatchString(got.ID) {
				t.Errorf("entry %+v: want not partial, from tui, a title, the repo %s and an id", got, after.Repo.Root)
			}
			if !got.Time.Equal(a.now()) {
				t.Errorf("time %v, want %v", got.Time, a.now())
			}
			if got.Before.Profile != before.Config.Profile || !slices.Equal(got.Before.Extras, before.Config.Extras) ||
				got.After.Profile != after.Config.Profile || !slices.Equal(got.After.Extras, after.Config.Extras) {
				t.Errorf("config before %+v and after %+v, want %+v and %+v", got.Before, got.After, before.Config, after.Config)
			}
		})
	}
}

func TestActivityNothingChangedHasNoEntry(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	if s.Config.Profile == "" {
		t.Fatal("the synced world has no profile")
	}
	c, err := a.Use(s, s.Config.Profile)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Empty() {
		t.Fatalf("a profile that is in use gives a change: %v", c.Plan.Steps)
	}
	apply(t, a, c, nil)
	if n := logCount(t, a); n != 0 {
		t.Errorf("%d entries for a change that did nothing", n)
	}
}

func TestActivityProfiles(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	a.From = "command"
	if err := a.SaveProfile(load(t, a), "", ProfileEdit{Name: "work", Packages: []string{"git"}}); err != nil {
		t.Fatal(err)
	}
	got := logged(t, a)
	if got.Do != "save-profile" || got.ProfileBefore != nil || got.ProfileAfter == nil ||
		got.ProfileAfter.Name != "work" || !slices.Equal(got.ProfileAfter.Packages, []string{"git"}) {
		t.Fatalf("new profile: %+v", got)
	}
	// Saved as it is: nothing changed, so nothing is logged.
	if err := a.SaveProfile(load(t, a), "work", ProfileEdit{Name: "work", Packages: []string{"git"}}); err != nil {
		t.Fatal(err)
	}
	if n := logCount(t, a); n != 1 {
		t.Fatalf("%d entries after a save that changed nothing, want 1", n)
	}
	if err := a.SaveProfile(load(t, a), "work", ProfileEdit{Name: "office", Packages: []string{"git"}}); err != nil {
		t.Fatal(err)
	}
	got = newest(t, a)
	if got.ProfileBefore == nil || got.ProfileBefore.Name != "work" || got.ProfileAfter == nil || got.ProfileAfter.Name != "office" {
		t.Fatalf("renamed profile: before %+v, after %+v", got.ProfileBefore, got.ProfileAfter)
	}
	if err := a.DeleteProfile(load(t, a), "office"); err != nil {
		t.Fatal(err)
	}
	list, _, _ := a.Activities()
	if len(list) != 3 || list[0].Do != "delete-profile" || list[0].ProfileBefore == nil || list[0].ProfileBefore.Name != "office" || list[0].ProfileAfter != nil {
		t.Errorf("after delete: %+v", list)
	}
}

func TestActivitySyncLogsTheCommit(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	gitOn(t, a, dir, "remote", "remove", "origin")
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s := load(t, a)
	l := lookSync(t, a, s)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"})
	if err != nil {
		t.Fatal(err)
	}
	got := logged(t, a)
	if got.Do != "sync" || got.Commit == "" || got.Commit != rep.Committed || got.Pulled != 0 || got.Pushed != 0 || got.Partial {
		t.Errorf("sync entry %+v, commit %q", got, rep.Committed)
	}
}

func TestActivityImportIsLoggedWhenKept(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".importme"), "x\n")
	src := importer.Source{Dir: "~"}
	ctx := context.Background()

	// Nothing to link: the import is kept at once, and UndoImport takes it back in the log.
	s := load(t, a)
	look, err := a.LookImport(ctx, s, src, []string{".importme"}, "copied")
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := a.Import(ctx, s, look, src, "copied", ImportOptions{CopyOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Empty() {
		t.Fatal("a copy only has a change to review")
	}
	got := logged(t, a)
	if got.Do != "import" || got.Package != "copied" || !slices.Equal(got.Files, []string{".importme"}) {
		t.Fatalf("import entry %+v", got)
	}
	if err := a.UndoImport(c); err != nil {
		t.Fatal(err)
	}
	list, _, _ := a.Activities()
	if len(list) != 2 || list[0].Do != "undo" || list[0].Undoes != got.ID || list[0].Package != "copied" || !slices.Equal(list[0].Files, []string{".importme"}) {
		t.Errorf("after undo: %+v", list)
	}

	// With links: the entry is written when the change is applied, and only then.
	write(t, filepath.Join(a.Paths.Home, ".importme2"), "y\n")
	s = load(t, a)
	look, err = a.LookImport(ctx, s, src, []string{".importme2"}, "linked")
	if err != nil {
		t.Fatal(err)
	}
	c, _, err = a.Import(ctx, s, look, src, "linked", ImportOptions{Extra: true})
	if err != nil {
		t.Fatal(err)
	}
	if n := logCount(t, a); n != 2 {
		t.Fatalf("%d entries before the review is applied, want 2", n)
	}
	apply(t, a, c, nil)
	if n := logCount(t, a); n != 3 {
		t.Fatalf("%d entries after the apply, want 3", n)
	}
	if got := newest(t, a); got.Do != "import" || got.Package != "linked" || !slices.Equal(got.Files, []string{".importme2"}) {
		t.Errorf("linked import %+v", got)
	}
}

func TestActivityPartialKeepsWhatWasDone(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into every folder")
	}
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	// A package that is not linked here, and that can be stowed: stowing it links files.
	var pkg string
	var c *Change
	for _, p := range s.Packages {
		if p.Linked == 0 && p.Here == "" && len(p.Files) > 0 {
			got, err := a.Stow(s, p.Name)
			if err == nil {
				pkg, c = p.Name, got
				break
			}
		}
	}
	if c == nil {
		t.Fatal("no package can be stowed in the synced world")
	}
	before := s.Config
	// The links go in, then config.yml cannot be written: the change is left half done.
	dir := filepath.Dir(a.Paths.File())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if _, err := a.Apply(c, nil); err == nil {
		t.Fatal("the config was written into a folder that cannot be written")
	}
	got := logged(t, a)
	if got.Do != "links" || !got.Partial || len(got.Steps) == 0 || got.Steps[0].Package != pkg {
		t.Errorf("partial entry %+v", got)
	}
	if got.Before.Profile != before.Profile || !slices.Equal(got.Before.Extras, before.Extras) ||
		!slices.Equal(got.After.Extras, before.Extras) {
		t.Errorf("config before %+v after %+v, want the config as it is: %+v", got.Before, got.After, before)
	}
}

func TestActivityDropImportLogsOnlyKept(t *testing.T) {
	a := App{Paths: machine.Paths{State: t.TempDir()}}
	repo := "/repo"
	a.record(Activity{Do: "import", Repo: repo, Package: "p", Files: []string{"a", "b"}})
	c := a.onlyKept(&Change{}, repo, "p", []string{"a", "c"})
	if c.logged.Do != "take-out" || !slices.Equal(c.logged.Files, []string{"a"}) {
		t.Errorf("kept files: %+v", c.logged)
	}
	c = a.onlyKept(&Change{}, repo, "p", []string{"c"})
	if c.logged.Do != "" {
		t.Errorf("nothing kept, but %+v is logged", c.logged)
	}
	c = a.onlyKept(&Change{}, "/other", "p", []string{"a"})
	if c.logged.Do != "" {
		t.Errorf("another repo: %+v is logged", c.logged)
	}
}

// logApp is an App with a state folder of its own, for the log alone.
func logApp(t *testing.T) App {
	t.Helper()
	return App{Paths: machine.Paths{State: t.TempDir()}, Now: func() time.Time { return time.Unix(100, 0) }}
}

func TestActivityLogLines(t *testing.T) {
	a := logApp(t)
	line := func(id string) string { return fmt.Sprintf(`{"ID":%q,"Do":"links"}`, id) }
	torn := `{"ID":"ab`
	text := line("aaaaaaaa") + "\n" + "garbage\n" + line("bbbbbbbb") + "\n" + torn
	if err := os.WriteFile(a.activityFile(), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	list, bad, err := a.Activities()
	if err != nil || bad != 2 || len(list) != 2 || list[0].ID != "bbbbbbbb" || list[1].ID != "aaaaaaaa" {
		t.Fatalf("read with bad lines: %+v, %d bad, %v", list, bad, err)
	}
	// The next entry closes the torn line, and is the newest.
	a.record(Activity{Do: "sync"})
	list, bad, err = a.Activities()
	if err != nil || bad != 2 || len(list) != 3 || list[0].Do != "sync" {
		t.Fatalf("after a record: %+v, %d bad, %v", list, bad, err)
	}
	fi, err := os.Stat(a.activityFile())
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode of the log: %v, %v", fi.Mode().Perm(), err)
	}
}

func TestActivityLogTrim(t *testing.T) {
	a := logApp(t)
	var b strings.Builder
	for i := range activityMax {
		fmt.Fprintf(&b, `{"ID":"%08x","Do":"links"}`+"\n", i)
	}
	if err := os.WriteFile(a.activityFile(), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	a.record(Activity{Do: "sync"})
	list, bad, err := a.Activities()
	if err != nil || bad != 0 || len(list) != activityKeep {
		t.Fatalf("after the trim: %d entries, %d bad, %v; want %d", len(list), bad, err, activityKeep)
	}
	if list[0].Do != "sync" || list[1].ID != fmt.Sprintf("%08x", activityMax-1) || list[len(list)-1].ID != fmt.Sprintf("%08x", activityMax-activityKeep+1) {
		t.Errorf("the newest are kept: first %+v, second %s, last %s", list[0], list[1].ID, list[len(list)-1].ID)
	}
}

func TestActivityKeepsPathsExact(t *testing.T) {
	a := logApp(t)
	bad := "/home/\xff\xfe/dot\"files\n"
	a.record(Activity{Do: "move", Repo: bad, Package: "p\xc3", To: "q", Files: []string{"a\x80"}, Lists: []string{"l\xff"},
		Saved: []link.Saved{{Path: bad, Copy: "c\xfe"}}, Steps: []ActivityStep{{Kind: "link", Rel: "r\xff", Source: "s", Target: "t\xfe", WasLink: "w\xff"}}})
	got := logged(t, a)
	if got.Repo != bad || got.Package != "p\xc3" || !slices.Equal(got.Files, []string{"a\x80"}) || !slices.Equal(got.Lists, []string{"l\xff"}) ||
		got.Saved[0].Path != bad || got.Saved[0].Copy != "c\xfe" || got.Steps[0].Rel != "r\xff" || got.Steps[0].Target != "t\xfe" || got.Steps[0].WasLink != "w\xff" {
		t.Errorf("paths changed: %+v", got)
	}
}

func TestActivityIDsDiffer(t *testing.T) {
	a := logApp(t)
	a.record(Activity{Do: "links"})
	a.record(Activity{Do: "links"})
	list, _, _ := a.Activities()
	if len(list) != 2 || list[0].ID == list[1].ID || !idText.MatchString(list[0].ID) {
		t.Errorf("ids: %+v", list)
	}
}

func TestActivityLogThatCannotBeWritten(t *testing.T) {
	a := logApp(t)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, a.activityFile()); err != nil {
		t.Fatal(err)
	}
	var warned []error
	a.Warn = func(err error) { warned = append(warned, err) }
	a.record(Activity{Do: "links"})
	if len(warned) != 1 || !strings.Contains(warned[0].Error(), "the change is done, but not in the activity log") {
		t.Errorf("warnings: %v, want one", warned)
	}
	if fi, _ := os.Stat(target); fi.Size() != 0 {
		t.Errorf("the link's target was written")
	}
	if _, _, err := a.Activities(); err == nil {
		t.Errorf("a link is read as a log")
	}
}

func TestActivityInitIsLogged(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dir := filepath.Join(a.Paths.Home, "fresh-dots")
	if _, err := a.Init(context.Background(), InitOptions{Folder: dir, Force: true}); err != nil {
		t.Fatal(err)
	}
	got := logged(t, a)
	if got.Do != "init" || got.Repo != dir || got.Partial {
		t.Errorf("init entry %+v", got)
	}
	if now := load(t, a).Config; got.After.Profile != now.Profile || !slices.Equal(got.After.Extras, now.Extras) {
		t.Errorf("init entry after %+v does not match config %+v", got.After, now)
	}
}

func TestActivityLogLinkDoesNotFailAnAction(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(a.Paths.State, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, a.activityFile()); err != nil {
		t.Fatal(err)
	}
	var warned []error
	a.Warn = func(err error) { warned = append(warned, err) }
	s := load(t, a)
	c, err := a.Unstow(s, false, "btop")
	apply(t, a, c, err)
	if len(warned) != 1 {
		t.Errorf("%d warnings, want one: %v", len(warned), warned)
	}
	if fi, _ := os.Stat(target); fi.Size() != 0 {
		t.Errorf("the link's target was written")
	}
}

func TestActivitySavedCopiesEqualTheOriginals(t *testing.T) {
	a := appOn(t, newWorld(t, "conflict"), world.Workbench)
	c, err := a.Use(load(t, a), "notebook")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Plan.Conflicts) != 1 {
		t.Fatalf("%d conflicts, want the one of ghostty", len(c.Plan.Conflicts))
	}
	// What the home has before the change: every real file that a step or the conflict replaces.
	home := c.Plan.Conflicts[0].File.Target
	before := map[string]string{}
	for _, path := range planned(c.Plan) {
		if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			before[path] = string(data)
		}
	}
	if _, ok := before[home]; !ok {
		t.Fatalf("the conflict %s is not a real file", home)
	}
	if err := c.Plan.Answer(0, link.KeepRepo); err != nil {
		t.Fatal(err)
	}
	apply(t, a, c, nil)
	got := newest(t, a)
	if len(got.Saved) != len(before) {
		t.Fatalf("saved %d originals, want %d: %+v", len(got.Saved), len(before), got.Saved)
	}
	for _, sv := range got.Saved {
		want, ok := before[sv.Path]
		if !ok {
			t.Errorf("saved %s, which was not a real file before", sv.Path)
			continue
		}
		if data, err := os.ReadFile(sv.Copy); err != nil || string(data) != want {
			t.Errorf("the copy %s holds %q (%v), want %q", sv.Copy, data, err, want)
		}
	}
}

func TestActivityPartialRenameKeepsTheLinksLeft(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	c, err := a.RenamePackage(load(t, a), "bash", "zsh")
	if err != nil {
		t.Fatal(err)
	}
	// The last part fails, and the undo of the links fails too: they stay, and the log says so.
	a.hook = func(step string) error {
		if step == "the package" || step == "undo the links" {
			return fmt.Errorf("stopped by the test at %s", step)
		}
		return nil
	}
	if _, err := a.Apply(c, nil); err == nil {
		t.Fatal("the rename did not fail")
	}
	got := logged(t, a)
	if got.Do != "rename" || got.Package != "bash" || got.To != "zsh" || !got.Partial || len(got.Steps) == 0 {
		t.Errorf("partial rename entry %+v", got)
	}
}

func TestActivityPartialWhenOnlyAFileIsLeft(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	c, err := a.RenamePackage(load(t, a), "bash", "zsh")
	if err != nil {
		t.Fatal(err)
	}
	// The links are put back, and andre.yml cannot be: the change is partly done, with no link left to show.
	a.hook = func(step string) error {
		if step == "the package" || step == "undo "+repo.File {
			return fmt.Errorf("stopped by the test at %s", step)
		}
		return nil
	}
	if _, err := a.Apply(c, nil); err == nil {
		t.Fatal("the rename did not fail")
	}
	got := logged(t, a)
	if got.Do != "rename" || !got.Partial || len(got.Steps) != 0 {
		t.Errorf("partial entry %+v, want partial with no steps", got)
	}
}

// TestActivitySummary pins the words of each kind: andre log and the interface both show them.
func TestActivitySummary(t *testing.T) {
	step := func(kind string) ActivityStep { return ActivityStep{Kind: kind} }
	cases := []struct {
		name string
		x    Activity
		want string
	}{
		{"one link", Activity{Do: "links", Steps: []ActivityStep{step("link")}}, "1 link"},
		{"links", Activity{Do: "links", Steps: []ActivityStep{step("link"), step("replace"), step("back up and link")}}, "3 links"},
		{"removed", Activity{Do: "links", Steps: []ActivityStep{step("remove"), step("remove stale")}}, "2 links removed"},
		{"one removed", Activity{Do: "links", Steps: []ActivityStep{step("copy out")}}, "1 link removed"},
		{"both", Activity{Do: "links", Steps: []ActivityStep{step("link"), step("link"), step("link"), step("remove"), step("remove")}}, "3 links, 2 removed"},
		{"backup", Activity{Do: "links", Steps: []ActivityStep{step("back up and link")}, Saved: []link.Saved{{}}}, "1 link, 1 backup"},
		{"backups", Activity{Do: "links", Steps: []ActivityStep{step("link")}, Saved: []link.Saved{{}, {}}}, "1 link, 2 backups"},
		{"nothing linked", Activity{Do: "links"}, "0 links"},
		{"not finished", Activity{Do: "links", Steps: []ActivityStep{step("link")}, Partial: true}, "1 link, not finished"},
		{"rename", Activity{Do: "rename", Package: "nvim", To: "vim"}, "nvim to vim"},
		{"delete", Activity{Do: "delete", Package: "nvim"}, "in the trash"},
		{"take out", Activity{Do: "take-out", Files: []string{"a"}}, "in the trash"},
		{"move", Activity{Do: "move", To: "git", Files: []string{"a", "b"}}, "2 files to git"},
		{"move onto an equal file", Activity{Do: "move", To: "shell", Had: []string{".profile"}}, "1 file, there already"},
		{"move with files and equal ones", Activity{Do: "move", To: "shell", Files: []string{"a"}, Had: []string{"b", "c"}}, "1 file to shell, 2 files there already"},
		{"import", Activity{Do: "import", Package: "git", Files: []string{"a", "b", "c", "d"}}, "4 files into git"},
		{"import that only links", Activity{Do: "import", Package: "bash", Had: []string{".a"}, Steps: []ActivityStep{step("link")}}, "1 link"},
		{"rest of a rename", Activity{Do: "rename", Package: "nvim", To: "vim", Rest: true}, "nvim to vim, the rest of a stopped change"},
		{"rest, not finished", Activity{Do: "delete", Package: "nvim", Rest: true, Partial: true}, "in the trash, the rest of a stopped change, not finished"},
		{"new package", Activity{Do: "new-package", Package: "git"}, "created"},
		{"save profile", Activity{Do: "save-profile"}, "saved"},
		{"delete profile", Activity{Do: "delete-profile"}, "deleted"},
		{"sync", Activity{Do: "sync", Commit: "abc", Pushed: 1, Pulled: 2}, "1 commit sent, 2 received"},
		{"sync one commit sent", Activity{Do: "sync", Commit: "abc", Pushed: 1}, "1 commit sent"},
		{"sync committed only", Activity{Do: "sync", Commit: "abc"}, "committed"},
		{"sync pulled only", Activity{Do: "sync", Pulled: 1}, "1 received"},
		{"sync nothing", Activity{Do: "sync"}, "nothing sent or received"},
		{"sync not sent", Activity{Do: "sync", Commit: "abc", Partial: true}, "committed, not sent"},
		{"sync partial without commit", Activity{Do: "sync", Partial: true}, "not sent"},
		{"sync committed, pulled, push refused", Activity{Do: "sync", Commit: "abc", Pulled: 2, Partial: true}, "committed, 2 received, not sent"},
		{"sync pulled, push refused", Activity{Do: "sync", Pulled: 2, Partial: true}, "2 received, then stopped"},
		{"sync sent, then unreadable", Activity{Do: "sync", Commit: "abc", Pushed: 1, Pulled: 2, Partial: true}, "1 commit sent, 2 received, then stopped"},
		{"sync that only backs up", Activity{Do: "sync", Backup: "/b"}, "files put right"},
		{"taken back for good", Activity{Do: "take-out", Deleted: true}, "deleted"},
		{"skill", Activity{Do: "skill"}, "written"},
		{"init", Activity{Do: "init", Repo: "/home/a/dotfiles"}, ""},
		{"init partial", Activity{Do: "init", Partial: true}, "not finished"},
	}
	for _, c := range cases {
		if got := c.x.Summary(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// filled sets every field that v reaches to a value that is not zero: a field that the log does not
// keep comes back zero.
func filled(v reflect.Value, n *int) {
	*n++
	if v.Type() == reflect.TypeOf(time.Time{}) {
		v.Set(reflect.ValueOf(time.Unix(int64(*n), 0).UTC()))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprintf("v%d", *n)) // not bytes that JSON would change: paths are checked in TestActivityKeepsPathsExact
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int:
		v.SetInt(int64(*n))
	case reflect.Slice:
		one := reflect.MakeSlice(v.Type(), 1, 1)
		filled(one.Index(0), n)
		v.Set(one)
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		filled(p.Elem(), n)
		v.Set(p)
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				filled(v.Field(i), n)
			}
		}
	}
}

// TestActivityKeepsEveryField: every field of an entry is in the log, so that a field that is added
// and left out of the wire form fails here.
func TestActivityKeepsEveryField(t *testing.T) {
	var x Activity
	n := 0
	filled(reflect.ValueOf(&x).Elem(), &n)
	x.Do = "rename" // a kind whose Rest is kept: the other kinds are never the rest
	a := logApp(t)
	a.record(x)
	got := logged(t, a)
	x.ID = got.ID
	if !got.Time.Equal(x.Time) {
		t.Fatalf("time %v, want %v", got.Time, x.Time)
	}
	got.Time = x.Time
	gv, xv := reflect.ValueOf(got), reflect.ValueOf(x)
	for i := range gv.NumField() {
		if !reflect.DeepEqual(gv.Field(i).Interface(), xv.Field(i).Interface()) {
			t.Errorf("field %s is %v in the log, want %v", gv.Type().Field(i).Name, gv.Field(i), xv.Field(i))
		}
	}
}

// TestActivityImportFilesAreTheCopies: Files are the files the import put in the package; the ones
// the package had already are Had, the equal one and the package's own.
func TestActivityImportFilesAreTheCopies(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	repo := w.Repo(world.Workbench)
	write(t, filepath.Join(repo, "pp/.same"), "same\n")
	write(t, filepath.Join(repo, "pp/.differs"), "own\n")
	write(t, filepath.Join(a.Paths.Home, ".same"), "same\n")
	write(t, filepath.Join(a.Paths.Home, ".differs"), "other\n")
	write(t, filepath.Join(a.Paths.Home, ".new"), "new\n")
	_, copied, err := imported(t, a, importer.Source{Dir: "~"}, []string{".same", ".differs", ".new"}, "pp", ImportOptions{CopyOnly: true})
	if err != nil || !slices.Equal(copied, []string{".new"}) {
		t.Fatalf("copied %v, %v", copied, err)
	}
	got := logged(t, a)
	if got.Do != "import" || !slices.Equal(got.Files, []string{".new"}) || !slices.Equal(got.Had, []string{".differs", ".same"}) {
		t.Errorf("import entry %+v", got)
	}
}

// TestActivityImportIntoAProfileSaysSo: the profile that the package joins, and that it is new.
func TestActivityImportIntoAProfileSaysSo(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".importme3"), "x\n")
	src := importer.Source{Dir: "~"}
	c, _, err := imported(t, a, src, []string{".importme3"}, "readline", ImportOptions{Profile: "workbench"})
	apply(t, a, c, err)
	got := logged(t, a)
	if got.Do != "import" || got.Joined != "workbench" || !got.NewPackage || !slices.Equal(got.Files, []string{".importme3"}) {
		t.Errorf("import entry %+v", got)
	}
	if list, _, _ := a.Activities(); len(list) != 1 {
		t.Errorf("%d entries, want the import only", len(list))
	}
}

// TestActivityImportThatCopiesNothingHasNoEntry: the same copy-only import again copies nothing.
func TestActivityImportThatCopiesNothingHasNoEntry(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".importme4"), "x\n")
	src := importer.Source{Dir: "~"}
	if _, _, err := imported(t, a, src, []string{".importme4"}, "copied4", ImportOptions{CopyOnly: true}); err != nil {
		t.Fatal(err)
	}
	if n := logCount(t, a); n != 1 {
		t.Fatalf("%d entries after the first import, want 1", n)
	}
	c, copied, err := imported(t, a, src, []string{".importme4"}, "copied4", ImportOptions{CopyOnly: true})
	if err != nil || len(copied) != 0 || !c.Empty() {
		t.Fatalf("second import: copied %v, %v, empty %v", copied, err, c.Empty())
	}
	if n := logCount(t, a); n != 1 {
		t.Errorf("%d entries after an import that copied nothing, want 1", n)
	}
}

// TestActivityUndoImportLogsWhatItTook: a second try takes nothing out, so it logs nothing; the
// entry of the first try is titled as a take back, and says that the copies were deleted.
func TestActivityUndoImportLogsWhatItTook(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".a5"), "a\n")
	write(t, filepath.Join(a.Paths.Home, ".b5"), "b\n")
	src := importer.Source{Dir: "~"}
	c, _, err := imported(t, a, src, []string{".a5", ".b5"}, "pp5", ImportOptions{CopyOnly: true})
	if err != nil || !c.Empty() {
		t.Fatalf("import: %v", err)
	}
	write(t, filepath.Join(w.Repo(world.Workbench), "pp5", ".b5"), "edited\n")
	if err := a.UndoImport(c); err == nil {
		t.Fatal("the edited copy was taken out")
	}
	list, _, _ := a.Activities()
	if len(list) != 2 || list[0].Do != "undo" || list[0].Undoes != list[1].ID || list[0].Title != "Take back the import into pp5" ||
		!slices.Equal(list[0].Files, []string{".a5"}) || !list[0].Deleted || !list[0].Partial {
		t.Fatalf("after the first try: %+v", list)
	}
	if err := a.UndoImport(c); err == nil {
		t.Fatal("the edited copy was taken out the second time")
	}
	if n := logCount(t, a); n != 2 {
		t.Errorf("%d entries after a second try that took nothing, want 2", n)
	}
}

// TestActivityNewPackageUsesTheConfigUnderTheLock: a snapshot that is older than config.yml does not
// give the entry an old Before.
func TestActivityNewPackageUsesTheConfigUnderTheLock(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	s := load(t, a)
	setConfig(t, a, func(c *machine.Config) { c.Extras = append(c.Extras, "other") })
	if err := a.NewPackage(s, "fresh"); err != nil {
		t.Fatal(err)
	}
	got := logged(t, a)
	if !slices.Equal(got.Before.Extras, []string{"btop", "other"}) || !slices.Equal(got.After.Extras, []string{"btop", "other"}) {
		t.Errorf("before %+v, after %+v: want the config as it was when the lock was taken", got.Before, got.After)
	}
}

// TestActivitySyncUsesTheConfigUnderTheLock: the same for a sync.
func TestActivitySyncUsesTheConfigUnderTheLock(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s := load(t, a)
	l := lookSync(t, a, s)
	setConfig(t, a, func(c *machine.Config) { c.Extras = append(c.Extras, "other") })
	if _, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"}); err != nil {
		t.Fatal(err)
	}
	got := logged(t, a)
	if !slices.Contains(got.Before.Extras, "other") {
		t.Errorf("before %+v: want the config as it was when the lock was taken", got.Before)
	}
}

// TestActivitySyncThatOnlyBacksUpIsLogged: a pull that was stopped left files to put right; putting
// them right replaces files of the user with a backup, and that is a change.
func TestActivitySyncThatOnlyBacksUpIsLogged(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	s := load(t, a)
	backup := filepath.Join(a.Paths.State, "backup", "x")
	a.logSync(s, s.Config, SyncReport{SyncResult: git.SyncResult{Backup: a.Paths.Short(backup)}}, errors.New("fetch failed"))
	got := logged(t, a)
	if got.Do != "sync" || got.Commit != "" || got.Pulled != 0 || got.Pushed != 0 || !got.Partial || got.Backup != backup {
		t.Errorf("sync entry %+v", got)
	}
}

// TestActivityDeleteKeepsThePlaces: where the package was in each list, by index.
func TestActivityDeleteKeepsThePlaces(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	c, err := a.DeletePackage(load(t, a), "starship-lite")
	apply(t, a, c, err)
	got := logged(t, a)
	if !slices.Equal(got.Lists, []string{"server"}) || !slices.Equal(got.Places, []ListPlace{{Profile: "server", Index: 0}}) {
		t.Errorf("delete entry %+v", got)
	}
}

// TestActivityMoveOntoAnEqualFileSaysSo: the other package had the same file, which is not moved in.
func TestActivityMoveOntoAnEqualFileSaysSo(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	a.From = "tui"
	repo := w.Repo(world.Workbench)
	profile, err := os.ReadFile(filepath.Join(repo, "bash/.profile"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "shell/.profile"), string(profile))
	c, err := a.MoveFiles(load(t, a), "bash", "shell", []string{".profile"})
	apply(t, a, c, err)
	got := logged(t, a)
	if got.Do != "move" || got.Package != "bash" || got.To != "shell" || len(got.Files) != 0 || !slices.Equal(got.Had, []string{".profile"}) {
		t.Errorf("move entry %+v", got)
	}
}

// TestActivityMoveFinishIsTheRestOfTheMove: the stopped move is an entry of its own, and the finish is
// the rest of it: it has only the file that it moved, and the config as its own run found it.
func TestActivityMoveFinishIsTheRestOfTheMove(t *testing.T) {
	a, _, plan := stoppedMove(t)
	c, err := plan(a)
	apply(t, a, c, err)
	first, rest := twoEntries(t, a)
	if first.Do != "move" || !first.Partial || first.Rest || !slices.Equal(first.Files, []string{".bashrc", ".profile"}) {
		t.Errorf("stopped move %+v", first)
	}
	if rest.Do != "move" || rest.Partial || !rest.Rest || !slices.Equal(rest.Files, []string{".profile"}) {
		t.Errorf("finish %+v, want the rest with .profile", rest)
	}
	if first.Before.Profile != "workbench" || !slices.Equal(first.Before.Extras, []string{"btop"}) {
		t.Errorf("stopped move before %+v, want the config before it", first.Before)
	}
	if rest.Before.Profile != "workbench" || !slices.Equal(rest.Before.Extras, []string{"btop", "shell"}) {
		t.Errorf("finish before %+v, want the config its run found: the stopped move made shell an extra", rest.Before)
	}
}

// TestActivityRenameFinishIsTheRestOfTheRename: the stopped rename has the lists it changed, and the
// finish, which sees andre.yml changed already, has none of its own.
func TestActivityRenameFinishIsTheRestOfTheRename(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "tui"
	before := load(t, a).Config
	plan := func(a App) (*Change, error) { return a.RenamePackage(load(t, a), "bash", "shell") }
	killAt(t, a, "the package", plan)
	c, err := plan(a)
	apply(t, a, c, err)
	first, rest := twoEntries(t, a)
	if first.Do != "rename" || first.Package != "bash" || first.To != "shell" || first.Rest || !first.Partial ||
		!slices.Equal(first.Lists, []string{"base"}) || !sameChoiceOf(first.Before, choiceOf(before)) {
		t.Errorf("stopped rename %+v, want the lists and the config of the first run: %+v", first, before)
	}
	if rest.Do != "rename" || rest.Package != "bash" || rest.To != "shell" || !rest.Rest || rest.Partial || len(rest.Lists) != 0 ||
		!sameChoiceOf(rest.Before, choiceOf(before)) {
		t.Errorf("finish %+v, want the rest with no lists of its own", rest)
	}
}

// TestActivityRenameFinishWithoutANoteIsPartOnly: a case rename whose folder was renamed, and whose
// note is not there, is logged with what is known now, and says so.
func TestActivityRenameFinishWithoutANoteIsPartOnly(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	a.From = "tui"
	repo := w.Repo(world.Workbench)
	if err := os.Rename(filepath.Join(repo, "bash"), filepath.Join(repo, "Bash")); err != nil {
		t.Fatal(err)
	}
	c, err := a.RenamePackage(load(t, a), "bash", "Bash")
	apply(t, a, c, err)
	got := logged(t, a)
	if got.Do != "rename" || !got.Rest || !slices.Equal(got.Lists, []string{"base"}) {
		t.Errorf("finish entry %+v, want rest with the lists it has", got)
	}
}

// TestActivityLinksEndAStoppedImport: a stow that links the copies of a stopped import names them.
func TestActivityLinksEndAStoppedImport(t *testing.T) {
	a, _ := killedImport(t, []string{".inputrc"}, "readline", ImportOptions{})
	c, err := a.Stow(load(t, a), "readline")
	apply(t, a, c, err)
	got := logged(t, a)
	if got.Do != "links" || len(got.Imported) != 1 || got.Imported[0].Package != "readline" || !slices.Equal(got.Imported[0].Files, []string{".inputrc"}) {
		t.Errorf("links entry %+v, want the stopped import named", got)
	}
}

// TestActivityDropImportIgnoresTakenOut: a copy that was taken out after its import is not kept.
func TestActivityDropImportIgnoresTakenOut(t *testing.T) {
	a := logApp(t)
	repo := "/repo"
	a.record(Activity{Do: "import", Repo: repo, Package: "p", Files: []string{".inputrc"}})
	a.record(Activity{Do: "take-out", Repo: repo, Package: "p", Files: []string{".inputrc"}})
	if c := a.onlyKept(&Change{}, repo, "p", []string{".inputrc"}); c.logged.Do != "" {
		t.Errorf("a copy taken out is logged as kept: %+v", c.logged)
	}
	a.record(Activity{Do: "import", Repo: repo, Package: "p", Files: []string{".inputrc"}})
	if c := a.onlyKept(&Change{}, repo, "p", []string{".inputrc"}); c.logged.Do != "take-out" {
		t.Errorf("a copy imported again is not kept: %+v", c.logged)
	}
}

// TestActivityProfileThatIsPutBackIsNotLogged: a rename of the active profile that could not be
// saved to config.yml is undone, and the log has nothing; an undo that fails is partial.
func TestActivityProfileThatIsPutBackIsNotLogged(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into every folder")
	}
	edit := ProfileEdit{Name: "office", Includes: []string{"desktop"}, Packages: []string{"aerospace"}}
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	a.From = "command"
	andreYML := load(t, a).repoFile()
	before, err := os.ReadFile(andreYML)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(a.Paths.File())
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := a.SaveProfile(load(t, a), "workbench", edit); err == nil {
		t.Fatal("the profile was renamed while config.yml could not follow")
	}
	if now, _ := os.ReadFile(andreYML); string(now) != string(before) {
		t.Errorf("andre.yml is not as it was")
	}
	if n := logCount(t, a); n != 0 {
		t.Errorf("%d entries for a save that was put back, want 0", n)
	}

	// The undo fails: andre.yml was edited after the save, so it is left, and the log says so.
	b := appOn(t, newWorld(t, "synced"), world.Workbench)
	b.From = "command"
	b.hook = func(step string) error {
		if step == "the config" {
			write(t, load(t, b).repoFile(), "edited\n")
			return errors.New("stopped by the test")
		}
		return nil
	}
	if err := b.SaveProfile(load(t, b), "workbench", edit); err == nil {
		t.Fatal("no error")
	}
	got := logged(t, b)
	if got.Do != "save-profile" || !got.Partial || got.ProfileBefore == nil || got.ProfileBefore.Name != "workbench" {
		t.Errorf("partial save entry %+v", got)
	}
}

// TestActivityInitRecordsTheRepoBefore: the repo that config.yml named, and how the new one came.
func TestActivityInitRecordsTheRepoBefore(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	oldRepo := a.Paths.Expand(load(t, a).Config.Repo)
	dir := filepath.Join(a.Paths.Home, "fresh-dots")
	if _, err := a.Init(context.Background(), InitOptions{Folder: dir, Force: true}); err != nil {
		t.Fatal(err)
	}
	got := logged(t, a)
	if got.RepoBefore != oldRepo || got.How != Created || got.Repo != dir || got.Before.Profile != "workbench" {
		t.Errorf("init entry %+v, want the repo %s before, created", got, oldRepo)
	}
}

// TestActivityInitThatFailsAfterItMadeTheRepo: a clone that is not set up is logged as partial; an
// init that made nothing is not logged.
func TestActivityInitThatFailsAfterItMadeTheRepo(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	if _, err := a.Init(context.Background(), InitOptions{Folder: "~/dotfiles", Force: true, Profile: "nope"}); err == nil {
		t.Fatal("no error for a profile the repo lacks")
	}
	if n := logCount(t, a); n != 0 {
		t.Fatalf("%d entries for an init that made nothing, want 0", n)
	}
	dir := filepath.Join(a.Paths.Home, "third")
	_, err := a.Init(context.Background(), InitOptions{Folder: dir, Clone: w.Remote(), Force: true, Profile: "nope"})
	if err == nil {
		t.Fatal("no error for a profile the clone lacks")
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Fatalf("the clone is not there: %v", statErr)
	}
	got := logged(t, a)
	if got.Do != "init" || !got.Partial || got.Repo != dir || got.How != Cloned || got.After.Profile != "workbench" {
		t.Errorf("partial init entry %+v", got)
	}
}

// TestActivityFolderStepsSayWhatIsInThem: a folder that one link was replaced by real copies, and the
// entry says that the folder holds those files.
func TestActivityFolderStepsSayWhatIsInThem(t *testing.T) {
	w := newWorld(t, "links")
	a := appOn(t, w, world.Workbench)
	a.From = "tui"
	c, err := a.Unstow(load(t, a), true, "nvim")
	apply(t, a, c, err)
	got := logged(t, a)
	var folders []ActivityStep
	for _, s := range got.Steps {
		if s.Folder {
			folders = append(folders, s)
		}
	}
	want := []string{".config/nvim/init.lua", ".config/nvim/lua/config/options.lua", ".config/nvim/lua/plugins/lsp.lua"}
	if len(folders) != 1 || folders[0].Kind != "copy out" || folders[0].Rel != ".config/nvim" || !slices.Equal(folders[0].Inside, want) {
		t.Errorf("steps %+v, want the folder .config/nvim with %v in it", got.Steps, want)
	}
}

// TestActivityTakeBackUsesTheConfigUnderTheLock: a kept import taken back after config.yml changed
// logs the config as it is under the lock.
func TestActivityTakeBackUsesTheConfigUnderTheLock(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".a6"), "a\n")
	c, _, err := imported(t, a, importer.Source{Dir: "~"}, []string{".a6"}, "pp6", ImportOptions{CopyOnly: true})
	if err != nil || !c.Empty() {
		t.Fatalf("import: %v", err)
	}
	setConfig(t, a, func(c *machine.Config) { c.Extras = append(c.Extras, "other") })
	if err := a.UndoImport(c); err != nil {
		t.Fatal(err)
	}
	if got := newest(t, a); got.Do != "undo" || !slices.Contains(got.Before.Extras, "other") {
		t.Errorf("entry %+v, want the config as it is now", got)
	}
}

// TestImportRefusesAChangedConfig: a look that is older than config.yml copies nothing, and logs
// nothing.
func TestImportRefusesAChangedConfig(t *testing.T) {
	a := appOn(t, newWorld(t, "synced"), world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".a7"), "a\n")
	src := importer.Source{Dir: "~"}
	s := load(t, a)
	look, err := a.LookImport(context.Background(), s, src, []string{".a7"}, "pp7")
	if err != nil {
		t.Fatal(err)
	}
	setConfig(t, a, func(c *machine.Config) { c.Extras = append(c.Extras, "other") })
	if _, _, err := a.Import(context.Background(), s, look, src, "pp7", ImportOptions{CopyOnly: true}); !errors.Is(err, link.ErrChanged) {
		t.Fatalf("import with a changed config: %v", err)
	}
	if exists(filepath.Join(load(t, a).Repo.Root, "pp7")) {
		t.Error("the import copied its files")
	}
	if n := logCount(t, a); n != 0 {
		t.Errorf("%d entries for an import that was refused, want 0", n)
	}
}
