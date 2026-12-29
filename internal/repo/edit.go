package repo

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrChanged is wrapped by Save when andre.yml is no longer the file Open read.
var ErrChanged = errors.New("andre.yml changed on disk: open the repo again")

// rename is os.Rename. A test swaps it to act out a failure or another disk.
var rename = os.Rename

// Edit is a set of changes to one opened repo. Nothing is written until Save. A method that
// returns an error changed nothing.
type Edit struct {
	repo *Repo
	text []byte  // the new andre.yml so far
	want content // what text must say
	err  error   // the file Open read does not parse; only a Repo not made by Open gets here
}

// Edit starts a set of changes. Without an andre.yml, Save makes one.
func (r *Repo) Edit() *Edit {
	e := &Edit{repo: r, text: bytes.Clone(r.raw)}
	if !r.hasFile {
		e.text = []byte("packages: .\n")
	}
	e.want, e.err = parse(e.text)
	return e
}

func (e *Edit) path() string { return filepath.Join(e.repo.Root, File) }

// change takes the new text and content when the text says exactly that content.
func (e *Edit) change(want content, edit func(text []byte) ([]byte, error)) error {
	if e.err != nil {
		return fmt.Errorf("%s: %w", e.path(), e.err)
	}
	text, err := edited(e.text, edit)
	if err == nil {
		err = says(text, want)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", e.path(), err)
	}
	e.text, e.want = text, want
	return nil
}

// says checks that text reads as want.
func says(text []byte, want content) error {
	got, err := parse(text)
	if err != nil {
		return fmt.Errorf("cannot make this change safely, edit the file by hand: %w", err)
	}
	same := got.Packages == want.Packages && slices.Equal(got.Ignore, want.Ignore) &&
		slices.EqualFunc(got.Profiles, want.Profiles, func(a, b Profile) bool {
			return a.Name == b.Name && slices.Equal(a.Includes, b.Includes) && slices.Equal(a.Packages, b.Packages)
		})
	if !same {
		return errors.New("cannot make this change safely: edit the file by hand")
	}
	return nil
}

func cloneProfiles(list []Profile) []Profile {
	out := slices.Clone(list)
	for i := range out {
		out[i].Includes = slices.Clone(out[i].Includes)
		out[i].Packages = slices.Clone(out[i].Packages)
	}
	return out
}

// next is a copy of the wanted content, to change.
func (e *Edit) next() content {
	c := e.want
	c.Ignore, c.Profiles = slices.Clone(c.Ignore), cloneProfiles(c.Profiles)
	return c
}

func (e *Edit) index(profile string) int {
	return slices.IndexFunc(e.want.Profiles, func(p Profile) bool { return p.Name == profile })
}

func (e *Edit) find(profile string) (int, error) {
	i := e.index(profile)
	if i < 0 {
		return 0, fmt.Errorf("%w: %q", ErrNoProfile, profile)
	}
	return i, nil
}

func checkName(kind, name string) error {
	if !ValidName(name) {
		return fmt.Errorf("bad %s name %q: use up to 64 visible characters, no slash, no space at either end, and no dot or dash at the start", kind, name)
	}
	return nil
}

// checkNewName is checkName for a name that is being given; see ValidNewName.
func checkNewName(kind, name string) error {
	if err := checkName(kind, name); err != nil {
		return err
	}
	if !ValidNewName(name) {
		return fmt.Errorf("bad %s name %q: no comma, it separates names in a list", kind, name)
	}
	return nil
}

func (e *Edit) checkNewProfile(name string) error {
	if err := checkNewName("profile", name); err != nil {
		return err
	}
	if e.index(name) >= 0 {
		return fmt.Errorf("profile %q exists: choose another name", name)
	}
	return nil
}

// AddProfile adds an empty profile at the end.
func (e *Edit) AddProfile(name string) error {
	if err := e.checkNewProfile(name); err != nil {
		return err
	}
	want := e.next()
	want.Profiles = append(want.Profiles, Profile{Name: name})
	return e.change(want, func(text []byte) ([]byte, error) { return addProfile(text, name) })
}

