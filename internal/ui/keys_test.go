package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/machine"
)

// spot is where the keys are looked at: a state of the world and the keys that lead there.
type spot struct {
	scenario string
	w, h     int
	keys     []string
	prepare  func(*fake, world.World)
}

func (p spot) String() string {
	return fmt.Sprintf("%s at %dx%d after %q", p.scenario, p.w, p.h, p.keys)
}

// open goes there. was is a rig that was used up: its world is good for another one when nothing
// was written in it, and otherwise a new one takes its folder.
func (p spot) open(t *testing.T, dir string, was *rig) *rig {
	t.Helper()
	if was != nil && p.prepare == nil && !slices.ContainsFunc(strings.Split(was.be.called(), "; "), writes) {
		return p.ready(rigIn(t, was.w, world.Workbench, p.w, p.h))
	}
	made, err := world.Build(dir, p.scenario)
	if err != nil {
		t.Fatal(err)
	}
	var prepare []func(*fake, world.World)
	if p.prepare != nil {
		prepare = append(prepare, p.prepare)
	}
	return p.ready(rigIn(t, made, world.Workbench, p.w, p.h, prepare...))
}

// writes says whether a call may write something.
func writes(call string) bool {
	name, _, _ := strings.Cut(call, " ")
	return !slices.Contains([]string{"", "use", "stowall", "stow", "unstow", "unstowprofile"}, name)
}

func (p spot) ready(r *rig) *rig {
	r.t.Helper()
	r.settle().press(p.keys...)
	r.m.msg.text = "" // or each key would change something: the message goes
	r.fire(calmTime)
	r.send(nil)
	return r
}

// state is all that a key can change. A load that shows nothing new is something too.
func (r *rig) state() string {
	return fmt.Sprint(r.m.screenBlock().String(), r.be.called(), r.be.loads(), r.quit)
}

// presses are the keys that an entry of the bar or the help stands for.
func (b bind) presses() []string {
	if b.key == "1-4" {
		return []string{"1", "2", "3", "4"}
	}
	arrows := map[rune]string{'↑': "up", '↓': "down", '←': "left", '→': "right"}
	var out []string
	for _, r := range b.key {
		if arrows[r] != "" {
			out = append(out, arrows[r])
		}
	}
	switch {
	case out != nil:
	case b.send != "":
		out = []string{b.send}
	default:
		out = strings.Fields(b.key)
	}
	return out
}

// deadKeys lists the entries of the bar, the help and the buttons that do nothing. One of a pair,
// such as up at the first row, may do nothing.
func deadKeys(t *testing.T, dir string, p spot, seen map[string]bool) (dead []string, live []string) {
	t.Helper()
	was := p.open(t, dir, nil)
	before, tab, loads := was.state(), was.m.tab, was.be.loads()
	if screen := was.m.screenBlock().String(); p.prepare == nil && seen[screen] {
		return nil, nil // another way to the same place
	} else {
		seen[screen] = true
	}
	// What the shell's own keys do is known: a screen that takes one must not offer it.
	means := map[string]func(r *rig) bool{
		"←→": func(r *rig) bool { return r.m.tab != tab || r.m.dlg != nil },
		"t":  func(r *rig) bool { _, ok := r.m.dlg.(*themes); return ok },
		"?":  func(r *rig) bool { _, ok := r.m.dlg.(*help); return ok },
		"r":  func(r *rig) bool { return r.be.loads() > loads },
		"q":  func(r *rig) bool { return r.quit || r.m.dlg != nil }, // or asks about what is not saved
	}
	own := map[string]bool{}
	for _, b := range was.m.globals() {
		own[b.key+" "+b.label] = true
	}
	works := func(r *rig, b bind) bool {
		if f := means[b.key]; f != nil && own[b.key+" "+b.label] && !f(r) {
			return false
		}
		return r.state() != before
	}
	ways := map[string]bind{}
	if was.m.dlg == nil {
		for _, b := range was.m.binds() {
			ways[b.key+" "+b.label] = b
		}
	}
	for _, hit := range was.m.screenBlock().Hits {
		if key, ok := strings.CutPrefix(hit.ID, "key:"); ok && key != "down" && key != "right" { // half of a pair
			ways["the button "+key] = bind{key: key, send: key}
		}
	}
	last := was
	for name, b := range ways {
		keys := b.presses()
		if !slices.ContainsFunc(keys, func(key string) bool { last = p.open(t, dir, last).press(key); return works(last, b) }) {
			dead = append(dead, name)
			continue
		}
		live = append(live, keys...)
	}
	slices.Sort(dead)
	slices.Sort(live)
	return dead, slices.Compact(live)
}

