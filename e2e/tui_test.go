//go:build e2e

package e2e

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/cvt"
	"github.com/creack/pty"

	"andre/e2e/world"
)

// terminal is andre in a pseudo-terminal, with an emulator that draws what it sends and answers
// what it asks.
type terminal struct {
	t      *testing.T
	pty    io.ReadWriteCloser
	resize func(w, h int)
	cmd    *exec.Cmd
	ended  chan struct{} // the output ended

	mu    sync.Mutex
	emu   *cvt.Emulator
	title string
}

func openTUI(t *testing.T, w world.World, machine string, env ...string) *terminal {
	t.Helper()
	const width, height = 120, 40
	cmd := exec.Command(filepath.Join(binDir, "andre"))
	cmd.Dir = w.Home(machine)
	cmd.Env = append(w.Env(machine, binDir), append([]string{"TERM=xterm-256color"}, env...)...)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: width, Rows: height})
	if err != nil {
		t.Fatal(err)
	}
	x := &terminal{t: t, pty: f, cmd: cmd, ended: make(chan struct{}), emu: cvt.NewEmulator(width, height)}
	x.emu.SetCallbacks(cvt.Callbacks{Title: func(s string) { x.title = s }})
	x.resize = func(w, h int) {
		x.mu.Lock()
		x.emu.Resize(w, h)
		x.mu.Unlock()
		if err := pty.Setsize(f, &pty.Winsize{Cols: uint16(w), Rows: uint16(h)}); err != nil {
			t.Fatal(err)
		}
	}
	go func() {
		defer close(x.ended)
		buf := make([]byte, 32*1024)
		for {
			n, err := f.Read(buf)
			x.mu.Lock()
			_, _ = x.emu.Write(buf[:n])
			x.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() { _, _ = io.Copy(f, x.emu) }() // the answers
	t.Cleanup(func() {
		_ = cmd.Process.Kill() // nothing to do when it has ended
		_ = f.Close()
		<-x.ended
		_ = x.emu.Close()
	})
	return x
}

func (x *terminal) screen() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.emu.String()
}

func (x *terminal) altScreen() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.emu.IsAltScreen()
}

// see waits until the screen has every text.
func (x *terminal) see(texts ...string) *terminal {
	x.t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		screen, missing := x.screen(), ""
		for _, text := range texts {
			if !strings.Contains(screen, text) {
				missing = text
			}
		}
		if missing == "" {
			return x
		}
		if time.Now().After(end) {
			x.t.Fatalf("the screen never showed %q:\n%s", missing, screen)
		}
	}
}

// read waits like a user who reads the plan: a review takes no yes right after it opened, nor
// from a key that is held down.
func (x *terminal) read() {
	if strings.Contains(x.screen(), "enter apply") {
		time.Sleep(600 * time.Millisecond)
	}
}

func (x *terminal) send(keys string) *terminal {
	x.t.Helper()
	if strings.Contains(keys, enter) {
		x.read()
	}
	return x.sendNow(keys)
}

func (x *terminal) sendNow(keys string) *terminal {
	x.t.Helper()
	if _, err := io.WriteString(x.pty, keys); err != nil {
		x.t.Fatal(err)
	}
	return x
}

// click presses and lets go of the mouse on the first place that shows text.
func (x *terminal) click(text string) *terminal {
	x.t.Helper()
	x.see(text).read()
	for y, line := range strings.Split(x.screen(), "\n") {
		if i := strings.Index(line, text); i >= 0 {
			col := len([]rune(line[:i])) + 1
			at := ";" + strconv.Itoa(col) + ";" + strconv.Itoa(y+1)
			return x.sendNow("\x1b[<0" + at + "M\x1b[<0" + at + "m")
		}
	}
	x.t.Fatalf("%q went away", text)
	return x
}

// quit quits and checks that the terminal is as it was.
func (x *terminal) quit() {
	x.t.Helper()
	x.send("q")
	done := make(chan error, 1)
	go func() { done <- x.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			x.t.Fatalf("quit: %v", err)
		}
	case <-time.After(20 * time.Second):
		x.t.Fatalf("q does not quit:\n%s", x.screen())
	}
	<-x.ended
	if x.altScreen() || x.emu.CursorHidden() {
		x.t.Errorf("the terminal is left with alt screen %v, cursor hidden %v", x.altScreen(), x.emu.CursorHidden())
	}
}

const (
	enter = "\r"
	down  = "\x1b[B"
)

func TestTUIResolvesAConflict(t *testing.T) {
	const live = ".config/ghostty/config"
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	before := tree(t, home)

	x := openTUI(t, w, world.Workbench).see("3 to fix", "NEEDS YOU 3", "a different file is in the way")
	x.send("s").see("1 conflict to answer", "here   font-size = 18", "repo   font-size = 14", "waits for 1 answer")
	x.send(enter).send("r").see("1 conflict answered").send(enter)
	x.see("in sync", "Linked 3 files.", "Backup: ~/.local/state/andre/backup/", "Nothing needs you")
	if x.title != "andre" {
		t.Errorf("the title is %q", x.title)
	}
	x.quit()

	after := tree(t, home)
	if got, want := after[live], "-> ../../dotfiles/ghostty/.config/ghostty/config"; got != want {
		t.Errorf("%s is %q, want %q", live, got, want)
	}
	if after["dotfiles/ghostty/"+live] != before["dotfiles/ghostty/"+live] {
		t.Error("the repo's file changed")
	}
	backups, err := filepath.Glob(filepath.Join(home, ".local/state/andre/backup/*/home", live))
	if err != nil || len(backups) != 1 || readFile(t, backups[0]) != before[live] {
		t.Errorf("the backup is %v, %v", backups, err)
	}
	must(t, w, 0, []string{"in sync"}, "status")
}

