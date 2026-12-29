package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/internal/app"
	"andre/internal/machine"
)

// skillLog is the activity log of the home that the skill commands run in.
func skillLog(t *testing.T, home string) []app.Activity {
	t.Helper()
	paths, err := machine.FindPaths(func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	list, bad, err := app.App{Paths: paths}.Activities()
	if err != nil || bad != 0 {
		t.Fatalf("the log: %d bad lines, %v", bad, err)
	}
	return list
}

// TestSkillInstallIsLogged: a write is in the log with the file it wrote, and with the file it
// replaced when there was one. A dry run and a skill that is there already leave no log and no
// state folder.
func TestSkillInstallIsLogged(t *testing.T) {
	const claudeSkill = "~/.claude/skills/andre/SKILL.md"
	home := resolved(t)
	target := filepath.Join(home, ".claude/skills/andre/SKILL.md")

	if code, out, errOut := skillRun(home, "skill", "install", "--dry-run"); code != 0 || errOut != "" || out != "Would write "+claudeSkill+"\n" {
		t.Fatalf("dry run: exit %d, out %q, err %q", code, out, errOut)
	}
	if code, _, _ := skillRun(home, "skill", "install"); code != 0 {
		t.Fatal("install failed")
	}
	list := skillLog(t, home)
	if len(list) != 1 {
		t.Fatalf("%d entries after the install, want one: %+v", len(list), list)
	}
	got := list[0]
	if got.Do != "skill" || got.From != "command" || got.Title != "Install the andre skill" || got.Partial ||
		!slices.Equal(got.Files, []string{target}) || len(got.Saved) != 0 || got.Repo != "" {
		t.Errorf("fresh install entry %+v", got)
	}

	// An older file of ours is replaced: its copy is in the backup, and the entry says so.
	old := skillMark + "\nMY NOTES\n"
	if err := os.WriteFile(target, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errOut := skillRun(home, "skill", "install"); code != 0 || errOut != "" {
		t.Fatalf("replace: exit %d, err %q", code, errOut)
	}
	list = skillLog(t, home)
	if len(list) != 2 {
		t.Fatalf("%d entries after the replace, want two", len(list))
	}
	got = list[0]
	if len(got.Saved) != 1 || got.Saved[0].Path != target {
		t.Fatalf("replace entry %+v, want the replaced file saved", got)
	}
	if data, err := os.ReadFile(got.Saved[0].Copy); err != nil || string(data) != old {
		t.Errorf("the copy %s holds %q (%v), want %q", got.Saved[0].Copy, data, err, old)
	}

	// Already there: nothing is logged.
	if code, out, _ := skillRun(home, "skill", "install"); code != 0 || !strings.HasPrefix(out, "Already there") {
		t.Fatalf("already there: exit %d, out %q", code, out)
	}
	if n := len(skillLog(t, home)); n != 2 {
		t.Errorf("%d entries after a skill that is there, want 2", n)
	}
}

// TestSkillInstallWritesNoStateWhenNothingIsDone: no config.yml, a dry run and an install that is
// already there make no state folder.
func TestSkillInstallWritesNoStateWhenNothingIsDone(t *testing.T) {
	home := resolved(t)
	state := filepath.Join(home, ".local", "state", "andre")
	skillRun(home, "skill", "install", "--dry-run")
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("a dry run made the state folder: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude/skills/andre"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude/skills/andre/SKILL.md"), []byte(skillText), 0o644); err != nil {
		t.Fatal(err)
	}
	skillRun(home, "skill", "install")
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("an install that is there already made the state folder: %v", err)
	}
	// Without config.yml, a real install works and is logged, with no profile to show.
	skillRun(home, "skill", "install", "~/custom")
	list := skillLog(t, home)
	if len(list) != 1 || list[0].Do != "skill" || list[0].Before.Profile != "" || len(list[0].Before.Extras) != 0 || len(list[0].After.Extras) != 0 {
		t.Errorf("install without config.yml: %+v", list)
	}
}
