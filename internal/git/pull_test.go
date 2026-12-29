package git

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"andre/e2e/world"
)

const initLua = "nvim/.config/nvim/init.lua"

// ownTemp gives the test a temp folder of its own and checks in the end that it is empty.
func ownTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Cleanup(func() {
		left, err := os.ReadDir(dir)
		if err != nil || len(left) > 0 {
			t.Errorf("left in the temp folder: %v, %v", left, err)
		}
	})
	return dir
}

// wrapped is a machine whose git is a script: body sees the arguments, and real runs the real git.
func wrapped(t *testing.T, w world.World, body string) Git {
	t.Helper()
	bin := t.TempDir()
	script(t, filepath.Join(bin, "git"), "PATH=\"${PATH#*:}\"\nreal() { command git \"$@\"; }\n"+body+"\nexec git \"$@\"\n")
	return Git{Env: w.Env(world.Workbench, bin)}
}

// duringTheReplay is a git that runs body, a part of a script, before it replays commits.
func duringTheReplay(t *testing.T, w world.World, body string) Git {
	t.Helper()
	return wrapped(t, w, `case "$*" in *" rebase "*) `+body+`;; esac`)
}

func remoteLog(t *testing.T, w world.World) string {
	t.Helper()
	return out(t, w, w.Remote(), "log", "--format=%s", "main")
}

func wantClean(t *testing.T, w world.World, repo string) {
	t.Helper()
	same(t, "status", out(t, w, repo, "status", "--porcelain=v2", "--untracked-files=all"), "")
	same(t, "worktrees", strings.Count(out(t, w, repo, "worktree", "list"), "\n"), 0)
}

func chmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode()
}

// A program saves a file while the commits are replayed.
func TestSyncKeepsAFileSavedMeanwhile(t *testing.T) {
	// saves is a git that writes "saved" to file in the user's folder during the replay.
	saves := func(t *testing.T, w world.World, repo, file string) Git {
		return duringTheReplay(t, w, "echo saved > '"+filepath.Join(repo, file)+"'")
	}
	t.Run("that nobody else changed", func(t *testing.T) {
		ownTemp(t)
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		serverPushes(t, w, "new.txt", "n\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		res := mustSync(t, saves(t, w, repo, initLua), repo, SyncOptions{Message: "mac"})
		same(t, "result", res, SyncResult{Committed: out(t, w, repo, "rev-parse", "HEAD"), Pulled: 1, Pushed: 1, Changed: []string{"new.txt"}})
		same(t, "saved file", read(t, filepath.Join(repo, initLua)), "saved\n")
		same(t, "pulled file", read(t, filepath.Join(repo, "new.txt")), "n\n")
		same(t, "status", out(t, w, repo, "status", "--porcelain"), "M "+initLua)
		same(t, "remote", remoteLog(t, w), "mac\nserver: new.txt\ndemo dotfiles")
	})
	t.Run("that the pull changes", func(t *testing.T) {
		ownTemp(t)
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		serverPushes(t, w, initLua, "server\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		res, err := saves(t, w, repo, initLua).Sync(bg, repo, SyncOptions{Message: "mac"})
		wantError(t, err, "just changed here: "+initLua, "commits are safe", "nothing was pushed")
		same(t, "saved file", read(t, filepath.Join(repo, initLua)), "saved\n")
		same(t, "HEAD", out(t, w, repo, "log", "-1", "--format=%H %s"), res.Committed+" mac")
		same(t, "status", out(t, w, repo, "status", "--porcelain"), "M "+initLua)
		same(t, "remote", remoteLog(t, w), "server: "+initLua+"\ndemo dotfiles")
	})
	t.Run("that is ignored and in the pull", func(t *testing.T) {
		ownTemp(t)
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		serverPushes(t, w, "bash/my.key", "theirs\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		writeFile(t, filepath.Join(repo, ".git/info/exclude"), "*.key\n")
		_, err := saves(t, w, repo, "bash/my.key").Sync(bg, repo, SyncOptions{Message: "mac"})
		wantError(t, err, "not in the repo: bash/my.key")
		same(t, "saved file", read(t, filepath.Join(repo, "bash/my.key")), "saved\n")
	})
	t.Run("before a conflict", func(t *testing.T) {
		ownTemp(t)
		w := mocked(t, "git-conflict")
		repo := w.Repo(world.Workbench)
		_, err := saves(t, w, repo, initLua).Sync(bg, repo, SyncOptions{Message: "mac"})
		var conflict ConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("err = %v, want a ConflictError", err)
		}
		// Git's pull would refuse.
		same(t, "open", conflict.Open, []string{initLua})
		wantError(t, err, "not committed: "+initLua+". Commit them or put them aside with git stash first. Run git pull")
		same(t, "saved file", read(t, filepath.Join(repo, initLua)), "saved\n")
	})
}

func TestSyncWhenTheBranchMovesMeanwhile(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	serverPushes(t, w, "new.txt", "n\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	_, err := duringTheReplay(t, w, "real -C '"+repo+"' commit -q --allow-empty -m meanwhile").Sync(bg, repo, SyncOptions{Message: "mac"})
	wantError(t, err, "the branch changed", "sync again")
	same(t, "log", out(t, w, repo, "log", "--format=%s"), "meanwhile\nmac\ndemo dotfiles")
	wantClean(t, w, repo)
}

// Git does not show these edits, so nothing but the move itself can refuse them.
func TestSyncKeepsHiddenEdits(t *testing.T) {
	t.Run("in a conflict", func(t *testing.T) {
		w := mocked(t, "git-conflict")
		repo := w.Repo(world.Workbench)
		gitIn(t, w, repo, "update-index", "--assume-unchanged", "bash/.bashrc")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "private\n")
		_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "mac"})
		if !errors.As(err, new(ConflictError)) {
			t.Fatalf("err = %v, want a ConflictError", err)
		}
		same(t, "file", read(t, filepath.Join(repo, "bash/.bashrc")), "private\n")
	})
	t.Run("in a file that the pull changes", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		serverPushes(t, w, "bash/.bashrc", "# server\n")
		gitIn(t, w, repo, "update-index", "--assume-unchanged", "bash/.bashrc")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "private\n")
		_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{})
		wantError(t, err, "your edits in bash/.bashrc", "--no-assume-unchanged")
		same(t, "file", read(t, filepath.Join(repo, "bash/.bashrc")), "private\n")
	})
}

