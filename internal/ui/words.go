package ui

import (
	"fmt"
	"image/color"
	"strings"
	"time"
	"unicode"

	"andre/internal/app"
	"andre/internal/git"
	"andre/internal/link"
)

// count is "1 file", "2 files".
func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// plain replaces control characters: a file name or an error must not bring its own colours.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// state is the right of the header.
func (s *shell) state() (string, color.Color) {
	switch {
	case s.settingUp():
		return "", nil
	case s.slow:
		return s.spinner() + " loading", s.t.Waiting
	case s.loadErr != nil:
		return "cannot read", s.t.Danger
	case s.snap == nil:
		return "", nil
	case !s.snap.InSync:
		return fmt.Sprintf("%d to fix", len(s.snap.Problems)), s.t.Danger
	case s.snap.Config.Profile == "":
		return "no profile", s.t.Waiting
	}
	return "in sync", s.t.OK
}

// mark is how a package shows: a mark, a word and a colour.
func (s *shell) mark(p app.Package) (icon, word string, tone color.Color) {
	switch {
	case p.State == link.Conflict:
		return s.icons.Conflict, "conflict", s.t.Danger
	case p.State == link.Linked:
		return s.icons.Linked, "linked", s.t.OK
	case p.State == link.Folded:
		return s.icons.Folded, "linked as a folder", s.t.Waiting
	case p.State == link.Same:
		return s.icons.Same, "a copy, not a link", s.t.Waiting
	case p.Partial():
		return s.icons.Partial, "partly linked", s.t.Waiting
	}
	return s.icons.Missing, "not linked", s.t.Waiting
}

func (s *shell) fileMark(st link.State) (icon, word string, tone color.Color) {
	switch st {
	case link.Linked:
		return s.icons.Linked, "", s.t.OK
	case link.Folded:
		return s.icons.Folded, "in a linked folder", s.t.Waiting
	case link.Same:
		return s.icons.Same, "a copy", s.t.Waiting
	case link.Conflict:
		return s.icons.Conflict, "conflict", s.t.Danger
	}
	return s.icons.Missing, "not linked", s.t.Waiting
}

// resultWords says what a plan did.
func resultWords(rep link.Report, title string, short func(string) string) string {
	linked, removed, copied, back := 0, 0, 0, 0
	for _, step := range rep.Done {
		switch step.Kind {
		case link.KindRemove, link.KindRemoveStale:
			removed++
		case link.KindCopyOut:
			copied++
		case link.KindPutBack, link.KindGiveBack:
			back++
		default:
			linked++
		}
	}
	var parts []string
	add := func(n int, verb, what string) {
		if n > 0 {
			parts = append(parts, verb+" "+count(n, what))
		}
	}
	add(linked, "linked", "file")
	add(removed, "removed", "link")
	add(copied, "copied out", "file")
	add(back, "put back", "file")
	add(len(rep.Skipped), "skipped", "file")
	text := "Done: " + title
	if len(parts) > 0 {
		text = strings.Join(parts, ", ")
		text = strings.ToUpper(text[:1]) + text[1:]
	}
	text += "."
	if rep.Backup != "" {
		text += " Backup: " + short(rep.Backup)
	}
	return text
}

// planWords says what the steps of a plan will do. A file that is in the way is not a link that is
// replaced: people look for what happens to their files.
func planWords(steps []link.Step) []string {
	n := map[link.Kind]int{}
	for _, step := range steps {
		n[step.Kind]++
	}
	become := func(n int, one, into, intoMany string) string {
		if n == 1 {
			return "1 " + one + " becomes " + into
		}
		return count(n, one) + " become " + intoMany
	}
	var out []string
	add := func(n int, text string) {
		if n > 0 {
			out = append(out, text)
		}
	}
	files, remove := n[link.KindBackUp]+n[link.KindKeepMine], n[link.KindRemove]+n[link.KindRemoveStale]
	add(files, become(files, "file", "a link", "links"))
	add(n[link.KindLink], count(n[link.KindLink], "link")+" to make")
	add(n[link.KindReplace], count(n[link.KindReplace], "link")+" to change")
	add(n[link.KindUnfold], become(n[link.KindUnfold], "linked folder", "a real one", "real ones"))
	add(remove, count(remove, "link")+" to remove")
	back := n[link.KindPutBack] + n[link.KindGiveBack]
	add(back, become(back, "link", "your file again", "your files again"))
	add(n[link.KindCopyOut], become(n[link.KindCopyOut], "link", "a real copy", "real copies"))
	return out
}

// changeWords says what an applied change did, and where to find what it took out of the repo.
func changeWords(c *app.Change, rep link.Report, short func(string) string) string {
	text, done := resultWords(rep, c.Title, short), "Done: "+c.Title+"."
	if len(c.Repo) > 0 && !strings.HasPrefix(text, done) {
		text = done + " " + text
	}
	if c.Trash != "" {
		text += "\nTrash: " + short(c.Trash) // on a line of its own, or the path is broken
	}
	return text
}

// gitWords is the state of the repo: the branch, and how it stands to its remote.
func gitWords(g git.Status) (branch, remote string) {
	branch = g.Branch
	if branch == "" {
		branch = "no branch"
	}
	var parts []string
	if g.Ahead > 0 {
		parts = append(parts, count(g.Ahead, "commit")+" to push")
	}
	if g.Behind > 0 {
		parts = append(parts, count(g.Behind, "commit")+" to pull")
	}
	switch {
	case g.Upstream == "":
		remote = "not linked to a remote"
	case len(parts) == 0:
		remote = "same as " + g.Upstream
	default:
		remote = strings.Join(parts, ", ")
	}
	return branch, remote
}

// clashWords is app's text about a clash, or a stopped rename, without its last part, which names a command for a shell.
func clashWords(text string) string {
	if i := strings.LastIndex(text, ": "); i > 0 {
		return text[:i]
	}
	return text
}

// ago is a time for people.
func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return "at an unknown time"
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return count(int(d/time.Minute), "minute") + " ago"
	case d < 24*time.Hour:
		return count(int(d/time.Hour), "hour") + " ago"
	case d < 60*24*time.Hour:
		return count(int(d/(24*time.Hour)), "day") + " ago"
	}
	return "on " + t.Format("2006-01-02")
}

func size(n int64) string {
	switch {
	case n < 1024:
		return count(int(n), "byte")
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

func upper(s string) string { return strings.ToUpper(s) }
