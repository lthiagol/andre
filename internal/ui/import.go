package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/importer"
	"andre/internal/repo"
	"andre/internal/ui/kit"
)

const pickInputID = "files:pick-input"

// picked is a row of a pick.
type picked struct{ value, label, note string }

// pick is a dialog with a text and a list that follows it.
type pick struct {
	s       *shell
	title   string
	label   string // before the text field
	input   textinput.Model
	rows    func(text string) []picked
	do      func(value string) tea.Cmd
	changed func(text string) tea.Cmd // may be nil
	check   func(value string) string // why a value cannot be chosen; may be nil

	list    picker
	now     []picked
	folders foldersMsg // the newest answer, for the source
	early   bool       // enter came before the answer to the text, and counts when that is there

	as []asKind // what a source can be taken as; nil for the other picks
	on int
}

// asKind is a way to take a source.
type asKind struct{ name, about string }

// sourceKinds are the ways, in the order of place after the first one.
var sourceKinds = []asKind{
	{"automatic", "andre looks at what is in it."},
	{atHome.String(), "A part of the home: a file goes to the same place in the package, and a link takes its place."},
	{oldRepo.String(), "Each folder in it is a package. Its files are only copied."},
	{mirror.String(), "It stands for a home: what is in it lands in ~. Its files are only copied."},
}

func newPick(s *shell, title, hint, value string, rows func(string) []picked, do func(string) tea.Cmd) *pick {
	d := &pick{s: s, title: title, label: "Name", input: textinput.New(), rows: rows, do: do}
	d.input.Prompt, d.input.Placeholder = "", hint
	d.input.SetValue(value)
	d.input.CursorEnd()
	d.input.Focus()
	d.refresh()
	return d
}

func (d *pick) text() string { return strings.TrimSpace(d.input.Value()) }

func (d *pick) refresh() {
	d.now = d.rows(d.text())
	keys := make([]string, len(d.now))
	for i, x := range d.now {
		keys[i] = "files:pick:" + x.value
	}
	d.list.set(keys)
}

func (d *pick) selected() string {
	if d.list.key == "" {
		return ""
	}
	return d.now[d.list.Cursor].value
}

// why says why enter cannot work, or "".
func (d *pick) why() string {
	v := d.selected()
	switch {
	case v == "":
		return "Nothing fits: change the text."
	case d.check != nil:
		return d.check(v)
	}
	return ""
}

func (d *pick) enter() tea.Cmd {
	if d.why() != "" { // the dialog says it
		d.early = d.selected() == "" && d.changed != nil && d.folders.text != d.text()
		return nil
	}
	d.s.dlg = nil
	return d.do(d.selected())
}

func (d *pick) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, clickMsg:
		d.early = false
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch key := msg.String(); key {
		case "esc":
			d.s.dlg = nil
			return nil, true
		case "enter":
			return d.enter(), true
		case "up", "down", "pgup", "pgdown":
			d.list.nav(key)
			return nil, true
		case "tab":
			if v := d.selected(); d.changed != nil && v != "" { // go on inside this folder
				d.input.SetValue(strings.TrimSuffix(v, "/") + "/")
				d.input.CursorEnd()
				return d.edited(), true
			}
			d.list.nav("down")
			return nil, true
		case "shift+tab":
			if d.as != nil {
				d.on = (d.on + 1) % len(d.as)
			}
			return nil, true
		}
	case wheelMsg:
		d.list.scroll(msg.lines)
		return nil, true
	case clickMsg:
		if msg.id == pickInputID {
			return d.write(), true
		}
		for i := range d.as {
			if msg.id == fmt.Sprintf("files:as:%d", i) {
				d.on = i
			}
		}
		if d.list.pick(msg.id) && msg.again {
			return d.enter(), true
		}
		return nil, true
	}
	was := d.input.Value()
	in, cmd := d.input.Update(msg)
	d.input = in
	if d.input.Value() == was {
		return cmd, true
	}
	return tea.Batch(cmd, d.edited()), true
}