// The replay runs in another folder, where git would find other settings.
func TestReplayActsAsInTheRepo(t *testing.T) {
	ownTemp(t)
	w := mocked(t, "synced")
	repo, seen := w.Repo(world.Workbench), filepath.Join(t.TempDir(), "seen")
	inc := filepath.Join(t.TempDir(), "inc")
	writeFile(t, inc, "[user]\n\tname = On Main\n")
	gitIn(t, w, repo, "config", "includeIf.onbranch:main.path", inc)
	// A hooks folder with a file that a hook needs, a .gitattributes and a key that are in no commit.
	writeFile(t, filepath.Join(repo, ".git/info/exclude"), "hooks/\n.gitattributes\n")
	writeFile(t, filepath.Join(repo, "hooks/lib"), "seen='"+seen+"'\n")
	script(t, filepath.Join(repo, "hooks/prepare-commit-msg"), `. "$(dirname "$0")/lib"
case "$(pwd)" in *`+replayPrefix+`*) echo "$2" >> "$seen"; echo "Seen: yes" >> "$1";; esac
`)
	gitIn(t, w, repo, "config", "core.hooksPath", "hooks")
	writeFile(t, filepath.Join(repo, "bash/.gitattributes"), ".bashrc merge=union\n")
	writeFile(t, filepath.Join(repo, ".git/git-crypt/key"), "k")
	gitIn(t, w, repo, "config", "filter.crypt.smudge", `cat "$(git rev-parse --git-dir)/git-crypt/key" >/dev/null && cat`)
	gitIn(t, w, repo, "config", "filter.crypt.clean", "cat")
	gitIn(t, w, repo, "config", "filter.crypt.required", "true")
	writeFile(t, filepath.Join(repo, ".git/info/attributes"), "*.lua filter=crypt\n")

	serverPushes(t, w, "bash/.bashrc", "server\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "mac\n")
	mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "mac"})
	same(t, "committer", out(t, w, repo, "log", "-1", "--format=%cn"), "On Main")
	same(t, "merged by the union driver", read(t, filepath.Join(repo, "bash/.bashrc")), "server\nmac\n")
	same(t, "hook", read(t, seen), "message\n")
	same(t, "message", out(t, w, repo, "log", "-1", "--format=%B"), "mac\nSeen: yes")
	wantClean(t, w, repo)
}

// The replay's folder is soon gone: a hook that links the home to its repo must not see it.
func TestReplayRunsOnlyMessageHooks(t *testing.T) {
	ownTemp(t)
	w := mocked(t, "synced")
	repo, seen := w.Repo(world.Workbench), filepath.Join(t.TempDir(), "seen")
	for _, name := range []string{"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit", "prepare-commit-msg",
		"commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge", "post-rewrite", "post-index-change", "reference-transaction", "fsmonitor"} {
		script(t, filepath.Join(repo, ".git/hooks", name), `case "$(pwd)" in *`+replayPrefix+`*) echo `+name+` >> '`+seen+"';; esac\n")
	}
	gitIn(t, w, repo, "config", "core.fsmonitor", filepath.Join(repo, ".git/hooks/fsmonitor"))
	serverPushes(t, w, "new.txt", "n\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	same(t, "pulled", mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "mac"}).Pulled, 1)
	same(t, "hooks in the replay", read(t, seen), "prepare-commit-msg\n")

	t.Run("in a conflict", func(t *testing.T) {
		if err := os.Remove(seen); err != nil {
			t.Fatal(err)
		}
		serverPulls(t, w)
		serverPushes(t, w, "bash/.bashrc", "# server\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac again\n")
		if _, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "mac"}); !errors.As(err, new(ConflictError)) {
			t.Fatalf("err = %v, want a ConflictError", err)
		}
		if exists(seen) {
			t.Errorf("hooks in the replay: %s", read(t, seen))
		}
	})
}

func TestMessageHooks(t *testing.T) {
	from, to := filepath.Join(t.TempDir(), "it's"), filepath.Join(t.TempDir(), "to")
	for _, name := range []string{"commit-msg", "prepare-commit-msg", "post-checkout"} {
		script(t, filepath.Join(from, name), "echo \"$0 $*\"\n")
	}
	chmod(t, filepath.Join(from, "prepare-commit-msg"), 0o644) // git skips such a hook
	if err := messageHooks(from, to); err != nil {
		t.Fatal(err)
	}
	made, err := os.ReadDir(to)
	if err != nil || len(made) != 1 || made[0].Name() != "commit-msg" {
		t.Fatalf("hooks = %v, %v, want only commit-msg", made, err)
	}
	said, err := exec.Command(filepath.Join(to, "commit-msg"), "a b", "c").CombinedOutput()
	same(t, "run", string(said), filepath.Join(from, "commit-msg")+" a b c\n")
	same(t, "err", err, nil)
}

func TestSyncKeepsFilesPrivate(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	bashrc, tmux, profile := filepath.Join(repo, "bash/.bashrc"), filepath.Join(repo, "tmux/.tmux.conf"), filepath.Join(repo, "bash/.profile")
	chmod(t, bashrc, 0o600)
	chmod(t, tmux, 0o600)
	chmod(t, profile, 0o600)
	chmod(t, filepath.Join(w.Repo(world.Server), "bash/.profile"), 0o755)
	serverPushes(t, w, "bash/.bashrc", "# server\n")
	writeFile(t, tmux, "# mac\n")
	mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "mac"})
	same(t, "pulled", read(t, bashrc), "# server\n")
	same(t, "mode of the pulled file", mode(t, bashrc), fs.FileMode(0o600))
	same(t, "mode of the file committed here", mode(t, tmux), fs.FileMode(0o600))
	same(t, "mode of the file made executable", mode(t, profile), fs.FileMode(0o700))
}

// slowFilter makes git wait in the middle of writing a pull: it has written the files before
// z.slow, and runs also first.
func slowFilter(t *testing.T, w world.World, repo, also string) (marker string) {
	t.Helper()
	marker = filepath.Join(t.TempDir(), "ran")
	smudge := filepath.Join(t.TempDir(), "smudge")
	script(t, smudge, also+"touch '"+marker+"'\nsleep 60\n")
	gitIn(t, w, repo, "config", "filter.slow.smudge", smudge)
	gitIn(t, w, repo, "config", "filter.slow.clean", "cat")
	writeFile(t, filepath.Join(repo, ".git/info/attributes"), "z.slow filter=slow\n")
	return marker
}

func TestSyncCancelWhileGitWritesFiles(t *testing.T) {
	pushed := func(t *testing.T) (world.World, string) {
		w := mocked(t, "synced")
		writeFile(t, filepath.Join(w.Repo(world.Server), "bash/.bashrc"), "# server\n")
		writeFile(t, filepath.Join(w.Repo(world.Server), "new/deep/file"), "n\n")
		serverPushes(t, w, "z.slow", "z\n")
		return w, w.Repo(world.Workbench)
	}
	t.Run("all is taken back", func(t *testing.T) {
		w, repo := pushed(t)
		chmod(t, filepath.Join(repo, "bash/.bashrc"), 0o600)
		files := listing(t, repo)
		// The marker is only of use when the files before it are there.
		marker := slowFilter(t, w, repo, "[ -e '"+repo+"/new/deep/file' ] || exit 1\n")
		_, err := cancelWhen(t, gitOn(w, world.Workbench), repo, marker)
		wantError(t, err, "syncing again is safe")
		same(t, "files", listing(t, repo), files)
		wantStatus(t, statusOf(t, w, repo), Status{Repo: true, Branch: "main", Upstream: "origin/main", Behind: 1, Remote: w.Remote()})

		gitIn(t, w, repo, "config", "filter.slow.smudge", "cat")
		mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{})
		wantClean(t, w, repo)
		same(t, "mode", mode(t, filepath.Join(repo, "bash/.bashrc")), fs.FileMode(0o600))
	})
	t.Run("but a file that was edited", func(t *testing.T) {
		w, repo := pushed(t)
		marker := slowFilter(t, w, repo, "echo edited >> '"+repo+"/new/deep/file'\n")
		_, err := cancelWhen(t, gitOn(w, world.Workbench), repo, marker)
		wantError(t, err, "not taken back: new/deep/file", "syncing again is safe")
		same(t, "file", read(t, filepath.Join(repo, "new/deep/file")), "n\nedited\n")
		same(t, "status", out(t, w, repo, "status", "--porcelain", "-uall"), "?? new/deep/file")
	})
}

