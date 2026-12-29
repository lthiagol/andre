package ui

import (
	"fmt"
	"image/color"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/repo"
	"andre/internal/ui/kit"
)

// packagesBackend is what the Packages tab needs from andre, on top of the rest of Backend.
type packagesBackend interface {
	NewPackage(s *app.Snapshot, name string) error
	RenamePackage(s *app.Snapshot, old, new string) (*app.Change, error)
	DeletePackage(s *app.Snapshot, name string) (*app.Change, error)
	// Editor is the user's editor with a file, ready to run in the terminal. It is not slow.
	Editor(path string) (*exec.Cmd, error)
}

// previewer is a screen that shows what is in a file. preview is asked after every update, and
// reads what is not read yet.
type previewer interface{ preview() tea.Cmd }

// targeted is the tab that brings files into a package.
type targeted interface{ setTarget(name string) tea.Cmd }

const (
	pkgListPanel    = "packages:list"
	pkgDetailPanel  = "packages:detail"
	pkgFilesPanel   = "packages:files"
	pkgPreviewPanel = "packages:preview"

	filesTabAt = 3 // the place of Files in shell.tabs
)

// Where the focus is.
const (
	pkgOnList = iota
	pkgOnFiles
	pkgOnPreview
)

type (
	newPackageMsg struct {
		name string
		err  error
	}
	pkgEditedMsg  struct{ err error }
	pkgPreviewMsg struct {
		path   string
		gen    int
		file   File
		secret string // why it may be one
		err    error
	}
)

// pkgRow is a row of the list: a package, a heading, or a folder of the repo that cannot be a
// package, which has a name and nothing else.
type pkgRow struct {
	app.Package
	head string
	bad  bool
}

// packagesTab shows every package of the repo, and what is in the selected one.
type packagesTab struct {
	s     *shell
	shown []pkgRow // one per row of list
	list  picker
	files picker // of the selected package
	focus int

	marked map[string]bool
	filter textinput.Model
	typing bool   // keys go to the filter
	follow string // select this package as soon as it is there: a new or renamed one

	file filePreview
}

// filePreview is the text of the selected file, for the third column.
type filePreview struct {
	path   string
	gen    int // the load that it was asked for after
	done   bool
	lines  []string
	what   string // why there are no lines
	secret string // why it is not shown until open
	open   bool   // the user asked for it
	err    error
	text   scrolled
}

func newPackages(s *shell) *packagesTab {
	in := textinput.New()
	in.Prompt, in.Placeholder = "", "part of a name"
	return &packagesTab{s: s, marked: map[string]bool{}, filter: in}
}

func (p *packagesTab) title() string { return "Packages" }

func pkgKey(name string) string { return "packages:pkg:" + name }

func (p *packagesTab) sync(snap *app.Snapshot) {
	names := map[string]bool{}
	for _, x := range snap.Packages {
		names[x.Name] = true
	}
	for name := range p.marked {
		if !names[name] {
			delete(p.marked, name)
		}
	}
	if names[p.follow] {
		p.filter.SetValue("")
		p.list.key, p.follow = pkgKey(p.follow), ""
	}
	p.fill()
}

// fill makes the rows, all through the filter: what belongs here, then the rest, then the folders
// that cannot be a package.
func (p *packagesTab) fill() {
	if p.s.snap == nil {
		return
	}
	want := strings.ToLower(strings.TrimSpace(p.filter.Value()))
	var here, rest, bad []pkgRow
	matches := func(name string) bool { return strings.Contains(strings.ToLower(name), want) }
	for _, x := range p.s.snap.Packages {
		switch {
		case !matches(x.Name):
		case x.Here != "":
			here = append(here, pkgRow{Package: x})
		default:
			rest = append(rest, pkgRow{Package: x})
		}
	}
	for _, name := range p.badNames() {
		if matches(name) {
			bad = append(bad, pkgRow{Package: app.Package{Name: name}, bad: true})
		}
	}
	p.shown = here
	group := func(head string, rows []pkgRow) {
		if len(rows) == 0 {
			return
		}
		if len(p.shown) > 0 {
			p.shown = append(p.shown, pkgRow{}) // an empty row above the heading
		}
		p.shown = append(append(p.shown, pkgRow{head: head}), rows...)
	}
	group("NOT ON THIS MACHINE", rest)
	group("NOT A NAME FOR A PACKAGE", bad)
	keys := make([]string, len(p.shown))
	for i, x := range p.shown {
		if x.Name != "" {
			keys[i] = pkgKey(x.Name)
		}
	}
	p.list.set(keys)
	p.syncFiles()
}

func (p *packagesTab) badNames() []string {
	if p.s.snap.Repo == nil {
		return nil
	}
	return p.s.snap.Repo.BadNames
}

// onBad says whether the selected row is a folder that cannot be a package.
func (p *packagesTab) onBad() bool { return p.list.key != "" && p.shown[p.list.Cursor].bad }

func (p *packagesTab) syncFiles() {
	x, _ := p.current()
	var keys []string
	for _, f := range x.Files {
		keys = append(keys, "packages:file:"+x.Name+"/"+f.Rel)
	}
	p.files.set(keys)
}

