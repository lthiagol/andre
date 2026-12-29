package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// syncedPackages is package list on workbench in the synced world.
const syncedPackages = `aerospace      1 file   linked         workbench  workbench
bash           2 files  linked         base       base
btop           1 file   linked         extra
ghostty        2 files  linked         desktop    desktop
git            1 file   linked         base       base
nvim           3 files  linked         base       base
ssh            1 file   linked         base       base
starship       1 file   linked         desktop    desktop
starship-lite  1 file   conflict                  server
tmux           1 file   not linked                server
`

// planOf is the id on the last line of a dry run: "plan     <id>".
func planOf(t *testing.T, out string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	id, ok := strings.CutPrefix(lines[len(lines)-1], "plan     ")
	if !ok || len(id) != 16 {
		t.Fatalf("the last line is not a plan id:\n%s", out)
	}
	return id
}

// TestPackageUsage: a missing or unknown subcommand, a missing name and a flag that the command does
// not have are usage errors: exit 2, nothing on stdout, and nothing changed.
func TestPackageUsage(t *testing.T) {
	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"package"}, "usage: andre package list|show|new|rename|delete\n"},
		{[]string{"package", "nope"}, "usage: andre package list|show|new|rename|delete\n"},
		{[]string{"package", "list", "x"}, "usage: andre package list\n"},
		{[]string{"package", "show"}, "usage: andre package show <name>\n"},
		{[]string{"package", "show", "a", "b"}, "usage: andre package show <name>\n"},
		{[]string{"package", "new"}, "usage: andre package new <name> [--dry-run] [--yes] [--plan <id>]\n"},
		{[]string{"package", "new", "a", "--conflicts=repo"}, "andre package new: flag provided but not defined: -conflicts; see andre help\n"},
		{[]string{"package", "rename", "a"}, "usage: andre package rename <old> <new> [--dry-run] [--yes] [--plan <id>]\n"},
		{[]string{"package", "delete"}, "usage: andre package delete <name> [--dry-run] [--yes] [--plan <id>]\n"},
		{[]string{"profile"}, "usage: andre profile list|show|new|edit|rename|delete\n"},
		{[]string{"profile", "list", "x"}, "usage: andre profile list\n"},
		{[]string{"profile", "show"}, "usage: andre profile show <name>\n"},
		{[]string{"profile", "new", "a", "--conflicts=repo"}, "andre profile new: flag provided but not defined: -conflicts; see andre help\n"},
		{[]string{"profile", "edit", "server"}, "usage: andre profile edit <name> [--name <new>] [--add-package x,y] [--remove-package x,y] [--add-include a,b] [--remove-include a,b] [--dry-run] [--yes] [--plan <id>]\n"},
		{[]string{"profile", "rename", "a"}, "usage: andre profile rename <old> <new> [--dry-run] [--yes] [--plan <id>]\n"},
		{[]string{"profile", "delete"}, "usage: andre profile delete <name> [--dry-run] [--yes] [--plan <id>]\n"},
	} {
		w := newWorld(t, "synced")
		before := listing(t, w.Dir)
		code, out, errOut := runIn(t, w, "", c.args...)
		if code != 2 || out != "" || errOut != c.err || listing(t, w.Dir) != before {
			t.Errorf("%q: exit %d, out %q, err %q; want exit 2 and err %q", c.args, code, out, errOut, c.err)
		}
	}
}

// TestPackageHelp: -h or --help after a package or profile command prints the help on stdout.
func TestPackageHelp(t *testing.T) {
	w := newWorld(t, "synced")
	for _, args := range [][]string{{"package", "-h"}, {"package", "list", "-h"}, {"profile", "--help"}, {"profile", "show", "-h", "--json"}} {
		if code, out, errOut := runIn(t, w, "", args...); code != 0 || out != help || errOut != "" {
			t.Errorf("%q: exit %d, err %q, and the help is on stdout: %v", args, code, errOut, out == help)
		}
	}
}

func TestPackageList(t *testing.T) {
	w := newWorld(t, "synced")
	if code, out, errOut := runIn(t, w, "", "package", "list"); code != 0 || out != syncedPackages || errOut != "" {
		t.Errorf("exit %d, err %q:\n%s", code, errOut, out)
	}

	var got packagesOut
	if code, _, _ := jsonRun(t, w, &got, "package", "list"); code != 0 || len(got.Packages) != 10 {
		t.Fatalf("exit %d, %d packages", code, len(got.Packages))
	}
	byName := map[string]jsonPackage{}
	for _, p := range got.Packages {
		byName[p.Name] = p
	}
	if p := byName["nvim"]; p.Here != "base" || len(p.In) != 1 || p.In[0] != "base" || p.State != "linked" || p.Files != 3 || p.Linked != 3 {
		t.Errorf("nvim is %+v", p)
	}
	if p := byName["btop"]; p.Here != "extra" || p.In == nil || len(p.In) != 0 {
		t.Errorf("btop is %+v: its profiles are an empty list", p)
	}
	if p := byName["tmux"]; p.Here != "" || p.Files != 1 || p.Linked != 0 {
		t.Errorf("tmux is %+v: not here, one file, no link", p)
	}
}

