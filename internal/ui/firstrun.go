package ui

import (
	"context"
	"errors"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"andre/internal/app"
	"andre/internal/ui/kit"
)

const defaultFolder = "~/dotfiles"

// startWay is one way to set a machine up.
type startWay struct {
	name, about string
	act         action
	doing       string   // while it runs
	fields      []string // names in firstRun.inputs
}

var startWays = []startWay{
	{"New repo", "start clean and bring your files in", actCreate, "Making the repo", []string{"folder", "remote"}},
	{"Clone", "use the repo you already have on another machine", actClone, "Cloning", []string{"url", "folder"}},
	{"Open", "use a stow-style folder on this disk", actOpen, "Opening the folder", []string{"folder"}},
}

// firstRun gives a machine without a config.yml its repo.
type firstRun struct {
	s      *shell
	ways   picker
	inputs map[string]*textinput.Model
	field  int // the field with the focus, from 1; 0 is the list of ways

	stop func() // not nil while it runs
	err  error
}

// setUpMsg is the end of a set up.
type setUpMsg struct {
	rep app.InitReport
	err error
}

func newFirstRun(s *shell) *firstRun {
	f := &firstRun{s: s, inputs: map[string]*textinput.Model{}}
	var keys []string
	for _, w := range startWays {
		keys = append(keys, "start:"+w.name)
	}
	f.ways.set(keys)
	for name, hint := range map[string]string{
		"folder": defaultFolder, "remote": "optional, a git URL", "url": "git@host:you/dotfiles.git",
	} {
		in := textinput.New()
		in.Prompt, in.Placeholder = "", hint
		f.inputs[name] = &in
	}
	f.inputs["folder"].SetValue(defaultFolder)
	return f
}

func (f *firstRun) title() string { return "Welcome" }

func (f *firstRun) way() startWay { return startWays[f.ways.Cursor] }

func (f *firstRun) keys() []bind {
	if f.stop != nil {
		return []bind{{key: "esc", label: "stop", about: "stop; nothing is set up", always: true}}
	}
	out := []bind{
		{key: "↑↓", send: "down", label: "move", about: "choose a way to start"},
		{key: "tab", label: "field", about: "the next field"},
		{key: "enter", label: strings.ToLower(f.way().act.word), about: "go on with the chosen way", always: true},
	}
	if f.field > 0 {
		out = append(out, bind{key: "esc", label: "leave field", about: "back to the choices"})
	}
	return out
}

// takes: a field gets every letter, and while it runs only esc does something.
func (f *firstRun) takes(string) bool { return f.stop != nil || f.field > 0 }

// focus moves to a field, or to the choices with 0.
func (f *firstRun) focus(i int) {
	for _, in := range f.inputs {
		in.Blur()
	}
	n := len(f.way().fields) + 1
	f.field = (i + n) % n
	if f.field > 0 {
		in := f.inputs[f.way().fields[f.field-1]]
		in.Focus()
		in.CursorEnd()
	}
}

func (f *firstRun) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case setUpMsg:
		return f.ended(msg), true
	case tea.KeyPressMsg:
		return f.onKey(msg)
	case clickMsg:
		if f.stop != nil {
			return nil, true
		}
		if f.ways.pick(msg.id) {
			// A second click goes on to the fields: making a repo needs its button.
			f.focus(0)
			if msg.again {
				f.focus(1)
			}
			f.err = nil
		}
		for i, name := range f.way().fields {
			if msg.id == "field:"+name {
				f.focus(i + 1)
			}
		}
	case wheelMsg:
	default:
		// A paste, or the answer to a paste that the field asked for.
		if f.field == 0 || f.stop != nil {
			return nil, false
		}
		return f.edit(msg), true
	}
	return nil, true
}

func (f *firstRun) edit(msg tea.Msg) tea.Cmd {
	in := f.inputs[f.way().fields[f.field-1]]
	next, cmd := in.Update(msg)
	*in = next
	return cmd
}

func (f *firstRun) onKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	key := k.String()
	if f.stop != nil {
		if key == "esc" {
			f.stop()
		}
		return nil, true
	}
	switch key {
	case "tab":
		f.focus(f.field + 1)
	case "shift+tab":
		f.focus(f.field - 1)
	case "enter":
		return f.start(), true
	case "esc":
		f.focus(0)
	case "up", "down":
		f.ways.nav(key)
		f.focus(0)
		f.err = nil
	default:
		if f.field > 0 {
			return f.edit(k), true
		}
		if !f.ways.nav(key) {
			return nil, false
		}
		f.err = nil
	}
	return nil, true
}

func (f *firstRun) value(name string) string { return strings.TrimSpace(f.inputs[name].Value()) }

