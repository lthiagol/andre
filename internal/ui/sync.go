package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/git"
	"andre/internal/link"
	"andre/internal/repo"
	"andre/internal/ui/kit"
)

const (
	syncDiffW   = 120 // from it the diff is always there
	syncDiffMax = 64 << 10

	syncPanel     = "panel:sync"
	syncDiffPanel = "panel:syncdiff"

	syncRunning = "The sync is running: esc stops it."
)

// syncBackend is what the Sync screen needs.
type syncBackend interface {
	LookSync(ctx context.Context, s *app.Snapshot) (*app.SyncLook, error)
	SyncDiff(ctx context.Context, s *app.Snapshot, path string, max int) (text string, cut bool, err error)
	Sync(ctx context.Context, s *app.Snapshot, r app.SyncRequest) (app.SyncReport, error)
}

// syncScreen shows what a sync would send, and runs it.
type syncScreen struct {
	s              *shell
	look           *app.SyncLook // nil until the first one is read
	err            error         // of the last look
	old            bool          // a sync ran after the look
	seq            int           // of the newest look
	stale          int           // looks up to this one are from before a sync
	reading, again bool          // a look runs, and another one is wanted after it
	list           picker
	// The marks stay when a file goes from the list: it may come back.
	skip  map[string]bool
	seen  map[string]bool // files that were listed before, and whether they needed a yes then
	fresh map[string]bool // files that are new on the list
	guard guard

	message string // "" is the proposed one
	input   *textinput.Model
	editing bool

	inDiff  bool // the focus is on the diff
	diff    syncDiff
	diffing bool // one is being read
	offset  int
	page    int
	length  int

	stop     func() // not nil while a sync runs
	stopping bool
	step     app.SyncStep
	started  bool // step counts
}

// syncDiff is the diff of one file, as of one look.
type syncDiff struct {
	seq   int
	path  string
	lines []string
	cut   bool
	err   error
}

// The messages name their screen: an answer can come after another one was opened.
type (
	syncLookMsg struct {
		p    *syncScreen
		seq  int
		look *app.SyncLook
		err  error
	}
	syncDiffMsg struct {
		p *syncScreen
		syncDiff
	}
	syncStepMsg struct {
		p    *syncScreen
		step app.SyncStep
		more <-chan app.SyncStep
	}
	syncedMsg struct {
		p   *syncScreen
		rep app.SyncReport
		err error
	}
)

// openSync opens the Sync screen, or says why there is nothing to sync.
func (s *shell) openSync() tea.Cmd {
	if why := s.snap.SyncBlocked(); why != "" {
		return s.fail(errors.New(why))
	}
	in := textinput.New()
	in.Prompt = ""
	p := &syncScreen{s: s, skip: map[string]bool{}, seen: map[string]bool{}, fresh: map[string]bool{}, guard: guard{s: s}, input: &in}
	s.over = p
	return p.read()
}

// syncing says whether a sync runs now: the screen must not close, and a load would see the repo
// halfway.
func (s *shell) syncing() bool {
	p, ok := s.over.(*syncScreen)
	return ok && p.stop != nil
}

func (s *shell) syncButton() kit.Button {
	return s.button("y", actSync, s.snap.SyncBlocked() != "")
}

func (p *syncScreen) title() string { return "Sync" }

// read looks at the changes again.
func (p *syncScreen) read() tea.Cmd {
	// One at a time: in a big repo that something keeps writing to, none would ever be the last.
	if p.reading {
		p.again = true
		return nil
	}
	p.seq++
	p.reading, p.again = true, false
	seq, s, snap := p.seq, p.s, p.s.snap
	return func() tea.Msg {
		look, err := s.be.LookSync(s.ctx, snap)
		return syncLookMsg{p, seq, look, err}
	}
}

func (p *syncScreen) looked(msg syncLookMsg) tea.Cmd {
	p.reading = false
	var next tea.Cmd
	if p.again {
		next = p.read()
	}
	if p.stop != nil || msg.seq <= p.stale {
		return next
	}
	return tea.Batch(next, p.show(msg))
}

// show takes a look over into the screen.
func (p *syncScreen) show(msg syncLookMsg) tea.Cmd {
	was, old := p.look, p.old
	p.err, p.old = msg.err, false
	if msg.err != nil {
		return nil
	}
	p.look = msg.look
	p.list.set(p.mark(was == nil || was.Blocked != ""))
	if len(p.look.Files) == 0 {
		p.inDiff = false
	}
	asked, asking := p.s.dlg.(*syncSecrets)
	if was != nil && was.SameToSend(p.look) {
		if asking {
			asked.look = p.look
		}
		return nil
	}
	if asking { // its yes was for other files, or for another place
		p.s.dlg = nil
	}
	calm := p.guard.changed()
	switch {
	case was == nil || old:
		return calm
	case !was.SameFiles(p.look):
		return tea.Batch(calm, p.s.say("The files changed: this is what is there now. New ones start unmarked."))
	case !slices.Equal(was.Push, p.look.Push):
		return tea.Batch(calm, p.s.say("There are other commits to push now."))
	}
	return tea.Batch(calm, p.s.say("The branch, its last commit or a remote changed: look again before you sync."))
}