// write is a click on the field, which has every key already. For a path it types the start of one:
// the home, as the hint has it.
func (d *pick) write() tea.Cmd {
	d.input.CursorEnd()
	if d.changed == nil || d.input.Value() != "" {
		return nil
	}
	d.input.SetValue("~/")
	d.input.CursorEnd()
	return d.edited()
}

// edited follows the text. The first row is the best one again.
func (d *pick) edited() tea.Cmd {
	d.list.key, d.list.Cursor = "", 0
	d.refresh()
	if d.changed == nil {
		return nil
	}
	return d.changed(d.text())
}

func (d *pick) found(msg foldersMsg) tea.Cmd {
	if msg.text != d.text() {
		return nil
	}
	d.folders = msg
	d.refresh()
	if d.early {
		d.early = false
		return d.enter()
	}
	return nil
}

func (d *pick) draw() kit.Dialog {
	t := d.s.t
	why := d.why()
	return kit.Dialog{Theme: t, Title: d.title, Width: 64,
		Body: func(w, h int) kit.Block {
			field := inputLine(d.s, &d.input, d.label+": ", w)
			field.Hits = append(field.Hits, kit.Hit{ID: pickInputID, W: w, H: 1, Z: kit.RowZ})
			top := kit.Below(field, kit.Text(w, ""))
			foot := d.drawKinds(w, h)
			if why != "" {
				foot = kit.Below(foot, kit.Text(w, "", kit.Fg(t.Danger).Render(plain(why))))
			}
			var names []string
			for _, x := range d.now {
				names = append(names, plain(x.label))
			}
			nameW := widest(max(10, w*2/3), names)
			room := min(12, max(1, h-len(top.Lines)-len(foot.Lines)))
			rows := d.list.view(d.s, w, min(room, max(1, len(d.now))), true, func(i int, _ bool) kit.Row {
				return kit.Row{ID: d.list.keys[i], Left: pad(ansi.Truncate(names[i], nameW, "…"), nameW),
					Right: kit.Fg(t.Dim).Render(plain(d.now[i].note))}
			})
			return kit.Below(top, rows, foot)
		},
		Buttons: []kit.Button{d.s.button("enter", actChoose, why != ""), d.s.button("esc", actCancel, false)},
	}
}

// drawKinds is the choice of what a source is taken as.
func (d *pick) drawKinds(w, h int) kit.Block {
	out := kit.Block{W: w}
	if d.as == nil {
		return out
	}
	t := d.s.t
	line := kit.Text(9, kit.Fg(t.Soft).Render("Taken as"))
	for i, k := range d.as {
		text := "  " + k.name + " "
		style := kit.Fg(t.Soft)
		if i == d.on {
			text, style = d.s.icons.Selected+" "+k.name+" ", kit.Bold(t.Accent)
		}
		word := kit.Text(ansi.StringWidth(text), style.Render(text))
		word.Hits = append(word.Hits, kit.Hit{ID: fmt.Sprintf("files:as:%d", i), W: word.W, H: 1, Z: kit.RowZ})
		line = kit.Beside(line, word)
	}
	out = kit.Below(kit.Text(w, ""), line.Fit(w), kit.Text(w, kit.Fg(t.Dim).Render(d.as[d.on].about)))
	if h >= 14 {
		out = kit.Below(out, kit.Text(w, "", kit.Fg(t.Dim).Render("tab go into the folder   shift+tab change what it is taken as")))
	}
	return out
}

// packages lists the ones with text in their name, and a new one when no other has that name.
func (f *filesTab) packages(text string, fresh bool) []picked {
	var out []picked
	same := false
	for _, p := range f.s.snap.Packages {
		same = same || p.Name == text
		if !strings.Contains(strings.ToLower(p.Name), strings.ToLower(text)) {
			continue
		}
		note := count(len(p.Files), "file")
		if p.Here == "" {
			note += ", not on this machine"
		}
		x := picked{p.Name, p.Name, note}
		if p.Name == text {
			out = slices.Insert(out, 0, x)
		} else {
			out = append(out, x)
		}
	}
	if fresh && text != "" && !same {
		out = append(out, picked{text, "New package “" + text + "”", "new"})
	}
	return out
}

