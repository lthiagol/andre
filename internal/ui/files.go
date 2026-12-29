package ui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/repo"
	"andre/internal/ui/kit"
)

const (
	fromPanel    = "panel:files:from"
	toPanel      = "panel:files:to"
	previewPanel = "panel:files:preview"

	toRowID = "files:to:"
	titleID = "files:title:" // and the key that a click on the title of a panel is

	peekMax = 40 // folders that are looked into to tell an old repo
)

// filesBackend is what the Files tab needs from andre.
type filesBackend interface {
	Home() string
	// Names calls each with the names in a folder until it says false. It reads nothing else.
	Names(dir string, each func(name string, dir bool) bool) error
	List(ctx context.Context, s *app.Snapshot, dir string, all bool) ([]app.Entry, error)
	Preview(path string, limit int) (app.Preview, error)
	// FolderSize counts the files under a folder; more says that it stopped before the end.
	FolderSize(ctx context.Context, dir string) (files int, bytes int64, more bool, err error)

	LookImport(ctx context.Context, s *app.Snapshot, src importer.Source, chosen []string, pkg string) (*importer.Preview, error)
	// CopyOnly says why the originals of an import cannot become links, or "".
	CopyOnly(src importer.Source, p *importer.Preview) string
	Import(ctx context.Context, s *app.Snapshot, p *importer.Preview, src importer.Source, pkg string, o app.ImportOptions) (*app.Change, []string, error)
	UndoImport(c *app.Change) error
	// DropImport takes out the copies of an import whose review never ended.
	DropImport(s *app.Snapshot, pkg string) (*app.Change, error)
	MoveFiles(s *app.Snapshot, from, to string, rels []string) (*app.Change, error)
	TakeOut(s *app.Snapshot, pkg string, rels []string) (*app.Change, error)

	// Sources are the folders that were the source before, the newest first.
	Sources() []string
	UsedSource(dir string) error
}

// place is what the source is, which says where a file of it lands in a package.
type place int

const (
	atHome  place = iota // the home or a folder in it: at the same place
	oldRepo              // each top folder is a package
	mirror               // the folder stands for a home
)

func (p place) String() string {
	return [...]string{"home", "old repo", "folder"}[p]
}

// focus is the panel that gets the keys.
type focus int

const (
	onFrom focus = iota
	onTo
	onPreview
)

// tally is how many files under a folder of the home are in packages.
type tally struct {
	files int
	pkg   string // "" for more than one
}

// toRow is a row of the target package: what it has, and what an import would bring.
type toRow struct {
	id, rel, name string
	depth         int
	dir           bool
	file          *link.File     // nil when the package does not have it
	item          *importer.Item // nil when it is not marked
	files         []string       // of a folder: the ones that the package has
}

// filesTab is the file manager: a source at the left, a package at the right, a preview.
type filesTab struct {
	s    *shell
	from *tree
	kind place
	sure bool             // false while andre finds out what kind of source this is
	was  map[string]place // the kind of each source so far, found or chosen
	all  bool             // also caches, history and what is not a dotfile
	seq  int              // of the newest listing
	last []string         // the sources of before; nil until they are read

	inside map[string]tally
	files  map[string]link.File // of the packages, by their place in the home

	target   string // the package; it may be a new one
	proposed bool   // the target was not chosen for this source: a mark may change it
	byHand   bool   // the target was picked from the packages, and not made for marked files
	to       picker
	toRows   []toRow
	closed   map[string]bool // folders of the package that are closed, by rel

	look     *importer.Preview // of the marked files; nil until it is read
	lookErr  error
	copyOnly string // why the originals of the marked files cannot become links, or ""
	lookSeq  int
	lookStop context.CancelFunc

	view  *preview
	at    focus
	list  focus // the list that the preview is about
	zoom  bool  // the preview fills the tab
	diff  bool  // the preview is a diff
	doff  scrolled
	input *textinput.Model // the filter; nil when it is not being typed

	importing string // the title of the import that waits for its review
	narrow    bool
	tops      []kit.Hit // what can be clicked on the borders of the panels
}

type (
	listedMsg struct {
		tree *tree
		dir  string
		seq  int
		kids []app.Entry
		err  error
	}
	placedMsg struct {
		root string
		kind place
		err  error
	}
	sourcesMsg    struct{ last []string }
	importLookMsg struct {
		seq      int
		got      *importer.Preview
		copyOnly string
		err      error
	}
	editedMsg struct{ err error }
)

func newFiles(s *shell) *filesTab {
	return &filesTab{s: s, view: newPreview(s), closed: map[string]bool{}, was: map[string]place{}}
}

func (f *filesTab) title() string { return "Files" }

// Reading.

func (f *filesTab) sync() tea.Cmd {
	snap := f.s.snap
	f.inside, f.files = map[string]tally{}, map[string]link.File{}
	home := f.s.be.Home()
	for _, p := range snap.Packages {
		for _, x := range p.Files {
			if _, seen := f.files[x.Target]; seen || p.Here == "" && x.State != link.Linked {
				continue
			}
			f.files[x.Target] = x
			if x.State == link.Missing {
				continue
			}
			for dir := filepath.Dir(x.Target); within(home, dir); dir = filepath.Dir(dir) {
				t := f.inside[dir]
				if t.files == 0 {
					t.pkg = p.Name
				} else if t.pkg != p.Name {
					t.pkg = ""
				}
				t.files++
				f.inside[dir] = t
			}
		}
	}
	var sources tea.Cmd
	if f.from == nil {
		f.from, f.kind, f.sure = newTree(home), atHome, true
		be := f.s.be
		sources = func() tea.Msg { return sourcesMsg{be.Sources()} }
	}
	look, only, err := f.look, f.copyOnly, f.lookErr
	cmd := f.relook()
	if cmd != nil && look != nil {
		// What was read stays until the new answer: an open dialog must not go blank. An import
		// checks every file again.
		f.look, f.copyOnly, f.lookErr = look, only, err
		f.fillTo()
	}
	return tea.Batch(sources, f.relist(), f.findKind(), cmd, f.view.forget())
}

// relist reads every open folder again.
func (f *filesTab) relist() tea.Cmd {
	var cmds []tea.Cmd
	for _, n := range f.from.openDirs() {
		cmds = append(cmds, f.read(n))
	}
	return tea.Batch(cmds...)
}

func (f *filesTab) read(n *node) tea.Cmd {
	f.seq++
	n.asked = f.seq
	seq, t, dir, all, s, snap := f.seq, f.from, n.Path, f.all, f.s, f.s.snap
	return func() tea.Msg {
		out := listedMsg{tree: t, dir: dir, seq: seq}
		out.kids, out.err = s.be.List(s.ctx, snap, dir, all)
		return out
	}
}

