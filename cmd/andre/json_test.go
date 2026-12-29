package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/app"
	"andre/internal/git"
	"andre/internal/link"
)

// jsonRun runs andre with --json on workbench and decodes stdout into v. Stdout must be exactly one
// object, with no field that v lacks and no null; its head must say the command and the real exit code.
func jsonRun(t *testing.T, w world.World, v jsonOut, args ...string) (code int, out, errOut string) {
	t.Helper()
	code, out, errOut = runIn(t, w, "", append(args, "--json")...)
	decodeOne(t, args, out, v)
	if strings.Contains(out, "null") {
		t.Errorf("%q: null in the output:\n%s", args, out)
	}
	command := ""
	if len(args) > 1 && (args[0] == "package" || args[0] == "profile") {
		command = args[0] + " " + args[1]
	} else if len(args) > 0 {
		command = args[0]
	}
	if h := v.head(); h.Schema != 1 || h.Command != command || h.Exit != code {
		t.Errorf("%q: head is %+v, the exit code is %d", args, *h, code)
	}
	if h := v.head(); code == 0 && h.Error != "" || code == 2 && h.Error == "" {
		t.Errorf("%q: exit %d with error %q", args, code, h.Error)
	}
	return code, out, errOut
}

// decodeOne decodes out into v. Out must be exactly one object, with no field that v lacks.
func decodeOne(t *testing.T, args []string, out string, v jsonOut) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("%q: stdout is not one object: %v\n%s", args, err, out)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatalf("%q: stdout has more than one object:\n%s", args, out)
	}
}