// If git fails between the files and the branch, the files go back.
func TestSyncBranchThatCannotMove(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	chmod(t, filepath.Join(repo, "bash/.bashrc"), 0o640)
	serverPushes(t, w, "bash/.bashrc", "# server\n")
	files := listing(t, repo)
	g := wrapped(t, w, `case "$*" in *" update-ref "*) echo "fatal: stuck" >&2; exit 128;; esac`)
	_, err := g.Sync(bg, repo, SyncOptions{})
	wantError(t, err, "stuck", "commits are safe")
	same(t, "files", listing(t, repo), files)
	wantClean(t, w, repo)
	mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{})
	same(t, "pulled", read(t, filepath.Join(repo, "bash/.bashrc")), "# server\n")
}

// The user commits between the files and the branch: what is staged is theirs by then.
func TestSyncBranchThatTheUserMoved(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	writeFile(t, filepath.Join(w.Repo(world.Server), "bash/.bashrc"), "# server\n")
	serverPushes(t, w, "new.txt", "new\n")
	g := wrapped(t, w, `case "$*" in *" update-ref "*) real -C '`+repo+`' commit -q -m hand;; esac`)
	_, err := g.Sync(bg, repo, SyncOptions{})
	wantError(t, err, "cannot lock ref", "nothing was pushed")
	same(t, "log", out(t, w, repo, "log", "--format=%s"), "hand\ndemo dotfiles")
	same(t, "bashrc", read(t, filepath.Join(repo, "bash/.bashrc")), "# server\n")
	wantClean(t, w, repo)
	mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{})
	same(t, "remote", remoteLog(t, w), "server: new.txt\ndemo dotfiles")
	wantClean(t, w, repo)
}

// An ignored file can come while git looks at the others: git would write over it.
func TestSyncLooksForFilesInTheWayLast(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	serverPushes(t, w, "bash/my.key", "theirs\n")
	writeFile(t, filepath.Join(repo, ".git/info/exclude"), "*.key\n")
	g := wrapped(t, w, `case "$*" in *" update-index "*) echo saved > '`+repo+`/bash/my.key';; esac`)
	_, err := g.Sync(bg, repo, SyncOptions{})
	wantError(t, err, "not in the repo: bash/my.key")
	same(t, "saved file", read(t, filepath.Join(repo, "bash/my.key")), "saved\n")
	same(t, "journal", read(t, filepath.Join(repo, ".git/andre-sync")), "")
}

func TestSyncUndoThatFailsSaysSo(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	serverPushes(t, w, "bash/.bashrc", "# server\n")
	head := out(t, w, repo, "rev-parse", "HEAD")
	g := wrapped(t, w, `case "$*" in
*" read-tree -m -u "*) rm '`+repo+`/bash/.bashrc'; echo "fatal: disk full" >&2; exit 128;;
*" checkout-index "*) echo "fatal: still full" >&2; exit 128;;
esac`)
	_, err := g.Sync(bg, repo, SyncOptions{})
	wantError(t, err, "disk full", "undoing it failed", "still full", "safe in "+head, "Sync again")
	mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{})
	same(t, "pulled", read(t, filepath.Join(repo, "bash/.bashrc")), "# server\n")
	wantClean(t, w, repo)
}

// TestSyncProcess is no test: killWhen runs it as another process.
func TestSyncProcess(t *testing.T) {
	repo := os.Getenv("ANDRE_TEST_SYNC")
	if repo == "" {
		return
	}
	_, err := Git{}.Sync(bg, repo, SyncOptions{Message: "kept"})
	t.Logf("the sync ended: %v", err)
}

// killWhen runs a sync in a process of its own, and kills it and its git once git is at the point
// that body, a part of a script as in wrapped, marks with stop.
func killWhen(t *testing.T, w world.World, repo, body string) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "pid")
	g := wrapped(t, w, "stop() { echo $$ > '"+marker+".new'; mv '"+marker+".new' '"+marker+"'; exec sleep 60; }\n"+body)
	cmd := exec.Command(os.Args[0], "-test.run=^TestSyncProcess$", "-test.v")
	cmd.Env = append(g.Env, "ANDRE_TEST_SYNC="+repo, "TMPDIR="+os.TempDir())
	var said strings.Builder
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if data, err := os.ReadFile(marker); err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			cmd.Process.Kill()
			syscall.Kill(-pid, syscall.SIGKILL)
			<-ended
			return
		}
		select {
		case <-ended:
			t.Fatalf("the sync was not stopped:\n%s", said.String())
		default:
		}
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			t.Fatal("git did not get to the point")
		}
	}
}

