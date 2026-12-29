package git

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A pull with commits here replays them in a temp folder, a worktree of its own, where a conflict
// or a cancel costs nothing. Only its result touches the user's files, in one `git read-tree`
// that refuses to write over an edit, and then the branch follows. The journal says what was
// underway, so that the next sync can finish or undo it after a kill. When the user moved on
// since, it does neither.

// replayPrefix starts the name of each temp folder of a replay.
const replayPrefix = "andre-replay-"

// UpdateSubmodules is the command that brings the submodules to where a pull moved them.
const UpdateSubmodules = "git submodule update --init"

// underway is a part of a sync that a kill would leave half done.
type underway struct {
	Folder   string                 // of the replay
	Commit   bool                   // a commit on top of Old: the index follows it
	Index    string                 // the tree of the user's index before that commit
	Old, New string                 // New is set while the files and the branch go from Old to it
	Written  bool                   // the files and the index are at New
	Branch   string                 // full ref
	Behind   int                    // the remote's commits in New
	Modes    map[string]fs.FileMode // of the files to change, before that
}

// journal is a file in the git folder. Its lock keeps a second andre out, and ends with the process.
type journal struct{ file *os.File }

func openJournal(gitDir string) (journal, error) {
	f, err := os.OpenFile(filepath.Join(gitDir, "andre-sync"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return journal{}, err
	}
	// A file system without locks still syncs.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		f.Close()
		return journal{}, errors.New("another andre is syncing this repo: wait until it is done, then sync again")
	}
	return journal{f}, nil
}

func (j journal) close() { j.file.Close() }

func (j journal) save(u underway) error {
	data, err := json.Marshal(u)
	if err != nil {
		return err
	}
	// Never empty in between: a kill there would hide what is underway.
	if _, err := j.file.WriteAt(data, 0); err != nil {
		return err
	}
	if err := j.file.Truncate(int64(len(data))); err != nil {
		return err
	}
	return j.file.Sync()
}

func (j journal) clear() { j.file.Truncate(0) }

// read is what a killed sync left. A half-written entry is none: it is saved before the work.
func (j journal) read() (u underway, ok bool, err error) {
	if _, err := j.file.Seek(0, io.SeekStart); err != nil {
		return u, false, err
	}
	data, err := io.ReadAll(j.file)
	if err != nil {
		return u, false, err
	}
	// Only the first value: a kill can leave the end of a longer entry behind it.
	return u, json.NewDecoder(bytes.NewReader(data)).Decode(&u) == nil, nil
}

// waitForIndex waits a moment for another git to finish, and says what to do about a lock that a
// killed one left.
func waitForIndex(ctx context.Context, gitDir string) error {
	lock := filepath.Join(gitDir, "index.lock")
	for deadline := time.Now().Add(time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Lstat(lock); err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("another git is at work here, or one was killed and left its lock. When no git runs any more, remove %s, then sync again", lock)
		}
	}
}

// recover finishes or undoes what a killed sync left. A pull that it finishes counts in res.
func (g Git) recover(ctx context.Context, dir string, j journal, backup string, res *SyncResult) error {
	u, ok, err := j.read()
	if err != nil || !ok {
		return err
	}
	if u.Folder != "" {
		if err := g.removeReplay(ctx, dir, u.Folder); err != nil {
			return err
		}
	}
	switch {
	case u.Commit:
		now, err := g.head(ctx, dir)
		if err != nil {
			return err
		}
		parent, err := g.hash(ctx, dir, "HEAD^")
		if err != nil {
			return err
		}
		if now != u.Old && parent == u.Old {
			// Only what is as it was then: the user may have staged more since.
			since, err := g.staged(ctx, dir, u.Index)
			if err != nil {
				return err
			}
			if err := g.indexFollows(ctx, dir, u.Old, now, since); err != nil {
				return err
			}
		}
	case u.New != "":
		moved, _, err := g.settle(ctx, dir, u, j, backup, res)
		if err != nil {
			return fmt.Errorf("an earlier sync was stopped in its pull, and that cannot be undone: %w", err)
		}
		if moved {
			if err := g.pulled(ctx, dir, u, res); err != nil {
				return err
			}
		}
	}
	j.clear()
	return nil
}

