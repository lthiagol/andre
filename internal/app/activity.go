package app

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"andre/internal/link"
)

// Activity is one change that andre made on this machine.
type Activity struct {
	ID      string    // 8 random hex, unique in the file
	Time    time.Time // a.now(), with its zone
	From    string    // App.From: "tui" or "command"
	Do      string    // links, rename, delete, take-out, move, import, new-package, local, save-profile, delete-profile, sync, init, skill; delete-profile keeps neither the comments nor the place of the profile in andre.yml
	Title   string    // what people read: Change.Title, or a like one
	Repo    string    // absolute
	Partial bool      // it failed, and not everything was put back
	Before  Choice    // profile and extras of config.yml when this run began, under the lock
	After   Choice    // and after
	Steps   []ActivityStep
	Saved   []link.Saved // originals and their copies in the backup
	Backup  string
	Trash   string
	Deleted bool // take-out: the copies were deleted, not put in the trash, so Trash is "" and only Partial can be put back

	Package string      // rename: the old name; delete, take-out, move, import, new-package: the package
	To      string      // rename: the new name; move: the package the files went to
	Files   []string    // take-out, move, import: the rels; skill: the file written
	Had     []string    // move, import: the chosen rels that the other package or this one had already, equal or its own
	Lists   []string    // delete, rename: the profiles that listed the package
	Places  []ListPlace // delete: the place of the package in each of those profiles' lists

	Joined     string          // import: the profile that the package went into, "" for none; an extra shows in Before and After
	NewPackage bool            // import: the import made the package
	FromHome   bool            // import: the files came from the home, so a real file there was the same file
	Imported   []ImportedFiles // links: the copies of stopped imports that these links now use, which ends those imports
	Rest       bool            // the rest of a stopped change: the facts are only of this part, so this entry and the one before it cannot be undone
	Undoes     string          // undo: the ID of the entry that it put back
	Local      *localFacts     // local: the shared file, and whether the change added its include

	ProfileBefore *ProfileEdit // save-profile, delete-profile: what was there before; nil for a new one
	ProfileAfter  *ProfileEdit // save-profile: what is there now

	Commit         string // sync: the commit made
	Pulled, Pushed int    // sync: commits

	RepoBefore string      // init: the repo that config.yml named before, absolute; "" for a first init
	How        string      // init: Created, Cloned or Opened
	Found      []FoundLink // init: the links into the repo that the home had already, such as those of stow
}

// FoundLink is a link into a package: which one, and where it is.
type FoundLink struct{ Package, Target string }

// Choice is the profile and the extras of config.yml.
type Choice struct {
	Profile string
	Extras  []string
}

// ListPlace is where a package was in the packages list of a profile: Index is its place there.
type ListPlace struct {
	Profile string
	Index   int
}

// ImportedFiles are the copies of an import into Package that a stopped review left, by Rel.
type ImportedFiles struct {
	Package string
	Files   []string
}

// ActivityStep is one link that a change made, or left after it was undone.
type ActivityStep struct {
	Kind, Package, Rel, Source, Target string
	WasLink                            string      // the target of the link that was there before; "" when none
	WasPackage                         string      // the package that this link led to; "" when none
	Folder                             bool        // Target is a folder that the step made, and Inside is in it
	Inside                             []string    // where a folder comes: the rels put in it
	Links                              []FoundLink // those of Inside that are links; the others are real copies
}

// Summary is what x did, in a few words: for andre log and for the interface.
func (x Activity) Summary() string {
	var s string
	switch x.Do {
	case "links":
		s = x.linksSummary()
	case "rename":
		s = x.Package + " to " + x.To
	case "delete", "take-out":
		s = "in the trash"
		if x.Deleted {
			s = "deleted"
		}
	case "skill":
		s = "written"
	case "move":
		s = count(len(x.Files), "file") + " to " + x.To
		switch {
		case len(x.Files) == 0 && len(x.Had) > 0:
			s = count(len(x.Had), "file") + ", there already"
		case len(x.Had) > 0:
			s += ", " + count(len(x.Had), "file") + " there already"
		}
	case "import":
		if len(x.Files) == 0 {
			s = x.linksSummary()
		} else {
			s = count(len(x.Files), "file") + " into " + x.Package
		}
	case "new-package", "local":
		s = "created"
	case "save-profile":
		s = "saved"
	case "delete-profile":
		s = "deleted"
	case "sync":
		return x.syncSummary()
	case "undo":
		s = "put back"
	case "init": // the title has the repo
	default:
		s = x.Do
	}
	if x.Rest {
		s += ", the rest of a stopped change"
	}
	if x.Partial {
		s = strings.TrimPrefix(s+", not finished", ", ")
	}
	return s
}

