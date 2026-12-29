package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
)

// syncedProfiles is profile list in the synced world: * is the active profile on workbench.
const syncedProfiles = `  base       includes none     packages bash, git, ssh, nvim
  desktop    includes base     packages starship, ghostty
* workbench  includes desktop  packages aerospace
  notebook   includes desktop  packages none
  server     includes base     packages starship-lite, tmux
`

// lastLine is the last line of out, without its newline.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	return lines[len(lines)-1]
}

func TestProfileList(t *testing.T) {
	w := newWorld(t, "synced")
	if code, out, errOut := runIn(t, w, "", "profile", "list"); code != 0 || out != syncedProfiles || errOut != "" {
		t.Errorf("exit %d, err %q:\n%s", code, errOut, out)
	}

	var got profilesOut
	if code, _, _ := jsonRun(t, w, &got, "profile", "list"); code != 0 || len(got.Profiles) != 5 {
		t.Fatalf("exit %d, %+v", code, got.Profiles)
	}
	for _, p := range got.Profiles {
		switch p.Name {
		case "workbench":
			if !p.Active || !slices.Equal(p.Includes, []string{"desktop"}) || !slices.Equal(p.Packages, []string{"aerospace"}) {
				t.Errorf("workbench is %+v", p)
			}
		case "notebook":
			if p.Active || p.Packages == nil || len(p.Packages) != 0 {
				t.Errorf("notebook is %+v: its own packages, an empty list", p)
			}
		}
	}
}

// TestProfileListBroken: a profile that does not resolve is listed with its error.
func TestProfileListBroken(t *testing.T) {
	w := newWorld(t, "synced")
	writeText(t, filepath.Join(w.Repo(world.Workbench), "andre.yml"), "packages: .\nprofiles:\n  base: {packages: [bash]}\n  broken: {includes: [nowhere]}\n", 0o644)
	var got profilesOut
	if code, _, _ := jsonRun(t, w, &got, "profile", "list"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if len(got.Profiles) != 2 || got.Profiles[1].Name != "broken" || !strings.Contains(got.Profiles[1].Error, `"nowhere"`) || got.Profiles[0].Error != "" {
		t.Errorf("profiles are %+v", got.Profiles)
	}
	code, out, _ := runIn(t, w, "", "profile", "show", "broken")
	if code != 2 || !strings.Contains(out, "includes nowhere") {
		t.Errorf("show of a broken profile: exit %d, out %q", code, out)
	}
	var shown profileShowOut
	if code, _, errOut := jsonRun(t, w, &shown, "profile", "show", "broken"); code != 2 || !strings.Contains(errOut, `"nowhere"`) || len(shown.Profiles) != 1 {
		t.Errorf("show of a broken profile as json: exit %d, err %q, profiles %+v", code, errOut, shown.Profiles)
	}
}

func TestProfileShow(t *testing.T) {
	w := newWorld(t, "synced")
	want := "profile  workbench\nactive   yes\nincludes desktop\npackages aerospace\n\nleads to\n" +
		"  aerospace  workbench\n  starship   desktop\n  ghostty    desktop\n  bash       base\n  git        base\n  ssh        base\n  nvim       base\n"
	if code, out, errOut := runIn(t, w, "", "profile", "show", "workbench"); code != 0 || out != want || errOut != "" {
		t.Errorf("exit %d, err %q:\n%s", code, errOut, out)
	}

	var got profileShowOut
	if code, _, _ := jsonRun(t, w, &got, "profile", "show", "workbench"); code != 0 || len(got.Profiles) != 1 {
		t.Fatalf("exit %d, %+v", code, got.Profiles)
	}
	p := got.Profiles[0]
	if !p.Active || len(p.LeadsTo) != 7 || p.LeadsTo[1] != (jsonLeads{Package: "starship", From: "desktop"}) || p.LeadsTo[3].From != "base" {
		t.Errorf("workbench is %+v", p)
	}

	code, out, errOut := runIn(t, w, "", "profile", "show", "nope")
	want2 := `andre: no such profile: "nope" (the repo has: base, desktop, workbench, notebook, server)` + "\n"
	if code != 2 || out != "" || errOut != want2 {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
}

// TestProfileNew: a new profile with its includes and packages; a dry run changes nothing; a name that
// is taken, a package or include that is not there, and an empty name are refused.
func TestProfileNew(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	code, out, _ := runIn(t, w, "", "profile", "new", "x", "--include", "base", "--package", "btop", "--dry-run")
	if code != 0 || !strings.Contains(out, "andre.yml: new profile x\n") || !strings.Contains(out, "andre.yml: profile x also includes base\n") ||
		!strings.Contains(out, "andre.yml: profile x also has btop\n") || listing(t, w.Dir) != before {
		t.Fatalf("dry run: exit %d, changed %v:\n%s", code, listing(t, w.Dir) != before, out)
	}

	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"profile", "new", "base", "--yes"}, `andre: profile "base" exists: choose another name` + "\n"},
		{[]string{"profile", "new", "y", "--package", "nope", "--yes"}, `andre: no package "nope" in `},
		{[]string{"profile", "new", "y", "--include", "nope", "--yes"}, `andre: profile "y" includes "nope": `},
		{[]string{"profile", "new", "y", "--include", "a,,b", "--yes"}, `andre profile new: invalid value "a,,b" for flag -include: a name is empty; see andre help` + "\n"},
	} {
		code, out, errOut := runIn(t, w, "", c.args...)
		if code != 2 || out != "" || !strings.HasPrefix(errOut, c.err) || listing(t, w.Dir) != before {
			t.Errorf("%q: exit %d, out %q, err %q", c.args, code, out, errOut)
		}
	}

	if code, _, errOut := runIn(t, w, "", "profile", "new", "x", "--plan", "0123456789abcdef"); code != 2 ||
		!strings.Contains(errOut, "the plan is no longer 0123456789abcdef") || listing(t, w.Dir) != before {
		t.Errorf("a stale plan: exit %d, err %q", code, errOut)
	}
	if code, _, errOut := runIn(t, w, "", "profile", "new", "x", "--include", "base", "--package", "btop", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("apply: exit %d, err %q", code, errOut)
	}
	var got profileShowOut
	if code, _, _ := jsonRun(t, w, &got, "profile", "show", "x"); code != 0 || len(got.Profiles) != 1 || !slices.Equal(got.Profiles[0].Includes, []string{"base"}) ||
		!slices.Equal(got.Profiles[0].Packages, []string{"btop"}) {
		t.Errorf("x is %+v", got.Profiles)
	}
}

