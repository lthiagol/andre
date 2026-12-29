package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/ui/kit"
)

const (
	changePanel = "panel:change"
	diffPanel   = "panel:diff"
)

// review shows a change before anything is written: conflicts first, then each step. It is the
// only way to apply one.
type review struct {
	s      *shell
	change *app.Change
	plan   planFn // to make it again
	back   screen // the screen it was opened from, which it goes back to; nil for a tab
	rows   []reviewRow
	list   picker

	inDiff bool // the focus is on the diff
	offset int  // of the diff
	page   int  // rows of the diff on screen
	length int  // rows of the diff
	short  bool // no room for both panels: the one with the focus is shown

	guard guard // of Apply

	secrets map[int]bool // conflicts that got their own yes to a possible secret
}

type reviewRow struct {
	key                     string // "" is a heading
	mark, path, pkg, reason string
	conflict                int // -1 for the others
}

func newReview(s *shell, c *app.Change, plan planFn) *review {
	r := &review{s: s, change: c, plan: plan, guard: guard{s: s}, secrets: map[int]bool{}}
	r.fill()
	keys := make([]string, len(r.rows))
	for i, row := range r.rows {
		keys[i] = row.key
	}
	r.list.set(keys)
	return r
}

// stepWords is the reason of a step; a new link needs none.
func stepWords(step link.Step) string {
	switch step.Kind {
	case link.KindReplace:
		if step.Back != "" { // first: a narrow window cuts the end off
			return "back to " + step.Back + ", was " + step.Was
		}
		return "was " + step.Was
	case link.KindBackUp:
		return "the same content; yours goes to the backup"
	case link.KindUnfold:
		return "a linked folder becomes a real one"
	case link.KindRemoveStale:
		return "leads to nothing"
	case link.KindCopyOut:
		return "a real copy stays"
	case link.KindPutBack:
		return "the file from the backup comes back"
	case link.KindGiveBack:
		return "yours stays as a real file; the package gets its own back"
	}
	return ""
}

func isRemove(k link.Kind) bool {
	return k == link.KindRemove || k == link.KindRemoveStale || k == link.KindCopyOut
}

// nothing says that there is nothing to apply. Lines about the repo are always shown.
func (r *review) nothing() bool { return r.change.Empty() && len(r.change.Repo) == 0 }

func (r *review) fill() {
	short, plan := r.s.be.Short, r.change.Plan
	group := func(name string, rows []reviewRow) {
		if len(rows) == 0 {
			return
		}
		if len(r.rows) > 0 {
			r.rows = append(r.rows, reviewRow{conflict: -1})
		}
		r.rows = append(r.rows, reviewRow{path: name, conflict: -1})
		for i := range rows {
			rows[i].key = fmt.Sprintf("change:%s/%s/%s/%d", name, rows[i].pkg, rows[i].path, i)
		}
		r.rows = append(r.rows, rows...)
	}
	var conflicts, inRepo, replace, links, remove, stays, also []reviewRow
	busy, touched := map[string]bool{}, map[string]bool{} // packages and paths that something happens to
	for i, c := range plan.Conflicts {
		why := c.File.Why
		if c.File.At != c.File.Target {
			why += " at " + short(c.File.At)
		}
		busy[c.File.Package] = true
		conflicts = append(conflicts, reviewRow{path: short(c.File.Target), pkg: c.File.Package, reason: why, conflict: i})
	}
	for _, step := range plan.Steps {
		busy[step.Package], touched[step.Target] = true, true
		row := reviewRow{path: short(step.Target), pkg: step.Package, reason: stepWords(step), conflict: -1}
		switch {
		case isRemove(step.Kind):
			row.mark = "-"
			remove = append(remove, row)
		case step.Kind == link.KindLink:
			row.mark = "+"
			links = append(links, row)
		default:
			row.mark = "~"
			replace = append(replace, row)
		}
		for _, rel := range step.NotLinked {
			stays = append(stays, reviewRow{path: "~/" + rel, pkg: step.Package, reason: "stays in the repo, without a link", conflict: -1})
		}
	}
	for _, f := range plan.Left {
		busy[f.Package] = true
		stays = append(stays, reviewRow{path: short(f.Target), pkg: f.Package, reason: "not a link of andre: left alone", conflict: -1})
	}
	for _, line := range r.change.Repo {
		inRepo = append(inRepo, reviewRow{path: line, conflict: -1})
	}
	var same []string
	for _, p := range r.s.snap.Packages {
		// A step that replaces a link names only the new package, so the links count too.
		if !busy[p.Name] && slices.ContainsFunc(p.Files, func(f link.File) bool {
			return f.State == link.Linked && !touched[f.Target] || f.State == link.Folded && !touched[f.At]
		}) {
			same = append(same, p.Name)
		}
	}
	if len(same) > 0 {
		stays = append(stays, reviewRow{path: strings.Join(same, ", "), conflict: -1})
	}
	for _, n := range r.change.Notes {
		also = append(also, reviewRow{path: n, conflict: -1})
	}
	group("CONFLICT", conflicts)
	group("IN THE REPO", inRepo)
	group("REPLACE", replace)
	group("LINK", links)
	group("REMOVE", remove)
	group("STAYS", stays)
	group("ALSO", also)
}