func TestTUISwitchesTheProfileByMouse(t *testing.T) {
	w := newWorld(t, "synced")
	x := openTUI(t, w, world.Workbench).see("in sync")
	x.click("Choose profile").click("server     6 packages").see("▸ server").click(" Use here  ")
	x.see("USE SERVER", "3 links to remove", "profile: workbench → server").click(" Apply  ")
	x.see("in sync", "server  (base)", "tmux").quit()
	must(t, w, 0, []string{"profile  server\n", "in sync"}, "status")
	if got := tree(t, w.Home(world.Workbench))[".tmux.conf"]; got != "-> dotfiles/tmux/.tmux.conf" {
		t.Errorf(".tmux.conf is %q", got)
	}
}

func TestTUISetsAMachineUp(t *testing.T) {
	w := newWorld(t, "empty")
	// A clone made by hand: Open uses it.
	if out, code := on(t, w, world.Workbench, "git", "clone", "-q", w.Remote(), "dotfiles"); code != 0 {
		t.Fatal(out)
	}
	x := openTUI(t, w, world.Workbench).see("WELCOME TO A.N.D.R.E.")
	x.send(down+down).see("▸ Open").send(enter).see("PROFILE OF ", "notebook")
	x.click("workbench  7 packages").see("▸ workbench").send(enter).see("USE WORKBENCH", "3 files become links", "enter apply")
	x.send(enter).see("in sync", "7 of 7 packages linked").quit()
	if got, want := config(t, w), "repo: ~/dotfiles\nprofile: workbench\n"; got != want {
		t.Errorf("config.yml is %q, want %q", got, want)
	}
	must(t, w, 0, []string{"in sync"}, "status")
}

// TestTUIHeldEnterAppliesNothing: this terminal cannot say that a key repeats.
func TestTUIHeldEnterAppliesNothing(t *testing.T) {
	w := newWorld(t, "links")
	before := tree(t, w.Home(world.Workbench))
	x := openTUI(t, w, world.Workbench).see("2 to fix").send("s").see("enter apply")
	for range 40 {
		x.sendNow(enter)
		time.Sleep(33 * time.Millisecond)
	}
	x.see("STOW WORKBENCH").send("\x1b").see("THIS MACHINE", "2 to fix").quit()
	after := tree(t, w.Home(world.Workbench))
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s is %q, was %q", path, after[path], was)
		}
	}
}

// TestTUIPressingEnterAgainApplies: an enter that came too early does not make the wait longer.
func TestTUIPressingEnterAgainApplies(t *testing.T) {
	w := newWorld(t, "links")
	x := openTUI(t, w, world.Workbench).see("2 to fix").send("s").see("STOW WORKBENCH", "enter apply")
	x.sendNow(enter) // too early
	time.Sleep(500 * time.Millisecond)
	x.sendNow(enter).see("in sync", "Nothing needs you").quit()
	must(t, w, 0, []string{"in sync"}, "status")
}

// TestTUIFinishesWhenTheTerminalCloses: SIGHUP must not cut a plan off halfway.
func TestTUIFinishesWhenTheTerminalCloses(t *testing.T) {
	const files = 3000
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	dir := filepath.Join(w.Repo(world.Workbench), "bash/.many")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range files {
		if err := os.WriteFile(filepath.Join(dir, "f"+strconv.Itoa(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	x := openTUI(t, w, world.Workbench).see("1 to fix").send("s").see("3000 links to make", "enter apply").send(enter)
	x.see(" of 3000") // it runs
	if err := x.pty.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- x.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the end: %v, want exit code 0", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("andre does not end")
	}
	links, err := filepath.Glob(filepath.Join(home, ".many/f*"))
	if err != nil || len(links) != files {
		t.Errorf("%d of %d links were made, %v", len(links), files, err)
	}
	must(t, w, 0, []string{"in sync"}, "status")
}

func TestTUIResizes(t *testing.T) {
	w := newWorld(t, "synced")
	x := openTUI(t, w, world.Workbench).see("SELECTED")
	x.resize(200, 50)
	x.see("FILES OF aerospace")
	x.resize(50, 20)
	x.see("8 of 8 packages linked", "PACKAGES HERE 8") // cut off until it is drawn again
	if strings.Contains(x.screen(), "THIS MACHINE") {
		t.Errorf("not the narrow layout:\n%s", x.screen())
	}
	x.quit()
}

func TestTUISeesChangesOnDisk(t *testing.T) {
	w := newWorld(t, "synced")
	x := openTUI(t, w, world.Workbench).see("in sync")
	if out, code := on(t, w, world.Workbench, "rm", ".bashrc"); code != 0 {
		t.Fatal(out)
	}
	x.see("1 to fix", "~/.bashrc: not linked").quit()
}

func TestTUIWithoutColourOrTerminal(t *testing.T) {
	w := newWorld(t, "synced")
	openTUI(t, w, world.Workbench, "NO_COLOR=1").see("[Machine]", "[Stow all]").quit()
	openTUI(t, w, world.Workbench, "TERM=dumb").see("in sync").quit()
	must(t, w, 2, []string{"needs a terminal"})
}
