package link

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// chunk is how much of two files is compared at a time.
const chunk = 32 << 10

// classify sets f.State and what goes with it. Nothing is written.
func classify(f *File, pkgDir, home, rootReal string) error {
	f.State, f.At, f.Via, f.Foreign, f.Ours, f.Why = Linked, "", "", false, false, ""
	if err := findState(f, pkgDir, home); err != nil {
		return err
	}
	at := f.Target
	if f.At != "" {
		at = f.At
	}
	dest, err := os.Readlink(at)
	if err != nil {
		return nil // not a link
	}
	switch in, ok := inRepo(at, dest, rootReal); {
	case f.State == Conflict && at == f.Target:
		f.Ours = ok
	case f.State == Conflict:
		// A folder link that works may be another package's: only a dead one is free to go.
		_, f.Ours = staleLink(at, home, rootReal)
	case ok:
		if name, _, _ := strings.Cut(in, "/"); name != filepath.Base(pkgDir) && !sameFolder(filepath.Join(rootReal, name), pkgDir) {
			f.Via = name
		}
	case f.State == Linked || f.State == Folded:
		f.Foreign, f.Why = true, "a link to "+dest
	}
	return nil
}

// sameFolder finds two spellings of one name, as on a Mac: a package renamed from bash to Bash keeps
// its links. A link to a package's folder is another package. Tests act out such a disk.
var sameFolder = func(a, b string) bool {
	fa, errA := os.Lstat(a)
	fb, errB := os.Lstat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// inRepo reports whether the link at path, written as dest, leads into the packages folder, and
// where in it. The folders on the way are resolved as the system does; the last name is not, since
// a package's file can be a link itself. A way through another link of the user is not into the repo.
func inRepo(path, dest, rootReal string) (string, bool) {
	linkDir, ok, err := realFolder(filepath.Dir(path))
	if err != nil || !ok {
		return "", false
	}
	abs := strings.TrimRight(dest, "/")
	if !filepath.IsAbs(dest) {
		abs = linkDir + "/" + abs
	}
	if abs == "" {
		return "", false
	}
	dir, base := splitLast(abs)
	if base == "" || base == "." || base == ".." {
		return "", false
	}
	folder, ok, err := resolvePath(dir)
	if err != nil || !ok || entersByLink(dir, rootReal) {
		return "", false
	}
	return strings.CutPrefix(filepath.Join(folder, base), rootReal+"/")
}

// findState sets f.State from what is in the home, the way stow would walk it: the parents
// of the target from the top down, then the target itself.
func findState(f *File, pkgDir, home string) error {
	names := strings.Split(f.Rel, "/")
	at, src := home, pkgDir
	for _, name := range names[:len(names)-1] {
		at, src = filepath.Join(at, name), filepath.Join(src, name)
		fi, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			f.State = Missing
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", at, err)
		}
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			same, err := sameFile(at, src)
			if f.original != "" && errors.Is(err, fs.ErrNotExist) {
				same, err = false, nil // the package gets this folder with the copy
			}
			if err != nil {
				return err
			}
			if same {
				f.State, f.At = Folded, at
				return nil
			}
			// stow does not go through a link it does not own.
			return conflictLink(f, at)
		case !fi.IsDir():
			conflict(f, at, "a file where a folder is needed")
			return nil
		}
	}
	return classifyTarget(f)
}

func classifyTarget(f *File) error {
	fi, err := os.Lstat(f.Target)
	if errors.Is(err, fs.ErrNotExist) {
		f.State = Missing
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", f.Target, err)
	}
	read := os.Lstat
	if f.original != "" { // the copy of a link has the content behind it
		read = os.Stat
	}
	srcInfo, err := read(f.content())
	if err != nil {
		return fmt.Errorf("read %s: %w", f.content(), err)
	}
	switch mode := fi.Mode(); {
	case mode&fs.ModeSymlink != 0:
		return classifyLink(f, srcInfo)
	case mode.IsDir():
		conflict(f, f.Target, "a folder")
	case mode.IsRegular():
		// A copy of a link is never the package's file, even when the bytes match.
		if srcInfo.Mode()&fs.ModeSymlink != 0 {
			conflict(f, f.Target, "a different file")
			return nil
		}
		same, err := sameBytes(f.Target, f.content())
		if err != nil {
			return err
		}
		if same {
			f.State = Same
		} else {
			conflict(f, f.Target, "a different file")
		}
	default:
		conflict(f, f.Target, "a special file")
	}
	return nil
}

func classifyLink(f *File, srcInfo fs.FileInfo) error {
	dest, err := os.Readlink(f.Target)
	if err != nil {
		return fmt.Errorf("read link %s: %w", f.Target, err)
	}
	var same bool
	if f.original != "" {
		// No link leads to a copy that is still to be made, though its text can name the place.
		same, err = samePath(f.Target, dest, f.Source)
		if errors.Is(err, fs.ErrNotExist) {
			same, err = false, nil
		}
	} else if srcInfo.Mode().IsRegular() {
		// The file the link really opens is compared, not its text: links on the way count.
		same, err = sameFile(f.Target, f.Source)
	} else {
		// Source is a link itself, and Stat would follow it, so the paths are compared.
		same, err = samePath(f.Target, dest, f.Source)
	}
	if err != nil {
		return err
	}
	if same {
		f.State = Linked
		return nil
	}
	conflict(f, f.Target, "a link to "+dest)
	return nil
}

