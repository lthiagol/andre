package ui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	// calmTime is how long a review shows before it can be applied: a double click or a second
	// enter must not say yes to a plan that nobody read.
	calmTime = 400 * time.Millisecond
	// heldGap is the time between two enters under which the key is held down. Few terminals tell a
	// repeat from a press. heldWait is how long the first enter waits for a second one.
	heldGap  = 150 * time.Millisecond
	heldWait = 100 * time.Millisecond
)

// guard keeps an enter from saying yes to what nobody read: one that was on its way when the
// screen changed, and one from a key that is held down. The review and Sync have one each.
type guard struct {
	s     *shell
	calm  bool      // what is on screen was there for calmTime
	shown int       // how often it changed
	keys  int       // so far: an enter only counts when it still is the newest key
	last  time.Time // of the enter before, when no other key came since
}

type (
	guardCalmMsg struct {
		g     *guard
		shown int
	}
	guardEnterMsg struct {
		g    *guard
		keys int
	}
)

// changed says that something new is on screen.
func (g *guard) changed() tea.Cmd {
	g.calm = false
	g.shown++
	g.keys++ // an enter that waits was for what was there before
	return g.s.after(calmTime, guardCalmMsg{g, g.shown})
}

// calmed ends the wait that changed began, unless something changed since.
func (g *guard) calmed(msg guardCalmMsg) {
	if msg.g == g && msg.shown == g.shown {
		g.calm = true
	}
}

// key gets every key, and reports whether it is an enter that may count.
func (g *guard) key(k tea.KeyPressMsg) bool {
	before := g.last
	g.keys, g.last = g.keys+1, time.Time{}
	if k.String() != "enter" {
		return false
	}
	g.last = g.s.now()
	held := k.IsRepeat || !before.IsZero() && g.last.Sub(before) < heldGap
	return g.calm && !held
}

// wait gives the guardEnterMsg after which the enter counts, when no other key came.
func (g *guard) wait() tea.Cmd { return g.s.after(heldWait, guardEnterMsg{g, g.keys}) }

func (g *guard) counts(msg guardEnterMsg) bool { return msg.g == g && msg.keys == g.keys }

// cutPath makes a path fit in w cells and keeps its end, the file's name: that is what tells two
// paths apart.
func cutPath(path string, w int) string {
	all := ansi.StringWidth(path)
	if all <= w {
		return path
	}
	name := 0
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			name = ansi.StringWidth(path[i:])
			break
		}
	}
	end := min(max(name, w/2), max(0, w-1))
	return ansi.Truncate(path, max(0, w-1-end), "") + "…" + ansi.TruncateLeft(path, all-end, "")
}
