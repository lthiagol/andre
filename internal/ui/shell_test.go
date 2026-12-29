package ui

import (
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/ui/kit"
)

var sizes = [][2]int{{40, 12}, {60, 20}, {80, 24}, {120, 40}, {200, 50}, {320, 85}}

func TestEveryScreenFillsEverySize(t *testing.T) {
	show := func(keys ...string) func(*rig) { return func(r *rig) { r.press(keys...) } }
	screens := []struct {
		name string
		open func(*rig)
	}{
		{"machine", show()},
		{"the packages panel", show("tab")},
		{"detail", show("enter")},
		{"packages", show("2")},
		{"profiles", show("3")},
		{"history", show("h")},
		{"files", show("4")},
		{"help", show("?")},
		{"themes", show("t")},
		{"profile dialog", show("p")},
		{"stow all", show("s")},
		{"stow all, the diff", show("s", "tab")},
		{"another profile", func(r *rig) {
			r.send(func() tea.Msg {
				c, err := r.be.App.Use(r.m.snap, "server")
				return plannedMsg{r.m.planSeq, c, err, nil}
			}())
		}},
		{"message", func(r *rig) { r.m.say(strings.Repeat("Linked 12 files. ", 20)); r.send(nil) }},
		{"error", func(r *rig) { r.m.fail(errTest); r.send(nil) }},
		{"running", func(r *rig) {
			r.m.applying = &progress{title: "Use server", done: 1, total: 3, step: link.Step{Target: strings.Repeat("/long", 90)}}
			r.m.quitting = true
			r.send(nil)
		}},
		{"failure", func(r *rig) {
			r.m.dlg = newFailure(r.m.shell, appliedMsg{err: errTest, rep: link.Report{Backup: "/b", Done: make([]link.Step, 30)}})
			r.send(nil)
		}},
		{"load error", func(r *rig) { r.m.loadErr = errTest; r.send(nil) }},
		{"first load", func(r *rig) { r.m.snap = nil; r.send(nil) }},
	}
	for _, sc := range world.Scenarios {
		made, err := world.Build(filepath.Join(t.TempDir(), sc.Name), sc.Name)
		if err != nil {
			t.Fatal(err)
		}
		for _, on := range world.Machines {
			if sc.Name == "empty" && on == world.Workbench {
				continue // the first run has its own test
			}
			for _, s := range screens {
				r := rigIn(t, made, on, 80, 24).settle()
				s.open(r)
				for _, size := range sizes {
					r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					r.full(sc.Name + " on " + on + ", " + s.name)
				}
			}
		}
	}
	r := newRig(t, "empty", 80, 24).settle()
	for range startWays {
		for _, size := range sizes {
			r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			r.full("first run")
		}
		r.press("down")
	}
	r.send(tea.WindowSizeMsg{Width: 30, Height: 5})
	r.full("too small")
	r.shows("too small")
}

// iconsOnButtons checks that each button that is drawn whole has its icon before its word.
func (r *rig) iconsOnButtons(what string) {
	r.t.Helper()
	b := r.m.screenBlock()
	if r.m.msg.text != "" {
		return // it may cover a part of one
	}
	for _, hit := range b.Hits {
		if hit.Z != kit.ButtonZ || !strings.HasPrefix(hit.ID, "key:") || hit.Y == len(b.Lines)-1 {
			continue
		}
		text := ansi.Strip(ansi.Cut(b.Lines[hit.Y], hit.X, hit.X+hit.W))
		words := strings.Fields(strings.TrimPrefix(strings.TrimSpace(text), r.m.icons.Selected+" ")) // the marker of a choice
		if len(words) < 2 || len([]rune(words[0])) != 1 {
			r.t.Errorf("%s at %dx%d: the button %q has no icon", what, r.m.w, r.m.h, text)
		}
	}
}

