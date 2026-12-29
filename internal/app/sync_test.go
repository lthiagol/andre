package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/git"
	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/machine"
)

func gitOn(t *testing.T, a App, dir string, args ...string) string {
	t.Helper()
	cmd := []string{"-c", "user.name=Other", "-c", "user.email=other@example.com", "-C", dir}
	out, err := gitCommand(a, append(cmd, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func gitCommand(a App, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Env = a.Git.Env
	return cmd
}

func lookSync(t *testing.T, a App, s *Snapshot) *SyncLook {
	t.Helper()
	l, err := a.LookSync(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func syncWorld(t *testing.T, scenario string) (world.World, App, string) {
	t.Helper()
	w := newWorld(t, scenario)
	return w, appOn(t, w, world.Workbench), w.Repo(world.Workbench)
}

func TestLookSync(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(dir, "README.md"), "hi\n")
	gitOn(t, a, dir, "add", "README.md")
	gitOn(t, a, dir, "commit", "-q", "-m", "waits")
	write(t, filepath.Join(dir, "nvim/.config/nvim/init.lua"), "one\n")
	write(t, filepath.Join(dir, "bash/.env"), "API_TOKEN=fake-for-tests-only\n")
	// Stow's ignore list skips it, git does not.
	write(t, filepath.Join(dir, "bash/.npmrc~"), "_authToken=fake-for-tests-only\n")
	remove(t, filepath.Join(dir, "tmux/.tmux.conf"))
	gitOn(t, a, filepath.Dir(dir), "init", "-q", filepath.Join(dir, "vim/plug"))
	gitOn(t, a, filepath.Join(dir, "vim/plug"), "commit", "-q", "--allow-empty", "-m", "x")
	if err := os.Symlink("/nowhere/.netrc", filepath.Join(dir, "bash/.netrc")); err != nil {
		t.Fatal(err)
	}
	before := gitOn(t, a, dir, "status", "--porcelain")

	l := lookSync(t, a, load(t, a))
	var got []string
	for _, f := range l.Files {
		what := f.Code + " " + f.Path + " " + f.Package + " " + f.Secret
		if f.Pointer {
			what += "nested"
		}
		got = append(got, strings.TrimSpace(what))
	}
	want := []string{
		"? bash/.env bash an .env file",
		"? bash/.netrc bash",
		"? bash/.npmrc~ bash not checked: stow's built-in ignore list leaves it out",
		"M nvim/.config/nvim/init.lua nvim",
		"D tmux/.tmux.conf tmux",
		"A vim/plug vim nested",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if l.Blocked != "" || l.NoRemote || len(l.Push) != 1 || l.Push[0].Subject != "waits" || len(l.Pull) != 0 {
		t.Errorf("blocked %q, no remote %v, push %v, pull %v", l.Blocked, l.NoRemote, l.Push, l.Pull)
	}
	if got := l.Message("mac", append(l.Pointers(), "bash/.env", "bash/.netrc", "bash/.npmrc~")); got != "nvim, tmux: update from mac" {
		t.Errorf("the message is %q", got)
	}
	if after := gitOn(t, a, dir, "status", "--porcelain"); after != before {
		t.Errorf("looking changed the repo:\n%s\nwas\n%s", after, before)
	}
}

// TestSyncIDIsOfTheLook: the id is the same for the same look and message, and changes with each part of it.
func TestSyncIDIsOfTheLook(t *testing.T) {
	base := func() *SyncLook {
		return &SyncLook{
			Git:     git.Status{Branch: "main", Upstream: "origin/main", Remote: "/r"},
			Files:   []SyncFile{{Stat: git.Stat{Path: "bash/.bashrc", Code: "M", Added: 1, Size: 9, Hash: "aa", Mode: "100644"}, Package: "bash"}},
			Push:    []git.Commit{{Hash: "c1", Subject: "one"}},
			Pull:    []git.Commit{{Hash: "c2", Subject: "two"}},
			Earlier: []EarlierSecret{{Commit: git.Commit{Hash: "c1"}, Path: "bash/k", Secret: "a key"}},
			base:    "b1",
		}
	}
	id := base().ID("msg", nil)
	if len(id) != 16 || strings.Trim(id, "0123456789abcdef") != "" || base().ID("msg", nil) != id {
		t.Fatalf("id %q is not 16 hex digits, or the same look gives another", id)
	}
	for name, change := range map[string]func(l *SyncLook){
		"message":    nil,
		"branch":     func(l *SyncLook) { l.Git.Branch = "other" },
		"upstream":   func(l *SyncLook) { l.Git.Upstream = "fork/main" },
		"remote":     func(l *SyncLook) { l.base = "b2" },
		"no remote":  func(l *SyncLook) { l.NoRemote = true },
		"blocked":    func(l *SyncLook) { l.Blocked = "busy" },
		"content":    func(l *SyncLook) { l.Files[0].Hash = "bb" },
		"file mode":  func(l *SyncLook) { l.Files[0].Mode = "100755" },
		"secret":     func(l *SyncLook) { l.Files[0].Secret = "a token" },
		"pointer":    func(l *SyncLook) { l.Files[0].Pointer = true },
		"push":       func(l *SyncLook) { l.Push = append(l.Push, git.Commit{Hash: "c3", Subject: "three"}) },
		"pull":       func(l *SyncLook) { l.Pull[0].Subject = "2" },
		"earlier":    func(l *SyncLook) { l.Earlier[0].Path = "bash/other" },
		"no earlier": func(l *SyncLook) { l.Earlier = nil },
	} {
		l, msg := base(), "msg"
		if change == nil {
			msg = "other"
		} else {
			change(l)
		}
		if got := l.ID(msg, nil); got == id {
			t.Errorf("%s: the id is still %s", name, got)
		}
	}
}

// TestSyncRefusesWhatChangedSinceTheLook: after a look, each change of where the sync starts or goes
// gives another id, and Sync refuses with the look, changing nothing.
func TestSyncRefusesWhatChangedSinceTheLook(t *testing.T) {
	type change struct {
		before, after func(t *testing.T, w world.World, a App, dir string) // before the look, and after it
	}
	for name, c := range map[string]change{
		"remote of the upstream": {
			before: func(t *testing.T, w world.World, a App, dir string) {
				gitOn(t, a, dir, "remote", "add", "fork", w.Remote())
				gitOn(t, a, dir, "fetch", "-q", "fork")
				gitOn(t, a, dir, "branch", "-q", "--set-upstream-to=fork/main", "main")
			},
			after: func(t *testing.T, w world.World, a App, dir string) {
				gitOn(t, a, dir, "remote", "set-url", "fork", w.Remote()+"-moved")
			},
		},
		"push url": {after: func(t *testing.T, w world.World, a App, dir string) {
			gitOn(t, a, dir, "remote", "set-url", "--push", "origin", w.Remote()+"-moved")
		}},
		"insteadOf": {after: func(t *testing.T, w world.World, a App, dir string) {
			gitOn(t, a, dir, "config", "url.file:///elsewhere/.insteadOf", w.Remote())
		}},
		"reset to the remote, which is ahead": {after: func(t *testing.T, w world.World, a App, dir string) {
			write(t, filepath.Join(w.Repo(world.Server), "theirs.txt"), "x\n")
			serverPushes(t, w, a, "theirs")
			gitOn(t, a, dir, "fetch", "-q")
			gitOn(t, a, dir, "reset", "-q", "--mixed", "origin/main")
		}},
		"local commit without a remote": {
			before: func(t *testing.T, w world.World, a App, dir string) { gitOn(t, a, dir, "remote", "remove", "origin") },
			after: func(t *testing.T, w world.World, a App, dir string) {
				write(t, filepath.Join(dir, "README.md"), "hi\n")
				gitOn(t, a, dir, "add", "README.md")
				gitOn(t, a, dir, "commit", "-q", "-m", "local")
			},
		},
		"another branch at the same commit": {after: func(t *testing.T, w world.World, a App, dir string) {
			gitOn(t, a, dir, "switch", "-q", "-c", "surprise")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w, a, dir := syncWorld(t, "synced")
			if c.before != nil {
				c.before(t, w, a, dir)
			}
			write(t, filepath.Join(dir, "bash/.bashrc"), "aaa\n")
			s := load(t, a)
			l := lookSync(t, a, s)
			id := l.ID("m", nil)
			c.after(t, w, a, dir)
			if got := lookSync(t, a, load(t, a)).ID("m", nil); got == id {
				t.Errorf("the id is still %s", got)
			}
			head, remote := gitOn(t, a, dir, "rev-parse", "HEAD"), gitOn(t, a, w.Remote(), "rev-parse", "main")
			_, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"})
			if !errors.Is(err, git.ErrChangedSince) || gitOn(t, a, dir, "rev-parse", "HEAD") != head || gitOn(t, a, w.Remote(), "rev-parse", "main") != remote {
				t.Errorf("err %v, or the sync changed the repo", err)
			}
		})
	}
}

// TestSyncFetchKeepsTheLook: a fetch that brings nothing keeps the id, and the sync still goes ahead.
func TestSyncFetchKeepsTheLook(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(dir, "bash/.bashrc"), "aaa\n")
	s := load(t, a)
	l := lookSync(t, a, s)
	id := l.ID("m", nil)
	gitOn(t, a, dir, "fetch", "-q")
	if got := lookSync(t, a, s).ID("m", nil); got != id {
		t.Errorf("a fetch that brings nothing gives %s, want %s", got, id)
	}
	if rep, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"}); err != nil || rep.Committed == "" {
		t.Errorf("%+v, %v", rep, err)
	}
}

// TestSyncBlockedByAnotherName: a branch that follows a branch with another name is blocked in the look, so
// a dry run gives no id.
func TestSyncBlockedByAnotherName(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	gitOn(t, a, dir, "switch", "-q", "-c", "topic", "--track", "origin/main")
	write(t, filepath.Join(dir, "bash/.bashrc"), "aaa\n")
	s := load(t, a)
	l := lookSync(t, a, s)
	if !strings.Contains(l.Blocked, "follows origin/main, a branch with another name") {
		t.Errorf("blocked %q", l.Blocked)
	}
	if _, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"}); err == nil {
		t.Error("it synced")
	}
}

func TestSyncNeedsTheYesForSecrets(t *testing.T) {
	w, a, dir := syncWorld(t, "secret")
	s := load(t, a)
	l, head := lookSync(t, a, s), gitOn(t, a, dir, "rev-parse", "HEAD")
	_, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"})
	if !errors.Is(err, importer.ErrSecret) || !strings.Contains(err.Error(), "ssh/.ssh/id_demo (an SSH key by its name)") || strings.Contains(err.Error(), "fake") {
		t.Errorf("the error is %v", err)
	}
	if now := gitOn(t, a, dir, "rev-parse", "HEAD"); now != head {
		t.Error("it committed")
	}
	// Left out, the file needs no yes and stays uncommitted.
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s = load(t, a)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m", Skip: []string{"ssh/.ssh/id_demo"}})
	if err != nil || rep.Files != 1 || rep.Pushed != 1 {
		t.Fatalf("%+v, %v", rep, err)
	}
	if got := gitOn(t, a, w.Remote(), "show", "--name-only", "--format=%s", "main"); got != "m\n\nbash/.bashrc" {
		t.Errorf("the remote got %q", got)
	}
	s = load(t, a)
	rep, err = a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "key", SecretsOK: true})
	if err != nil || rep.Done() != "Committed 1 file, pushed 1 commit." {
		t.Errorf("%q, %v", rep.Done(), err)
	}
}