// linksSummary counts the links that were made and the ones that went away.
func (x Activity) linksSummary() string {
	made, removed := 0, 0
	for _, s := range x.Steps {
		switch s.Kind {
		case link.KindRemove.String(), link.KindRemoveStale.String(), link.KindCopyOut.String():
			removed++
		default:
			made++
		}
	}
	var s string
	switch {
	case made == 0 && removed > 0:
		s = count(removed, "link") + " removed"
	case removed > 0:
		s = fmt.Sprintf("%s, %d removed", count(made, "link"), removed)
	default:
		s = count(made, "link")
	}
	if len(x.Saved) > 0 {
		s += ", " + count(len(x.Saved), "backup")
	}
	return s
}

// syncSummary says what was sent and received. A sync that failed says so after that: "then
// stopped" when something was sent, "not sent" when a commit waits to be.
func (x Activity) syncSummary() string {
	var parts []string
	if x.Commit != "" && x.Pushed == 0 {
		parts = append(parts, "committed")
	}
	if x.Pushed > 0 {
		parts = append(parts, count(x.Pushed, "commit")+" sent")
	}
	if x.Pulled > 0 {
		parts = append(parts, fmt.Sprintf("%d received", x.Pulled))
	}
	if x.Backup != "" {
		parts = append(parts, "files put right")
	}
	switch {
	case !x.Partial && len(parts) == 0:
		return "nothing sent or received"
	case !x.Partial:
		return strings.Join(parts, ", ")
	case x.Pushed > 0:
		return strings.Join(parts, ", ") + ", then stopped"
	case x.Commit != "":
		return strings.Join(parts, ", ") + ", not sent"
	case len(parts) == 0:
		return "not sent"
	default:
		return strings.Join(parts, ", ") + ", then stopped"
	}
}

// count is "1 file", "2 files", as in cmd/andre.
func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// activityFile is the log: State/activity.jsonl, one JSON object per line, oldest first.
func (a App) activityFile() string { return filepath.Join(a.Paths.State, "activity.jsonl") }

const (
	activityMax  = 2000 // the log is shortened when it has more lines than this
	activityKeep = 1000 // and then keeps this many, the newest
)

// record writes x to the activity log, in one write that is flushed. The caller holds the lock. It
// never fails the action: an error goes to Warn.
func (a App) record(x Activity) {
	if err := a.appendActivity(x); err != nil && a.Warn != nil {
		a.Warn(fmt.Errorf("the change is done, but not in the activity log: %w", err))
	}
}

// appendActivity adds x as the last line. A line that a killed write left open is closed first.
func (a App) appendActivity(x Activity) error {
	if err := os.MkdirAll(a.Paths.State, 0o700); err != nil {
		return err
	}
	path := a.activityFile()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	old, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	if x.ID == "" {
		x.ID = freshID(old)
	}
	x.Rest = x.rests(activityLines(old))
	data, err := json.Marshal(toWire(x))
	if err != nil {
		return err
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		data = append([]byte("\n"), data...)
	}
	data = append(data, '\n')
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if lines := activityLines(append(old, data...)); len(lines) > activityMax {
		shortenActivity(path, lines[len(lines)-activityKeep:]) // when it fails, the next action tries again
	}
	return nil
}

// freshID is an id that the log does not have yet.
func freshID(log []byte) string {
	for {
		var b [4]byte
		rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		if !bytes.Contains(log, []byte(`"ID":"`+id+`"`)) {
			return id
		}
	}
}

// rests says whether x is the rest of a change that was stopped: a rename, move, delete or take-out
// whose newest earlier run is Partial, or that began with a note of a stopped one. log holds the
// lines of the log, oldest first. The other kinds are never the rest, but an import that goes on
// after a stop is, by its note.
func (x Activity) rests(log []string) bool {
	switch x.Do {
	case "import":
		return x.Rest
	case "rename", "move", "delete", "take-out":
		return x.Rest || partialBefore(log, x)
	}
	return false
}

// partialBefore says whether the newest entry of log for the same change as x is Partial: the same
// action on the same packages, and for a move or a take-out also with a file of x.
func partialBefore(log []string, x Activity) bool {
	for i := len(log) - 1; i >= 0; i-- {
		var w activityWire
		if json.Unmarshal([]byte(log[i]), &w) != nil {
			continue
		}
		e := w.activity()
		if e.Repo != x.Repo || e.Do != x.Do || e.Package != x.Package || e.To != x.To || e.Deleted {
			continue
		}
		if (x.Do == "move" || x.Do == "take-out") && !overlap(e.Files, x.Files) {
			continue
		}
		return e.Partial
	}
	return false
}

