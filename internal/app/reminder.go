package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// syncNote is the time of the last sync of one repo from this machine. Its file is in the state
// folder, named by the repo's path.
type syncNote struct {
	Repo string
	Time time.Time
}

// syncFile is the file of the repo at root in the state folder.
func (a App) syncFile(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(a.Paths.State, "sync-"+hex.EncodeToString(sum[:8]))
}

// lastSync is when the repo at root was last synced from here, zero when that is not known. The
// file is what counts; when it is missing or broken, the newest sync of the activity log does.
func (a App) lastSync(root string) time.Time {
	data, err := os.ReadFile(a.syncFile(root))
	var n syncNote
	if err != nil || json.Unmarshal(data, &n) != nil || n.Repo != root {
		return a.lastSyncInLog(root)
	}
	return n.Time
}

// lastSyncInLog is the time of the newest sync of the repo at root in the activity log that ended
// well. A sync that stopped is not one.
func (a App) lastSyncInLog(root string) time.Time {
	list, _, err := a.readActivities()
	if err != nil {
		return time.Time{}
	}
	for _, x := range list { // newest first
		if x.Do == "sync" && x.Repo == root && !x.Partial && (x.Commit == "" || x.Pushed > 0) { // else there was no remote
			return x.Time
		}
	}
	return time.Time{}
}

// noteSync writes that the repo at root was synced at, when a sync ends well. A state folder that
// cannot be written does not fail the sync: the next one tries again.
func (a App) noteSync(root string, at time.Time) {
	if err := os.MkdirAll(a.Paths.State, 0o700); err != nil {
		return
	}
	data, err := json.Marshal(syncNote{Repo: root, Time: at})
	if err != nil {
		return
	}
	replaceFile(a.syncFile(root), string(data))
}

// Reminder says what waits for a sync and when the last one was: "2 files changed, 1 commit not
// sent; last sync 5 days ago". It is "" when nothing waits, or when LastSync says there is no sync
// to speak of. It reads nothing: Load has the facts.
func (s *Snapshot) Reminder(now time.Time) string {
	last := s.LastSync(now)
	unsent := s.Git.Remote != "" && s.Git.Branch != "" && s.Git.Upstream == "" // git cannot count the commits then
	if last == "" || s.Waiting.Changed+s.Waiting.Ahead == 0 && !unsent {
		return ""
	}
	var parts []string
	if s.Waiting.Changed > 0 {
		parts = append(parts, count(s.Waiting.Changed, "file")+" changed")
	}
	if s.Waiting.Ahead > 0 {
		parts = append(parts, count(s.Waiting.Ahead, "commit")+" not sent")
	}
	if unsent {
		parts = append(parts, "this branch has no upstream")
	}
	return strings.Join(parts, ", ") + "; " + last
}

// LastSync says when the repo was last synced from here: "last sync 5 days ago", or "never synced
// from here". It is "" when there is no sync to speak of: no git repo, no remote, or git gave no
// answer.
func (s *Snapshot) LastSync(now time.Time) string {
	if s.GitErr != nil || !s.Git.Repo || s.Git.Remote == "" && s.Git.Upstream == "" {
		return ""
	}
	if s.Waiting.Last.IsZero() {
		return "never synced from here"
	}
	return "last sync " + sinceWords(now.Sub(s.Waiting.Last))
}

// sinceWords is how long ago a sync was, for people: "just now", "5 minutes ago", "3 hours ago",
// "5 days ago". Hours go up to 48; a time in the future is just now.
func sinceWords(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return count(int(d/time.Minute), "minute") + " ago"
	case d <= 48*time.Hour:
		return count(int(d/time.Hour), "hour") + " ago"
	}
	return count(int(d/(24*time.Hour)), "day") + " ago"
}