// TestActionsAreTheSameEverywhere: delete is red, and no button is made without the table.
func TestActionsAreTheSameEverywhere(t *testing.T) {
	colour := func(r *rig, id string) string {
		b := r.m.screenBlock()
		for _, hit := range b.Hits {
			if hit.ID == id && hit.Y < len(b.Lines)-1 {
				raw := ansi.Cut(b.Lines[hit.Y], hit.X, hit.X+hit.W)
				return fmt.Sprint(strings.Contains(raw, "48;2;"+rgb(r.m.t.Danger)))
			}
		}
		return "no button " + id
	}
	for _, c := range []struct {
		name string
		open func() *rig
		id   string
	}{
		{"Packages", func() *rig { r, _ := onPackage(t, "synced", "nvim", 120, 40); return r }, "key:D"},
		{"its question", func() *rig { r, _ := onPackage(t, "synced", "nvim", 120, 40); return r.press("D") }, "key:d"},
		{"Profiles", func() *rig { r, _ := profilesRig(t, "synced", 120, 40); return r }, "key:D"},
		{"its question", func() *rig { r, _ := profilesRig(t, "synced", 120, 40); return r.press("end", "D") }, "key:d"},
	} {
		if got := colour(c.open(), c.id); got != "true" {
			t.Errorf("Delete on %s is red: %s", c.name, got)
		}
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if name != "actions.go" && !strings.HasSuffix(name, "_test.go") && strings.Contains(string(data), "kit.Button{ID") {
			t.Errorf("%s makes a button of its own", name)
		}
	}
}

func rgb(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("%d;%d;%d", r>>8, g>>8, b>>8)
}

// TestAButtonIsItsKey: a key, its entry in the key bar and its button end in the same screen and
// the same calls.
func TestAButtonIsItsKey(t *testing.T) {
	for _, c := range []struct {
		scenario string
		before   []string
		key      string
		clicks   []string // texts to click instead of the key
		calls    string
		shows    string
	}{
		{"conflict", nil, "s", []string{"Stow all", "s stow all"}, "stowall", "STOW WORKBENCH"},
		{"conflict", nil, "p", []string{"Choose profile", "p profile"}, "", "PROFILE OF WORKBENCH"},
		{"conflict", nil, "enter", []string{" Resolve  ", "enter resolve"}, "stow ghostty", "STOW GHOSTTY"},
		{"conflict", nil, "t", []string{"t theme"}, "", "THEME"},
		{"conflict", nil, "?", []string{"? help"}, "", "KEYS  Machine"},
		{"conflict", nil, "2", []string{"Packages"}, "", "PACKAGES 10"},
		{"links", nil, "u", []string{"u unlink"}, "stowall", "leads to nothing"},
		{"conflict", []string{"s"}, "r", []string{"Keep repo", "r keep repo"}, "stowall", "1 conflict answered"},
		{"conflict", []string{"s"}, "m", []string{"Keep mine", "m keep mine"}, "stowall", "1 conflict answered"},
		{"conflict", []string{"s"}, "x", []string{" Skip  ", "x skip"}, "stowall", "1 conflict answered"},
		{"conflict", []string{"s"}, "esc", []string{" Cancel  ", "esc cancel"}, "stowall", "THIS MACHINE"},
		{"conflict", []string{"s", "r"}, "enter", []string{" Apply  ", "enter apply"}, "stowall; apply .config/ghostty/config=keep repo", "Linked 3 files."},
		{"conflict", []string{"?"}, "esc", []string{"Close"}, "", "THIS MACHINE"},
		{"synced", []string{"p", "down", "down"}, "enter", []string{" Use here  "}, "use server", "USE SERVER"},
		{"synced", []string{"t", "home"}, "enter", []string{" Use  "}, "theme default", "THIS MACHINE"},
	} {
		byKey := newRig(t, c.scenario, 120, 40).settle().press(c.before...).press(c.key).shows(c.shows)
		if got := byKey.be.called(); got != c.calls {
			t.Errorf("%s: %q called %q, want %q", c.scenario, c.key, got, c.calls)
		}
		for _, text := range c.clicks {
			r := newRig(t, c.scenario, 120, 40).settle().press(c.before...).click(text).shows(c.shows)
			if got := r.be.called(); got != c.calls {
				t.Errorf("%s: a click on %q called %q, want %q", c.scenario, text, got, c.calls)
			}
		}
	}
}

