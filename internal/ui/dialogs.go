package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/repo"
	"andre/internal/ui/kit"
)

// closes reports a key that only closes a dialog.
func closes(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyPressMsg)
	return ok && k.String() == "esc"
}

// cleanLines is plain for a text of more than one line, such as git's.
func cleanLines(text string) string {
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = plain(lines[i])
	}
	return strings.Join(lines, "\n")
}

// scrolled is a text that may be longer than its dialog.
type scrolled struct{ offset, page, length int }

func (x *scrolled) update(msg tea.Msg) bool {
	delta := 0
	switch msg := msg.(type) {
	case wheelMsg:
		delta = msg.lines
	case tea.KeyPressMsg:
		var ok bool
		delta, ok = map[string]int{"up": -1, "k": -1, "down": 1, "j": 1, "pgup": -max(1, x.page-1), "pgdown": max(1, x.page-1),
			"home": -x.length, "g": -x.length, "end": x.length, "G": x.length}[msg.String()]
		if !ok {
			return false
		}
	default:
		return false
	}
	x.offset += delta
	x.fit()
	return true
}

func (x *scrolled) fit() { x.offset = min(max(0, x.offset), max(0, x.length-x.page)) }

func (x *scrolled) draw(body kit.Block, w, h int) kit.Block {
	x.page, x.length = h, len(body.Lines)
	x.fit()
	return body.Window(x.offset, w, min(h, x.length))
}

// help lists the keys that work on the screen under it.
type help struct {
	s     *shell
	title string
	binds []bind
	text  scrolled
}

func newHelp(s *shell) *help {
	title := "KEYS"
	if s.usable() {
		title = "KEYS  " + s.current().title()
	}
	return &help{s: s, title: title, binds: s.binds()}
}

func (d *help) update(msg tea.Msg) (tea.Cmd, bool) {
	if d.text.update(msg) {
		return nil, true
	}
	if k, ok := msg.(tea.KeyPressMsg); ok {
		if key := k.String(); key != "esc" && key != "?" && key != "enter" {
			return nil, false
		}
		d.s.dlg = nil
	}
	return nil, true
}

func (d *help) draw() kit.Dialog {
	t := d.s.t
	return kit.Dialog{Theme: t, Title: d.title, Width: 70,
		Body: func(w, h int) kit.Block {
			keyW, out := 0, kit.Block{W: w}
			for _, b := range d.binds {
				keyW = max(keyW, ansi.StringWidth(b.key))
			}
			for _, b := range d.binds {
				about := b.about
				if about == "" {
					about = b.label
				}
				out = kit.Below(out, kit.Beside(kit.Text(keyW+3, kit.Bold(t.Text).Render(b.key)), kit.Text(max(1, w-keyW-3), about)))
			}
			return d.text.draw(kit.Below(out, kit.Text(w, "", kit.Fg(t.Dim).Render("andre "+d.s.o.Version))), w, h)
		},
		Buttons: []kit.Button{d.s.button("esc", actClose, false)},
	}
}

// themes is the theme picker: it shows each theme while moving.
type themes struct {
	s    *shell
	list picker
}

func newThemes(s *shell) *themes {
	d := &themes{s: s}
	var keys []string
	for _, t := range kit.Themes {
		keys = append(keys, "theme:"+t.Name)
	}
	d.list.key = "theme:" + s.t.Name
	d.list.set(keys)
	return d
}

func (d *themes) name() string { return strings.TrimPrefix(d.list.key, "theme:") }

func (d *themes) update(msg tea.Msg) (tea.Cmd, bool) {
	if closes(msg) {
		d.s.dlg = nil
		d.s.useTheme(d.s.theme)
		return nil, true
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if msg.String() == "enter" {
			d.s.dlg = nil
			return d.s.saveTheme(d.name()), true
		}
		if !d.list.nav(msg.String()) {
			return nil, false
		}
	case wheelMsg:
		d.list.move(map[bool]int{true: 1, false: -1}[msg.lines > 0])
	case clickMsg:
		if d.list.pick(msg.id) && msg.again {
			d.s.dlg = nil
			return d.s.saveTheme(d.name()), true
		}
	}
	d.s.useTheme(d.name())
	return nil, true
}

func (d *themes) draw() kit.Dialog {
	t := d.s.t
	return kit.Dialog{Theme: t, Title: "THEME", Width: 40,
		Body: func(w, h int) kit.Block {
			return d.list.view(d.s, w, min(h, len(kit.Themes)), true, func(i int, _ bool) kit.Row {
				row := kit.Row{ID: d.list.keys[i], Left: kit.Themes[i].Name}
				saved := d.s.theme
				if saved == "" {
					saved = kit.DefaultTheme
				}
				if kit.Themes[i].Name == saved {
					row.Right = kit.Fg(t.Soft).Render("in use")
				}
				return row
			})
		},
		Buttons: []kit.Button{d.s.button("enter", actUse, false), d.s.button("esc", actCancel, false)},
	}
}

