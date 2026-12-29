package world

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func build(t *testing.T, scenario string) World {
	t.Helper()
	w, err := Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// kind says what is at the path: missing, file, dir, link or broken.
func kind(path string) string {
	fi, err := os.Lstat(path)
	switch {
	case err != nil:
		return "missing"
	case fi.Mode()&fs.ModeSymlink != 0:
		if _, err := os.Stat(path); err != nil {
			return "broken"
		}
		return "link"
	case fi.IsDir():
		return "dir"
	}
	return "file"
}

// TestNoLinkLeavesTheWorld is what keeps the real home safe from every other test.
func TestNoLinkLeavesTheWorld(t *testing.T) {
	for _, s := range Scenarios {
		t.Run(s.Name, func(t *testing.T) {
			w, links := build(t, s.Name), 0
			err := filepath.WalkDir(w.Dir, func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.Type()&fs.ModeSymlink == 0 {
					return err
				}
				links++
				to, err := os.Readlink(path)
				if err != nil {
					return err
				}
				if !filepath.IsAbs(to) {
					to = filepath.Join(filepath.Dir(path), to)
				}
				if !strings.HasPrefix(to, w.Dir+string(filepath.Separator)) {
					t.Errorf("%s leads out of the world: %s", path, to)
				}
				return nil
			})
			if err != nil || links == 0 {
				t.Fatalf("%d links, err %v", links, err)
			}
		})
	}
}

func TestScenarios(t *testing.T) {
	for _, c := range []struct{ scenario, path, want string }{
		{"synced", ".bashrc", "link"},
		{"synced", ".config/nvim/lua/plugins/lsp.lua", "link"},
		{"synced", ".config/btop/btop.conf", "link"},
		{"synced", ".config/zed/settings.json", "file"},
		{"empty", "dotfiles", "missing"},
		{"empty", ".config/andre/config.yml", "missing"},
		{"empty", ".bashrc", "file"},
		{"empty", ".config/starship.toml", "file"},
		{"empty", "old-dotfiles/shell/.bashrc", "file"},
		{"conflict", ".config/ghostty/config", "file"},
		{"conflict", ".gitconfig", "file"},
		{"conflict", ".config/nvim/lua/plugins/lsp.lua", "missing"},
		{"links", ".config/nvim", "link"},
		{"links", ".config/btop/gone.theme", "broken"},
		{"links", ".vimrc", "link"},
		{"secret", ".ssh/id_demo", "file"},
		{"secret", "dotfiles/ssh/.ssh/id_demo", "file"},
	} {
		if got := kind(filepath.Join(build(t, c.scenario).Home(Workbench), c.path)); got != c.want {
			t.Errorf("%s: %s is %s, want %s", c.scenario, c.path, got, c.want)
		}
	}
}

func TestGitConflictIsReal(t *testing.T) {
	w := build(t, "git-conflict")
	git := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = w.Repo(Workbench), w.Env(Workbench, "")
		return cmd.Run()
	}
	if err := git("commit", "-qam", "more history"); err != nil {
		t.Fatal(err)
	}
	if git("pull", "-q", "--rebase") == nil {
		t.Error("the pull had no conflict")
	}
}

func TestBuildReplacesOnlyAWorld(t *testing.T) {
	w := build(t, "synced")
	stray := filepath.Join(w.Dir, "stray")
	if err := os.WriteFile(stray, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(w.Dir, "synced"); err != nil || kind(stray) != "missing" {
		t.Errorf("a world was not replaced: err %v, stray is %s", err, kind(stray))
	}
	other := t.TempDir()
	mine := filepath.Join(other, "mine")
	if err := os.WriteFile(mine, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(other, "synced"); err == nil || kind(mine) != "file" {
		t.Errorf("a folder that is not a world was touched: err %v, file is %s", err, kind(mine))
	}
	if _, err := Build(filepath.Join(other, "new"), "nope"); err == nil {
		t.Error("an unknown scenario was accepted")
	}
}

func TestEnvHidesTheRealHome(t *testing.T) {
	t.Setenv("ANDRE_TEST_LEAK", "/real/home")
	for _, kv := range (World{Dir: "/w"}).Env(Server, "/bin-dir") {
		if strings.Contains(kv, "/real/home") {
			t.Errorf("leaked: %s", kv)
		}
	}
}

func TestGitDoesNotLookAboveTheWorld(t *testing.T) {
	outer := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", outer).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	w, err := Build(filepath.Join(outer, "world"), "empty")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir, cmd.Env = w.Home(Workbench), w.Env(Workbench, "")
	if out, err := cmd.Output(); err == nil {
		t.Errorf("git found a repo above the world: %s", out)
	}
}