func findPackage(t *testing.T, s *statusOut, name string) jsonPackage {
	t.Helper()
	for _, p := range s.Packages {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no package %s in %+v", name, s.Packages)
	return jsonPackage{}
}

func TestJSONStatus(t *testing.T) {
	home := func(w world.World, path string) string { return filepath.Join(w.Home(world.Workbench), path) }

	w := newWorld(t, "synced")
	var in statusOut
	if code, _, errOut := jsonRun(t, w, &in, "status"); code != 0 || errOut != "" {
		t.Fatalf("in sync: exit %d, err %q", code, errOut)
	}
	if !in.SetUp || !in.InSync || in.Profile != "workbench" || in.Error != "" || in.Config != home(w, ".config/andre/config.yml") {
		t.Errorf("in sync: %+v", in)
	}
	if nvim := findPackage(t, &in, "nvim"); nvim.Here != "base" || nvim.State != "linked" || nvim.Linked != 3 || nvim.Files != 3 {
		t.Errorf("nvim: %+v", nvim)
	}
	if btop := findPackage(t, &in, "btop"); btop.Here != "extra" {
		t.Errorf("btop: %+v", btop)
	}
	if !in.Git.Repo || in.Git.Branch != "main" || in.Git.Changes != 0 || in.Git.Error != "" || len(in.Problems) != 0 {
		t.Errorf("git or problems: %+v %+v", in.Git, in.Problems)
	}

	w = newWorld(t, "conflict")
	var out statusOut
	if code, _, _ := jsonRun(t, w, &out, "status"); code != 1 || out.InSync {
		t.Fatalf("conflict: exit %d, in sync %v", code, out.InSync)
	}
	ghostty := home(w, ".config/ghostty/config")
	found := false
	for _, p := range out.Problems {
		if p.Kind == "conflict" && p.Package == "ghostty" && p.Path == ghostty {
			found = true
		}
	}
	if !found {
		t.Errorf("no conflict of ghostty at %s: %+v", ghostty, out.Problems)
	}

	w = newWorld(t, "empty")
	var none statusOut
	code, raw, errOut := jsonRun(t, w, &none, "status")
	if code != 2 || errOut == "" || none.SetUp || none.Error == "" || !strings.HasPrefix(none.Error, "andre is not set up") {
		t.Errorf("not set up: exit %d, %+v, err %q", code, none, errOut)
	}
	if !strings.Contains(raw, `"packages": []`) || !strings.Contains(raw, `"problems": []`) {
		t.Errorf("lists are not []:\n%s", raw)
	}
}

// planID is the id in a --json object of a change.
func planIDOf(t *testing.T, o *changeOut) string {
	t.Helper()
	if len(o.Plan) != 16 {
		t.Fatalf("plan id %q, want 16 characters", o.Plan)
	}
	return o.Plan
}

func TestJSONStowPlanAndApply(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	ghostty := filepath.Join(home, ".config/ghostty/config")

	var unanswered changeOut
	before := listing(t, w.Dir)
	code, _, errOut := jsonRun(t, w, &unanswered, "stow", "--dry-run")
	if code != 1 || unanswered.Ready || unanswered.Applied || len(unanswered.Conflicts) != 1 || unanswered.Conflicts[0].Answer != "" ||
		unanswered.Conflicts[0].Path != ghostty || !strings.Contains(errOut, "--conflicts=") {
		t.Errorf("unanswered: exit %d, %+v, err %q", code, unanswered, errOut)
	}
	if listing(t, w.Dir) != before {
		t.Errorf("a dry run changed the world")
	}

	var plan changeOut
	code, _, errOut = jsonRun(t, w, &plan, "stow", "--dry-run", "--conflicts=repo")
	id := planIDOf(t, &plan)
	if code != 0 || errOut != "" || !plan.Ready || plan.Applied || plan.Error != "" || plan.Conflicts[0].Answer != "repo" {
		t.Fatalf("dry run: exit %d, err %q, %+v", code, errOut, plan)
	}
	// The answered conflict is in conflicts, not in steps; the missing link is a step.
	if lsp := filepath.Join(home, ".config/nvim/lua/plugins/lsp.lua"); !hasStep(plan.Steps, "link", lsp) {
		t.Errorf("no link step of %s: %+v", lsp, plan.Steps)
	}

	var applied changeOut
	code, _, errOut = jsonRun(t, w, &applied, "stow", "--plan", id, "--conflicts=repo")
	if code != 0 || errOut != "" || !applied.Applied || applied.Plan != id || applied.Backup == "" || applied.Done == 0 {
		t.Errorf("--plan: exit %d, err %q, %+v", code, errOut, applied)
	}
	if _, err := os.Readlink(ghostty); err != nil {
		t.Errorf("the conflict was not answered with repo: %v", err)
	}
	if info, err := os.Stat(applied.Backup); err != nil || !info.IsDir() {
		t.Errorf("the backup %q is not a folder: %v", applied.Backup, err)
	}

	// The same id is no plan any more: refused, the plan it worked out is shown, nothing changes.
	before = listing(t, w.Dir)
	var again changeOut
	code, _, errOut = jsonRun(t, w, &again, "stow", "--plan", id, "--conflicts=repo")
	if code != 2 || again.Applied || again.Plan == id || !strings.Contains(errOut, "the plan is no longer "+id) || listing(t, w.Dir) != before {
		t.Errorf("used id: exit %d, %+v, err %q, or the world changed", code, again, errOut)
	}
	if again.Error == "" || !strings.HasPrefix(again.Error, "the plan is no longer "+id) {
		t.Errorf("error field: %q", again.Error)
	}
}

// hasStep is whether steps has a step of this kind at this path.
func hasStep(steps []jsonStep, kind, path string) bool {
	for _, s := range steps {
		if s.Kind == kind && s.Path == path {
			return true
		}
	}
	return false
}

// TestJSONFileNameIsExact: a name with a quote and a newline is in the object as it is on disk.
func TestJSONFileNameIsExact(t *testing.T) {
	w := newWorld(t, "synced")
	name := "odd-\"q\"\nx"
	pkg := filepath.Join(w.Repo(world.Workbench), "odd")
	if err := os.MkdirAll(pkg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, name), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var o changeOut
	if code, _, errOut := jsonRun(t, w, &o, "stow", "odd", "--dry-run"); code != 0 || errOut != "" {
		t.Fatalf("exit %d, err %q", code, errOut)
	}
	want := filepath.Join(w.Home(world.Workbench), name)
	if len(o.Steps) != 1 || o.Steps[0].Path != want || o.Steps[0].Package != "odd" || o.Steps[0].Kind != "link" {
		t.Errorf("steps: %+v, want the path %q", o.Steps, want)
	}
}

// TestJSONUsageIsOneObject: every way to go wrong with --json gives one object, exit 2 and the error.
func TestJSONUsageIsOneObject(t *testing.T) {
	for _, c := range []struct {
		args []string
		err  string
		head jsonOut
	}{
		{nil, "andre --json needs a command: see andre help", &jsonHead{}},
		{[]string{"nope"}, `unknown command "nope"`, &jsonHead{}},
		{[]string{"sync", "--plan", "0123456789abcdef", "--dry-run"}, "--plan needs the id that --dry-run shows, and does not go with --dry-run", &syncOut{}},
		{[]string{"stow", "--nope"}, "andre stow: flag provided but not defined: -nope; see andre help", &changeOut{}},
		{[]string{"use"}, "usage: andre use <profile> [--dry-run] [--yes] [--conflicts=repo|mine|skip]", &changeOut{}},
		{[]string{"status", "x"}, "usage: andre status", &statusOut{}},
		{[]string{"stow", "--json=other"}, "--json=other: use --json=true or --json=false", &changeOut{}},
	} {
		w := newWorld(t, "synced")
		before := listing(t, w.Dir)
		code, out, errOut := jsonRun(t, w, c.head, c.args...)
		if code != 2 || c.head.head().Error != c.err || errOut == "" || listing(t, w.Dir) != before {
			t.Errorf("%q: exit %d, error %q, err %q, or the world changed:\n%s", c.args, code, c.head.head().Error, errOut, out)
		}
	}
}

// TestJSONNoArgumentsAfterDashDash: a --json after -- is a name, not the flag.
func TestJSONNoArgumentsAfterDashDash(t *testing.T) {
	w := newWorld(t, "synced")
	_, out, errOut := runIn(t, w, "", "unstow", "--", "--json")
	if strings.HasPrefix(out, "{") || !strings.Contains(errOut, "--json") {
		t.Errorf("out %q, err %q", out, errOut)
	}
}

// TestJSONHomeMissing: without a home there is still one object, with the error.
func TestJSONHomeMissing(t *testing.T) {
	var out, errOut strings.Builder
	noHome := func(string) string { return "" }
	code := run([]string{"status", "--json"}, strings.NewReader(""), &out, &errOut, noHome)
	var h jsonHead
	dec := json.NewDecoder(strings.NewReader(out.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil || code != 2 || h.Exit != 2 || h.Command != "status" || !strings.HasPrefix(h.Error, "HOME must be") {
		t.Errorf("exit %d, head %+v (%v), out %q", code, h, err, out.String())
	}
}

// TestJSONUseAndUnstow: a profile change says what it saves; an unstow dry run lists its removals.
func TestJSONUseAndUnstow(t *testing.T) {
	w := newWorld(t, "synced")
	var un changeOut
	if code, _, errOut := jsonRun(t, w, &un, "unstow", "nvim", "--dry-run"); code != 0 || errOut != "" || !un.Ready || un.Applied || un.Plan == "" {
		t.Fatalf("unstow dry run: exit %d, err %q, %+v", code, errOut, un)
	}
	if len(un.Steps) != 3 {
		t.Errorf("unstow nvim: %d steps, want the 3 links of nvim: %+v", len(un.Steps), un.Steps)
	}
	for _, s := range un.Steps {
		if s.Kind != "remove" || s.Package != "nvim" {
			t.Errorf("step %+v, want a remove of nvim", s)
		}
	}

	var use changeOut
	code, _, errOut := jsonRun(t, w, &use, "use", "server", "--yes")
	if code != 0 || errOut != "" || !use.Applied || use.Error != "" {
		t.Fatalf("use server: exit %d, err %q, %+v", code, errOut, use)
	}
	if len(use.Saves) != 1 || use.Saves[0] != "profile: workbench → server" {
		t.Errorf("saves: %q", use.Saves)
	}
}

// TestJSONNeverAsks: with a terminal on stdin, --json still does not ask: it stops and changes nothing.
func TestJSONNeverAsks(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	isTerminal = func(any) bool { return true }
	w := newWorld(t, "conflict")
	before := listing(t, w.Dir)
	var o changeOut
	code, out, errOut := jsonRun(t, w, &o, "stow", "--conflicts=repo")
	if code != 2 || o.Applied || !strings.HasPrefix(o.Error, "there is no terminal to ask on") || !strings.Contains(errOut, "--plan <id>") || listing(t, w.Dir) != before {
		t.Errorf("exit %d, %+v, out %q, err %q, or the world changed", code, o, out, errOut)
	}
}

// TestJSONHelpLine: the help names the flag in its first block.
func TestJSONHelpLine(t *testing.T) {
	want := "  --json                       one JSON object, for scripts and agents"
	_, rest, _ := strings.Cut(help, "\n\n") // the first line is the intro
	block, _, _ := strings.Cut(rest, "\n\n")
	if !strings.Contains(block, want) {
		t.Errorf("no --json line in the first block of the help:\n%s", help)
	}
}

// TestJSONEmptyPackage: a package without files has no state, not the zero State's word.
func TestJSONEmptyPackage(t *testing.T) {
	w := newWorld(t, "synced")
	if err := os.MkdirAll(filepath.Join(w.Repo(world.Workbench), "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	var s statusOut
	jsonRun(t, w, &s, "status")
	if p := findPackage(t, &s, "empty"); p.Files != 0 || p.State != "" || p.Here != "" || p.Linked != 0 {
		t.Errorf("empty: %+v", p)
	}
}

// What an earlier run left is a warning: the command itself worked.
func TestJSONWarnsAboutAnEarlierRun(t *testing.T) {
	w := newWorld(t, "synced")
	state := filepath.Join(w.Home(world.Workbench), ".local/state/andre")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(state, "journal"), "\n{\"Base\": 7}\n", 0o600)
	var out changeOut
	code, _, errOut := jsonRun(t, w, &out, "stow")
	if code != 0 || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "journal.bad") || !strings.Contains(errOut, "journal.bad") {
		t.Errorf("exit %d, warnings %q, err %q", code, out.Warnings, errOut)
	}
}

// The texts are readable as they are: no \u003c for a "<".
func TestJSONKeepsTheText(t *testing.T) {
	var out changeOut
	if _, text, _ := jsonRun(t, newWorld(t, "conflict"), &out, "stow", "--conflicts=repo"); !strings.Contains(text, "--plan <id>") {
		t.Errorf("the output has no --plan <id>:\n%s", text)
	}
}

// interruptedRun leaves what a killed run leaves at ~/.config/leftover: its original at a temp name,
// and another file where the original goes back to. The clean-up keeps the original in a backup.
func interruptedRun(t *testing.T, w world.World) {
	t.Helper()
	home := w.Home(world.Workbench)
	const rel, temp = ".config/leftover", ".andre-left.tmp"
	state := filepath.Join(home, ".local/state/andre")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(home, ".config", temp), "the original\n", 0o600)
	writeText(t, filepath.Join(home, rel), "a file of its own\n", 0o644)
	line, err := json.Marshal(map[string]any{"Base": strconv.Quote(home), "Rel": strconv.Quote(rel), "Name": strconv.Quote(temp), "Save": strconv.Quote(rel), "Aside": true})
	if err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(state, "journal"), "\n"+string(line)+"\n", 0o600)
}

// TestJSONEarlierBackup: the backup of an earlier run is earlier_backup; backup is only this command's own.
func TestJSONEarlierBackup(t *testing.T) {
	w := newWorld(t, "synced")
	interruptedRun(t, w)
	var o changeOut
	code, _, _ := jsonRun(t, w, &o, "stow", "--yes")
	// A clean-up gives the real path, and on a Mac the temp folder is behind a link.
	backups, err := filepath.EvalSymlinks(filepath.Join(w.Home(world.Workbench), ".local/state/andre/backup"))
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || o.Backup != "" || filepath.Dir(o.EarlierBackup) != backups || len(o.Kept) != 1 || o.Kept[0] != filepath.Join(o.EarlierBackup, ".config/leftover") {
		t.Fatalf("exit %d, backup %q, earlier %q, kept %q", code, o.Backup, o.EarlierBackup, o.Kept)
	}
	if _, err := os.Stat(o.Kept[0]); err != nil {
		t.Errorf("the kept file: %v", err)
	}
}

// TestJSONBackupIsThisRunsOnly: a run that backs up its own files has its own backup, apart from the earlier one.
func TestJSONBackupIsThisRunsOnly(t *testing.T) {
	w := newWorld(t, "conflict")
	interruptedRun(t, w)
	var o changeOut
	code, _, _ := jsonRun(t, w, &o, "stow", "--yes", "--conflicts=repo")
	if code != 0 || o.Backup == "" || o.EarlierBackup == "" || o.Backup == o.EarlierBackup || filepath.Dir(o.Backup) != filepath.Dir(o.EarlierBackup) {
		t.Errorf("exit %d, backup %q, earlier %q", code, o.Backup, o.EarlierBackup)
	}
}

// TestJSONLinksMadeButNotSaved: when the config cannot be saved after the links are made, done counts
// the link changes that are still there, and applied is false.
func TestJSONLinksMadeButNotSaved(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes to a read-only folder")
	}
	w := newWorld(t, "synced")
	cfg := filepath.Join(w.Home(world.Workbench), ".config/andre")
	if err := os.Chmod(cfg, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(cfg, 0o755) })
	var o changeOut
	code, _, errOut := jsonRun(t, w, &o, "use", "server", "--yes")
	if code != 2 || o.Applied || o.Done == 0 || !strings.HasPrefix(o.Error, "the links are done, but the config is not saved") || !strings.Contains(errOut, "not saved") {
		t.Errorf("exit %d, applied %v, done %d, error %q, err %q", code, o.Applied, o.Done, o.Error, errOut)
	}
}

