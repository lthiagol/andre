package ui

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/app"
)

const fromRow = "files:from:"

// node is a file or folder of the source. The ones in a folder are read when it is opened.
type node struct {
	app.Entry
	id     string // of its row
	up     *node  // nil for the root
	kids   []*node
	open   bool
	loaded bool
	asked  int // the newest request for kids; an older answer counts for nothing
	err    error
}

func newNodes(up *node, entries []app.Entry) []*node {
	all := make([]node, len(entries))
	out := make([]*node, len(entries))
	for i, e := range entries {
		all[i] = node{Entry: e, id: fromRow + e.Path, up: up}
		out[i] = &all[i]
	}
	return out
}

// marking is how much of a file or folder is marked.
type marking int

const (
	unmarked marking = iota
	partly
	marked
)

type treeRow struct {
	n     *node
	depth int
	way   bool // it only shows as the way to what the filter found
}

// tree is the source: its open folders as rows, and the marks.
type tree struct {
	root *node
	rows []treeRow
	list picker

	// marks holds a yes or no by path. It counts for all that is under the path, down to the next one.
	marks map[string]bool
	part  map[string]bool // folders that hold a mark other than their own
	words string          // the filter, in lower case
	seen  *[2]int         // see unseen; nil when it must be counted again
}

func newTree(dir string) *tree {
	return &tree{root: &node{Entry: app.Entry{Path: dir, Dir: true}, open: true}, marks: map[string]bool{}}
}

// refresh makes the rows again. The selection stays on its file, or goes to the folder it was in.
func (t *tree) refresh() {
	t.rows, t.seen = t.rows[:0], nil
	t.add(t.root, 0, t.words == "")
	keys := make([]string, len(t.rows))
	for i, r := range t.rows {
		keys[i] = r.n.id
	}
	if was := t.list.key; was != "" && !slices.Contains(keys, was) {
		for p := filepath.Dir(strings.TrimPrefix(was, fromRow)); len(p) > len(t.root.Path); p = filepath.Dir(p) {
			if slices.Contains(keys, fromRow+p) {
				t.list.key = fromRow + p
				break
			}
		}
	}
	t.list.set(keys)
}

// add adds the rows under n and says whether there are any. A folder that the filter found shows
// all that is in it.
func (t *tree) add(n *node, depth int, all bool) bool {
	any := false
	for _, k := range n.kids {
		at := len(t.rows)
		found := all || strings.Contains(strings.ToLower(k.Name), t.words)
		t.rows = append(t.rows, treeRow{k, depth, !found})
		inside := k.open && t.add(k, depth+1, found)
		if !found && !inside {
			t.rows = t.rows[:at]
			continue
		}
		any = true
	}
	return any
}

// toFound selects the first row that the filter found.
func (t *tree) toFound() {
	if i := slices.IndexFunc(t.rows, func(r treeRow) bool { return !r.way }); i >= 0 {
		t.list.at(i)
	}
}

func (t *tree) selected() *node {
	if t.list.key == "" || t.list.Cursor >= len(t.rows) {
		return nil
	}
	return t.rows[t.list.Cursor].n
}

func (t *tree) find(path string) *node {
	n := t.root
	for n != nil && n.Path != path {
		i := slices.IndexFunc(n.kids, func(k *node) bool { return k.Path == path || within(k.Path, path) })
		if i < 0 {
			return nil
		}
		n = n.kids[i]
	}
	return n
}