// mark sets the marks of files that were not listed before, and returns the keys of the list.
// first: nothing was listed yet, so what is there did not come while the user was looking.
func (p *syncScreen) mark(first bool) []string {
	keys, listed := make([]string, len(p.look.Files)), map[string]bool{}
	for i, f := range p.look.Files {
		keys[i], listed[f.Path] = "sync:"+f.Path, true
		asks := f.Pointer || f.Secret != ""
		asked, known := p.seen[f.Path]
		if !known && !first || asks && !asked {
			p.skip[f.Path] = true
		}
		if !known && (!first || p.s.syncSeen != nil && !p.s.syncSeen[f.Path]) {
			p.fresh[f.Path] = true
		}
		p.seen[f.Path] = asks
	}
	if p.look.Blocked == "" {
		p.s.syncSeen = listed
	}
	return keys
}

func (p *syncScreen) file() (app.SyncFile, bool) {
	if p.look == nil || p.list.key == "" {
		return app.SyncFile{}, false
	}
	return p.look.Files[p.list.Cursor], true
}

func (p *syncScreen) skipped() []string {
	var out []string
	for _, f := range p.look.Files {
		if p.skip[f.Path] {
			out = append(out, f.Path)
		}
	}
	return out
}

// marked is how many files go in the commit.
func (p *syncScreen) marked() int { return len(p.look.Files) - len(p.skipped()) }

func (p *syncScreen) text() string {
	if p.message != "" {
		return p.message
	}
	return p.look.Message(p.s.o.Machine, p.skipped())
}

// verb is what enter does: without a remote there is only a commit.
func (p *syncScreen) verb() string {
	if p.look != nil && p.look.NoRemote {
		return "Commit"
	}
	return "Sync"
}

// waits is why a sync cannot start now, or "".
func (p *syncScreen) waits() string {
	switch {
	case p.err != nil:
		return "The changes cannot be read: press r to try again."
	case p.old && p.s.loadErr != nil:
		return "This machine cannot be read: " + p.s.loadErr.Error()
	case p.look == nil || p.old:
		return "Still reading the changes: one moment."
	case p.look.Blocked != "":
		return p.look.Blocked
	case p.look.NoRemote && p.marked() == 0:
		return "There is nothing to commit, and no remote to sync with."
	}
	return ""
}

func (p *syncScreen) keys() []bind {
	if p.stop != nil {
		return []bind{{key: "esc", label: "stop", about: "stop the sync; what was not pushed stays here", always: true}}
	}
	if p.editing {
		return []bind{
			{key: "enter", label: "use", about: "use this message; an empty one is the proposed one", always: true},
			{key: "esc", label: "cancel", about: "keep the message as it was", always: true},
		}
	}
	mark, diff, back := "leave out", "diff", "cancel"
	if f, ok := p.file(); ok && p.skip[f.Path] {
		mark = "include"
	}
	if p.inDiff {
		diff, back = "files", "back"
	}
	verb := strings.ToLower(p.verb())
	var out []bind
	if !p.inDiff && p.list.moves() || p.inDiff && p.length > p.page {
		out = append(out, bind{key: "↑↓", send: "down", label: "move", about: "move, or scroll the diff; also j and k, pgup and pgdn, g and G"})
	}
	return append(out, []bind{
		{key: "space", send: " ", label: mark, about: "leave a file out of the commit, or include it"},
		{key: "d", label: diff, about: "between the files and the diff; tab does too"},
		{key: "e", label: "message", about: "edit the commit message"},
		{key: "enter", label: verb, about: verb + " the marked files", always: true, off: p.waits() == "" && !p.guard.calm},
		{key: "esc", label: back, about: "go back; nothing is changed", always: true},
	}...)
}

func (p *syncScreen) update(msg tea.Msg) (tea.Cmd, bool) {
	cmd, ok := p.handle(msg)
	return tea.Batch(cmd, p.readDiff()), ok
}

