package ui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/repo"
	"andre/internal/ui/kit"
)

// profilesBackend is what the Profiles tab needs on top of the rest of Backend.
type profilesBackend interface {
	CheckProfile(s *app.Snapshot, e app.ProfileEdit) ([]repo.Entry, error)
	SaveProfile(s *app.Snapshot, old string, e app.ProfileEdit) error
	DeleteProfile(s *app.Snapshot, name string) error
	UnstowProfile(s *app.Snapshot) (*app.Change, error)
}

const (
	profileListPanel   = "panel:profiles-list"
	profileDetailPanel = "panel:profiles-detail"
	profileHerePanel   = "panel:profiles-here"

	profileRowID     = "profiles:row/"
	profileIncludeID = "profiles:include/"
	profilePackageID = "profiles:package/"
)

// profilesTab lists the profiles and edits the selected one. An edit stays here until it is saved.
type profilesTab struct {
	s     *shell
	names []string // one per row of the list

	base app.ProfileEdit // the selected profile as andre.yml has it
	edit app.ProfileEdit // the same with the changes of the user

	changed bool // andre.yml got another version of it while it was edited
	gone    bool // it left andre.yml while it was edited

	inherited map[string]string // package to the profile that brings it in
	circles   map[string]string // include that cannot be, to the way it goes round
	missing   []string          // packages it leads to that are not in the repo

	checkSeq int
	err      error             // of the last check
	clashes  map[string]string // package to what it clashes with, in words

	running bool // a write to andre.yml
	stale   bool // it is written, and the snapshot is older
	queue   []func() tea.Cmd
	want    string // select this profile when it is there
	told    string // saved: say what it means here with the next snapshot

	list, rows picker
	here       []string // the lines of the third column, which has no selection
	hereAt     int      // the first of them on screen
	inDetail   bool
	narrow     bool
}

// profileSavedMsg is the end of a write to andre.yml.
type profileSavedMsg struct {
	what string // "save", "new", "rename" or "delete"
	old  string
	edit app.ProfileEdit
	then func() tea.Cmd
	err  error
}

type profileCheckedMsg struct {
	seq     int
	err     error
	clashes map[string]string
}

// quit ends the program, unless there is something to ask first.
func (s *shell) quit() tea.Cmd { return s.leave(func() tea.Cmd { return tea.Quit }) }

func newProfilesTab(s *shell) *profilesTab { return &profilesTab{s: s} }

func (p *profilesTab) title() string { return "Profiles" }

// Leaving a screen with unsaved work.

// holder is a tab that can have work that is not saved.
type holder interface {
	// holds keeps then for after the answer of the user; false: nothing to ask.
	holds(then func() tea.Cmd) bool
}

// leave does then, but asks first when the tab has unsaved work.
func (s *shell) leave(then func() tea.Cmd) tea.Cmd {
	if h, ok := s.tabs[s.tab].(holder); ok && h.holds(then) {
		return nil
	}
	return then()
}

func (p *profilesTab) unsaved() bool { return p.dirty() }

func (p *profilesTab) holds(then func() tea.Cmd) bool {
	if p.running {
		p.queue = append(p.queue, then)
		return true
	}
	if !p.dirty() {
		return false
	}
	p.s.useTheme(p.s.theme) // the theme dialog may have been open, showing another one
	p.s.dlg = p.askUnsaved(then)
	return true
}

// fresh does f with a snapshot that has the last write.
func (p *profilesTab) fresh(f func() tea.Cmd) tea.Cmd {
	if p.running || p.stale {
		p.queue = append(p.queue, f)
		return nil
	}
	return f()
}

// The profile being edited.

func sameNames(a, b []string) bool {
	in := func(all []string) func(string) bool {
		return func(n string) bool { return !slices.Contains(all, n) }
	}
	return !slices.ContainsFunc(a, in(b)) && !slices.ContainsFunc(b, in(a))
}

func sameProfile(a, b app.ProfileEdit) bool {
	return sameNames(a.Includes, b.Includes) && sameNames(a.Packages, b.Packages)
}

func copyProfile(e app.ProfileEdit) app.ProfileEdit {
	return app.ProfileEdit{Name: e.Name, Includes: slices.Clone(e.Includes), Packages: slices.Clone(e.Packages)}
}

func editOf(x app.Profile) app.ProfileEdit {
	return copyProfile(app.ProfileEdit{Name: x.Name, Includes: x.Includes, Packages: x.Packages})
}

func (p *profilesTab) dirty() bool { return p.gone || !sameProfile(p.base, p.edit) }

func (p *profilesTab) find(name string) (app.Profile, bool) {
	if p.s.snap != nil {
		for _, x := range p.s.snap.Profiles {
			if x.Name == name {
				return x, true
			}
		}
	}
	return app.Profile{}, false
}

func (p *profilesTab) active() bool {
	return p.edit.Name != "" && p.s.snap.Config.Profile == p.edit.Name
}

