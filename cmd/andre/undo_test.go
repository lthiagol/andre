package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/link"
)

// TestUndoChoosesTheNewest: with no id, undo takes the newest change that is not an undo, a sync, an
// init or a skill, and was not undone. A partial undo does not undo the change it names.
func TestUndoChoosesTheNewest(t *testing.T) {
	for _, c := range []struct {
		name string
		list []app.Activity // the newest first
		want string         // the id that is chosen; "" when none is
	}{
		{"the newest", []app.Activity{{ID: "c3", Do: "links"}, {ID: "b2", Do: "links"}}, "c3"},
		{"the kinds without an undo are passed", []app.Activity{{ID: "s1", Do: "sync"}, {ID: "i1", Do: "init"},
			{ID: "k1", Do: "skill"}, {ID: "b2", Do: "links"}}, "b2"},
		{"what an undo put back is passed", []app.Activity{{ID: "u1", Do: "undo", Undoes: "c3"}, {ID: "c3", Do: "links"},
			{ID: "b2", Do: "links"}}, "b2"},
		{"a partial undo puts nothing back", []app.Activity{{ID: "p1", Do: "undo", Undoes: "c3", Partial: true},
			{ID: "c3", Do: "links"}}, "c3"},
		{"nothing to undo", []app.Activity{{ID: "s1", Do: "sync"}}, ""},
	} {
		x, err := chosen(c.list, nil)
		switch {
		case c.want == "" && !errors.Is(err, app.ErrNoUndo):
			t.Errorf("%s: err %v, want the refusal that there is no change", c.name, err)
		case c.want != "" && (err != nil || x.ID != c.want):
			t.Errorf("%s: chose %q (%v), want %q", c.name, x.ID, err, c.want)
		}
	}
}

// undoJSON runs undo with --json and returns the exit code and the object.
func undoJSON(t *testing.T, w world.World, args ...string) (int, changeOut) {
	t.Helper()
	code, out, _ := runIn(t, w, "", append(args, "--json")...)
	var got changeOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%q: %v\n%s", args, err, out)
	}
	return code, got
}

// TestUndoIdOrPrefix: an id names its change, a prefix does when only one change starts with it, and
// more than one is named. An unknown id is the refusal of Undo, and an empty one is a usage error.
func TestUndoIdOrPrefix(t *testing.T) {
	w := newWorld(t, "synced")
	activityLog(t, w)
	home := w.Home(world.Workbench)
	before := skillListing(t, home)

	code, got := undoJSON(t, w, "undo", "3f9a1c")
	if code != 2 || got.Exit != 2 || got.Entry == nil || got.Entry.ID != "3f9a1c22" ||
		got.Error != `cannot undo: "Take out of nvim" came after it: undo that first` {
		t.Errorf("unique prefix: exit %d, entry %+v, error %q", code, got.Entry, got.Error)
	}
	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"undo", "3f9a"}, `andre: 2 changes start with "3f9a": 3f9a7d05 Rename nvim to vim, 3f9a1c22 Stow nvim; give more of the id` + "\n"},
		{[]string{"undo", "zzzzzzzz"}, "andre: cannot undo: there is no change zzzzzzzz in the log\n"},
		{[]string{"undo", ""}, "usage: andre undo [id] [--dry-run] [--yes] [--plan <id>] [--conflicts=repo|mine|skip]\n"},
		{[]string{"undo", "3f9a1c22", "3f9a7d05"}, "usage: andre undo [id]"},
	} {
		code, out, errOut := runIn(t, w, "", c.args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, c.err) {
			t.Errorf("%q: exit %d, out %q, err %q; want exit 2 and %q", c.args, code, out, errOut, c.err)
		}
	}
	if skillListing(t, home) != before {
		t.Errorf("a refused undo changed the home")
	}
}

// TestUndoRefusalIsJSON: a refused undo is exit 2 with its reason in error, and the entry that it was
// about. With no id, a sync and an init are not chosen at all; by id, they are refused with the
// reason and where to go instead.
func TestUndoRefusalIsJSON(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	repo := w.Repo(world.Workbench)
	q := strconv.QuoteToASCII
	writeLog(t, w,
		logLine(t, map[string]any{"ID": "1a2b3c4d", "Time": "2026-12-25T09:00:00Z", "From": "command", "Do": "init",
			"Title": q("Set up ~/dotfiles"), "Repo": q(repo)}),
		logLine(t, map[string]any{"ID": "2b3c4d5e", "Time": "2026-12-25T09:30:00Z", "From": "command", "Do": "sync",
			"Title": q("Sync"), "Repo": q(repo), "Commit": "abc1234", "Pushed": 1}),
	)
	before := skillListing(t, home)
	code, got := undoJSON(t, w, "undo")
	if code != 2 || got.Error != "cannot undo: there is no change to undo in the log" || got.Entry != nil {
		t.Errorf("no id: exit %d, error %q, entry %+v", code, got.Error, got.Entry)
	}
	for _, c := range []struct {
		id, entry, why string
	}{
		{"2b3c4d5e", "2b3c4d5e", "cannot undo: a sync is in git: use git revert in the repo"},
		{"1a2b3c4d", "1a2b3c4d", "cannot undo: run andre init again for another repo"},
	} {
		code, got := undoJSON(t, w, "undo", c.id)
		if code != 2 || got.Exit != 2 || got.Error != c.why || got.Entry == nil || got.Entry.ID != c.entry {
			t.Errorf("%s: exit %d, error %q, entry %+v", c.id, code, got.Error, got.Entry)
		}
		if got.Applied || len(got.Steps) > 0 {
			t.Errorf("%s: a refused undo has a plan: %+v", c.id, got)
		}
	}
	if skillListing(t, home) != before {
		t.Errorf("a refused undo changed the home")
	}
}