// TestJSONBoolValue: --json=true is --json, --json=false is none, and another value is a usage error.
func TestJSONBoolValue(t *testing.T) {
	w := newWorld(t, "synced")
	for _, flag := range []string{"--json=true", "-json=true", "--json"} {
		var o statusOut
		args := []string{"status", flag}
		code, out, _ := runIn(t, w, "", args...)
		decodeOne(t, args, out, &o)
		if code != 0 || o.Command != "status" || o.Exit != 0 || !o.InSync {
			t.Errorf("%q: exit %d, %+v", args, code, o.jsonHead)
		}
	}
	if code, out, _ := runIn(t, w, "", "status", "-json=false"); code != 0 || !strings.HasPrefix(out, "profile  workbench\n") {
		t.Errorf("-json=false: exit %d, out %q", code, out)
	}
	var o statusOut
	code, out, errOut := runIn(t, w, "", "status", "--json=other")
	decodeOne(t, []string{"status", "--json=other"}, out, &o)
	if want := "--json=other: use --json=true or --json=false"; code != 2 || o.Error != want || errOut != "andre: "+want+"\n" {
		t.Errorf("exit %d, error %q, err %q", code, o.Error, errOut)
	}
}

// TestJSONHelpAfterACommand: -h or --help after a command prints the help on stdout, with or without
// --json, and there is no object.
func TestJSONHelpAfterACommand(t *testing.T) {
	w := newWorld(t, "synced")
	for _, args := range [][]string{{"stow", "-h"}, {"stow", "-h", "--json"}, {"status", "--help", "--json"}, {"sync", "-h", "--json"}, {"init", "-h", "--json"}} {
		if code, out, errOut := runIn(t, w, "", args...); code != 0 || out != help || errOut != "" {
			t.Errorf("%q: exit %d, err %q, and the help is on stdout: %v", args, code, errOut, out == help)
		}
	}
}

