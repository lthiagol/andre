package link

import (
	"crypto/sha256"
	"encoding/hex"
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

// Kind is what a step does.
type Kind int

const (
	KindLink        Kind = iota // nothing is there: make the link
	KindReplace                 // a link into the repo becomes the right one
	KindBackUp                  // the live file, or the user's link to a folder, goes to the backup, then the link or a folder of links takes its place
	KindKeepMine                // the live file goes into the package, then the link takes its place
	KindUnfold                  // a linked folder becomes a real one with a link per file
	KindRemove                  // the link goes away
	KindRemoveStale             // a link into the repo that leads to nothing goes away
	KindCopyOut                 // the link becomes a real copy
	KindPutBack                 // undo: a backup copy goes back over our link, as it was
	KindGiveBack                // undo of keep mine: the package's file goes back, and the home gets a copy of it as it is now
)

var kindNames = [...]string{"link", "replace", "back up and link", "keep mine", "unfold", "remove", "remove stale", "copy out", "put back", "give back"}

func (k Kind) String() string {
	if k < 0 || int(k) >= len(kindNames) {
		return fmt.Sprintf("Kind(%d)", int(k))
	}
	return kindNames[k]
}

// Answer is what to do about a conflict.
type Answer int

const (
	Unanswered Answer = iota
	KeepRepo          // back up what is there, then link
	KeepMine          // copy the live file into the package, then link
	Skip              // leave it as it is
)

var answerNames = [...]string{"unanswered", "keep repo", "keep mine", "skip"}

func (a Answer) String() string {
	if a < 0 || int(a) >= len(answerNames) {
		return fmt.Sprintf("Answer(%d)", int(a))
	}
	return answerNames[a]
}

// Step is one change to one path in the home.
type Step struct {
	Kind Kind
	// Source is empty when no package file or folder stands behind Target, as for a stale link.
	Package, Rel, Source, Target string
	Was                          string   // for people: "missing", "a real file", "a link to starship/..."
	Back                         string   // undo of a replaced link only: where it leads again, for people
	NotLinked                    []string // where a folder comes: what stays in the repo without a link or a copy; folders end in "/"
	Inside                       []Inner  // where a folder comes: what will be in it, by Rel

	link    string          // the link to make, as stow writes it
	folder  bool            // Target is a link, replaced by a real folder that holds inside
	inside  []entry         // by rel
	rels    map[string]bool // a linked folder only: the files andre links from it
	was     snap            // Target when the plan was made
	src     snap            // KindKeepMine, KindGiveBack: Source when the plan was made
	back    string          // KindPutBack, KindGiveBack: the backup's copy that goes back in place
	backWas snap            // back when the plan was made

	packageOnly bool // KindGiveBack: Target is a real file already, and stays
}

// WasLink is the target of the link that was at Target when the plan was made; "" when none was.
func (s Step) WasLink() string {
	if s.was.isLink() {
		return s.was.dest
	}
	return ""
}

// Folder says whether Target is a link that the step replaces by a real folder, which holds Inside.
func (s Step) Folder() bool { return s.folder }

// Inner is one file that a step puts in the folder it makes.
type Inner struct {
	Package, Rel string // Rel is relative to the home
	Copy         bool   // a real copy, not a link
}

// entry is one file of the real folder that replaces a linked one.
type entry struct {
	pkg, rel, source string
	link             string // empty: a real copy of source
}

// Choice is a conflict, which needs an answer before the plan can run. For a folder that is the
// user's own link to the package's folder, File is the folder, Foreign and still Folded, and one
// answer is for all files in it.
type Choice struct {
	File        File
	Answer      Answer // set it with Plan.Answer, which refuses what cannot be done
	CanKeepMine bool

	step    Step
	allowed []Answer
}

// Plan is every change that a wish needs. Making one changes nothing.
type Plan struct {
	Steps     []Step    // in the order they run; the answered conflicts run after them
	Conflicts []*Choice // in the order of the scan
	Left      []File    // files of dropped packages that are not their links, left alone; Foreign ones say Why
	Dead      []string  // undo only: the rels whose link led to nothing, so that the link goes and nothing comes back

	home string
	root string // with links resolved
}

// Wish says which packages to have linked and which to drop. A package in neither is not touched.
type Wish struct {
	Want, Drop []string
	CopyOut    bool // a dropped link becomes a real copy
}

// ErrClash means that two wanted packages have the same file, or one has a file where the other has a folder.
var ErrClash = errors.New("two packages have the same file")

// ErrChanged means that something in the home is no longer as the scan or the plan saw it.
var ErrChanged = errors.New("changed since the plan was made: look at the plan again")

// NewPlan works out the steps from a scan of home and root. It reads the home only to remember
// what is at each path, and a linked folder to name the files that will not be linked.
func NewPlan(home, root string, scan Result, w Wish) (*Plan, error) {
	b, err := newPlanner(home, root, scan, w)
	if err != nil {
		return nil, err
	}
	for _, f := range b.files {
		switch {
		case b.want[f.Package]:
			err = b.wanted(f)
		case b.drop[f.Package]:
			err = b.dropped(f)
		}
		if err != nil {
			return nil, err
		}
	}
	if err := b.staleLinks(scan.Stale); err != nil {
		return nil, err
	}
	if err := b.folderSteps(); err != nil {
		return nil, err
	}
	sortSteps(b.plan.Steps)
	return b.plan, nil
}

// sortSteps puts the steps in the order they run.
func sortSteps(steps []Step) {
	slices.SortStableFunc(steps, func(x, y Step) int {
		if d := x.order() - y.order(); d != 0 {
			return d
		}
		return strings.Compare(x.Target, y.Target)
	})
}

// Ready reports whether every conflict has an answer that can be carried out.
func (p *Plan) Ready() bool {
	for _, c := range p.Conflicts {
		if !slices.Contains(c.allowed, c.Answer) {
			return false
		}
	}
	return true
}

// Empty reports whether there is nothing to do and nothing to ask.
func (p *Plan) Empty() bool { return len(p.Steps) == 0 && len(p.Conflicts) == 0 }

// Allowed lists the answers that conflict i can have.
func (p *Plan) Allowed(i int) []Answer {
	if i < 0 || i >= len(p.Conflicts) {
		return nil
	}
	return slices.Clone(p.Conflicts[i].allowed)
}

// Answer sets the answer of conflict i. Unanswered takes an answer back.
func (p *Plan) Answer(i int, a Answer) error {
	if i < 0 || i >= len(p.Conflicts) {
		return fmt.Errorf("no conflict %d: the plan has %d", i, len(p.Conflicts))
	}
	c := p.Conflicts[i]
	if a != Unanswered && !slices.Contains(c.allowed, a) {
		return fmt.Errorf("%s: %q is not possible, %s is in the way at %s", c.File.Rel, a, c.File.Why, c.File.At)
	}
	c.Answer = a
	return nil
}

// Final lists every step in the order they will run, with the answered conflicts. One without an
// answer, or that is skipped, has no step.
func (p *Plan) Final() []Step {
	all, _ := p.steps()
	return all
}

// Within reports whether everything that p does or asks is in shown as well, from the same state of the
// home. p can do less: a dead link into the repo is right again once the file behind it is copied.
// What the package has is not compared, since shown can be from ScanCopies.
func (p *Plan) Within(shown *Plan) bool {
	step := func(x, y Step) bool {
		// A dead link to a folder is replaced, and one that leads somewhere again is unfolded: the same is made.
		kind := x.Kind == y.Kind || x.folder && y.folder && x.Kind == KindUnfold && y.Kind == KindReplace
		return kind && x.Package == y.Package && x.Target == y.Target && x.link == y.link && x.was.same(y.was) &&
			slices.Equal(x.inside, y.inside)
	}
	for _, x := range p.Steps {
		if !slices.ContainsFunc(shown.Steps, func(y Step) bool { return step(x, y) }) {
			return false
		}
	}
	for _, x := range p.Conflicts {
		if !slices.ContainsFunc(shown.Conflicts, func(y *Choice) bool {
			return x.File.Target == y.File.Target && x.File.At == y.File.At && x.File.Why == y.File.Why && slices.Equal(x.allowed, y.allowed) && step(x.step, y.step)
		}) {
			return false
		}
	}
	return true
}

// Fingerprint is a hex sha256 of what the plan would do and what it was made from. Two plans with
// the same fingerprint change the same things in the same way. It also looks at every package file
// that the plan names, as it is now: its content can go live with the plan.
// Behind a link to a folder only the folder itself counts, not its files.
func (p *Plan) Fingerprint() string {
	h := sha256.New()
	w := fpWriter{h}
	w.v(len(p.Steps))
	for _, s := range p.Steps {
		w.step(s)
	}
	w.v(len(p.Conflicts))
	for _, c := range p.Conflicts {
		w.s(c.File.Package)
		w.s(c.File.Rel)
		w.s(c.File.Source)
		w.s(c.File.Target)
		w.s(c.File.At)
		w.s(c.File.Why)
		w.v(int(c.Answer))
		w.v(len(c.allowed))
		for _, a := range c.allowed {
			w.v(int(a))
		}
		w.step(c.step)
	}
	w.v(len(p.Left))
	for _, f := range p.Left {
		w.s(f.Package)
		w.s(f.Target)
		w.s(f.Why)
	}
	w.v(len(p.Dead))
	for _, rel := range p.Dead {
		w.s(rel)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// fpWriter writes what a plan is made of for Fingerprint. Strings are quoted and every list is
// counted first, so that no two plans write the same bytes.
type fpWriter struct{ w io.Writer }

func (f fpWriter) v(x any)    { fmt.Fprintf(f.w, "%v\n", x) }
func (f fpWriter) s(x string) { fmt.Fprintf(f.w, "%q\n", x) }
func (f fpWriter) b(x bool) {
	if x {
		f.v(1)
	} else {
		f.v(0)
	}
}

func (f fpWriter) step(s Step) {
	f.v(int(s.Kind))
	f.s(s.Package)
	f.s(s.Rel)
	f.s(s.Source)
	f.s(s.Target)
	f.s(s.Was)
	f.s(s.Back)
	f.v(len(s.NotLinked))
	for _, x := range s.NotLinked {
		f.s(x)
	}
	f.v(len(s.Inside))
	for _, x := range s.Inside {
		f.s(x.Package)
		f.s(x.Rel)
		f.b(x.Copy)
	}
	f.s(s.link)
	f.b(s.folder)
	f.v(len(s.inside))
	for _, e := range s.inside {
		f.s(e.pkg)
		f.s(e.rel)
		f.s(e.source)
		f.s(e.link)
		f.now(e.source)
	}
	f.v(len(s.rels))
	for _, r := range slices.Sorted(maps.Keys(s.rels)) {
		f.s(r)
		f.b(s.rels[r])
	}
	f.snap(s.was)
	f.now(s.Source)
	f.b(s.packageOnly)
	f.s(s.back)
	if s.back != "" {
		f.snap(s.backWas)
		f.now(s.back)
	}
}

// now writes what is at a path at this moment, and behind it when it is a link.
func (f fpWriter) now(path string) {
	s, err := take(path)
	f.snap(s)
	f.b(err == nil)
	if s.isLink() {
		fi, err := os.Stat(path)
		s, err = snapOf(path, fi, err, os.Readlink)
		f.snap(s)
		f.b(err == nil)
	}
}

// snap writes what was at a path. A folder counts only as what snap.same compares, so that a
// file put in it does not change the plan.
func (f fpWriter) snap(s snap) {
	f.b(s.exists)
	if s.mode.IsDir() {
		f.v(uint32(s.mode.Type()))
		f.v(s.dev)
		f.v(s.ino)
		return
	}
	f.v(uint32(s.mode))
	f.v(s.size)
	f.v(s.mtime)
	f.v(s.dev)
	f.v(s.ino)
	f.s(s.dest)
}

// steps is everything to run, with the answered conflicts, and the files that are skipped.
func (p *Plan) steps() (all []Step, skipped []File) {
	all = slices.Clone(p.Steps)
	for _, c := range p.Conflicts {
		s := c.step
		switch c.Answer {
		case KeepRepo:
			s.Kind = KindBackUp
		case KeepMine:
			s.Kind = KindKeepMine
		default:
			skipped = append(skipped, c.File)
			continue
		}
		all = append(all, s)
	}
	return all, skipped
}

// order puts removes first, then folders, then links.
func (s Step) order() int {
	switch {
	case s.folder:
		return 1
	case s.Kind == KindRemove, s.Kind == KindRemoveStale, s.Kind == KindCopyOut:
		return 0
	}
	return 2
}

// planner holds what NewPlan needs while it works.
type planner struct {
	plan               *Plan
	home, root         string
	realHome, realRoot string // with links resolved: stow works its links out from these
	copyOut            bool
	want, drop         map[string]bool
	rootInfo           fs.FileInfo
	files              []File            // of the packages in the wish, as they are now
	seen               map[string]snap   // what was at a path just before its file was judged again
	taken              map[string]string // rel of each wanted file and its package
	opened             map[string]bool   // the links that this plan takes away although a folder may be needed there
	asked              map[string]bool   // those of opened that are the user's: they go only after a yes
	folders            map[string]*folder
}

// folder is a linked folder on its way to become a real one, or to go.
type folder struct {
	step   Step
	inside []entry
	source string // the package's folder behind the link; empty for a stale link
	rels   map[string]bool
	noCopy []string // dropped files whose copy has no place
	choice *Choice  // the question, when the link is the user's
}

func newPlanner(home, root string, scan Result, w Wish) (*planner, error) {
	b := &planner{
		copyOut: w.CopyOut,
		want:    map[string]bool{}, drop: map[string]bool{},
		seen: map[string]snap{}, taken: map[string]string{}, opened: map[string]bool{}, asked: map[string]bool{}, folders: map[string]*folder{},
	}
	var err error
	if b.home, err = filepath.Abs(home); err != nil {
		return nil, err
	}
	if b.root, err = filepath.Abs(root); err != nil {
		return nil, err
	}
	if b.realHome, err = filepath.EvalSymlinks(b.home); err != nil {
		return nil, fmt.Errorf("home %s: %w", home, err)
	}
	if b.realRoot, err = filepath.EvalSymlinks(b.root); err != nil {
		return nil, fmt.Errorf("packages folder %s: %w", root, err)
	}
	if b.rootInfo, err = os.Stat(b.realRoot); err != nil {
		return nil, fmt.Errorf("packages folder %s: %w", root, err)
	}
	b.plan = &Plan{home: b.home, root: b.realRoot}
	for _, p := range w.Want {
		b.want[p] = true
	}
	for _, p := range w.Drop {
		if b.want[p] {
			return nil, fmt.Errorf("package %s is both wanted and dropped", p)
		}
		b.drop[p] = true
	}
	if err := b.covered(scan); err != nil {
		return nil, err
	}
	for _, f := range scan.Files {
		if f.Target != filepath.Join(b.home, filepath.FromSlash(f.Rel)) || !inside(b.root, f.Source) {
			return nil, fmt.Errorf("%s of package %s was scanned in another home or repo", f.Rel, f.Package)
		}
		if !b.want[f.Package] && !b.drop[f.Package] {
			continue
		}
		if f, err = b.again(f); err != nil {
			return nil, err
		}
		b.files = append(b.files, f)
	}
	if err := b.claim(); err != nil {
		return nil, err
	}
	for _, s := range scan.Stale {
		b.opened[s.Path] = true
	}
	return b, nil
}

// covered refuses a wish for a package that was not scanned: its plan would look done.
func (b *planner) covered(scan Result) error {
	names := map[string]bool{}
	for _, name := range scan.Packages {
		names[name] = true
	}
	if scan.Packages == nil {
		for _, f := range scan.Files {
			names[f.Package] = true
		}
	}
	for _, wish := range []map[string]bool{b.want, b.drop} {
		for _, name := range slices.Sorted(maps.Keys(wish)) {
			if !names[name] {
				return fmt.Errorf("no package %q was found in %s", name, b.root)
			}
		}
	}
	return nil
}

// again judges a file that may get a step once more: the scan can be minutes old, and a link that
// is no longer ours must not be taken for one.
func (b *planner) again(f File) (File, error) {
	if f.State == Linked && f.Via == "" && b.want[f.Package] {
		return f, nil
	}
	at := f.Target
	if f.At != "" {
		at = f.At
	}
	if err := b.look(at); err != nil {
		return f, err
	}
	now := f
	err := classify(&now, strings.TrimSuffix(f.Source, string(filepath.Separator)+filepath.FromSlash(f.Rel)), b.home, b.realRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return f, fmt.Errorf("%w: %w", err, ErrChanged)
	}
	if err != nil {
		return f, err
	}
	if now.State != f.State || now.At != f.At || now.Why != f.Why {
		return f, fmt.Errorf("%s: %w", at, ErrChanged)
	}
	return now, nil
}

// look remembers what is at path. It runs before the path is judged, so that Apply sees any
// change after that.
func (b *planner) look(path string) error {
	if _, ok := b.seen[path]; ok {
		return nil
	}
	s, err := take(path)
	if err == nil {
		b.seen[path] = s
	}
	return err
}

// claim fills taken and opened, and refuses wanted files that cannot be linked together.
func (b *planner) claim() error {
	for _, f := range b.files {
		if b.opens(f) {
			at := f.At
			if f.State == Linked {
				at = f.Target
			}
			b.opened[at] = true
			if f.Foreign {
				b.asked[at] = true
			}
		}
		if !b.want[f.Package] || b.want[f.Via] {
			continue
		}
		if err := b.outsideRepo(f); err != nil {
			return err
		}
		if other, ok := b.taken[f.Rel]; ok {
			return fmt.Errorf("%w: %s and %s both have %s", ErrClash, other, f.Package, f.Rel)
		}
		b.taken[f.Rel] = f.Package
	}
	for _, f := range b.files {
		if parent, ok := b.takenParent(f.Rel); ok && b.want[f.Package] && !b.want[f.Via] {
			return fmt.Errorf("%w: %s has the file %s, but %s needs a folder there for %s",
				ErrClash, b.taken[parent], parent, f.Package, f.Rel)
		}
	}
	return nil
}

// opens reports whether this plan takes away the link that f was found by, or that is in its way.
func (b *planner) opens(f File) bool {
	if f.Foreign {
		return f.State == Folded && b.want[f.Package]
	}
	switch f.State {
	case Linked:
		return b.drop[f.Package] && f.Via == ""
	case Folded:
		return f.Via == "" || (b.want[f.Package] && !b.want[f.Via])
	case Conflict:
		return b.want[f.Package] && f.Ours && f.At != f.Target
	}
	return false
}

// outsideRepo refuses a file whose place in the home is in the packages folder: its link would
// become a file of a package.
func (b *planner) outsideRepo(f File) error {
	at := b.home
	for _, name := range strings.Split(f.Rel, "/") {
		at = filepath.Join(at, name)
		fi, err := os.Lstat(at)
		if err != nil || !fi.IsDir() {
			return nil // missing, or a link: the state says what to do
		}
		if os.SameFile(fi, b.rootInfo) {
			return fmt.Errorf("%s of package %s would be linked inside the packages folder %s: move the repo to another folder, or ignore the file", f.Rel, f.Package, b.root)
		}
	}
	return nil
}

// takenParent finds a wanted file where rel needs a folder.
func (b *planner) takenParent(rel string) (string, bool) {
	for i, c := range rel {
		if c == '/' {
			if _, ok := b.taken[rel[:i]]; ok {
				return rel[:i], true
			}
		}
	}
	return "", false
}

func (b *planner) wanted(f File) error {
	if b.want[f.Via] {
		return nil // the other package's link serves both
	}
	switch f.State {
	case Linked:
		if f.Via == "" {
			return nil
		}
		s, err := b.step(f)
		if err != nil {
			return err
		}
		s.Kind = KindReplace
		b.plan.Steps = append(b.plan.Steps, s)
		return nil
	case Folded:
		return b.intoFolder(f, true)
	case Conflict:
		// The link in the way becomes a real folder in this same plan.
		if f.At != f.Target && b.opened[f.At] {
			return b.intoFolder(f, true)
		}
		return b.conflict(f)
	}
	s, err := b.step(f)
	if err != nil {
		return err
	}
	if f.State == Same {
		s.Kind = KindBackUp
	}
	if (f.State == Missing) == s.was.exists || (f.State == Same && !s.was.mode.IsRegular()) {
		return fmt.Errorf("%s: %w", f.Target, ErrChanged)
	}
	b.plan.Steps = append(b.plan.Steps, s)
	return nil
}

func (b *planner) conflict(f File) error {
	s, err := b.step(f)
	if err != nil {
		return err
	}
	c := &Choice{File: f, step: s, allowed: []Answer{Skip}}
	if f.At == f.Target {
		if !s.was.exists {
			return fmt.Errorf("%s: %w", f.Target, ErrChanged)
		}
		if s.was.isLink() {
			if f.Ours {
				s.Kind = KindReplace
				b.plan.Steps = append(b.plan.Steps, s)
				return nil
			}
			c.allowed = []Answer{KeepRepo, Skip}
		}
		if s.was.mode.IsRegular() {
			c.allowed = []Answer{KeepRepo, Skip}
			if c.step.src, err = take(f.content()); err != nil {
				return err
			}
			if f.original != "" || c.step.src.mode.IsRegular() && c.step.src.exists {
				c.CanKeepMine = true
				c.allowed = []Answer{KeepRepo, KeepMine, Skip}
			}
		}
	}
	b.plan.Conflicts = append(b.plan.Conflicts, c)
	return nil
}

func (b *planner) dropped(f File) error {
	_, taken := b.taken[f.Rel]
	if f.Via != "" {
		// The link is the other package's, which drops it itself when it has to go.
		if !taken && !b.drop[f.Via] && !b.want[f.Via] {
			b.plan.Left = append(b.plan.Left, f)
		}
		return nil
	}
	if f.Foreign {
		if !taken && !b.opened[f.At] {
			b.plan.Left = append(b.plan.Left, f)
		}
		return nil
	}
	switch f.State {
	case Folded:
		return b.intoFolder(f, false)
	case Linked:
		if taken {
			return nil // the wanted package's step replaces the link
		}
		if b.takenUnder(f.Rel) {
			d, err := b.folderAt(f.Target)
			if err == nil && b.copyOut {
				d.noCopy = append(d.noCopy, f.Rel) // a folder comes in its place
			}
			return err
		}
		s, err := b.step(f)
		if err != nil {
			return err
		}
		if !s.was.isLink() {
			return fmt.Errorf("%s: %w", f.Target, ErrChanged)
		}
		s.Kind = KindRemove
		if b.copyOut {
			s.Kind = KindCopyOut
		}
		b.plan.Steps = append(b.plan.Steps, s)
	case Same, Conflict:
		if !taken && !b.opened[f.At] {
			b.plan.Left = append(b.plan.Left, f)
		}
	}
	return nil
}

// intoFolder adds a file to the step that replaces the linked folder at f.At.
func (b *planner) intoFolder(f File, wanted bool) error {
	d, err := b.folderAt(f.At)
	if err != nil {
		return err
	}
	if b.asked[f.At] && d.choice == nil {
		d.choice = &Choice{allowed: []Answer{KeepRepo, Skip}}
		b.plan.Conflicts = append(b.plan.Conflicts, d.choice)
	}
	if f.State == Folded {
		// The folder's step belongs to the package behind the link; a wanted one goes first.
		if d.source == "" || wanted {
			d.step.Package = f.Package
			d.source = strings.TrimSuffix(f.Source, strings.TrimPrefix(f.Target, f.At))
			d.step.Source = d.source
		}
		if wanted {
			d.step.Kind = KindUnfold
		}
		d.rels[f.Rel] = true
	}
	e := entry{pkg: f.Package, rel: f.Rel, source: f.Source}
	if wanted {
		if e.link, err = b.linkTo(f); err != nil {
			return err
		}
	} else if !b.copyOut || b.nearTaken(f.Rel) {
		return nil
	}
	d.inside = append(d.inside, e)
	return nil
}

// nearTaken reports whether a wanted package has rel, a parent of it or a file under it.
func (b *planner) nearTaken(rel string) bool {
	if _, ok := b.taken[rel]; ok {
		return true
	}
	if _, ok := b.takenParent(rel); ok {
		return true
	}
	return b.takenUnder(rel)
}

// takenUnder reports whether a wanted file needs a folder at rel.
func (b *planner) takenUnder(rel string) bool {
	for t := range b.taken {
		if strings.HasPrefix(t, rel+"/") {
			return true
		}
	}
	return false
}

func (b *planner) folderAt(at string) (*folder, error) {
	if d, ok := b.folders[at]; ok {
		return d, nil
	}
	rel, err := filepath.Rel(b.home, at)
	if err != nil {
		return nil, err
	}
	if err := b.look(at); err != nil {
		return nil, err
	}
	was := b.seen[at]
	if !was.isLink() {
		return nil, fmt.Errorf("%s: %w", at, ErrChanged)
	}
	d := &folder{rels: map[string]bool{}}
	d.step = Step{Kind: KindRemove, Rel: filepath.ToSlash(rel), Target: at, Was: b.describe(at, was), was: was, folder: true}
	b.folders[at] = d
	return d, nil
}

func (b *planner) staleLinks(links []Stale) error {
	for _, l := range links {
		rel, err := filepath.Rel(b.home, l.Path)
		if err != nil {
			return err
		}
		if _, ok := b.taken[filepath.ToSlash(rel)]; ok || b.folders[l.Path] != nil {
			continue // another step already puts something else there
		}
		if err := b.look(l.Path); err != nil {
			return err
		}
		was := b.seen[l.Path]
		if now, ok := staleLink(l.Path, b.home, b.realRoot); !ok || now != l {
			return fmt.Errorf("%s: %w", l.Path, ErrChanged)
		}
		b.plan.Steps = append(b.plan.Steps, Step{
			Kind: KindRemoveStale, Rel: filepath.ToSlash(rel), Target: l.Path, Was: b.describe(l.Path, was), was: was,
		})
	}
	return nil
}

func (b *planner) folderSteps() error {
	for _, d := range b.folders {
		s := d.step
		if _, ok := b.taken[s.Rel]; ok {
			continue // a wanted file takes the whole place of the link
		}
		s.inside = d.inside
		slices.SortFunc(s.inside, func(x, y entry) int { return strings.Compare(x.rel, y.rel) })
		for _, e := range s.inside {
			s.Inside = append(s.Inside, Inner{Package: e.pkg, Rel: e.rel, Copy: e.link == ""})
		}
		s.NotLinked = d.noCopy
		if s.Kind != KindUnfold && len(s.inside) > 0 {
			s.Kind = KindReplace
			if slices.ContainsFunc(s.inside, func(e entry) bool { return e.link == "" }) {
				s.Kind = KindCopyOut
			}
			if s.Package == "" {
				s.Package = s.inside[0].pkg
			}
		}
		if s.Kind == KindRemove {
			s.folder = false // only the link goes, like any other
		}
		if d.source != "" {
			var err error
			s.rels = d.rels
			if s.NotLinked, err = notLinked(d.source, s.Rel, d.rels); err != nil {
				return err
			}
		}
		if c := d.choice; c != nil {
			c.step = s
			c.File = File{Package: s.Package, Rel: s.Rel, Source: s.Source, Target: s.Target,
				State: Folded, At: s.Target, Foreign: true, Why: "a link to " + s.was.dest}
			continue
		}
		b.plan.Steps = append(b.plan.Steps, s)
	}
	return nil
}

// notLinked lists what is under dir, which is at rel in the home, and not in rels. A folder
// with none of rels under it is listed once, as "name/".
func notLinked(dir, rel string, rels map[string]bool) ([]string, error) {
	parents := map[string]bool{rel: true}
	for r := range rels {
		for i, c := range r {
			if c == '/' {
				parents[r[:i]] = true
			}
		}
	}
	var out []string
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("read %s: %w", dir, err)
		}
		for _, e := range entries {
			r := rel + "/" + e.Name()
			switch {
			case isTemp(e.Name()):
			case e.IsDir() && parents[r]:
				if err := walk(filepath.Join(dir, e.Name()), r); err != nil {
					return err
				}
			case e.IsDir():
				out = append(out, r+"/")
			case !rels[r]:
				out = append(out, r)
			}
		}
		return nil
	}
	err := walk(dir, rel)
	slices.Sort(out)
	return out, err
}

// step is a KindLink step for f, with what is at its target now.
func (b *planner) step(f File) (Step, error) {
	if err := b.look(f.Target); err != nil {
		return Step{}, err
	}
	was := b.seen[f.Target]
	link, err := b.linkTo(f)
	if err != nil {
		return Step{}, err
	}
	return Step{
		Kind: KindLink, Package: f.Package, Rel: f.Rel, Source: f.Source, Target: f.Target,
		Was: b.describe(f.Target, was), link: link, was: was,
	}, nil
}

// linkTo is the link that stow writes for f: up to the home, then down to the source, with the
// links in the paths of the home and the repo resolved, but not those inside them.
func (b *planner) linkTo(f File) (string, error) {
	src, err := filepath.Rel(b.root, f.Source)
	if err != nil {
		return "", err
	}
	down, err := filepath.Rel(b.realHome, filepath.Join(b.realRoot, src))
	if err != nil {
		return "", err
	}
	return strings.Repeat("../", strings.Count(f.Rel, "/")) + down, nil
}

// describe says for people what is at path.
func (b *planner) describe(path string, s snap) string {
	switch {
	case !s.exists:
		return "missing"
	case s.isLink():
		if in, ok := inRepo(path, s.dest, b.realRoot); ok {
			return "a link to " + filepath.ToSlash(in)
		}
		return "a link to " + s.dest
	case s.mode.IsRegular():
		return "a real file"
	case s.mode.IsDir():
		return "a folder"
	}
	return "a special file"
}

// inside reports whether path is under dir. Both are clean and absolute.
func inside(dir, path string) bool {
	return strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// snap is what was at a path: enough to see that something else, or a new version, is there now.
type snap struct {
	exists   bool
	mode     fs.FileMode
	size     int64
	mtime    int64
	dev, ino uint64
	dest     string // links only
}

func (s snap) isLink() bool { return s.mode&fs.ModeSymlink != 0 }

// same compares what is at a path. A folder is the same one whatever was put in it.
func (s snap) same(o snap) bool {
	if s.mode.IsDir() && o.mode.IsDir() {
		return s.exists == o.exists && s.dev == o.dev && s.ino == o.ino
	}
	return s == o
}

// take reads what is at path, without following a link there.
func take(path string) (snap, error) {
	fi, err := os.Lstat(path)
	return snapOf(path, fi, err, os.Readlink)
}

// snapOf makes a snap of what Lstat gave for path.
func snapOf(path string, fi fs.FileInfo, err error, readlink func(string) (string, error)) (snap, error) {
	if gone(err) {
		return snap{}, nil
	}
	if err != nil {
		return snap{}, fmt.Errorf("read %s: %w", path, err)
	}
	s := snap{exists: true, mode: fi.Mode(), size: fi.Size(), mtime: fi.ModTime().UnixNano()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.dev, s.ino = uint64(st.Dev), uint64(st.Ino)
	}
	if s.isLink() {
		if s.dest, err = readlink(path); err != nil {
			return snap{}, fmt.Errorf("read link %s: %w", path, err)
		}
	}
	return s, nil
}
