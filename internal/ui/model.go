package ui

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/ui/kit"
)

const (
	slowAfter    = 150 * time.Millisecond // a load that takes longer shows a spinner
	spinEvery    = 100 * time.Millisecond
	messageStays = 6 * time.Second
	settleTime   = 250 * time.Millisecond // after a change on disk, for the ones that come with it
	pollEvery    = 5 * time.Second
	wheelLines   = 3
	loadEnds     = 2 * time.Second // the longest wait at the end for a load to stop its git
)

// Model is the whole TUI as Bubble Tea sees it.
type Model struct{ *shell }

// shell holds what the screens share. Bubble Tea calls it from one goroutine only.
type shell struct {
	be    Backend
	o     Options
	after func(time.Duration, tea.Msg) tea.Cmd // tests swap the clock
	now   func() time.Time

	w, h  int
	theme string // the saved one; a preview only changes t
	t     *kit.Theme
	icons kit.Icons

	snap    *app.Snapshot
	loadErr error
	tabs    []screen
	tab     int
	over    screen // the review or the first run, in place of the tab
	dlg     dialog
	msg     message
	drawn   *kit.Block // what is on screen: clicks are read against it
	clicked string     // what the last click was on, until a key

	seq       int // of the newest load
	validFrom int // a load before this one began before something changed
	loading   bool
	again     bool // load once more after this one
	held      bool // load once the review is closed
	slow      bool // the spinner shows
	frame     int  // of the spinner
	settling  bool
	polling   bool
	polls     int // timers started; only the last one counts

	planSeq  int
	late     *plannedMsg    // came under a dialog: it opens when that closes
	reviews  int            // opened so far
	replan   func() tea.Cmd // makes a plan again with the next snapshot
	choose   bool           // ask for the profile with the next snapshot
	applying *progress
	quitting bool // quit when the plan is done

	looks    map[string]look
	syncSeen map[string]bool // the files that Sync listed last; nil before that

	ctx     context.Context
	cancel  context.CancelFunc
	work    *gate
	loads   *gate
	undos   undos
	exitErr error // a plan that failed when nobody could see it any more
}

// planFn makes a change from a snapshot.
type planFn func(*app.Snapshot) (*app.Change, error)

// message is the result of the last action.
type message struct {
	n    int // of messages so far
	text string
	err  bool // stays until a key
}

// progress is a plan that is running.
type progress struct {
	title       string
	done, total int
	step        link.Step
	stop        func() // stops it and takes back what was done; nil when it cannot be stopped
	stopping    bool
}

func (p *progress) halt() {
	if p.stop != nil && !p.stopping {
		p.stopping = true
		p.stop()
	}
}

// gate lets the program wait for work that must not be cut off when it ends.
type gate struct {
	mu     sync.Mutex
	closed bool
}

// do runs f, or not at all when the program is ending.
func (g *gate) do(f func()) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	f()
	return true
}

func (g *gate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
}

type (
	loadedMsg struct {
		seq  int
		snap *app.Snapshot
		err  error
	}
	slowMsg    struct{ seq int }
	spinMsg    struct{}
	goneMsg    struct{ n int }
	changedMsg struct{}
	settledMsg struct{}
	watchedMsg struct {
		snap *app.Snapshot
		ok   bool
	}
	pollMsg    struct{ n int }
	plannedMsg struct {
		seq    int
		change *app.Change
		err    error
		plan   planFn
	}
	stepMsg struct {
		progress
		more <-chan stepMsg
	}
	appliedMsg struct {
		change *app.Change
		plan   planFn
		rep    link.Report
		err    error
	}
	doneMsg       struct{ change *app.Change } // it was applied
	themeSavedMsg struct{ err error }
	lookedMsg     struct {
		key string
		look
	}
)

// New is the TUI, before its first load.
func New(be Backend, o Options) Model {
	ctx, cancel := context.WithCancel(context.Background())
	s := &shell{
		be: be, o: o, icons: kit.UnicodeIcons, looks: map[string]look{},
		ctx: ctx, cancel: cancel, work: &gate{}, loads: &gate{}, now: time.Now,
		after: func(d time.Duration, msg tea.Msg) tea.Cmd {
			return tea.Tick(d, func(time.Time) tea.Msg { return msg })
		},
	}
	s.useTheme("")
	s.tabs = []screen{
		newMachine(s),
		newPackages(s),
		newProfilesTab(s),
		newFiles(s),
	}
	return Model{s}
}

