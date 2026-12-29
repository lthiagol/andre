package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/git"
)

func TestSinceWords(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{-time.Hour, "just now"},
		{0, "just now"},
		{59 * time.Second, "just now"},
		{time.Minute, "1 minute ago"},
		{59*time.Minute + 59*time.Second, "59 minutes ago"},
		{time.Hour, "1 hour ago"},
		{3 * time.Hour, "3 hours ago"},
		{48 * time.Hour, "48 hours ago"},
		{49 * time.Hour, "2 days ago"},
		{5 * 24 * time.Hour, "5 days ago"},
	} {
		if got := sinceWords(c.d); got != c.want {
			t.Errorf("%v: %q, want %q", c.d, got, c.want)
		}
	}
}

func TestReminderWords(t *testing.T) {
	now := time.Unix(1e9, 0)
	fromRepo := func(changed, ahead int, last time.Time) *Snapshot {
		s := &Snapshot{Git: git.Status{Repo: true, Upstream: "origin/main", Remote: "origin"}}
		s.Waiting.Changed, s.Waiting.Ahead, s.Waiting.Last = changed, ahead, last
		return s
	}
	for _, c := range []struct {
		name string
		s    *Snapshot
		want string
	}{
		{"both, plural", fromRepo(2, 1, now.Add(-5*24*time.Hour)), "2 files changed, 1 commit not sent; last sync 5 days ago"},
		{"singular, never", fromRepo(1, 0, time.Time{}), "1 file changed; never synced from here"},
		{"commits only", fromRepo(0, 2, now.Add(-30*time.Minute)), "2 commits not sent; last sync 30 minutes ago"},
		{"a time in the future", fromRepo(1, 1, now.Add(time.Hour)), "1 file changed, 1 commit not sent; last sync just now"},
		{"nothing waits", fromRepo(0, 0, now.Add(-5*24*time.Hour)), ""},
		{"not a git repo", func() *Snapshot { s := fromRepo(1, 0, now); s.Git.Repo = false; return s }(), ""},
		{"no remote", func() *Snapshot { s := fromRepo(1, 0, now); s.Git.Upstream, s.Git.Remote = "", ""; return s }(), ""},
		{"git gave no answer", func() *Snapshot { s := fromRepo(1, 0, now); s.GitErr = errors.New("no git"); return s }(), ""},
	} {
		if got := c.s.Reminder(now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := fromRepo(0, 0, now.Add(-5*24*time.Hour)).LastSync(now); got != "last sync 5 days ago" {
		t.Errorf("last sync of a clean repo: %q", got)
	}
	if got := fromRepo(0, 0, time.Time{}).LastSync(now); got != "never synced from here" {
		t.Errorf("never: %q", got)
	}
}

// syncedAt is the time that the syncs of these tests say they were at.
var syncedAt = time.Unix(1e9, 0).UTC()

// syncedApp is a machine on the synced world whose app says its syncs are at syncedAt.
func syncedApp(t *testing.T, scenario string) (world.World, App, string) {
	t.Helper()
	w := newWorld(t, scenario)
	a := appOn(t, w, world.Workbench)
	a.Now = func() time.Time { return syncedAt }
	return w, a, w.Repo(world.Workbench)
}

// TestASyncThatEndsWellWritesTheTime: the time is kept in the state folder, so the log does not
// need to have it.
func TestASyncThatEndsWellWritesTheTime(t *testing.T) {
	for _, c := range []struct {
		name     string
		scenario string
		change   func(t *testing.T, w world.World, a App, dir string)
	}{
		{"nothing to do", "synced", nil},
		{"committed and pushed", "synced", func(t *testing.T, w world.World, a App, dir string) {
			write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, a, dir := syncedApp(t, c.scenario)
			if c.change != nil {
				c.change(t, w, a, dir)
			}
			s := load(t, a)
			if _, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m"}); err != nil {
				t.Fatal(err)
			}
			// Without the log, the state folder alone has the time.
			remove(t, a.activityFile())
			if got := load(t, a).Waiting.Last; !got.Equal(syncedAt) {
				t.Errorf("last sync %v, want %v", got, syncedAt)
			}
		})
	}
}

// TestASyncThatDoesNotEndWellWritesNoTime: a refused sync, one that stopped at a conflict, and one
// that did not reach the remote keep the time that was there.
func TestASyncThatDoesNotEndWellWritesNoTime(t *testing.T) {
	for _, c := range []struct {
		name     string
		scenario string
		change   func(t *testing.T, w world.World, a App, dir string)
		late     func(t *testing.T, w world.World, a App, dir string) // after the look
	}{
		{"blocked", "synced", func(t *testing.T, w world.World, a App, dir string) {
			gitOn(t, a, dir, "switch", "-q", "--detach")
		}, nil},
		{"secrets refused", "synced", func(t *testing.T, w world.World, a App, dir string) {
			write(t, filepath.Join(dir, "bash/notes"), testKey)
		}, nil},
		{"changed since the look", "synced", func(t *testing.T, w world.World, a App, dir string) {
			write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
		}, func(t *testing.T, w world.World, a App, dir string) {
			commitAll(t, a, dir, "late")
		}},
		{"a git conflict", "git-conflict", nil, nil},
		{"the push is refused", "synced", func(t *testing.T, w world.World, a App, dir string) {
			write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
		}, func(t *testing.T, w world.World, a App, dir string) {
			refusePush(t, w)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, a, dir := syncedApp(t, c.scenario)
			if c.change != nil {
				c.change(t, w, a, dir)
			}
			s := load(t, a)
			l := lookSync(t, a, s)
			if c.late != nil {
				c.late(t, w, a, dir)
			}
			if _, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"}); err == nil {
				t.Fatal("the sync did not fail")
			}
			if got := load(t, a).Waiting.Last; !got.IsZero() {
				t.Errorf("last sync %v, want none", got)
			}
			if exists(a.syncFile(s.Repo.Root)) {
				t.Error("the state folder has the time")
			}
		})
	}
}

