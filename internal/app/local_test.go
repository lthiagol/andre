package app

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/link"
	"andre/internal/machine"
)

// localActions are the local changes of the action table: each program of the demo world, a shared
// file with its own line ends, and a shared file that has the include already.
var localActions = []action{
	{name: "local git on tower",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.PlanLocal(s, "git", "tower") },
		steps: []string{"link git-tower .gitconfig.local"},
		diff: []string{"+ .gitconfig.local -> dotfiles/git-tower/.gitconfig.local", "~ dotfiles/andre.yml",
			"+ dotfiles/git-tower", "+ dotfiles/git-tower/.gitconfig.local", "~ dotfiles/git/.gitconfig"},
		extras: []string{"btop"}, yml: "packages: [aerospace, git-tower] }"},
	{name: "local ssh on tower",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.PlanLocal(s, "ssh", "tower") },
		steps: []string{"link ssh-tower .ssh/config.local"},
		diff: []string{"+ .ssh/config.local -> ../dotfiles/ssh-tower/.ssh/config.local", "~ dotfiles/andre.yml",
			"+ dotfiles/ssh-tower", "+ dotfiles/ssh-tower/.ssh", "+ dotfiles/ssh-tower/.ssh/config.local", "~ dotfiles/ssh/.ssh/config"},
		extras: []string{"btop"}, yml: "packages: [aerospace, ssh-tower] }"},
	{name: "local bash on tower",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.PlanLocal(s, "bash", "tower") },
		steps: []string{"link bash-tower .bashrc.local"},
		diff: []string{"+ .bashrc.local -> dotfiles/bash-tower/.bashrc.local", "~ dotfiles/andre.yml",
			"+ dotfiles/bash-tower", "+ dotfiles/bash-tower/.bashrc.local", "~ dotfiles/bash/.bashrc"},
		extras: []string{"btop"}, yml: "packages: [aerospace, bash-tower] }"},
	{name: "local ghostty on tower",
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.PlanLocal(s, "ghostty", "tower") },
		steps: []string{"link ghostty-tower .config/ghostty/local"},
		diff: []string{"+ .config/ghostty/local -> ../../dotfiles/ghostty-tower/.config/ghostty/local", "~ dotfiles/andre.yml",
			"+ dotfiles/ghostty-tower", "+ dotfiles/ghostty-tower/.config", "+ dotfiles/ghostty-tower/.config/ghostty",
			"+ dotfiles/ghostty-tower/.config/ghostty/local", "~ dotfiles/ghostty/.config/ghostty/config"},
		extras: []string{"btop"}, yml: "packages: [aerospace, ghostty-tower] }"},
	{name: "local git on tower, the shared file with CRLF and no newline at the end",
		prepare: func(t *testing.T, w world.World, a App) {
			write(t, filepath.Join(w.Repo(world.Workbench), "git", ".gitconfig"), "[user]\r\n\tname = Demo User")
		},
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.PlanLocal(s, "git", "tower") },
		steps: []string{"link git-tower .gitconfig.local"},
		diff: []string{"+ .gitconfig.local -> dotfiles/git-tower/.gitconfig.local", "~ dotfiles/andre.yml",
			"+ dotfiles/git-tower", "+ dotfiles/git-tower/.gitconfig.local", "~ dotfiles/git/.gitconfig"},
		extras: []string{"btop"}, yml: "packages: [aerospace, git-tower] }"},
	{name: "local git on tower, with the include there already",
		prepare: func(t *testing.T, w world.World, a App) {
			write(t, filepath.Join(w.Repo(world.Workbench), "git", ".gitconfig"), "[include]\n\tpath = ~/.gitconfig.local\n[user]\n\tname = Demo User\n")
		},
		plan:  func(a App, s *Snapshot) (*Change, error) { return a.PlanLocal(s, "git", "tower") },
		steps: []string{"link git-tower .gitconfig.local"},
		diff: []string{"+ .gitconfig.local -> dotfiles/git-tower/.gitconfig.local", "~ dotfiles/andre.yml",
			"+ dotfiles/git-tower", "+ dotfiles/git-tower/.gitconfig.local"},
		extras: []string{"btop"}, yml: "packages: [aerospace, git-tower] }"},
}

