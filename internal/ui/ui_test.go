package ui

import (
	"context"
	"errors"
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
	"andre/internal/machine"
	"andre/internal/ui/kit"
)

// fake is a Backend on a mocked world that notes the calls, and can be slow or fail.
type fake struct {
	app.App
	mu      sync.Mutex
	calls   []string
	fail    map[string]error         // by the name of the call
	wait    map[string]chan struct{} // the call ends when it can receive
	load    func() (*app.Snapshot, error)
	history func() ([]app.Activity, int, error)
	apply   func(c *app.Change, onStep func(int, int, link.Step)) (link.Report, error)
	noWatch bool
	changes chan struct{}
}

func (f *fake) call(name string, args ...string) error {
	f.mu.Lock()
	f.calls = append(f.calls, strings.TrimSpace(name+" "+strings.Join(args, " ")))
	err, wait := f.fail[name], f.wait[name]
	f.mu.Unlock()
	if wait != nil {
		<-wait
	}
	return err
}

// called lists the calls so far without the ones that only read.
func (f *fake) called() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if c != "load" && !strings.HasPrefix(c, "read ") {
			out = append(out, c)
		}
	}
	return strings.Join(out, "; ")
}

func (f *fake) loads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == "load" {
			n++
		}
	}
	return n
}

func (f *fake) Load(ctx context.Context) (*app.Snapshot, error) {
	if err := f.call("load"); err != nil {
		return nil, err
	}
	if f.load != nil {
		return f.load()
	}
	return f.App.Load(ctx)
}

func (f *fake) Use(s *app.Snapshot, p string) (*app.Change, error) {
	if err := f.call("use", p); err != nil {
		return nil, err
	}
	return f.App.Use(s, p)
}

func (f *fake) StowAll(s *app.Snapshot) (*app.Change, error) {
	if err := f.call("stowall"); err != nil {
		return nil, err
	}
	return f.App.StowAll(s)
}

func (f *fake) Finish(s *app.Snapshot, p app.Problem) (*app.Change, error) {
	if err := f.call("finish", p.Package, p.Text); err != nil {
		return nil, err
	}
	return f.App.Finish(s, p)
}

func (f *fake) Keep(s *app.Snapshot, p ...string) (*app.Change, error) {
	short := make([]string, len(p))
	for i, x := range p {
		short[i] = f.Paths.Short(x)
	}
	if err := f.call("keep", short...); err != nil {
		return nil, err
	}
	return f.App.Keep(s, p...)
}

func (f *fake) Stow(s *app.Snapshot, p ...string) (*app.Change, error) {
	if err := f.call("stow", p...); err != nil {
		return nil, err
	}
	return f.App.Stow(s, p...)
}

func (f *fake) Unstow(s *app.Snapshot, copyOut bool, p ...string) (*app.Change, error) {
	if err := f.call("unstow", p...); err != nil {
		return nil, err
	}
	return f.App.Unstow(s, copyOut, p...)
}

func (f *fake) Apply(c *app.Change, onStep func(int, int, link.Step)) (link.Report, error) {
	var answers []string
	for _, x := range c.Plan.Conflicts {
		answers = append(answers, x.File.Rel+"="+x.Answer.String())
	}
	if err := f.call("apply", answers...); err != nil {
		return link.Report{}, err
	}
	if f.apply != nil {
		return f.apply(c, onStep)
	}
	return f.App.Apply(c, onStep)
}

func (f *fake) Init(ctx context.Context, o app.InitOptions) (app.InitReport, error) {
	if err := f.call("init", o.Folder, "clone="+o.Clone, "remote="+o.Remote); err != nil {
		return app.InitReport{}, err
	}
	return f.App.Init(ctx, o)
}

func (f *fake) Open(ctx context.Context, folder string) (app.InitReport, error) {
	if err := f.call("open", folder); err != nil {
		return app.InitReport{}, err
	}
	return f.App.Init(ctx, app.InitOptions{Folder: folder})
}

func (f *fake) SetTheme(name string) error {
	if err := f.call("theme", name); err != nil {
		return err
	}
	c, err := machine.Load(f.Paths)
	if err != nil {
		return err
	}
	c.Theme = name
	return machine.Save(f.Paths, c)
}

func (f *fake) Read(path string) (File, error) {
	if err := f.call("read", path); err != nil {
		return File{}, err
	}
	data, err := os.ReadFile(path)
	return File{Text: string(data), Size: int64(len(data)), Time: time.Now()}, err
}

func (f *fake) Short(p string) string { return f.Paths.Short(p) }

func (f *fake) Watch(*app.Snapshot) bool { return !f.noWatch }

func (f *fake) Changes() <-chan struct{} { return f.changes }

// timer is a message that the clock of the test holds back.
type timer struct {
	after time.Duration
	msg   tea.Msg
}

// rig runs a Model without a terminal: commands run beside it, and time stands still.
type rig struct {
	t      *testing.T
	m      Model
	be     *fake
	w      world.World
	msgs   chan tea.Msg
	open   int // commands that have not answered
	timers []timer
	clock  time.Time
	quit   bool
}

func newRig(t *testing.T, scenario string, w, h int, prepare ...func(*fake, world.World)) *rig {
	t.Helper()
	made, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	return rigIn(t, made, world.Workbench, w, h, prepare...)
}