func TestPackageShow(t *testing.T) {
	w := newWorld(t, "synced")
	want := "package  nvim\nhere     base\nprofiles base\nfiles    3 files, linked\n\n" +
		"  linked  ~/.config/nvim/init.lua\n  linked  ~/.config/nvim/lua/config/options.lua\n  linked  ~/.config/nvim/lua/plugins/lsp.lua\n"
	if code, out, errOut := runIn(t, w, "", "package", "show", "nvim"); code != 0 || out != want || errOut != "" {
		t.Errorf("exit %d, err %q:\n%s", code, errOut, out)
	}

	var got packageShowOut
	if code, _, _ := jsonRun(t, w, &got, "package", "show", "nvim"); code != 0 || len(got.Packages) != 1 {
		t.Fatalf("exit %d, %+v", code, got.Packages)
	}
	p := got.Packages[0]
	if p.Name != "nvim" || p.Files != 3 || len(p.FileStates) != 3 {
		t.Fatalf("nvim is %+v", p)
	}
	// Paths are absolute: in the home, and in the packages of the repo.
	if f := p.FileStates[0]; !strings.HasPrefix(f.Path, "/") || !strings.HasSuffix(f.Path, "/.config/nvim/init.lua") ||
		!strings.HasSuffix(f.Source, "/nvim/.config/nvim/init.lua") || f.State != "linked" {
		t.Errorf("first file is %+v", f)
	}

	code, out, errOut := runIn(t, w, "", "package", "show", "nope")
	if code != 2 || out != "" || !strings.HasPrefix(errOut, `andre: no package "nope" in `) || !strings.Contains(errOut, "(it has: ") {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
}

// TestPackageNew: a dry run shows the plan and changes nothing; the plan id applies it; a plan that is
// no longer the same is refused; a name that is taken or bad is refused.
func TestPackageNew(t *testing.T) {
	w := newWorld(t, "synced")
	repo := w.Repo(world.Workbench)
	before := listing(t, w.Dir)

	code, out, _ := runIn(t, w, "", "package", "new", "tools", "--dry-run")
	if code != 0 || !strings.HasPrefix(out, "New package tools\n") || !strings.Contains(out, "a new folder tools in the packages") {
		t.Fatalf("dry run: exit %d:\n%s", code, out)
	}
	id := planOf(t, out)
	if listing(t, w.Dir) != before {
		t.Fatal("a dry run changed something")
	}

	if code, _, errOut := runIn(t, w, "", "package", "new", "other", "--plan", "0123456789abcdef"); code != 2 ||
		!strings.Contains(errOut, "the plan is no longer 0123456789abcdef") || listing(t, w.Dir) != before {
		t.Errorf("a stale plan: exit %d, err %q", code, errOut)
	}

	if code, out, errOut := runIn(t, w, "", "package", "new", "tools", "--plan", id); code != 0 || out != "New package tools\n\nin the repo\n  a new folder tools in the packages\n\n"+
		"Done: no link changes, only the repo.\n" || errOut != "" {
		t.Errorf("apply: exit %d, err %q:\n%s", code, errOut, out)
	}
	if fi, err := os.Stat(filepath.Join(repo, "tools")); err != nil || !fi.IsDir() {
		t.Errorf("the folder of the new package: %v", err)
	}
	if _, out, _ := runIn(t, w, "", "package", "list"); !strings.Contains(out, "\ntools") || !strings.Contains(out, " 0 files") {
		t.Errorf("the list has no tools with no files:\n%s", out)
	}

	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"package", "new", "nvim"}, `andre: package "nvim": `},
		{[]string{"package", "new", "a/b"}, "andre: "},
	} {
		code, out, errOut := runIn(t, w, "", c.args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, c.err) {
			t.Errorf("%q: exit %d, out %q, err %q", c.args, code, out, errOut)
		}
	}
	if errOut := runStderr(t, w, "package", "new", "nvim"); !strings.HasSuffix(errOut, "exists: choose another name\n") {
		t.Errorf("a name that is taken: err %q", errOut)
	}
}

// runStderr is the error of andre with args on workbench.
func runStderr(t *testing.T, w world.World, args ...string) string {
	t.Helper()
	_, _, errOut := runIn(t, w, "", args...)
	return errOut
}

