package repo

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
	"syscall"
)

// NewPackage makes an empty package folder.
func (r *Repo) NewPackage(name string) error {
	if err := r.FreeName(name, ""); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(r.PackagesDir, name), 0o755); err != nil {
		return fmt.Errorf("new package %q: %w", name, err)
	}
	return nil
}

// FreeName checks that a package can get this name; not is the folder that is being renamed.
// Names that differ only in case count as the same: the repo is shared, and on a Mac they are.
func (r *Repo) FreeName(name, not string) error {
	check := checkNewName
	if name == not {
		check = checkName // it had the name before
	}
	if err := check("package", name); err != nil {
		return err
	}
	if r.PackagesDir == r.Root && (strings.EqualFold(name, File) || strings.EqualFold(name, "andre.yaml")) {
		return fmt.Errorf("package %q: that name is for andre's own file: choose another name", name)
	}
	entries, err := os.ReadDir(r.PackagesDir)
	if err != nil {
		return fmt.Errorf("list packages in %s: %w", r.PackagesDir, err)
	}
	for _, e := range entries {
		if e.Name() != not && strings.EqualFold(e.Name(), name) {
			return fmt.Errorf("package %q: %s exists: choose another name", name, filepath.Join(r.PackagesDir, e.Name()))
		}
	}
	return nil
}

// packageDir is the path of a package that must be a real folder. A folder with a name
// andre.yml cannot use is fine: renaming it is the way to fix it.
func (r *Repo) packageDir(name string) (string, fs.FileInfo, error) {
	if name == "" || strings.HasPrefix(name, ".") || filepath.Base(name) != name {
		return "", nil, fmt.Errorf("bad package name %q", name)
	}
	dir := filepath.Join(r.PackagesDir, name)
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", nil, fmt.Errorf("package %q: %w", name, err)
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return "", nil, fmt.Errorf("package %q: %s is a link: rename or remove it by hand", name, dir)
	}
	if !fi.IsDir() {
		return "", nil, fmt.Errorf("package %q: %s is not a folder", name, dir)
	}
	return dir, fi, nil
}

// RenamePackageDir renames a package's folder. It never overwrites.
func (r *Repo) RenamePackageDir(old, new string) error {
	from, was, err := r.packageDir(old)
	if err != nil {
		return err
	}
	if old == new {
		return nil
	}
	if err := r.FreeName(new, old); err != nil {
		return err
	}
	to := filepath.Join(r.PackagesDir, new)
	// A disk can hold two spellings for one name. Finding the folder itself is a change of case.
	if fi, err := os.Lstat(to); err == nil && !os.SameFile(fi, was) {
		return fmt.Errorf("package %q: %s exists: choose another name", new, to)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("rename package %q: %w", old, err)
	}
	// Should a folder appear right now, rename replaces it only when it is empty.
	if err := rename(from, to); err != nil {
		return fmt.Errorf("rename package %q: %w", old, err)
	}
	return nil
}

// DeletePackageDir moves a package's folder to trash, an absolute path where nothing is yet. On
// another disk it copies, checks the copy, and only then removes the folder.
func (r *Repo) DeletePackageDir(name, trash string) error {
	dir, _, err := r.packageDir(name)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(trash) {
		return fmt.Errorf("delete package %q: trash %s must be an absolute path", name, trash)
	}
	if _, err := os.Lstat(trash); err == nil {
		return fmt.Errorf("delete package %q: %s exists: choose another place", name, trash)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete package %q: %w", name, err)
	}
	// Before any folder is made: a trash inside the package would go with it.
	if in, err := inside(dir, trash); err != nil {
		return fmt.Errorf("delete package %q: %w", name, err)
	} else if in {
		return fmt.Errorf("delete package %q: trash %s is inside the package", name, trash)
	}
	if err := os.MkdirAll(filepath.Dir(trash), 0o700); err != nil {
		return fmt.Errorf("delete package %q: %w", name, err)
	}
	err = rename(dir, trash)
	if errors.Is(err, syscall.EXDEV) {
		err = moveByCopy(dir, trash)
	}
	if err != nil {
		return fmt.Errorf("delete package %q: %w", name, err)
	}
	return nil
}

// inside says whether path, which need not exist, is in dir once symlinks are followed.
func inside(dir, path string) (bool, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, err
	}
	for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
		real, err := filepath.EvalSymlinks(parent)
		if errors.Is(err, fs.ErrNotExist) && parent != filepath.Dir(parent) {
			continue
		}
		if err != nil {
			return false, err
		}
		rel, err := filepath.Rel(dir, real)
		return err == nil && filepath.IsLocal(rel), nil
	}
}

