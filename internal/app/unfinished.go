package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// unfinishedFile is the note of a change with parts that is running. It is there only after a kill:
// the program removes it when the run ends in any way that it sees.
func (a App) unfinishedFile() string { return filepath.Join(a.Paths.State, "unfinished.json") }

// noteUnfinished writes c as it is planned, before its first part, so that a kill leaves its entry
// for the next lock. It fails when the note cannot be written: then nothing starts. The caller holds
// the lock.
func (a App) noteUnfinished(c *Change) error {
	c.id = freshID(nil) // of the entry too: so a kill after the entry does not log the change twice
	x := a.facts(c)
	if x.Do == "" {
		return nil
	}
	data, err := json.Marshal(toWire(x))
	if err != nil {
		return fmt.Errorf("note the change: %w", err)
	}
	path := a.unfinishedFile()
	tmp := tempName(path)
	if err := writeFresh(tmp, bytes.NewReader(data), 0o600); err != nil {
		return fmt.Errorf("note the change: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("note the change: %w", errors.Join(err, os.Remove(tmp)))
	}
	if err := syncDir(a.Paths.State); err != nil {
		return fmt.Errorf("note the change: %w", err)
	}
	return nil
}

// dropUnfinished removes the note of a change that ended in a way the program sees. Its entry is in
// the log by then, when there is one. The caller holds the lock.
func (a App) dropUnfinished() {
	if err := os.Remove(a.unfinishedFile()); err != nil && !errors.Is(err, fs.ErrNotExist) && a.Warn != nil {
		a.Warn(fmt.Errorf("the note of the change is not removed: %w", err))
	}
}

// recoverUnfinished logs a change that a kill left running, as partial: its note is the entry. A
// note that cannot be read is removed. Every action runs this under the lock.
func (a App) recoverUnfinished() {
	path := a.unfinishedFile()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	var w activityWire
	if err == nil {
		err = json.Unmarshal(data, &w)
	}
	if err != nil {
		rmErr := os.Remove(path)
		if a.Warn != nil {
			a.Warn(fmt.Errorf("the note of a stopped change cannot be read, so it is dropped: %w", errors.Join(err, rmErr)))
		}
		return
	}
	x := w.activity()
	x.Partial = true
	list, _, _ := a.readActivities()
	if x.ID != "" && slices.ContainsFunc(list, func(y Activity) bool { return y.ID == x.ID }) {
		a.dropUnfinished() // it ended, and only the note was left
		return
	}
	if err := a.appendActivity(x); err != nil { // the note stays: the next action tries again
		if a.Warn != nil {
			a.Warn(fmt.Errorf("the change that was stopped is not in the activity log: %w", err))
		}
		return
	}
	if err := os.Remove(path); err != nil && a.Warn != nil {
		a.Warn(fmt.Errorf("the note of the stopped change is not removed: %w", err))
	}
}

// readUnfinished is the note of a stopped change, as the partial entry that the next lock logs. It
// changes nothing.
func (a App) readUnfinished() (Activity, bool) {
	data, err := os.ReadFile(a.unfinishedFile())
	if err != nil {
		return Activity{}, false
	}
	var w activityWire
	if json.Unmarshal(data, &w) != nil {
		return Activity{}, false
	}
	x := w.activity()
	x.Partial = true
	return x, true
}

// unfinishedUndoes says whether the note of a stopped change is an undo of the entry id.
func (a App) unfinishedUndoes(id string) bool {
	x, ok := a.readUnfinished()
	return ok && x.Do == "undo" && x.Undoes == id
}
