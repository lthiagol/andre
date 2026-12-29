// Package importer brings files into a package: it says what would be copied and what to worry
// about, copies the files with a check, and leaves the swap of the originals for links to a
// link.Plan. A copied file is the Same in a scan, so link.Apply backs it up and links it.
package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"andre/internal/ignore"
	"andre/internal/link"
	"andre/internal/repo"
)

// Source is where the files come from.
type Source struct {
	Dir  string // the folder the paths are relative to: the home, a package folder of an old repo, or any folder that mirrors a home
	Home bool   // Dir is the home: the originals become links after the copy
}

// Verdict is what an import does with a file.
type Verdict int

const (
	ToCopy  Verdict = iota
	Already         // the package has it with the same content
	Differs         // the package has another version: a conflict of the link plan
	Skip            // left out, as Why says
	Refuse          // cannot be imported, as Why says
)

var verdictNames = [...]string{"copy", "already there", "differs", "skip", "refuse"}

func (v Verdict) String() string {
	if v < 0 || int(v) >= len(verdictNames) {
		return fmt.Sprintf("Verdict(%d)", int(v))
	}
	return verdictNames[v]
}

// Item is one file, or a whole folder that is skipped or refused.
type Item struct {
	Rel      string // slash-separated, relative to Source.Dir, to the package and to the home
	From     string // absolute, as chosen
	Size     int64
	Verdict  Verdict
	Why      string   // for people: Skip, Refuse, and junk that is copied because it was chosen by name
	Secret   string   // why it may be a secret, "" when not; never the secret itself
	Others   []string // other packages that have the same Rel
	LinkInto string   // From is a link: the file it leads to, whose content is copied

	seen   stamp // From when it was looked at
	splits bool  // From is a link to another file of the home: the copy makes two of one
}

// Preview is what an import would do.
type Preview struct {
	Items []Item // by Rel
	Bytes int64  // to copy
}

// Options says where this machine keeps its things.
type Options struct {
	Home       string
	Root       string // the packages folder
	State      string // andre's state folder, never imported
	ConfigFile string // andre's own config, never imported
	Ignore     []string
	Now        time.Time // for the caller's link.Options: nothing here is named by time
	// Whole searches a file that is chosen by its own path for secrets to its end. The others, and
	// without it all of them, are only searched at the start: a home has too much for more.
	Whole bool
	// OnStep gets each file that is done. Look does not know the total yet and gives 0.
	OnStep func(done, total int, path string)

	// hook runs before each part of a copy with what comes next and its path; tests fail there.
	hook func(what, path string) error
	// clock is time.Now when nil. Tests set it, since nobody can set the time a file was changed.
	clock func() time.Time
}

// Look says what an import of the chosen files and folders would do. It changes nothing.
func Look(ctx context.Context, src Source, chosen []string, pkg link.Package, all []link.Package, o Options) (*Preview, error) {
	if err := absolute(&src, &pkg, &o); err != nil {
		return nil, err
	}
	l, err := newLooker(src, pkg, all, o)
	if err != nil {
		return nil, err
	}
	for _, c := range chosen {
		l.named[path.Clean(filepath.ToSlash(c))] = true
	}
	for _, c := range chosen {
		if err := l.choose(ctx, c); err != nil {
			return nil, err
		}
	}
	p := &Preview{}
	for _, rel := range slices.Sorted(maps.Keys(l.items)) {
		it := l.items[rel]
		p.Items = append(p.Items, it)
		if it.Verdict == ToCopy {
			p.Bytes += it.Size
		}
	}
	return p, nil
}