// findKind finds out beside the listing what kind of source this is. The answer is kept.
func (f *filesTab) findKind() tea.Cmd {
	root := f.from.root.Path
	if f.sure {
		return nil
	}
	if kind, ok := f.was[root]; ok {
		return f.placed(placedMsg{root: root, kind: kind})
	}
	be, home := f.s.be, f.s.be.Home()
	return func() tea.Msg {
		kind, err := placeOf(be, root, home)
		return placedMsg{root, kind, err}
	}
}

func (f *filesTab) placed(msg placedMsg) tea.Cmd {
	if msg.err != nil {
		return nil // the listing says why; the next reload asks again
	}
	if _, ok := f.was[msg.root]; !ok {
		f.was[msg.root] = msg.kind
	}
	if msg.root != f.from.root.Path || f.sure {
		return nil // the user went on, or chose the kind in the meantime
	}
	return f.setKind(msg.kind)
}

func (f *filesTab) setKind(kind place) tea.Cmd {
	same := f.kind == kind
	f.kind, f.sure = kind, true
	if same || len(f.from.marks) == 0 {
		return nil
	}
	f.from.clear() // they would land somewhere else now
	return tea.Batch(f.relook(), f.say("The marks are cleared: this is another kind of source."))
}

// placeOf tells what a folder is by the names in it: an old repo, a folder that stands for a home,
// or a part of the home. Only a part of the home gets links, so a repo is taken for one only when it
// lives there, and then CopyOnly sees to it.
func placeOf(be Backend, dir, home string) (place, error) {
	usual := []string{filepath.Join(home, ".config"), filepath.Join(home, ".local"), filepath.Join(home, ".cache")}
	if dir == home || slices.ContainsFunc(usual, func(u string) bool { return dir == u || within(u, dir) }) {
		return atHome, nil
	}
	marks := []string{".git", ".stowrc", repo.File}

	var folders []string
	isRepo, dots := false, false
	err := be.Names(dir, func(name string, isDir bool) bool {
		isRepo = isRepo || slices.Contains(marks, name)
		dots = dots || dotfile(name)
		if isDir && !strings.HasPrefix(name, ".") && len(folders) < peekMax {
			folders = append(folders, name)
		}
		return true
	})
	if err != nil {
		return mirror, err
	}
	for _, name := range folders {
		holds := false
		// A folder that cannot be read tells nothing.
		_ = be.Names(filepath.Join(dir, name), func(name string, _ bool) bool { holds = dotfile(name); return !holds })
		if holds {
			return oldRepo, nil
		}
	}
	if liveRepo(be, dir, home) {
		return atHome, nil
	}
	if isRepo && !dots && len(folders) > 0 {
		return oldRepo, nil // of files without dots
	}
	inRepo := isRepo
	for up := filepath.Dir(dir); !inRepo && within(home, up); up = filepath.Dir(up) {
		_ = be.Names(up, func(name string, _ bool) bool { inRepo = slices.Contains(marks, name); return !inRepo })
		if inRepo && liveRepo(be, up, home) {
			return atHome, nil
		}
	}
	if inRepo || !within(home, dir) || dots && !strings.HasPrefix(strings.TrimPrefix(dir, home+"/"), ".") {
		return mirror, nil
	}
	return atHome, nil
}

// dotfile says whether a name is that of a dotfile, and not of what a repo has about itself.
func dotfile(name string) bool {
	about := []string{".git", ".gitignore", ".gitattributes", ".gitmodules", ".github", ".stowrc", ".editorconfig", ".DS_Store"}
	return strings.HasPrefix(name, ".") && !slices.Contains(about, name)
}

// liveRepo says whether a dot-folder of the home is a git repo that a program uses where it is, such
// as ~/.vim, and not a store of dotfiles. Only the name tells ~/.dotfiles from it, when none of the
// names in it is a dotfile's.
func liveRepo(be Backend, dir, home string) bool {
	name := strings.ToLower(filepath.Base(dir))
	if filepath.Dir(dir) != home || !strings.HasPrefix(name, ".") || strings.Contains(name, "dot") {
		return false
	}
	git, dots := false, false
	err := be.Names(dir, func(name string, _ bool) bool {
		git, dots = git || name == ".git", dots || dotfile(name)
		return !dots
	})
	return err == nil && git && !dots
}

func (f *filesTab) listed(msg listedMsg) tea.Cmd {
	if msg.tree != f.from {
		return nil
	}
	n := f.from.find(msg.dir)
	if n == nil || n.asked != msg.seq {
		return nil
	}
	if n.err = msg.err; msg.err == nil {
		f.from.fill(n, newNodes(n, msg.kids))
	} else {
		n.kids = nil
	}
	f.from.refresh()
	return f.follow()
}

// openAs is open for a folder that was chosen: as what it looks like, or as the kind that the user
// says it is.
func (f *filesTab) openAs(dir string, kind place, chosen bool) tea.Cmd {
	home := f.s.be.Home()
	if dir == home {
		return f.open(dir)
	}
	f.last = slices.DeleteFunc(f.last, func(p string) bool { return p == dir })
	f.last = slices.Insert(f.last, 0, dir)
	be := f.s.be
	cmd := func() tea.Msg {
		_ = be.UsedSource(dir) // it only saves some typing the next time
		return nil
	}
	delete(f.was, dir)
	if chosen {
		f.was[dir] = kind
	}
	if dir != f.from.root.Path {
		return tea.Batch(cmd, f.open(dir))
	}
	if chosen {
		return tea.Batch(cmd, f.setKind(kind))
	}
	f.sure = false
	return tea.Batch(cmd, f.findKind())
}

// open shows another folder as the source.
func (f *filesTab) open(dir string) tea.Cmd {
	was := f.from
	if dir == was.root.Path {
		return nil
	}
	if f.proposed {
		f.target = ""
	}
	f.proposed = true
	f.from = newTree(dir)
	if filepath.Dir(was.root.Path) == dir { // one up: what was open stays open
		n := was.root
		n.Name, n.id, n.up = filepath.Base(n.Path), fromRow+n.Path, f.from.root
		f.from.root.kids = []*node{n}
		if f.kind == atHome { // elsewhere the marks would land in another place
			f.from.marks, f.from.part = was.marks, was.part
		}
		f.from.list.key = n.id
	}
	f.focus(onFrom)
	f.diff, f.input = false, nil
	f.from.refresh()
	f.sure = false
	if dir == f.s.be.Home() {
		f.kind, f.sure = atHome, true
	}
	return tea.Batch(f.read(f.from.root), f.findKind(), f.relook(), f.follow())
}

// Marks and the import.

// source is where the marked files are, and their paths in it.
func (f *filesTab) source() (importer.Source, []string) {
	chosen := f.from.chosen()
	src := importer.Source{Dir: f.from.root.Path}
	switch f.kind {
	case atHome:
		src = importer.Source{Dir: f.s.be.Home(), Home: true}
	case oldRepo:
		if len(chosen) > 0 {
			src.Dir = filepath.Join(src.Dir, f.packageOf(chosen[0]))
		}
	}
	for i, p := range chosen {
		if rel, err := filepath.Rel(src.Dir, p); err == nil {
			chosen[i] = filepath.ToSlash(rel)
		}
	}
	return src, chosen
}