// TestProfileEdit: the packages keep their order, and the new ones go to the end; adding what is there
// is no error; removing what is not there is an error that names it.
func TestProfileEdit(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)

	code, out, _ := runIn(t, w, "", "profile", "edit", "server", "--add-package", "bash,starship-lite", "--remove-package", "tmux", "--dry-run")
	if code != 0 || !strings.Contains(out, "andre.yml: profile server also has bash\n") || !strings.Contains(out, "andre.yml: profile server no longer has tmux\n") ||
		strings.Contains(out, "also has starship-lite") || listing(t, w.Dir) != before {
		t.Fatalf("dry run: exit %d, changed %v:\n%s", code, listing(t, w.Dir) != before, out)
	}

	if code, out, errOut := runIn(t, w, "", "profile", "edit", "server", "--remove-package", "vim", "--yes"); code != 2 || out != "" ||
		errOut != `andre: profile server has no package "vim" to remove`+"\n" || listing(t, w.Dir) != before {
		t.Errorf("remove of a name that is not there: exit %d, out %q, err %q", code, out, errOut)
	}
	if code, _, errOut := runIn(t, w, "", "profile", "edit", "server", "--add-include", "nope", "--yes"); code != 2 || !strings.HasPrefix(errOut, `andre: profile "server" includes "nope": `) || listing(t, w.Dir) != before {
		t.Errorf("include that is not there: exit %d, err %q", code, errOut)
	}

	if code, _, errOut := runIn(t, w, "", "profile", "edit", "server", "--add-package", "bash,starship-lite", "--remove-package", "tmux", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("apply: exit %d, err %q", code, errOut)
	}
	var got profileShowOut
	if code, _, _ := jsonRun(t, w, &got, "profile", "show", "server"); code != 0 || !slices.Equal(got.Profiles[0].Packages, []string{"starship-lite", "bash"}) {
		t.Errorf("server has %+v", got.Profiles)
	}

	if code, _, errOut := runIn(t, w, "", "profile", "edit", "server", "--remove-include", "base", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("remove include: exit %d, err %q", code, errOut)
	}
	if _, out, _ := runIn(t, w, "", "profile", "show", "server"); !strings.Contains(out, "leads to\n  starship-lite  server\n  bash           server\n") {
		t.Errorf("server leads to:\n%s", out)
	}

	if code, _, errOut := runIn(t, w, "", "profile", "edit", "server", "--name", "srv", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("rename by edit: exit %d, err %q", code, errOut)
	}
	if code, _, _ := runIn(t, w, "", "profile", "show", "server"); code != 2 {
		t.Errorf("the old name still shows: exit %d", code)
	}
	if code, _, _ := runIn(t, w, "", "profile", "show", "srv"); code != 0 {
		t.Errorf("the new name does not show: exit %d", code)
	}
}

