package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/machine"
)

func backendIn(t *testing.T, w world.World) backend {
	t.Helper()
	env := w.Env(world.Workbench, "")
	paths, err := machine.FindPaths(func(key string) string {
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				return v
			}
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	a := app.App{Paths: paths}
	a.Git.Env = env
	b := newBackend(a)
	t.Cleanup(b.watch.close)
	return b
}

func TestOpenNeedsAFolderWithSomething(t *testing.T) {
	w := newWorld(t, "empty")
	b := backendIn(t, w)
	home := w.Home(world.Workbench)
	if err := os.Mkdir(filepath.Join(home, "nothing"), 0o755); err != nil {
		t.Fatal(err)
	}
	for folder, want := range map[string]string{"~/typo": "there is no folder ~/typo", "~/nothing": "~/nothing is empty"} {
		if _, err := b.Open(context.Background(), folder); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v", folder, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "typo")); err == nil {
		t.Error("the folder was made")
	}
	rep, err := b.Open(context.Background(), "~/old-dotfiles")
	if err != nil || rep.How != app.Opened || rep.Config.Repo != "~/old-dotfiles" {
		t.Errorf("%+v, %v", rep, err)
	}
}

func TestSetThemeKeepsTheRest(t *testing.T) {
	w := newWorld(t, "synced")
	if err := backendIn(t, w).SetTheme("nord"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(w.Home(world.Workbench), ".config/andre/config.yml"))
	if want := "repo: ~/dotfiles\nprofile: workbench\nextras: [btop]\ntheme: nord\nicons: unicode\n"; string(data) != want {
		t.Errorf("config.yml is %q, %v; want %q", data, err, want)
	}
}

func TestReadForADiff(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("text", "a\n")
	write("binary", "a\x00b")
	write("latin", "\xe9")
	write("max", strings.Repeat("x", showMax))
	write("large", strings.Repeat("x", showMax+1))
	if err := os.Symlink("text", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	b := backend{}
	for _, c := range []struct {
		name, what string
		text       int
	}{
		{"text", "", 2}, {"binary", "a binary file", 0}, {"latin", "a binary file", 0}, {"max", "", showMax},
		{"large", "too large to show", 0}, {"link", "a link to text", 0}, {".", "a folder", 0},
	} {
		f, err := b.Read(filepath.Join(dir, c.name))
		if err != nil || f.What != c.what || len(f.Text) != c.text {
			t.Errorf("%s: %q, %d bytes of text, %v", c.name, f.What, len(f.Text), err)
		}
	}
	if _, err := b.Read(filepath.Join(dir, "nope")); err == nil {
		t.Error("a missing file is no error")
	}
}

func TestWatch(t *testing.T) {
	w := newWorld(t, "conflict")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	b := backendIn(t, w)
	s, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.Watch(s) != seesLinks || b.watch.fs == nil {
		t.Fatal("not watching")
	}
	told := func(wait time.Duration) bool {
		select {
		case <-b.Changes():
			return true
		case <-time.After(wait):
			return false
		}
	}
	const long, short = 10 * time.Second, 100 * time.Millisecond
	drain := func() {
		for told(short) {
		}
	}
	if !told(long) {
		t.Error("new folders do not count as a change")
	}
	drain()
	if b.Watch(s); told(short) {
		t.Error("the same folders again count as a change")
	}

	write := func(path string) func() error {
		return func() error { return os.WriteFile(path, []byte("x"), 0o644) }
	}
	for _, c := range []struct {
		name   string
		counts bool
		do     func() error
	}{
		{"a file of the home that no package has", false, write(filepath.Join(home, ".other"))},
		{"one beside a target", false, write(filepath.Join(home, ".config/ghostty/other"))},
		{"a lock of git", false, write(filepath.Join(repo, ".git/index.lock"))},
		{"a target", true, func() error { return os.Remove(filepath.Join(home, ".config/ghostty/config")) }},
		{"a target in the home itself", seesLinks, func() error { return os.Remove(filepath.Join(home, ".bashrc")) }},
		{"a file of a package", true, write(filepath.Join(repo, "nvim/.config/nvim/new.lua"))},
		{"a lock file of a package", true, write(filepath.Join(repo, "nvim/.config/nvim/plugins.lock"))},
		{"a new package", true, func() error { return os.Mkdir(filepath.Join(repo, "zed"), 0o755) }},
		{"andre.yml", true, write(filepath.Join(repo, "andre.yml"))},
		{"a commit", true, write(filepath.Join(repo, ".git/refs/heads/main"))},
		{"the config", true, write(filepath.Join(home, ".config/andre/config.yml"))},
		{"a folder with targets", true, func() error { return os.RemoveAll(filepath.Join(home, ".config/nvim")) }},
	} {
		if err := c.do(); err != nil {
			t.Fatal(err)
		}
		wait := short
		if c.counts {
			wait = long
		}
		if got := told(wait); got != c.counts {
			t.Errorf("%s: told %v, want %v", c.name, got, c.counts)
		}
		drain()
	}
}

// TestWatchWhereLinksAreNotSeen: the TUI is told to poll, and what is seen still counts at once.
func TestWatchWhereLinksAreNotSeen(t *testing.T) {
	was := seesLinks
	seesLinks = false
	t.Cleanup(func() { seesLinks = was })
	w := newWorld(t, "synced")
	b := backendIn(t, w)
	s, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.Watch(s) || b.watch.fs == nil || b.watch.failed {
		t.Error("it does not both watch and poll")
	}
}

func TestWatchGivesUpOnTooManyFolders(t *testing.T) {
	w := newWorld(t, "synced")
	b := backendIn(t, w)
	s, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for i := range watchMax {
		if err := os.Mkdir(filepath.Join(w.Repo(world.Workbench), "nvim", "d"+strings.Repeat("x", i%50)+string(rune('a'+i/50))), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if b.Watch(s) || b.watch.fs != nil {
		t.Error("it watches more than the limit")
	}
}

func TestMachineName(t *testing.T) {
	name := ""
	c := &cli{getenv: func(string) string { return name }}
	if got := c.machineName(); got == "" || strings.Contains(got, ".") {
		t.Errorf("the host name is %q", got)
	}
	name = "study"
	if got := c.machineName(); got != name {
		t.Errorf("ANDRE_MACHINE gives %q", got)
	}
}

// The interface logs its changes as its own, and a log that cannot be written is no message over
// the screen: the backend that it gets has no Warn.
func TestTUIBackendLogsAsItselfAndWarnsNothing(t *testing.T) {
	b := newBackend(tuiApp(app.App{From: "command", Warn: func(err error) { t.Errorf("warned: %v", err) }}))
	t.Cleanup(b.watch.close)
	if b.App.From != "tui" || b.App.Warn != nil {
		t.Errorf("backend app: from %q, warn set %v; want tui and no warn", b.App.From, b.App.Warn != nil)
	}
}