func (p *syncScreen) handle(msg tea.Msg) (tea.Cmd, bool) {
	was := p.list.key
	defer func() {
		if p.list.key != was {
			p.offset = 0
		}
	}()
	switch msg := msg.(type) {
	case snapMsg:
		if p.stop == nil {
			return p.read(), true
		}
	case syncLookMsg:
		if msg.p == p {
			return p.looked(msg), true
		}
	case guardCalmMsg:
		p.guard.calmed(msg)
	case guardEnterMsg:
		// Not after ctrl+c: the program is ending.
		if p.guard.counts(msg) && p.stop == nil && !p.editing && p.s.dlg == nil && p.s.ctx.Err() == nil {
			return p.start(), true
		}
	case syncDiffMsg:
		if msg.p == p {
			p.diff, p.diffing = msg.syncDiff, false
		}
	case syncStepMsg:
		if msg.p == p && p.stop != nil {
			p.step, p.started = msg.step, true
		}
		return nextSync(msg.p, msg.more), true
	case syncedMsg:
		if msg.p == p {
			return p.synced(msg), true
		}
	case tea.KeyPressMsg:
		return p.onKey(msg)
	case clickMsg:
		return p.onClick(msg), true
	case wheelMsg:
		if msg.panel == syncDiffPanel {
			p.scrollDiff(msg.lines)
		} else {
			p.list.scroll(msg.lines)
		}
	default:
		if !p.editing { // a paste, or the answer to one
			return nil, false
		}
		return p.edit(msg), true
	}
	return nil, true
}

func (p *syncScreen) edit(msg tea.Msg) tea.Cmd {
	next, cmd := p.input.Update(msg)
	*p.input = next
	return cmd
}

func (p *syncScreen) onClick(msg clickMsg) tea.Cmd {
	if p.stop != nil {
		return p.s.say(syncRunning)
	}
	switch {
	case msg.id == "sync message":
		if !p.editing {
			return p.startEdit()
		}
	case p.list.pick(msg.id):
		p.inDiff = false
		if msg.again {
			p.toggle()
		}
	case msg.id == syncPanel:
		p.inDiff = false
	case msg.id == syncDiffPanel:
		_, p.inDiff = p.file()
	}
	return nil
}

// clicked: a click on Sync is no held key, so it does not wait for a second one.
func (p *syncScreen) clicked(key string) (tea.Cmd, bool) {
	if key != "enter" || p.stop != nil || p.editing || p.waits() != "" {
		return nil, false
	}
	if !p.guard.calm {
		return nil, true
	}
	return p.start(), true
}

func (p *syncScreen) onKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	key := k.String()
	s := p.s
	counts := p.guard.key(k)
	switch {
	case p.stop != nil && key == "esc":
		p.stopping = true
		p.stop()
		return nil, true
	case p.stop != nil:
		if key == "?" || key == "t" {
			return nil, false
		}
		return s.say(syncRunning), true
	case p.editing:
		switch key {
		case "enter":
			p.message, p.editing = strings.TrimSpace(p.input.Value()), false
			if p.message == p.look.Message(s.o.Machine, p.skipped()) {
				p.message = "" // it goes on to follow the marked files
			}
		case "esc":
			p.editing = false
		default:
			return p.edit(k), true
		}
		p.input.Blur()
		return nil, true
	}
	_, hasFile := p.file()
	switch key {
	case "enter":
		switch {
		case p.waits() != "" && !k.IsRepeat:
			return p.start(), true // it says why not
		case counts:
			return p.guard.wait(), true
		}
	case "esc":
		if p.inDiff {
			p.inDiff = false
			return nil, true
		}
		return s.closeReview(), true
	case "d", "tab", "shift+tab":
		if !hasFile {
			return s.say("There is no changed file to show."), true
		}
		p.inDiff = !p.inDiff
	case "space":
		if !hasFile {
			return s.say("There is no changed file to leave out."), true
		}
		p.toggle()
	case "e":
		return p.startEdit(), true
	default:
		if p.inDiff {
			return nil, p.navDiff(key)
		}
		return nil, p.list.nav(key)
	}
	return nil, true
}

func (p *syncScreen) toggle() {
	f, _ := p.file()
	delete(p.fresh, f.Path)
	if p.skip[f.Path] {
		delete(p.skip, f.Path)
	} else {
		p.skip[f.Path] = true
	}
}

func (p *syncScreen) startEdit() tea.Cmd {
	if p.look == nil || p.marked() == 0 {
		return p.s.say("There is nothing to commit, so there is no message.")
	}
	p.editing, p.inDiff = true, false
	p.input.SetValue(p.text())
	p.input.CursorEnd()
	p.styleInput() // before the first key: the cursor must not start to blink
	p.input.Focus()
	return nil
}

func (p *syncScreen) styleInput() {
	text := lipgloss.NewStyle().Foreground(p.s.t.Text)
	state := textinput.StyleState{Text: text, Placeholder: text, Suggestion: text, Prompt: text}
	p.input.SetStyles(textinput.Styles{Focused: state, Blurred: state, Cursor: textinput.CursorStyle{Color: p.s.t.Accent}})
}