// within says whether path is under dir.
func within(dir, path string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// fill puts a new listing in a folder; what was open in it stays open.
func (t *tree) fill(n *node, kids []*node) {
	old := make(map[string]*node, len(n.kids))
	for _, k := range n.kids {
		old[k.Name] = k
	}
	for _, k := range kids {
		if was := old[k.Name]; was != nil && was.Dir && k.Dir {
			k.kids, k.open, k.loaded, k.asked, k.err = was.kids, was.open, was.loaded, was.asked, was.err
			for _, x := range k.kids {
				x.up = k
			}
		}
	}
	n.kids, n.loaded, n.err = kids, true, nil
}

// openDirs are the folders on screen, the root first.
func (t *tree) openDirs() []*node {
	out := []*node{t.root}
	for i := 0; i < len(out); i++ {
		for _, k := range out[i].kids {
			if k.Dir && k.open {
				out = append(out, k)
			}
		}
	}
	return out
}

// Marks.

// counts is what the nearest mark at or above path says.
func (t *tree) counts(path string) bool {
	for ; len(path) >= len(t.root.Path); path = filepath.Dir(path) {
		if v, ok := t.marks[path]; ok {
			return v
		}
		if path == filepath.Dir(path) {
			break
		}
	}
	return false
}

func (t *tree) marking(path string) marking {
	switch {
	case t.part[path]:
		return partly
	case t.counts(path):
		return marked
	}
	return unmarked
}

// toggle marks all of n, or takes its marks away when all of it was marked.
func (t *tree) toggle(n *node) {
	yes := t.marking(n.Path) != marked
	t.put(n.Path, yes)
	// A folder whose rows are all marked one by one is marked itself.
	for up := n.up; up != nil && up != t.root && up.loaded; up = up.up {
		want := unmarked
		if yes {
			want = marked
		}
		if slices.ContainsFunc(up.kids, func(k *node) bool { return t.marking(k.Path) != want }) {
			break
		}
		t.put(up.Path, yes)
	}
}

// toggleFound is toggle for a folder that only shows as the way to what the filter found: that is
// all it marks.
func (t *tree) toggleFound(n *node) {
	i := slices.IndexFunc(t.rows, func(r treeRow) bool { return r.n == n })
	var found []*node
	all := true
	for skip, j := -1, i+1; j < len(t.rows) && t.rows[j].depth > t.rows[i].depth; j++ {
		r := t.rows[j]
		if skip >= 0 && r.depth > skip {
			continue // in a folder that was found itself
		}
		if skip = -1; !r.way {
			skip = r.depth
			found = append(found, r.n)
			all = all && t.marking(r.n.Path) == marked
		}
	}
	for _, k := range found {
		if all || t.marking(k.Path) != marked {
			t.toggle(k)
		}
	}
}

// unseen counts the marks, and those without a row on the screen.
func (t *tree) unseen() (marks, hidden int) {
	if len(t.marks) == 0 {
		return 0, 0
	}
	if t.seen == nil {
		rows := make(map[string]bool, len(t.rows))
		for _, r := range t.rows {
			rows[r.n.Path] = true
		}
		t.seen = &[2]int{}
		for _, path := range t.chosen() {
			t.seen[0]++
			if !rows[path] {
				t.seen[1]++
			}
		}
	}
	return t.seen[0], t.seen[1]
}

func (t *tree) put(path string, yes bool) {
	maps.DeleteFunc(t.marks, func(p string, _ bool) bool { return p == path || within(path, p) })
	if t.counts(path) != yes {
		t.marks[path] = yes
	}
	t.part, t.seen = map[string]bool{}, nil
	for p, v := range t.marks {
		for up := filepath.Dir(p); len(up) > len(t.root.Path); up = filepath.Dir(up) {
			if t.counts(up) != v {
				t.part[up] = true
			}
		}
	}
}

func (t *tree) clear() { t.marks, t.part, t.seen = map[string]bool{}, nil, nil }

// chosen lists what is marked, as few paths as possible: a folder that is marked whole is one.
func (t *tree) chosen() []string {
	out := map[string]bool{}
	var add func(path string)
	add = func(path string) {
		switch t.marking(path) {
		case marked:
			out[path] = true
		case partly:
			if n := t.find(path); n != nil {
				for _, k := range n.kids {
					add(k.Path)
				}
			}
		}
	}
	for path, yes := range t.marks {
		if yes {
			add(path)
		}
	}
	return slices.Sorted(maps.Keys(out))
}
