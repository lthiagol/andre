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
	"andre/internal/ui/kit"

	"github.com/charmbracelet/x/ansi"
)

// Activities is the log that the test gives, or the one of the world.
func (f *fake) Activities() ([]app.Activity, int, error) {
	if err := f.call("read log"); err != nil {
		return nil, 0, err
	}
	if f.history != nil {
		return f.history()
	}
	return f.App.Activities()
}

func historyOf(r *rig) *historyScreen { return r.m.over.(*historyScreen) }

// change is a change of the log with its id, who made it, what it did and when.
func change(id, from, do, title string, at time.Time) app.Activity {
	return app.Activity{ID: id, Time: at, From: from, Do: do, Title: title}
}

// dayAt is noon on the day that is n days before the clock of the rig, so that the day is the same
// in any zone.
func dayAt(now time.Time, n int) time.Time {
	d := now.Local()
	return time.Date(d.Year(), d.Month(), d.Day()-n, 12, 0, 0, 0, time.Local)
}

// steps are n links of home, named by their number.
func steps(home string, n int) []app.ActivityStep {
	var out []app.ActivityStep
	for i := range n {
		out = append(out, app.ActivityStep{Kind: "link", Target: filepath.Join(home, fmt.Sprintf(".config/app/file%02d", i))})
	}
	return out
}

func TestHistoryListsAndDetails(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	home, now := r.be.Paths.Home, r.clock
	sync := change("0a1b2c01", "command", "sync", "Sync", now.Add(-10*time.Minute))
	sync.Commit, sync.Pushed = "a1b2c3d", 1
	stow := change("0a1b2c02", "tui", "links", "Stow workbench", now.Add(-20*time.Minute))
	stow.Steps = []app.ActivityStep{
		{Kind: "link", Target: filepath.Join(home, ".config/nvim/lua/plugins/lsp.lua")},
		{Kind: "back up and link", Target: filepath.Join(home, ".gitconfig")},
		{Kind: "link", Target: filepath.Join(home, ".config/git/ignore")},
	}
	stow.Saved = []link.Saved{{Path: filepath.Join(home, ".gitconfig"), Copy: filepath.Join(home, "backup/.gitconfig")}}
	stow.Backup = filepath.Join(home, ".local/state/andre/backup/2026-12-25T08-30-44")
	rename := change("0a1b2c03", "tui", "rename", "Rename a to b", dayAt(now, 1))
	rename.Package, rename.To = "a", "b"
	log := []app.Activity{sync, stow, rename}
	r.be.history = func() ([]app.Activity, int, error) { return log, 0, nil }

	r.press("h").shows("HISTORY 3", "TODAY", "YESTERDAY", "Sync", "1 commit sent", "Stow workbench", "by a command")
	r.press("down").shows("in the interface", "3 links, 1 backup", "LINKS", "back up and link", "~/.gitconfig", "BACKUP",
		"in ~/.local/state/andre/backup/2026-12-25T08-30-44")
	r.press("down").shows("Rename a to b", "a to b").hides("LINKS", "BACKUP")
}

func TestHistoryDays(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	now := r.clock
	older := dayAt(now, 5)
	r.be.history = func() ([]app.Activity, int, error) {
		return []app.Activity{
			change("0a1b2c01", "command", "sync", "Sync", dayAt(now, 0)),
			change("0a1b2c02", "tui", "rename", "Rename a to b", dayAt(now, 1)),
			change("0a1b2c03", "tui", "rename", "Rename c to d", older),
		}, 0, nil
	}
	text := r.press("h").text()
	today, yesterday, day := strings.Index(text, "TODAY"), strings.Index(text, "YESTERDAY"), strings.Index(text, older.Format(histDate))
	if today < 0 || yesterday < today || day < yesterday {
		t.Errorf("the days are not TODAY, YESTERDAY, then the date in that order:\n%s", text)
	}
}

func TestHistoryEmpty(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	r.be.history = func() ([]app.Activity, int, error) { return nil, 0, nil }
	r.press("h").shows("HISTORY 0", "Nothing yet.", "listed here.", "Nothing is selected.")
	r.press("tab").shows("Nothing is selected.").hides("LINKS")
}

func TestHistoryUnreadableLines(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	r.be.history = func() ([]app.Activity, int, error) { return nil, 2, nil }
	r.press("h").shows("Nothing yet.", "2 lines could not be read")
}

