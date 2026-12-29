package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/ui/kit"
)

const (
	narrowW = 80  // under it there is one column
	thirdW  = 160 // from it the files of the package get their own column

	// kindNoProfile is a problem that only the TUI has: nothing is wrong, but nothing is chosen.
	kindNoProfile = "no profile"

	needsPanel = "panel:needs"
	herePanel  = "panel:here"
	filesPanel = "panel:files"
)

// machineTab is the first tab: this machine, its repo, and what needs the user.
type machineTab struct {
	s        *shell
	problems []app.Problem
	packages []app.Package // the ones that belong here

	needs, here, files picker
	inPackages         bool // the focus is on the packages
	detail             bool // one column only: the selected thing fills the screen
	narrow, wide       bool // one column, or three; as last drawn
}

func newMachine(s *shell) *machineTab { return &machineTab{s: s} }

func (m *machineTab) title() string { return "Machine" }

func needKey(p app.Problem) string {
	return "need:" + p.Kind + "/" + p.Package + "/" + p.Path + "/" + p.Text
}

func (m *machineTab) sync(snap *app.Snapshot) {
	m.problems = slices.Clone(snap.Problems)
	if snap.Config.Profile == "" && len(snap.Profiles) > 0 {
		m.problems = append([]app.Problem{{Kind: kindNoProfile, Text: "choose what this machine should have"}}, m.problems...)
	}
	m.packages = nil
	for _, p := range snap.Packages {
		if p.Here != "" {
			m.packages = append(m.packages, p)
		}
	}
	keys := make([]string, len(m.problems))
	for i, p := range m.problems {
		keys[i] = needKey(p)
	}
	m.needs.set(keys)
	keys = make([]string, len(m.packages))
	for i, p := range m.packages {
		keys[i] = "pkg:" + p.Name
	}
	m.here.set(keys)
	if len(m.problems) == 0 && len(m.packages) > 0 {
		m.inPackages = true
	} else if len(m.packages) == 0 {
		m.inPackages = false
	}
	m.syncFiles()
}

// syncFiles puts the files of the current package in the third column.
func (m *machineTab) syncFiles() {
	var keys []string
	if p, ok := m.current(); ok {
		for _, f := range p.Files {
			keys = append(keys, "file:"+p.Name+"/"+f.Rel)
		}
	}
	m.files.set(keys)
}

// problem is the selected one, when the focus is on the problems.
func (m *machineTab) problem() (app.Problem, bool) {
	if m.inPackages || m.needs.key == "" {
		return app.Problem{}, false
	}
	return m.problems[m.needs.Cursor], true
}

// current is the package that the screen is about: of the selected problem, or the selected one.
func (m *machineTab) current() (app.Package, bool) {
	if p, ok := m.problem(); ok && p.Package != "" {
		if i := slices.IndexFunc(m.s.snap.Packages, func(x app.Package) bool { return x.Name == p.Package }); i >= 0 {
			return m.s.snap.Packages[i], true
		}
		return app.Package{}, false
	}
	if m.here.key == "" {
		return app.Package{}, false
	}
	return m.packages[m.here.Cursor], true
}

// looking is the file in the way of the selected conflict.
func (m *machineTab) looking() (link.File, bool) {
	p, ok := m.problem()
	if !ok || p.Kind != app.KindConflict && p.Kind != app.KindChanged {
		return link.File{}, false
	}
	pkg, ok := m.current()
	if !ok {
		return link.File{}, false
	}
	i := slices.IndexFunc(pkg.Files, func(f link.File) bool { return f.State == link.Conflict && f.At == p.Path })
	if i < 0 {
		return link.File{}, false
	}
	return pkg.Files[i], true
}

