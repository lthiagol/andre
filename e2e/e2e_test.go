//go:build e2e

// Package e2e runs the real andre binary in the mocked world. `make test-e2e` runs it.
package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

var binDir string

func TestMain(m *testing.M) { os.Exit(buildAndRun(m)) }

func buildAndRun(m *testing.M) int {
	dir, err := os.MkdirTemp("", "andre-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)
	if out, err := exec.Command("go", "build", "-o", filepath.Join(dir, "andre"), "../cmd/andre").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n%s", err, out)
		return 1
	}
	binDir = dir
	return m.Run()
}

func newWorld(t *testing.T, scenario string) world.World {
	t.Helper()
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// on runs a command on a machine of the world and returns its output and exit code.
func on(t *testing.T, w world.World, machine, name string, args ...string) (string, int) {
	t.Helper()
	path := name
	if name == "andre" {
		path = filepath.Join(binDir, name)
	}
	cmd := exec.Command(path, args...)
	cmd.Dir, cmd.Env = w.Home(machine), w.Env(machine, binDir)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatalf("%s: %v", name, err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestAndreRunsInTheWorld(t *testing.T) {
	out, code := on(t, newWorld(t, "synced"), world.Workbench, "andre", "--version")
	if code != 0 || !strings.HasPrefix(out, "andre ") {
		t.Errorf("exit %d, output %q", code, out)
	}
}

// TestTheWorldIsWhatStowMakes: stow finds nothing to do in a synced world, so its links are
// a fair thing to compare andre's with.
func TestTheWorldIsWhatStowMakes(t *testing.T) {
	w := newWorld(t, "synced")
	for machine, packages := range map[string][]string{
		world.Workbench: {"bash", "git", "ssh", "nvim", "starship", "ghostty", "aerospace", "btop"},
		world.Server:    {"bash", "git", "ssh", "nvim", "starship-lite", "tmux"},
	} {
		args := append([]string{"--no-folding", "-n", "-v", "-d", w.Repo(machine), "-t", w.Home(machine)}, packages...)
		out, code := on(t, w, machine, "stow", args...)
		if code != 0 || strings.Contains(out, "LINK") {
			t.Errorf("%s: exit %d, stow would change:\n%s", machine, code, out)
		}
	}
}