func TestSyncOnlyWhatWasShown(t *testing.T) {
	const file = "bash/.bashrc"
	for name, change := range map[string]func(t *testing.T, dir string){
		// The same number of lines and bytes: only the content says it.
		"other content": func(t *testing.T, dir string) { write(t, filepath.Join(dir, file), "bbb\n") },
		"another mode": func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, file), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"gone": func(t *testing.T, dir string) { remove(t, filepath.Join(dir, file)) },
	} {
		t.Run(name, func(t *testing.T) {
			_, a, dir := syncWorld(t, "synced")
			write(t, filepath.Join(dir, file), "aaa\n")
			s := load(t, a)
			l, head := lookSync(t, a, s), gitOn(t, a, dir, "rev-parse", "HEAD")
			change(t, dir)
			rep, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"})
			if !errors.Is(err, git.ErrChangedSince) || gitOn(t, a, dir, "rev-parse", "HEAD") != head {
				t.Errorf("%+v, %v", rep, err)
			}
		})
	}
	_, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(dir, file), "aaa\n")
	s := load(t, a)
	l := lookSync(t, a, s)
	for _, c := range []struct {
		r    SyncRequest
		want string
	}{
		{SyncRequest{Look: l, Message: "m", Skip: []string{"bash/.bashr"}}, "cannot be left out"},
		{SyncRequest{Look: l, Message: " "}, "needs a message"},
		{SyncRequest{}, "look at the changes first"},
	} {
		if _, err := a.Sync(context.Background(), s, c.r); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v, want %q", err, c.want)
		}
	}
	// A file that comes after the look is not sent.
	write(t, filepath.Join(dir, "bash/.env"), "x\n")
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"})
	if err != nil || rep.Files != 1 || gitOn(t, a, dir, "show", "--name-only", "--format=", "HEAD") != file {
		t.Errorf("%+v, %v", rep, err)
	}
	remove(t, filepath.Join(dir, "bash/.env"))
	write(t, filepath.Join(dir, file), "bbb\n")
	s = load(t, a)
	l = lookSync(t, a, s)
	// A file that is left out may change, and leaving out all commits nothing.
	write(t, filepath.Join(dir, file), "ccc\n")
	rep, err = a.Sync(context.Background(), s, SyncRequest{Look: l, Skip: []string{file}})
	if err != nil || rep.Committed != "" || rep.Done() != "Nothing to send or fetch: the remote has the same." {
		t.Errorf("%+v, %v", rep, err)
	}
	if got := gitOn(t, a, dir, "status", "--porcelain"); got != "M "+file {
		t.Errorf("status %q", got)
	}
}