func TestSyncAfterAKill(t *testing.T) {
	setup := func(t *testing.T) (world.World, string) {
		ownTemp(t)
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		chmod(t, filepath.Join(repo, "bash/.bashrc"), 0o600)
		writeFile(t, filepath.Join(w.Repo(world.Server), "bash/.bashrc"), "# server\n")
		serverPushes(t, w, "new.txt", "new\n")
		writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# mac\n")
		return w, repo
	}
	// finished checks the repo after the sync that follows: both sides are there, and no more.
	finished := func(t *testing.T, w world.World, repo string) {
		t.Helper()
		same(t, "remote", remoteLog(t, w), "kept\nserver: new.txt\ndemo dotfiles")
		same(t, "HEAD", out(t, w, repo, "rev-parse", "HEAD"), out(t, w, w.Remote(), "rev-parse", "main"))
		same(t, "bashrc", read(t, filepath.Join(repo, "bash/.bashrc")), "# server\n")
		same(t, "tmux", read(t, filepath.Join(repo, "tmux/.tmux.conf")), "# mac\n")
		same(t, "new", read(t, filepath.Join(repo, "new.txt")), "new\n")
		same(t, "mode", mode(t, filepath.Join(repo, "bash/.bashrc")), fs.FileMode(0o600))
		wantClean(t, w, repo)
	}
	changed := []string{"bash/.bashrc", "new.txt"}

	t.Run("in the replay", func(t *testing.T) {
		w, repo := setup(t)
		mine := filepath.Join(t.TempDir(), "mine") // a worktree on a disk that is not there now
		gitIn(t, w, repo, "worktree", "add", "-q", "--detach", mine)
		if err := os.RemoveAll(mine); err != nil {
			t.Fatal(err)
		}
		killWhen(t, w, repo, `case "$*" in *" rebase "*) stop;; esac`)
		same(t, "worktrees after the kill", strings.Count(out(t, w, repo, "worktree", "list"), "\n"), 2)
		res := mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "x"})
		same(t, "result", res, SyncResult{Pulled: 1, Pushed: 1, Changed: changed})
		if list := out(t, w, repo, "worktree", "list"); strings.Count(list, "\n") != 1 || !strings.Contains(list, mine) {
			t.Errorf("worktrees = %s, want the repo and %s", list, mine)
		}
		gitIn(t, w, repo, "worktree", "prune")
		finished(t, w, repo)
	})
	t.Run("between the files and the branch", func(t *testing.T) {
		w, repo := setup(t)
		killWhen(t, w, repo, `case "$*" in *" read-tree -m -u "*) real "$@"; stop;; esac`)
		same(t, "status after the kill", out(t, w, repo, "status", "--porcelain"), "M  bash/.bashrc\nA  new.txt")
		res := mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "x"})
		same(t, "result", res, SyncResult{Pulled: 1, Pushed: 1, Changed: changed})
		finished(t, w, repo)
	})
	t.Run("in the middle of the files", func(t *testing.T) {
		w, repo := setup(t)
		lock := filepath.Join(repo, ".git/index.lock")
		killWhen(t, w, repo, `case "$*" in *" read-tree -m -u "*)
cd '`+repo+`'; touch .git/index.lock; rm bash/.bashrc; printf '# ser' > bash/.bashrc; printf 'new\n' > new.txt; stop;; esac`)
		_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "x"})
		wantError(t, err, "When no git runs any more, remove "+lock, "sync again")
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
		chmod(t, filepath.Join(repo, "bash/.bashrc"), 0o755)
		backup := filepath.Join(t.TempDir(), "state/backup")
		res := mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "x", Backup: backup})
		same(t, "result", res, SyncResult{Pulled: 1, Pushed: 1, Changed: changed, Backup: backup, BackedUp: []string{"bash/.bashrc"}})
		same(t, "backup", read(t, filepath.Join(backup, "bash/.bashrc")), "# ser")
		same(t, "mode of the backup", mode(t, filepath.Join(backup, "bash/.bashrc")), fs.FileMode(0o755))
		finished(t, w, repo)
	})
	t.Run("between the commit and the index", func(t *testing.T) {
		w, repo := setup(t)
		killWhen(t, w, repo, `case "$*" in *" commit "*) real "$@"; stop;; esac`)
		if left, err := filepath.Glob(filepath.Join(os.TempDir(), "andre-index-*")); err != nil || len(left) != 1 {
			t.Fatalf("index copies = %v, %v, want one", left, err)
		} else if err := os.RemoveAll(left[0]); err != nil { // a temp file, for the system to clean
			t.Fatal(err)
		}
		res := mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "x"})
		same(t, "result", res, SyncResult{Pulled: 1, Pushed: 1, Changed: changed})
		finished(t, w, repo)
	})
}

// What the user did by hand after a kill stays, and is not taken for what the pull left.
func TestSyncAfterAKillAndWorkByHand(t *testing.T) {
	const before, after = `case "$*" in *" read-tree -m -u "*) stop;; esac`, `case "$*" in *" read-tree -m -u "*) real "$@"; stop;; esac`
	killed := func(t *testing.T, at string, local bool) (world.World, string) {
		ownTemp(t)
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		writeFile(t, filepath.Join(w.Repo(world.Server), "bash/.bashrc"), "# server\n")
		serverPushes(t, w, "new.txt", "new\n")
		if local {
			writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# mac\n")
		}
		killWhen(t, w, repo, at)
		return w, repo
	}
	pull := func(t *testing.T, w world.World, repo string) {
		gitIn(t, w, repo, "reset", "-q", "--hard")
		gitIn(t, w, repo, "pull", "-q", "--rebase")
	}
	commit := func(t *testing.T, w world.World, repo string) {
		writeFile(t, filepath.Join(repo, "mine"), "m\n")
		gitIn(t, w, repo, "add", "mine")
		gitIn(t, w, repo, "commit", "-q", "-m", "hand")
	}
	for _, c := range []struct {
		name, at string
		local    bool
		hand     func(t *testing.T, w world.World, repo string)
		remote   string
	}{
		{"pull and commit, killed before the files", before, false, func(t *testing.T, w world.World, repo string) { pull(t, w, repo); commit(t, w, repo) },
			"hand\nserver: new.txt\ndemo dotfiles"},
		{"pull and commit, killed after the files", after, false, func(t *testing.T, w world.World, repo string) { pull(t, w, repo); commit(t, w, repo) },
			"hand\nserver: new.txt\ndemo dotfiles"},
		{"pull of a local commit", after, true, func(t *testing.T, w world.World, repo string) {
			pull(t, w, repo)
			gitIn(t, w, repo, "commit", "-q", "--amend", "-m", "kept by hand") // surely another hash than the replay's
		}, "kept by hand\nserver: new.txt\ndemo dotfiles"},
		{"commit of what is staged", after, false, commit, "hand\nserver: new.txt\ndemo dotfiles"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, repo := killed(t, c.at, c.local)
			c.hand(t, w, repo)
			files := listing(t, repo)
			mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Reviewed: []Stat{}})
			same(t, "files", listing(t, repo), files)
			same(t, "bashrc", read(t, filepath.Join(repo, "bash/.bashrc")), "# server\n")
			same(t, "remote", remoteLog(t, w), c.remote)
			same(t, "journal", read(t, filepath.Join(repo, ".git/andre-sync")), "")
			wantClean(t, w, repo)
		})
	}
	t.Run("an edit that is staged", func(t *testing.T) {
		w, repo := killed(t, `case "$*" in *" update-ref -m andre sync: pull"*) stop;; esac`, true)
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# server\n# mine\n")
		gitIn(t, w, repo, "add", "bash/.bashrc")
		g := gitOn(w, world.Workbench)
		res := mustSync(t, g, repo, SyncOptions{Message: "edit", Reviewed: reviewed(t, g, repo, "bash/.bashrc")})
		same(t, "result", res, SyncResult{Committed: out(t, w, repo, "rev-parse", "HEAD"), Pulled: 1, Pushed: 2, Changed: []string{"bash/.bashrc", "new.txt"}})
		same(t, "remote", remoteLog(t, w), "edit\nkept\nserver: new.txt\ndemo dotfiles")
		same(t, "edit", out(t, w, repo, "show", "--format=", "--name-only"), "bash/.bashrc")
		wantClean(t, w, repo)
	})
	// Nothing of the pull is here, so on top of it these would revert it.
	t.Run("edits of all the old files that are staged", func(t *testing.T) {
		w, repo := killed(t, before, false)
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mine\n")
		writeFile(t, filepath.Join(repo, "new.txt"), "mine\n")
		gitIn(t, w, repo, "add", "-A")
		_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "edit"})
		if !errors.As(err, new(ConflictError)) {
			t.Fatalf("err = %v, want a ConflictError", err)
		}
		same(t, "log", out(t, w, repo, "log", "--format=%s"), "edit\ndemo dotfiles")
		same(t, "bashrc", read(t, filepath.Join(repo, "bash/.bashrc")), "# mine\n")
	})
	// Git was killed with one of two files written, and the user staged both.
	t.Run("an edit of an old file, beside a new one", func(t *testing.T) {
		w, repo := killed(t, before, false)
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mine\n")
		writeFile(t, filepath.Join(repo, "new.txt"), "new\n")
		gitIn(t, w, repo, "add", "-A")
		g := gitOn(w, world.Workbench)
		if _, err := g.Sync(bg, repo, SyncOptions{Message: "edit", Reviewed: reviewed(t, g, repo, "bash/.bashrc")}); err == nil {
			t.Error("no error: the edit of the old file went on top of the new version")
		}
		same(t, "remote", remoteLog(t, w), "server: new.txt\ndemo dotfiles")
		same(t, "bashrc", read(t, filepath.Join(repo, "bash/.bashrc")), "# mine\n")
	})
	t.Run("more staged after the commit", func(t *testing.T) {
		ownTemp(t)
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		bashrc := filepath.Join(repo, "bash/.bashrc")
		writeFile(t, bashrc, "# mac\n")
		writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# half\n")
		gitIn(t, w, repo, "add", "tmux/.tmux.conf")
		writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# mac\n")
		killWhen(t, w, repo, `case "$*" in *" commit "*) real "$@"; stop;; esac`)
		if left, err := filepath.Glob(filepath.Join(os.TempDir(), "andre-index-*")); err != nil || len(left) != 1 {
			t.Fatalf("index copies = %v, %v, want one", left, err)
		} else if err := os.RemoveAll(left[0]); err != nil {
			t.Fatal(err)
		}
		writeFile(t, bashrc, "# staged\n")
		gitIn(t, w, repo, "add", "bash/.bashrc")
		writeFile(t, bashrc, "# more\n")
		mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Reviewed: []Stat{}})
		same(t, "status", out(t, w, repo, "status", "--porcelain"), "MM bash/.bashrc")
		same(t, "staged", out(t, w, repo, "show", ":bash/.bashrc"), "# staged")
	})
}