// profiles chooses the profile of this machine. The choice opens a review.
type profiles struct {
	s    *shell
	list picker
	all  []app.Profile // as they were when it opened
}

func newProfiles(s *shell) *profiles {
	d := &profiles{s: s, all: s.snap.Profiles}
	keys := make([]string, len(d.all))
	for i, p := range d.all {
		keys[i] = "profile:" + p.Name
	}
	if name := s.snap.Config.Profile; name != "" {
		d.list.key = "profile:" + name
	} else {
		d.list.key = "profile:" + s.o.Machine // a profile is often named after its machine
	}
	d.list.set(keys)
	return d
}

// broken is why a profile cannot be used here. Packages the repo does not have are skipped, unless
// none is left.
func broken(p app.Profile) error {
	if p.Err != nil {
		return p.Err
	}
	if p.Clash != nil {
		return errors.New(clashWords(p.Clash.Error()))
	}
	if len(p.Entries) > 0 && len(missingOf(p.Entries)) == len(p.Entries) {
		return fmt.Errorf("none of the packages of %s are in the repo", p.Name)
	}
	return nil
}

// missingOf lists the packages of entries that the repo does not have.
func missingOf(entries []repo.Entry) []string {
	var out []string
	for _, e := range entries {
		if e.Missing {
			out = append(out, e.Package)
		}
	}
	return out
}

func (d *profiles) selected() (app.Profile, bool) {
	if d.list.key == "" {
		return app.Profile{}, false
	}
	return d.all[d.list.Cursor], true
}

func (d *profiles) update(msg tea.Msg) (tea.Cmd, bool) {
	if closes(msg) {
		d.s.dlg = nil
		return nil, true
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if msg.String() == "enter" {
			return d.use(), true
		}
		return nil, d.list.nav(msg.String())
	case wheelMsg:
		d.list.scroll(msg.lines)
	case clickMsg:
		if d.list.pick(msg.id) && msg.again {
			return d.use(), true
		}
	}
	return nil, true
}

func (d *profiles) use() tea.Cmd {
	p, ok := d.selected()
	if !ok || broken(p) != nil {
		return nil
	}
	d.s.dlg = nil
	be := d.s.be
	return d.s.plan(func(s *app.Snapshot) (*app.Change, error) { return be.Use(s, p.Name) })
}

func (d *profiles) draw() kit.Dialog {
	t := d.s.t
	p, ok := d.selected()
	usable := ok && broken(p) == nil
	names := make([]string, len(d.all))
	for i, x := range d.all {
		names[i] = plain(x.Name)
	}
	return kit.Dialog{Theme: t, Title: "PROFILE OF " + upper(plain(d.s.o.Machine)), Width: 72,
		Body: func(w, h int) kit.Block {
			if len(d.all) == 0 {
				return kit.Text(w, "The repo has no profiles yet: make one on the Profiles tab.")
			}
			about := "Enter shows what would change."
			switch {
			case ok && !usable:
				about = kit.Fg(t.Danger).Render(plain("This one cannot be used: " + broken(p).Error()))
			case ok && len(missingOf(p.Entries)) > 0:
				about = kit.Fg(t.Warn).Render(plain("Not in the repo, so skipped: " + strings.Join(missingOf(p.Entries), ", ") + "."))
			}
			foot := kit.Text(w, "", about)
			nameW := widest(max(10, w/3), names)
			rows := d.list.view(d.s, w, min(len(d.all), max(1, h-len(foot.Lines))), true, func(i int, _ bool) kit.Row {
				x := d.all[i]
				row := kit.Row{ID: d.list.keys[i], Left: pad(ansi.Truncate(names[i], nameW, "…"), nameW)}
				if err := broken(x); err != nil {
					row.Left = kit.Fg(t.Dim).Render(row.Left)
					row.Right = kit.Fg(t.Danger).Render(brokenWord(x))
					return row
				}
				row.Left += "  " + pad(count(len(x.Entries), "package"), 11)
				if len(x.Includes) > 0 {
					row.Left += "  " + kit.Fg(t.Soft).Render("includes "+plain(strings.Join(x.Includes, ", ")))
				}
				if x.Active {
					row.Right = kit.Fg(t.OK).Render("active")
				}
				return row
			})
			return kit.Below(rows, foot)
		},
		Buttons: []kit.Button{d.s.button("enter", actUseHere, !usable), d.s.button("esc", actCancel, false)},
	}
}

