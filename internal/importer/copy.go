package importer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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

	"golang.org/x/sys/unix"

	"andre/internal/link"
)

// ErrSecret means that a file to copy may be a secret and nobody said yes to that.
var ErrSecret = errors.New("possible secrets need a separate yes")

// ErrChanged means that a source is no longer as Look saw it.
var ErrChanged = errors.New("changed since you looked: look again")

// Result is what Copy did, and what is left to do.
type Result struct {
	Copied []string // by Rel
	// Plan swaps the originals for links. It is nil for copy only, and for a source that is not
	// the home when no link in the home leads to its files.
	Plan *link.Plan

	home, root, state string
	hook              func(what, path string) error
	files             []copied
	folders           []string // made for the copies, parents first
}

// copied is a file that this import put in the package.
type copied struct {
	rel, from, path string
	sum             [sha256.Size]byte
}

// Copy copies the files of a preview into the package and plans the links for them. It changes
// nothing in the source or the home, and never replaces a file of the package. After an error
// the copies are taken out again.
func Copy(ctx context.Context, p *Preview, src Source, pkg link.Package, secretsOK bool, copyOnly bool, o Options) (*Result, error) {
	if err := absolute(&src, &pkg, &o); err != nil {
		return nil, err
	}
	var todo []Item
	var secrets []string
	imported := map[string]Item{}
	for _, it := range p.Items {
		if it.Verdict == Skip || it.Verdict == Refuse {
			continue
		}
		if !filepath.IsLocal(it.Rel) || it.From != filepath.Join(src.Dir, filepath.FromSlash(it.Rel)) {
			return nil, fmt.Errorf("%s was looked at in another folder than %s", it.Rel, src.Dir)
		}
		imported[it.Rel] = it
		if it.Verdict != ToCopy {
			continue
		}
		todo = append(todo, it)
		if it.Secret != "" {
			secrets = append(secrets, fmt.Sprintf("\n  %s: %s", it.Rel, it.Secret))
		}
	}
	if len(secrets) > 0 && !secretsOK {
		return nil, fmt.Errorf("%w (nothing was copied):%s", ErrSecret, strings.Join(secrets, ""))
	}

	r := &Result{home: o.Home, root: o.Root, state: o.State, hook: o.hook}
	if len(todo) > 0 {
		unlock, err := lock(o.State, o.Root)
		if err != nil {
			return nil, fmt.Errorf("%w (nothing was copied)", err)
		}
		defer unlock()
		if err := clean(ctx, pkg, o); err != nil {
			return nil, fmt.Errorf("clean up after an interrupted import: %w (nothing was copied)", err)
		}
	}
	err := r.copyAll(ctx, todo, pkg, o)
	if err == nil && !copyOnly {
		r.Plan, err = plan(ctx, imported, nil, src, pkg, o)
	}
	if err != nil {
		if left := r.undo(); left != nil {
			return nil, fmt.Errorf("%w\nnot every copy was taken out of the package:\n%w", err, left)
		}
		return nil, fmt.Errorf("%w (the package is as it was)", err)
	}
	return r, nil
}

func (r *Result) copyAll(ctx context.Context, todo []Item, pkg link.Package, o Options) error {
	for i, it := range todo {
		if err := r.copy(ctx, it, pkg, o); err != nil {
			return fmt.Errorf("copy %s: %w", it.Rel, err)
		}
		r.Copied = append(r.Copied, it.Rel)
		if o.OnStep != nil {
			o.OnStep(i+1, len(todo), it.Rel)
		}
	}
	return ctx.Err()
}

func (r *Result) step(what, path string) error {
	if r.hook == nil {
		return nil
	}
	return r.hook(what, path)
}