func (r *review) title() string { return "Review" }

// takes: the arrows go between the list and the diff, and with nothing to apply any key goes back.
func (r *review) takes(key string) bool { return key == "←→" || key == "1-4" && r.nothing() }

func (r *review) keys() []bind {
	if r.nothing() {
		return []bind{{key: "esc", label: "back", about: "back", always: true}}
	}
	var out []bind
	if !r.inDiff && r.list.moves() || r.inDiff && r.length > r.page {
		out = append(out, bind{key: "↑↓", send: "down", label: "move", about: "move; also j and k, pgup and pgdn, g and G"})
	}
	i, atConflict := r.conflict()
	if atConflict {
		for _, b := range []bind{
			{key: "r", label: "keep repo", about: "keep repo: your file goes to the backup, the link takes its place"},
			{key: "m", label: "keep mine", about: "keep mine: your file goes into the package, then it is linked"},
			{key: "x", label: "skip", about: "skip: leave the file as it is"},
		} {
			if slices.Contains(r.change.Plan.Allowed(i), answerKeys[b.key]) {
				out = append(out, b)
			}
		}
	}
	if r.waiting() > 0 {
		out = append(out, bind{key: "R M X", about: "the same answer for every conflict that has none yet; M leaves out what may be a secret"})
	}
	if atConflict {
		out = append(out, bind{key: "tab", label: "diff", about: "between the list and the diff; ←→ too"})
	}
	label := "apply"
	if r.waiting() > 0 {
		label = "next conflict"
	}
	return append(out,
		bind{key: "enter", label: label, about: "apply, when every conflict has an answer", always: true, off: r.waiting() == 0 && !r.guard.calm},
		bind{key: "esc", label: "cancel", about: "go back; nothing is changed", always: true})
}

// waiting is how many conflicts have no answer.
func (r *review) waiting() int {
	n := 0
	for _, c := range r.change.Plan.Conflicts {
		if c.Answer == link.Unanswered {
			n++
		}
	}
	return n
}

// conflict is the index of the selected conflict.
func (r *review) conflict() (int, bool) {
	if r.list.key == "" {
		return 0, false
	}
	i := r.rows[r.list.Cursor].conflict
	return i, i >= 0
}

func (r *review) looking() (link.File, bool) {
	i, ok := r.conflict()
	if !ok {
		return link.File{}, false
	}
	return r.change.Plan.Conflicts[i].File, true
}

var answerKeys = map[string]link.Answer{"r": link.KeepRepo, "m": link.KeepMine, "x": link.Skip}

