package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/git"
)

func (f *fake) LookSync(ctx context.Context, s *app.Snapshot) (*app.SyncLook, error) {
	if err := f.call("read sync"); err != nil {
		return nil, err
	}
	return f.App.LookSync(ctx, s)
}

func (f *fake) SyncDiff(ctx context.Context, s *app.Snapshot, path string, max int) (string, bool, error) {
	if err := f.call("read diff", path); err != nil {
		return "", false, err
	}
	return f.App.SyncDiff(ctx, s, path, max)
}

func (f *fake) Sync(ctx context.Context, s *app.Snapshot, r app.SyncRequest) (app.SyncReport, error) {
	if err := f.call("sync", fmt.Sprintf("%q skip=%v secrets=%v", r.Message, r.Skip, r.SecretsOK)); err != nil {
		return app.SyncReport{}, err
	}
	return f.App.Sync(ctx, s, r)
}

func repoWrite(t *testing.T, w world.World, on, rel, text string) {
	t.Helper()
	path := filepath.Join(w.Repo(on), rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// changed edits two files of the repo.
func changed(t *testing.T) func(*fake, world.World) {
	return func(_ *fake, w world.World) {
		repoWrite(t, w, world.Workbench, "bash/.bashrc", "one\ntwo\n")
		repoWrite(t, w, world.Workbench, "git/new", "x\n")
	}
}

func syncOf(r *rig) *syncScreen { return r.m.over.(*syncScreen) }

func TestSyncFillsEverySize(t *testing.T) {
	for _, sc := range world.Scenarios {
		if sc.Name == "empty" {
			continue
		}
		made, err := world.Build(filepath.Join(t.TempDir(), sc.Name), sc.Name)
		if err != nil {
			t.Fatal(err)
		}
		repoWrite(t, made, world.Workbench, "nvim/"+strings.Repeat("long/", 30)+"x", strings.Repeat("line\n", 200))
		for _, on := range world.Machines {
			for name, open := range map[string]func(*rig){
				"sync":    func(*rig) {},
				"diff":    func(r *rig) { r.press("d") },
				"message": func(r *rig) { r.press("e") },
				"running": func(r *rig) {
					p := syncOf(r)
					p.stop, p.started, p.step = func() {}, true, app.SyncPull
					r.send(nil)
				},
				"reading": func(r *rig) { syncOf(r).look = nil; r.send(nil) },
				"error":   func(r *rig) { syncOf(r).err = errTest; r.send(nil) },
				"blocked": func(r *rig) {
					syncOf(r).look = &app.SyncLook{Blocked: strings.Repeat("no ", 90)}
					syncOf(r).list.set(nil)
					r.send(nil)
				},
				"nothing": func(r *rig) {
					syncOf(r).look = &app.SyncLook{NoRemote: true, Git: git.Status{Branch: "main"}}
					syncOf(r).list.set(nil)
					r.send(nil)
				},
				"secrets": func(r *rig) { r.press(" ", "enter") },
				"earlier": func(r *rig) {
					syncOf(r).look.Earlier = []app.EarlierSecret{{Path: strings.Repeat("long/", 30) + "x", Secret: "a key"}, {}}
					r.press("enter").press("esc")
				},
			} {
				if name == "secrets" && (sc.Name != "secret" || on != world.Workbench) {
					continue
				}
				r := rigIn(t, made, on, 80, 24).settle().press("y")
				open(r)
				for _, size := range sizes {
					r.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
					r.full(sc.Name + " on " + on + ", " + name)
				}
			}
		}
	}
}

func TestSyncButtonsAreKeys(t *testing.T) {
	for _, c := range []struct {
		before []string
		key    string
		clicks []string
		calls  string
		shows  string
	}{
		{nil, "y", []string{"  ↻ Sync  ", "y sync"}, "", "SYNC  ~/dotfiles"},
		{[]string{"y"}, " ", []string{" Leave out  ", "space leave out"}, "", "1 of 2 files to commit"},
		{[]string{"y", " "}, " ", []string{" Include  "}, "", " 2 files to commit"},
		{[]string{"y"}, "d", []string{" Diff  ", "d diff"}, "", "d files"},
		{[]string{"y"}, "e", []string{" Message  ", "e message", "bash, git: update"}, "", "Use message"},
		{[]string{"y"}, "esc", []string{" Cancel  ", "esc cancel"}, "", "THIS MACHINE"},
		{[]string{"y"}, "enter", []string{"  ↻ Sync  ", "enter sync"}, `sync "bash, git: update from workbench" skip=[] secrets=false`, "Committed 2 files, pushed 1 commit."},
	} {
		byKey := newRig(t, "synced", 120, 40, changed(t)).settle().press(c.before...).press(c.key).shows(c.shows)
		if got := byKey.be.called(); got != c.calls {
			t.Errorf("%q called %q, want %q", c.key, got, c.calls)
		}
		for _, text := range c.clicks {
			r := newRig(t, "synced", 120, 40, changed(t)).settle().press(c.before...).click(text).shows(c.shows)
			if got := r.be.called(); got != c.calls {
				t.Errorf("a click on %q called %q, want %q", text, got, c.calls)
			}
		}
	}
}

// TestSyncButtonsFitOneRow at 1300x760, with either word for the mark.
func TestSyncButtonsFitOneRow(t *testing.T) {
	r := newRig(t, "synced", 142, 46, changed(t)).settle().press("y")
	r.shows("↻ Sync      ⇄ Diff      ⊘ Cancel      » Leave out      ✎ Message")
	r.press("space").shows("↻ Sync      ⇄ Diff      ⊘ Cancel      ■ Include      ✎ Message", "space include")
}

func TestSyncMessageAndMarks(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().shows("2 files to commit, same as origin/main").press("y")
	r.shows("■ bash/.bashrc", "■ git/new", "message   bash, git: update from workbench", "+two", "commit  →  pull  →  push  →  check links")
	r.press("down").shows("+x").press(" ").shows("□ git/new", "message   bash: update from workbench")
	r.press("e", "!", "q", "enter").shows("message   bash: update from workbench!q")
	if r.quit {
		t.Fatal("q in the message quit")
	}
	r.press("e", "x", "esc").shows("workbench!q").hides("workbench!qx")
	// The selection and the marks survive a new look; a new file has no mark yet, and says so.
	repoWrite(t, r.w, world.Workbench, "aerospace/a", "a\n")
	r.press("r").shows("1 of 3 files to commit", "The files changed", "□ aerospace/a   +1                                   new  ")
	if f, _ := syncOf(r).file(); f.Path != "git/new" {
		t.Errorf("selected: %s", f.Path)
	}
	r.press("g", " ").shows("2 of 3 files to commit", "■ aerospace/a   +1                                 added")
	r.press("enter")
	if got, want := r.be.called(), `sync "bash: update from workbench!q" skip=[git/new] secrets=false`; got != want {
		t.Errorf("called %q, want %q", got, want)
	}
	r.shows("Committed 2 files", "1 file to commit, same as origin/main")
}

func TestSyncAsksForSecrets(t *testing.T) {
	r := newRig(t, "secret", 120, 40).settle().press("y")
	r.shows("□ ssh", "0 of 1 file to commit", "secret?", "Its text is hidden", "an SSH key by its name").hides("BEGIN")
	r.press(" ", "enter").shows("POSSIBLE SECRETS", "ssh/.ssh/id_demo")
	if got := r.be.called(); got != "" {
		t.Fatalf("called %q before the yes", got)
	}
	r.press("enter").shows("Left out: 1 file", "0 of 1 file to commit", "□ ssh")
	r.press(" ", "enter", "esc").shows("1 file to commit").press("d").shows("BEGIN").press("d")
	r.press("enter", "y").shows("Committed 1 file")
	if got := r.be.called(); !strings.HasSuffix(got, "secrets=true") || strings.Count(got, "sync") != 1 {
		t.Errorf("called %q", got)
	}
}

func TestSyncShowsAgainWhatChanged(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y")
	repoWrite(t, r.w, world.Workbench, "bash/.bashrc", "one\n2wo\n") // the same size
	r.press("enter").shows("changed since you looked: bash/.bashrc", "SYNC  ~/dotfiles", "+2wo", "2 files to commit")
	r.press("enter").shows("Committed 2 files")
}

func TestSyncConflictDialog(t *testing.T) {
	r := newRig(t, "git-conflict", 120, 40).settle().press("y", "enter")
	r.shows("CHANGED HERE AND ON THE REMOTE", "Nothing was pushed", "git pull --rebase", "git add tmux/.tmux.conf")
	r.press("esc").shows("SYNC  ~/dotfiles", "0 files to commit", "1 commit to push", "1 to pull")
}

func TestSyncRemovedDialog(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y")
	r.be.fail["sync"] = git.RemovedError{
		Commits: []git.Commit{{Hash: "0123456789", Subject: "oops"}}, Drop: "git drop-them", Keep: "git keep-them",
	}
	r.press("enter").shows("REMOVED FROM THE REMOTE", "Nothing was pushed", "0123456 oops", "  git drop-them", "  git keep-them")
}

// TestSyncProposesANewMessage: the message of a commit that was made is not used for the next one.
func TestSyncProposesANewMessage(t *testing.T) {
	r := newRig(t, "git-conflict", 120, 40).settle().press("y", "e", "x", "enter").shows("from workbenchx")
	r.press("enter").shows("CHANGED HERE").press("esc")
	repoWrite(t, r.w, world.Workbench, "bash/.bashrc", "x\n")
	r.press("r", " ").shows("message   bash: update from workbench").hides("workbenchx")
}

// TestSyncLeavesOutARepoInside: a commit would hold only a pointer to it, so it needs a mark of its own.
func TestSyncLeavesOutARepoInside(t *testing.T) {
	r := newRig(t, "synced", 120, 40, func(_ *fake, w world.World) {
		gitIn(t, w, world.Workbench, "init", "-q", "vim/plug")
		gitIn(t, w, world.Workbench, "-C", "vim/plug", "commit", "-q", "--allow-empty", "-m", "x")
	}).settle().press("y").shows("0 of 1 file to commit", "a git repo inside: not synced")
	r.press("enter")
	if got := r.be.called(); !strings.HasSuffix(got, "skip=[vim/plug] secrets=false") {
		t.Errorf("called %q", got)
	}
}

func TestSyncOpensTheReview(t *testing.T) {
	r := newRig(t, "synced", 120, 40, func(f *fake, w world.World) {
		repoWrite(t, w, world.Server, "nvim/.config/nvim/new.lua", "x\n")
		for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "new"}, {"push", "-q"}} {
			gitIn(t, w, world.Server, args...)
		}
	}).settle().press("y", "enter")
	r.shows("STOW WORKBENCH", "1 link to make", "new.lua", "Pulled 1 commit.")
	if got := r.be.called(); got != `sync "update from workbench" skip=[] secrets=false; stowall` {
		t.Errorf("called %q", got)
	}
}

