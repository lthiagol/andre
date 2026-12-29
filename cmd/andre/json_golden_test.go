package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"andre/e2e/world"
)

// update writes the golden files of TestJSONFormat instead of comparing with them.
var update = flag.Bool("update", false, "write the golden files of TestJSONFormat")

// goldenCase is one command whose whole --json output is in testdata/json/<name>.json.
type goldenCase struct {
	name, scenario string
	setup          func(t *testing.T, w world.World) // nil when the scenario is enough
	args           []string
}

// The ids and times that change from run to run are written as <plan>, <time> and <world>.
var goldenCases = []goldenCase{
	{name: "status-synced", scenario: "synced", args: []string{"status", "--json"}},
	{name: "status-conflict", scenario: "conflict", args: []string{"status", "--json"}},
	{name: "status-links", scenario: "links", args: []string{"status", "--json"}},
	{name: "status-clash", scenario: "clash", args: []string{"status", "--json"}},
	{name: "status-git-conflict", scenario: "git-conflict", args: []string{"status", "--json"}},
	{name: "status-waiting", scenario: "synced", setup: bashrcChanged, args: []string{"status", "--json"}},
	{name: "status-subfolder", scenario: "synced", setup: packagesInAFolder, args: []string{"status", "--json"}},
	{name: "stow-file-in-the-way", scenario: "synced", setup: fileForNvim, args: []string{"stow", "nvim", "--dry-run", "--json"}},
	{name: "stow-conflict-unanswered", scenario: "conflict", args: []string{"stow", "--dry-run", "--json"}},
	{name: "stow-conflict-repo", scenario: "conflict", args: []string{"stow", "--yes", "--conflicts=repo", "--json"}},
	{name: "stow-conflict-skip", scenario: "conflict", args: []string{"stow", "--yes", "--conflicts=skip", "--json"}},
	{name: "stow-conflict-mine", scenario: "conflict", args: []string{"stow", "--yes", "--conflicts=mine", "--json"}},
	{name: "stow-links-dry-run", scenario: "links", setup: notLinkedInNvim, args: []string{"stow", "--dry-run", "--json"}},
	{name: "unstow-copy-dry-run", scenario: "synced", args: []string{"unstow", "--copy", "--dry-run", "nvim", "--json"}},
	{name: "stow-secret-conflict", scenario: "secret", setup: otherKeyInHome, args: []string{"stow", "ssh", "--dry-run", "--json"}},
	{name: "use-server-dry-run", scenario: "conflict", args: []string{"use", "server", "--dry-run", "--json"}},
	{name: "import-dry-run", scenario: "synced", args: []string{"import", "~/.inputrc", "--to", "readline", "--dry-run", "--json"}},
	{name: "import-secret-refused", scenario: "secret", args: []string{"import", "~/.config/demo/.env", "--to", "demo", "--dry-run", "--json"}},
	{name: "local-dry-run", scenario: "synced", args: []string{"local", "git", "--name", "tower", "--dry-run", "--json"}},
	{name: "stow-earlier-run", scenario: "synced", setup: interruptedRun, args: []string{"stow", "--yes", "--json"}},
	{name: "sync-dry-run", scenario: "git-conflict", args: []string{"sync", "--dry-run", "--json"}},
	{name: "sync-yes", scenario: "synced", setup: bashrcChanged, args: []string{"sync", "--yes", "--json"}},
	{name: "sync-git-conflict", scenario: "git-conflict", args: []string{"sync", "--yes", "-m", "more history", "--json"}},
	{name: "sync-secret-refused", scenario: "secret", args: []string{"sync", "--yes", "--json"}},
	{name: "sync-blocked", scenario: "synced", setup: busyRebase, args: []string{"sync", "--json"}},
	{name: "sync-earlier-run", scenario: "synced", setup: interruptedRun, args: []string{"sync", "--yes", "--json"}},
	{name: "sync-pulled-links", scenario: "synced", setup: serverAddsLinkedFile, args: []string{"sync", "--yes", "--json"}},
	{name: "sync-dry-run-no-remote", scenario: "synced", setup: noRemoteBashrcChanged, args: []string{"sync", "--dry-run", "--json"}},
	{name: "sync-dry-run-binary-and-repo", scenario: "synced", setup: binaryAndRepoInside, args: []string{"sync", "--dry-run", "--json"}},
	{name: "init-new", scenario: "empty", args: []string{"init", "--json"}},
	{name: "init-new-own-gitignore", scenario: "empty", setup: freshRepoWithIgnore, args: []string{"init", "--json"}},
	{name: "init-open", scenario: "empty", args: []string{"init", "~/old-dotfiles", "--json"}},
	{name: "init-force-server", scenario: "synced", args: []string{"init", "--force", "--profile", "server", "--json"}},
	{name: "init-force-elsewhere", scenario: "synced", args: []string{"init", "--force", "~/other-dotfiles", "--json"}},
	{name: "init-set-up", scenario: "synced", args: []string{"init", "--json"}},
	{name: "init-dry-run", scenario: "empty", args: []string{"init", "--dry-run", "--json"}},
	{name: "log-list", scenario: "synced", setup: activityLog, args: []string{"log", "--json"}},
	{name: "log-one", scenario: "synced", setup: activityLog, args: []string{"log", "3f9a1c", "--json"}},
	{name: "undo-refused", scenario: "synced", setup: activityLog, args: []string{"undo", "3f9a1c", "--json"}},
	{name: "undo-ambiguous", scenario: "synced", setup: activityLog, args: []string{"undo", "3f9a", "--json"}},
	{name: "package-list", scenario: "synced", args: []string{"package", "list", "--json"}},
	{name: "package-show", scenario: "synced", args: []string{"package", "show", "nvim", "--json"}},
	{name: "package-new-dry-run", scenario: "synced", args: []string{"package", "new", "tools", "--dry-run", "--json"}},
	{name: "package-rename-dry-run", scenario: "synced", args: []string{"package", "rename", "nvim", "editor", "--dry-run", "--json"}},
	{name: "package-delete-dry-run", scenario: "synced", args: []string{"package", "delete", "btop", "--dry-run", "--json"}},
	{name: "profile-list", scenario: "synced", args: []string{"profile", "list", "--json"}},
	{name: "profile-show", scenario: "synced", args: []string{"profile", "show", "workbench", "--json"}},
	{name: "profile-edit-dry-run", scenario: "synced", args: []string{"profile", "edit", "server", "--add-package", "bash", "--remove-package", "tmux", "--dry-run", "--json"}},
	{name: "profile-delete-refused", scenario: "synced", args: []string{"profile", "delete", "workbench", "--json"}},
	{name: "keep-dry-run", scenario: "synced", setup: replacedBtop, args: []string{"keep", "--dry-run", "--json"}},
	{name: "keep-refused", scenario: "synced", args: []string{"keep", "~/.config/starship.toml", "--json"}},
	{name: "files-home", scenario: "synced", args: []string{"files", "--json"}},
	{name: "diff-conflict", scenario: "conflict", args: []string{"diff", "~/.config/ghostty/config", "--json"}},
	{name: "diff-no-conflicts", scenario: "synced", args: []string{"diff", "--json"}},
	{name: "move-dry-run", scenario: "synced", args: []string{"move", "~/.gitconfig", "--from", "git", "--to", "bash", "--dry-run", "--json"}},
	{name: "take-out-dry-run", scenario: "synced", args: []string{"take-out", "~/.bashrc", "--dry-run", "--json"}},
	{name: "fix-refused", scenario: "synced", args: []string{"fix", "bash", "--json"}},
}

