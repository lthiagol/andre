package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Stat is one path a commit of everything would hold. A rename is two of them, the old path as D
// and the new one, so any of them can go in SyncOptions.Reviewed.
type Stat struct {
	Path, Code     string // Code as in Change, never "R"
	Added, Deleted int    // lines; 0 when Binary
	Binary         bool
	Size           int64  // of the file on disk, 0 when it is gone
	Hash, Mode     string // of what git would keep, such as "100644"; "" when it is gone
	// Pointer: the path is, or was, a repo inside this one. Git keeps only which commit it is at,
	// none of its files, so a sync leaves it out unless it is named.
	Pointer bool
}

// pointerMode is git's mode for a repo inside a repo.
const pointerMode = "160000"

// Commit is one commit of a list.
type Commit struct{ Hash, Subject, When string } // When: the commit date, RFC 3339

// Step is a part of a sync.
type Step int

const (
	StepCommit Step = iota
	StepFetch
	StepRebase
	StepPush
)

// SyncOptions says what to commit. OnStep, if set, is called as each step starts. A step with nothing to do is
// skipped, and a push that lost a race runs the last three again.
type SyncOptions struct {
	Message string
	// Reviewed is what the user saw and chose of Changes. Only that is committed, and when one of
	// them is not as it was then, Sync fails with ErrChangedSince. nil is for tests only: then
	// Sync commits what is on disk, seen or not, but no pointers.
	Reviewed []Stat
	// Push is what the user saw of Outgoing. When there is another commit to push, Sync pushes
	// nothing and fails with ErrChangedSince. nil is for tests only: then nothing is compared.
	Push []Commit
	// Backup is a folder outside the repo for files that Sync must take away: those that an
	// earlier sync, stopped in its pull, may have left half written. It is made when it is first
	// needed. "" makes Sync refuse then.
	Backup string
	OnStep func(Step)
}

// ErrChangedSince is the error of a sync whose files are not as they were reviewed.
var ErrChangedSince = errors.New("changed since you looked")

// SyncResult is what a sync did. After an error it holds what was done before it.
type SyncResult struct {
	Committed      string   // the commit's hash as it is now, "" when there was none to make
	Pulled, Pushed int      // commits
	Changed        []string // files the pull changed
	Submodules     []string // those of Changed that are pointers: their folders are as before until UpdateSubmodules is run
	NoRemote       bool     // there is nowhere to pull from or push to: it only committed
	Backup         string   // SyncOptions.Backup when it was used, else ""
	BackedUp       []string // the files that went there, by their path in the repo
}

// ConflictError says the pull could not be combined with the commits here. The files and the
// branch were not touched after the commit. Pull is the command that shows the conflict.
type ConflictError struct {
	Files []string
	Pull  string
	Open  []string // changes that are not committed: Pull fails until they are, or are stashed
}

func (e ConflictError) Error() string {
	return "changed here and on the remote: " + list(e.Files) +
		". Nothing was pushed and your files are as they were. " + openFirst(e.Open) + "Run " + e.Pull + " in a terminal to resolve it, then sync again"
}

// RemovedError says that commits which are here were taken off the remote, such as by a forced
// push. Nothing was pushed: that would bring them back.
type RemovedError struct {
	Commits    []Commit // newest first
	Drop, Keep string   // the command for each way out
	Open       []string // changes that are not committed: a rebase in Drop and Keep fails until they are, or are stashed
}

func (e RemovedError) Error() string {
	var names []string
	for _, c := range e.Commits {
		names = append(names, fmt.Sprintf("%.7s %s", c.Hash, c.Subject))
	}
	return "these commits are here, and someone removed them from the remote: " + list(names) +
		". Nothing was pushed. " + openFirst(e.Open) + "To drop them here too, run " + e.Drop + ". To keep them, look at them first and run " + e.Keep + ". Then sync again"
}

// openFirst says what to do about open changes before a command that rebases.
func openFirst(open []string) string {
	if len(open) == 0 {
		return ""
	}
	return "These changes are not committed: " + list(open) + ". Commit them or put them aside with git stash first. "
}

// BranchGoneError says that the branch is no longer on the remote. Nothing was pushed: that would
// bring it back.
type BranchGoneError struct {
	Branch, Remote string
	Again, Follow  string // the command that makes it again, and the one for when it was renamed
}

func (e BranchGoneError) Error() string {
	return "branch " + e.Branch + " is gone from " + e.Remote + ": it was deleted or renamed there. Nothing was pushed, and your commits are safe here. " +
		"If it was renamed, run " + e.Follow + ". To make it again, run " + e.Again + ". Then sync again"
}

// undoTime bounds the cleanup after a failure or a cancel.
const undoTime = 30 * time.Second

// quiet keeps a command that only looks from running the repo's hooks and fsmonitor.
var quiet = []string{"--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.splitIndex=false"}

