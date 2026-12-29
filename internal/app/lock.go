package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"andre/internal/link"
	"andre/internal/machine"
)

// lock takes the one lock of everything that writes the repo, andre.yml or config.yml. A busy one
// is an error, never a wait. root is the repo, "" when it is not known.
//
// It is State/repo.lock, and always the outer one: link.Apply and the importer take State/lock
// themselves, for a part of the time that this one is held, and never ask for this one. So the two
// cannot wait for each other, and no other andre gets in between a copy, the links and the settings.
func (a App) lock(root string) (unlock func(), err error) {
	if err := a.stateOutside(root); err != nil {
		return nil, err
	}
	unlock, err = lockRepo(a.Paths.State)
	if err == nil {
		dropOldNotes(a.Paths.State)
		a.dropImportNotes("", "", nil)
		a.recoverUnfinished()
	}
	return unlock, err
}

// stateOutside refuses a repo that holds andre's own state folder. root is "" when it is not known.
func (a App) stateOutside(root string) error {
	if root != "" && isIn(root, a.Paths.State) {
		return fmt.Errorf("andre's state folder %s is in the repo: set XDG_STATE_HOME to a folder outside the repo", a.Paths.State)
	}
	return nil
}

// begin takes the lock for an action on the repo of s, and reads config.yml again.
func (a App) begin(s *Snapshot) (cfg machine.Config, unlock func(), err error) {
	unlock, err = a.lock(s.Repo.Root)
	if err != nil {
		return cfg, nil, err
	}
	cfg, err = machine.Load(a.Paths)
	if err == nil && cfg.Repo != s.Config.Repo {
		err = fmt.Errorf("the repo in %s: %w", a.Paths.File(), link.ErrChanged)
	}
	if err != nil {
		unlock()
		return cfg, nil, err
	}
	return cfg, unlock, nil
}

func lockRepo(state string) (func(), error) {
	if err := os.MkdirAll(state, 0o700); err != nil {
		return nil, fmt.Errorf("make the state folder: %w", err)
	}
	path := filepath.Join(state, "repo.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, shortErr{link.ErrLocked, "another andre is working: try again when it is done"}
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { f.Close() }, nil
}

// isIn reports whether path is dir or in it, once links are followed. Neither has to exist.
func isIn(dir, path string) bool {
	dir, path = realPlace(dir), realPlace(path)
	return path == dir || within(dir, path)
}

// realPlace resolves the links in the part of path that is there.
func realPlace(path string) string {
	rest := ""
	for at := filepath.Clean(path); ; at = filepath.Dir(at) {
		if real, err := filepath.EvalSymlinks(at); err == nil {
			return filepath.Join(real, rest)
		}
		if at == filepath.Dir(at) {
			return filepath.Clean(path)
		}
		rest = filepath.Join(filepath.Base(at), rest)
	}
}