// pull puts the commits here on top of onto and brings the files along. When that fails, the
// branch and the files are as they were, or the error says what is not. res.Committed follows its
// commit.
func (g Git) pull(ctx context.Context, dir, gitDir, old, onto, branch string, behind int, r remote, j journal, backup string, res *SyncResult) (tip string, err error) {
	if err := g.canRebase(ctx, dir, onto); err != nil {
		return "", err
	}
	ahead, err := g.count(ctx, dir, onto+".."+old)
	if err != nil {
		return "", err
	}
	u := underway{Old: old, New: onto, Branch: "refs/heads/" + branch, Behind: behind}
	if ahead > 0 {
		if u.New, err = g.replay(ctx, dir, gitDir, old, onto, r, j); err != nil {
			return "", err
		}
	}
	if err := g.move(ctx, dir, u, j, backup, res); err != nil {
		return "", err
	}
	if res.Committed != "" && ahead > 0 {
		res.Committed, err = g.follow(context.WithoutCancel(ctx), dir, res.Committed, u.New)
	}
	return u.New, err
}

// replay rebases old onto onto in a temp folder and returns the new tip.
func (g Git) replay(ctx context.Context, dir, gitDir, old, onto string, r remote, j journal) (tip string, err error) {
	folder, err := os.MkdirTemp("", replayPrefix+"*")
	if err != nil {
		return "", err
	}
	if err := j.save(underway{Folder: folder}); err != nil {
		os.Remove(folder)
		return "", err
	}
	defer func() {
		undo, cancel := undoContext(ctx)
		defer cancel()
		if rmErr := g.removeReplay(undo, dir, folder); rmErr == nil {
			j.clear()
		} else if err == nil {
			err = rmErr
		}
	}()
	// Without its files yet: the filters need the settings below.
	if _, stderr, err := g.write(ctx, dir, "worktree", "add", "-q", "--detach", "--no-checkout", folder, old); err != nil {
		return "", stepError("prepare the pull", err, stderr)
	}
	settings, err := g.asIn(ctx, dir, gitDir, folder)
	if err != nil {
		return "", err
	}
	in := func(args ...string) (string, error) {
		_, stderr, err := g.runWith(ctx, folder, append(settings, "GPG_TTY="), stopGroup, args...)
		return stderr, err
	}
	if stderr, err := in("-c", "submodule.recurse=false", "reset", "-q", "--hard"); err != nil {
		return "", stepError("prepare the pull", err, stderr)
	}
	// The user's settings must not stash files, move other branches or fold commits.
	stderr, err := in("-c", "rebase.autoStash=false", "-c", "rebase.updateRefs=false", "-c", "rebase.autoSquash=false",
		"-c", "rerere.autoUpdate=false", "-c", "submodule.recurse=false", "-c", "maintenance.auto=false",
		"rebase", "-q", "--merge", onto)
	if err != nil {
		if ctx.Err() == nil {
			// Not git diff: that can write the index, which runs a hook.
			files, listErr := g.names(ctx, folder, "diff-files", "--name-only", "--no-renames", "--diff-filter=U", "-z")
			if listErr == nil && len(files) > 0 {
				open, _ := g.open(ctx, dir) // the conflict matters more than a failure here
				return "", ConflictError{Files: files, Pull: r.pull(), Open: open}
			}
		}
		return "", commitError("rebase", err, stderr)
	}
	return g.head(ctx, folder)
}

