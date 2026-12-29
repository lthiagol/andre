// Package machine reads and writes this machine's own config.yml: the repo it is linked to, its
// profile and its extras. The file lives outside the repo and is never shared.
package machine

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/repo"

	"go.yaml.in/yaml/v4"
)

// fileName is the settings file in the config folder.
const fileName = "config.yml"

// ErrNoConfig is returned by Load when andre has not been set up on this machine.
var ErrNoConfig = errors.New("andre is not set up on this machine")

// Config is what andre remembers about this machine. It is never shared.
type Config struct {
	Repo    string // as written: may start with ~/
	Profile string // empty: no active profile
	Extras  []string
	Theme   string // empty: the default
	Icons   string // "nerd", "unicode" or empty for the default
}

// Paths are the folders andre uses on this machine.
type Paths struct{ Home, Config, State string }

// FindPaths works the folders out from HOME, XDG_CONFIG_HOME and XDG_STATE_HOME. A relative XDG
// value is ignored, as the XDG spec says; a missing or relative HOME is an error, never a guess.
func FindPaths(getenv func(string) string) (Paths, error) {
	home := getenv("HOME")
	if !filepath.IsAbs(home) {
		return Paths{}, fmt.Errorf("HOME must be an absolute path, got %q: set HOME to your home folder", home)
	}
	home = filepath.Clean(home)
	return Paths{
		Home:   home,
		Config: filepath.Join(xdg(getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "andre"),
		State:  filepath.Join(xdg(getenv("XDG_STATE_HOME"), filepath.Join(home, ".local", "state")), "andre"),
	}, nil
}

// xdg returns value when it is absolute, else the fallback.
func xdg(value, fallback string) string {
	if filepath.IsAbs(value) {
		return value
	}
	return fallback
}

// File is the settings file: <Config>/config.yml.
func (p Paths) File() string { return filepath.Join(p.Config, fileName) }

// Expand turns a leading "~" into the home folder. Any other path is returned unchanged.
func (p Paths) Expand(path string) string {
	if path == "~" {
		return p.Home
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(p.Home, rest)
	}
	return path
}

// Short is the reverse of Expand, for showing a path: the home folder becomes "~".
func (p Paths) Short(path string) string {
	if path == p.Home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, p.Home+"/"); ok {
		return "~/" + rest
	}
	return path
}

// file is config.yml as written. Strict decoding makes an unknown key an error, as in andre.yml.
type file struct {
	Repo    string   `yaml:"repo"`
	Profile string   `yaml:"profile"`
	Extras  []string `yaml:"extras"`
	Theme   string   `yaml:"theme"`
	Icons   string   `yaml:"icons"`
}

// Load reads this machine's config.yml. It returns ErrNoConfig when the file is not there.
func Load(p Paths) (Config, error) {
	path := p.File()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("%s: %w", path, ErrNoConfig)
	}
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	f, err := decodeFile(data)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	c := fromFile(f)
	if err := check(p, c); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Save writes c to config.yml. Comments and key order stay; only the keys that differ change.
// The YAML encoder decides where blank lines go, so some are lost or moved. It refuses a symlink, which could lead
// into the repo, a folder inside the repo, a config folder reached through a link into a repo,
// and a file it cannot read. The new text is read back before it replaces the file.
func Save(p Paths, c Config) error {
	path := p.File()
	if err := check(p, c); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	// A repo that does not exist cannot contain the config folder.
	if _, err := filepath.EvalSymlinks(p.Expand(c.Repo)); errors.Is(err, fs.ErrNotExist) {
		if err := checkFile(p); err != nil {
			return err
		}
	} else if err := CheckWritable(p, c.Repo); err != nil {
		return err
	}
	doc, lead, err := readDoc(path)
	if err != nil {
		return err
	}
	m := doc.Content[0]
	setScalar(m, "repo", c.Repo)
	setScalar(m, "profile", c.Profile)
	setExtras(m, c.Extras)
	setScalar(m, "theme", c.Theme)
	setScalar(m, "icons", c.Icons)

	out, err := encode(path, doc, lead, c)
	if err != nil {
		return err
	}
	return writeFile(p.Config, path, out)
}

// CheckWritable returns the error that Save would give for the place of config.yml with this repo,
// or for a file that is there. It writes nothing. A repo that does not exist yet is taken as one
// that is about to be made.
func CheckWritable(p Paths, repo string) error {
	if err := checkOutsideRepo(p, repo); err != nil {
		return err
	}
	return checkFile(p)
}

