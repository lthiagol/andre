package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/ui/kit"
)

// rigClock is the time that a rig says it is.
var rigClock = time.Unix(1e9, 0)

// syncedBefore is a step before the rig starts: the repo was synced ago before rigClock (never when
// ago is 0), then a linked file changes when changed is set.
func syncedBefore(t *testing.T, ago time.Duration, changed bool) func(*fake, world.World) {
	return func(be *fake, w world.World) {
		if ago > 0 {
			ctx := context.Background()
			be.App.Now = func() time.Time { return rigClock.Add(-ago) }
			s, err := be.App.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			l, err := be.App.LookSync(ctx, s)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := be.App.Sync(ctx, s, app.SyncRequest{Look: l, Message: "earlier"}); err != nil {
				t.Fatal(err)
			}
		}
		if changed {
			if err := os.WriteFile(filepath.Join(w.Home(world.Workbench), ".bashrc"), []byte("export A=2\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestRepoSaysWhenTheLastSyncWas: the line of the repo box is dim, unless something waits and the
// last sync was a day ago or more, or never.
func TestRepoSaysWhenTheLastSyncWas(t *testing.T) {
	day := 24 * time.Hour
	for _, c := range []struct {
		name    string
		w, h    int
		ago     time.Duration // 0: never synced from here
		changed bool
		words   string
		warn    bool
	}{
		{"80x24, nothing waits, dim", 80, 24, 5 * day, false, "last sync 5 days ago", false},
		{"120x40, waiting, a sync 5 days ago, warn", 120, 40, 5 * day, true, "last sync 5 days ago", true},
		{"160x40, waiting, a sync 30 minutes ago, dim", 160, 40, 30 * time.Minute, true, "last sync 30 minutes ago", false},
		{"120x40, waiting, a sync 24 hours ago, warn", 120, 40, 24 * time.Hour, true, "last sync 24 hours ago", true},
		{"80x24, waiting, never synced, warn", 80, 24, 0, true, "never synced from here", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, "synced", c.w, c.h, syncedBefore(t, c.ago, c.changed)).settle()
			r.shows(c.words)
			tone := r.m.t.Dim
			if c.warn {
				tone = r.m.t.Warn
			}
			if raw := r.m.screenBlock().String(); !strings.Contains(raw, kit.Fg(tone).Render(c.words)) {
				t.Errorf("%q is not in the colour of its role:\n%s", c.words, r.text())
			}
		})
	}
}

// TestRepoSaysNothingWithoutAGitRepo: a folder that is not a git repo has no sync to speak of.
func TestRepoSaysNothingWithoutAGitRepo(t *testing.T) {
	r := newRig(t, "synced", 120, 40, func(be *fake, w world.World) {
		if err := os.RemoveAll(filepath.Join(w.Repo(world.Workbench), ".git")); err != nil {
			t.Fatal(err)
		}
	}).settle()
	r.shows("not a git repo").hides("last sync", "never synced")
}