// packageOf is the package of an old repo that a path is in.
func (f *filesTab) packageOf(p string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(p, strings.TrimSuffix(f.from.root.Path, "/")+"/"), "/")
	return name
}

// relook works out again what an import of the marked files would do.
func (f *filesTab) relook() tea.Cmd {
	f.lookSeq++
	if f.lookStop != nil {
		f.lookStop()
		f.lookStop = nil
	}
	f.look, f.copyOnly, f.lookErr = nil, "", nil
	src, chosen := f.source()
	if len(chosen) == 0 || f.target == "" {
		f.fillTo()
		return nil
	}
	f.fillTo()
	ctx, stop := context.WithCancel(f.s.ctx)
	f.lookStop = stop
	seq, be, snap, pkg := f.lookSeq, f.s.be, f.s.snap, f.target
	return func() tea.Msg {
		defer stop()
		got, err := be.LookImport(ctx, snap, src, chosen, pkg)
		only := ""
		if err == nil {
			only = be.CopyOnly(src, got)
		}
		return importLookMsg{seq, got, only, err}
	}
}

func (f *filesTab) looked(msg importLookMsg) {
	if msg.seq != f.lookSeq {
		return
	}
	f.look, f.copyOnly, f.lookErr = msg.got, msg.copyOnly, msg.err
	if d, ok := f.s.dlg.(*importDialog); ok && !d.chosen {
		d.start() // now it is known whether links are possible
	}
	f.fillTo()
}

func (f *filesTab) pkg() (app.Package, bool) {
	i := slices.IndexFunc(f.s.snap.Packages, func(p app.Package) bool { return p.Name == f.target })
	if i < 0 {
		return app.Package{}, false
	}
	return f.s.snap.Packages[i], true
}

