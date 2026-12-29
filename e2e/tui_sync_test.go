//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"andre/e2e/world"
)

// sync presses enter like a user who read the list: Sync takes no yes right after it changed.
func (x *terminal) sync() *terminal {
	x.t.Helper()
	time.Sleep(600 * time.Millisecond)
	return x.send(enter)
}

func TestTUISyncs(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	for _, rel := range []string{".bashrc", ".gitconfig"} {
		f, err := os.OpenFile(filepath.Join(home, rel), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("# mine\n")
		if f.Close() != nil || err != nil {
			t.Fatal(err)
		}
	}
	serverPushes(t, w, "nvim/.config/nvim/new.lua", "-- new\n")

	x := openTUI(t, w, world.Workbench).see("2 files to commit")
	x.click("↻ Sync").see("SYNC  ~/dotfiles", "bash/.bashrc", "+# mine", "bash, git: update from ")
	x.send(down+" ").see("1 of 2 files to commit", "message   bash: update from ")
	x.send("e\x15one alias" + enter).see("message   one alias").sync()
	// Git config is left out and changed, and the remote is ahead: git cannot rebase over it.
	x.see("IT DID NOT WORK", "git/.gitconfig").send(enter).see("0 of 1 file to commit", "1 commit to push", "1 to pull")
	x.send(" ").see("message   git: update from ").send("e\x15" + "colours" + enter).see("message   colours").sync()
	x.see("STOW WORKBENCH", "1 link to make", "new.lua", "enter apply").send(enter).see("in sync", "Linked 1 file.").quit()

	if got, want := remoteLog(t, w), "colours\none alias\nfrom the server\ndemo dotfiles"; got != want {
		t.Errorf("the remote has %q, want %q", got, want)
	}
	must(t, w, 0, []string{"in sync", "clean"}, "status")
}

func TestTUISyncConflict(t *testing.T) {
	w := newWorld(t, "git-conflict")
	was := remoteLog(t, w)
	x := openTUI(t, w, world.Workbench).see("1 file to commit").send("y").see("message   tmux: update").sync()
	x.see("CHANGED HERE AND ON THE REMOTE", "Nothing was pushed", "git pull --rebase", "git rebase --continue")
	x.click(" Close  ").see("0 files to commit", "1 commit to push").sync()
	x.see("CHANGED HERE AND ON THE REMOTE", "Your files and commits are as they were.")
	x.click(" Close  ").quit()
	if got := remoteLog(t, w); got != was {
		t.Errorf("the remote has %q, had %q", got, was)
	}
}

// TestTUISyncDoesNotSendWhatJustCame: the enter comes with the file, and again after it is listed.
func TestTUISyncDoesNotSendWhatJustCame(t *testing.T) {
	w := newWorld(t, "synced")
	repo := w.Repo(world.Workbench)
	writeFile(t, filepath.Join(repo, "bash/.bashrc"), "# mine\n")
	x := openTUI(t, w, world.Workbench).see("1 file to commit").send("y").see("message   bash: update")
	time.Sleep(600 * time.Millisecond)
	writeFile(t, filepath.Join(repo, "bash/work-notes.txt"), "private\n")
	x.send("r").see("1 of 2 files to commit", "□ bash/work-notes.txt").sendNow(enter)
	time.Sleep(300 * time.Millisecond)
	if got := remoteLog(t, w); got != "demo dotfiles" {
		t.Fatalf("the remote has %q", got)
	}
	x.sync().see("Committed 1 file, pushed 1 commit.").quit()
	if got := gitSays(t, w, world.Workbench, "-C", w.Remote(), "show", "--name-only", "--format=", "main"); got != "bash/.bashrc" {
		t.Errorf("the remote got %q", got)
	}
}
