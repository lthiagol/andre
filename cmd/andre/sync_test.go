package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/git"
)

func TestSyncQuestions(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	const secret = "1 possible secret: commit anyway? [y/N] "
	const sync = "Sync? [y/N] "
	for _, c := range []struct {
		name, answers string
		noTerminal    bool
		args          []string
		code          int
		pushed        bool
		asks          []string
		says          string // in one of the outputs
	}{
		{name: "yes to both", answers: "y\ny\n", code: 1, pushed: true, asks: []string{secret, sync}, says: "Committed 1 file, pushed 1 commit."},
		{name: "no to the secret", answers: "n\ny\n", code: 1, asks: []string{secret}, says: "Nothing was committed."},
		{name: "no to the sync", answers: "y\n\n", code: 1, asks: []string{secret, sync}, says: "Nothing was committed."},
		{name: "allowed", answers: "y\n", args: []string{"--allow-secrets"}, code: 1, pushed: true, asks: []string{sync}},
		{name: "yes is not yes to a secret", args: []string{"--yes"}, code: 2, says: "--allow-secrets"},
		{name: "both flags", noTerminal: true, args: []string{"--yes", "--allow-secrets"}, code: 1, pushed: true, says: "Next: andre stow"},
		{name: "no terminal", noTerminal: true, args: []string{"--allow-secrets"}, code: 2, says: "then sync that plan with --plan <id>, or add --yes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			isTerminal = func(f any) bool { _, ok := f.(*strings.Reader); return ok && !c.noTerminal }
			w := newWorld(t, "secret")
			t.Setenv("HOME", w.Home(world.Workbench)) // git takes the environment of the process
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(w.Home(world.Workbench), ".config"))
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			code, out, errOut := runIn(t, w, c.answers, append([]string{"sync", "-m", "the key"}, c.args...)...)
			if code != c.code || !strings.Contains(out+errOut, c.says) {
				t.Errorf("exit %d, want %d and %q\n%s%s", code, c.code, c.says, out, errOut)
			}
			for _, q := range []string{secret, sync} {
				want := strings.Contains(strings.Join(c.asks, ""), q)
				if strings.Contains(out, q) != want {
					t.Errorf("asks %q: %v, want %v\n%s", q, !want, want, out)
				}
			}
			if strings.Contains(out+errOut, "BEGIN") {
				t.Error("it shows the secret")
			}
			cmd := exec.Command("git", "-C", w.Remote(), "log", "-1", "--format=%s", "main")
			cmd.Env = os.Environ()
			got, err := cmd.Output()
			if err != nil || (string(got) == "the key\n") != c.pushed {
				t.Errorf("the remote has %q, %v; pushed must be %v", got, err, c.pushed)
			}
		})
	}
}

// syncIn runs andre sync on workbench. git takes the environment of the process.
func syncIn(t *testing.T, w world.World, args ...string) (code int, out, errOut string) {
	t.Helper()
	return syncWith(t, w, "", append([]string{"sync", "--yes"}, args...)...)
}

// syncWith runs andre with args and stdin on workbench, as syncIn does.
func syncWith(t *testing.T, w world.World, stdin string, args ...string) (code int, out, errOut string) {
	t.Helper()
	workbenchEnv(t, w)
	return runIn(t, w, stdin, args...)
}

