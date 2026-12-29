package kit

import (
	"image/color"
	"sort"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Rect is a box on the screen, borders included. Neighbours touch: each panel has its own border.
type Rect struct{ X, Y, W, H int }

// Panel is one rounded box of a grid. Its body gets the size Inner says.
type Panel struct {
	Rect
	ID      string // makes the whole panel a hit, under whatever is in it
	Title   string // on the top border
	Note    string // at the right of the top border, such as "3/14"
	Body    Block
	Focused bool
	Tone    color.Color // the title's colour when it is not the usual one
}

// Inner is the room a panel of this size has for its body.
func (r Rect) Inner() (w, h int) { return max(0, r.W-4), max(0, r.H-2) }

// Grid draws panels on w by h cells. A panel that does not fit on the screen, or that would cover
// another, is left out with its hits.
func Grid(t *Theme, w, h int, panels []Panel) Block {
	w, h = max(0, w), max(0, h)
	order := make([]Panel, 0, len(panels))
	for _, p := range panels {
		if p.W >= 3 && p.H >= 1 && p.X >= 0 && p.Y >= 0 && p.X+p.W <= w && p.Y+p.H <= h {
			order = append(order, p)
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].X < order[j].X })
	rows := make([]strings.Builder, h)
	ends := make([]int, h)
	out := Block{W: w, Lines: make([]string, h)}
	for _, p := range order {
		covered := false
		for y := p.Y; y < p.Y+p.H; y++ {
			covered = covered || p.X < ends[y]
		}
		if covered {
			continue
		}
		b := p.draw(t)
		for i, line := range b.Lines {
			y := p.Y + i
			rows[y].WriteString(strings.Repeat(" ", p.X-ends[y]) + line)
			ends[y] = p.X + p.W
		}
		out.Hits = append(out.Hits, moved(b.Hits, p.X, p.Y)...)
	}
	for y := range rows {
		out.Lines[y] = rows[y].String() + strings.Repeat(" ", w-ends[y])
	}
	return out.painted(t)
}

// draw is the panel alone, H lines of W cells.
func (p Panel) draw(t *Theme) Block {
	edge := t.Border
	if p.Focused {
		edge = t.BorderFocus
	}
	iw, ih := p.Inner()
	inner := p.Body.Window(0, iw, ih)
	side := Fg(edge).Render("│")
	out := Block{W: p.W, Lines: []string{p.top(t, edge)}}
	for _, line := range inner.Lines {
		out.Lines = append(out.Lines, side+fit(" "+line, p.W-2)+side)
	}
	if p.H > 1 {
		out.Lines = append(out.Lines, Fg(edge).Render("╰"+strings.Repeat("─", p.W-2)+"╯"))
	}
	if p.ID != "" {
		out.Hits = append(out.Hits, Hit{ID: p.ID, W: p.W, H: p.H, Z: PanelZ})
	}
	out.Hits = append(out.Hits, moved(inner.Hits, 2, 1)...)
	return out
}

// top is the top border: `╭─ TITLE ───── 3/14 ─╮`. The note goes before the title is cut.
func (p Panel) top(t *Theme, edge color.Color) string {
	n := p.W - 2
	title, note := clean(p.Title), clean(p.Note)
	left, right := "", ""
	if title != "" && n > 4 {
		tone := t.Title
		if p.Tone != nil {
			tone = p.Tone
		}
		title = ansi.Truncate(title, n-4, "…")
		left = Fg(edge).Render("─ ") + Bold(tone).Render(title) + " "
	}
	if free := n - ansi.StringWidth(left); note != "" && ansi.StringWidth(note)+4 <= free {
		right = " " + Fg(t.Soft).Render(note) + Fg(edge).Render(" ─")
	}
	line := strings.Repeat("─", max(0, n-ansi.StringWidth(left)-ansi.StringWidth(right)))
	return Fg(edge).Render("╭") + left + Fg(edge).Render(line) + right + Fg(edge).Render("╮")
}
