package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/ui/kit"
)

const (
	histTime   = "15:04"
	histDate   = "2006-01-02"
	histLabelW = 18 // as wide as the longest kind of step, "back up and link"
	histTimeW  = 5  // "15:04"

	histPanel       = "panel:history"
	histDetailPanel = "panel:historydetail"
	histUndone      = "undone"
)

// historyBackend is what the History screen needs.
type historyBackend interface {
	Activities() ([]app.Activity, int, error)
	CanUndo(x app.Activity, list []app.Activity) string
	Undo(s *app.Snapshot, id string) (*app.Change, error)
}

// historyScreen is what andre changed on this machine, newest first, and the details of the one
// that is selected.
type historyScreen struct {
	s              *shell
	items          []app.Activity // newest first
	bad            int            // lines of the log that could not be read
	err            error          // of the last read
	ready          bool           // the first read is done
	reading, again bool           // a read runs, and another one is wanted after it
	rows           []histRow      // the list: a heading for each day, then its changes
	fromW, sumW    int            // the widest of the columns, so that they line up
	entries        picker
	inDetail       bool // the focus is on the details
	text           scrolled
	undone         map[string]bool // the changes that an undo put back
	why            string          // why the selected change cannot be undone; "" when it can
	asked          int             // the planSeq of the undo that was asked for; 0 for none
}

// histRow is a row of the list: a day, or a change.
type histRow struct {
	heading string // "" for a change
	x       app.Activity
}

// historyMsg is what a read of the log found. It names its screen: a read can end after another
// screen was opened.
type historyMsg struct {
	p    *historyScreen
	list []app.Activity
	bad  int
	err  error
}

// openHistory opens the History screen, which reads the log.
func (s *shell) openHistory() tea.Cmd {
	p := &historyScreen{s: s}
	s.over = p
	return p.read()
}

func (p *historyScreen) title() string { return "History" }

// read reads the log again. It is a command: the log is read on disk, never in update or draw.
func (p *historyScreen) read() tea.Cmd {
	// One at a time, so that the answers come in the order they were asked for.
	if p.reading {
		p.again = true
		return nil
	}
	p.reading, p.again = true, false
	s := p.s
	return func() tea.Msg {
		list, bad, err := s.be.Activities()
		return historyMsg{p, list, bad, err}
	}
}

func (p *historyScreen) looked(msg historyMsg) tea.Cmd {
	p.reading = false
	var next tea.Cmd
	if p.again {
		next = p.read()
	}
	p.err, p.ready = msg.err, true
	if msg.err == nil {
		p.items, p.bad = msg.list, msg.bad
		p.build()
	} else {
		p.s.dropPlan() // an undo that was asked for while the list could be read
		p.asked = 0
	}
	return next
}

// build makes the rows of the list, and keeps the selection on the change it was on.
func (p *historyScreen) build() {
	now := p.s.now()
	today, yesterday := now.Local().Format(histDate), now.Local().AddDate(0, 0, -1).Format(histDate)
	p.rows, p.fromW, p.sumW = nil, 0, 0
	p.undone = map[string]bool{}
	for _, x := range p.items {
		if x.Do == "undo" && !x.Partial {
			p.undone[x.Undoes] = true
		}
	}
	var keys []string
	day := ""
	for _, x := range p.items {
		if d := x.Time.Local().Format(histDate); d != day {
			day = d
			head := d
			switch d {
			case today:
				head = "TODAY"
			case yesterday:
				head = "YESTERDAY"
			}
			p.rows, keys = append(p.rows, histRow{heading: head}), append(keys, "")
		}
		p.rows, keys = append(p.rows, histRow{x: x}), append(keys, "hist:"+x.ID)
		p.fromW = max(p.fromW, ansi.StringWidth(plain(x.From)))
		p.sumW = max(p.sumW, ansi.StringWidth(plain(x.Summary())))
	}
	p.entries.set(keys)
	p.askUndo()
}