// workbenchEnv gives the test process workbench's home, for git, which takes the environment of the process.
func workbenchEnv(t *testing.T, w world.World) {
	t.Helper()
	t.Setenv("HOME", w.Home(world.Workbench))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(w.Home(world.Workbench), ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// gitOut is what git says in dir, trimmed, with the environment of workbench.
func gitOut(t *testing.T, w world.World, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = w.Env(world.Workbench, "")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %q: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// bashrcIs writes the repo's .bashrc, which the home has a link to.
func bashrcIs(t *testing.T, w world.World, text string) {
	t.Helper()
	writeText(t, filepath.Join(w.Repo(world.Workbench), "bash/.bashrc"), text, 0o644)
}

// dryRunID runs sync --dry-run with args and returns the plan id that it shows.
func dryRunID(t *testing.T, w world.World, args ...string) string {
	t.Helper()
	code, out, errOut := syncWith(t, w, "", append([]string{"sync", "--dry-run"}, args...)...)
	if code != 0 || errOut != "" {
		t.Fatalf("dry run: exit %d, err %q\n%s", code, errOut, out)
	}
	return planID(t, out)
}

// TestSyncDryRunChangesNothing: a dry run shows the plan and its id, changes nothing, and the same state gives the same id.
func TestSyncDryRunChangesNothing(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	before := listing(t, w.Dir)
	id := dryRunID(t, w)
	if listing(t, w.Dir) != before {
		t.Errorf("a dry run changed the world")
	}
	if got := dryRunID(t, w); got != id {
		t.Errorf("the same state gave %s, then %s", id, got)
	}
}

// TestSyncPlanIDChanges: the id changes with the message, with a changed file of the same size, and with a new local commit.
func TestSyncPlanIDChanges(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	base := dryRunID(t, w)
	if got := dryRunID(t, w, "-m", "other"); got == base {
		t.Errorf("another message gives the same id %s", got)
	}
	bashrcIs(t, w, "export B=2\n") // the same size
	if got := dryRunID(t, w); got == base {
		t.Errorf("a changed file gives the same id %s", got)
	}
	bashrcIs(t, w, "export A=1\n")
	if got := dryRunID(t, w); got != base {
		t.Errorf("the same file again gives %s, want %s", got, base)
	}
	gitIn(t, w, world.Workbench, "commit", "-q", "-am", "local")
	if got := dryRunID(t, w); got == base {
		t.Errorf("a new local commit gives the same id %s", got)
	}
}

// TestSyncPlanApplies: the id of a dry run syncs exactly that plan, with no question and no terminal.
func TestSyncPlanApplies(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	id := dryRunID(t, w, "-m", "one alias")
	code, out, errOut := syncWith(t, w, "", "sync", "--plan", id, "-m", "one alias")
	if code != 0 || errOut != "" || !strings.Contains(out, "Committed 1 file, pushed 1 commit.") {
		t.Fatalf("exit %d, err %q\n%s", code, errOut, out)
	}
	if got := gitOut(t, w, w.Remote(), "log", "-1", "--format=%s", "main"); got != "one alias" {
		t.Errorf("the remote has %q", got)
	}
}

// TestSyncPlanWrongIDCommitsNothing: a plan that is no longer the same is refused, and nothing is committed or pushed.
func TestSyncPlanWrongIDCommitsNothing(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	id := dryRunID(t, w)
	bashrcIs(t, w, "export B=2\n") // the same size, other content
	repo := w.Repo(world.Workbench)
	head, remote, before := gitOut(t, w, repo, "rev-parse", "HEAD"), gitOut(t, w, w.Remote(), "rev-parse", "main"), listing(t, w.Dir)
	for _, args := range [][]string{nil, {"-m", "other"}} {
		code, _, errOut := syncWith(t, w, "", append([]string{"sync", "--plan", id}, args...)...)
		want := "andre: the plan is no longer " + id + ": something changed, or the command is not the same. Look at it again with --dry-run. Nothing was committed.\n"
		if code != 2 || errOut != want {
			t.Errorf("%q: exit %d, err %q", args, code, errOut)
		}
	}
	if gitOut(t, w, repo, "rev-parse", "HEAD") != head || gitOut(t, w, w.Remote(), "rev-parse", "main") != remote || listing(t, w.Dir) != before {
		t.Errorf("a refused plan committed, pushed or changed a file")
	}
}

// TestSyncPlanNeedsAllowSecrets: a plan is no yes to a possible secret; --allow-secrets is still asked for.
func TestSyncPlanNeedsAllowSecrets(t *testing.T) {
	w := newWorld(t, "secret")
	id := dryRunID(t, w, "-m", "the key")
	remote, head := gitOut(t, w, w.Remote(), "rev-parse", "main"), gitOut(t, w, w.Repo(world.Workbench), "rev-parse", "HEAD")
	code, _, errOut := syncWith(t, w, "", "sync", "--plan", id, "-m", "the key")
	if code != 2 || !strings.Contains(errOut, "--allow-secrets") || gitOut(t, w, w.Remote(), "rev-parse", "main") != remote || gitOut(t, w, w.Repo(world.Workbench), "rev-parse", "HEAD") != head {
		t.Errorf("exit %d, err %q, or a commit was made", code, errOut)
	}
	// Exit 1: the new file is not linked yet, so the links are out of date, as after any sync that brings one.
	if code, out, errOut := syncWith(t, w, "", "sync", "--plan", id, "-m", "the key", "--allow-secrets"); code != 1 || !strings.Contains(out, "Committed 1 file, pushed 1 commit.") {
		t.Errorf("with --allow-secrets: exit %d, out %q, err %q", code, out, errOut)
	}
}

// A right --plan never asks, also on a terminal: the secret is refused, not asked about.
func TestSyncPlanAsksNothingOnATerminal(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	w := newWorld(t, "secret")
	id := dryRunID(t, w, "-m", "the key")
	isTerminal = func(f any) bool { _, ok := f.(*strings.Reader); return ok }
	code, out, errOut := syncWith(t, w, "y\ny\n", "sync", "--plan", id, "-m", "the key")
	if code != 2 || strings.Contains(out, "[y/N]") || !strings.Contains(errOut, "--allow-secrets") {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
}

// A dry run leaves what an interrupted run left: a later command puts it right.
func TestSyncDryRunCleansNothingUp(t *testing.T) {
	w := newWorld(t, "synced")
	interruptedRun(t, w)
	before := listing(t, w.Dir)
	dryRunID(t, w)
	if listing(t, w.Dir) != before {
		t.Error("the dry run changed the world")
	}
}

// After an error the object says what stayed: this machine when it was read, and whole paths.
func TestSyncResultAfterAnError(t *testing.T) {
	c := &cli{}
	c.app.Paths.Home = "/home/x"
	out := newSyncOut()
	c.syncResult(out, app.SyncReport{SyncResult: git.SyncResult{Committed: "abc", Backup: "~/state/b"}, Files: 2, Snapshot: &app.Snapshot{InSync: true}})
	if !out.LinksKnown || !out.InSync || out.Backup != "/home/x/state/b" || out.Committed != "abc" || out.CommittedFiles != 2 || out.Synced {
		t.Errorf("%+v", out)
	}
	out = newSyncOut()
	if c.syncResult(out, app.SyncReport{}); out.LinksKnown || out.Backup != "" {
		t.Errorf("nothing was read: %+v", out)
	}
}

// TestSyncPlanUsage: --plan with --dry-run, or with an empty id, is a usage error, even with the right id.
func TestSyncPlanUsage(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	id := dryRunID(t, w)
	before := listing(t, w.Dir)
	for _, args := range [][]string{{"--plan", id, "--dry-run"}, {"--plan="}} {
		code, _, errOut := syncWith(t, w, "", append([]string{"sync"}, args...)...)
		if code != 2 || !strings.Contains(errOut, "--plan needs the id") || listing(t, w.Dir) != before {
			t.Errorf("%q: exit %d, err %q, or the world changed", args, code, errOut)
		}
	}
}

func gitIn(t *testing.T, w world.World, on string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = w.Repo(on), w.Env(on, "")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

func writeText(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func TestSyncSecretInAnEarlierCommit(t *testing.T) {
	w := newWorld(t, "synced")
	writeText(t, filepath.Join(w.Repo(world.Workbench), "bash/notes"), "-----BEGIN OPENSSH "+"PRIVATE KEY-----\n", 0o600)
	gitIn(t, w, world.Workbench, "add", "bash/notes")
	gitIn(t, w, world.Workbench, "commit", "-q", "-m", "wip")
	code, out, errOut := syncIn(t, w)
	if code != 2 || !strings.Contains(out, ": bash/notes  ! may be a secret: line 1: a private key\n") ||
		!strings.Contains(out, "  in an earlier commit ") || !strings.Contains(errOut, "--allow-secrets") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	if code, out, errOut = syncIn(t, w, "--allow-secrets"); !strings.Contains(out, "Pushed 1 commit.") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
}

func TestSyncNamesStowWhenThePushFails(t *testing.T) {
	w := newWorld(t, "synced")
	writeText(t, filepath.Join(w.Repo(world.Server), "nvim/.config/nvim/new.lua"), "x\n", 0o644)
	gitIn(t, w, world.Server, "add", "-A")
	gitIn(t, w, world.Server, "commit", "-q", "-m", "new")
	gitIn(t, w, world.Server, "push", "-q")
	writeText(t, filepath.Join(w.Remote(), "hooks/pre-receive"), "#!/bin/sh\nexit 1\n", 0o755)
	writeText(t, filepath.Join(w.Repo(world.Workbench), "bash/.bashrc"), "mine\n", 0o644)
	code, out, errOut := syncIn(t, w)
	if code != 2 || !strings.Contains(errOut, "The pull is done (1 commit).") || !strings.HasSuffix(out, "Next: andre stow\n") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
}

// TestSyncDoesNotSendInALoop: andre stow is only named when it has something to do.
func TestSyncDoesNotSendInALoop(t *testing.T) {
	w := newWorld(t, "synced")
	gitIn(t, w, world.Server, "rm", "-q", "-r", "btop")
	gitIn(t, w, world.Server, "commit", "-q", "-m", "no btop")
	gitIn(t, w, world.Server, "push", "-q")
	for range 3 {
		code, out, errOut := syncIn(t, w)
		if errOut != "" || code != 0 && code != 1 {
			t.Fatalf("exit %d\n%s%s", code, out, errOut)
		}
		if code == 0 {
			break
		}
		if !strings.Contains(out, "Next: andre stow\n") {
			if !strings.Contains(out, "Next: andre status\n") {
				t.Errorf("it names no next step:\n%s", out)
			}
			break
		}
		if code, out, _ := runIn(t, w, "", "stow", "--yes"); code != 0 || strings.Contains(out, "Nothing to do.") {
			t.Fatalf("sync sent the user to stow: exit %d\n%s", code, out)
		}
	}
	_, status, _ := runIn(t, w, "", "status")
	_, err := os.Lstat(filepath.Join(w.Home(world.Workbench), ".config/btop/btop.conf"))
	if err == nil && !strings.Contains(status, "btop.conf") {
		t.Errorf("nothing tells of the dead link:\n%s", status)
	}
}

func TestSyncCleansUpFirst(t *testing.T) {
	w := newWorld(t, "synced")
	state := filepath.Join(w.Home(world.Workbench), ".local/state/andre")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(state, "journal")
	writeText(t, journal, "\n{\"Base\": 7}\n", 0o600)
	lock, err := os.Create(filepath.Join(state, "repo.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := syncIn(t, w); code != 2 || out != "" || !strings.Contains(errOut, "another andre is working") {
		t.Errorf("locked: exit %d\n%s%s", code, out, errOut)
	}
	lock.Close()
	if code, out, errOut := syncIn(t, w); code != 0 || !strings.Contains(errOut, "journal.bad") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	if _, err := os.Lstat(journal); !os.IsNotExist(err) {
		t.Errorf("the journal is still there: %v", err)
	}
}

// TestJSONSyncWorks: a sync that works says what it committed and pushed, and that the links are as they are.
func TestJSONSyncWorks(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	workbenchEnv(t, w)
	var o syncOut
	code, _, errOut := jsonRun(t, w, &o, "sync", "--yes", "-m", "one alias")
	head := gitOut(t, w, w.Repo(world.Workbench), "rev-parse", "HEAD")
	if code != 0 || errOut != "" || !o.Synced || o.Committed != head || o.CommittedFiles != 1 || o.Pushed != 1 || o.Pulled != 0 || o.Message != "one alias" {
		t.Errorf("exit %d, err %q, %+v", code, errOut, o)
	}
	if len(o.Files) != 1 || o.Files[0].Path != "bash/.bashrc" || o.Files[0].Code != "M" || o.Files[0].Package != "bash" || o.Files[0].Added != 1 {
		t.Errorf("files: %+v", o.Files)
	}
	if !o.LinksKnown || !o.InSync || o.ChangedLinks || o.Backup != "" || len(o.Plan) != 16 {
		t.Errorf("links known %v, in sync %v, changed %v, backup %q, plan %q", o.LinksKnown, o.InSync, o.ChangedLinks, o.Backup, o.Plan)
	}
}

// TestJSONSyncRefused: a sync that stops for a possible secret says so, says nothing was committed, and shows the file.
func TestJSONSyncRefused(t *testing.T) {
	w := newWorld(t, "secret")
	remote := gitOut(t, w, w.Remote(), "rev-parse", "main")
	var o syncOut
	code, out, _ := jsonRun(t, w, &o, "sync", "--yes", "-m", "the key")
	if code != 2 || o.Synced || o.Committed != "" || o.LinksKnown || !strings.HasPrefix(o.Error, "possible secrets need a separate yes") {
		t.Errorf("exit %d, %+v", code, o)
	}
	named := false
	for _, f := range o.Files {
		named = named || f.Path == "ssh/.ssh/id_demo" && f.Secret != ""
	}
	if !named || strings.Contains(out, "BEGIN") || gitOut(t, w, w.Remote(), "rev-parse", "main") != remote {
		t.Errorf("files %+v, or the key or the remote is in the object", o.Files)
	}
}

// TestJSONSyncConflict: a sync that stops at a git conflict says what was committed and the commands that resolve it.
func TestJSONSyncConflict(t *testing.T) {
	w := newWorld(t, "git-conflict")
	workbenchEnv(t, w)
	var o syncOut
	code, _, _ := jsonRun(t, w, &o, "sync", "--yes", "-m", "more history")
	head := gitOut(t, w, w.Repo(world.Workbench), "rev-parse", "HEAD")
	if code != 2 || o.Synced || o.Committed != head || o.CommittedFiles != 1 || o.Pulled != 0 || o.LinksKnown || o.InSync {
		t.Errorf("exit %d, %+v", code, o)
	}
	if len(o.Resolve) != 4 || !strings.HasPrefix(o.Resolve[0], "cd ") || !strings.Contains(o.Error, "Nothing was pushed") {
		t.Errorf("resolve %q, error %q", o.Resolve, o.Error)
	}
}

// TestJSONSyncBlocked: a sync that cannot run has an error and no plan.
func TestJSONSyncBlocked(t *testing.T) {
	w := newWorld(t, "synced")
	if err := os.Mkdir(filepath.Join(w.Repo(world.Workbench), ".git/rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	var o syncOut
	code, _, _ := jsonRun(t, w, &o, "sync")
	if code != 2 || o.Plan != "" || len(o.Files) != 0 || !strings.HasPrefix(o.Error, "a rebase is not finished") {
		t.Errorf("exit %d, %+v", code, o)
	}
}

// TestJSONSyncDryRunShowsEarlierSecrets: a dry run lists the commits that wait to be pushed, and the secret in one.
func TestJSONSyncDryRunShowsEarlierSecrets(t *testing.T) {
	const key = "-----BEGIN OPENSSH " + "PRIVATE KEY-----\n"
	w := newWorld(t, "synced")
	writeText(t, filepath.Join(w.Repo(world.Workbench), "bash/notes"), key, 0o600)
	gitIn(t, w, world.Workbench, "add", "bash/notes")
	gitIn(t, w, world.Workbench, "commit", "-q", "-m", "wip")
	var o syncOut
	code, out, _ := jsonRun(t, w, &o, "sync", "--dry-run")
	head := gitOut(t, w, w.Repo(world.Workbench), "rev-parse", "HEAD")
	if code != 0 || o.Synced || len(o.EarlierSecrets) != 1 || o.EarlierSecrets[0].Commit != head || o.EarlierSecrets[0].Path != "bash/notes" || o.EarlierSecrets[0].Secret == "" ||
		len(o.Push) != 1 || o.Push[0] != (jsonCommit{Hash: head, Subject: "wip"}) || strings.Contains(out, "BEGIN") {
		t.Errorf("exit %d, %+v, or the key is in the output", code, o)
	}
}

// TestJSONSyncPlanWrongID: a --plan that is no longer the plan is an error, and the object shows the plan as it is now.
func TestJSONSyncPlanWrongID(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	id := dryRunID(t, w)
	bashrcIs(t, w, "export B=2\n")
	var o syncOut
	code, _, _ := jsonRun(t, w, &o, "sync", "--plan", id)
	if code != 2 || o.Synced || o.Plan == id || !strings.HasPrefix(o.Error, "the plan is no longer "+id) {
		t.Errorf("exit %d, %+v", code, o)
	}
}

// TestSyncJSONNeverAsksOnATerminal: with --json a terminal is no reason to ask: the sync is refused, as without one.
func TestSyncJSONNeverAsksOnATerminal(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	isTerminal = func(f any) bool { _, ok := f.(*strings.Reader); return ok }
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	workbenchEnv(t, w)
	var o syncOut
	code, out, _ := jsonRun(t, w, &o, "sync")
	if code != 2 || strings.Contains(out, "[y/N]") || !strings.Contains(o.Error, "there is no terminal to ask on") || o.Committed != "" {
		t.Errorf("exit %d, out %q, %+v", code, out, o)
	}
}

// The same with a possible secret, which has a question of its own.
func TestSyncJSONNeverAsksAboutASecret(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	isTerminal = func(f any) bool { _, ok := f.(*strings.Reader); return ok }
	w := newWorld(t, "secret")
	workbenchEnv(t, w)
	var o syncOut
	if code, _, _ := jsonRun(t, w, &o, "sync"); code != 2 || !strings.Contains(o.Error, "possible secrets need a separate yes") || o.Committed != "" {
		t.Errorf("exit %d, %+v", code, o)
	}
}

// TestSyncDryRunOfAnotherNameGivesNoPlan: a branch that follows one with another name is an error for a dry run too, and no id.
func TestSyncDryRunOfAnotherNameGivesNoPlan(t *testing.T) {
	w := newWorld(t, "synced")
	gitIn(t, w, world.Workbench, "switch", "-q", "-c", "topic", "--track", "origin/main")
	bashrcIs(t, w, "export A=1\n")
	code, out, errOut := syncWith(t, w, "", "sync", "--dry-run")
	if code != 2 || strings.Contains(out, "plan") || !strings.Contains(errOut, "follows origin/main, a branch with another name") {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
}

// TestJSONSyncDoneButUnreadable: a pull that leaves this machine unreadable is still a sync that is done.
func TestJSONSyncDoneButUnreadable(t *testing.T) {
	w := newWorld(t, "synced")
	bashrcIs(t, w, "export A=1\n")
	writeText(t, filepath.Join(w.Repo(world.Server), "andre.yml"), "profiles: [\n", 0o644)
	gitIn(t, w, world.Server, "add", "-A")
	gitIn(t, w, world.Server, "commit", "-q", "-m", "broken")
	gitIn(t, w, world.Server, "push", "-q")
	workbenchEnv(t, w)
	var o syncOut
	code, _, _ := jsonRun(t, w, &o, "sync", "--yes")
	if code != 2 || !o.Synced || o.Pulled != 1 || o.Pushed != 1 || !strings.HasPrefix(o.Error, "the sync is done, but this machine cannot be read") {
		t.Errorf("exit %d, %+v", code, o)
	}
}

// TestJSONSyncSaysWhyLinksCannotBePlanned: a pull that takes this machine's profile out of andre.yml says why.
func TestJSONSyncSaysWhyLinksCannotBePlanned(t *testing.T) {
	w := newWorld(t, "synced")
	writeText(t, filepath.Join(w.Repo(world.Server), "andre.yml"), "packages: .\nprofiles:\n  base: {packages: [bash, git, ssh, nvim]}\n", 0o644)
	gitIn(t, w, world.Server, "add", "-A")
	gitIn(t, w, world.Server, "commit", "-q", "-m", "no profile here")
	gitIn(t, w, world.Server, "push", "-q")
	workbenchEnv(t, w)
	var o syncOut
	code, _, _ := jsonRun(t, w, &o, "sync", "--yes")
	if code != 1 || o.InSync || !o.LinksKnown || !o.ChangedLinks || o.LinksError == "" || o.Pulled != 1 {
		t.Errorf("exit %d, %+v", code, o)
	}
}

// TestSyncResultKeepsSubmodulesAndLinksError: what the pull left to do goes into the object, and an empty one is [].
func TestSyncResultKeepsSubmodulesAndLinksError(t *testing.T) {
	c := &cli{}
	out := newSyncOut()
	c.syncResult(out, app.SyncReport{SyncResult: git.SyncResult{Submodules: []string{"nvim/plug"}}, LinksErr: errors.New("no profile")})
	if !reflect.DeepEqual(out.Submodules, []string{"nvim/plug"}) || out.LinksError != "no profile" {
		t.Errorf("%+v", out)
	}
	out = newSyncOut()
	out.Submodules = []string{"left over"}
	c.syncResult(out, app.SyncReport{})
	if out.Submodules == nil || len(out.Submodules) != 0 || out.LinksError != "" {
		t.Errorf("%+v", out)
	}
}

// TestSyncLeaveOut: a file that is named by its place in the repo, by its link or by a folder over it
// stays uncommitted, and the plan's id says so.
func TestSyncLeaveOut(t *testing.T) {
	w := newWorld(t, "secret")
	home := w.Home(world.Workbench)
	bashrcIs(t, w, "export A=1\n")
	base := dryRunID(t, w, "-m", "x")
	var ids []string
	for _, path := range []string{"bash/.bashrc", "bash", home + "/.bashrc", w.Repo(world.Workbench) + "/bash"} {
		ids = append(ids, dryRunID(t, w, "-m", "x", "--leave-out", path))
	}
	if ids[0] == base || slices.ContainsFunc(ids, func(id string) bool { return id != ids[0] }) {
		t.Errorf("ids %q, without --leave-out %s", ids, base)
	}
	before := listing(t, w.Dir)
	if code, _, errOut := syncWith(t, w, "", "sync", "--yes", "--leave-out", "nope"); code != 2 || !strings.HasSuffix(errOut, "nope is not among the files that a sync would commit\n") || listing(t, w.Dir) != before {
		t.Errorf("a path that names nothing: exit %d, err %q", code, errOut)
	}

	// The possible secret is left out, so it needs no yes; the rest goes.
	var look syncOut
	jsonRun(t, w, &look, "sync", "--dry-run", "--json")
	secret := ""
	for _, f := range look.Files {
		if f.Secret != "" {
			secret = f.Path
		}
	}
	// Exit 1: the new file is not linked yet, left out or not.
	code, out, errOut := syncWith(t, w, "", "sync", "--yes", "--leave-out", secret)
	if code != 1 || !strings.Contains(out, "Committed 1 file, pushed 1 commit.") || !strings.Contains(out, "left out") {
		t.Fatalf("exit %d, err %q\n%s", code, errOut, out)
	}
	if got := gitOut(t, w, w.Remote(), "ls-tree", "-r", "--name-only", "main"); secret == "" || strings.Contains(got, secret) {
		t.Errorf("the remote has %q", secret)
	}
	if got := gitOut(t, w, w.Repo(world.Workbench), "status", "--porcelain", "-uall"); !strings.Contains(got, secret) {
		t.Errorf("the file that was left out is not a change any more: %q", got)
	}
}

// TestSyncLeaveOutNamesOneFile: a path is from the current folder, a link of the repo is itself the
// file, and a rename that would be cut in half is said.
func TestSyncLeaveOutNamesOneFile(t *testing.T) {
	w := newWorld(t, "synced")
	repo := w.Repo(world.Workbench)
	for _, path := range []string{"x", "bash/x", "bash/.tgt"} {
		writeText(t, filepath.Join(repo, path), "x\n", 0o644)
	}
	if err := os.Symlink(".tgt", filepath.Join(repo, "bash/.lnk")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("dotfiles/bash/.lnk", filepath.Join(w.Home(world.Workbench), ".lnk")); err != nil {
		t.Fatal(err)
	}
	left := func(path string) []string {
		t.Helper()
		var o syncOut
		if code, _, _ := jsonRun(t, w, &o, "sync", "--dry-run", "--json", "--leave-out", path); code != 0 {
			t.Errorf("%s: exit %d, %q", path, code, o.Error)
		}
		var out []string
		for _, f := range o.Files {
			if f.LeftOut {
				out = append(out, f.Path)
			}
		}
		return out
	}
	t.Chdir(filepath.Join(repo, "bash"))
	for path, want := range map[string]string{"x": "bash/x", "../x": "x", repo + "/bash/.lnk": "bash/.lnk", "~/.lnk": "bash/.lnk"} {
		if got := left(path); !slices.Equal(got, []string{want}) {
			t.Errorf("%s left out %q, want %s", path, got, want)
		}
	}
	if code, _, _ := runIn(t, w, "", "sync", "--dry-run", "--leave-out", "bash/x"); code != 2 {
		t.Errorf("a path from the root of the repo, inside the repo: exit %d", code)
	}
	old := filepath.Join(w.Home(world.Workbench), "old")
	if err := os.MkdirAll(filepath.Join(old, "bash"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(old, "bash/x"), "mine\n", 0o644)
	t.Chdir(old)
	for _, path := range []string{"bash/x", "."} {
		if code, _, _ := runIn(t, w, "", "sync", "--dry-run", "--leave-out", path); code != 2 {
			t.Errorf("%s, a file outside the repo: exit %d", path, code)
		}
	}
	if got := left("bash/.tgt"); !slices.Equal(got, []string{"bash/.tgt"}) {
		t.Errorf("a path from the root of the repo, outside it: %q", got)
	}
	t.Chdir(filepath.Join(repo, "bash"))
	gitIn(t, w, world.Workbench, "mv", "bash/.bashrc", "bash/.renamed")
	if _, _, errOut := runIn(t, w, "", "sync", "--dry-run", "--leave-out", ".renamed"); !strings.Contains(errOut, "bash/.bashrc would be removed from the repo while bash/.renamed stays here") {
		t.Errorf("half a rename: err %q", errOut)
	}
}
