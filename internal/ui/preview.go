package ui

import (
	"context"
	"fmt"
	"image/color"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/ui/kit"
)

const (
	previewWait  = 60 * time.Millisecond // on the same row before its file is read
	previewCache = 50
	previewMax   = 128 << 10 // bytes of a file that are read
	previewLine  = 1000      // characters of a line that are kept
)

// ink is the role of a piece of code. The colour is chosen when it is drawn, so a new theme needs
// no new reading.
type ink int

const (
	inkText ink = iota
	inkSoft
	inkDim
	inkKeyword
	inkName
	inkString
	inkNumber
	inkBad
)

func (i ink) of(t *kit.Theme) color.Color {
	switch i {
	case inkSoft:
		return t.Soft
	case inkDim:
		return t.Dim
	case inkKeyword:
		return t.Title
	case inkName:
		return t.Accent
	case inkString:
		return t.OK
	case inkNumber:
		return t.Warn
	case inkBad:
		return t.Danger
	}
	return t.Text
}

func inkOf(k chroma.TokenType) ink {
	switch {
	case k == chroma.CommentPreproc:
		return inkNumber
	case k.InCategory(chroma.Comment):
		return inkDim
	case k == chroma.KeywordConstant, k == chroma.NameConstant, k.InSubCategory(chroma.LiteralNumber):
		return inkNumber
	case k.InCategory(chroma.Keyword), k == chroma.GenericHeading, k == chroma.GenericSubheading:
		return inkKeyword
	case k.InSubCategory(chroma.LiteralString), k == chroma.GenericInserted:
		return inkString
	case k == chroma.NameTag, k == chroma.NameAttribute, k == chroma.NameClass, k == chroma.NameNamespace,
		k == chroma.NameDecorator, k.InSubCategory(chroma.NameFunction), k.InSubCategory(chroma.NameBuiltin):
		return inkName
	case k.InCategory(chroma.Operator), k == chroma.Punctuation:
		return inkSoft
	case k == chroma.GenericDeleted:
		return inkBad
	}
	return inkText
}

type span struct {
	ink  ink
	text string
}

// lexerFor finds the language by name, then by a first line such as #!/bin/sh. Most other files of
// a home are lists of settings, for which ini is right enough.
func lexerFor(path, text string) chroma.Lexer {
	name := filepath.Base(path)
	switch parent := filepath.Base(filepath.Dir(path)); {
	case strings.HasSuffix(name, ".gitconfig") || parent == "git" && name == "config":
		return lexers.Get("ini")
	case parent == "ghostty":
		return lexers.Get("ini")
	case parent == ".ssh" || strings.HasSuffix(name, "tmux.conf") || strings.HasSuffix(name, "profile") || name == ".zshenv":
		return lexers.Get("bash") // for the comments and the strings
	}
	if l := lexers.Match(name); l != nil {
		return l
	}
	first, _, _ := strings.Cut(text, "\n")
	if strings.HasPrefix(first, "#!") {
		if l := lexers.Analyse(first + "\n"); l != nil {
			return l
		}
		return lexers.Get("bash")
	}
	for i, line := range strings.SplitN(text, "\n", 40) {
		if i < 39 && (strings.Contains(line, "=") || strings.HasPrefix(line, "[") || strings.HasPrefix(line, "#")) {
			return lexers.Get("ini")
		}
	}
	return nil
}

// inked is a text in lines of coloured pieces.
func inked(path, text string) [][]span {
	raw := splitLines(text)
	for i, l := range raw {
		l = strings.TrimSuffix(l, "\r")
		if r := []rune(l); len(r) > previewLine {
			l = string(r[:previewLine]) + "…"
		}
		raw[i] = plain(strings.ReplaceAll(l, "\t", "    "))
	}
	if l := lexerFor(path, text); l != nil {
		if out := tokenised(l, strings.Join(raw, "\n")+"\n"); len(out) >= len(raw) {
			return out[:len(raw)]
		}
	}
	out := make([][]span, len(raw))
	for i, l := range raw {
		out[i] = []span{{inkText, l}}
	}
	return out
}