// TestJSONBadName: a name that is not UTF-8 is in the object as U+FFFD, with a warning; a name with a
// real U+FFFD is no warning.
func TestJSONBadName(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	bad := filepath.Join(w.Repo(world.Workbench), "odd")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "bad\xff"), []byte("x\n"), 0o644); err != nil {
		t.Skip(err) // a Mac does not take such a name
	}
	var o changeOut
	if code, _, _ := jsonRun(t, w, &o, "stow", "odd", "--dry-run"); code != 0 || len(o.Steps) != 1 || o.Steps[0].Path != filepath.Join(home, "bad\uFFFD") {
		t.Errorf("exit %d, steps %+v", code, o.Steps)
	}
	if want := "a name here is not valid UTF-8: the bytes that are not show as U+FFFD"; len(o.Warnings) != 1 || o.Warnings[0] != want {
		t.Errorf("warnings %q", o.Warnings)
	}
	fine := filepath.Join(w.Repo(world.Workbench), "fine")
	if err := os.MkdirAll(fine, 0o755); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(fine, "fine\uFFFD"), "x\n", 0o644)
	code, out, _ := runIn(t, w, "", "stow", "fine", "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"warnings": []`) || !strings.Contains(out, `"path": "`+filepath.Join(home, "fine\uFFFD")+`"`) {
		t.Errorf("exit %d, out:\n%s", code, out)
	}
}