// action is what enter does about the selected thing. A nil do: nothing from here.
func (m *machineTab) action() (act action, do func() tea.Cmd) {
	be := m.s.be
	plan := func(f planFn) func() tea.Cmd { return func() tea.Cmd { return m.s.plan(f) } }
	stow := func(name string) func() tea.Cmd {
		return plan(func(s *app.Snapshot) (*app.Change, error) { return be.Stow(s, name) })
	}
	if p, ok := m.problem(); ok {
		switch p.Kind {
		case app.KindStopped:
			return actFinish, plan(func(s *app.Snapshot) (*app.Change, error) { return be.Finish(s, p) })
		case app.KindConflict:
			return actResolve, stow(p.Package)
		case app.KindChanged:
			return actKeep, plan(func(s *app.Snapshot) (*app.Change, error) { return be.Keep(s, p.Path) })
		case app.KindMissing, app.KindSame, app.KindFolded:
			return actStow, stow(p.Package)
		case app.KindLeftover:
			return actUnlink, plan(func(s *app.Snapshot) (*app.Change, error) { return be.Unstow(s, false, p.Package) })
		case app.KindStale:
			if m.s.snap.Config.Profile == "" { // only stowing a profile takes these away
				return actChooseProfile, m.chooseProfile
			}
			return actUnlink, plan(be.StowAll)
		case app.KindImport:
			return actTakeOut.as(kit.Accent), plan(func(s *app.Snapshot) (*app.Change, error) { return be.DropImport(s, p.Package) })
		case app.KindGone:
			if slices.Contains(m.s.snap.Config.Extras, p.Package) {
				return actForget, plan(func(s *app.Snapshot) (*app.Change, error) { return be.Unstow(s, false, p.Package) })
			}
		case app.KindProfile, app.KindClash, kindNoProfile:
			return actChooseProfile, m.chooseProfile
		}
		return action{}, nil
	}
	if p, ok := m.current(); ok && p.State != link.Linked {
		return actStow, stow(p.Name)
	}
	return action{}, nil
}

func (m *machineTab) chooseProfile() tea.Cmd {
	m.s.chooseProfile()
	return nil
}

// stowAll needs something that the machine should have.
func (m *machineTab) stowAll() tea.Cmd {
	if c := m.s.snap.Config; c.Profile == "" && len(c.Extras) == 0 {
		return m.chooseProfile()
	}
	return m.s.plan(m.s.be.StowAll)
}

// unlink is what u does; nil when there is nothing to remove. Without a profile StowAll leaves
// what is left over.
func (m *machineTab) unlink() planFn {
	var over []string
	stale := false
	for _, p := range m.problems {
		switch p.Kind {
		case app.KindLeftover:
			over = append(over, p.Package)
		case app.KindStale:
			stale = true
		}
	}
	switch {
	case m.s.snap.Config.Profile != "" && (stale || len(over) > 0):
		return m.s.be.StowAll
	case len(over) > 0:
		return func(s *app.Snapshot) (*app.Change, error) { return m.s.be.Unstow(s, false, over...) }
	}
	return nil
}

// list is the one with the focus.
func (m *machineTab) list() *picker {
	if m.inPackages {
		return &m.here
	}
	return &m.needs
}

func (m *machineTab) keys() []bind {
	var out []bind
	if m.list().moves() {
		out = append(out, bind{key: "↑↓", send: "down", label: "move", about: "move; also j and k, pgup and pgdn, g and G"})
	}
	act, do := m.action()
	label := strings.ToLower(act.word)
	switch {
	case m.inDetail():
		out = append(out, bind{key: "esc", label: "back", about: "back to the lists", always: true})
	case m.narrow && m.list().key != "":
		out = append(out, bind{key: "enter", label: "open", about: "open the selected one", always: true})
	}
	if do != nil && (!m.narrow || m.inDetail()) {
		out = append(out, bind{key: "enter", label: label, about: label + ": opens the review or a choice"})
	}
	if len(m.packages) > 0 && len(m.problems) > 0 {
		out = append(out, bind{key: "tab", label: "panel", about: "between what needs you and the packages"})
	}
	out = append(out,
		bind{key: "s", label: "stow all", about: "bring this machine in line with its profile"},
		bind{key: "p", label: "profile", about: "change the profile of this machine"},
		bind{key: "y", label: "sync", about: "commit the changes in the repo, pull and push"},
		bind{key: "h", label: "history", about: "what andre changed on this machine"},
	)
	if m.unlink() != nil {
		about := "remove links that are left over or lead to nothing"
		if m.s.snap.Config.Profile == "" {
			about = "remove links that are left over"
		}
		out = append(out, bind{key: "u", label: "unlink", about: about})
	}
	return out
}

