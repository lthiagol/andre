package git

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
)

var bg = context.Background()

func gitOn(w world.World, machine string) Git { return Git{Env: w.Env(machine, "")} }

// out is the trimmed output of a git command that must work.
func out(t *testing.T, w world.World, dir string, args ...string) string {
	t.Helper()
	text, err := gitRun(w, dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, text)
	}
	return strings.TrimSpace(text)
}

// listing is every file under dir but .git, with its mode and content.
func listing(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			return fs.SkipDir
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		text := ""
		if fi.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text = string(data)
		}
		fmt.Fprintf(&b, "%s %v %q\n", path, fi.Mode(), text)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func script(t *testing.T, path, text string) {
	t.Helper()
	writeFile(t, path, "#!/bin/sh\n"+text)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %v\nwant %v", what, got, want)
	}
}

// kept is s for a plain file that holds text.
func kept(s Stat, text string) Stat {
	s.Size, s.Mode = int64(len(text)), "100644"
	s.Hash = fmt.Sprintf("%x", sha1.Sum(fmt.Appendf(nil, "blob %d\x00%s", len(text), text)))
	return s
}

func mustSync(t *testing.T, g Git, dir string, o SyncOptions) SyncResult {
	t.Helper()
	res, err := g.Sync(bg, dir, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// reviewed is what Changes says now of each path, as a user who looked would choose it.
func reviewed(t *testing.T, g Git, dir string, paths ...string) []Stat {
	t.Helper()
	stats, err := g.Changes(bg, dir)
	if err != nil {
		t.Fatal(err)
	}
	stats = slices.DeleteFunc(stats, func(s Stat) bool { return !slices.Contains(paths, s.Path) })
	if len(stats) != len(paths) {
		t.Fatalf("the changes have %v, want all of %q", stats, paths)
	}
	return stats
}

func wantError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want one with %q", parts)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error = %q, want %q in it", err, p)
		}
	}
}

// serverPushes commits a file on the server and pushes it.
func serverPushes(t *testing.T, w world.World, file, text string) {
	t.Helper()
	repo := w.Repo(world.Server)
	writeFile(t, filepath.Join(repo, file), text)
	gitIn(t, w, repo, "add", "-A", "-f")
	gitIn(t, w, repo, "commit", "-q", "-m", "server: "+file)
	gitIn(t, w, repo, "push", "-q")
}

func TestSyncBothWays(t *testing.T) {
	w := mocked(t, "synced")
	mac, server := w.Repo(world.Workbench), w.Repo(world.Server)
	writeFile(t, filepath.Join(mac, "bash/.bashrc"), "# mac\n")
	var steps []Step
	res := mustSync(t, gitOn(w, world.Workbench), mac, SyncOptions{Message: "mac edit", OnStep: func(s Step) { steps = append(steps, s) }})
	head := out(t, w, mac, "rev-parse", "HEAD")
	same(t, "first sync", res, SyncResult{Committed: head, Pushed: 1})
	same(t, "steps", steps, []Step{StepCommit, StepFetch, StepPush})
	same(t, "remote", out(t, w, w.Remote(), "rev-parse", "main"), head)
	same(t, "author", out(t, w, mac, "log", "-1", "--format=%an <%ae> %s"), "Demo User <demo@example.com> mac edit")

	writeFile(t, filepath.Join(server, "tmux/.tmux.conf"), "# server\n")
	steps = nil
	res = mustSync(t, gitOn(w, world.Server), server, SyncOptions{Message: "server edit", OnStep: func(s Step) { steps = append(steps, s) }})
	head = out(t, w, server, "rev-parse", "HEAD")
	same(t, "server's sync", res, SyncResult{Committed: head, Pulled: 1, Pushed: 1, Changed: []string{"bash/.bashrc"}})
	same(t, "steps", steps, []Step{StepCommit, StepFetch, StepRebase, StepPush})
	same(t, "remote", out(t, w, w.Remote(), "log", "--format=%s", "main"), "server edit\nmac edit\ndemo dotfiles")

	res = mustSync(t, gitOn(w, world.Workbench), mac, SyncOptions{})
	same(t, "pull only", res, SyncResult{Pulled: 1, Changed: []string{"tmux/.tmux.conf"}})
	same(t, "pulled file", read(t, filepath.Join(mac, "tmux/.tmux.conf")), "# server\n")
	res = mustSync(t, gitOn(w, world.Workbench), mac, SyncOptions{})
	same(t, "nothing to do", res, SyncResult{})
}