func (r *review) update(msg tea.Msg) (tea.Cmd, bool) {
	was := r.list.key
	defer func() {
		if r.list.key != was {
			r.offset = 0
			if _, ok := r.conflict(); !ok {
				r.inDiff = false
			}
		}
	}()
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return r.onKey(msg)
	case guardCalmMsg:
		r.guard.calmed(msg)
		return nil, false
	case guardEnterMsg:
		// Not after ctrl+c: the program is ending.
		if r.guard.counts(msg) && r.s.applying == nil && r.s.ctx.Err() == nil {
			return r.s.apply(r.change, r.plan), true
		}
		return nil, false
	case clickMsg:
		switch {
		// A second click only selects again: applying is a decision of its own.
		case msg.id == changePanel, r.list.pick(msg.id):
			r.inDiff = false
		case msg.id == diffPanel:
			_, r.inDiff = r.conflict()
		}
	case wheelMsg:
		if msg.panel == diffPanel {
			r.scrollDiff(msg.lines)
		} else {
			r.list.scroll(msg.lines)
		}
	default:
		return nil, false
	}
	return nil, true
}

func (r *review) scrollDiff(lines int) {
	r.offset = min(max(0, r.offset+lines), max(0, r.length-r.page))
}

func (r *review) onKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	key := k.String()
	counts := r.guard.key(k)
	if r.nothing() {
		if key == "q" || key == "?" || key == "t" {
			return nil, false
		}
		return r.s.closeReview(), true
	}
	plan := r.change.Plan
	switch key {
	case "r", "m", "x":
		if i, ok := r.conflict(); ok && slices.Contains(plan.Allowed(i), answerKeys[key]) {
			return r.answer(i, answerKeys[key]), true
		}
	case "R", "M", "X":
		a, left := answerKeys[strings.ToLower(key)], 0
		for i, c := range plan.Conflicts {
			if c.Answer == link.Unanswered && slices.Contains(plan.Allowed(i), a) {
				if a == link.KeepMine && r.secret(i) != "" {
					left++ // each of those needs a yes of its own
					continue
				}
				if err := plan.Answer(i, a); err != nil {
					return r.s.fail(err), true
				}
			}
		}
		if left > 0 {
			return r.s.say(count(left, "file") + " may be a secret and got no answer: press m on each to keep yours."), true
		}
	case "enter":
		switch {
		case !plan.Ready():
			return r.next(), true
		case counts:
			return r.guard.wait(), true
		}
	case "esc":
		return r.s.closeReview(), true
	case "tab", "shift+tab", "left", "right":
		_, ok := r.conflict()
		r.inDiff = ok && !r.inDiff
	default:
		if r.inDiff {
			return nil, r.navDiff(key)
		}
		return nil, r.list.nav(key)
	}
	return nil, true
}

// clicked: a click on Apply is no held key, so it does not wait for a second one.
func (r *review) clicked(key string) (tea.Cmd, bool) {
	if key != "enter" || r.nothing() || !r.change.Plan.Ready() {
		return nil, false
	}
	if !r.guard.calm {
		return nil, true
	}
	return r.s.apply(r.change, r.plan), true
}

// secret says why keep mine on a conflict needs a yes of its own, or "".
func (r *review) secret(i int) string {
	if r.secrets[i] || !slices.Contains(r.change.Plan.Allowed(i), link.KeepMine) {
		return ""
	}
	return r.change.SecretFor(i)
}

// answer answers one conflict. Keep mine puts the file in the repo, so one that may be a secret is
// asked about first. Only the reason is shown, never what is in it.
func (r *review) answer(i int, a link.Answer) tea.Cmd {
	why := r.secret(i)
	if a != link.KeepMine || why == "" {
		if err := r.change.Plan.Answer(i, a); err != nil {
			return r.s.fail(err)
		}
		return nil
	}
	r.s.dlg = &choice{s: r.s, title: "THIS MAY BE A SECRET", danger: true, at: 1,
		lines: []string{
			plain(r.s.be.Short(r.change.Plan.Conflicts[i].File.Target) + ": " + why), "",
			"Keep mine puts it in the repo, and everyone who can read the repo can then read it.",
		},
		options: []option{
			{"y", actPutInRepo, func() tea.Cmd {
				r.secrets[i], r.change.SecretsOK = true, true
				return r.answer(i, a)
			}},
			{"esc", actCancel, nil},
		}}
	return nil
}