func (p *syncScreen) navDiff(key string) bool {
	lines, ok := map[string]int{
		"up": -1, "k": -1, "down": 1, "j": 1, "pgup": 1 - p.page, "pgdown": p.page - 1,
		"home": -p.length, "g": -p.length, "end": p.length, "G": p.length,
	}[key]
	p.scrollDiff(lines)
	return ok
}

func (p *syncScreen) scrollDiff(lines int) {
	p.offset = min(max(0, p.offset+lines), max(0, p.length-p.page))
}

// readDiff reads the diff of the selected file, one at a time.
func (p *syncScreen) readDiff() tea.Cmd {
	f, ok := p.file()
	if !ok || p.diffing || p.stop != nil || p.old || p.diff.path == f.Path && p.diff.seq == p.seq {
		return nil
	}
	p.diffing = true
	s, snap, d := p.s, p.s.snap, syncDiff{seq: p.seq, path: f.Path}
	return func() tea.Msg {
		var text string
		text, d.cut, d.err = s.be.SyncDiff(s.ctx, snap, d.path, syncDiffMax)
		d.lines = splitLines(text)
		// The lines before the first change only repeat the name.
		if i := slices.IndexFunc(d.lines, func(l string) bool { return strings.HasPrefix(l, "@@") }); i > 0 {
			d.lines = d.lines[i:]
		}
		return syncDiffMsg{p, d}
	}
}

// Running.

func (p *syncScreen) start() tea.Cmd {
	if why := p.waits(); why != "" {
		if p.err == nil && (p.look == nil || p.old) {
			return p.s.say(why) // it passes by itself
		}
		return p.s.fail(errors.New(why))
	}
	if d := (&syncSecrets{p: p, look: p.look}); len(d.files())+len(p.look.Earlier) > 0 {
		p.s.dlg = d
		return nil
	}
	return p.run(false)
}

func (p *syncScreen) run(secretsOK bool) tea.Cmd {
	s, snap := p.s, p.s.snap
	ctx, cancel := context.WithCancel(s.ctx)
	p.stop, p.stopping, p.started, p.inDiff = cancel, false, false, false
	steps := make(chan app.SyncStep, 16) // more than a sync has: it never waits for the screen
	r := app.SyncRequest{Look: p.look, Message: p.text(), Skip: p.skipped(), SecretsOK: secretsOK,
		OnStep: func(n app.SyncStep) { steps <- n }}
	return tea.Batch(nextSync(p, steps), func() tea.Msg {
		out := syncedMsg{p: p}
		// The program waits for this: a sync that is stopped puts the repo back first.
		ran := s.work.do(func() {
			defer cancel()
			defer close(steps)
			out.rep, out.err = s.be.Sync(ctx, snap, r)
			if s.ctx.Err() != nil && out.err != nil && !errors.Is(out.err, context.Canceled) {
				s.exitErr = out.err // nobody sees the screen any more
			}
		})
		if !ran {
			return nil
		}
		return out
	})
}

func nextSync(p *syncScreen, steps <-chan app.SyncStep) tea.Cmd {
	return func() tea.Msg {
		if n, ok := <-steps; ok {
			return syncStepMsg{p, n, steps}
		}
		return nil
	}
}

func (p *syncScreen) synced(msg syncedMsg) tea.Cmd {
	s := p.s
	p.stop, p.old, p.stale = nil, true, p.seq // a look from before the sync does not count
	s.outdate()
	if msg.err == nil || msg.rep.Relink || msg.rep.Unread != nil {
		s.over = nil // for the review, or for what the tab says about a machine that cannot be read
	}
	var links []string
	switch {
	case msg.rep.LinksErr != nil:
		links = []string{"", "The links cannot be planned: " + linksWords(msg.rep.LinksErr)}
	case msg.rep.Relink:
		s.replan = func() tea.Cmd { return s.plan(s.be.StowAll) } // it waits until a dialog is closed
	}
	if msg.err == nil {
		if links != nil {
			s.dlg = &note{s: s, title: "SYNCED, BUT THE LINKS NEED YOU", lines: append([]string{plain(msg.rep.Done())}, links...)}
			return s.reload()
		}
		return tea.Batch(s.say(msg.rep.Done()), s.reload())
	}
	if msg.rep.Committed != "" {
		p.message = "" // that commit has it
	}
	cmd := s.reload() // the screen looks again with the new snapshot
	lines := append(msg.rep.Explain(msg.err), links...)
	switch {
	case errors.Is(msg.err, git.ErrChangedSince):
		return tea.Batch(cmd, s.fail(msg.err))
	case errors.Is(msg.err, context.Canceled):
		return tea.Batch(cmd, s.say(strings.Join(lines, "\n")))
	}
	title := "IT DID NOT WORK"
	var removed git.RemovedError
	var gone git.BranchGoneError
	if errors.As(msg.err, &gone) {
		title = "THE BRANCH IS GONE FROM THE REMOTE"
	} else if len(msg.rep.Resolve) > 0 {
		title = "CHANGED HERE AND ON THE REMOTE"
	} else if errors.As(msg.err, &removed) {
		title = "REMOVED FROM THE REMOTE"
	}
	for i := range lines {
		lines[i] = plain(lines[i])
	}
	s.dlg = &note{s: s, title: title, lines: lines}
	return cmd
}