func (f *firstRun) start() tea.Cmd {
	folder := f.value("folder")
	if folder == "" {
		folder = defaultFolder
	}
	s, name := f.s, f.way().name
	if name == "Clone" && f.value("url") == "" {
		f.err = errors.New("type the URL of your repo first")
		f.focus(1)
		return nil
	}
	o := app.InitOptions{Folder: folder}
	switch name {
	case "New repo":
		o.Remote = f.value("remote")
	case "Clone":
		o.Clone = f.value("url")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	f.stop, f.err = cancel, nil
	return func() tea.Msg {
		var out setUpMsg
		// The program waits for this: a clone that is stopped cleans up after itself.
		ran := s.work.do(func() {
			defer cancel()
			if name == "Open" {
				out.rep, out.err = s.be.Open(ctx, o.Folder)
			} else {
				out.rep, out.err = s.be.Init(ctx, o)
			}
			if out.err != nil && ctx.Err() != nil {
				out.err = errors.New("stopped: this machine is not set up")
			}
		})
		if !ran {
			return nil
		}
		return out
	}
}

func (f *firstRun) ended(msg setUpMsg) tea.Cmd {
	f.stop = nil
	if msg.err != nil {
		f.err = msg.err
		return nil
	}
	s := f.s
	text := "New repo in "
	switch msg.rep.How {
	case app.Cloned:
		text = "Cloned into "
	case app.Opened:
		text = "Opened "
	}
	s.over = nil
	s.choose = msg.rep.How != app.Created
	s.outdate()
	text += s.be.Short(msg.rep.Repo.Root) + ". No links were made yet."
	if msg.rep.How == app.Created {
		text += "\nThis machine uses its profile " + msg.rep.Config.Profile + ". Press 4 to bring your files in."
	}
	cmds := []tea.Cmd{s.say(text)}
	s.snap = nil // the empty one: the tabs wait for the new one
	if theme := s.theme; theme != msg.rep.Config.Theme {
		// Chosen before there was a place to save it: save it, then load.
		return tea.Batch(append(cmds, func() tea.Msg { return themeSavedMsg{s.be.SetTheme(theme)} })...)
	}
	return tea.Batch(append(cmds, s.reload())...)
}

func (f *firstRun) draw(w, h int) kit.Block {
	t := f.s.t
	box := kit.Rect{W: w, H: h}
	iw, ih := box.Inner()
	dim, soft := kit.Fg(t.Dim), kit.Fg(t.Soft)

	rows := f.ways.view(f.s, iw, len(startWays), f.field == 0, func(i int, _ bool) kit.Row {
		way := startWays[i]
		return kit.Row{ID: f.ways.keys[i], Left: pad(way.name, 10) + "  " + soft.Render(way.about)}
	})
	fields := kit.Block{W: iw}
	for i, name := range f.way().fields {
		fields = kit.Below(fields, f.drawField(name, iw, f.field == i+1))
	}
	foot := kit.Buttons(t, iw, []kit.Button{f.s.button("enter", f.way().act, false)})
	if f.stop != nil {
		foot = kit.Beside(kit.Text(min(iw, 24), kit.Fg(t.Waiting).Render(f.way().doing+"…")),
			kit.Buttons(t, max(0, iw-24), []kit.Button{f.s.button("esc", actStop, false)}))
	}
	gap := kit.Text(iw, "")
	if ih < 12 {
		gap = kit.Block{W: iw}
	}
	parts := []kit.Block{kit.Text(iw, dim.Render("No dotfiles repo on this machine yet.")), gap, rows, gap, fields, gap, foot}
	if f.err != nil {
		parts = append(parts, gap, kit.Text(iw, kit.Fg(t.Danger).Render(cleanLines(f.err.Error()))))
	}
	return kit.Grid(t, w, h, []kit.Panel{{Rect: box, Title: "WELCOME TO A.N.D.R.E.", Body: kit.Below(parts...), Focused: true}})
}

func (f *firstRun) drawField(name string, w int, focused bool) kit.Block {
	const labelW = 10
	t, in := f.s.t, f.inputs[name]
	text, hint := lipgloss.NewStyle().Foreground(t.Text), lipgloss.NewStyle().Foreground(t.Dim)
	state := textinput.StyleState{Text: text, Placeholder: hint, Suggestion: hint, Prompt: text}
	in.SetStyles(textinput.Styles{Focused: state, Blurred: state, Cursor: textinput.CursorStyle{Color: t.Accent}})
	in.SetWidth(max(1, w-labelW-3))
	label, mark := kit.Fg(t.Dim), "  "
	if focused {
		label, mark = kit.Bold(t.Accent), kit.Bold(t.Accent).Render(f.s.icons.Selected)+" "
	}
	line := kit.Block{W: w, Lines: []string{mark + label.Render(pad(name, labelW)) + in.View()}}.Fit(w)
	line.Hits = append(line.Hits, kit.Hit{ID: "field:" + name, W: w, H: 1, Z: kit.RowZ})
	return line
}