// The files go back after the branch could not move: a kill in that must not look like a finished pull.
func TestSyncAfterAKillInTheUndo(t *testing.T) {
	ownTemp(t)
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	serverPushes(t, w, "bash/.bashrc", "# server\n")
	killWhen(t, w, repo, `case "$*" in *" update-ref "*) exit 128;; *" checkout-index "*) real "$@"; stop;; esac`)
	same(t, "status after the kill", out(t, w, repo, "status", "--porcelain"), "")
	res := mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{})
	same(t, "result", res, SyncResult{Pulled: 1, Changed: []string{"bash/.bashrc"}})
	same(t, "bashrc", read(t, filepath.Join(repo, "bash/.bashrc")), "# server\n")
	wantClean(t, w, repo)
}

// An edit after a kill can be just the start of the pulled version, as a file that git half wrote.
func TestSyncBacksUpWhatMayBeAnEdit(t *testing.T) {
	const old, pulled = "a\n", "a\nb\nc\n"
	setup := func(t *testing.T, edit string) (w world.World, g Git, repo, file, backup string) {
		ownTemp(t)
		w = mocked(t, "synced")
		g, repo = gitOn(w, world.Workbench), w.Repo(world.Workbench)
		file = filepath.Join(repo, "bash/.bashrc")
		serverPushes(t, w, "bash/.bashrc", old)
		mustSync(t, g, repo, SyncOptions{})
		serverPushes(t, w, "bash/.bashrc", pulled)
		killWhen(t, w, repo, `case "$*" in *" read-tree -m -u "*) stop;; esac`)
		writeFile(t, file, edit)
		return w, g, repo, file, filepath.Join(t.TempDir(), "state/backup")
	}
	for name, edit := range map[string]string{"the same first line": "a\nb\n", "emptied": ""} {
		t.Run(name, func(t *testing.T) {
			_, g, repo, file, backup := setup(t, edit)
			writeFile(t, filepath.Join(backup, "bash/.bashrc"), "earlier\n")
			res, err := g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "bash/.bashrc"), Backup: backup})
			if !errors.Is(err, ErrChangedSince) {
				t.Fatalf("err = %v, want ErrChangedSince", err)
			}
			wantError(t, err, "put back the old version of bash/.bashrc", "is in "+backup)
			same(t, "result", res, SyncResult{Backup: backup, BackedUp: []string{"bash/.bashrc"}})
			same(t, "file", read(t, file), old)
			same(t, "backup", read(t, filepath.Join(backup, "bash/.bashrc.1")), edit)
			same(t, "earlier backup", read(t, filepath.Join(backup, "bash/.bashrc")), "earlier\n")
		})
	}
	t.Run("without a folder for it", func(t *testing.T) {
		w, g, repo, file, _ := setup(t, "a\nb\n")
		_, err := g.Sync(bg, repo, SyncOptions{Message: "x"})
		wantError(t, err, "no folder for a backup: bash/.bashrc. Move them away, then sync again")
		same(t, "file", read(t, file), "a\nb\n")
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		same(t, "result", mustSync(t, g, repo, SyncOptions{Message: "x"}), SyncResult{Pulled: 1, Changed: []string{"bash/.bashrc"}})
		wantClean(t, w, repo)
	})
	t.Run("but not a file that git wrote whole", func(t *testing.T) {
		w, g, repo, _, backup := setup(t, pulled)
		same(t, "result", mustSync(t, g, repo, SyncOptions{Backup: backup}), SyncResult{Pulled: 1, Changed: []string{"bash/.bashrc"}})
		same(t, "backup folder", exists(backup), false)
		wantClean(t, w, repo)
	})
	t.Run("a line that a filter keeps out of git", func(t *testing.T) {
		w, g, repo, _, backup := setup(t, pulled+"TOKEN=1\n")
		gitIn(t, w, repo, "config", "filter.secret.clean", "grep -v TOKEN")
		writeFile(t, filepath.Join(repo, ".git/info/attributes"), ".bashrc filter=secret\n")
		same(t, "backed up", mustSync(t, g, repo, SyncOptions{Backup: backup}).BackedUp, []string{"bash/.bashrc"})
		same(t, "backup", read(t, filepath.Join(backup, "bash/.bashrc")), pulled+"TOKEN=1\n")
	})
}