// tokenised is nil when the lexer cannot read the text: it is then shown without colours.
func tokenised(l chroma.Lexer, text string) (out [][]span) {
	defer func() {
		if recover() != nil { // how an iterator of Chroma reports an error
			out = nil
		}
	}()
	tokens, err := chroma.Coalesce(l).Tokenise(nil, text)
	if err != nil {
		return nil
	}
	out = [][]span{nil}
	for tok := range tokens.Stdlib() {
		for i, piece := range strings.Split(tok.Value, "\n") {
			if i > 0 {
				out = append(out, nil)
			}
			if piece != "" {
				out[len(out)-1] = append(out[len(out)-1], span{inkOf(tok.Type), piece})
			}
		}
	}
	return out
}

// want is what the preview is asked to show.
type want struct {
	path   string
	dir    bool
	secret string // why it may be a secret, when that is known
	judge  bool   // it is not known: the preview finds out
	other  string // the file that a diff shows beside it: a secret in that one counts too
}

// shown is what was read for a want.
type shown struct {
	app.Preview
	secret string // why it is not shown until it is opened
	lines  [][]span
	kids   []app.Entry
	files  int // in a folder, with the ones deeper down
	bytes  int64
	more   bool // the folder has more than was counted
	err    error
}

// preview is the panel that shows what is in the selected file. It reads after a short wait, so
// that running through a list reads nothing.
type preview struct {
	s    *shell
	want want
	now  *shown // on screen; it stays there until the next one is read
	at   want   // what now is about
	slow bool   // now is not what is wanted, and that takes a while

	seq    int
	gen    int // cached ones of before belong to an older snapshot
	stop   context.CancelFunc
	cache  map[want]*shown
	order  []want // of the cache, the oldest first
	offset int
	page   int
	length int
}

type (
	previewDueMsg  struct{ seq int }
	previewSlowMsg struct{ seq int }
	previewReadMsg struct {
		want want
		seq  int
		gen  int
		got  *shown
	}
)

func newPreview(s *shell) *preview { return &preview{s: s, cache: map[want]*shown{}} }

// ask changes what is wanted.
func (p *preview) ask(w want) tea.Cmd {
	if w == p.want {
		return nil
	}
	p.want = w
	return p.start()
}

func (p *preview) start() tea.Cmd {
	p.seq++
	p.slow = false
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
	if p.want.path == "" {
		p.now, p.at = nil, want{}
		return nil
	}
	if got := p.cache[p.want]; got != nil {
		p.show(p.want, got)
		return nil
	}
	return p.s.after(previewWait, previewDueMsg{p.seq})
}

// forget reads everything again: something may have changed on disk.
func (p *preview) forget() tea.Cmd {
	p.gen++
	p.cache, p.order = map[want]*shown{}, nil
	return p.start()
}

func (p *preview) show(w want, got *shown) {
	if w != p.at {
		p.offset = 0
	}
	p.now, p.at, p.slow = got, w, false
}

func (p *preview) due(msg previewDueMsg) tea.Cmd {
	if msg.seq != p.seq {
		return nil
	}
	ctx, stop := context.WithCancel(p.s.ctx)
	p.stop = stop
	w, gen, be, snap := p.want, p.gen, p.s.be, p.s.snap
	return tea.Batch(func() tea.Msg {
		defer stop()
		return previewReadMsg{w, msg.seq, gen, readPreview(ctx, be, snap, w)}
	}, p.s.after(slowAfter, previewSlowMsg{msg.seq}))
}

func (p *preview) late(msg previewSlowMsg) {
	p.slow = msg.seq == p.seq && p.stop != nil
}