func (p *packagesTab) current() (app.Package, bool) {
	if p.list.key == "" {
		return app.Package{}, false
	}
	return p.shown[p.list.Cursor].Package, true
}

func (p *packagesTab) currentFile() (link.File, bool) {
	x, ok := p.current()
	if !ok || p.files.key == "" {
		return link.File{}, false
	}
	return x.Files[p.files.Cursor], true
}

// targets are what the action of a key works on. Stow and unstow take the marked packages, also
// those that the filter hides; without marks, and for the rest, it is the one that the screen shows.
func (p *packagesTab) targets(key string) []app.Package {
	var out []app.Package
	if key == "s" || key == "u" {
		out = p.markedOnes()
	}
	if x, ok := p.current(); ok && len(out) == 0 {
		out = []app.Package{x}
	}
	return out
}

func (p *packagesTab) markedOnes() []app.Package {
	var out []app.Package
	for _, x := range p.s.snap.Packages {
		if p.marked[x.Name] {
			out = append(out, x)
		}
	}
	return out
}

func packageNames(all []app.Package) []string {
	out := make([]string, len(all))
	for i, x := range all {
		out[i] = x.Name
	}
	return out
}

// refuse says why the action of a key cannot be done now, or "".
func (p *packagesTab) refuse(key string) string {
	targets := p.targets(key)
	if len(targets) == 0 {
		return "no package is selected"
	}
	if p.onBad() && key != "R" && !(len(p.marked) > 0 && (key == "s" || key == "u")) {
		return "it needs another name first"
	}
	any := func(f func(app.Package) bool) bool { return slices.ContainsFunc(targets, f) }
	switch key {
	case "s":
		if !any(func(x app.Package) bool { return x.Here == "" || len(x.Files) > 0 && x.State != link.Linked }) {
			if !any(func(x app.Package) bool { return len(x.Files) > 0 }) {
				return "there are no files to link yet"
			}
			return "everything is linked already"
		}
	case "u":
		if !any(func(x app.Package) bool { return x.Linked > 0 || x.Here == app.Extra }) {
			return "no file is linked here"
		}
	case "e":
		if _, ok := p.currentFile(); !ok {
			return "there is no file to open"
		}
	}
	return ""
}

func (p *packagesTab) wide() bool { return p.s.w >= thirdW }

func (p *packagesTab) narrow() bool { return p.s.w < narrowW }

// takes: the filter gets every letter.
func (p *packagesTab) takes(string) bool { return p.typing }

// moves says whether the arrows do something where the focus is.
func (p *packagesTab) moves() bool {
	switch p.focus {
	case pkgOnFiles:
		return p.files.moves()
	case pkgOnPreview:
		return p.file.text.length > p.file.text.page
	}
	return p.list.moves()
}

func (p *packagesTab) keys() []bind {
	if p.typing {
		return []bind{
			{key: "enter", label: "keep filter", about: "back to the list, with the filter", always: true},
			{key: "esc", label: "clear", about: "show every package again", always: true},
		}
	}
	var out []bind
	if p.moves() {
		out = append(out, bind{key: "↑↓", send: "down", label: "move", about: "move; also j and k, pgup and pgdn, g and G"})
	}
	switch {
	case p.focus != pkgOnList:
		out = append(out, bind{key: "esc", label: "back", about: "back to the packages", always: true})
	case p.filter.Value() != "":
		out = append(out, bind{key: "esc", label: "clear filter", about: "show every package again", always: true})
	case len(p.marked) > 0:
		out = append(out, bind{key: "esc", label: "unmark", about: "take every mark away"})
	}
	if p.focus != pkgOnList && p.hidden() {
		out = append(out, bind{key: "enter", label: "show", about: "show the file, which may be a secret", always: true})
	}
	if p.focus == pkgOnList && p.list.key != "" {
		out = append(out, bind{key: "enter", label: "files", about: "go to the files of the package", always: p.narrow()})
	}
	for _, b := range []bind{
		{key: "space", label: "mark", about: "mark a package, to stow or unstow several at once"},
		{key: "s", label: "stow", about: "stow: link the marked packages, or else the selected one"},
		{key: "u", label: "unstow", about: "unstow the marked packages, or else the selected one: remove the links, or leave real copies"},
		{key: "n", label: "new", about: "make a new package"},
		{key: "i", label: "add files", about: "bring files into the package"},
		{key: "e", label: "edit", about: "open the selected file in $EDITOR"},
		{key: "R", label: "rename", about: "rename the package, here and in every profile"},
		{key: "D", label: "delete", about: "delete the package; its folder goes to andre's trash"},
	} {
		if b.key == "space" && p.onBad() {
			continue
		}
		if !strings.Contains("suieRD", b.key) || p.refuse(b.key) == "" {
			out = append(out, b)
		}
	}
	return append(out,
		bind{key: "/", label: "filter", about: "show only the packages with this in their name"},
		bind{key: "tab", label: "panel", about: "between the packages, the files and the preview"},
	)
}