// overlap says whether a and b have a file in common.
func overlap(a, b []string) bool {
	return slices.ContainsFunc(a, func(x string) bool { return slices.Contains(b, x) })
}

// activityLines lists the lines of the log that are not empty.
func activityLines(log []byte) []string {
	var out []string
	for _, line := range strings.Split(string(log), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// shortenActivity replaces the log by the lines in keep, in one step.
func shortenActivity(path string, keep []string) {
	tmp := tempName(path)
	if writeFresh(tmp, strings.NewReader(strings.Join(keep, "\n")+"\n"), 0o600) != nil || os.Rename(tmp, path) != nil {
		os.Remove(tmp)
		return
	}
	syncDir(filepath.Dir(path))
}

// Activities lists the log, the newest first. Without a log there are none. A line that cannot be
// read is left out and counted in bad. A change that was killed, and that no lock has logged yet, is on
// top as a partial one: it must not be overlooked. It takes no lock and changes nothing.
func (a App) Activities() (list []Activity, bad int, err error) {
	note, noted := a.readUnfinished() // first: when it is logged in between, the log has it
	list, bad, err = a.readActivities()
	if err == nil && noted && !slices.ContainsFunc(list, func(x Activity) bool { return x.ID == note.ID }) {
		list = append([]Activity{note}, list...)
	}
	return list, bad, err
}

// readActivities is Activities for what is in the log only.
func (a App) readActivities() (list []Activity, bad int, err error) {
	f, err := os.OpenFile(a.activityFile(), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, err
	}
	for _, line := range activityLines(data) {
		var w activityWire
		if json.Unmarshal([]byte(line), &w) != nil {
			bad++
			continue
		}
		list = append(list, w.activity())
	}
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, bad, nil
}

// exact is a string that survives JSON when it is not valid UTF-8, as a file name may be. It is
// the same as link's, which keeps the journal.
type exact string

func (e exact) MarshalText() ([]byte, error) { return []byte(strconv.QuoteToASCII(string(e))), nil }

func (e *exact) UnmarshalText(b []byte) error {
	s, err := strconv.Unquote(string(b))
	*e = exact(s)
	return err
}

// activityWire is one line of the log. Every string that can hold a name or a path is exact.
type activityWire struct {
	ID             string
	Time           time.Time
	From           string
	Do             string
	Title          exact
	Repo           exact
	Partial        bool
	Before, After  choiceWire
	Steps          []stepWire
	Saved          []savedWire
	Backup, Trash  exact
	Deleted        bool
	Package, To    exact
	Files, Had     []exact
	Lists          []exact
	Places         []placeWire
	Joined         exact
	NewPackage     bool
	FromHome       bool
	Imported       []importedWire
	Rest           bool
	Undoes         string
	ProfileBefore  *profileWire
	ProfileAfter   *profileWire
	Commit         string
	Pulled, Pushed int
	RepoBefore     exact
	How            string
	Found          []foundWire
	Local          *localWire
}

type foundWire struct{ Package, Target exact }

type choiceWire struct {
	Profile exact
	Extras  []exact
}

type stepWire struct {
	Kind, Package, Rel, Source, Target, WasLink, WasPackage exact
	Folder                                                  bool
	Inside                                                  []exact
	Links                                                   []foundWire `json:",omitempty"`
}

type savedWire struct {
	Path, Copy exact
}

type placeWire struct {
	Profile exact
	Index   int
}

type importedWire struct {
	Package exact
	Files   []exact
}

type profileWire struct {
	Name     exact
	Includes []exact
	Packages []exact
}

func toWire(x Activity) activityWire {
	w := activityWire{
		ID: x.ID, Time: x.Time, From: x.From, Do: x.Do, Title: exact(x.Title), Repo: exact(x.Repo),
		Partial: x.Partial, Before: choiceToWire(x.Before), After: choiceToWire(x.After),
		Backup: exact(x.Backup), Trash: exact(x.Trash), Deleted: x.Deleted, Package: exact(x.Package), To: exact(x.To),
		Files: exacts(x.Files), Had: exacts(x.Had), Lists: exacts(x.Lists), Joined: exact(x.Joined), NewPackage: x.NewPackage, FromHome: x.FromHome,
		Rest: x.Rest, Undoes: x.Undoes, Commit: x.Commit, Pulled: x.Pulled, Pushed: x.Pushed,
		ProfileBefore: profileToWire(x.ProfileBefore), ProfileAfter: profileToWire(x.ProfileAfter),
		RepoBefore: exact(x.RepoBefore), How: x.How,
	}
	w.Local = localToWire(x.Local)
	for _, p := range x.Places {
		w.Places = append(w.Places, placeWire{exact(p.Profile), p.Index})
	}
	for _, f := range x.Imported {
		w.Imported = append(w.Imported, importedWire{exact(f.Package), exacts(f.Files)})
	}
	for _, s := range x.Steps {
		var links []foundWire
		for _, f := range s.Links {
			links = append(links, foundWire{exact(f.Package), exact(f.Target)})
		}
		w.Steps = append(w.Steps, stepWire{Kind: exact(s.Kind), Package: exact(s.Package), Rel: exact(s.Rel), Source: exact(s.Source),
			Target: exact(s.Target), WasLink: exact(s.WasLink), WasPackage: exact(s.WasPackage), Folder: s.Folder, Inside: exacts(s.Inside), Links: links})
	}
	for _, f := range x.Found {
		w.Found = append(w.Found, foundWire{exact(f.Package), exact(f.Target)})
	}
	for _, s := range x.Saved {
		w.Saved = append(w.Saved, savedWire{exact(s.Path), exact(s.Copy)})
	}
	return w
}

func (w activityWire) activity() Activity {
	x := Activity{
		ID: w.ID, Time: w.Time, From: w.From, Do: w.Do, Title: string(w.Title), Repo: string(w.Repo),
		Partial: w.Partial, Before: w.Before.choice(), After: w.After.choice(),
		Backup: string(w.Backup), Trash: string(w.Trash), Deleted: w.Deleted, Package: string(w.Package), To: string(w.To),
		Files: strs(w.Files), Had: strs(w.Had), Lists: strs(w.Lists), Joined: string(w.Joined), NewPackage: w.NewPackage, FromHome: w.FromHome,
		Rest: w.Rest, Undoes: w.Undoes, Commit: w.Commit, Pulled: w.Pulled, Pushed: w.Pushed,
		ProfileBefore: w.ProfileBefore.edit(), ProfileAfter: w.ProfileAfter.edit(),
		RepoBefore: string(w.RepoBefore), How: w.How,
	}
	for _, p := range w.Places {
		x.Places = append(x.Places, ListPlace{string(p.Profile), p.Index})
	}
	for _, f := range w.Imported {
		x.Imported = append(x.Imported, ImportedFiles{string(f.Package), strs(f.Files)})
	}
	for _, s := range w.Steps {
		var links []FoundLink
		for _, f := range s.Links {
			links = append(links, FoundLink{string(f.Package), string(f.Target)})
		}
		x.Steps = append(x.Steps, ActivityStep{Kind: string(s.Kind), Package: string(s.Package), Rel: string(s.Rel), Source: string(s.Source),
			Target: string(s.Target), WasLink: string(s.WasLink), WasPackage: string(s.WasPackage), Folder: s.Folder, Inside: strs(s.Inside), Links: links})
	}
	for _, f := range w.Found {
		x.Found = append(x.Found, FoundLink{string(f.Package), string(f.Target)})
	}
	for _, s := range w.Saved {
		x.Saved = append(x.Saved, link.Saved{Path: string(s.Path), Copy: string(s.Copy)})
	}
	x.Local = w.Local.facts()
	return x
}

func choiceToWire(c Choice) choiceWire {
	return choiceWire{exact(c.Profile), exacts(c.Extras)}
}

func (w choiceWire) choice() Choice { return Choice{string(w.Profile), strs(w.Extras)} }

func profileToWire(e *ProfileEdit) *profileWire {
	if e == nil {
		return nil
	}
	return &profileWire{exact(e.Name), exacts(e.Includes), exacts(e.Packages)}
}

func (w *profileWire) edit() *ProfileEdit {
	if w == nil {
		return nil
	}
	return &ProfileEdit{Name: string(w.Name), Includes: strs(w.Includes), Packages: strs(w.Packages)}
}

func exacts(all []string) []exact {
	if all == nil {
		return nil
	}
	out := make([]exact, len(all))
	for i, s := range all {
		out[i] = exact(s)
	}
	return out
}

func strs(all []exact) []string {
	if all == nil {
		return nil
	}
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = string(s)
	}
	return out
}