func TestSyncSaysWhenThePullNeedsLinks(t *testing.T) {
	for _, c := range []struct {
		file   string
		relink bool
	}{{"nvim/.config/nvim/new.lua", true}, {"README.md", false}, {"tmux/new.conf", false}} {
		t.Run(c.file, func(t *testing.T) {
			w, a, _ := syncWorld(t, "conflict") // out of sync before: that alone is no reason
			other := w.Repo(world.Server)
			write(t, filepath.Join(other, c.file), "x\n")
			gitOn(t, a, other, "add", "-A")
			gitOn(t, a, other, "commit", "-q", "-m", "from the server")
			gitOn(t, a, other, "push", "-q")
			s := load(t, a)
			var steps []SyncStep
			rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), OnStep: func(n SyncStep) { steps = append(steps, n) }})
			if err != nil || rep.Relink != c.relink || rep.Done() != "Pulled 1 commit." || rep.Snapshot == nil {
				t.Errorf("%+v, %v", rep, err)
			}
			if want := []SyncStep{SyncPull, SyncCheck}; !reflect.DeepEqual(steps, want) {
				t.Errorf("steps %v, want %v", steps, want)
			}
		})
	}
}

func TestSyncConflict(t *testing.T) {
	w, a, dir := syncWorld(t, "git-conflict")
	remote := gitOn(t, a, w.Remote(), "rev-parse", "main")
	s := load(t, a)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "mine"})
	if err == nil {
		t.Fatal("no error")
	}
	want := []string{"cd ~/dotfiles", "git pull --rebase origin main", "git add tmux/.tmux.conf", "git rebase --continue"}
	if !reflect.DeepEqual(rep.Resolve, want) {
		t.Errorf("commands %q", rep.Resolve)
	}
	text := strings.Join(rep.Explain(err), "\n")
	for _, part := range append(want, "Nothing was pushed", "Your commit "+gitOn(t, a, dir, "rev-parse", "HEAD")[:7]+" is safe here") {
		if !strings.Contains(text, part) {
			t.Errorf("it does not say %q:\n%s", part, text)
		}
	}
	if got := gitOn(t, a, w.Remote(), "rev-parse", "main"); got != remote {
		t.Error("something was pushed")
	}
}