func (p *packagesTab) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case snapMsg:
		p.sync(msg.Snapshot)
	case doneMsg:
		clear(p.marked)
	case newPackageMsg:
		if msg.err != nil {
			return p.s.fail(msg.err), true
		}
		p.follow = msg.name
		p.s.outdate()
		return tea.Batch(p.s.reload(), p.s.say("Made the package "+msg.name+". Press i to add files to it.")), true
	case pkgEditedMsg:
		if msg.err != nil {
			return tea.Batch(p.s.reload(), p.s.fail(fmt.Errorf("the editor ended with an error: %w", msg.err))), true
		}
		return p.s.reload(), true
	case pkgPreviewMsg:
		p.file.take(msg)
	case tea.PasteMsg:
		if !p.typing {
			return nil, false
		}
		return p.edit(msg), true
	case tea.KeyPressMsg:
		return p.onKey(msg)
	case clickMsg:
		return p.onClick(msg)
	case wheelMsg:
		switch msg.panel {
		case pkgListPanel:
			p.list.scroll(msg.lines)
			p.syncFiles()
		case pkgDetailPanel, pkgFilesPanel:
			p.files.scroll(msg.lines)
		case pkgPreviewPanel:
			p.file.text.update(msg)
		}
	default:
		return nil, false
	}
	return nil, true
}

func (p *packagesTab) edit(msg tea.Msg) tea.Cmd {
	next, cmd := p.filter.Update(msg)
	p.filter = next
	p.fill()
	return cmd
}

func (p *packagesTab) clearFilter() {
	p.stopTyping()
	p.filter.SetValue("")
	p.fill()
}

// clicked: the filter would take the letter of a button. A click on one ends the typing first.
func (p *packagesTab) clicked(key string) (tea.Cmd, bool) {
	if p.typing && key != "enter" && key != "esc" {
		p.stopTyping()
	}
	return nil, false
}

// stopTyping leaves the filter as it is.
func (p *packagesTab) stopTyping() {
	p.typing = false
	p.filter.Blur()
}

func (p *packagesTab) onKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	key := k.String()
	if p.focus == pkgOnPreview && !p.wide() {
		p.focus = pkgOnFiles
	}
	if p.typing {
		switch key {
		case "esc":
			p.clearFilter()
		case "enter", "tab":
			p.stopTyping()
		case "up", "down", "pgup", "pgdown":
			p.list.nav(key)
			p.syncFiles()
		default:
			return p.edit(k), true
		}
		return nil, true
	}
	last := pkgOnFiles
	if p.wide() {
		last = pkgOnPreview
	}
	switch key {
	case "tab":
		p.focus = (p.focus + 1) % (last + 1)
	case "shift+tab":
		p.focus = (p.focus + last) % (last + 1)
	case "enter":
		if p.focus != pkgOnList && p.hidden() {
			p.file.open = true
			break
		}
		if p.focus != pkgOnList {
			return p.s.say("Press e to open the selected file in your editor."), true
		}
		if p.list.key == "" {
			return p.s.say("There is no package to open: press n to make one."), true
		}
		p.focus = pkgOnFiles
	case "esc":
		switch {
		case p.focus != pkgOnList:
			p.focus, p.file.open = pkgOnList, false
		case p.filter.Value() != "":
			p.clearFilter()
		case len(p.marked) > 0:
			clear(p.marked)
		default:
			return nil, false
		}
	case "/":
		p.focus, p.typing = pkgOnList, true
		p.filter.Focus()
		p.filter.CursorEnd()
	case "space":
		x, ok := p.current()
		if !ok {
			return p.s.say("There is no package to mark."), true
		}
		if p.onBad() {
			return p.s.say("This is no package yet: press R to give it another name."), true
		}
		if p.marked[x.Name] {
			delete(p.marked, x.Name)
		} else {
			p.marked[x.Name] = true
		}
	case "n":
		p.askNew()
	case "s", "u", "i", "e", "R", "D":
		if why := p.refuse(key); why != "" {
			return p.s.say(pkgActions[key].word + ": " + why + "."), true
		}
		return p.act(key), true
	default:
		return nil, p.navigate(key)
	}
	return nil, true
}

func (p *packagesTab) navigate(key string) bool {
	switch p.focus {
	case pkgOnFiles:
		return p.files.nav(key)
	case pkgOnPreview:
		return p.file.text.update(press(key))
	}
	ok := p.list.nav(key)
	p.syncFiles()
	return ok
}

func (p *packagesTab) onClick(msg clickMsg) (tea.Cmd, bool) {
	switch {
	case msg.id == pkgListPanel:
		p.focus = pkgOnList
	case p.list.pick(msg.id):
		p.focus = pkgOnList
		p.syncFiles()
		if msg.again {
			p.focus = pkgOnFiles
		}
	case msg.id == pkgDetailPanel, msg.id == pkgFilesPanel, p.files.pick(msg.id):
		p.focus = pkgOnFiles
	case msg.id == pkgPreviewPanel:
		p.focus = pkgOnPreview
	default:
		return nil, false
	}
	p.stopTyping()
	return nil, true
}

// Actions.

var pkgActions = map[string]action{"s": actStow, "u": actUnstow, "i": actAddFiles, "e": actEdit, "R": actRename, "D": actDelete}