func TestSyncWithoutARemote(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t), func(_ *fake, w world.World) {
		gitIn(t, w, world.Workbench, "remote", "remove", "origin")
	}).settle().press("y").shows("no remote", "This only commits", "commit  →  check links", "  ↻ Commit  ").hides("→  pull")
	r.press("enter").shows("Committed 2 files. There is no remote").press("y").press("enter").shows("There is nothing to commit")
	if got := strings.Count(r.be.called(), "sync"); got != 1 {
		t.Errorf("%d syncs", got)
	}
}

func TestSyncIsDisabledWithAReason(t *testing.T) {
	r := newRig(t, "synced", 120, 40, func(_ *fake, w world.World) {
		gitIn(t, w, world.Workbench, "switch", "-q", "--detach")
	}).settle().shows("no branch is checked out")
	if r.press("y").shows("IT DID NOT WORK", "git switch <branch>"); r.m.over != nil {
		t.Error("the screen opened")
	}
	if r.m.shell.syncButton().Disabled != true {
		t.Error("the button is not disabled")
	}
}

func TestSyncStops(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y")
	hold := make(chan struct{})
	r.be.wait["sync"] = hold
	r.fire(calmTime)
	r.send(press("enter"))
	r.fire(heldWait)
	loads := r.be.loads()
	for _, key := range []string{"2", "q", "enter", "r"} {
		r.send(press(key))
		r.shows("The sync is running", " Stop  ")
	}
	x, y := r.find("Packages")
	r.send(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	r.m.reload()
	if r.m.tab != 0 || !r.m.syncing() || r.quit || r.be.loads() != loads {
		t.Fatalf("tab %d, syncing %v, quit %v, %d loads", r.m.tab, r.m.syncing(), r.quit, r.be.loads()-loads)
	}
	r.send(syncStepMsg{syncOf(r), app.SyncPull, noMoreSteps()})
	r.shows("✓ commit", "↻ pull")
	r.send(press("esc"))
	r.shows("Stopping…")
	close(hold)
	r.settle().shows("Stopped. Nothing was pushed.", "your changes are still in the files", "2 files to commit", "SYNC  ~/dotfiles")
	if r.m.syncing() {
		t.Error("it still runs")
	}
	r.be.wait["sync"] = nil
	r.press("enter").shows("Committed 2 files")
}

func noMoreSteps() <-chan app.SyncStep {
	c := make(chan app.SyncStep)
	close(c)
	return c
}

func TestSyncFailure(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y")
	r.be.fail["sync"] = errors.New("push to origin: denied")
	r.press("enter").shows("IT DID NOT WORK", "denied").press("esc").shows("SYNC  ~/dotfiles", "2 files to commit")
	r.be.fail["read sync"] = errTest
	r.press("r").shows(errTest.Error(), "press r").press("enter").shows("cannot be read")
	delete(r.be.fail, "read sync")
	delete(r.be.fail, "sync")
	r.press("r").press("enter").shows("Committed 2 files")
}

func TestSyncNarrow(t *testing.T) {
	r := newRig(t, "synced", 60, 24, changed(t)).settle().click("  ↻ Sync  ").shows("bash/.bashrc").hides("DIFF")
	r.press("d").shows("DIFF  bash/.bashrc", "+two").hides("message").press("esc").shows("message   bash, git")
	r.press("esc").shows("PACKAGES HERE")
}

func gitIn(t *testing.T, w world.World, on string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = w.Repo(on), w.Env(on, "")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

// serverPushes sends what is new in the server's repo.
func serverPushes(t *testing.T, w world.World) {
	t.Helper()
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "new"}, {"push", "-q"}} {
		gitIn(t, w, world.Server, args...)
	}
}

