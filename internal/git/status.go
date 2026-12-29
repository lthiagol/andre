package git

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Change is one path that differs from the repo's last commit, or is not in it.
type Change struct{ Path, Code string } // Code: "M", "A", "D", "R", "?" or "U" (conflict); Path relative to the repo, for a rename the new one

// Status is the state of a dotfiles repo.
type Status struct {
	Repo          bool   // false: the folder is not the top of a git repo; the rest is empty
	Branch        string // "" when detached
	Upstream      string // "" when none
	Ahead, Behind int
	Changes       []Change // by Path
	Busy          string   // "rebase", "merge" or "cherry-pick" when one is unfinished, else ""
	Remote        string   // origin's URL without any user name or password in it, "" when none
}

// Status reads the repo that dir is the top of. Looking takes no lock on the repo. core.fsmonitor
// is never run; the repo's clean filters (git-lfs, git-crypt) are, as git needs them for an exact
// answer.
func (g Git) Status(ctx context.Context, dir string) (Status, error) {
	if _, err := os.Stat(dir); err != nil {
		return Status{}, fmt.Errorf("status %s: %w", dir, err)
	}
	gitDir, isRepo, err := g.locate(ctx, dir)
	if err != nil || !isRepo {
		return Status{}, err
	}
	out, stderr, err := g.run(ctx, dir, "-c", "core.quotepath=off", "-c", "core.fsmonitor=false",
		"-c", "status.renames=true", "--no-optional-locks",
		"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return Status{}, failure("status "+dir, err, stderr, "")
	}
	s, err := parse(out)
	if err != nil {
		return Status{}, fmt.Errorf("status %s: %w", dir, err)
	}
	s.Repo = true
	s.Busy = busy(gitDir)
	remote, stderr, err := g.run(ctx, dir, "-c", "core.fsmonitor=false", "config", "--get", "remote.origin.url")
	var exit *exec.ExitError
	switch {
	case err == nil:
		s.Remote = remoteWithoutUser(strings.TrimSpace(string(remote)))
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		// origin is not set: Remote stays ""
	default:
		return Status{}, failure("status "+dir+": origin", err, stderr, "")
	}
	return s, nil
}