// Changes lists what a commit of everything would hold, by path. It works on a copy of the index
// and leaves nothing in the repo.
func (g Git) Changes(ctx context.Context, dir string) ([]Stat, error) {
	s, err := g.Status(ctx, dir)
	if err != nil {
		return nil, err
	}
	if !s.Repo {
		return nil, notARepo(dir)
	}
	codes := map[string]string{}
	for _, c := range s.Changes {
		if c.Code == "?" || c.Code == "U" {
			codes[c.Path] = c.Code
		}
	}
	var stats []Stat
	err = g.withIndexCopy(ctx, dir, func(git gitFunc) error {
		if _, err := git("add", "-A"); err != nil {
			return err
		}
		base, err := g.base(ctx, dir)
		if err != nil {
			return err
		}
		out, err := git("diff-index", "--cached", "--no-renames", "--no-ext-diff", "--no-abbrev", "--raw", "--numstat", "-z", base)
		if err != nil {
			return err
		}
		stats, err = parseStats(out)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("changes in %s: %w", dir, err)
	}
	for i := range stats {
		if c := codes[stats[i].Path]; c != "" {
			stats[i].Code = c
		}
		if fi, err := os.Lstat(filepath.Join(dir, stats[i].Path)); err == nil && !fi.IsDir() {
			stats[i].Size = fi.Size()
		}
	}
	return stats, nil
}

// parseStats reads `git diff-index --raw --numstat -z`: every raw entry, then every count.
func parseStats(out []byte) ([]Stat, error) {
	var stats []Stat
	at := map[string]int{}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "" {
			continue
		}
		if f[0] == ':' && i+1 < len(fields) { // ":mode mode hash hash X", then the path
			c := f[len(f)-1:]
			if c != "A" && c != "D" {
				c = "M"
			}
			i++
			at[fields[i]] = len(stats)
			info := strings.Fields(f[1:])
			if len(info) != 5 {
				return nil, fmt.Errorf("unexpected diff entry %q", f)
			}
			stat := Stat{Path: fields[i], Code: c, Pointer: info[0] == pointerMode || info[1] == pointerMode}
			if info[1] != "000000" {
				stat.Mode, stat.Hash = info[1], info[3]
			}
			stats = append(stats, stat)
			continue
		}
		p := strings.SplitN(f, "\t", 3)
		if len(p) != 3 {
			return nil, fmt.Errorf("unexpected diff entry %q", f)
		}
		n, ok := at[p[2]]
		if !ok {
			return nil, fmt.Errorf("unexpected diff entry %q", f)
		}
		if p[0] == "-" {
			stats[n].Binary = true
			continue
		}
		var errA, errD error
		stats[n].Added, errA = strconv.Atoi(p[0])
		stats[n].Deleted, errD = strconv.Atoi(p[1])
		if errA != nil || errD != nil {
			return nil, fmt.Errorf("unexpected diff entry %q", f)
		}
	}
	slices.SortFunc(stats, func(a, b Stat) int { return strings.Compare(a.Path, b.Path) })
	return stats, nil
}

// Diff is the unified diff of one path of Changes against the last commit, also when git does not
// know the file yet. It is cut to at most max bytes, and then the bool is true; max 0 is no limit.
func (g Git) Diff(ctx context.Context, dir, path string, max int) (string, bool, error) {
	if _, err := g.repo(ctx, dir); err != nil {
		return "", false, err
	}
	var text string
	err := g.withIndexCopy(ctx, dir, func(git gitFunc) error {
		var there, left []string
		if gone(dir, path) {
			left = []string{path}
		} else {
			there = []string{path}
		}
		if err := stagePaths(there, left, git); err != nil {
			return err
		}
		base, err := g.base(ctx, dir)
		if err != nil {
			return err
		}
		out, err := git("diff-index", "--cached", "-p", "--no-renames", "--no-color", "--no-ext-diff", "--no-textconv", base, "--", path)
		text = string(out)
		return err
	})
	if err != nil {
		return "", false, fmt.Errorf("diff of %s: %w", path, err)
	}
	if max <= 0 || len(text) <= max {
		return text, false, nil
	}
	end := max
	for end > 0 && max-end < utf8.UTFMax && !utf8.RuneStart(text[end]) {
		end-- // not in the middle of a letter
	}
	return text[:end], true, nil
}

// gitFunc runs git in one repo and turns a failure into an error with git's reason.
type gitFunc func(args ...string) ([]byte, error)

// withIndexCopy calls do with a git that stages into a copy of the index and writes new objects
// to a temp folder, so the repo itself is only read.
func (g Git) withIndexCopy(ctx context.Context, dir string, do func(gitFunc) error) error {
	gitDir, err := g.repo(ctx, dir)
	if err != nil {
		return err
	}
	out, stderr, err := g.run(ctx, dir, "rev-parse", "--git-path", "objects")
	if err != nil {
		return stepError("rev-parse", err, stderr)
	}
	objects := strings.TrimSuffix(string(out), "\n")
	if !filepath.IsAbs(objects) {
		if objects, err = filepath.Abs(filepath.Join(dir, objects)); err != nil {
			return err
		}
	}
	tmp, err := os.MkdirTemp("", "andre-index-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.Mkdir(filepath.Join(tmp, "objects"), 0o700); err != nil {
		return err
	}
	was, err := readIndex(gitDir)
	if err != nil {
		return err
	}
	if err := was.write(filepath.Join(tmp, "index")); err != nil {
		return err
	}
	// Quoted, as a : would end the path.
	quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(objects) + `"`
	env := []string{
		"GIT_INDEX_FILE=" + filepath.Join(tmp, "index"),
		"GIT_OBJECT_DIRECTORY=" + filepath.Join(tmp, "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES=" + quoted,
	}
	return do(func(args ...string) ([]byte, error) {
		out, stderr, err := g.runWith(ctx, dir, env, killGroup, append(slices.Clone(quiet), args...)...)
		if err != nil {
			return nil, stepError("git "+args[0], err, stderr)
		}
		return out, nil
	})
}

// index is the bytes of an index file. data is nil when there was none.
type index struct {
	data  []byte
	mtime time.Time
}

func readIndex(gitDir string) (index, error) {
	path := filepath.Join(gitDir, "index")
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return index{}, nil
	}
	if err != nil {
		return index{}, err
	}
	data, err := os.ReadFile(path)
	return index{data, fi.ModTime()}, err
}