// refusePush makes the remote turn every push down.
func refusePush(t *testing.T, w world.World) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(w.Remote(), "hooks/pre-receive"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// dimmed says whether Sync looks as if it can be pressed, on its button and in the key bar.
func dimmed(r *rig) bool {
	r.t.Helper()
	p := syncOf(r)
	off := false
	for _, b := range p.keys() {
		off = off || b.key == "enter" && b.off
	}
	if button := p.buttons()[0].Disabled; button != off {
		r.t.Fatalf("the button is dimmed: %v, the key: %v", button, off)
	}
	return off
}

// TestSyncWaitsUntilTheListWasSeen: an enter on its way must not send what came a moment before.
func TestSyncWaitsUntilTheListWasSeen(t *testing.T) {
	enterNow := func(r *rig) *rig {
		r.clock = r.clock.Add(time.Second)
		r.send(press("enter"))
		r.fire(heldWait)
		return r.settle()
	}
	r := newRig(t, "synced", 120, 40, changed(t)).settle()
	r.send(press("y"))
	r.settle()
	if !dimmed(r) {
		t.Error("Sync is not dimmed on the first look")
	}
	enterNow(r)
	x, y := r.find("  ↻ Sync  ")
	r.clickAt(x, y)
	if cmd, done := syncOf(r).clicked("enter"); !done || cmd != nil {
		t.Error("a click counts at once")
	}
	r.fire(calmTime)
	if dimmed(r) {
		t.Error("Sync stays dimmed")
	}
	// The enter waits for a second one when the list changes.
	r.clock = r.clock.Add(time.Second)
	r.send(press("enter"))
	repoWrite(t, r.w, world.Workbench, "bash/.bashrc", "other\n")
	r.m.reload()
	r.run(syncOf(r).read())
	r.settle()
	r.fire(heldWait)
	r.settle()
	if !dimmed(r) {
		t.Error("Sync is not dimmed after a change of a listed file")
	}
	enterNow(r)
	// A look with the same files does not start the wait again.
	r.fire(calmTime)
	r.run(syncOf(r).read())
	r.settle()
	if dimmed(r) {
		t.Error("the same list dims Sync")
	}
	// Another commit to push is something new too.
	gitIn(t, r.w, world.Workbench, "commit", "-q", "--allow-empty", "-m", "by hand")
	r.run(syncOf(r).read())
	r.settle().shows("There are other commits to push now.")
	if !dimmed(r) {
		t.Error("Sync is not dimmed after a new commit")
	}
	enterNow(r)
	if got := r.be.called(); got != "" {
		t.Fatalf("called %q", got)
	}
	r.fire(calmTime)
	enterNow(r).shows("Committed 2 files")
}

func TestSyncIgnoresAHeldEnter(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y")
	// Held since the screen before, and let go just after the list may be sent.
	r.send(press("enter"))
	r.fire(calmTime)
	r.clock = r.clock.Add(30 * time.Millisecond)
	r.send(press("enter"))
	r.fire(heldWait)
	if got := r.settle().be.called(); got != "" {
		t.Fatalf("the last of a held key called %q", got)
	}
	for range 20 {
		r.clock = r.clock.Add(30 * time.Millisecond)
		r.send(press("enter"))
	}
	repeat := press("enter")
	repeat.IsRepeat = true
	r.clock = r.clock.Add(time.Second)
	r.send(repeat)
	r.fire(heldWait)
	if got := r.settle().be.called(); got != "" {
		t.Fatalf("called %q", got)
	}
	r.press("enter").shows("Committed 2 files")
}

// TestSyncSecretsYesIsForWhatItNames: a file that comes behind the dialog closes it.
func TestSyncSecretsYesIsForWhatItNames(t *testing.T) {
	r := newRig(t, "secret", 120, 40).settle().press("y", " ", "enter").shows("POSSIBLE SECRETS")
	r.run(syncOf(r).read())
	r.settle().shows("POSSIBLE SECRETS") // nothing changed
	repoWrite(t, r.w, world.Workbench, "bash/unseen", "x\n")
	r.run(syncOf(r).read())
	r.settle().hides("POSSIBLE SECRETS").shows("□ bash/unseen", "■ ssh/.ssh/id_demo", "The files changed")
	r.press("y")
	if got := r.be.called(); got != "" {
		t.Fatalf("called %q", got)
	}
	r.press("enter", "y")
	if got := r.be.called(); !strings.HasSuffix(got, "skip=[bash/unseen] secrets=true") {
		t.Errorf("called %q", got)
	}
}

// A yes is for the place too: another remote or branch closes the question.
func TestSyncSecretsYesIsForThatPlace(t *testing.T) {
	for _, c := range [][]string{
		{"remote", "set-url", "origin", "/nowhere/public.git"},
		{"switch", "-q", "-c", "surprise"},
	} {
		r := newRig(t, "secret", 120, 40).settle().press("y", " ", "enter").shows("POSSIBLE SECRETS")
		gitIn(t, r.w, world.Workbench, c...)
		r.run(syncOf(r).read())
		r.settle().hides("POSSIBLE SECRETS").shows("a remote changed: look again")
		r.press("y")
		if got := r.be.called(); got != "" {
			t.Errorf("%q: called %q", c, got)
		}
	}
}

func TestSyncAsksForSecretsInEarlierCommits(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t), func(_ *fake, w world.World) {
		repoWrite(t, w, world.Workbench, "bash/id", "-----BEGIN OPENSSH "+"PRIVATE KEY-----\n")
		gitIn(t, w, world.Workbench, "add", "bash/id")
		gitIn(t, w, world.Workbench, "commit", "-q", "-m", "wip")
	}).settle().press("y").shows("secret? in an earlier commit ", ": bash/id", "1 commit to push")
	r.press("enter").shows("POSSIBLE SECRETS", "in an earlier commit ", "line 1: a private key", "Push them (y)").hides("Leave them out")
	r.press("enter")
	if got := r.be.called(); got != "" || r.m.dlg != nil {
		t.Fatalf("called %q, dialog %v", got, r.m.dlg)
	}
	r.press("enter", "y").shows("Committed 2 files, pushed 2 commits.")
}

