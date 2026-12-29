package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// waiting says which copies an import put in a package before its review. It is in a file of its own,
// State/import-*, until the review ends. The import holds a lock on that file, which ends with andre:
// a file without the lock is of a review that never ended.
type waiting struct {
	Repo    string // the real path of the packages folder
	Package string
	Files   []string // rels
}

const waitingPrefix = "import-"

// left lists the copies that are still only that: they are in the package, and the home does not
// use them.
func (w waiting) left(home string) []string {
	return slices.DeleteFunc(slices.Clone(w.Files), func(rel string) bool {
		at := filepath.Join(w.Repo, w.Package, filepath.FromSlash(rel))
		if !exists(at) {
			return true
		}
		copied, errA := os.Stat(at)
		live, errB := os.Stat(filepath.Join(home, filepath.FromSlash(rel)))
		return errA == nil && errB == nil && os.SameFile(copied, live)
	})
}

// importNote is the file of an import that runs, or whose review is open. A nil one is of an import
// without a review.
type importNote struct {
	waiting
	file *os.File
}

// noteImport writes the note before the first copy. The caller holds the lock of the repo.
func (a App) noteImport(w waiting) (*importNote, error) {
	f, err := os.CreateTemp(a.Paths.State, waitingPrefix+"*")
	if err != nil {
		return nil, fmt.Errorf("note the import: %w", err)
	}
	n := &importNote{w, f}
	data, err := json.Marshal(w)
	if err == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	}
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = errors.Join(f.Sync(), syncDir(a.Paths.State))
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("note the import: %w", err), os.Remove(f.Name()), f.Close())
	}
	return n, nil
}

// end is for a review that ended. The note stays when copies could not be taken out: it says why
// they are there.
func (n *importNote) end(home string) {
	if n == nil {
		return
	}
	if len(n.left(home)) == 0 {
		os.Remove(n.file.Name()) // when it fails, the next action tries again
	}
	n.file.Close()
}

// stoppedNote is a note that no andre holds.
type stoppedNote struct {
	waiting
	path string
}

func stoppedNotes(state string) []stoppedNote {
	entries, err := os.ReadDir(state)
	if err != nil {
		return nil
	}
	var out []stoppedNote
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), waitingPrefix) || !e.Type().IsRegular() {
			continue
		}
		n := stoppedNote{path: filepath.Join(state, e.Name())}
		f, err := os.Open(n.path)
		if err != nil {
			continue
		}
		held := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
		f.Close()
		if held {
			continue
		}
		data, err := os.ReadFile(n.path)
		if err != nil {
			continue
		}
		if json.Unmarshal(data, &n.waiting) != nil {
			n.waiting = waiting{} // killed while it was written, before the first copy
		}
		out = append(out, n)
	}
	return out
}

// dropImportNotes forgets the stopped imports of which nothing is left. done are files of a package
// that got their review after all. The caller holds the lock of the repo.
func (a App) dropImportNotes(repo, pkg string, done []string) {
	for _, n := range stoppedNotes(a.Paths.State) {
		if n.Repo != "" && !exists(n.Repo) {
			continue // a disk that is not there now
		}
		if n.Repo == repo && n.Package == pkg {
			n.Files = without(n.Files, done)
		}
		if n.Files = n.left(a.Paths.Home); len(n.Files) == 0 {
			os.Remove(n.path) // when it fails, the next action tries again
		} else if data, err := json.Marshal(n.waiting); err == nil && len(done) > 0 {
			replaceFile(n.path, string(data))
		}
	}
}

// replaceFile writes a file of the state folder in one step. The old one stays when it fails.
func replaceFile(path, text string) {
	tmp := tempName(path)
	if writeFresh(tmp, strings.NewReader(text), 0o600) != nil || os.Rename(tmp, path) != nil {
		os.Remove(tmp)
	}
}

// reviewed ends an import whose change was applied, or that has nothing to review.
func (a App) reviewed(c *Change) {
	if c.imported == nil {
		return
	}
	c.imported = nil
	a.dropImportNotes(realFolder(c.root), c.importedTo, c.importedRels)
	if c.note != nil {
		os.Remove(c.note.file.Name())
		c.note.file.Close()
		c.note = nil
	}
}