func TestSyncKeepsWhatWasTakenBack(t *testing.T) {
	w, a, dir := syncWorld(t, "synced")
	other := w.Repo(world.Server)
	write(t, filepath.Join(other, "bash/oops"), "x\n")
	gitOn(t, a, other, "add", "-A")
	gitOn(t, a, other, "commit", "-q", "-m", "oops")
	gitOn(t, a, other, "push", "-q")
	s := load(t, a)
	if _, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s)}); err != nil {
		t.Fatal(err)
	}
	gitOn(t, a, other, "reset", "-q", "--hard", "HEAD~1")
	gitOn(t, a, other, "push", "-q", "--force")
	remote := gitOn(t, a, w.Remote(), "rev-parse", "main")
	s = load(t, a)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s)})
	text := strings.Join(rep.Explain(err), "\n")
	for _, part := range []string{"Nothing was pushed", "  " + gitOn(t, a, dir, "rev-parse", "HEAD")[:7] + " oops", "git pull --rebase"} {
		if !strings.Contains(text, part) {
			t.Errorf("it does not say %q:\n%s", part, text)
		}
	}
	if gitOn(t, a, w.Remote(), "rev-parse", "main") != remote {
		t.Error("the commit is back on the remote")
	}
}

func TestSyncWithoutARemote(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	gitOn(t, a, dir, "remote", "remove", "origin")
	write(t, filepath.Join(dir, "bash/.bashrc"), "new\n")
	s := load(t, a)
	l := lookSync(t, a, s)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"})
	if err != nil || !l.NoRemote || rep.Done() != "Committed 1 file. There is no remote, so nothing was pushed." {
		t.Errorf("no remote %v, %q, %v", l.NoRemote, rep.Done(), err)
	}
}

