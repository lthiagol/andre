package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"andre/internal/link"
)

// Entry is one file or folder of a source, as the Files tab lists it.
type Entry struct {
	Name, Path string
	Rel        string // slash-separated: from the home, or from the listed folder when that is elsewhere
	Dir, Link  bool   // a link to a folder is both
	Size       int64
	Mod        time.Time
	Package    string     // the package that has it, "" when none does
	State      link.State // only with a Package
	Junk       string     // what kind of junk it is, "" when it is none
	Secret     string     // why it may be a secret, "" when it does not look like one
}

// List lists one folder, folders first. Without all it leaves out caches, history and sockets, and
// in the home itself everything that is not a dotfile. What belongs to andre itself is never listed.
func (a App) List(ctx context.Context, s *Snapshot, dir string, all bool) (_ []Entry, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	dir = filepath.Clean(a.Paths.Expand(dir))
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%s is not a full path: start it with / or ~/", dir)
	}
	found, err := os.ReadDir(dir)
	if err != nil {
		return nil, cannotOpen(dir, err)
	}
	home := filepath.Clean(a.Paths.Home)
	atHome := sameEnd(dir, home)
	if atHome {
		dir = home
	}
	base := dir
	if within(home, dir) {
		base = home
	}
	owners := s.owners()
	var out []Entry
	var files []string
	for _, d := range found {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := Entry{Name: d.Name(), Path: filepath.Join(dir, d.Name()), Dir: d.IsDir()}
		if a.isOwn(e.Path) || a.onlyOwn(e.Path) {
			continue
		}
		fi, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue // it went away just now
		}
		if err != nil {
			return nil, cannotOpen(e.Path, err)
		}
		e.Link = fi.Mode()&fs.ModeSymlink != 0
		if e.Link {
			// A link that leads nowhere is listed as itself.
			if real, err := os.Stat(e.Path); err == nil {
				fi, e.Dir = real, real.IsDir()
			}
		}
		e.Mod = fi.ModTime()
		if fi.Mode().IsRegular() {
			e.Size = fi.Size()
		}
		e.Junk = junk(e.Name, e.Dir)
		special := !e.Dir && !fi.Mode().IsRegular() && fi.Mode()&fs.ModeSymlink == 0
		if special && e.Junk == "" {
			e.Junk = "a socket, pipe or device"
		}
		if !all && (e.Junk != "" || (atHome && !strings.HasPrefix(e.Name, "."))) {
			continue
		}
		rel, err := filepath.Rel(base, e.Path)
		if err != nil {
			return nil, err
		}
		e.Rel = filepath.ToSlash(rel)
		if f, ok := owners[e.Path]; ok {
			e.Package, e.State = f.Package, f.State
		}
		if fi.Mode().IsRegular() {
			files = append(files, e.Path)
		}
		out = append(out, e)
	}
	secrets, err := a.secretsIn(ctx, s, files)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Secret = secrets[out[i].Path]
	}
	slices.SortStableFunc(out, func(x, y Entry) int {
		if x.Dir != y.Dir {
			if x.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(x.Name, y.Name)
	})
	return out, nil
}

// isOwn says whether path is andre's own state or config folder, or in one.
func (a App) isOwn(path string) bool {
	return slices.ContainsFunc([]string{a.Paths.State, a.Paths.Config}, func(own string) bool {
		return own != "" && (path == own || within(own, path))
	})
}

// onlyOwn says whether a folder is there for andre's own folders and nothing else.
func (a App) onlyOwn(dir string) bool {
	if !within(dir, a.Paths.State) && !within(dir, a.Paths.Config) {
		return false
	}
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0 && !slices.ContainsFunc(entries, func(d fs.DirEntry) bool {
		path := filepath.Join(dir, d.Name())
		return !a.isOwn(path) && !a.onlyOwn(path)
	})
}

// FolderSize counts the files under a folder, without andre's own, and stops at limit: more then
// says so. It goes into no linked folder, and passes over what it cannot read: the number is only
// shown.
func (a App) FolderSize(ctx context.Context, dir string, limit int) (files int, size int64, more bool, err error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return 0, 0, false, err
	}
	err = filepath.WalkDir(real, func(path string, d fs.DirEntry, err error) error {
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case err != nil:
			return nil
		case d.IsDir():
			// By its path as asked for: andre's own are known by that, also when the home is behind a link.
			if a.isOwn(filepath.Join(dir, strings.TrimPrefix(path, real))) {
				return fs.SkipDir
			}
			return nil
		case files == limit:
			more = true
			return fs.SkipAll
		}
		files++
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			size += fi.Size()
		}
		return nil
	})
	return files, size, more, err
}

// sourcesMax is how many sources are remembered.
const sourcesMax = 5

func (a App) sourcesFile() string { return filepath.Join(a.Paths.State, "sources") }

// Sources are the folders that files were last taken from, the newest first. A file that cannot be
// read is none: they only save some typing.
func (a App) Sources() []string {
	data, err := os.ReadFile(a.sourcesFile())
	if err != nil {
		return nil
	}
	var all []string
	if json.Unmarshal(data, &all) != nil {
		return nil
	}
	all = slices.DeleteFunc(unique(all), func(dir string) bool { return !filepath.IsAbs(dir) })
	return all[:min(len(all), sourcesMax)]
}