func TestTabs(t *testing.T) {
	r := newRig(t, "synced", 120, 40).settle()
	for _, c := range []struct {
		key string
		tab int
	}{{"right", 1}, {"right", 2}, {"left", 1}, {"4", 3}, {"right", 3}, {"1", 0}, {"left", 3}, {"1", 0}, {"tab", 0}, {"shift+tab", 0}, {"3", 2}, {"tab", 2}, {"right", 3}, {"esc", 3}} {
		// On Machine and Profiles, tab is for their panels, and Files opens folders with the arrows.
		if r.press(c.key); r.m.tab != c.tab {
			t.Fatalf("after %q: tab %d, want %d", c.key, r.m.tab, c.tab)
		}
	}
	if r.quit {
		t.Error("esc quit")
	}
	for _, key := range []string{"q", "ctrl+c"} {
		r := newRig(t, "synced", 80, 24).settle().press("?").press(key)
		if !r.quit {
			t.Errorf("%s does not quit", key)
		}
	}
}

func snapshots(t *testing.T, r *rig) (inSync, conflict *app.Snapshot) {
	t.Helper()
	conflict = r.m.snap
	inSync = &app.Snapshot{SetUp: true, InSync: true, Config: conflict.Config, Repo: conflict.Repo, Packages: conflict.Packages, Profiles: conflict.Profiles}
	return inSync, conflict
}

func TestLoads(t *testing.T) {
	r := newRig(t, "conflict", 100, 30).settle().shows("3 to fix")
	good, old := snapshots(t, r)
	gate := make(chan struct{})
	r.be.wait["load"] = gate
	letTwoLoad := func() { go func() { gate <- struct{}{}; gate <- struct{}{} }() }

	// Asked three times during a load: one more load after it.
	r.send(press("r"))
	for range 3 {
		r.send(press("r"))
	}
	next := old
	r.be.load = func() (*app.Snapshot, error) { return next, nil }
	letTwoLoad()
	r.settle()
	if n := r.be.loads(); n != 3 {
		t.Errorf("%d loads, want 3", n)
	}

	// A load that began before a change of ours is not shown.
	r.send(press("r"))
	r.m.outdate()
	r.send(loadedMsg{seq: r.m.seq, snap: good})
	r.shows("3 to fix")
	// And a result with an old number neither.
	r.send(loadedMsg{seq: r.m.seq - 1, snap: good})
	r.shows("3 to fix")
	next = good
	letTwoLoad()
	r.until("the new one", func() bool { return r.m.snap == good }).shows("in sync")
}

func TestSpinnerOnlyWhenSlow(t *testing.T) {
	gate := make(chan struct{})
	r := newRig(t, "synced", 100, 30, func(f *fake, _ world.World) { f.wait["load"] = gate })
	r.hides("loading").shows("Reading this machine")
	if r.fire(slowAfter) != 1 {
		t.Fatal("no timer for a slow load")
	}
	r.shows("loading")
	was := r.text()
	r.fire(spinEvery)
	if r.text() == was {
		t.Error("the spinner stands still")
	}
	close(gate)
	r.settle().shows("in sync").hides("loading")
	r.fire(spinEvery)
	if n := r.fire(spinEvery); n != 0 {
		t.Error("the spinner goes on after the load")
	}
	// The timer of a load that was quick shows nothing.
	r.press("r")
	r.fire(slowAfter)
	r.hides("loading")
}