// TestPackageNewJSON: the dry run is one object with the plan, and nothing is applied.
func TestPackageNewJSON(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	var got changeOut
	if code, _, _ := jsonRun(t, w, &got, "package", "new", "tools", "--dry-run"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got.Title != "New package tools" || len(got.Plan) != 16 || !got.Ready || got.Applied || len(got.Repo) != 1 {
		t.Errorf("the object is %+v", got)
	}
	if listing(t, w.Dir) != before {
		t.Error("a dry run changed something")
	}
}

// TestPackageRename: a rename moves the folder, the links and the lists that name it; the dry run
// changes nothing, and a name that is taken, missing or the same is refused.
func TestPackageRename(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	before := listing(t, w.Dir)

	code, out, _ := runIn(t, w, "", "package", "rename", "nvim", "editor", "--dry-run")
	if code != 0 || !strings.Contains(out, "Rename nvim to editor") || !strings.Contains(out, "3 to replace") || listing(t, w.Dir) != before {
		t.Fatalf("dry run: exit %d, changed %v:\n%s", code, listing(t, w.Dir) != before, out)
	}

	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"package", "rename", "nope", "editor", "--yes"}, `andre: no package "nope" in `},
		{[]string{"package", "rename", "nvim", "bash", "--yes"}, `andre: package "bash": `},
		{[]string{"package", "rename", "nvim", "nvim", "--yes"}, "andre: the package is called nvim already: type another name\n"},
	} {
		code, out, errOut := runIn(t, w, "", c.args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, c.err) || listing(t, w.Dir) != before {
			t.Errorf("%q: exit %d, out %q, err %q", c.args, code, out, errOut)
		}
	}

	if code, out, errOut := runIn(t, w, "", "package", "rename", "nvim", "editor", "--yes"); code != 0 || errOut != "" || !strings.Contains(out, "Done: 3 link changes.") {
		t.Fatalf("apply: exit %d, err %q:\n%s", code, errOut, out)
	}
	if _, err := os.Stat(filepath.Join(repo, "nvim")); !os.IsNotExist(err) {
		t.Errorf("the old folder is still there: %v", err)
	}
	if target, err := os.Readlink(filepath.Join(home, ".config/nvim/init.lua")); err != nil || !strings.HasSuffix(target, "/editor/.config/nvim/init.lua") {
		t.Errorf("the link leads to %q: %v", target, err)
	}
	if _, out, _ := runIn(t, w, "", "profile", "show", "base"); !strings.Contains(out, "packages bash, git, ssh, editor\n") {
		t.Errorf("base does not list editor:\n%s", out)
	}
}