func (f *filesTab) checkName(name string) string {
	if slices.ContainsFunc(f.s.snap.Packages, func(p app.Package) bool { return p.Name == name }) {
		return ""
	}
	if !repo.ValidNewName(name) {
		return "This cannot be a package's name: leave out / and , and a . at the start."
	}
	if i := slices.IndexFunc(f.s.snap.Packages, func(p app.Package) bool { return strings.EqualFold(p.Name, name) }); i >= 0 {
		return "There is a " + f.s.snap.Packages[i].Name + " already: choose that one, or another name."
	}
	return ""
}

// choosePackage asks where the files go; then is what waits for it.
func (f *filesTab) choosePackage(then func() tea.Cmd) tea.Cmd {
	d := newPick(f.s, "PACKAGE", "part of a name, or a new one", "", func(text string) []picked { return f.packages(text, true) },
		func(name string) tea.Cmd {
			cmd := f.setTarget(name)
			f.byHand = true
			if then != nil {
				cmd = tea.Batch(cmd, then())
			}
			return cmd
		})
	d.check = f.checkName
	if f.target != "" {
		d.list.pick("files:pick:" + f.target)
	}
	f.s.dlg = d
	return nil
}

// newPackage asks for the name of a package for the marked files.
func (f *filesTab) newPackage() tea.Cmd {
	if len(f.from.marks) == 0 {
		return f.say("Mark the files for it with space first.")
	}
	d := newPick(f.s, "NEW PACKAGE FROM THE MARKED FILES", "its name", f.propose(), func(text string) []picked {
		if text == "" {
			return nil
		}
		if slices.ContainsFunc(f.s.snap.Packages, func(p app.Package) bool { return p.Name == text }) {
			return []picked{{text, text, "is there already: the files go into it"}}
		}
		return []picked{{text, text, "new"}}
	}, func(name string) tea.Cmd { return tea.Batch(f.setTarget(name), f.startImport()) })
	d.check = f.checkName
	f.s.dlg = d
	return nil
}