// asIn makes git in folder, a fresh worktree of the repo at dir, act as it does in dir, and
// returns the environment for that. Of the hooks only those that shape a commit message run: any
// other could take folder, which is soon gone, for the repo, and link the home to it.
func (g Git) asIn(ctx context.Context, dir, gitDir, folder string) ([]string, error) {
	// A setting included by gitdir: or onbranch: may be missing there, such as another identity.
	read := func(at string) (keys []string, values map[string][]string, err error) {
		out, stderr, err := g.run(ctx, at, "config", "--list", "-z")
		if err != nil {
			return nil, nil, stepError("read the git config", err, stderr)
		}
		values = map[string][]string{}
		for _, kv := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
			key, value, ok := strings.Cut(kv, "\n")
			if !ok {
				value = "true"
			}
			if values[key] == nil {
				keys = append(keys, key)
			}
			values[key] = append(values[key], value)
		}
		return keys, values, nil
	}
	keys, want, err := read(dir)
	if err != nil {
		return nil, err
	}
	_, have, err := read(folder)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, kv := range g.environ() {
		if v, ok := strings.CutPrefix(kv, "GIT_CONFIG_COUNT="); ok {
			n, _ = strconv.Atoi(v)
		}
	}
	var env []string
	set := func(key, value string) {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", n, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, value))
		n++
	}
	for _, key := range keys {
		if slices.Equal(want[key], have[key]) || key == "core.worktree" || key == "core.bare" ||
			strings.HasPrefix(key, "include.") || strings.HasPrefix(key, "includeif.") || strings.HasPrefix(key, "extensions.") {
			continue
		}
		for _, v := range want[key] {
			set(key, v)
		}
	}
	// A hooks folder may be relative to the top of the repo, and not be in any commit.
	out, stderr, err := g.run(ctx, dir, "rev-parse", "--git-path", "hooks")
	if err != nil {
		return nil, stepError("find the hooks", err, stderr)
	}
	hooks := strings.TrimSuffix(string(out), "\n")
	if !filepath.IsAbs(hooks) {
		if hooks, err = filepath.Abs(filepath.Join(dir, hooks)); err != nil {
			return nil, err
		}
	}
	own, _, err := g.locate(ctx, folder)
	if err != nil {
		return nil, err
	}
	few := filepath.Join(own, "andre-hooks") // goes with the worktree
	if err := messageHooks(hooks, few); err != nil {
		return nil, err
	}
	set("core.hooksPath", few)
	set("core.fsmonitor", "false") // it can be a hook too
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", n))

	// git-crypt looks for its keys in the worktree's own git folder.
	if crypt := filepath.Join(gitDir, "git-crypt"); exists(crypt) {
		if err := os.Symlink(crypt, filepath.Join(own, "git-crypt")); err != nil {
			return nil, err
		}
	}
	// A .gitattributes that is in no commit counts too.
	untracked, err := g.names(ctx, dir, "ls-files", "--others", "-z")
	if err != nil {
		return nil, err
	}
	for _, p := range untracked {
		if filepath.Base(p) != ".gitattributes" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			continue // such as a link that leads nowhere: git skips it too
		}
		to := filepath.Join(folder, p)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(to, data, 0o600); err != nil {
			return nil, err
		}
	}
	return env, nil
}