// act does what a key asks for. refuse had nothing against it.
func (p *packagesTab) act(key string) tea.Cmd {
	s, be := p.s, p.s.be
	targets := p.targets(key)
	names, first := packageNames(targets), targets[0]
	switch key {
	case "s":
		return s.plan(func(snap *app.Snapshot) (*app.Change, error) { return be.Stow(snap, names...) })
	case "u":
		p.askUnstow(targets)
	case "i":
		cmd := s.setTab(filesTabAt)
		if f, ok := s.tabs[filesTabAt].(targeted); ok {
			cmd = tea.Batch(cmd, f.setTarget(first.Name))
		}
		return cmd
	case "e":
		f, _ := p.currentFile()
		cmd, err := be.Editor(f.Source)
		if err != nil {
			return s.fail(err)
		}
		return tea.ExecProcess(cmd, func(err error) tea.Msg { return pkgEditedMsg{err} })
	case "R":
		p.askRename(first)
	case "D":
		p.askDelete(first)
	}
	return nil
}

func (p *packagesTab) askUnstow(targets []app.Package) {
	s, names := p.s, packageNames(targets)
	unstow := func(copyOut bool) func() tea.Cmd {
		return func() tea.Cmd {
			return s.plan(func(snap *app.Snapshot) (*app.Change, error) { return s.be.Unstow(snap, copyOut, names...) })
		}
	}
	linked := 0
	for _, x := range targets {
		linked += x.Linked
	}
	s.dlg = &choice{s: s, title: "UNSTOW " + upper(plain(strings.Join(names, ", "))),
		lines: []string{
			count(linked, "file") + " linked here. The package stays in the repo.", "",
			"Remove the links: the files are gone from your home.",
			"Leave copies: each link becomes a real file, no longer tied to the repo.", "",
			"You see the plan before anything changes.",
		},
		options: []option{
			{"r", actRemoveLinks, unstow(false)},
			{"c", actLeaveCopies, unstow(true)},
			{"esc", actCancel, nil},
		}}
}

func (p *packagesTab) askDelete(x app.Package) {
	s := p.s
	used := "No profile uses it."
	if direct := p.profilesOf(x); len(direct) > 0 {
		used = "Profiles that lose it:"
		for _, d := range direct {
			used += "\n  " + plain(d.text(s.icons.Link))
		}
	}
	links := "No file of it is linked in this home."
	if x.Linked > 0 {
		links = "Its " + count(x.Linked, "link") + " in this home " + map[bool]string{true: "goes", false: "go"}[x.Linked == 1] + " first."
	}
	lines := append(strings.Split(used, "\n"), "", links,
		"Then its folder, with "+count(len(x.Files), "file")+", goes to andre's trash.", "",
		"You see the plan before anything changes.")
	s.dlg = &choice{s: s, title: "DELETE " + upper(plain(x.Name)), danger: true, at: 1, lines: lines,
		options: []option{
			{"d", actDelete, func() tea.Cmd {
				return s.plan(func(snap *app.Snapshot) (*app.Change, error) { return s.be.DeletePackage(snap, x.Name) })
			}},
			{"esc", actCancel, nil},
		}}
}

func (p *packagesTab) askNew() {
	s := p.s
	s.dlg = newNameDialog(s, "NEW PACKAGE", actCreate, "", "One package per app, such as nvim. It starts empty.",
		func(name string) string { return p.badName(name, nil) },
		func(name string) tea.Cmd {
			snap := s.snap
			return func() tea.Msg {
				out := newPackageMsg{name: name}
				if !s.work.do(func() { out.err = s.be.NewPackage(snap, name) }) {
					return nil
				}
				return out
			}
		})
}

func (p *packagesTab) askRename(x app.Package) {
	s, about := p.s, "The profiles and the links here follow. You see the plan first."
	if p.onBad() {
		about = "With a name that andre.yml can have, it is a package. You see the plan first."
	}
	s.dlg = newNameDialog(s, "RENAME "+upper(plain(x.Name)), actRename.as(kit.Accent), x.Name, about,
		func(name string) string { return p.badName(name, &x) },
		func(name string) tea.Cmd {
			p.follow = name // it is not there until the rename is applied
			return s.plan(func(snap *app.Snapshot) (*app.Change, error) { return s.be.RenamePackage(snap, x.Name, name) })
		})
}

// badName says why a package cannot get this name, or "". old is the one that is renamed.
func (p *packagesTab) badName(name string, old *app.Package) string {
	switch {
	case old != nil && name == old.Name:
		return "it is called that already"
	case !repo.ValidNewName(name):
		return "use up to 64 characters, no slash or comma, and no dot, dash or space at the start"
	}
	for _, bad := range p.badNames() {
		if strings.EqualFold(bad, name) && (old == nil || bad != old.Name) {
			return "the repo has a folder " + plain(bad) + " already"
		}
	}
	for _, x := range p.s.snap.Packages {
		if !strings.EqualFold(x.Name, name) || old != nil && x.Name == old.Name {
			continue
		}
		// A rename that was stopped left some of the same files there: andre can go on with it.
		if old != nil && !slices.ContainsFunc(x.Files, func(f link.File) bool {
			return !slices.ContainsFunc(old.Files, func(g link.File) bool { return g.Rel == f.Rel })
		}) {
			continue
		}
		return "there is a package " + plain(x.Name) + " already"
	}
	return ""
}