// linksWords says why the links cannot be planned, and which key helps.
func linksWords(err error) string {
	text := err.Error()
	switch {
	case errors.Is(err, repo.ErrNoProfile):
		if before, _, ok := strings.Cut(text, ": choose a profile with andre use"); ok {
			text = before + ". Press p to choose one."
		}
	case errors.Is(err, link.ErrClash):
		text = clashWords(text)
	}
	return plain(text)
}

// syncSecrets asks for the separate yes to files that may be secrets. The yes is for the files it
// names: when the look changes, the dialog closes.
type syncSecrets struct {
	p    *syncScreen
	look *app.SyncLook // what the question is about
	text scrolled
}

func (d *syncSecrets) files() []app.SyncFile {
	return slices.DeleteFunc(slices.Clone(d.look.Files), func(f app.SyncFile) bool { return f.Secret == "" || d.p.skip[f.Path] })
}

func (d *syncSecrets) update(msg tea.Msg) (tea.Cmd, bool) {
	if d.text.update(msg) {
		return nil, true
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil, true
	}
	p := d.p
	switch k.String() {
	case "enter": // the easy key is the safe one
		if k.IsRepeat {
			return nil, true
		}
		files := d.files()
		for _, f := range files {
			p.skip[f.Path] = true
		}
		p.s.dlg = nil
		if len(files) == 0 { // what is in a commit cannot be left out
			return nil, true
		}
		return p.s.say("Left out: " + count(len(files), "file") + ". Nothing is committed yet."), true
	case "y":
		p.s.dlg = nil
		if p.look != d.look || p.waits() != "" { // the yes was for other files
			return p.start(), true
		}
		return p.run(true), true
	case "esc":
		p.s.dlg = nil
	default:
		return nil, false
	}
	return nil, true
}

func (d *syncSecrets) draw() kit.Dialog {
	s := d.p.s
	return kit.Dialog{Theme: s.t, Title: "POSSIBLE SECRETS", Width: 76, Tone: s.t.Danger,
		Body: func(w, h int) kit.Block {
			lines := []string{"Everyone who can read the repo can read these, also after you take them out again:", ""}
			add := func(where, why string) {
				lines = append(lines, kit.Fg(s.t.Warn).Render(s.icons.Warn)+" "+plain(where), "  "+kit.Fg(s.t.Soft).Render(plain(why)))
			}
			for _, f := range d.files() {
				add(f.Path, f.Secret)
			}
			for _, e := range d.look.Earlier {
				add(e.Where(), e.Secret)
			}
			if len(d.look.Earlier) > 0 {
				lines = append(lines, "", "What is in a commit already can only be taken out with git, such as with git rebase -i.")
			}
			return d.text.draw(kit.Text(w, lines...), w, h)
		},
		Buttons: d.buttons(),
	}
}

func (d *syncSecrets) buttons() []kit.Button {
	s, yes := d.p.s, actCommitThem
	if len(d.look.Earlier) > 0 {
		yes = yes.called("Push them (y)")
	}
	out := []kit.Button{s.button("y", yes, false), s.button("esc", actCancel, false)}
	if len(d.files()) > 0 {
		out = slices.Insert(out, 0, s.button("enter", actLeaveThemOut, false))
	}
	return out
}

// Drawing.

func (p *syncScreen) draw(w, h int) kit.Block {
	whole := kit.Rect{W: w, H: h}
	var panels []kit.Panel
	switch {
	case w >= thirdW:
		cols := kit.Split(w, 4, 4, 2)
		panels = []kit.Panel{
			p.mainPanel(kit.Rect{W: cols[0], H: h}),
			p.diffPanel(kit.Rect{X: cols[0], W: cols[1], H: h}),
			p.commitsPanel(kit.Rect{X: cols[0] + cols[1], W: cols[2], H: h}),
		}
	case w >= syncDiffW:
		cols := kit.Split(w, 10, 9) // the buttons then fit one row at 140 columns
		panels = []kit.Panel{p.mainPanel(kit.Rect{W: cols[0], H: h}), p.diffPanel(kit.Rect{X: cols[0], W: cols[1], H: h})}
	case p.inDiff:
		panels = []kit.Panel{p.diffPanel(whole)}
	default:
		panels = []kit.Panel{p.mainPanel(whole)}
	}
	return kit.Grid(p.s.t, w, h, panels)
}