// propose is a name for a package with the marked files: the app's folder, or the file's name.
func (f *filesTab) propose() string {
	chosen := f.from.chosen()
	if len(chosen) == 0 {
		return ""
	}
	if f.kind == oldRepo {
		return f.packageOf(chosen[0])
	}
	_, rels := f.source()
	parts := strings.Split(rels[0], "/")
	for len(parts) > 1 && slices.Contains([]string{".config", ".local", "share", "Library", "Application Support"}, parts[0]) {
		parts = parts[1:]
	}
	name := strings.TrimLeft(parts[0], ".")
	if len(parts) == 1 {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	return name
}

// foldersMsg is the folders that a typed path can go on with.
type foldersMsg struct {
	text  string
	paths []string
	err   error
}

// chooseSource asks for the folder that files come from.
func (f *filesTab) chooseSource() tea.Cmd {
	short := f.s.be.Short
	var d *pick
	rows := func(text string) []picked {
		var out []picked
		add := func(path, note string) {
			x := picked{short(path), short(path), note}
			if !slices.ContainsFunc(out, func(y picked) bool { return y.value == x.value }) {
				out = append(out, x)
			}
		}
		if text == "" {
			add(f.s.be.Home(), "home")
			if root := f.from.root.Path; root != f.s.be.Home() {
				add(root, "the source now")
			}
			for _, p := range f.last {
				add(p, "used before")
			}
		}
		if text == "~" || strings.HasSuffix(text, "/") {
			add(f.expand(text), "this folder")
		}
		if d != nil && d.folders.text == text {
			for _, p := range d.folders.paths {
				add(p, "")
			}
		}
		return out
	}
	d = newPick(f.s, "WHERE FILES COME FROM", "a folder, such as ~/old-dotfiles", "", rows,
		func(value string) tea.Cmd { return f.openAs(f.expand(value), place(d.on-1), d.on > 0) })
	d.label, d.changed, d.as = "Folder", f.complete, sourceKinds
	d.check = func(value string) string {
		if home := f.s.be.Home(); place(d.on-1) == atHome && f.expand(value) != home && !within(home, f.expand(value)) {
			return "This folder is not in your home: take it as an old repo or a folder."
		}
		return ""
	}
	f.s.dlg = d
	return f.complete("")
}

func (f *filesTab) expand(text string) string {
	if text == "~" || strings.HasPrefix(text, "~/") {
		return filepath.Join(f.s.be.Home(), text[1:])
	}
	if !strings.HasPrefix(text, "/") {
		return filepath.Join(f.s.be.Home(), text)
	}
	return filepath.Clean(text)
}

// complete finds the folders that start with the typed path. Without one it names those of the home,
// so that the mouse is enough.
func (f *filesTab) complete(text string) tea.Cmd {
	if text == "~" {
		return nil
	}
	dir, start := f.expand(text), ""
	if text != "" && !strings.HasSuffix(text, "/") {
		dir, start = filepath.Dir(dir), strings.ToLower(filepath.Base(dir))
	}
	s, snap := f.s, f.s.snap
	return func() tea.Msg {
		entries, err := s.be.List(s.ctx, snap, dir, true)
		out := foldersMsg{text: text, err: err}
		for _, e := range entries {
			// Hidden ones are named only when they are asked for.
			if !e.Dir || strings.HasPrefix(e.Name, ".") && !strings.HasPrefix(start, ".") {
				continue
			}
			if strings.HasPrefix(strings.ToLower(e.Name), start) {
				out.paths = append(out.paths, e.Path)
			}
		}
		return out
	}
}

// importDialog says what an import does and asks for the few things that it cannot know.
type importDialog struct {
	f    *filesTab
	home bool
	yes  []importer.Item // the possible secrets that got a yes, as they were then
	link bool
	use  useIt
	at   int

	chosen bool // the user answered: what is found out later does not change the answers
	text   scrolled

	drawn    kit.Block // the lines, which can be many
	drawnFor drawnKey
}

type drawnKey struct {
	look       *importer.Preview
	err        error
	secrets    bool
	link, left bool
	w          int
}

// useIt is which machines get the package.
type useIt int

const (
	inProfile useIt = iota // the active one
	asExtra
	nowhere
)

// tick is a row of the dialog that can be changed: a box, or one of the answers to Use it.
type tick struct {
	label string
	on    bool
	one   bool // one of a few
	do    func()
}

func (f *filesTab) startImport() tea.Cmd {
	if why := f.blocked(); why != "" {
		return f.say(why)
	}
	if f.target == "" {
		return f.choosePackage(f.startImport)
	}
	src, _ := f.source()
	d := &importDialog{f: f, home: src.Home}
	d.start()
	f.s.dlg = d
	return nil
}

func (d *importDialog) start() {
	d.use = d.usual()
	d.link = d.here() || d.use != nowhere
}

// here says whether the package belongs on this machine already.
func (d *importDialog) here() bool { p, _ := d.f.pkg(); return p.Here != "" }

// uses are the answers that make sense, none when a profile brings the package here already.
func (d *importDialog) uses() []useIt {
	snap := d.f.s.snap
	active := slices.ContainsFunc(snap.Profiles, func(p app.Profile) bool { return p.Active && p.Err == nil })
	broken := snap.Config.Profile != "" && !active // nothing new can be linked before that is mended
	p, _ := d.f.pkg()
	var out []useIt
	if p.Here != "" && p.Here != app.Extra {
		return nil
	}
	if active {
		out = append(out, inProfile)
	}
	if p.Here == app.Extra {
		return append(out, asExtra)
	}
	if !broken && d.f.copyOnly == "" {
		out = append(out, asExtra)
	}
	return append(out, nowhere)
}

// usual is the answer to start with: what is true now, or the active profile for a package that is
// in none. Files that cannot become links are used nowhere at first: a profile would make them copies
// to fix.
func (d *importDialog) usual() useIt {
	uses := d.uses()
	p, _ := d.f.pkg()
	switch {
	case p.Here == app.Extra:
		return asExtra
	case d.f.copyOnly != "":
		return nowhere
	case len(p.In) == 0 && slices.Contains(uses, inProfile):
		return inProfile
	case slices.Contains(uses, asExtra) && (d.home || len(p.In) == 0):
		return asExtra
	}
	return nowhere
}

// using is the answer that counts: one that is no longer possible is none.
func (d *importDialog) using() useIt {
	if !slices.Contains(d.uses(), d.use) {
		return nowhere
	}
	return d.use
}

func (d *importDialog) links() bool {
	return d.link && d.f.copyOnly == "" && (d.here() || d.using() != nowhere)
}

// setLink and setUse keep the two in step: links need the package here, and an extra is a package
// with links.
func (d *importDialog) setLink(on bool) {
	d.link, d.chosen = on, true
	if d.here() {
		return
	}
	switch uses := d.uses(); {
	case on && d.using() == nowhere:
		d.use = uses[0] // which is nowhere when nothing else can be
	case !on && d.use == asExtra:
		d.use = nowhere
	}
}

func (d *importDialog) setUse(use useIt) {
	d.use, d.chosen = use, true
	if !d.here() {
		d.link = use != nowhere
	}
}

// allowed says whether every possible secret has its yes, as it is now.
func (d *importDialog) allowed() bool {
	secrets := sumsOf(d.f.look).secrets
	return len(secrets) > 0 && len(withYes(secrets, d.yes)) == len(secrets)
}

// withYes are the items that got a yes and are still the same.
func withYes(items, yes []importer.Item) []importer.Item {
	return slices.DeleteFunc(slices.Clone(items), func(it importer.Item) bool {
		return !slices.ContainsFunc(yes, func(y importer.Item) bool { return app.SameItem(y, it) })
	})
}

func (d *importDialog) ticks() []tick {
	var out []tick
	secrets := sumsOf(d.f.look).secrets
	if n := len(secrets); n > 0 {
		label := "Copy " + map[bool]string{true: "this one", false: fmt.Sprintf("these %d", n)}[n == 1] + " too"
		out = append(out, tick{label: label, on: d.allowed(), do: func() {
			if d.allowed() {
				secrets = nil
			}
			d.yes = secrets
		}})
	}
	if d.f.copyOnly == "" {
		label := "Link back after copying"
		if !d.home {
			label = "Link it in the home after copying"
		}
		out = append(out, tick{label: label, on: d.links(), do: func() { d.setLink(!d.links()) }})
	}
	for _, use := range d.uses() {
		label := map[useIt]string{
			inProfile: "in profile " + plain(d.f.s.snap.Config.Profile) + ", on every machine that has it",
			asExtra:   "only on this machine (an extra)",
			nowhere:   "nowhere yet",
		}[use]
		out = append(out, tick{label: label, on: d.using() == use, one: true, do: func() { d.setUse(use) }})
	}
	return out
}

// going is the preview without the secrets that got no yes.
func (d *importDialog) going() *importer.Preview {
	if d.f.look == nil {
		return nil
	}
	var yes []importer.Item
	if d.allowed() {
		yes = d.yes
	}
	p, _ := withoutSecrets(d.f.look, yes)
	return p
}

// withoutSecrets leaves out the possible secrets that got no yes.
func withoutSecrets(all *importer.Preview, yes []importer.Item) (p *importer.Preview, left []string) {
	p = &importer.Preview{}
	for _, it := range all.Items {
		if it.Verdict == importer.ToCopy {
			if it.Secret != "" && len(withYes([]importer.Item{it}, yes)) == 0 {
				left = append(left, it.Rel)
				continue
			}
			p.Bytes += it.Size
		}
		p.Items = append(p.Items, it)
	}
	return p, left
}

// ready says whether the import does anything.
func (d *importDialog) ready() bool {
	if d.f.look == nil || d.f.lookErr != nil {
		return false
	}
	s := sumsOf(d.going())
	joins := len(d.uses()) > 0 && d.using() == inProfile
	return s.copies > 0 || s.already+s.differs > 0 && (d.links() || joins)
}

func (d *importDialog) options() app.ImportOptions {
	o := app.ImportOptions{CopyOnly: !d.links()}
	if d.allowed() {
		o.Secrets = d.yes
	}
	if len(d.uses()) > 0 {
		o.Extra = d.using() == asExtra && !o.CopyOnly
		if d.using() == inProfile {
			o.Profile = d.f.s.snap.Config.Profile
		}
	}
	return o
}

func (d *importDialog) update(msg tea.Msg) (tea.Cmd, bool) {
	ticks := d.ticks()
	n := len(ticks)
	d.at = max(0, min(d.at, n-1))
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch key := msg.String(); key {
		case "esc":
			d.f.s.dlg = nil
		case "up", "k", "shift+tab":
			d.at = (d.at + max(n, 1) - 1) % max(n, 1)
		case "down", "j", "tab":
			d.at = (d.at + 1) % max(n, 1)
		case "space":
			if n > 0 {
				ticks[d.at].do()
			}
		case "enter":
			if d.ready() && !msg.IsRepeat {
				d.f.s.dlg = nil
				return d.f.runImport(d.going(), d.options()), true
			}
		default:
			return nil, d.text.update(msg)
		}
	case clickMsg:
		for i := range ticks {
			if msg.id == fmt.Sprintf("files:tick:%d", i) {
				d.at = i
				ticks[i].do()
			}
		}
	default:
		d.text.update(msg)
	}
	return nil, true
}