// sync takes a new snapshot. An edit survives it.
func (p *profilesTab) sync() tea.Cmd {
	snap := p.s.snap
	kept := p.dirty()
	if kept {
		now, ok := p.find(p.edit.Name)
		disk := editOf(now)
		switch {
		case !ok:
			p.gone, p.changed = true, false
			p.base = app.ProfileEdit{Name: p.edit.Name}
		case sameProfile(disk, p.edit):
			kept = false
		default:
			p.changed = p.changed || !p.gone && !sameProfile(disk, p.base)
			p.base, p.gone = disk, false
		}
	}
	p.names = nil
	for _, x := range snap.Profiles {
		p.names = append(p.names, x.Name)
	}
	switch {
	case kept:
		if p.gone {
			p.names = append(p.names, p.edit.Name)
		}
		p.list.key = profileRowID + p.edit.Name
	case p.want != "" && slices.Contains(p.names, p.want):
		p.list.key = profileRowID + p.want
	case p.list.key == "":
		p.list.key = profileRowID + snap.Config.Profile
	}
	p.want = ""
	keys := make([]string, len(p.names))
	for i, n := range p.names {
		keys[i] = profileRowID + n
	}
	p.list.set(keys)
	if kept {
		return p.refresh()
	}
	return p.load()
}

// load takes the selected profile as andre.yml has it.
func (p *profilesTab) load() tea.Cmd {
	name := ""
	if p.list.key != "" {
		name = p.names[p.list.Cursor]
	}
	x, _ := p.find(name)
	if name != p.edit.Name {
		p.rows.key, p.rows.Cursor, p.rows.Offset = "", 0, 0
		p.hereAt = 0
		p.clashes = nil
	}
	p.base, p.edit = editOf(x), editOf(x)
	p.changed, p.gone = false, false
	p.err = x.Err
	if p.err == nil {
		p.err = x.Clash
	}
	return p.refresh()
}

// refresh works out everything that follows from the edit, and checks it.
func (p *profilesTab) refresh() tea.Cmd {
	p.inherited, p.circles, p.missing = map[string]string{}, map[string]string{}, nil
	for _, inc := range p.edit.Includes {
		x, _ := p.find(inc)
		for _, e := range x.Entries {
			if _, ok := p.inherited[e.Package]; !ok {
				p.inherited[e.Package] = e.From
			}
		}
	}
	for _, x := range p.s.snap.Profiles {
		if way := p.way(x.Name, p.edit.Name); x.Name != p.edit.Name && len(way) > 0 {
			p.circles[x.Name] = strings.Join(way, " → ")
		}
	}
	for _, name := range p.leadsTo() {
		if !slices.Contains(p.s.snap.Repo.Packages, name) {
			p.missing = append(p.missing, name)
		}
	}
	p.fillRows()
	p.fillHere()
	return p.check()
}

// way is how one profile includes another, step by step; nil when it does not.
func (p *profilesTab) way(from, to string) []string {
	seen := map[string]bool{}
	var walk func(name string) []string
	walk = func(name string) []string {
		if name == to {
			return []string{name}
		}
		if seen[name] {
			return nil
		}
		seen[name] = true
		x, _ := p.find(name)
		for _, inc := range x.Includes {
			if rest := walk(inc); rest != nil {
				return append([]string{name}, rest...)
			}
		}
		return nil
	}
	return walk(from)
}

// leadsTo lists every package of the edit: its own, then the inherited ones by name.
func (p *profilesTab) leadsTo() []string {
	out := slices.Clone(p.edit.Packages)
	var more []string
	for name := range p.inherited {
		if !slices.Contains(out, name) {
			more = append(more, name)
		}
	}
	slices.Sort(more)
	return append(out, more...)
}

func (p *profilesTab) check() tea.Cmd {
	p.checkSeq++
	if p.edit.Name == "" {
		return nil
	}
	seq, snap, e, in := p.checkSeq, p.s.snap, copyProfile(p.edit), p.leadsTo()
	return func() tea.Msg {
		_, err := p.s.be.CheckProfile(snap, e)
		return profileCheckedMsg{seq, err, clashesWith(snap, in)}
	}
}

// clashesWith says for each package of the repo which one of in has a file at the same place. It
// only explains: whether a profile may be saved is up to CheckProfile.
func clashesWith(snap *app.Snapshot, in []string) map[string]string {
	files, folders := map[string][]string{}, map[string][]string{}
	add := func(to map[string][]string, rel, pkg string) {
		if has := to[rel]; len(has) == 0 || has[len(has)-1] != pkg {
			to[rel] = append(has, pkg)
		}
	}
	parents := func(rel string, do func(string)) {
		for i, c := range rel {
			if c == '/' {
				do(rel[:i])
			}
		}
	}
	for _, x := range snap.Packages {
		if !slices.Contains(in, x.Name) {
			continue
		}
		for _, f := range x.Files {
			add(files, f.Rel, x.Name)
			parents(f.Rel, func(dir string) { add(folders, dir, x.Name) })
		}
	}
	out := map[string]string{}
	for _, x := range snap.Packages {
		note := func(others []string, why string) {
			for _, o := range others {
				if o != x.Name && out[x.Name] == "" {
					out[x.Name] = "clashes with " + o + ": " + why
				}
			}
		}
		for _, f := range x.Files {
			note(files[f.Rel], "same file")
			note(folders[f.Rel], "a file where it has a folder")
			parents(f.Rel, func(dir string) { note(files[dir], "a folder where it has a file") })
		}
	}
	return out
}