// copy puts one file in the package. It is complete and checked under a temp name first.
func (r *Result) copy(ctx context.Context, it Item, pkg link.Package, o Options) error {
	step := func(what string) error {
		if err := r.step(what, it.Rel); err != nil {
			return err
		}
		return ctx.Err()
	}
	if err := step("copy"); err != nil {
		return err
	}
	to := filepath.Join(pkg.Dir, filepath.FromSlash(it.Rel))
	name := filepath.Base(to)
	dir, err := openFolder(o.Root, filepath.Dir(to), r.makeFolder)
	if err != nil {
		return err
	}
	defer dir.Close()
	tmp := ".andre-" + rand.Text() + ".tmp"
	defer dir.Remove(tmp) // does nothing once the file is in place
	if err := writeTemp(ctx, it, dir, tmp); err != nil {
		return err
	}
	if err := step("check"); err != nil {
		return err
	}
	sum, err := hashIn(ctx, dir, tmp)
	if err != nil {
		return err
	}
	now, err := hashFile(ctx, it.From)
	if err != nil {
		return err
	}
	if seen, err := look(it.From); err != nil {
		return err
	} else if now != sum || seen != it.seen {
		return fmt.Errorf("%s: %w", it.From, ErrChanged)
	}
	if err := step("place"); err != nil {
		return err
	}
	if err := stillAt(dir, o.Root, filepath.Dir(to)); err != nil {
		return err
	}
	// Link refuses to replace a file that appeared in the meantime, and Rename would not.
	if err := dir.Link(tmp, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("the package has this file now: %w", ErrChanged)
		}
		return err
	}
	f := copied{it.Rel, it.From, to, sum}
	r.files = append(r.files, f)
	if err := dir.Remove(tmp); err != nil {
		return err
	}
	if err := step("placed"); err != nil {
		return err
	}
	// An open folder can be moved with the copy in it, where no path of the package leads.
	if err := stillAt(dir, o.Root, filepath.Dir(to)); err != nil {
		if left := r.takeOut(dir, f); left != nil {
			return fmt.Errorf("%w; the copy in the folder that was there: %w", err, left)
		}
		r.files = r.files[:len(r.files)-1]
		return err
	}
	return r.sync(dir, filepath.Dir(to))
}

// openFolder opens the folder dir, which is root or below it. A link on the way is refused: a copy
// would land elsewhere. makeOne makes a folder that is missing; without it that is an error.
func openFolder(root, dir string, makeOne func(parent *os.Root, name, at string) error) (*os.Root, error) {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return nil, err
	}
	at := root
	d, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	for name := range strings.SplitSeq(rel, string(filepath.Separator)) {
		at = filepath.Join(at, name)
		next, err := openNext(d, name, at, makeOne)
		d.Close()
		if err != nil {
			return nil, err
		}
		d = next
	}
	return d, nil
}

func openNext(d *os.Root, name, at string, makeOne func(parent *os.Root, name, at string) error) (*os.Root, error) {
	fi, err := d.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) && makeOne != nil {
		if err := makeOne(d, name, at); err != nil {
			return nil, err
		}
		fi, err = d.Lstat(name)
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", at, err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a folder: %w", at, ErrChanged)
	}
	next, err := d.OpenRoot(name)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", at, err)
	}
	// The name may have become a link between the look and the open.
	if opened, err := next.Stat("."); err != nil || !os.SameFile(fi, opened) {
		next.Close()
		return nil, fmt.Errorf("%s: %w", at, errors.Join(ErrChanged, err))
	}
	return next, nil
}

// stillAt checks that the open folder d is the one that the path dir leads to.
func stillAt(d *os.Root, root, dir string) error {
	now, err := openFolder(root, dir, nil)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is gone: %w", dir, ErrChanged)
	}
	if err != nil {
		return err
	}
	defer now.Close()
	a, errA := d.Stat(".")
	b, errB := now.Stat(".")
	if err := errors.Join(errA, errB); err != nil {
		return err
	}
	if !os.SameFile(a, b) {
		return fmt.Errorf("%s is another folder now: %w", dir, ErrChanged)
	}
	return nil
}

func (r *Result) makeFolder(parent *os.Root, name, at string) error {
	if err := parent.Mkdir(name, 0o755); err != nil {
		return fmt.Errorf("make %s: %w", at, err)
	}
	r.folders = append(r.folders, at)
	return r.sync(parent, filepath.Dir(at))
}

// sync flushes the names in an open folder to disk; at is its path.
func (r *Result) sync(dir *os.Root, at string) error {
	if err := r.step("sync", at); err != nil {
		return err
	}
	d, err := dir.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// writeTemp copies the item's content, mode and time to a new file in dir and flushes it to disk.
func writeTemp(ctx context.Context, it Item, dir *os.Root, tmp string) error {
	in, fi, err := openRegular(it.From)
	if err != nil {
		return err
	}
	defer in.Close()
	was := it.seen
	was.dest = "" // an open file does not know the link that led to it
	if stampOf(fi) != was {
		return fmt.Errorf("%s: %w", it.From, ErrChanged)
	}
	out, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, reader{ctx, in}); err != nil {
		return err
	}
	if err := out.Chmod(fi.Mode().Perm()); err != nil {
		return err
	}
	if err := dir.Chtimes(tmp, time.Time{}, fi.ModTime()); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return out.Close()
}