func (m *machineTab) inDetail() bool { return m.narrow && m.detail }

func (m *machineTab) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case snapMsg:
		m.sync(msg.Snapshot)
	case tea.KeyPressMsg:
		return m.onKey(msg.String())
	case clickMsg:
		return m.onClick(msg)
	case wheelMsg:
		switch msg.panel {
		case needsPanel:
			m.needs.scroll(msg.lines)
		case herePanel:
			m.here.scroll(msg.lines)
		case filesPanel:
			m.files.scroll(msg.lines)
			return nil, true
		}
		m.syncFiles()
	default:
		return nil, false
	}
	return nil, true
}

func (m *machineTab) onKey(key string) (tea.Cmd, bool) {
	list := m.list()
	switch key {
	case "tab", "shift+tab":
		if len(m.packages) > 0 && len(m.problems) > 0 {
			m.inPackages = !m.inPackages
		}
	case "enter":
		if m.narrow && !m.detail {
			m.detail = list.key != ""
			break
		}
		if _, do := m.action(); do != nil {
			return do(), true
		}
	case "esc":
		if !m.inDetail() {
			return nil, false
		}
		m.detail = false
	case "s":
		return m.stowAll(), true
	case "u":
		if f := m.unlink(); f != nil {
			return m.s.plan(f), true
		}
	case "p":
		return m.chooseProfile(), true
	case "y":
		return m.s.openSync(), true
	case "h":
		return m.s.openHistory(), true
	default:
		if !list.nav(key) {
			return nil, false
		}
	}
	m.syncFiles()
	return nil, true
}

func (m *machineTab) onClick(msg clickMsg) (tea.Cmd, bool) {
	switch {
	case msg.id == needsPanel && len(m.problems) > 0, m.needs.pick(msg.id):
		m.inPackages = false
	case msg.id == herePanel && len(m.packages) > 0, m.here.pick(msg.id):
		m.inPackages = true
	default:
		return nil, false
	}
	m.syncFiles()
	if msg.again && !strings.HasPrefix(msg.id, "panel:") {
		return m.onKey("enter")
	}
	return nil, true
}

func (m *machineTab) draw(w, h int) kit.Block {
	m.narrow, m.wide = w < narrowW, w >= thirdW
	if m.narrow {
		return m.drawNarrow(w, h)
	}
	var panels []kit.Panel
	left := w
	if m.wide {
		cols := kit.Split(w, 5, 3)
		left = cols[0]
		panels = append(panels, m.filesColumn(kit.Rect{X: left, W: cols[1], H: h}))
	}
	top := 7
	if h >= 26 {
		top = 9
	}
	top = min(top, h-6)
	needs, rest := share(h-top, len(m.problems), max(len(m.packages), 6))
	cols := kit.Split(left, 1, 1)
	panels = append(panels,
		m.machinePanel(kit.Rect{W: cols[0], H: top}),
		m.repoPanel(kit.Rect{X: cols[0], W: cols[1], H: top}),
		m.needsPanel(kit.Rect{Y: top, W: left, H: needs}),
		m.herePanel(kit.Rect{Y: top + needs, W: cols[0], H: rest}),
		m.selectedPanel(kit.Rect{X: cols[0], Y: top + needs, W: cols[1], H: rest}),
	)
	return kit.Grid(m.s.t, w, h, panels)
}

// share divides h rows between the problems and the packages. An empty panel stays small, and
// rows that nobody needs go to the packages.
func share(h, problems, packages int) (needs, rest int) {
	want := max(1, problems) + 2
	needs = min(want, max(h/2, h-packages-2))
	needs = min(max(3, needs), h-3)
	return needs, h - needs
}