func TestSyncConflictLeavesEverything(t *testing.T) {
	w := mocked(t, "git-conflict")
	repo := w.Repo(world.Workbench)
	if err := os.Chmod(filepath.Join(repo, "tmux/.tmux.conf"), 0o600); err != nil { // git alone would open it up
		t.Fatal(err)
	}
	files, remote := listing(t, repo), out(t, w, w.Remote(), "for-each-ref")
	res, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "more history"})
	var conflict ConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want a ConflictError", err)
	}
	same(t, "conflict files", conflict.Files, []string{"tmux/.tmux.conf"})
	same(t, "files", listing(t, repo), files)
	same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), remote)
	same(t, "HEAD", out(t, w, repo, "log", "-1", "--format=%H %s"), res.Committed+" more history")
	s := statusOf(t, w, repo)
	wantStatus(t, s, Status{Repo: true, Branch: "main", Upstream: "origin/main", Ahead: 1, Behind: 1, Remote: w.Remote()})
}

func TestSyncPushRace(t *testing.T) {
	t.Run("once", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		pushes := 0
		res := mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "mac", OnStep: func(s Step) {
			if s == StepPush {
				if pushes++; pushes == 1 {
					serverPushes(t, w, "race.txt", "r\n")
				}
			}
		}})
		same(t, "result", res, SyncResult{Committed: out(t, w, repo, "rev-parse", "HEAD"), Pulled: 1, Pushed: 1, Changed: []string{"race.txt"}})
		same(t, "remote", out(t, w, w.Remote(), "log", "--format=%s", "main"), "mac\nserver: race.txt\ndemo dotfiles")
	})
	t.Run("while git pushes", func(t *testing.T) {
		w := mocked(t, "synced")
		repo, server := w.Repo(world.Workbench), w.Repo(world.Server)
		writeFile(t, filepath.Join(server, "race.txt"), "r\n")
		gitIn(t, w, server, "add", "-A")
		gitIn(t, w, server, "commit", "-q", "-m", "server")
		script(t, filepath.Join(repo, ".git/hooks/pre-push"), "unset $(git rev-parse --local-env-vars)\ngit -C '"+server+"' push -q\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "mac"})
		same(t, "remote", out(t, w, w.Remote(), "log", "--format=%s", "main"), "mac\nserver\ndemo dotfiles")
	})
	t.Run("again and again", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		pushes := 0
		res, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "mac", OnStep: func(s Step) {
			if s == StepPush {
				pushes++
				serverPulls(t, w)
				serverPushes(t, w, fmt.Sprintf("race%d.txt", pushes), "r\n")
			}
		}})
		wantError(t, err, "pushed again", "sync again")
		same(t, "pushes", pushes, 2)
		same(t, "HEAD", out(t, w, repo, "log", "-1", "--format=%H %s"), res.Committed+" mac")
		same(t, "remote", out(t, w, w.Remote(), "log", "--format=%s", "main"), "server: race2.txt\nserver: race1.txt\ndemo dotfiles")
	})
}

func serverPulls(t *testing.T, w world.World) {
	t.Helper()
	gitIn(t, w, w.Repo(world.Server), "pull", "-q", "--rebase")
}