// nameDialog asks for a name, and says while typing what is wrong with it.
type nameDialog struct {
	s            *shell
	title, about string
	act          action
	was          string // the name it began with, which is not a mistake of the user
	in           textinput.Model
	check        func(string) string
	do           func(string) tea.Cmd
}

func newNameDialog(s *shell, title string, act action, name, about string, check func(string) string, do func(string) tea.Cmd) *nameDialog {
	in := textinput.New()
	in.Prompt = ""
	in.SetValue(name)
	in.CursorEnd()
	in.Focus()
	return &nameDialog{s: s, title: title, act: act, about: about, was: name, in: in, check: check, do: do}
}

func (d *nameDialog) name() string { return strings.TrimSpace(d.in.Value()) }

// update takes every key: q is a letter here.
func (d *nameDialog) update(msg tea.Msg) (tea.Cmd, bool) {
	k, ok := msg.(tea.KeyPressMsg)
	if _, paste := msg.(tea.PasteMsg); !ok && !paste {
		return nil, true
	}
	switch k.String() {
	case "esc":
		d.s.dlg = nil
		return nil, true
	case "enter":
		if name := d.name(); name != "" && d.check(name) == "" {
			d.s.dlg = nil
			return d.do(name), true
		}
		return nil, true
	}
	next, cmd := d.in.Update(msg)
	d.in = next
	return cmd, true
}

func (d *nameDialog) draw() kit.Dialog {
	t, name := d.s.t, d.name()
	why := ""
	if name != "" {
		why = d.check(name)
	}
	return kit.Dialog{Theme: t, Title: d.title, Width: 60,
		Body: func(w, _ int) kit.Block {
			below := kit.Fg(t.Soft).Render(d.about)
			if why != "" && name != d.was {
				below = kit.Fg(t.Danger).Render(upper(why[:1]) + why[1:] + ".")
			}
			label := kit.Fg(t.Dim).Render("name  ")
			return kit.Below(kit.Text(w, label+typed(d.s, &d.in, w-6)), kit.Text(w, "", below))
		},
		Buttons: []kit.Button{
			d.s.button("enter", d.act, name == "" || why != ""),
			d.s.button("esc", actCancel, false),
		},
	}
}

// typed is a text field, w cells wide.
func typed(s *shell, in *textinput.Model, w int) string {
	text, hint := lipgloss.NewStyle().Foreground(s.t.Text), lipgloss.NewStyle().Foreground(s.t.Dim)
	state := textinput.StyleState{Text: text, Placeholder: hint, Suggestion: hint, Prompt: text}
	in.SetStyles(textinput.Styles{Focused: state, Blurred: state, Cursor: textinput.CursorStyle{Color: s.t.Accent}})
	in.SetWidth(max(1, w-1)) // the cursor needs a cell after the text
	return in.View()
}

// The preview.

func (p *packagesTab) preview() tea.Cmd {
	f, ok := p.currentFile()
	if !ok || !p.wide() {
		return nil
	}
	be, snap, path, gen := p.s.be, p.s.snap, f.Source, p.s.seq
	if p.file.path == path && p.file.gen == gen {
		return nil
	}
	if p.file.path != path {
		p.file = filePreview{path: path}
	}
	p.file.gen = gen // what was there stays on screen until the answer comes
	return func() tea.Msg {
		out := pkgPreviewMsg{path: path, gen: gen}
		if out.file, out.err = be.Read(path); out.err != nil {
			return out
		}
		// When that cannot be told, the text is not shown either.
		entries, err := be.List(p.s.ctx, snap, filepath.Dir(path), true)
		out.err = err
		for _, e := range entries {
			if e.Path == path {
				out.secret = e.Secret
			}
		}
		return out
	}
}

// hidden says whether the preview waits for enter.
func (p *packagesTab) hidden() bool {
	f, ok := p.currentFile()
	return ok && p.wide() && p.file.path == f.Source && p.file.done && p.file.secret != "" && !p.file.open
}

func (f *filePreview) take(msg pkgPreviewMsg) {
	if msg.path != f.path || msg.gen != f.gen {
		return
	}
	f.done, f.err, f.what, f.secret, f.lines = true, msg.err, msg.file.What, msg.secret, nil
	for _, line := range splitLines(msg.file.Text) {
		f.lines = append(f.lines, plain(strings.TrimSuffix(strings.ReplaceAll(line, "\t", "    "), "\r")))
	}
	if f.what == "" && len(f.lines) == 0 {
		f.what = "an empty file"
	}
}

