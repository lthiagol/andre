package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"andre/e2e/world"
)

// statusOf reads the status of dir as the workbench machine sees git.
func statusOf(t *testing.T, w world.World, dir string) Status {
	t.Helper()
	s, err := Git{Env: w.Env(world.Workbench, "")}.Status(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func wantStatus(t *testing.T, got, want Status) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("status:\n got %+v\nwant %+v", got, want)
	}
}

func TestStatusSynced(t *testing.T) {
	w := mocked(t, "synced")
	wantStatus(t, statusOf(t, w, w.Repo(world.Workbench)), Status{
		Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote(),
	})
}

func TestStatusListsEveryChange(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# edited\n")
	if err := os.Remove(filepath.Join(repo, "bash/.profile")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "tmux/.tmux.conf"), "set -g mouse on\n")
	gitIn(t, w, repo, "add", "tmux/.tmux.conf")
	writeFile(t, filepath.Join(repo, "starship/new.toml"), "x = 1\n")
	gitIn(t, w, repo, "add", "starship/new.toml")
	gitIn(t, w, repo, "mv", "git/.gitconfig", "git/my config.gitconfig")
	writeFile(t, filepath.Join(repo, "notes with spaces.txt"), "n\n")
	writeFile(t, filepath.Join(repo, "scratch/a.txt"), "a\n")
	writeFile(t, filepath.Join(repo, "scratch/b.txt"), "b\n")
	writeFile(t, filepath.Join(repo, "\"quoted\nnew line ü.txt\""), "q\n")

	wantStatus(t, statusOf(t, w, repo), Status{
		Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote(),
		Changes: []Change{
			{Path: "\"quoted\nnew line ü.txt\"", Code: "?"},
			{Path: "bash/.bashrc", Code: "M"},
			{Path: "bash/.profile", Code: "D"},
			{Path: "git/my config.gitconfig", Code: "R"},
			{Path: "notes with spaces.txt", Code: "?"},
			{Path: "scratch/a.txt", Code: "?"},
			{Path: "scratch/b.txt", Code: "?"},
			{Path: "starship/new.toml", Code: "A"},
			{Path: "tmux/.tmux.conf", Code: "M"},
		},
	})
}

func TestStatusAheadAndBehind(t *testing.T) {
	w := mocked(t, "git-conflict")
	repo := w.Repo(world.Workbench)
	// Before the fetch the server's push is unknown here.
	wantStatus(t, statusOf(t, w, repo), Status{
		Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote(),
		Changes: []Change{{Path: "tmux/.tmux.conf", Code: "M"}},
	})
	gitIn(t, w, repo, "fetch", "-q")
	wantStatus(t, statusOf(t, w, repo), Status{
		Repo: true, Branch: "main", Upstream: "origin/main", Behind: 1, Remote: w.Remote(),
		Changes: []Change{{Path: "tmux/.tmux.conf", Code: "M"}},
	})
	gitIn(t, w, repo, "commit", "-q", "-am", "local tmux change")
	wantStatus(t, statusOf(t, w, repo), Status{
		Repo: true, Branch: "main", Upstream: "origin/main", Ahead: 1, Behind: 1, Remote: w.Remote(),
	})
}

func TestStatusRebaseInProgress(t *testing.T) {
	w := mocked(t, "git-conflict")
	repo := w.Repo(world.Workbench)
	gitIn(t, w, repo, "fetch", "-q")
	gitIn(t, w, repo, "commit", "-q", "-am", "local tmux change")
	if out, err := gitRun(w, repo, "rebase", "origin/main"); err == nil {
		t.Fatalf("rebase did not conflict:\n%s", out)
	}
	wantStatus(t, statusOf(t, w, repo), Status{
		Repo: true, Busy: "rebase", Remote: w.Remote(),
		Changes: []Change{{Path: "tmux/.tmux.conf", Code: "U"}},
	})
}

func TestStatusDetachedAndNoUpstream(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	gitIn(t, w, repo, "checkout", "-q", "-b", "topic")
	wantStatus(t, statusOf(t, w, repo), Status{Repo: true, Branch: "topic", Remote: w.Remote()})
	gitIn(t, w, repo, "checkout", "-q", "--detach")
	wantStatus(t, statusOf(t, w, repo), Status{Repo: true, Remote: w.Remote()})
}

