// Package repo reads a dotfiles repo from disk: its andre.yml, its packages and its profiles.
package repo

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

// File is the settings file at the root of a dotfiles repo.
const File = "andre.yml"

// ErrNoProfile is wrapped by errors about a profile name the repo does not have.
var ErrNoProfile = errors.New("no such profile")

// ErrNoInclude is wrapped by errors about a profile that includes a name the repo does not have.
// It is not ErrNoProfile: the profile asked for exists, and its include is the mistake.
var ErrNoInclude = errors.New("no such included profile")

// Profile is a named list of packages, plus the profiles it includes.
type Profile struct {
	Name     string
	Includes []string
	Packages []string
}

// Repo is a dotfiles repo as read from disk. It does not change when the disk does: open it again.
type Repo struct {
	Root        string // absolute, the folder with andre.yml
	PackagesDir string // absolute
	Ignore      []string
	Profiles    []Profile // in file order
	Packages    []string  // folder names in PackagesDir, sorted, without dot-folders
	BadNames    []string  // folder names andre.yml cannot use, sorted: they are not in Packages

	hasFile bool   // andre.yml was there
	raw     []byte // its bytes, so an Edit changes only what it must and sees a change on disk
}

// settings is the top of andre.yml. Profiles stay a node: they are read by hand for file order
// and line numbers, which strict decoding does not give.
type settings struct {
	Packages string    `yaml:"packages"`
	Ignore   yaml.Node `yaml:"ignore"`
	Profiles yaml.Node `yaml:"profiles"`
}

// Open reads the dotfiles repo in root. Without andre.yml, every folder in root is a package.
func Open(root string) (*Repo, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("open repo %s: %w", root, err)
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("open repo %s: %w", root, err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("open repo %s: not a folder", root)
	}
	r := &Repo{Root: abs, PackagesDir: abs}
	path := filepath.Join(abs, File)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		// A dangling symlink exists but cannot be read: that is an error, not "no file".
		if _, err := os.Lstat(path); err == nil {
			return nil, fmt.Errorf("read %s: a symlink to a missing file: point it at andre.yml or remove it", path)
		}
		if _, err := os.Lstat(filepath.Join(abs, "andre.yaml")); err == nil {
			return nil, fmt.Errorf("%s: andre reads andre.yml only: rename this file to andre.yml", filepath.Join(abs, "andre.yaml"))
		}
		return r.list()
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	r.hasFile, r.raw = true, data
	s, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	r.Profiles, r.Ignore = s.Profiles, s.Ignore
	// The repo is shared between machines, so its packages must stay inside it.
	if !filepath.IsLocal(s.Packages) {
		return nil, fmt.Errorf("%s: packages %q must be a folder inside the repo", path, s.Packages)
	}
	r.PackagesDir = filepath.Join(abs, s.Packages)
	fi, err = os.Stat(r.PackagesDir)
	if err != nil {
		return nil, fmt.Errorf("%s: packages %q: %w", path, s.Packages, err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s: packages %q is not a folder", path, s.Packages)
	}
	// IsLocal above checks the text only; a symlink in the path is seen once it is resolved.
	rootReal, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("open repo %s: %w", root, err)
	}
	pkgsReal, err := filepath.EvalSymlinks(r.PackagesDir)
	if err != nil {
		return nil, fmt.Errorf("%s: packages %q: %w", path, s.Packages, err)
	}
	if rel, err := filepath.Rel(rootReal, pkgsReal); err != nil || !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("%s: packages %q leads outside the repo through a symlink", path, s.Packages)
	}
	return r.list()
}

// Raw is andre.yml as Open read it, nil without one.
func (r *Repo) Raw() []byte { return bytes.Clone(r.raw) }