func TestSyncNeedsAnIdentity(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	if err := os.Remove(filepath.Join(w.Home(world.Workbench), ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	g := gitOn(w, world.Workbench)

	// A machine that only pulls needs none.
	serverPushes(t, w, "new.txt", "n\n")
	same(t, "pull", mustSync(t, g, repo, SyncOptions{}), SyncResult{Pulled: 1, Changed: []string{"new.txt"}})

	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	head, index := out(t, w, repo, "rev-parse", "HEAD"), read(t, filepath.Join(repo, ".git/index"))
	_, err := g.Sync(bg, repo, SyncOptions{Message: "x"})
	wantError(t, err, "git config --global user.name", "git config --global user.email")
	same(t, "HEAD", out(t, w, repo, "rev-parse", "HEAD"), head)
	same(t, "index", read(t, filepath.Join(repo, ".git/index")) == index, true)
	same(t, "file", read(t, filepath.Join(repo, "bash/.bashrc")), "# mac\n")
}

func TestSyncWithoutARemote(t *testing.T) {
	w := mocked(t, "empty")
	g := gitOn(w, world.Server)
	dir := w.Repo(world.Workbench)
	if err := g.Init(bg, dir, ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "andre.yml"), "packages: {}\n")
	res := mustSync(t, g, dir, SyncOptions{Message: "first"})
	same(t, "result", res, SyncResult{Committed: out(t, w, dir, "rev-parse", "HEAD"), NoRemote: true})
	same(t, "files", out(t, w, dir, "ls-files"), "andre.yml")
	wantError(t, g.Fetch(bg, dir), "no remote", "git remote add origin")
	if c, err := g.Outgoing(bg, dir); err != nil || c != nil {
		t.Errorf("outgoing = %v, %v, want none", c, err)
	}
}

func TestSyncWithoutAnUpstream(t *testing.T) {
	w := mocked(t, "synced")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	gitIn(t, w, repo, "checkout", "-q", "-b", "topic")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# topic\n")
	res := mustSync(t, g, repo, SyncOptions{Message: "topic"})
	head := out(t, w, repo, "rev-parse", "HEAD")
	same(t, "result", res, SyncResult{Committed: head, Pushed: 1})
	same(t, "remote topic", out(t, w, w.Remote(), "rev-parse", "topic"), head)
	same(t, "upstream", out(t, w, repo, "rev-parse", "--abbrev-ref", "@{upstream}"), "origin/topic")

	// The first push into an empty remote.
	bare, dir := filepath.Join(t.TempDir(), "bare.git"), filepath.Join(t.TempDir(), "dots")
	gitIn(t, w, w.Dir, "init", "-q", "--bare", "-b", "main", bare)
	if err := g.Init(bg, dir, bare); err != nil {
		t.Fatal(err)
	}
	_, err := g.Sync(bg, dir, SyncOptions{})
	wantError(t, err, "no commit yet")
	writeFile(t, filepath.Join(dir, "a"), "a\n")
	mustSync(t, g, dir, SyncOptions{Message: "first"})
	same(t, "bare", out(t, w, bare, "log", "--format=%s", "main"), "first")
}

func TestSyncRefuses(t *testing.T) {
	cases := []struct {
		name, want string
		setup      func(t *testing.T, w world.World, repo string)
	}{
		{"an unfinished rebase", "a rebase is not finished", func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "commit", "-q", "-am", "x")
			gitIn(t, w, repo, "fetch", "-q")
			if _, err := gitRun(w, repo, "rebase", "origin/main"); err == nil {
				t.Fatal("the rebase did not stop")
			}
		}},
		{"a conflict", "not resolved yet: tmux/.tmux.conf", func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "stash")
			gitIn(t, w, repo, "pull", "-q", "--rebase")
			if _, err := gitRun(w, repo, "stash", "pop"); err == nil {
				t.Fatal("the stash did not conflict")
			}
		}},
		{"no branch", "no branch is checked out", func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "checkout", "-q", "--detach")
		}},
		{"an upstream with another name", "push it yourself", func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "checkout", "-q", "-b", "topic", "--track", "origin/main")
		}},
		{"no repo", "not the top of a git repo", func(t *testing.T, w world.World, repo string) {
			if err := os.RemoveAll(filepath.Join(repo, ".git")); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := mocked(t, "git-conflict")
			repo := w.Repo(world.Workbench)
			c.setup(t, w, repo)
			files, refs := listing(t, repo), out(t, w, w.Remote(), "for-each-ref")
			res, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "x"})
			wantError(t, err, c.want)
			same(t, "result", res, SyncResult{})
			same(t, "files", listing(t, repo), files)
			same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), refs)
		})
	}
}

func TestSyncOffline(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	gitIn(t, w, repo, "remote", "set-url", "origin", "http://demo:s3cret x@127.0.0.1:1/dots.git")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	res, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "offline"})
	wantError(t, err, "fetch from origin", "127.0.0.1")
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("the error shows the password: %v", err)
	}
	same(t, "HEAD", out(t, w, repo, "log", "-1", "--format=%H %s"), res.Committed+" offline")
}