// lines says what happens to each marked file.
func (d *importDialog) lines() []string {
	f, t := d.f, d.f.s.t
	switch {
	case f.lookErr != nil:
		return []string{kit.Fg(t.Danger).Render(plain(f.lookErr.Error()))}
	case f.look == nil:
		return []string{kit.Fg(t.Dim).Render("Looking at the marked files…")}
	}
	going := d.going()
	all, now := sumsOf(f.look), sumsOf(going)
	var out []string
	switch {
	case now.copies > 0:
		out = append(out, kit.Bold(t.OK).Render(count(now.copies, "file")+", "+size(now.bytes))+" to copy into "+plain(f.target)+".")
	case len(all.secrets) > 0:
		out = append(out, "Nothing is copied into "+plain(f.target)+" without your yes below.")
	default:
		out = append(out, "No file to copy into "+plain(f.target)+".")
	}
	if all.already > 0 {
		out = append(out, kit.Fg(t.Soft).Render(count(all.already, "file")+" there already, with the same content."))
	}
	if all.differs > 0 {
		differ, stay := " differ", "which stay as they are."
		if all.differs == 1 {
			differ, stay = " differs", "which stays as it is."
		}
		text := differ + " from the package's: the review asks which to keep."
		if !d.home || !d.links() {
			text = differ + " from the package's, " + stay
		}
		out = append(out, kit.Fg(t.Danger).Render(count(all.differs, "file")+text))
	}
	if f.copyOnly != "" {
		out = append(out, kit.Fg(t.Waiting).Render(plain(f.copyOnly)+"."),
			kit.Fg(t.Waiting).Render("Stowing "+plain(f.target)+" later replaces these files by links."))
	}
	if !d.ready() && len(all.secrets) == 0 && all.already+all.differs > 0 {
		out = append(out, "So there is nothing to do.")
	}
	mark := map[importer.Verdict]string{
		importer.ToCopy:  kit.Bold(t.OK).Render("+"),
		importer.Already: kit.Fg(t.Soft).Render("="),
		importer.Differs: kit.Fg(t.Danger).Render("≠"),
	}
	if now.copies+now.already+now.differs > 0 {
		out = append(out, "", kit.Bold(t.Soft).Render("FILES"))
	}
	for _, it := range going.Items {
		if mark[it.Verdict] != "" {
			out = append(out, mark[it.Verdict]+" "+d.path(it)+kit.Fg(t.Dim).Render("  "+size(it.Size)))
		}
	}
	if len(all.secrets) > 0 {
		out = append(out, "", kit.Bold(t.Warn).Render("MAY BE A SECRET"))
		for _, it := range all.secrets {
			out = append(out, kit.Fg(t.Warn).Render(f.s.icons.Warn)+" "+d.path(it)+kit.Fg(t.Soft).Render("  "+plain(it.Secret)))
		}
	}
	if all.out > 0 {
		out = append(out, "", kit.Bold(t.Soft).Render("LEFT OUT"))
		for _, it := range f.look.Items {
			if it.Verdict == importer.Skip || it.Verdict == importer.Refuse {
				out = append(out, "  "+plain(it.Rel)+kit.Fg(t.Dim).Render("  "+plain(f.tilde(it.Why))))
			}
		}
	}
	return out
}