func (p *profilesTab) fillRows() {
	keys := []string{""} // INCLUDES
	add := func(id string, lists ...[]string) {
		var seen []string
		for _, names := range lists {
			for _, n := range names {
				if !slices.Contains(seen, n) && (id != profileIncludeID || n != p.edit.Name || slices.Contains(p.base.Includes, n)) {
					seen = append(seen, n)
					keys = append(keys, id+n)
				}
			}
		}
		if len(seen) == 0 {
			keys = append(keys, "") // says that there are none
		}
	}
	var all []string
	for _, x := range p.s.snap.Profiles {
		all = append(all, x.Name)
	}
	add(profileIncludeID, all, p.base.Includes, p.edit.Includes)
	keys = append(keys, "", "") // PACKAGES
	add(profilePackageID, p.s.snap.Repo.Packages, p.base.Packages, p.edit.Packages, p.missing)
	p.rows.set(keys)
}

// changesHere sorts the packages by what using the edit here would do. The extras stay.
func (p *profilesTab) changesHere() (come, leave, stay []app.Package) {
	in := append(p.leadsTo(), p.s.snap.Config.Extras...)
	for _, x := range p.s.snap.Packages {
		switch wanted := slices.Contains(in, x.Name); {
		case wanted && x.State == link.Linked:
			stay = append(stay, x)
		case wanted:
			come = append(come, x)
		case x.Linked > 0:
			leave = append(leave, x)
		}
	}
	return come, leave, stay
}

// takesOver is the package whose links are all that is in the way of x: no conflict for a plan,
// which replaces them.
func (p *profilesTab) takesOver(x app.Package) string {
	old := ""
	for _, f := range x.Files {
		if f.State != link.Conflict {
			continue
		}
		owner := ""
		for _, y := range p.s.snap.Packages {
			if y.Name != x.Name && slices.ContainsFunc(y.Files, func(g link.File) bool { return g.Target == f.Target && g.State == link.Linked }) {
				owner = y.Name
			}
		}
		if owner == "" {
			return ""
		}
		old = owner
	}
	return old
}

func (p *profilesTab) from(name string) string {
	switch {
	case slices.Contains(p.edit.Packages, name):
		return p.edit.Name
	case p.inherited[name] != "":
		return p.inherited[name]
	}
	return app.Extra
}

func (p *profilesTab) fillHere() {
	t := p.s.t
	p.here = nil
	group := func(title string, all []app.Package, note func(app.Package) string) {
		if len(all) == 0 {
			return
		}
		if len(p.here) > 0 {
			p.here = append(p.here, "")
		}
		p.here = append(p.here, kit.Bold(t.Title).Render(fmt.Sprintf("%s %d", title, len(all))))
		names := make([]string, len(all))
		for i, x := range all {
			names[i] = plain(x.Name)
		}
		w := widest(24, names)
		for i, x := range all {
			icon, _, tone := p.s.mark(x)
			if p.takesOver(x) != "" {
				icon, tone = p.s.icons.Missing, t.Waiting
			}
			p.here = append(p.here, kit.Fg(tone).Render(icon)+" "+
				pad(ansi.Truncate(names[i], w, "…"), w)+"  "+kit.Fg(t.Soft).Render(plain(note(x))))
		}
	}
	come, leave, stay := p.changesHere()
	group("LINKS", come, func(x app.Package) string {
		if old := p.takesOver(x); old != "" {
			return p.from(x.Name) + ", takes the place of " + old
		}
		if _, word, _ := p.s.mark(x); word != "not linked" {
			return p.from(x.Name) + ", now " + word
		}
		return p.from(x.Name)
	})
	group("UNLINKS", leave, func(x app.Package) string { return count(x.Linked, "link") + " to remove" })
	group("STAYS", stay, func(x app.Package) string { return p.from(x.Name) })
}

// Actions.