func TestSyncFailingHooks(t *testing.T) {
	t.Run("pre-commit", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		script(t, filepath.Join(repo, ".git/hooks/pre-commit"), "echo 'lint says no' >&2\nexit 1\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		writeFile(t, filepath.Join(repo, "new.txt"), "n\n")
		gitIn(t, w, repo, "add", "new.txt")
		files, head, index := listing(t, repo), out(t, w, repo, "rev-parse", "HEAD"), read(t, filepath.Join(repo, ".git/index"))
		res, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "x"})
		wantError(t, err, "commit: lint says no")
		same(t, "result", res, SyncResult{})
		same(t, "HEAD", out(t, w, repo, "rev-parse", "HEAD"), head)
		same(t, "files", listing(t, repo), files)
		same(t, "index is the same", read(t, filepath.Join(repo, ".git/index")) == index, true)
	})
	t.Run("pre-push", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		script(t, filepath.Join(repo, ".git/hooks/pre-push"), "echo 'not today' >&2\nexit 1\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		before := out(t, w, w.Remote(), "for-each-ref")
		res, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "kept"})
		wantError(t, err, "push to origin: not today")
		same(t, "HEAD", out(t, w, repo, "log", "-1", "--format=%H %s"), res.Committed+" kept")
		same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), before)
	})
	t.Run("on the remote", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		script(t, filepath.Join(w.Remote(), "hooks/pre-receive"), "echo 'read only' >&2\nexit 1\n")
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "x"})
		wantError(t, err, "pre-receive hook declined", "read only")
	})
}

func TestSyncSigningFails(t *testing.T) {
	w := mocked(t, "synced")
	repo, gpg := w.Repo(world.Workbench), filepath.Join(t.TempDir(), "gpg")
	script(t, gpg, "echo \"no tty: [$GPG_TTY]\" >&2\nexit 2\n")
	gitIn(t, w, repo, "config", "commit.gpgsign", "true")
	gitIn(t, w, repo, "config", "gpg.program", gpg)
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	head := out(t, w, repo, "rev-parse", "HEAD")
	g := Git{Env: append(w.Env(world.Workbench, ""), "GPG_TTY=/dev/pts/99")}
	_, err := g.Sync(bg, repo, SyncOptions{Message: "x"})
	wantError(t, err, "gpg failed to sign", "Sign in the terminal, or run git commit yourself")
	same(t, "HEAD", out(t, w, repo, "rev-parse", "HEAD"), head)
	same(t, "file", read(t, filepath.Join(repo, "bash/.bashrc")), "# mac\n")
}

// cancelWhen runs a sync and cancels it once the file marker exists.
func cancelWhen(t *testing.T, g Git, repo, marker string) (SyncResult, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(bg)
	defer cancel()
	go func() {
		defer cancel()
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(marker); err == nil {
				return
			}
		}
	}()
	var res SyncResult
	err := within(t, 60*time.Second, func() (err error) {
		res, err = g.Sync(ctx, repo, SyncOptions{Message: "kept"})
		return err
	})
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("the hook did not run: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	return res, err
}