// fillTo makes the rows of the target: what it has and what is marked, as one tree.
func (f *filesTab) fillTo() {
	pkg, _ := f.pkg()
	byRel := map[string]*toRow{}
	for i := range pkg.Files {
		x := &pkg.Files[i]
		byRel[x.Rel] = &toRow{rel: x.Rel, file: x}
	}
	if f.look != nil {
		for i := range f.look.Items {
			it := &f.look.Items[i]
			if it.Verdict == importer.Skip || it.Verdict == importer.Refuse {
				continue
			}
			if byRel[it.Rel] == nil {
				byRel[it.Rel] = &toRow{rel: it.Rel}
			}
			byRel[it.Rel].item = it
		}
	}
	for rel, r := range byRel {
		if r.dir {
			continue
		}
		for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
			if byRel[dir] == nil {
				byRel[dir] = &toRow{rel: dir, dir: true}
			}
			if r.file != nil && byRel[dir].dir {
				byRel[dir].files = append(byRel[dir].files, rel)
			}
		}
	}
	rels := make([]string, 0, len(byRel))
	for rel, r := range byRel {
		slices.Sort(r.files)
		rels = append(rels, rel)
	}
	slices.SortFunc(rels, func(a, b string) int { return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/")) })
	f.toRows = f.toRows[:0]
	var keys []string
	hidden := ""
	for _, rel := range rels {
		if hidden != "" && strings.HasPrefix(rel, hidden) {
			continue
		}
		hidden = ""
		r := *byRel[rel]
		if r.dir && f.closed[rel] {
			hidden = rel + "/"
		}
		r.id, r.name, r.depth = toRowID+rel, path.Base(rel), strings.Count(rel, "/")
		f.toRows = append(f.toRows, r)
		keys = append(keys, r.id)
	}
	f.to.set(keys)
}

func (f *filesTab) toSelected() *toRow {
	if f.to.key == "" || f.to.Cursor >= len(f.toRows) {
		return nil
	}
	return &f.toRows[f.to.Cursor]
}

// own lists the files of the package under the selected row, for a move or taking out.
func (f *filesTab) own() []string {
	r := f.toSelected()
	switch {
	case r == nil:
		return nil
	case r.dir:
		return r.files
	case r.file != nil:
		return []string{r.rel}
	}
	return nil
}

// sums is what an import would do, in numbers.
type sums struct {
	copies, already, differs, out int
	secrets                       []importer.Item // among the copies
	bytes                         int64
}

func sumsOf(p *importer.Preview) (s sums) {
	if p == nil {
		return s
	}
	s.bytes = p.Bytes
	for _, it := range p.Items {
		switch it.Verdict {
		case importer.ToCopy:
			s.copies++
			if it.Secret != "" {
				s.secrets = append(s.secrets, it)
			}
		case importer.Already:
			s.already++
		case importer.Differs:
			s.differs++
		default:
			s.out++
		}
	}
	return s
}

// blocked is why there can be no import now, or "".
func (f *filesTab) blocked() string {
	switch {
	case len(f.from.marks) == 0:
		return "Mark files with space first."
	case f.target != "" && f.lookErr != nil:
		return f.lookErr.Error()
	}
	return ""
}

func (f *filesTab) mark(n *node) tea.Cmd {
	if n == nil {
		return f.say("There is nothing here to mark.")
	}
	if !f.sure {
		return f.say("Still finding out what kind of folder this is: one moment.")
	}
	if f.kind == oldRepo {
		if n.up == f.from.root && !n.Dir {
			return f.say("In an old repo the folders are the packages: this file is in none.")
		}
		if chosen := f.from.chosen(); len(chosen) > 0 && f.packageOf(chosen[0]) != f.packageOf(n.Path) {
			return f.say(fmt.Sprintf("One package at a time: import %s first, or clear the marks with *.", plain(f.packageOf(chosen[0]))))
		}
		if len(f.from.marks) == 0 && (f.target == "" || f.proposed) {
			f.target, f.proposed, f.byHand = f.packageOf(n.Path), true, false
		}
	}
	if i := f.from.list.Cursor; f.from.rows[i].n == n && f.from.rows[i].way {
		f.from.toggleFound(n)
		return tea.Batch(f.relook(), f.say("Only what the filter shows is marked."))
	}
	f.from.toggle(n)
	return f.relook()
}

// setTarget chooses the package.
func (f *filesTab) setTarget(name string) tea.Cmd {
	f.target, f.proposed, f.byHand = name, false, false
	f.closed = map[string]bool{}
	f.to.Cursor, f.to.Offset, f.to.key = 0, 0, ""
	return tea.Batch(f.relook(), f.follow())
}

// The preview.

// follow asks the preview for the selected row.
func (f *filesTab) follow() tea.Cmd {
	return f.view.ask(f.wanted())
}

func (f *filesTab) wanted() want {
	if f.list == onTo {
		r := f.toSelected()
		switch {
		case r == nil:
			return want{}
		case r.item != nil && r.file == nil:
			return want{path: r.item.From, secret: r.item.Secret}
		case r.file != nil:
			w := want{path: r.file.Source, judge: true}
			if x, ok := f.looking(); ok {
				w.other = x.At
			}
			return w
		case len(r.files) == 0: // it is not there yet
			return want{}
		}
		return want{path: filepath.Join(f.s.snap.Repo.PackagesDir, f.target, filepath.FromSlash(r.rel)), dir: true}
	}
	if n := f.from.selected(); n != nil {
		w := want{path: n.Path, dir: n.Dir, secret: n.Secret}
		if x, ok := f.looking(); ok {
			w.other = x.Source
		}
		return w
	}
	return want{}
}

// pair is the selected file beside the package's version of it.
func (f *filesTab) pair() (link.File, bool) {
	if f.list == onTo {
		r := f.toSelected()
		switch {
		case r == nil || r.file == nil:
			return link.File{}, false
		case r.item != nil:
			return link.File{At: r.item.From, Source: r.file.Source, Target: r.file.Target}, true
		}
		return *r.file, r.file.State == link.Same || r.file.State == link.Conflict
	}
	n := f.from.selected()
	if n == nil || n.Dir {
		return link.File{}, false
	}
	if x, ok := f.files[n.Path]; ok {
		x.At = n.Path
		return x, x.State == link.Same || x.State == link.Conflict
	}
	for i := range f.toRows { // of another source: the marked file and what it would meet
		if r := &f.toRows[i]; r.item != nil && r.item.From == n.Path && r.file != nil {
			return link.File{At: n.Path, Source: r.file.Source, Target: r.file.Target}, true
		}
	}
	return link.File{}, false
}

func (f *filesTab) looking() (link.File, bool) {
	if !f.diff {
		return link.File{}, false
	}
	return f.pair()
}

// noDiff is why there is nothing to compare.
func (f *filesTab) noDiff() string {
	if f.list == onFrom {
		n := f.from.selected()
		if n != nil && n.Dir {
			return "Only files can be compared: open the folder."
		}
		if n != nil && n.Package != "" {
			return fmt.Sprintf("It is the file of %s itself, through a link: there is no difference.", plain(n.Package))
		}
	} else if r := f.toSelected(); r != nil && r.file != nil && r.file.State == link.Linked {
		return "The home has this same file, through a link: there is no difference."
	}
	return "There is no second version to compare this with."
}

// Keys.

func (f *filesTab) say(text string) tea.Cmd { return f.s.say(text) }

func (f *filesTab) keys() []bind {
	if f.input != nil {
		return []bind{
			{key: "enter", label: "keep filter", about: "back to the list, still filtered", always: true},
			{key: "esc", label: "clear", about: "show everything again", always: true},
		}
	}
	move := bind{key: "↑↓", send: "down", label: "move", about: "move; also j and k, pgup and pgdn, g and G"}
	diff := bind{key: "d", label: "diff", about: "compare the file with the package's version"}
	if f.diff {
		diff.label, diff.about = "content", "back to what is in the file"
	}
	edit := bind{key: "e", label: "edit", about: "open the file in $EDITOR"}
	if f.zoom || f.at == onPreview {
		move.label, move.about = "scroll", "scroll; also j and k, pgup and pgdn, g and G"
		return []bind{move, {key: "esc", label: "back", about: "back to the list", always: true}, diff, edit}
	}
	var out []bind
	if f.at == onTo && f.to.moves() || f.at != onTo && f.from.list.moves() {
		out = append(out, move)
	}
	if f.at == onTo {
		out = append(out,
			bind{key: "→←", send: "right", label: "open/close", about: "open or close a folder"},
			bind{key: "m", label: "move to", about: "move the selected file, or all in the folder, to another package"},
			bind{key: "x", label: "take out", about: "take the selected file out of the package; the home keeps a real copy"},
		)
	} else {
		out = append(out,
			bind{key: "→←", send: "right", label: "open/close", about: "open a folder; close it, or go to the one it is in"},
			bind{key: "space", label: "mark", about: "mark a file, or all in a folder", always: f.narrow},
		)
	}
	out = append(out,
		bind{key: "i", label: "import", about: "copy the marked files into the package, then review the links", always: f.narrow},
		bind{key: "p", label: "package", about: "choose the package that the files go to, or name a new one"},
		bind{key: "n", label: "new package", about: "make a new package from the marked files"},
		bind{key: "f", label: "source", about: "choose where files come from: the home, an old repo, a folder"},
		diff, edit,
		bind{key: "/", label: "filter", about: "show only the open files with this in their name"},
		bind{key: ".", label: map[bool]string{true: "hide junk", false: "show all"}[f.all], about: "also show caches, history and what is not a dotfile"},
		bind{key: "enter", label: "", about: "open a folder, or show the file larger"},
		bind{key: "*", label: "", about: "clear the marks"},
		bind{key: "~", label: "", about: "go to the home"},
		bind{key: "backspace", label: "", about: "go up: the folder that this one is in becomes the source"},
		bind{key: "tab", label: "panel", about: "between the source, the package and the preview"},
	)
	if f.narrow && f.at != onFrom {
		out = append(out, bind{key: "esc", label: "back", about: "back to the source", always: true})
	}
	return out
}

func (f *filesTab) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case snapMsg:
		return f.sync(), true
	case listedMsg:
		return f.listed(msg), true
	case placedMsg:
		return f.placed(msg), true
	case sourcesMsg:
		for _, dir := range msg.last {
			if !slices.Contains(f.last, dir) {
				f.last = append(f.last, dir)
			}
		}
	case importLookMsg:
		f.looked(msg)
		return f.follow(), true
	case previewDueMsg:
		return f.view.due(msg), true
	case previewSlowMsg:
		f.view.late(msg)
	case previewReadMsg:
		f.view.read(msg)
	case importedMsg:
		return f.imported(msg), true
	case foldersMsg:
		if d, ok := f.s.dlg.(*pick); ok {
			return d.found(msg), true
		}
	case doneMsg:
		if f.importing != "" && msg.change.Title == f.importing {
			return f.finish(), true
		}
	case editedMsg:
		if msg.err != nil {
			return f.s.fail(fmt.Errorf("the editor: %w", msg.err)), true
		}
		return f.s.reload(), true
	case tea.PasteMsg:
		if f.input == nil {
			return nil, false
		}
		return f.typed(msg), true
	case tea.KeyPressMsg:
		if f.from == nil {
			return nil, false
		}
		cmd, ok := f.onKey(msg)
		return tea.Batch(cmd, f.follow()), ok
	case clickMsg:
		return tea.Batch(f.onClick(msg), f.follow()), true
	case wheelMsg:
		switch msg.panel {
		case fromPanel:
			f.from.list.scroll(msg.lines)
		case toPanel:
			f.to.scroll(msg.lines)
		case previewPanel:
			f.scroll(msg)
		}
		return f.follow(), true
	default:
		return nil, false
	}
	return nil, true
}

