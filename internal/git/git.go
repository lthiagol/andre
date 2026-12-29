// Package git reads, creates and syncs dotfiles repos through the git command. Sync is the only
// thing that commits, rebases or pushes; nothing here switches branches or forces a push.
//
// One limit: a pull is written by git, which first checks that no file was edited and then writes
// them one by one. A file saved in between is overwritten, and nothing says so. That takes
// milliseconds, but as long as the filters do in a repo with slow ones, such as git-lfs.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// ErrNoGit is returned when the git command is not on the PATH.
var ErrNoGit = errors.New("git is not installed: install it, then try again")

// Git runs the git command. Env is the whole environment of each command; nil means the
// process's own.
type Git struct{ Env []string }

// Clone copies the repo at url into dir. dir must be missing or empty; a failed clone leaves dir
// and its parents as they were.
func (g Git) Clone(ctx context.Context, url, dir string) error {
	if err := g.CheckClone(url, dir); err != nil {
		return err
	}
	return stage(dir, func(tmp string) error {
		_, stderr, err := g.run(ctx, "", "clone", "-q", "--", url, tmp)
		if err != nil {
			return failure("clone "+remoteWithoutUser(url)+" into "+dir, err, stderr, url)
		}
		return nil
	})
}

// Init makes a repo in dir, on branch main. dir is made when missing and must be empty when it
// exists; a failed init leaves dir and its parents as they were. With remote, that URL becomes
// origin; nothing is fetched.
func (g Git) Init(ctx context.Context, dir, remote string) error {
	if err := g.CheckInit(dir, remote); err != nil {
		return err
	}
	return stage(dir, func(tmp string) error {
		if _, stderr, err := g.run(ctx, tmp, "init", "-q", "-b", "main"); err != nil {
			return failure("init "+dir, err, stderr, "")
		}
		if remote != "" {
			if _, stderr, err := g.run(ctx, tmp, "remote", "add", "origin", remote); err != nil {
				return failure("init "+dir+": origin", err, stderr, remote)
			}
		}
		return nil
	})
}

// CheckClone is what Clone refuses before it does anything. It writes nothing.
func (g Git) CheckClone(url, dir string) error {
	if strings.HasPrefix(url, "-") || strings.HasPrefix(dir, "-") {
		return fmt.Errorf("clone %s: a URL or folder that starts with - is refused", remoteWithoutUser(url))
	}
	return g.checkTarget(dir)
}

// CheckInit is what Init refuses before it does anything. It writes nothing.
func (g Git) CheckInit(dir, remote string) error {
	if strings.HasPrefix(dir, "-") || strings.HasPrefix(remote, "-") {
		return fmt.Errorf("init %s: a URL or folder that starts with - is refused", dir)
	}
	return g.checkTarget(dir)
}

func (g Git) checkTarget(dir string) error {
	if _, err := g.lookPath(); err != nil {
		return err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	_, _, _, err = emptyTarget(abs)
	return err
}

// stage runs work in a new folder beside dir's folder, and moves that folder to dir only when
// work succeeds. A failure leaves dir and its parents as they were.
func stage(dir string, work func(tmp string) error) error {
	abs, err := filepath.Abs(dir) // also takes off a trailing slash
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	path, perm, existed, err := emptyTarget(abs)
	if err != nil {
		return err
	}
	made, err := makeParents(path)
	if err != nil {
		return fmt.Errorf("%s: %w", dir, err)
	}
	tmp, err := os.MkdirTemp(filepath.Dir(path), ".andre-*")
	if err != nil {
		removeFolders(made)
		return fmt.Errorf("%s: %w", dir, err)
	}
	fail := func(err error) error {
		os.RemoveAll(tmp)
		removeFolders(made)
		return err
	}
	// The temp folder is private. The repo gets the mode the folder had, or a new folder's.
	repo := filepath.Join(tmp, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		return fail(fmt.Errorf("%s: %w", dir, err))
	}
	if existed {
		if err := os.Chmod(repo, perm); err != nil {
			return fail(fmt.Errorf("%s: %w", dir, err))
		}
	}
	if err := work(repo); err != nil {
		return fail(err)
	}
	if existed {
		// Remove refuses a folder that something filled meanwhile.
		if err := os.Remove(path); err != nil {
			return fail(fmt.Errorf("%s: %w", dir, err))
		}
	}
	if err := os.Rename(repo, path); err != nil {
		if existed {
			os.Mkdir(path, perm) // put the empty folder back
		}
		return fail(fmt.Errorf("%s: moving the new folder into place: %w", dir, err))
	}
	os.Remove(tmp)
	return nil
}

// emptyTarget is the folder that dir names: dir itself, or the folder a symlink points to. It is
// an error when that folder holds anything. existed is false when dir is missing.
func emptyTarget(dir string) (path string, perm fs.FileMode, existed bool, err error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return dir, 0, false, nil
	}
	if err != nil {
		return "", 0, false, fmt.Errorf("%s: %w", dir, err)
	}
	path = dir
	if fi.Mode()&fs.ModeSymlink != 0 {
		if path, err = filepath.EvalSymlinks(dir); err != nil {
			return "", 0, false, fmt.Errorf("%s: %w", dir, err)
		}
		if fi, err = os.Stat(path); err != nil {
			return "", 0, false, fmt.Errorf("%s: %w", dir, err)
		}
	}
	if !fi.IsDir() {
		return "", 0, false, fmt.Errorf("%s is not a folder", dir)
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", 0, false, fmt.Errorf("%s: %w", dir, err)
	}
	if len(entries) > 0 {
		return "", 0, false, fmt.Errorf("%s is not empty: choose an empty or new folder", dir)
	}
	return path, fi.Mode().Perm(), true, nil
}

