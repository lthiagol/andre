package repo

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// This file changes the text of andre.yml in place. The YAML nodes only say where things are:
// encoding them again would lose blank lines and alignment. Whatever it makes is parsed again
// by Edit, so a layout it misreads is an error and never a wrong file.

const byHand = "edit the file by hand, or remove it and try again"

// edited runs an edit on text with plain \n line ends and no byte order mark, and puts both back.
func edited(text []byte, edit func([]byte) ([]byte, error)) ([]byte, error) {
	if !utf8.Valid(text) {
		return nil, errors.New("not UTF-8: save the file as UTF-8 first")
	}
	bom := []byte("\ufeff")
	body, hasBOM := bytes.CutPrefix(text, bom)
	crlf := bytes.Count(body, []byte("\r\n"))
	if cr := bytes.Count(body, []byte("\r")); cr != crlf || crlf > 0 && crlf != bytes.Count(body, []byte("\n")) {
		return nil, errors.New("the file mixes kinds of line ends: save it with one kind first")
	}
	if bytes.ContainsAny(body, "\u0085\u2028\u2029\ufeff") {
		return nil, errors.New("the file has invisible Unicode characters that YAML reads as line ends or marks: remove them first")
	}
	out, err := edit(bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n")))
	if err != nil {
		return nil, err
	}
	if crlf > 0 {
		out = bytes.ReplaceAll(out, []byte("\n"), []byte("\r\n"))
	}
	if hasBOM {
		out = append(bom, out...)
	}
	return out, nil
}

// piece is one item of a rewritten list: the old item at index old, or a new one when old is -1.
type piece struct {
	old  int
	name string
}

// match pairs the wanted names with the old items, so that kept ones keep their text.
func match(old, want []string) []piece {
	used := make([]bool, len(old))
	var out []piece
	for _, name := range want {
		p := piece{old: -1, name: name}
		for i := range old {
			if !used[i] && old[i] == name {
				used[i], p.old = true, i
				break
			}
		}
		out = append(out, p)
	}
	return out
}

// doc is the text with its nodes.
type doc struct {
	src   string
	lines []int      // the offset of each line
	root  *yaml.Node // the top map, or nil when there is none
}

func newDoc(text []byte) (*doc, error) {
	d := &doc{src: string(text), lines: []int{0}}
	for i, c := range d.src {
		if c == '\n' {
			d.lines = append(d.lines, i+1)
		}
	}
	for i, start := range d.lines {
		line := d.src[start:d.lineEnd(start)]
		rest := strings.TrimLeft(line, " \t")
		if rest != "" && rest[0] != '#' && strings.Contains(line[:len(line)-len(rest)], "\t") {
			return nil, fmt.Errorf("line %d: indented with a tab: use spaces", i+1)
		}
	}
	var n yaml.Node
	if err := yaml.Unmarshal(text, &n); err != nil {
		return nil, err
	}
	if err := refuseDoubtful(&n); err != nil {
		return nil, err
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) == 1 && n.Content[0].Kind == yaml.MappingNode {
		d.root = n.Content[0]
	}
	return d, nil
}

// refuseDoubtful returns an error for what makes one place in the text stand for something else.
func refuseDoubtful(n *yaml.Node) error {
	switch {
	case n.Kind == yaml.AliasNode:
		return lineErr(n, "andre cannot change a file with the alias *%s: %s", n.Value, byHand)
	case n.Anchor != "":
		return lineErr(n, "andre cannot change a file with the anchor &%s: %s", n.Anchor, byHand)
	case n.Kind == yaml.ScalarNode && n.Tag == "!!merge":
		return lineErr(n, "andre cannot change a file with the merge key <<: %s", byHand)
	case n.Style&yaml.TaggedStyle != 0:
		return lineErr(n, "andre cannot change a file with the tag %s: %s", n.Tag, byHand)
	}
	for _, c := range n.Content {
		if err := refuseDoubtful(c); err != nil {
			return err
		}
	}
	return nil
}

func (d *doc) unclear(o int) error {
	return fmt.Errorf("line %d: andre cannot change this layout: write it more simply, or edit the file by hand",
		1+strings.Count(d.src[:o], "\n"))
}

func (d *doc) lineStart(o int) int { return strings.LastIndexByte(d.src[:o], '\n') + 1 }

func (d *doc) lineEnd(o int) int {
	if i := strings.IndexByte(d.src[o:], '\n'); i >= 0 {
		return o + i
	}
	return len(d.src)
}

// start is the offset of a node. Columns count characters, not bytes.
func (d *doc) start(n *yaml.Node) int {
	o := d.lines[n.Line-1]
	for range n.Column - 1 {
		_, size := utf8.DecodeRuneInString(d.src[o:])
		o += size
	}
	return o
}

func isFlow(n *yaml.Node) bool { return n.Style&yaml.FlowStyle != 0 }

func isNull(n *yaml.Node) bool { return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" }

// noText is true for a value left out, as in "base:".
func noText(n *yaml.Node) bool { return isNull(n) && n.Value == "" && n.Style == 0 }

// skip moves past blanks and comments, and past commas too when asked.
func (d *doc) skip(o int, commas bool) int {
	for o < len(d.src) {
		switch c := d.src[o]; {
		case c == ' ' || c == '\t' || c == '\n' || c == ',' && commas:
			o++
		case c == '#':
			o = d.lineEnd(o)
		default:
			return o
		}
	}
	return o
}

// end is the offset just after a node.
func (d *doc) end(n *yaml.Node) (int, error) {
	o := d.start(n)
	if n.Kind == yaml.ScalarNode {
		return d.scalarEnd(n, o)
	}
	after := o + 1
	if len(n.Content) > 0 {
		var err error
		if after, err = d.itemEnd(n, d.items(n)-1); err != nil {
			return 0, err
		}
	}
	if !isFlow(n) {
		return after, nil
	}
	after = d.skip(after, true)
	if after >= len(d.src) || d.src[after] != ']' && d.src[after] != '}' {
		return 0, d.unclear(o)
	}
	return after + 1, nil
}

func (d *doc) scalarEnd(n *yaml.Node, o int) (int, error) {
	end := -1
	switch n.Style {
	case 0:
		if strings.HasPrefix(d.src[o:], n.Value) {
			end = o + len(n.Value)
		}
	case yaml.DoubleQuotedStyle:
		for i := o + 1; i < len(d.src) && end < 0; i++ {
			switch d.src[i] {
			case '\\':
				i++
			case '"':
				end = i + 1
			}
		}
	case yaml.SingleQuotedStyle:
		for i := o + 1; i < len(d.src) && end < 0; i++ {
			if d.src[i] != '\'' {
				continue
			}
			if strings.HasPrefix(d.src[i:], "''") {
				i++
				continue
			}
			end = i + 1
		}
	}
	if end < 0 || strings.Contains(d.src[o:end], "\n") {
		return 0, d.unclear(o)
	}
	return end, nil
}

// items is how many entries a map or a list has.
func (d *doc) items(n *yaml.Node) int {
	if n.Kind == yaml.MappingNode {
		return len(n.Content) / 2
	}
	return len(n.Content)
}

func (d *doc) itemStart(n *yaml.Node, i int) int {
	if n.Kind == yaml.MappingNode {
		i *= 2
	}
	return d.start(n.Content[i])
}

func (d *doc) itemEnd(n *yaml.Node, i int) (int, error) {
	if n.Kind != yaml.MappingNode {
		return d.end(n.Content[i])
	}
	k, v := n.Content[2*i], n.Content[2*i+1]
	if !noText(v) {
		return d.end(v)
	}
	o, colon, err := d.afterKey(k)
	if err == nil && !colon && !isFlow(n) {
		err = d.unclear(d.start(k))
	}
	return o, err
}

// afterKey is the offset after a key's colon, or after the key when it has none, as in "{a}".
func (d *doc) afterKey(k *yaml.Node) (o int, colon bool, err error) {
	if o, err = d.end(k); err != nil {
		return 0, false, err
	}
	if c := d.skip(o, false); c < len(d.src) && d.src[c] == ':' {
		return c + 1, true, nil
	}
	return o, false, nil
}

// splice replaces the text from one offset to another.
func (d *doc) splice(from, to int, text string) []byte {
	return []byte(d.src[:from] + text + d.src[to:])
}

// cutLines removes whole lines, from the one at offset a to the one at offset b. A file without
// a last newline stays without one.
func (d *doc) cutLines(a, b int) []byte {
	from, to := d.lineStart(a), d.lineEnd(b)
	if to < len(d.src) {
		to++
	} else if from > 0 {
		from--
	}
	return d.splice(from, to, "")
}

// indentOf is the blanks before a block map's key, which must be the first thing on its line.
func (d *doc) indentOf(o int) (string, error) {
	indent := d.src[d.lineStart(o):o]
	if strings.TrimLeft(indent, " ") != "" {
		return "", d.unclear(o)
	}
	return indent, nil
}

// blockEnd is the end of the line at o, or of the comments below it that are indented deeper
// than indent: those belong to what ends at o.
func (d *doc) blockEnd(o int, indent string) int {
	end := d.lineEnd(o)
	for end < len(d.src) {
		next := d.lineEnd(end + 1)
		line := d.src[end+1 : next]
		text := strings.TrimLeft(line, " ")
		if !strings.HasPrefix(text, "#") || len(line)-len(text) <= len(indent) {
			break
		}
		end = next
	}
	return end
}

// get returns a key of a map and its value, or nils.
func get(m *yaml.Node, name string) (k, v *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == name {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func (d *doc) profiles() *yaml.Node {
	_, v := get(d.root, "profiles")
	return v
}

// flowItem is one entry of a flow list or map with what follows it: "tok pre, comment rest".
type flowItem struct {
	tok     string
	pre     string // blanks before the comma
	comment string // the comment on the same line: it goes where the entry goes
	rest    string // up to the next entry or the bracket: it stays where it is
}

type flow struct {
	open, shut string
	lead       string // between the bracket and the first entry
	items      []flowItem
	comma      bool // after the last entry too
	from, to   int
}

func (d *doc) flow(n *yaml.Node) (*flow, error) {
	from := d.start(n)
	to, err := d.end(n)
	if err != nil {
		return nil, err
	}
	f := &flow{open: d.src[from : from+1], shut: d.src[to-1 : to], from: from, to: to}
	if f.open != "[" && f.open != "{" {
		return nil, d.unclear(from)
	}
	count := d.items(n)
	if count == 0 {
		f.lead = d.src[from+1 : to-1]
		return f, nil
	}
	f.lead = d.src[from+1 : d.itemStart(n, 0)]
	if !onlyComments(f.lead) {
		return nil, d.unclear(from)
	}
	for i := range count {
		start := d.itemStart(n, i)
		end, err := d.itemEnd(n, i)
		if err != nil {
			return nil, err
		}
		next := to - 1
		if i+1 < count {
			next = d.itemStart(n, i+1)
		}
		gap := d.src[end:next]
		it := flowItem{tok: d.src[start:end]}
		if c := d.skip(end, false); c < next && d.src[c] == ',' {
			it.pre, gap = d.src[end:c], d.src[c+1:next]
			f.comma = i+1 == count
		}
		if strings.Contains(it.pre, "#") || !onlyComments(gap) {
			return nil, d.unclear(end)
		}
		it.rest = gap
		if line, _, _ := strings.Cut(gap, "\n"); strings.Contains(line, "#") {
			it.comment, it.rest = line, gap[len(line):]
		}
		f.items = append(f.items, it)
	}
	return f, nil
}

func onlyComments(s string) bool {
	for line := range strings.SplitSeq(s, "\n") {
		if line = strings.TrimLeft(line, " \t"); line != "" && line[0] != '#' {
			return false
		}
	}
	return true
}

// join adds the space after a removed entry to the space before it, so that no comment on a line
// of its own is lost.
func join(before, after string) string {
	switch {
	case !strings.Contains(after, "#"):
		return before
	case !strings.Contains(before, "#"):
		return after
	default:
		return before[:strings.LastIndexByte(before, '\n')] + after
	}
}

// joinShut is join for the space before the closing bracket, whose layout wins.
func joinShut(before, shut string) string {
	switch {
	case !strings.Contains(before, "#"):
		return shut
	case !strings.Contains(shut, "\n"):
		return before
	default:
		return before[:strings.LastIndexByte(before, '\n')] + shut
	}
}

// separator is what the file puts after a comma here.
func (f *flow) separator() string {
	for i := len(f.items) - 2; i >= 0; i-- {
		if !strings.Contains(f.items[i].rest, "#") {
			return f.items[i].rest
		}
	}
	if i := strings.LastIndexByte(f.lead, '\n'); i >= 0 {
		return f.lead[i:]
	}
	return " "
}

// flowPiece is one entry of the rewritten list: an old one, a new one (-1), and its text.
type flowPiece struct {
	old int
	tok string
}

// rewrite is the list or map with the given entries. pad goes inside the brackets of one that was
// empty; indent starts a line that a comment forces.
func (f *flow) rewrite(pieces []flowPiece, pad, indent string) string {
	kept := make([]bool, len(f.items))
	for _, p := range pieces {
		if p.old >= 0 {
			kept[p.old] = true
		}
	}
	// The spaces stay in place while the entries move between them.
	lead, shut := f.lead, ""
	var rests []string
	for i, it := range f.items {
		switch {
		case i == len(f.items)-1:
			shut = it.rest
			if kept[i] {
				rests = append(rests, it.rest)
			} else if len(rests) > 0 {
				rests[len(rests)-1] = joinShut(rests[len(rests)-1], it.rest)
			}
		case kept[i]:
			rests = append(rests, it.rest)
		case len(rests) > 0:
			rests[len(rests)-1] = join(rests[len(rests)-1], it.rest)
		default:
			lead = join(lead, it.rest)
		}
	}
	if len(pieces) == 0 {
		in := joinShut(lead, shut)
		if !strings.Contains(in, "#") {
			in = ""
		}
		return f.open + in + f.shut
	}
	if len(f.items) == 0 {
		if strings.Contains(lead, "#") {
			pad = ""
		} else {
			lead = pad
		}
		shut = pad
	}
	sep := f.separator()
	var b strings.Builder
	b.WriteString(f.open + lead)
	slot := 0
	for i, p := range pieces {
		var it flowItem
		if p.old >= 0 {
			it = f.items[p.old]
		}
		b.WriteString(p.tok + it.pre)
		last := i == len(pieces)-1
		if !last || f.comma {
			b.WriteByte(',')
		}
		if p.old >= 0 {
			slot++
		}
		// The space of a slot comes after the new entries that follow its old one.
		space := sep
		if last && slot == 0 {
			space = shut
		} else if slot > 0 && (last || pieces[i+1].old >= 0) {
			space = rests[slot-1]
		}
		if it.comment != "" && !strings.HasPrefix(space, "\n") {
			space = "\n" + indent + strings.TrimLeft(space, " \t")
		}
		b.WriteString(it.comment + space)
	}
	b.WriteString(f.shut)
	return b.String()
}

// flowIndent is an indent that is deep enough for a line inside the list at o.
func (d *doc) flowIndent(o int) string {
	line := d.src[d.lineStart(o):o]
	return line[:len(line)-len(strings.TrimLeft(line, " "))] + "    "
}

// keepAll lists the entries of f as they are.
func (f *flow) keepAll() []flowPiece {
	var out []flowPiece
	for i, it := range f.items {
		out = append(out, flowPiece{i, it.tok})
	}
	return out
}

// mapPad is the space other maps in the file have inside their braces.
func (d *doc) mapPad() string {
	ps := d.profiles()
	if ps == nil || ps.Kind != yaml.MappingNode {
		return " "
	}
	for i := 1; i < len(ps.Content); i += 2 {
		if v := ps.Content[i]; v.Kind == yaml.MappingNode && isFlow(v) && len(v.Content) > 0 {
			if o := d.start(v); d.src[o+1] != ' ' && d.src[o+1] != '\n' {
				return ""
			}
			return " "
		}
	}
	return " "
}

// token writes a name so that YAML reads it as that string. like is the text it replaces, whose
// quotes it keeps.
func token(name, like string) string {
	printable := !strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
	if strings.HasPrefix(like, "'") && printable && !strings.Contains(name, "'") {
		return "'" + name + "'"
	}
	if !strings.HasPrefix(like, `"`) && !strings.HasPrefix(like, "'") && plain(name) {
		return name
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range name {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case unicode.IsPrint(r):
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, `\U%08X`, r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// words are strings to this YAML reader and booleans to older ones.
var words = []string{"y", "n", "yes", "no", "on", "off"}

// plain says whether a name needs no quotes, in a flow list too.
func plain(name string) bool {
	for i, r := range name {
		ok := unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || i > 0 && strings.ContainsRune("-.+@ ", r)
		if !ok {
			return false
		}
	}
	if slices.Contains(words, strings.ToLower(name)) {
		return false
	}
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(name), &n); err != nil || len(n.Content) != 1 {
		return false
	}
	return n.Content[0].ShortTag() == "!!str"
}

func addProfile(text []byte, name string) ([]byte, error) {
	d, err := newDoc(text)
	if err != nil {
		return nil, err
	}
	key := token(name, "")
	entry := key + ": {}"
	if d.root == nil {
		entry = "profiles:\n  " + entry
		switch {
		case d.src == "":
			return []byte(entry + "\n"), nil
		case strings.HasSuffix(d.src, "\n"):
			return []byte(d.src + entry + "\n"), nil
		default:
			return []byte(d.src + "\n" + entry), nil
		}
	}
	k, v := get(d.root, "profiles")
	switch {
	case k == nil && isFlow(d.root):
		return d.addToFlow(d.root, "profiles: { "+entry+" }", false)
	case k == nil:
		return d.addToBlock(d.root, []string{"profiles:", "  " + entry}, false)
	case isNull(v) && isFlow(d.root):
		return d.setNull(k, v, "{ "+entry+" }", nil)
	case isNull(v):
		indent, err := d.indentOf(d.start(k))
		if err != nil {
			return nil, err
		}
		return d.setNull(k, v, "", []string{indent + "  " + entry})
	}
	// An empty profile is written as the file writes the others.
	for i := 1; i < len(v.Content); i += 2 {
		if noText(v.Content[i]) {
			entry = key + ":"
		} else if d.items(v.Content[i]) == 0 && !isNull(v.Content[i]) {
			entry = key + ": {}"
			break
		}
	}
	if isFlow(v) {
		return d.addToFlow(v, entry, false)
	}
	return d.addToBlock(v, []string{entry}, false)
}

// addToFlow adds an entry to a flow map.
func (d *doc) addToFlow(m *yaml.Node, entry string, first bool) ([]byte, error) {
	f, err := d.flow(m)
	if err != nil {
		return nil, err
	}
	pieces := f.keepAll()
	at := len(pieces)
	if first {
		at = 0
	}
	pieces = slices.Insert(pieces, at, flowPiece{-1, entry})
	return d.splice(f.from, f.to, f.rewrite(pieces, d.mapPad(), d.flowIndent(f.from))), nil
}

// addToBlock adds lines, indented as its keys are, to a block map.
func (d *doc) addToBlock(m *yaml.Node, lines []string, first bool) ([]byte, error) {
	indent, err := d.indentOf(d.itemStart(m, 0))
	if err != nil {
		return nil, err
	}
	text := indent + strings.Join(lines, "\n"+indent)
	if first {
		at := d.lineStart(d.itemStart(m, 0))
		return d.splice(at, at, text+"\n"), nil
	}
	end, err := d.itemEnd(m, d.items(m)-1)
	if err != nil {
		return nil, err
	}
	at := d.blockEnd(end, indent)
	return d.splice(at, at, "\n"+text), nil
}

// setNull gives a key without a value one: text after the colon, or lines below.
func (d *doc) setNull(k, v *yaml.Node, text string, lines []string) ([]byte, error) {
	from, colon, err := d.afterKey(k)
	if err != nil {
		return nil, err
	}
	to := from
	if !noText(v) {
		if to, err = d.end(v); err != nil {
			return nil, err
		}
		if strings.Contains(d.src[from:d.start(v)], "\n") {
			return nil, d.unclear(from)
		}
	}
	if lines != nil {
		end := d.lineEnd(to)
		return d.splice(from, end, strings.TrimRight(d.src[to:end], " ")+"\n"+strings.Join(lines, "\n")), nil
	}
	text = " " + text
	if !colon {
		text = ":" + text
	}
	return d.splice(from, to, text), nil
}

func renameProfile(text []byte, old, new string) ([]byte, error) {
	d, err := newDoc(text)
	if err != nil {
		return nil, err
	}
	var toks []*yaml.Node
	ps := d.profiles()
	for i := 0; i < len(ps.Content); i += 2 {
		if ps.Content[i].Value == old {
			toks = append(toks, ps.Content[i])
		}
		if _, inc := get(ps.Content[i+1], "includes"); inc != nil {
			for _, item := range inc.Content {
				if item.Value == old {
					toks = append(toks, item)
				}
			}
		}
	}
	// From the end, so the offsets of the ones before stay right.
	out := text
	for _, n := range slices.Backward(toks) {
		from := d.start(n)
		to, err := d.end(n)
		if err != nil {
			return nil, err
		}
		out = slices.Concat(out[:from], []byte(token(new, d.src[from:to])), out[to:])
	}
	return out, nil
}

func deleteProfile(text []byte, i int) ([]byte, error) {
	d, err := newDoc(text)
	if err != nil {
		return nil, err
	}
	return d.dropItem(d.profiles(), i)
}

// dropItem removes an entry of a map.
func (d *doc) dropItem(m *yaml.Node, i int) ([]byte, error) {
	if isFlow(m) {
		f, err := d.flow(m)
		if err != nil {
			return nil, err
		}
		pieces := slices.Delete(f.keepAll(), i, i+1)
		return d.splice(f.from, f.to, f.rewrite(pieces, "", d.flowIndent(f.from))), nil
	}
	start := d.itemStart(m, i)
	if _, err := d.indentOf(start); err != nil {
		return nil, err
	}
	end, err := d.itemEnd(m, i)
	if err != nil {
		return nil, err
	}
	return d.cutLines(start, end), nil
}

// setList rewrites one list of profile number i. key is "includes" or "packages".
func setList(text []byte, i int, key string, pieces []piece) ([]byte, error) {
	d, err := newDoc(text)
	if err != nil {
		return nil, err
	}
	profile := d.profiles().Content[2*i+1]
	k, v := get(profile, key)
	if k == nil || isNull(v) || len(v.Content) == 0 {
		if len(pieces) == 0 {
			return text, nil
		}
	}
	switch {
	case k == nil:
		return d.addList(i, key, pieces)
	case isNull(v):
		if block, lead := d.blockList(profile); block && !isFlow(profile) {
			indent, err := d.indentOf(d.start(k))
			if err != nil {
				return nil, err
			}
			return d.setNull(k, v, "", blockLines(indent+lead, pieces))
		}
		return d.setNull(k, v, flowList(pieces), nil)
	case same(v, pieces):
		return text, nil
	case isFlow(v):
		return d.setFlow(profile, k, v, pieces)
	default:
		return d.setBlock(profile, k, v, pieces)
	}
}

func same(v *yaml.Node, pieces []piece) bool {
	return len(pieces) == len(v.Content) && !slices.ContainsFunc(pieces, func(p piece) bool {
		return p.old < 0 || pieces[p.old] != p || v.Content[p.old].Value != p.name
	})
}

func flowList(pieces []piece) string {
	var toks []string
	for _, p := range pieces {
		toks = append(toks, token(p.name, ""))
	}
	return "[" + strings.Join(toks, ", ") + "]"
}

// blockLines is a new block list; lead is what comes before each name.
func blockLines(lead string, pieces []piece) []string {
	var out []string
	for _, p := range pieces {
		out = append(out, lead+token(p.name, ""))
	}
	return out
}

// blockList says whether a new list in this profile is a block one, as its other list or else
// the first list of the file is. lead is what comes before a name, from the key's column.
func (d *doc) blockList(profile *yaml.Node) (block bool, lead string) {
	ps := d.profiles()
	maps := []*yaml.Node{profile}
	for i := 1; i < len(ps.Content); i += 2 {
		maps = append(maps, ps.Content[i])
	}
	for _, m := range maps {
		if m.Kind != yaml.MappingNode {
			continue
		}
		for i := 1; i < len(m.Content); i += 2 {
			v := m.Content[i]
			if v.Kind != yaml.SequenceNode || len(v.Content) == 0 {
				continue
			}
			if isFlow(v) {
				return false, ""
			}
			dash := max(0, v.Column-m.Content[i-1].Column)
			return true, strings.Repeat(" ", dash) + "-" + strings.Repeat(" ", max(1, v.Content[0].Column-v.Column-1))
		}
	}
	return false, ""
}

// addList adds a list the profile does not have: includes go first, packages last.
func (d *doc) addList(i int, key string, pieces []piece) ([]byte, error) {
	ps := d.profiles()
	k, profile := ps.Content[2*i], ps.Content[2*i+1]
	first := key == "includes"
	entry := key + ": " + flowList(pieces)
	if !isNull(profile) && isFlow(profile) {
		return d.addToFlow(profile, entry, first)
	}
	lines := []string{entry}
	if block, lead := d.blockList(profile); block {
		lines = append([]string{key + ":"}, blockLines(lead, pieces)...)
	}
	if !isNull(profile) {
		return d.addToBlock(profile, lines, first)
	}
	// The profile is only a name: it takes the form of the first one that has something.
	if !isFlow(ps) {
		for j := 1; j < len(ps.Content); j += 2 {
			v := ps.Content[j]
			if v.Kind != yaml.MappingNode || len(v.Content) == 0 {
				continue
			}
			if isFlow(v) {
				break
			}
			indent, err := d.indentOf(d.start(k))
			if err != nil {
				return nil, err
			}
			indent += strings.Repeat(" ", v.Column-ps.Content[j-1].Column)
			for l := range lines {
				lines[l] = indent + lines[l]
			}
			return d.setNull(k, profile, "", lines)
		}
	}
	pad := d.mapPad()
	return d.setNull(k, profile, "{"+pad+entry+pad+"}", nil)
}

// writesEmpty says whether another list in the file is written [].
func (d *doc) writesEmpty(but *yaml.Node) bool {
	ps := d.profiles()
	for i := 1; i < len(ps.Content); i += 2 {
		for _, key := range []string{"includes", "packages"} {
			if _, v := get(ps.Content[i], key); v != nil && v != but && v.Kind == yaml.SequenceNode && len(v.Content) == 0 {
				return true
			}
		}
	}
	return false
}

func (d *doc) setFlow(profile, k, v *yaml.Node, pieces []piece) ([]byte, error) {
	f, err := d.flow(v)
	if err != nil {
		return nil, err
	}
	var out []flowPiece
	for _, p := range pieces {
		switch {
		case p.old < 0:
			out = append(out, flowPiece{-1, token(p.name, "")})
		case v.Content[p.old].Value == p.name:
			out = append(out, flowPiece{p.old, f.items[p.old].tok})
		default:
			out = append(out, flowPiece{p.old, token(p.name, f.items[p.old].tok)})
		}
	}
	list := f.rewrite(out, "", d.flowIndent(f.from))
	if len(pieces) == 0 && !d.writesEmpty(v) {
		drop, err := d.canDrop(profile, k, f, list)
		if err != nil {
			return nil, err
		}
		if drop {
			return d.dropItem(profile, slices.Index(profile.Content, k)/2)
		}
	}
	return d.splice(f.from, f.to, list), nil
}

// canDrop says whether the key of an emptied list can go. A comment about the list stays, and
// then so does the list, as [].
func (d *doc) canDrop(profile, k *yaml.Node, f *flow, list string) (bool, error) {
	if strings.Contains(list, "#") || strings.Contains(d.src[d.start(k):f.from], "#") {
		return false, nil
	}
	if !isFlow(profile) {
		return !strings.Contains(d.src[f.to:d.lineEnd(f.to)], "#"), nil
	}
	m, err := d.flow(profile)
	if err != nil {
		return false, err
	}
	return m.items[slices.Index(profile.Content, k)/2].comment == "", nil
}

// setBlock rewrites a block list by whole lines. The lines between items stay where they are.
func (d *doc) setBlock(profile, k, v *yaml.Node, pieces []piece) ([]byte, error) {
	type item struct {
		head, tok, tail string // "  - ", the name, and the rest of the line
		from, to        int
	}
	var items []item
	for _, n := range v.Content {
		start := d.start(n)
		end, err := d.end(n)
		if err != nil {
			return nil, err
		}
		it := item{from: d.lineStart(start), to: d.lineEnd(end), tok: d.src[start:end]}
		it.head, it.tail = d.src[it.from:start], d.src[end:it.to]
		if strings.TrimSpace(it.head) != "-" {
			return nil, d.unclear(start)
		}
		items = append(items, it)
	}
	kept := make([]bool, len(items))
	for _, p := range pieces {
		if p.old >= 0 {
			kept[p.old] = true
		}
	}
	var lines []string
	next := 0
	put := func(p piece) {
		if p.old < 0 {
			lines = append(lines, items[0].head+token(p.name, ""))
			return
		}
		it := items[p.old]
		if v.Content[p.old].Value != p.name {
			it.tok = token(p.name, it.tok)
		}
		lines = append(lines, it.head+it.tok+it.tail)
	}
	news := func() {
		for next < len(pieces) && pieces[next].old < 0 {
			put(pieces[next])
			next++
		}
	}
	started := false
	for i, it := range items {
		if kept[i] {
			if !started {
				news()
				started = true
			}
			put(pieces[next])
			next++
			news()
		}
		if i+1 < len(items) && items[i+1].from > it.to+1 {
			lines = append(lines, strings.Split(d.src[it.to+1:items[i+1].from-1], "\n")...)
		}
	}
	news()
	first, last := items[0], items[len(items)-1]
	if len(lines) > 0 {
		d.src = string(d.splice(first.from, last.to, strings.Join(lines, "\n")))
	} else {
		d.src = string(d.cutLines(first.from, last.to))
	}
	if len(pieces) > 0 {
		return []byte(d.src), nil
	}
	// The key is above the items, so its offsets are still right.
	start := d.start(k)
	colon, _, err := d.afterKey(k)
	if err != nil {
		return nil, err
	}
	if _, err := d.indentOf(start); err != nil {
		return nil, err
	}
	if !d.writesEmpty(v) && !strings.Contains(d.src[colon:d.lineEnd(colon)], "#") {
		return d.cutLines(start, colon), nil
	}
	return d.splice(colon, colon, " []"), nil
}