// checkFile refuses a config folder linked into a repo, and a config.yml that cannot be edited.
func checkFile(p Paths) error {
	if err := checkLinkedConfig(p); err != nil {
		return err
	}
	_, _, err := readDoc(p.File())
	return err
}

// encode returns the text of doc, after lead, and checks that it reads back as c. If it would
// mean something else, nothing is written.
func encode(path string, doc *yaml.Node, lead []byte, c Config) ([]byte, error) {
	buf := bytes.NewBuffer(lead)
	enc := yaml.NewEncoder(buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("encode %s: %w", path, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode %s: %w", path, err)
	}
	back, err := decodeFile(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("%s: not written, the new text does not read back: %w", path, err)
	}
	if !sameConfig(fromFile(back), c) {
		return nil, fmt.Errorf("%s: not written, the new text would read back as other settings", path)
	}
	return buf.Bytes(), nil
}

// fromFile is the Config that f says.
func fromFile(f file) Config {
	return Config{Repo: f.Repo, Profile: f.Profile, Extras: f.Extras, Theme: f.Theme, Icons: f.Icons}
}

// sameConfig says whether a and b hold the same settings. A nil and an empty list are the same.
func sameConfig(a, b Config) bool {
	return a.Repo == b.Repo && a.Profile == b.Profile && a.Theme == b.Theme && a.Icons == b.Icons &&
		slices.Equal(a.Extras, b.Extras)
}

// check says what is wrong with c. Load and Save both use it, so andre never writes a file it
// cannot read back.
func check(p Paths, c Config) error {
	switch {
	case c.Repo == "":
		return errors.New("repo is empty: set repo to your dotfiles folder")
	case !filepath.IsAbs(p.Expand(c.Repo)):
		return fmt.Errorf("repo %q must be an absolute path or start with ~/", c.Repo)
	case c.Profile != "" && !repo.ValidName(c.Profile):
		return fmt.Errorf("profile %q is not a valid name", c.Profile)
	case c.Icons != "" && c.Icons != "nerd" && c.Icons != "unicode":
		return fmt.Errorf(`icons %q must be "nerd" or "unicode"`, c.Icons)
	}
	for _, x := range c.Extras {
		if !repo.ValidName(x) {
			return fmt.Errorf("extra %q is not a valid name", x)
		}
	}
	return nil
}

// checkOutsideRepo refuses a config folder inside the repo: config.yml is per machine and would
// be shared with every machine. Symlinks are resolved on both sides, also for a repo that is
// still to be made.
func checkOutsideRepo(p Paths, repo string) error {
	repoReal, err := realPath(p.Expand(repo))
	if err != nil {
		return fmt.Errorf("repo %s: %w", repo, err)
	}
	config, err := realPath(p.Config)
	if err != nil {
		return fmt.Errorf("config folder %s: %w", p.Config, err)
	}
	if rel, err := filepath.Rel(repoReal, config); err == nil && filepath.IsLocal(rel) {
		return fmt.Errorf("the config folder %s is inside the repo %s, so config.yml would be shared: set XDG_CONFIG_HOME to a folder outside the repo", p.Config, repo)
	}
	return nil
}

// realPath resolves the symlinks in path. A folder that does not exist yet is placed under its
// deepest existing parent, resolved, so it is still compared with the repo's real location.
func realPath(path string) (string, error) {
	p, rest := filepath.Clean(path), ""
	for {
		real, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		parent := filepath.Dir(p)
		if !errors.Is(err, fs.ErrNotExist) || parent == p {
			return "", err
		}
		p, rest = parent, filepath.Join(filepath.Base(p), rest)
	}
}

// checkLinkedConfig refuses a config folder that is reached through a link and has a dotfiles
// repo above it, up to the home. checkOutsideRepo only knows the repo in c; an old repo that a
// link in the home points at would otherwise get config.yml.
func checkLinkedConfig(p Paths) error {
	config, err := realPath(p.Config)
	if err != nil {
		return fmt.Errorf("config folder %s: %w", p.Config, err)
	}
	home, err := realPath(p.Home)
	if err != nil {
		return fmt.Errorf("home %s: %w", p.Home, err)
	}
	if !throughLink(p, config, home) {
		return nil
	}
	for dir := config; dir != home; {
		repoHere, err := isRepo(dir)
		if err != nil {
			return err
		}
		if repoHere {
			return fmt.Errorf("the config folder %s is reached through the link %s, and %s is a dotfiles repo: config.yml would be shared through it: set XDG_CONFIG_HOME to a folder that is not reached through a link into a repo", p.Config, firstLink(p.Config), dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

// throughLink says whether the resolved config folder differs from where its path leads: the
// resolved home plus the path under the home, or, outside the home, the path itself.
func throughLink(p Paths, config, home string) bool {
	if rel, err := filepath.Rel(p.Home, p.Config); err == nil && filepath.IsLocal(rel) {
		return config != filepath.Join(home, rel)
	}
	return config != filepath.Clean(p.Config)
}

// isRepo says whether dir has a .git or an andre.yml, the marks of a dotfiles repo.
func isRepo(dir string) (bool, error) {
	for _, name := range []string{".git", repo.File} {
		_, err := os.Lstat(filepath.Join(dir, name))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("check %s: %w", dir, err)
		}
	}
	return false, nil
}

// firstLink names the first folder on path that is a symlink, with its target, for an error.
func firstLink(path string) string {
	cur := string(filepath.Separator)
	for _, part := range strings.Split(filepath.Clean(path), string(filepath.Separator))[1:] {
		cur = filepath.Join(cur, part)
		if fi, err := os.Lstat(cur); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			target, _ := os.Readlink(cur)
			return cur + " -> " + target
		}
	}
	return path
}

// decodeFile reads config.yml. An empty file has no settings; a second document is an error.
// Aliases, anchors and merge keys are refused: Save would copy an alias without its anchor, and
// the meaning of a merge is easy to lose.
func decodeFile(data []byte) (file, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return file{}, err
	}
	if err := refuseLinks(&root); err != nil {
		return file{}, err
	}
	var f file
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(&f)
	if errors.Is(err, io.EOF) {
		return file{}, nil
	}
	if err != nil {
		return file{}, repo.PlainYAML(err)
	}
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case errors.Is(err, io.EOF):
		return f, nil
	case err != nil:
		return file{}, err
	default:
		return file{}, errors.New("more than one YAML document")
	}
}

// readDoc reads config.yml as a node, so that its comments and key order survive an edit. The
// top mapping is doc.Content[0]. A missing or empty file gets an empty one. lead is the text
// ahead of the document: yaml keeps no node for a file of comments alone, so those are copied.
func readDoc(path string) (doc *yaml.Node, lead []byte, err error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return newDoc(), nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return nil, nil, fmt.Errorf("%s is a symlink: andre will not write it, as it could lead into the repo", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", path, err)
	}
	// Refused rather than overwritten: a key andre cannot read would be lost on the next write.
	if _, err := decodeFile(data); err != nil {
		return nil, nil, fmt.Errorf("%s: not changed, fix or remove it first: %w", path, err)
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return nil, nil, fmt.Errorf("%s: not changed, fix or remove it first: %w", path, err)
	}
	if node.Kind == 0 {
		if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
			data = append(data, '\n')
		}
		return newDoc(), data, nil
	}
	// A file holding only null (say "~") has no mapping yet; its comments move to the new one.
	if r := node.Content[0]; r.Kind != yaml.MappingNode {
		*r = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: r.HeadComment,
			LineComment: r.LineComment, FootComment: r.FootComment}
	}
	return &node, nil, nil
}