// messageHooks makes the folder to with only the hooks of from that shape a commit message.
func messageHooks(from, to string) error {
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	for _, name := range []string{"prepare-commit-msg", "commit-msg"} {
		hook := filepath.Join(from, name)
		if fi, err := os.Stat(hook); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			continue // git does not run it either
		}
		// Not a link: a hook may look for other files beside itself.
		if err := os.WriteFile(filepath.Join(to, name), []byte("#!/bin/sh\nexec "+shellWord(hook)+" \"$@\"\n"), 0o700); err != nil {
			return err
		}
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// removeReplay removes the folder of a replay and git's entry for it. By hand, as git refuses an
// entry that a kill left half made, and its prune would take the user's own worktrees too.
func (g Git) removeReplay(ctx context.Context, dir, folder string) error {
	name := filepath.Base(folder)
	if !filepath.IsAbs(folder) || !strings.HasPrefix(name, replayPrefix) {
		return nil // not one of ours
	}
	out, stderr, err := g.run(ctx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		return stepError("find the git folder", err, stderr)
	}
	common := strings.TrimSuffix(string(out), "\n")
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	entries := filepath.Join(common, "worktrees")
	err = errors.Join(os.RemoveAll(filepath.Join(entries, name)), os.RemoveAll(folder))
	os.Remove(entries) // only when that was the last one
	return err
}

// refusal matches the file in git's reason not to write over it.
var refusal = regexp.MustCompile(`(?m)^error: (?:Entry|Untracked working tree file|Updating) '(.+)' `)

// move takes the files, the index and the branch from u.Old to u.New.
func (g Git) move(ctx context.Context, dir string, u underway, j journal, backup string, res *SyncResult) error {
	head, err := g.head(ctx, dir)
	if err != nil {
		return err
	}
	on, err := g.onBranch(ctx, dir)
	if err != nil {
		return err
	}
	if head != u.Old || on != u.Branch {
		return errors.New("the branch changed while the pull was prepared. Your files were not touched and nothing was pushed: sync again")
	}
	paths, err := g.between(ctx, dir, u.Old, u.New)
	if err != nil {
		return err
	}
	// It takes a file for edited when only its time changed. The exit code just says that some are.
	g.write(ctx, dir, "-c", "core.fsmonitor=false", "update-index", "-q", "--refresh")
	u.Modes = fileModes(dir, paths)
	if err := j.save(u); err != nil {
		return err
	}
	// Again, and last: git writes over an ignored file without a word.
	if err := g.inTheWay(ctx, dir, paths); err != nil {
		j.clear()
		return err
	}
	_, stderr, err := g.write(ctx, dir, "-c", "core.fsmonitor=false", "-c", "submodule.recurse=false", "read-tree", "-m", "-u", u.Old, u.New)
	if err != nil && ctx.Err() == nil {
		if m := refusal.FindAllStringSubmatch(stderr, -1); m != nil { // it looks before it writes
			j.clear()
			var files []string
			for _, f := range m {
				files = append(files, f[1])
			}
			return g.refused(ctx, dir, files)
		}
	}
	if err == nil {
		u.Written = true
		j.save(u) // without it the index says the same, until the user stages something
	}
	undo, cancel := undoContext(ctx)
	defer cancel()
	moved, left, settleErr := g.settle(undo, dir, u, j, backup, res)
	if settleErr != nil {
		if err != nil {
			settleErr = fmt.Errorf("%w, and undoing it failed: %s", stepError("pull", err, stderr), settleErr)
		}
		return fmt.Errorf("%w. Your commits are safe in %s and nothing was pushed. Sync again to finish it", settleErr, u.Old)
	}
	if len(left) == 0 {
		j.clear()
	}
	if moved {
		return g.pulled(undo, dir, u, res)
	}
	if err == nil {
		return errors.New("the branch changed during the pull. Your commits are safe here and nothing was pushed: look at git status, then sync again")
	}
	return stopped(stepError("pull", err, stderr), left)
}

// stopped adds to the error of a pull the files that it could not take back.
func stopped(cause error, left []string) error {
	if len(left) == 0 {
		return cause
	}
	return fmt.Errorf("%w. These files may hold what the pull wrote, and were not taken back: %s", cause, list(left))
}

// refused is the error for files that changed under the pull.
func (g Git) refused(ctx context.Context, dir string, files []string) error {
	safe := "Your files were not touched, your commits are safe here and nothing was pushed"
	flags, err := g.names(ctx, dir, append([]string{"--literal-pathspecs", "ls-files", "-v", "-z", "--"}, files...)...)
	if err == nil {
		var hidden []string
		for _, f := range flags { // "h path": lower case is assume-unchanged, S is skip-worktree
			if len(f) > 2 && (f[0] >= 'a' && f[0] <= 'z' || f[0] == 'S') {
				hidden = append(hidden, f[2:])
			}
		}
		if len(hidden) > 0 {
			return fmt.Errorf("the pull would write over your edits in %s, which git was told not to look at. %s. Run git update-index --no-assume-unchanged --no-skip-worktree on them, then sync again", list(hidden), safe)
		}
	}
	return fmt.Errorf("the pull would write over what was just changed here: %s. %s. Sync again to take the change along", list(files), safe)
}

// settle ends a move that git finished, or takes back what it wrote before it stopped. moved
// says which; left are the files that it could not take back. It does nothing when the user has
// moved the branch meanwhile.
func (g Git) settle(ctx context.Context, dir string, u underway, j journal, backup string, res *SyncResult) (moved bool, left []string, err error) {
	on, err := g.onBranch(ctx, dir)
	if err != nil || on != u.Branch {
		return false, nil, err
	}
	head, err := g.head(ctx, dir)
	if err != nil {
		return false, nil, err
	}
	if head == u.New {
		tighten(dir, u.Modes)
		return true, nil, nil
	}
	if head != u.Old {
		return false, nil, nil
	}
	paths, err := g.between(ctx, dir, u.Old, u.New)
	if err != nil {
		return false, nil, err
	}
	fromNew, err := g.staged(ctx, dir, u.New)
	if err != nil {
		return false, nil, err
	}
	// Git writes the index last and at once, so all paths as in New say that all files are there
	// too. Anything less can be edits of the old files, which on top of New would revert it.
	if !u.Written && len(common(fromNew, paths)) > 0 {
		left, err = g.putBack(ctx, dir, u, paths, backup, res)
		return false, left, err
	}
	tighten(dir, u.Modes)
	// The files go first and the branch last: the other way round, a kill in between would leave
	// files that look like a change that reverts the pull.
	_, stderr, err := g.write(ctx, dir, "update-ref", "-m", "andre sync: pull", u.Branch, u.New, u.Old)
	if err == nil {
		return true, nil, nil
	}
	err = stepError("move "+u.Branch, err, stderr)
	// The user may just have moved the branch: then the files belong to what they did.
	now, headErr := g.head(ctx, dir)
	on, onErr := g.onBranch(ctx, dir)
	if headErr != nil || onErr != nil || now != u.Old || on != u.Branch {
		return false, nil, err
	}
	// First the journal and the index: after a kill in the files they must not say that all of New is there.
	u.Written = false
	if back := j.save(u); back != nil {
		return false, nil, fmt.Errorf("%w, and the files could not be put back: %s", err, back)
	}
	if _, stderr, back := g.write(ctx, dir, "-c", "core.fsmonitor=false", "read-tree", "-m", "-i", u.New, u.Old); back != nil {
		return false, nil, fmt.Errorf("%w, and the files could not be put back: %s", err, stepError("read-tree", back, stderr))
	}
	left, back := g.putBack(ctx, dir, u, paths, backup, res)
	if back != nil {
		return false, nil, fmt.Errorf("%w, and the files could not be put back: %s", err, back)
	}
	return false, left, stopped(err, left)
}

// staged lists the paths of the index that are not as in tree.
func (g Git) staged(ctx context.Context, dir, tree string) ([]string, error) {
	return g.names(ctx, dir, "diff-index", "--cached", "--no-renames", "--name-only", "-z", tree, "--")
}

// putBack takes back what a stopped move wrote: all of paths were as in u.Old when it started. A
// file that holds anything but the start of its new version was edited since, and stays. One that
// holds only the start can be git's or the user's: it goes to the folder backup.
func (g Git) putBack(ctx context.Context, dir string, u underway, paths []string, backup string, res *SyncResult) (left []string, err error) {
	dirty := func() (tracked, untracked []string, err error) {
		if tracked, err = g.names(ctx, dir, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--ignore-submodules=all", "-z"); err != nil {
			return nil, nil, err
		}
		untracked, err = g.names(ctx, dir, "ls-files", "--others", "-z")
		return common(tracked, paths), common(untracked, paths), err
	}
	tracked, untracked, err := dirty()
	if err != nil {
		return nil, err
	}
	type file struct {
		path string
		was  fs.FileInfo
		all  bool
	}
	var written []file
	var starts []string
	for _, p := range append(slices.Clone(tracked), untracked...) {
		if gone(dir, p) {
			continue
		}
		was, err := os.Lstat(filepath.Join(dir, p))
		if err != nil {
			return nil, err
		}
		switch g.wrote(ctx, dir, u.New, p) {
		case wroteAll:
			written = append(written, file{p, was, true})
		case wroteStart:
			written = append(written, file{p, was, false})
			starts = append(starts, p)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(starts) > 0 && backup == "" {
		return nil, fmt.Errorf("the pull may have written only the start of these files, or you edited them, and there is no folder for a backup: %s. Move them away, then sync again", list(starts))
	}
	for _, f := range written {
		path := filepath.Join(dir, f.path)
		if !f.all {
			if err := keepCopy(path, backup, f.path); err != nil {
				return nil, fmt.Errorf("back up %s: %w", f.path, err)
			}
			res.Backup, res.BackedUp = backup, append(res.BackedUp, f.path)
		}
		// Looking at it can take long, through a slow filter.
		if now, err := os.Lstat(path); err != nil || !os.SameFile(now, f.was) || now.Size() != f.was.Size() || !now.ModTime().Equal(f.was.ModTime()) {
			continue
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
		for d := filepath.Dir(f.path); d != "." && os.Remove(filepath.Join(dir, d)) == nil; d = filepath.Dir(d) {
		}
	}
	modes := map[string]fs.FileMode{}
	var missing []string
	for _, p := range tracked {
		if gone(dir, p) {
			missing = append(missing, p)
			if m, ok := u.Modes[p]; ok {
				modes[p] = m
			}
		}
	}
	if len(missing) > 0 { // without -f, so it writes over nothing
		if _, stderr, err := g.write(ctx, dir, append([]string{"checkout-index", "-q", "-u", "--"}, missing...)...); err != nil {
			return nil, stepError("checkout-index", err, stderr)
		}
		loosen(dir, modes)
	}
	tracked, untracked, err = dirty()
	left = append(tracked, untracked...)
	slices.Sort(left)
	return left, err
}

// keepCopy copies the file at path to rel in the folder backup, under a name that is free.
func keepCopy(path, backup, rel string) error {
	from, err := os.Open(path)
	if err != nil {
		return err
	}
	defer from.Close()
	to := filepath.Join(backup, rel)
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	name := to
	for n := 1; exists(name); n++ {
		name = fmt.Sprintf("%s.%d", to, n)
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	if fi, statErr := from.Stat(); statErr == nil {
		f.Chmod(fi.Mode().Perm()) // the folders above it are private
	}
	return errors.Join(err, f.Sync(), f.Close())
}

// written is how much of a version a file holds.
type written int

const (
	wroteOther written = iota // something else
	wroteStart                // its start, as git leaves it when it is killed, or the same but for a filter
	wroteAll
)

// wrote says how much of commit's version the file at p holds.
func (g Git) wrote(ctx context.Context, dir, commit, p string) written {
	path := filepath.Join(dir, p)
	fi, err := os.Lstat(path)
	if err != nil {
		return wroteOther
	}
	blob := func(args ...string) ([]byte, bool) {
		out, _, err := g.run(ctx, dir, append([]string{"cat-file"}, args...)...)
		return out, err == nil
	}
	raw, ok := blob("blob", commit+":"+p)
	if !ok {
		return wroteOther
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		if to, err := os.Readlink(path); err == nil && to == string(raw) {
			return wroteAll
		}
		return wroteOther
	}
	if !fi.Mode().IsRegular() {
		return wroteOther
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return wroteOther
	}
	if bytes.Equal(raw, data) {
		return wroteAll
	}
	smudged, ok := blob("--filters", commit+":"+p)
	if ok && bytes.Equal(smudged, data) {
		return wroteAll
	}
	if bytes.HasPrefix(raw, data) || ok && bytes.HasPrefix(smudged, data) {
		return wroteStart
	}
	// A filter may not give the same each time, or leave out what only the file has.
	want, err := g.objectHash(ctx, dir, commit+":"+p)
	if err != nil {
		return wroteOther
	}
	out, _, err := g.run(ctx, dir, "hash-object", "--path="+p, "--", path)
	if err == nil && strings.TrimSpace(string(out)) == want {
		return wroteStart
	}
	return wroteOther
}

// objectHash is the hash of any object that rev names.
func (g Git) objectHash(ctx context.Context, dir, rev string) (string, error) {
	out, stderr, err := g.run(ctx, dir, "rev-parse", "--verify", "-q", rev)
	if err != nil {
		return "", stepError("read "+rev, err, stderr)
	}
	return strings.TrimSpace(string(out)), nil
}

// pulled adds a finished move to res.
func (g Git) pulled(ctx context.Context, dir string, u underway, res *SyncResult) error {
	stats, err := g.compare(ctx, dir, u.Old, u.New)
	if err != nil {
		return err
	}
	res.Pulled += u.Behind
	for _, s := range stats {
		res.Changed = append(res.Changed, s.Path)
		if s.Pointer && s.Mode != "" {
			res.Submodules = append(res.Submodules, s.Path)
		}
	}
	slices.Sort(res.Changed)
	slices.Sort(res.Submodules)
	res.Changed, res.Submodules = slices.Compact(res.Changed), slices.Compact(res.Submodules)
	return nil
}

// compare lists what differs between two commits, without counts.
func (g Git) compare(ctx context.Context, dir, from, to string) ([]Stat, error) {
	out, stderr, err := g.run(ctx, dir, "diff-tree", "-r", "--no-renames", "--no-abbrev", "--raw", "-z", from, to)
	if err != nil {
		return nil, stepError("compare commits", err, stderr)
	}
	return parseStats(out)
}

// between lists the paths that differ between two commits.
func (g Git) between(ctx context.Context, dir, from, to string) ([]string, error) {
	return g.names(ctx, dir, "diff-tree", "-r", "--no-renames", "--name-only", "-z", from, to)
}

// onBranch is the full ref of the branch that is checked out, "" when there is none.
func (g Git) onBranch(ctx context.Context, dir string) (string, error) {
	out, stderr, err := g.run(ctx, dir, "symbolic-ref", "-q", "HEAD")
	if err != nil && exitCode(err) != 1 {
		return "", stepError("read the branch", err, stderr)
	}
	return strings.TrimSpace(string(out)), nil
}

// undoContext is for the cleanup after a failure or a cancel: it goes on after the cancel.
func undoContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), undoTime)
}

// common lists what of a is in b too.
func common(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	var both []string
	for _, x := range a {
		if in[x] {
			both = append(both, x)
		}
	}
	return both
}

// fileModes is the mode of each regular file, by its path in dir. Git keeps only the executable
// bit, so a file it wrote is no longer private, and ssh refuses such a config.
func fileModes(dir string, paths []string) map[string]fs.FileMode {
	modes := map[string]fs.FileMode{}
	for _, p := range paths {
		if fi, err := os.Lstat(filepath.Join(dir, p)); err == nil && fi.Mode().IsRegular() && !gone(dir, p) {
			modes[p] = fi.Mode()
		}
	}
	return modes
}

// tighten takes from each file what others could not do with it before the pull. A file that
// became executable is so for those who could read it.
func tighten(dir string, modes map[string]fs.FileMode) {
	for p, was := range modes {
		path := filepath.Join(dir, p)
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || gone(dir, p) {
			continue
		}
		others := was & 0o077
		if fi.Mode()&0o100 != 0 {
			others |= (others & 0o044) >> 2
		}
		if mode := fi.Mode() &^ (0o077 &^ others); mode != fi.Mode() {
			os.Chmod(path, mode)
		}
	}
}

// loosen gives files that are back in their old version their old mode.
func loosen(dir string, modes map[string]fs.FileMode) {
	for p, mode := range modes {
		path := filepath.Join(dir, p)
		if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && !gone(dir, p) && fi.Mode() != mode {
			os.Chmod(path, mode)
		}
	}
}

// gone reports whether there is no file at p for git: also when a folder took its place, or a
// folder above it is now a link or a file.
func gone(dir, p string) bool {
	for i, c := range p {
		if c == '/' {
			if fi, err := os.Lstat(filepath.Join(dir, p[:i])); err != nil || !fi.IsDir() {
				return true
			}
		}
	}
	full := filepath.Join(dir, p)
	fi, err := os.Lstat(full)
	return err != nil || fi.IsDir() && !exists(filepath.Join(full, ".git"))
}

// open lists the changes to files of the repo that are not committed. Git does not pull with a
// rebase while there are any.
func (g Git) open(ctx context.Context, dir string) ([]string, error) {
	s, err := g.Status(ctx, dir)
	if err != nil {
		return nil, err
	}
	pointers, err := g.pointers(ctx, dir)
	if err != nil {
		return nil, err
	}
	var open []string
	for _, c := range s.Changes {
		if c.Code != "?" && !pointers[c.Path] { // a pointer stays behind after each pull that moves it
			open = append(open, c.Path)
		}
	}
	return open, nil
}

// canRebase refuses what a pull must not decide about, and a pull that would write over files.
func (g Git) canRebase(ctx context.Context, dir, onto string) error {
	open, err := g.open(ctx, dir)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return fmt.Errorf("the remote has new commits, and these changes are not committed: %s. Sync them too, or put them aside with git stash", list(open))
	}
	merges, err := g.count(ctx, dir, "--merges", onto+"..HEAD")
	if err != nil {
		return err
	}
	if merges > 0 {
		return errors.New("the remote has new commits, and there is a merge here that is not pushed, which a rebase would undo: run git pull --no-rebase, then sync again")
	}
	ahead, err := g.count(ctx, dir, onto+"..HEAD")
	if err != nil {
		return err
	}
	if ahead > 0 { // only then the rebase makes commits
		if err := g.identity(ctx, dir); err != nil {
			return err
		}
	}
	touched, err := g.between(ctx, dir, "HEAD", onto)
	if err != nil {
		return err
	}
	replayed, err := g.names(ctx, dir, "-c", "log.showRoot=true", "log", "--no-show-signature", "--format=", "--no-renames", "--name-only", "-z", onto+"..HEAD")
	if err != nil {
		return err
	}
	return g.inTheWay(ctx, dir, append(touched, replayed...))
}

// inTheWay refuses to write paths over files that git does not know.
func (g Git) inTheWay(ctx context.Context, dir string, paths []string) error {
	untracked, err := g.names(ctx, dir, "ls-files", "--others", "-z")
	if err != nil {
		return err
	}
	if lost := overlap(untracked, paths); len(lost) > 0 {
		return fmt.Errorf("the pull would write over files that are not in the repo: %s. Move them away, then sync again", list(lost))
	}
	return nil
}

// pointers are the paths in the index that are a repo inside this one: git keeps only its commit.
func (g Git) pointers(ctx context.Context, dir string) (map[string]bool, error) {
	entries, err := g.names(ctx, dir, "ls-files", "-s", "-z")
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	for _, e := range entries { // "mode hash stage\tpath"
		if info, path, ok := strings.Cut(e, "\t"); ok && strings.HasPrefix(info, pointerMode+" ") {
			found[path] = true
		}
	}
	return found, nil
}

// overlap lists the files that are one of paths, in one of them, or in the way of its folders.
func overlap(files, paths []string) []string {
	exact, folders := map[string]bool{}, map[string]bool{}
	for _, p := range paths {
		exact[p] = true
		for d := filepath.Dir(p); d != "."; d = filepath.Dir(d) {
			folders[d] = true
		}
	}
	var hit []string
	for _, f := range files {
		name := strings.TrimSuffix(f, "/") // a repo inside this one ends in /
		bad := exact[name] || folders[name] && name == f
		for d := filepath.Dir(name); d != "." && !bad; d = filepath.Dir(d) {
			bad = exact[d]
		}
		if bad {
			hit = append(hit, f)
		}
	}
	return hit
}

// follow is the hash that old, the commit at the tip, got in a rebase to tip, "" when the remote
// already had the same change and git left it out.
func (g Git) follow(ctx context.Context, dir, old, tip string) (string, error) {
	var said [2]string
	for i, rev := range []string{old, tip} {
		out, stderr, err := g.run(ctx, dir, "log", "-1", "--no-show-signature", "--format=%ae %at %B", rev)
		if err != nil {
			return "", stepError("log", err, stderr)
		}
		said[i] = string(out)
	}
	if said[0] != said[1] {
		return "", nil
	}
	return tip, nil
}