// tally is the first line: what waits to be committed, pushed and pulled.
func (p *syncScreen) tally(w int) string {
	t, l := p.s.t, p.look
	files := count(len(l.Files), "file")
	if n := p.marked(); n < len(l.Files) {
		files = fmt.Sprintf("%d of %s", n, files)
	}
	tone := t.Waiting
	if p.marked() == 0 {
		tone = t.Dim
	}
	parts := []string{kit.Bold(t.Text).Render(plain(l.Git.Branch)), kit.Fg(tone).Render(files + " to commit")}
	if l.NoRemote {
		return ansi.Truncate(strings.Join(append(parts, kit.Fg(t.Soft).Render("no remote")), "   "), w, "…")
	}
	pull := fmt.Sprintf("%d to pull", len(l.Pull))
	long := strings.Join(append(slices.Clone(parts), count(len(l.Push), "commit")+" to push", pull), "   ")
	if ansi.StringWidth(long) <= w {
		return long
	}
	return ansi.Truncate(strings.Join(append(parts, fmt.Sprintf("%d to push", len(l.Push)), pull), "  "), w, "…")
}

// stepsLine lights up the parts of a sync as they run.
func (p *syncScreen) stepsLine() string {
	t := p.s.t
	var out []string
	for _, x := range []struct {
		step app.SyncStep
		name string
		is   bool
	}{
		{app.SyncCommit, "commit", p.marked() > 0},
		{app.SyncPull, "pull", !p.look.NoRemote},
		{app.SyncPush, "push", !p.look.NoRemote},
		{app.SyncCheck, "check links", true},
	} {
		if !x.is {
			continue
		}
		text := kit.Fg(t.Dim).Render(x.name)
		switch {
		case p.stop == nil || !p.started || x.step > p.step:
		case x.step < p.step:
			text = kit.Fg(t.OK).Render(p.s.icons.Linked + " " + x.name)
		default:
			text = kit.Bold(t.Accent).Render(p.s.icons.Sync + " " + x.name)
		}
		out = append(out, text)
	}
	return strings.Join(out, kit.Fg(t.Dim).Render("  →  "))
}

func (p *syncScreen) buttons() []kit.Button {
	s := p.s
	if p.stop != nil {
		stop := actStop
		if p.stopping {
			stop = actStop.called("Stopping…")
		}
		return []kit.Button{s.button("esc", stop, p.stopping)}
	}
	if p.editing {
		return []kit.Button{s.button("enter", actUseMessage, false), s.button("esc", actCancel, false)}
	}
	f, ok := p.file()
	mark := actLeaveOut
	if ok && p.skip[f.Path] {
		mark = actInclude
	}
	return []kit.Button{
		s.button("enter", actSync.called(p.verb()).as(kit.Accent), p.waits() != "" || !p.guard.calm),
		s.button("d", actDiff, !ok),
		s.button("esc", actCancel, false),
		s.button(" ", mark, !ok),
		s.button("e", actMessage, p.look == nil || p.marked() == 0),
	}
}

func (p *syncScreen) mainPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	s, t := p.s, p.s.t
	out := kit.Panel{Rect: r, ID: syncPanel, Title: "SYNC  " + plain(s.be.Short(s.snap.Repo.Root)), Focused: !p.inDiff}
	buttons := p.buttons()
	foot := kit.Buttons(t, w, buttons)
	if h < 12 && len(buttons) > 3 { // the key bar has the others
		foot = kit.Buttons(t, w, buttons[:3])
	}
	gap := kit.Text(w, "")
	if h < 12 {
		gap = kit.Block{W: w}
	}
	say := func(lines ...string) kit.Panel {
		body := kit.Text(w, lines...)
		out.Body = kit.Below(body.Window(0, w, min(len(body.Lines), max(1, h-len(foot.Lines)-len(gap.Lines)))), gap, foot)
		return out
	}
	switch {
	case p.err != nil:
		return say(kit.Fg(t.Danger).Render(cleanLines(p.err.Error())), kit.Fg(t.Soft).Render("Fix it, then press r to look again."))
	case p.look == nil:
		return say(kit.Fg(t.Dim).Render("Reading the changes…"))
	case p.look.Blocked != "":
		return say(kit.Fg(t.Warn).Render(s.icons.Warn+" "+plain(p.look.Blocked)), kit.Fg(t.Soft).Render("Then press r to look again."))
	}
	head := kit.Text(w, p.tally(w))
	if p.look.NoRemote && h >= 12 {
		head = kit.Below(head, kit.Text(w, kit.Fg(t.Soft).Render("This only commits. To sync with your other machines: git remote add origin <url>")))
	}
	if n := len(p.look.Earlier); n > 0 && h >= 12 {
		start, more := s.icons.Warn+" secret? ", ""
		if n > 1 {
			more = fmt.Sprintf(" and %d more", n-1)
		}
		first := p.look.Earlier[0]
		start += fmt.Sprintf("in an earlier commit %.7s: ", first.Commit.Hash)
		where := cutPath(plain(first.Path), w-ansi.StringWidth(start+more))
		head = kit.Below(head, kit.Text(w, kit.Fg(t.Warn).Render(start+where+more)))
	}
	tail := kit.Block{W: w}
	if p.marked() > 0 {
		tail = kit.Below(p.messageLine(w), gap)
	}
	tail = kit.Below(tail, kit.Text(w, ansi.Truncate(p.stepsLine(), w, "…")), gap, foot)
	room := max(1, h-len(head.Lines)-2*len(gap.Lines)-len(tail.Lines))
	out.Body = kit.Below(head, gap, p.files(w, room), gap, tail)
	return out
}

