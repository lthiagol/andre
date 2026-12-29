package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
	"andre/internal/app"
)

// logPath is the activity log of workbench.
func logPath(w world.World) string {
	return filepath.Join(w.Home(world.Workbench), ".local", "state", "andre", "activity.jsonl")
}

// logLine is one line of the log as the app writes it: the text fields are quoted as Go quotes them.
func logLine(t *testing.T, fields map[string]any) string {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// writeLog replaces the activity log of workbench with lines, oldest first.
func writeLog(t *testing.T, w world.World, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(logPath(w)), 0o700); err != nil {
		t.Fatal(err)
	}
	writeText(t, logPath(w), strings.Join(lines, "\n")+"\n", 0o600)
}

// activityLog writes four changes of workbench, oldest first. Their times and ids are fixed, so
// the list and the details of them are the same on every run.
func activityLog(t *testing.T, w world.World) {
	t.Helper()
	home := w.Home(world.Workbench)
	repo := w.Repo(world.Workbench)
	backup := filepath.Join(home, ".local/state/andre/backup/2026-12-25T10-04-00")
	trash := filepath.Join(home, ".local/state/andre/trash/2026-12-25T10-40-00")
	q := strconv.QuoteToASCII
	writeLog(t, w,
		logLine(t, map[string]any{"ID": "81bb02de", "Time": "2026-12-25T09:51:00Z", "From": "command", "Do": "sync",
			"Title": q("Sync"), "Repo": q(repo), "Commit": "abc1234", "Pushed": 1, "Pulled": 2}),
		logLine(t, map[string]any{"ID": "3f9a1c22", "Time": "2026-12-25T10:04:00Z", "From": "tui", "Do": "links",
			"Title": q("Stow nvim"), "Repo": q(repo),
			"After": map[string]any{"Profile": q("workbench"), "Extras": []string{q("laptop")}},
			"Steps": []map[string]any{
				{"Kind": q("link"), "Package": q("nvim"), "Rel": q(".config/nvim/init.lua"),
					"Source": q(filepath.Join(repo, "nvim/.config/nvim/init.lua")), "Target": q(filepath.Join(home, ".config/nvim/init.lua"))},
				{"Kind": q("back up and link"), "Package": q("vim"), "Rel": q(".vimrc"),
					"Source": q(filepath.Join(repo, "vim/.vimrc")), "Target": q(filepath.Join(home, ".vimrc"))},
			},
			"Saved":  []map[string]any{{"Path": q(filepath.Join(home, ".vimrc")), "Copy": q(filepath.Join(backup, "vim/.vimrc"))}},
			"Backup": q(backup)}),
		logLine(t, map[string]any{"ID": "3f9a7d05", "Time": "2026-12-25T10:30:00Z", "From": "tui", "Do": "rename",
			"Title": q("Rename nvim to vim"), "Repo": q(repo), "Package": q("nvim"), "To": q("vim"), "Lists": []string{q("workbench")}}),
		logLine(t, map[string]any{"ID": "5c0ffee1", "Time": "2026-12-25T10:40:00Z", "From": "command", "Do": "take-out",
			"Title": q("Take out of nvim"), "Repo": q(repo), "Package": q("nvim"), "Files": []string{q(".config/nvim/init.lua")},
			"Steps": []map[string]any{{"Kind": q("remove"), "Package": q("nvim"), "Rel": q(".config/nvim/init.lua"),
				"Target": q(filepath.Join(home, ".config/nvim/init.lua"))}},
			"Trash": q(trash)}),
	)
}

// utcLocal makes the local time of this run UTC, so that the times of the fixture are exact.
func utcLocal(t *testing.T) {
	t.Helper()
	was := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = was })
}

// detail is the details of a change as the command shows them: each label padded to width.
func detail(width int, pairs ...string) string {
	var b strings.Builder
	for i := 0; i < len(pairs); i += 2 {
		fmt.Fprintf(&b, "%-*s  %s\n", width, pairs[i], pairs[i+1])
	}
	return b.String()
}