// node is one thing in a folder that is being moved. rel is "." for the folder itself.
type node struct {
	rel  string
	info fs.FileInfo
}

func listTree(dir string) ([]node, error) {
	var out []node
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		if t := fi.Mode().Type(); t != 0 && t != fs.ModeDir && t != fs.ModeSymlink {
			return fmt.Errorf("%s is not a file, folder or link: remove it first", path)
		}
		rel, err := filepath.Rel(dir, path)
		out = append(out, node{rel, fi})
		return err
	})
	return out, err
}

func moveByCopy(from, to string) error {
	tree, err := listTree(from)
	if err != nil {
		return err
	}
	if err := os.Mkdir(to, 0o700); err != nil {
		return err // whatever is there is not ours to clean up
	}
	if err := copyTree(tree, from, to); err != nil {
		return errors.Join(err, os.RemoveAll(to))
	}
	if err := removeTree(tree, from); err != nil {
		return fmt.Errorf("the copy in %s is complete, but the package was not fully removed: %w", to, err)
	}
	return nil
}

// removeTree removes what was copied and nothing else: a file that is new or was saved since stops
// it.
func removeTree(tree []node, dir string) error {
	for _, n := range tree {
		if n.info.IsDir() && n.info.Mode().Perm()&0o700 != 0o700 {
			if err := os.Chmod(filepath.Join(dir, n.rel), n.info.Mode().Perm()|0o700); err != nil {
				return err
			}
		}
	}
	for _, n := range slices.Backward(tree) { // children first
		path := filepath.Join(dir, n.rel)
		if !n.info.IsDir() {
			now, err := os.Lstat(path)
			if err != nil {
				return err
			}
			if !os.SameFile(now, n.info) || now.Size() != n.info.Size() || !now.ModTime().Equal(n.info.ModTime()) {
				return fmt.Errorf("%s changed since it was copied", path)
			}
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}

// copyTree copies a folder into to, which is there and empty, checks the copy and flushes it to disk.
func copyTree(tree []node, from, to string) error {
	for _, n := range tree {
		src, dst := filepath.Join(from, n.rel), filepath.Join(to, n.rel)
		var err error
		switch n.info.Mode().Type() {
		case fs.ModeDir:
			if n.rel != "." {
				err = os.Mkdir(dst, 0o700)
			}
		case fs.ModeSymlink:
			var dest string
			if dest, err = os.Readlink(src); err == nil {
				err = os.Symlink(dest, dst)
			}
		default:
			err = copyFile(src, dst, n.info)
		}
		if err != nil {
			return err
		}
	}
	if err := checkCopy(tree, from, to); err != nil {
		return err
	}
	// Last and children first: a read-only folder takes no files, and each file changes its time.
	for _, n := range slices.Backward(tree) {
		if !n.info.IsDir() {
			continue
		}
		dst := filepath.Join(to, n.rel)
		if err := syncDir(dst); err != nil {
			return err
		}
		if err := os.Chtimes(dst, n.info.ModTime(), n.info.ModTime()); err != nil {
			return err
		}
		if err := os.Chmod(dst, n.info.Mode()); err != nil {
			return err
		}
	}
	return syncDir(filepath.Dir(to))
}

func copyFile(src, dst string, info fs.FileInfo) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Chmod(info.Mode()); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

// checkCopy compares both folders as they are on disk now with what was to be copied.
func checkCopy(tree []node, from, to string) error {
	for _, dir := range []string{from, to} {
		now, err := listTree(dir)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(tree, now, func(a, b node) bool {
			return a.rel == b.rel && a.info.Mode().Type() == b.info.Mode().Type()
		}) {
			return fmt.Errorf("%s changed while it was copied", from)
		}
	}
	for _, n := range tree {
		a, b := filepath.Join(from, n.rel), filepath.Join(to, n.rel)
		same := true
		var err error
		switch n.info.Mode().Type() {
		case fs.ModeDir:
		case fs.ModeSymlink:
			var x, y string
			x, err = os.Readlink(a)
			if err == nil {
				y, err = os.Readlink(b)
			}
			same = x == y
		default:
			same, err = sameBytes(a, b)
		}
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("%s changed while it was copied", a)
		}
	}
	return nil
}

func sameBytes(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	x, y := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, errA := io.ReadFull(fa, x)
		m, errB := io.ReadFull(fb, y)
		if !bytes.Equal(x[:n], y[:m]) {
			return false, nil
		}
		endA := errA == io.EOF || errA == io.ErrUnexpectedEOF
		endB := errB == io.EOF || errB == io.ErrUnexpectedEOF
		switch {
		case endA && endB:
			return true, nil
		case errA != nil && !endA:
			return false, errA
		case errB != nil && !endB:
			return false, errB
		}
	}
}