// bashrcChanged changes the repo's .bashrc, so that a sync has a file to commit.
func bashrcChanged(t *testing.T, w world.World) {
	t.Helper()
	writeText(t, filepath.Join(w.Repo(world.Workbench), "bash/.bashrc"), "export A=1\n", 0o644)
}

// gitAt runs git in dir on workbench, with an identity for commits.
func gitAt(t *testing.T, w world.World, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)...)
	cmd.Env = w.Env(world.Workbench, "")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
}

// serverAddsLinkedFile commits a new file of a linked package on the server, then fetches it here.
func serverAddsLinkedFile(t *testing.T, w world.World) {
	t.Helper()
	writeText(t, filepath.Join(w.Repo(world.Server), "nvim/.config/nvim/new.lua"), "x\n", 0o644)
	gitIn(t, w, world.Server, "add", "-A")
	gitIn(t, w, world.Server, "commit", "-q", "-m", "from the server")
	gitIn(t, w, world.Server, "push", "-q")
	gitIn(t, w, world.Workbench, "fetch", "-q")
}

// noRemoteBashrcChanged takes away origin and changes .bashrc: a sync can only commit.
func noRemoteBashrcChanged(t *testing.T, w world.World) {
	t.Helper()
	gitIn(t, w, world.Workbench, "remote", "remove", "origin")
	bashrcChanged(t, w)
}