func conflict(f *File, at, why string) {
	f.State, f.At, f.Why = Conflict, at, why
}

func conflictLink(f *File, at string) error {
	dest, err := os.Readlink(at)
	if err != nil {
		return fmt.Errorf("read link %s: %w", at, err)
	}
	conflict(f, at, "a link to "+dest)
	return nil
}

// sameFile reports whether the link at resolves to the same file or folder as src. A link
// that leads nowhere, or loops, is not the same.
func sameFile(at, src string) (bool, error) {
	a, err := os.Stat(at)
	if gone(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", at, err)
	}
	b, err := os.Stat(src)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", src, err)
	}
	return os.SameFile(a, b), nil
}

// samePath reports whether the link at, written as dest, names the path src. The folder of
// the link and the folder of dest are resolved first, as the system does, then the last names
// are compared.
func samePath(at, dest, src string) (bool, error) {
	linkDir, ok, err := realFolder(filepath.Dir(at))
	if err != nil || !ok {
		return false, err
	}
	abs := dest
	if !filepath.IsAbs(dest) {
		abs = linkDir + "/" + dest
	}
	dir, base := splitLast(abs)
	if base != filepath.Base(src) {
		return false, nil
	}
	destDir, ok, err := realFolder(dir)
	if err != nil || !ok {
		return false, err
	}
	srcDir, err := filepath.EvalSymlinks(filepath.Dir(src))
	if err != nil {
		return false, fmt.Errorf("read %s: %w", src, err)
	}
	return destDir == srcDir, nil
}

// realFolder resolves a folder the way the system does. ok is false when it is missing, is
// not a folder, or its links loop.
func realFolder(dir string) (string, bool, error) {
	fi, err := os.Stat(dir)
	if gone(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return "", false, nil
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false, fmt.Errorf("read %s: %w", dir, err)
	}
	return resolved, true, nil
}

// entersByLink reports whether the absolute path p gets into the packages folder by a link that
// leads to something in it. andre and stow never write such a link: it is the user's. One to the
// packages folder itself, or to a folder above it, is only another name for the repo, and a link
// that is in the packages folder is the repo's own.
func entersByLink(p, rootReal string) bool {
	for i := 1; i <= len(p); i++ {
		if i < len(p) && p[i] != '/' {
			continue
		}
		fi, err := os.Lstat(p[:i])
		if err != nil {
			return false // nothing from here on exists
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		to, err := filepath.EvalSymlinks(p[:i])
		if err != nil || !inside(rootReal, to) {
			continue
		}
		dir, _ := splitLast(p[:i])
		if from, err := filepath.EvalSymlinks(dir); err != nil || (from != rootReal && !inside(rootReal, from)) {
			return true
		}
	}
	return false
}

// resolvePath resolves an absolute path as far as it exists, the way the system does, and
// appends the names after that as written. ok is false when those names are not plain, or a
// link on the way loops or leads nowhere: its place may be on a disk that is not mounted.
func resolvePath(p string) (string, bool, error) {
	names := strings.Split(p, "/")
	for k := len(names); k >= 1; k-- {
		prefix := strings.Join(names[:k], "/")
		if prefix == "" {
			prefix = "/"
		}
		_, err := os.Stat(prefix)
		if errors.Is(err, syscall.ELOOP) {
			return "", false, nil
		}
		if missing(err) {
			if _, err := os.Lstat(prefix); err == nil {
				return "", false, nil
			}
			continue
		}
		if err != nil {
			return "", false, fmt.Errorf("read %s: %w", prefix, err)
		}
		resolved, err := filepath.EvalSymlinks(prefix)
		if err != nil {
			return "", false, fmt.Errorf("read %s: %w", prefix, err)
		}
		rest := names[k:]
		if slices.Contains(rest, ".") || slices.Contains(rest, "..") {
			return "", false, nil
		}
		return filepath.Join(append([]string{resolved}, rest...)...), true, nil
	}
	return "", false, nil
}

// splitLast cuts an absolute path at its last slash, without cleaning it: ".." counts only
// after the links before it are followed.
func splitLast(p string) (dir, base string) {
	i := strings.LastIndexByte(p, '/')
	if i == 0 {
		return "/", p[1:]
	}
	return p[:i], p[i+1:]
}

// sameBytes compares two regular files: sizes first, then chunks, stopping at the first difference.
func sameBytes(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", a, err)
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", b, err)
	}
	defer fb.Close()
	return sameContent(fa, fb)
}