// refuseLinks returns an error for the first anchor or merge key in n. An alias needs an anchor,
// so refusing anchors refuses aliases too.
func refuseLinks(n *yaml.Node) error {
	switch {
	case n.Anchor != "":
		return fmt.Errorf("line %d: anchor &%s is not supported: remove it and write the value out in full", n.Line, n.Anchor)
	case n.Tag == "!!merge":
		return fmt.Errorf("line %d: merge key << is not supported: write the keys out in full", n.Line)
	}
	for _, c := range n.Content {
		if err := refuseLinks(c); err != nil {
			return err
		}
	}
	return nil
}

func newDoc() *yaml.Node {
	return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
}

// setScalar sets key to value. A key set to empty is removed; a value that already matches stays.
func setScalar(m *yaml.Node, key, value string) {
	i := indexOf(m, key)
	switch {
	case value == "":
		if i >= 0 {
			removePair(m, i)
		}
	case i < 0:
		m.Content = append(m.Content, strNode(key), strNode(value))
	default:
		var cur string
		if m.Content[i+1].Decode(&cur) == nil && cur == value {
			return
		}
		m.Content[i+1] = withComments(strNode(value), m.Content[i+1])
	}
}

// setExtras sets the extras list. Unlike other keys, an empty list is written as [] when the key
// is already there, so the user still sees where extras go. A list that is already there keeps
// its style and the nodes of the items that stay.
func setExtras(m *yaml.Node, list []string) {
	i := indexOf(m, "extras")
	if i < 0 {
		if len(list) > 0 {
			m.Content = append(m.Content, strNode("extras"), flowList(list))
		}
		return
	}
	v := m.Content[i+1]
	var cur []string
	if v.Kind == yaml.SequenceNode && v.Decode(&cur) == nil && slices.Equal(cur, list) {
		return
	}
	if v.Kind != yaml.SequenceNode {
		m.Content[i+1] = withComments(flowList(list), v)
		return
	}
	if len(list) == 0 {
		// An empty list is written as []. It has no place for the comments of its items, and one
		// beside the key would push the [] to a line where it is not valid.
		key := m.Content[i]
		v.LineComment, key.LineComment = joinComments(key.LineComment, v.LineComment), ""
		var text string
		for _, n := range v.Content {
			text = joinComments(text, nodeComments(n))
		}
		text = joinComments(text, v.FootComment)
		v.Content, v.FootComment = nil, ""
		placeComments(m, i+2, text)
		return
	}
	setItems(v, list)
}

