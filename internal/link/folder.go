package link

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// errNoSwap means that the filesystem or the system cannot do the kind of rename asked for.
var errNoSwap = errors.New("this filesystem cannot swap two names")

// folderAt is an open folder. A change made through it lands there, even when a folder on its path
// becomes a link in the meantime.
type folderAt struct {
	root  *os.Root
	fd    int
	path  string
	plain bool // act as if the filesystem cannot swap
}

// inParent opens the folder that holds base/rel, a slash path, and runs do in it. Every folder
// from base down must be a real one, else it is ErrChanged.
func inParent(base, rel string, plain bool, do func(d *folderAt) error) error {
	at := base
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer func() { root.Close() }()
	names := strings.Split(rel, "/")
	for _, name := range names[:len(names)-1] {
		at = filepath.Join(at, name)
		fi, err := root.Lstat(name)
		if missing(err) || (err == nil && !fi.IsDir()) {
			return fmt.Errorf("%s: %w", at, ErrChanged)
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", at, err)
		}
		next, err := root.OpenRoot(name)
		if err != nil {
			return fmt.Errorf("open %s: %w", at, err)
		}
		root.Close()
		root = next
		// The name may have become a link between the look and the open.
		if opened, err := root.Stat("."); err != nil {
			return fmt.Errorf("read %s: %w", at, err)
		} else if !os.SameFile(fi, opened) {
			return fmt.Errorf("%s: %w", at, ErrChanged)
		}
	}
	f, err := root.Open(".")
	if err != nil {
		return fmt.Errorf("open %s: %w", at, err)
	}
	defer f.Close()
	return do(&folderAt{root: root, fd: int(f.Fd()), path: at, plain: plain})
}

// take is take for a name in the folder, or a slash path of real folders below it.
func (d *folderAt) take(name string) (snap, error) {
	fi, err := d.root.Lstat(name)
	return snapOf(filepath.Join(d.path, name), fi, err, func(string) (string, error) { return d.root.Readlink(name) })
}

// unchanged checks name; path is what people know it by.
func (d *folderAt) unchanged(name string, was snap, path string) error {
	now, err := d.take(name)
	if err != nil {
		return err
	}
	if now != was {
		return fmt.Errorf("%s: %w", path, ErrChanged)
	}
	return nil
}

// swap exchanges two names in one move.
func (d *folderAt) swap(a, b string) error {
	if d.plain {
		return errNoSwap
	}
	return noSwap(swapNames(d.fd, a, b))
}

// moveToFree renames from to a name where nothing is.
func (d *folderAt) moveToFree(from, to string) error {
	err := errNoSwap
	if !d.plain {
		err = noSwap(renameToFree(d.fd, from, to))
	}
	if errors.Is(err, errNoSwap) {
		var now snap
		if now, err = d.take(to); err != nil {
			return err
		}
		if now.exists {
			err = syscall.EEXIST
		} else {
			err = d.root.Rename(from, to)
		}
	}
	if errors.Is(err, syscall.EEXIST) {
		return fmt.Errorf("%s: %w", filepath.Join(d.path, to), errElse)
	}
	return err
}

// removeFolder removes an empty folder, and nothing that took its name.
func (d *folderAt) removeFolder(name string) error {
	return unix.Unlinkat(d.fd, name, unix.AT_REMOVEDIR)
}

func noSwap(err error) error {
	for _, no := range []error{syscall.ENOSYS, syscall.EINVAL, syscall.ENOTSUP, syscall.EOPNOTSUPP} {
		if errors.Is(err, no) {
			return errNoSwap
		}
	}
	return err
}

// tempPattern is the names of andre's temporary files. They are beside their targets, since a
// rename works only within one filesystem.
const tempPattern = ".andre-*.tmp"

func isTemp(name string) bool {
	ok, _ := path.Match(tempPattern, name)
	return ok
}