func (p *packagesTab) previewPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t, v := p.s.t, &p.file
	out := kit.Panel{Rect: r, ID: pkgPreviewPanel, Title: "PREVIEW", Focused: p.focus == pkgOnPreview}
	f, ok := p.currentFile()
	dim := kit.Fg(t.Dim)
	switch {
	case !ok:
		out.Body = kit.Text(w, dim.Render("No file is selected."))
	case v.path != f.Source || !v.done:
		out.Body = kit.Text(w, dim.Render("reading…"))
	case v.err != nil:
		out.Body = kit.Text(w, kit.Fg(t.Danger).Render(plain(v.err.Error())))
	case v.what != "":
		out.Body = kit.Text(w, dim.Render(plain(v.what)))
	case p.hidden():
		out.Body = kit.Text(w, p.secretLine(), dim.Render("Enter shows it."))
	default:
		head := kit.Block{W: w}
		if v.secret != "" {
			head = kit.Text(w, p.secretLine())
		}
		h = max(1, h-len(head.Lines))
		v.text.page, v.text.length = h, len(v.lines)
		v.text.fit()
		to := min(len(v.lines), v.text.offset+h)
		out.Body = kit.Below(head, kit.Block{W: w, Lines: cutAll(w, v.lines[v.text.offset:to])})
		out.Note = fmt.Sprintf("%d-%d of %d", v.text.offset+1, to, len(v.lines))
	}
	if ok {
		out.Title += "  " + plain(f.Rel[strings.LastIndex(f.Rel, "/")+1:])
	}
	return out
}

func (p *packagesTab) secretLine() string {
	return kit.Fg(p.s.t.Warn).Render(p.s.icons.Warn + " may be a secret: " + plain(p.file.secret))
}

// Drawing.

// listWidth is what the longest name and where it comes from need.
func (p *packagesTab) listWidth(w int) int {
	var names, from, parts []string
	for _, x := range p.s.snap.Packages {
		names, from = append(names, plain(x.Name)), append(from, plain(x.Here))
		if x.Partial() {
			parts = append(parts, fmt.Sprintf(" %d/%d", x.Linked, len(x.Files)))
		}
	}
	for _, name := range p.badNames() {
		names = append(names, plain(name))
	}
	need := widest(w, names) + widest(w, from) + widest(w, parts) + 14 // the border, the marks and the scrollbar
	if p.wide() {
		return min(max(w/4, need), w/3)
	}
	return min(max(w*5/12, need), w/2)
}

func (p *packagesTab) draw(w, h int) kit.Block {
	t, whole := p.s.t, kit.Rect{W: w, H: h}
	switch {
	case p.narrow() && p.focus == pkgOnList:
		return kit.Grid(t, w, h, []kit.Panel{p.listPanel(whole)})
	case p.narrow():
		return kit.Grid(t, w, h, []kit.Panel{p.detailPanel(whole)})
	case !p.wide():
		list := p.listWidth(w)
		cols := []int{list, w - list}
		return kit.Grid(t, w, h, []kit.Panel{
			p.listPanel(kit.Rect{W: cols[0], H: h}),
			p.detailPanel(kit.Rect{X: cols[0], W: cols[1], H: h}),
		})
	}
	list := p.listWidth(w)
	cols := append([]int{list}, kit.Split(w-list, 4, 5)...)
	x, _ := p.current()
	files := min(max(5, len(x.Files)+2), h/2)
	return kit.Grid(t, w, h, []kit.Panel{
		p.listPanel(kit.Rect{W: cols[0], H: h}),
		p.detailPanel(kit.Rect{X: cols[0], W: cols[1], H: h}),
		p.filesPanel(kit.Rect{X: cols[0] + cols[1], W: cols[2], H: files}),
		p.previewPanel(kit.Rect{X: cols[0] + cols[1], Y: files, W: cols[2], H: h - files}),
	})
}

func (p *packagesTab) listPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t, all := p.s.t, len(p.s.snap.Packages)
	out := kit.Panel{Rect: r, ID: pkgListPanel, Title: fmt.Sprintf("PACKAGES %d", all), Focused: p.focus == pkgOnList}
	if n := len(p.marked); n > 0 {
		out.Note = fmt.Sprintf("%d marked", n)
	}
	x, selected := p.current()
	mark, add := actMark, actNew
	if selected && p.marked[x.Name] {
		mark = actUnmark
	}
	if all == 0 {
		add = actNew.as(kit.Accent)
	}
	foot := kit.Buttons(t, w, []kit.Button{
		p.s.button("n", add, false),
		p.s.button("space", mark, !selected || p.onBad()),
		p.s.button("/", actFilter, all == 0),
	})
	head := kit.Block{W: w}
	if p.typing || p.filter.Value() != "" {
		n := 0
		for _, x := range p.shown {
			if x.Name != "" && !x.bad {
				n++
			}
		}
		out.Title = fmt.Sprintf("PACKAGES %d of %d", n, all)
		head = kit.Text(w, kit.Bold(t.Accent).Render(p.s.icons.Search)+" "+typed(p.s, &p.filter, w-2))
	}
	if h >= 14 {
		foot = kit.Below(kit.Text(w, ""), foot)
	}
	room := max(1, h-len(head.Lines)-len(foot.Lines))
	var body kit.Block
	switch {
	case all == 0 && len(p.shown) == 0:
		body = kit.Text(w, "No packages yet.", kit.Fg(t.Soft).Render("A package holds the files of one app. Make the first one, then add files to it.")).Window(0, w, room)
	case len(p.shown) == 0:
		body = kit.Text(w, kit.Fg(t.Dim).Render("No name has this in it. Esc shows all packages.")).Window(0, w, room)
	default:
		body = p.rows(w, room)
	}
	out.Body = kit.Below(head, body, foot)
	return out
}

