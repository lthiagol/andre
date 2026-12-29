package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/git"
	"andre/internal/link"
	"andre/internal/machine"
)

func TestAReviewThatNobodyReadIsNotApplied(t *testing.T) {
	enter := press("enter") // as most terminals send a repeat: nothing says that it is one
	r := newRig(t, "links", 120, 40).settle()
	// after sends an enter some time after the one before.
	after := func(d time.Duration, k tea.KeyPressMsg) {
		r.clock = r.clock.Add(d)
		r.send(k)
	}
	r.send(press("s"))
	r.settle().shows("STOW WORKBENCH")
	after(0, enter)
	for range 30 { // held down, from before the wait until long after it
		after(33*time.Millisecond, enter)
		r.fire(calmTime)
	}
	if n := r.fire(heldWait); n != 0 {
		t.Errorf("%d enters of a held key wait to apply", n)
	}
	// The repeats can also begin after the wait: the first one is known by the second.
	after(time.Second, enter)
	after(33*time.Millisecond, enter)
	if n := r.fire(heldWait); n != 1 {
		t.Errorf("%d enters waited, want the first one only", n)
	}
	r.settle().shows("STOW WORKBENCH")
	// Another key in that time takes the enter back.
	after(time.Second, enter)
	r.send(press("down"))
	r.fire(heldWait)
	r.settle().shows("STOW WORKBENCH")
	r.click(" Cancel  ").shows("THIS MACHINE")
	if got := r.be.called(); got != "stowall" {
		t.Fatalf("called %q", got)
	}

	// Read, then enter: that applies. A repeat that says so never does.
	r.press("s").fire(calmTime)
	after(time.Second, tea.KeyPressMsg{Code: tea.KeyEnter, IsRepeat: true})
	r.fire(heldWait)
	r.settle().shows("STOW WORKBENCH")
	r.send(tea.KeyReleaseMsg(enter))
	after(time.Second, enter)
	r.fire(heldWait)
	r.settle().shows("in sync")
	if got := r.be.called(); got != "stowall; stowall; apply" {
		t.Errorf("called %q", got)
	}
	if !r.m.View().KeyboardEnhancements.ReportEventTypes {
		t.Error("it does not ask the terminal to report repeats")
	}
}

// TestAnEarlyEnterCostsNothing: pressing every 500 ms applies at the first press after the wait,
// and until then the screen shows that Apply is off.
func TestAnEarlyEnterCostsNothing(t *testing.T) {
	r := newRig(t, "links", 120, 40).settle()
	r.send(press("s"))
	r.settle().shows("STOW WORKBENCH", "enter apply")
	apply := func() (button, bar bool) {
		for _, hit := range r.m.screenBlock().Hits {
			button = button || hit.ID == "key:enter" && hit.Y < r.m.h-1
		}
		for _, b := range r.m.binds() {
			bar = bar || b.key == "enter" && !b.off
		}
		return button, bar
	}
	if button, bar := apply(); button || bar {
		t.Errorf("before the wait is over the button is on: %v, the bar: %v", button, bar)
	}
	r.send(press("enter"))
	r.fire(heldWait)
	x, y := r.find("enter apply")
	r.clickAt(x, y).shows("STOW WORKBENCH")
	if n := r.fire(calmTime); n != 1 {
		t.Errorf("%d waits, want the one that began with the review", n)
	}
	if button, bar := apply(); !button || !bar {
		t.Errorf("after it the button is on: %v, the bar: %v", button, bar)
	}
	r.clock = r.clock.Add(500 * time.Millisecond)
	r.send(press("enter"))
	r.fire(heldWait)
	r.settle().shows("in sync")
	if got := r.be.called(); got != "stowall; apply" {
		t.Errorf("called %q", got)
	}

	// ctrl+c in the short wait for a second enter: nothing begins any more.
	r = newRig(t, "links", 120, 40).settle().press("s")
	r.fire(calmTime)
	r.send(press("enter"))
	r.send(press("ctrl+c"))
	r.fire(heldWait)
	if r.settle(); r.be.called() != "stowall" || !r.quit {
		t.Errorf("after ctrl+c: called %q, quit %v", r.be.called(), r.quit)
	}
}

func TestANewPlanForgetsPlanAgain(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle().press("enter", "r")
	r.be.fail["apply"] = fmt.Errorf("x: %w (nothing was changed)", link.ErrChanged)
	r.press("enter").shows("THE PLAN IS OUT OF DATE")
	gate := make(chan struct{})
	r.be.wait["load"] = gate
	r.send(press("enter")) // Plan again: a load runs first
	r.send(press("s"))
	r.until("the review", r.m.reviewing).shows("STOW WORKBENCH")
	close(gate)
	r.settle().press("esc").shows("THIS MACHINE")
	if got := strings.Count(r.be.called(), "stow ghostty"); got != 1 || r.m.over != nil {
		t.Errorf("the old plan came back: called %q", r.be.called())
	}
}

