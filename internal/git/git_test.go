package git

import (
	"context"
	"errors"
	"fmt"
	"net"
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

// mocked builds a scenario of the mocked world in a temp folder.
func mocked(t *testing.T, scenario string) world.World {
	t.Helper()
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// gitRun runs the real git in dir with the world's environment and an identity for commits.
func gitRun(w world.World, dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(w.Env("none", ""),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// gitIn is gitRun for steps that must work.
func gitIn(t *testing.T, w world.World, dir string, args ...string) {
	t.Helper()
	if out, err := gitRun(w, dir, args...); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// writeFile makes path with text, and its folders.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRedact(t *testing.T) {
	cases := map[string]string{
		"https://demo:s3cret@example.com/me/dots.git":          "https://example.com/me/dots.git",
		"ssh://git@example.com/me/dots.git":                    "ssh://example.com/me/dots.git",
		"https://u:p@ss@host/x":                                "https://host/x",
		"fatal: unable to access 'https://u:p@host/x': Failed": "fatal: unable to access 'https://host/x': Failed",
		"https://example.com/a@b":                              "https://example.com/a@b",
		"/home/me/remote.git":                                  "/home/me/remote.git",
		"https://u:SEC/RET@127.0.0.1:1/x":                      "https://127.0.0.1:1/x",
		"https://127.0.0.1:1/x?access_token=SECRET":            "https://127.0.0.1:1/x",
		"https://h/x#SECRET":                                   "https://h/x",
		"https://h:8443/a@b":                                   "https://h:8443/a@b",
	}
	for in, want := range cases {
		if got := redact(in); got != want {
			t.Errorf("redact(%q) = %q, want %q", in, got, want)
		}
	}
}

// A password with a space in it is only cleaned when the URL that git was given is known.
func TestRedactKnownURL(t *testing.T) {
	got := redact("fatal: unable to access 'https://u:SEC RET@h/x/': Failed", "https://u:SEC RET@h/x")
	want := "fatal: unable to access 'https://h/x/': Failed"
	if got != want {
		t.Errorf("redact = %q, want %q", got, want)
	}
}

// A URL that was passed to git is cleaned in what git says, also without a scheme.
func TestRedactAKnownURLWithoutAScheme(t *testing.T) {
	if got := redact("fatal: 'me:pw@h/x.git' is gone", "me:pw@h/x.git"); got != "fatal: 'h/x.git' is gone" {
		t.Errorf("%q", got)
	}
}

func TestRemoteWithoutUser(t *testing.T) {
	cases := map[string]string{
		"https://demo:s3cret@example.com/me/dots.git": "https://example.com/me/dots.git",
		"git@example.com:me/dots.git":                 "example.com:me/dots.git",
		"/home/me/remote.git":                         "/home/me/remote.git",
		"https://u:SEC/RET@127.0.0.1:1/x":             "https://127.0.0.1:1/x",
		"https://u:SEC RET@h/x":                       "https://h/x",
		"u:SEC/RET@h:x":                               "h:x",
		"https://h/x?token=S#frag":                    "https://h/x",
		"me:pw@h/x.git":                               "h/x.git", "./a:b@c": "./a:b@c",
		"https://h:8443/a@b": "https://h:8443/a@b",
	}
	for in, want := range cases {
		if got := remoteWithoutUser(in); got != want {
			t.Errorf("remoteWithoutUser(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCloneIntoMissingFolder(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	dst := filepath.Join(t.TempDir(), "new", "dots")
	if err := g.Clone(context.Background(), w.Remote(), dst); err != nil {
		t.Fatal(err)
	}
	s, err := g.Status(context.Background(), dst)
	if err != nil {
		t.Fatal(err)
	}
	want := Status{Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote()}
	if s.Repo != want.Repo || s.Branch != want.Branch || s.Upstream != want.Upstream || s.Remote != want.Remote || len(s.Changes) != 0 {
		t.Errorf("status after clone = %+v, want %+v", s, want)
	}
	if _, err := os.Stat(filepath.Join(dst, "bash", ".bashrc")); err != nil {
		t.Errorf("clone did not bring the files: %v", err)
	}
}

func TestCloneIntoEmptyFolder(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	dst := t.TempDir()
	if err := g.Clone(context.Background(), w.Remote(), dst); err != nil {
		t.Fatal(err)
	}
	if s, _ := g.Status(context.Background(), dst); !s.Repo {
		t.Errorf("empty folder after clone: Repo = false")
	}
}

func TestCloneRefusesFolderWithFiles(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	dst := t.TempDir()
	writeFile(t, filepath.Join(dst, "keep.txt"), "mine\n")
	if err := g.Clone(context.Background(), w.Remote(), dst); err == nil {
		t.Fatal("clone into a folder with files: no error")
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "keep.txt")); string(data) != "mine\n" {
		t.Errorf("keep.txt = %q, want it untouched", data)
	}
	if _, err := os.Stat(filepath.Join(dst, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a .git was made in a folder with files: %v", err)
	}
}

func TestCloneFailureLeavesNothing(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	missing := filepath.Join(w.Dir, "no-such.git")

	gone := filepath.Join(t.TempDir(), "dots")
	if err := g.Clone(context.Background(), missing, gone); err == nil {
		t.Fatal("clone from a missing remote: no error")
	}
	if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("failed clone left %s behind: %v", gone, err)
	}

	empty := t.TempDir()
	if err := g.Clone(context.Background(), missing, empty); err == nil {
		t.Fatal("clone from a missing remote into an empty folder: no error")
	}
	entries, err := os.ReadDir(empty)
	if err != nil || len(entries) != 0 {
		t.Errorf("failed clone changed the empty folder: %v, %d entries", err, len(entries))
	}
}

func TestCloneAndInitRefuseDashes(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	ctx := context.Background()
	dst := filepath.Join(t.TempDir(), "dots")
	if err := g.Clone(ctx, "-oops", dst); err == nil || !strings.Contains(err.Error(), "starts with -") {
		t.Errorf("clone from a URL with a dash: err = %v", err)
	}
	if err := g.Clone(ctx, w.Remote(), "-dots"); err == nil || !strings.Contains(err.Error(), "starts with -") {
		t.Errorf("clone into a dash folder: err = %v", err)
	}
	if err := g.Init(ctx, "-dots", ""); err == nil || !strings.Contains(err.Error(), "starts with -") {
		t.Errorf("init in a dash folder: err = %v", err)
	}
	if err := g.Init(ctx, dst, "-oops"); err == nil || !strings.Contains(err.Error(), "starts with -") {
		t.Errorf("init with a dash remote: err = %v", err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("refused init left %s behind: %v", dst, err)
	}
}

func TestInitMakesRepoOnMain(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	ctx := context.Background()
	dst := filepath.Join(t.TempDir(), "dots")
	if err := g.Init(ctx, dst, "https://example.com/me/dots.git"); err != nil {
		t.Fatal(err)
	}
	s, err := g.Status(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	want := Status{Repo: true, Branch: "main", Remote: "https://example.com/me/dots.git"}
	if s.Repo != want.Repo || s.Branch != want.Branch || s.Upstream != "" || s.Remote != want.Remote || len(s.Changes) != 0 {
		t.Errorf("status after init = %+v, want %+v", s, want)
	}
}

func TestInitWithoutRemoteHasNone(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	dst := t.TempDir()
	if err := g.Init(context.Background(), dst, ""); err != nil {
		t.Fatal(err)
	}
	if s, _ := g.Status(context.Background(), dst); s.Remote != "" {
		t.Errorf("remote = %q, want none", s.Remote)
	}
}

func TestInitRefusesFolderWithFiles(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	dst := t.TempDir()
	writeFile(t, filepath.Join(dst, "keep.txt"), "mine\n")
	if err := g.Init(context.Background(), dst, ""); err == nil {
		t.Fatal("init in a folder with files: no error")
	}
	if _, err := os.Stat(filepath.Join(dst, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a .git was made in a folder with files: %v", err)
	}
}

func TestMissingGitIsErrNoGit(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: []string{"PATH=" + t.TempDir(), "HOME=" + w.Home(world.Workbench)}}
	ctx := context.Background()
	gone := filepath.Join(t.TempDir(), "dots")

	if _, err := g.Status(ctx, w.Repo(world.Workbench)); !errors.Is(err, ErrNoGit) {
		t.Errorf("status: err = %v, want ErrNoGit", err)
	}
	if err := g.Clone(ctx, w.Remote(), gone); !errors.Is(err, ErrNoGit) {
		t.Errorf("clone: err = %v, want ErrNoGit", err)
	}
	if err := g.Init(ctx, gone, ""); !errors.Is(err, ErrNoGit) {
		t.Errorf("init: err = %v, want ErrNoGit", err)
	}
	if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("init without git left %s behind: %v", gone, err)
	}
}

func TestErrorsHideCredentials(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	url := "https://demo:s3cret@127.0.0.1:1/dots.git"
	err := g.Clone(context.Background(), url, filepath.Join(t.TempDir(), "dots"))
	if err == nil {
		t.Fatal("clone from a closed port: no error")
	}
	if strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "127.0.0.1:1/dots.git") {
		t.Errorf("error = %q, want the URL with no user name or password", err)
	}
}

func TestErrorsHideEveryCredential(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	for _, url := range []string{
		"https://demo:s3cret/x@127.0.0.1:1/dots.git",
		"https://demo:s3cret x@127.0.0.1:1/dots.git",
		"https://127.0.0.1:1/dots.git?token=s3cret",
		"https://127.0.0.1:1/dots.git#s3cret",
	} {
		err := g.Clone(context.Background(), url, filepath.Join(t.TempDir(), "dots"))
		if err == nil {
			t.Fatalf("clone from %q: no error", url)
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("error for %q shows the secret: %v", url, err)
		}
	}
}

// silentServer listens on localhost and holds every connection without answering, until the
// test ends.
func silentServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		ln.Close()
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				<-done
				c.Close()
			}()
		}
	}()
	return "http://" + ln.Addr().String() + "/dots.git"
}

// within runs f and fails the test when it takes longer than limit.
func within(t *testing.T, limit time.Duration, f func() error) error {
	t.Helper()
	res := make(chan error, 1)
	go func() { res <- f() }()
	select {
	case err := <-res:
		return err
	case <-time.After(limit):
		t.Fatalf("the call took over %v: a cancel must not wait for git's children", limit)
		return nil
	}
}

func TestCancelLeavesNothingAndReturns(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	url := silentServer(t)

	t.Run("missing folder and its parents", func(t *testing.T) {
		root := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()
		err := within(t, 5*time.Second, func() error { return g.Clone(ctx, url, filepath.Join(root, "a", "b", "dots")) })
		if err == nil {
			t.Fatal("cancelled clone: no error")
		}
		if entries, _ := os.ReadDir(root); len(entries) != 0 {
			t.Errorf("cancelled clone left %d entries in %s", len(entries), root)
		}
	})

	t.Run("empty folder", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()
		err := within(t, 5*time.Second, func() error { return g.Clone(ctx, url, dir) })
		if err == nil {
			t.Fatal("cancelled clone: no error")
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("cancelled clone left %d entries in the empty folder", len(entries))
		}
		if err := g.Clone(context.Background(), w.Remote(), dir); err != nil {
			t.Errorf("retry after the cancel: %v", err)
		}
	})
}

// A repo folder is as open as any new folder, or as the empty one it replaces.
func TestInitKeepsFolderModes(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	plain := filepath.Join(t.TempDir(), "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(plain)
	if err != nil {
		t.Fatal(err)
	}
	private := t.TempDir()
	if err := os.Chmod(private, 0o711); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]os.FileMode{
		filepath.Join(t.TempDir(), "new") + "/": fi.Mode().Perm(),
		private + "/":                           0o711,
	} {
		if err := g.Init(context.Background(), dir, ""); err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v (%v), want %v", dir, fi.Mode().Perm(), err, want)
		}
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Clean(dir)), ".andre-*")); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	}
}

