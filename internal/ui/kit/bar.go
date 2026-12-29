package kit

import "strings"

// Bar is progress on one line: `━━━━╌╌`. It is full only when everything is done.
func Bar(t *Theme, w, done, total int) Block {
	w, total = max(0, w), max(0, total)
	done = min(max(0, done), total)
	n, tone := 0, t.Accent
	if total > 0 {
		n = int(int64(w) * int64(done) / int64(total))
		if done == total {
			tone = t.OK
		} else if done > 0 && w > 1 {
			n = max(1, n)
		}
	}
	line := Fg(tone).Render(strings.Repeat("━", n)) + Fg(t.Border).Render(strings.Repeat("╌", w-n))
	return Block{W: w, Lines: []string{line}}.painted(t)
}