func TestSyncCancelDuringTheRebase(t *testing.T) {
	w := mocked(t, "synced")
	repo, marker := w.Repo(world.Workbench), filepath.Join(t.TempDir(), "ran")
	serverPushes(t, w, "new.txt", "n\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	files, remote := listing(t, repo), out(t, w, w.Remote(), "for-each-ref")
	res, _ := cancelWhen(t, duringTheReplay(t, w, "touch '"+marker+"'; exec sleep 60"), repo, marker)
	same(t, "files", listing(t, repo), files)
	same(t, "HEAD", out(t, w, repo, "log", "-1", "--format=%H %s"), res.Committed+" kept")
	same(t, "remote", out(t, w, w.Remote(), "for-each-ref"), remote)
	wantStatus(t, statusOf(t, w, repo), Status{Repo: true, Branch: "main", Upstream: "origin/main", Ahead: 1, Behind: 1, Remote: w.Remote()})
}

func TestSyncCancelDuringTheCommit(t *testing.T) {
	w := mocked(t, "synced")
	repo, marker := w.Repo(world.Workbench), filepath.Join(t.TempDir(), "ran")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	head, index := out(t, w, repo, "rev-parse", "HEAD"), read(t, filepath.Join(repo, ".git/index"))
	script(t, filepath.Join(repo, ".git/hooks/pre-commit"), "touch '"+marker+"'\nsleep 60\n")
	res, _ := cancelWhen(t, gitOn(w, world.Workbench), repo, marker)
	same(t, "result", res, SyncResult{})
	same(t, "HEAD", out(t, w, repo, "rev-parse", "HEAD"), head)
	same(t, "index is the same", read(t, filepath.Join(repo, ".git/index")) == index, true)
	if _, err := os.Stat(filepath.Join(repo, ".git/index.lock")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the cancel left index.lock: %v", err)
	}
}

// odd are names that git or a shell would read as something else.
var odd = []string{"-dash", "a b/c d", "it's \"quoted\"", "*", "[ab]*", ":(glob)**", "new\nline ü"}

func TestSyncOddNames(t *testing.T) {
	w := mocked(t, "synced")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	for _, n := range append(odd, "a", "other") {
		writeFile(t, filepath.Join(repo, "odd", n), n)
	}
	writeFile(t, filepath.Join(repo, "-top"), "t")
	paths := []string{"-top"}
	for _, n := range odd {
		paths = append(paths, "odd/"+n)
	}
	slices.Sort(paths)
	mustSync(t, g, repo, SyncOptions{Message: "odd", Reviewed: reviewed(t, g, repo, paths...)})
	got := strings.Split(strings.TrimSuffix(out(t, w, w.Remote(), "diff-tree", "-r", "-z", "--name-only", "main~1", "main"), "\x00"), "\x00")
	same(t, "pushed files", got, paths)
	stats, err := g.Changes(bg, repo)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "left", stats, []Stat{kept(Stat{Path: "odd/a", Code: "?", Added: 1}, "a"), kept(Stat{Path: "odd/other", Code: "?", Added: 1}, "other")})
}

func TestSyncReviewedPaths(t *testing.T) {
	w := mocked(t, "synced")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	writeFile(t, filepath.Join(repo, "staged.txt"), "s\n")
	gitIn(t, w, repo, "add", "staged.txt")
	gitIn(t, w, repo, "mv", "bash/.profile", "bash/.login")
	if err := os.Remove(filepath.Join(repo, "tmux/.tmux.conf")); err != nil {
		t.Fatal(err)
	}
	same(t, "none", mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: []Stat{}}), SyncResult{})

	paths := []string{"bash/.login", "bash/.profile", "tmux/.tmux.conf"}
	res := mustSync(t, g, repo, SyncOptions{Message: "rename and delete", Reviewed: reviewed(t, g, repo, paths...)})
	same(t, "result", res, SyncResult{Committed: out(t, w, repo, "rev-parse", "HEAD"), Pushed: 1})
	same(t, "commit", out(t, w, w.Remote(), "diff-tree", "-r", "--no-renames", "--name-status", "main~1", "main"),
		"A\tbash/.login\nD\tbash/.profile\nD\ttmux/.tmux.conf")
	wantStatus(t, statusOf(t, w, repo), Status{Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote(),
		Changes: []Change{{Path: "staged.txt", Code: "A"}}})

	// With that change open a pull is refused, and the commit stays.
	serverPulls(t, w)
	serverPushes(t, w, "new.txt", "n\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
	files := listing(t, repo)
	res, err := g.Sync(bg, repo, SyncOptions{Message: "kept", Reviewed: reviewed(t, g, repo, "bash/.bashrc")})
	wantError(t, err, "not committed: staged.txt")
	same(t, "HEAD", out(t, w, repo, "log", "-1", "--format=%H %s"), res.Committed+" kept")
	same(t, "files", listing(t, repo), files)
}

func TestSyncDeletedAndRenamed(t *testing.T) {
	w := mocked(t, "synced")
	repo, server := w.Repo(world.Workbench), w.Repo(world.Server)
	if err := os.Rename(filepath.Join(repo, "bash/.profile"), filepath.Join(repo, "bash/.login")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "tmux/.tmux.conf")); err != nil {
		t.Fatal(err)
	}
	mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "x"})
	res := mustSync(t, gitOn(w, world.Server), server, SyncOptions{})
	same(t, "changed", res.Changed, []string{"bash/.login", "bash/.profile", "tmux/.tmux.conf"})
	same(t, "server's HEAD", out(t, w, server, "rev-parse", "HEAD"), out(t, w, repo, "rev-parse", "HEAD"))
	wantStatus(t, statusOf(t, w, server), Status{Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote()})
}