func TestHistoryPartial(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	home := r.be.Paths.Home
	links := change("0a1b2c01", "command", "links", "Stow workbench", dayAt(r.clock, 0))
	links.Partial, links.Steps = true, steps(home, 2)
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{links}, 0, nil }
	r.press("h").shows("2 links, not finished", "Not finished: some of it stayed.")
}

func TestHistoryError(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	sync := change("0a1b2c01", "command", "sync", "Sync", dayAt(r.clock, 0))
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{sync}, 0, nil }
	r.be.fail["read log"] = errTest
	r.press("h").shows("the disk is on fire", "Fix it, then press r to read it again.")
	delete(r.be.fail, "read log")
	r.press("r").shows("HISTORY 1", "Sync").hides("the disk is on fire")
}

func TestHistoryNarrow(t *testing.T) {
	r := newRig(t, "synced", 60, 20).settle()
	long := change("0a1b2c01", "tui", "links", "Rename a-package-with-a-very-long-name-that-goes-on-and-on", dayAt(r.clock, 0))
	long.Steps = steps(r.be.Paths.Home, 2)
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{long}, 0, nil }
	// The title is cut last: the summary and who did it go first.
	r.press("h").shows("…").hides("in the interface", "2 links", "tui")
	r.press("tab").shows("LINKS", "~/.config/app/file01").hides("HISTORY")
	r.press("esc").shows("HISTORY 1").hides("LINKS")
}

func TestHistoryNarrowKeepsWhatFits(t *testing.T) {
	r := newRig(t, "synced", 60, 20).settle()
	stow := change("0a1b2c01", "tui", "links", "Stow", dayAt(r.clock, 0))
	stow.Steps = steps(r.be.Paths.Home, 2)
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{stow}, 0, nil }
	r.press("h").shows("Stow", "tui", "2 links")
}

// The labels of the links are as wide as they have to be, so that a path fits beside them at 80.
func TestHistoryLabelsLeaveRoomForThePaths(t *testing.T) {
	r := newRig(t, "synced", 80, 24).settle()
	stow := change("0a1b2c01", "tui", "links", "Stow", dayAt(r.clock, 0))
	stow.Steps = []app.ActivityStep{{Kind: "link", Target: filepath.Join(r.be.Paths.Home, ".config/ghostty/config")}}
	skill := change("0a1b2c02", "command", "skill", "Install", dayAt(r.clock, 1))
	skill.Files = []string{filepath.Join(r.be.Paths.Home, "SKILL.md")}
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{stow, skill}, 0, nil }
	r.press("h").shows("link  ~/.config/ghostty/config")
	r.press("down").shows("│ ~/SKILL.md")
}

func TestHistoryMouse(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	home, now := r.be.Paths.Home, r.clock
	sync := change("0a1b2c01", "command", "sync", "Sync", now.Add(-time.Minute))
	rename := change("0a1b2c02", "tui", "rename", "Rename a to b", dayAt(now, 1))
	rename.Package, rename.To = "a", "b"
	many := change("0a1b2c03", "tui", "links", "Stow many", dayAt(now, 2))
	many.Steps = steps(home, 40)
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{sync, rename, many}, 0, nil }
	r.press("h").shows("Sync")
	r.click("Rename a to b").shows("in the interface", "a to b")
	if got := historyOf(r).entries.key; got != "hist:0a1b2c02" {
		t.Errorf("the click selected %q", got)
	}
	r.click("Stow many").shows("LINKS")
	r.wheel("file20", true).wheel("file20", true).hides("LINKS")
	r.wheel("file20", false).shows("LINKS")
}

func TestHistorySelectionStaysByID(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	now := r.clock
	sync := change("0a1b2c01", "command", "sync", "Sync", now.Add(-time.Minute))
	rename := change("0a1b2c02", "tui", "rename", "Rename a to b", dayAt(now, 1))
	rename.Package, rename.To = "a", "b"
	log := []app.Activity{sync, rename}
	r.be.history = func() ([]app.Activity, int, error) { return log, 0, nil }
	r.press("h", "down").shows("Rename a to b")
	// A new change comes at the top: the selection stays on the one it was on.
	log = append([]app.Activity{change("0a1b2c03", "command", "sync", "Sync again", now)}, log...)
	r.press("r").shows("HISTORY 3", "Rename a to b")
	if x, _ := historyOf(r).selected(); x.ID != "0a1b2c02" {
		t.Errorf("the selection is %q, want the rename", x.ID)
	}
}