func TestLogNothingYet(t *testing.T) {
	w := newWorld(t, "empty")
	code, out, errOut := runIn(t, w, "", "log")
	if code != 0 || out != "Nothing yet.\n" || errOut != "" {
		t.Errorf("exit %d, out %q, err %q; want exit 0 and Nothing yet.", code, out, errOut)
	}
	if _, err := os.Stat(logPath(w)); !os.IsNotExist(err) {
		t.Errorf("log wrote %s: %v", logPath(w), err)
	}
	if _, out, _ := runIn(t, w, "", "log", "--json"); !strings.Contains(out, `"entries": [],`) || !strings.Contains(out, `"unreadable": 0`) {
		t.Errorf("log --json with no log: %s", out)
	}
}

func TestLogList(t *testing.T) {
	utcLocal(t)
	w := newWorld(t, "synced")
	activityLog(t, w)
	before, err := os.ReadFile(logPath(w))
	if err != nil {
		t.Fatal(err)
	}
	// Columns: the id, the local time, from, the title, then the summary; newest first.
	lines := []string{
		"5c0ffee1  2026-12-25 10:40  command  Take out of nvim    in the trash",
		"3f9a7d05  2026-12-25 10:30  tui      Rename nvim to vim  nvim to vim",
		"3f9a1c22  2026-12-25 10:04  tui      Stow nvim           2 links, 1 backup",
		"81bb02de  2026-12-25 09:51  command  Sync                1 commit sent, 2 received",
	}
	all := strings.Join(lines, "\n") + "\n"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"log"}, all},
		{[]string{"log", "-n", "0"}, all},
		{[]string{"log", "-n", "2"}, strings.Join(lines[:2], "\n") + "\n"},
		// One row sets its own column widths.
		{[]string{"log", "-n=1"}, "5c0ffee1  2026-12-25 10:40  command  Take out of nvim  in the trash\n"},
	} {
		if code, out, errOut := runIn(t, w, "", c.args...); code != 0 || out != c.want || errOut != "" {
			t.Errorf("%q: exit %d, err %q; out:\n%s\nwant:\n%s", c.args, code, errOut, out, c.want)
		}
	}
	if after, _ := os.ReadFile(logPath(w)); string(after) != string(before) {
		t.Error("log changed the activity log")
	}
}

func TestLogDefaultsToTwentyAndNoNegative(t *testing.T) {
	utcLocal(t)
	w := newWorld(t, "synced")
	var lines []string
	for i := range 25 {
		lines = append(lines, logLine(t, map[string]any{"ID": fmt.Sprintf("%08x", i), "Time": "2026-12-25T10:00:00Z", "From": "tui", "Do": "links"}))
	}
	writeLog(t, w, lines...)
	if _, out, _ := runIn(t, w, "", "log"); strings.Count(out, "\n") != 20 {
		t.Errorf("the default list has %d lines, want 20", strings.Count(out, "\n"))
	}
	if _, out, _ := runIn(t, w, "", "log", "-n", "0"); strings.Count(out, "\n") != 25 {
		t.Errorf("-n 0 has %d lines, want 25", strings.Count(out, "\n"))
	}
	code, out, errOut := runIn(t, w, "", "log", "-n", "-1")
	if code != 2 || out != "" || errOut != "andre log: -n is a count of changes, 0 for all of them\n" {
		t.Errorf("-n -1: exit %d, out %q, err %q", code, out, errOut)
	}
	for _, args := range [][]string{{"log", "a", "b"}, {"log", "3f9a1c", "-n", "2"}} {
		if code, out, errOut := runIn(t, w, "", args...); code != 2 || out != "" || !strings.HasPrefix(errOut, "usage: andre log") {
			t.Errorf("%q: exit %d, out %q, err %q; want a usage error", args, code, out, errOut)
		}
	}
}