// UsedSource remembers a folder as the newest source.
func (a App) UsedSource(dir string) (err error) {
	defer a.short(&err)
	all := unique(append([]string{dir}, a.Sources()...))
	data, err := json.Marshal(all[:min(len(all), sourcesMax)])
	if err != nil {
		return err
	}
	if err := os.MkdirAll(a.Paths.State, 0o700); err != nil {
		return err
	}
	tmp := tempName(a.sourcesFile())
	if err := writeFresh(tmp, bytes.NewReader(data), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.sourcesFile()); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// Names calls each with the names in a folder, in no order, until it says false. It looks at nothing
// but the names. dir is false for a link.
func (a App) Names(dir string, each func(name string, dir bool) bool) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(256)
		for _, e := range entries {
			if !each(e.Name(), e.IsDir()) {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// owners finds the package file of a path: its place in the home, a linked folder on the way, or
// the file in the repo. Of several packages the linked one counts, then one that belongs here.
func (s *Snapshot) owners() map[string]link.File {
	out := map[string]link.File{}
	rank := func(f link.File) int {
		switch {
		case f.State == link.Linked || f.State == link.Folded:
			return 0
		case s.pkg(f.Package).Here != "":
			return 1
		}
		return 2
	}
	ranks := map[string]int{}
	add := func(path string, f link.File, r int) {
		if old, ok := ranks[path]; !ok || r < old {
			out[path], ranks[path] = f, r
		}
	}
	for _, p := range s.Packages {
		for _, f := range p.Files {
			r := rank(f)
			add(f.Target, f, r)
			add(f.Source, f, r)
			if f.State == link.Folded {
				add(f.At, f, r)
			}
		}
	}
	return out
}

// cannotOpen words an error about a file or folder that the user chose.
func cannotOpen(path string, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s is not there: choose another one (%w)", path, fs.ErrNotExist)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("you have no permission to open %s: change that, or choose another one (%w)", path, fs.ErrPermission)
	case errors.Is(err, syscall.ENOTDIR):
		return fmt.Errorf("%s is not a folder: choose a folder", path)
	case errors.Is(err, syscall.ELOOP):
		return fmt.Errorf("%s is a link that leads back to itself: choose another one", path)
	}
	return fmt.Errorf("cannot open %s: %w", path, err)
}

// SecretIn says why a file may be a secret, or "". It reads all of it, so that its text can be shown
// after a "". What is no regular file is not one.
func (a App) SecretIn(ctx context.Context, path string) (_ string, err error) {
	defer a.short(&err)
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return "", nil
	}
	return secretAt(ctx, strings.TrimPrefix(filepath.ToSlash(realPath(path)), "/"), path)
}

// Same says whether two regular files have the same bytes. It reads both a piece at a time, and stops
// at the first difference.
func (a App) Same(x, y string) (_ bool, err error) {
	defer a.short(&err)
	fx, _, err := openRegular(x)
	if err != nil {
		return false, cannotOpen(x, err)
	}
	defer fx.Close()
	fy, _, err := openRegular(y)
	if err != nil {
		return false, cannotOpen(y, err)
	}
	defer fy.Close()
	bx, by := make([]byte, 32<<10), make([]byte, 32<<10)
	for {
		nx, errx := io.ReadFull(fx, bx)
		ny, erry := io.ReadFull(fy, by)
		if errx != nil && !errors.Is(errx, io.ErrUnexpectedEOF) && !errors.Is(errx, io.EOF) {
			return false, cannotOpen(x, errx)
		}
		if erry != nil && !errors.Is(erry, io.ErrUnexpectedEOF) && !errors.Is(erry, io.EOF) {
			return false, cannotOpen(y, erry)
		}
		if nx != ny || !bytes.Equal(bx[:nx], by[:ny]) {
			return false, nil
		}
		if errx != nil { // both ended at the same byte, since they read the same
			return true, nil
		}
	}
}

// Preview is the start of a file, to show it.
type Preview struct {
	Path   string
	Text   []byte // empty for a binary file and for anything that is not a file
	Binary bool
	Cut    bool // the file goes on after Text
	Size   int64
	Mod    time.Time
	Mode   fs.FileMode // of what a link leads to; of the link itself when that is nothing
	Link   string      // where the link leads, as written; "" when it is none
}

// Preview reads at most limit bytes of a file. It never waits: a pipe or a device has no text.
func (a App) Preview(path string, limit int) (_ Preview, err error) {
	defer a.short(&err)
	path = a.Paths.Expand(path)
	fi, err := os.Lstat(path)
	if err != nil {
		return Preview{}, cannotOpen(path, err)
	}
	p := Preview{Path: path}
	if fi.Mode()&fs.ModeSymlink != 0 {
		if p.Link, err = os.Readlink(path); err != nil {
			return Preview{}, cannotOpen(path, err)
		}
		if real, err := os.Stat(path); err == nil {
			fi = real
		}
	}
	p.Size, p.Mod, p.Mode = fi.Size(), fi.ModTime(), fi.Mode()
	if !fi.Mode().IsRegular() {
		return p, nil
	}
	f, fi, err := openRegular(path)
	if err != nil {
		return Preview{}, cannotOpen(path, err)
	}
	defer f.Close()
	p.Size, p.Mod, p.Mode = fi.Size(), fi.ModTime(), fi.Mode()
	limit = max(limit, 0)
	text, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return Preview{}, cannotOpen(path, err)
	}
	if len(text) > limit {
		p.Cut = true
		text = text[:limit]
		// Not in the middle of a character.
		for i := 1; i < utf8.UTFMax && i <= len(text); i++ {
			if tail := text[len(text)-i:]; utf8.RuneStart(tail[0]) {
				if !utf8.FullRune(tail) {
					text = text[:len(text)-i]
				}
				break
			}
		}
	}
	if bytes.IndexByte(text, 0) >= 0 || !utf8.Valid(text) {
		p.Binary = true
		return p, nil
	}
	p.Text = text
	return p, nil
}