func TestLoadError(t *testing.T) {
	r := newRig(t, "synced", 100, 30, func(f *fake, _ world.World) { f.fail["load"] = errTest })
	r.settle().shows("CANNOT READ THIS MACHINE", errTest.Error(), "cannot read").press("s", "enter", "p")
	if got := r.be.called(); got != "" {
		t.Errorf("called %q without a snapshot", got)
	}
	// It looks again by itself.
	delete(r.be.fail, "load")
	r.fire(pollEvery)
	r.settle().shows("in sync")
}

func TestLiveReload(t *testing.T) {
	r := newRig(t, "synced", 100, 30, func(f *fake, _ world.World) { f.changes = make(chan struct{}, 1) })
	loaded := func(n int) func() bool { return func() bool { return !r.m.loading && r.be.loads() == n } }
	r.until("the first load", loaded(1))
	change := func() {
		r.be.changes <- struct{}{}
		r.until("the change", func() bool { return len(r.be.changes) == 0 && r.m.settling })
	}
	change()
	r.be.changes <- struct{}{} // comes with the first one
	r.until("the second change", func() bool { return len(r.be.changes) == 0 })
	if n := r.fire(settleTime); n != 1 || r.be.loads() > 2 {
		t.Fatalf("%d timers, %d loads; want 1 and 2", n, r.be.loads())
	}
	r.until("the second load", loaded(2))

	// Not while a review is open; once after it.
	r.send(press("s"))
	r.until("the review", r.m.reviewing)
	change()
	r.fire(settleTime)
	change()
	r.fire(settleTime)
	if n := r.be.loads(); n != 2 || r.m.loading {
		t.Fatalf("%d loads with a review open", n)
	}
	r.send(press("esc"))
	r.until("the third load", loaded(3))
	if r.m.again || r.m.held {
		t.Error("another load is waiting")
	}
}

func TestPollsWhenItCannotWatch(t *testing.T) {
	r := newRig(t, "synced", 100, 30, func(f *fake, _ world.World) { f.noWatch = true }).settle()
	for i := range 3 {
		if n := r.fire(pollEvery); n != 1 {
			t.Fatalf("round %d: %d timers, want 1", i, n)
		}
		r.settle()
	}
	if n := r.be.loads(); n != 4 {
		t.Errorf("%d loads, want 4", n)
	}
	r = newRig(t, "synced", 100, 30).settle()
	if r.fire(pollEvery) != 0 {
		t.Error("it polls and watches")
	}
}

// TestOnePollTimer: the config goes and comes back before the old timer has run.
func TestOnePollTimer(t *testing.T) {
	r := newRig(t, "synced", 100, 30, func(f *fake, _ world.World) { f.noWatch = true }).settle()
	there := r.m.snap
	r.m.accept(&app.Snapshot{}, nil)
	r.run(r.m.accept(there, nil))
	r.settle()
	if n := r.fire(pollEvery); n != 2 {
		t.Fatalf("%d timers, want the old one and the new one", n)
	}
	r.settle()
	if n := r.fire(pollEvery); n != 1 {
		t.Errorf("%d timers go on, want 1", n)
	}
}

func TestThemes(t *testing.T) {
	r := newRig(t, "synced", 100, 30).settle().press("t")
	saved := r.m.t.Name
	r.press("home", "down").shows("dracula")
	if r.m.t.Name != "dracula" {
		t.Fatalf("the preview is %s", r.m.t.Name)
	}
	r.press("r") // not a key of the dialog
	if r.press("esc"); r.m.t.Name != saved || r.be.called() != "" {
		t.Errorf("after esc: %s, called %q", r.m.t.Name, r.be.called())
	}
	r.press("t", "home", "down", "enter", "r")
	if r.m.t.Name != "dracula" || r.be.called() != "theme dracula" || r.m.snap.Config.Theme != "dracula" {
		t.Errorf("after enter: %s, called %q, config %q", r.m.t.Name, r.be.called(), r.m.snap.Config.Theme)
	}
	r.be.fail["theme"] = errTest
	r.press("t", "home", "enter").shows(errTest.Error())
	if r.m.t.Name != "dracula" {
		t.Errorf("a theme that is not saved stays: %s", r.m.t.Name)
	}
}