// RenameProfile renames a profile and every include of it.
func (e *Edit) RenameProfile(old, new string) error {
	i, err := e.find(old)
	if err != nil {
		return err
	}
	if old == new {
		return nil
	}
	if err := e.checkNewProfile(new); err != nil {
		return err
	}
	want := e.next()
	want.Profiles[i].Name = new
	for _, p := range want.Profiles {
		for j := range p.Includes {
			if p.Includes[j] == old {
				p.Includes[j] = new
			}
		}
	}
	return e.change(want, func(text []byte) ([]byte, error) { return renameProfile(text, old, new) })
}

// DeleteProfile removes a profile. It is refused while another profile includes it.
func (e *Edit) DeleteProfile(name string) error {
	i, err := e.find(name)
	if err != nil {
		return err
	}
	var users []string
	for _, p := range e.want.Profiles {
		if p.Name != name && slices.Contains(p.Includes, name) {
			users = append(users, p.Name)
		}
	}
	if len(users) > 0 {
		return fmt.Errorf("profile %q is included by %s: take it out there first", name, strings.Join(users, ", "))
	}
	want := e.next()
	want.Profiles = slices.Delete(want.Profiles, i, i+1)
	return e.change(want, func(text []byte) ([]byte, error) { return deleteProfile(text, i) })
}

// SetPackages sets the profile's own packages, not the inherited ones.
func (e *Edit) SetPackages(profile string, packages []string) error {
	i, err := e.find(profile)
	if err != nil {
		return err
	}
	for _, name := range packages {
		if err := checkName("package", name); err != nil {
			return err
		}
	}
	want := e.next()
	want.Profiles[i].Packages = slices.Clone(packages)
	return e.change(want, func(text []byte) ([]byte, error) {
		return setList(text, i, "packages", match(e.want.Profiles[i].Packages, packages))
	})
}

// SetIncludes sets the profiles this one includes. It refuses unknown ones and circles.
func (e *Edit) SetIncludes(profile string, includes []string) error {
	i, err := e.find(profile)
	if err != nil {
		return err
	}
	for _, name := range includes {
		if e.index(name) < 0 {
			return fmt.Errorf("profile %q includes %q: %w", profile, name, ErrNoInclude)
		}
	}
	want := e.next()
	want.Profiles[i].Includes = slices.Clone(includes)
	if path := circle(want.Profiles, profile); path != nil {
		return fmt.Errorf("profiles include each other: %s", strings.Join(path, " → "))
	}
	return e.change(want, func(text []byte) ([]byte, error) {
		return setList(text, i, "includes", match(e.want.Profiles[i].Includes, includes))
	})
}

// circle returns the way from a profile back to itself, or nil. Circles elsewhere in the file
// are not this edit's fault and do not stop it.
func circle(profiles []Profile, start string) []string {
	done := map[string]bool{}
	var walk func(name string, path []string) []string
	walk = func(name string, path []string) []string {
		path = append(slices.Clone(path), name)
		if len(path) > 1 && name == start {
			return path
		}
		if done[name] {
			return nil
		}
		done[name] = true
		for _, p := range profiles {
			if p.Name != name {
				continue
			}
			for _, inc := range p.Includes {
				if found := walk(inc, path); found != nil {
					return found
				}
			}
		}
		return nil
	}
	return walk(start, nil)
}

// RenamePackage renames a package in every list; the folder is RenamePackageDir's. A list that
// already has the new name keeps it once, at the first of the two places.
func (e *Edit) RenamePackage(old, new string) error {
	if old == new {
		return checkName("package", new)
	}
	if err := checkNewName("package", new); err != nil {
		return err
	}
	return e.eachList(old, func(list []string) []piece {
		var out []piece
		seen := false
		for i, name := range list {
			if name == old || name == new {
				if seen {
					continue
				}
				name, seen = new, true
			}
			out = append(out, piece{old: i, name: name})
		}
		return out
	})
}