func (p *preview) read(msg previewReadMsg) {
	if msg.gen == p.gen && (msg.got.err == nil || msg.seq == p.seq) && p.cache[msg.want] == nil {
		p.cache[msg.want] = msg.got
		if p.order = append(p.order, msg.want); len(p.order) > previewCache {
			delete(p.cache, p.order[0])
			p.order = p.order[1:]
		}
	}
	if msg.seq == p.seq {
		p.stop = nil
		p.show(msg.want, msg.got)
	}
}

func readPreview(ctx context.Context, be Backend, snap *app.Snapshot, w want) *shown {
	out := &shown{}
	if out.Preview, out.err = be.Preview(w.path, previewMax); out.err != nil {
		return out
	}
	if w.dir {
		if out.kids, out.err = be.List(ctx, snap, w.path, true); out.err == nil {
			out.files, out.bytes, out.more, out.err = be.FolderSize(ctx, w.path)
		}
		return out
	}
	out.secret = w.secret
	for _, path := range []string{w.path, w.other} {
		if path == "" || path == w.path && !w.judge || out.secret != "" {
			continue
		}
		if out.secret, out.err = secretOf(ctx, be, snap, path); out.err != nil {
			return out // when it cannot be told, the text is not shown either
		}
	}
	if ctx.Err() == nil && len(out.Text) > 0 {
		out.lines = inked(w.path, string(out.Text))
	}
	if ctx.Err() != nil {
		out.err = ctx.Err() // it was not finished, so it must not be kept
	}
	return out
}

// secretOf says why a file may be a secret, or "".
func secretOf(ctx context.Context, be Backend, snap *app.Snapshot, path string) (string, error) {
	entries, err := be.List(ctx, snap, filepath.Dir(path), true)
	for _, e := range entries {
		if e.Path == path {
			return e.Secret, err
		}
	}
	return "", err
}

// secretHead says that what is wanted may be a secret, or is nil.
func (p *preview) secretHead(open bool) []string {
	if p.now.secret == "" {
		return nil
	}
	head := []string{kit.Fg(p.s.t.Warn).Render(p.s.icons.Warn + " may be a secret: " + plain(p.now.secret))}
	if !open {
		head = append(head, kit.Fg(p.s.t.Dim).Render("Enter shows it."))
	}
	return head
}

func (p *preview) scroll(lines int) {
	p.offset = min(max(0, p.offset+lines), max(0, p.length-p.page))
}

func (p *preview) nav(key string) bool {
	lines, ok := map[string]int{
		"up": -1, "k": -1, "down": 1, "j": 1, "pgup": 1 - p.page, "pgdown": p.page - 1,
		"home": -p.length, "g": -p.length, "end": p.length, "G": p.length,
	}[key]
	p.scroll(lines)
	return ok
}

// about is the file in a few words, for the border.
func (p *preview) about() string {
	n := p.now
	switch {
	case n == nil || n.err != nil:
		return ""
	case p.at.dir:
		more := ""
		if n.more {
			more = "more than "
		}
		return more + count(n.files, "file") + " · " + size(n.bytes)
	case len(n.lines) > 0 && !n.Cut:
		return count(len(n.lines), "line") + " · " + size(n.Size)
	}
	return size(n.Size)
}