func TestMessages(t *testing.T) {
	r := newRig(t, "synced", 100, 30).settle()
	r.run(r.m.say("Linked 12 files."))
	r.send(nil)
	r.shows("Linked 12 files.")
	r.run(r.m.say("Linked 1 file."))
	r.send(goneMsg{1}) // the timer of the first
	r.shows("Linked 1 file.")
	r.fire(messageStays)
	r.hides("Linked")

	r.be.fail["stowall"] = errTest
	r.press("s").shows(errTest.Error())
	r.send(goneMsg{r.m.msg.n})
	r.shows(errTest.Error())
	r.press("down").hides(errTest.Error())
	r.press("s").click(errTest.Error()).hides(errTest.Error())
}

func TestHelpHasTheScreensKeys(t *testing.T) {
	r := newRig(t, "conflict", 100, 40).settle().press("?")
	r.shows("bring this machine in line", "choose a theme", "andre v2.0.0").press("?")
	r.press("s", "?").shows("KEYS  Review", "keep mine: your file goes into the package").hides("bring this machine in line")
	// On a small screen it scrolls.
	r = newRig(t, "conflict", 60, 14).settle().press("?").hides("andre v2.0.0")
	r.press("end").shows("andre v2.0.0")
}

func TestQuitWaitsForThePlan(t *testing.T) {
	end := make(chan struct{})
	r := newRig(t, "conflict", 100, 30, func(f *fake, _ world.World) {
		f.apply = func(c *app.Change, onStep func(int, int, link.Step)) (link.Report, error) {
			onStep(1, 3, link.Step{Target: filepath.Join(f.Paths.Home, ".gitconfig")})
			<-end
			return link.Report{}, errTest
		}
	}).settle().press("s", "R")
	r.fire(calmTime)
	r.send(press("enter"))
	r.fire(heldWait)
	r.until("the step", func() bool { return r.m.applying != nil && r.m.applying.done == 1 }).shows("1 of 3", "~/.gitconfig")
	for _, key := range []string{"q", "esc", "enter", "2", "r"} {
		r.send(press(key))
	}
	if r.m.applying == nil || r.quit || r.m.tab != 0 || r.m.dlg != nil {
		t.Fatal("a key did something while the plan runs")
	}
	r.send(press("ctrl+c"))
	r.shows("quits when this is done")

	closed := make(chan struct{})
	go func() { r.m.work.close(); close(closed) }()
	select {
	case <-closed:
		t.Fatal("the program does not wait for the plan")
	case <-time.After(20 * time.Millisecond):
	}
	close(end)
	<-closed
	r.until("the end", func() bool { return r.quit })
	if r.m.exitErr != errTest {
		t.Errorf("the error is lost: %v", r.m.exitErr)
	}
	if r.m.work.do(func() { t.Error("work began after the end") }) {
		t.Error("the gate is open")
	}
}

func TestWithoutColour(t *testing.T) {
	r := newRig(t, "conflict", 120, 40).settle()
	r.m.o.NoColor = true
	r.press("s").shows("[Machine]", "[Keep repo]", "(Apply waits for 1 answer)")
	if r.m.View().BackgroundColor != nil {
		t.Error("it sets a background colour")
	}
}