// list fills Packages from the folders of PackagesDir. A symlink is not a package: it would
// link files from outside the repo. A folder andre.yml cannot name goes to BadNames.
func (r *Repo) list() (*Repo, error) {
	entries, err := os.ReadDir(r.PackagesDir)
	if err != nil {
		return nil, fmt.Errorf("list packages in %s: %w", r.PackagesDir, err)
	}
	for _, e := range entries {
		switch {
		case !e.IsDir() || strings.HasPrefix(e.Name(), "."):
		case ValidName(e.Name()):
			r.Packages = append(r.Packages, e.Name())
		default:
			r.BadNames = append(r.BadNames, e.Name())
		}
	}
	return r, nil
}

// Profile returns the profile with that name.
func (r *Repo) Profile(name string) (Profile, bool) {
	i := slices.IndexFunc(r.Profiles, func(p Profile) bool { return p.Name == name })
	if i < 0 {
		return Profile{}, false
	}
	return r.Profiles[i], true
}

// Entry is a package a profile leads to. From is the profile that lists it; Missing is true when
// the repo has no such package.
type Entry struct {
	Package string
	From    string
	Missing bool
}

// Resolve lists the packages of a profile: its own first, then each include in order, depth
// first. A package listed twice keeps its first place.
func (r *Repo) Resolve(name string) ([]Entry, error) {
	if _, ok := r.Profile(name); !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoProfile, name)
	}
	var out []Entry
	seen := map[string]bool{}
	// A profile reached twice (a diamond) is walked once: its packages already have their place.
	done := map[string]bool{}
	var walk func(name string, path []string) error
	walk = func(name string, path []string) error {
		p, _ := r.Profile(name)
		path = append(path, name)
		for _, pkg := range p.Packages {
			if seen[pkg] {
				continue
			}
			seen[pkg] = true
			out = append(out, Entry{Package: pkg, From: name, Missing: !slices.Contains(r.Packages, pkg)})
		}
		for _, inc := range p.Includes {
			if _, ok := r.Profile(inc); !ok {
				return fmt.Errorf("profile %q includes %q: %w", name, inc, ErrNoInclude)
			}
			if slices.Contains(path, inc) {
				return fmt.Errorf("profiles include each other: %s", strings.Join(append(slices.Clone(path), inc), " → "))
			}
			if done[inc] {
				continue
			}
			if err := walk(inc, path); err != nil {
				return err
			}
		}
		done[name] = true
		return nil
	}
	if err := walk(name, nil); err != nil {
		return nil, err
	}
	return out, nil
}

