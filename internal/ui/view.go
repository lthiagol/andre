package ui

import (
	"strings"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/ui/kit"
)

const (
	toastID = "toast"
	roomyH  = 30 // from it a blank row parts the tabs from the panels
)

func (m Model) View() tea.View {
	v := tea.NewView(m.screenBlock().String())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.KeyboardEnhancements.ReportEventTypes = true // a held key then says so, where the terminal can
	v.WindowTitle = "andre"
	if !m.o.NoColor {
		v.BackgroundColor = m.t.Bg
	}
	return v
}

// screenBlock is the whole screen. It is drawn once per update.
func (s *shell) screenBlock() kit.Block {
	if s.drawn == nil {
		b := s.drawAll()
		s.drawn = &b
	}
	return *s.drawn
}

func (s *shell) drawAll() kit.Block {
	if kit.TooSmall(s.w, s.h) {
		note := ""
		if s.unsaved() {
			note = "There are unsaved changes. ctrl+c quits without them."
		}
		return kit.Small(s.t, s.w, s.h, note)
	}
	w, h := kit.BodySize(s.w, s.h)
	gap := kit.Block{W: w}
	if s.h >= roomyH {
		gap = kit.Text(w, "")
	}
	h -= len(gap.Lines)
	body := s.body(w, h) // first: which keys work depends on the layout
	var keys []kit.Key
	for _, b := range s.binds() {
		if b.label != "" {
			keys = append(keys, b.bar())
		}
	}
	state, tone := s.state()
	head := kit.Header{Icon: s.icons.App, Version: s.o.Version, Machine: s.o.Machine, State: state, Tone: tone}
	out := kit.Frame(s.t, s.w, s.h, head, s.tabBar(), kit.Below(gap, body), keys)
	out = s.toast(out, h)
	switch {
	case s.applying != nil:
		return kit.Over(out, s.progress())
	case s.dlg != nil:
		return kit.Over(out, s.dlg.draw())
	}
	return out
}

// binds are the keys that work now: the screen's, then the ones that always do.
func (s *shell) binds() []bind {
	var out []bind
	if s.usable() {
		out = append(out, s.current().keys()...)
	}
	taken := map[string]bool{}
	for _, b := range out {
		taken[b.key] = true
	}
	screen, _ := s.current().(taker)
	for _, b := range s.globals() {
		if screen != nil && s.usable() && screen.takes(b.key) {
			if b.key != "q" {
				continue
			}
			b = bind{key: "ctrl+c", label: "quit", about: "quit", always: true}
		}
		if !taken[b.key] {
			out = append(out, b)
		}
	}
	return out
}

func (s *shell) tabBar() []kit.Tab {
	if s.settingUp() {
		return nil
	}
	icons := []string{s.icons.Machine, s.icons.Packages, s.icons.Profiles, s.icons.Files}
	var out []kit.Tab
	for i, t := range s.tabs {
		label := t.title()
		if s.o.NoColor && i == s.tab {
			label = "[" + label + "]"
		}
		out = append(out, kit.Tab{ID: "tab:" + string(rune('1'+i)), Icon: icons[i], Label: label, Current: i == s.tab})
	}
	return out
}

func (s *shell) body(w, h int) kit.Block {
	fill := func(title string, lines ...string) kit.Block {
		box := kit.Rect{W: w, H: h}
		iw, _ := box.Inner()
		return kit.Grid(s.t, w, h, []kit.Panel{{Rect: box, Title: title, Body: kit.Text(iw, lines...), Tone: s.t.Title}})
	}
	switch {
	case s.over != nil:
	case s.loadErr != nil:
		return fill("CANNOT READ THIS MACHINE", kit.Fg(s.t.Danger).Render(plain(s.loadErr.Error())), "",
			kit.Fg(s.t.Soft).Render("Fix it, then press r to read it again."))
	case s.snap == nil || !s.snap.SetUp:
		return fill("", kit.Fg(s.t.Dim).Render("Reading this machine…"))
	}
	return s.current().draw(w, h)
}

func (s *shell) spinner() string {
	frames := spinner.MiniDot.Frames
	return frames[s.frame%len(frames)]
}

// toast draws the message at the bottom right of the body, which is h lines high.
func (s *shell) toast(base kit.Block, h int) kit.Block {
	if s.msg.text == "" {
		return base
	}
	const longest = 72
	text, tone, title := s.msg.text, s.t.OK, ""
	if s.msg.err {
		tone, title = s.t.Danger, "IT DID NOT WORK"
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = kit.Fg(tone).Render(plain(lines[i]))
	}
	iw := min(s.w-4, max(widest(longest, strings.Split(text, "\n")), ansi.StringWidth(title)+2))
	body := kit.Text(iw, lines...)
	box := kit.Rect{W: iw + 4, H: min(h, len(body.Lines)+2)}
	drawn := kit.Grid(s.t, box.W, box.H, []kit.Panel{{Rect: box, ID: toastID, Title: title, Body: body, Focused: true, Tone: tone}})

	x, y := base.W-box.W, len(base.Lines)-1-box.H
	base.Lines = append([]string(nil), base.Lines...)
	for i, line := range drawn.Lines {
		left := ansi.Truncate(base.Lines[y+i], x, "")
		base.Lines[y+i] = pad(left, x) + line
	}
	base.Hits = append(append([]kit.Hit(nil), base.Hits...), kit.Hit{ID: toastID, X: x, Y: y, W: box.W, H: box.H, Z: kit.ButtonZ})
	return base
}