func (m *machineTab) drawNarrow(w, h int) kit.Block {
	if m.detail {
		return kit.Grid(m.s.t, w, h, []kit.Panel{m.selectedPanel(kit.Rect{W: w, H: h})})
	}
	foot := kit.Block{W: w}
	if h >= 16 {
		buttons := append(m.machineButtons(), m.s.syncButton())
		foot = kit.Beside(kit.Text(1, ""), kit.Buttons(m.s.t, w-2, buttons)).Fit(w)
	}
	h -= len(foot.Lines)
	top := 3
	if h >= 14 {
		top = 5
	}
	needs, rest := share(h-top, len(m.problems), len(m.packages))
	iw := w - 4
	lines := []string{m.progressLine(iw)}
	if top > 3 {
		lines = append(lines, m.profileLine(), m.extrasLine())
	}
	return kit.Below(kit.Grid(m.s.t, w, h, []kit.Panel{
		{Rect: kit.Rect{W: w, H: top}, Title: m.s.o.Machine, Body: kit.Text(iw, cutAll(iw, lines)...)},
		m.needsPanel(kit.Rect{Y: top, W: w, H: needs}),
		m.herePanel(kit.Rect{Y: top + needs, W: w, H: rest}),
	}), foot)
}

func cutAll(w int, lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = ansi.Truncate(l, w, "…")
	}
	return out
}

func (m *machineTab) machineButtons() []kit.Button {
	stow := actStowAll
	if m.s.snap.InSync {
		stow = stow.as(kit.Neutral)
	}
	return []kit.Button{
		m.s.button("s", stow, false),
		m.s.button("p", actChooseProfile.as(kit.Neutral), false),
	}
}

func (m *machineTab) label(name, text string) string {
	return kit.Fg(m.s.t.Dim).Render(pad(name, 10)) + text
}

func (m *machineTab) profileLine() string {
	name := m.s.snap.Config.Profile
	if name == "" {
		return m.label("profile", kit.Fg(m.s.t.Waiting).Render("none yet"))
	}
	text := plain(name)
	if in := m.included(name); len(in) > 0 {
		text += kit.Fg(m.s.t.Soft).Render("  (" + plain(strings.Join(in, ", ")) + ")")
	}
	return m.label("profile", text)
}

func (m *machineTab) extrasLine() string {
	extras := m.s.snap.Config.Extras
	if len(extras) == 0 {
		return m.label("extras", kit.Fg(m.s.t.Dim).Render("none"))
	}
	return m.label("extras", plain(strings.Join(extras, ", ")))
}

// included lists every profile that name leads to.
func (m *machineTab) included(name string) []string {
	var out []string
	var add func(string)
	add = func(name string) {
		for _, p := range m.s.snap.Profiles {
			if p.Name != name {
				continue
			}
			for _, in := range p.Includes {
				if in != m.s.snap.Config.Profile && !slices.Contains(out, in) {
					out = append(out, in)
					add(in)
				}
			}
		}
	}
	add(name)
	return out
}

func (m *machineTab) progressLine(w int) string {
	done, total := 0, len(m.packages)
	for _, p := range m.packages {
		if p.State == link.Linked {
			done++
		}
	}
	for _, p := range m.s.snap.Problems {
		if p.Kind == app.KindGone {
			total++
		}
	}
	text := fmt.Sprintf("%d of %d packages linked", done, total)
	if total == 0 {
		return kit.Fg(m.s.t.Dim).Render("no packages here yet")
	}
	if room := w - ansi.StringWidth(text) - 2; room >= 6 {
		return kit.Bar(m.s.t, min(room, 40), done, total).Lines[0] + "  " + text
	}
	return text
}

func (m *machineTab) machinePanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	lines := []string{kit.Bold(m.s.t.Text).Render(plain(m.s.o.Machine)), m.profileLine(), m.extrasLine()}
	if h >= 7 {
		lines = append(lines, "")
	}
	lines = append(lines, m.progressLine(w))
	if h >= 7 {
		lines = append(lines, "")
	}
	body := kit.Below(kit.Text(w, cutAll(w, lines)...), kit.Buttons(m.s.t, w, m.machineButtons()))
	return kit.Panel{Rect: r, Title: "THIS MACHINE", Body: body}
}