func TestSyncBranchGoneFromTheRemote(t *testing.T) {
	setup := func(t *testing.T, prune string) (w world.World, g Git, repo string, run func(command string)) {
		w = mocked(t, "synced")
		g, repo = gitOn(w, world.Workbench), w.Repo(world.Workbench)
		gitIn(t, w, repo, "config", "fetch.prune", prune)
		gitIn(t, w, w.Remote(), "branch", "-m", "main", "trunk")
		server := w.Repo(world.Server)
		gitIn(t, w, server, "fetch", "-q")
		gitIn(t, w, server, "branch", "-m", "main", "trunk")
		gitIn(t, w, server, "branch", "-q", "--set-upstream-to", "origin/trunk")
		serverPushes(t, w, "new.txt", "n\n")
		return w, g, repo, func(command string) {
			t.Helper()
			cmd := exec.Command("sh", "-c", command)
			cmd.Dir, cmd.Env = repo, w.Env(world.Workbench, "")
			if text, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%s", command, err, text)
			}
		}
	}
	for _, prune := range []string{"false", "true"} {
		t.Run("prune "+prune, func(t *testing.T) {
			w, g, repo, run := setup(t, prune)
			refs := out(t, w, w.Remote(), "for-each-ref")
			writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
			var gone BranchGoneError
			for range 2 { // it stays an error
				_, err := g.Sync(bg, repo, SyncOptions{Message: "mac"})
				if !errors.As(err, &gone) {
					t.Fatalf("err = %v, want a BranchGoneError", err)
				}
				wantError(t, err, "branch main is gone from origin", "Nothing was pushed", gone.Again, gone.Follow)
				same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), refs)
			}
			run(gone.Follow)
			mustSync(t, g, repo, SyncOptions{})
			same(t, "remote's trunk", out(t, w, w.Remote(), "log", "--format=%s", "trunk"), "mac\nserver: new.txt\ndemo dotfiles")
			same(t, "remote's branches", out(t, w, w.Remote(), "branch", "--format=%(refname:short)"), "trunk")
		})
	}
	t.Run("made again", func(t *testing.T) {
		w, g, repo, run := setup(t, "false")
		gitIn(t, w, w.Remote(), "branch", "other", "trunk")
		_, err := g.Sync(bg, repo, SyncOptions{})
		wantError(t, err, "git branch -m <new name> && git branch --set-upstream-to origin/<new name>")
		var gone BranchGoneError
		if !errors.As(err, &gone) {
			t.Fatalf("err = %v, want a BranchGoneError", err)
		}
		run(gone.Again)
		same(t, "remote", remoteLog(t, w), "demo dotfiles")
		same(t, "result", mustSync(t, g, repo, SyncOptions{}), SyncResult{})
	})
	t.Run("a clone of an empty repo", func(t *testing.T) {
		w := mocked(t, "synced")
		g, bare, dir := gitOn(w, world.Workbench), filepath.Join(t.TempDir(), "bare.git"), filepath.Join(t.TempDir(), "dots")
		gitIn(t, w, w.Dir, "init", "-q", "--bare", "-b", "main", bare)
		if err := g.Clone(bg, bare, dir); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "a"), "a\n")
		same(t, "pushed", mustSync(t, g, dir, SyncOptions{Message: "first"}).Pushed, 1)
		same(t, "bare", out(t, w, bare, "log", "--format=%s", "main"), "first")
	})
}

func TestSyncOneAtATime(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	j, err := openJournal(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{})
	wantError(t, err, "another andre is syncing")
	j.close()
	mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{})
}

func TestSyncRemovedCommits(t *testing.T) {
	// taken is a repo that has a commit which the server pushed and then took back.
	taken := func(t *testing.T, instead bool) (w world.World, g Git, repo, name string) {
		w = mocked(t, "synced")
		g, repo = gitOn(w, world.Workbench), w.Repo(world.Workbench)
		server := w.Repo(world.Server)
		serverPushes(t, w, "secret.env", "TOKEN=1\n")
		mustSync(t, g, repo, SyncOptions{})
		name = out(t, w, repo, "log", "-1", "--format=%h %s", "--abbrev=7")
		gitIn(t, w, server, "reset", "-q", "--hard", "HEAD~1")
		if instead {
			writeFile(t, filepath.Join(server, "clean"), "c\n")
			gitIn(t, w, server, "add", "-A")
			gitIn(t, w, server, "commit", "-q", "-m", "clean")
		}
		gitIn(t, w, server, "push", "-q", "-f")
		return w, g, repo, name
	}
	for _, c := range []struct {
		name       string
		instead    bool
		keep, want string // the remote's log once kept
	}{
		{"and replaced", true, "git rebase --no-fork-point origin/main && git push origin main", "server: secret.env\nclean\ndemo dotfiles"},
		{"and not replaced", false, "git push origin main", "server: secret.env\ndemo dotfiles"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, g, repo, name := taken(t, c.instead)
			refs := out(t, w, w.Remote(), "for-each-ref")
			_, err := g.Sync(bg, repo, SyncOptions{})
			wantError(t, err, "removed them from the remote: "+name+". Nothing was pushed", "git pull --rebase origin main", c.keep)
			var removed RemovedError
			if !errors.As(err, &removed) || len(removed.Commits) != 1 {
				t.Fatalf("err = %#v, want a RemovedError with one commit", err)
			}
			same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), refs)
			if o, err := g.Outgoing(bg, repo); err != nil || o != nil {
				t.Errorf("outgoing = %v, %v, want none", o, err)
			}
			run := func(command string) {
				t.Helper()
				cmd := exec.Command("sh", "-c", command)
				cmd.Dir, cmd.Env = repo, w.Env(world.Workbench, "")
				if text, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", command, err, text)
				}
			}
			if removed.Open != nil || strings.Contains(err.Error(), "stash") {
				t.Errorf("err = %v, open = %v, want no word about open changes", err, removed.Open)
			}
			at := out(t, w, repo, "rev-parse", "HEAD")
			// Git's rebase refuses while a change is left out.
			writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# later\n")
			_, err = g.Sync(bg, repo, SyncOptions{Reviewed: []Stat{}})
			wantError(t, err, "not committed: tmux/.tmux.conf. Commit them or put them aside with git stash first. To drop them")
			if !errors.As(err, &removed) {
				t.Fatalf("err = %v, want a RemovedError", err)
			}
			same(t, "open", removed.Open, []string{"tmux/.tmux.conf"})
			run("git stash")
			run(removed.Drop)
			if exists(filepath.Join(repo, "secret.env")) {
				t.Error("the advice to drop the commit kept it")
			}
			mustSync(t, g, repo, SyncOptions{})
			same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), refs)
			gitIn(t, w, repo, "reset", "-q", "--hard", at)
			run(removed.Keep)
			same(t, "remote once kept", remoteLog(t, w), c.want)
			mustSync(t, g, repo, SyncOptions{})
		})
	}
	t.Run("before a clone's first fetch", func(t *testing.T) {
		w := mocked(t, "synced")
		server := w.Repo(world.Server)
		serverPushes(t, w, "secret.env", "TOKEN=1\n")
		fresh := filepath.Join(t.TempDir(), "fresh")
		g := gitOn(w, world.Workbench)
		if err := g.Clone(bg, w.Remote(), fresh); err != nil {
			t.Fatal(err)
		}
		gitIn(t, w, server, "reset", "-q", "--hard", "HEAD~1")
		gitIn(t, w, server, "push", "-q", "-f")
		writeFile(t, filepath.Join(fresh, "mine"), "m\n")
		_, err := g.Sync(bg, fresh, SyncOptions{Message: "mine"})
		wantError(t, err, "server: secret.env")
		if strings.Contains(err.Error(), " mine") {
			t.Errorf("the user's own commit is named as removed: %v", err)
		}
		mine, err := g.Outgoing(bg, fresh)
		if err != nil || len(mine) != 1 || mine[0].Subject != "mine" {
			t.Errorf("outgoing = %v, %v, want only mine", mine, err)
		}
	})
}