func rigIn(t *testing.T, made world.World, on string, w, h int, prepare ...func(*fake, world.World)) *rig {
	t.Helper()
	env := made.Env(on, "")
	paths, err := machine.FindPaths(func(key string) string {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				return v
			}
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	be := &fake{App: app.App{Paths: paths}, fail: map[string]error{}, wait: map[string]chan struct{}{}}
	be.App.Git.Env = env
	for _, p := range prepare {
		p(be, made)
	}
	r := &rig{t: t, be: be, w: made, msgs: make(chan tea.Msg, 100), clock: time.Unix(1e9, 0)}
	r.m = New(be, Options{Version: "v2.0.0", Machine: on})
	r.m.after = func(d time.Duration, msg tea.Msg) tea.Cmd {
		r.timers = append(r.timers, timer{d, msg})
		return nil
	}
	r.m.now = func() time.Time { return r.clock }
	t.Cleanup(r.m.cancel)
	r.run(r.m.Init())
	r.send(tea.WindowSizeMsg{Width: w, Height: h})
	return r
}

func (r *rig) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	r.open++
	go func() { r.msgs <- cmd() }()
}

func (r *rig) send(msg tea.Msg) {
	_, cmd := r.m.Update(msg)
	r.run(cmd)
}

func (r *rig) take(msg tea.Msg) {
	r.open--
	switch msg := msg.(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			r.run(c)
		}
	case tea.QuitMsg:
		r.quit = true
	default:
		r.send(msg)
	}
}

// until handles messages until ok says so.
func (r *rig) until(what string, ok func() bool) *rig {
	r.t.Helper()
	deadline := time.After(20 * time.Second)
	for !ok() {
		select {
		case msg := <-r.msgs:
			r.take(msg)
		case <-deadline:
			r.t.Fatalf("waited too long for %s:\n%s", what, r.text())
		}
	}
	return r
}

// settle handles messages until no command runs.
func (r *rig) settle() *rig {
	r.t.Helper()
	return r.until("the commands to end", func() bool { return r.open == 0 })
}

// press sends keys and waits for all that follows from each. It types like someone who reads: a
// review was on screen for a while, and no key is held down.
func (r *rig) press(keys ...string) *rig {
	r.t.Helper()
	for _, k := range keys {
		r.fire(calmTime)
		r.m.screenBlock() // the program draws after each message
		r.clock = r.clock.Add(time.Second)
		r.send(press(k))
		r.fire(heldWait)
		r.settle()
	}
	return r
}

// fire lets the time pass for every timer of a kind.
func (r *rig) fire(d time.Duration) int {
	was := r.timers
	r.timers = nil
	n := 0
	for _, x := range was {
		if x.after == d {
			n++
			r.send(x.msg)
		} else {
			r.timers = append(r.timers, x)
		}
	}
	return n
}

func (r *rig) text() string { return ansi.Strip(r.m.screenBlock().String()) }

func (r *rig) shows(parts ...string) *rig {
	r.t.Helper()
	text := r.text()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			r.t.Fatalf("the screen does not show %q:\n%s", p, text)
		}
	}
	return r
}

func (r *rig) hides(parts ...string) *rig {
	r.t.Helper()
	text := r.text()
	for _, p := range parts {
		if strings.Contains(text, p) {
			r.t.Fatalf("the screen shows %q:\n%s", p, text)
		}
	}
	return r
}

// click clicks the last place on screen that shows text: buttons are under what they are about.
func (r *rig) click(text string) *rig {
	r.t.Helper()
	r.fire(calmTime)
	x, y := r.find(text)
	return r.clickAt(x, y)
}

func (r *rig) clickAt(x, y int) *rig {
	r.t.Helper()
	r.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	return r.settle()
}

func (r *rig) find(text string) (x, y int) {
	r.t.Helper()
	lines := strings.Split(r.text(), "\n")
	for y := len(lines) - 1; y >= 0; y-- {
		if i := strings.LastIndex(lines[y], text); i >= 0 {
			return ansi.StringWidth(lines[y][:i]), y
		}
	}
	r.t.Fatalf("nothing on screen says %q:\n%s", text, r.text())
	return 0, 0
}

func (r *rig) wheel(text string, down bool) *rig {
	r.t.Helper()
	x, y := r.find(text)
	b := tea.MouseWheelUp
	if down {
		b = tea.MouseWheelDown
	}
	r.send(tea.MouseWheelMsg{X: x, Y: y, Button: b})
	return r.settle()
}

// full checks that the screen is exactly as large as the terminal, and its buttons.
func (r *rig) full(what string) {
	r.t.Helper()
	b := r.m.screenBlock()
	if len(b.Lines) != r.m.h {
		r.t.Fatalf("%s at %dx%d: %d lines", what, r.m.w, r.m.h, len(b.Lines))
	}
	for i, line := range b.Lines {
		if got := ansi.StringWidth(line); got != r.m.w {
			r.t.Fatalf("%s at %dx%d: line %d is %d wide: %q", what, r.m.w, r.m.h, i, got, ansi.Strip(line))
		}
	}
	r.iconsOnButtons(what)
	if r.m.w < narrowW || r.m.dlg != nil || r.m.applying != nil {
		return
	}
	// The body reaches both edges, and every cell of them belongs to a panel.
	_, bh := kit.BodySize(r.m.w, r.m.h)
	if r.m.h >= roomyH {
		bh-- // the row under the tabs
	}
	for y := r.m.h - 1 - bh; y < r.m.h-1; y++ {
		line := []rune(ansi.Strip(b.Lines[y]))
		if !strings.ContainsRune("╭│╰", line[0]) || !strings.ContainsRune("╮│╯", line[len(line)-1]) {
			r.t.Fatalf("%s at %dx%d: row %d has an edge without a panel:\n%s", what, r.m.w, r.m.h, y, r.text())
		}
	}
}

var errTest = errors.New("the disk is on fire")