// DropPackage takes a package out of every list.
func (e *Edit) DropPackage(name string) error {
	return e.eachList(name, func(list []string) []piece {
		var out []piece
		for i, item := range list {
			if item != name {
				out = append(out, piece{old: i, name: item})
			}
		}
		return out
	})
}

// eachList rewrites every package list that has name.
func (e *Edit) eachList(name string, f func(list []string) []piece) error {
	want := e.next()
	lists := map[int][]piece{}
	for i := range want.Profiles {
		p := &want.Profiles[i]
		if !slices.Contains(p.Packages, name) {
			continue
		}
		lists[i] = f(p.Packages)
		p.Packages = nil
		for _, it := range lists[i] {
			p.Packages = append(p.Packages, it.name)
		}
	}
	if len(lists) == 0 {
		return nil
	}
	return e.change(want, func(text []byte) ([]byte, error) {
		var err error
		for i := range want.Profiles {
			if list, ok := lists[i]; ok {
				if text, err = setList(text, i, "packages", list); err != nil {
					return nil, err
				}
			}
		}
		return text, nil
	})
}

// Preview is the repo as andre.yml would make it. The package folders are the ones Open saw.
func (e *Edit) Preview() (*Repo, error) {
	text, err := e.Text()
	if err != nil {
		return nil, err
	}
	r := *e.repo
	r.Ignore, r.Profiles = slices.Clone(e.want.Ignore), cloneProfiles(e.want.Profiles)
	r.Packages, r.BadNames = slices.Clone(r.Packages), slices.Clone(r.BadNames)
	r.hasFile, r.raw = true, text
	return &r, nil
}

// Text is the new andre.yml.
func (e *Edit) Text() ([]byte, error) {
	err := e.err
	if err == nil {
		err = says(e.text, e.want)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", e.path(), err)
	}
	return bytes.Clone(e.text), nil
}

// Save writes the new andre.yml in one step. It returns ErrChanged, and writes nothing, when the
// file is not the one Open read.
func (e *Edit) Save() error {
	text, err := e.Text()
	if err != nil {
		return err
	}
	path := e.path()
	if !e.repo.hasFile {
		if err := e.unchanged(path); err != nil {
			return err
		}
		return e.write(path, text, 0o644)
	}
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("save %s: %w", path, ErrChanged)
	}
	if err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	root, err := filepath.EvalSymlinks(e.repo.Root)
	if err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	if rel, err := filepath.Rel(root, real); err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("save %s: it is a symlink to %s, outside the repo: move the file into the repo", path, real)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("save %s: %w", path, ErrChanged)
	}
	if err := e.unchanged(real); err != nil {
		return err
	}
	if bytes.Equal(text, e.repo.raw) {
		return nil
	}
	return e.write(real, text, fi.Mode().Perm())
}

// unchanged returns ErrChanged when the file at path is not as Open found it.
func (e *Edit) unchanged(path string) error {
	if !e.repo.hasFile {
		_, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			err = ErrChanged
		}
		return fmt.Errorf("save %s: %w", path, err)
	}
	now, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !bytes.Equal(now, e.repo.raw) {
		err = ErrChanged
	}
	if err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	return nil
}

// write replaces path: a temp file beside it, synced, then renamed over it. The temp file is
// removed when anything fails.
func (e *Edit) write(path string, data []byte, mode fs.FileMode) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+File+".*.tmp")
	if err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	if err = tmp.Chmod(mode); err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	// Again, now that the slow part is over: an editor may have saved meanwhile.
	if err = e.unchanged(path); err != nil {
		return err
	}
	if !e.repo.hasFile {
		// A link, unlike a rename, does not replace a file that appeared right now.
		if err = os.Link(tmp.Name(), path); errors.Is(err, fs.ErrExist) {
			err = ErrChanged
			return fmt.Errorf("save %s: %w", path, err)
		} else if err == nil {
			_ = os.Remove(tmp.Name())
			_ = syncDir(filepath.Dir(path))
			return nil
		}
		// No hard links on this disk: the rename below will do.
	}
	if err = rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	// The new file is in place: a failed flush of the folder is not a failed save.
	_ = syncDir(filepath.Dir(path))
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
