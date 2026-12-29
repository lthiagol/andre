//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// tree lists everything under dir by path: where a link leads, "folder", or a file's content.
func tree(t *testing.T, dir string, skip ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		for _, s := range skip {
			if rel == s {
				if d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
		}
		switch {
		case d.IsDir():
			out[rel] = "folder"
		case d.Type()&fs.ModeSymlink != 0:
			to, err := os.Readlink(path)
			out[rel] = "-> " + to
			return err
		default:
			data, err := os.ReadFile(path)
			out[rel] = string(data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, got, want map[string]string) {
	t.Helper()
	for path := range want {
		if got[path] != want[path] {
			t.Errorf("%s is %q, was %q", path, got[path], want[path])
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s is new", path)
		}
	}
}

// must runs andre on workbench and checks the exit code and parts of the output.
func must(t *testing.T, w world.World, code int, parts []string, args ...string) string {
	t.Helper()
	out, got := on(t, w, world.Workbench, "andre", args...)
	if got != code {
		t.Fatalf("andre %q: exit %d, want %d\n%s", args, got, code, out)
	}
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Fatalf("andre %q does not say %q:\n%s", args, p, out)
		}
	}
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func config(t *testing.T, w world.World) string {
	return readFile(t, filepath.Join(w.Home(world.Workbench), ".config/andre/config.yml"))
}

func TestStatus(t *testing.T) {
	for _, c := range []struct {
		scenario, machine string
		code              int
		parts             []string
	}{
		{"synced", world.Workbench, 0, []string{"profile  workbench\n", "in sync", "✓ nvim       linked         3/3    base", "✓ btop", "extra", "git      main, clean"}},
		{"synced", world.Server, 0, []string{"profile  server\n", "✓ tmux"}},
		{"empty", world.Workbench, 2, []string{"not set up", "andre init"}},
		{"conflict", world.Workbench, 1, []string{"out of sync", "✗ ghostty    conflict       1/2", "◐ nvim       partly linked  2/3", "○ git        not linked     0/1",
			"ghostty  ~/.config/ghostty/config: a different file is in the way"}},
		{"links", world.Workbench, 1, []string{"◐ nvim       folded         3/3", "stale", "~/.config/btop/gone.theme"}},
		{"clash", world.Workbench, 1, []string{"clash", "starship and starship-lite both have .config/starship.toml"}},
		{"clash", world.Server, 0, nil},
		{"secret", world.Workbench, 1, []string{"~/.ssh/id_demo", "1 changed file"}},
		{"git-conflict", world.Workbench, 0, []string{"in sync", "1 changed file"}},
		{"git-conflict", world.Server, 0, []string{"in sync"}},
	} {
		t.Run(c.scenario+"/"+c.machine, func(t *testing.T) {
			w := newWorld(t, c.scenario)
			before := tree(t, w.Dir)
			out, code := on(t, w, c.machine, "andre", "status")
			if code != c.code {
				t.Errorf("exit %d, want %d", code, c.code)
			}
			for _, p := range c.parts {
				if !strings.Contains(out, p) {
					t.Errorf("does not say %q", p)
				}
			}
			if t.Failed() {
				t.Log(out)
			}
			sameTree(t, tree(t, w.Dir), before)
		})
	}
}

func TestUseAndBack(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	must(t, w, 0, []string{"3 to remove", "1 to link", "profile: workbench → server", "Done"}, "use", "server", "--yes")
	must(t, w, 0, []string{"profile  server\n"}, "status")
	if got := tree(t, home)[".config/starship.toml"]; got != "-> ../dotfiles/starship-lite/.config/starship.toml" {
		t.Errorf("starship.toml is %q", got)
	}
	must(t, w, 0, nil, "use", "--yes", "workbench")
	sameTree(t, tree(t, home, ".local"), before)
	must(t, w, 0, []string{"Nothing to do."}, "stow")
}

// TestAGonePackageIsSkipped: a profile that lists a package the repo does not have links the rest,
// and status still says so.
func TestAGonePackageIsSkipped(t *testing.T) {
	w := newWorld(t, "synced")
	repo := w.Repo(world.Server)
	settings := readFile(t, filepath.Join(repo, "andre.yml"))
	write(t, filepath.Join(repo, "andre.yml"), strings.Replace(settings, "packages: [starship-lite, tmux]", "packages: [starship-lite, tmux, nope]", 1))
	home := w.Home(world.Server)
	remove(t, filepath.Join(home, ".tmux.conf"))
	out, code := on(t, w, world.Server, "andre", "stow", "--yes")
	if code != 0 || !strings.Contains(out, "the package nope of profile server is not in the repo: skipped") {
		t.Fatalf("stow --yes: exit %d:\n%s", code, out)
	}
	if got := tree(t, home)[".tmux.conf"]; !strings.HasPrefix(got, "-> ") {
		t.Errorf(".tmux.conf is %q, want a link", got)
	}
	out, code = on(t, w, world.Server, "andre", "status")
	if code != 1 || !strings.Contains(out, "not in the repo") {
		t.Errorf("status: exit %d, want 1 and \"not in the repo\":\n%s", code, out)
	}
}

func TestConflictStopsAndChangesNothing(t *testing.T) {
	w := newWorld(t, "conflict")
	before := tree(t, w.Dir)
	must(t, w, 1, []string{"~/.config/ghostty/config  ghostty: a different file (can be: repo, mine, skip)", "TUI", "--conflicts=", "Nothing was changed."}, "stow", "--yes")
	sameTree(t, tree(t, w.Dir), before)
}

// TestKeepMineOfASecret: the repo gets a file that looks like a secret only after a yes of its own.
func TestKeepMineOfASecret(t *testing.T) {
	w := newWorld(t, "conflict")
	home := w.Home(world.Workbench)
	const live = ".config/ghostty/config"
	if err := os.WriteFile(filepath.Join(home, live), []byte("api_token = "+strings.Repeat("a1B2", 5)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := tree(t, home)
	must(t, w, 2, []string{live, "a value for a token", "nothing was changed", "--allow-secrets"}, "stow", "--yes", "--conflicts=mine")
	sameTree(t, tree(t, home), before)
	must(t, w, 0, []string{"Done"}, "stow", "--yes", "--conflicts=mine", "--allow-secrets")
	if got := tree(t, home)["dotfiles/ghostty/"+live]; got != before[live] {
		t.Errorf("the repo has %q", got)
	}
}

func TestConflictAnswers(t *testing.T) {
	const live, inRepo = ".config/ghostty/config", "dotfiles/ghostty/.config/ghostty/config"
	for _, c := range []struct {
		answer             string
		mineInRepo, linked bool
		statusAfter        int
	}{
		{answer: "repo", linked: true, statusAfter: 0},
		{answer: "mine", linked: true, mineInRepo: true, statusAfter: 0},
		{answer: "skip", statusAfter: 1},
	} {
		t.Run(c.answer, func(t *testing.T) {
			w := newWorld(t, "conflict")
			home := w.Home(world.Workbench)
			before := tree(t, home)
			must(t, w, 0, []string{"Done"}, "stow", "--yes", "--conflicts="+c.answer)
			after := tree(t, home)

			wantLive, wantRepo := before[live], before[inRepo]
			if c.linked {
				wantLive = "-> ../../dotfiles/ghostty/.config/ghostty/config"
			}
			if c.mineInRepo {
				wantRepo = before[live]
			}
			if after[live] != wantLive || after[inRepo] != wantRepo {
				t.Errorf("live is %q\nwant %q\nrepo is %q\nwant %q", after[live], wantLive, after[inRepo], wantRepo)
			}
			// Each file that was replaced is in the backup, and nothing else.
			want := map[string]string{"home/.gitconfig": before[".gitconfig"]}
			if c.linked {
				want["home/"+live] = before[live]
			}
			if c.mineInRepo {
				want["repo/ghostty/"+live] = before[inRepo]
			}
			got := map[string]string{}
			for path, text := range after {
				if rest, ok := strings.CutPrefix(path, ".local/state/andre/backup/"); ok && text != "folder" {
					_, name, _ := strings.Cut(rest, "/")
					got[name] = text
				}
			}
			sameTree(t, got, want)
			must(t, w, c.statusAfter, nil, "status")
		})
	}
}

func TestAnswerThatIsNotAllowed(t *testing.T) {
	w := newWorld(t, "conflict")
	live := filepath.Join(w.Home(world.Workbench), ".config/ghostty/config")
	// A link to somewhere else has no content to keep.
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../.inputrc", live); err != nil {
		t.Fatal(err)
	}
	before := tree(t, w.Dir)
	must(t, w, 1, []string{`"keep mine" is not possible`, "Nothing was changed."}, "stow", "--yes", "--conflicts=mine")
	sameTree(t, tree(t, w.Dir), before)
}

func TestStowAndUnstowAnExtra(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	before := tree(t, home, ".local")
	must(t, w, 0, []string{"tmux becomes an extra"}, "stow", "tmux", "--yes")
	if got := config(t, w); !strings.Contains(got, "extras: [btop, tmux]\n") {
		t.Errorf("config.yml:\n%s", got)
	}
	if got := tree(t, home)[".tmux.conf"]; got != "-> dotfiles/tmux/.tmux.conf" {
		t.Errorf(".tmux.conf is %q", got)
	}
	must(t, w, 0, nil, "status")
	must(t, w, 0, []string{"tmux is no longer an extra"}, "unstow", "tmux", "--yes")
	sameTree(t, tree(t, home, ".local"), before)

	must(t, w, 0, []string{"a real copy stays"}, "unstow", "--copy", "btop", "--yes")
	if got, want := tree(t, home)[".config/btop/btop.conf"], before["dotfiles/btop/.config/btop/btop.conf"]; got != want || got == "" {
		t.Errorf("btop.conf is %q, want a copy", got)
	}
	must(t, w, 0, nil, "status")
	must(t, w, 0, []string{"out of sync"}, "unstow", "bash", "--yes")
	must(t, w, 1, []string{"○ bash"}, "status")
}

func TestNothingChangesWithoutAYes(t *testing.T) {
	w := newWorld(t, "synced")
	before := tree(t, w.Dir)
	must(t, w, 0, []string{"3 to remove"}, "use", "server", "--dry-run")
	must(t, w, 0, nil, "stow", "--dry-run", "tmux")
	must(t, w, 0, nil, "unstow", "--copy", "--dry-run", "bash")
	must(t, w, 2, []string{"--yes"}, "use", "server") // stdin is /dev/null
	sameTree(t, tree(t, w.Dir), before)
}

func TestInitNew(t *testing.T) {
	w := newWorld(t, "empty")
	home := w.Home(world.Workbench)
	before := tree(t, home)
	must(t, w, 0, []string{"New repo in ~/dotfiles: 0 packages, 1 profile.", "Its profile base is active here."}, "init", "--remote", w.Remote())
	if got, want := config(t, w), "repo: ~/dotfiles\nprofile: base\n"; got != want {
		t.Errorf("config.yml is %q, want %q", got, want)
	}
	after := tree(t, home, "dotfiles", ".config/andre/config.yml", ".local") // .local has the lock
	sameTree(t, after, before)
	repo := w.Repo(world.Workbench)
	for _, name := range []string{"andre.yml", ".gitignore", ".git"} {
		if _, err := os.Stat(filepath.Join(repo, name)); err != nil {
			t.Error(err)
		}
	}
	if out, _ := on(t, w, world.Workbench, "git", "-C", repo, "remote", "get-url", "origin"); out != w.Remote()+"\n" {
		t.Errorf("origin is %q", out)
	}
	must(t, w, 0, []string{"profile  base\n", "in sync"}, "status")
	must(t, w, 2, []string{"already set up", "--force"}, "init")
}

// TestInitDryRun: a dry run says what init would do and changes nothing, not even the state folder;
// the real run then does what it said.
func TestInitDryRun(t *testing.T) {
	w := newWorld(t, "empty")
	before := tree(t, w.Dir)
	must(t, w, 0, []string{
		"Would make a new repo in ~/dotfiles, with: .gitignore, andre.yml.",
		"This machine would be set up in ~/.config/andre/config.yml. No links would be made.",
		"Its profile base would be active here.",
		"Nothing was changed.\n",
	}, "init", "--dry-run", "--remote", w.Remote())
	sameTree(t, tree(t, w.Dir), before)
	must(t, w, 0, []string{"New repo in ~/dotfiles: 0 packages, 1 profile.", "Its profile base is active here."}, "init", "--remote", w.Remote())
	must(t, w, 2, []string{"already set up", "--force"}, "init", "--dry-run")
}

// TestInitDryRunOfAClone: a clone is not started, and its URL is shown without the password.
func TestInitDryRunOfAClone(t *testing.T) {
	w := newWorld(t, "empty")
	before := tree(t, w.Dir)
	out := must(t, w, 0, []string{
		"Would clone https://example.com/x/y.git into ~/dotfiles. Its packages are only known after that.",
		"Whether it has the profile nope is only known after that too.",
		"Nothing was changed.\n",
	}, "init", "--dry-run", "--profile", "nope", "--clone", "https://me:pass@example.com/x/y.git")
	if strings.Contains(out, "pass") {
		t.Errorf("the password is shown:\n%s", out)
	}
	sameTree(t, tree(t, w.Dir), before)
}

func TestInitClone(t *testing.T) {
	w := newWorld(t, "empty")
	must(t, w, 0, []string{"Cloned into ~/dotfiles: 10 packages, 5 profiles.", "andre use <profile>"}, "init", "--clone", w.Remote())
	// The home has its own .bashrc, .profile and starship.toml, equal to the repo's.
	must(t, w, 0, []string{"Done"}, "use", "workbench", "--conflicts=repo", "--yes")
	must(t, w, 0, []string{"profile  workbench\n", "in sync"}, "status")
	if got := tree(t, w.Home(world.Workbench))[".bashrc"]; got != "-> dotfiles/bash/.bashrc" {
		t.Errorf(".bashrc is %q", got)
	}
}

func TestInitCloneWithAWrongProfile(t *testing.T) {
	w := newWorld(t, "empty")
	must(t, w, 2, []string{`"nope"`, "workbench", "not set up", ". To finish, run andre init ~/dotfiles\n"}, "init", "--clone", w.Remote(), "--profile", "nope")
	must(t, w, 2, []string{"not set up"}, "status")
	must(t, w, 0, []string{"Opened ~/dotfiles", "Next: andre stow\n"}, "init", "--profile", "workbench")
	if got, want := config(t, w), "repo: ~/dotfiles\nprofile: workbench\n"; got != want {
		t.Errorf("config.yml is %q, want %q", got, want)
	}
}

func TestInitOpen(t *testing.T) {
	w := newWorld(t, "empty")
	home := w.Home(world.Workbench)
	before := tree(t, home)
	must(t, w, 0, []string{"Opened ~/old-dotfiles", "0 profiles", "andre stow <package>"}, "init", "old-dotfiles")
	if got, want := config(t, w), "repo: ~/old-dotfiles\n"; got != want {
		t.Errorf("config.yml is %q, want %q", got, want)
	}
	sameTree(t, tree(t, home, ".config/andre/config.yml", ".local"), before)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, w world.World, args ...string) {
	t.Helper()
	if out, code := on(t, w, world.Workbench, "git", args...); code != 0 {
		t.Fatalf("git %q: exit %d\n%s", args, code, out)
	}
}

// TestClashWithAFolderIsRefused: a package of the profile has a file where the new one needs a folder.
func TestClashWithAFolderIsRefused(t *testing.T) {
	w := newWorld(t, "synced")
	repo := w.Repo(world.Workbench)
	write(t, filepath.Join(repo, "wfile/.config/foo"), "a file\n")
	write(t, filepath.Join(repo, "pdir/.config/foo/bar"), "in a folder\n")
	settings := readFile(t, filepath.Join(repo, "andre.yml"))
	write(t, filepath.Join(repo, "andre.yml"), strings.Replace(settings, "[aerospace]", "[aerospace, wfile]", 1))
	for range 2 { // wfile not linked, then linked
		before := tree(t, w.Dir)
		must(t, w, 2, []string{"pdir and wfile both have .config/foo: wfile is in profile workbench"}, "stow", "pdir", "--yes", "--conflicts=skip")
		sameTree(t, tree(t, w.Dir), before)
		must(t, w, 0, nil, "stow", "--yes")
	}
	must(t, w, 0, []string{"in sync"}, "status")
}

// TestFirstRunOfAStowUser: the home is linked already, and no advice of andre unlinks it.
func TestFirstRunOfAStowUser(t *testing.T) {
	w := newWorld(t, "synced")
	home := w.Home(world.Workbench)
	remove(t, filepath.Join(w.Repo(world.Workbench), "andre.yml"))
	remove(t, filepath.Join(home, ".config/andre/config.yml"))
	skip := []string{".local", ".config/andre"}
	before := tree(t, home, skip...)

	const all = "aerospace bash btop ghostty git nvim ssh starship"
	out := must(t, w, 0, []string{"Already linked in this home: 8 packages.\n", "First, to keep them as extras: andre stow " + all + "\n"}, "init")
	if strings.Contains(out, "Next:") {
		t.Errorf("a second next step:\n%s", out)
	}
	must(t, w, 1, []string{"profile  none, and the repo has none: add one to andre.yml",
		"andre stow nvim keeps it, andre unstow nvim removes its links"}, "status")
	must(t, w, 2, []string{"the repo has no profiles, so add one to andre.yml"}, "stow", "--yes")
	must(t, w, 0, []string{"Done: no link changes. Saved in ~/.config/andre/config.yml: bash becomes an extra.\n"}, "stow", "bash", "--yes")
	must(t, w, 0, []string{"left as it is: aerospace, btop, ghostty, git, nvim, ssh, starship (", "Nothing to do."}, "stow", "--yes")
	sameTree(t, tree(t, home, skip...), before)
	must(t, w, 0, nil, append([]string{"stow", "--yes"}, strings.Fields(all)...)...)
	must(t, w, 0, []string{"in sync"}, "status")
	sameTree(t, tree(t, home, skip...), before)
}

func TestInitForceSaysWhatItForgot(t *testing.T) {
	w := newWorld(t, "synced")
	repo := w.Repo(world.Workbench)
	out := must(t, w, 0, []string{"Opened ~/dotfiles"}, "init", "--force")
	if strings.Contains(out, "Forgotten") {
		t.Errorf("the same repo, and something is forgotten:\n%s", out)
	}
	if err := os.Rename(repo, filepath.Join(w.Home(world.Workbench), "dots")); err != nil {
		t.Fatal(err)
	}
	must(t, w, 0, []string{"Opened ~/dots", "Forgotten, as they were for the old repo in ~/dotfiles: profile workbench, extra btop.\n"},
		"init", "--force", "dots")
	// Without a folder it is the configured repo, not ~/dotfiles.
	must(t, w, 0, []string{"Opened ~/dots"}, "init", "--force")
	if _, err := os.Lstat(repo); !os.IsNotExist(err) {
		t.Errorf("~/dotfiles was made: %v", err)
	}
	if got := config(t, w); !strings.HasPrefix(got, "repo: ~/dots\n") || strings.Contains(got, "workbench") || strings.Contains(got, "btop") {
		t.Errorf("config.yml:\n%s", got)
	}
}

func TestInitFreshRepos(t *testing.T) {
	for _, c := range []struct {
		name  string
		do    func(t *testing.T, w world.World) []string // the arguments of init
		parts []string
	}{
		{"an empty remote", func(t *testing.T, w world.World) []string {
			git(t, w, "init", "-q", "--bare", "new.git")
			return []string{"--clone", filepath.Join(w.Home(world.Workbench), "new.git")}
		}, []string{"Cloned into ~/dotfiles: 0 packages, 1 profile.", "so it got: .gitignore, andre.yml."}},
		{"a git repo without files", func(t *testing.T, w world.World) []string {
			git(t, w, "init", "-q", "dotfiles")
			return nil
		}, []string{"Opened ~/dotfiles", "so it got: .gitignore, andre.yml."}},
		{"a README and a .gitignore", func(t *testing.T, w world.World) []string {
			git(t, w, "init", "-q", "dotfiles")
			write(t, filepath.Join(w.Repo(world.Workbench), "README"), "hi\n")
			write(t, filepath.Join(w.Repo(world.Workbench), ".gitignore"), "*.log\n")
			return nil
		}, []string{"so it got: andre.yml.", "does not cover all secrets. Add to it: .env  "}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "empty")
			args := append([]string{"init"}, c.do(t, w)...)
			must(t, w, 0, append(c.parts, "Its profile base is active here."), args...)
			must(t, w, 0, []string{"profile  base\n", "in sync"}, "status")
		})
	}
}

func TestInitChecksTheConfigFolderFirst(t *testing.T) {
	w := newWorld(t, "empty")
	home := w.Home(world.Workbench)
	write(t, filepath.Join(home, "old-dotfiles/cfg/.config/x"), "")
	remove(t, filepath.Join(home, ".config"))
	if err := os.Symlink("old-dotfiles/cfg/.config", filepath.Join(home, ".config")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, home)
	for _, args := range [][]string{{"init"}, {"init", "--clone", w.Remote()}} {
		must(t, w, 2, []string{"~/.config/andre is reached through the link", "set XDG_CONFIG_HOME", "(nothing was made)"}, args...)
		sameTree(t, tree(t, home), before)
	}
}

func TestInitWithAURL(t *testing.T) {
	w := newWorld(t, "empty")
	before := tree(t, w.Dir)
	must(t, w, 2, []string{"andre init --clone <url>"}, "init", "https://github.com/x/y")
	must(t, w, 2, []string{"andre init --clone <url>"}, "init", "git@github.com:x/y")
	sameTree(t, tree(t, w.Dir), before)
}

func TestMessagesSayWhatToDo(t *testing.T) {
	w := newWorld(t, "synced")
	file := filepath.Join(w.Home(world.Workbench), ".config/andre/config.yml")
	was := readFile(t, file)
	write(t, file, was+"bad: 1\n")
	must(t, w, 2, []string{"andre: ~/.config/andre/config.yml: line 6: unknown key bad\n"}, "status")
	write(t, file, strings.Replace(was, "workbench", "nope", 1))
	must(t, w, 1, []string{`no such profile: "nope": choose a profile with andre use <profile> (the repo has: base, desktop, `}, "status")
	write(t, file, was)
	must(t, w, 2, []string{"starship-lite and starship both have .config/starship.toml: starship is in profile desktop, take it out in andre.yml first"},
		"stow", "starship-lite")
	out := must(t, w, 2, nil, "stow", "nope")
	if strings.Contains(out, w.Dir) || !strings.Contains(out, "in ~/dotfiles (") {
		t.Errorf("the home is not ~:\n%s", out)
	}
}

// TestConflictBehindALinkedFolder: only skip is offered, and the way that andre names works.
func TestConflictBehindALinkedFolder(t *testing.T) {
	w := newWorld(t, "links")
	write(t, filepath.Join(w.Repo(world.Workbench), "plug/.config/nvim/after/x.lua"), "-- x\n")
	out := must(t, w, 1, []string{"~/.config/nvim is one link to the package nvim: run andre stow nvim first, which makes it a real folder\n",
		"--conflicts=skip\n"}, "stow", "plug", "--yes")
	if strings.Contains(out, "repo|") {
		t.Errorf("offers an answer that is not allowed:\n%s", out)
	}
	must(t, w, 0, nil, "stow", "nvim", "--yes")
	must(t, w, 0, []string{"Done: 1 link change.\n"}, "stow", "plug", "--yes")
	must(t, w, 0, []string{"✓ plug", "in sync"}, "status")
}

func TestInitWithALeftover(t *testing.T) {
	w := newWorld(t, "synced")
	file := filepath.Join(w.Home(world.Workbench), ".config/andre/config.yml")
	write(t, file, strings.Replace(readFile(t, file), "extras: [btop]", "extras: []", 1))
	must(t, w, 0, []string{"Already linked in this home: 8 packages.\nNot in the profile or the extras of this machine: btop.\n" +
		"First, to keep them as extras: andre stow btop\nandre stow without a name removes the links of those you do not keep.\n"}, "init", "--force")
}

// TestStowPlanByItsID: the plan that stow --dry-run showed is applied by its id, and a second try
// with that id changes nothing.
func TestStowPlanByItsID(t *testing.T) {
	w := newWorld(t, "conflict")
	out := must(t, w, 0, []string{"plan     "}, "stow", "--dry-run", "--conflicts=repo")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	id, ok := strings.CutPrefix(lines[len(lines)-1], "plan     ")
	if !ok {
		t.Fatalf("the last line is not a plan id:\n%s", out)
	}
	must(t, w, 0, []string{"Done"}, "stow", "--plan", id, "--conflicts=repo")
	if got := tree(t, w.Home(world.Workbench))[".config/nvim/lua/plugins/lsp.lua"]; !strings.HasPrefix(got, "-> ") {
		t.Errorf("lsp.lua is %q, want a link", got)
	}
	before := tree(t, w.Dir)
	must(t, w, 2, []string{"the plan is no longer " + id, "Nothing was changed."}, "stow", "--plan", id, "--conflicts=repo")
	sameTree(t, tree(t, w.Dir), before)
}

// TestSyncPlanByItsID: the plan that sync --dry-run showed is synced by its id, and then it is no plan any more.
func TestSyncPlanByItsID(t *testing.T) {
	w := newWorld(t, "synced")
	write(t, filepath.Join(w.Repo(world.Workbench), "bash/.bashrc"), "export A=1\n")
	out := must(t, w, 0, []string{"plan     "}, "sync", "--dry-run", "-m", "one alias")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	id, ok := strings.CutPrefix(lines[len(lines)-1], "plan     ")
	if !ok {
		t.Fatalf("the last line is not a plan id:\n%s", out)
	}
	must(t, w, 0, []string{"Committed 1 file, pushed 1 commit."}, "sync", "--plan", id, "-m", "one alias")
	if got := remoteLog(t, w); got != "one alias\ndemo dotfiles" {
		t.Errorf("the remote has %q", got)
	}
	before := tree(t, w.Dir)
	must(t, w, 2, []string{"the plan is no longer " + id, "Nothing was committed."}, "sync", "--plan", id, "-m", "one alias")
	sameTree(t, tree(t, w.Dir), before)
}

// TestJSONIsOneObject: the real binary puts one object on stdout, and the texts for people on stderr.
func TestJSONIsOneObject(t *testing.T) {
	w := newWorld(t, "conflict")
	before := tree(t, w.Dir)
	cmd := exec.Command(filepath.Join(binDir, "andre"), "stow", "--dry-run", "--json")
	cmd.Dir, cmd.Env = w.Home(world.Workbench), w.Env(world.Workbench, binDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	var obj struct {
		Schema  int    `json:"schema"`
		Command string `json:"command"`
		Exit    int    `json:"exit"`
		Plan    string `json:"plan"`
		Ready   bool   `json:"ready"`
		Error   string `json:"error"`
	}
	dec := json.NewDecoder(&stdout)
	if err := dec.Decode(&obj); err != nil {
		t.Fatalf("stdout is not an object: %v\n%s", err, stdout.String())
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Errorf("stdout has more than one object: %s", stdout.String())
	}
	code := cmd.ProcessState.ExitCode()
	if code != 1 || obj.Exit != 1 || obj.Schema != 1 || obj.Command != "stow" || obj.Ready || len(obj.Plan) != 16 ||
		!strings.Contains(obj.Error, "--conflicts=") || !strings.Contains(stderr.String(), "resolve the conflicts") {
		t.Errorf("exit %d, object %+v, stderr %q", code, obj, stderr.String())
	}
	sameTree(t, tree(t, w.Dir), before)
}

// TestSkillNeedsNoEnvironment: andre skill prints the guide with no HOME, no config and no repo.
func TestSkillNeedsNoEnvironment(t *testing.T) {
	guide, err := os.ReadFile("../cmd/andre/skill.md")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(binDir, "andre"), "skill")
	cmd.Env = []string{}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil || stdout.String() != string(guide) || stderr.Len() != 0 {
		t.Errorf("exit %v, stderr %q, and the output is the guide: %v", err, stderr.String(), stdout.String() == string(guide))
	}
}

// TestLogShowsAChange: a change the command made is the newest in andre log, and its id shows the
// links it removed.
func TestLogShowsAChange(t *testing.T) {
	w := newWorld(t, "synced")
	must(t, w, 0, []string{"Done"}, "unstow", "nvim", "--yes")
	list := must(t, w, 0, []string{"command  ", "links removed"}, "log")
	id, _, _ := strings.Cut(list, "  ")
	must(t, w, 0, []string{"id       " + id, "from     command", "remove   ~/.config/nvim/"}, "log", id)
}