// scroll moves the preview or the diff with a key or the wheel.
func (f *filesTab) scroll(msg tea.Msg) bool {
	if _, ok := f.looking(); ok {
		return f.doff.update(msg)
	}
	if w, ok := msg.(wheelMsg); ok {
		f.view.scroll(w.lines)
		return true
	}
	return f.view.nav(msg.(tea.KeyPressMsg).String())
}

func (f *filesTab) onKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	key := k.String()
	if f.input != nil {
		return f.onFilterKey(k, key), true
	}
	if f.zoom || f.at == onPreview {
		if key == "enter" && !f.zoom {
			f.zoom = true
			return nil, true
		}
		switch key {
		case "esc", "enter", "left", "backspace":
			f.leavePreview()
			return nil, true
		case "tab", "shift+tab":
			if !f.zoom {
				f.turn(key)
				return nil, true
			}
			f.leavePreview()
			return nil, true
		case "right":
			return f.say("Esc goes back to the list."), true
		default:
			if f.scroll(k) {
				return nil, true
			}
		}
	}
	switch key {
	case "tab", "shift+tab":
		f.turn(key)
	case "esc":
		switch {
		case f.at == onTo:
			f.focus(onFrom)
		case f.from.words != "":
			f.from.words = ""
			f.from.refresh()
		default:
			return nil, false
		}
	case "d":
		if _, ok := f.pair(); !ok && !f.diff {
			return f.say(f.noDiff()), true
		}
		f.diff, f.doff = !f.diff, scrolled{}
	case "e":
		return f.edit(), true
	case "f":
		return f.chooseSource(), true
	case "p":
		return f.choosePackage(nil), true
	case "n":
		return f.newPackage(), true
	case "i":
		return f.startImport(), true
	case ".":
		f.all = !f.all
		text := "Showing dotfiles only, without caches and history."
		if f.all {
			text = "Showing everything, also caches, history and what is not a dotfile."
		}
		return tea.Batch(f.relist(), f.say(text)), true
	case "/":
		in := textinput.New()
		in.Prompt, in.Placeholder = "", "part of a name"
		in.SetValue(f.from.words)
		in.CursorEnd()
		in.Focus()
		f.input = &in
		f.focus(onFrom)
	case "*":
		if len(f.from.marks) == 0 {
			return f.say("Nothing is marked."), true
		}
		f.from.clear()
		if f.proposed {
			f.target, f.proposed = "", false
		}
		return f.relook(), true
	case "~":
		if f.from.root.Path == f.s.be.Home() {
			return f.say("This is the home already."), true
		}
		return f.open(f.s.be.Home()), true
	case "backspace":
		root := f.from.root.Path
		if root == f.s.be.Home() || root == filepath.Dir(root) {
			return f.say("This is the top. Press f for another folder."), true
		}
		return f.open(filepath.Dir(root)), true
	default:
		if f.list == onTo {
			return f.onToKey(key)
		}
		return f.onFromKey(key)
	}
	return nil, true
}

func (f *filesTab) onFromKey(key string) (tea.Cmd, bool) {
	n := f.from.selected()
	switch key {
	case "space":
		cmd := f.mark(n)
		if n != nil && !n.Dir && !f.zoom {
			f.from.list.move(1) // so that a few in a row are quick
		}
		return cmd, true
	case "enter", "right":
		switch {
		case n == nil:
			return f.say("There is nothing here to open."), true
		case !n.Dir:
			f.zoom = true
		case !n.open:
			return f.unfold(n), true
		case key == "enter":
			n.open = false
			f.from.refresh()
		case len(n.kids) > 0 && f.from.list.Cursor+1 < len(f.from.rows) && f.from.rows[f.from.list.Cursor+1].n.up == n:
			f.from.list.move(1)
		default:
			return f.say("Nothing to show in this folder."), true
		}
	case "left":
		switch {
		case n != nil && n.Dir && n.open:
			n.open = false
			f.from.refresh()
		case n != nil && n.up != f.from.root:
			f.from.list.pick(n.up.id)
		default:
			return f.say("This is the top. Backspace goes up a folder, 1 to 4 change the tab."), true
		}
	case "m", "x":
		return f.say("That is for the files of the package: press tab to go there."), true
	default:
		return nil, f.from.list.nav(key)
	}
	return nil, true
}

// unfold opens a folder in place. What it held the last time shows until the new listing comes.
func (f *filesTab) unfold(n *node) tea.Cmd {
	n.open = true
	f.from.refresh()
	return f.read(n)
}

func (f *filesTab) onToKey(key string) (tea.Cmd, bool) {
	r := f.toSelected()
	switch key {
	case "space":
		return f.say("Marks are for the source: press tab to go there."), true
	case "enter", "right", "left":
		switch {
		case r == nil:
			return f.say("The package has no files yet."), true
		case r.dir && (key == "enter" || f.closed[r.rel] == (key == "right")):
			f.closed[r.rel] = !f.closed[r.rel]
			f.fillTo()
		case key == "left":
			if up := path.Dir(r.rel); !f.to.pick(toRowID + up) {
				f.focus(onFrom)
			}
		case r.dir:
			f.to.move(1)
		default:
			f.zoom = true
		}
	case "m":
		return f.moveTo(), true
	case "x":
		rels := f.own()
		if len(rels) == 0 {
			return f.say(f.notOwn()), true
		}
		be, pkg := f.s.be, f.target
		return f.s.plan(func(s *app.Snapshot) (*app.Change, error) { return be.TakeOut(s, pkg, rels) }), true
	default:
		return nil, f.to.nav(key)
	}
	return nil, true
}

// notOwn is why the selected row can be neither moved nor taken out.
func (f *filesTab) notOwn() string {
	if f.toSelected() == nil {
		return "Select a file of a package first."
	}
	return "This file is not in the package yet: import it first."
}

func (f *filesTab) moveTo() tea.Cmd {
	rels := f.own()
	if len(rels) == 0 {
		return f.say(f.notOwn())
	}
	be, from := f.s.be, f.target
	if len(f.s.snap.Packages) < 2 {
		return f.say("There is no other package yet: n makes one from marked files.")
	}
	f.s.dlg = newPick(f.s, "MOVE "+upper(count(len(rels), "file"))+" OF "+upper(plain(from))+" TO", "part of a name", "",
		func(text string) []picked {
			return slices.DeleteFunc(f.packages(text, false), func(x picked) bool { return x.value == from })
		},
		func(to string) tea.Cmd {
			return f.s.plan(func(s *app.Snapshot) (*app.Change, error) { return be.MoveFiles(s, from, to, rels) })
		})
	return nil
}

func (f *filesTab) edit() tea.Cmd {
	w := f.wanted()
	if w.path == "" || w.dir {
		return f.say("Select a file to edit.")
	}
	cmd, err := f.s.be.Editor(w.path)
	if err != nil {
		return f.s.fail(err)
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return editedMsg{err} })
}