// TestSyncKeepsTheMarksOfAFileThatComesBack: only a file that was never listed is new.
func TestSyncKeepsTheMarksOfAFileThatComesBack(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t), func(_ *fake, w world.World) {
		gitIn(t, w, world.Workbench, "init", "-q", "vim/plug")
		gitIn(t, w, world.Workbench, "-C", "vim/plug", "commit", "-q", "--allow-empty", "-m", "x")
	}).settle().press("y", "down", " ").shows("□ git/new", "□ vim/plug", "■ bash/.bashrc")
	at := func(rel string) string { return filepath.Join(r.w.Repo(world.Workbench), rel) }
	away := t.TempDir()
	move := func(from, to string) {
		t.Helper()
		if err := os.Rename(from, to); err != nil {
			t.Fatal(err)
		}
	}
	move(at("git/new"), filepath.Join(away, "new"))
	move(at("vim/plug"), filepath.Join(away, "plug"))
	r.press("r").hides("git/new", "vim/plug").shows("1 file to commit")
	move(filepath.Join(away, "new"), at("git/new"))
	move(filepath.Join(away, "plug"), at("vim/plug"))
	r.press("r").shows("□ git/new", "□ vim/plug", "1 of 3 files to commit")
	move(at("git/new"), at("git/newer"))
	r.press("r").shows("□ git/newer", "1 of 3 files to commit")
	// The next time the screen opens, only what was not there before is new.
	r.press("esc")
	repoWrite(t, r.w, world.Workbench, "aerospace/a", "a\n")
	r.press("r", "y").shows("■ aerospace/a   +1                                   new  ", "■ git/newer     +1                                 added")
}

