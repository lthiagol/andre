package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"

	"andre/internal/app"
	"andre/internal/machine"
)

// watchMax is how many folders are watched at most. Above it the TUI polls.
const watchMax = 2000

// seesLinks is false where the system tells of a file that goes, but not of a link that goes or
// becomes a file, as on a Mac. The TUI then polls as well.
var seesLinks = runtime.GOOS == "linux"

// watcher tells the TUI that something changed that a snapshot was read from: the repo, the
// config file, or a path in the home that a package has a file for.
type watcher struct {
	paths   machine.Paths
	changes chan struct{} // holds one: many events are one change

	mu      sync.Mutex
	fs      *fsnotify.Watcher // nil until the first follow, and after a failure
	failed  bool
	closed  bool
	folders map[string]bool // watched now
	whole   map[string]bool // folders of the repo: everything in them counts
	names   map[string]bool // elsewhere only these paths count
}

func newWatcher(p machine.Paths) *watcher {
	return &watcher{paths: p, changes: make(chan struct{}, 1), folders: map[string]bool{}}
}

func (w *watcher) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.stop()
}

func (w *watcher) stop() {
	if w.fs != nil {
		w.fs.Close()
		w.fs = nil
	}
	w.folders = map[string]bool{}
}

func (w *watcher) tell() {
	select {
	case w.changes <- struct{}{}:
	default:
	}
}

// follow watches what s was read from, and nothing else. It is false when that is not enough: too
// many folders or a limit of the system, and it then does not try again; or links are not seen.
func (w *watcher) follow(s *app.Snapshot) bool {
	whole, names, ok := w.wanted(s)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.failed {
		return false
	}
	folders := map[string]bool{}
	for dir := range whole {
		folders[dir] = true
	}
	for path := range names {
		folders[filepath.Dir(path)] = true
	}
	if !ok || len(folders) > watchMax {
		w.failed = true
		w.stop()
		return false
	}
	if w.fs == nil {
		n, err := fsnotify.NewWatcher()
		if err != nil {
			w.failed = true
			return false
		}
		w.fs = n
		go w.run(n)
	}
	w.whole, w.names = whole, names
	added := false
	for dir := range folders {
		if w.folders[dir] {
			continue
		}
		if err := w.fs.Add(dir); err != nil {
			if _, gone := os.Lstat(dir); gone != nil {
				added = true // it went away since the snapshot: that is a change
				continue
			}
			w.failed = true
			w.stop()
			return false
		}
		w.folders[dir], added = true, true
	}
	for dir := range w.folders {
		if !folders[dir] {
			_ = w.fs.Remove(dir) // it may be gone already
			delete(w.folders, dir)
		}
	}
	if added {
		w.tell() // what changed between the snapshot and now was seen by neither
	}
	return seesLinks
}

// wanted lists the folders of the repo, and the paths outside it that count. It is false when
// there are too many.
func (w *watcher) wanted(s *app.Snapshot) (whole, names map[string]bool, ok bool) {
	whole, names = map[string]bool{}, map[string]bool{}
	for _, root := range []string{s.Repo.Root, s.Repo.PackagesDir} {
		root = realPath(root)
		if whole[root] {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil // what cannot be read cannot be watched either
			}
			if d.Name() == ".git" {
				gitFolders(path, whole)
				return fs.SkipDir
			}
			whole[path] = true
			if len(whole) > watchMax {
				return fs.SkipAll
			}
			return nil
		})
	}
	if len(whole) > watchMax {
		return nil, nil, false
	}
	add := func(path string) {
		if p, ok := w.nearest(path); ok && !whole[filepath.Dir(p)] {
			names[p] = true
		}
	}
	add(w.paths.File())
	for _, p := range s.Packages {
		if p.Here == "" && p.Linked == 0 {
			continue
		}
		for _, f := range p.Files {
			add(f.Target)
		}
	}
	for _, l := range s.Stale {
		add(l.Path)
	}
	return whole, names, true
}

// gitFolders adds the parts of .git that say which commit is checked out and what is pushed.
// The objects are many and say nothing more.
func gitFolders(dir string, to map[string]bool) {
	to[dir] = true
	_ = filepath.WalkDir(filepath.Join(dir, "refs"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			to[path] = true
		}
		return nil
	})
}

// nearest is path when its folder is there, or else the first folder on the way that is missing.
// Links on the way are followed, because events come with the real path.
func (w *watcher) nearest(path string) (string, bool) {
	for {
		dir := filepath.Dir(path)
		if dir == path {
			return "", false
		}
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return filepath.Join(realPath(dir), filepath.Base(path)), true
		}
		path = dir
	}
}

func realPath(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

func (w *watcher) run(n *fsnotify.Watcher) {
	for {
		select {
		case e, ok := <-n.Events:
			if !ok {
				return
			}
			if w.counts(e) {
				w.tell()
			}
		case _, ok := <-n.Errors:
			if !ok {
				return
			}
			w.tell() // events may be lost: look at everything
		}
	}
}

func (w *watcher) counts(e fsnotify.Event) bool {
	inGit := strings.Contains(e.Name, "/.git/")
	if e.Op == fsnotify.Chmod || inGit && strings.HasSuffix(e.Name, ".lock") {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.folders[e.Name] && e.Has(fsnotify.Remove|fsnotify.Rename) {
		delete(w.folders, e.Name) // when it comes back it is a new folder
		return true
	}
	return w.names[e.Name] || w.whole[filepath.Dir(e.Name)]
}
