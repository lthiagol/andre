package ui

import (
	tea "charm.land/bubbletea/v2"

	"andre/internal/ui/kit"
)

// option is one answer of a choice. A nil do only closes the dialog.
type option struct {
	key string
	act action
	do  func() tea.Cmd
}

// choice asks for one of a few answers. Enter takes the marked one, which starts at at: for
// something that destroys, that is the answer that changes nothing.
type choice struct {
	s       *shell
	title   string
	lines   []string
	options []option // one of them has the key esc
	at      int
	danger  bool
	text    scrolled
}

func (d *choice) update(msg tea.Msg) (tea.Cmd, bool) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		d.text.update(msg)
		return nil, true
	}
	key, n := k.String(), len(d.options)
	switch key {
	case "left", "shift+tab":
		d.at = (d.at + n - 1) % n
		return nil, true
	case "right", "tab":
		d.at = (d.at + 1) % n
		return nil, true
	case "enter":
		key = d.options[d.at].key
	}
	for _, o := range d.options {
		if o.key != key {
			continue
		}
		d.s.dlg = nil
		if o.do == nil {
			return nil, true
		}
		return o.do(), true
	}
	return nil, d.text.update(msg)
}

func (d *choice) draw() kit.Dialog {
	t := d.s.t
	var buttons []kit.Button
	for i, o := range d.options {
		b := d.s.button(o.key, o.act, false)
		if i == d.at {
			b.Icon = d.s.icons.Selected + " " + b.Icon
		}
		buttons = append(buttons, b)
	}
	out := kit.Dialog{Theme: t, Title: d.title, Width: 72, Buttons: buttons,
		Body: func(w, h int) kit.Block {
			hint := kit.Text(w, "", kit.Fg(t.Dim).Render("←→ choose   enter go on   esc cancel"))
			if h < 8 {
				hint = kit.Block{W: w}
			}
			return kit.Below(d.text.draw(kit.Text(w, d.lines...), w, max(1, h-len(hint.Lines))), hint)
		}}
	if d.danger {
		out.Tone = t.Danger
	}
	return out
}