// arrange puts names in the order that base has them, new ones last.
func arrange(names, base []string) []string {
	var out []string
	for _, n := range base {
		if slices.Contains(names, n) {
			out = append(out, n)
		}
	}
	for _, n := range names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// toggle marks or unmarks the selected include or package.
func (p *profilesTab) toggle() tea.Cmd {
	list, base := &p.edit.Packages, p.base.Packages
	name, isPackage := strings.CutPrefix(p.rows.key, profilePackageID)
	if !isPackage {
		var ok bool
		if name, ok = strings.CutPrefix(p.rows.key, profileIncludeID); !ok {
			return p.s.say("There is nothing to mark yet.")
		}
		list, base = &p.edit.Includes, p.base.Includes
	}
	if i := slices.Index(*list, name); i >= 0 {
		*list = slices.Delete(slices.Clone(*list), i, i+1)
		return p.refresh()
	}
	if from := p.inherited[name]; isPackage && from != "" {
		return p.s.say(fmt.Sprintf("%s comes from %s: take it out there, or take out the include.", name, from))
	}
	if way := p.circles[name]; !isPackage && way != "" {
		return p.s.say(fmt.Sprintf("%s cannot be included, it would go in a circle: %s.", name, way))
	}
	*list = arrange(append(slices.Clone(*list), name), base)
	return p.refresh()
}

func (p *profilesTab) drop() tea.Cmd {
	if !p.gone {
		return p.load()
	}
	p.base, p.edit, p.gone = app.ProfileEdit{}, app.ProfileEdit{}, false
	return p.sync()
}

// cannotSave is why w does nothing now; empty when it saves.
func (p *profilesTab) cannotSave() string {
	switch {
	case !p.dirty():
		return "Nothing to save."
	case p.err != nil:
		return "This cannot be saved yet: " + p.err.Error()
	}
	return ""
}

func (p *profilesTab) save(then func() tea.Cmd) tea.Cmd {
	return p.fresh(func() tea.Cmd {
		if why := p.cannotSave(); why != "" {
			return p.s.say(why)
		}
		old := p.edit.Name
		if p.gone {
			old = ""
		}
		return p.write(profileSavedMsg{what: "save", old: old, edit: copyProfile(p.edit), then: then})
	})
}

// write changes andre.yml. Quitting waits for it.
func (p *profilesTab) write(msg profileSavedMsg) tea.Cmd {
	s, snap := p.s, p.s.snap
	p.running = true
	return func() tea.Msg {
		ran := s.work.do(func() {
			if msg.what == "delete" {
				msg.err = s.be.DeleteProfile(snap, msg.old)
			} else {
				msg.err = s.be.SaveProfile(snap, msg.old, msg.edit)
			}
		})
		if !ran {
			return nil
		}
		return msg
	}
}

func (p *profilesTab) saved(msg profileSavedMsg) tea.Cmd {
	s := p.s
	p.running, p.stale = false, true
	s.outdate()
	again := s.reload()
	dlg, asking := s.dlg.(*profileName)
	if msg.err != nil {
		p.queue = nil
		if errors.Is(msg.err, repo.ErrChanged) {
			msg.err = errors.New("andre.yml changed on disk just now, and nothing was saved. It is read again: look at it, then save again")
		}
		if asking {
			dlg.busy, dlg.err = false, msg.err
			return again
		}
		return tea.Batch(again, s.fail(msg.err))
	}
	if asking {
		s.dlg = nil
	}
	var said tea.Cmd
	name := msg.edit.Name
	switch msg.what {
	case "save":
		p.base, p.gone, p.changed = copyProfile(msg.edit), false, false
		p.told = name
		if msg.then != nil {
			p.told = ""
			said = s.say("Saved " + name + ".")
		}
	case "new":
		p.want, p.inDetail = name, true
		said = s.say("Made " + name + ". Mark what it should have, then save.")
	case "rename":
		p.base.Name, p.edit.Name, p.want = name, name, name
		said = s.say("Renamed " + msg.old + " to " + name + ".")
	case "delete":
		p.edit, p.gone = copyProfile(p.base), false
		said = s.say("Deleted " + msg.old + ". Its packages stay in the repo.")
	}
	cmds := []tea.Cmd{again, said}
	if msg.then != nil {
		cmds = append(cmds, msg.then())
	}
	return tea.Batch(cmds...)
}

// savedWords says what a saved profile means for this machine.
func (p *profilesTab) savedWords(name string) string {
	active := p.s.snap.Config.Profile
	if active == "" || p.way(active, name) == nil {
		return "Saved " + name + "."
	}
	add, remove := 0, 0
	for _, x := range p.s.snap.Packages {
		if x.Here != "" && x.State != link.Linked {
			add++
		} else if x.Here == "" && x.Linked > 0 {
			remove++
		}
	}
	var parts []string
	if add > 0 {
		parts = append(parts, count(add, "package")+" to link")
	}
	if remove > 0 {
		parts = append(parts, count(remove, "package")+" to unlink")
	}
	if len(parts) == 0 {
		return "Saved. Nothing changes on this machine."
	}
	text := "Saved. " + strings.Join(parts, ", ") + " here"
	switch {
	case active != name:
		return text + ": Stow all on Machine does it."
	case remove > 0:
		return text + ": s does it."
	case add == 1:
		return text + ": s stows it."
	}
	return text + ": s stows them."
}

// useAction is what s does: for the active profile the same as on Machine.
func (p *profilesTab) useAction() action {
	switch {
	case !p.active():
		return actUseHere
	case p.s.snap.InSync:
		return actStowAll.as(kit.Neutral)
	}
	return actStowAll
}

// cannotUse is why s does nothing now. Packages that are not in the repo are skipped, unless all are.
func (p *profilesTab) cannotUse() string {
	switch {
	case p.err != nil:
		return p.err.Error()
	case len(p.missing) > 0 && len(p.missing) == len(p.leadsTo()):
		return "none of the packages of " + p.edit.Name + " are in the repo: take them out, or bring their folders back"
	}
	return ""
}

func (p *profilesTab) use() tea.Cmd {
	if why := p.cannotUse(); why != "" {
		return p.s.say(p.edit.Name + " cannot be used yet: " + why)
	}
	name := p.edit.Name
	plan := func() tea.Cmd {
		return p.fresh(func() tea.Cmd {
			if p.s.current() != screen(p) {
				return nil // the user went on to something else
			}
			return p.s.plan(func(s *app.Snapshot) (*app.Change, error) { return p.s.be.Use(s, name) })
		})
	}
	if p.holds(plan) {
		return nil
	}
	return plan()
}

func (p *profilesTab) askNew() tea.Cmd {
	return p.s.leave(func() tea.Cmd {
		return p.fresh(func() tea.Cmd {
			p.s.dlg = newProfileName(p, "")
			return nil
		})
	})
}

func (p *profilesTab) askRename() tea.Cmd {
	return p.s.leave(func() tea.Cmd {
		return p.fresh(func() tea.Cmd {
			if p.edit.Name != "" {
				p.s.dlg = newProfileName(p, p.edit.Name)
			}
			return nil
		})
	})
}

func (p *profilesTab) askDelete() tea.Cmd {
	return p.fresh(func() tea.Cmd {
		x, ok := p.find(p.edit.Name)
		if !ok {
			return nil
		}
		d := &choice{s: p.s, title: "DELETE " + upper(plain(x.Name)), danger: true, options: []option{{"esc", actClose, nil}}}
		switch {
		case x.Active:
			d.lines = []string{plain(x.Name) + " is the active profile of this machine.", "", "Use another profile or unstow it first."}
		case len(x.Users) > 0:
			d.lines = []string{plain(x.Name + " is included by " + strings.Join(x.Users, ", ") + "."), "", "Take it out there first."}
		default:
			d.lines = []string{"This takes the profile " + plain(x.Name) + " out of andre.yml. Its packages stay in the repo, and no link changes here.",
				"", "Another machine that uses it must choose another profile."}
			if p.dirty() {
				d.lines = append(d.lines, "", "Your unsaved changes to it go too.")
			}
			d.options = []option{
				{"d", actDelete, // not D: holding that key down must not say yes
					func() tea.Cmd { return p.write(profileSavedMsg{what: "delete", old: x.Name}) }},
				{"esc", actCancel, nil},
			}
			d.at = 1
		}
		p.s.dlg = d
		return nil
	})
}

// Keys and the mouse.

func (p *profilesTab) keys() []bind {
	out := []bind{{key: "↑↓", send: "down", label: "move", about: "move; also j and k, pgup and pgdn, g and G"}}
	if p.edit.Name == "" {
		return append(out, bind{key: "n", label: "new", about: "make a profile", always: true})
	}
	switch {
	case p.inDetail && p.narrow:
		out = append(out, bind{key: "esc", label: "back", about: "back to the list", always: true})
	case p.narrow:
		out = append(out, bind{key: "enter", label: "open", about: "open the selected profile", always: true})
	default:
		out = append(out, bind{key: "tab", label: "panel", about: "between the list and the profile"})
	}
	if p.inDetail {
		out = append(out, bind{key: "space", send: " ", label: "mark", about: "put the selected one in the profile, or take it out; enter does too"})
	}
	return append(out,
		bind{key: "w", label: "save", about: "save the profile in andre.yml; no link changes"},
		bind{key: "z", label: "drop changes", about: "drop the changes that are not saved"},
		bind{key: "s", label: strings.ToLower(p.useAction().word), about: "bring this machine in line with this profile: opens the review"},
		bind{key: "u", label: "unstow", about: "stop using the active profile: opens the review"},
		bind{key: "n", label: "new", about: "make a profile"},
		bind{key: "R", label: "rename", about: "give the profile another name"},
		bind{key: "D", label: "delete", about: "take the profile out of andre.yml"},
	)
}

func (p *profilesTab) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case snapMsg:
		cmds := []tea.Cmd{p.sync()}
		if p.running {
			return cmds[0], true
		}
		p.stale = false
		if p.told != "" {
			cmds = append(cmds, p.s.say(p.savedWords(p.told)))
			p.told = ""
		}
		queue := p.queue
		p.queue = nil
		for _, do := range queue {
			cmds = append(cmds, do())
		}
		return tea.Batch(cmds...), true
	case profileCheckedMsg:
		if msg.seq == p.checkSeq {
			p.err, p.clashes = msg.err, msg.clashes
		}
	case profileSavedMsg:
		return p.saved(msg), true
	case tea.KeyPressMsg:
		return p.onKey(msg.String())
	case clickMsg:
		return p.onClick(msg)
	case wheelMsg:
		return p.onWheel(msg), true
	default:
		return nil, false
	}
	return nil, true
}