func brokenWord(p app.Profile) string {
	switch {
	case p.Err != nil:
		return "error"
	case p.Clash != nil:
		return "clash"
	}
	return "packages missing"
}

// note is a message that must be seen, with an optional next step.
type note struct {
	s     *shell
	title string
	lines []string
	text  scrolled
	yes   action // the button of enter; without a word enter closes
	do    func() tea.Cmd
	close func() tea.Cmd
}

func (d *note) update(msg tea.Msg) (tea.Cmd, bool) {
	if d.text.update(msg) {
		return nil, true
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil, true
	}
	do := d.close
	switch k.String() {
	case "esc":
	case "enter":
		if d.yes.word != "" {
			do = d.do
		}
	default:
		return nil, false
	}
	d.s.dlg = nil
	if do == nil {
		return nil, true
	}
	return do(), true
}

func (d *note) draw() kit.Dialog {
	buttons := []kit.Button{d.s.button("esc", actClose, false)}
	if d.yes.word != "" {
		buttons = slices.Insert(buttons, 0, d.s.button("enter", d.yes, false))
	}
	return kit.Dialog{Theme: d.s.t, Title: d.title, Width: 76, Tone: d.s.t.Danger, Buttons: buttons,
		Body: func(w, h int) kit.Block { return d.text.draw(kit.Text(w, d.lines...), w, h) }}
}

// newOutdated is for a plan that was not started: something changed after it was made.
func newOutdated(s *shell, msg appliedMsg) *note {
	return &note{s: s, title: "THE PLAN IS OUT OF DATE", yes: actPlanAgain,
		lines: append([]string{cleanLines(msg.err.Error())}, s.leftWords(msg.rep, "")...),
		do:    func() tea.Cmd { return s.planAgain(msg.change, msg.plan) },
		close: func() tea.Cmd { s.held = true; return s.closeReview() },
	}
}

// newFailure is for a plan that stopped halfway. The error says what was put back.
func newFailure(s *shell, msg appliedMsg) *note {
	lines := []string{cleanLines(msg.err.Error())}
	if n := len(msg.rep.Done); n > 0 {
		lines = append(lines, "", count(n, "change")+" stayed:")
		for _, step := range msg.rep.Done {
			lines = append(lines, "  "+plain(s.be.Short(step.Target)))
		}
	}
	if msg.rep.Backup != "" {
		lines = append(lines, "", "Backup: "+plain(s.be.Short(msg.rep.Backup)))
	}
	return &note{s: s, title: "IT DID NOT WORK", lines: append(lines, s.leftWords(msg.rep, "")...)}
}

// leftWords names the files that an interrupted run or a late change left in a backup, after the
// lines in before. Without such files there are none at all.
func (s *shell) leftWords(rep link.Report, before ...string) []string {
	lines := before
	if len(rep.Moved) > 0 {
		lines = append(lines, "These files could not go back to their place, and are kept here:")
		for _, path := range rep.Moved {
			lines = append(lines, "  "+plain(s.be.Short(path)))
		}
	}
	if rep.BadJournal != "" {
		if len(rep.Moved) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "The notes of an interrupted run cannot be read: look for files named .andre-*.tmp. The notes are here:",
			"  "+plain(s.be.Short(rep.BadJournal)))
	}
	if len(lines) == len(before) {
		return nil
	}
	return lines
}

// progress is the dialog of a plan that is running.
func (s *shell) progress() kit.Dialog {
	p, t := *s.applying, s.t
	var buttons []kit.Button
	if p.stop != nil {
		buttons = []kit.Button{s.button("esc", actStop, p.stopping)}
	}
	return kit.Dialog{Theme: t, Buttons: buttons, Title: upper(plain(p.title)), Width: 60, Body: func(w, _ int) kit.Block {
		file, tally := "starting…", ""
		if p.total > 0 {
			file, tally = plain(s.be.Short(p.step.Target)), fmt.Sprintf("%d of %d", p.done, p.total)
		}
		out := kit.Below(kit.Bar(t, w, p.done, p.total), kit.Text(w, tally, kit.Fg(t.Soft).Render(ansi.Truncate(file, w, "…"))))
		if p.stopping {
			out = kit.Below(out, kit.Text(w, kit.Fg(t.Waiting).Render("Stopping. What was copied goes out again…")))
		}
		if s.quitting {
			out = kit.Below(out, kit.Text(w, kit.Fg(t.Warn).Render("andre quits when this is done.")))
		}
		return out
	}}
}