// TestLocalJoin pins the bytes that the include makes: the line ends of the file, a file without a
// newline at the end, an empty file, and the include first for ssh.
func TestLocalJoin(t *testing.T) {
	git, ssh, bash := localPrograms[0], localPrograms[1], localPrograms[2]
	for _, c := range []struct {
		prog     localProgram
		in, want string
	}{
		{git, "", "[include]\n\tpath = ~/.gitconfig.local\n"},
		{git, "[user]\n\tname = x\n", "[user]\n\tname = x\n[include]\n\tpath = ~/.gitconfig.local\n"},
		{git, "[user]\n\tname = x", "[user]\n\tname = x\n[include]\n\tpath = ~/.gitconfig.local\n"},
		{git, "[user]\r\n\tname = x\r\n", "[user]\r\n\tname = x\r\n[include]\r\n\tpath = ~/.gitconfig.local\r\n"},
		{git, "[alias]\n\tl = log \\", "[alias]\n\tl = log \\\n\n[include]\n\tpath = ~/.gitconfig.local\n"},
		{bash, "export A=1\r\nexport B=2\r\n", "export A=1\r\nexport B=2\r\nif [ -f ~/.bashrc.local ]; then . ~/.bashrc.local; fi\n"},
		{git, "a\r\nb\n", "a\r\nb\n[include]\n\tpath = ~/.gitconfig.local\n"},
		{ssh, "", "Include ~/.ssh/config.local\n"},
		{ssh, "Host demo\n\tUser demo\n", "Include ~/.ssh/config.local\nHost demo\n\tUser demo\n"},
		{ssh, "Host demo\r\n", "Include ~/.ssh/config.local\r\nHost demo\r\n"},
	} {
		if got := string(c.prog.join([]byte(c.in))); got != c.want {
			t.Errorf("%s: join(%q) = %q, want %q", c.prog.name, c.in, got, c.want)
		}
	}
}

// TestLocalProgramsHaveTheirInclude: each program's include names its second file, which is the
// file that the package gets, and a second include is never added.
func TestLocalProgramsHaveTheirInclude(t *testing.T) {
	for _, p := range localPrograms {
		for _, text := range []string{"", "# x\n", "# x\r\n"} {
			if joined := string(p.join([]byte(text))); seesInclude(t, p, text) || !seesInclude(t, p, joined) {
				t.Errorf("%s: the include in %q is not seen", p.name, joined)
			}
		}
		if !strings.HasPrefix(p.note, "# ") {
			t.Errorf("%s: the note %q is not a comment", p.name, p.note)
		}
	}
}

// TestLocalIDs: the plan has the same id as long as nothing changes, and another id when the shared
// file or the machine's name changes.
func TestLocalIDs(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	id := func(machine string) string {
		c, err := a.PlanLocal(load(t, a), "git", machine)
		if err != nil {
			t.Fatal(err)
		}
		return c.ID()
	}
	first := id("tower")
	if first == "" || first != id("tower") {
		t.Fatalf("the id is %q, and then %q", first, id("tower"))
	}
	if id("server") == first {
		t.Errorf("another machine name has the same id")
	}
	write(t, filepath.Join(w.Repo(world.Workbench), "git", ".gitconfig"), "[user]\n\tname = Other\n")
	if id("tower") == first {
		t.Errorf("an edit of the shared file keeps the id")
	}
}