func (p *syncScreen) messageLine(w int) kit.Block {
	const labelW = 10
	t := p.s.t
	line := kit.Fg(t.Dim).Render(pad("message", labelW))
	if p.editing {
		p.styleInput()
		p.input.SetWidth(max(1, w-labelW-1))
		line = kit.Bold(t.Accent).Render(pad("message", labelW)) + p.input.View()
	} else {
		line += ansi.Truncate(plain(p.text()), max(1, w-labelW), "…")
	}
	out := kit.Block{W: w, Lines: []string{line}}.Fit(w)
	out.Hits = append(out.Hits, kit.Hit{ID: "sync message", W: w, H: 1, Z: kit.RowZ})
	return out
}

func (p *syncScreen) files(w, h int) kit.Block {
	s, t := p.s, p.s.t
	if len(p.look.Files) == 0 {
		text := "No changed files. Sync gets what is new on the remote, and pushes what waits here."
		if p.look.NoRemote {
			text = "No changed files, and no remote to sync with."
		}
		return kit.Text(w, kit.Fg(t.Dim).Render(text)).Window(0, w, h)
	}
	var paths, lines []string
	for _, f := range p.look.Files {
		paths, lines = append(paths, plain(f.Path)), append(lines, f.Lines())
	}
	linesW := widest(12, lines)
	// Next to the path: the marker, the mark, the gap and the scrollbar.
	const around = 8
	rights := make([]string, len(p.look.Files))
	for _, short := range []bool{false, true} {
		for i, f := range p.look.Files {
			rights[i] = p.about(f, short)
		}
		if w-linesW-around-widest(w, rights) > widest(w, paths) { // else a path is cut
			break
		}
	}
	room := w - linesW - around
	if n := widest(w, rights); n > 0 {
		room -= n + 1
	}
	pathW := widest(max(10, room), paths)
	return p.list.view(s, w, h, !p.inDiff, func(i int, _ bool) kit.Row {
		f := p.look.Files[i]
		row := kit.Row{ID: p.list.keys[i]}
		mark, path := kit.Fg(t.OK).Render(s.icons.Marked), pad(cutPath(paths[i], pathW), pathW)
		if p.skip[f.Path] {
			mark, path = kit.Fg(t.Dim).Render(s.icons.Unmarked), kit.Fg(t.Dim).Render(path)
		}
		row.Left = mark + " " + path + "  " + kit.Fg(t.Soft).Render(pad(lines[i], linesW))
		row.Right = rights[i]
		return row
	})
}

// about is the right of a file's row. "new" is new on the list; new in the repo is "added".
func (p *syncScreen) about(f app.SyncFile, short bool) string {
	s, t := p.s, p.s.t
	var parts []string
	if p.fresh[f.Path] {
		parts = append(parts, kit.Bold(t.Accent).Render("new"))
	}
	switch {
	case f.Secret != "":
		parts = append(parts, kit.Fg(t.Warn).Render(s.icons.Warn+" secret?"))
	case f.Pointer && short:
		parts = append(parts, kit.Fg(t.Warn).Render("git repo"))
	case f.Pointer:
		why := "a git repo inside"
		if p.skip[f.Path] {
			why += ": not synced"
		}
		parts = append(parts, kit.Fg(t.Warn).Render(why))
	case len(parts) > 0:
	case f.Code == "?" || f.Code == "A":
		parts = append(parts, kit.Fg(t.Dim).Render("added"))
	case f.Code == "D":
		parts = append(parts, kit.Fg(t.Dim).Render("deleted"))
	}
	return strings.Join(parts, "  ")
}