// askUndo asks why the selected change cannot be undone. CanUndo reads the whole list, so it is asked
// when the list is read or the selection moves, not in every draw.
func (p *historyScreen) askUndo() {
	p.why = ""
	if x, ok := p.selected(); ok {
		p.why = p.s.be.CanUndo(x, p.items)
	}
}

// selected is the change that the list has selected.
func (p *historyScreen) selected() (app.Activity, bool) {
	if p.entries.key == "" || p.err != nil { // the error is in place of the list
		return app.Activity{}, false
	}
	return p.rows[p.entries.Cursor].x, true
}

func (p *historyScreen) keys() []bind {
	var out []bind
	if p.entries.moves() || p.inDetail && p.text.length > p.text.page {
		out = append(out, bind{key: "↑↓", send: "down", label: "move", about: "move, or scroll the details; also j and k, pgup and pgdn, g and G"})
	}
	if _, ok := p.selected(); ok && p.why == "" {
		out = append(out, bind{key: "enter", label: "undo", about: "undo the selected change: its review opens, and nothing changes until you apply"})
	}
	return append(out,
		bind{key: "tab", label: "details", about: "between the list and the details; d does too"},
		bind{key: "esc", label: "back", about: "back to Machine; nothing is changed", always: true},
	)
}

func (p *historyScreen) update(msg tea.Msg) (tea.Cmd, bool) {
	was := p.entries.key
	cmd, ok := p.handle(msg)
	if p.entries.key != was {
		p.text.offset = 0
		p.askUndo()
	}
	return cmd, ok
}

func (p *historyScreen) handle(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case snapMsg:
		return p.read(), true
	case tea.KeyPressMsg:
		return p.onKey(msg)
	case clickMsg:
		p.onClick(msg)
		return nil, true
	case wheelMsg:
		if msg.panel == histDetailPanel {
			p.text.update(msg)
		} else {
			p.entries.scroll(msg.lines)
		}
		return nil, true
	}
	return nil, false
}

func (p *historyScreen) onKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	switch key := k.String(); key {
	case "esc":
		if p.inDetail {
			p.inDetail = false
			return nil, true
		}
		p.s.dropPlan() // an undo that is still planned does not open over the tab
		return p.s.closeReview(), true
	case "tab", "d":
		if _, ok := p.selected(); !ok {
			return p.s.say("There is no change to show."), true
		}
		p.inDetail = !p.inDetail
	case "enter":
		x, ok := p.selected()
		switch {
		case !ok || p.asked != 0: // nothing is selected, or the undo of it is planned already
			return nil, true
		case p.why != "":
			return p.s.say("cannot undo: " + plain(p.why) + "."), true
		}
		return p.undo(x.ID), true
	default:
		if p.inDetail {
			return nil, p.text.update(k)
		}
		return nil, p.entries.nav(key)
	}
	return nil, true
}

// undo plans the undo of the change id. Its review opens over this screen, and esc or apply goes back
// to it.
func (p *historyScreen) undo(id string) tea.Cmd {
	cmd := p.s.plan(func(snap *app.Snapshot) (*app.Change, error) { return p.s.be.Undo(snap, id) })
	if cmd != nil {
		p.asked = p.s.planSeq
	}
	return cmd
}

func (p *historyScreen) onClick(msg clickMsg) {
	switch {
	case p.entries.pick(msg.id), msg.id == histPanel:
		p.inDetail = false
	case msg.id == histDetailPanel:
		_, p.inDetail = p.selected()
	}
}

func (p *historyScreen) draw(w, h int) kit.Block {
	whole := kit.Rect{W: w, H: h}
	var panels []kit.Panel
	switch {
	case w >= narrowW:
		cols := kit.Split(w, 1, 1)
		panels = []kit.Panel{
			p.listPanel(kit.Rect{W: cols[0], H: h}),
			p.detailPanel(kit.Rect{X: cols[0], W: cols[1], H: h}),
		}
	case p.inDetail:
		panels = []kit.Panel{p.detailPanel(whole)}
	default:
		panels = []kit.Panel{p.listPanel(whole)}
	}
	return kit.Grid(p.s.t, w, h, panels)
}