func TestHistoryEscGoesBack(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	sync := change("0a1b2c01", "command", "sync", "Sync", dayAt(r.clock, 0))
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{sync}, 0, nil }
	r.press("h").shows("HISTORY 1")
	r.press("tab")
	if !historyOf(r).inDetail {
		t.Fatal("tab does not give the details the focus")
	}
	r.press("esc").shows("HISTORY 1")
	if historyOf(r).inDetail {
		t.Error("esc in the details gives the focus back to the list, and stays")
	}
	r.press("esc").shows("THIS MACHINE").hides("HISTORY 1")
}

func TestHistoryDAndTabToggle(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	sync := change("0a1b2c01", "command", "sync", "Sync", dayAt(r.clock, 0))
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{sync}, 0, nil }
	r.press("h", "d")
	if !historyOf(r).inDetail {
		t.Error("d does not give the details the focus")
	}
	r.press("d")
	if historyOf(r).inDetail {
		t.Error("d does not give the focus back")
	}
}

func TestHistoryControlCharacters(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	bad := change("0a1b2c01", "tui", "links", "bad\x1b[2Jname\xffend", dayAt(r.clock, 0))
	bad.Steps = []app.ActivityStep{{Kind: "link", Target: filepath.Join(r.be.Paths.Home, "bad\x1b[31mfile")}}
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{bad}, 0, nil }
	r.press("h").shows("bad?[2Jname\uFFFDend", "bad?[31mfile")
	if raw := r.m.screenBlock().String(); strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x1b[31mfile") {
		t.Error("a control character of the log reached the screen")
	}
}

func TestHistoryThousandDrawsWhatShows(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	var log []app.Activity
	for i := range 1000 {
		log = append(log, change(fmt.Sprintf("%08x", i+1), "command", "sync", fmt.Sprintf("Change %d", i), dayAt(r.clock, 0)))
	}
	r.be.history = func() ([]app.Activity, int, error) { return log, 0, nil }
	r.press("h", "G").shows("HISTORY 1000", "Change 999")
	h := historyOf(r)
	calls, row := 0, h.row(60)
	h.entries.view(h.s, 60, 10, true, func(i int, selected bool) kit.Row {
		calls++
		return row(i, selected)
	})
	if calls != 10 {
		t.Errorf("the list asked for %d rows to show 10", calls)
	}
}

func TestHistoryUnderTheKeyBar(t *testing.T) {
	newRig(t, "synced", 80, 24).settle().shows("h history")
}

func TestHistoryFillsEverySize(t *testing.T) {
	now := time.Unix(1e9, 0)
	long := change("0a1b2c01", "tui", "links", strings.Repeat("long-title-", 12), dayAt(now, 0))
	long.Steps = steps("/home/someone", 30)
	long.Partial, long.Saved, long.Backup = true, []link.Saved{{Path: "/a/b", Copy: "/c/d"}}, "/c"
	list := []app.Activity{long, change("0a1b2c02", "command", "sync", "Sync", dayAt(now, 1))}
	for _, c := range []struct {
		name string
		log  []app.Activity
		bad  int
		fail bool
		tab  bool // the details have the focus
	}{
		{name: "list", log: list, bad: 1},
		{name: "details", log: list, tab: true},
		{name: "empty", bad: 3},
		{name: "error", fail: true},
	} {
		r := newRig(t, "synced", 80, 24).settle()
		r.be.history = func() ([]app.Activity, int, error) { return c.log, c.bad, nil }
		if c.fail {
			r.be.fail["read log"] = errTest
		}
		r.press("h")
		if c.tab {
			r.press("tab")
		}
		for _, size := range sizes {
			r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			r.full("history, " + c.name)
		}
	}
}

