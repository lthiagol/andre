package kit

import (
	"image/color"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const reset = "\x1b[m"

// fit makes s exactly w cells wide on one row, cut with … when it is longer.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = clean(s)
	n := ansi.StringWidth(s)
	if n > w {
		s = ansi.Truncate(s, w, "…")
		n = ansi.StringWidth(s)
	}
	// A style left open, as in a file that is previewed, must not run on into what comes next.
	if i := strings.LastIndex(s, "\x1b["); i >= 0 && !strings.HasPrefix(s[i:], reset) {
		s += reset
	}
	return s + strings.Repeat(" ", max(0, w-n))
}

// clean keeps text and colours and nothing else. File names and previews are drawn as they come,
// and a tab, a line break or a cursor move in one would push the rest of the screen out of place.
func clean(s string) string {
	plain := func(r rune) bool { return !unicode.IsControl(r) && r != utf8.RuneError && !joins(r) }
	if strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	s = strings.ToValidUTF8(s, "?")
	var b strings.Builder
	b.Grow(len(s))
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r == '\x1b' {
			if n := styleLen(s); n > 0 {
				b.WriteString(s[:n])
				s = s[n:]
				continue
			}
			_, _, n, _ := ansi.DecodeSequence(s, 0, nil)
			s = s[max(1, n):]
			continue
		}
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r == '\n' || r == '\r':
			b.WriteByte(' ')
		case !unicode.IsControl(r) && !joins(r):
			b.WriteString(s[:size])
		}
		s = s[size:]
	}
	return b.String()
}

// joins says whether a rune only changes the width of its neighbour. Terminals disagree on how
// much, and at the edge of a cut line there is no neighbour.
func joins(r rune) bool {
	return r == '\ufe0e' || r == '\ufe0f' || unicode.Is(unicode.Prepended_Concatenation_Mark, r)
}

// styleLen is the length of the colour sequence (ESC [ digits m) s starts with, or 0.
func styleLen(s string) int {
	if !strings.HasPrefix(s, "\x1b[") {
		return 0
	}
	for i := 2; i < len(s); i++ {
		switch c := s[i]; {
		case c == 'm':
			return i + 1
		case (c < '0' || c > '9') && c != ';' && c != ':':
			return 0
		}
	}
	return 0
}

// paint gives every part of a fitted line the background and the text colour it does not have yet,
// so a button keeps its own, nothing shows in the terminal's colours, and painting a line twice
// changes nothing.
func paint(line string, bg, text color.Color) string {
	if line == "" {
		return ""
	}
	back, front := background(bg), foreground(text)
	var b strings.Builder
	b.Grow(len(line) + 2*(len(back)+len(front)))
	var has colours
	open := false
	for len(line) > 0 {
		if n := styleLen(line); n > 0 {
			has = has.after(line[2 : n-1])
			open = line[:n] != reset
			b.WriteString(line[:n])
			line = line[n:]
			continue
		}
		n := strings.IndexByte(line[1:], '\x1b') + 1
		if n == 0 {
			n = len(line)
		}
		if !has.bg {
			b.WriteString(back)
		}
		if !has.fg {
			b.WriteString(front)
		}
		if has != (colours{true, true}) {
			has, open = colours{true, true}, true
		}
		b.WriteString(line[:n])
		line = line[n:]
	}
	if open {
		b.WriteString(reset)
	}
	return b.String()
}

// colours says which of the two colours are set at a point of a line.
type colours struct{ fg, bg bool }

// after is what is set after a colour sequence with these parameters. They are read as numbers: 00
// is a reset too, and a 48 without its colour sets nothing.
func (c colours) after(params string) colours {
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		p, sub, colon := strings.Cut(parts[i], ":")
		switch n := number(p); {
		case n == 0:
			c = colours{}
		case n == 39:
			c.fg = false
		case n == 49:
			c.bg = false
		case n == 38 || n == 48 || n == 58:
			ok := colon && strings.Contains(sub, ":")
			if !colon && i+1 < len(parts) {
				size := map[int]int{2: 4, 5: 2}[number(parts[i+1])]
				ok = size > 0 && i+size < len(parts)
				i += size // the colour's own numbers, or a 0 in them would read as a reset
			}
			c.fg = c.fg || ok && n == 38
			c.bg = c.bg || ok && n == 48
		case n >= 30 && n <= 37 || n >= 90 && n <= 97:
			c.fg = true
		case n >= 40 && n <= 47 || n >= 100 && n <= 107:
			c.bg = true
		}
	}
	return c
}

// number reads one parameter: empty is 0, as for a terminal, and nonsense is -1.
func number(s string) int {
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1
	}
	return n
}