// locate finds the top of the repo around dir and its git folder. isRepo is false when dir is
// not that top: no repo, or a folder inside one.
func (g Git) locate(ctx context.Context, dir string) (gitDir string, isRepo bool, err error) {
	out, stderr, err := g.run(ctx, dir, "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel", "--absolute-git-dir")
	if err != nil {
		// A bare repo is not a work tree, so it is not a repo here. A folder that has a .git
		// but git cannot read it is damaged: that is an error, not a plain folder.
		if strings.Contains(stderr, "must be run in a work tree") {
			return "", false, nil
		}
		if _, statErr := os.Lstat(filepath.Join(dir, ".git")); strings.Contains(stderr, "not a git repository") && errors.Is(statErr, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, failure("status "+dir, err, stderr, "")
	}
	lines := strings.SplitN(strings.TrimRight(string(out), "\n"), "\n", 2)
	if len(lines) != 2 {
		return "", false, fmt.Errorf("status %s: unexpected output from git rev-parse", dir)
	}
	a, errA := os.Stat(lines[0])
	b, errB := os.Stat(dir)
	if errA != nil || errB != nil {
		return "", false, fmt.Errorf("status %s: %w", dir, errors.Join(errA, errB))
	}
	return lines[1], os.SameFile(a, b), nil
}

// parse reads `git status --porcelain=v2 --branch -z` output.
func parse(out []byte) (Status, error) {
	var s Status
	fields := strings.Split(string(out), "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		switch {
		case f == "":
		case strings.HasPrefix(f, "# branch.head "):
			if head := strings.TrimPrefix(f, "# branch.head "); head != "(detached)" {
				s.Branch = head
			}
		case strings.HasPrefix(f, "# branch.upstream "):
			s.Upstream = strings.TrimPrefix(f, "# branch.upstream ")
		case strings.HasPrefix(f, "# branch.ab "):
			ahead, behind, ok := strings.Cut(strings.TrimPrefix(f, "# branch.ab "), " ")
			var errA, errB error
			if ok {
				s.Ahead, errA = strconv.Atoi(strings.TrimPrefix(ahead, "+"))
				s.Behind, errB = strconv.Atoi(strings.TrimPrefix(behind, "-"))
			}
			if !ok || errA != nil || errB != nil {
				return Status{}, fmt.Errorf("unexpected %q", f)
			}
		case strings.HasPrefix(f, "# "):
			// branch.oid and other headers are not needed
		case strings.HasPrefix(f, "1 "): // ordinary change: "1 XY sub mH mI mW hH hI path"
			p := strings.SplitN(f, " ", 9)
			s.Changes = append(s.Changes, Change{Path: p[8], Code: code(p[1])})
		case strings.HasPrefix(f, "2 "): // rename or copy: the old path is the next field
			p := strings.SplitN(f, " ", 10)
			s.Changes = append(s.Changes, Change{Path: p[9], Code: renamed(p[1])})
			i++
		case strings.HasPrefix(f, "u "): // unmerged: "u XY sub m1 m2 m3 mW h1 h2 h3 path"
			p := strings.SplitN(f, " ", 11)
			s.Changes = append(s.Changes, Change{Path: p[10], Code: "U"})
		case strings.HasPrefix(f, "? "):
			s.Changes = append(s.Changes, Change{Path: f[2:], Code: "?"})
		default:
			return Status{}, fmt.Errorf("unexpected status entry %q", f)
		}
	}
	slices.SortFunc(s.Changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return s, nil
}

// code is the one letter for an XY pair. The working tree wins, so a file deleted from disk
// shows D even when it was staged as modified; index-only changes show their X letter.
func code(xy string) string {
	c := xy[1]
	if c == '.' {
		c = xy[0]
	}
	switch c {
	case 'A':
		return "A"
	case 'D':
		return "D"
	}
	return "M" // M, and T (type change) shows as modified
}

// renamed is the code of a rename or copy entry "2 XY". A rename stays R when it is edited, and
// is D when its file is gone from disk. A copy is a new file, so A.
func renamed(xy string) string {
	switch {
	case xy[1] == 'D':
		return "D"
	case xy[0] == 'C':
		return "A"
	}
	return "R"
}

// busy names the operation that is unfinished in the git folder, if any.
func busy(gitDir string) string {
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(gitDir, name))
		return err == nil
	}
	switch {
	case has("rebase-merge"), has("rebase-apply"):
		return "rebase"
	case has("MERGE_HEAD"):
		return "merge"
	case has("CHERRY_PICK_HEAD"):
		return "cherry-pick"
	}
	return ""
}

// Branches lists the branches that have commits: the local ones, then those of remotes, such as
// origin/main.
func (g Git) Branches(ctx context.Context, dir string) ([]string, error) {
	out, stderr, err := g.run(ctx, dir, "for-each-ref", "--format=%(refname) %(symref)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, failure("branches of "+dir, err, stderr, "")
	}
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		ref, symref, _ := strings.Cut(line, " ")
		if ref == "" || symref != "" {
			continue // origin/HEAD only points at another one
		}
		ref = strings.TrimPrefix(ref, "refs/heads/")
		names = append(names, strings.TrimPrefix(ref, "refs/remotes/"))
	}
	return names, nil
}

// Ignored says whether git leaves path, in the repo at dir, out of its commits. The file need not be
// there. Without a repo nothing is ignored.
func (g Git) Ignored(ctx context.Context, dir, path string) (bool, error) {
	_, _, err := g.run(ctx, dir, "check-ignore", "-q", "--", path)
	var exit *exec.ExitError
	if errors.As(err, &exit) { // 1: not ignored, 128: no repo
		return false, nil
	}
	return err == nil, err
}

// Includes are the paths that the config file at path includes for every use, as written there. What
// an includeIf names is not among them.
func (g Git) Includes(ctx context.Context, path string) ([]string, error) {
	out, stderr, err := g.run(ctx, "", "config", "-f", path, "-z", "--get-all", "include.path")
	switch {
	case exitCode(err) == 1: // the key is not there
		return nil, nil
	case err != nil:
		return nil, stepError("read "+path, err, stderr)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}