func (r *review) navDiff(key string) bool {
	lines, ok := map[string]int{
		"up": -1, "k": -1, "down": 1, "j": 1, "pgup": 1 - r.page, "pgdown": r.page - 1,
		"home": -r.length, "g": -r.length, "end": r.length, "G": r.length,
	}[key]
	r.scrollDiff(lines)
	return ok
}

// next selects the next conflict without an answer.
func (r *review) next() tea.Cmd {
	was, n := r.list.Cursor, len(r.rows)
	for d := 1; d <= n; d++ {
		i := (r.list.Cursor + d) % n
		if c := r.rows[i].conflict; c >= 0 && r.change.Plan.Conflicts[c].Answer == link.Unanswered {
			r.list.at(i)
			break
		}
	}
	if r.list.Cursor == was {
		return r.s.say("This conflict needs an answer: r keeps the repo's, m keeps yours, x skips it.")
	}
	return nil
}

// counts says what the plan does, in words: on a second line what does not fit w cells.
func (r *review) counts(w int) []string {
	t := r.s.t
	var parts []string
	if n, all := r.waiting(), len(r.change.Plan.Conflicts); n > 0 {
		parts = append(parts, kit.Bold(t.Danger).Render(count(n, "conflict")+" to answer"))
	} else if all > 0 {
		parts = append(parts, kit.Fg(t.OK).Render(count(all, "conflict")+" answered"))
	}
	parts = append(parts, planWords(r.change.Plan.Steps)...)
	if len(parts) == 0 {
		parts = append(parts, "no links change")
	}
	const gap = "   "
	lines := parts[:1:1]
	for _, p := range parts[1:] {
		if last := len(lines) - 1; ansi.StringWidth(lines[last]+gap+p) <= w {
			lines[last] += gap + p
		} else {
			lines = append(lines, p)
		}
	}
	return lines
}

func (r *review) draw(w, h int) kit.Block {
	t := r.s.t
	title := upper(plain(r.change.Title))
	whole := kit.Rect{W: w, H: h}
	if r.nothing() {
		iw, _ := whole.Inner()
		lines := []string{kit.Fg(t.OK).Render(r.s.icons.Linked) + " Nothing to change."}
		for _, n := range r.change.Notes {
			lines = append(lines, plain(n))
		}
		lines = append(lines, "", kit.Fg(t.Dim).Render("Any key goes back."))
		return kit.Grid(t, w, h, []kit.Panel{{Rect: whole, ID: changePanel, Title: title, Focused: true, Body: kit.Text(iw, lines...)}})
	}
	list, side := whole, kit.Rect{}
	r.short = h < 16
	_, atConflict := r.conflict()
	switch {
	case !atConflict: // nothing to compare: the list gets the room
	case w >= thirdW:
		cols := kit.Split(w, 1, 1)
		list.W = cols[0]
		side = kit.Rect{X: cols[0], W: cols[1], H: h}
	case r.short && r.inDiff:
		list, side = kit.Rect{}, whole
	case r.short:
	default:
		rows := min(len(r.rows)+6, h*3/5)
		list.H = max(rows, h/2)
		side = kit.Rect{Y: list.H, W: w, H: h - list.H}
	}
	var panels []kit.Panel
	if list.W > 0 {
		panels = append(panels, r.listPanel(list, title))
	}
	if side.W > 0 {
		panels = append(panels, r.diffPanel(side))
	}
	return kit.Grid(t, w, h, panels)
}

func (r *review) listPanel(rect kit.Rect, title string) kit.Panel {
	w, h := rect.Inner()
	t := r.s.t
	waiting := r.waiting()
	apply := actApply
	if waiting > 0 {
		apply = actApply.called("Apply waits for " + count(waiting, "answer"))
	}
	foot := kit.Buttons(t, w, []kit.Button{
		r.s.button("enter", apply, waiting > 0 || !r.guard.calm),
		r.s.button("esc", actCancel, false),
	})
	head := kit.Text(w, r.counts(w)...)
	if h >= 12 {
		head, foot = kit.Below(head, kit.Text(w, "")), kit.Below(kit.Text(w, ""), foot)
	}
	var paths, pkgs []string
	for _, row := range r.rows {
		if row.pkg != "" || row.mark != "" {
			paths, pkgs = append(paths, plain(row.path)), append(pkgs, plain(row.pkg))
		}
	}
	pathW, pkgW := widest(max(16, w/2), paths), widest(16, pkgs)
	lines := r.list.view(r.s, w, max(1, h-len(head.Lines)-len(foot.Lines)), !r.inDiff, func(i int, _ bool) kit.Row {
		return r.row(r.rows[i], pathW, pkgW)
	})
	return kit.Panel{Rect: rect, ID: changePanel, Title: title, Focused: !r.inDiff, Body: kit.Below(head, lines, foot)}
}