// absolute makes the paths absolute and refuses folders that do not fit together.
func absolute(src *Source, pkg *link.Package, o *Options) error {
	if o.Home == "" || o.Root == "" || src.Dir == "" || pkg.Dir == "" {
		return errors.New("import: the home, the packages folder, the source and the package are all needed")
	}
	for _, p := range []*string{&src.Dir, &pkg.Dir, &o.Home, &o.Root, &o.State, &o.ConfigFile} {
		if *p == "" {
			continue
		}
		abs, err := filepath.Abs(*p)
		if err != nil {
			return err
		}
		*p = abs
	}
	if src.Home && src.Dir != o.Home {
		return fmt.Errorf("the source %s is not the home %s", src.Dir, o.Home)
	}
	if pkg.Dir == o.Root || !within(o.Root, pkg.Dir) {
		return fmt.Errorf("package %s is not in the packages folder %s", pkg.Name, o.Root)
	}
	if fi, err := os.Lstat(pkg.Dir); err == nil && !fi.IsDir() {
		return fmt.Errorf("package %s: %s is not a folder", pkg.Name, pkg.Dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("package %s: %w", pkg.Name, err)
	}
	return nil
}

// looker holds what Look needs while it walks.
type looker struct {
	src                 Source
	pkg                 link.Package
	all                 []link.Package
	o                   Options
	repo, state, config string // with links resolved
	overRepo            bool   // the source is not the home, and the repo is in it
	rules               []rule
	named               map[string]bool // chosen by their own path
	visited             map[string]bool
	items               map[string]Item
}

// rule is one ignore list or pattern and how to name it to people.
type rule struct {
	*ignore.Rules
	why string
}

func newLooker(src Source, pkg link.Package, all []link.Package, o Options) (*looker, error) {
	l := &looker{
		src: src, pkg: pkg, all: all, o: o,
		named: map[string]bool{}, visited: map[string]bool{}, items: map[string]Item{},
	}
	if fi, err := os.Stat(src.Dir); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("the source %s is not a folder", src.Dir)
	}
	root, err := filepath.EvalSymlinks(o.Root)
	if err != nil {
		return nil, fmt.Errorf("packages folder: %w", err)
	}
	l.repo = repoOf(root, resolve(o.Home))
	l.overRepo = !src.Home && within(resolve(src.Dir), l.repo)
	if o.State != "" {
		l.state = resolve(o.State)
	}
	if o.ConfigFile != "" {
		l.config = resolve(o.ConfigFile)
	}

	base, err := ignore.Load(pkg.Dir, o.Home, nil)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", pkg.Name, err)
	}
	why := "stow's built-in ignore list leaves it out"
	if exists(filepath.Join(pkg.Dir, ignore.LocalFile)) {
		why = "the " + ignore.LocalFile + " of " + pkg.Name + " leaves it out"
	} else if exists(filepath.Join(o.Home, ignore.GlobalFile)) {
		why = "~/" + ignore.GlobalFile + " leaves it out"
	}
	l.rules = []rule{{base, why}}
	// One by one, to name the pattern that matches.
	for _, g := range o.Ignore {
		r, err := ignore.Load(pkg.Dir, o.Home, []string{g})
		if err != nil {
			return nil, err
		}
		l.rules = append(l.rules, rule{r, fmt.Sprintf("%s ignores %q", repo.File, g)})
	}
	return l, nil
}

// repoOf is the repo that holds the packages folder. Without a mark it is the packages folder.
func repoOf(root, home string) string {
	if dir := markedRepo(root, home); dir != "" {
		return dir
	}
	return root
}

// markedRepo is the nearest folder from root up with an andre.yml, else with a .git, below the
// home; "" when there is none.
func markedRepo(root, home string) string {
	for _, mark := range []string{repo.File, ".git"} {
		for dir := root; !within(dir, home); dir = filepath.Dir(dir) {
			if exists(filepath.Join(dir, mark)) {
				return dir
			}
		}
	}
	return ""
}

// splits reports whether the link from leads to another file of the home, and not into an old
// repo that the link is not in itself.
func (l *looker) splits(from, real string) bool {
	home := resolve(l.o.Home)
	if !l.src.Home || !within(home, real) {
		return false
	}
	old := markedRepo(filepath.Dir(real), home)
	return old == "" || within(old, resolve(filepath.Dir(from)))
}

func (l *looker) add(rel string, v Verdict, why string) {
	from := rel
	if !filepath.IsAbs(rel) {
		from = l.from(rel)
	}
	l.put(Item{Rel: rel, From: from, Verdict: v, Why: why})
}

func (l *looker) put(it Item) {
	l.items[it.Rel] = it
	if l.o.OnStep != nil {
		l.o.OnStep(len(l.items), 0, it.Rel)
	}
}

func (l *looker) from(rel string) string { return filepath.Join(l.src.Dir, filepath.FromSlash(rel)) }

func (l *looker) inPackage(rel string) string {
	return filepath.Join(l.pkg.Dir, filepath.FromSlash(rel))
}