// PlanCopies is the Plan that Copy will give for a preview, made before anything is copied. It cannot
// be applied. copies are the originals of the files to copy, by Rel.
func PlanCopies(ctx context.Context, p *Preview, src Source, pkg link.Package, o Options) (_ *link.Plan, copies map[string]string, err error) {
	if err := absolute(&src, &pkg, &o); err != nil {
		return nil, nil, err
	}
	imported := map[string]Item{}
	copies = map[string]string{}
	for _, it := range p.Items {
		if it.Verdict == Skip || it.Verdict == Refuse {
			continue
		}
		imported[it.Rel] = it
		if it.Verdict == ToCopy {
			copies[it.Rel] = it.From
		}
	}
	links, err := plan(ctx, imported, copies, src, pkg, o)
	return links, copies, err
}

// plan makes the link plan for the imported files only. copies are those that are not there yet.
func plan(ctx context.Context, imported map[string]Item, copies map[string]string, src Source, pkg link.Package, o Options) (*link.Plan, error) {
	// Without the stale links of the full scan: they are not this import's.
	scan := link.Result{Packages: []string{pkg.Name}}
	if len(imported) > 0 {
		full, err := link.ScanCopies(o.Home, o.Root, pkg, o.Ignore, func(rel string) bool {
			_, ok := imported[rel]
			return ok
		}, copies)
		if err != nil {
			return nil, err
		}
		found := 0
		for _, f := range full.Files {
			found++
			it := imported[f.Rel]
			if src.Home || (isLink(f.Target) && (f.At == "" || f.At == f.Target) && sameFile(f.Target, it.From)) {
				scan.Files = append(scan.Files, f)
			}
		}
		if found != len(imported) {
			return nil, fmt.Errorf("package %s: %w", pkg.Name, ErrChanged)
		}
	}
	if !src.Home && len(scan.Files) == 0 {
		return nil, nil
	}
	p, err := link.NewPlan(o.Home, o.Root, scan, link.Wish{Want: []string{pkg.Name}})
	if err != nil {
		return nil, err
	}
	for i, c := range p.Conflicts {
		it := imported[c.File.Rel]
		// A link between two files of the home makes them one, and the copy would end that.
		if it.Verdict == Differs || it.splits || c.File.At != c.File.Target || !isLink(c.File.Target) {
			continue
		}
		// A link, and the package has the content behind it: nothing is lost by re-pointing it.
		content := c.File.Source
		if copies[c.File.Rel] != "" {
			content = copies[c.File.Rel]
		}
		same, err := sameContent(ctx, c.File.Target, content)
		if err != nil {
			return nil, err
		}
		if same {
			if err := p.Answer(i, link.KeepRepo); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}

func isLink(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode()&fs.ModeSymlink != 0
}

// Undo takes the copies, and the folders made for them, out of the package again. A copy that
// was edited, that the home is linked to, or whose original is gone is kept, and the error
// names it.
func (r *Result) Undo() error {
	if len(r.files) == 0 && len(r.folders) == 0 {
		return nil
	}
	unlock, err := lock(r.state, r.root)
	if err != nil {
		return err
	}
	defer unlock()
	return r.undo()
}

// undo is Undo for who holds the lock.
func (r *Result) undo() error {
	var kept []copied
	var errs []error
	for _, f := range slices.Backward(r.files) {
		if err := r.takeOutAt(f); err != nil {
			kept = append(kept, f)
			errs = append(errs, fmt.Errorf("%s: %w", f.path, err))
		}
	}
	slices.Reverse(kept)
	r.files = kept
	for _, dir := range slices.Backward(r.folders) {
		if err := removeFolder(r.root, dir); err != nil {
			errs = append(errs, fmt.Errorf("remove %s: %w", dir, err))
		}
	}
	return errors.Join(errs...)
}

// removeFolder removes an empty folder. What is not empty, or not a folder, is somebody else's
// or holds a copy that was kept: it stays.
func removeFolder(root, dir string) error {
	parent, err := openFolder(root, filepath.Dir(dir), nil)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrChanged) {
		return nil
	}
	if err != nil {
		return err
	}
	defer parent.Close()
	d, err := parent.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	err = unix.Unlinkat(int(d.Fd()), filepath.Base(dir), unix.AT_REMOVEDIR)
	for _, stays := range []error{syscall.ENOENT, syscall.ENOTEMPTY, syscall.EEXIST, syscall.ENOTDIR} {
		if errors.Is(err, stays) {
			return nil
		}
	}
	return err
}

func (r *Result) takeOutAt(f copied) error {
	dir, err := openFolder(r.root, filepath.Dir(f.path), nil)
	if err != nil {
		// Without its folder the copy is gone. Behind a link it may still be there.
		if _, at := os.Lstat(f.path); errors.Is(at, fs.ErrNotExist) || errors.Is(at, syscall.ENOTDIR) {
			return nil
		}
		if errors.Is(err, ErrChanged) {
			return errors.New("its folder was replaced by a link, so it is kept")
		}
		return err
	}
	defer dir.Close()
	return r.takeOut(dir, f)
}

// takeOut removes the copy f from its open folder. An edited copy never leaves its name, so that a
// kill does not hide it. An equal one gets a temp name and is checked again there: what is saved at
// its own name from then on is not touched.
func (r *Result) takeOut(dir *os.Root, f copied) error {
	name := filepath.Base(f.path)
	fi, err := dir.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return errElse
	}
	if live, err := os.Stat(filepath.Join(r.home, filepath.FromSlash(f.rel))); err == nil && os.SameFile(live, fi) {
		return errors.New("your home is linked to it, so it is kept")
	}
	if _, err := os.Stat(f.from); err != nil {
		return fmt.Errorf("the original cannot be found, so it is kept: %w", err)
	}
	if err := r.step("undo", f.rel); err != nil {
		return err
	}
	if err := r.isCopy(dir, name, f, "undo read"); err != nil {
		return err
	}
	if err := r.step("undo move", f.rel); err != nil {
		return err
	}
	tmp := asideName(f.sum)
	if err := dir.Rename(name, tmp); err != nil {
		return err
	}
	err = r.step("undo check", f.rel)
	if err == nil {
		err = r.isCopy(dir, tmp, f, "undo checked")
	}
	if err != nil {
		// Link, because a newer file may have the name by now.
		back := dir.Link(tmp, name)
		if back == nil {
			back = dir.Remove(tmp)
		}
		if back != nil {
			return fmt.Errorf("%w: it is now %s: %w", err, filepath.Join(filepath.Dir(f.path), tmp), back)
		}
		return err
	}
	if err := dir.Remove(tmp); err != nil {
		return err
	}
	if _, err := dir.Lstat(name); err == nil {
		return errEdited // saved by a program that makes a new file
	}
	return nil
}