// path is where a file is in the source, and in the home when that is another place.
func (d *importDialog) path(it importer.Item) string {
	if d.home {
		return plain(it.Rel)
	}
	return plain(it.Rel) + kit.Fg(d.f.s.t.Soft).Render(" → "+plain("~/"+it.Rel))
}

func (d *importDialog) drawLines(w int) kit.Block {
	key := drawnKey{d.f.look, d.f.lookErr, d.allowed(), d.links(), d.ready(), w}
	if key != d.drawnFor || d.drawn.Lines == nil {
		d.drawn, d.drawnFor = kit.Text(w, d.lines()...), key
	}
	return d.drawn
}

// tilde shortens the paths of the home in a reason.
func (f *filesTab) tilde(text string) string {
	return strings.ReplaceAll(text, f.s.be.Home()+"/", "~/")
}

func (d *importDialog) draw() kit.Dialog {
	s := d.f.s
	t := s.t
	return kit.Dialog{Theme: t, Title: "IMPORT INTO " + upper(plain(d.f.target)), Width: 72,
		Body: func(w, h int) kit.Block {
			ticks := d.ticks()
			boxes := kit.Text(w, "")
			first := true
			for i, x := range ticks {
				mark, box := "  ", kit.Fg(t.Dim).Render(s.icons.Unmarked)
				if x.on {
					box = kit.Fg(t.OK).Render(s.icons.Marked)
				}
				if x.one {
					if first {
						boxes = kit.Below(boxes, kit.Text(w, "  Use it"))
					}
					first = false
					box = "   "
					if x.on {
						box = "  " + kit.Bold(t.OK).Render(s.icons.Linked)
					}
				}
				if i == min(d.at, len(ticks)-1) {
					mark = kit.Bold(t.Accent).Render(s.icons.Selected) + " "
				}
				label := x.label
				if short, _, ok := strings.Cut(label, ", "); ok && ansi.StringWidth(mark+box+" "+label) > w {
					label = short
				}
				line := kit.Text(w, ansi.Truncate(mark+box+" "+label, w, "…"))
				line.Hits = append(line.Hits, kit.Hit{ID: fmt.Sprintf("files:tick:%d", i), W: w, H: 1, Z: kit.RowZ})
				boxes = kit.Below(boxes, line)
			}
			if p, _ := d.f.pkg(); first && p.Here != "" {
				boxes = kit.Below(boxes, kit.Text(w, "  Used here already, through profile "+plain(p.Here)+"."))
			}
			if h >= 14 {
				boxes = kit.Below(boxes, kit.Text(w, "", kit.Fg(t.Dim).Render("↑↓ move   space choose   enter import   esc cancel   pgdn more")))
			}
			return kit.Below(d.text.draw(d.drawLines(w), w, max(1, h-len(boxes.Lines))), boxes)
		},
		Buttons: []kit.Button{s.button("enter", actImport, !d.ready()), s.button("esc", actCancel, false)},
	}
}