func TestSyncUnmarksWhatBecomesASecret(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y").shows("■ git/new")
	repoWrite(t, r.w, world.Workbench, "git/new", "-----BEGIN OPENSSH "+"PRIVATE KEY-----\n")
	r.press("r").shows("□ git/new", "■ bash/.bashrc")
	r.press("down", " ", "r").shows("■ git/new") // the mark is the user's now
}

func TestSyncReviewsThePullWhenThePushFails(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t), func(_ *fake, w world.World) {
		repoWrite(t, w, world.Server, "nvim/.config/nvim/new.lua", "x\n")
		serverPushes(t, w)
		refusePush(t, w)
	}).settle().press("y", "enter")
	r.shows("IT DID NOT WORK", "The pull is done (1 commit). Your commit ").hides("STOW WORKBENCH")
	r.press("esc").shows("STOW WORKBENCH", "~/.config/nvim/new.lua")
}

func TestSyncAfterABrokenPull(t *testing.T) {
	r := newRig(t, "synced", 120, 40, func(_ *fake, w world.World) {
		repoWrite(t, w, world.Server, "andre.yml", "profiles: [\n")
		serverPushes(t, w)
	}).settle().press("y", "enter")
	r.shows("Pulled 1 commit.", "git -C ~/dotfiles pull --rebase").press("esc").shows("CANNOT READ THIS MACHINE").hides("SYNC  ~")
}