func (f *filesTab) focus(at focus) {
	f.at, f.zoom = at, false
	if at != onPreview && f.list != at {
		f.list, f.diff = at, false
	}
}

// turn goes to the next panel.
func (f *filesTab) turn(key string) {
	step := focus(1)
	if key == "shift+tab" {
		step = 2
	}
	f.focus((f.at + step) % 3)
}

func (f *filesTab) leavePreview() {
	f.zoom = false
	f.at = f.list
}

func (f *filesTab) onFilterKey(k tea.KeyPressMsg, key string) tea.Cmd {
	switch key {
	case "esc":
		f.input, f.from.words = nil, ""
		f.from.refresh()
	case "enter":
		f.input = nil
	case "up", "down", "pgup", "pgdown":
		f.from.list.nav(key)
	default:
		return f.typed(k)
	}
	return nil
}

func (f *filesTab) typed(msg tea.Msg) tea.Cmd {
	in, cmd := f.input.Update(msg)
	*f.input = in
	if words := strings.ToLower(strings.TrimSpace(in.Value())); words != f.from.words {
		f.from.words = words
		f.from.refresh()
		if words != "" {
			f.from.toFound()
		}
	}
	return cmd
}

// clicked: a button is not a letter for the filter. A click ends the typing, and then does its work.
func (f *filesTab) clicked(key string) (tea.Cmd, bool) {
	if key != "enter" && key != "esc" {
		f.input = nil
	}
	return nil, false
}

func (f *filesTab) onClick(msg clickMsg) tea.Cmd {
	f.input = nil
	key := func(k string) tea.Cmd {
		if !msg.again {
			return nil
		}
		cmd, _ := f.onKey(press(k))
		return cmd
	}
	if k, ok := strings.CutPrefix(msg.id, titleID); ok {
		cmd, _ := f.onKey(press(k))
		return cmd
	}
	switch {
	case msg.id == previewPanel:
		f.at = onPreview
	case msg.id == fromPanel:
		f.focus(onFrom)
	case msg.id == toPanel:
		f.focus(onTo)
	case f.from.list.pick(msg.id):
		f.focus(onFrom)
		return key("enter")
	case f.to.pick(msg.id):
		f.focus(onTo)
		return key("enter")
	}
	return nil
}

// Drawing.

func (f *filesTab) draw(w, h int) kit.Block {
	f.narrow = w < narrowW
	if f.from == nil {
		box := kit.Rect{W: w, H: h}
		return kit.Grid(f.s.t, w, h, []kit.Panel{{Rect: box, Title: "FROM"}})
	}
	whole := kit.Rect{W: w, H: h}
	f.tops = nil
	var panels []kit.Panel
	switch {
	case f.zoom || f.narrow && f.at == onPreview:
		panels = []kit.Panel{f.previewPanel(whole)}
	case f.narrow && f.at == onTo:
		panels = []kit.Panel{f.toPanel(whole)}
	case f.narrow:
		panels = []kit.Panel{f.fromPanel(whole)}
	case w >= thirdW:
		cols := kit.Split(w, 4, 3, 4)
		panels = []kit.Panel{
			f.fromPanel(kit.Rect{W: cols[0], H: h}),
			f.toPanel(kit.Rect{X: cols[0], W: cols[1], H: h}),
			f.previewPanel(kit.Rect{X: cols[0] + cols[1], W: cols[2], H: h}),
		}
	default:
		cols := kit.Split(w, 1, 1)
		top := h
		if h >= 14 || f.at == onPreview {
			top = h - max(5, h*2/5)
		}
		panels = []kit.Panel{
			f.fromPanel(kit.Rect{W: cols[0], H: top}),
			f.toPanel(kit.Rect{X: cols[0], W: cols[1], H: top}),
		}
		if top < h {
			panels = append(panels, f.previewPanel(kit.Rect{Y: top, W: w, H: h - top}))
		}
	}
	out := kit.Grid(f.s.t, w, h, panels)
	out.Hits = append(out.Hits, f.tops...)
	return out
}

// topKey is a key on the border of a panel, for the mouse.
type topKey struct {
	key   string
	texts []string // the words, the longest first: the last one is only an icon
}

// top fills the border of a panel: its name and a path, which are a button for key, and at the right
// a note and more keys. What does not fit goes: first the note, then the words of the keys, the last
// key first, and then the last keys.
func (f *filesTab) top(p *kit.Panel, name, path, key, note string, keys ...topKey) {
	more := ""
	if key != "" {
		more = " ▾"
	}
	width := ansi.StringWidth
	need, least := width(name)+width(more), width(name)+width(more)
	if path != "" {
		need += 2 + width(path)
		least += 2 + min(width(path), 10)
	}
	all := func() string {
		var texts []string
		for _, k := range keys {
			texts = append(texts, k.texts[0])
		}
		return strings.Join(texts, "  ")
	}
	room := func(note string) int {
		if note == "" {
			return p.W - 6
		}
		return p.W - 9 - width(note)
	}
	for len(keys) > 0 && room(all()) < least {
		long := -1
		for i, k := range keys {
			if len(k.texts) > 1 {
				long = i
			}
		}
		if long < 0 {
			keys = keys[:len(keys)-1]
			continue
		}
		keys[long].texts = keys[long].texts[1:]
	}
	p.Note = all()
	if both := strings.Trim(note+"   "+p.Note, " "); room(both) >= need {
		p.Note = both
	}
	p.Title = name
	if path != "" {
		if cut := width(path) - (room(p.Note) - need + width(path)); cut > 0 {
			path = ansi.TruncateLeft(path, cut+1, "…") // its end says more
		}
		p.Title += "  " + path
	}
	p.Title += more
	if key != "" {
		f.tops = append(f.tops, kit.Hit{ID: titleID + key, X: p.X + 3, Y: p.Y, W: min(width(p.Title), p.W-6), H: 1, Z: kit.ButtonZ})
	}
	x := p.X + p.W - 3
	for _, k := range slices.Backward(keys) {
		x -= width(k.texts[0])
		f.tops = append(f.tops, kit.Hit{ID: "key:" + k.key, X: x, Y: p.Y, W: width(k.texts[0]), H: 1, Z: kit.ButtonZ})
		x -= 2
	}
}

// guides are the lines that show how deep a row is.
func (f *filesTab) guides(depth int) string {
	return kit.Fg(f.s.t.Border).Render(strings.Repeat("│ ", depth))
}