func TestSyncPointers(t *testing.T) {
	// withPlugin is a world where both machines have the submodule vim/plug.
	withPlugin := func(t *testing.T) (w world.World, g Git, repo, server string) {
		w = mocked(t, "synced")
		g, repo, server = gitOn(w, world.Workbench), w.Repo(world.Workbench), w.Repo(world.Server)
		plug, bare := filepath.Join(t.TempDir(), "plug"), filepath.Join(t.TempDir(), "plug.git")
		gitIn(t, w, w.Dir, "init", "-q", "-b", "main", plug)
		gitIn(t, w, plug, "commit", "-q", "--allow-empty", "-m", "one")
		gitIn(t, w, w.Dir, "clone", "-q", "--bare", plug, bare)
		gitIn(t, w, server, "-c", "protocol.file.allow=always", "submodule", "add", "-q", bare, "vim/plug")
		serverPushes(t, w, "with", "plugin\n")
		res := mustSync(t, g, repo, SyncOptions{})
		same(t, "submodules", res.Submodules, []string{"vim/plug"})
		gitIn(t, w, repo, "-c", "protocol.file.allow=always", "submodule", "-q", "update", "--init")
		return w, g, repo, server
	}
	t.Run("a pull moves one", func(t *testing.T) {
		w, g, repo, server := withPlugin(t)
		gitIn(t, w, filepath.Join(server, "vim/plug"), "commit", "-q", "--allow-empty", "-m", "two")
		gitIn(t, w, filepath.Join(server, "vim/plug"), "push", "-q", "origin", "HEAD:main")
		serverPushes(t, w, "a", "a\n")
		same(t, "submodules", mustSync(t, g, repo, SyncOptions{}).Submodules, []string{"vim/plug"})
		stats, err := g.Changes(bg, repo)
		if err != nil || len(stats) != 1 || stats[0].Path != "vim/plug" || !stats[0].Pointer || stats[0].Mode != "160000" {
			t.Fatalf("changes = %+v, %v, want the pointer vim/plug", stats, err)
		}
		// The old version is no change of the user, and does not stop the next pull.
		writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# mac\n")
		serverPushes(t, w, "b", "b\n")
		same(t, "changed", mustSync(t, g, repo, SyncOptions{Message: "mac"}).Changed, []string{"b"})
		same(t, "remote's pointer", out(t, w, w.Remote(), "rev-parse", "main:vim/plug"), out(t, w, server, "rev-parse", "HEAD:vim/plug"))
		gitIn(t, w, repo, append([]string{"-c", "protocol.file.allow=always"}, strings.Fields(UpdateSubmodules)[1:]...)...)
		wantClean(t, w, repo)
	})
	t.Run("at a commit that only this machine has", func(t *testing.T) {
		w, g, repo, _ := withPlugin(t)
		gitIn(t, w, filepath.Join(repo, "vim/plug"), "commit", "-q", "--allow-empty", "-m", "local")
		refs := out(t, w, w.Remote(), "for-each-ref")
		same(t, "unnamed", mustSync(t, g, repo, SyncOptions{Message: "x"}), SyncResult{})
		_, err := g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "vim/plug")})
		wantError(t, err, "vim/plug has commits that its own remote does not have", "git push in that folder")
		same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), refs)
	})
	t.Run("a repo that is no submodule", func(t *testing.T) {
		w := mocked(t, "synced")
		g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
		plug := filepath.Join(repo, "vim/plugged")
		gitIn(t, w, repo, "init", "-q", plug)
		gitIn(t, w, plug, "commit", "-q", "--allow-empty", "-m", "one")
		writeFile(t, filepath.Join(repo, "vim/.vimrc"), "v\n")
		mustSync(t, g, repo, SyncOptions{Message: "x"})
		writeFile(t, filepath.Join(repo, "vim/more"), "v\n")
		mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "vim/more")})
		same(t, "remote's vim", out(t, w, w.Remote(), "ls-tree", "--name-only", "main:vim"), ".vimrc\nmore")
		same(t, "status", out(t, w, repo, "status", "--porcelain"), "?? vim/plugged/")
		mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "vim/plugged")})
		same(t, "named on purpose", out(t, w, w.Remote(), "ls-tree", "--name-only", "main:vim"), ".vimrc\nmore\nplugged")
	})
}

func TestSyncPushesNoTags(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	gitIn(t, w, repo, "config", "push.followTags", "true")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	gitIn(t, w, repo, "commit", "-q", "-am", "mac")
	gitIn(t, w, repo, "tag", "-a", "-m", "p", "private")
	same(t, "result", mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{}), SyncResult{Pushed: 1})
	same(t, "tags", out(t, w, w.Remote(), "tag"), "")
}

func TestSyncReviewed(t *testing.T) {
	setup := func(t *testing.T) (world.World, Git, string, []Stat) {
		w := mocked(t, "synced")
		g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# mac\n")
		if err := os.Remove(filepath.Join(repo, "bash/.profile")); err != nil {
			t.Fatal(err)
		}
		stats, err := g.Changes(bg, repo)
		if err != nil || len(stats) != 3 {
			t.Fatalf("changes = %v, %v", stats, err)
		}
		return w, g, repo, stats
	}
	t.Run("only that is committed", func(t *testing.T) {
		w, g, repo, stats := setup(t)
		writeFile(t, filepath.Join(repo, "bash/.env"), "TOKEN=1\n") // came later
		writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "# not chosen, so it may change\n")
		mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: stats[:2]})
		same(t, "pushed", out(t, w, w.Remote(), "diff-tree", "-r", "--no-renames", "--name-status", "main~1", "main"), "M\tbash/.bashrc\nD\tbash/.profile")
		same(t, "none chosen", mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: []Stat{}}), SyncResult{})
	})
	for name, change := range map[string]func(t *testing.T, repo string) string{
		"another content": func(t *testing.T, repo string) string {
			writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# MAC\n")
			return "bash/.bashrc"
		},
		"another mode": func(t *testing.T, repo string) string {
			chmod(t, filepath.Join(repo, "bash/.bashrc"), 0o755)
			return "bash/.bashrc"
		},
		"back again": func(t *testing.T, repo string) string {
			writeFile(t, filepath.Join(repo, "bash/.profile"), "p\n")
			return "bash/.profile"
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, g, repo, stats := setup(t)
			file := change(t, repo)
			files, git := listing(t, repo), out(t, w, repo, "status", "--porcelain=v2", "--branch")
			res, err := g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: stats})
			if !errors.Is(err, ErrChangedSince) {
				t.Fatalf("err = %v, want ErrChangedSince", err)
			}
			wantError(t, err, "changed since you looked: "+file+".")
			same(t, "result", res, SyncResult{})
			same(t, "files", listing(t, repo), files)
			same(t, "status", out(t, w, repo, "status", "--porcelain=v2", "--branch"), git)
		})
	}
	t.Run("undone on disk", func(t *testing.T) {
		w, g, repo, stats := setup(t)
		gitIn(t, w, repo, "checkout", "--", "bash/.bashrc")
		if _, err := g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: stats[:1]}); !errors.Is(err, ErrChangedSince) {
			t.Fatalf("err = %v, want ErrChangedSince", err)
		}
	})
	t.Run("while it is staged", func(t *testing.T) {
		w, _, repo, stats := setup(t)
		g := wrapped(t, w, `case "$*" in *splitIndex=false*" add -A -f "*) echo TOKEN=1 > '`+repo+`/bash/.bashrc';; esac`)
		// Changes uses add without -f, so it still sees the reviewed file.
		_, err := g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: stats})
		if !errors.Is(err, ErrChangedSince) {
			t.Fatalf("err = %v, want ErrChangedSince", err)
		}
		same(t, "remote", remoteLog(t, w), "demo dotfiles")
	})
}