// TestSyncSaysWhyItCannotLookAgain: a load that fails sends no new list.
func TestSyncSaysWhyItCannotLookAgain(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y")
	r.be.fail["sync"], r.be.fail["load"] = errors.New("denied"), errTest
	r.press("enter").shows("denied").press("esc", "enter").shows("This machine cannot be read: " + errTest.Error()).hides("one moment")
}

func TestSyncThatWorkedSaysSo(t *testing.T) {
	r := newRig(t, "synced", 120, 40, func(_ *fake, w world.World) {
		if err := os.RemoveAll(filepath.Join(w.Repo(world.Server), "starship")); err != nil {
			t.Fatal(err)
		}
		serverPushes(t, w)
	}).settle().press("y", "enter")
	r.shows("Pulled 1 commit.", "starship  not in the repo").hides("IT DID NOT WORK", "THE LINKS NEED YOU")

	r = newRig(t, "synced", 120, 40, func(_ *fake, w world.World) {
		file := filepath.Join(w.Repo(world.Server), "andre.yml")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		repoWrite(t, w, world.Server, "andre.yml", strings.ReplaceAll(string(data), "workbench", "studio"))
		serverPushes(t, w)
	}).settle().press("y", "enter")
	r.shows("Pulled 1 commit.", `no such profile: "workbench". Press p to choose`).hides("IT DID NOT WORK", "andre use")
}

