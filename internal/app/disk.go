package app

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

// tempName is a free name beside path. link and importer use the same form.
func tempName(path string) string {
	return filepath.Join(filepath.Dir(path), ".andre-"+rand.Text()+".tmp")
}

// ourTemp is a name from tempName. The importer has others, such as .andre-undo-*, that can hold an
// edited file: those are its own to judge, and a file like any other here.
var ourTemp = regexp.MustCompile(`^\.andre-[A-Z2-7]+\.tmp$`)

// removeTemps removes the half copies that a killed run left in a folder, if it is there. The caller
// holds the lock, so none is in use. link's journal can name an original: link puts that back itself.
func removeTemps(state, dir string) error {
	journal, err := os.ReadFile(filepath.Join(state, "journal"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the journal: %w", err)
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !d.Type().IsRegular() || !ourTemp.MatchString(d.Name()) || bytes.Contains(journal, []byte(d.Name())) {
			return err
		}
		return os.Remove(path)
	})
}

// realFolder is a folder with every link in its path resolved.
func realFolder(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// realPath resolves the links in the folder of path, but not path itself.
func realPath(path string) string {
	if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		return filepath.Join(dir, filepath.Base(path))
	}
	return filepath.Clean(path)
}

// textOf is the path that the link at path names; "" when there is no link.
func textOf(path string) string {
	dest, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(realPath(path)), dest)
	}
	return realPath(dest)
}

// sameFolder finds two spellings of one name, as on a Mac. Tests act out such a disk.
var sameFolder = sameEnd

// sameEnd reports whether two paths lead to the same file or folder.
func sameEnd(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

// openRegular opens a regular file, through a link, and never waits on a pipe or a device.
func openRegular(path string) (*os.File, fs.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

// sameEntry reports whether two paths hold equal files, or links with the same text.
func sameEntry(a, b string) (bool, error) {
	fa, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Lstat(b)
	if err != nil {
		return false, err
	}
	if fa.Mode().Type() != fb.Mode().Type() {
		return false, nil
	}
	if fa.Mode()&fs.ModeSymlink != 0 {
		x, errA := os.Readlink(a)
		y, errB := os.Readlink(b)
		return x == y, errors.Join(errA, errB)
	}
	if !fa.Mode().IsRegular() || fa.Size() != fb.Size() {
		return false, nil
	}
	x, _, err := openRegular(a)
	if err != nil {
		return false, err
	}
	defer x.Close()
	y, _, err := openRegular(b)
	if err != nil {
		return false, err
	}
	defer y.Close()
	p, q := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, errA := io.ReadFull(x, p)
		m, errB := io.ReadFull(y, q)
		if !bytes.Equal(p[:n], q[:m]) {
			return false, nil
		}
		if errA != nil || errB != nil {
			endA := errA == io.EOF || errA == io.ErrUnexpectedEOF
			endB := errB == io.EOF || errB == io.ErrUnexpectedEOF
			if endA && endB {
				return true, nil
			}
			return false, errors.Join(errA, errB)
		}
	}
}

// writeFresh writes a file that is not there yet and flushes it. After an error nothing is left.
func writeFresh(path string, from io.Reader, mode fs.FileMode) (err error) {
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		out.Close()
		if err != nil {
			os.Remove(path)
		}
	}()
	if _, err := io.Copy(out, from); err != nil {
		return err
	}
	if err := out.Chmod(mode); err != nil {
		return err
	}
	return out.Sync()
}

// copyEntry copies a file or a link to a path where nothing is, and checks the copy. The copy gets
// its name only when it is complete.
func copyEntry(from, to string) error {
	fi, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		dest, err := os.Readlink(from)
		if err != nil {
			return err
		}
		return os.Symlink(dest, to)
	}
	in, fi, err := openRegular(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := tempName(to)
	if err := writeFresh(tmp, in, fi.Mode()); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if err := os.Chtimes(tmp, fi.ModTime(), fi.ModTime()); err != nil {
		return err
	}
	if same, err := sameEntry(from, tmp); err != nil {
		return err
	} else if !same {
		return fmt.Errorf("%s changed while it was copied: try again", from)
	}
	// Link refuses to replace a file that appeared in the meantime, and Rename would not.
	if err := os.Link(tmp, to); err != nil {
		return err
	}
	return syncDir(filepath.Dir(to))
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// makeFolders makes dir and the folders above it, and lists the new ones, outermost first. Each gets
// the mode of the folder at the same place above like.
func makeFolders(dir, like string) ([]string, error) {
	var missing []string
	modes := map[string]fs.FileMode{}
	for at := dir; !exists(at); at, like = filepath.Dir(at), filepath.Dir(like) {
		fi, err := os.Stat(like)
		if err != nil {
			return nil, err
		}
		missing = append(missing, at)
		modes[at] = fi.Mode().Perm() | 0o700 // files have to go in
	}
	slices.Reverse(missing)
	for i, at := range missing {
		err := os.Mkdir(at, 0o700)
		if err != nil {
			return missing[:i], err
		}
		if err := os.Chmod(at, modes[at]); err != nil {
			return missing[:i+1], err
		}
	}
	return missing, nil
}

// removeEmpty removes folders, the last one first. One that holds something stays.
func removeEmpty(folders []string) {
	for _, dir := range slices.Backward(folders) {
		os.Remove(dir)
	}
}

// removeEmptyTree removes a folder with the folders in it, when no file is in any of them. Where
// there is one, the folders above it stay.
func removeEmptyTree(dir string) {
	var all []string
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			all = append(all, path)
		}
		return nil
	})
	removeEmpty(all)
}

// within reports whether path is under dir. Both are clean and absolute.
func within(dir, path string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}