// makeParents makes the folders above path that are missing. It returns them, topmost first, for
// removeFolders.
func makeParents(path string) ([]string, error) {
	var missing []string // nearest first
	for p := filepath.Dir(path); ; p = filepath.Dir(p) {
		_, err := os.Stat(p)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, p)
	}
	var made []string
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0o755); err != nil {
			removeFolders(made)
			return nil, err
		}
		made = append(made, missing[i])
	}
	return made, nil
}

// removeFolders removes the folders makeParents made, deepest first. It stops at the first one
// that holds anything.
func removeFolders(made []string) {
	for i := len(made) - 1; i >= 0; i-- {
		if os.Remove(made[i]) != nil {
			return
		}
	}
}

// run runs git with args in dir ("" is the process's folder). It returns stdout and stderr,
// and the error from the command: an *exec.ExitError when git ran and failed.
func (g Git) run(ctx context.Context, dir string, args ...string) ([]byte, string, error) {
	return g.runWith(ctx, dir, nil, killGroup, args...)
}

// killGroup stops git and everything it started, at once.
func killGroup(pid int) error { return syscall.Kill(-pid, syscall.SIGKILL) }

// runWith is run with more environment variables, and its own way to stop git on a cancel.
func (g Git) runWith(ctx context.Context, dir string, env []string, stop func(pid int) error, args ...string) ([]byte, string, error) {
	bin, err := g.lookPath()
	if err != nil {
		return nil, "", err
	}
	// --no-pager and the env keep a user's settings out of the output; stdin stays closed.
	// Its own session has no terminal for ssh to prompt on, and a process group that a cancel
	// kills with everything git started.
	cmd := exec.CommandContext(ctx, bin, append([]string{"--no-pager"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(g.environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return stop(cmd.Process.Pid) }
	// Bounds the wait for a pipe that a process outside the group still holds open.
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // git did its work; a process that a hook left behind still holds its output open
	}
	return stdout.Bytes(), stderr.String(), err
}

// environ is Env without the variables that point git at another repo, with the ones andre
// needs: no prompts, English messages.
func (g Git) environ() []string {
	base := g.Env
	if base == nil {
		base = os.Environ()
	}
	drop := []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_TERMINAL_PROMPT", "LC_ALL", "GIT_PAGER"}
	env := make([]string, 0, len(base)+4)
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(drop, key) {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_PAGER=cat")
}

// lookPath finds git on the PATH of Env, which is the one the command will see.
func (g Git) lookPath() (string, error) {
	path := os.Getenv("PATH")
	if g.Env != nil {
		path = ""
		for _, kv := range g.Env {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok {
				path = v
			}
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, "git")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", ErrNoGit
}

// failure is the error for a git command that did not work. Its line is git's fatal: or error:
// line, else the first line that is not a warning or hint. url is the one git was given, if any.
func failure(what string, err error, stderr string, url string) error {
	if errors.Is(err, ErrNoGit) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", what, err)
	}
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	line := ""
	said := "" // the last line before git's own that is not a remark
	for _, l := range lines {
		low := strings.ToLower(l)
		if strings.HasPrefix(low, "fatal:") || strings.HasPrefix(low, "error:") {
			line = l
			if said != "" && strings.Contains(low, "could not read from remote repository") {
				line = said // ssh gives the reason, such as "Permission denied", just before git gives up
			}
			break
		}
		if !strings.HasPrefix(low, "warning:") && !strings.HasPrefix(low, "hint:") {
			said = l
		}
	}
	if line == "" {
		line = said
	}
	if line == "" {
		line = err.Error()
	}
	return fmt.Errorf("%s: %s", what, redact(line, url))
}

// hostPort is the host and optional port that starts a URL with no user name, up to its path.
var hostPort = regexp.MustCompile(`^[^/:@]+(:[0-9]+)?(/|$)`)

// urlToken is a URL as it appears in git's messages: up to a space or a quote.
var urlToken = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s'"]*`)

// cleanURL is a URL without its user name, password, query or fragment. A password may hold a /
// or a space, so everything up to the last @ goes, unless what precedes it is host:port/path.
func cleanURL(u string) string {
	i := strings.Index(u, "://")
	if i < 0 {
		return u
	}
	scheme, rest := u[:i+3], u[i+3:]
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		if pre := rest[:at]; !strings.Contains(pre, "/") || !hostPort.MatchString(pre) {
			rest = rest[at+1:]
		}
	}
	if q := strings.IndexAny(rest, "?#"); q >= 0 {
		rest = rest[:q]
	}
	return scheme + rest
}

// redact removes user names and passwords from the URLs in text. Each of known, the URLs that
// were passed to git, is cleaned whole first, so a password with a space in it goes too.
func redact(text string, known ...string) string {
	for _, u := range known {
		if u != "" {
			text = strings.ReplaceAll(text, u, remoteWithoutUser(u))
		}
	}
	return urlToken.ReplaceAllStringFunc(text, cleanURL)
}

// RemoteWithoutUser is a URL without the user name and password it may hold, for a message that
// people read.
func RemoteWithoutUser(url string) string { return remoteWithoutUser(url) }

// remoteWithoutUser is a remote's URL without its user name or password, with or without a scheme.
func remoteWithoutUser(url string) string {
	if strings.Contains(url, "://") {
		return cleanURL(url)
	}
	// scp-like form: [user@]host:path. A : before the @ is a password, of a URL whose scheme was forgotten.
	if at := strings.LastIndex(url, "@"); at >= 0 && !strings.ContainsAny(url[:1], "/.~") &&
		(strings.Contains(url[:at], ":") || strings.Contains(url[at:], ":") && !strings.Contains(url[:at], "/")) {
		return url[at+1:]
	}
	return url
}