// draw shows what was read in w by h cells. Only the lines on screen get their colours.
func (p *preview) draw(w, h int, open bool) kit.Block {
	t, n := p.s.t, p.now
	dim, soft := kit.Fg(t.Dim), kit.Fg(t.Soft)
	p.page, p.length = h, 0
	switch {
	case p.want.path == "":
		return kit.Text(w, dim.Render("Nothing is selected."))
	case p.slow || n == nil:
		return kit.Text(w, dim.Render("Reading…"))
	case n.err != nil:
		return kit.Text(w, kit.Fg(t.Danger).Render(plain(n.err.Error())))
	}
	var head []string
	if n.Link != "" {
		head = append(head, kit.Fg(t.Accent).Render(p.s.icons.Link)+" a link to "+plain(n.Link))
	}
	head = append(head, p.secretHead(open)...)
	if n.secret != "" && !open {
		return kit.Text(w, head...)
	}
	switch {
	case p.at.dir:
		return p.window(head, w, h, len(n.kids), func(i, _ int) string { return p.kid(n.kids[i], w) }, soft.Render("An empty folder."))
	case n.Mode.IsRegular() && n.Binary:
		return kit.Text(w, append(head, soft.Render("A binary file, "+size(n.Size)+", changed "+ago(n.Mod, time.Now())+"."))...)
	case n.Mode.IsRegular():
		if n.Cut {
			head = append(head, kit.Fg(t.Warn).Render(fmt.Sprintf("Too large to show whole (%s): this is the start.", size(n.Size))))
		}
		digits := len(fmt.Sprint(len(n.lines)))
		return p.window(head, w, h, len(n.lines), func(i, room int) string {
			var b strings.Builder
			b.WriteString(dim.Render(fmt.Sprintf("%*d", digits, i+1)) + "  ")
			for _, x := range n.lines[i] {
				b.WriteString(kit.Fg(x.ink.of(t)).Render(x.text))
			}
			return ansi.Truncate(b.String(), room, "…")
		}, soft.Render("An empty file."))
	case n.Link != "":
		return kit.Text(w, append(head, kit.Fg(t.Waiting).Render("It leads to nothing."))...)
	}
	return kit.Text(w, append(head, soft.Render("Not a file: a socket, a pipe or a device."))...)
}

// window is head and then the rows from the offset on, with a scrollbar when there are more.
func (p *preview) window(head []string, w, h, rows int, row func(i, room int) string, empty string) kit.Block {
	top := kit.Text(w, head...)
	if rows == 0 {
		return kit.Below(top, kit.Text(w, empty))
	}
	p.page, p.length = max(1, h-len(top.Lines)), rows
	p.scroll(0)
	room := w
	if rows > p.page {
		room = max(1, w-2)
	}
	body := kit.Block{W: w}
	size, at := max(1, p.page*p.page/rows), 0
	if rows > p.page {
		at = p.offset * (p.page - size) / (rows - p.page)
	}
	for y := 0; y < p.page && p.offset+y < rows; y++ {
		line := pad(row(p.offset+y, room), room)
		if rows > p.page {
			bar := kit.Fg(p.s.t.Border).Render(" │")
			if y >= at && y < at+size {
				bar = kit.Fg(p.s.t.Soft).Render(" ┃")
			}
			line += bar
		}
		body.Lines = append(body.Lines, line)
	}
	return kit.Below(top, body)
}

func (p *preview) kid(e app.Entry, w int) string {
	t := p.s.t
	icon, name := p.s.entryIcon(e, false), plain(e.Name)
	right := ""
	if !e.Dir {
		right = shortSize(e.Size)
	}
	room := max(1, min(w, 60)-len(right)-4)
	return icon + " " + pad(ansi.Truncate(name, room, "…"), room) + "  " + kit.Fg(t.Dim).Render(right)
}

// entryIcon is the icon of a file, a folder or a link.
func (s *shell) entryIcon(e app.Entry, open bool) string {
	switch {
	case e.Dir && open:
		return kit.Fg(s.t.Accent).Render(s.icons.FolderOpen)
	case e.Dir:
		return kit.Fg(s.t.Accent).Render(s.icons.Folder)
	case e.Link:
		return kit.Fg(s.t.Title).Render(s.icons.Link)
	}
	return kit.Fg(s.t.Dim).Render(s.icons.File)
}

// shortSize is a size for a column.
func shortSize(n int64) string {
	units := []string{"B", "K", "M", "G", "T"}
	f, i := float64(n), 0
	for f >= 1000 && i < len(units)-1 {
		f, i = f/1024, i+1
	}
	if i == 0 || f >= 9.95 {
		return fmt.Sprintf("%.0f %s", f, units[i])
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}