// Run shows the TUI until the user quits. It returns only when a running plan is finished.
func Run(be Backend, o Options, opts ...tea.ProgramOption) error {
	m := New(be, o)
	p := tea.NewProgram(m, opts...)
	// Bubble Tea leaves SIGHUP alone, and a closed terminal would then cut a plan off halfway.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	var gone atomic.Bool
	go func() {
		select {
		case <-hup:
			gone.Store(true)
			p.Quit()
		case <-m.ctx.Done():
		}
	}()
	_, err := p.Run()
	ended := m.end()
	if errors.Is(err, tea.ErrInterrupted) || gone.Load() { // a terminal that is gone cannot be read
		err = nil
	}
	return errors.Join(err, ended)
}

// end waits for the work that is running, and takes back a change whose review was still open.
func (m Model) end() error {
	m.cancel()
	m.work.close()
	err := errors.Join(m.exitErr, m.undos.rest())
	stopped := make(chan struct{})
	go func() { m.loads.close(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(loadEnds):
	}
	return err
}

func (m Model) Init() tea.Cmd { return tea.Batch(m.reload(), m.listen()) }

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	if late := m.late; late != nil && m.dlg == nil {
		m.late = nil
		cmd = tea.Batch(cmd, m.planned(*late))
	}
	m.drawn = nil
	return m, tea.Batch(cmd, m.lookUp())
}

func (s *shell) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.w, s.h = msg.Width, msg.Height
	case tea.KeyPressMsg:
		s.clicked = ""
		return s.onKey(msg)
	case tea.KeyReleaseMsg: // comes with the repeats that View asks for
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			return s.onClick(msg.X, msg.Y)
		}
	case tea.MouseWheelMsg:
		return s.onWheel(msg)
	case loadedMsg:
		return s.loaded(msg)
	case slowMsg:
		if s.loading && msg.seq == s.seq && !s.slow {
			s.slow = true
			return s.after(spinEvery, spinMsg{})
		}
	case spinMsg:
		if s.slow {
			s.frame++
			return s.after(spinEvery, spinMsg{})
		}
	case goneMsg:
		if msg.n == s.msg.n && !s.msg.err {
			s.msg.text = ""
		}
	case changedMsg:
		if s.settling {
			return s.listen()
		}
		s.settling = true
		return tea.Batch(s.listen(), s.after(settleTime, settledMsg{}))
	case settledMsg:
		s.settling = false
		return s.reload()
	case watchedMsg:
		if msg.snap != s.snap && s.snap != nil && s.snap.SetUp {
			return s.watch(s.snap) // two ran at once, and the older one may have ended last
		}
		if msg.ok {
			s.polling = false
			return nil
		}
		return s.poll()
	case pollMsg:
		if s.polling && msg.n == s.polls {
			return tea.Batch(s.reload(), s.after(pollEvery, msg))
		}
	case plannedMsg:
		return s.planned(msg)
	case stepMsg:
		if s.applying != nil {
			s.applying.done, s.applying.total, s.applying.step = msg.done, msg.total, msg.step
		}
		return nextStep(msg.more)
	case appliedMsg:
		return s.applied(msg)
	case undoneMsg:
		return s.undone(msg)
	case historyMsg: // also when the review of an undo is on screen: the screen goes back to it
		return msg.p.looked(msg)
	case themeSavedMsg:
		if msg.err != nil {
			s.fail(msg.err)
		}
		if s.snap == nil || msg.err != nil {
			return s.reload() // also puts the saved theme back
		}
	case lookedMsg:
		if old, asked := s.looks[msg.key]; asked && msg.gen >= old.gen {
			s.looks[msg.key] = msg.look
		}
	default:
		return s.tell(msg)
	}
	return nil
}