// TestLocalRefusals: each refusal says why and changes nothing.
func TestLocalRefusals(t *testing.T) {
	for _, c := range []struct {
		name    string
		prepare func(t *testing.T, w world.World, a App)
		pkg     string
		machine string
		want    string
	}{
		{name: "no active profile", pkg: "git", machine: "tower", want: "this machine has no active profile: andre use <profile> first",
			prepare: func(t *testing.T, w world.World, a App) {
				setConfig(t, a, func(c *machine.Config) { c.Profile = "" })
			}},
		{name: "a package that is no program", pkg: "btop", machine: "tower", want: "btop has none of the shared files andre local knows"},
		{name: "a package with two shared files", pkg: "git", machine: "tower", want: "git has .gitconfig and .config/git/config: andre local needs one shared file",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(w.Repo(world.Workbench), "git", ".config", "git", "config"), "[x]\n")
			}},
		{name: "a shared file that is not linked here", pkg: "git", machine: "tower", want: ".gitconfig is not linked here: run andre stow git first",
			prepare: func(t *testing.T, w world.World, a App) { remove(t, filepath.Join(a.Paths.Home, ".gitconfig")) }},
		{name: "a shared file that is a link in the repo", pkg: "git", machine: "tower", want: "is a link in the repo",
			prepare: func(t *testing.T, w world.World, a App) {
				path := filepath.Join(w.Repo(world.Workbench), "git", ".gitconfig")
				other := filepath.Join(w.Dir, "other")
				write(t, other, "[user]\n")
				remove(t, path)
				if err := os.Symlink(other, path); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "no machine name", pkg: "git", machine: "", want: "the machine needs a name: give one with --name"},
		{name: "a name with a slash", pkg: "git", machine: "k/rang", want: "k/rang"},
		{name: "the package is there already, with files of its own", pkg: "git", machine: "tower", want: "git-tower exists: edit its file: ",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(w.Repo(world.Workbench), "git-tower", "notes"), "mine\n")
			}},
		{name: "another profile lists the package", pkg: "git", machine: "tower", want: "git-tower exists: edit its file: ",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(w.Repo(world.Workbench), "git-tower", ".gitconfig.local"), localPrograms[0].note+"\n")
				inYML(t, w, "packages: [aerospace]", "packages: [aerospace] }\n  other: { packages: [git-tower]")
			}},
		{name: "a profile that includes this one has such a file", pkg: "git", machine: "tower", want: "profile top has git-top, which has a .gitconfig.local too",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(w.Repo(world.Workbench), "git-top", ".gitconfig.local"), "[x]\n")
				inYML(t, w, "packages: [aerospace]", "packages: [aerospace] }\n  mid: { includes: [workbench] }\n  top: { includes: [mid], packages: [git-top]")
			}},
		{name: "git cannot read the shared file", pkg: "git", machine: "tower", want: "bad config line 1",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(w.Repo(world.Workbench), "git", ".gitconfig"), "[x\n")
			}},
		{name: "git ignores the file", pkg: "git", machine: "tower", want: "so no sync would send it",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(w.Repo(world.Workbench), ".gitignore"), "*.local\n")
			}},
		{name: "andre ignores the file", pkg: "git", machine: "tower", want: "andre ignores .gitconfig.local in git-tower",
			prepare: func(t *testing.T, w world.World, a App) {
				yml := filepath.Join(w.Repo(world.Workbench), "andre.yml")
				write(t, yml, regexp.MustCompile(`(?m)^ignore:.*$`).ReplaceAllString(content(t, yml), `ignore: ["*.local"]`))
			}},
		{name: "a file of this machine in the home", pkg: "git", machine: "tower", want: ".gitconfig.local is a file here already: import it with andre import ~/.gitconfig.local --to git-tower",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(a.Paths.Home, ".gitconfig.local"), "[x]\n")
			}},
		{name: "a link in the home where the file goes", pkg: "git", machine: "tower", want: ".gitconfig.local is a link here already",
			prepare: func(t *testing.T, w world.World, a App) {
				if err := os.Symlink("/nowhere", filepath.Join(a.Paths.Home, ".gitconfig.local")); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "a package of the profile has the file", pkg: "git", machine: "tower", want: ".gitconfig.local is in nvim already",
			prepare: func(t *testing.T, w world.World, a App) {
				write(t, filepath.Join(w.Repo(world.Workbench), "nvim", ".gitconfig.local"), "[x]\n")
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			if c.prepare != nil {
				c.prepare(t, w, a)
			}
			before := snap(t, a)
			_, err := a.PlanLocal(load(t, a), c.pkg, c.machine)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
			sameTree(t, "the refusal changed the world", before, snap(t, a))
		})
	}
}

// TestLocalUndo: the undo takes the links, the package and the profile entry back, and the shared file
// as it was, byte for byte.
func TestLocalUndo(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	before := snap(t, a)
	c, err := a.PlanLocal(load(t, a), "git", "tower")
	apply(t, a, c, err)
	id := newest(t, a).ID
	if got := newest(t, a).Summary(); got != "created" {
		t.Errorf("the log says %q", got)
	}
	u, err := a.Undo(load(t, a), id)
	apply(t, a, u, err)
	sameSettings(t, "after the undo", before, snap(t, a))
	if _, err := os.Stat(filepath.Join(w.Repo(world.Workbench), "git-tower")); !os.IsNotExist(err) {
		t.Errorf("the package is still in the repo: %v", err)
	}
}

// TestLocalUndoKeepsAnEditedSharedFile: the include stays when the shared file was edited since, and
// the undo says so.
func TestLocalUndoKeepsAnEditedSharedFile(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.PlanLocal(load(t, a), "git", "tower")
	apply(t, a, c, err)
	id := newest(t, a).ID
	shared := filepath.Join(w.Repo(world.Workbench), "git", ".gitconfig")
	edited := mustRead(t, shared) + "# edited\n"
	write(t, shared, edited)
	u, err := a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(u.Notes, func(n string) bool { return strings.Contains(n, "its include stays") }) {
		t.Errorf("the notes are %q", u.Notes)
	}
	apply(t, a, u, nil)
	if got := mustRead(t, shared); got != edited {
		t.Errorf("the shared file is %q, want the edited one", got)
	}
}