func (p *packagesTab) rows(w, h int) kit.Block {
	t := p.s.t
	names := make([]string, len(p.shown))
	for i, x := range p.shown {
		names[i] = plain(x.Name)
	}
	nameW := widest(max(8, w-13), names) // where it comes from is cut first
	return p.list.view(p.s, w, h, p.focus == pkgOnList, func(i int, _ bool) kit.Row {
		x := p.shown[i]
		if x.Name == "" {
			return kit.Row{Left: kit.Bold(t.Title).Render(x.head)}
		}
		icon, _, tone := p.mark(x.Package)
		if x.bad {
			icon, tone = p.s.icons.Warn, t.Warn
		}
		name := pad(ansi.Truncate(names[i], nameW, "…"), nameW)
		if x.Here == "" {
			name = kit.Fg(t.Dim).Render(name)
		}
		box := " "
		if p.marked[x.Name] {
			box = kit.Bold(t.Accent).Render(p.s.icons.Marked)
		}
		row := kit.Row{ID: p.list.keys[i], Left: box + " " + kit.Fg(tone).Render(icon) + " " + name + "  " + kit.Fg(t.Soft).Render(plain(x.Here))}
		if x.Partial() {
			row.Right = kit.Fg(tone).Render(fmt.Sprintf("%d/%d", x.Linked, len(x.Files)))
		}
		return row
	})
}

// mark is the shell's, but calm about a package that nobody wants here: that it is not linked, or
// that the home has another file, is how it should be.
func (p *packagesTab) mark(x app.Package) (icon, word string, tone color.Color) {
	switch {
	case len(x.Files) == 0:
		return p.s.icons.Missing, "no files yet", p.s.t.Dim
	case x.Here == "" && x.Linked == 0:
		return p.s.icons.Missing, "not linked", p.s.t.Dim
	}
	return p.s.mark(x)
}

// origin is a profile that lists a package, and the profiles that get it from there.
type origin struct {
	profile string
	through []string
}

func (o origin) text(arrow string) string {
	if len(o.through) == 0 {
		return o.profile
	}
	return o.profile + " " + arrow + " " + strings.Join(o.through, ", ")
}

func (p *packagesTab) profilesOf(x app.Package) []origin {
	var out []origin
	for _, name := range x.In {
		o := origin{profile: name}
		for _, prof := range p.s.snap.Profiles {
			if prof.Name != name && slices.ContainsFunc(prof.Entries, func(e repo.Entry) bool { return e.Package == x.Name && e.From == name }) {
				o.through = append(o.through, prof.Name)
			}
		}
		out = append(out, o)
	}
	return out
}

func (p *packagesTab) label(name, text string) string {
	return kit.Fg(p.s.t.Dim).Render(pad(name, 10)) + text
}

// facts are the lines about a package, without its notes.
func (p *packagesTab) facts(x app.Package) []string {
	t := p.s.t
	icon, word, tone := p.mark(x)
	state := kit.Fg(tone).Render(icon) + " " + kit.Bold(t.Text).Render(word)
	if len(x.Files) > 0 {
		state += kit.Fg(t.Soft).Render(fmt.Sprintf(" · %d of %s", x.Linked, count(len(x.Files), "file")))
	}
	here := "from " + plain(x.Here)
	switch {
	case x.Here == app.Extra:
		here = "an extra, on top of the profile"
	case x.Here == "" && x.Linked > 0:
		here = kit.Fg(t.Waiting).Render("linked, but not wanted here")
	case x.Here == "":
		here = kit.Fg(t.Soft).Render("not wanted; stow makes it an extra")
	}
	out := []string{state, p.label("here", here)}
	name := "profiles"
	for _, o := range p.profilesOf(x) {
		out = append(out, p.label(name, plain(o.text(p.s.icons.Link))))
		name = ""
	}
	if name != "" {
		out = append(out, p.label(name, kit.Fg(t.Dim).Render("none")))
	}
	return append(out, p.label("folder", plain(p.s.be.Short(p.s.snap.Repo.PackagesDir+"/"+x.Name))))
}

// blocked says why buttons are off, with the ones that have the same reason together.
func (p *packagesTab) blocked() string {
	if p.onBad() {
		return "" // the panel says it
	}
	var order []string
	names := map[string][]string{}
	for _, key := range []string{"s", "u", "i", "e", "R", "D"} {
		if why := p.refuse(key); why != "" {
			if len(names[why]) == 0 {
				order = append(order, why)
			}
			names[why] = append(names[why], pkgActions[key].word)
		}
	}
	for i, why := range order {
		order[i] = strings.Join(names[why], ", ") + ": " + why + "."
	}
	return strings.Join(order, " ")
}