func TestSyncBranchGoneDialog(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle().press("y")
	r.be.fail["sync"] = git.BranchGoneError{Branch: "main", Remote: "origin", Again: "git make-again", Follow: "git follow-it"}
	r.press("enter").shows("THE BRANCH IS GONE FROM THE REMOTE", "Nothing was pushed", "  git follow-it", "  git make-again").hides("IT DID NOT WORK")
}

// TestSyncTellsLongNamesApart: the end of a path is what is being marked.
func TestSyncTellsLongNamesApart(t *testing.T) {
	for _, size := range [][2]int{{60, 20}, {80, 24}, {200, 50}} {
		r := newRig(t, "synced", size[0], size[1], func(_ *fake, w world.World) {
			for _, end := range []string{"plugin", "plugout"} {
				repoWrite(t, w, world.Workbench, "nvim/.config/nvim/lua/plugins/a-rather-long-name-for-a-"+end+".lua", "x\n")
			}
			repoWrite(t, w, world.Workbench, "nvim/.config/nvim/lua/plugins/a-rather-long-name-for-a-secret.pem", "x\n")
		}).settle().press("y").shows("-for-a-plugin.lua ", "-for-a-plugout.lua ", "-for-a-secret.pem ", "+1", "! secret?")
		r.full("long names")
	}
}

func TestCutPath(t *testing.T) {
	for _, c := range []struct {
		path string
		w    int
		want string
	}{
		{"a/b", 3, "a/b"},
		{"one/two/three/name", 12, "one/t…e/name"},
		{"one/two/long-name", 12, "o…/long-name"},
		{"one/a-long-name", 6, "…-name"},
		{"a-long-name", 6, "a-…ame"},
		{"abc", 0, ""},
	} {
		if got := cutPath(c.path, c.w); got != c.want && c.w > 0 {
			t.Errorf("%q in %d: %q, want %q", c.path, c.w, got, c.want)
		}
	}
}

// TestSyncLooksOneAtATime: a repo that changes faster than a look takes still gets a list.
func TestSyncLooksOneAtATime(t *testing.T) {
	r := newRig(t, "synced", 120, 40, changed(t)).settle()
	r.be.wait = map[string]chan struct{}{"read sync": make(chan struct{})}
	r.send(press("y"))
	p := syncOf(r)
	for range 3 {
		if cmd := p.read(); cmd != nil {
			t.Fatal("a second look runs beside the first")
		}
	}
	r.be.wait["read sync"] <- struct{}{}
	r.until("the first list", func() bool { return p.look != nil })
	r.shows("2 files to commit")
	if !p.reading || p.again {
		t.Errorf("reading %v, again %v: want one more look", p.reading, p.again)
	}
	close(r.be.wait["read sync"])
	r.settle()
	if p.reading {
		t.Error("it still reads")
	}
	// What was read before a sync is not shown after it.
	p.stale = p.seq
	p.old = true
	r.send(syncLookMsg{p, p.seq, p.look, nil})
	if !p.old {
		t.Error("a look from before the sync counts")
	}
}