func (m *machineTab) repoPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t, snap := m.s.t, m.s.snap
	foot := kit.Buttons(t, w, []kit.Button{m.s.syncButton()})
	h = max(1, h-len(foot.Lines))
	lines := []string{kit.Bold(t.Text).Render(plain(m.s.be.Short(snap.Repo.Root)))}
	switch g := snap.Git; {
	case snap.GitErr != nil:
		lines = append(lines, kit.Fg(t.Danger).Render(plain(snap.GitErr.Error())))
	case !g.Repo:
		lines = append(lines, kit.Fg(t.Waiting).Render("not a git repo"))
	default:
		branch, remote := gitWords(g)
		if n := len(g.Changes); n > 0 {
			remote = count(n, "file") + " to commit, " + remote
		}
		lines = append(lines, m.s.icons.Git+" "+plain(branch), kit.Fg(t.Waiting).Render(plain(remote)))
		if len(g.Changes) == 0 {
			lines[2] = kit.Fg(t.Soft).Render(plain(remote))
		}
		now := m.s.now()
		if ago := snap.LastSync(now); ago != "" {
			role := t.Dim
			if w := snap.Waiting; w.Changed+w.Ahead > 0 && (w.Last.IsZero() || now.Sub(w.Last) >= 24*time.Hour) {
				role = t.Warn
			}
			lines = append(lines, kit.Fg(role).Render(ago))
		}
		if why := snap.SyncBlocked(); why != "" {
			lines = append(lines, kit.Fg(t.Warn).Render(plain(why)))
		}
		room := max(0, h-len(lines))
		for i, c := range g.Changes[:min(room, len(g.Changes))] {
			line, more := "  "+kit.Fg(t.Dim).Render(c.Code)+" "+plain(c.Path), ""
			if left := len(g.Changes) - i - 1; i == room-1 && left > 0 { // beside the last one: there are few rows
				more = fmt.Sprintf("  and %d more", left)
			}
			lines = append(lines, ansi.Truncate(line, max(1, w-len(more)), "…")+kit.Fg(t.Dim).Render(more))
		}
	}
	body := kit.Text(w, cutAll(w, lines)...)
	return kit.Panel{Rect: r, Title: "REPO", Body: kit.Below(body.Window(0, w, h), foot)}
}

// kindWords is the kind of a problem in a word or two.
var kindWords = map[string]string{
	app.KindProfile: "profile", app.KindStopped: "stopped", app.KindImport: "import", app.KindClash: "clash", app.KindGone: "not in the repo", app.KindConflict: "conflict", app.KindChanged: "changed",
	app.KindMissing: "not linked", app.KindSame: "a copy", app.KindFolded: "linked folder", app.KindLeftover: "left over",
	app.KindStale: "dead link", app.KindName: "bad name", kindNoProfile: "no profile",
}

// kindHelp says what to do about a problem.
var kindHelp = map[string]string{
	app.KindProfile:  "Fix the profile on the Profiles tab, or choose another one.",
	app.KindStopped:  "Finish goes on from there, after the review. Doing the same again does too: Move to… on the Files tab, or Rename on the Packages tab.",
	app.KindImport:   "Take out moves the copies to the trash. To go on, mark the same files again on the Files tab and import them.",
	app.KindClash:    "Take one of the two out on the Profiles tab, or choose another profile.",
	app.KindGone:     "Put the package back in the repo, or take its name out.",
	app.KindConflict: "Resolve shows both files and asks which one to keep.",
	app.KindChanged:  "Keep takes your version into the repo; the review shows both, and there you can choose the repo's.",
	app.KindMissing:  "Stow makes the links.",
	app.KindSame:     "Stow makes it a link; your copy goes to the backup.",
	app.KindFolded:   "Stow makes it a real folder with a link per file.",
	app.KindLeftover: "Unlink removes its links; the package stays in the repo. To keep it here, stow it in Packages.",
	app.KindStale:    "Unlink removes it.",
	app.KindName:     "Rename it on the Packages tab: it is at the end of the list.",
	kindNoProfile:    "A profile is a list of packages. Nothing is linked before you have seen the plan.",
}

// help is what to do about a problem on this machine.
func (m *machineTab) help(p app.Problem) string {
	c := m.s.snap.Config
	switch {
	case p.Kind == app.KindClash && slices.Contains(c.Extras, p.Package):
		return p.Package + " is an extra: unstow it in Packages, or choose another profile."
	case p.Kind == app.KindStale && c.Profile == "":
		return "Choose profile: a machine with a profile removes these when it stows."
	}
	return kindHelp[p.Kind]
}