// Git itself overwrites an ignored file in a pull without a word.
func TestSyncKeepsIgnoredFiles(t *testing.T) {
	t.Run("the remote adds it", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		writeFile(t, filepath.Join(repo, "ssh/my.key"), "mine\n")
		serverPushes(t, w, "ssh/my.key", "theirs\n")
		files := listing(t, repo)
		_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{})
		wantError(t, err, "not in the repo: ssh/my.key")
		same(t, "files", listing(t, repo), files)
	})
	t.Run("a commit here stops tracking it", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		gitIn(t, w, repo, "rm", "-q", "--cached", "bash/.profile")
		writeFile(t, filepath.Join(repo, ".gitignore"), ".profile\n")
		serverPushes(t, w, "new.txt", "n\n")
		files := listing(t, repo)
		_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{Message: "untrack"})
		wantError(t, err, "not in the repo: bash/.profile")
		same(t, "files", listing(t, repo), files)
	})
}

func TestOverlap(t *testing.T) {
	paths := []string{"a/b", "c"}
	for file, want := range map[string]bool{"a/b": true, "a": true, "c/x": true, "a/x": false, "cc": false, "a/": false, "c/": true, "b": false} {
		if got := len(overlap([]string{file}, paths)) == 1; got != want {
			t.Errorf("overlap(%q) = %v, want %v", file, got, want)
		}
	}
}

func TestSyncLeavesAMergeAlone(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	gitIn(t, w, repo, "checkout", "-q", "-b", "side")
	gitIn(t, w, repo, "commit", "-q", "--allow-empty", "-m", "side")
	gitIn(t, w, repo, "checkout", "-q", "main")
	gitIn(t, w, repo, "merge", "-q", "--no-ff", "-m", "merge", "side")
	serverPushes(t, w, "new.txt", "n\n")
	head := out(t, w, repo, "rev-parse", "HEAD")
	_, err := gitOn(w, world.Workbench).Sync(bg, repo, SyncOptions{})
	wantError(t, err, "git pull --no-rebase")
	same(t, "HEAD", out(t, w, repo, "rev-parse", "HEAD"), head)
}

// The same edit on both machines: git leaves the second commit out.
func TestSyncSameChangeOnBoth(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	serverPushes(t, w, "bash/.bashrc", "# same\n")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# same\n")
	same(t, "result", mustSync(t, gitOn(w, world.Workbench), repo, SyncOptions{Message: "x"}), SyncResult{Pulled: 1})
}

func TestIncomingAndOutgoing(t *testing.T) {
	w := mocked(t, "git-conflict")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	gitIn(t, w, repo, "commit", "-q", "-am", "more history")
	if in, err := g.Incoming(bg, repo); err != nil || in != nil {
		t.Errorf("incoming before a fetch = %v, %v", in, err)
	}
	if err := g.Fetch(bg, repo); err != nil {
		t.Fatal(err)
	}
	in, err := g.Incoming(bg, repo)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "incoming", in, []Commit{{out(t, w, w.Remote(), "rev-parse", "main"), "less history on the server", "2026-01-02T03:04:05Z"}})
	outgoing, err := g.Outgoing(bg, repo)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "outgoing", outgoing, []Commit{{out(t, w, repo, "rev-parse", "HEAD"), "more history", out(t, w, repo, "log", "-1", "--format=%cI")}})
}