func (p *profilesTab) onKey(key string) (tea.Cmd, bool) {
	if p.edit.Name == "" {
		switch key {
		case "n":
			return p.askNew(), true
		case "w", "z", "s", "u", "R", "D", "space", "enter":
			return p.s.say("There is no profile yet: n makes one."), true
		}
		return nil, false
	}
	switch key {
	case "tab", "shift+tab":
		p.inDetail = !p.inDetail
	case "enter", "space":
		if p.inDetail {
			return p.toggle(), true
		}
		p.inDetail = true
	case "esc":
		if !p.inDetail {
			return nil, false
		}
		p.inDetail = false
	case "w":
		return p.save(nil), true
	case "z":
		if !p.dirty() {
			return p.s.say("There are no changes to drop."), true
		}
		return p.fresh(p.drop), true
	case "s":
		return p.use(), true
	case "u":
		if !p.active() {
			return p.s.say(p.edit.Name + " is not used on this machine: there is nothing to unstow."), true
		}
		return p.fresh(func() tea.Cmd { return p.s.plan(p.s.be.UnstowProfile) }), true
	case "n":
		return p.askNew(), true
	case "R", "D":
		if p.gone {
			return p.s.say(p.edit.Name + " is no longer in andre.yml: w saves it again, z drops it."), true
		}
		if key == "R" {
			return p.askRename(), true
		}
		return p.askDelete(), true
	default:
		if p.inDetail {
			return nil, p.rows.nav(key)
		}
		next := p.list
		if !next.nav(key) {
			return nil, false
		}
		return p.choose(next.key), true
	}
	return nil, true
}