// TestADryRunWritesNoTime: a look changes nothing, so the time is not written.
func TestADryRunWritesNoTime(t *testing.T) {
	_, a, dir := syncedApp(t, "synced")
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s := load(t, a)
	lookSync(t, a, s)
	if got := load(t, a); got.Waiting.Changed != 1 || !got.Waiting.Last.IsZero() {
		t.Errorf("waiting %+v", got.Waiting)
	}
	if exists(a.syncFile(s.Repo.Root)) {
		t.Error("a dry run wrote the time")
	}
}

// TestLastSyncIsTheLogsWhenTheFileIsMissing: the newest sync of this repo that ended well counts;
// a sync that stopped and another repo's sync do not.
func TestLastSyncIsTheLogsWhenTheFileIsMissing(t *testing.T) {
	_, a, _ := syncedApp(t, "synced")
	root := load(t, a).Repo.Root
	old, newest := syncedAt.Add(-time.Hour), syncedAt.Add(-time.Minute)
	for _, x := range []Activity{
		{Do: "sync", Repo: root, Time: old},
		{Do: "sync", Repo: root, Time: newest},
		{Do: "sync", Repo: root, Time: syncedAt, Partial: true},
		{Do: "sync", Repo: "/elsewhere", Time: syncedAt},
		{Do: "links", Repo: root, Time: syncedAt},
	} {
		if err := a.appendActivity(x); err != nil {
			t.Fatal(err)
		}
	}
	if got := load(t, a).Waiting.Last; !got.Equal(newest) {
		t.Errorf("last sync %v, want %v", got, newest)
	}
	// The file counts over the log, when it is there.
	a.noteSync(root, old)
	if got := load(t, a).Waiting.Last; !got.Equal(old) {
		t.Errorf("with the file: %v, want %v", got, old)
	}
}

// TestABrokenSyncTimeIsTheLogs: a file that cannot be read, or that is another repo's, counts as missing.
func TestABrokenSyncTimeIsTheLogs(t *testing.T) {
	_, a, _ := syncedApp(t, "synced")
	root := load(t, a).Repo.Root
	want := syncedAt.Add(-time.Hour)
	if err := a.appendActivity(Activity{Do: "sync", Repo: root, Time: want}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"{not json", `{"Repo":"/elsewhere","Time":"2001-09-09T01:46:40Z"}`} {
		write(t, a.syncFile(root), text)
		if got := load(t, a).Waiting.Last; !got.Equal(want) {
			t.Errorf("with %q: %v, want the log's %v", text, got, want)
		}
	}
}

// TestSyncNoteIsWholeAndPrivate: the file holds the repo and the time, and is 0600.
func TestSyncNoteIsWholeAndPrivate(t *testing.T) {
	_, a, dir := syncedApp(t, "synced")
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s := load(t, a)
	if _, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m"}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(a.syncFile(s.Repo.Root))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	if got := content(t, a.syncFile(s.Repo.Root)); got != `{"Repo":"`+s.Repo.Root+`","Time":"2001-09-09T01:46:40Z"}` {
		t.Errorf("the file has %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(a.Paths.State, ".andre-*")); len(left) > 0 {
		t.Errorf("temporary files are left: %v", left)
	}
}

// TestAStateFolderThatCannotBeWrittenDoesNotFailTheSync: the sync is done, and the next one tries again.
func TestAStateFolderThatCannotBeWrittenDoesNotFailTheSync(t *testing.T) {
	_, a, dir := syncedApp(t, "synced")
	root := load(t, a).Repo.Root
	if err := os.MkdirAll(a.syncFile(root), 0o755); err != nil { // a folder where the file goes
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s := load(t, a)
	if _, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m"}); err != nil {
		t.Fatalf("the sync failed: %v", err)
	}
	if fi, err := os.Stat(a.syncFile(root)); err != nil || !fi.IsDir() {
		t.Errorf("the folder is gone: %v", err)
	}
}

// TestASyncWithoutARemoteIsNotOne: a commit that went nowhere is no last sync, in the file or the log,
// and a branch without an upstream waits, though git cannot count its commits.
func TestASyncWithoutARemoteIsNotOne(t *testing.T) {
	_, a, dir := syncedApp(t, "synced")
	url := strings.TrimSpace(gitOn(t, a, dir, "remote", "get-url", "origin"))
	gitOn(t, a, dir, "remote", "remove", "origin")
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s := load(t, a)
	if _, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m"}); err != nil {
		t.Fatal(err)
	}
	gitOn(t, a, dir, "remote", "add", "origin", url)
	s = load(t, a)
	if got := s.Reminder(syncedAt); !s.Waiting.Last.IsZero() || got != "this branch has no upstream; never synced from here" {
		t.Errorf("last %v, reminder %q", s.Waiting.Last, got)
	}
	gitOn(t, a, dir, "checkout", "-q", "--detach")
	if got := load(t, a).Reminder(syncedAt); got != "" {
		t.Errorf("no branch at all: reminder %q", got)
	}
}