// TestLocalUndoRefusedAfterALaterChange: a later change that touches the profile is undone first.
func TestLocalUndoRefusedAfterALaterChange(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.PlanLocal(load(t, a), "git", "tower")
	apply(t, a, c, err)
	first := newest(t, a).ID
	c, err = a.PlanLocal(load(t, a), "ssh", "tower")
	apply(t, a, c, err)
	if _, err := a.Undo(load(t, a), first); !errors.Is(err, ErrNoUndo) || !strings.Contains(err.Error(), "came after it: undo that first") {
		t.Fatalf("err %v", err)
	}
}

// TestLocalWithTheRealPrograms: where the program is installed, it reads its files the way andre
// says: the second file's value wins, and nothing is said when the second file is missing.
func TestLocalWithTheRealPrograms(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	env := w.Env(world.Workbench, "")
	home := a.Paths.Home
	run := func(name string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir, cmd.Env = home, env
		out, err := cmd.Output()
		if err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out)), cmd.ProcessState.ExitCode()
	}
	for _, pkg := range []string{"git", "ssh", "bash", "ghostty"} {
		c, err := a.PlanLocal(load(t, a), pkg, "tower")
		apply(t, a, c, err)
		write(t, c.LocalFile, "# only here\n"+map[string]string{"git": "[user]\n\tname = Tower\n", "ssh": "User tower\n", "bash": "export FROM_LOCAL=yes\n", "ghostty": "font-size = 9\n"}[pkg])
	}
	if _, err := exec.LookPath("git"); err == nil {
		if got, code := run("git", "config", "--get", "user.name"); got != "Tower" || code != 0 {
			t.Errorf("git: user.name is %q, exit %d", got, code)
		}
	}
	if _, err := exec.LookPath("ssh"); err == nil {
		if got, _ := run("ssh", "-G", "-F", filepath.Join(home, ".ssh", "config"), "demo"); !strings.Contains(got, "\nuser tower\n") {
			t.Errorf("ssh: no user tower in\n%s", got)
		}
	}
	if _, err := exec.LookPath("bash"); err == nil {
		if got, code := run("bash", "-c", ". ~/.bashrc; echo $FROM_LOCAL; exit $?"); got != "yes" || code != 0 {
			t.Errorf("bash: %q, exit %d", got, code)
		}
		remove(t, filepath.Join(w.Repo(world.Workbench), "bash-tower", ".bashrc.local"))
		if _, code := run("bash", "-c", ". ~/.bashrc; exit $?"); code != 0 {
			t.Errorf("bash without the second file: exit %d", code)
		}
	}
}

// TestLocalIsInSyncAfter: the machine is in sync after the change, and a second run for the same
// program is refused.
func TestLocalIsInSyncAfter(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.PlanLocal(load(t, a), "git", "tower")
	apply(t, a, c, err)
	s := load(t, a)
	if !s.InSync {
		t.Errorf("not in sync: %q", problems(a, s))
	}
	if _, err := a.PlanLocal(s, "git", "tower"); err == nil || !strings.Contains(err.Error(), "exists: edit its file") {
		t.Errorf("the second run: %v", err)
	}
}

// inYML changes one text of andre.yml.
func inYML(t *testing.T, w world.World, old, now string) {
	t.Helper()
	path := filepath.Join(w.Repo(world.Workbench), "andre.yml")
	text := content(t, path)
	if strings.Count(text, old) != 1 {
		t.Fatalf("andre.yml has %q not once:\n%s", old, text)
	}
	write(t, path, strings.Replace(text, old, now, 1))
}

// seesInclude asks for a shared file with this text.
func seesInclude(t *testing.T, p localProgram, text string) bool {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shared")
	write(t, path, text)
	got, err := App{}.includes(p, path, p.shared[0], []byte(text))
	if err != nil {
		t.Fatalf("%s: %q: %v", p.name, text, err)
	}
	return got
}