func TestADoubleClickDoesNotApply(t *testing.T) {
	under := 0
	for _, size := range [][2]int{{60, 20}, {80, 24}, {100, 30}, {120, 40}, {200, 50}} {
		r := newRig(t, "links", size[0], size[1]).settle()
		y := size[1] - 1 // the key bar: two screens have different keys at one place
		for x := range size[0] {
			id, ok := r.m.screenBlock().At(x, y)
			if !ok || id != "key:enter" && id != "key:s" {
				continue
			}
			r.clickAt(x, y)
			if !r.m.reviewing() { // the narrow detail
				r.press("esc")
				continue
			}
			if id, _ := r.m.screenBlock().At(x, y); id == "key:enter" {
				under++
			}
			if r.clickAt(x, y); strings.Contains(r.be.called(), "apply") {
				t.Fatalf("%v: two clicks at %d applied the plan", size, x)
			}
			if r.m.reviewing() {
				r.press("esc")
			}
		}
	}
	if under == 0 {
		t.Error("Apply was never under the pointer: this tests nothing")
	}

	r := newRig(t, "links", 120, 40).settle().press("s")
	x, y := r.find(" Apply  ")
	r.clickAt(x, y).shows("STOW WORKBENCH")
	r.fire(calmTime)
	r.clickAt(x, y).shows("in sync")
}

func TestTooSmallTakesOnlyQuit(t *testing.T) {
	r := newRig(t, "links", 39, 30).settle().shows("too small").press("s", "enter", "p", "t", "2", "y")
	r.wheel("too small", true)
	if got := r.be.called(); got != "" || r.m.over != nil || r.m.dlg != nil || r.m.tab != 0 {
		t.Fatalf("called %q, tab %d", got, r.m.tab)
	}
	if r.press("q"); !r.quit {
		t.Error("q does not quit")
	}
	r = newRig(t, "links", 39, 30).settle().press("ctrl+c")
	if !r.quit {
		t.Error("ctrl+c does not quit")
	}

	// With an edit q must not drop it, and there is no room for the question.
	r, p := profilesRig(t, "synced", 120, 40)
	r.on(p, "package/tmux").press("space")
	for _, size := range [][2]int{{39, 30}, {20, 6}, {39, 2}, {1, 1}} {
		r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		r.full("too small with an edit")
	}
	r.send(tea.WindowSizeMsg{Width: 39, Height: 30})
	if r.shows("too small", "unsaved changes", "ctrl+c quits").press("q"); r.quit || !p.dirty() || r.m.dlg != nil {
		t.Errorf("q: quit %v, the edit is there %v", r.quit, p.dirty())
	}
	r.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	r.press("z")
	r.send(tea.WindowSizeMsg{Width: 39, Height: 30})
	if r.hides("unsaved").press("q"); !r.quit {
		t.Error("q does not quit without an edit")
	}
}

func TestALatePlanDoesNotTakeTheChoice(t *testing.T) {
	gate := make(chan struct{})
	slow := func(f *fake, _ world.World) { f.wait["stowall"] = gate }
	r := newRig(t, "synced", 120, 40, slow).settle()
	r.send(press("s"))
	r.send(press("p"))
	gate <- struct{}{}
	r.settle().shows("PROFILE OF WORKBENCH").press("end", "enter").shows("USE SERVER")
	if got := r.be.called(); got != "stowall; use server" {
		t.Errorf("called %q", got)
	}
	r.press("esc").shows("THIS MACHINE")

	// A dialog that makes no plan: the review waits for it.
	r.send(press("s"))
	r.send(press("?"))
	gate <- struct{}{}
	r.settle().shows("KEYS  Machine")
	if r.m.reviewing() {
		t.Fatal("a review opened under the help")
	}
	r.press("esc").shows("STOW WORKBENCH")
}