// write puts the index at path, a new file. It keeps the time: git compares it with a file's to
// see an edit made right after the index was written.
func (x index) write(path string) error {
	if x.data == nil {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(x.data)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Chtimes(path, x.mtime, x.mtime)
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// stagePaths stages the files that are there, ignored or not, and those that are gone.
func stagePaths(there, gone []string, git gitFunc) error {
	// First the gone: one of there can be a link in the place of their folder.
	err := withList(gone, func(from ...string) error {
		_, err := git(append([]string{"rm", "-q", "--cached", "--ignore-unmatch"}, from...)...)
		return err
	})
	if err != nil {
		return err
	}
	return withList(there, func(from ...string) error {
		_, err := git(append([]string{"add", "-A", "-f"}, from...)...)
		return err
	})
}

// withList gives do the arguments that make git read paths from a file, as a command line has a
// limit. Without paths it does nothing: to git that would mean all of them.
func withList(paths []string, do func(from ...string) error) error {
	if len(paths) == 0 {
		return nil
	}
	f, err := os.CreateTemp("", "andre-paths-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(strings.Join(paths, "\x00"))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return do("--pathspec-from-file="+f.Name(), "--pathspec-file-nul")
}

// repo is the git folder of the repo that dir is the top of.
func (g Git) repo(ctx context.Context, dir string) (string, error) {
	gitDir, isRepo, err := g.locate(ctx, dir)
	if err != nil {
		return "", err
	}
	if !isRepo {
		return "", notARepo(dir)
	}
	return gitDir, nil
}

func notARepo(dir string) error { return fmt.Errorf("%s is not the top of a git repo", dir) }

// head is the hash of the last commit, "" when there is none yet.
func (g Git) head(ctx context.Context, dir string) (string, error) {
	return g.hash(ctx, dir, "HEAD")
}

// hash is the commit that ref names, "" when there is no such ref.
func (g Git) hash(ctx context.Context, dir, ref string) (string, error) {
	out, stderr, err := g.run(ctx, dir, "rev-parse", "--verify", "-q", ref+"^{commit}")
	if exitCode(err) == 1 {
		return "", nil
	}
	if err != nil {
		return "", stepError("read "+ref, err, stderr)
	}
	return strings.TrimSpace(string(out)), nil
}

// base is what a commit is compared with: the last one, or the empty tree before the first.
func (g Git) base(ctx context.Context, dir string) (string, error) {
	head, err := g.head(ctx, dir)
	if err != nil || head != "" {
		return head, err
	}
	return g.emptyTree(ctx, dir)
}

func (g Git) emptyTree(ctx context.Context, dir string) (string, error) {
	out, stderr, err := g.run(ctx, dir, "hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return "", stepError("hash-object", err, stderr)
	}
	return strings.TrimSpace(string(out)), nil
}

// Base is a hex sha256 of where a sync starts and where it goes: HEAD's branch ("" when detached),
// HEAD's commit and every remote.*, branch.* and url.* setting with its value. A look and the sync
// after it must see the same one. Only the hash leaves here: a URL can hold a password.
func (g Git) Base(ctx context.Context, dir string) (string, error) {
	ref, stderr, err := g.run(ctx, dir, "-c", "core.fsmonitor=false", "symbolic-ref", "-q", "HEAD")
	if err != nil && exitCode(err) != 1 {
		return "", stepError("read HEAD", err, stderr)
	}
	head, err := g.head(ctx, dir)
	if err != nil {
		return "", err
	}
	settings, stderr, err := g.run(ctx, dir, "-c", "core.fsmonitor=false", "config", "-z", "--get-regexp", `^(remote|branch|url)\.`)
	if err != nil && exitCode(err) != 1 {
		return "", stepError("read the git config", err, stderr)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", strings.TrimSpace(string(ref)), head)
	h.Write(settings)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

// stepError is failure that hides every known URL's password.
func stepError(what string, err error, stderr string, urls ...string) error {
	return failure(what, err, redact(stderr, urls...), "")
}

// list joins names for a message, the first five of them.
func list(names []string) string {
	if len(names) > 5 {
		return strings.Join(names[:5], ", ") + fmt.Sprintf(" and %d more", len(names)-5)
	}
	return strings.Join(names, ", ")
}

// remote is where a branch pulls from and pushes to.
type remote struct {
	name     string   // "" when there is none
	branch   string   // the branch's full ref on the remote
	tracking string   // the ref here that fetch updates
	follows  bool     // the branch has it as its upstream
	urls     []string // as configured, passwords included: only for redact
}

// pull is the command that pulls as Sync does, also on a branch without an upstream.
func (r remote) pull() string { return "git pull --rebase " + r.words() }

func (r remote) words() string {
	return shellWord(r.name) + " " + shellWord(strings.TrimPrefix(r.branch, "refs/heads/"))
}

var safeWord = regexp.MustCompile(`^[\pL\pN_./~+@%:,=-]+$`)

// shellWord quotes a word for a shell when it needs that.
func shellWord(word string) string {
	if safeWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// remote finds the remote of the branch: its upstream's, else origin.
func (g Git) remote(ctx context.Context, dir, branch string) (remote, error) {
	get := func(args ...string) (string, error) {
		out, stderr, err := g.run(ctx, dir, append([]string{"config", "--get"}, args...)...)
		if err != nil && exitCode(err) != 1 {
			return "", stepError("read the git config", err, stderr)
		}
		return strings.TrimSuffix(string(out), "\n"), nil
	}
	var r remote
	if branch != "" {
		name, err := get("branch." + branch + ".remote")
		if err != nil {
			return r, err
		}
		merge, err := get("branch." + branch + ".merge")
		if err != nil {
			return r, err
		}
		if name != "" && merge != "" {
			r = remote{name: name, branch: merge, follows: true}
		}
	}
	if r.name == "" {
		r.name = "origin"
		if branch != "" {
			r.branch = "refs/heads/" + branch
		}
	}
	for _, key := range []string{"url", "pushurl"} {
		u, err := get("remote." + r.name + "." + key)
		if err != nil {
			return remote{}, err
		}
		if u != "" {
			r.urls = append(r.urls, u)
		}
	}
	if len(r.urls) == 0 {
		if r.follows {
			return remote{}, fmt.Errorf("branch %s follows %s, which is not a remote: set one with git branch --set-upstream-to", branch, remoteWithoutUser(r.name))
		}
		return remote{}, nil
	}
	if short, ok := strings.CutPrefix(r.branch, "refs/heads/"); ok {
		r.tracking = "refs/remotes/" + r.name + "/" + short
	}
	return r, nil
}

// Fetch brings the remote's commits into the repo. No file or branch of the user changes.
func (g Git) Fetch(ctx context.Context, dir string) error {
	s, err := g.Status(ctx, dir)
	if err != nil {
		return err
	}
	if !s.Repo {
		return notARepo(dir)
	}
	r, err := g.remote(ctx, dir, s.Branch)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", dir, err)
	}
	if r.name == "" {
		return fmt.Errorf("fetch %s: the repo has no remote: add one with git remote add origin <url>", dir)
	}
	return g.fetch(ctx, dir, r)
}

func (g Git) fetch(ctx context.Context, dir string, r remote) error {
	known := ""
	if r.tracking != "" {
		var err error
		if known, err = g.hash(ctx, dir, r.tracking); err != nil { // before a fetch that prunes
			return err
		}
	}
	_, stderr, err := g.write(ctx, dir, "fetch", "-q", r.name)
	if err != nil {
		return stepError("fetch from "+r.name, err, stderr, r.urls...)
	}
	if r.tracking == "" {
		return nil
	}
	// By name: a clone of a single branch fetches only that one, and not the one that is checked
	// out. And only this tells that a branch is gone: what is known of it here stays.
	_, stderr, err = g.write(ctx, dir, "fetch", "-q", r.name, "+"+r.branch+":"+r.tracking)
	if err == nil {
		return nil
	}
	if !strings.Contains(stderr, "couldn't find remote ref") {
		return stepError("fetch from "+r.name, err, stderr, r.urls...)
	}
	out, stderr, err := g.run(ctx, dir, "for-each-ref", "--format=%(refname)", "refs/remotes/"+r.name+"/")
	if err != nil {
		return stepError("read the branches of "+r.name, err, stderr)
	}
	others := slices.DeleteFunc(strings.Fields(string(out)), func(ref string) bool {
		return ref == r.tracking || ref == "refs/remotes/"+r.name+"/HEAD"
	})
	// A clone of an empty repo follows a branch that is not there yet.
	if known == "" && (!r.follows || len(others) == 0) {
		return nil
	}
	name := "<new name>"
	if len(others) == 1 {
		name = shellWord(strings.TrimPrefix(others[0], "refs/remotes/"+r.name+"/"))
	}
	return BranchGoneError{
		Branch: strings.TrimPrefix(r.branch, "refs/heads/"),
		Remote: r.name,
		Again:  "git push " + r.words(),
		// Sync wants the same name on both sides.
		Follow: "git branch -m " + name + " && git branch --set-upstream-to " + shellWord(r.name) + "/" + name,
	}
}

// takenBack lists what git needs after a range of commits to leave out those that the remote had
// once: the hashes that its branch had here, as "^hash".
func (g Git) takenBack(ctx context.Context, dir string, r remote) ([]string, error) {
	out, stderr, err := g.run(ctx, dir, "reflog", "show", "--format=%H", r.tracking, "--")
	if err != nil {
		return nil, stepError("read the history of "+r.tracking, err, stderr)
	}
	had := strings.Fields(string(out))
	// It knows the one before the first entry too, such as what a clone brought.
	out, stderr, err = g.run(ctx, dir, "merge-base", "--fork-point", r.tracking, "HEAD")
	if err != nil && exitCode(err) != 1 {
		return nil, stepError("read the history of "+r.tracking, err, stderr)
	}
	had = append(had, strings.Fields(string(out))...)
	slices.Sort(had)
	had = slices.Compact(had)
	for i := range had {
		had[i] = "^" + had[i]
	}
	return had, nil
}

// removed fails when the remote's branch, now at there, lost commits that are still here.
func (g Git) removed(ctx context.Context, dir string, r remote, there string) error {
	had, err := g.takenBack(ctx, dir, r)
	if err != nil {
		return err
	}
	mine, err := g.log(ctx, dir, append([]string{"HEAD", "^" + there}, had...)...)
	if err != nil {
		return err
	}
	all, err := g.log(ctx, dir, "HEAD", "^"+there)
	if err != nil {
		return err
	}
	gone := slices.DeleteFunc(all, func(c Commit) bool { return slices.Contains(mine, c) })
	if len(gone) == 0 {
		return nil
	}
	open, err := g.open(ctx, dir)
	if err != nil {
		return err
	}
	e := RemovedError{Commits: gone, Drop: r.pull(), Keep: "git push " + r.words(), Open: open}
	behind, err := g.count(ctx, dir, "HEAD.."+there)
	if err != nil {
		return err
	}
	if behind > 0 { // a plain push would be rejected
		e.Keep = "git rebase --no-fork-point " + shellWord(strings.TrimPrefix(r.tracking, "refs/remotes/")) + " && " + e.Keep
	}
	return e
}

// Incoming lists the remote's commits that are not here, newest first, as of the last fetch.
func (g Git) Incoming(ctx context.Context, dir string) ([]Commit, error) {
	return g.commits(ctx, dir, func(r remote, there string) ([]string, error) {
		if there == "" {
			return nil, nil
		}
		return []string{"HEAD.." + there}, nil
	})
}

// Outgoing lists the commits here that the remote does not have, newest first, as of the last
// fetch. Without a remote there are none. Commits that the remote had and lost are left out: Sync
// refuses to push those.
func (g Git) Outgoing(ctx context.Context, dir string) ([]Commit, error) {
	return g.commits(ctx, dir, func(r remote, there string) ([]string, error) {
		revs := outgoing(r, "HEAD", there)
		if there == "" {
			return revs, nil
		}
		had, err := g.takenBack(ctx, dir, r)
		return append(revs, had...), err
	})
}

// outgoing is the range of commits to push up to tip. there is the remote's branch, "" when it has none.
func outgoing(r remote, tip, there string) []string {
	if there == "" {
		return []string{tip, "--not", "--remotes=" + r.name}
	}
	return []string{there + ".." + tip}
}

// unseen fails when a commit up to tip waits to be pushed that is neither ours nor in seen.
func (g Git) unseen(ctx context.Context, dir string, r remote, tip, ours string, seen []Commit) error {
	there, err := g.hash(ctx, dir, r.tracking)
	if err != nil {
		return err
	}
	revs := outgoing(r, tip, there)
	if there != "" {
		had, err := g.takenBack(ctx, dir, r)
		if err != nil {
			return err
		}
		revs = append(revs, had...)
	}
	out, stderr, err := g.run(ctx, dir, append([]string{"rev-list"}, append(revs, "--")...)...)
	if err != nil {
		return stepError("list the commits to push", err, stderr)
	}
	for _, hash := range strings.Fields(string(out)) {
		if hash != ours && !slices.ContainsFunc(seen, func(c Commit) bool { return c.Hash == hash }) {
			return g.newCommit(hash)
		}
	}
	return nil
}

func (g Git) newCommit(hash string) error {
	return fmt.Errorf("%w: the commit %.7s was made while the sync ran. Nothing was pushed", ErrChangedSince, hash)
}

func (g Git) commits(ctx context.Context, dir string, which func(r remote, there string) ([]string, error)) ([]Commit, error) {
	s, err := g.Status(ctx, dir)
	if err != nil {
		return nil, err
	}
	if !s.Repo {
		return nil, notARepo(dir)
	}
	r, err := g.remote(ctx, dir, s.Branch)
	if err != nil || r.name == "" {
		return nil, err
	}
	head, err := g.head(ctx, dir)
	if err != nil || head == "" {
		return nil, err
	}
	there := ""
	if r.tracking != "" {
		if there, err = g.hash(ctx, dir, r.tracking); err != nil {
			return nil, err
		}
	}
	revs, err := which(r, there)
	if err != nil || revs == nil {
		return nil, err
	}
	return g.log(ctx, dir, revs...)
}

// log lists the commits of revs, newest first.
func (g Git) log(ctx context.Context, dir string, revs ...string) ([]Commit, error) {
	out, stderr, err := g.run(ctx, dir, append([]string{"log", "--no-show-signature", "--no-color", "-z", "--format=tformat:%H%x00%s%x00%cI"}, revs...)...)
	if err != nil {
		return nil, stepError("log "+dir, err, stderr)
	}
	var commits []Commit
	for f := strings.Split(string(out), "\x00"); len(f) >= 3; f = f[3:] {
		commits = append(commits, Commit{Hash: f[0], Subject: f[1], When: f[2]})
	}
	return commits, nil
}

// write runs a git command that changes the repo. A cancel asks it to stop, so that it removes
// its lock files. gpg gets no terminal: it would draw its prompt over the TUI.
func (g Git) write(ctx context.Context, dir string, args ...string) ([]byte, string, error) {
	return g.runWith(ctx, dir, []string{"GPG_TTY="}, stopGroup, args...)
}

// stopGroup asks git and what it started to stop, and kills what is left after two seconds.
func stopGroup(pid int) error {
	err := syscall.Kill(-pid, syscall.SIGTERM)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if syscall.Kill(-pid, 0) != nil {
			return err
		}
	}
	return killGroup(pid)
}

// Sync commits, pulls with a rebase and pushes. After an error the commit is still there, or its
// changes are still in the files; the result says how far it came.
//
// Hooks: the commit and the push run the user's as git commit and git push do. A pull runs none of
// post-checkout, post-merge, post-commit, post-rewrite and pre-rebase. When it replays commits, in
// a temp folder, only prepare-commit-msg and commit-msg run there.
//
// A file saved while git writes the pulled files can be overwritten: see the package comment.
func (g Git) Sync(ctx context.Context, dir string, o SyncOptions) (SyncResult, error) {
	res, err := g.sync(ctx, dir, o)
	if err != nil && res.Backup != "" {
		err = fmt.Errorf("%w. An earlier sync was stopped in its pull. Undoing that put back the old version of %s; what was there is in %s", err, list(res.BackedUp), res.Backup)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return res, fmt.Errorf("sync %s: %w. Your changes and commits are safe here: syncing again is safe", dir, err)
	}
	if err != nil {
		return res, fmt.Errorf("sync %s: %w", dir, err)
	}
	return res, nil
}

func (g Git) sync(ctx context.Context, dir string, o SyncOptions) (SyncResult, error) {
	var res SyncResult
	step := func(s Step) {
		if o.OnStep != nil {
			o.OnStep(s)
		}
	}
	s, err := g.Status(ctx, dir)
	if err != nil {
		return res, err
	}
	if err := syncable(s); err != nil {
		return res, err
	}
	gitDir, err := g.repo(ctx, dir)
	if err != nil {
		return res, err
	}
	r, err := g.remote(ctx, dir, s.Branch)
	if err != nil {
		return res, err
	}
	if err := otherName(s, r); err != nil {
		return res, err
	}
	j, err := openJournal(gitDir)
	if err != nil {
		return res, err
	}
	defer j.close()
	if err := waitForIndex(ctx, gitDir); err != nil {
		return res, err
	}
	if err := g.recover(ctx, dir, j, o.Backup, &res); err != nil {
		return res, err
	}
	if res.Committed, err = g.commit(ctx, dir, gitDir, o, j, step); err != nil {
		return res, err
	}
	if r.name == "" {
		res.NoRemote = true
		return res, nil
	}
	start, err := g.head(ctx, dir)
	if err != nil {
		return res, err
	}
	if start == "" {
		return res, errors.New("there is no commit yet and nothing to commit: add a file first")
	}
	// The commit to push. The branch can get others meanwhile, from another terminal: those wait
	// for the next sync.
	tip := start
	if res.Committed != "" {
		tip = res.Committed
	}
	if o.Push != nil {
		if err := g.unseen(ctx, dir, r, tip, res.Committed, o.Push); err != nil {
			return res, err
		}
	}

	last := "" // where the remote was when the push failed
	for try := 1; ; try++ {
		step(StepFetch)
		if err := g.fetch(ctx, dir, r); err != nil {
			return res, err
		}
		there, err := g.hash(ctx, dir, r.tracking)
		if err != nil {
			return res, err
		}
		if there != "" {
			if err := g.removed(ctx, dir, r, there); err != nil {
				return res, err
			}
			behind, err := g.count(ctx, dir, "HEAD.."+there)
			if err != nil {
				return res, err
			}
			if behind > 0 {
				step(StepRebase)
				if now, err := g.head(ctx, dir); err != nil {
					return res, err
				} else if now != tip {
					return res, g.newCommit(now)
				}
				if tip, err = g.pull(ctx, dir, gitDir, tip, there, s.Branch, behind, r, j, o.Backup, &res); err != nil {
					return res, err
				}
			}
		}
		ahead, err := g.count(ctx, dir, outgoing(r, tip, there)...)
		if err != nil {
			return res, err
		}
		if there != "" && ahead == 0 && r.follows {
			return res, nil
		}
		step(StepPush)
		raced, err := g.push(ctx, dir, tip, s.Branch, r)
		if err == nil {
			res.Pushed = ahead
			return res, nil
		}
		if !raced {
			return res, err
		}
		if try == 2 && there == last {
			return res, fmt.Errorf("%w. Nobody else pushed, so the fault is on the remote. Your commits are safe here", err)
		}
		if try == 2 {
			return res, errors.New("someone else pushed again while this sync ran: your commits are safe here, sync again to push them")
		}
		last = there
	}
}

// otherName is the error for a branch that follows a branch with another name, or nil. As git push
// does by default, a branch made from origin/main must not land on main.
func otherName(s Status, r remote) error {
	if r.follows && r.branch != "refs/heads/"+s.Branch {
		return fmt.Errorf("branch %s follows %s, a branch with another name: push it yourself with git push", s.Branch, s.Upstream)
	}
	return nil
}

// Blocked says why a sync cannot go ahead that Status does not show: a branch that follows a branch
// with another name. "" when there is none.
func (g Git) Blocked(ctx context.Context, dir string, s Status) (string, error) {
	r, err := g.remote(ctx, dir, s.Branch)
	if err != nil {
		return "", err
	}
	if err := otherName(s, r); err != nil {
		return err.Error(), nil
	}
	return "", nil
}

// syncable says why the repo cannot be synced as it is.
func syncable(s Status) error {
	if !s.Repo {
		return errors.New("not the top of a git repo")
	}
	if s.Busy != "" {
		return fmt.Errorf("a %s is not finished: finish it, or run git %s --abort, then sync again", s.Busy, s.Busy)
	}
	var conflicts []string
	for _, c := range s.Changes {
		if c.Code == "U" {
			conflicts = append(conflicts, c.Path)
		}
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("not resolved yet: %s. Resolve the conflict and git add the files, then sync again", list(conflicts))
	}
	if s.Branch == "" {
		return errors.New("no branch is checked out: run git switch <branch>, then sync again")
	}
	return nil
}

// commit commits what o names and returns the hash, "" when nothing changed. It works in an index
// of its own, so after a failure the user's is as it was.
func (g Git) commit(ctx context.Context, dir, gitDir string, o SyncOptions, j journal, step func(Step)) (hash string, err error) {
	before, err := g.head(ctx, dir)
	if err != nil {
		return "", err
	}
	base, err := g.base(ctx, dir)
	if err != nil {
		return "", err
	}
	if err := g.stillShared(ctx, dir, base); err != nil {
		return "", err
	}
	if o.Reviewed != nil && len(o.Reviewed) == 0 {
		return "", nil
	}
	stats, err := g.Changes(ctx, dir)
	if err != nil {
		return "", err
	}
	picked, err := pick(stats, o)
	if err != nil || len(picked) == 0 {
		return "", err
	}

	tmp, err := os.MkdirTemp("", "andre-index-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	was, err := readIndex(gitDir)
	if err != nil {
		return "", err
	}
	if err := was.write(filepath.Join(tmp, "index")); err != nil {
		return "", err
	}
	env := []string{"GPG_TTY=", "GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	run := func(args ...string) ([]byte, string, error) {
		args = append([]string{"--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.splitIndex=false"}, args...)
		return g.runWith(ctx, dir, env, stopGroup, args...)
	}
	git := func(args ...string) ([]byte, error) {
		out, stderr, err := run(args...)
		if err != nil {
			return nil, stepError("git "+args[0], err, stderr)
		}
		return out, nil
	}
	staged := func() ([]Stat, error) {
		out, err := git("diff-index", "--cached", "--no-renames", "--no-ext-diff", "--no-abbrev", "--raw", "-z", base)
		if err != nil {
			return nil, err
		}
		return parseStats(out)
	}
	tree, err := git("write-tree", "--missing-ok") // for the journal
	if err != nil {
		return "", err
	}
	var there, gone []string
	for _, s := range picked {
		if s.Mode == "" {
			gone = append(gone, s.Path)
		} else {
			there = append(there, s.Path)
		}
	}
	if err := stagePaths(there, gone, git); err != nil {
		return "", err
	}
	// What else the user staged stays so, but in their index, not in this commit.
	now, err := staged()
	if err != nil {
		return "", err
	}
	var others []string
	for _, s := range now {
		if !slices.ContainsFunc(picked, func(p Stat) bool { return p.Path == s.Path }) {
			others = append(others, s.Path)
		}
	}
	err = withList(others, func(from ...string) error {
		_, err := git(append([]string{"reset", "-q"}, from...)...)
		return err
	})
	if err != nil {
		return "", err
	}
	if now, err = staged(); err != nil {
		return "", err
	}
	if o.Reviewed != nil {
		if err := changedSince(o.Reviewed, now); err != nil {
			return "", err
		}
	}
	if len(now) == 0 {
		return "", nil
	}

	step(StepCommit)
	if strings.TrimSpace(o.Message) == "" {
		return "", errors.New("the commit needs a message")
	}
	if err := g.identity(ctx, dir); err != nil {
		return "", err
	}
	if err := j.save(underway{Commit: true, Old: before, Index: strings.TrimSpace(string(tree))}); err != nil {
		return "", err
	}
	_, stderr, commitErr := run("commit", "-q", "--message="+o.Message)
	// A cancel can come just after git made the commit.
	undo, cancel := undoContext(ctx)
	defer cancel()
	after, err := g.head(undo, dir)
	if err != nil {
		return "", err
	}
	if after != before {
		hash = after
		if err := g.indexFollows(undo, dir, base, after, nil); err != nil {
			return hash, err
		}
	}
	j.clear()
	if commitErr != nil {
		return hash, commitError("commit", commitErr, stderr)
	}
	return hash, nil
}

// pick is the part of stats, the changes on disk, that o names.
func pick(stats []Stat, o SyncOptions) ([]Stat, error) {
	named := func(s Stat) bool { return !s.Pointer }
	if o.Reviewed != nil {
		if err := changedSince(o.Reviewed, stats); err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		for _, r := range o.Reviewed {
			seen[r.Path] = true
		}
		named = func(s Stat) bool { return seen[s.Path] }
	}
	at := map[string]int{}
	in := make([]bool, len(stats))
	for i, s := range stats {
		at[s.Path], in[i] = i, named(s)
	}
	// A file and a folder of the same name replace each other: git cannot take one without the other.
	for again := true; again; {
		again = false
		for i, s := range stats {
			for d := filepath.Dir(s.Path); d != "."; d = filepath.Dir(d) {
				n, ok := at[d]
				if !ok || in[n] == in[i] {
					continue
				}
				if o.Reviewed != nil {
					return nil, fmt.Errorf("%s and %s take each other's place: sync both or neither", d, s.Path)
				}
				in[n], in[i], again = false, false, true // one is a pointer, which stays out
			}
		}
	}
	var picked []Stat
	for i, s := range stats {
		if in[i] {
			picked = append(picked, s)
		}
	}
	return picked, nil
}

// changedSince fails when git would not keep the same for each of reviewed as the user saw.
func changedSince(reviewed, now []Stat) error {
	type version struct{ hash, mode string }
	is := map[string]version{}
	for _, s := range now {
		is[s.Path] = version{s.Hash, s.Mode}
	}
	var files []string
	for _, r := range reviewed {
		if v, ok := is[r.Path]; !ok || v != (version{r.Hash, r.Mode}) {
			files = append(files, r.Path)
		}
	}
	if len(files) > 0 {
		return fmt.Errorf("%w: %s. Nothing was committed: look at the changes again", ErrChangedSince, list(files))
	}
	return nil
}

// stillShared refuses when the user took a file out of git but left it on disk and not ignored:
// it looks no longer shared, and a commit of what is on disk would keep it.
func (g Git) stillShared(ctx context.Context, dir, base string) error {
	removed, err := g.names(ctx, dir, "diff-index", "--cached", "--no-renames", "--diff-filter=D", "--name-only", "-z", base, "--")
	if err != nil || len(removed) == 0 {
		return err
	}
	untracked, err := g.names(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	if files := common(removed, untracked); len(files) > 0 {
		return fmt.Errorf("still shared: %s. It was taken out with git rm --cached, but it is still here and not ignored: add it to .gitignore first, or keep it with git add. Then sync again", list(files))
	}
	return nil
}

// indexFollows takes what a commit changed, but for the paths in except, into the user's index,
// which was not used for it.
func (g Git) indexFollows(ctx context.Context, dir, from, to string, except []string) error {
	if from == "" {
		var err error
		if from, err = g.emptyTree(ctx, dir); err != nil {
			return err
		}
	}
	paths, err := g.between(ctx, dir, from, to)
	if err != nil {
		return err
	}
	paths = slices.DeleteFunc(paths, func(p string) bool { return slices.Contains(except, p) })
	return withList(paths, func(list ...string) error {
		for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			_, stderr, err := g.write(ctx, dir, append([]string{"--literal-pathspecs", "reset", "-q"}, list...)...)
			if err == nil {
				return nil
			}
			if !strings.Contains(stderr, "index.lock") || time.Now().After(deadline) {
				return fmt.Errorf("the commit %.7s is made, but git's index could not follow it: %w. Sync again to repair that", to, stepError("git reset", err, stderr))
			}
		}
	})
}

// identity fails when git has no name or email to sign commits with. Git would make one up from
// the login and the host name.
func (g Git) identity(ctx context.Context, dir string) error {
	for _, who := range []string{"GIT_AUTHOR_IDENT", "GIT_COMMITTER_IDENT"} {
		_, _, err := g.run(ctx, dir, "-c", "user.useConfigOnly=true", "var", who)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return errors.New("git does not know who you are. Run these, then sync again:\n" +
				"  git config --global user.name \"Your Name\"\n" +
				"  git config --global user.email \"you@example.com\"")
		}
	}
	return nil
}

var signing = regexp.MustCompile(`(?i)\b(gpg|gpgsm|sign|signing|ssh-keygen)\b`)

// commitError is the error of a command that makes commits, with a way out when signing failed.
func commitError(what string, err error, stderr string) error {
	e := stepError(what, err, stderr)
	switch {
	case exitCode(err) < 0:
	case strings.Contains(stderr, "failed to write commit object") && signing.MatchString(stderr):
		return fmt.Errorf("%w. Sign in the terminal, or run git commit yourself", e)
	case strings.TrimSpace(stderr) == "":
		return fmt.Errorf("%w: a git hook may have refused it", e)
	}
	return e
}

func (g Git) count(ctx context.Context, dir string, revs ...string) (int, error) {
	out, stderr, err := g.run(ctx, dir, append([]string{"rev-list", "--count"}, revs...)...)
	if err != nil {
		return 0, stepError("count commits", err, stderr)
	}
	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// names runs a git command that prints paths with -z.
func (g Git) names(ctx context.Context, dir string, args ...string) ([]string, error) {
	out, stderr, err := g.run(ctx, dir, append([]string{"-c", "core.fsmonitor=false"}, args...)...)
	if err != nil {
		return nil, stepError("list files", err, stderr)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// lostRace matches git's reasons for a push that came after someone else's.
var lostRace = regexp.MustCompile(`fetch first|non-fast-forward|cannot lock ref|failed to update ref|incorrect old value|reference already exists`)

// push sends the commit tip of the branch, never by force. raced is true when the remote moved since the fetch.
func (g Git) push(ctx context.Context, dir, tip, branch string, r remote) (raced bool, err error) {
	// Tags are not in what the user reviewed, and a submodule's commit must be where others get it.
	args := []string{"push", "-q", "--porcelain", "--no-follow-tags", "--recurse-submodules=check"}
	out, stderr, err := g.write(ctx, dir, append(args, r.name, tip+":"+r.branch)...)
	if err == nil && !r.follows { // as -u does, which needs the name of the branch instead of a commit
		for _, set := range [][2]string{{"remote", r.name}, {"merge", r.branch}} {
			if _, stderr, err := g.write(ctx, dir, "config", "branch."+branch+"."+set[0], set[1]); err != nil {
				return false, stepError("follow "+r.name+", after the push", err, stderr)
			}
		}
	}
	if err == nil {
		return false, nil
	}
	what := "push to " + r.name
	if _, after, ok := strings.Cut(stderr, "not be found on any remote:\n"); ok {
		var subs []string
		for _, l := range strings.Split(after, "\n") {
			if !strings.HasPrefix(l, "  ") {
				break
			}
			subs = append(subs, strings.TrimSpace(l))
		}
		return false, fmt.Errorf("%s: %s has commits that its own remote does not have, so nobody else could get them. Run git push in that folder, then sync again", what, list(subs))
	}
	for _, l := range strings.Split(string(out), "\n") {
		// "!\tfrom:to\t[rejected] (reason)"
		if f := strings.Split(l, "\t"); len(f) == 3 && f[0] == "!" {
			said := ""
			for _, e := range strings.Split(stderr, "\n") {
				if m, ok := strings.CutPrefix(e, "remote: "); ok && strings.TrimSpace(m) != "" {
					said += ": " + strings.TrimSpace(m)
				}
			}
			return lostRace.MatchString(f[2]), fmt.Errorf("%s: %s", what, redact(f[2]+said, r.urls...))
		}
	}
	// Git's last line only says that it failed; the reason, such as a hook's, is before it.
	var lines []string
	for _, l := range strings.Split(stderr, "\n") {
		if strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "error: failed to push some refs") {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return false, fmt.Errorf("%w: a git hook may have refused it", stepError(what, err, ""))
	}
	return false, stepError(what, err, strings.Join(lines, "\n"), r.urls...)
}

// Message is the commit message for changes made on machine, such as "nvim, git: update from
// workbench".
func Message(changes []Stat, machine string) string {
	var parts []string
	for _, c := range changes {
		part, _, _ := strings.Cut(c.Path, "/")
		part = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, part)
		if !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	}
	text := "update from " + machine
	if n := len(parts); n > 3 {
		return fmt.Sprintf("%s and %d more: %s", strings.Join(parts[:3], ", "), n-3, text)
	} else if n > 0 {
		return strings.Join(parts, ", ") + ": " + text
	}
	return text
}