// TestLocalSeesTheInclude: a mention that is not read for every use is not the include.
func TestLocalSeesTheInclude(t *testing.T) {
	for _, c := range []struct {
		program, text string
		want          bool
	}{
		{"git", "[include]\n\tpath = ~/.gitconfig.local\n", true},
		{"git", "[Include]\r\npath=\"~/.gitconfig.local\"\r\n", true},
		{"git", "# old: path = ~/.gitconfig.local\n", false},
		{"git", "[include]\n\t; path = ~/.gitconfig.local\n", false},
		{"git", "[includeIf \"gitdir:~/work/\"]\n\tpath = ~/.gitconfig.local\n", false},
		{"git", "[include]\n\tpath = ~/.gitconfig.local.old\n", false},
		{"git", "[include] path = ~/.gitconfig.local\n", true},
		{"git", "[include] # x\n\tPath = .gitconfig.local # this machine\n", true},
		{"git", "[include]\n\tpath = $HOME/.gitconfig.local\n", false},
		{"ssh", "Include ~/.ssh/config.local\nHost work\n", true},
		{"ssh", "Include=~/.ssh/config.local\n", true},
		{"ssh", "Include other # config.local\n", false},
		{"ssh", "include other config.local\n", true},
		{"ssh", "Host work\n  Include ~/.ssh/config.local\n", false},
		{"ssh", "Match all\nInclude ~/.ssh/config.local\n", false},
		{"bash", "[ -f ~/.bashrc.local ] && . ~/.bashrc.local\n", true},
		{"bash", "source \"$HOME/.bashrc.local\"\n", true},
		{"bash", "alias e=\"vi ~/.bashrc.local\"\n", false},
		{"bash", "# . ~/.bashrc.local\n", false},
		{"bash", ". ~/.bashrc.local # this machine\n", true},
		{"bash", "if [ -f ~/.bashrc.local ]; then . ~/.bashrc.local; fi\n", true},
		{"bash", "export A=1 # was: . ~/.bashrc.local\n", false},
		{"bash", "rl() { . ~/.bashrc.local; }\n", false},
		{"bash", "rl() {\n\t. ~/.bashrc.local\n}\n", false},
		{"bash", ". \"~/.bashrc.local\"\n", false},
		{"bash", ". ~/.bashrc.local\r\n", false},
		{"tmux", "source-file -q ~/.tmux.conf.local\n", true},
		{"tmux", "bind r source-file ~/.tmux.conf.local\n", false},
		{"ghostty", "config-file = ?local\n", true},
		{"ghostty", "config-file = ?local-theme\n", false},
	} {
		i := slices.IndexFunc(localPrograms, func(p localProgram) bool { return p.name == c.program })
		if got := seesInclude(t, localPrograms[i], c.text); got != c.want {
			t.Errorf("%s: %q: %v, want %v", c.program, c.text, got, c.want)
		}
	}
}

// TestLocalGoesOnAfterAKill: a package that a killed run left without its folders, or with half a
// temporary file, does not block the next run.
func TestLocalGoesOnAfterAKill(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	dir := filepath.Join(w.Repo(world.Workbench), "ssh-tower")
	folder(t, dir)
	write(t, filepath.Join(dir, ".andre-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp"), "# Set")
	left := filepath.Join(w.Repo(world.Workbench), "ssh/.ssh/.andre-ABCDEFGHIJKLMNOPQRSTUVWXYZ.tmp")
	write(t, left, "half")
	c, err := a.PlanLocal(load(t, a), "ssh", "tower")
	apply(t, a, c, err)
	if s := load(t, a); !s.InSync {
		t.Errorf("not in sync: %q", problems(a, s))
	}
	if all, _ := filepath.Glob(filepath.Join(dir, ".andre-*")); len(all) > 0 || exists(left) {
		t.Errorf("temporary files stay: %q", all)
	}
}

// TestLocalUndoKeepsWhatOthersNeed: another machine's package still needs the include, and a profile
// that lists the package since keeps it from going.
func TestLocalUndoKeepsWhatOthersNeed(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	c, err := a.PlanLocal(load(t, a), "git", "tower")
	apply(t, a, c, err)
	id := newest(t, a).ID
	other := filepath.Join(w.Repo(world.Workbench), "git-server")
	write(t, filepath.Join(other, ".gitconfig.local"), "[user]\n\tname = srv\n")
	u, err := a.Undo(load(t, a), id)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(u.Notes, "the include stays in git/.gitconfig: git-server needs it") {
		t.Errorf("notes %q", u.Notes)
	}
	apply(t, a, u, nil)
	if got := content(t, filepath.Join(w.Repo(world.Workbench), "git/.gitconfig")); !strings.Contains(got, "path = ~/.gitconfig.local") {
		t.Errorf("the include is gone: %q", got)
	}

	c, err = a.PlanLocal(load(t, a), "ssh", "tower")
	apply(t, a, c, err)
	inYML(t, w, "packages: [aerospace, ssh-tower]", "packages: [aerospace, ssh-tower] }\n  other: { packages: [ssh-tower]")
	if _, err := a.Undo(load(t, a), newest(t, a).ID); err == nil || !strings.Contains(err.Error(), "profile other lists ssh-tower now") {
		t.Errorf("listed elsewhere: %v", err)
	}
}