// tell passes a message that is not a key to whoever knows it.
func (s *shell) tell(msg tea.Msg) tea.Cmd {
	if _, ok := msg.(tea.PasteMsg); ok {
		if s.applying != nil || kit.TooSmall(s.w, s.h) {
			return nil
		}
		if s.dlg != nil {
			cmd, _ := s.dlg.update(msg)
			return cmd
		}
		cmd, _ := s.current().update(msg)
		return cmd
	}
	var cmds []tea.Cmd
	if s.over != nil {
		cmd, _ := s.over.update(msg)
		cmds = append(cmds, cmd)
	}
	for _, t := range s.tabs {
		cmd, _ := t.update(msg)
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (s *shell) current() screen {
	if s.over != nil {
		return s.over
	}
	return s.tabs[s.tab]
}

func (s *shell) reviewing() bool { _, ok := s.over.(*review); return ok }

func (s *shell) settingUp() bool { _, ok := s.over.(*firstRun); return ok }

// busy says that a snapshot must wait: what a review or a sync works on may not change under it.
func (s *shell) busy() bool { return s.applying != nil || s.reviewing() || s.syncing() }

// Loading.

// reload reads the machine again: after the load that is running, or after the review or the sync.
func (s *shell) reload() tea.Cmd {
	if s.busy() {
		s.held = true
		return nil
	}
	if s.loading {
		s.again = true
		return nil
	}
	s.loading, s.held = true, false
	s.seq++
	seq := s.seq
	return tea.Batch(func() tea.Msg {
		out := loadedMsg{seq: seq}
		if !s.loads.do(func() { out.snap, out.err = s.be.Load(s.ctx) }) {
			return nil
		}
		return out
	}, s.after(slowAfter, slowMsg{seq}))
}

// outdate makes a load that is running now count for nothing: it began before a change of ours.
func (s *shell) outdate() { s.validFrom = s.seq + 1 }

func (s *shell) loaded(msg loadedMsg) tea.Cmd {
	if !s.loading || msg.seq != s.seq {
		return nil
	}
	s.loading, s.slow = false, false
	var cmds []tea.Cmd
	fresh := msg.seq >= s.validFrom
	switch {
	case fresh && s.busy():
		s.held = true
	case fresh:
		cmds = append(cmds, s.accept(msg.snap, msg.err))
	}
	if s.again || !fresh {
		s.again = false
		cmds = append(cmds, s.reload())
	}
	return tea.Batch(cmds...)
}

func (s *shell) accept(snap *app.Snapshot, err error) tea.Cmd {
	s.loadErr = err
	plan, choose := s.replan, s.choose
	s.replan, s.choose = nil, false
	if err != nil {
		// Nothing says which files to watch: look again until it can be read.
		return s.poll()
	}
	s.snap = snap
	if !snap.SetUp {
		if !s.settingUp() {
			s.dropPlan()                        // its review must not open over the first run, or after it
			s.over, s.dlg = newFirstRun(s), nil // what was open needs a repo
		}
		s.polling = false
		return nil
	}
	if s.settingUp() {
		s.over = nil
	}
	s.icons = kit.UnicodeIcons
	if snap.Config.Icons == "nerd" {
		s.icons = kit.NerdIcons
	}
	s.theme = snap.Config.Theme
	if _, previewing := s.dlg.(*themes); !previewing {
		s.useTheme(s.theme)
	}
	cmds := []tea.Cmd{s.tell(snapMsg{snap}), s.watch(snap)}
	if plan != nil {
		cmds = append(cmds, plan())
	}
	if choose && snap.Config.Profile == "" && len(snap.Profiles) > 0 {
		s.chooseProfile()
	}
	return tea.Batch(cmds...)
}

func (s *shell) watch(snap *app.Snapshot) tea.Cmd {
	return func() tea.Msg { return watchedMsg{snap, s.be.Watch(snap)} }
}

func (s *shell) poll() tea.Cmd {
	if s.polling {
		return nil
	}
	s.polling = true
	s.polls++
	return s.after(pollEvery, pollMsg{s.polls})
}

// listen waits for the next change on disk.
func (s *shell) listen() tea.Cmd {
	changes := s.be.Changes()
	if changes == nil {
		return nil
	}
	return func() tea.Msg {
		select {
		case _, ok := <-changes:
			if ok {
				return changedMsg{}
			}
		case <-s.ctx.Done():
		}
		return nil
	}
}

func (s *shell) useTheme(name string) {
	t, ok := kit.ThemeByName(name)
	if !ok {
		t, _ = kit.ThemeByName("")
	}
	s.t = &t
}

func (s *shell) saveTheme(name string) tea.Cmd {
	s.theme = name
	s.useTheme(name)
	if s.snap == nil || !s.snap.SetUp {
		return nil // there is no config.yml yet: the first run saves it
	}
	s.outdate()
	return func() tea.Msg { return themeSavedMsg{s.be.SetTheme(name)} }
}

// Changing: plan, review, apply.

// plan makes a change and opens its review.
func (s *shell) plan(make planFn) tea.Cmd { return s.planUndo(make, nil) }

// planUndo is plan for a change that did something already, such as an import that copied its
// files. undo runs when its review never opens, or is left in any way without applying it.
func (s *shell) planUndo(make planFn, undo undoFn) tea.Cmd {
	if s.snap == nil || !s.snap.SetUp {
		return nil
	}
	s.dropPlan() // what was asked for before must not open after this one
	seq, snap := s.planSeq, s.snap
	return func() tea.Msg {
		if undo == nil {
			c, err := make(snap)
			return plannedMsg{seq, c, err, make}
		}
		var out plannedMsg
		// The program waits for this, or what it did would stay behind.
		ran := s.work.do(func() {
			c, err := make(snap)
			if err == nil && !(c.Empty() && len(c.Repo) == 0) { // with nothing to review it is done
				s.undos.add(c, undo)
			}
			out = plannedMsg{seq, c, err, make}
		})
		if !ran {
			return nil
		}
		return out
	}
}

func (s *shell) planned(msg plannedMsg) tea.Cmd {
	h, _ := s.over.(*historyScreen)
	mine := h != nil && msg.seq == h.asked // the History screen asked for it: its review opens over that screen
	if msg.seq != s.planSeq || s.over != nil && !mine {
		if mine {
			h.asked = 0
		}
		return s.undo(msg.change, nil)
	}
	if s.dlg != nil {
		var cmd tea.Cmd
		if s.late != nil {
			cmd = s.undo(s.late.change, nil)
		}
		s.late = &msg
		return cmd
	}
	if mine {
		h.asked = 0
	}
	if msg.err != nil {
		return s.fail(msg.err)
	}
	// The plan may have found other files than the ones that were read for the screen before.
	s.reviews++
	clear(s.looks)
	r := newReview(s, msg.change, msg.plan)
	if mine {
		r.back = h
	}
	s.over = r
	return r.guard.changed()
}

// dropPlan forgets a plan that was asked for and did not come yet.
func (s *shell) dropPlan() {
	s.planSeq++
	s.replan = nil
}

// chooseProfile opens the choice of a profile, which makes a plan of its own.
func (s *shell) chooseProfile() {
	s.dropPlan()
	s.dlg = newProfiles(s)
}

// reviewBack is the screen that a review goes back to: the one it was opened from, or none, and the
// tab shows.
func (s *shell) reviewBack() screen {
	if r, ok := s.over.(*review); ok {
		return r.back
	}
	return nil
}

// closeReview goes back to the screen that the review came from, or to the tab. Nothing was changed, or
// it is taken back.
func (s *shell) closeReview() tea.Cmd {
	r, ok := s.over.(*review)
	s.over = s.reviewBack()
	if ok && s.undos.of(r.change) != nil {
		return s.undo(r.change, nil) // it ends with a load
	}
	if s.held {
		return s.reload()
	}
	return nil
}

func (s *shell) apply(c *app.Change, plan planFn) tea.Cmd {
	s.applying = &progress{title: c.Title}
	steps := make(chan stepMsg, 1)
	return tea.Batch(nextStep(steps), func() tea.Msg {
		out := appliedMsg{change: c, plan: plan}
		ran := s.work.do(func() {
			defer close(steps)
			out.rep, out.err = s.be.Apply(c, func(done, total int, step link.Step) {
				msg := stepMsg{progress{done: done, total: total, step: step}, steps}
				// Only the newest one counts, and a slow screen must not hold up the plan.
				select {
				case <-steps:
				default:
				}
				select {
				case steps <- msg:
				default:
				}
			})
			if out.err == nil {
				s.undos.take(c)
			}
			s.exitErr = out.err // until applied shows it: after a signal nobody does
		})
		if !ran {
			return nil
		}
		return out
	})
}

func nextStep(steps <-chan stepMsg) tea.Cmd {
	return func() tea.Msg {
		if msg, ok := <-steps; ok {
			return msg
		}
		return nil
	}
}

func (s *shell) applied(msg appliedMsg) tea.Cmd {
	s.applying = nil
	s.outdate()
	if s.quitting {
		return tea.Quit
	}
	s.exitErr = nil
	if errors.Is(msg.err, link.ErrChanged) && len(msg.rep.Done) == 0 {
		s.dlg = newOutdated(s, msg)
		return nil
	}
	s.over = s.reviewBack()
	cmd := s.reload()
	if left := s.leftWords(msg.rep); msg.err == nil && len(left) > 0 {
		s.dlg = &note{s: s, title: "FILES TO LOOK AT", lines: left}
	}
	if msg.err != nil {
		s.dlg = newFailure(s, msg)
		return tea.Batch(cmd, s.undo(msg.change, nil))
	}
	return tea.Batch(cmd, s.tell(doneMsg{msg.change}), s.say(changeWords(msg.change, msg.rep, s.be.Short)))
}

// planAgain drops the review and makes the same plan from what is there now.
func (s *shell) planAgain(c *app.Change, plan planFn) tea.Cmd {
	undo, seq, back := s.undos.of(c), s.planSeq, s.reviewBack()
	plan = sameAnswers(c, plan)
	s.over = back
	return s.undo(c, func() tea.Cmd {
		if seq == s.planSeq { // not when the user went to another tab since
			s.replan = func() tea.Cmd {
				cmd := s.planUndo(plan, undo)
				if h, ok := back.(*historyScreen); ok && cmd != nil {
					h.asked = s.planSeq // its review opens over the History screen again
				}
				return cmd
			}
		}
		s.outdate()
		return s.reload()
	})
}

// sameAnswers is plan with the answers that the user gave in c, where plan comes with an answer of its
// own: Keep plans keep mine, and a user who chose the repo's version must not get theirs instead. A
// conflict that the plan leaves open is asked again.
func sameAnswers(c *app.Change, plan planFn) planFn {
	type file struct{ pkg, at string }
	old := map[file]link.Answer{}
	for _, x := range c.Plan.Conflicts {
		old[file{x.File.Package, x.File.At}] = x.Answer
	}
	return func(s *app.Snapshot) (*app.Change, error) {
		next, err := plan(s)
		if err != nil {
			return nil, err
		}
		for i, x := range next.Plan.Conflicts {
			if a, ok := old[file{x.File.Package, x.File.At}]; ok && x.Answer != link.Unanswered && a != x.Answer {
				if err := next.Plan.Answer(i, a); err != nil {
					return nil, err
				}
			}
		}
		return next, nil
	}
}

// Messages.

func (s *shell) say(text string) tea.Cmd {
	s.msg = message{n: s.msg.n + 1, text: text}
	return s.after(messageStays, goneMsg{s.msg.n})
}

func (s *shell) fail(err error) tea.Cmd {
	s.msg = message{n: s.msg.n + 1, text: err.Error(), err: true}
	return nil
}

// Keys and the mouse.

func (s *shell) globals() []bind {
	tabs := []bind{
		{key: "←→", send: "right", about: "the tab before or after"},
		{key: "1-4", send: "1", about: "a tab by its number"},
	}
	if s.settingUp() {
		tabs = nil
	}
	out := append(tabs, bind{key: "t", label: "theme", about: "choose a theme"})
	if !s.reviewing() { // what a review shows must not change under it
		out = append(out, bind{key: "r", label: "reload", about: "read everything again"})
	}
	return append(out,
		bind{key: "?", label: "help", about: "this help", always: true},
		bind{key: "q", label: "quit", about: "quit; ctrl+c does too, and drops unsaved changes without asking", always: true},
	)
}

func (s *shell) onKey(k tea.KeyPressMsg) tea.Cmd {
	key := k.String()
	if s.applying != nil {
		if key == "ctrl+c" {
			s.quitting = true
		}
		if key == "ctrl+c" || key == "esc" {
			s.applying.halt()
		}
		return nil
	}
	s.msg.text = ""
	if key == "ctrl+c" {
		s.cancel()
		return tea.Quit
	}
	if kit.TooSmall(s.w, s.h) { // nothing of the screen shows
		if key == "q" && !s.unsaved() { // the question would not show
			return s.quit()
		}
		return nil
	}
	if s.dlg != nil {
		cmd, ok := s.dlg.update(k)
		if !ok && key == "q" {
			return s.quit()
		}
		return cmd
	}
	if s.usable() {
		if cmd, ok := s.current().update(k); ok {
			return cmd
		}
	}
	switch key {
	case "1", "2", "3", "4":
		return s.setTab(int(key[0] - '1'))
	case "right", "tab":
		return s.setTab((s.tab + 1) % len(s.tabs))
	case "left", "shift+tab":
		return s.setTab((s.tab + len(s.tabs) - 1) % len(s.tabs))
	case "t":
		s.dlg = newThemes(s)
	case "?":
		s.dlg = newHelp(s)
	case "r":
		return s.reload()
	case "q":
		return s.quit()
	}
	return nil
}

// unsaved says whether the tab has changes that quitting would lose.
func (s *shell) unsaved() bool {
	u, ok := s.tabs[s.tab].(unsaver)
	return ok && u.unsaved()
}

// usable says whether the screen has something to work on.
func (s *shell) usable() bool {
	return s.over != nil || s.snap != nil && s.snap.SetUp && s.loadErr == nil
}

func (s *shell) setTab(i int) tea.Cmd {
	if s.settingUp() {
		return nil
	}
	if s.syncing() {
		return s.say(syncRunning)
	}
	if i != s.tab {
		return s.leave(func() tea.Cmd { return s.showTab(i) })
	}
	return s.showTab(i)
}

func (s *shell) showTab(i int) tea.Cmd {
	s.tab = i
	s.dropPlan() // it must not open on another tab
	if r, ok := s.over.(*review); ok {
		r.back = nil // the tab shows, not the screen that the review came from
	}
	return s.closeReview()
}

func (s *shell) onClick(x, y int) tea.Cmd {
	id, ok := s.screenBlock().At(x, y)
	if s.applying != nil {
		if id == "key:esc" {
			s.applying.halt()
		}
		return nil
	}
	if !ok {
		s.clicked = ""
		return nil
	}
	again := id == s.clicked
	s.clicked = id
	if key, ok := strings.CutPrefix(id, "key:"); ok {
		s.clicked = ""
		if c, ok := s.current().(clicker); ok && s.dlg == nil && s.usable() {
			if cmd, done := c.clicked(key); done {
				s.msg.text = ""
				return cmd
			}
		}
		return s.onKey(press(key))
	}
	if n, ok := strings.CutPrefix(id, "tab:"); ok {
		return s.setTab(int(n[0] - '1'))
	}
	if id == toastID {
		s.msg.text = ""
		return nil
	}
	return s.point(clickMsg{id, again})
}

func (s *shell) onWheel(msg tea.MouseWheelMsg) tea.Cmd {
	lines := map[tea.MouseButton]int{tea.MouseWheelUp: -wheelLines, tea.MouseWheelDown: wheelLines}[msg.Button]
	if lines == 0 || s.applying != nil || kit.TooSmall(s.w, s.h) {
		return nil
	}
	panel, _ := s.screenBlock().PanelAt(msg.X, msg.Y)
	return s.point(wheelMsg{panel, lines})
}

// point sends a click or the wheel to the dialog, or to the screen when there is none.
func (s *shell) point(msg tea.Msg) tea.Cmd {
	if s.dlg != nil {
		cmd, _ := s.dlg.update(msg)
		return cmd
	}
	if !s.usable() {
		return nil
	}
	cmd, _ := s.current().update(msg)
	return cmd
}
