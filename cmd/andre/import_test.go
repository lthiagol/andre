package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"andre/e2e/world"
)

// TestImportRefusalsChangeNothing: each refusal says why, exits 2 (or 1 for a no) and leaves the
// world as it was: the home, the repo and the state, the log included.
func TestImportRefusalsChangeNothing(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	for _, c := range []struct {
		name, scenario, stdin string
		terminal              bool
		args                  []string
		code                  int
		want                  string
	}{
		{name: "a secret without --allow-secrets", scenario: "secret", args: []string{"import", "~/.config/demo/.env", "--to", "demo", "--yes"},
			code: 2, want: "andre: may be a secret: .config/demo/.env (an .env file). Nothing was copied. Add --allow-secrets only when the repo may have it"},
		{name: "every file is there already", scenario: "synced", args: []string{"import", "~/.bashrc", "--to", "bash", "--yes"},
			code: 2, want: "nothing to import"},
		{name: "a profile and an extra", scenario: "synced", args: []string{"import", "~/.inputrc", "--to", "readline", "--profile", "--extra", "--yes"},
			code: 2, want: "andre: --profile and --extra: choose one"},
		{name: "a path out of the home", scenario: "synced", args: []string{"import", "~/../old", "--to", "bash", "--yes"},
			code: 2, want: "is not in"},
		{name: "a conflict answer that is not one", scenario: "synced", args: []string{"import", "~/.inputrc", "--to", "readline", "--conflicts=some", "--yes"},
			code: 2, want: "--conflicts=some: use repo, mine or skip"},
		{name: "no terminal and no yes", scenario: "synced", args: []string{"import", "~/.inputrc", "--to", "readline"},
			code: 2, want: "there is no terminal to ask on"},
		{name: "a plan that is no longer", scenario: "synced", args: []string{"import", "~/.inputrc", "--to", "readline", "--plan", "0123456789abcdef"},
			code: 2, want: "the plan is no longer 0123456789abcdef"},
		{name: "no at the prompt", scenario: "synced", stdin: "n\n", terminal: true, args: []string{"import", "~/.inputrc", "--to", "readline"},
			code: 1, want: "Nothing was changed."},
	} {
		t.Run(c.name, func(t *testing.T) {
			isTerminal = func(any) bool { return c.terminal }
			w := newWorld(t, c.scenario)
			before := listing(t, w.Dir)
			code, out, errOut := runIn(t, w, c.stdin, c.args...)
			if got := code; got != c.code || !strings.Contains(out+errOut, c.want) {
				t.Errorf("exit %d, want %d, and %q in\nout: %s\nerr: %s", got, c.code, c.want, out, errOut)
			}
			// The lock files of the repo and the state are not changes: the log is what a change writes.
			if after := listing(t, w.Dir); withoutState(after) != withoutState(before) {
				t.Errorf("the world changed: %q", listingDiff(before, after))
			}
			if _, err := os.Stat(logPath(w)); !os.IsNotExist(err) {
				t.Errorf("the log was written: %v", err)
			}
		})
	}
}

// TestImportPlanFlow: the dry run shows a plan id and changes nothing; the plan that it showed is
// applied while nothing has changed, and the import is then in the log and can be undone.
func TestImportPlanFlow(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	code, out, errOut := runIn(t, w, "", "import", "~/.inputrc", "--to", "readline", "--dry-run")
	if code != 0 || errOut != "" || !strings.Contains(out, "+ .inputrc") {
		t.Fatalf("dry run: exit %d, err %q, out %q", code, errOut, out)
	}
	id := planID(t, out)
	if listing(t, w.Dir) != before {
		t.Fatalf("the dry run changed the world")
	}
	if code, _, errOut := runIn(t, w, "", "import", "~/.inputrc", "--to", "readline", "--plan", "0123456789abcdef"); code != 2 || !strings.Contains(errOut, "the plan is no longer") {
		t.Fatalf("a wrong plan: exit %d, err %q", code, errOut)
	}
	if listing(t, w.Dir) != before {
		t.Fatalf("a wrong plan changed the world")
	}
	code, out, errOut = runIn(t, w, "", "import", "~/.inputrc", "--to", "readline", "--plan", id)
	if code != 0 || errOut != "" || !strings.Contains(out, "Done: 1 file copied into readline, 1 link change.") {
		t.Fatalf("apply: exit %d, err %q, out %q", code, errOut, out)
	}
	if code, out, _ := runIn(t, w, "", "status"); code != 0 || !strings.Contains(out, "in sync") {
		t.Errorf("status after the import: exit %d, out %q", code, out)
	}
	if code, out, _ := runIn(t, w, "", "undo", "--yes"); code != 0 || !strings.Contains(out, "Done") {
		t.Errorf("undo: exit %d, out %q", code, out)
	}
	if withoutState(listing(t, w.Dir)) != withoutState(before) { // the log and the trash are andre's state
		t.Errorf("the undo did not put the world back")
	}
}