func TestStatusRepoWithoutCommits(t *testing.T) {
	w := mocked(t, "synced")
	g := Git{Env: w.Env(world.Workbench, "")}
	dir := t.TempDir()
	if err := g.Init(context.Background(), dir, ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a.txt"), "a\n")
	s, err := g.Status(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, s, Status{Repo: true, Branch: "main", Changes: []Change{{Path: "a.txt", Code: "?"}}})
}

func TestStatusNotARepo(t *testing.T) {
	w := mocked(t, "synced")
	wantStatus(t, statusOf(t, w, w.Home(world.Workbench)), Status{})
}

func TestStatusFolderInsideARepo(t *testing.T) {
	w := mocked(t, "synced")
	wantStatus(t, statusOf(t, w, filepath.Join(w.Repo(world.Workbench), "bash")), Status{})
}

func TestStatusHidesCredentials(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	cases := map[string]string{
		"https://demo:s3cret@example.com/me/dots.git":  "https://example.com/me/dots.git",
		"git@example.com:me/dots.git":                  "example.com:me/dots.git",
		"https://demo:s3c/ret@example.com/me/dots.git": "https://example.com/me/dots.git",
		"https://example.com/me/dots.git?token=s3cret": "https://example.com/me/dots.git",
	}
	for url, want := range cases {
		gitIn(t, w, repo, "remote", "set-url", "origin", url)
		s := statusOf(t, w, repo)
		if s.Remote != want {
			t.Errorf("remote for %q = %q, want %q", url, s.Remote, want)
		}
		if strings.Contains(fmt.Sprint(s), "s3cret") {
			t.Errorf("status shows the password: %+v", s)
		}
	}
}

// A GIT_DIR left in the environment must not point git at another repo.
func TestStatusIgnoresRepoVariables(t *testing.T) {
	w := mocked(t, "synced")
	env := append(w.Env(world.Workbench, ""), "GIT_DIR=/nonexistent", "GIT_WORK_TREE=/nonexistent", "GIT_INDEX_FILE=/nonexistent")
	s, err := Git{Env: env}.Status(context.Background(), w.Repo(world.Workbench))
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, s, Status{Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote()})
}

func TestStatusNeverRunsFsmonitor(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	marker := filepath.Join(t.TempDir(), "ran")
	script := filepath.Join(t.TempDir(), "fsmonitor.sh")
	writeFile(t, script, "#!/bin/sh\necho ran > "+marker+"\n")
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, w, repo, "config", "core.fsmonitor", script)
	statusOf(t, w, repo)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("status ran the repo's core.fsmonitor: %v", err)
	}
}

func TestStatusRenameCodes(t *testing.T) {
	t.Run("renamed then edited stays R", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		gitIn(t, w, repo, "mv", "git/.gitconfig", "git/new.gitconfig")
		writeFile(t, filepath.Join(repo, "git/new.gitconfig"), "[user]\n")
		wantStatus(t, statusOf(t, w, repo), Status{
			Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote(),
			Changes: []Change{{Path: "git/new.gitconfig", Code: "R"}},
		})
	})
	t.Run("renamed then deleted from disk is D", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		gitIn(t, w, repo, "mv", "git/.gitconfig", "git/new.gitconfig")
		if err := os.Remove(filepath.Join(repo, "git/new.gitconfig")); err != nil {
			t.Fatal(err)
		}
		wantStatus(t, statusOf(t, w, repo), Status{
			Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote(),
			Changes: []Change{{Path: "git/new.gitconfig", Code: "D"}},
		})
	})
	t.Run("copy is A even when the user asks for copies", func(t *testing.T) {
		w := mocked(t, "synced")
		repo := w.Repo(world.Workbench)
		gitIn(t, w, repo, "config", "status.renames", "copies")
		orig, err := os.ReadFile(filepath.Join(repo, "bash/.bashrc"))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(repo, "bash/.bashrc.copy"), string(orig))
		writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# edited\n")
		gitIn(t, w, repo, "add", "bash")
		wantStatus(t, statusOf(t, w, repo), Status{
			Repo: true, Branch: "main", Upstream: "origin/main", Remote: w.Remote(),
			Changes: []Change{
				{Path: "bash/.bashrc", Code: "M"},
				{Path: "bash/.bashrc.copy", Code: "A"},
			},
		})
	})
}

func TestStatusDamagedRepoIsAnError(t *testing.T) {
	w := mocked(t, "synced")
	repo := w.Repo(world.Workbench)
	if err := os.Remove(filepath.Join(repo, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	s, err := Git{Env: w.Env(world.Workbench, "")}.Status(context.Background(), repo)
	if err == nil {
		t.Fatalf("damaged repo: no error, status %+v", s)
	}
	if s.Repo {
		t.Errorf("damaged repo: Repo = true")
	}
}

func TestStatusBareRepoIsNotARepo(t *testing.T) {
	w := mocked(t, "synced")
	bare := filepath.Join(t.TempDir(), "bare.git")
	gitIn(t, w, filepath.Dir(bare), "init", "-q", "--bare", bare)
	wantStatus(t, statusOf(t, w, bare), Status{})
}
