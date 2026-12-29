package importer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"andre/internal/link"
)

// tempName is exactly the names that andre makes with rand.Text, so that no file of the user is
// taken for one. Its group is the sum in a name of asideName. link still leaves every .andre-*.tmp
// out of its scan; it gets this matcher later.
var tempName = regexp.MustCompile(`^\.andre-(?:undo-([0-9a-f]{64})-)?[A-Z2-7]{26,}\.tmp$`)

// tempAge is how long a temporary file is left alone. The lock is only that of this State folder,
// and an andre with another one may be using the file.
const tempAge = time.Hour

// asidePrefix starts the temp name of a copy that an undo checks. The copy's sum follows: after a
// kill it tells the copy from an edit.
const asidePrefix = ".andre-undo-"

func asideName(sum [sha256.Size]byte) string {
	return fmt.Sprintf("%s%x-%s.tmp", asidePrefix, sum, rand.Text())
}

// lock takes the lock of link.Apply, so that no other andre changes links or cleans up meanwhile.
// Without a state folder there is none.
func lock(state, root string) (unlock func(), err error) {
	if state == "" {
		return func() {}, nil
	}
	if within(resolve(root), resolve(state)) {
		return nil, fmt.Errorf("andre's state folder %s is in the repo: set XDG_STATE_HOME to a folder outside the repo", state)
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, fmt.Errorf("make the state folder: %w", err)
	}
	at := filepath.Join(state, "lock")
	f, err := os.OpenFile(at, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: %s", link.ErrLocked, at)
		}
		return nil, fmt.Errorf("lock %s: %w", at, err)
	}
	return func() { f.Close() }, nil
}

// clean removes the temporary files that a killed import or undo left in the package. The caller
// holds the lock. A killed run's own files wait for tempAge too, which is fine: no scan shows them.
func clean(ctx context.Context, pkg link.Package, o Options) error {
	if o.State == "" {
		return nil // no lock: they may be in use
	}
	dir, err := openFolder(o.Root, pkg.Dir, nil)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	// A killed link.Apply may have an original at such a name. Its next run puts that back.
	journal, err := os.ReadFile(filepath.Join(o.State, "journal"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read the journal: %w", err)
	}
	clock := o.clock
	if clock == nil {
		clock = time.Now
	}
	return fs.WalkDir(dir.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// A folder that cannot be read is no reason to stop an import into another one.
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		name := tempName.FindStringSubmatch(d.Name())
		if name == nil || bytes.Contains(journal, []byte(d.Name())) {
			return nil
		}
		at := filepath.Join(pkg.Dir, filepath.FromSlash(rel))
		changed, links, err := inode(dir, rel)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // its andre was still running
		}
		if err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		if clock().Sub(changed) < tempAge {
			return nil
		}
		// With a second link the undo was killed after it put the edit back at its own name.
		if want := name[1]; want != "" && links == 1 {
			sum, err := hashIn(ctx, dir, rel)
			if err != nil {
				return fmt.Errorf("%s: %w", at, err)
			}
			if fmt.Sprintf("%x", sum) != want {
				return fmt.Errorf("%s is an edited file that an interrupted undo set aside: rename or delete it, then try again", at)
			}
		}
		if err := dir.Remove(rel); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		return nil
	})
}

// inode is when a file, its name or its mode was last changed, and how many names it has. A copy
// has the mtime of its original, so that one does not tell its age.
func inode(dir *os.Root, rel string) (changed time.Time, links uint64, err error) {
	d, err := dir.Open(path.Dir(rel))
	if err != nil {
		return changed, 0, err
	}
	defer d.Close()
	var st unix.Stat_t
	if err := unix.Fstatat(int(d.Fd()), path.Base(rel), &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return changed, 0, err
	}
	return time.Unix(st.Ctim.Unix()), uint64(st.Nlink), nil
}
