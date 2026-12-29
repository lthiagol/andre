package ui

import (
	"errors"
	"sync"

	tea "charm.land/bubbletea/v2"

	"andre/internal/app"
)

// undoFn takes back what was done to make a change, when its review is cancelled. The text, if
// any, is shown.
type undoFn func(*app.Change) (string, error)

// undos holds the changes that need an undo until they are applied or cancelled. The commands use
// it too, so that nothing is forgotten when the program ends.
type undos struct {
	mu  sync.Mutex
	all map[*app.Change]undoFn
}

func (u *undos) add(c *app.Change, f undoFn) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.all == nil {
		u.all = map[*app.Change]undoFn{}
	}
	u.all[c] = f
}

func (u *undos) of(c *app.Change) undoFn {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.all[c]
}

// take is of, once.
func (u *undos) take(c *app.Change) undoFn {
	u.mu.Lock()
	defer u.mu.Unlock()
	f := u.all[c]
	delete(u.all, c)
	return f
}

// rest takes back everything that is left.
func (u *undos) rest() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	var errs []error
	for c, f := range u.all {
		_, err := f(c)
		errs = append(errs, err)
	}
	u.all = nil
	return errors.Join(errs...)
}

// undoneMsg is the end of an undo. then is what waited for it.
type undoneMsg struct {
	text string
	err  error
	then func() tea.Cmd
}

// undo takes a cancelled change back, then does then, which may be nil.
func (s *shell) undo(c *app.Change, then func() tea.Cmd) tea.Cmd {
	if s.undos.of(c) == nil {
		if then == nil {
			return nil
		}
		return then()
	}
	return tea.Batch(s.say("Cancelled. Taking the copies out…"), func() tea.Msg {
		out := undoneMsg{then: then}
		// The program waits for this. When it is ending already, Model.end does it.
		ran := s.work.do(func() {
			if f := s.undos.take(c); f != nil {
				if out.text, out.err = f(c); out.err != nil {
					s.undos.add(c, f) // rest tries once more at the end
				}
			}
		})
		if !ran {
			return nil
		}
		return out
	})
}

func (s *shell) undone(msg undoneMsg) tea.Cmd {
	s.outdate()
	var cmds []tea.Cmd
	switch d, open := s.dlg.(*note); {
	case msg.err != nil && open: // a message would hide behind it
		d.lines = append(d.lines, "", cleanLines(msg.err.Error()))
	case msg.err != nil:
		cmds = append(cmds, s.fail(msg.err))
	case msg.text != "":
		cmds = append(cmds, s.say(msg.text))
	}
	next := s.reload
	if msg.then != nil {
		next = msg.then
	}
	return tea.Batch(append(cmds, next())...)
}
