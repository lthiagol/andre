package kit

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Dialog is a panel over the screen, as high as what is in it and never larger than the screen.
type Dialog struct {
	Theme *Theme
	Title string
	Note  string
	Width int // the room it would like inside, in cells; it gets less on a small screen
	// Body draws what is in it, w cells wide and at most h lines: more is cut.
	Body    func(w, h int) Block
	Buttons []Button // below the body; they always stay
	Tone    color.Color
}

// Over draws d in the middle of base. Base fades and none of it can be clicked.
func Over(base Block, d Dialog) Block {
	t := d.Theme
	w, h := base.W, len(base.Lines)
	if w <= 0 || h == 0 {
		return Block{W: max(0, w), Lines: base.Lines}
	}
	canvas := lipgloss.NewCanvas(w, h)
	canvas.Compose(lipgloss.NewLayer(base.painted(t).String()))
	for y := range h {
		for x := range w {
			cell := canvas.CellAt(x, y)
			if cell == nil || cell.Width == 0 {
				continue // the second half of a wide character
			}
			if cell.Style.Fg != nil {
				cell.Style.Fg = halfway(cell.Style.Fg, t.Bg)
			}
			if cell.Style.Bg != nil {
				cell.Style.Bg = halfway(cell.Style.Bg, t.Bg)
			}
		}
	}

	out := Block{W: w}
	box := Rect{W: min(w, max(d.Width, ansi.StringWidth(clean(d.Title))+2)+4), H: h}
	if box.W >= 3 {
		iw, ih := box.Inner()
		foot := Buttons(t, iw, d.Buttons)
		if n := len(foot.Lines); n > 0 && n+1 < ih {
			foot = Below(Text(iw, ""), foot)
		}
		room := max(0, ih-len(foot.Lines))
		body := Block{W: iw}
		if d.Body != nil {
			body = d.Body(iw, room)
			body = body.Window(0, iw, min(len(body.Lines), room))
		}
		box.H = min(h, len(body.Lines)+len(foot.Lines)+2)
		box.X, box.Y = (w-box.W)/2, (h-box.H)/2
		p := Panel{Rect: box, Title: d.Title, Note: d.Note, Body: Below(body, foot), Focused: true, Tone: d.Tone}
		drawn := p.draw(t).painted(t)
		canvas.Compose(lipgloss.NewCompositor(lipgloss.NewLayer(drawn.String()).X(box.X).Y(box.Y)))
		out.Hits = moved(drawn.Hits, box.X, box.Y)
	}
	out.Lines = strings.Split(canvas.Render(), "\n")
	return out.Window(0, w, h).painted(t)
}