// choose selects another profile, after a question when this one has unsaved changes.
func (p *profilesTab) choose(key string) tea.Cmd {
	if key == p.list.key {
		return nil
	}
	return p.s.leave(func() tea.Cmd {
		if !p.list.pick(key) {
			return nil
		}
		return p.load()
	})
}

func (p *profilesTab) onClick(msg clickMsg) (tea.Cmd, bool) {
	switch {
	case msg.id == profileListPanel:
		p.inDetail = false
	case msg.id == profileDetailPanel:
		p.inDetail = p.edit.Name != ""
	case strings.HasPrefix(msg.id, profileRowID):
		p.inDetail = msg.again
		return p.choose(msg.id), true
	case p.rows.pick(msg.id):
		p.inDetail = true
		if msg.again {
			return p.toggle(), true
		}
	default:
		return nil, false
	}
	return nil, true
}

func (p *profilesTab) onWheel(msg wheelMsg) tea.Cmd {
	switch msg.panel {
	case profileListPanel:
		was := p.list.key
		p.list.scroll(msg.lines)
		if p.list.key == was {
			break
		}
		if p.running || p.dirty() { // scrolling is no reason for a question: the edited one stays on screen
			p.list.pick(was)
			break
		}
		return p.load()
	case profileDetailPanel:
		p.rows.scroll(msg.lines)
	case profileHerePanel:
		p.hereAt += msg.lines // kept in range when it is drawn
	}
	return nil
}

// Drawing.

func (p *profilesTab) draw(w, h int) kit.Block {
	p.narrow = w < narrowW
	whole := kit.Rect{W: w, H: h}
	var panels []kit.Panel
	switch {
	case p.narrow && p.inDetail && p.edit.Name != "":
		panels = append(panels, p.detailPanel(whole))
	case p.narrow:
		panels = append(panels, p.listPanel(whole))
	case w >= thirdW && p.edit.Name != "":
		list := p.listWidth(w, w/4, w/3)
		cols := append([]int{list}, kit.Split(w-list, 5, 4)...)
		panels = append(panels,
			p.listPanel(kit.Rect{W: cols[0], H: h}),
			p.detailPanel(kit.Rect{X: cols[0], W: cols[1], H: h}),
			p.usingPanel(kit.Rect{X: cols[0] + cols[1], W: cols[2], H: h}))
	default:
		list := p.listWidth(w, w/3, w/2)
		cols := []int{list, w - list}
		panels = append(panels,
			p.listPanel(kit.Rect{W: cols[0], H: h}),
			p.detailPanel(kit.Rect{X: cols[0], W: cols[1], H: h}))
	}
	return kit.Grid(p.s.t, w, h, panels)
}

// listWidth is what the longest name needs beside its marks, from least to most cells.
func (p *profilesTab) listWidth(w, least, most int) int {
	names := make([]string, len(p.names))
	for i, n := range p.names {
		names[i] = plain(n)
	}
	return min(max(least, widest(w, names)+18), most) // the border, two marks and the number
}