// importedMsg is the end of the copying. msg is a plannedMsg, or nil when the program ends.
type importedMsg struct {
	msg     tea.Msg
	copied  int
	stopped bool
}

// runImport copies, and then opens the review of the links. The copies are taken out again when
// the review is left without applying it.
func (f *filesTab) runImport(p *importer.Preview, o app.ImportOptions) tea.Cmd {
	s, be, pkg := f.s, f.s.be, f.target
	src, chosen := f.source()
	ctx, stop := context.WithCancel(s.ctx)
	steps := make(chan stepMsg, 1)
	var todo []importer.Item // what is copied, in this order
	at := func(done int) progress {
		out := progress{done: done, total: len(todo)}
		if done < len(todo) {
			out.step.Target = todo[done].Rel + "  " + size(todo[done].Size)
		}
		return out
	}
	o.OnStep = func(done, _ int, _ string) {
		msg := stepMsg{at(done), steps}
		// Only the newest one counts, as in apply.
		select {
		case <-steps:
		default:
		}
		select {
		case steps <- msg:
		default:
		}
	}
	f.importing = "Import into " + pkg
	copied := 0
	_, left := withoutSecrets(f.look, o.Secrets)
	make := func(snap *app.Snapshot) (*app.Change, error) {
		if p == nil { // planned again: the files may be others now
			next, err := be.LookImport(ctx, snap, src, chosen, pkg)
			if err != nil {
				return nil, err
			}
			p, left = withoutSecrets(next, o.Secrets)
			if why := be.CopyOnly(src, p); why != "" {
				o.CopyOnly, o.Extra = true, false
			}
		}
		c, files, err := be.Import(ctx, snap, p, src, pkg, o)
		if err == nil && ctx.Err() != nil { // stopped just as it was done
			if err = be.UndoImport(c); err == nil {
				err = ctx.Err()
			}
		}
		p, o.OnStep, copied = nil, nil, len(files)
		if err != nil {
			return nil, err
		}
		if n := len(left); n > 0 {
			c.Notes = append(c.Notes, count(n, "file")+" may be a secret and got no yes, so it was not copied: "+strings.Join(left, ", "))
		}
		return c, nil
	}
	run := s.planUndo(make, func(c *app.Change) (string, error) {
		if err := be.UndoImport(c); err != nil {
			return "", err
		}
		if copied == 0 {
			return "Cancelled: nothing was copied, and nothing is changed.", nil
		}
		return "Cancelled: the copies are out of " + pkg + " again.", nil
	})
	if run == nil {
		stop()
		return nil
	}
	for _, it := range p.Items {
		if it.Verdict == importer.ToCopy {
			todo = append(todo, it)
		}
	}
	now := at(0)
	now.title, now.stop = f.importing, stop
	s.applying = &now
	return tea.Batch(nextStep(steps), func() tea.Msg {
		defer close(steps)
		out := importedMsg{msg: run()}
		out.copied, out.stopped = copied, ctx.Err() != nil
		stop()
		ctx = s.ctx // for when it is planned again
		return out
	})
}