func TestHistoryShowsEachPart(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	home, now := r.be.Paths.Home, r.clock
	move := change("0a1b2c01", "tui", "move", "Move 2 files to git", dayAt(now, 0))
	move.Package, move.To, move.Files = "bash", "git", []string{".bashrc", ".inputrc"}
	profile := change("0a1b2c02", "tui", "save-profile", "Save profile desktop", dayAt(now, 0))
	profile.After = app.Choice{Profile: "workbench", Extras: []string{"btop"}}
	profile.ProfileAfter = &app.ProfileEdit{Name: "desktop", Includes: []string{"base"}, Packages: []string{"bash"}}
	imported := change("0a1b2c03", "tui", "import", "Import 1 file", dayAt(now, 0))
	imported.Package, imported.Files = "bash", []string{".zshrc"}
	trash := change("0a1b2c04", "command", "delete", "Delete nvim", dayAt(now, 0))
	trash.Trash = filepath.Join(home, ".local/state/andre/trash/nvim")
	sync := change("0a1b2c05", "command", "sync", "Sync", dayAt(now, 0))
	sync.Commit = "a1b2c3d4"
	r.be.history = func() ([]app.Activity, int, error) {
		return []app.Activity{move, profile, imported, trash, sync}, 0, nil
	}
	r.press("h").shows("FILES", "from bash to git", "~/.bashrc", "~/.inputrc").hides("PROFILE", "TRASH")
	r.press("down").shows("PROFILE", "profile", "none → workbench", "before", "after", "desktop; includes base; packages bash", "EXTRAS", "extras", "none → btop").hides("FILES")
	r.press("down").shows("FILES", "into bash", "~/.zshrc").hides("PROFILE")
	r.press("down").shows("TRASH", "~/.local/state/andre/trash/nvim").hides("FILES")
	r.press("down").shows("COMMIT", "a1b2c3d4").hides("TRASH")
}

// Undo is the undo that the test asks for; the change is the one of the world.
func (f *fake) Undo(s *app.Snapshot, id string) (*app.Change, error) {
	if err := f.call("undo entry", id); err != nil {
		return nil, err
	}
	return f.App.Undo(s, id)
}

// unstowNvim unstows nvim, so that there is a change to undo, and applies it.
func unstowNvim(r *rig) *rig {
	r.t.Helper()
	r.run(r.m.plan(func(s *app.Snapshot) (*app.Change, error) { return r.be.Unstow(s, false, "nvim") }))
	return r.settle().apply()
}

// undoing opens the undo of the newest change of the log, from the History screen.
func undoing(r *rig) *rig {
	r.t.Helper()
	r.press("h", "enter")
	if !r.m.reviewing() {
		r.t.Fatalf("no review of the undo:\n%s", r.text())
	}
	return r
}

func TestHistoryUndoIsReviewedAndApplied(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	link := filepath.Join(r.w.Home(world.Workbench), ".config/nvim/init.lua")
	unstowNvim(r)
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("the link is still there: %v", err)
	}
	r.press("h").shows("enter: undo", "enter undo")
	h := historyOf(r)
	id := h.items[0].ID
	r.press("enter")
	if !r.m.reviewing() {
		t.Fatalf("enter opened no review:\n%s", r.text())
	}
	if rv := r.m.over.(*review); rv.back != screen(h) {
		t.Fatalf("the review does not go back to History")
	}
	r.apply()
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("the link is not back: %v", err)
	}
	h = historyOf(r)
	if len(h.items) != 2 || h.items[0].Do != "undo" || h.items[0].Undoes != id {
		t.Fatalf("the undo is not on top: %+v", h.items)
	}
	if x, _ := h.selected(); x.ID != id {
		t.Errorf("the cursor is on %q, want the change that was undone", x.ID)
	}
	r.shows("HISTORY 2", "put back", "undone").hides("enter: undo")
	r.press("esc").shows("THIS MACHINE").hides("HISTORY")
}

func TestHistoryUndoRefusedGivesItsReason(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	partial := change("0a1b2c01", "tui", "links", "Stow workbench", dayAt(r.clock, 0))
	partial.Partial, partial.Steps = true, steps(r.be.Paths.Home, 2)
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{partial}, 0, nil }
	const why = "it was not finished, so its facts are not whole"
	r.press("h").shows("cannot undo: it was not").hides("enter: undo", "enter undo")
	r.press("enter")
	if r.m.reviewing() || r.m.msg.text != "cannot undo: "+why+"." {
		t.Errorf("enter gave %q, reviewing %v", r.m.msg.text, r.m.reviewing())
	}
	if historyOf(r).asked != 0 {
		t.Error("a refused undo is planned")
	}
}