// sameContent compares two open files from where they are.
func sameContent(fa, fb *os.File) (bool, error) {
	a, b := fa.Name(), fb.Name()
	ia, err := fa.Stat()
	if err != nil {
		return false, fmt.Errorf("read %s: %w", a, err)
	}
	ib, err := fb.Stat()
	if err != nil {
		return false, fmt.Errorf("read %s: %w", b, err)
	}
	if ia.Size() != ib.Size() {
		return false, nil
	}
	bufA, bufB := make([]byte, chunk), make([]byte, chunk)
	for {
		na, errA := io.ReadFull(fa, bufA)
		nb, errB := io.ReadFull(fb, bufB)
		if !atEnd(errA) && errA != nil {
			return false, fmt.Errorf("read %s: %w", a, errA)
		}
		if !atEnd(errB) && errB != nil {
			return false, fmt.Errorf("read %s: %w", b, errB)
		}
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false, nil
		}
		if atEnd(errA) {
			return true, nil
		}
	}
}

// atEnd reports whether a read reached the end of its file.
func atEnd(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// missing reports whether a path does not exist, including a path through a file.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// gone reports whether a path leads nowhere: it is missing, or its links loop.
func gone(err error) bool {
	return missing(err) || errors.Is(err, syscall.ELOOP)
}

// maxWalk is how many folders below those of the packages are searched for stale links.
const maxWalk = 1000

// stale finds the links in the home that andre or stow would have made, whose file is gone. It
// looks in the home, in the real folders of the files, in dirs, and below the folders of the files
// that are two levels deep or more: a package may have lost its last file there. Folders reached
// through a link are not entered, and a link at a package file's own place is a Conflict, not stale.
func stale(home, rootReal string, files []File, dirs []string) ([]Stale, error) {
	own := map[string]bool{}
	used := map[string]bool{home: true}
	for _, f := range files {
		own[f.Target] = true
		if err := realFolders(home, filepath.Dir(f.Target), used); err != nil {
			return nil, err
		}
	}
	var out []Stale
	look := func(dir string) ([]fs.DirEntry, error) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			if e.Type()&fs.ModeSymlink == 0 || own[path] {
				continue
			}
			if s, ok := staleLink(path, home, rootReal); ok {
				out = append(out, s)
			}
		}
		return entries, nil
	}

	seen := maps.Clone(used)
	var below []string
	addBelow := func(dir string, entries []fs.DirEntry) {
		for _, e := range entries {
			sub := filepath.Join(dir, e.Name())
			if len(below) < maxWalk && e.IsDir() && !seen[sub] {
				seen[sub] = true
				below = append(below, sub)
			}
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(used)) {
		entries, err := look(dir)
		if err != nil {
			return nil, err
		}
		if strings.Contains(strings.TrimPrefix(dir, home+"/"), "/") && dir != home {
			addBelow(dir, entries)
		}
	}
	// No package uses the folders from here on, so one that cannot be read does not stop the scan.
	for i := 0; i < len(below); i++ {
		if real, err := filepath.EvalSymlinks(below[i]); err != nil || real == rootReal {
			continue
		}
		if entries, err := look(below[i]); err == nil {
			addBelow(below[i], entries)
		}
	}
	for _, dir := range dirs {
		dir = filepath.Clean(dir)
		if seen[dir] || !inside(home, dir) {
			continue
		}
		seen[dir] = true
		found := map[string]bool{}
		if err := realFolders(home, dir, found); err == nil && found[dir] {
			look(dir)
		}
	}
	slices.SortFunc(out, func(a, b Stale) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// realFolders adds the folders from below home down to dir to found. It ends at the first one that
// is missing or is not a real folder.
func realFolders(home, dir string, found map[string]bool) error {
	rel, err := filepath.Rel(home, dir)
	if err != nil || rel == "." {
		return err
	}
	at := home
	for _, name := range strings.Split(rel, "/") {
		at = filepath.Join(at, name)
		fi, err := os.Lstat(at)
		if missing(err) || (err == nil && !fi.IsDir()) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", at, err)
		}
		found[at] = true
	}
	return nil
}

// staleLink says whether the link at path is stale. It is when its file is
// gone and it names rootReal/<package>/<rel>, rel being the link's path in the home. A link
// that loops is not stale: the scan reports it as a Conflict. Nor is one that cannot be followed,
// such as a link into a folder of another user: the home may hold any link, and none of them may
// stop the scan.
func staleLink(path, home, rootReal string) (Stale, bool) {
	if _, err := os.Stat(path); !missing(err) {
		return Stale{}, false
	}
	dest, err := os.Readlink(path)
	if err != nil {
		return Stale{}, false
	}
	linkDir, ok, err := realFolder(filepath.Dir(path))
	if err != nil || !ok {
		return Stale{}, false
	}
	abs := dest
	if !filepath.IsAbs(dest) {
		abs = linkDir + "/" + dest
	}
	resolved, ok, err := resolvePath(abs)
	if err != nil || !ok || entersByLink(abs, rootReal) {
		return Stale{}, false
	}
	inside, found := strings.CutPrefix(resolved, rootReal+"/")
	if !found {
		return Stale{}, false
	}
	_, under, found := strings.Cut(inside, "/")
	rel, err := filepath.Rel(home, path)
	if err != nil || !found || under != filepath.ToSlash(rel) {
		return Stale{}, false
	}
	return Stale{Path: path, Dest: resolved}, true
}