// TestProfileEditNextStep: a change of the active profile that leaves the machine out of sync says, as
// its last line, to stow. A profile that is not active says nothing, and --json never says it.
func TestProfileEditNextStep(t *testing.T) {
	w := newWorld(t, "synced")
	code, out, errOut := runIn(t, w, "", "profile", "edit", "workbench", "--add-package", "tmux", "--yes")
	if code != 0 || errOut != "" || lastLine(out) != "Next: andre stow, to bring this machine in line with its profile." {
		t.Errorf("active profile: exit %d, err %q, last line %q", code, errOut, lastLine(out))
	}

	w = newWorld(t, "synced")
	code, out, _ = runIn(t, w, "", "profile", "edit", "server", "--add-package", "bash", "--yes")
	if code != 0 || strings.Contains(out, "Next:") {
		t.Errorf("profile that is not active: exit %d, out %q", code, out)
	}

	w = newWorld(t, "synced")
	code, out, _ = runIn(t, w, "", "profile", "edit", "workbench", "--add-package", "tmux", "--yes", "--json")
	if code != 0 || strings.Contains(out, "Next:") {
		t.Errorf("--json: exit %d, out %q", code, out)
	}
}

// TestProfileEditJSON: an applied edit is one object that says it was applied, with the plan it applied.
func TestProfileEditJSON(t *testing.T) {
	w := newWorld(t, "synced")
	var got changeOut
	if code, _, _ := jsonRun(t, w, &got, "profile", "edit", "server", "--add-package", "bash", "--yes"); code != 0 || !got.Applied ||
		got.Title != "Save profile server" || len(got.Repo) != 1 || got.Done != 0 {
		t.Errorf("exit %d, object %+v", code, got)
	}
}

func TestProfileEditUsage(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	var got changeOut
	if code, _, _ := jsonRun(t, w, &got, "profile", "edit", "server", "--dry-run"); code != 2 || got.Error == "" || listing(t, w.Dir) != before {
		t.Errorf("no edit: exit %d, object %+v", code, got)
	}
}

// TestProfileRename: renaming the active profile renames it in config.yml too, so the machine stays on it.
func TestProfileRename(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	code, out, _ := runIn(t, w, "", "profile", "rename", "workbench", "mac", "--dry-run")
	if code != 0 || !strings.Contains(out, "andre.yml: profile workbench is now called mac\n") || listing(t, w.Dir) != before {
		t.Fatalf("dry run: exit %d:\n%s", code, out)
	}
	if code, out, errOut := runIn(t, w, "", "profile", "rename", "base", "desktop", "--yes"); code != 2 || out != "" ||
		errOut != `andre: profile "desktop" exists: choose another name`+"\n" || listing(t, w.Dir) != before {
		t.Errorf("a name that is taken: exit %d, out %q, err %q", code, out, errOut)
	}

	if code, _, errOut := runIn(t, w, "", "profile", "rename", "workbench", "mac", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("apply: exit %d, err %q", code, errOut)
	}
	var st statusOut
	if code, _, _ := jsonRun(t, w, &st, "status"); code != 0 || st.Profile != "mac" || !st.InSync {
		t.Errorf("status after the rename: exit %d, profile %q, in sync %v", code, st.Profile, st.InSync)
	}
}