func TestHistoryUndoneEntryIsDimmed(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	now := r.clock
	rename := change("0a1b2c01", "tui", "rename", "Rename a to b", dayAt(now, 1))
	rename.Package, rename.To = "a", "b"
	undo := change("0a1b2c02", "tui", "undo", "Undo: Rename a to b", dayAt(now, 0))
	undo.Undoes = rename.ID
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{undo, rename}, 0, nil }
	r.press("h").shows("put back", "undone")
	h := historyOf(r)
	dim := h.s.t.Dim
	for i, row := range h.rows {
		if row.heading != "" {
			continue
		}
		left := h.row(120)(i, false).Left
		if isRename := row.x.ID == rename.ID; isRename != strings.Contains(left, kit.Fg(dim).Render("undone")) {
			t.Errorf("%s: dimmed %v, in %q", row.x.ID, !isRename, ansi.Strip(left))
		}
	}
	r.press("down").shows("cannot undo: it was undone on " + undo.Time.Format("2006-01-02"))
}

func TestHistoryUndoEscChangesNothing(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	link := filepath.Join(r.w.Home(world.Workbench), ".config/nvim/init.lua")
	unstowNvim(r)
	undoing(r)
	r.press("esc").shows("HISTORY 1").hides("Undo")
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("esc changed the home: %v", err)
	}
	if n := strings.Count(r.be.called(), "apply"); n != 1 {
		t.Errorf("applied %d times, want the stow only", n)
	}
}

func TestHistoryUndoSecondEnterWaits(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	id := r.press("h").m.over.(*historyScreen).items[0].ID
	r.send(press("enter"))
	r.send(press("enter"))
	r.settle()
	if !r.m.reviewing() {
		t.Fatalf("no review:\n%s", r.text())
	}
	if got := r.be.called(); strings.Count(got, "undo entry "+id) != 1 {
		t.Errorf("the undo was planned %q times: %s", id, got)
	}
}

func TestHistoryUndoLeftWhilePlanned(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	r.press("h")
	r.send(press("enter"))
	r.send(press("esc"))
	r.settle()
	if r.m.reviewing() || r.m.over != nil {
		t.Errorf("an undo that was left opened a review:\n%s", r.text())
	}
}

func TestHistoryUndoTargetsItsIDWhenTheListChanges(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	h := r.press("h").m.over.(*historyScreen)
	id := h.items[0].ID
	r.send(press("enter"))
	// A change comes on top while the undo is planned, and the list is read again.
	r.be.history = func() ([]app.Activity, int, error) {
		return append([]app.Activity{change("0a1b2c09", "command", "sync", "Sync", r.clock)}, h.items...), 0, nil
	}
	r.press("r")
	if !r.m.reviewing() {
		t.Fatalf("no review:\n%s", r.text())
	}
	if got := r.be.called(); !strings.Contains(got, "undo entry "+id) {
		t.Errorf("the undo asked for another change: %s", got)
	}
	if rv := r.m.over.(*review); rv.back != screen(h) {
		t.Error("the review does not go back to the History screen that asked")
	}
}

func TestHistoryUndoFailureIsShown(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	r.be.fail["undo entry"] = errTest
	r.press("h", "enter").shows(errTest.Error())
	if r.m.reviewing() || historyOf(r).asked != 0 {
		t.Fatalf("a failed undo is still planned:\n%s", r.text())
	}
	delete(r.be.fail, "undo entry")
	r.press("enter")
	if !r.m.reviewing() {
		t.Errorf("the next enter plans the undo again:\n%s", r.text())
	}
}

func TestHistoryUndoOutOfDateIsPlannedAgainFromHistory(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	r.be.apply = func(*app.Change, func(int, int, link.Step)) (link.Report, error) {
		return link.Report{}, link.ErrChanged
	}
	undoing(r)
	r.press("enter").shows("THE PLAN IS OUT OF DATE")
	r.be.apply = nil
	old := r.m.over
	r.press("enter").settle()
	if !r.m.reviewing() || r.m.over == old || r.m.dlg != nil {
		t.Fatalf("plan again does not open the review:\n%s", r.text())
	}
	if rv := r.m.over.(*review); rv.back == nil {
		t.Error("the review that plans again does not go back to History")
	}
	r.press("esc").shows("HISTORY")
}

