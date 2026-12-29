package kit

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Row is one line of a list. Left and Right are already styled, without a background.
type Row struct {
	Left, Right string
	ID          string // the row's hit; none when empty
}

// List is where a scrolling list stands. The rows belong to the caller.
type List struct {
	Cursor, Offset int
	Marker         string // starts the selected row; empty is the Unicode one
}

// Move moves the cursor by delta in n rows, height of them on screen.
func (l *List) Move(delta, n, height int) {
	l.Clamp(n, height) // first, so a cursor left past a shorter list moves from its real end
	l.Cursor = min(max(delta, -n), n) + l.Cursor
	l.Clamp(n, height)
}

// Clamp keeps the cursor on a row, the offset in range and the cursor on screen.
func (l *List) Clamp(n, height int) {
	n, height = max(0, n), max(1, height)
	l.Cursor = min(max(0, l.Cursor), max(0, n-1))
	l.Offset = min(max(l.Offset, l.Cursor-height+1), l.Cursor)
	l.Offset = min(max(0, l.Offset), max(0, n-height))
}

// Draw is h lines of w cells with the rows from the offset on. It asks row only for those.
func (l List) Draw(t *Theme, w, h int, focused bool, n int, row func(i int, selected bool) Row) Block {
	w, h = max(0, w), max(0, h)
	l.Clamp(n, h)
	out := Block{W: w, Lines: make([]string, h)}
	for y := range out.Lines {
		i := l.Offset + y
		if i >= n {
			out.Lines[y] = strings.Repeat(" ", w)
			continue
		}
		selected := i == l.Cursor
		r := row(i, selected)
		mark, bg := " ", t.Bg
		if selected {
			mark, bg = l.marker(t, focused), t.Selected
		}
		bar := " " // the right text never touches the edge
		if n > h {
			bar = " " + scrollbar(t, y, h, n, l.Offset)
		}
		room := max(0, w-ansi.StringWidth(bar))
		line := fit(rowText(mark, r, room), room) + bar
		out.Lines[y] = paint(fit(line, w), bg, t.Text)
		if r.ID != "" && w > 0 {
			out.Hits = append(out.Hits, Hit{ID: r.ID, Y: y, W: w, H: 1, Z: RowZ})
		}
	}
	return out.painted(t)
}

func (l List) marker(t *Theme, focused bool) string {
	mark := l.Marker
	if mark == "" {
		mark = UnicodeIcons.Selected
	}
	if focused {
		return Bold(t.Accent).Render(mark)
	}
	return Fg(t.Soft).Render(mark)
}

// rowText lays a row out in w cells: marker, left, right. The left gives way first.
func rowText(mark string, r Row, w int) string {
	left, right := clean(r.Left), clean(r.Right)
	rw := ansi.StringWidth(right)
	room := w - 2
	if rw == 0 {
		return mark + " " + fit(left, room)
	}
	return mark + " " + fit(left, room-rw-1) + strings.Repeat(" ", min(1, max(0, room-rw))) + right
}

// scrollbar is the cell of the scrollbar on line y of h, for n rows.
func scrollbar(t *Theme, y, h, n, offset int) string {
	size := max(1, h*h/n)
	at := offset * (h - size) / (n - h)
	if y >= at && y < at+size {
		return Fg(t.Soft).Render("┃")
	}
	return Fg(t.Border).Render("│")
}