func (p *packagesTab) detailPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	out := kit.Panel{Rect: r, ID: pkgDetailPanel, Title: "PACKAGE", Focused: p.focus == pkgOnFiles && !p.wide()}
	x, ok := p.current()
	if !ok {
		out.Body = kit.Text(w, kit.Fg(t.Dim).Render("No package is selected."))
		return out
	}
	out.Title = plain(x.Name)
	var buttons []kit.Button
	for _, key := range []string{"s", "u", "i", "e", "R", "D"} {
		buttons = append(buttons, p.s.button(key, pkgActions[key], p.refuse(key) != ""))
	}
	foot := kit.Buttons(t, w, buttons)
	roomy := h >= 14
	if why := p.blocked(); why != "" && roomy {
		foot = kit.Below(kit.Text(w, kit.Fg(t.Dim).Render(why)), foot)
	}
	if len(p.marked) > 0 {
		names := plain(strings.Join(packageNames(p.markedOnes()), ", "))
		foot = kit.Below(kit.Text(w, ansi.Truncate(kit.Fg(t.Accent).Render("Marked: "+names), w, "…")), foot)
	}
	if roomy {
		foot = kit.Below(kit.Text(w, ""), foot)
	}

	if p.onBad() {
		text := kit.Text(w, kit.Fg(t.Warn).Render(p.s.icons.Warn)+" "+kit.Bold(t.Text).Render("not a name for a package"),
			p.label("folder", plain(p.s.be.Short(p.s.snap.Repo.PackagesDir+"/"+x.Name))), "",
			"andre.yml cannot have a name like this, so no profile can use the folder and nothing in it is linked.", "",
			kit.Fg(t.Soft).Render("Rename gives it another one."))
		out.Body = kit.Below(text.Window(0, w, max(0, h-len(foot.Lines))), foot)
		return out
	}

	// The files keep a few rows, whatever there is to say about the package.
	room := max(0, h-len(foot.Lines))
	files := 0
	if !p.wide() {
		files = min(len(x.Files), 4) + 1
	}
	info := p.info(x, w, max(1, room-files), roomy)
	if p.wide() {
		out.Body = kit.Below(info.Window(0, w, room), foot)
		return out
	}
	if left := room - len(info.Lines); left > 0 {
		title := kit.Text(w, kit.Bold(t.Title).Render(fmt.Sprintf("FILES %d", len(x.Files))))
		info = kit.Below(info, title, p.fileRows(x, w, left-1))
	}
	out.Body = kit.Below(info.Window(0, w, room), foot)
	return out
}

// info is the facts and as many notes as fit in h lines.
func (p *packagesTab) info(x app.Package, w, h int, roomy bool) kit.Block {
	t := p.s.t
	facts := kit.Text(w, p.facts(x)...)
	var notes []string
	for _, n := range p.s.snap.Notes() {
		if n.Package == x.Name {
			notes = append(notes, n.Text)
		}
	}
	gap := kit.Block{W: w}
	if roomy {
		gap = kit.Text(w, "")
	}
	for show := len(notes); show >= 0; show-- {
		out := facts
		if len(notes) > 0 {
			out = kit.Below(out, gap)
		}
		for _, n := range notes[:show] {
			out = kit.Below(out, kit.Beside(kit.Text(2, kit.Fg(t.Warn).Render(p.s.icons.Warn)), kit.Text(max(1, w-2), plain(n))))
		}
		if show < len(notes) {
			out = kit.Below(out, kit.Text(w, kit.Fg(t.Warn).Render("  and "+count(len(notes)-show, "more note"))))
		}
		if out = kit.Below(out, gap); len(out.Lines) <= h {
			return out
		}
	}
	return facts.Window(0, w, min(h, len(facts.Lines)))
}

func (p *packagesTab) fileRows(x app.Package, w, h int) kit.Block {
	t := p.s.t
	if p.onBad() {
		return kit.Text(w, kit.Fg(t.Dim).Render("They show when it has another name.")).Window(0, w, h)
	}
	if len(x.Files) == 0 {
		return kit.Text(w, kit.Fg(t.Dim).Render("Empty. Add files brings some in.")).Window(0, w, h)
	}
	changed := p.changed()
	return p.files.view(p.s, w, h, p.focus == pkgOnFiles, func(i int, _ bool) kit.Row {
		f := x.Files[i]
		icon, word, tone := p.s.fileMark(f.State)
		if x.Here == "" && x.Linked == 0 {
			icon, word, tone = p.s.icons.Missing, "", t.Dim
		}
		row := kit.Row{ID: p.files.keys[i], Left: kit.Fg(tone).Render(icon) + " " + plain(p.s.be.Short(f.Target))}
		var notes []string
		if word != "" {
			notes = append(notes, kit.Fg(tone).Render(word))
		}
		if changed[f.Source] {
			notes = append(notes, kit.Fg(t.Waiting).Render("changed in git"))
		}
		row.Right = strings.Join(notes, "  ")
		return row
	})
}

// changed has the files that differ from the repo's last commit, by their full path.
func (p *packagesTab) changed() map[string]bool {
	out := map[string]bool{}
	for _, c := range p.s.snap.Git.Changes {
		out[p.s.snap.Repo.Root+"/"+c.Path] = true
	}
	return out
}

func (p *packagesTab) filesPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	out := kit.Panel{Rect: r, ID: pkgFilesPanel, Title: "FILES", Focused: p.focus == pkgOnFiles}
	x, ok := p.current()
	if !ok {
		out.Body = kit.Text(w, kit.Fg(p.s.t.Dim).Render("No package is selected."))
		return out
	}
	if !p.onBad() {
		out.Title = fmt.Sprintf("FILES %d", len(x.Files))
	}
	out.Body = p.fileRows(x, w, h)
	return out
}
