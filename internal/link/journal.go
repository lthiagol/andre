package link

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"
)

// temp is a name that a run may use beside a target. All names of a run are in its journal before
// the first change, so an undo needs no space for them.
type temp struct {
	base, rel string // the target; rel is a slash path
	name      string
	save      string     // where the original belongs in a backup folder
	old       string     // the text of andre's own link that the step replaces or removes, "" for anything else
	aside     bool       // for the original; otherwise something new is made here, then swapped
	made      []madePath // what was made, the first one at name itself; nil until it is complete
}

// madePath is one path of what a run made at a temp name.
type madePath struct {
	Rel  exact // "" is the temp name itself
	What snap
}

// temps are the names that one step may use.
type temps struct {
	own   *temp
	aside *temp // for the link that goes
	repo  *temp // KindKeepMine and KindGiveBack only: beside the package's file
}

func newTemp(base, rel, save string, aside bool) *temp {
	return &temp{base: base, rel: rel, name: ".andre-" + rand.Text() + ".tmp", save: save, aside: aside}
}

func (t *temp) target() string   { return path.Base(t.rel) }
func (t *temp) path() string     { return filepath.Join(t.base, filepath.FromSlash(t.rel)) }
func (t *temp) tempPath() string { return filepath.Join(filepath.Dir(t.path()), t.name) }

// note adds the path rel of what was made at t.
func (t *temp) note(d *folderAt, rel string) error {
	what, err := d.take(path.Join(t.name, rel))
	if err == nil {
		t.made = append(t.made, madePath{exact(rel), what})
	}
	return err
}

// isOurs reports whether now, found at t's name, was made by the run and is not the original. The
// two were there at the same time, so their inodes differ; device numbers can change at a restart.
func (t *temp) isOurs(now snap) bool {
	return !t.aside && (len(t.made) == 0 || t.made[0].What.ino == now.ino)
}