func (r *review) row(row reviewRow, pathW, pkgW int) kit.Row {
	t := r.s.t
	if row.key == "" {
		return kit.Row{Left: kit.Bold(t.Title).Render(row.path)}
	}
	out := kit.Row{ID: row.key}
	path := plain(row.path)
	if row.pkg == "" && row.mark == "" {
		out.Left = "  " + path
		if row.reason != "" {
			out.Left += "  " + kit.Fg(t.Soft).Render(plain(row.reason))
		}
		return out
	}
	mark := pad(row.mark, 1)
	switch {
	case row.conflict >= 0:
		mark = kit.Fg(t.Danger).Render(r.s.icons.Conflict)
		out.Right = kit.Fg(t.Waiting).Render("no answer yet")
		if r.secret(row.conflict) != "" {
			out.Right = kit.Fg(t.Warn).Render(r.s.icons.Warn+" may be a secret  ") + out.Right
		}
		if a := r.change.Plan.Conflicts[row.conflict].Answer; a != link.Unanswered {
			mark = kit.Fg(t.OK).Render(r.s.icons.Linked)
			out.Right = kit.Bold(t.OK).Render(a.String())
		}
	case row.mark == "+":
		mark = kit.Fg(t.OK).Render(mark)
	case row.mark == "~":
		mark = kit.Fg(t.Waiting).Render(mark)
	case row.mark == "-":
		mark = kit.Fg(t.Danger).Render(mark)
	}
	out.Left = mark + " " + pad(ansi.Truncate(path, pathW, "…"), pathW) + "  " +
		pad(ansi.Truncate(plain(row.pkg), pkgW, "…"), pkgW) + "  " + kit.Fg(t.Soft).Render(plain(row.reason))
	return out
}

func (r *review) diffPanel(rect kit.Rect) kit.Panel {
	w, h := rect.Inner()
	t := r.s.t
	p := kit.Panel{Rect: rect, ID: diffPanel, Title: "DIFF", Focused: r.inDiff}
	i, _ := r.conflict() // the panel is only drawn for one
	c := r.change.Plan.Conflicts[i]
	p.Title = "DIFF  " + plain(r.s.be.Short(c.File.At))
	allowed := r.change.Plan.Allowed(i)
	var buttons []kit.Button
	for _, b := range []struct {
		key string
		act action
	}{{"r", actKeepRepo}, {"m", actKeepMine}, {"x", actSkip}} {
		if c.Answer == answerKeys[b.key] {
			b.act = b.act.as(kit.OK)
		}
		buttons = append(buttons, r.s.button(b.key, b.act, !slices.Contains(allowed, answerKeys[b.key])))
	}
	head := kit.Buttons(t, w, buttons)
	if why := r.change.SecretFor(i); why != "" {
		head = kit.Below(head, kit.Text(w, ansi.Truncate(kit.Fg(t.Warn).Render(r.s.icons.Warn+" may be a secret: "+plain(why)), w, "…")))
	}
	if h >= 8 {
		head = kit.Below(head, kit.Text(w, ""))
	}
	rows := r.s.diffRows(r.s.lookAt(c.File), w)
	r.page, r.length = max(1, h-len(head.Lines)), len(rows)
	r.scrollDiff(0)
	if len(rows) > r.page {
		p.Note = fmt.Sprintf("%d-%d of %d", r.offset+1, min(r.offset+r.page, len(rows)), len(rows))
	}
	p.Body = kit.Below(head, kit.Block{W: w, Lines: cutAll(w, rows)}.Window(r.offset, w, r.page))
	return p
}
