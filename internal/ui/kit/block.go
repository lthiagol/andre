package kit

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Which hit wins a click when several share a cell: a button over its row, a row over its panel.
const (
	PanelZ  = 0
	RowZ    = 1
	ButtonZ = 2
)

// Hit is a place the mouse can act on, in cells of the block that holds it.
type Hit struct {
	ID         string
	X, Y, W, H int
	Z          int
}

// Block is lines of text, each exactly W cells wide, with the hits drawn in them. A block made
// without a theme has no background of its own; the panel or frame it lands in paints it.
type Block struct {
	W     int
	Lines []string
	Hits  []Hit
}

// At is the topmost hit at (x, y). Of two at the same Z, the one added last wins.
func (b Block) At(x, y int) (string, bool) {
	return b.at(x, y, func(Hit) bool { return true })
}

// PanelAt is the panel at (x, y), whatever is drawn in it: what the mouse wheel scrolls.
func (b Block) PanelAt(x, y int) (string, bool) {
	return b.at(x, y, func(h Hit) bool { return h.Z == PanelZ })
}

func (b Block) at(x, y int, want func(Hit) bool) (string, bool) {
	top := -1
	for i, h := range b.Hits {
		in := x >= h.X && x < h.X+h.W && y >= h.Y && y < h.Y+h.H
		if in && want(h) && (top < 0 || h.Z >= b.Hits[top].Z) {
			top = i
		}
	}
	if top < 0 {
		return "", false
	}
	return b.Hits[top].ID, true
}

// String is the block as the terminal gets it.
func (b Block) String() string { return strings.Join(b.Lines, "\n") }

// Fit makes every line w cells wide.
func (b Block) Fit(w int) Block { return b.Window(0, w, len(b.Lines)) }

// Window is the part of b from line y0 on, w cells wide and h lines high, its hits cut to match.
func (b Block) Window(y0, w, h int) Block {
	w, h = max(0, w), max(0, h)
	out := Block{W: w, Lines: make([]string, h)}
	for i := range out.Lines {
		line := ""
		if y := y0 + i; y >= 0 && y < len(b.Lines) {
			line = b.Lines[y]
		}
		out.Lines[i] = fit(line, w)
	}
	for _, hit := range b.Hits {
		left, right := max(hit.X, 0), min(hit.X+hit.W, w)
		top, bottom := max(hit.Y, y0), min(hit.Y+hit.H, y0+h)
		if left >= right || top >= bottom {
			continue
		}
		hit.X, hit.W, hit.Y, hit.H = left, right-left, top-y0, bottom-top
		out.Hits = append(out.Hits, hit)
	}
	return out
}

// Below stacks blocks one under another, as wide as the widest.
func Below(parts ...Block) Block {
	out := Block{}
	for _, p := range parts {
		out.W = max(out.W, p.W)
	}
	for _, p := range parts {
		y := len(out.Lines)
		for _, line := range p.Lines {
			out.Lines = append(out.Lines, fit(line, out.W))
		}
		out.Hits = append(out.Hits, moved(p.Hits, 0, y)...)
	}
	return out
}

// Beside puts blocks side by side, as high as the tallest.
func Beside(parts ...Block) Block {
	h := 0
	for _, p := range parts {
		h = max(h, len(p.Lines))
	}
	out := Block{Lines: make([]string, h)}
	for _, p := range parts {
		for i, line := range p.Window(0, p.W, h).Lines {
			out.Lines[i] += line
		}
		out.Hits = append(out.Hits, moved(p.Hits, out.W, 0)...)
		out.W += p.W
	}
	return out
}

// Text wraps each line at w cells, however wide that is, keeping colours across the breaks.
func Text(w int, lines ...string) Block {
	out := Block{W: max(0, w)}
	if w <= 0 {
		return out
	}
	for _, given := range lines {
		for _, line := range strings.Split(strings.ReplaceAll(given, "\r\n", "\n"), "\n") {
			for _, wrapped := range strings.Split(lipgloss.Wrap(clean(line), w, ""), "\n") {
				out.Lines = append(out.Lines, fit(wrapped, w))
			}
		}
	}
	return out
}

// Split shares n cells out in the given proportions. The last part takes the rounding, so the
// parts always add up to n and a screen has no gap at its edge.
func Split(n int, shares ...int) []int {
	total, used := 0, 0
	for _, s := range shares {
		total += s
	}
	out := make([]int, len(shares))
	for i, s := range shares {
		if i == len(shares)-1 {
			out[i] = n - used
			break
		}
		out[i] = n * s / max(1, total)
		used += out[i]
	}
	return out
}

func moved(hits []Hit, dx, dy int) []Hit {
	out := make([]Hit, len(hits))
	for i, h := range hits {
		h.X += dx
		h.Y += dy
		out[i] = h
	}
	return out
}

// painted gives b the theme's background, edge to edge.
func (b Block) painted(t *Theme) Block {
	lines := make([]string, len(b.Lines))
	for i, line := range b.Lines {
		lines[i] = paint(fit(line, b.W), t.Bg, t.Text)
	}
	b.Lines = lines
	return b
}

// segment is one piece of a line, a hit when it has an id.
func segment(text, id string) Block {
	b := Block{W: ansi.StringWidth(text), Lines: []string{text}}
	if id != "" {
		b.Hits = []Hit{{ID: id, W: b.W, H: 1, Z: ButtonZ}}
	}
	return b
}

func spaces(n int) Block { return segment(strings.Repeat(" ", max(0, n)), "") }