func (p *profilesTab) listPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	out := kit.Panel{Rect: r, ID: profileListPanel, Title: fmt.Sprintf("PROFILES %d", len(p.names)), Focused: !p.inDetail || p.edit.Name == ""}
	foot := kit.Buttons(t, w, []kit.Button{p.s.button("n", actNew, false)})
	if h >= 10 {
		foot = kit.Below(kit.Text(w, ""), foot)
	}
	room := max(1, h-len(foot.Lines))
	if len(p.names) == 0 {
		text := "No profiles yet."
		if p.narrow {
			text += " A profile is a list of packages, for one machine or for several. New makes the first one."
		}
		out.Body = kit.Below(kit.Text(w, kit.Fg(t.Soft).Render(text)).Window(0, w, room), foot)
		return out
	}
	names := make([]string, len(p.names))
	for i, n := range p.names {
		names[i] = plain(n)
	}
	// The names go first: without room for a word there is a mark. 9 is for the rest of the row.
	nameW := widest(max(8, w-14), names)
	active, unsaved := "active", "unsaved"
	if nameW+len("  active  unsaved")+9 > w {
		unsaved = p.s.icons.Edit
	}
	if nameW+len("  active  ")+1+9 > w {
		active = p.s.icons.Linked
	}
	rows := p.list.view(p.s, w, room, out.Focused, func(i int, _ bool) kit.Row {
		x, _ := p.find(p.names[i])
		n, err, edited := len(x.Entries), broken(x), false
		if p.names[i] == p.edit.Name {
			n, err, edited = len(p.leadsTo()), p.err, p.dirty()
			if err == nil && len(p.missing) > 0 {
				err = errors.New("not in the repo")
			}
		} else if err == nil && len(missingOf(x.Entries)) > 0 {
			err = errors.New("not in the repo")
		}
		row := kit.Row{ID: p.list.keys[i], Left: pad(ansi.Truncate(names[i], nameW, "…"), nameW)}
		if x.Active {
			row.Left += "  " + kit.Fg(t.OK).Render(active)
		}
		if edited {
			row.Left += "  " + kit.Fg(t.Waiting).Render(unsaved)
		}
		row.Right = kit.Fg(t.Soft).Render(fmt.Sprint(n))
		if err != nil {
			row.Right = kit.Fg(t.Danger).Render(p.s.icons.Warn) + " " + row.Right
		}
		return row
	})
	out.Body = kit.Below(rows, foot)
	return out
}

func (p *profilesTab) detailPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	if p.edit.Name == "" {
		return kit.Panel{Rect: r, ID: profileDetailPanel, Title: "NO PROFILE", Body: kit.Text(w,
			"A profile is a list of packages, for one machine or for several.", "",
			kit.Fg(t.Soft).Render("Press n to make the first one. Nothing is linked before you have seen the plan."))}
	}
	out := kit.Panel{Rect: r, ID: profileDetailPanel, Title: plain(p.edit.Name), Focused: p.inDetail}
	if p.dirty() {
		out.Title += " · unsaved"
	}
	state := kit.Fg(t.Soft).Render("not used on this machine")
	if p.active() {
		state = kit.Fg(t.OK).Render("active on this machine")
	}
	if x, _ := p.find(p.edit.Name); len(x.Users) > 0 {
		state += kit.Fg(t.Soft).Render(" · included by " + plain(strings.Join(x.Users, ", ")))
	}
	head := kit.Text(w, ansi.Truncate(state, w, "…"))
	foot := kit.Buttons(t, w, p.buttons())
	about := kit.Text(w, p.about()...)
	about = about.Window(0, w, min(len(about.Lines), max(1, h/4)))
	if h >= 14 {
		head = kit.Below(head, kit.Text(w, ""))
		about = kit.Below(kit.Text(w, ""), about, kit.Text(w, ""))
	}
	foot = foot.Window(0, w, min(len(foot.Lines), max(1, h/3)))
	foot = kit.Below(about, foot)
	rows := p.rows.view(p.s, w, max(1, h-len(head.Lines)-len(foot.Lines)), p.inDetail, p.row(w))
	out.Body = kit.Below(head, rows, foot)
	return out
}

// about says how the edit stands and why a button is off, the worst first.
func (p *profilesTab) about() []string {
	t := p.s.t
	var out []string
	add := func(style func(...string) string, text string) { out = append(out, style(plain(text))) }
	if p.err != nil {
		add(kit.Fg(t.Danger).Render, p.err.Error())
	} else if p.cannotUse() != "" {
		add(kit.Fg(t.Danger).Render, "It cannot be used: "+p.cannotUse()+".")
	} else if len(p.missing) > 0 {
		add(kit.Fg(t.Warn).Render, "Not in the repo, so skipped: "+strings.Join(p.missing, ", ")+". Take it out, or bring its folder back.")
	}
	switch {
	case p.gone:
		add(kit.Fg(t.Warn).Render, p.edit.Name+" is no longer in andre.yml. Save puts it back, Drop changes lets it go.")
	case p.changed:
		add(kit.Fg(t.Warn).Render, "andre.yml changed on disk, and this profile with it. Drop changes takes that version, Save keeps yours.")
	case p.dirty() && p.err == nil:
		add(kit.Fg(t.Waiting).Render, "Not saved yet. Saving changes no links.")
	case len(out) > 0:
	case p.active():
		add(kit.Fg(t.Dim).Render, "All saved.")
	default:
		add(kit.Fg(t.Dim).Render, "All saved. Unstow is for the active profile.")
	}
	return out
}