// removeMade deletes only what was made at t and nobody changed since.
func (t *temp) removeMade(d *folderAt) error {
	for _, m := range slices.Backward(t.made) {
		name := path.Join(t.name, string(m.Rel))
		now, err := d.take(name)
		if err != nil {
			return err
		}
		if !now.exists {
			continue
		}
		if !now.same(m.What) {
			return fmt.Errorf("%s was changed, so it is kept", filepath.Join(d.path, name))
		}
		if err := d.root.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

// journal is a file in State with the temp names of the run. It is there only while a run is
// busy, or after one that did not end well.
type journal struct {
	path string
	f    *os.File
}

func journalPath(state string) string { return filepath.Join(state, "journal") }

// record is one line of the journal. The last one for a name counts.
type record struct {
	Base, Rel, Name, Save exact
	Old                   exact      `json:",omitempty"`
	Aside                 bool       `json:",omitempty"`
	Made                  []madePath `json:",omitempty"`

	// The last line of a run whose steps are all done has only these.
	Done bool       `json:",omitempty"`
	Kept []original `json:",omitempty"`
}

// original is what waits at a temp name to be removed.
type original struct {
	Name exact
	What snap
}

// exact is a string that survives JSON when it is not valid UTF-8, as a file name may be.
type exact string

func (e exact) MarshalText() ([]byte, error) { return []byte(strconv.QuoteToASCII(string(e))), nil }

func (e *exact) UnmarshalText(b []byte) error {
	s, err := strconv.Unquote(string(b))
	*e = exact(s)
	return err
}

// MarshalText writes a snap of something that exists.
func (s snap) MarshalText() ([]byte, error) {
	return fmt.Appendf(nil, "%d %d %d %d %d %q", s.mode, s.size, s.mtime, s.dev, s.ino, s.dest), nil
}

func (s *snap) UnmarshalText(b []byte) error {
	s.exists = true
	_, err := fmt.Sscanf(string(b), "%d %d %d %d %d %q", &s.mode, &s.size, &s.mtime, &s.dev, &s.ino, &s.dest)
	return err
}

// prepare picks the temp names of every step and starts the journal with them.
func (r *run) prepare(steps []Step) error {
	var all []*temp
	for _, s := range steps {
		save := path.Join("home", s.Rel)
		t := temps{own: newTemp(r.home, s.Rel, save, false), aside: newTemp(r.home, s.Rel, save, true)}
		if s.was.isLink() && s.Kind != KindBackUp && s.Kind != KindKeepMine {
			t.own.old, t.aside.old = s.was.dest, s.was.dest
		}
		all = append(all, t.own, t.aside)
		if s.Kind == KindKeepMine || s.Kind == KindGiveBack {
			t.repo = newTemp(packageDir(s), s.Rel, path.Join("repo", s.Package, s.Rel), false)
			all = append(all, t.repo)
		}
		r.temps = append(r.temps, t)
	}
	j := &journal{path: journalPath(r.state)}
	var err error
	if j.f, err = os.OpenFile(j.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600); err != nil {
		return fmt.Errorf("start the journal: %w", err)
	}
	if err = j.add(all...); err == nil {
		err = syncDir(r.state)
	}
	if err != nil {
		return errors.Join(err, j.remove(), j.f.Close())
	}
	r.journal = j
	return nil
}

// add writes temps to the journal and flushes it to disk.
func (j *journal) add(all ...*temp) error {
	var recs []record
	for _, t := range all {
		recs = append(recs, record{Base: exact(t.base), Rel: exact(t.rel), Name: exact(t.name), Save: exact(t.save), Old: exact(t.old), Aside: t.aside, Made: t.made})
	}
	return j.write(recs...)
}

// done writes that every step is done, and what the originals were.
func (j *journal) done(all []kept) error {
	rec := record{Done: true}
	for _, k := range all {
		rec.Kept = append(rec.Kept, original{exact(k.t.name), k.was})
	}
	return j.write(rec)
}

func (j *journal) write(recs ...record) error {
	// A line that a full disk cut short must not spoil the next one.
	text := []byte("\n")
	for _, rec := range recs {
		line, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		text = append(append(text, line...), '\n')
	}
	if _, err := j.f.Write(text); err != nil {
		return fmt.Errorf("write the journal: %w", err)
	}
	if err := syncFile(j.f); err != nil {
		return fmt.Errorf("write the journal: %w", err)
	}
	return nil
}

func (j *journal) close() { j.f.Close() }

func (j *journal) remove() error {
	if err := os.Remove(j.path); err != nil {
		return fmt.Errorf("remove the journal: %w", err)
	}
	return syncDir(filepath.Dir(j.path))
}

// Interrupted reports whether a run that uses this state folder left work for the clean-up: it was
// killed, or it could not undo or remove everything. Apply cleans up first, and CleanUp does only
// that. It is also true while another andre applies a plan. It only looks for one file.
func Interrupted(state string) bool {
	_, err := os.Lstat(journalPath(state))
	return err == nil
}

// CleanUp puts right what an interrupted run left in the home and the packages, as Apply does
// before its first step. When all steps of that run were done, it only removes what is left of the
// earlier files; otherwise it puts them back. Report has Moved, BadJournal and Backup. Scan again
// after it: links may have changed. Of o it uses State, Repo and Now.
func CleanUp(home string, o Options) (Report, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return Report{}, err
	}
	if o.State == "" {
		return Report{}, errors.New("no state folder: nothing was changed")
	}
	if !Interrupted(o.State) {
		return Report{}, nil
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if err := checkState(o.State, o.Repo); err != nil {
		return Report{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	state, unlock, err := lock(o.State)
	if err != nil {
		return Report{}, fmt.Errorf("%w (nothing was changed)", err)
	}
	defer unlock()
	rest, err := recoverRun(home, state, o)
	if err != nil {
		err = fmt.Errorf("clean up after an interrupted run: %w", err)
	}
	return Report{Backup: rest.backup, Moved: rest.moved, BadJournal: rest.badJournal}, err
}

// recoverRun puts right what a run that was killed, or could not undo everything, left at its temp
// names. The caller holds the lock.
func recoverRun(home, state string, o Options) (*leftovers, error) {
	l := &leftovers{state: state, o: o}
	data, err := os.ReadFile(journalPath(state))
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return l, fmt.Errorf("read the journal: %w", err)
	}
	// Without the home every file would look gone, and the journal would go with them.
	if ok, err := isFolder(home); err != nil {
		return l, err
	} else if !ok {
		return l, fmt.Errorf("the home %s is not there", home)
	}
	for _, t := range l.read(data) {
		if ok, err := isFolder(t.base); err != nil {
			return l, err
		} else if !ok {
			l.bad = true
			continue
		}
		err := inParent(t.base, t.rel, o.noSwap, func(d *folderAt) error { return l.settle(d, t) })
		// The folder is gone, or somebody put something else there: nothing of ours can be reached.
		if err != nil && !errors.Is(err, ErrChanged) && !errors.Is(err, fs.ErrNotExist) {
			return l, fmt.Errorf("%s: %w", t.tempPath(), err)
		}
	}
	if l.bad {
		l.badJournal, err = setAside(journalPath(state))
		return l, err
	}
	return l, (&journal{path: journalPath(state)}).remove()
}

// isFolder reports whether path is a folder or a link to one. An error is one that says neither.
func isFolder(path string) (bool, error) {
	fi, err := os.Stat(path)
	if gone(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	return fi.IsDir(), nil
}

// setAside renames the journal to journal.bad, or to the next name where nothing is. The names in it
// are the only trace of what is left.
func setAside(journal string) (string, error) {
	for n := 1; ; n++ {
		to := journal + ".bad"
		if n > 1 {
			to = fmt.Sprintf("%s-%d", to, n)
		}
		if now, err := take(to); err != nil {
			return "", err
		} else if now.exists {
			continue
		}
		if err := os.Rename(journal, to); err != nil {
			return "", fmt.Errorf("keep the damaged journal: %w", err)
		}
		return to, syncDir(filepath.Dir(to))
	}
}

// leftovers is the work of recoverRun.
type leftovers struct {
	state      string
	o          Options
	done       bool            // every step was done: the originals go
	kept       map[string]snap // with done: the originals by temp name
	bad        bool            // the journal has a line that cannot be used
	backup     string          // made when the first original has no place to go back to
	moved      []string
	badJournal string
	found      bool
}

// read gives the temps of a journal, in order, and sets done, kept and bad.
func (l *leftovers) read(data []byte) []*temp {
	l.kept = map[string]snap{}
	var all []*temp
	at := map[string]int{}
	for line := range bytes.Lines(data) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec record
		if json.Unmarshal(line, &rec) != nil {
			// Without its end it was cut short by the kill, and so not yet used.
			l.bad = l.bad || bytes.HasSuffix(line, []byte("\n"))
			continue
		}
		if rec.Done {
			l.done = true
			for _, k := range rec.Kept {
				l.kept[string(k.Name)] = k.What
			}
			continue
		}
		if !rec.usable() {
			l.bad = true
			continue
		}
		t := &temp{base: string(rec.Base), rel: string(rec.Rel), name: string(rec.Name), save: string(rec.Save), old: string(rec.Old), aside: rec.Aside, made: rec.Made}
		if i, ok := at[t.name]; ok {
			all[i] = t
			continue
		}
		at[t.name] = len(all)
		all = append(all, t)
	}
	return all
}

// usable refuses a line that andre did not write: it could name any file, or a place outside the
// backup folder.
func (rec record) usable() bool {
	local := func(e exact) bool {
		p := string(e)
		return p != "." && path.Clean(p) == p && filepath.IsLocal(p)
	}
	for _, m := range rec.Made {
		if m.Rel != "" && !local(m.Rel) {
			return false
		}
	}
	name := string(rec.Name)
	return isTemp(name) && path.Base(name) == name && filepath.IsAbs(string(rec.Base)) && local(rec.Rel) && local(rec.Save)
}

// settle removes what the run made at t, or puts the original back.
func (l *leftovers) settle(d *folderAt, t *temp) error {
	now, err := d.take(t.name)
	if err != nil || !now.exists {
		return err
	}
	l.found = true
	if l.done {
		if was, ok := l.kept[t.name]; ok {
			return l.drop(d, t, was)
		}
		return l.stash(d, t)
	}
	if t.isOurs(now) {
		if t.made == nil {
			if l.bad {
				return l.stash(d, t) // the line that says what it is may be the damaged one
			}
			return d.root.RemoveAll(t.name) // not finished, so it never was at its target
		}
		if t.removeMade(d) == nil {
			return nil
		}
		// Somebody used the new folder: what is in it is kept with the backups.
		return l.stash(d, t)
	}
	err = d.moveToFree(t.name, t.target())
	if errors.Is(err, errElse) {
		if now.isLink() && now.dest == t.old {
			return d.root.Remove(t.name) // nobody misses andre's old link: the new one is in its place
		}
		return l.stash(d, t)
	}
	return err
}

// drop removes the original at t. One that is not as it was goes to the backup folder: a program
// that had it open wrote to it.
func (l *leftovers) drop(d *folderAt, t *temp, was snap) error {
	now, err := d.take(t.name)
	if err != nil || !now.exists {
		return err
	}
	was.dev = now.dev // it can change at a restart
	if now != was {
		return l.stash(d, t)
	}
	return d.root.Remove(t.name)
}

// stash moves what is at t to a backup folder.
func (l *leftovers) stash(d *folderAt, t *temp) error {
	if l.backup == "" {
		dir, err := newBackup(l.state, l.o.Now)
		if err != nil {
			return err
		}
		l.backup = dir
	}
	to := filepath.Join(l.backup, filepath.FromSlash(t.save))
	if now, err := take(to); err != nil {
		return err
	} else if now.exists {
		to = filepath.Join(filepath.Dir(to), t.name)
	}
	if err := makeFolders(filepath.Dir(to)); err != nil {
		return err
	}
	if err := moveOut(d, t, to); err != nil {
		return err
	}
	l.moved = append(l.moved, to)
	return nil
}

// moveOut moves what is at t to the free path to.
func moveOut(d *folderAt, t *temp, to string) error {
	from := filepath.Join(d.path, t.name)
	err := os.Rename(from, to)
	if errors.Is(err, syscall.EXDEV) {
		now, err := d.take(t.name)
		if err != nil {
			return err
		}
		if now.mode.IsDir() {
			return errors.New("this folder has files that andre did not make: move it to another place, then try again")
		}
		if err := saveCopy(from, to, now); err != nil {
			return err
		}
		if err := d.unchanged(t.name, now, from); err != nil {
			return err
		}
		return d.root.Remove(t.name)
	}
	if err != nil {
		return err
	}
	return syncDir(filepath.Dir(to))
}