// TestPackageDelete: a delete takes the links out and the folder to the trash, after a dry run that
// changes nothing; a package that is not there is refused.
func TestPackageDelete(t *testing.T) {
	w := newWorld(t, "synced")
	home, repo := w.Home(world.Workbench), w.Repo(world.Workbench)
	before := listing(t, w.Dir)

	code, out, _ := runIn(t, w, "", "package", "delete", "btop", "--dry-run")
	if code != 0 || !strings.Contains(out, "Delete btop") || !strings.Contains(out, "1 to remove") || listing(t, w.Dir) != before {
		t.Fatalf("dry run: exit %d:\n%s", code, out)
	}
	if code, out, errOut := runIn(t, w, "", "package", "delete", "nope", "--yes"); code != 2 || out != "" || !strings.HasPrefix(errOut, `andre: no package "nope" in `) || listing(t, w.Dir) != before {
		t.Errorf("unknown package: exit %d, out %q, err %q", code, out, errOut)
	}

	if code, out, errOut := runIn(t, w, "", "package", "delete", "btop", "--yes"); code != 0 || errOut != "" || !strings.Contains(out, "Done: 1 link change.") ||
		strings.Contains(out, "Next:") {
		t.Fatalf("apply: exit %d, err %q:\n%s", code, errOut, out)
	}
	if _, err := os.Lstat(filepath.Join(home, ".config/btop/btop.conf")); !os.IsNotExist(err) {
		t.Errorf("the link is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "btop")); !os.IsNotExist(err) {
		t.Errorf("the folder is still in the repo: %v", err)
	}
	if code, _, _ := runIn(t, w, "", "package", "show", "btop"); code != 2 {
		t.Errorf("show of a deleted package: exit %d", code)
	}
}

func TestPackageChangesJSON(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	for _, args := range [][]string{
		{"package", "rename", "nvim", "editor", "--dry-run"},
		{"package", "delete", "btop", "--dry-run"},
	} {
		var got changeOut
		if code, _, _ := jsonRun(t, w, &got, args...); code != 0 || len(got.Plan) != 16 || got.Applied || !got.Ready {
			t.Errorf("%q: exit %d, object %+v", args, code, got)
		}
	}
	if listing(t, w.Dir) != before {
		t.Error("a dry run changed something")
	}
	var got changeOut
	if code, _, _ := jsonRun(t, w, &got, "package", "delete", "nope", "--dry-run"); code != 2 || got.Error == "" || got.Applied {
		t.Errorf("refusal: exit %d, object %+v", code, got)
	}
}

// TestPackageConflictFlags: rename and delete take the answers to conflicts, and a bad answer is refused.
// The synced world has none, so the answers change nothing here.
func TestPackageConflictFlags(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	for _, args := range [][]string{{"delete", "btop"}, {"rename", "nvim", "editor"}} {
		for _, flag := range []string{"--conflicts=repo", "--allow-secrets"} {
			if code, _, errOut := runIn(t, w, "", append([]string{"package"}, append(args, "--yes", flag)...)...); code != 2 || errOut == "" || listing(t, w.Dir) != before {
				t.Errorf("%s %s, which has no question: exit %d, err %q", args[0], flag, code, errOut)
			}
		}
	}
}

// TestPackageUsageJSON: a usage error is one object, with the command and the error.
func TestPackageUsageJSON(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	var list packagesOut
	if code, _, _ := jsonRun(t, w, &list, "package", "list", "x"); code != 2 || list.Error != "usage: andre package list" || listing(t, w.Dir) != before {
		t.Errorf("list with a name: exit %d, head %+v", code, list.jsonHead)
	}
	var show packageShowOut
	if code, _, _ := jsonRun(t, w, &show, "package", "show", "nope"); code != 2 || show.Error == "" || len(show.Packages) != 0 || listing(t, w.Dir) != before {
		t.Errorf("show of a package that is not there: exit %d, head %+v", code, show.jsonHead)
	}
}

// TestNextStep: the line comes after a change that gave a stow something to do, and only then: not for
// what was wrong before, and not for what a stow cannot mend.
func TestNextStep(t *testing.T) {
	unlink := func(t *testing.T, w world.World) {
		if err := os.Remove(filepath.Join(w.Home(world.Workbench), ".config/btop/btop.conf")); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range []struct {
		name, world string
		first       func(t *testing.T, w world.World)
		args        string
		next        bool
	}{
		{"an included profile gets a package", "synced", nil, "profile edit base --add-package tmux --yes", true},
		{"the same, when a link was gone already", "synced", unlink, "profile edit base --add-package tmux --yes", true},
		{"a package leaves", "synced", nil, "profile edit base --remove-package nvim --yes", true},
		{"one of two that clash goes", "clash", nil, "package delete starship --yes", true},
		{"a rename, when a link was gone already", "synced", unlink, "profile rename workbench mac --yes", false},
		{"a package that is not here, when a link was gone already", "synced", unlink, "package delete tmux --yes", false},
		{"a conflict that was there before", "conflict", nil, "profile rename workbench mac --yes", false},
		{"a dry run", "synced", nil, "profile edit base --add-package tmux --dry-run", false},
	} {
		t.Run(x.name, func(t *testing.T) {
			w := newWorld(t, x.world)
			if x.first != nil {
				x.first(t, w)
			}
			code, out, errOut := runIn(t, w, "", strings.Fields(x.args)...)
			if got := lastLine(out) == "Next: andre stow, to bring this machine in line with its profile."; code != 0 || got != x.next {
				t.Errorf("exit %d, next %v, want %v, err %q, out:\n%s", code, got, x.next, errOut, out)
			}
		})
	}
}

// TestNotSetUp: the commands that only read say how to set the machine up.
func TestNotSetUp(t *testing.T) {
	w := newWorld(t, "empty")
	for _, args := range []string{"package list", "package show x", "profile list", "profile show x"} {
		if code, out, errOut := runIn(t, w, "", strings.Fields(args)...); code != 2 || out != "" || !strings.Contains(errOut, "run andre init") {
			t.Errorf("%s: exit %d, out %q, err %q", args, code, out, errOut)
		}
	}
}

// TestNextStepOnlyForWhatThisMachineUses: a change of a package that this machine does not use says
// nothing, also when the machine is out of sync already.
func TestNextStepOnlyForWhatThisMachineUses(t *testing.T) {
	w := newWorld(t, "synced")
	if code, _, errOut := runIn(t, w, "", "profile", "edit", "workbench", "--add-package", "tmux", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("the profile edit: exit %d, err %q", code, errOut)
	}
	if code, _, _ := runIn(t, w, "", "status"); code != exitNo {
		t.Fatalf("the machine is in sync, so the test looks at nothing: status exit %d", code)
	}
	if code, out, _ := runIn(t, w, "", "package", "new", "tools", "--yes"); code != 0 || strings.Contains(out, "Next:") {
		t.Errorf("a package that is not here: exit %d, out %q", code, out)
	}
	if code, out, _ := runIn(t, w, "", "package", "rename", "tools", "gear", "--yes"); code != 0 || strings.Contains(out, "Next:") {
		t.Errorf("the rename of a package that is not here: exit %d, out %q", code, out)
	}
}