func (p *profilesTab) buttons() []kit.Button {
	return []kit.Button{
		p.s.button("w", actSave, p.cannotSave() != ""),
		p.s.button("z", actDropChanges, !p.dirty()),
		p.s.button("s", p.useAction(), p.cannotUse() != ""),
		p.s.button("u", actUnstow, !p.active()),
		p.s.button("R", actRename, p.gone),
		p.s.button("D", actDelete, p.gone),
	}
}

// row draws the rows of the editor, w cells wide.
func (p *profilesTab) row(w int) func(int, bool) kit.Row {
	t, icons := p.s.t, p.s.icons
	var names []string
	for _, k := range p.rows.keys {
		if k != "" {
			_, name, _ := strings.Cut(k, "/")
			names = append(names, plain(name))
		}
	}
	nameW := widest(max(10, w/2), names)
	first := slices.Index(p.rows.keys[1:], "") + 1 // the row after the includes
	if first == 1 {
		first = 2 // there are none, and that has a row
	}
	return func(i int, _ bool) kit.Row {
		key := p.rows.keys[i]
		if key == "" {
			switch i {
			case 0:
				return kit.Row{Left: kit.Bold(t.Title).Render("INCLUDES")}
			case first:
				return kit.Row{}
			case first + 1:
				return kit.Row{Left: kit.Bold(t.Title).Render(fmt.Sprintf("PACKAGES %d", len(p.leadsTo())))}
			case 1:
				return kit.Row{Left: kit.Fg(t.Dim).Render("  no other profile to include")}
			}
			return kit.Row{Left: kit.Fg(t.Dim).Render("  the repo has no packages yet")}
		}
		name, isPackage := strings.CutPrefix(key, profilePackageID)
		list, base := p.edit.Packages, p.base.Packages
		if !isPackage {
			name = strings.TrimPrefix(key, profileIncludeID)
			list, base = p.edit.Includes, p.base.Includes
		}
		marked := slices.Contains(list, name)
		icon, text, tone, noteTone := icons.Unmarked, t.Soft, t.Dim, t.Dim
		var notes []string
		if marked {
			icon, text, tone = icons.Marked, t.Text, t.Accent
		}
		if isPackage {
			from := p.inherited[name]
			switch {
			case from != "" && marked:
				notes = append(notes, "also from "+from)
			case from != "":
				icon, tone = icons.Inherited, t.Soft
				notes = append(notes, "from "+from)
			}
			used := marked || from != ""
			if used && slices.Contains(p.missing, name) {
				notes, noteTone = append(notes, "not in the repo"), t.Danger
			} else if why := p.clashes[name]; why != "" {
				notes = append(notes, why)
				if used {
					noteTone = t.Danger
				}
			}
		} else if _, ok := p.find(name); !ok {
			notes, noteTone = append(notes, "not in andre.yml: take it out"), t.Danger
		} else if way := p.circles[name]; way != "" {
			notes = append(notes, "would go in a circle: "+way)
			if marked {
				noteTone = t.Danger
			} else {
				text = t.Dim
			}
		}
		out := kit.Row{ID: key, Left: kit.Fg(tone).Render(icon) + " " +
			kit.Fg(text).Render(pad(ansi.Truncate(plain(name), nameW, "…"), nameW)) + "  " +
			kit.Fg(noteTone).Render(plain(strings.Join(notes, ", ")))}
		if was := slices.Contains(base, name); was != marked {
			out.Right = kit.Fg(t.Waiting).Render(map[bool]string{true: "added", false: "taken out"}[marked])
		}
		return out
	}
}

// usingPanel is the third column: what using the profile would change here.
func (p *profilesTab) usingPanel(r kit.Rect) kit.Panel {
	w, h := r.Inner()
	t := p.s.t
	out := kit.Panel{Rect: r, ID: profileHerePanel, Title: "IF YOU USE IT HERE"}
	if p.active() {
		out.Title = "IF YOU STOW IT HERE"
	}
	come, leave, _ := p.changesHere()
	text := kit.Fg(t.Soft).Render("The review shows each link before anything changes.")
	switch {
	case p.cannotUse() != "":
		text = kit.Fg(t.Danger).Render("It cannot be used before the error is fixed.")
	case len(come)+len(leave) == 0:
		text = kit.Fg(t.OK).Render(p.s.icons.Linked) + kit.Fg(t.Soft).Render(" All in place: no package comes or goes.")
	case p.dirty():
		text = kit.Fg(t.Soft).Render("With your unsaved changes.")
	}
	head := kit.Below(kit.Text(w, text), kit.Text(w, ""))
	page := max(1, h-len(head.Lines))
	p.hereAt = min(max(0, p.hereAt), max(0, len(p.here)-page))
	if len(p.here) > page {
		out.Note = fmt.Sprintf("%d-%d of %d", p.hereAt+1, p.hereAt+page, len(p.here))
	}
	out.Body = kit.Below(head, kit.Block{W: w, Lines: cutAll(w, p.here)}.Fit(w).Window(p.hereAt, w, page))
	return out
}