func TestSyncBlocked(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	gitOn(t, a, dir, "switch", "-q", "--detach")
	s := load(t, a)
	l := lookSync(t, a, s)
	if !strings.Contains(l.Blocked, "git switch") || l.Blocked != s.SyncBlocked() {
		t.Errorf("blocked: %q and %q", l.Blocked, s.SyncBlocked())
	}
	remove(t, filepath.Join(dir, ".git"))
	s = load(t, a)
	if l := lookSync(t, a, s); !strings.Contains(l.Blocked, "not a git repo") {
		t.Errorf("blocked: %q", l.Blocked)
	}
	if _, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s)}); err == nil {
		t.Error("it synced")
	}
}

func TestDoneNamesMovedSubmodules(t *testing.T) {
	rep := SyncReport{SyncResult: git.SyncResult{Pulled: 1, Submodules: []string{"vim/plug"}}}
	if got := rep.Done(); !strings.HasSuffix(got, "The pull moved vim/plug: run git submodule update --init in the repo.") {
		t.Errorf("got %q", got)
	}
}

func TestExplainACancel(t *testing.T) {
	for _, c := range []struct {
		rep  SyncReport
		want string
	}{
		{SyncReport{}, "Stopped. Nothing was pushed. Nothing was committed: your changes are still in the files."},
		{SyncReport{Last: SyncPush, began: true}, "Stopped during the push: it may have arrived. The next sync finds out. Your files and commits are as they were."},
	} {
		if got := strings.Join(c.rep.Explain(context.Canceled), " "); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	c := SyncReport{Last: SyncPull, began: true}
	c.Committed = "0123456789"
	if got := strings.Join(c.Explain(context.Canceled), " "); got != "Stopped. Nothing was pushed. Your commit 0123456 is safe here." {
		t.Errorf("got %q", got)
	}
}

// TestExplainAConflictSaysFilesOnce: a sync that committed says the commit and the files; one that
// did not, says the files and commits once.
func TestExplainAConflictSaysFilesOnce(t *testing.T) {
	conflict := git.ConflictError{Files: []string{"a"}}
	for _, c := range []struct {
		rep  SyncReport
		want string
	}{
		{SyncReport{SyncResult: git.SyncResult{Committed: "0123456789"}, began: true, Last: SyncPush}, "Your commit 0123456 is safe here. Your files are as they were."},
		{SyncReport{began: true, Last: SyncPull}, "Your files and commits are as they were."},
		// An earlier pull changed the files, so they are not as they were.
		{SyncReport{SyncResult: git.SyncResult{Pulled: 1}, began: true, Last: SyncPull}, "The pull is done (1 commit). Your commits are safe here."},
		{SyncReport{SyncResult: git.SyncResult{Pulled: 1, Committed: "0123456789"}, began: true, Last: SyncPush}, "The pull is done (1 commit). Your commit 0123456 is safe here."},
	} {
		got := strings.Join(c.rep.Explain(conflict), " ")
		if !strings.Contains(got, c.want) || strings.Count(got, "Your files") != strings.Count(c.want, "Your files") {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func TestShellWord(t *testing.T) {
	for in, want := range map[string]string{"~/dotfiles": "~/dotfiles", "a b": "'a b'", "it's": `'it'\''s'`, "é/.x": "é/.x", "$(x)": "'$(x)'"} {
		if got := shellWord(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// commitAll commits everything by hand, as a user would.
func commitAll(t *testing.T, a App, dir, subject string) {
	t.Helper()
	gitOn(t, a, dir, "add", "-A")
	gitOn(t, a, dir, "commit", "-q", "-m", subject)
}

func serverPushes(t *testing.T, w world.World, a App, subject string) {
	t.Helper()
	commitAll(t, a, w.Repo(world.Server), subject)
	gitOn(t, a, w.Repo(world.Server), "push", "-q")
}

// refusePush makes the remote turn every push down.
func refusePush(t *testing.T, w world.World) {
	t.Helper()
	hook := filepath.Join(w.Remote(), "hooks/pre-receive")
	write(t, hook, "#!/bin/sh\necho no\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
}

const testKey = "-----BEGIN OPENSSH " + "PRIVATE KEY-----\nfake\n"

func TestLookSyncSearchesWholeFiles(t *testing.T) {
	_, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(dir, "bash/big.txt"), strings.Repeat("x\n", 150_000)+testKey)
	write(t, filepath.Join(dir, "bash/bin.dat"), "\x00\x01\x02"+testKey)
	write(t, filepath.Join(dir, "bash/huge"), "")
	if err := os.Truncate(filepath.Join(dir, "bash/huge"), 32<<20+1); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".gitmodules"), "[submodule \"x\"]\n\turl = https://me:"+"hunter2hunter2@example.com/x\n")
	got := map[string]string{}
	for _, f := range lookSync(t, a, load(t, a)).Files {
		got[f.Path] = f.Secret
	}
	want := map[string]string{
		".gitmodules":  "line 2: a password in an address",
		"bash/big.txt": "line 150001: a private key",
		"bash/bin.dat": "a private key",
		"bash/huge":    "too large to check: only files up to 32 MB are",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// TestSyncChecksEarlierCommits: a push sends every commit, also one that a later one takes back.
func TestSyncChecksEarlierCommits(t *testing.T) {
	w, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(dir, "bash/notes"), "x\n"+testKey)
	commitAll(t, a, dir, "wip")
	hash := gitOn(t, a, dir, "rev-parse", "HEAD")
	remove(t, filepath.Join(dir, "bash/notes"))
	commitAll(t, a, dir, "oops")
	remote := gitOn(t, a, w.Remote(), "rev-parse", "main")
	s := load(t, a)
	l := lookSync(t, a, s)
	if len(l.Earlier) != 1 || l.Earlier[0].Where() != "in an earlier commit "+hash[:7]+": bash/notes" || l.Earlier[0].Secret != "line 2: a private key" {
		t.Fatalf("earlier: %+v", l.Earlier)
	}
	_, err := a.Sync(context.Background(), s, SyncRequest{Look: l})
	if !errors.Is(err, importer.ErrSecret) || !strings.Contains(err.Error(), hash[:7]+": bash/notes (line 2: a private key)") {
		t.Errorf("the error is %v", err)
	}
	// The yes is not for a commit that came after the look.
	write(t, filepath.Join(dir, "bash/late"), testKey)
	commitAll(t, a, dir, "late")
	_, err = a.Sync(context.Background(), s, SyncRequest{Look: l, SecretsOK: true})
	if !errors.Is(err, git.ErrChangedSince) || !strings.Contains(err.Error(), "late") {
		t.Errorf("the error is %v", err)
	}
	if got := gitOn(t, a, w.Remote(), "rev-parse", "main"); got != remote {
		t.Fatal("something was pushed")
	}
	now := lookSync(t, a, s)
	if l.SameToSend(now) || !l.SameFiles(now) {
		t.Error("the looks have other commits, and the same files")
	}
	if rep, err := a.Sync(context.Background(), s, SyncRequest{Look: now, SecretsOK: true}); err != nil || rep.Pushed != 3 {
		t.Errorf("%+v, %v", rep, err)
	}
}

func TestSyncTellsOfThePullWhenThePushFails(t *testing.T) {
	w, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(w.Repo(world.Server), "nvim/.config/nvim/new.lua"), "x\n")
	serverPushes(t, w, a, "new")
	refusePush(t, w)
	write(t, filepath.Join(dir, "bash/.bashrc"), "mine\n")
	s := load(t, a)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m"})
	if err == nil || !rep.Relink || rep.Snapshot == nil || rep.Snapshot.InSync {
		t.Fatalf("%+v, %v", rep, err)
	}
	want := "The pull is done (1 commit). Your commit " + gitOn(t, a, dir, "rev-parse", "HEAD")[:7] + " is safe here."
	if lines := rep.Explain(err); lines[len(lines)-1] != want {
		t.Errorf("got %q, want %q at the end", lines, want)
	}
}

func TestSyncPullsABrokenRepo(t *testing.T) {
	const fix = "or fetch a repair once the remote has one:\n  git -C ~/dotfiles pull --rebase"
	for _, pushFails := range []bool{false, true} {
		w, a, dir := syncWorld(t, "synced")
		write(t, filepath.Join(w.Repo(world.Server), "andre.yml"), "profiles: [\n")
		serverPushes(t, w, a, "broken")
		if pushFails {
			refusePush(t, w)
			write(t, filepath.Join(dir, "bash/.bashrc"), "mine\n")
		}
		s := load(t, a)
		rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Message: "m"})
		if err == nil || rep.Unread == nil || rep.Snapshot != nil {
			t.Fatalf("%+v, %v", rep, err)
		}
		text := strings.Join(rep.Explain(err), "\n")
		done := "Pulled 1 commit."
		if pushFails {
			done = "The pull is done (1 commit)."
		}
		if strings.Count(text, fix) != 1 || !strings.Contains(text, done) {
			t.Errorf("push fails %v: it does not say %q and %q once:\n%s", pushFails, done, fix, text)
		}
	}
}

// TestSyncOfAGonePackageIsNotAnError: a profile that lists a package the pull removed does not fail the sync.
func TestSyncOfAGonePackageIsNotAnError(t *testing.T) {
	w, a, _ := syncWorld(t, "synced")
	remove(t, filepath.Join(w.Repo(world.Server), "starship"))
	serverPushes(t, w, a, "no starship")
	s := load(t, a)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s)})
	if err != nil || rep.Done() != "Pulled 1 commit." || rep.Relink || rep.LinksErr != nil {
		t.Errorf("%+v, %v", rep, err)
	}
}