func (p *syncScreen) diffPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	out := kit.Panel{Rect: r, ID: syncDiffPanel, Title: "DIFF", Focused: p.inDiff}
	f, ok := p.file()
	if !ok {
		out.Body = kit.Text(w, kit.Fg(t.Dim).Render("No file is selected."))
		return out
	}
	out.Title += "  " + plain(f.Path)
	head := kit.Block{W: w}
	if f.Pointer {
		head = kit.Text(w, kit.Fg(t.Warn).Render("A git repo inside: not synced. A commit holds only a pointer to it, not its files."), "")
	}
	if f.Secret != "" {
		head = kit.Text(w, kit.Fg(t.Warn).Render(p.s.icons.Warn+" may be a secret: "+plain(f.Secret)), "")
	}
	var rows []string
	switch {
	case f.Secret != "" && !p.inDiff:
		// Always on screen, it would show to whoever looks over the shoulder.
		rows = []string{kit.Fg(t.Soft).Render("Its text is hidden: d shows it.")}
	case p.diff.path != f.Path:
		rows = []string{kit.Fg(t.Dim).Render("reading…")}
	case p.diff.err != nil:
		rows = kit.Text(w, kit.Fg(t.Danger).Render(cleanLines(p.diff.err.Error()))).Lines
	default:
		rows = p.diffLines()
	}
	foot := kit.Block{W: w}
	if r.W == p.s.w { // it covers the list and its buttons
		foot = kit.Buttons(t, w, []kit.Button{p.s.button("d", actFiles, false)})
	}
	p.page, p.length = max(1, h-len(head.Lines)-len(foot.Lines)), len(rows)
	p.scrollDiff(0)
	if len(rows) > p.page {
		out.Note = fmt.Sprintf("%d-%d of %d", p.offset+1, min(p.offset+p.page, len(rows)), len(rows))
	}
	out.Body = kit.Below(head, kit.Block{W: w, Lines: cutAll(w, rows)}.Window(p.offset, w, p.page), foot)
	return out
}

func (p *syncScreen) diffLines() []string {
	t := p.s.t
	var out []string
	for _, line := range p.diff.lines {
		text := plain(strings.ReplaceAll(strings.TrimSuffix(line, "\r"), "\t", "    "))
		tone := t.Soft
		switch {
		case strings.HasPrefix(line, "+"):
			tone = t.OK
		case strings.HasPrefix(line, "-"):
			tone = t.Danger
		case strings.HasPrefix(line, "@@"), strings.HasPrefix(line, `\`):
			tone = t.Dim
		}
		out = append(out, kit.Fg(tone).Render(text))
	}
	if p.diff.cut {
		out = append(out, kit.Fg(t.Warn).Render("… it goes on: too long to show"))
	}
	if len(out) == 0 {
		out = append(out, kit.Fg(t.Dim).Render("no line differs"))
	}
	return out
}

func (p *syncScreen) commitsPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	out := kit.Panel{Rect: r, Title: "COMMITS"}
	if p.look == nil || p.look.Blocked != "" {
		return out
	}
	if p.look.NoRemote {
		out.Body = kit.Text(w, kit.Fg(t.Dim).Render("No remote, so nothing waits to be pushed or pulled."))
		return out
	}
	now := time.Now()
	var lines []string
	for _, g := range []struct {
		name string
		all  int
		row  func(i int) (subject, when string)
	}{
		{"TO PUSH", len(p.look.Push), func(i int) (string, string) { return p.look.Push[i].Subject, p.look.Push[i].When }},
		{"TO PULL", len(p.look.Pull), func(i int) (string, string) { return p.look.Pull[i].Subject, p.look.Pull[i].When }},
	} {
		lines = append(lines, kit.Bold(t.Title).Render(fmt.Sprintf("%s %d", g.name, g.all)))
		room := max(1, h/2-4)
		for i := range g.all {
			if i == room && g.all > room {
				lines = append(lines, kit.Fg(t.Dim).Render(fmt.Sprintf("and %d more", g.all-i)))
				break
			}
			subject, when := g.row(i)
			at, _ := time.Parse(time.RFC3339, when)
			age := ago(at, now)
			lines = append(lines, pad(ansi.Truncate(plain(subject), max(1, w-ansi.StringWidth(age)-2), "…"), w-ansi.StringWidth(age))+kit.Fg(t.Dim).Render(age))
		}
		if g.all == 0 {
			lines = append(lines, kit.Fg(t.Dim).Render("none"))
		}
		lines = append(lines, "")
	}
	lines = append(lines, kit.Fg(t.Dim).Render("as of the last fetch"))
	out.Body = kit.Text(w, lines...)
	return out
}