func TestLogOneChange(t *testing.T) {
	utcLocal(t)
	w := newWorld(t, "synced")
	activityLog(t, w)
	home := "~"
	code, out, errOut := runIn(t, w, "", "log", "3f9a1c")
	want := detail(16,
		"id", "3f9a1c22",
		"time", "2026-12-25 10:04",
		"from", "tui",
		"title", "Stow nvim",
		"summary", "2 links, 1 backup",
		"repo", home+"/dotfiles",
		"undo", `no, "Take out of nvim" came after it: undo that first`,
		"profile before", "none",
		"profile after", "workbench",
		"extras before", "none",
		"extras after", "laptop",
		"link", home+"/.config/nvim/init.lua",
		"back up and link", home+"/.vimrc",
		"saved", home+"/.vimrc",
		"copy", home+"/.local/state/andre/backup/2026-12-25T10-04-00/vim/.vimrc",
		"backup", home+"/.local/state/andre/backup/2026-12-25T10-04-00",
	)
	if code != 0 || out != want || errOut != "" {
		t.Errorf("exit %d, err %q; out:\n%s\nwant:\n%s", code, errOut, out, want)
	}

	code, out, _ = runIn(t, w, "", "log", "5c0f")
	want = detail(7,
		"id", "5c0ffee1",
		"time", "2026-12-25 10:40",
		"from", "command",
		"title", "Take out of nvim",
		"summary", "in the trash",
		"repo", home+"/dotfiles",
		"undo", "andre undo 5c0ffee1",
		"package", "nvim",
		"remove", home+"/.config/nvim/init.lua",
		"file", home+"/.config/nvim/init.lua",
		"trash", home+"/.local/state/andre/trash/2026-12-25T10-40-00",
	)
	if code != 0 || out != want {
		t.Errorf("take-out: exit %d; out:\n%s\nwant:\n%s", code, out, want)
	}

	for _, c := range []struct {
		id, errPart string
	}{
		{"3f9", "an id has at least 4 characters"},
		{"3f9a", `2 changes start with "3f9a"; give more of the id`},
		{"ffff", `no change starts with "ffff"; see andre log`},
	} {
		if code, out, errOut := runIn(t, w, "", "log", c.id); code != 2 || out != "" || !strings.Contains(errOut, c.errPart) {
			t.Errorf("%s: exit %d, out %q, err %q; want exit 2 and %q", c.id, code, out, errOut, c.errPart)
		}
	}
}

func TestLogUnreadableLinesAreCounted(t *testing.T) {
	utcLocal(t)
	w := newWorld(t, "synced")
	activityLog(t, w)
	data, err := os.ReadFile(logPath(w))
	if err != nil {
		t.Fatal(err)
	}
	writeText(t, logPath(w), "not json\n"+string(data), 0o600)
	code, out, errOut := runIn(t, w, "", "log")
	if code != 0 || !strings.HasPrefix(out, "5c0ffee1  ") || strings.Count(out, "\n") != 4 ||
		errOut != "andre: 1 line of the activity log could not be read\n" {
		t.Errorf("exit %d, out:\n%s\nerr %q", code, out, errOut)
	}
	code, out, _ = runIn(t, w, "", "log", "--json")
	if code != 0 || !strings.Contains(out, `"unreadable": 1`) || !strings.Contains(out, `"1 line of the activity log could not be read"`) {
		t.Errorf("--json: exit %d, out:\n%s", code, out)
	}
}

func TestLogNamesThatAreNotUTF8(t *testing.T) {
	w := newWorld(t, "synced")
	writeLog(t, w, logLine(t, map[string]any{"ID": "ff000001", "Time": "2026-12-25T10:00:00Z", "From": "tui", "Do": "links",
		"Title": strconv.QuoteToASCII("Stow \xff")}))
	code, out, _ := runIn(t, w, "", "log", "--json")
	if code != 0 || !strings.Contains(out, "a name here is not valid UTF-8: the bytes that are not show as U+FFFD") {
		t.Errorf("exit %d, out:\n%s", code, out)
	}
}