// TestSyncFindsTheLinksOfAPackageThatIsGone: the world made the links, as stow would, so andre
// has never written down their folder.
func TestSyncFindsTheLinksOfAPackageThatIsGone(t *testing.T) {
	w, a, _ := syncWorld(t, "synced")
	remove(t, filepath.Join(w.Repo(world.Server), "btop"))
	serverPushes(t, w, a, "no btop")
	s := load(t, a)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s)})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(w.Home(world.Workbench), ".config/btop/btop.conf")
	for name, s := range map[string]*Snapshot{"after the sync": rep.Snapshot, "later": load(t, a)} {
		if len(s.Stale) != 1 || s.Stale[0].Path != want || s.InSync {
			t.Errorf("%s: stale %v, in sync %v", name, s.Stale, s.InSync)
		}
	}
}

func TestSyncDuringAnotherAction(t *testing.T) {
	w, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(dir, "bash/.bashrc"), "mine\n")
	write(t, filepath.Join(w.Repo(world.Server), "README.md"), "x\n")
	serverPushes(t, w, a, "new")
	s := load(t, a)
	l := lookSync(t, a, s)
	unlock, err := a.lock("")
	if err != nil {
		t.Fatal(err)
	}
	state := func() string {
		_, err := os.Lstat(filepath.Join(a.Paths.State, "folders"))
		return strings.Join([]string{gitOn(t, a, dir, "rev-parse", "HEAD", "origin/main"), gitOn(t, a, dir, "status", "--porcelain"),
			gitOn(t, a, w.Remote(), "rev-parse", "main"), fmt.Sprint(err)}, "\n")
	}
	before, steps := state(), 0
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m", OnStep: func(SyncStep) { steps++ }})
	if !errors.Is(err, link.ErrLocked) || rep.Committed != "" || steps != 0 {
		t.Errorf("%+v, %d steps, %v", rep, steps, err)
	}
	if after := state(); after != before {
		t.Errorf("it changed something:\n%s\nwas\n%s", after, before)
	}
	unlock()
	if rep, err := a.Sync(context.Background(), s, SyncRequest{Look: l, Message: "m"}); err != nil || rep.Pulled != 1 || rep.Pushed != 1 {
		t.Errorf("after the other one: %+v, %v", rep, err)
	}
	// It lets go of the lock.
	if unlock, err = a.lock(""); err != nil {
		t.Fatal(err)
	}
	unlock()
}

