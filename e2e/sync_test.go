//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// gitSays runs git on a machine and returns its output.
func gitSays(t *testing.T, w world.World, machine string, args ...string) string {
	t.Helper()
	out, code := on(t, w, machine, "git", args...)
	if code != 0 {
		t.Fatalf("git %q: exit %d\n%s", args, code, out)
	}
	return strings.TrimSpace(out)
}

func remoteLog(t *testing.T, w world.World) string {
	t.Helper()
	return gitSays(t, w, world.Workbench, "-C", w.Remote(), "log", "--format=%s", "main")
}

// serverPushes sends a file from the server.
func serverPushes(t *testing.T, w world.World, file, text string) {
	t.Helper()
	dir := w.Repo(world.Server)
	writeFile(t, filepath.Join(dir, file), text)
	gitSays(t, w, world.Server, "-C", dir, "add", "-A")
	gitSays(t, w, world.Server, "-C", dir, "commit", "-q", "-m", "from the server")
	gitSays(t, w, world.Server, "-C", dir, "push", "-q")
}

func TestSyncBetweenTwoMachines(t *testing.T) {
	w := newWorld(t, "synced")
	live := filepath.Join(w.Home(world.Workbench), ".bashrc") // a link into the repo
	if err := os.WriteFile(live, []byte("export A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := tree(t, w.Dir)
	must(t, w, 2, []string{"M bash/.bashrc  +1 -", "message  bash: update from ", "commit   1 file", "push     0 earlier commits", "add --yes"}, "sync")
	sameTree(t, tree(t, w.Dir), before)
	must(t, w, 0, []string{"Committed 1 file, pushed 1 commit."}, "sync", "--yes", "-m", "one alias")
	if got := remoteLog(t, w); got != "one alias\ndemo dotfiles" {
		t.Errorf("the remote has %q", got)
	}
	must(t, w, 0, []string{"Nothing to send or fetch"}, "sync", "--yes")

	out, code := on(t, w, world.Server, "andre", "sync", "--yes")
	if code != 0 || !strings.Contains(out, "Pulled 1 commit.") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if got := readFile(t, filepath.Join(w.Home(world.Server), ".bashrc")); got != "export A=1\n" {
		t.Errorf("the server has %q", got)
	}
}

func TestSyncThenStow(t *testing.T) {
	w := newWorld(t, "synced")
	serverPushes(t, w, "nvim/.config/nvim/new.lua", "-- new\n")
	must(t, w, 1, []string{"Pulled 1 commit.", "Next: andre stow\n"}, "sync", "--yes")
	must(t, w, 0, []string{"1 to link"}, "stow", "--yes")
	must(t, w, 0, nil, "sync", "--yes")
}

func TestSyncConflictPushesNothing(t *testing.T) {
	w := newWorld(t, "git-conflict")
	was := remoteLog(t, w)
	file := filepath.Join(w.Repo(world.Workbench), "tmux/.tmux.conf")
	mine := readFile(t, file)
	must(t, w, 2, []string{"Nothing was pushed", "is safe here", "Your files are as they were.", "  cd ~/dotfiles\n  git pull --rebase origin main\n", "  git add tmux/.tmux.conf\n  git rebase --continue\n"}, "sync", "--yes", "-m", "more history")
	if got := remoteLog(t, w); got != was {
		t.Errorf("the remote has %q, had %q", got, was)
	}
	if got := readFile(t, file); got != mine {
		t.Errorf("the file is %q, was %q", got, mine)
	}
	if got := gitSays(t, w, world.Workbench, "-C", w.Repo(world.Workbench), "log", "-1", "--format=%s"); got != "more history" {
		t.Errorf("the last commit is %q", got)
	}

	// A second sync says the files and commits once: the commit is there already.
	out := must(t, w, 2, []string{"Your files and commits are as they were."}, "sync", "--yes")
	if strings.Contains(out, "Your files are as they were.") {
		t.Errorf("the second sync says the files twice:\n%s", out)
	}
	if got := remoteLog(t, w); got != was {
		t.Errorf("the remote has %q, had %q", got, was)
	}

	// The commands it prints do resolve it.
	dir := w.Repo(world.Workbench)
	if _, code := on(t, w, world.Workbench, "git", "-C", dir, "pull", "-q", "--rebase", "origin", "main"); code == 0 {
		t.Fatal("git pull --rebase finds no conflict")
	}
	must(t, w, 2, []string{"a rebase is not finished", "git rebase --abort"}, "sync", "--yes")
	writeFile(t, file, mine)
	gitSays(t, w, world.Workbench, "-C", dir, "add", "tmux/.tmux.conf")
	gitSays(t, w, world.Workbench, "-C", dir, "-c", "core.editor=true", "rebase", "--continue")
	must(t, w, 0, []string{"Pushed 1 commit."}, "sync", "--yes")
}

// TestSyncAfterAPackageIsGone: its links were not made by andre, and still nobody is left with a
// dead one that nothing tells of.
func TestSyncAfterAPackageIsGone(t *testing.T) {
	w := newWorld(t, "synced")
	dir := w.Repo(world.Server)
	gitSays(t, w, world.Server, "-C", dir, "rm", "-q", "-r", "btop")
	gitSays(t, w, world.Server, "-C", dir, "commit", "-q", "-m", "no btop")
	gitSays(t, w, world.Server, "-C", dir, "push", "-q")
	must(t, w, 1, []string{"Pulled 1 commit.", "Next: andre s"}, "sync", "--yes")
	must(t, w, 1, []string{".config/btop/btop.conf"}, "status")
}

func TestSyncAsksForSecretsAnywhere(t *testing.T) {
	const key = "-----BEGIN OPENSSH " + "PRIVATE KEY-----\n"
	w := newWorld(t, "synced")
	dir := w.Repo(world.Workbench)
	writeFile(t, filepath.Join(dir, "bash/old"), key)
	gitSays(t, w, world.Workbench, "-C", dir, "add", "-A")
	gitSays(t, w, world.Workbench, "-C", dir, "commit", "-q", "-m", "wip")
	writeFile(t, filepath.Join(dir, "bash/big.txt"), strings.Repeat("x\n", 150_000)+key)
	writeFile(t, filepath.Join(dir, "bash/bin.dat"), "\x00\x01\x02"+key)
	must(t, w, 2, []string{"bash/big.txt  +150001  ! may be a secret: line 150001: a private key", "bash/bin.dat  binary  ! may be a secret: a private key",
		": bash/old  ! may be a secret: line 1: a private key", "--allow-secrets"}, "sync", "--yes")
	if got := remoteLog(t, w); got != "demo dotfiles" {
		t.Errorf("the remote has %q", got)
	}
}