func TestSyncFilesThatTakeAFoldersPlace(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *testing.T, repo string)
		tree   string // of the remote, bash and shell only
	}{
		"a link for a folder": {func(t *testing.T, repo string) {
			if err := errors.Join(os.Rename(filepath.Join(repo, "bash"), filepath.Join(repo, "shell")), os.Symlink("shell", filepath.Join(repo, "bash"))); err != nil {
				t.Fatal(err)
			}
		}, "bash\nshell/.bashrc\nshell/.profile"},
		"a folder for a file": {func(t *testing.T, repo string) {
			if err := os.Remove(filepath.Join(repo, "bash/.bashrc")); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(repo, "bash/.bashrc/a"), "a\n")
		}, "bash/.bashrc/a\nbash/.profile"},
	} {
		t.Run(name, func(t *testing.T) {
			w := mocked(t, "synced")
			g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
			c.change(t, repo)
			stats, err := g.Changes(bg, repo)
			if err != nil {
				t.Fatal(err)
			}
			var old []Stat
			for _, s := range stats {
				if s.Path == "bash/.bashrc" {
					old = append(old, s)
				}
				text, _, err := g.Diff(bg, repo, s.Path, 0)
				if want := map[string]string{"D": "+++ /dev/null", "?": "--- /dev/null"}[s.Code]; err != nil || !strings.Contains(text, want) {
					t.Errorf("diff of %s = %q, %v, want %q in it", s.Path, text, err, want)
				}
			}
			head := out(t, w, repo, "rev-parse", "HEAD")
			_, err = g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: old})
			wantError(t, err, "take each other's place")
			same(t, "HEAD", out(t, w, repo, "rev-parse", "HEAD"), head)
			mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: stats})
			same(t, "remote", out(t, w, w.Remote(), "ls-tree", "-r", "--name-only", "main", "bash", "shell"), c.tree)
			wantClean(t, w, repo)
		})
	}
}

// A pre-commit hook sees what will be committed and can add to it; the user's own index keeps the rest.
func TestSyncPreCommitHookSeesTheChosen(t *testing.T) {
	w := mocked(t, "synced")
	repo, seen := w.Repo(world.Workbench), filepath.Join(t.TempDir(), "seen")
	writeFile(t, filepath.Join(repo, "staged.txt"), "s\n")
	gitIn(t, w, repo, "add", "staged.txt")
	writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "half\n")
	gitIn(t, w, repo, "add", "tmux/.tmux.conf")
	writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "full\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	script(t, filepath.Join(repo, ".git/hooks/pre-commit"), "git diff --cached --name-only > '"+seen+"'\necho formatted > bash/.bashrc\ngit add bash/.bashrc\n")
	g := gitOn(w, world.Workbench)
	mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "bash/.bashrc")})
	same(t, "seen by the hook", read(t, seen), "bash/.bashrc\n")
	same(t, "committed", out(t, w, w.Remote(), "show", "main:bash/.bashrc"), "formatted")
	same(t, "status", out(t, w, repo, "status", "--porcelain"), "A  staged.txt\nMM tmux/.tmux.conf")
	same(t, "staged half", out(t, w, repo, "show", ":tmux/.tmux.conf"), "half")
}

func TestSyncBranchOutsideTheFetchSettings(t *testing.T) {
	w := mocked(t, "synced")
	g, repo, server := gitOn(w, world.Workbench), w.Repo(world.Workbench), w.Repo(world.Server)
	gitIn(t, w, repo, "config", "remote.origin.fetch", "+refs/heads/main:refs/remotes/origin/main")
	gitIn(t, w, repo, "checkout", "-q", "-b", "laptop")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	same(t, "first push", mustSync(t, g, repo, SyncOptions{Message: "mac"}).Pushed, 1)
	gitIn(t, w, server, "fetch", "-q")
	gitIn(t, w, server, "checkout", "-q", "laptop")
	serverPushes(t, w, "new.txt", "n\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac 2\n")
	res := mustSync(t, g, repo, SyncOptions{Message: "mac 2"})
	same(t, "result", res, SyncResult{Committed: out(t, w, repo, "rev-parse", "HEAD"), Pulled: 1, Pushed: 1, Changed: []string{"new.txt"}})
}

func TestSyncRemoteThatCannotWrite(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	writeFile(t, filepath.Join(w.Remote(), "refs/heads/main.lock"), "")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "mac"})
	wantError(t, err, "main.lock", "the fault is on the remote", "commits are safe")
	if strings.Contains(err.Error(), "someone else pushed") {
		t.Errorf("it blames someone else: %v", err)
	}
}

func TestSyncConflictAdviceWorksWithoutAnUpstream(t *testing.T) {
	w := mocked(t, "git-conflict")
	repo := w.Repo(world.Workbench)
	gitIn(t, w, repo, "branch", "--unset-upstream")
	_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "mac"})
	var conflict ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want a ConflictError", err)
	}
	same(t, "advice", conflict.Pull, "git pull --rebase origin main")
	wantError(t, err, "Run "+conflict.Pull+" in a terminal")
	text, _ := gitRun(w, repo, strings.Fields(conflict.Pull)[1:]...)
	if !strings.Contains(text, "CONFLICT") {
		t.Errorf("the advice does not lead to the conflict: %s", text)
	}
}

func TestSyncFileTakenOutOfGit(t *testing.T) {
	w := mocked(t, "synced")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	gitIn(t, w, repo, "rm", "-q", "--cached", "bash/.profile")
	for name, o := range map[string]SyncOptions{"all": {Message: "x"}, "none": {Message: "x", Reviewed: []Stat{}}} {
		_, err := g.Sync(bg, repo, o)
		wantError(t, err, "still shared: bash/.profile", ".gitignore")
		same(t, name+": status", out(t, w, repo, "status", "--porcelain"), "D  bash/.profile\n?? bash/.profile")
	}
	writeFile(t, filepath.Join(repo, ".gitignore"), ".profile\n")
	stats, err := g.Changes(bg, repo)
	if err != nil {
		t.Fatal(err)
	}
	mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: stats})
	same(t, "remote", out(t, w, w.Remote(), "ls-tree", "--name-only", "main:bash"), ".bashrc")
	same(t, "on disk", exists(filepath.Join(repo, "bash/.profile")), true)
}

func TestCancelIsACancel(t *testing.T) {
	w := mocked(t, "synced")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	ctx, cancel := context.WithCancel(bg)
	cancel()
	for name, do := range map[string]func() error{
		"status":   func() error { _, err := g.Status(ctx, repo); return err },
		"branches": func() error { _, err := g.Branches(ctx, repo); return err },
		"changes":  func() error { _, err := g.Changes(ctx, repo); return err },
		"diff":     func() error { _, _, err := g.Diff(ctx, repo, "bash/.bashrc", 0); return err },
		"fetch":    func() error { return g.Fetch(ctx, repo) },
		"outgoing": func() error { _, err := g.Outgoing(ctx, repo); return err },
		"sync":     func() error { _, err := g.Sync(ctx, repo, SyncOptions{}); return err },
	} {
		if err := do(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", name, err)
		}
	}
}