// TestSyncBacksUpWhatAKilledSyncLeft: the journal says that a pull was underway, and the file is
// only the start of its version.
func TestSyncBacksUpWhatAKilledSyncLeft(t *testing.T) {
	const file = "bash/.bashrc"
	w, a, dir := syncWorld(t, "synced")
	write(t, filepath.Join(w.Repo(world.Server), file), "a\nb\nc\n")
	serverPushes(t, w, a, "new")
	gitOn(t, a, dir, "fetch", "-q")
	write(t, filepath.Join(dir, ".git/andre-sync"), fmt.Sprintf(`{"Old":%q,"New":%q,"Branch":"refs/heads/main","Behind":1}`,
		gitOn(t, a, dir, "rev-parse", "HEAD"), gitOn(t, a, dir, "rev-parse", "origin/main")))
	write(t, filepath.Join(dir, file), "a\n")
	// The folder of an earlier run in the same second.
	taken := filepath.Join(a.Paths.State, "backup", a.now().Format("2006-01-02T15-04-05"))
	write(t, filepath.Join(taken, "x"), "earlier\n")

	s := load(t, a)
	rep, err := a.Sync(context.Background(), s, SyncRequest{Look: lookSync(t, a, s), Skip: []string{file}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(taken+"-2", file))
	if err != nil || string(data) != "a\n" {
		t.Errorf("the backup has %q, %v", data, err)
	}
	where := a.Paths.Short(taken + "-2")
	if got, want := rep.Done(), "what was in "+file+" then is in the backup "+where+"."; !strings.HasSuffix(got, want) {
		t.Errorf("got %q, want %q at the end", got, want)
	}
	if got := strings.Join(rep.Explain(git.ConflictError{Files: []string{"x"}}), "\n"); strings.Count(got, where) != 1 {
		t.Errorf("an error does not name the backup once:\n%s", got)
	}
}

func TestSyncExplainsWhatToDoFirst(t *testing.T) {
	open := []string{"git/.gitconfig"}
	const first = "These files are not committed. Commit them first, or put them aside with git stash:\n  git/.gitconfig\n"
	conflict := SyncReport{Resolve: []string{"cd x", "git pull"}}
	for _, c := range []struct {
		rep   SyncReport
		err   error
		parts []string // in this order
	}{
		{conflict, git.ConflictError{Files: []string{"a"}, Open: open}, []string{first, "  git pull"}},
		{SyncReport{}, git.RemovedError{Drop: "git drop", Keep: "git keep", Open: open}, []string{first, "  git drop", "  git keep"}},
		{SyncReport{}, git.BranchGoneError{Branch: "main", Remote: "origin", Again: "git again", Follow: "git follow"},
			[]string{"Nothing was pushed: the branch main is gone from origin.", "If it was renamed", "\n  git follow\n", "To make it again", "\n  git again\n", "Then sync again."}},
	} {
		text := strings.Join(c.rep.Explain(fmt.Errorf("sync x: %w", c.err)), "\n")
		at := 0
		for _, part := range c.parts {
			i := strings.Index(text[at:], part)
			if i < 0 {
				t.Errorf("%T: no %q after byte %d:\n%s", c.err, part, at, text)
				break
			}
			at += i
		}
	}
	if text := strings.Join(conflict.Explain(git.ConflictError{}), "\n"); strings.Contains(text, "stash") {
		t.Errorf("nothing is open:\n%s", text)
	}
}

// TestRememberLinks: a git pull by hand takes a package away that stow linked.
func TestRememberLinks(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	s := load(t, a)
	if len(link.Remembered(a.Paths.State)) != 0 {
		t.Fatal("andre knows the links before it saw them")
	}
	a.RememberLinks(s)
	if err := os.RemoveAll(filepath.Join(w.Repo(world.Workbench), "btop")); err != nil {
		t.Fatal(err)
	}
	setConfig(t, a, func(c *machine.Config) { c.Extras = nil })
	if s := load(t, a); len(s.Stale) != 1 || s.InSync {
		t.Errorf("stale %v, in sync %v", s.Stale, s.InSync)
	}
	a.RememberLinks(nil)
	a.RememberLinks(&Snapshot{})
}

// TestEarlierCommitsAreReadOnce: git gives the content only the first time.
func TestEarlierCommitsAreReadOnce(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	repo := w.Repo(world.Workbench)
	write(t, filepath.Join(repo, "bash/once"), "api_key = onceonceonceonce\n")
	for _, args := range [][]string{{"add", "bash/once"}, {"commit", "-q", "-m", "once"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = repo, a.Git.Env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	look := func() []EarlierSecret {
		t.Helper()
		l, err := a.LookSync(context.Background(), load(t, a))
		if err != nil {
			t.Fatal(err)
		}
		return l.Earlier
	}
	first := look()
	reads := 0
	versionSecrets.Range(func(k, _ any) bool {
		if k.(versionKey).path == "bash/once" {
			versionSecrets.Store(k, "from memory")
			reads++
		}
		return true
	})
	if again := look(); reads != 1 || len(first) != 1 || len(again) != 1 || again[0].Secret != "from memory" {
		t.Errorf("first %v, again %v", first, again)
	}
}