func (p *historyScreen) listPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	out := kit.Panel{Rect: r, ID: histPanel, Title: fmt.Sprintf("HISTORY %d", len(p.items)), Focused: !p.inDetail}
	switch {
	case p.err != nil:
		out.Body = kit.Text(w, kit.Fg(t.Danger).Render(cleanLines(p.err.Error())), kit.Fg(t.Soft).Render("Fix it, then press r to read it again."))
		return out
	case !p.ready:
		out.Body = kit.Text(w, kit.Fg(t.Dim).Render("Reading the log…"))
		return out
	}
	foot := kit.Block{W: w}
	if p.bad > 0 {
		foot = kit.Text(w, kit.Fg(t.Warn).Render(count(p.bad, "line")+" could not be read"))
	}
	body := kit.Text(w, kit.Fg(t.Dim).Render("Nothing yet. What andre changes on this machine is listed here."))
	if len(p.items) > 0 {
		body = p.entries.view(p.s, w, max(1, h-len(foot.Lines)), !p.inDetail, p.row(w))
	}
	out.Body = kit.Below(body, foot)
	return out
}

// row is the row of the list in a panel w cells wide. The summary goes first when a row is too
// narrow for it, then who did it; the title is cut last.
func (p *historyScreen) row(w int) func(i int, selected bool) kit.Row {
	t := p.s.t
	budget := w - 3 // the marker, a space and the scrollbar
	return func(i int, _ bool) kit.Row {
		if p.rows[i].heading != "" {
			return kit.Row{Left: kit.Bold(t.Title).Render(p.rows[i].heading)}
		}
		x := p.rows[i].x
		title := plain(x.Title)
		undone := p.undone[x.ID]
		lead := histTimeW + 2 // the time, and its gap
		soft, dim := t.Soft, t.Dim
		if undone {
			lead += ansi.StringWidth(histUndone) + 2
		}
		from := pad(plain(x.From), p.fromW)
		right := ""
		for _, cand := range []string{from + "  " + pad(plain(x.Summary()), p.sumW), from} {
			if lead+ansi.StringWidth(title)+2+ansi.StringWidth(cand) <= budget {
				right = cand
				break
			}
		}
		leftW := budget - lead
		if right != "" {
			leftW -= ansi.StringWidth(right) + 2
		}
		left := kit.Fg(t.Dim).Render(x.Time.Local().Format(histTime)) + "  "
		name := ansi.Truncate(title, max(1, leftW), "…")
		if undone {
			left += kit.Fg(dim).Render(histUndone) + "  "
			name, soft = kit.Fg(dim).Render(name), dim
		}
		row := kit.Row{Left: left + name, ID: p.entries.keys[i]}
		if right != "" {
			row.Right = kit.Fg(soft).Render(right)
		}
		return row
	}
}

func (p *historyScreen) detailPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	out := kit.Panel{Rect: r, ID: histDetailPanel, Title: "SELECTED", Focused: p.inDetail}
	x, ok := p.selected()
	if !ok {
		out.Body = kit.Text(w, kit.Fg(t.Dim).Render("Nothing is selected."))
		return out
	}
	out.Title = plain(x.Title)
	out.Body = p.text.draw(kit.Text(w, p.details(x)...), w, h)
	if p.text.length > p.text.page {
		out.Note = fmt.Sprintf("%d-%d of %d", p.text.offset+1, min(p.text.offset+p.text.page, p.text.length), p.text.length)
	}
	return out
}