// TestUndoIsPlannedLikeStow: the flags of stow work for undo. The plan is shown with its id, a plan
// that is not the same is refused, nothing is asked without a terminal, and the applied plan puts
// back what the stow replaced.
func TestUndoIsPlannedLikeStow(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	before := skillListing(t, home)
	if code, _, errOut := runIn(t, w, "", "stow", "--yes", "--conflicts=repo"); code != 0 {
		t.Fatalf("stow: exit %d, err %q", code, errOut)
	}
	stowed := skillListing(t, home)

	code, out, errOut := runIn(t, w, "", "undo", "--dry-run")
	id := planID(t, out)
	if code != 0 || errOut != "" || !strings.HasPrefix(out, "Undoes ") || !strings.Contains(out, "\nUndo: Stow workbench\n") {
		t.Fatalf("dry run: exit %d, err %q, out %q", code, errOut, out)
	}
	if skillListing(t, home) != stowed {
		t.Errorf("a dry run changed the home")
	}
	if code, _, errOut := runIn(t, w, "", "undo"); code != 2 || !strings.Contains(errOut, "there is no terminal to ask on") || skillListing(t, home) != stowed {
		t.Errorf("without --yes: exit %d, err %q", code, errOut)
	}
	for _, args := range [][]string{
		{"undo", "--plan", "0123456789abcdef"},
		{"undo", "--plan", id, "--dry-run"},
		{"undo", "--plan", "", "--conflicts=repo"},
		{"undo", "--dry-run", "--conflicts=nope"},
	} {
		code, _, errOut := runIn(t, w, "", args...)
		if code != 2 || skillListing(t, home) != stowed {
			t.Errorf("%q: exit %d, err %q, or the home changed", args, code, errOut)
		}
	}
	if code, _, errOut := runIn(t, w, "", "undo", "--plan", id); code != 0 || errOut != "" {
		t.Fatalf("--plan: exit %d, err %q", code, errOut)
	}
	if got := skillListing(t, home); got != before {
		t.Errorf("the undo did not put the home back:\n%s\nwant:\n%s", got, before)
	}
	if code, _, errOut := runIn(t, w, "", "undo", "--yes"); code != 2 || !strings.Contains(errOut, "there is no change to undo in the log") {
		t.Errorf("the undone stow is undone again: exit %d, err %q", code, errOut)
	}
}

// TestChangeShowsItsRepoLines: what a change does in the repo is in the text under "in the repo", and
// in --json as repo, for every change.
func TestChangeShowsItsRepoLines(t *testing.T) {
	ch := &app.Change{Title: "Undo: Take out of nvim", Plan: &link.Plan{}, Repo: []string{
		".config/nvim/init.lua comes back to nvim from the trash",
		"andre.yml: nvim comes back in profile workbench",
	}}
	var text bytes.Buffer
	c := &cli{stdout: &text}
	c.printChange(ch)
	want := "\nin the repo\n  .config/nvim/init.lua comes back to nvim from the trash\n  andre.yml: nvim comes back in profile workbench\n"
	if !strings.Contains(text.String(), want) {
		t.Errorf("the text has no repo lines:\n%s", text.String())
	}
	out := newChangeOut()
	c.describe(out, ch)
	if !slices.Equal(out.Repo, ch.Repo) {
		t.Errorf("repo in --json is %q", out.Repo)
	}
	none := newChangeOut()
	c.describe(none, &app.Change{Plan: &link.Plan{}})
	if none.Repo == nil || len(none.Repo) != 0 {
		t.Errorf("a change without repo lines has %#v in --json", none.Repo)
	}
}

func TestHelpNamesUndo(t *testing.T) {
	if want := "  andre undo [id]              undo the newest change, or the one with that id\n"; !strings.Contains(help, want) {
		t.Errorf("the help has no line %q", want)
	}
}
