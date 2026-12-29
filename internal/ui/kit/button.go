package kit

import "github.com/charmbracelet/x/ansi"

// Tone is what a button's colour says about it.
type Tone int

const (
	Neutral Tone = iota
	OK
	Danger
	Accent
)

// Button is a solid block with an icon and a word. A disabled one is dim and not a hit.
type Button struct {
	ID, Icon, Label string
	Tone            Tone
	Disabled        bool
}

const buttonGap = 2

func (b Button) draw(t *Theme, w int) Block {
	label := clean(b.Label)
	if b.Icon != "" {
		label = b.Icon + " " + label
	}
	label = ansi.Truncate("  "+label+"  ", w, "…")
	style := solid(t.Panel, t.Text)
	switch b.Tone {
	case OK:
		style = solid(t.OK, t.OnSolid)
	case Danger:
		style = solid(t.Danger, t.OnSolid)
	case Accent:
		style = solid(t.Accent, t.OnSolid)
	}
	if b.Disabled {
		return segment(Fg(t.Dim).Background(t.Selected).Render(label), "")
	}
	return segment(style.Render(label), b.ID)
}

// Buttons lays buttons in a row w cells wide, going on to more lines when they do not fit.
func Buttons(t *Theme, w int, buttons []Button) Block {
	out := Block{W: max(0, w)}
	if w <= 0 {
		return out
	}
	line := Block{}
	flush := func() {
		if line.W > 0 {
			out = Below(out, line.Fit(w))
		}
		line = Block{}
	}
	for _, b := range buttons {
		drawn := b.draw(t, w)
		if line.W > 0 && line.W+buttonGap+drawn.W > w {
			flush()
		}
		if line.W > 0 {
			line = Beside(line, spaces(buttonGap))
		}
		line = Beside(line, drawn)
	}
	flush()
	return out.painted(t)
}
