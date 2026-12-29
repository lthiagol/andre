package kit

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

const (
	appName = "A.N.D.R.E."

	// Below MinW by MinH there is only a message.
	MinW = 40
	MinH = 12

	// Under this height the header and the tabs share a row.
	tallH = 24
)

// Header is the top row: the app at the left, the machine and its state at the right.
type Header struct {
	Icon, Version  string
	Machine, State string
	Tone           color.Color // of State; nil is Soft
}

// Tab is one screen's name. Without an ID its hit is "tab:" and its label.
type Tab struct {
	ID, Icon, Label string
	Current         bool
}

// Key is one entry of the key bar. Without an ID its hit is "key:" and the key.
type Key struct {
	ID, Key, Label string
	Always         bool // stays when the others no longer fit
	Off            bool // does nothing now: it is dim, and stays a hit so that the bar does not jump
}

// TooSmall says whether a screen has no room for a frame.
func TooSmall(w, h int) bool { return w < MinW || h < MinH }

// BodySize is the room Frame leaves for the body; 0 by 0 when the screen is too small.
func BodySize(w, h int) (int, int) {
	switch {
	case TooSmall(w, h):
		return 0, 0
	case h < tallH:
		return w, h - 2
	}
	return w, h - 3
}

// Frame is a whole screen: header, tabs, body and keys, exactly h lines of w cells.
func Frame(t *Theme, w, h int, header Header, tabs []Tab, body Block, keys []Key) Block {
	if TooSmall(w, h) {
		return Small(t, w, h, "")
	}
	bw, bh := BodySize(w, h)
	top := shortTop(t, w, header, tabs)
	if h >= tallH {
		top = Below(headerRow(t, w, header), tabRow(t, w, tabs))
	}
	return Below(top, body.Window(0, bw, bh), keyRow(t, w, keys)).painted(t)
}

// Small is the message of a screen without room for a frame, with a note under it.
func Small(t *Theme, w, h int, note string) Block {
	out := Block{}.Window(0, w, h)
	if len(out.Lines) > 0 && out.W > 0 {
		msg := ansi.Truncate("too small", out.W, "…")
		if full := fmt.Sprintf("too small: andre needs %dx%d", MinW, MinH); len(full) <= out.W {
			msg = full
		}
		lines := []string{msg}
		if note != "" {
			lines = append(lines, Text(out.W, note).Lines...)
		}
		at := max(0, (len(out.Lines)-len(lines))/2)
		for i, line := range lines[:min(len(lines), len(out.Lines))] {
			line = strings.TrimRight(ansi.Strip(line), " ")
			pad := strings.Repeat(" ", (out.W-ansi.StringWidth(line))/2)
			out.Lines[at+i] = fit(pad+Fg(t.Warn).Render(line), out.W)
		}
	}
	return out.painted(t)
}

// app is the left of the header, with as much of the name as asked for.
func (h Header) app(t *Theme, name, version bool) Block {
	text := h.Icon
	if text == "" {
		text = UnicodeIcons.App
	}
	if name {
		text += " " + appName
	}
	text = " " + Bold(t.Title).Render(text)
	if version && h.Version != "" {
		text += Fg(t.Soft).Render(" " + clean(h.Version))
	}
	return segment(text, "")
}

// state is the right of the header.
func (h Header) state(t *Theme, machine bool) Block {
	tone := h.Tone
	if tone == nil {
		tone = t.Soft
	}
	var parts []string
	if machine && h.Machine != "" {
		parts = append(parts, Fg(t.Soft).Render(clean(h.Machine)))
	}
	if h.State != "" {
		parts = append(parts, Fg(tone).Render(clean(h.State)))
	}
	if len(parts) == 0 {
		return Block{}
	}
	return segment(strings.Join(parts, Fg(t.Dim).Render(" · "))+" ", "")
}

// ends is a line with one block at each edge, and whether they fit with a gap between them.
func ends(w int, left, right Block) (Block, bool) {
	gap := w - left.W - right.W
	if right.W > 0 && gap < 2 || gap < 0 {
		return Block{}, false
	}
	return Beside(left, spaces(gap), right).Fit(w), true
}

