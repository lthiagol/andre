package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/link"
)

// renaming says that a rename of a package runs, or was stopped halfway. It is in State/renames
// for that time. Without it, a folder that has the new name is somebody's package, also when it is
// empty or has the same files.
type renaming struct {
	Repo string // the real path of the packages folder
	Old  string
	New  string
}

func renamesFile(state string) string { return filepath.Join(state, "renames") }

// readRenames lists the renames that did not end. One that cannot be read is none: then the folder
// with the new name is refused, which harms nothing.
func readRenames(state string) []renaming { return readNotes[renaming](renamesFile(state)) }

// ended reports whether the rename is over: the old folder is gone when it is done, and the new one
// when it was undone. A new package with that name has nothing to do with it.
func (r renaming) ended() bool {
	return exists(r.Repo) && !(exists(filepath.Join(r.Repo, r.Old)) && exists(filepath.Join(r.Repo, r.New)))
}

// moving says that a move of files runs, or was stopped halfway. It is in State/moves for that time,
// once for two packages. Without it, a file that both have is a clash.
type moving struct {
	Repo  string // the real path of the packages folder
	From  string
	To    string
	Files []string // rels
	Extra bool     // the move made To an extra, so all of To gets its links
}

func movesFile(state string) string { return filepath.Join(state, "moves") }

// saved is the note of an earlier move between the same packages that did not end, or an empty one.
func (m moving) saved(state string) moving {
	for _, x := range readNotes[moving](movesFile(state)) {
		if x.between(m) && len(x.doubles()) > 0 {
			return x
		}
	}
	return moving{}
}

func (m moving) between(o moving) bool { return m.Repo == o.Repo && m.From == o.From && m.To == o.To }

// doubles lists the files that both packages hold: none when the move is done, or was undone.
func (m moving) doubles() []string {
	var out []string
	for _, rel := range m.Files {
		at := filepath.FromSlash(rel)
		if exists(filepath.Join(m.Repo, m.From, at)) && exists(filepath.Join(m.Repo, m.To, at)) {
			out = append(out, rel)
		}
	}
	return out
}

// stop is a rename or a move that was stopped halfway, and that the same action finishes.
type stop struct {
	from, to string
	files    []string // of a move: what both packages hold; nil for a rename
	rels     []string // of a move: all of its files, as the note has them
}

func readStops(state, packages string) []stop {
	repo := realFolder(packages)
	var out []stop
	for _, r := range readRenames(state) {
		if r.Repo == repo && !r.ended() {
			out = append(out, stop{from: r.Old, to: r.New})
		}
	}
	for _, m := range readNotes[moving](movesFile(state)) {
		if files := m.doubles(); m.Repo == repo && len(files) > 0 {
			out = append(out, stop{from: m.From, to: m.To, files: files, rels: m.Files})
		}
	}
	return out
}

func (x stop) text() string {
	if x.files == nil {
		return fmt.Sprintf("a rename of %s to %s was stopped: rename %s to %s again", x.from, x.to, x.from, x.to)
	}
	return fmt.Sprintf("a move of %s from %s to %s was stopped: move the files again", someFiles(x.files), x.from, x.to)
}

// Finish goes on from a stop with the same rename or move that was stopped: what the review shows
// is what doing it again shows. A file of a move that is in neither package any more is left out.
func (a App) Finish(s *Snapshot, p Problem) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	for _, x := range s.stops {
		if x.from != p.Package || x.text() != p.Text {
			continue
		}
		if x.files == nil {
			return a.RenamePackage(s, x.from, x.to)
		}
		has := func(name, rel string) bool {
			pkg := s.pkg(name)
			return pkg != nil && slices.ContainsFunc(pkg.Files, func(f link.File) bool { return f.Rel == rel })
		}
		for _, rel := range x.files {
			if !has(x.from, rel) {
				return nil, fmt.Errorf("%s is in %s and in %s, but %s ignores it now: change the ignore rules first", rel, x.from, x.to, x.from)
			}
		}
		rels := slices.DeleteFunc(slices.Clone(x.rels), func(rel string) bool { return !has(x.from, rel) && !has(x.to, rel) })
		return a.MoveFiles(s, x.from, x.to, rels)
	}
	return nil, fmt.Errorf("nothing of %s was stopped: it may be finished already", p.Package)
}

// someFiles names files, or the first one when there are many.
func someFiles(rels []string) string {
	if n := len(rels); n > 3 {
		return fmt.Sprintf("%s and %d more files", rels[0], n-1)
	}
	return list(rels)
}

func readNotes[T any](path string) []T {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var all []T
	if json.Unmarshal(data, &all) != nil {
		return nil
	}
	return all
}

// writeNotes saves a list in one step. The caller holds the lock.
func writeNotes[T any](path string, all []T) error {
	if len(all) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	tmp := tempName(path)
	if err := writeFresh(tmp, strings.NewReader(string(data)), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return syncDir(filepath.Dir(path))
}

// dropOldNotes forgets the renames and moves that ended.
func dropOldNotes(state string) {
	dropNotes(renamesFile(state), renaming.ended)
	dropNotes(movesFile(state), func(m moving) bool { return exists(m.Repo) && len(m.doubles()) == 0 })
}

func dropNotes[T any](path string, ended func(T) bool) {
	all := readNotes[T](path)
	if left := slices.DeleteFunc(slices.Clone(all), ended); len(left) < len(all) {
		writeNotes(path, left) // when it fails, the next action tries again
	}
}

// movingPart notes the move before its first copy. dropOldNotes takes the note away once no file is
// in both packages; the undo does it when one was there before the move.
func (a App) movingPart(m moving) part {
	path := movesFile(a.Paths.State)
	var was []moving
	var before []string
	noted := false
	return part{name: "the note of the move",
		do: func(*job) error {
			was, before, noted = readNotes[moving](path), m.doubles(), false
			now := m
			all := slices.DeleteFunc(slices.Clone(was), func(x moving) bool {
				if !x.between(m) {
					return false
				}
				now.Files, now.Extra = unique(append(slices.Clone(x.Files), m.Files...)), x.Extra || m.Extra
				return true
			})
			if err := writeNotes(path, append(all, now)); err != nil {
				return fmt.Errorf("write %s: %w", path, err)
			}
			noted = true
			return nil
		},
		undo: func(*job) error {
			if !noted || len(without(m.doubles(), before)) > 0 { // a copy that could not go: the note says why it is there
				return nil
			}
			err := writeNotes(path, was)
			noted = err != nil
			return err
		},
	}
}

// renamingPart notes the rename before its first copy. dropOldNotes takes the note away.
func (a App) renamingPart(s *Snapshot, r renaming) part {
	return part{name: "the note of the rename",
		do: func(j *job) error {
			all := readRenames(a.Paths.State)
			if !slices.Contains(all, r) {
				// Again, now under the lock: the name may be taken since the review.
				if err := s.Repo.FreeName(r.New, r.Old); err != nil {
					return err
				}
				if err := writeNotes(renamesFile(a.Paths.State), append(all, r)); err != nil {
					return fmt.Errorf("write %s: %w", renamesFile(a.Paths.State), err)
				}
			}
			return nil
		},
		undo: func(*job) error { return nil },
	}
}