// binaryAndRepoInside adds a binary file to a package, and a git repo with a commit into another one.
func binaryAndRepoInside(t *testing.T, w world.World) {
	t.Helper()
	repo := w.Repo(world.Workbench)
	if err := os.WriteFile(filepath.Join(repo, "bash/blob.bin"), []byte{0, 1, 2, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	plug := filepath.Join(repo, "vim/plug")
	if err := os.MkdirAll(plug, 0o755); err != nil {
		t.Fatal(err)
	}
	gitAt(t, w, plug, "init", "-q")
	gitAt(t, w, plug, "commit", "-q", "--allow-empty", "-m", "x")
}

// freshRepoWithIgnore makes the default folder a new git repo whose only file is a .gitignore of its own.
func freshRepoWithIgnore(t *testing.T, w world.World) {
	t.Helper()
	dir := filepath.Join(w.Home(world.Workbench), "dotfiles")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitAt(t, w, dir, "init", "-q")
	writeText(t, filepath.Join(dir, ".gitignore"), "*.log\n", 0o644)
}

// busyRebase leaves a rebase that is not finished in the repo, so that a sync is blocked.
func busyRebase(t *testing.T, w world.World) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(w.Repo(world.Workbench), ".git/rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// otherKeyInHome makes the key in home differ from the repo's: a conflict, and the file looks like a secret.
func otherKeyInHome(t *testing.T, w world.World) {
	t.Helper()
	writeText(t, filepath.Join(w.Home(world.Workbench), ".ssh/id_demo"), "-----BEGIN OPENSSH PRIVATE KEY-----\nTOKEN-7f3a, fake, for tests only\n-----END OPENSSH PRIVATE KEY-----\n", 0o600)
}

// packagesInAFolder makes the packages folder another one than the repo, with a profile that does not resolve.
func packagesInAFolder(t *testing.T, w world.World) {
	t.Helper()
	repo := w.Repo(world.Workbench)
	if err := os.MkdirAll(filepath.Join(repo, "pkgs/one"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeText(t, filepath.Join(repo, "pkgs/one/.onerc"), "one\n", 0o644)
	writeText(t, filepath.Join(repo, "andre.yml"), "packages: pkgs\nprofiles:\n  workbench: {packages: [one]}\n  broken: {includes: [nowhere]}\n", 0o644)
}

// fileForNvim puts a file where the package has a folder: the conflict is at the parent.
func fileForNvim(t *testing.T, w world.World) {
	t.Helper()
	dir := filepath.Join(w.Home(world.Workbench), ".config/nvim")
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	writeText(t, dir, "a file\n", 0o644)
}

// notLinkedInNvim adds to the package's linked folder what andre does not link: a file and a folder.
func notLinkedInNvim(t *testing.T, w world.World) {
	t.Helper()
	pkg := filepath.Join(w.Repo(world.Workbench), "nvim/.config/nvim")
	writeText(t, filepath.Join(pkg, ".gitignore"), "*.log\n", 0o644)
	if err := os.Mkdir(filepath.Join(pkg, "spell"), 0o755); err != nil {
		t.Fatal(err)
	}
}

var (
	planField  = regexp.MustCompile(`"plan": "([^"]*)"`)
	planHex    = regexp.MustCompile(`^[0-9a-f]{16}$`)
	planValue  = regexp.MustCompile(`"plan": "[0-9a-f]{16}"`)
	pathField  = regexp.MustCompile(`"(backup|earlier_backup)": "([^"]*)"`)
	backupPath = regexp.MustCompile(`/\.local/state/andre/backup/\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}(-\d+)?$`)
	timeInName = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}(-\d+)?`)
	commitHash = regexp.MustCompile(`\b[0-9a-f]{40}\b`)
	shortHash  = regexp.MustCompile(`Your commit [0-9a-f]{7} `) // what a sync error says of its commit
)

// normalize checks that the plan ids are 16 hex digits and the backup folders are in the state, then
// writes the world's folder, the plan ids, the commit hashes and the backup times as <world>, <plan>,
// <hash> and <time>.
func normalize(t *testing.T, w world.World, out string) string {
	t.Helper()
	for _, m := range planField.FindAllStringSubmatch(out, -1) {
		if m[1] != "" && !planHex.MatchString(m[1]) {
			t.Errorf("plan id %q is not 16 hex digits", m[1])
		}
	}
	for _, m := range pathField.FindAllStringSubmatch(out, -1) {
		if m[2] != "" && !backupPath.MatchString(m[2]) {
			t.Errorf("%s %q is not a folder in the state's backup", m[1], m[2])
		}
	}
	out = planValue.ReplaceAllString(out, `"plan": "<plan>"`)
	out = timeInName.ReplaceAllString(out, "<time>")
	out = commitHash.ReplaceAllString(out, "<hash>")
	out = shortHash.ReplaceAllString(out, "Your commit <hash> ")
	// The world may also be named by its real path, where the temp folder is a link.
	if real, err := filepath.EvalSymlinks(w.Dir); err == nil && real != w.Dir {
		out = strings.ReplaceAll(out, real, "<world>")
	}
	return strings.ReplaceAll(out, w.Dir, "<world>")
}

func TestJSONFormat(t *testing.T) {
	for _, c := range goldenCases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.scenario)
			if c.setup != nil {
				c.setup(t, w)
			}
			workbenchEnv(t, w)
			_, out, _ := runIn(t, w, "", c.args...)
			got := normalize(t, w, out)
			path := filepath.Join("testdata", "json", c.name+".json")
			if *update {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				writeText(t, path, got, 0o644)
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v: write it with go test ./cmd/andre -run TestJSONFormat -update", err)
			}
			if got != string(want) {
				t.Errorf("the output is not %s:\n%s", path, got)
			}
		})
	}
}