// gitFiles is every file in .git with its content.
func gitFiles(t *testing.T, repo string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(filepath.Join(repo, ".git"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files[path] = read(t, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestChangesAndDiffOnlyLook(t *testing.T) {
	w := mocked(t, "synced")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "one\ntwo\n")
	gitIn(t, w, repo, "commit", "-q", "-am", "base")
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "one\n2\n3\n")
	if err := os.Rename(filepath.Join(repo, "bash/.profile"), filepath.Join(repo, "bash/.login")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "img"), "\x00\x01")
	writeFile(t, filepath.Join(repo, "staged"), "s\n")
	gitIn(t, w, repo, "add", "staged")
	gitIn(t, w, repo, "rm", "-q", "--cached", "tmux/.tmux.conf") // still on disk, so no change
	profile := read(t, filepath.Join(repo, "bash/.login"))
	lines := strings.Count(profile, "\n")

	before := gitFiles(t, repo)
	stats, err := g.Changes(bg, repo)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "changes", stats, []Stat{
		kept(Stat{Path: "bash/.bashrc", Code: "M", Added: 2, Deleted: 1}, "one\n2\n3\n"),
		kept(Stat{Path: "bash/.login", Code: "?", Added: lines}, profile),
		{Path: "bash/.profile", Code: "D", Deleted: lines},
		kept(Stat{Path: "img", Code: "?", Binary: true}, "\x00\x01"),
		kept(Stat{Path: "staged", Code: "A", Added: 1}, "s\n"),
	})
	for path, want := range map[string]string{
		"bash/.bashrc":  "@@ -1,2 +1,3 @@\n one\n-two\n+2\n+3\n",
		"bash/.login":   "--- /dev/null\n+++ b/bash/.login\n",
		"bash/.profile": "--- a/bash/.profile\n+++ /dev/null\n",
	} {
		text, cut, err := g.Diff(bg, repo, path, 1<<20)
		if err != nil || cut || !strings.Contains(text, want) {
			t.Errorf("diff of %s = %q, %v, %v, want %q in it", path, text, cut, err, want)
		}
	}
	same(t, ".git", gitFiles(t, repo), before)
}

func TestDiffIsCut(t *testing.T) {
	w := mocked(t, "synced")
	g, repo := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	writeFile(t, filepath.Join(repo, "[u]*"), "üü\n")
	writeFile(t, filepath.Join(repo, "ux"), "no\n")
	full, cut, err := g.Diff(bg, repo, "[u]*", 0)
	if err != nil || cut || !strings.HasSuffix(full, "+üü\n") || strings.Contains(full, "ux") {
		t.Fatalf("diff = %q, %v, %v", full, cut, err)
	}
	at := strings.Index(full, "ü")
	for max, want := range map[int]string{len(full): full, at + 2: full[:at+2], at + 1: full[:at]} {
		text, cut, err := g.Diff(bg, repo, "[u]*", max)
		if err != nil || text != want || cut != (max < len(full)) {
			t.Errorf("diff cut at %d = %q, %v, %v, want %q", max, text, cut, err, want)
		}
	}
}

func TestChangesBeforeTheFirstCommit(t *testing.T) {
	w := mocked(t, "synced")
	g, dir := gitOn(w, world.Workbench), filepath.Join(t.TempDir(), "a:b \"c\"")
	if err := g.Init(bg, dir, ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a"), "a\n")
	stats, err := g.Changes(bg, dir)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "changes", stats, []Stat{kept(Stat{Path: "a", Code: "?", Added: 1}, "a\n")})
}

// An edit of the same size, in the instant the index was written, is still seen in the copy.
func TestIndexCopyKeepsItsTime(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "index"), "x")
	when := time.Unix(1_700_000_000, 123456789)
	if err := os.Chtimes(filepath.Join(dir, "index"), when, when); err != nil {
		t.Fatal(err)
	}
	x, err := readIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.write(filepath.Join(dir, "copy")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "copy"))
	if err != nil {
		t.Fatal(err)
	}
	same(t, "time", fi.ModTime().UnixNano(), when.UnixNano())
}

func TestMessage(t *testing.T) {
	cases := []struct{ paths, want string }{
		{"", "update from workbench"},
		{"nvim/a git/b nvim/c", "nvim, git: update from workbench"},
		{"nvim/a git/b tmux/c", "nvim, git, tmux: update from workbench"},
		{"nvim/a git/b tmux/c bash/d andre.yml", "nvim, git, tmux and 2 more: update from workbench"},
		{"a\nb/c", "a b: update from workbench"},
	}
	for _, c := range cases {
		var changes []Stat
		for _, p := range strings.Split(c.paths, " ") {
			if p != "" {
				changes = append(changes, Stat{Path: p})
			}
		}
		same(t, "message", Message(changes, "workbench"), c.want)
	}
}