// details is what the panel says about a change: when and by whom, then each part that it has.
func (p *historyScreen) details(x app.Activity) []string {
	t, s := p.s.t, p.s
	labelW := histLabelW
	line := func(name, text string) string { return kit.Fg(t.Dim).Render(pad(name, labelW)) + text }
	var out []string
	section := func(name string) { out = append(out, "", kit.Bold(t.Title).Render(name)) }
	out = append(out, histWhen(x.Time, s.now())+", "+histBy(x.From), plain(x.Summary()))
	if x.Partial {
		out = append(out, kit.Fg(t.Warn).Render("Not finished: some of it stayed."))
	}
	if p.why != "" {
		out = append(out, kit.Fg(t.Dim).Render("cannot undo: "+plain(p.why)))
	} else {
		out = append(out, kit.Fg(t.Soft).Render("enter: undo"))
	}
	if len(x.Steps) > 0 {
		section("LINKS")
		labelW = 0 // as narrow as these steps allow: the paths need the room
		for _, st := range x.Steps {
			labelW = max(labelW, ansi.StringWidth(plain(st.Kind))+2)
		}
		for _, st := range x.Steps {
			out = append(out, line(plain(st.Kind), plain(s.be.Short(st.Target))))
		}
	}
	labelW = histLabelW
	if len(x.Files) > 0 {
		section("FILES")
		switch {
		case x.Do == "import":
			out = append(out, "into "+plain(x.Package))
		case x.To != "":
			out = append(out, "from "+plain(x.Package)+" to "+plain(x.To))
		case x.Package != "":
			out = append(out, "from "+plain(x.Package))
		}
		for _, f := range x.Files {
			if !strings.HasPrefix(f, "/") { // the file of a skill has its whole path
				f = "~/" + f
			}
			out = append(out, plain(s.be.Short(f)))
		}
	}
	if x.Before.Profile != x.After.Profile || x.ProfileBefore != nil || x.ProfileAfter != nil {
		section("PROFILE")
		if x.Before.Profile != x.After.Profile {
			out = append(out, line("profile", orNoneWord(x.Before.Profile)+" → "+orNoneWord(x.After.Profile)))
		}
		if x.ProfileBefore != nil || x.ProfileAfter != nil {
			out = append(out, line("before", profileWords(x.ProfileBefore)), line("after", profileWords(x.ProfileAfter)))
		}
	}
	if !slices.Equal(x.Before.Extras, x.After.Extras) {
		section("EXTRAS")
		out = append(out, line("extras", orNoneWord(strings.Join(x.Before.Extras, ", "))+" → "+orNoneWord(strings.Join(x.After.Extras, ", "))))
	}
	if len(x.Saved) > 0 {
		section("BACKUP")
		for _, sv := range x.Saved {
			out = append(out, plain(s.be.Short(sv.Path)))
			if x.Backup != "" {
				out = append(out, "  in "+plain(s.be.Short(x.Backup)))
			}
		}
	}
	if x.Trash != "" {
		section("TRASH")
		out = append(out, plain(s.be.Short(x.Trash)))
	}
	if x.Commit != "" {
		section("COMMIT")
		out = append(out, plain(x.Commit))
	}
	return out
}

// histWhen is the time of a change for people: the clock, and today or yesterday for those days.
func histWhen(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	switch at.Format(histDate) {
	case now.Format(histDate):
		return at.Format(histTime) + " today"
	case now.AddDate(0, 0, -1).Format(histDate):
		return at.Format(histTime) + " yesterday"
	}
	return at.Format(histDate + " " + histTime)
}

// histBy says who made a change: the interface, or a command.
func histBy(from string) string {
	switch from {
	case "tui":
		return "in the interface"
	case "command":
		return "by a command"
	}
	return "by " + plain(from)
}

// orNoneWord is "none" for a value that is empty.
func orNoneWord(s string) string {
	if s == "" {
		return "none"
	}
	return plain(s)
}

// profileWords is a profile as it was saved: its name, and what it includes and holds.
func profileWords(e *app.ProfileEdit) string {
	if e == nil {
		return "none"
	}
	parts := []string{plain(e.Name)}
	if len(e.Includes) > 0 {
		parts = append(parts, "includes "+plain(strings.Join(e.Includes, ", ")))
	}
	if len(e.Packages) > 0 {
		parts = append(parts, "packages "+plain(strings.Join(e.Packages, ", ")))
	}
	return strings.Join(parts, "; ")
}