// TestProfileDelete: the active profile is refused; another one goes, after a dry run that changes nothing.
func TestProfileDelete(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	if code, out, errOut := runIn(t, w, "", "profile", "delete", "workbench", "--yes"); code != 2 || out != "" ||
		errOut != "andre: profile workbench is active on this machine: use another profile or unstow it first\n" || listing(t, w.Dir) != before {
		t.Errorf("active: exit %d, out %q, err %q", code, out, errOut)
	}
	code, out, _ := runIn(t, w, "", "profile", "delete", "server", "--dry-run")
	if code != 0 || !strings.Contains(out, "andre.yml: profile server is deleted") || listing(t, w.Dir) != before {
		t.Fatalf("dry run: exit %d:\n%s", code, out)
	}
	if code, _, errOut := runIn(t, w, "", "profile", "delete", "server", "--yes"); code != 0 || errOut != "" {
		t.Fatalf("apply: exit %d, err %q", code, errOut)
	}
	if code, _, _ := runIn(t, w, "", "profile", "show", "server"); code != 2 {
		t.Errorf("the deleted profile still shows: exit %d", code)
	}
}

func TestListFlag(t *testing.T) {
	var l listFlag
	if err := l.Set("a,b"); err != nil {
		t.Fatal(err)
	}
	if err := l.Set("c"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l, []string{"a", "b", "c"}) || l.String() != "a,b,c" {
		t.Errorf("the list is %q", []string(l))
	}
	for _, bad := range []string{"", "a,,b", ",a"} {
		var x listFlag
		if x.Set(bad) == nil {
			t.Errorf("%q is accepted", bad)
		}
	}
	var none *listFlag
	if none.String() != "" {
		t.Error("a nil list is not empty")
	}
}

func TestEditList(t *testing.T) {
	for _, c := range []struct {
		name          string
		list, add, rm []string
		want          []string
		err           string
	}{
		{"add at the end, the rest keeps its order", []string{"x", "y", "z"}, []string{"w", "x"}, []string{"y"}, []string{"x", "z", "w"}, ""},
		{"adding twice is no error", []string{"x"}, []string{"w", "w"}, nil, []string{"x", "w"}, ""},
		{"removing what is not there", []string{"x"}, nil, []string{"q"}, nil, `profile p has no package "q" to remove`},
	} {
		got, err := editList("p", "package", c.list, c.add, c.rm)
		if c.err != "" {
			if err == nil || err.Error() != c.err {
				t.Errorf("%s: err %v, want %q", c.name, err, c.err)
			}
			continue
		}
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

// TestProfileShowOfABrokenProfile: what the profile has is shown before the error, also in the list.
func TestProfileShowOfABrokenProfile(t *testing.T) {
	w := newWorld(t, "clash")
	code, out, errOut := runIn(t, w, "", "profile", "show", "desktop")
	if code != 2 || errOut == "" || !strings.Contains(out, "\nleads to\n") || !strings.Contains(out, "  starship-lite  desktop\n") {
		t.Errorf("a clash: exit %d, err %q, out:\n%s", code, errOut, out)
	}
	if code, out, _ := runIn(t, w, "", "profile", "list"); code != 0 || !strings.Contains(out, "starship.toml") {
		t.Errorf("the clash in the list: exit %d, out:\n%s", code, out)
	}
	if err := os.RemoveAll(filepath.Join(w.Repo(world.Workbench), "starship")); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runIn(t, w, "", "profile", "show", "desktop"); code != 0 || !strings.Contains(out, "missing from the repo") {
		t.Errorf("a missing package: exit %d, out:\n%s", code, out)
	}
}

func TestProfileEditTheSameNameTwoWays(t *testing.T) {
	w := newWorld(t, "synced")
	before := listing(t, w.Dir)
	code, _, errOut := runIn(t, w, "", "profile", "edit", "server", "--add-package", "tmux", "--remove-package", "tmux", "--yes")
	if code != 2 || errOut != "andre: \"tmux\" is in both --add-package and --remove-package\n" || listing(t, w.Dir) != before {
		t.Errorf("exit %d, err %q", code, errOut)
	}
}
