package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"andre/internal/link"
	"andre/internal/ui/kit"
)

const (
	diffMax     = 400 // lines of each side that are compared
	diffContext = 3   // equal lines shown around a change
)

// look is a file that is in the way, beside the package's.
type look struct {
	gen        int // of the loads and reviews that it was asked for after
	done       bool
	here, repo File
	err        error
	lines      []diffLine
	cut        bool   // more than diffMax lines
	ends       string // how the line ends differ, which the lines do not show
}

type diffLine struct {
	side byte // 'h' only here, 'r' only in the repo, ' ' in both, '.' lines left out
	text string
}

// lookUp reads the files that the screen wants to show and that were not read since the last load or
// for this review.
func (s *shell) lookUp() tea.Cmd {
	if s.dlg != nil || s.applying != nil || !s.usable() {
		return nil
	}
	if p, ok := s.current().(previewer); ok {
		return p.preview()
	}
	l, ok := s.current().(looker)
	if !ok {
		return nil
	}
	f, ok := l.looking()
	if !ok {
		return nil
	}
	key, gen := lookKey(f), s.seq+s.reviews
	old, asked := s.looks[key]
	if asked && old.gen == gen {
		return nil
	}
	old.gen = gen // what was there stays on screen until the answer comes
	s.looks[key] = old
	return func() tea.Msg {
		n := look{gen: gen, done: true}
		if n.here, n.err = s.be.Read(f.At); n.err == nil {
			n.repo, n.err = s.be.Read(f.Source)
		}
		if n.err == nil && n.here.What == "" && n.repo.What == "" {
			n.lines, n.cut = diff(unixEnds(n.here.Text), unixEnds(n.repo.Text))
			n.ends = endWords(n.here.Text, n.repo.Text)
		}
		return lookedMsg{key, n}
	}
}

func lookKey(f link.File) string { return f.At + "\x00" + f.Source }

func (s *shell) lookAt(f link.File) look { return s.looks[lookKey(f)] }

func unixEnds(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

// endWords says how the line ends of two texts differ, or "".
func endWords(here, repo string) string {
	kind := func(text string) string {
		all, crlf := strings.Count(text, "\n"), strings.Count(text, "\r\n")
		switch {
		case all == 0:
			return ""
		case crlf == 0:
			return "LF"
		case crlf == all:
			return "CRLF"
		}
		return "mixed"
	}
	a, b := unixEnds(here), unixEnds(repo)
	switch h, r := kind(here), kind(repo); {
	case h != r && h != "" && r != "":
		return fmt.Sprintf("line ends differ: %s here, %s in the repo", h, r)
	case here == repo:
	case a == b:
		return "line ends differ"
	case strings.TrimSuffix(a, "\n") == strings.TrimSuffix(b, "\n"):
		return "only the end of the last line differs"
	}
	return ""
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// diff compares two texts by line, with a few equal lines around each change.
func diff(here, repo string) (lines []diffLine, cut bool) {
	a, b := splitLines(here), splitLines(repo)
	if cut = len(a) > diffMax || len(b) > diffMax; cut {
		a, b = a[:min(len(a), diffMax)], b[:min(len(b), diffMax)]
	}
	// same[i][j] is the length of the longest common part of a[i:] and b[j:].
	same := make([][]int, len(a)+1)
	for i := range same {
		same[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				same[i][j] = same[i+1][j+1] + 1
			} else {
				same[i][j] = max(same[i+1][j], same[i][j+1])
			}
		}
	}
	var all []diffLine
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			all = append(all, diffLine{' ', a[i]})
			i, j = i+1, j+1
		case j == len(b) || i < len(a) && same[i+1][j] >= same[i][j+1]:
			all = append(all, diffLine{'h', a[i]})
			i++
		default:
			all = append(all, diffLine{'r', b[j]})
			j++
		}
	}
	return around(all), cut
}

// around keeps the changes and diffContext lines on each side of them.
func around(all []diffLine) []diffLine {
	keep := make([]bool, len(all))
	for i, l := range all {
		if l.side == ' ' {
			continue
		}
		for k := max(0, i-diffContext); k <= min(len(all)-1, i+diffContext); k++ {
			keep[k] = true
		}
	}
	var out []diffLine
	for i, l := range all {
		switch {
		case keep[i]:
			out = append(out, l)
		case i == 0 || keep[i-1]:
			n := 1
			for i+n < len(all) && !keep[i+n] {
				n++
			}
			out = append(out, diffLine{'.', count(n, "equal line")})
		}
	}
	return out
}

// sideWords is a file in a few words: its size and its age.
func sideWords(f File, now time.Time) string {
	if f.What != "" && f.Size == 0 {
		return f.What
	}
	what := f.What
	if what == "" {
		what = count(len(splitLines(f.Text)), "line")
	}
	return fmt.Sprintf("%s, %s, changed %s", what, size(f.Size), ago(f.Time, now))
}

// diffRows is the diff as lines for a panel w cells wide.
func (s *shell) diffRows(l look, w int) []string {
	soft, dim := kit.Fg(s.t.Soft), kit.Fg(s.t.Dim)
	if !l.done {
		return []string{dim.Render("reading…")}
	}
	if l.err != nil {
		return kit.Text(w, kit.Fg(s.t.Danger).Render(plain(l.err.Error()))).Lines
	}
	now := time.Now()
	out := []string{
		soft.Render("here   " + plain(sideWords(l.here, now))),
		soft.Render("repo   " + plain(sideWords(l.repo, now))),
	}
	if l.here.What != "" || l.repo.What != "" {
		return out
	}
	out = append(out, "")
	if l.cut {
		out = append(out, kit.Fg(s.t.Warn).Render(fmt.Sprintf("only the first %d lines are compared", diffMax)))
	}
	if l.ends != "" {
		out = append(out, kit.Fg(s.t.Warn).Render(l.ends))
	}
	if len(l.lines) == 0 || len(l.lines) == 1 && l.lines[0].side == '.' {
		if l.ends != "" {
			return out
		}
		return append(out, dim.Render("no line differs"))
	}
	for _, d := range l.lines {
		text := strings.ReplaceAll(d.text, "\t", "    ")
		text = plain(text)
		switch d.side {
		case 'h':
			out = append(out, kit.Fg(s.t.Danger).Render("here   "+text))
		case 'r':
			out = append(out, kit.Fg(s.t.OK).Render("repo   "+text))
		case '.':
			out = append(out, dim.Render("       … "+text))
		default:
			out = append(out, soft.Render("       "+text))
		}
	}
	return out
}