// setItems gives the sequence v the items of list, in that order. An item that stays keeps its
// node and so its comments. The comments of a removed item move to the next item that stays, or
// to the end of the list when none follows it.
func setItems(v *yaml.Node, list []string) {
	avail := map[string][]*yaml.Node{}
	for _, n := range v.Content {
		avail[n.Value] = append(avail[n.Value], n)
	}
	kept := map[*yaml.Node]bool{}
	items := make([]*yaml.Node, 0, len(list))
	for _, s := range list {
		if q := avail[s]; len(q) > 0 {
			kept[q[0]] = true
			items = append(items, q[0])
			avail[s] = q[1:]
		} else {
			items = append(items, strNode(s))
		}
	}
	var pending string
	for _, n := range v.Content {
		if kept[n] {
			n.HeadComment = joinComments(pending, n.HeadComment)
			pending = ""
		} else {
			pending = joinComments(pending, nodeComments(n))
		}
	}
	v.FootComment = joinComments(v.FootComment, pending)
	v.Content = items
}

// removePair deletes the key and value at i. Their comments move to the next key, or to the end
// of the mapping when no key follows, so a comment is never lost by removing a setting.
func removePair(m *yaml.Node, i int) {
	text := joinComments(nodeComments(m.Content[i]), nodeComments(m.Content[i+1]))
	m.Content = slices.Delete(m.Content, i, i+2)
	placeComments(m, i, text)
}

// placeComments puts text above the key at i, or at the end of the mapping when there is none.
func placeComments(m *yaml.Node, i int, text string) {
	switch {
	case i < len(m.Content):
		m.Content[i].HeadComment = joinComments(text, m.Content[i].HeadComment)
	case len(m.Content) > 0:
		// A foot on the last key prints with no blank line before it; a foot on the mapping does not.
		last := m.Content[len(m.Content)-2]
		last.FootComment = joinComments(last.FootComment, text)
	default:
		m.FootComment = joinComments(m.FootComment, text)
	}
}

// nodeComments returns the comments on n, above it, on its line and below it, one per line.
func nodeComments(n *yaml.Node) string {
	return joinComments(n.HeadComment, joinComments(n.LineComment, n.FootComment))
}

// joinComments puts the comment text a before b. Empty text is skipped.
func joinComments(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n" + b
}

// indexOf returns the position of key in the mapping m, or -1. Keys sit at even positions.
func indexOf(m *yaml.Node, key string) int {
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func strNode(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

// flowList is a list in flow style, as in `extras: [btop]`.
func flowList(items []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	for _, s := range items {
		n.Content = append(n.Content, strNode(s))
	}
	return n
}

// withComments gives n the comments that were on old, so a changed value keeps them.
func withComments(n, old *yaml.Node) *yaml.Node {
	n.HeadComment, n.LineComment, n.FootComment = old.HeadComment, old.LineComment, old.FootComment
	return n
}

// rename is os.Rename. A test swaps it to check that a failed rename leaves no temp file.
var rename = os.Rename

// writeFile replaces path with data: a temp file in the same folder, synced, then renamed over
// the old file. The temp file is removed when anything fails.
func writeFile(dir, path string, data []byte) (err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, fileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	// CreateTemp makes the file 0600; the umask does not apply to Chmod, so this is exact.
	if err = tmp.Chmod(0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