func TestAReviewReadsItsFilesAgain(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle().shows("ghostty · conflict")
	live := filepath.Join(r.w.Home(world.Workbench), ghostty)
	if err := os.WriteFile(live, []byte("precious new work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gate := make(chan struct{})
	r.be.mu.Lock()
	r.be.wait["read"] = gate
	r.be.mu.Unlock()
	f, _ := r.m.tabs[0].(looker).looking()
	old := lookedMsg{lookKey(f), r.m.lookAt(f)}
	r.send(press("enter"))
	r.until("the review", r.m.reviewing).shows("reading…").hides("font-size = 18")
	r.send(old) // an answer from before
	r.shows("reading…")
	close(gate)
	r.settle().shows("here   precious new work").press("r", "enter").shows("Linked 1 file.")
}

func TestTheConfigGoesAwayDuringAReview(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	gate := make(chan struct{})
	r.be.wait["load"] = gate
	r.be.load = func() (*app.Snapshot, error) { return &app.Snapshot{}, nil }
	r.send(press("r"))
	r.send(press("s"))
	r.until("the review", r.m.reviewing)
	gate <- struct{}{}
	r.settle().shows("STOW WORKBENCH")
	close(gate)
	r.press("esc").shows("WELCOME TO A.N.D.R.E.")

	// The same under a dialog and the Sync screen.
	for _, key := range []string{"p", "y"} {
		r = newRig(t, "synced", 120, 40).settle().press(key)
		r.be.load = func() (*app.Snapshot, error) { return &app.Snapshot{}, nil }
		r.run(r.m.reload())
		r.settle().shows("WELCOME TO A.N.D.R.E.")
	}
}

func TestTheErrorOfAnApplyThatNobodySaw(t *testing.T) {
	failing := func(end chan struct{}) func(*fake, world.World) {
		return func(f *fake, _ world.World) {
			f.apply = func(_ *app.Change, onStep func(int, int, link.Step)) (link.Report, error) {
				onStep(1, 3, link.Step{})
				<-end
				return link.Report{}, errTest
			}
		}
	}
	end := make(chan struct{})
	r := newRig(t, "links", 120, 40, failing(end)).settle().press("s")
	r.fire(calmTime)
	r.send(press("enter"))
	r.fire(heldWait)
	r.until("the step", func() bool { return r.m.applying != nil && r.m.applying.done == 1 })
	// A signal ends the event loop: appliedMsg comes to nobody.
	time.AfterFunc(20*time.Millisecond, func() { close(end) })
	if err := r.m.end(); !errors.Is(err, errTest) {
		t.Errorf("the end says %v", err)
	}

	r = newRig(t, "links", 120, 40, failing(end)).settle().press("s", "enter").shows(errTest.Error())
	if err := r.m.end(); err != nil {
		t.Errorf("an error that was on screen comes again: %v", err)
	}
}

func TestTheEndWaitsForALoadToStop(t *testing.T) {
	for _, c := range []struct {
		name  string
		stops time.Duration // after the cancel
		ended bool
	}{{"git that stops", 50 * time.Millisecond, true}, {"git that does not", time.Hour, false}} {
		var ended atomic.Bool
		started, done := make(chan struct{}), make(chan struct{})
		be := &stubborn{fake: &fake{}, load: func(ctx context.Context) {
			close(started)
			<-ctx.Done()
			select {
			case <-time.After(c.stops):
				ended.Store(true)
			case <-done:
			}
		}}
		m := New(be, Options{})
		go m.reload()().(tea.BatchMsg)[0]()
		<-started
		began := time.Now()
		if err := m.end(); err != nil {
			t.Error(err)
		}
		if took := time.Since(began); ended.Load() != c.ended || took > 10*loadEnds {
			t.Errorf("%s: after %v the load has ended: %v, want %v", c.name, took, ended.Load(), c.ended)
		}
		close(done)
	}
}

// stubborn has a load of its own, with the context.
type stubborn struct {
	*fake
	load func(context.Context)
}

func (f *stubborn) Load(ctx context.Context) (*app.Snapshot, error) {
	f.load(ctx)
	return nil, ctx.Err()
}

// config puts another config.yml in place.
func config(t *testing.T, c machine.Config) func(*fake, world.World) {
	return func(f *fake, _ world.World) {
		c.Repo = "~/dotfiles"
		if err := machine.Save(f.Paths, c); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLeftoversWithoutAProfile(t *testing.T) {
	r := newRig(t, "links", 120, 40, config(t, machine.Config{})).settle().shows("NEEDS YOU", "u unlink", "left over", "dead link")
	var over []string
	stale := app.Problem{}
	for _, p := range r.m.snap.Problems {
		switch p.Kind {
		case app.KindLeftover:
			over = append(over, p.Package)
		case app.KindStale:
			stale = p
		}
	}
	r.m.tabs[0].(*machineTab).needs.pick(needKey(stale))
	r.send(nil)
	r.shows("Choose profile", "a machine with a profile removes these").press("enter").shows("PROFILE OF WORKBENCH").press("esc")
	r.press("s").shows("PROFILE OF WORKBENCH").press("esc") // there is nothing to stow yet
	r.press("u").shows("UNSTOW "+strings.ToUpper(over[0]), "REMOVE").press("enter").hides("left over", "u unlink")
	if got := r.be.called(); got != "unstow "+strings.Join(over, " ")+"; apply" {
		t.Errorf("called %q", got)
	}

	// With a profile u brings all in line, as before.
	r = newRig(t, "links", 120, 40).settle().press("u")
	if got := r.be.called(); got != "stowall" {
		t.Errorf("with a profile: called %q", got)
	}
}

func TestProblemsNameNoShellCommands(t *testing.T) {
	shell := regexp.MustCompile(`andre (stow|unstow|use|init)`)
	kinds := map[string]bool{}
	for _, c := range []struct {
		scenario string
		config   machine.Config
		shows    string
	}{
		{"links", machine.Config{}, "linked here, but not in the profile or the extras"},
		{"synced", machine.Config{Profile: "gone"}, "the repo has no profile gone: press p to choose one"},
		{"clash", machine.Config{Profile: "workbench"}, "Take one of the two out"},
		{"clash", machine.Config{Profile: "base", Extras: []string{"starship", "starship-lite"}}, "starship-lite is an extra: unstow it in Packages"},
		{"conflict", machine.Config{Profile: "workbench", Extras: []string{"nope"}}, "not in the repo"},
	} {
		r := newRig(t, c.scenario, 200, 60, config(t, c.config)).settle()
		seen := ""
		for range r.m.snap.Problems {
			seen += r.text()
			r.press("down")
		}
		for _, p := range r.m.snap.Problems {
			kinds[p.Kind] = true
		}
		if bad := shell.FindString(seen); bad != "" {
			t.Errorf("%s: a text says %q", c.scenario, bad)
		}
		if !strings.Contains(seen, c.shows) {
			t.Errorf("%s: no problem says %q:\n%s", c.scenario, c.shows, r.text())
		}
		seen = ""
		r.press("p", "home")
		for range r.m.snap.Profiles {
			seen += r.text()
			r.press("down")
		}
		if bad := shell.FindString(seen); bad != "" {
			t.Errorf("%s: the profiles dialog says %q", c.scenario, bad)
		}
	}
	// A replaced file is a problem of its own, which no scenario has by itself.
	r := newRig(t, "synced", 200, 60, replaced(t, replacement{"btop", btopConf, "theme = 2\n"})).settle()
	if bad := shell.FindString(r.text()); bad != "" {
		t.Errorf("a replaced file: a text says %q", bad)
	}
	for _, p := range r.m.snap.Problems {
		kinds[p.Kind] = true
	}
	for _, k := range []string{app.KindProfile, app.KindClash, app.KindGone, app.KindConflict, app.KindChanged, app.KindMissing, app.KindSame, app.KindLeftover, app.KindStale} {
		if !kinds[k] {
			t.Errorf("no problem of the kind %q was looked at", k)
		}
	}
}

func TestAStoppedRenameOnMachine(t *testing.T) {
	r := newRig(t, "synced", 200, 40).settle()
	snap := *r.m.snap
	snap.Problems = []app.Problem{{Kind: app.KindStopped, Package: "bash", Text: "a rename of bash to shell was stopped: rename bash to shell again"}}
	r.be.load = func() (*app.Snapshot, error) { return &snap, nil }
	r.press("r", "tab").shows("✗ bash  stopped  a rename of bash to shell was stopped ", "Finish goes on from there, after the review").hides("rename bash to shell again")
	// Enter finishes it: the button and the key bar say so, and the plan is the one of that problem.
	r.shows(" Finish  ", "enter finish").press("enter")
	if got, want := r.be.called(), "finish bash a rename of bash to shell was stopped: rename bash to shell again"; got != want {
		t.Errorf("enter called %q, want %q", got, want)
	}
	for _, a := range []action{actMoveTo, actRename} { // it names the buttons
		if !strings.Contains(kindHelp[app.KindStopped], a.word+" on the ") {
			t.Errorf("the help does not name %s", a.word)
		}
	}
}

func TestTheRepoPanelCountsWhatDoesNotFit(t *testing.T) {
	for _, c := range []struct {
		n, h int
		want string // the last row of the files; "" when the box has no room for one, after its sync line
	}{
		{4, 40, "M file2  and 2 more"}, {3, 40, "M file2  and 1 more"}, {9, 40, "M file2  and 7 more"}, {4, 24, ""}, {1, 24, ""},
	} {
		r := newRig(t, "synced", 120, c.h).settle()
		snap := *r.m.snap
		snap.Git.Changes = nil
		for i := range c.n {
			snap.Git.Changes = append(snap.Git.Changes, git.Change{Code: "M", Path: fmt.Sprintf("file%d", i+1)})
		}
		r.be.load = func() (*app.Snapshot, error) { return &snap, nil }
		r.press("r").shows(count(c.n, "file") + " to commit")
		if c.want != "" {
			r.shows(c.want + "   ")
		} else {
			r.hides("M file1")
		}
	}
}

func TestAllFilesAreCounted(t *testing.T) {
	r := newRig(t, "synced", 100, 30, func(_ *fake, w world.World) {
		dir := filepath.Join(w.Repo(world.Workbench), "bash/.many")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 40 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d", i)), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}).settle().press("tab")
	tab := r.m.tabs[0].(*machineTab)
	tab.here.pick("pkg:bash")
	bash, _ := tab.current()
	seen := func(text string) (n int) {
		for _, f := range bash.Files {
			if strings.Contains(text, r.be.Short(f.Target)) {
				n++
			}
		}
		return n
	}
	for _, size := range [][2]int{{100, 30}, {80, 24}, {120, 40}, {60, 20}} {
		r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		if r.text(); size[0] < narrowW {
			r.press("enter")
		}
		text := r.text()
		more := regexp.MustCompile(`and (\d+) more`).FindAllStringSubmatch(text, -1)
		if more == nil {
			t.Fatalf("%v: nothing says that there are more:\n%s", size, text)
		}
		// The last one is of the files: REPO has one too, above it.
		if n, _ := strconv.Atoi(more[len(more)-1][1]); seen(text) == 0 || seen(text)+n != len(bash.Files) {
			t.Errorf("%v: %d files and %d more, want %d in all:\n%s", size, seen(text), n, len(bash.Files), text)
		}
	}
	r.send(tea.WindowSizeMsg{Width: 120, Height: 85})
	if n := seen(r.text()); n != len(bash.Files) {
		t.Errorf("there is room for all %d files, but it shows %d:\n%s", len(bash.Files), n, r.text())
	}
}

func TestTheKeyBarFollowsAResize(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle().shows("enter resolve")
	r.send(tea.WindowSizeMsg{Width: 60, Height: 20})
	r.shows("enter open").hides("enter resolve")
	r.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	r.shows("enter resolve").hides("enter open")
}

func TestARowUnderTheTabsWhenThereIsRoom(t *testing.T) {
	for h, want := range map[int]string{29: "╭", 30: "", 50: ""} {
		r := newRig(t, "synced", 120, h).settle()
		lines := strings.Split(r.text(), "\n")
		if got := strings.TrimSpace(lines[2]); !strings.HasPrefix(got, want) || want == "" && got != "" {
			t.Errorf("%d rows: under the tabs is %q", h, got)
		}
	}
}

func TestLineEnds(t *testing.T) {
	const lines = "font-size = 14\ntheme = nord\n"
	for _, c := range []struct{ here, repo, want string }{
		{"a\nb", "a\nb\n", "only the end of the last line differs"},
		{"a\r\nb\r\n", "a\nb\n", "line ends differ: CRLF here, LF in the repo"},
		{"a\nb\r\n", "a\r\nb\r\n", "line ends differ: mixed here, CRLF in the repo"},
		{"a\nb\r\n", "a\r\nb\n", "line ends differ"},
		{"a\r\n", "a", "only the end of the last line differs"},
		{"a\n", "b\n", ""},
		{"a\n", "a\n", ""},
		{"a", "b\n", ""},
	} {
		if got := endWords(c.here, c.repo); got != c.want {
			t.Errorf("%q and %q: %q, want %q", c.here, c.repo, got, c.want)
		}
	}
	for text, want := range map[string]string{
		strings.TrimSuffix(lines, "\n"):         "only the end of the last line differs",
		strings.ReplaceAll(lines, "\n", "\r\n"): "line ends differ: CRLF here, LF in the repo",
	} {
		r := newRig(t, "conflict", 120, 40, func(_ *fake, w world.World) {
			for path, text := range map[string]string{
				filepath.Join(w.Home(world.Workbench), ghostty):            text,
				filepath.Join(w.Repo(world.Workbench), "ghostty", ghostty): lines,
			} {
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}).settle().press("enter").shows("STOW GHOSTTY", want).hides("no line differs")
		if strings.Contains(r.text(), "here   font-size") {
			t.Errorf("equal lines show as different:\n%s", r.text())
		}
	}
}