// choose looks at one chosen path and, for a folder, at all in it.
func (l *looker) choose(ctx context.Context, chosen string) error {
	rel := path.Clean(filepath.ToSlash(chosen))
	if chosen == "" || !filepath.IsLocal(rel) {
		l.add(chosen, Refuse, "it is not a path inside "+l.src.Dir)
		return nil
	}
	for i, c := range rel {
		if c != '/' {
			continue
		}
		if fi, err := os.Lstat(l.from(rel[:i])); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		switch real := resolve(l.from(rel)); {
		case l.linked(rel):
			l.add(rel, Skip, "already linked to "+l.pkg.Name)
		case l.src.Home && within(l.repo, real):
			l.add(rel, Refuse, "it is already in the repo: "+real)
		default:
			l.add(rel, Refuse, fmt.Sprintf("it is behind the link %s: import it from the folder that leads to", rel[:i]))
		}
		return nil
	}
	return l.visit(ctx, rel)
}

func (l *looker) visit(ctx context.Context, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.visited[rel] {
		return nil
	}
	l.visited[rel] = true
	if rel != "." {
		folder, err := l.judge(ctx, rel)
		if err != nil || !folder {
			return err
		}
	}
	entries, err := os.ReadDir(l.from(rel))
	if err != nil {
		if rel == "." {
			return err
		}
		l.add(rel, Refuse, reason(err))
		return nil
	}
	for _, e := range entries {
		if err := l.visit(ctx, path.Join(rel, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// judge adds the item for rel, or reports that it is a folder to go into.
func (l *looker) judge(ctx context.Context, rel string) (folder bool, err error) {
	from := l.from(rel)
	fi, err := os.Lstat(from)
	if err != nil {
		l.add(rel, Refuse, reason(err))
		return false, nil
	}
	isLink := fi.Mode()&fs.ModeSymlink != 0
	real := resolve(from)
	if l.src.Home && isLink && l.linked(rel) {
		l.add(rel, Skip, "already linked to "+l.pkg.Name)
		return false, nil
	}
	if why := l.offLimits(rel, real); why != "" {
		l.add(rel, Refuse, why)
		return false, nil
	}
	inRepo := l.overRepo && within(l.repo, real)
	if inRepo && fi.IsDir() {
		l.add(rel, Skip, "the dotfiles repo itself")
		return false, nil
	}
	if what := junk(path.Base(rel), fi.IsDir()); what != "" && !l.named[rel] {
		l.add(rel, Skip, what)
		return false, nil
	}
	// Once in the package this file would replace the rules that this import goes by.
	if rel == ignore.LocalFile {
		l.add(rel, Skip, "stow's ignore list, not a dotfile: copy it by hand to use its rules")
		return false, nil
	}
	for _, r := range l.rules {
		if r.Excluded(rel) {
			l.add(rel, Skip, r.why)
			return false, nil
		}
	}
	if fi.IsDir() {
		return true, nil
	}

	seen, err := look(from)
	if err != nil {
		why := reason(err)
		if isLink {
			dest, _ := os.Readlink(from)
			why = "a link that leads nowhere: " + dest
			if errors.Is(err, fs.ErrPermission) {
				why = reason(err)
			}
		}
		l.add(rel, Refuse, why)
		return false, nil
	}
	switch {
	case seen.mode.IsDir():
		l.add(rel, Refuse, "a link to the folder "+real+": import the files from there")
		return false, nil
	case !seen.mode.IsRegular():
		l.add(rel, Refuse, special(seen.mode))
		return false, nil
	}
	it := Item{Rel: rel, From: from, Size: seen.size, seen: seen, Why: junkOnTheWay(rel)}
	if isLink {
		it.LinkInto = real
		if it.splits = l.splits(from, real); it.splits {
			why := "a link to " + seen.dest + ": it becomes its own copy"
			if it.Why != "" {
				why = it.Why + "; " + why
			}
			it.Why = why
		}
	}
	head, err := readHead(from)
	if err != nil {
		l.add(rel, Refuse, reason(err))
		return false, nil
	}
	if l.o.Whole && l.named[rel] {
		it.Secret, err = secretInFile(ctx, rel, from)
	} else {
		it.Secret, err = secret(ctx, rel, head)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		l.add(rel, Refuse, reason(err))
		return false, nil
	}
	if it.Secret == "" && isLink {
		it.Secret = secretName(filepath.ToSlash(real), head)
	}
	// A file of the repo, chosen by name or behind a link. Its Secret still counts: andre checks
	// the repo's own files this way.
	if inRepo {
		it.Verdict, it.Why = Skip, "it is already in the repo: "+real
		l.put(it)
		return false, nil
	}
	if err := l.compare(ctx, &it); err != nil {
		return false, err
	}
	if it.Verdict != Refuse {
		for _, p := range l.all {
			if p.Name == l.pkg.Name {
				continue
			}
			if fi, err := os.Lstat(filepath.Join(p.Dir, filepath.FromSlash(rel))); err == nil && !fi.IsDir() {
				it.Others = append(it.Others, p.Name)
			}
		}
	}
	l.put(it)
	return false, nil
}

// linked reports whether the home's path rel leads to the package's own file or folder at rel.
func (l *looker) linked(rel string) bool {
	if !l.src.Home {
		return false
	}
	from, mine := l.from(rel), l.inPackage(rel)
	fi, err := os.Lstat(mine)
	if err != nil {
		return false
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return sameFile(from, mine)
	}
	// The package's file is a link itself: the paths are compared, not where both end.
	dest, err := os.Readlink(from)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(resolve(filepath.Dir(from)), dest)
	}
	return filepath.Base(dest) == filepath.Base(mine) && resolve(filepath.Dir(dest)) == resolve(filepath.Dir(mine))
}

// offLimits says why a path can never be imported: it is andre's own, or in the repo already.
func (l *looker) offLimits(rel, real string) string {
	target := filepath.Join(l.o.Home, filepath.FromSlash(rel))
	switch {
	case l.config != "" && (real == l.config || target == l.o.ConfigFile):
		return "andre's own config: it belongs to this machine only"
	case l.state != "" && (within(l.state, real) || within(l.o.State, target)):
		return "andre's own state folder: it belongs to this machine only"
	case l.src.Home && real == l.repo:
		return "the dotfiles repo itself"
	case l.src.Home && within(l.repo, real):
		return "it is already in the repo: " + real
	}
	return ""
}

// compare sets the verdict from what the package has at the item's place.
func (l *looker) compare(ctx context.Context, it *Item) error {
	refuse := func(why string) error {
		it.Verdict, it.Why = Refuse, why
		return nil
	}
	for i, c := range it.Rel {
		if c != '/' {
			continue
		}
		fi, err := os.Lstat(l.inPackage(it.Rel[:i]))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return refuse("in the package: " + reason(err))
		}
		if !fi.IsDir() {
			return refuse(fmt.Sprintf("%s has a file at %s, where a folder is needed", l.pkg.Name, it.Rel[:i]))
		}
	}
	mine := l.inPackage(it.Rel)
	fi, err := os.Lstat(mine)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return refuse("in the package: " + reason(err))
	case fi.IsDir():
		return refuse(l.pkg.Name + " has a folder there")
	case fi.Mode()&fs.ModeSymlink != 0:
		it.Verdict = Differs
		return nil
	case !fi.Mode().IsRegular():
		return refuse("in the package: " + special(fi.Mode()))
	}
	if fi.Size() != it.Size {
		it.Verdict = Differs
		return nil
	}
	same, err := sameContent(ctx, it.From, mine)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return refuse(reason(err))
	}
	it.Verdict = Differs
	if same {
		it.Verdict = Already
	}
	return nil
}