// listingDiff names the lines that a listing lost ("-") or gained ("+").
func listingDiff(before, after string) []string {
	var out []string
	for _, line := range strings.Split(before, "\n") {
		if !strings.Contains("\n"+after+"\n", "\n"+line+"\n") {
			out = append(out, "- "+line)
		}
	}
	for _, line := range strings.Split(after, "\n") {
		if !strings.Contains("\n"+before+"\n", "\n"+line+"\n") {
			out = append(out, "+ "+line)
		}
	}
	return out
}

// withoutState drops the lines of a listing that are in a .local folder: andre's state.
func withoutState(list string) string {
	var out []string
	for _, line := range strings.Split(list, "\n") {
		if path, _, _ := strings.Cut(line, " "); !strings.Contains("/"+strings.TrimSuffix(path, "/")+"/", "/.local/") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// TestImportJSON: a run with --json applies the plan, and says so in the object.
func TestImportJSON(t *testing.T) {
	w := newWorld(t, "synced")
	var dry importOut
	jsonRun(t, w, &dry, "import", "~/.inputrc", "--to", "readline", "--dry-run", "--json")
	var o importOut
	code, out, errOut := jsonRun(t, w, &o, "import", "~/.inputrc", "--to", "readline", "--yes", "--json")
	if code != 0 || errOut != "" || !o.Applied || o.Done != 1 || o.Error != "" {
		t.Fatalf("exit %d, applied %v, done %d, error %q, out %q, err %q", code, o.Applied, o.Done, o.Error, out, errOut)
	}
	if o.Plan != dry.Plan || o.Use != "profile" || o.Package != "readline" || !o.NewPackage || !o.Links {
		t.Errorf("the run says plan %s, use %s, package %s; the dry run said plan %s", o.Plan, o.Use, o.Package, dry.Plan)
	}
}

// interrupted is a user who presses ctrl+c at the question: the signal comes, and no answer.
type interrupted struct{}

func (interrupted) Read([]byte) (int, error) {
	_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
	select {}
}

func TestImportCtrlCAtTheQuestion(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	isTerminal = func(any) bool { return true }
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	var out, errOut strings.Builder
	code := run([]string{"import", "~/.inputrc", "--to", "readline"}, interrupted{}, &out, &errOut, getenvOf(w))
	if after := listing(t, w.Dir); code != 1 || withoutState(after) != withoutState(before) || !strings.Contains(out.String(), "Nothing was changed.") {
		t.Errorf("exit %d, changed %q, out:\n%s%s", code, listingDiff(before, after), out.String(), errOut.String())
	}
}

// A clash with a package that is used here is said by the dry run already.
func TestImportSaysAClashBeforeACopy(t *testing.T) {
	w := newWorld(t, "synced")
	write := filepath.Join(w.Home(world.Workbench), "other/.config/starship.toml")
	if err := os.MkdirAll(filepath.Dir(write), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(write, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runIn(t, w, "", "import", ".config/starship.toml", "--from", "~/other", "--to", "mine", "--profile", "--dry-run")
	if code != 2 || !strings.Contains(errOut, "mine and starship both have .config/starship.toml") {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}

// TestImportPathsAreRelative: a path is relative to the current folder, or to --from.
func TestImportPathsAreRelative(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	code, out, _ := runIn(t, w, "", "import", home+"/.inputrc", "--to", "readline", "--dry-run")
	if code != 0 || !strings.Contains(out, "+ .inputrc") {
		t.Errorf("an absolute path: exit %d, out %q", code, out)
	}
	t.Chdir(home + "/.config")
	code, out, _ = runIn(t, w, "", "import", "../.inputrc", "--to", "readline", "--dry-run")
	if code != 0 || !strings.Contains(out, "+ .inputrc") {
		t.Errorf("from the current folder: exit %d, out %q", code, out)
	}
	code, out, _ = runIn(t, w, "", "import", ".vimrc", "--from", home+"/old-dotfiles/vim", "--to", "vim", "--dry-run")
	if code != 0 || !strings.Contains(out, "+ .vimrc") {
		t.Errorf("--from: exit %d, out %q", code, out)
	}
}

// multi is a world where the package multi has two files and no machine uses it, and the home has
// another version of one.
func multi(t *testing.T, mine string) world.World {
	t.Helper()
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	for path, text := range map[string]string{repo + "/multi/.other": "the repo's\n", repo + "/multi/.config/m/two": "two\n", home + "/.other": mine, home + "/.newone": "new\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		writeText(t, path, text, 0o644)
	}
	return w
}

// TestImportShowsTheRestOfThePackage: a package that comes to this machine is linked whole, and the
// dry run says so: the links of its other files, a conflict in one, and what its answer would do.
func TestImportShowsTheRestOfThePackage(t *testing.T) {
	w := multi(t, "password = hunter2hunter2\n")
	before := listing(t, w.Dir)
	args := []string{"import", "~/.newone", "--to", "multi", "--extra"}
	var o importOut
	code, _, _ := jsonRun(t, w, &o, append(args, "--dry-run", "--json")...)
	if code != 1 || o.Ready || len(o.Steps) != 2 || len(o.Conflicts) != 1 || !strings.HasSuffix(o.Conflicts[0].Path, "/.other") || o.Conflicts[0].Secret == "" {
		t.Errorf("exit %d, ready %v, steps %+v, conflicts %+v", code, o.Ready, o.Steps, o.Conflicts)
	}
	if code, _, errOut := runIn(t, w, "", append(args, "--yes")...); code != 1 || !strings.Contains(errOut, "--conflicts=repo|mine|skip") {
		t.Errorf("without an answer: exit %d, err %q", code, errOut)
	}
	if code, _, errOut := runIn(t, w, "", append(args, "--conflicts=mine", "--dry-run")...); code != 2 || !strings.Contains(errOut, "keep mine would put .other in the repo") {
		t.Errorf("a secret of the home: exit %d, err %q", code, errOut)
	}
	if after := listing(t, w.Dir); withoutState(after) != withoutState(before) {
		t.Errorf("the world changed: %q", listingDiff(before, after))
	}
	code, out, errOut := runIn(t, w, "", append(args, "--conflicts=repo", "--yes")...)
	if code != 0 || !strings.Contains(out, "Done: 1 file copied into multi, 3 link changes.") {
		t.Fatalf("exit %d, err %q, out:\n%s", code, errOut, out)
	}
}

// TestImportPlanIsOfTheAnswers: the id of a plan is another one after another answer, an edit of a
// file in the way, or a new file in the package.
func TestImportPlanIsOfTheAnswers(t *testing.T) {
	w := multi(t, "mine\n")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	args := []string{"import", "~/.newone", "--to", "multi", "--extra"}
	plan := func(more ...string) string {
		t.Helper()
		code, out, errOut := runIn(t, w, "", append(append(args, "--dry-run"), more...)...)
		if code != 0 {
			t.Fatalf("exit %d, err %q, out:\n%s", code, errOut, out)
		}
		return planID(t, out)
	}
	skip := plan("--conflicts=skip")
	if plan("--conflicts=skip") != skip || plan("--conflicts=mine") == skip {
		t.Errorf("the same answer gives another id, or another answer the same")
	}
	writeText(t, home+"/.other", "mine, edited\n", 0o644)
	edited := plan("--conflicts=skip")
	writeText(t, repo+"/multi/.config/m/three", "three\n", 0o644)
	if added := plan("--conflicts=skip"); edited == skip || added == edited {
		t.Errorf("ids %s, edited %s, added %s", skip, edited, added)
	}
	if code, _, errOut := runIn(t, w, "", append(args, "--conflicts=mine", "--plan", skip)...); code != 2 || !strings.Contains(errOut, "the plan is no longer") {
		t.Errorf("the old plan: exit %d, err %q", code, errOut)
	}
}

// TestImportCopyOnlyIsNoExtra: what is only copied is not an extra, and the plan does not say so.
func TestImportCopyOnlyIsNoExtra(t *testing.T) {
	w := newWorld(t, "synced")
	var o importOut
	if code, _, _ := jsonRun(t, w, &o, "import", "~/.inputrc", "--to", "tmux", "--copy-only", "--yes", "--json"); code != 0 || o.Use != "nowhere" || len(o.Saves) != 0 || !o.Applied {
		t.Errorf("exit %d, use %s, saves %q, applied %v", code, o.Use, o.Saves, o.Applied)
	}
}

// TestImportSearchesTheFilesOfAFolderWhole: a secret late in a file of a folder is found too.
func TestImportSearchesTheFilesOfAFolderWhole(t *testing.T) {
	w := newWorld(t, "synced")
	path := filepath.Join(w.Home(world.Workbench), ".config/late/c")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeText(t, path, strings.Repeat("x\n", 200_000)+"password = hunter2hunter2\n", 0o644)
	if code, _, errOut := runIn(t, w, "", "import", "~/.config/late", "--to", "late", "--yes"); code != 2 || !strings.Contains(errOut, "may be a secret: .config/late/c") {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}

// TestImportSaysAClashOfTheRest: the files that the package has already can clash too.
func TestImportSaysAClashOfTheRest(t *testing.T) {
	w := newWorld(t, "synced")
	writeText(t, filepath.Join(w.Home(world.Workbench), ".abc"), "x\n", 0o644)
	if code, _, errOut := runIn(t, w, "", "import", "~/.abc", "--to", "starship-lite", "--profile", "--dry-run"); code != 2 || !strings.Contains(errOut, "both have .config/starship.toml") {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}

// TestImportTakesTheCopiesOutWhenALinkFails: a link that cannot be made leaves no copy in the repo.
func TestImportTakesTheCopiesOutWhenALinkFails(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write in every folder")
	}
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	for _, dir := range []string{home + "/other/ro", home + "/ro"} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeText(t, home+"/other/ro/f", "x\n", 0o644)
	if err := os.Chmod(home+"/ro", 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(home+"/ro", 0o755) })
	before := listing(t, w.Dir)
	code, out, errOut := runIn(t, w, "", "import", "ro/f", "--from", home+"/other", "--to", "readonly", "--yes")
	if after := listing(t, w.Dir); code != 2 || strings.Contains(out, "Done") || withoutState(after) != withoutState(before) {
		t.Errorf("exit %d, err %q, changed %q, out:\n%s", code, errOut, listingDiff(before, after), out)
	}
}