// TestJSONStoppedRenameText: the object says what the text says about a stopped rename: the TUI ends it.
func TestJSONStoppedRenameText(t *testing.T) {
	w := newWorld(t, "synced")
	stopRename(t, w)
	var o statusOut
	jsonRun(t, w, &o, "status")
	want := "a rename of bash to shell was stopped: rename bash to shell again, with andre fix bash"
	found := false
	for _, p := range o.Problems {
		found = found || p.Kind == "stopped" && p.Text == want
	}
	if !found {
		t.Errorf("problems: %+v", o.Problems)
	}
}

// andre fix ends these two and names the package; the others are as they are.
func TestProblemText(t *testing.T) {
	for kind, want := range map[string]string{app.KindStopped: "x, with andre fix bash", app.KindImport: "x, with andre fix bash", app.KindMissing: "x"} {
		if got := problemText(app.Problem{Kind: kind, Package: "bash", Text: "x"}); got != want {
			t.Errorf("%s: %q, want %q", kind, got, want)
		}
	}
}

// TestJSONSecretIsNamedNotShown: a file that may be a secret is named as one, and its text is not in the object.
func TestJSONSecretIsNamedNotShown(t *testing.T) {
	w := newWorld(t, "secret")
	otherKeyInHome(t, w)
	var o changeOut
	code, out, _ := jsonRun(t, w, &o, "stow", "ssh", "--dry-run")
	if code != 1 || len(o.Conflicts) != 1 || o.Conflicts[0].Secret == "" || strings.Contains(out, "TOKEN-7f3a") {
		t.Errorf("exit %d, conflicts %+v, or the key's text is in the output", code, o.Conflicts)
	}
}

