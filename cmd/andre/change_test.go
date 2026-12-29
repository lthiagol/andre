package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"andre/e2e/world"
)

func TestStowAfterAKilledRun(t *testing.T) {
	w := newWorld(t, "synced")
	state := filepath.Join(w.Home(world.Workbench), ".local/state/andre")
	journal := filepath.Join(state, "journal")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, []byte("\n{\"Base\": 7}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := runIn(t, w, "", "stow", "--dry-run"); code != 0 || errOut != "" {
		t.Errorf("dry run: exit %d, err %q", code, errOut)
	}
	if _, err := os.Lstat(journal); err != nil {
		t.Errorf("a dry run cleaned up: %v", err)
	}
	code, out, errOut := runIn(t, w, "", "stow")
	if code != 0 || !strings.Contains(out, "Nothing to do.") || !strings.Contains(errOut, "~/.local/state/andre/journal.bad") {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
	if _, err := os.Lstat(journal); !os.IsNotExist(err) {
		t.Errorf("the journal is still there: %v", err)
	}
}

// A stopped rename is no clash and no command ends it, so status names the TUI.
func TestStatusOfAStoppedRename(t *testing.T) {
	w := newWorld(t, "synced")
	stopRename(t, w)
	code, out, _ := runIn(t, w, "", "status")
	if want := "\n  stopped   bash: a rename of bash to shell was stopped: rename bash to shell again, with andre fix bash\n"; code != 1 || !strings.Contains(out, want) {
		t.Errorf("exit %d, out %q", code, out)
	}
}

// stopRename leaves the state of a rename of bash to shell that was stopped halfway.
func stopRename(t *testing.T, w world.World) {
	t.Helper()
	state, dots := filepath.Join(w.Home(world.Workbench), ".local/state/andre"), w.Repo(world.Workbench)
	for _, dir := range []string{state, filepath.Join(dots, "shell")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(dots)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "renames"), []byte(`[{"Repo":"`+real+`","Old":"bash","New":"shell"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// planID is the id that a dry run showed as its last line.
func planID(t *testing.T, out string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	id, ok := strings.CutPrefix(lines[len(lines)-1], "plan     ")
	if !ok || len(id) != 16 {
		t.Fatalf("the last line is not a plan id:\n%s", out)
	}
	return id
}

// listing says what is under dir: each path with the text of its link, or with its content.
func listing(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			out.WriteString(rel + " -> " + to + "\n")
			return err
		case d.IsDir():
			out.WriteString(rel + "/\n")
		default:
			data, err := os.ReadFile(path)
			out.WriteString(rel + " " + strconv.Quote(string(data)) + "\n")
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// TestPlanIDApplies: the id that a dry run shows applies that plan, with no question and no terminal.
func TestPlanIDApplies(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	code, out, errOut := runIn(t, w, "", "stow", "--dry-run", "--conflicts=repo")
	if code != 0 || errOut != "" {
		t.Fatalf("dry run: exit %d, err %q", code, errOut)
	}
	id := planID(t, out)
	code, out, errOut = runIn(t, w, "", "stow", "--plan", id, "--conflicts=repo")
	if code != 0 || errOut != "" || !strings.Contains(out, "Done") {
		t.Errorf("--plan: exit %d, out %q, err %q", code, out, errOut)
	}
	if _, err := os.Readlink(filepath.Join(home, ".config/nvim/lua/plugins/lsp.lua")); err != nil {
		t.Errorf("the missing link was not made: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(home, ".config/ghostty/config")); err != nil {
		t.Errorf("the conflict was not answered with repo: %v", err)
	}
}

// TestPlanIDOnlyOnce: once applied, the same id is no plan any more, and nothing is changed for it.
func TestPlanIDOnlyOnce(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	_, out, _ := runIn(t, w, "", "stow", "--dry-run", "--conflicts=repo")
	id := planID(t, out)
	if code, _, errOut := runIn(t, w, "", "stow", "--plan", id, "--conflicts=repo"); code != 0 {
		t.Fatalf("first --plan: exit %d, err %q", code, errOut)
	}
	before := listing(t, home)
	code, _, errOut := runIn(t, w, "", "stow", "--plan", id, "--conflicts=repo")
	if code != 2 || !strings.Contains(errOut, "the plan is no longer "+id) || listing(t, home) != before {
		t.Errorf("exit %d, err %q, or the home changed", code, errOut)
	}
}

// TestPlanIDWrong: an id that is not the plan's changes nothing in the home.
func TestPlanIDWrong(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	before := listing(t, home)
	for _, more := range [][]string{nil, {"--yes"}} { // --yes does not go round it
		code, _, errOut := runIn(t, w, "", append([]string{"stow", "--plan", "0123456789abcdef", "--conflicts=repo"}, more...)...)
		if code != 2 || !strings.Contains(errOut, "the plan is no longer 0123456789abcdef") || listing(t, home) != before {
			t.Errorf("%q: exit %d, err %q, or the home changed", more, code, errOut)
		}
	}
}

// TestPlanIDIsNoYesToSecrets: an approved plan still needs --allow-secrets to put one in the repo.
func TestPlanIDIsNoYesToSecrets(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	token := "token = \"" + strings.Repeat("a1B2c3D4", 4) + "\"\n"
	if err := os.WriteFile(filepath.Join(home, ".config/ghostty/config"), []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, _ := runIn(t, w, "", "stow", "--dry-run", "--conflicts=mine")
	id := planID(t, out)
	before := listing(t, filepath.Join(home, "dotfiles")) + listing(t, filepath.Join(home, ".config"))
	code, _, errOut := runIn(t, w, "", "stow", "--plan", id, "--conflicts=mine")
	if code != 2 || !strings.Contains(errOut, "--allow-secrets") || listing(t, filepath.Join(home, "dotfiles"))+listing(t, filepath.Join(home, ".config")) != before {
		t.Errorf("exit %d, err %q, or files changed", code, errOut)
	}
	if code, _, errOut := runIn(t, w, "", "stow", "--plan", id, "--conflicts=mine", "--allow-secrets"); code != 0 {
		t.Errorf("with a yes: exit %d, err %q", code, errOut)
	}
}

// TestPlanIDConflictEdited: a conflict file that changed after the dry run is not overwritten.
func TestPlanIDConflictEdited(t *testing.T) {
	w := newWorld(t, "conflict")
	live := filepath.Join(w.Home(world.Workbench), ".config/ghostty/config")
	_, out, _ := runIn(t, w, "", "stow", "--dry-run", "--conflicts=repo")
	id := planID(t, out)
	const edited = "edited after the dry run\n"
	if err := os.WriteFile(live, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runIn(t, w, "", "stow", "--plan", id, "--conflicts=repo")
	data, err := os.ReadFile(live)
	if code != 2 || err != nil || string(data) != edited {
		t.Errorf("exit %d, the file is %q (%v)", code, data, err)
	}
	if !strings.Contains(errOut, "the plan is no longer "+id) {
		t.Errorf("err %q", errOut)
	}
}

// TestPlanIDNeedsItsAnswers: the id is of the plan with its answers, so --plan without the
// --conflicts of the dry run is another plan, and nothing is changed.
func TestPlanIDNeedsItsAnswers(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	_, out, _ := runIn(t, w, "", "stow", "--dry-run", "--conflicts=repo")
	id := planID(t, out)
	before := listing(t, home)
	code, _, errOut := runIn(t, w, "", "stow", "--plan", id)
	if code != 2 || !strings.Contains(errOut, "the plan is no longer "+id) || listing(t, home) != before {
		t.Errorf("exit %d, err %q, or the home changed", code, errOut)
	}
}

// TestPlanIDUsage: --plan with --dry-run, or with an empty id, is a usage error, even with the
// right id.
func TestPlanIDUsage(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	_, out, _ := runIn(t, w, "", "stow", "--dry-run", "--conflicts=repo")
	id := planID(t, out)
	before := listing(t, home)
	for _, args := range [][]string{
		{"stow", "--plan", id, "--dry-run", "--conflicts=repo"},
		{"stow", "--plan=", "--conflicts=repo"},
	} {
		code, _, errOut := runIn(t, w, "", args...)
		if code != 2 || !strings.Contains(errOut, "--plan needs the id") || listing(t, home) != before {
			t.Errorf("%q: exit %d, err %q, or the home changed", args, code, errOut)
		}
	}
}

// TestNoTerminalSaysHowToApply: without a terminal, a plan is asked for with its id, or --yes.
func TestNoTerminalSaysHowToApply(t *testing.T) {
	w := newWorld(t, "conflict")
	code, _, errOut := runIn(t, w, "", "stow", "--conflicts=repo")
	want := "andre: there is no terminal to ask on: look with --dry-run, then apply that plan with --plan <id>, or add --yes. Nothing was changed.\n"
	if code != 2 || errOut != want {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}