// problemMark is the mark that the package has too, when the problem is what its state says.
func (m *machineTab) problemMark(x app.Problem) string {
	i, t := m.s.icons, m.s.t
	switch x.Kind {
	case app.KindProfile, app.KindStopped, app.KindImport, app.KindClash, app.KindGone, app.KindConflict, app.KindChanged:
		return kit.Fg(t.Danger).Render(i.Conflict)
	case app.KindMissing:
		if slices.ContainsFunc(m.packages, func(p app.Package) bool { return p.Name == x.Package && p.State == link.Missing && p.Partial() }) {
			return kit.Fg(t.Waiting).Render(i.Partial)
		}
		return kit.Fg(t.Waiting).Render(i.Missing)
	case app.KindSame:
		return kit.Fg(t.Waiting).Render(i.Same)
	case app.KindFolded:
		return kit.Fg(t.Waiting).Render(i.Folded)
	case app.KindName:
		return kit.Fg(t.Warn).Render(i.Warn)
	}
	return kit.Fg(t.Waiting).Render(i.Info)
}

// problemText is a problem in plain words, with its path. Some texts of app end in a command for
// the shell: here the keys and the help say what to do.
func (m *machineTab) problemText(p app.Problem) string {
	text := p.Text
	switch p.Kind {
	case app.KindProfile:
		name, all := m.s.snap.Config.Profile, m.s.snap.Profiles
		i := slices.IndexFunc(all, func(x app.Profile) bool { return x.Name == name })
		switch {
		case i >= 0 && all[i].Err != nil:
			text = all[i].Err.Error()
		case len(all) == 0:
			text = "the repo has no profile " + name + ", nor any other: make one on the Profiles tab"
		default:
			text = "the repo has no profile " + name + ": press p to choose one"
		}
	case app.KindStopped, app.KindImport, app.KindClash:
		text = clashWords(p.Text)
	case app.KindLeftover:
		text = "linked here, but not in the profile or the extras"
	case app.KindChanged:
		text = "a program replaced the link with its own file"
	}
	if p.Path != "" {
		text = m.s.be.Short(p.Path) + ": " + text
	}
	return plain(text)
}

func (m *machineTab) needsPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := m.s.t
	p := kit.Panel{Rect: r, ID: needsPanel, Title: "NEEDS YOU", Focused: !m.inPackages}
	if len(m.problems) == 0 {
		text := "All in place. Nothing needs you."
		if len(m.packages) == 0 {
			text = "This profile has no packages yet: press 3 to add some."
			if len(m.s.snap.Packages) == 0 {
				text = "No packages yet: press 4 to bring your files in."
			}
		}
		p.Body = kit.Text(w, kit.Fg(t.OK).Render(m.s.icons.Linked)+" "+kit.Fg(t.Soft).Render(text))
		return p
	}
	p.Title = fmt.Sprintf("NEEDS YOU %d", len(m.problems))
	var names, words []string
	for _, x := range m.problems {
		names, words = append(names, plain(x.Package)), append(words, kindWords[x.Kind])
	}
	nameW, wordW := widest(20, names), widest(16, words)
	p.Body = m.needs.view(m.s, w, h, !m.inPackages, func(i int, _ bool) kit.Row {
		x := m.problems[i]
		left := m.problemMark(x) + " "
		if nameW > 0 {
			left += pad(ansi.Truncate(names[i], nameW, "…"), nameW) + "  "
		}
		if w >= 60 {
			left += kit.Fg(t.Soft).Render(pad(words[i], wordW)) + "  "
		}
		return kit.Row{ID: m.needs.keys[i], Left: left + m.problemText(x)}
	})
	return p
}