// ValidName says whether a profile or package name can appear in andre.yml and in a path.
func ValidName(name string) bool {
	return name != "" && !strings.HasPrefix(name, ".") && !strings.HasPrefix(name, "-") &&
		!strings.ContainsAny(name, `/\`) && utf8.ValidString(name) &&
		strings.TrimSpace(name) == name && utf8.RuneCountInString(name) <= 64 &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// ValidNewName is ValidName for a name that is being given: it has no comma, since lists of names are
// written with commas. A name that is there already keeps working.
func ValidNewName(name string) bool { return ValidName(name) && !strings.Contains(name, ",") }

// content is what andre.yml says.
type content struct {
	Packages string
	Ignore   []string
	Profiles []Profile
}

// parse reads and checks andre.yml. Open and Edit share it, so an edit is judged as Open will.
func parse(data []byte) (content, error) {
	s, err := decodeSettings(data)
	if err != nil {
		return content{}, err
	}
	c := content{Packages: s.Packages}
	if c.Profiles, err = profilesOf(s.Profiles); err != nil {
		return content{}, err
	}
	if c.Ignore, err = ignoreOf(s.Ignore); err != nil {
		return content{}, err
	}
	if c.Packages == "" {
		c.Packages = "."
	}
	return c, nil
}

// decodeSettings reads andre.yml. An empty file has no settings; a second document is an error.
func decodeSettings(data []byte) (settings, error) {
	var s settings
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(&s)
	if errors.Is(err, io.EOF) {
		return settings{}, nil
	}
	if err != nil {
		return settings{}, PlainYAML(err)
	}
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case errors.Is(err, io.EOF):
		return s, nil
	case err != nil:
		return settings{}, err
	default:
		return settings{}, errors.New("more than one YAML document")
	}
}

// unknownKey is what yaml says about a key that the settings do not have, with a Go type in it.
var unknownKey = regexp.MustCompile(`^field (.+) not found in type \S+$`)

// PlainYAML words the errors of strict decoding for people: "line 6: unknown key bad".
func PlainYAML(err error) error {
	var all *yaml.LoadErrors
	if !errors.As(err, &all) {
		return err
	}
	lines := make([]string, len(all.Errors))
	for i, e := range all.Errors {
		lines[i] = fmt.Sprintf("line %d: %s", e.Mark.Line, unknownKey.ReplaceAllString(e.Message, "unknown key $1"))
	}
	return errors.New(strings.Join(lines, "; "))
}

// profilesOf reads the profiles in file order, checking names and keys as it goes.
func profilesOf(n yaml.Node) ([]Profile, error) {
	if n.Kind == 0 || n.ShortTag() == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, lineErr(&n, "profiles must be a map of name to settings")
	}
	var out []Profile
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		p, err := profileOf(key, n.Content[i+1])
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out, func(q Profile) bool { return q.Name == p.Name }) {
			return nil, lineErr(key, "profile %q is defined twice", p.Name)
		}
		out = append(out, p)
	}
	return out, nil
}

func profileOf(key, val *yaml.Node) (Profile, error) {
	if key.Kind != yaml.ScalarNode || !ValidName(key.Value) {
		return Profile{}, lineErr(key, "bad profile name %q", key.Value)
	}
	p := Profile{Name: key.Value}
	if val.ShortTag() == "!!null" {
		return p, nil
	}
	if val.Kind != yaml.MappingNode {
		return Profile{}, lineErr(key, "profile %q must be a map", p.Name)
	}
	var err error
	// yaml.Node keeps a repeated key, and the second would silently replace the first.
	seen := map[string]bool{}
	for i := 0; i < len(val.Content); i += 2 {
		k, v := val.Content[i], val.Content[i+1]
		if seen[k.Value] {
			return Profile{}, lineErr(k, "key %q repeated in profile %q: keep one", k.Value, p.Name)
		}
		seen[k.Value] = true
		switch k.Value {
		case "includes":
			p.Includes, err = namesOf(v)
		case "packages":
			p.Packages, err = namesOf(v)
		default:
			return Profile{}, lineErr(k, "unknown key %q in profile %q", k.Value, p.Name)
		}
		if err != nil {
			return Profile{}, err
		}
	}
	return p, nil
}

// ignoreOf reads the ignore list. Each item must be a string: an unquoted pattern such as #* is
// a YAML comment or a tag, and would be dropped or changed without a word.
func ignoreOf(n yaml.Node) ([]string, error) {
	if n.Kind == 0 || n.ShortTag() == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, lineErr(&n, "ignore must be a list of quoted patterns")
	}
	var out []string
	for _, item := range n.Content {
		if item.Kind != yaml.ScalarNode || item.ShortTag() != "!!str" {
			return nil, lineErr(item, "ignore item is not a string: quote it")
		}
		if item.Value == "" {
			return nil, lineErr(item, "ignore item is empty: remove it")
		}
		out = append(out, item.Value)
	}
	return out, nil
}

// namesOf reads a list of profile or package names.
func namesOf(n *yaml.Node) ([]string, error) {
	if n.ShortTag() == "!!null" {
		return nil, nil
	}
	if n.Kind != yaml.SequenceNode {
		return nil, lineErr(n, "must be a list of names")
	}
	var out []string
	for _, item := range n.Content {
		if item.Kind != yaml.ScalarNode || !ValidName(item.Value) {
			return nil, lineErr(item, "bad name %q", item.Value)
		}
		out = append(out, item.Value)
	}
	return out, nil
}

func lineErr(n *yaml.Node, format string, args ...any) error {
	return fmt.Errorf("line %d: %s", n.Line, fmt.Sprintf(format, args...))
}