// TestLogJSONHasEveryField: each field of a change is a key of its entry in --json. A field that is
// added to the log and not given a key here fails the test.
func TestLogJSONHasEveryField(t *testing.T) {
	keys := map[string]string{"ID": "id", "Time": "time", "From": "from", "Do": "do", "Title": "title", "Repo": "repo",
		"Partial": "partial", "Before": "before", "After": "after", "Steps": "steps", "Saved": "saved", "Backup": "backup",
		"Trash": "trash", "Deleted": "deleted", "Package": "package", "To": "to", "Files": "files", "Had": "had",
		"Lists": "lists", "Places": "places", "Joined": "joined", "NewPackage": "new_package", "FromHome": "from_home", "Imported": "imported",
		"Rest": "rest", "Undoes": "undoes", "ProfileBefore": "profile_before", "ProfileAfter": "profile_after", "Commit": "commit",
		"Pulled": "pulled", "Pushed": "pushed", "RepoBefore": "repo_before", "How": "how", "Found": "found", "Local": "local"}
	tags := map[string]bool{}
	entry := reflect.TypeOf(jsonEntry{})
	for i := range entry.NumField() {
		tags[strings.Split(entry.Field(i).Tag.Get("json"), ",")[0]] = true
	}
	activity := reflect.TypeOf(app.Activity{})
	for i := range activity.NumField() {
		name := activity.Field(i).Name
		key, ok := keys[name]
		if !ok {
			t.Errorf("the field %s of a change has no key: give it one in --json and in this test", name)
		} else if !tags[key] {
			t.Errorf("the field %s is not in --json as %q", name, key)
		}
	}
}

// TestLogRestAndPlaces: a change that is the rest of a stopped one says so in the summary and in
// --json, and a delete says where the package was in each list.
func TestLogRestAndPlaces(t *testing.T) {
	utcLocal(t)
	w := newWorld(t, "synced")
	repo := w.Repo(world.Workbench)
	q := strconv.QuoteToASCII
	writeLog(t, w,
		logLine(t, map[string]any{"ID": "1a2b3c01", "Time": "2026-12-25T10:30:00Z", "From": "tui", "Do": "rename",
			"Title": q("Rename nvim to vim"), "Repo": q(repo), "Package": q("nvim"), "To": q("vim"), "Partial": true}),
		logLine(t, map[string]any{"ID": "1a2b3c02", "Time": "2026-12-25T10:31:00Z", "From": "tui", "Do": "rename",
			"Title": q("Rename nvim to vim"), "Repo": q(repo), "Package": q("nvim"), "To": q("vim"), "Rest": true}),
		logLine(t, map[string]any{"ID": "1a2b3c03", "Time": "2026-12-25T10:40:00Z", "From": "command", "Do": "delete",
			"Title": q("Delete btop"), "Repo": q(repo), "Package": q("btop"), "Lists": []string{q("server")},
			"Places": []map[string]any{{"Profile": q("server"), "Index": 2}}}),
	)
	code, out, _ := runIn(t, w, "", "log", "-n", "2")
	if code != 0 || !strings.Contains(out, "1a2b3c02  2026-12-25 10:31  tui      Rename nvim to vim  nvim to vim, the rest of a stopped change\n") {
		t.Errorf("list: exit %d, out:\n%s", code, out)
	}
	code, out, _ = runIn(t, w, "", "log", "--json")
	if code != 0 || strings.Count(out, `"rest": true`) != 1 || !strings.Contains(out, `"places": [`) ||
		!strings.Contains(out, `"profile": "server",`) || !strings.Contains(out, `"index": 2`) {
		t.Errorf("--json: exit %d, out:\n%s", code, out)
	}
}

// TestLogKindIsCleaned: a step kind that holds an escape sequence is shown as text, not sent to the
// terminal.
func TestLogKindIsCleaned(t *testing.T) {
	w := newWorld(t, "synced")
	q := strconv.QuoteToASCII
	writeLog(t, w, logLine(t, map[string]any{"ID": "2b3c4d01", "Time": "2026-12-25T10:00:00Z", "From": "tui", "Do": "links",
		"Steps": []map[string]any{{"Kind": q("\x1b[31mlink"), "Package": q("nvim"), "Rel": q(".vimrc"), "Target": q("/h/.vimrc")}}}))
	code, out, errOut := runIn(t, w, "", "log", "2b3c")
	if code != 0 || strings.Contains(out, "\x1b") || !strings.Contains(out, "[31mlink") {
		t.Errorf("exit %d, out %q, err %q: the kind is not cleaned", code, out, errOut)
	}
}