func (m *machineTab) herePanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := m.s.t
	p := kit.Panel{Rect: r, ID: herePanel, Title: fmt.Sprintf("PACKAGES HERE %d", len(m.packages)), Focused: m.inPackages}
	if len(m.packages) == 0 {
		p.Body = kit.Text(w, kit.Fg(t.Dim).Render("None yet."))
		return p
	}
	var names []string
	for _, x := range m.packages {
		names = append(names, plain(x.Name))
	}
	nameW := widest(max(8, w/2), names)
	p.Body = m.here.view(m.s, w, h, m.inPackages, func(i int, _ bool) kit.Row {
		x := m.packages[i]
		icon, _, tone := m.s.mark(x)
		row := kit.Row{ID: m.here.keys[i]}
		row.Left = kit.Fg(tone).Render(icon) + " " + pad(ansi.Truncate(names[i], nameW, "…"), nameW) + "  " + kit.Fg(t.Soft).Render(plain(x.Here))
		if x.Partial() {
			row.Right = kit.Fg(tone).Render(fmt.Sprintf("%d/%d", x.Linked, len(x.Files)))
		}
		return row
	})
	return p
}

func (m *machineTab) selectedPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := m.s.t
	p := kit.Panel{Rect: r, Title: "SELECTED", Focused: m.inDetail()}
	var lines []string
	var files []link.File
	if x, ok := m.problem(); ok {
		name := plain(x.Package)
		if name != "" {
			name += " · "
		}
		lines = append(lines, m.problemMark(x)+" "+kit.Bold(t.Text).Render(name+kindWords[x.Kind]))
		lines = append(lines, m.problemText(x))
		if f, ok := m.looking(); ok {
			if l := m.s.lookAt(f); l.done && l.err == nil {
				now := time.Now()
				lines = append(lines, m.label("repo", plain(sideWords(l.repo, now))), m.label("here", plain(sideWords(l.here, now))))
			}
		}
		lines = append(lines, kit.Fg(t.Soft).Render(plain(m.help(x))))
	} else if x, ok := m.current(); ok {
		icon, word, tone := m.s.mark(x)
		lines = append(lines,
			kit.Fg(tone).Render(icon)+" "+kit.Bold(t.Text).Render(plain(x.Name)+" · "+word),
			m.label("from", plain(x.Here)),
			m.label("files", fmt.Sprintf("%d of %d linked", x.Linked, len(x.Files))),
		)
		if !m.wide { // the third column has them
			files = x.Files
		}
	} else {
		lines = append(lines, kit.Fg(t.Dim).Render("Nothing is selected."))
	}
	var buttons []kit.Button
	if act, do := m.action(); do != nil {
		buttons = append(buttons, m.s.button("enter", act, false))
	}
	foot := kit.Buttons(t, w, buttons)
	body := kit.Text(w, lines...)
	room := max(0, h-len(foot.Lines))
	body = kit.Below(body, m.someFiles(files, w, room-len(body.Lines)))
	if len(body.Lines)+1 < room {
		room = len(body.Lines) + 1 // the button comes right after the text
	}
	p.Body = kit.Below(body.Window(0, w, room), foot)
	return p
}

// someFiles lists the files that fit in h rows, and says how many more there are.
func (m *machineTab) someFiles(files []link.File, w, h int) kit.Block {
	shown := len(files)
	if shown > h {
		shown = max(0, h-1)
	}
	var lines []string
	for _, f := range files[:shown] {
		lines = append(lines, m.fileLine(f))
	}
	if more := len(files) - shown; more > 0 {
		lines = append(lines, kit.Fg(m.s.t.Dim).Render(fmt.Sprintf("  and %d more", more)))
	}
	return kit.Block{W: w, Lines: cutAll(w, lines)}.Fit(w)
}

func (m *machineTab) fileLine(f link.File) string {
	icon, word, tone := m.s.fileMark(f.State)
	line := kit.Fg(tone).Render(icon) + " " + plain(m.s.be.Short(f.Target))
	if word != "" {
		line += kit.Fg(tone).Render("  " + word)
	}
	return line
}

func (m *machineTab) filesColumn(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	p := kit.Panel{Rect: r, ID: filesPanel, Title: "FILES"}
	x, ok := m.current()
	if !ok || len(x.Files) == 0 {
		p.Body = kit.Text(w, kit.Fg(m.s.t.Dim).Render("No files."))
		return p
	}
	p.Title, p.Note = "FILES OF "+plain(x.Name), fmt.Sprintf("%d of %d linked", x.Linked, len(x.Files))
	p.Body = m.files.view(m.s, w, h, false, func(i int, _ bool) kit.Row {
		return kit.Row{Left: m.fileLine(x.Files[i])}
	})
	return p
}
