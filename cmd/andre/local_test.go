package main

import (
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestLocalRefusalsChangeNothing: each refusal says why, exits 2 and leaves the world as it was.
func TestLocalRefusalsChangeNothing(t *testing.T) {
	for _, c := range []struct {
		name, scenario string
		args           []string
		want           string
	}{
		{name: "no package", scenario: "synced", args: []string{"local"}, want: "usage: andre local <package>"},
		{name: "two packages", scenario: "synced", args: []string{"local", "git", "ssh", "--name", "tower"}, want: "usage: andre local <package>"},
		{name: "a name that is no package name", scenario: "synced", args: []string{"local", "git", "--name", "bad name"}, want: "bad name"},
		{name: "a package that is no program", scenario: "synced", args: []string{"local", "btop", "--name", "tower"}, want: "btop has none of the shared files andre local knows"},
		{name: "a plan that is no longer", scenario: "synced", args: []string{"local", "git", "--name", "tower", "--plan", "0123456789abcdef"}, want: "the plan is no longer 0123456789abcdef"},
		{name: "no terminal and no yes", scenario: "synced", args: []string{"local", "git", "--name", "tower"}, want: "there is no terminal to ask on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.scenario)
			workbenchEnv(t, w)
			before := listing(t, w.Dir)
			code, out, errOut := runIn(t, w, "", c.args...)
			if code != 2 || !strings.Contains(out+errOut, c.want) {
				t.Errorf("exit %d, and %q in\nout: %s\nerr: %s", code, c.want, out, errOut)
			}
			if after := listing(t, w.Dir); withoutState(after) != withoutState(before) {
				t.Errorf("the world changed: %q", listingDiff(before, after))
			}
		})
	}
}

// TestLocalAppliesAndSaysWhatIsNext: the change is applied with --yes, and the text names the file to fill
// in. --json names it in file, and says nothing in text.
func TestLocalAppliesAndSaysWhatIsNext(t *testing.T) {
	w := newWorld(t, "synced")
	workbenchEnv(t, w)
	code, out, errOut := runIn(t, w, "", "local", "git", "--name", "tower", "--yes")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, err %q, out %s", code, errOut, out)
	}
	want := "Now put what only this machine needs in ~/dotfiles/git-tower/.gitconfig.local."
	if !strings.Contains(out, want) {
		t.Errorf("the output has no %q:\n%s", want, out)
	}
	if file := filepath.Join(w.Repo(world.Workbench), "git-tower", ".gitconfig.local"); !strings.Contains(readFileText(t, file), "Settings of this machine only") {
		t.Errorf("the file %s holds %q", file, readFileText(t, file))
	}
	code, out, _ = runIn(t, w, "", "local", "bash", "--name", "tower", "--yes", "--json")
	if code != 0 || strings.Contains(out, "Now put") || !strings.Contains(out, `"file": "`+filepath.Join(w.Repo(world.Workbench), "bash-tower", ".bashrc.local")+`"`) {
		t.Errorf("exit %d, the json is %s", code, out)
	}
}

// TestLocalMachineName: without --name the name is the short host name in lower case.
func TestLocalMachineName(t *testing.T) {
	if h := shortHost(); h != strings.ToLower(h) || strings.Contains(h, ".") {
		t.Errorf("the short host name is %q", h)
	}
}
