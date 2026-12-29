package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/repo"
)

func (f *fake) SaveProfile(s *app.Snapshot, old string, e app.ProfileEdit) error {
	if err := f.call("save", fmt.Sprintf("%q", old), e.Name, fmt.Sprint(e.Includes), fmt.Sprint(e.Packages)); err != nil {
		return err
	}
	return f.App.SaveProfile(s, old, e)
}

func (f *fake) DeleteProfile(s *app.Snapshot, name string) error {
	if err := f.call("delete", name); err != nil {
		return err
	}
	return f.App.DeleteProfile(s, name)
}

func (f *fake) UnstowProfile(s *app.Snapshot) (*app.Change, error) {
	if err := f.call("unstowprofile"); err != nil {
		return nil, err
	}
	return f.App.UnstowProfile(s)
}

func profilesRig(t *testing.T, scenario string, w, h int) (*rig, *profilesTab) {
	t.Helper()
	r := newRig(t, scenario, w, h).settle().press("3")
	return r, r.m.tabs[2].(*profilesTab)
}

func (r *rig) andreYML() string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.w.Repo(world.Workbench), "andre.yml"))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(data)
}

// onDisk changes andre.yml behind andre's back.
func (r *rig) onDisk(old, new string) {
	r.t.Helper()
	was := r.andreYML()
	if !strings.Contains(was, old) {
		r.t.Fatalf("andre.yml has no %q", old)
	}
	if err := os.WriteFile(filepath.Join(r.w.Repo(world.Workbench), "andre.yml"), []byte(strings.Replace(was, old, new, 1)), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// on puts the focus on a row of the editor.
func (r *rig) on(p *profilesTab, key string) *rig {
	r.t.Helper()
	if !p.rows.pick("profiles:" + key) {
		r.t.Fatalf("no row %s in %q", key, p.rows.keys)
	}
	p.inDetail = true
	r.send(nil)
	return r
}

func (r *rig) row(name string) string {
	r.t.Helper()
	_, y := r.find(name)
	return strings.Split(r.text(), "\n")[y]
}

func TestProfilesShowWhereAPackageComesFrom(t *testing.T) {
	r, p := profilesRig(t, "synced", 120, 40)
	r.shows("PROFILES 5", "active on this machine", "PACKAGES 7", "All saved.")
	if p.edit.Name != "workbench" {
		t.Fatalf("it opens on %s, not on the active one", p.edit.Name)
	}
	for name, want := range map[string]string{
		"aerospace": "■ aerospace", "ghostty": "from desktop", "nvim": "from base", "starship-lite": "clashes with starship: same file",
		"□ tmux": "□ tmux",
	} {
		if got := r.row(name); !strings.Contains(got, want) {
			t.Errorf("the row of %s is %q, want %q in it", name, got, want)
		}
	}
	// An inherited package stays, and so does an include that would go round.
	r.on(p, "package/bash").press("space").shows("bash comes from base")
	r.press("tab", "home").shows("included by desktop, server", "would go in a circle: workbench → desktop → base")
	r.on(p, "include/desktop").press("space").shows("cannot be included")
	if p.dirty() || r.be.called() != "" {
		t.Errorf("the edit is %+v, called %q", p.edit, r.be.called())
	}
}

func TestProfilesSaveAndStow(t *testing.T) {
	r, p := profilesRig(t, "synced", 120, 40)
	was := r.andreYML()
	r.on(p, "package/tmux").press("space").shows("workbench · unsaved", "added", "Not saved yet", "PACKAGES 8")
	r.press("space").hides("unsaved", "added").press("space")
	if r.andreYML() != was {
		t.Fatal("marking wrote andre.yml")
	}
	r.press("w").shows("Saved. 1 package to link here: s stows it.").hides("unsaved")
	if got, want := r.andreYML(), strings.Replace(was, "packages: [aerospace]", "packages: [aerospace, tmux]", 1); got != want {
		t.Errorf("andre.yml is\n%s\nwant\n%s", got, want)
	}
	if _, err := os.Lstat(filepath.Join(r.w.Home(world.Workbench), ".tmux.conf")); err == nil {
		t.Error("saving made a link")
	}
	r.press("s").shows("USE WORKBENCH", "+ ~/.tmux.conf").press("enter").shows("Linked 1 file.", "PROFILES 5")
	if got, want := r.be.called(), `save "workbench" workbench [desktop] [aerospace tmux]; use workbench; apply`; got != want {
		t.Errorf("called %q, want %q", got, want)
	}
	// A profile that the active one includes changes this machine too.
	r.press("tab", "home").on(p, "package/nvim").press("space", "w").shows("Saved. 1 package to unlink here: Stow all on Machine does it.")
	// And one that it does not include, not.
	r.press("tab", "end").on(p, "package/btop").press("space", "w").shows("Saved server.")
}

func TestProfilesWithAnError(t *testing.T) {
	r, p := profilesRig(t, "synced", 120, 40)
	was := r.andreYML()
	r.on(p, "package/starship-lite").press("space").shows("two packages", "both have", ".config/starship.toml: take one", "! 8")
	r.press("w").shows("cannot be saved yet").press("s").shows("cannot be used yet").press("tab", "tab").click(" Save  ").press("1").shows("SAVE WORKBENCH FIRST?", "Drop changes", "Stay")
	r.press("w", "enter").hides("FIRST?").shows("workbench · unsaved") // no Save there: enter stays
	if r.be.called() != "" || r.andreYML() != was {
		t.Errorf("called %q", r.be.called())
	}
	r.press("z").shows("All saved.").hides("unsaved", "both have")

	// One that is broken on disk shows it, and can be mended here.
	r, p = profilesRig(t, "clash", 120, 40)
	r.shows("both have", "! ").press("home", "down").on(p, "package/starship-lite").press("space", "w").shows("Saved. ").hides("both have")

	r, p = profilesRig(t, "synced", 120, 40)
	r.onDisk("packages: [aerospace]", "packages: [aerospace, gone]")
	r.press("r").shows("not in the repo", "Not in the repo, so skipped: gone.", "! 8").hides("It cannot be used").press("s").shows("WORKBENCH").press("esc").on(p, "package/gone").press("space", "w")
	if r.andreYML() != was {
		t.Errorf("andre.yml is %s", r.andreYML())
	}
	r.onDisk("includes: [desktop], packages: [aerospace]", "includes: [desktop, nope], packages: [aerospace]")
	r.press("r").shows("not in andre.yml: take it out").on(p, "include/nope").press("space", "w")
	if r.andreYML() != was {
		t.Errorf("andre.yml is %s", r.andreYML())
	}
}

// TestProfileWithAGonePackageIsMarked: a profile that is not being edited shows the gone package too.
func TestProfileWithAGonePackageIsMarked(t *testing.T) {
	r, _ := profilesRig(t, "synced", 120, 40)
	r.onDisk("packages: [starship-lite, tmux]", "packages: [starship-lite, tmux, gone]")
	r.press("r").shows("! 7") // server: 4 from base, and 3 of its own, one of them gone
}

// TestProfileOfGonePackagesOnly: the tab and the dialog refuse it. One without packages is fine.
func TestProfileOfGonePackagesOnly(t *testing.T) {
	const server = "{ includes: [base], packages: [starship-lite, tmux] }"
	r, _ := profilesRig(t, "synced", 120, 40)
	r.onDisk(server, "{ packages: [gone] }")
	r.press("r", "end").shows("It cannot be used: none of the packages of server are in the repo").press("s").shows("server cannot be used yet")
	r.press("1", "p", "end").shows("packages missing", "This one cannot be used: none of the packages of server are in the repo").press("enter").shows("PROFILE OF WORKBENCH")
	if got := r.be.called(); got != "" {
		t.Errorf("called %q", got)
	}

	r, _ = profilesRig(t, "synced", 120, 40)
	r.onDisk(server, "{ packages: [] }")
	r.press("r", "end").hides("cannot be used").press("1", "p", "end").hides("cannot be used").press("enter").shows("USE SERVER")
}

func TestProfilesAskBeforeLeaving(t *testing.T) {
	leave := []struct {
		name string
		move func(*rig)
		done func(*rig, *profilesTab) bool
	}{
		{"another profile", func(r *rig) { r.press("tab", "down") }, func(_ *rig, p *profilesTab) bool { return p.edit.Name == "notebook" }},
		{"a click on one", func(r *rig) { r.click("notebook                        6") }, func(_ *rig, p *profilesTab) bool { return p.edit.Name == "notebook" }},
		{"another tab", func(r *rig) { r.press("1") }, func(r *rig, _ *profilesTab) bool { return r.m.tab == 0 }},
		{"a click on a tab", func(r *rig) { r.click(" Machine ") }, func(r *rig, _ *profilesTab) bool { return r.m.tab == 0 }},
		{"q", func(r *rig) { r.press("q") }, func(r *rig, _ *profilesTab) bool { return r.quit }},
		{"q in the help", func(r *rig) { r.press("?", "q") }, func(r *rig, _ *profilesTab) bool { return r.quit }},
		{"a new one", func(r *rig) { r.press("n") }, func(r *rig, _ *profilesTab) bool { _, ok := r.m.dlg.(*profileName); return ok }},
		{"use", func(r *rig) { r.press("s") }, func(r *rig, _ *profilesTab) bool { return r.m.reviewing() }},
	}
	for _, c := range leave {
		open := func() (*rig, *profilesTab, string) {
			r, p := profilesRig(t, "synced", 120, 40)
			r.on(p, "package/tmux").press("space")
			c.move(r)
			r.shows("SAVE WORKBENCH FIRST?", "packages added: tmux")
			return r, p, r.andreYML()
		}
		r, p, was := open()
		if r.press("esc"); c.done(r, p) || !p.dirty() || r.m.dlg != nil {
			t.Errorf("%s: Stay left, or lost the edit", c.name)
		}
		r, p, was = open()
		if r.press("d"); !c.done(r, p) || p.dirty() || r.andreYML() != was {
			t.Errorf("%s: after Drop:\n%s", c.name, r.text())
		}
		r, p, was = open()
		r.press("enter")
		if want := strings.Replace(was, "[aerospace]", "[aerospace, tmux]", 1); !c.done(r, p) || r.andreYML() != want {
			t.Errorf("%s: after Save:\n%s\n%s", c.name, r.andreYML(), r.text())
		}
		if c.name == "use" {
			r.shows("+ ~/.tmux.conf") // the plan is made from what was saved
		}
	}

	// When it cannot be saved, the user stays.
	r, p := profilesRig(t, "synced", 120, 40)
	r.be.fail["save"] = errTest
	r.on(p, "package/tmux").press("space", "1", "enter").shows(errTest.Error(), "workbench · unsaved")
}

func TestProfilesKeepAnEditOverAReload(t *testing.T) {
	r, p := profilesRig(t, "synced", 120, 40)
	r.on(p, "package/tmux").press("space")
	r.onDisk("notebook:  { includes: [desktop] }", "notebook:  { includes: [base] }")
	r.press("r").shows("workbench · unsaved").hides("changed on disk")
	r.onDisk("[aerospace]", "[aerospace, btop]")
	r.press("r").shows("workbench · unsaved", "andre.yml changed on disk", "Drop changes")
	if p.rows.key != "profiles:package/tmux" || !slices.Equal(p.edit.Packages, []string{"aerospace", "tmux"}) {
		t.Errorf("at %s with %q", p.rows.key, p.edit.Packages)
	}
	r.click(" Drop changes  ").hides("unsaved", "changed on disk")
	if !slices.Equal(p.edit.Packages, []string{"aerospace", "btop"}) {
		t.Errorf("loaded %q", p.edit.Packages)
	}

	// Saved before andre saw the change: nothing is lost on either side.
	r.on(p, "package/tmux").press("space")
	r.onDisk("[aerospace, btop]", "[aerospace]")
	was := r.andreYML()
	r.press("w").shows("nothing was saved", "workbench · unsaved", "Drop changes")
	if r.andreYML() != was {
		t.Error("it wrote over the change")
	}
	r.press("w").shows("Saved. 1 package to link here")
	if !strings.Contains(r.andreYML(), "packages: [aerospace, btop, tmux]") {
		t.Errorf("andre.yml is %s", r.andreYML())
	}

	// The profile itself went away.
	r, p = profilesRig(t, "synced", 120, 40)
	r.press("end").on(p, "package/btop").press("space")
	r.onDisk("  server:    { includes: [base], packages: [starship-lite, tmux] }\n", "")
	r.press("r").shows("server · unsaved", "no longer in andre.yml", "Drop changes", "PROFILES 5").press("R").shows("w saves it again")
	r.press("w").shows("Saved server.")
	if !strings.Contains(r.andreYML(), "server") {
		t.Errorf("andre.yml is %s", r.andreYML())
	}
	r.on(p, "package/btop").press("space")
	r.onDisk("server", "servant")
	r.press("r", "z").hides("server ").shows("PROFILES 5", "servant")
}

func TestProfilesSelectionIsAName(t *testing.T) {
	r, p := profilesRig(t, "synced", 120, 40)
	r.press("end")
	r.onDisk("  notebook:  { includes: [desktop] }\n", "")
	if r.press("r"); p.edit.Name != "server" || p.list.Cursor != 3 {
		t.Errorf("%s at %d, want server at 3", p.edit.Name, p.list.Cursor)
	}
	r.onDisk("  server:    { includes: [base], packages: [starship-lite, tmux] }\n", "")
	if r.press("r"); p.edit.Name != "workbench" {
		t.Errorf("the neighbour is %s, want workbench", p.edit.Name)
	}
}

func TestProfilesNewRenameDelete(t *testing.T) {
	r, p := profilesRig(t, "synced", 120, 40)
	was := r.andreYML()
	r.press("n").shows("NEW PROFILE", "same as workbench").press("enter").shows("type a name first")
	r.press("b", "a", "s", "e", "enter").shows("NEW PROFILE", `profile "base" exists`)
	r.press("2", "q", "down", "enter").hides("NEW PROFILE").shows("Made base2q.", "PROFILES 6")
	if p.edit.Name != "base2q" || !p.inDetail || !slices.Equal(p.edit.Includes, []string{"desktop"}) || !slices.Equal(p.edit.Packages, []string{"aerospace"}) {
		t.Errorf("the new one is %+v", p.edit)
	}
	r.press("R").shows("RENAME BASE2Q").press("backspace", "backspace", "enter").shows("exists")
	r.send(tea.PasteMsg{Content: "-x"})
	r.press("enter").shows("Renamed base2q to base-x.")
	if p.edit.Name != "base-x" {
		t.Errorf("%s is selected", p.edit.Name)
	}
	r.press("D").shows("DELETE BASE-X").press("D", "enter").hides("DELETE").shows("PROFILES 6")
	r.press("D", "d").shows("Deleted base-x.", "PROFILES 5")
	if got := r.andreYML(); got != was {
		t.Errorf("andre.yml is\n%s\nwant\n%s", got, was)
	}

	// Refused, with who uses it.
	r.press("esc", "home", "D").shows("base is included by desktop, server").press("d", "enter")
	p.list.pick("profiles:row/workbench")
	r.run(p.load())
	r.settle().press("D").shows("workbench is the active profile").press("d", "esc")
	if strings.Contains(r.be.called(), "delete base;") || strings.Contains(r.be.called(), "delete workbench") {
		t.Errorf("called %q", r.be.called())
	}
	// The active one takes config.yml along.
	r.press("R", "2", "enter").shows("Renamed workbench to workbench2.", "active on this machine")
	if r.m.snap.Config.Profile != "workbench2" {
		t.Errorf("the active profile is %s", r.m.snap.Config.Profile)
	}
}

func TestProfilesUnstow(t *testing.T) {
	r, _ := profilesRig(t, "synced", 120, 40)
	r.press("home", "u").shows("base is not used on this machine")
	r.press("down", "down").press("u").shows("11 links to remove").press("enter").shows("no profile")
	r.press("u").shows("not used on this machine")
	if got := r.be.called(); got != "unstowprofile; apply" {
		t.Errorf("called %q", got)
	}
}

func TestProfilesButtons(t *testing.T) {
	for _, c := range []struct {
		before      []string
		key, button string
		calls       string
		shows       string
	}{
		{[]string{"tab", "end", " "}, "w", " Save  ", `save "workbench" workbench [desktop] [aerospace tmux]`, "Saved. 1 package"},
		{[]string{"tab", "end", " "}, "z", " Drop changes  ", "", "All saved."},
		{nil, "s", " Stow all  ", "use workbench", "Nothing to change"},
		{[]string{"end"}, "s", "Use here", "use server", "USE SERVER"},
		{nil, "u", " Unstow  ", "unstowprofile", "to remove"},
		{nil, "n", "New  ", "", "NEW PROFILE"},
		{nil, "R", " Rename  ", "", "RENAME WORKBENCH"},
		{nil, "D", " Delete  ", "", "DELETE WORKBENCH"},
		{[]string{"tab", "end"}, " ", "space mark", "", "unsaved"},
	} {
		byKey, _ := profilesRig(t, "synced", 120, 40)
		byKey.press(c.before...).press(c.key).shows(c.shows)
		byClick, _ := profilesRig(t, "synced", 120, 40)
		byClick.press(c.before...).click(c.button).shows(c.shows)
		if a, b := byKey.be.called(), byClick.be.called(); a != c.calls || b != c.calls {
			t.Errorf("%q called %q, its button %q, want %q", c.key, a, b, c.calls)
		}
	}
	// What cannot be done is no place to click, and its key says why.
	r, _ := profilesRig(t, "synced", 120, 40)
	r.press("end")
	for _, id := range []string{"key:w", "key:z", "key:u"} {
		for _, hit := range r.m.tabs[2].draw(120, 36).Hits {
			if hit.ID == id {
				t.Errorf("the button of %s can be clicked", id)
			}
		}
	}
	r.press("w").shows("Nothing to save.").press("z").shows("no changes to drop")
	// A second click on a row marks it.
	r.click("□ btop").hides("unsaved").click("□ btop").shows("■ btop", "unsaved")
}

// TestLongProfileNames: names that begin the same can be told apart, also while one is edited.
func TestLongProfileNames(t *testing.T) {
	r := newRig(t, "synced", 80, 24, func(_ *fake, w world.World) {
		yml := filepath.Join(w.Repo(world.Workbench), "andre.yml")
		data, err := os.ReadFile(yml)
		if err != nil {
			t.Fatal(err)
		}
		more := "  workbench-lite: { includes: [base] }\n  workbench-work: { includes: [base] }\n"
		if err := os.WriteFile(yml, append(data, more...), 0o644); err != nil {
			t.Fatal(err)
		}
	}).settle().press("3").shows("workbench-lite ", "workbench-work ", "workbench       ✓")
	p := r.m.tabs[2].(*profilesTab)
	was := p.listWidth(80, 80/3, 80/2)
	r.on(p, "package/tmux").press("space").shows("workbench-lite ", "workbench-work ", "workbench       ✓  ✎")
	if now := p.listWidth(80, 80/3, 80/2); now != was || now <= 80/3 || now > 40 {
		t.Errorf("the list is %d wide, then %d", was, now)
	}
	r.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	r.shows("workbench       active  ✎")
	r.send(tea.WindowSizeMsg{Width: 200, Height: 40})
	r.shows("workbench       active  unsaved")
}

func TestProfilesColumns(t *testing.T) {
	r, _ := profilesRig(t, "synced", 200, 40)
	r.shows("IF YOU STOW IT HERE", "All in place", "STAYS 8").press("end")
	r.shows("IF YOU USE IT HERE", "LINKS 2", "○ starship-lite  server, takes the place of starship", "UNLINKS 3", "STAYS 5")
	if n := strings.Count(r.be.called(), "use"); n != 0 {
		t.Error("it made a plan")
	}
	r, p := profilesRig(t, "synced", 60, 24)
	r.shows("PROFILES 5").hides("PACKAGES 7").press("enter").shows("PACKAGES 7").hides("PROFILES 5")
	r.press("esc").shows("PROFILES 5")
	if p.inDetail {
		t.Error("esc stays in the detail")
	}
}

func TestProfilesWithoutAny(t *testing.T) {
	r, _ := profilesRig(t, "synced", 120, 40)
	yml := r.andreYML()
	r.onDisk(yml[strings.Index(yml, "profiles:"):], "")
	r.press("r").shows("NO PROFILE", "Press n to make the first one").press("w").shows("There is no profile yet")
	r.press("n").hides("same as").press("a", "enter").shows("Made a.", "no other profile to include", "PROFILES 1")
}

// TestProfilesQueue: what is asked for during a save happens after it, with the new andre.yml.
func TestProfilesQueue(t *testing.T) {
	r, p := profilesRig(t, "synced", 120, 40)
	gate := make(chan struct{})
	r.be.wait["save"] = gate
	r.on(p, "package/tmux").press("space")
	r.send(press("w"))
	r.send(press("s"))
	r.send(press("w"))
	if !p.running || r.m.dlg != nil {
		t.Fatal("it does not wait for the save")
	}
	close(gate)
	r.settle().shows("USE WORKBENCH", "+ ~/.tmux.conf")
	if got, want := r.be.called(), `save "workbench" workbench [desktop] [aerospace tmux]; use workbench`; got != want {
		t.Errorf("called %q, want %q", got, want)
	}
}

func TestProfilesFillEverySize(t *testing.T) {
	for name, keys := range map[string][]string{
		"an edit":   {"tab", "end", " "},
		"an error":  {"tab", "end", "up", " "},
		"unsaved":   {"tab", "end", " ", "1"},
		"new":       {"n", "enter"},
		"rename":    {"R"},
		"delete":    {"end", "D"},
		"no delete": {"home", "D"},
	} {
		r, _ := profilesRig(t, "synced", 120, 40)
		r.press(keys...)
		for _, size := range sizes {
			r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			r.full(name)
		}
	}
}

func TestClashesWith(t *testing.T) {
	r, _ := profilesRig(t, "synced", 80, 24)
	pkg := func(name string, rels ...string) app.Package {
		p := app.Package{Name: name}
		for _, rel := range rels {
			f := r.m.snap.Packages[0].Files[0]
			f.Package, f.Rel = name, rel
			p.Files = append(p.Files, f)
		}
		return p
	}
	snap := &app.Snapshot{Packages: []app.Package{pkg("a", "x/y"), pkg("b", "x/y"), pkg("c", "x"), pkg("d", "x/y/z"), pkg("e", "xy")}, Repo: &repo.Repo{}}
	got := clashesWith(snap, []string{"a"})
	want := map[string]string{"b": "clashes with a: same file", "c": "clashes with a: a file where it has a folder", "d": "clashes with a: a folder where it has a file"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestProfilesWheel(t *testing.T) {
	r, p := profilesRig(t, "synced", 200, 18)
	r.press("end")
	r.wheel("IF YOU USE IT HERE", true).hides(" LINKS 2").wheel("IF YOU USE IT HERE", false).shows("LINKS 2")
	// Scrolling the list never asks about an edit, and never loses it.
	r, p = profilesRig(t, "synced", 120, 12)
	was := p.list.key
	r.on(p, "package/tmux").press("space").wheel("PROFILES 5", true).wheel("PROFILES 5", true)
	if p.list.key != was {
		t.Errorf("the wheel moved the list to %s, away from the edit", p.list.key)
	}
	if p.edit.Name != "workbench" || !p.dirty() || r.m.dlg != nil {
		t.Errorf("after the wheel: %+v", p.edit)
	}
}