// TestEveryKeyDoesSomething: what the key bar, the help and the buttons offer is never dead. All
// tabs fall under it, and what one key opens from them.
func TestEveryKeyDoesSomething(t *testing.T) {
	var places []spot
	add := func(scenario string, w, h int, keys ...string) {
		places = append(places, spot{scenario: scenario, w: w, h: h, keys: keys})
	}
	for _, sc := range world.Scenarios {
		for _, size := range [][2]int{{120, 40}, {60, 20}} {
			for tab := range newRig(t, "synced", 80, 24).m.tabs {
				if sc.Name != "empty" {
					add(sc.Name, size[0], size[1], fmt.Sprint(tab+1))
				}
			}
			add(sc.Name, size[0], size[1])
		}
	}
	for _, keys := range [][]string{
		{"tab"}, {"enter"}, {"y"}, {"y", "e"}, {"s"}, {"s", "down"}, {"s", "end"}, {"s", "tab"}, {"s", "x", "enter"},
	} {
		add("conflict", 120, 40, keys...)
		add("conflict", 60, 20, keys...)
	}
	add("links", 60, 20, "enter")
	add("synced", 120, 40, "s") // nothing to change
	add("synced", 120, 40, "h")
	add("empty", 120, 40, "h", "tab")
	add("empty", 120, 40, "tab")
	add("empty", 120, 40, "down", "tab", "tab")
	places = append(places,
		spot{"links", 120, 40, nil, config(t, machine.Config{})},
		spot{"synced", 120, 40, nil, config(t, machine.Config{})},
		spot{"synced", 120, 40, nil, config(t, machine.Config{Profile: "gone"})},
		spot{"conflict", 120, 40, []string{"s"}, moreConflicts(t)},
		spot{"synced", 120, 40, nil, func(f *fake, _ world.World) { f.fail["load"] = errTest }},
	)
	groups := map[string][]spot{} // each on its own: there are many places
	for _, p := range places {
		name := p.scenario
		if len(p.keys) > 0 {
			name += " " + p.keys[0]
		}
		groups[name] = append(groups[name], p)
	}
	for name, places := range groups {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			keysOf(t, places)
		})
	}
}

func keysOf(t *testing.T, places []spot) {
	dir, seen := filepath.Join(t.TempDir(), "world"), map[string]bool{}
	check := func(p spot) (live []string) {
		dead, live := deadKeys(t, dir, p, seen)
		if len(dead) > 0 {
			t.Errorf("%s: these do nothing: %q\n%s", p, dead, p.open(t, dir, nil).text())
		}
		return live
	}
	for _, p := range places {
		live := check(p)
		if p.scenario != "conflict" || p.w != 120 || len(p.keys) != 1 || !strings.Contains("1234", p.keys[0]) {
			continue
		}
		for _, key := range live {
			if !strings.Contains("1234", key) && key != "q" && key != "ctrl+c" {
				check(spot{p.scenario, p.w, p.h, []string{p.keys[0], key}, nil})
			}
		}
	}
}

// TestKeysWhileAFieldHasTheFocus: letters go into the field, so the bar has another key for quit.
func TestKeysWhileAFieldHasTheFocus(t *testing.T) {
	r := newRig(t, "empty", 100, 30).settle().shows("t theme", "q quit").press("tab")
	r.shows("ctrl+c quit").hides("q quit", "t theme", "? help", "r reload")
	r.click("ctrl+c quit")
	if !r.quit {
		t.Error("the entry does not quit")
	}
	r = newRig(t, "synced", 120, 40, changed(t)).settle().press("y", "e").shows("ctrl+c quit").hides("q quit", "t theme")
	r.press("esc").shows("q quit", "t theme")
}

// TestKeysWhileSomethingRuns: a set up and a sync leave few keys.
func TestKeysWhileSomethingRuns(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	hold := func(name string) func(*fake, world.World) {
		return func(f *fake, w world.World) {
			if name == "sync" {
				changed(t)(f, w)
			}
			f.wait[name] = gate
		}
	}
	r := newRig(t, "empty", 100, 30, hold("init")).settle()
	r.send(press("enter"))
	r.shows("esc stop", "ctrl+c quit").hides("q quit", "t theme", "? help")
	r = newRig(t, "synced", 120, 40, hold("sync")).settle().press("y")
	r.fire(calmTime)
	r.send(press("enter"))
	r.fire(heldWait)
	r.until("the sync", r.m.syncing).shows("esc stop", "ctrl+c quit", "t theme", "? help").hides("q quit")
}

func TestTheHelpLeavesOutWhatTheScreenTakes(t *testing.T) {
	newRig(t, "conflict", 120, 40).settle().press("s", "?").shows("a tab by its number", "between the list and the diff").hides("the tab before or after")
	newRig(t, "synced", 120, 40).settle().press("s", "?").shows("quit").hides("the tab before or after", "a tab by its number")
	newRig(t, "synced", 120, 40).settle().hides("tab panel").press("?").shows("the tab before or after")
	newRig(t, "conflict", 120, 40).settle().shows("tab panel")
}