func TestFirstRunNew(t *testing.T) {
	r := newRig(t, "empty", 100, 30).settle().shows("WELCOME TO A.N.D.R.E.", "~/dotfiles").hides("Profiles")
	r.press("2", "right") // no tabs yet
	r.press("t", "home", "enter")
	r.press("tab", "tab")
	r.send(tea.PasteMsg{Content: r.w.Remote()})
	r.press("q", "backspace")
	r.press("enter").shows("New repo in ~/dotfiles", "This machine uses its profile base. Press 4", "in sync", "No packages yet: press 4 to bring your files in.")
	if got, want := r.be.called(), "init ~/dotfiles clone= remote="+r.w.Remote()+"; theme default"; got != want {
		t.Errorf("called %q\nwant   %q", got, want)
	}
	if r.m.snap.Config.Theme != "default" || r.m.t.Name != "default" {
		t.Errorf("the theme is %q", r.m.snap.Config.Theme)
	}
	if r.m.snap.Config.Profile != "base" {
		t.Errorf("the profile is %q", r.m.snap.Config.Profile)
	}
}

func TestFirstRunClone(t *testing.T) {
	r := newRig(t, "empty", 100, 30).settle().click("Clone  ").shows("git@host")
	r.press("enter").shows("type the URL of your repo first")
	r.send(tea.PasteMsg{Content: r.w.Dir + "/nope.git"})
	r.press("enter").shows("/nope.git", "WELCOME", "does not")
	for range "nope.git" {
		r.press("backspace")
	}
	r.send(tea.PasteMsg{Content: "remote.git"})
	r.press("enter").shows("PROFILE OF WORKBENCH", "Cloned into ~/dotfiles")
	r.press("enter").shows("USE WORKBENCH", "3 files become links")
	r.press("enter").shows("in sync", "Backup: ~/.local/state/andre/backup/")
}

func TestFirstRunStops(t *testing.T) {
	gate := make(chan struct{})
	r := newRig(t, "empty", 100, 30, func(f *fake, _ world.World) { f.wait["init"] = gate }).settle()
	r.send(press("enter"))
	r.shows("Making the repo…")
	r.send(press("enter")) // once is enough
	r.send(press("esc"))
	close(gate)
	r.settle().shows("stopped: this machine is not set up", "WELCOME")
	if got := r.be.called(); got != "init ~/dotfiles clone= remote=" {
		t.Errorf("called %q", got)
	}
	if _, err := os.Stat(r.w.Repo(world.Workbench)); err == nil {
		t.Error("the repo was made")
	}
}

func TestFirstRunMouse(t *testing.T) {
	r := newRig(t, "empty", 100, 30).settle()
	r.click("New repo").click("New repo") // the second click goes to the fields
	if f := r.m.over.(*firstRun); f.field != 1 || r.be.called() != "" {
		t.Errorf("field %d, called %q", f.field, r.be.called())
	}
	r.click("remote  ")
	if f := r.m.over.(*firstRun); f.field != 2 {
		t.Errorf("field %d, want 2", f.field)
	}
	r.press("esc", "q")
	if !r.quit {
		t.Error("q does not quit from the choices")
	}
}

// output is what a program wrote, for reading while it runs.
type output struct {
	mu   sync.Mutex
	text strings.Builder
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

func TestAPanicGivesTheTerminalBack(t *testing.T) {
	const enter, leave = "\x1b[?1049h", "\x1b[?1049l"
	var out output
	be := &fake{load: func() (*app.Snapshot, error) {
		for end := time.Now().Add(20 * time.Second); !strings.Contains(out.String(), enter) && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		panic("for the test")
	}}
	in, stop := io.Pipe()
	defer stop.Close()
	err := Run(be, Options{}, tea.WithInput(in), tea.WithOutput(&out), tea.WithWindowSize(80, 24), tea.WithEnvironment([]string{"TERM=xterm-256color"}))
	if !errors.Is(err, tea.ErrProgramPanic) {
		t.Errorf("the error is %v", err)
	}
	if text := out.String(); strings.LastIndex(text, leave) < strings.LastIndex(text, enter) || !strings.Contains(text, enter) {
		t.Errorf("the alternate screen stays: %q", text)
	}
}