func (f *filesTab) fromPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t, root := f.s.t, f.from.root
	p := kit.Panel{Rect: r, ID: fromPanel, Focused: f.at == onFrom}
	icons := f.s.icons
	name, note, all := "FROM", "", []string{icons.Files + " show all", icons.Files + " all", icons.Files}
	if f.sure {
		name += " " + f.kind.String()
	}
	if f.all {
		note, all = "all files", []string{icons.Files + " hide junk", icons.Files + " hide", icons.Files}
	}
	f.top(&p, name, plain(f.s.be.Short(root.Path)), "f", note,
		topKey{"/", []string{icons.Search + " filter", icons.Search}}, topKey{".", all})
	foot := f.fromFoot(w)
	room := max(1, h-len(foot.Lines))
	var body kit.Block
	switch {
	case root.err != nil:
		body = kit.Text(w, kit.Fg(t.Danger).Render(plain(root.err.Error())), "", kit.Fg(t.Soft).Render("Press f to choose another folder."))
	case !root.loaded:
		body = kit.Text(w, kit.Fg(t.Dim).Render("Reading…"))
	case len(f.from.rows) == 0 && f.from.words != "":
		body = kit.Text(w, kit.Fg(t.Dim).Render("No open file has “"+plain(f.from.words)+"” in its name. Esc clears the filter."))
	case len(f.from.rows) == 0:
		body = kit.Text(w, kit.Fg(t.Dim).Render("No dotfiles here. Press . to see everything, or f for another folder."))
	default:
		body = f.from.list.view(f.s, w, room, f.at == onFrom, func(i int, _ bool) kit.Row { return f.fromRow(f.from.rows[i], w) })
	}
	p.Body = kit.Below(body.Window(0, w, room), foot)
	return p
}

func (f *filesTab) fromFoot(w int) kit.Block {
	t := f.s.t
	out := kit.Block{W: w}
	if f.input != nil {
		out = kit.Below(out, inputLine(f.s, f.input, f.s.icons.Search+" ", w))
	} else if f.from.words != "" {
		out = kit.Below(out, kit.Text(w, kit.Fg(t.Accent).Render(ansi.Truncate(f.s.icons.Search+" "+plain(f.from.words), max(1, w-15), "…"))+
			kit.Fg(t.Dim).Render("  esc clears it")))
	}
	if marks, hidden := f.from.unseen(); hidden > 0 {
		out = kit.Below(out, kit.Text(w, ansi.Truncate(kit.Fg(t.Waiting).Render(fmt.Sprintf("%d marked, %d not shown", marks, hidden))+
			kit.Fg(t.Dim).Render("  * clears them"), w, "…")))
	}
	if !f.narrow {
		return out
	}
	line := "Mark files with space."
	if len(f.from.marks) > 0 {
		line = f.markedWords()
	}
	return kit.Below(out, kit.Text(w, ansi.Truncate(line, w, "…")), f.importButtons(w))
}

// markedWords says what is marked and where it goes.
func (f *filesTab) markedWords() string {
	t := f.s.t
	s := sumsOf(f.look)
	switch {
	case len(f.from.marks) == 0 && f.narrow:
		return kit.Fg(t.Dim).Render("Mark files in the source with space.")
	case len(f.from.marks) == 0:
		return kit.Fg(t.Dim).Render("Mark files on the left with space.")
	case f.target == "":
		return kit.Fg(t.Waiting).Render("Marked. Now choose a package with p.")
	case f.lookErr != nil:
		return kit.Fg(t.Danger).Render(plain(f.lookErr.Error()))
	case f.look == nil:
		return kit.Fg(t.Dim).Render("Looking at the marked files…")
	}
	var parts []string
	add := func(n int, tone lipgloss.Style, text string) {
		if n > 0 {
			parts = append(parts, tone.Render(text))
		}
	}
	add(s.copies, kit.Bold(t.OK), fmt.Sprintf("%d to copy", s.copies))
	add(s.copies, kit.Fg(t.Soft), size(s.bytes))
	add(s.already, kit.Fg(t.Soft), fmt.Sprintf("%d there already", s.already))
	add(s.differs, kit.Fg(t.Danger), fmt.Sprintf("%d differ", s.differs))
	add(len(s.secrets), kit.Fg(t.Warn), count(len(s.secrets), "secret")+"?")
	add(s.out, kit.Fg(t.Dim), fmt.Sprintf("%d left out", s.out))
	if len(parts) == 0 {
		return kit.Fg(t.Dim).Render("The marked folder is empty.")
	}
	return strings.Join(parts, "  ")
}

func (f *filesTab) importButtons(w int) kit.Block {
	if f.at == onTo {
		none := len(f.own()) == 0
		buttons := []kit.Button{
			f.s.button("m", actMoveTo, none),
			f.s.button("x", actTakeOut, none),
			f.s.button("p", actPackage, false),
		}
		if f.narrow {
			buttons = append(buttons, f.s.button("esc", actFiles.called("Source"), false))
		}
		return kit.Buttons(f.s.t, w, buttons)
	}
	buttons := []kit.Button{
		f.s.button("i", actImport, f.blocked() != ""),
		f.s.button("p", actPackage, false),
		f.s.button("n", actNew.called("New package"), len(f.from.marks) == 0),
	}
	if f.narrow {
		buttons = append(buttons, f.s.button("tab", actFiles.called("Package files"), false))
	}
	return kit.Buttons(f.s.t, w, buttons)
}

func (f *filesTab) fromRow(r treeRow, w int) kit.Row {
	t, n, icons := f.s.t, r.n, f.s.icons
	mark := "  "
	switch f.from.marking(n.Path) {
	case marked:
		mark = kit.Fg(t.Waiting).Render(icons.Marked) + " "
	case partly:
		mark = kit.Fg(t.Waiting).Render(icons.Inherited) + " "
	}
	name := plain(n.Name)
	switch {
	case n.Dir:
		name = kit.Bold(t.Text).Render(name)
	case n.Junk != "":
		name = kit.Fg(t.Dim).Render(name)
	}
	row := kit.Row{ID: n.id, Left: mark + f.guides(r.depth) + f.s.entryIcon(n.Entry, n.open) + " " + name}
	if n.Secret != "" {
		row.Left += "  " + kit.Fg(t.Warn).Render(icons.Warn+" secret?")
	}
	if n.err != nil {
		row.Left += "  " + kit.Fg(t.Danger).Render(plain(n.err.Error()))
		return row
	}
	const sizeW = 6
	whatW := max(12, min(18, w/3))
	row.Right = ansi.Truncate(f.what(n, whatW < 14), whatW, "…")
	if w >= 44 {
		sz := ""
		if !n.Dir {
			sz = shortSize(n.Size)
		}
		row.Right = pad(row.Right, whatW) + " " + strings.Repeat(" ", max(0, sizeW-len(sz))) + kit.Fg(t.Dim).Render(sz)
	}
	return row
}

