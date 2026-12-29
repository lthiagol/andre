package ui

import (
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
	"andre/internal/link"
)

const ghostty = ".config/ghostty/config"

// moreConflicts puts other files at the places of links, and a link that cannot be kept.
func moreConflicts(t *testing.T) func(*fake, world.World) {
	return func(_ *fake, w world.World) {
		home := w.Home(world.Workbench)
		for _, rel := range []string{".bashrc", ".aerospace.toml"} {
			if err := os.Remove(filepath.Join(home, rel)); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/nowhere", filepath.Join(home, ".aerospace.toml")); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *rig) answers() string {
	var out []string
	for _, c := range r.m.over.(*review).change.Plan.Conflicts {
		out = append(out, c.File.Package+"="+c.Answer.String())
	}
	return strings.Join(out, " ")
}

func TestReviewWaitsForEveryAnswer(t *testing.T) {
	r := newRig(t, "conflict", 120, 40, moreConflicts(t)).settle().press("s")
	r.shows("3 conflicts to answer", "Apply waits for 3 answers", "no answer yet")
	if got := r.answers(); got != "aerospace=unanswered bash=unanswered ghostty=unanswered" {
		t.Fatal(got)
	}
	r.press("m") // a link to nowhere has no content to keep
	if got := r.answers(); !strings.HasPrefix(got, "aerospace=unanswered") {
		t.Fatalf("an answer that is not allowed: %s", got)
	}
	r.press("x", "M").shows("Apply  ").hides("Apply waits")
	if got := r.answers(); got != "aerospace=skip bash=keep mine ghostty=keep mine" {
		t.Fatal(got)
	}

	r = newRig(t, "conflict", 120, 40, moreConflicts(t)).settle().press("s", "r", "enter")
	// Enter went to the next one without an answer.
	if f, ok := r.m.over.(*review).looking(); !ok || f.Package != "bash" {
		t.Errorf("enter selected %s", f.Package)
	}
	r.click("Apply waits for 2 answers").press("enter", "enter", "enter")
	if got := r.be.called(); got != "stowall" {
		t.Fatalf("called %q with open conflicts", got)
	}
	r.press("X").shows("keep repo", "3 conflicts answered", "enter apply")
	if got := r.answers(); got != "aerospace=keep repo bash=skip ghostty=skip" {
		t.Fatalf("X changed an answer: %s", got)
	}
	r.press("enter").shows("skipped 2 files", "2 to fix")
	if got := r.be.called(); got != "stowall; apply .aerospace.toml=keep repo .bashrc=skip "+ghostty+"=skip" {
		t.Errorf("called %q", got)
	}
}

func TestResolveOneProblem(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle().shows("NEEDS YOU 3", "ghostty · conflict", "Resolve")
	r.press("enter").shows("STOW GHOSTTY", "here   font-size = 18", "repo   font-size = 14").press("r", "enter")
	r.shows("Linked 1 file.", "Backup: ~/.local/state/andre/backup/", "2 to fix")
	if to, err := os.Readlink(filepath.Join(r.w.Home(world.Workbench), ghostty)); err != nil || to != "../../dotfiles/ghostty/"+ghostty {
		t.Errorf("the link leads to %q, %v", to, err)
	}
	r.press("s", "enter").shows("in sync", "NEEDS YOU", "Nothing needs you").press("s").shows("Nothing to change")
	r.press("z").shows("THIS MACHINE")
}

func TestReviewGroups(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle().press("p", "down", "down", "enter")
	r.shows("USE SERVER", "3 links to remove", "1 link to make", "REMOVE", "- ~/.aerospace.toml", "LINK", "+ ~/.tmux.conf",
		"~ ~/.config/starship.toml", "was a link to starship/", "STAYS", "bash, btop, git, nvim, ssh  ", "ALSO", "profile: workbench → server")
	r.hides("DIFF", "waits for") // nothing to compare
	r.press("enter").shows("in sync", "server  (base)")
	r = newRig(t, "links", 120, 40).settle().press("s").shows("a linked folder becomes a real one", "- ~/.config/btop/gone.theme", "leads to nothing")
}

func TestDiffOnlyForAConflict(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle().press("s").shows("DIFF  ~/.config/ghostty/config")
	r.press("down").hides("DIFF").press("up").shows("DIFF")
	r.press("tab", "down")
	if r.m.over.(*review).list.key == "" || !r.m.over.(*review).inDiff {
		t.Error("the diff has no focus")
	}
}

func TestOutdatedPlan(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle().press("s", "r")
	live := filepath.Join(r.w.Home(world.Workbench), ghostty)
	if err := os.WriteFile(live, []byte("changed since\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.press("enter").shows("THE PLAN IS OUT OF DATE", "nothing was changed", "Plan again")
	r.press("enter").shows("STOW WORKBENCH", "1 conflict to answer", "here   changed since")
	if data, _ := os.ReadFile(live); string(data) != "changed since\n" {
		t.Errorf("the file is %q", data)
	}
	r.press("r", "enter").shows("in sync")

	r = newRig(t, "conflict", 120, 40).settle().press("s", "r")
	r.be.fail["apply"] = fmt.Errorf("x: %w (nothing was changed)", link.ErrChanged)
	loads := r.be.loads()
	r.press("enter", "esc").shows("THIS MACHINE")
	if r.be.loads() != loads+1 {
		t.Error("no reload after it")
	}
}

func TestFailure(t *testing.T) {
	r := newRig(t, "conflict", 120, 40, func(f *fake, _ world.World) {
		f.apply = func(*app.Change, func(int, int, link.Step)) (link.Report, error) {
			return link.Report{Backup: filepath.Join(f.Paths.State, "backup/x")}, fmt.Errorf("link .gitconfig: %w (everything was put back)", errTest)
		}
	}).settle().press("s", "r")
	loads := r.be.loads()
	r.press("enter").shows("IT DID NOT WORK", "the disk is on fire (everything was put back)", "Backup: ~/.local/state/andre/backup/x")
	r.press("enter").shows("THIS MACHINE").hides("IT DID NOT WORK")
	if r.be.loads() != loads+1 {
		t.Error("no reload after it")
	}
}

// TestFilesLeftInABackupAreNamed: whatever became of the plan, and with their paths.
func TestFilesLeftInABackupAreNamed(t *testing.T) {
	left := []string{"These files could not go back to their place", "  ~/.local/state/andre/backup/x/.bashrc", "  ~/.local/state/andre/backup/x/.profile",
		"The notes of an interrupted run cannot be read", "named", "  ~/.local/state/andre/journal.bad"}
	for title, err := range map[string]error{
		"FILES TO LOOK AT": nil, "IT DID NOT WORK": errTest, "THE PLAN IS OUT OF DATE": fmt.Errorf("x: %w", link.ErrChanged),
	} {
		var rep link.Report
		r := newRig(t, "links", 120, 40, func(f *fake, _ world.World) {
			backup := filepath.Join(f.Paths.State, "backup/x")
			rep = link.Report{Moved: []string{filepath.Join(backup, ".bashrc"), filepath.Join(backup, ".profile")}, BadJournal: filepath.Join(f.Paths.State, "journal.bad")}
			f.apply = func(*app.Change, func(int, int, link.Step)) (link.Report, error) { return rep, err }
		}).settle().press("s", "enter").shows(append(left, title)...)
		r.press("esc").hides(title, "could not go back")
		rep = link.Report{}
		if r.press("s", "enter").hides("could not go back", "cannot be read"); err == nil {
			r.hides(title)
		}
	}
}

func TestSelectionIsAName(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle().press("tab", "down", "down", "down").shows("ghostty · conflict")
	tab := r.m.tabs[0].(*machineTab)
	next := r.m.snap
	without := func(name string) *app.Snapshot {
		s := *next
		s.Packages = slices.DeleteFunc(slices.Clone(next.Packages), func(p app.Package) bool { return p.Name == name })
		return &s
	}
	next = without("bash")
	r.be.load = func() (*app.Snapshot, error) { return next, nil }
	if r.press("r"); tab.here.key != "pkg:ghostty" || tab.here.Cursor != 2 {
		t.Errorf("after a reload: %s at %d", tab.here.key, tab.here.Cursor)
	}
	next = without("ghostty")
	r.press("r")
	if tab.here.key != "pkg:git" {
		t.Errorf("the neighbour is %s, want pkg:git", tab.here.key)
	}
	r.press("end")
	next = without("starship")
	if r.press("r"); tab.here.key != "pkg:ssh" {
		t.Errorf("after the last one went: %s, want pkg:ssh", tab.here.key)
	}
}

func TestMouseOnMachine(t *testing.T) {
	r := newRig(t, "conflict", 120, 24).settle()
	tab := r.m.tabs[0].(*machineTab)
	r.click("bash   ")
	if !tab.inPackages || tab.here.key != "pkg:bash" {
		t.Fatalf("a click selected %s", tab.here.key)
	}
	r.wheel("NEEDS YOU", true) // no room to scroll
	if !tab.inPackages || tab.needs.Offset != 0 {
		t.Error("the wheel moved the focus or a short list")
	}
	r.click("not linked  ~/.config/nvim")
	if tab.inPackages || r.m.over != nil || !strings.Contains(tab.needs.key, "nvim") {
		t.Fatalf("a click selected %s", tab.needs.key)
	}
	r.wheel("PACKAGES HERE", true) // scrolls the panel without the focus
	if tab.inPackages || tab.here.Offset == 0 {
		t.Errorf("offset %d, focus on the packages: %v", tab.here.Offset, tab.inPackages)
	}
	r.press("down", "up").click("not linked  ~/.config/nvim")
	if r.m.over != nil {
		t.Fatal("one click after a key opened the review")
	}
	r.click("not linked  ~/.config/nvim").shows("STOW NVIM")
	// In a review a second click never applies.
	r.click("lsp.lua").click("lsp.lua").click("lsp.lua").shows("STOW NVIM")
	if got := r.be.called(); got != "stow nvim" {
		t.Errorf("called %q", got)
	}
}

func TestWheelInADialog(t *testing.T) {
	r := newRig(t, "conflict", 120, 24).settle().press("t", "home")
	r.send(tea.MouseWheelMsg{X: 0, Y: 12, Button: tea.MouseWheelDown})
	if got := r.settle().m.t.Name; got != "dracula" {
		t.Errorf("the theme is %s", got)
	}
	if r.m.tabs[0].(*machineTab).here.Offset != 0 {
		t.Error("the list under the dialog scrolled")
	}
}

func TestProfilesThatCannotBeUsed(t *testing.T) {
	r := newRig(t, "clash", 120, 40).settle().press("p").shows("clash", "This one cannot be used", "starship and starship-lite")
	r.press("enter").click(" Use here  ")
	if got := r.be.called(); got != "" || r.m.dlg == nil {
		t.Errorf("called %q", got)
	}
	r.press("end").hides("cannot be used").press("enter").shows("USE SERVER")
}

// TestProfileWithAGonePackageIsUsed: a package the repo does not have is skipped, and the rest is used.
func TestProfileWithAGonePackageIsUsed(t *testing.T) {
	r := newRig(t, "synced", 120, 40, func(_ *fake, w world.World) {
		yml := filepath.Join(w.Repo(world.Workbench), "andre.yml")
		data, err := os.ReadFile(yml)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(yml, []byte(strings.Replace(string(data), "packages: [starship-lite, tmux]", "packages: [starship-lite, tmux, gone]", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}).settle().press("p")
	r.press("end").shows("Not in the repo, so skipped: gone.").hides("This one cannot be used").press("enter").shows("USE SERVER")
	if got := r.be.called(); got != "use server" {
		t.Errorf("called %q", got)
	}
}

func TestNarrow(t *testing.T) {
	r := newRig(t, "conflict", 60, 24).settle().shows("NEEDS YOU 3", "Choose profile").hides("SELECTED", "REPO")
	r.press("enter").shows("SELECTED", "Resolve").hides("NEEDS YOU").press("esc").shows("NEEDS YOU 3")
	r.press("tab", "enter").shows("aerospace · linked").press("esc", "tab", "enter", "enter").shows("STOW GHOSTTY")
}

func TestTheThirdColumnHasTheFiles(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle().press("end", "k", "k").shows("nvim · linked", "init.lua")
	r.send(tea.WindowSizeMsg{Width: 160, Height: 40})
	r.shows("FILES OF nvim")
	if n := strings.Count(r.text(), "init.lua"); n != 1 {
		t.Errorf("init.lua is there %d times", n)
	}
}

func TestSameStateSameMark(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle()
	for _, x := range []string{"= git", "◐ nvim", "✗ ghostty"} {
		if n := strings.Count(r.text(), x); n < 2 {
			t.Errorf("%q is there %d times, want in both lists:\n%s", x, n, r.text())
		}
	}
}

func TestPickerSkipsHeadings(t *testing.T) {
	p := picker{keys: []string{"", "a", "", "b", "c"}}
	p.set(p.keys)
	p.page = 2
	var got []string
	for _, key := range []string{"down", "down", "down", "up", "up", "up", "end", "home"} {
		p.nav(key)
		got = append(got, fmt.Sprintf("%s%d", p.key, p.Offset))
	}
	if want := "b2 c3 c3 b3 a0 a0 c3 a0"; strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
	p.scroll(3)
	if p.Offset != 3 || p.key != "b" {
		t.Errorf("after the wheel: %s at %d", p.key, p.Offset)
	}
}

func TestDiff(t *testing.T) {
	show := func(here, repo string) string {
		lines, cut := diff(here, repo)
		var out []string
		for _, l := range lines {
			out = append(out, string(l.side)+l.text)
		}
		return fmt.Sprintf("%s %v", strings.Join(out, "|"), cut)
	}
	for _, c := range []struct{ here, repo, want string }{
		{"a\nb\n", "a\nc\n", " a|hb|rc false"},
		{"", "x\n", "rx false"},
		{"a\n", "a", ".1 equal line false"},
		{"1\n2\n3\n4\n5\n", "1\n2\n3\n4\n5\n6\n", ".2 equal lines| 3| 4| 5|r6 false"},
		{strings.Repeat("x\n", 401), strings.Repeat("x\n", 401), ".400 equal lines true"},
	} {
		if got := show(c.here, c.repo); got != c.want {
			t.Errorf("%.20q and %.20q: %s, want %s", c.here, c.repo, got, c.want)
		}
	}
}

func TestPlanWords(t *testing.T) {
	steps := func(kinds ...link.Kind) (out []link.Step) {
		for _, k := range kinds {
			out = append(out, link.Step{Kind: k})
		}
		return out
	}
	for want, given := range map[string][]link.Step{
		"":                                  nil,
		"2 files become links":              steps(link.KindBackUp, link.KindBackUp),
		"1 file becomes a link":             steps(link.KindKeepMine),
		"1 link to make, 2 links to change": steps(link.KindReplace, link.KindLink, link.KindReplace),
		"1 linked folder becomes a real one, 2 links to remove": steps(link.KindUnfold, link.KindRemove, link.KindRemoveStale),
		"2 links become real copies":                            steps(link.KindCopyOut, link.KindCopyOut),
	} {
		if got := strings.Join(planWords(given), ", "); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	// What an import shows on its first line.
	r := newRig(t, "synced", 120, 40).settle()
	if err := os.WriteFile(filepath.Join(r.w.Home(world.Workbench), ".inputrc"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	importing(r, ".inputrc", "readline")
	r.shows("1 file becomes a link").hides("to replace")
	// Nothing of it is cut on a narrow screen.
	newRig(t, "conflict", 60, 30).settle().press("s").shows("1 conflict to answer   1 file becomes a link", "1 link to make")
}

func TestSideWords(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		f    File
		want string
	}{
		{File{Text: "a\nb\n", Size: 4, Time: now.Add(-3 * 24 * time.Hour)}, "2 lines, 4 bytes, changed 3 days ago"},
		{File{What: "a binary file", Size: 2048, Time: now.Add(-time.Hour)}, "a binary file, 2.0 KB, changed 1 hour ago"},
		{File{What: "too large to show", Size: 3 << 20, Time: now.AddDate(-1, 0, 0)}, "too large to show, 3.0 MB, changed on 2025-12-24"},
		{File{What: "a folder", Time: now}, "a folder"},
	} {
		if got := sideWords(c.f, now); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
