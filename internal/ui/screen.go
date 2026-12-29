package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/ui/kit"
)

// screen is what fills the body: a tab, the review or the first run.
type screen interface {
	title() string
	keys() []bind
	// update gets keys, pastes, clickMsg, wheelMsg, snapMsg and the screen's own results.
	// It reports whether a key was its own: the others go on to the shell.
	update(msg tea.Msg) (tea.Cmd, bool)
	draw(w, h int) kit.Block
}

// dialog is drawn over the screen and gets every key first.
type dialog interface {
	update(msg tea.Msg) (tea.Cmd, bool)
	draw() kit.Dialog
}

// looker is a screen that shows what is in a file that is in the way.
type looker interface{ looking() (link.File, bool) }

// taker is a screen that some of the shell's keys never leave, such as the letters while a field
// has the focus. The key bar and the help leave those out. key is as globals has it.
type taker interface{ takes(key string) bool }

// takes: a sync that runs only lets the theme and the help through, and the message gets every letter.
func (p *syncScreen) takes(key string) bool {
	return p.editing || p.stop != nil && key != "t" && key != "?"
}

// takes: the arrows open and close folders, and the filter gets every letter.
func (f *filesTab) takes(key string) bool { return f.input != nil || key == "←→" }

// clicker is a screen where a click on a button or on the key bar is not always the same as the
// key. It reports whether the click is done with; the key follows when it is not.
type clicker interface {
	clicked(key string) (tea.Cmd, bool)
}

// unsaver is a tab that can have changes that are not saved.
type unsaver interface{ unsaved() bool }

// clickMsg is a click on a hit of a screen. again: the click before it was on the same one.
type clickMsg struct {
	id    string
	again bool
}

// wheelMsg is the wheel over a panel, whether or not it has the focus.
type wheelMsg struct {
	panel string
	lines int
}

// snapMsg says that there is a new snapshot.
type snapMsg struct{ *app.Snapshot }

// bind is a key of a screen, for the key bar and the help.
type bind struct {
	key    string // as shown
	send   string // the key that a click stands for; empty is key itself
	label  string // in the key bar; empty: only in the help
	about  string // in the help; empty is label
	always bool
	off    bool // it does nothing now, and will soon: it shows dim
}

func (b bind) bar() kit.Key {
	send := b.send
	if send == "" {
		send = b.key
	}
	return kit.Key{ID: "key:" + send, Key: b.key, Label: b.label, Always: b.always, Off: b.off}
}

var special = map[string]tea.KeyPressMsg{
	"enter": {Code: tea.KeyEnter}, "esc": {Code: tea.KeyEscape}, "tab": {Code: tea.KeyTab},
	"shift+tab": {Code: tea.KeyTab, Mod: tea.ModShift}, "ctrl+c": {Code: 'c', Mod: tea.ModCtrl},
	"up": {Code: tea.KeyUp}, "down": {Code: tea.KeyDown}, "left": {Code: tea.KeyLeft}, "right": {Code: tea.KeyRight},
	"pgup": {Code: tea.KeyPgUp}, "pgdown": {Code: tea.KeyPgDown}, "home": {Code: tea.KeyHome}, "end": {Code: tea.KeyEnd},
	"backspace": {Code: tea.KeyBackspace}, "space": {Code: tea.KeySpace, Text: " "},
}

// press is the key with that name, so that a click on a key or a button is that key.
func press(name string) tea.KeyPressMsg {
	if k, ok := special[name]; ok {
		return k
	}
	return tea.KeyPressMsg{Code: []rune(name)[0], Text: name}
}

// picker is a list whose selection is a key, not a row: after a reload the same item stays
// selected, or the one that took its place.
type picker struct {
	kit.List
	keys []string // one per row; "" is a heading, which cannot be selected
	key  string
	page int // rows on screen when it was last drawn
}

func (p *picker) set(keys []string) {
	p.keys = keys
	if i := slices.Index(keys, p.key); i >= 0 && p.key != "" {
		p.Cursor = i
	}
	p.settle(1)
}

// settle leaves the cursor on a row that can be selected, looking in direction dir first.
func (p *picker) settle(dir int) {
	p.Clamp(len(p.keys), max(1, p.page))
	for _, d := range []int{dir, -dir} {
		for i := p.Cursor; i >= 0 && i < len(p.keys); i += d {
			if p.keys[i] != "" {
				p.at(i)
				return
			}
		}
	}
	p.key = ""
}

func (p *picker) at(i int) {
	p.Cursor, p.key = i, p.keys[i]
	p.reveal()
}

// reveal keeps the cursor on screen, and with the first item also the headings above it.
func (p *picker) reveal() {
	p.Clamp(len(p.keys), max(1, p.page))
	first := slices.IndexFunc(p.keys, func(k string) bool { return k != "" })
	if p.Cursor == first && first < p.page {
		p.Offset = 0
	}
}

func (p *picker) move(delta int) {
	if len(p.keys) == 0 {
		return
	}
	p.Move(delta, len(p.keys), max(1, p.page))
	p.settle(map[bool]int{true: 1, false: -1}[delta > 0])
}

// scroll moves the view; the cursor only follows when it would leave the screen.
func (p *picker) scroll(lines int) {
	n, page := len(p.keys), max(1, p.page)
	if n <= page {
		return
	}
	p.Offset = min(max(0, p.Offset+lines), n-page)
	at := min(max(p.Cursor, p.Offset), p.Offset+page-1)
	for d := range page {
		for _, i := range []int{at + d, at - d} {
			if i >= p.Offset && i < p.Offset+page && p.keys[i] != "" {
				p.Cursor, p.key = i, p.keys[i]
				return
			}
		}
	}
}

// moves says whether there is another row to go to.
func (p *picker) moves() bool {
	n := 0
	for _, k := range p.keys {
		if k != "" {
			n++
		}
	}
	return n > 1
}

// nav handles the keys that every list has.
func (p *picker) nav(key string) bool {
	switch key {
	case "up", "k":
		p.move(-1)
	case "down", "j":
		p.move(1)
	case "pgup":
		p.move(-max(1, p.page-1))
	case "pgdown":
		p.move(max(1, p.page-1))
	case "home", "g":
		p.move(-len(p.keys))
	case "end", "G":
		p.move(len(p.keys))
	default:
		return false
	}
	return true
}

// pick selects a row by its key.
func (p *picker) pick(key string) bool {
	i := slices.Index(p.keys, key)
	if i < 0 || key == "" {
		return false
	}
	p.at(i)
	return true
}

func (p *picker) view(s *shell, w, h int, focused bool, row func(i int, selected bool) kit.Row) kit.Block {
	p.Marker = s.icons.Selected
	if p.page != h { // first drawn, or resized
		p.page = h
		p.reveal()
	}
	return p.List.Draw(s.t, w, h, focused, len(p.keys), row)
}

// pad makes text w cells wide, without cutting it.
func pad(text string, w int) string {
	return text + strings.Repeat(" ", max(0, w-ansi.StringWidth(text)))
}

// widest is the width of the longest text, and at most limit.
func widest(limit int, texts []string) int {
	w := 0
	for _, t := range texts {
		w = max(w, ansi.StringWidth(t))
	}
	return min(w, limit)
}