// Every kind of step and every answer has its own word.
func TestJSONWords(t *testing.T) {
	seen := map[string]bool{}
	for k := link.KindLink; k <= link.KindGiveBack; k++ {
		if word := jsonKinds[k]; word == "" || seen[word] {
			t.Errorf("kind %v is %q", k, word)
		} else {
			seen[word] = true
		}
	}
	if len(jsonKinds) != len(seen) || !strings.HasPrefix((link.KindGiveBack+1).String(), "Kind(") {
		t.Error("there are other kinds than the test knows")
	}
}

func TestJSONGit(t *testing.T) {
	s := &app.Snapshot{GitErr: errors.New("no git"), Git: git.Status{Repo: true, Branch: "b", Upstream: "o/b", Ahead: 1, Behind: 2, Busy: "rebase",
		Changes: make([]git.Change, 3)}}
	want := jsonGit{Repo: true, Branch: "b", Upstream: "o/b", Ahead: 1, Behind: 2, Busy: "rebase", Changes: 3, Error: "no git"}
	if got := new(cli).statusJSON(s).Git; got != want {
		t.Errorf("git is %+v, want %+v", got, want)
	}
}

// TestJSONInit: init says the repo it made or opened, and how this machine is set up with it.
func TestJSONInit(t *testing.T) {
	w := newWorld(t, "empty")
	home := w.Home(world.Workbench)
	var made initOut
	code, _, errOut := jsonRun(t, w, &made, "init")
	if code != 0 || errOut != "" || made.How != "created" || made.Repo != filepath.Join(home, "dotfiles") ||
		made.Config != filepath.Join(home, ".config/andre/config.yml") || made.Profile != "base" || made.Packages != 0 || len(made.Profiles) != 1 || made.Profiles[0] != "base" {
		t.Errorf("exit %d, err %q, %+v", code, errOut, made)
	}

	w = newWorld(t, "empty")
	var opened initOut
	code, _, errOut = jsonRun(t, w, &opened, "init", "~/old-dotfiles")
	if code != 0 || errOut != "" || opened.How != "opened" || opened.Repo != filepath.Join(w.Home(world.Workbench), "old-dotfiles") || opened.Packages == 0 {
		t.Errorf("exit %d, err %q, %+v", code, errOut, opened)
	}

	w = newWorld(t, "synced")
	before := listing(t, w.Dir)
	var again initOut
	code, _, _ = jsonRun(t, w, &again, "init")
	if code != 2 || !strings.HasPrefix(again.Error, "this machine is already set up with") || again.How != "" || listing(t, w.Dir) != before {
		t.Errorf("exit %d, %+v, or the world changed", code, again)
	}
}