var (
	errElse   = errors.New("something else is there now, so it is kept")
	errEdited = errors.New("it was edited since, so it is kept")
)

// isCopy checks that name still has the content of the copy f, and that nobody wrote to it while
// it was read. The hook gets step after the reading.
func (r *Result) isCopy(dir *os.Root, name string, f copied, step string) error {
	was, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if !was.Mode().IsRegular() {
		return errElse
	}
	got, err := hashIn(context.Background(), dir, name)
	if err != nil {
		return err
	}
	if err := r.step(step, f.rel); err != nil {
		return err
	}
	now, err := dir.Lstat(name)
	if err != nil {
		return err
	}
	if got != f.sum || stampOf(now) != stampOf(was) {
		return errEdited
	}
	return nil
}

// openRegular opens a file, through a link, and refuses anything that is not a regular one.
func openRegular(path string) (*os.File, fs.FileInfo, error) {
	// NONBLOCK: opening a pipe that took the file's place would wait for ever.
	return regular(os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0))
}

func regular(f *os.File, err error) (*os.File, fs.FileInfo, error) {
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", f.Name())
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

// reader stops reading when the context is done.
type reader struct {
	ctx context.Context
	r   io.Reader
}

func (r reader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func hashFile(ctx context.Context, path string) ([sha256.Size]byte, error) {
	f, _, err := openRegular(path)
	return hash(ctx, f, err)
}

func hashIn(ctx context.Context, dir *os.Root, name string) ([sha256.Size]byte, error) {
	f, _, err := regular(dir.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0))
	return hash(ctx, f, err)
}

// hash reads f to its end and closes it.
func hash(ctx context.Context, f *os.File, err error) (sum [sha256.Size]byte, _ error) {
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, reader{ctx, f}); err != nil {
		return sum, err
	}
	return [sha256.Size]byte(h.Sum(nil)), nil
}

func sameContent(ctx context.Context, a, b string) (bool, error) {
	sumA, err := hashFile(ctx, a)
	if err != nil {
		return false, err
	}
	sumB, err := hashFile(ctx, b)
	return sumA == sumB, err
}