func headerRow(t *Theme, w int, h Header) Block {
	for _, try := range []struct{ left, right Block }{
		{h.app(t, true, true), h.state(t, true)},
		{h.app(t, true, true), h.state(t, false)},
		{h.app(t, true, false), h.state(t, false)},
	} {
		if line, ok := ends(w, try.left, try.right); ok {
			return line
		}
	}
	return h.app(t, true, false).Fit(w)
}

func tabRow(t *Theme, w int, tabs []Tab) Block {
	for _, pad := range []int{2, 1} {
		if b := Beside(spaces(1), drawTabs(t, tabs, pad, true)); b.W <= w {
			return b.Fit(w)
		}
	}
	return Beside(spaces(1), cutTabs(t, w-1, tabs)).Fit(w)
}

// shortTop is header and tabs on one row. Details go first, tabs last.
func shortTop(t *Theme, w int, h Header, tabs []Tab) Block {
	gap := spaces(2)
	for _, try := range []struct{ name, icons, machine, state bool }{
		{true, true, true, true},
		{true, true, false, true},
		{true, false, false, true},
		{false, false, false, true},
		{false, false, false, false},
	} {
		right := Block{}
		if try.state {
			right = h.state(t, try.machine)
		}
		left := Beside(h.app(t, try.name, false), gap, drawTabs(t, tabs, 1, try.icons))
		if line, ok := ends(w, left, right); ok {
			return line
		}
	}
	mark := Beside(h.app(t, false, false), spaces(1))
	return Beside(mark, cutTabs(t, w-mark.W, tabs)).Fit(w)
}

func drawTabs(t *Theme, tabs []Tab, pad int, icons bool) Block {
	out := Block{}
	side := strings.Repeat(" ", pad)
	for _, tab := range tabs {
		label := clean(tab.Label)
		if icons && tab.Icon != "" {
			label = tab.Icon + " " + label
		}
		style := Fg(t.Soft)
		if tab.Current {
			style = solid(t.Accent, t.OnSolid)
		}
		id := tab.ID
		if id == "" {
			id = "tab:" + tab.Label
		}
		out = Beside(out, segment(style.Render(side+label+side), id))
	}
	return out
}

// cutTabs leaves out the tabs farthest from the current one until the rest fit in w.
func cutTabs(t *Theme, w int, tabs []Tab) Block {
	lo, hi, cur := 0, len(tabs), 0
	for i, tab := range tabs {
		if tab.Current {
			cur = i
		}
	}
	for hi-lo > 1 && drawTabs(t, tabs[lo:hi], 1, false).W > w {
		if hi-1-cur >= cur-lo {
			hi--
		} else {
			lo++
		}
	}
	return drawTabs(t, tabs[lo:hi], 1, false).Fit(w)
}

// keyRow is the key bar, centred. Whole keys drop from the end until it fits.
func keyRow(t *Theme, w int, keys []Key) Block {
	keys = append([]Key(nil), keys...)
	row := drawKeys(t, keys)
	for row.W > w-2 {
		last := -1
		for i, k := range keys {
			if !k.Always {
				last = i
			}
		}
		if last < 0 {
			break
		}
		keys = append(keys[:last], keys[last+1:]...)
		row = drawKeys(t, keys)
	}
	return Beside(spaces((w-row.W)/2), row).Fit(w)
}

func drawKeys(t *Theme, keys []Key) Block {
	out := Block{}
	for i, k := range keys {
		if i > 0 {
			out = Beside(out, spaces(3))
		}
		id := k.ID
		if id == "" {
			id = "key:" + k.Key
		}
		style := Bold(t.Text)
		if k.Off {
			style = Fg(t.Dim)
		}
		text := style.Render(clean(k.Key))
		if k.Label != "" {
			text += Fg(t.Dim).Render(" " + clean(k.Label))
		}
		out = Beside(out, segment(text, id))
	}
	return out
}