// TestLocalIncludeText pins what each program reads: only git, ssh and bash are run by the tests.
func TestLocalIncludeText(t *testing.T) {
	want := map[string]string{
		"git":     "[include]\n\tpath = ~/.gitconfig.local\n",
		"ssh":     "Include ~/.ssh/config.local\n",
		"bash":    "if [ -f ~/.bashrc.local ]; then . ~/.bashrc.local; fi\n",
		"zsh":     "if [ -f ~/.zshrc.local ]; then . ~/.zshrc.local; fi\n",
		"tmux":    "source-file -q ~/.tmux.conf.local\n",
		"ghostty": "config-file = ?local\n",
	}
	for _, p := range localPrograms {
		if p.include != want[p.name] {
			t.Errorf("%s: %q, want %q", p.name, p.include, want[p.name])
		}
	}
}

// TestLocalKeepsModes: the shared file keeps its mode, also after the undo, and ssh's second file is
// for its owner only.
func TestLocalKeepsModes(t *testing.T) {
	for _, mode := range []os.FileMode{0o600, 0o755} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		shared := filepath.Join(w.Repo(world.Workbench), "ssh/.ssh/config")
		if err := os.Chmod(shared, mode); err != nil {
			t.Fatal(err)
		}
		is := func(when, path string, want os.FileMode) {
			t.Helper()
			fi, err := os.Stat(path)
			if err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: %s is %v, %v; want %v", when, path, fi.Mode(), err, want)
			}
		}
		c, err := a.PlanLocal(load(t, a), "ssh", "tower")
		apply(t, a, c, err)
		is("after", shared, mode)
		is("after", filepath.Join(w.Repo(world.Workbench), "ssh-tower/.ssh/config.local"), 0o600)
		c, err = a.Undo(load(t, a), newest(t, a).ID)
		apply(t, a, c, err)
		is("after the undo", shared, mode)
	}
}

// TestLocalNamesEveryProfileThatGetsIt: the active one, and each that includes it, also through another.
func TestLocalNamesEveryProfileThatGetsIt(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	inYML(t, w, "packages: [aerospace]", "packages: [aerospace] }\n  mid: { includes: [workbench] }\n  top: { includes: [mid]")
	c, err := a.PlanLocal(load(t, a), "git", "tower")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"workbench", "mid", "top"} {
		if !slices.Contains(c.Notes, "every machine with profile "+name+" gets git-tower") {
			t.Errorf("%s is not named: %q", name, c.Notes)
		}
	}
}

// TestLocalRefusesAnEditInBetween: the shared file is edited after the plan, right before its turn:
// the edit stays, and the rest is put back.
func TestLocalRefusesAnEditInBetween(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	shared := filepath.Join(w.Repo(world.Workbench), "git/.gitconfig")
	c, err := a.PlanLocal(load(t, a), "git", "tower")
	if err != nil {
		t.Fatal(err)
	}
	a.hook = func(step string) error {
		if step == "the shared file" {
			write(t, shared, "[user]\n\tname = Edited\n")
		}
		return nil
	}
	if _, err := a.Apply(c, nil); !errors.Is(err, link.ErrChanged) {
		t.Errorf("got %v", err)
	}
	if got := content(t, shared); got != "[user]\n\tname = Edited\n" || exists(filepath.Join(w.Repo(world.Workbench), "git-tower")) {
		t.Errorf("the shared file has %q, or the package stayed", got)
	}
}

// TestLocalKeepsAFilledInFile: a file that the user filled in is not a stopped run's, listed or not.
func TestLocalKeepsAFilledInFile(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(w.Repo(world.Workbench), "git-tower/.gitconfig.local"), "[user]\n\tname = mine\n")
	if _, err := a.PlanLocal(load(t, a), "git", "tower"); err == nil || !strings.Contains(err.Error(), "git-tower exists: edit its file") {
		t.Errorf("got %v", err)
	}
}

var actions = slices.Concat(repoActions, localActions)