// finish clears what the import was about. Its package stays in sight, but only as a proposal. In the
// home nothing else would change it, so there only a package that was picked by hand stays.
func (f *filesTab) finish() tea.Cmd {
	if f.kind == atHome && !f.byHand {
		f.target = ""
	}
	f.importing, f.proposed = "", true
	f.from.clear()
	f.from.words, f.input = "", nil
	f.from.refresh()
	return f.relook()
}

func (f *filesTab) imported(end importedMsg) tea.Cmd {
	s := f.s
	s.applying = nil
	if s.quitting {
		return tea.Quit // the end of the program takes the copies back
	}
	msg, ok := end.msg.(plannedMsg)
	if !ok {
		return nil
	}
	if msg.err != nil {
		s.outdate()
		if end.stopped && errors.Is(msg.err, context.Canceled) && !strings.Contains(msg.err.Error(), "not every copy") {
			f.importing = ""
			return tea.Batch(s.reload(), s.say("Stopped: "+f.target+" is as it was."))
		}
		return tea.Batch(s.planned(msg), s.reload())
	}
	if msg.change.Empty() && len(msg.change.Repo) == 0 {
		s.outdate()
		text := "Copied " + count(end.copied, "file") + " into " + f.target + "."
		if end.copied == 0 {
			text = "Nothing to copy: " + f.target + " has these files."
		}
		text = strings.Join(append([]string{text}, msg.change.Notes...), "\n")
		return tea.Batch(f.finish(), s.reload(), s.say(text))
	}
	return s.planned(msg)
}