// TestSyncPushesOnlyWhatWasSeen: another terminal commits before the sync, or while it fetches.
func TestSyncPushesOnlyWhatWasSeen(t *testing.T) {
	setup := func(t *testing.T) (w world.World, repo string, during Git) {
		ownTemp(t)
		w = mocked(t, "synced")
		repo = w.Repo(world.Workbench)
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mac\n")
		return w, repo, wrapped(t, w, `case "$*" in *" fetch "*) if [ ! -e hand ]; then echo k > hand; real add hand; real commit -q -m hand; fi;; esac`)
	}
	t.Run("before", func(t *testing.T) {
		w, repo, _ := setup(t)
		gitIn(t, w, repo, "commit", "-q", "--allow-empty", "-m", "hand")
		g := gitOn(w, world.Workbench)
		_, err := g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "bash/.bashrc"), Push: []Commit{}})
		if !errors.Is(err, ErrChangedSince) {
			t.Errorf("err = %v, want ErrChangedSince", err)
		}
		same(t, "remote", remoteLog(t, w), "demo dotfiles")
		seen, err := g.Outgoing(bg, repo)
		if err != nil || len(seen) != 2 {
			t.Fatalf("to push: %v, %v", seen, err)
		}
		same(t, "pushed", mustSync(t, g, repo, SyncOptions{Reviewed: []Stat{}, Push: seen}).Pushed, 2)
	})
	t.Run("during the fetch", func(t *testing.T) {
		w, repo, g := setup(t)
		res := mustSync(t, g, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "bash/.bashrc"), Push: []Commit{}})
		same(t, "pushed", res.Pushed, 1)
		same(t, "remote", remoteLog(t, w), "x\ndemo dotfiles")
		same(t, "here", out(t, w, repo, "log", "--format=%s"), "hand\nx\ndemo dotfiles")
	})
	t.Run("during the fetch of a pull", func(t *testing.T) {
		w, repo, g := setup(t)
		serverPushes(t, w, "new.txt", "new\n")
		_, err := g.Sync(bg, repo, SyncOptions{Message: "x", Reviewed: reviewed(t, g, repo, "bash/.bashrc"), Push: []Commit{}})
		if !errors.Is(err, ErrChangedSince) {
			t.Errorf("err = %v, want ErrChangedSince", err)
		}
		same(t, "remote", remoteLog(t, w), "server: new.txt\ndemo dotfiles")
		same(t, "here", out(t, w, repo, "log", "--format=%s"), "hand\nx\ndemo dotfiles")
	})
}

// baseOf is Base, which must work; it is a sha256 in hex.
func baseOf(t *testing.T, g Git, repo string) string {
	t.Helper()
	b, err := g.Base(bg, repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 64 || strings.Trim(b, "0123456789abcdef") != "" {
		t.Fatalf("base %q is not a sha256 in hex", b)
	}
	return b
}

// TestBaseChangesWithWhereASyncGoes: Base changes with the branch, its commit and each setting of the
// remotes, and not with a fetch that brings nothing.
func TestBaseChangesWithWhereASyncGoes(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, w world.World, repo string){
		"branch":        func(t *testing.T, w world.World, repo string) { gitIn(t, w, repo, "switch", "-q", "-c", "other") },
		"detached HEAD": func(t *testing.T, w world.World, repo string) { gitIn(t, w, repo, "switch", "-q", "--detach") },
		"commit": func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "commit", "-q", "--allow-empty", "-m", "x")
		},
		"remote url": func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "remote", "set-url", "origin", "/elsewhere")
		},
		"push url": func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "remote", "set-url", "--push", "origin", "/elsewhere")
		},
		"insteadOf": func(t *testing.T, w world.World, repo string) {
			gitIn(t, w, repo, "config", "url./elsewhere/.insteadOf", w.Remote())
		},
		"upstream": func(t *testing.T, w world.World, repo string) { gitIn(t, w, repo, "branch", "--unset-upstream") },
	} {
		t.Run(name, func(t *testing.T) {
			w := mocked(t, "synced")
			repo := w.Repo(world.Workbench)
			g := gitOn(w, world.Workbench)
			before := baseOf(t, g, repo)
			change(t, w, repo)
			if after := baseOf(t, g, repo); after == before {
				t.Errorf("the base is still %s", after)
			}
		})
	}
	t.Run("a fetch that brings nothing", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		g := gitOn(w, world.Workbench)
		before := baseOf(t, g, repo)
		gitIn(t, w, repo, "fetch", "-q")
		same(t, "base", baseOf(t, g, repo), before)
	})
}