// what says how a file stands to the packages, in at most 12 cells when it is short and has no name.
func (f *filesTab) what(n *node, short bool) string {
	t, icons := f.s.t, f.s.icons
	dim := kit.Fg(t.Dim)
	if n.Package != "" {
		icon, _, tone := f.s.fileMark(n.State)
		if n.State == link.Conflict {
			icon = "≠"
		}
		return kit.Fg(tone).Render(icon) + " " + kit.Fg(t.Soft).Render(plain(n.Package))
	}
	switch {
	case n.Junk != "":
		return dim.Render(plain(n.Junk))
	case f.kind == oldRepo && n.up == f.from.root && n.Dir:
		return kit.Fg(t.Title).Render(icons.Packages) + dim.Render(" a package")
	case n.Dir:
		in := f.inside[n.Path]
		switch {
		case in.files == 0:
			return ""
		case in.pkg != "":
			return dim.Render(fmt.Sprintf("%d in %s", in.files, plain(in.pkg)))
		case short:
			return dim.Render(fmt.Sprintf("%d in repo", in.files))
		}
		return dim.Render(fmt.Sprintf("%d in packages", in.files))
	}
	if short {
		return dim.Render("no package")
	}
	return dim.Render("in no package")
}

func (f *filesTab) toPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := f.s.t
	p := kit.Panel{Rect: r, ID: toPanel, Focused: f.at == onTo}
	name, note := "TO", ""
	foot := kit.Below(kit.Text(w, ansi.Truncate(f.markedWords(), w, "…")), f.importButtons(w))
	if h >= 10 {
		foot = kit.Below(kit.Text(w, ""), foot)
	}
	room := max(1, h-len(foot.Lines))
	var body kit.Block
	pkg, there := f.pkg()
	if f.target != "" {
		name += " " + plain(f.target)
		switch {
		case !there:
			note = "new package"
		case pkg.Here == "":
			note = "not on this machine"
		default:
			note = count(len(pkg.Files), "file")
		}
	}
	f.top(&p, name, "", "p", note)
	switch {
	case f.target == "":
		body = kit.Text(w, kit.Fg(t.Soft).Render("No package is chosen yet."), "",
			kit.Fg(t.Dim).Render("A package holds the dotfiles of one app. Press p to choose one, or mark files and press n to make a new one."))
	case len(f.toRows) == 0 && sumsOf(f.look).out > 0:
		body = kit.Text(w, kit.Fg(t.Waiting).Render("Nothing that is marked can be copied."), kit.Fg(t.Dim).Render("Press i to see why."))
	case len(f.toRows) == 0:
		body = kit.Text(w, kit.Fg(t.Dim).Render("No files yet. Mark some on the left with space: they show here before anything is copied."))
	default:
		body = f.to.view(f.s, w, room, f.at == onTo, func(i int, _ bool) kit.Row { return f.toRow(f.toRows[i], w) })
	}
	p.Body = kit.Below(body.Window(0, w, room), foot)
	return p
}

// toRow says how a file stands in shorter words, or only with the icon before it, when the name needs
// the room.
func (f *filesTab) toRow(r toRow, w int) kit.Row {
	t, icons := f.s.t, f.s.icons
	var words []string // the longest first
	tone := t.Dim
	row := kit.Row{ID: r.id}
	name := plain(r.name)
	lead := f.guides(r.depth)
	switch {
	case r.dir:
		row.Left = lead + f.s.entryIcon(app.Entry{Dir: true}, !f.closed[r.rel]) + " " + kit.Bold(t.Text).Render(name)
	case r.item == nil:
		icon, word, colour := f.s.fileMark(r.file.State)
		if r.file.State == link.Conflict {
			icon, word = "≠", "differs"
		}
		row.Left = lead + kit.Fg(colour).Render(icon) + " " + name
		words = []string{word, ""}
	case r.item.Verdict == importer.ToCopy:
		row.Left = lead + kit.Bold(t.OK).Render("+ "+name)
		words, tone = []string{"will be copied", "new", ""}, t.OK
		if r.item.Secret != "" {
			words, tone = []string{icons.Warn + " secret?", icons.Warn}, t.Warn
		}
	case r.item.Verdict == importer.Differs:
		row.Left = lead + kit.Fg(t.Danger).Render("≠") + " " + name
		words, tone = []string{"differs", ""}, t.Danger
	default:
		row.Left = lead + kit.Fg(t.Soft).Render("= "+name)
		words, tone = []string{"already there", "there", ""}, t.Soft
	}
	room := w - 5 - ansi.StringWidth(row.Left) // without the marker, the scrollbar and the gap
	for len(words) > 1 && ansi.StringWidth(words[0]) > room {
		words = words[1:]
	}
	if len(words) > 0 && words[0] != "" {
		row.Right = kit.Fg(tone).Render(words[0])
	}
	return row
}

func (f *filesTab) previewPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t, v := f.s.t, f.view
	p := kit.Panel{Rect: r, ID: previewPanel, Focused: f.at == onPreview || f.zoom}
	var keys []topKey
	if _, ok := f.pair(); f.diff {
		keys = append(keys, topKey{"d", []string{f.s.icons.Diff + " content", f.s.icons.Diff}})
	} else if ok {
		keys = append(keys, topKey{"d", []string{f.s.icons.Diff + " diff", f.s.icons.Diff}})
	}
	if v.want.path != "" && !v.want.dir {
		keys = append(keys, topKey{"e", []string{f.s.icons.Edit + " edit", f.s.icons.Edit}})
	}
	if x, ok := f.looking(); ok {
		f.top(&p, "DIFF", plain(f.s.be.Short(x.At)), "", "", keys...)
		switch {
		case v.now == nil || v.at != v.want:
			p.Body = kit.Text(w, kit.Fg(t.Dim).Render("Reading…"))
		case v.now.err != nil:
			p.Body = kit.Text(w, kit.Fg(t.Danger).Render(plain(v.now.err.Error())))
		case v.now.secret != "" && !f.zoom:
			p.Body = kit.Text(w, v.secretHead(false)...)
		default:
			p.Body = f.doff.draw(kit.Block{W: w, Lines: f.s.diffRows(f.s.lookAt(x), w)}.Fit(w), w, h)
		}
		return p
	}
	path := ""
	if v.at.path != "" {
		path = plain(f.s.be.Short(v.at.path))
	}
	f.top(&p, "PREVIEW", path, "", v.about(), keys...)
	p.Body = v.draw(w, h, f.zoom)
	return p
}

// inputLine is a text field on one line, after a label.
func inputLine(s *shell, in *textinput.Model, label string, w int) kit.Block {
	t := s.t
	text, hint := lipgloss.NewStyle().Foreground(t.Text), lipgloss.NewStyle().Foreground(t.Dim)
	state := textinput.StyleState{Text: text, Placeholder: hint, Suggestion: hint, Prompt: text}
	in.SetStyles(textinput.Styles{Focused: state, Blurred: state, Cursor: textinput.CursorStyle{Color: t.Accent}})
	in.SetWidth(max(1, w-ansi.StringWidth(label)-1))
	return kit.Block{W: w, Lines: []string{kit.Bold(t.Accent).Render(label) + in.View()}}.Fit(w)
}