func special(m fs.FileMode) string {
	switch {
	case m&fs.ModeSocket != 0:
		return "a socket, not a file"
	case m&fs.ModeNamedPipe != 0:
		return "a pipe, not a file"
	case m&fs.ModeDevice != 0:
		return "a device, not a file"
	}
	return "not a regular file"
}

// reason is an error for people, without the path that they see next to it.
func reason(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "it is not there"
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return "it cannot be read: " + err.Error()
}

// stamp is what was at a path, through a link: enough to see that something else, or a new
// version, is there now.
type stamp struct {
	dest     string // a link's own text
	mode     fs.FileMode
	size     int64
	mtime    int64
	dev, ino uint64
}

func look(path string) (stamp, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return stamp{}, err
	}
	s := stampOf(fi)
	// Not a link: there is no text to remember.
	s.dest, _ = os.Readlink(path)
	return s, nil
}

func stampOf(fi fs.FileInfo) stamp {
	s := stamp{mode: fi.Mode(), size: fi.Size(), mtime: fi.ModTime().UnixNano()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.dev, s.ino = uint64(st.Dev), uint64(st.Ino)
	}
	return s
}

// resolve follows the links in a path as far as it exists and adds the rest as written.
func resolve(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	dir := filepath.Dir(p)
	if dir == p {
		return p
	}
	return filepath.Join(resolve(dir), filepath.Base(p))
}

// within reports whether path is dir or under it. Both are clean and absolute.
func within(dir, path string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// sameFile reports whether two paths open the same file or folder.
func sameFile(a, b string) bool {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}