// readWaiting finds the copies of imports whose review never ended, by package.
func (s *Snapshot) readWaiting() {
	s.waiting = map[string][]string{}
	repo := realFolder(s.Repo.PackagesDir)
	for _, n := range stoppedNotes(s.app.Paths.State) {
		p := s.pkg(n.Package)
		if n.Repo != repo || p == nil {
			continue
		}
		has := map[string]bool{}
		for _, f := range p.Files {
			has[f.Rel] = true
		}
		for _, rel := range n.left(s.app.Paths.Home) {
			if has[rel] {
				s.waiting[p.Name] = append(s.waiting[p.Name], rel)
			}
		}
	}
	for pkg, rels := range s.waiting {
		slices.Sort(rels)
		s.waiting[pkg] = slices.Compact(rels)
	}
}

func waitingText(rels []string) string {
	return fmt.Sprintf("a stopped import left %s in the package: import the files again to go on, or take them out", someFiles(rels))
}

// DropImport takes out what an import copied into a package before it was stopped. The copies go to
// the trash; a package that has nothing else and that nobody uses goes with them.
func (a App) DropImport(s *Snapshot, pkg string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	rels := s.waiting[pkg]
	if len(rels) == 0 {
		return nil, fmt.Errorf("no import into %s was stopped", pkg)
	}
	if p := s.pkg(pkg); p.Here == "" && len(p.In) == 0 && len(p.Files) == len(rels) {
		c, err := a.DeletePackage(s, pkg)
		if err != nil {
			return nil, err
		}
		c.Title = "Take out of " + pkg
		return a.onlyKept(c, s.Repo.Root, pkg, rels), nil
	}
	c, err := a.TakeOut(s, pkg, rels)
	if err != nil {
		return nil, err
	}
	return a.onlyKept(c, s.Repo.Root, pkg, rels), nil
}

// onlyKept makes the log of a take-out of a stopped import: only the copies that the log has as kept
// are taken out of the package in its eyes. Of the others, nothing is logged.
func (a App) onlyKept(c *Change, repo, pkg string, rels []string) *Change {
	var kept []string
	list, _, _ := a.Activities()
	for _, rel := range rels {
		if keptIn(list, repo, pkg, rel) {
			kept = append(kept, rel)
		}
	}
	c.logged = Activity{Do: "take-out", Package: pkg, Files: kept}
	if len(kept) == 0 {
		c.logged.Do = ""
	}
	return c
}

// keptIn says whether the log has the copy of rel in pkg as kept: the newest entry that brought it
// in or took it out decides. An entry that was undone does not count. list is the log, newest first.
func keptIn(list []Activity, repo, pkg, rel string) bool {
	undone := map[string]bool{}
	for _, x := range list {
		if x.Do == "undo" && !x.Partial {
			undone[x.Undoes] = true
		}
		if x.Repo != repo || undone[x.ID] {
			continue
		}
		in := slices.Contains(x.Files, rel)
		switch {
		case x.Do == "import" && x.Package == pkg && in, x.Do == "move" && x.To == pkg && in:
			return true
		case x.Do == "take-out" && x.Package == pkg && in && !x.Partial, x.Do == "move" && x.Package == pkg && in:
			return false // a take-out that was killed is not known to have taken the copy out
		case x.Do == "delete" && x.Package == pkg, x.Do == "rename" && (x.Package == pkg || x.To == pkg):
			return false
		}
	}
	return false
}

// waitingNow lists, by package, the copies of stopped imports into the repo at root that the home
// does not use yet.
func (a App) waitingNow(root string) map[string][]string {
	out := map[string][]string{}
	repo := realFolder(root)
	for _, n := range stoppedNotes(a.Paths.State) {
		if n.Repo != repo {
			continue
		}
		if left := n.left(a.Paths.Home); len(left) > 0 {
			out[n.Package] = append(out[n.Package], left...)
		}
	}
	return out
}

// endedImports is what the links that were made have ended: the copies of a stopped import that
// were waiting before and are used now, by package.
func endedImports(before, after map[string][]string) (out []ImportedFiles) {
	for _, pkg := range slices.Sorted(maps.Keys(before)) {
		var files []string
		for _, rel := range before[pkg] {
			if !slices.Contains(after[pkg], rel) {
				files = append(files, rel)
			}
		}
		if len(files) > 0 {
			out = append(out, ImportedFiles{Package: pkg, Files: files})
		}
	}
	return out
}