// A stow that kept the repo's file put the user's file in the backup: the undo puts it back, as a
// replace in the review.
func TestHistoryUndoPutsBackAFileThatStowReplaced(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle()
	ghostty := filepath.Join(r.w.Home(world.Workbench), ".config/ghostty/config")
	before, err := os.ReadFile(ghostty)
	if err != nil {
		t.Fatal(err)
	}
	r.run(r.m.plan(func(s *app.Snapshot) (*app.Change, error) { return r.be.Stow(s, "ghostty") }))
	r.settle().press("r")
	r.apply()
	undoing(r).shows("REPLACE")
	r.apply()
	if fi, err := os.Lstat(ghostty); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("the file is not back: %v", err)
	}
	if got, err := os.ReadFile(ghostty); err != nil || string(got) != string(before) {
		t.Errorf("the file is %q, %v; want the user's", got, err)
	}
}

func TestHistoryUndoReviewFitsNarrow(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {60, 20}} {
		r := newRig(t, "synced", size[0], size[1]).settle()
		r.run(r.m.plan(func(s *app.Snapshot) (*app.Change, error) { return r.be.RenamePackage(s, "nvim", "nvim2") }))
		r.settle().apply()
		undoing(r).shows("IN THE REPO")
		r.full(fmt.Sprintf("undo review at %dx%d", size[0], size[1]))
	}
}

// Another tab during the review of an undo shows that tab, not the History screen over it.
func TestHistoryUndoReviewLeftByATab(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	undoing(r)
	r.press("2").settle()
	if r.m.over != nil {
		t.Errorf("something is over the tab:\n%s", r.text())
	}
}

// The review of an undo says first where a link goes back to.
func TestStepWordsOfAnUndo(t *testing.T) {
	got := stepWords(link.Step{Kind: link.KindReplace, Was: "a link to b/x", Back: "a/x"})
	if got != "back to a/x, was a link to b/x" {
		t.Errorf("%q", got)
	}
}

// When the list cannot be read again, its error is there and nothing can be undone behind it.
func TestHistoryWithAnErrorHasNothingToUndo(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	h := r.press("h").m.over.(*historyScreen)
	r.be.history = func() ([]app.Activity, int, error) { return nil, 0, errTest }
	r.press("r").shows("Fix it, then press r")
	if slices.ContainsFunc(h.keys(), func(b bind) bool { return b.key == "enter" }) {
		t.Error("the key bar offers enter")
	}
	r.press("enter")
	if r.m.reviewing() || strings.Contains(r.be.called(), "undo entry") {
		t.Errorf("enter undoes a change that is not on the screen:\n%s", r.text())
	}
	r.be.history = nil
	r.press("r", "enter")
	if !r.m.reviewing() {
		t.Errorf("no undo after the list is back:\n%s", r.text())
	}
}

// A config that is gone for one load drops an undo that is still planned.
func TestHistoryUndoIsDroppedByTheFirstRun(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	unstowNvim(r)
	r.press("h")
	plan := r.m.over.(*historyScreen).undo(r.m.over.(*historyScreen).items[0].ID)
	r.m.accept(&app.Snapshot{}, nil)
	r.m.accept(r.m.snap, nil)
	r.m.over = nil
	r.m.planned(plan().(plannedMsg))
	if r.m.reviewing() {
		t.Error("the review opened though its screen is gone")
	}
}

// A file that was taken out and edited since is a question in the review of the undo.
func TestHistoryUndoAsksAboutAnEditedFile(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	profile := filepath.Join(r.w.Home(world.Workbench), ".profile")
	r.run(r.m.plan(func(s *app.Snapshot) (*app.Change, error) { return r.be.TakeOut(s, "bash", []string{".profile"}) }))
	r.settle().apply()
	if err := os.WriteFile(profile, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	undoing(r).shows("CONFLICT")
	r.press("m")
	r.apply()
	if dest, err := os.Readlink(profile); err != nil || !strings.HasSuffix(dest, "bash/.profile") {
		t.Fatalf("no link again: %q, %v", dest, err)
	}
	if got, err := os.ReadFile(profile); err != nil || string(got) != "edited\n" {
		t.Errorf("the package has %q, %v; want the edited file", got, err)
	}
}

// An undo that was not finished does not mark its change as undone.
func TestHistoryPartialUndoIsNotUndone(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	first, half := change("0a1b2c01", "command", "links", "Stow bash", r.clock), change("0a1b2c02", "command", "undo", "Undo: Stow bash", r.clock)
	half.Undoes, half.Partial = first.ID, true
	r.be.history = func() ([]app.Activity, int, error) { return []app.Activity{half, first}, 0, nil }
	if h := r.press("h").m.over.(*historyScreen); h.undone[first.ID] {
		t.Error("a partial undo counts")
	}
}