// A clone that worked stays, also when something git started holds its output open.
func TestCloneSurvivesABackgroundHelper(t *testing.T) {
	bin := t.TempDir()
	writeFile(t, filepath.Join(bin, "git"), "#!/bin/sh\nfor dir; do :; done\nmkdir -p \"$dir/.git\"\nsleep 4 &\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "dots")
	if err := (Git{Env: []string{"PATH=" + bin + ":" + os.Getenv("PATH")}}).Clone(context.Background(), "x", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Error(err)
	}
}

// Git starts helpers, such as ssh, which must not go on after a cancel.
func TestCancelStopsGitsHelpers(t *testing.T) {
	bin := t.TempDir()
	pidFile := filepath.Join(bin, "pid")
	writeFile(t, filepath.Join(bin, "git"), "#!/bin/sh\nsleep 60 &\necho $! > "+pidFile+".new\nmv "+pidFile+".new "+pidFile+"\nwait\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- Git{Env: []string{"PATH=" + bin + ":" + os.Getenv("PATH")}}.Clone(ctx, "x", filepath.Join(t.TempDir(), "dots"))
	}()
	deadline := time.Now().Add(5 * time.Second)
	pid := 0
	for pid == 0 {
		if data, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	for syscall.Kill(pid, 0) == nil && !zombie(pid) {
		if time.Now().After(deadline) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("the helper still runs after the cancel")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// zombie says whether a killed process only waits to be collected, as in a container without init.
func zombie(pid int) bool {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return strings.Contains(string(data), ") Z ")
}

func TestCloneCheckoutFailureLeavesNothing(t *testing.T) {
	w := mocked(t, "synced")
	src := t.TempDir()
	gitIn(t, w, src, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(src, ".gitattributes"), "*.txt filter=broken\n")
	writeFile(t, filepath.Join(src, "a.txt"), "a\n")
	gitIn(t, w, src, "add", ".")
	gitIn(t, w, src, "commit", "-q", "-m", "init")

	// A smudge filter that fails and is required: git fails at checkout, after the fetch.
	env := append(w.Env(world.Workbench, ""),
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=filter.broken.smudge", "GIT_CONFIG_VALUE_0=false",
		"GIT_CONFIG_KEY_1=filter.broken.required", "GIT_CONFIG_VALUE_1=true")
	root := t.TempDir()
	err := Git{Env: env}.Clone(context.Background(), src, filepath.Join(root, "a", "b", "dots"))
	if err == nil {
		t.Fatal("clone with a failing checkout: no error")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("failed checkout left %d entries in %s", len(entries), root)
	}
}

func TestCloneIntoSymlinkedFolder(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "dots")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := g.Clone(context.Background(), w.Remote(), link); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v, %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(target, ".git")); err != nil {
		t.Errorf("clone did not reach the folder the link points to: %v", err)
	}
}

// A git that fails on "remote add", so Init fails after it made the repo.
func failingRemoteAdd(t *testing.T, w world.World) []string {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$*\" in *\"remote add\"*) echo \"fatal: refused\" >&2; exit 1;; esac\n" +
		"exec " + realGit + " \"$@\"\n"
	writeFile(t, filepath.Join(bin, "git"), script)
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return w.Env(world.Workbench, bin)
}

func TestInitFailureLeavesNothing(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: failingRemoteAdd(t, w)}
	ctx := context.Background()

	t.Run("empty folder", func(t *testing.T) {
		dir := t.TempDir()
		if err := g.Init(ctx, dir, "https://example.com/me/dots.git"); err == nil {
			t.Fatal("init with a failing remote add: no error")
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("failed init left %d entries in the empty folder", len(entries))
		}
	})

	t.Run("missing folder and its parents", func(t *testing.T) {
		root := t.TempDir()
		if err := g.Init(ctx, filepath.Join(root, "p", "q", "dots"), "https://example.com/me/dots.git"); err == nil {
			t.Fatal("init with a failing remote add: no error")
		}
		if entries, _ := os.ReadDir(root); len(entries) != 0 {
			t.Errorf("failed init left %d entries in %s", len(entries), root)
		}
	})
}

func TestFailureLine(t *testing.T) {
	cases := map[string]string{
		"Warning: Permanently added 'h' (ED25519) to the list of known hosts.\ngit@h: Permission denied (publickey).\n": "git@h: Permission denied (publickey).",
		"warning: a\nhint: b\nfatal: Could not read from remote repository.\n":                                          "fatal: Could not read from remote repository.",
		"Warning: new host\ngit@h: Permission denied (publickey).\nfatal: Could not read from remote repository.\n":     "git@h: Permission denied (publickey).",
		"@@@@@@\n@ WARNING: CHANGED! @\nHost key verification failed.\nfatal: Could not read from remote repository.\n": "Host key verification failed.",
		"Cloning into 'x'...\nfatal: repository 'x' not found\n":                                                        "fatal: repository 'x' not found",
		"error: pack-objects died\n": "error: pack-objects died",
		"warning: only this\n":       "exit status 128",
	}
	for stderr, want := range cases {
		err := failure("x", errors.New("exit status 128"), stderr, "")
		if err.Error() != "x: "+want {
			t.Errorf("failure for %q = %q, want %q", stderr, err, "x: "+want)
		}
	}
}

// A stand-in ssh records its own session id and its parent's pid, then fails the way ssh does
// when no key works and the host is new: with a warning first.
func fakeSSH(t *testing.T, w world.World) ([]string, string) {
	t.Helper()
	bin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "ssh-ran")
	script := "#!/bin/sh\n" +
		"read -r stat < /proc/$$/stat\n" +
		"set -- $stat\n" +
		"echo \"$6 $4\" > " + marker + "\n" +
		"echo \"Warning: Permanently added 'h' (ED25519) to the list of known hosts.\" >&2\n" +
		"echo \"git@h: Permission denied (publickey).\" >&2\n" +
		"exit 255\n"
	writeFile(t, filepath.Join(bin, "ssh"), script)
	if err := os.Chmod(filepath.Join(bin, "ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return w.Env(world.Workbench, bin), marker
}

// ssh must not share git's terminal: git runs in its own session, so ssh has that session too.
func TestSSHRunsInGitsSession(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("reads the session from /proc, so it needs Linux")
	}
	w := mocked(t, "synced")
	env, marker := fakeSSH(t, w)
	cloneErr := Git{Env: env}.Clone(context.Background(), "git@127.0.0.1:x/y.git", filepath.Join(t.TempDir(), "dots"))
	if cloneErr == nil {
		t.Fatal("clone over a failing ssh: no error")
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("ssh did not run: %v", err)
	}
	if f := strings.Fields(string(data)); len(f) != 2 || f[0] != f[1] {
		t.Errorf("ssh session and parent = %q, want the same id: git leads its own session", data)
	}
	if !strings.Contains(cloneErr.Error(), "Permission denied (publickey)") || strings.Contains(cloneErr.Error(), "Warning") {
		t.Errorf("error = %v, want ssh's reason and not the warning", cloneErr)
	}
}
