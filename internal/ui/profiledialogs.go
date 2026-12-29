package ui

import (
	"errors"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"andre/internal/app"
	"andre/internal/ui/kit"
)

// askUnsaved asks what to do with unsaved changes before then happens.
func (p *profilesTab) askUnsaved(then func() tea.Cmd) *choice {
	t := p.s.t
	lines := []string{plain(p.edit.Name) + " has changes that are not saved:"}
	diff := func(what string, now, was []string) {
		not := func(all, in []string) string {
			return plain(strings.Join(slices.DeleteFunc(slices.Clone(all), func(n string) bool { return slices.Contains(in, n) }), ", "))
		}
		if in := not(now, was); in != "" {
			lines = append(lines, "  "+what+" added: "+in)
		}
		if out := not(was, now); out != "" {
			lines = append(lines, "  "+what+" taken out: "+out)
		}
	}
	diff("includes", p.edit.Includes, p.base.Includes)
	diff("packages", p.edit.Packages, p.base.Packages)
	if p.gone {
		lines = append(lines, "", kit.Fg(t.Warn).Render("It is no longer in andre.yml: Save puts it back."))
	}
	options := []option{
		{"w", actSave, func() tea.Cmd { return p.save(then) }},
		{"d", actDropChanges, func() tea.Cmd { return tea.Batch(p.drop(), then()) }},
		{"esc", actStay, nil},
	}
	at := 0
	if p.err != nil {
		lines = append(lines, "", kit.Fg(t.Danger).Render(plain(p.cannotSave())))
		options, at = options[1:], 1
	}
	return &choice{s: p.s, title: "SAVE " + upper(plain(p.edit.Name)) + " FIRST?", lines: lines, options: options, at: at}
}

// profileName asks the name of a new profile, or a new name for one.
type profileName struct {
	p     *profilesTab
	old   string // "" makes a new one
	like  string // the profile that a new one can start as
	in    textinput.Model
	start picker // of a new one: empty, or the same as like
	busy  bool
	err   error
}

func newProfileName(p *profilesTab, old string) *profileName {
	d := &profileName{p: p, old: old, in: textinput.New()}
	d.in.Prompt = ""
	d.in.CharLimit = 64
	d.in.Focus()
	if old != "" {
		d.in.SetValue(old)
		d.in.CursorEnd()
		return d
	}
	keys := []string{"profiles:start/empty"}
	if d.like = p.edit.Name; d.like != "" {
		keys = append(keys, "profiles:start/same")
	}
	d.start.set(keys)
	return d
}

func (d *profileName) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case clickMsg:
		d.start.pick(msg.id)
		return nil, true
	case wheelMsg:
		return nil, true
	case tea.KeyPressMsg:
		if d.busy {
			return nil, true
		}
		switch key := msg.String(); key {
		case "esc":
			d.p.s.dlg = nil
			return nil, true
		case "enter":
			return d.done(), true
		case "up", "down":
			d.start.nav(key)
			return nil, true
		}
		d.err = nil
	}
	var cmd tea.Cmd
	d.in, cmd = d.in.Update(msg)
	return cmd, true
}

func (d *profileName) done() tea.Cmd {
	name := strings.TrimSpace(d.in.Value())
	if name == "" {
		d.err = errors.New("type a name first")
		return nil
	}
	if name == d.old {
		d.p.s.dlg = nil
		return nil
	}
	e := app.ProfileEdit{}
	what, from := "new", d.old
	if d.old != "" {
		what = "rename"
	} else if d.start.key == "profiles:start/same" {
		from = d.like
	}
	if x, ok := d.p.find(from); ok {
		e = editOf(x)
	}
	e.Name = name
	d.busy, d.err = true, nil
	return d.p.write(profileSavedMsg{what: what, old: d.old, edit: e})
}

func (d *profileName) draw() kit.Dialog {
	s, t := d.p.s, d.p.s.t
	title, yes := "NEW PROFILE", actCreate
	if d.old != "" {
		title, yes = "RENAME "+upper(plain(d.old)), actRename.as(kit.Accent)
	}
	return kit.Dialog{Theme: t, Title: title, Width: 60,
		Body: func(w, h int) kit.Block {
			text, hint := lipgloss.NewStyle().Foreground(t.Text), lipgloss.NewStyle().Foreground(t.Dim)
			state := textinput.StyleState{Text: text, Placeholder: hint, Suggestion: hint, Prompt: text}
			d.in.SetStyles(textinput.Styles{Focused: state, Blurred: state, Cursor: textinput.CursorStyle{Color: t.Accent}})
			d.in.SetWidth(max(1, w-7))
			out := kit.Block{W: w, Lines: []string{kit.Bold(t.Accent).Render("name  ") + d.in.View()}}.Fit(w)
			if d.err != nil {
				out = kit.Below(out, kit.Text(w, kit.Fg(t.Danger).Render(plain(d.err.Error()))))
			}
			if d.old == "" {
				out = kit.Below(out, kit.Text(w, "", kit.Fg(t.Dim).Render("↑↓ choose how it starts")),
					d.start.view(s, w, len(d.start.keys), true, func(i int, _ bool) kit.Row {
						row := kit.Row{ID: d.start.keys[i], Left: "empty"}
						if i == 1 {
							row.Left = "same as " + plain(d.like)
						}
						return row
					}))
			} else {
				out = kit.Below(out, kit.Text(w, "", kit.Fg(t.Soft).Render(
					"Profiles that include it follow. Another machine that uses it must choose it again.")))
			}
			return out
		},
		Buttons: []kit.Button{s.button("enter", yes, d.busy), s.button("esc", actCancel, false)},
	}
}
