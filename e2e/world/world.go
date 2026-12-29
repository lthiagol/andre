// Package world builds the mocked world: two fake machines, a git remote and an old dotfiles
// repo in one folder. Tests, the demo and hand-made smoke tests all use it. It makes its links
// itself and never calls andre, so a bug in andre cannot hide in it.
package world

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed all:files
var files embed.FS

// The fake machines.
const (
	Workbench = "workbench"
	Server    = "server"
)

// Machines are the fake machines, each with its own home.
var Machines = []string{Workbench, Server}

// marker is the file that says a folder is a world, so Build may replace it.
const marker = ".andre-world"

// World is a built world.
type World struct {
	Dir string
}

// Home is the machine's home folder.
func (w World) Home(machine string) string { return filepath.Join(w.Dir, "homes", machine) }

// Repo is the machine's clone of the dotfiles repo.
func (w World) Repo(machine string) string { return filepath.Join(w.Home(machine), "dotfiles") }

// Remote is the bare repo both machines clone from.
func (w World) Remote() string { return filepath.Join(w.Dir, "remote.git") }

// Env is the whole environment of a command run on the machine. Of the real one it keeps only
// what a terminal needs, so no variable leads back to the real home. binDir goes first on PATH.
func (w World) Env(machine, binDir string) []string {
	home := w.Home(machine)
	path := os.Getenv("PATH")
	if binDir != "" {
		path = binDir + string(os.PathListSeparator) + path
	}
	env := []string{
		"HOME=" + home,
		"PATH=" + path,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"XDG_STATE_HOME=" + filepath.Join(home, ".local", "state"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		// .demo is inside andre's own repo: git must not look above the world for one.
		"GIT_CEILING_DIRECTORIES=" + w.Dir,
		"ANDRE_MACHINE=" + machine,
		"PS1=[" + machine + "] \\w $ ",
	}
	for _, k := range []string{"TERM", "COLORTERM", "LANG", "LC_ALL", "LC_CTYPE", "TMPDIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// Scenario is one starting state of the world.
type Scenario struct {
	Name, About string
	apply       func(*builder)
}

// Scenarios are the states Build can make.
var Scenarios = []Scenario{
	{"synced", "both machines linked to their profile", func(*builder) {}},
	{"empty", "no repo on workbench yet: only its own files and the old repo", (*builder).empty},
	{"conflict", "workbench: a different file, an equal file and a missing link", (*builder).conflict},
	{"links", "workbench: a linked folder, a stale link and one into the old repo", (*builder).links},
	{"clash", "the desktop profile holds two packages with the same file", (*builder).clash},
	{"secret", "workbench: fake secrets in home and, not committed, in the repo", (*builder).secret},
	{"git-conflict", "server pushed a line that workbench also changed", (*builder).gitConflict},
}

// Build makes the scenario in dir. It replaces dir only when dir is empty or an older world.
func Build(dir, scenario string) (w World, err error) {
	i := slices.IndexFunc(Scenarios, func(s Scenario) bool { return s.Name == scenario })
	if i < 0 {
		return World{}, fmt.Errorf("no scenario %q", scenario)
	}
	if dir, err = filepath.Abs(dir); err != nil {
		return World{}, err
	}
	if err := clear(dir); err != nil {
		return World{}, err
	}
	b := &builder{World: World{Dir: dir}}
	b.base()
	if b.err == nil {
		Scenarios[i].apply(b)
	}
	return b.World, b.err
}

func clear(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		if _, err := os.Lstat(filepath.Join(dir, marker)); err != nil {
			return fmt.Errorf("%s is not empty and not a mocked world: left alone", dir)
		}
	}
	return os.RemoveAll(dir)
}

// builder makes a world; the first error stops everything after it.
type builder struct {
	World
	err error
}

var profiles = map[string][]string{
	Workbench: {"bash", "git", "ssh", "nvim", "starship", "ghostty", "aerospace"},
	Server:    {"bash", "git", "ssh", "nvim", "starship-lite", "tmux"},
}

func (b *builder) base() {
	b.write(filepath.Join(b.Dir, marker), "A mocked world for andre's tests. Safe to delete.\n")
	b.git(b.Dir, "init", "-q", "--bare", "-b", "main", b.Remote())

	first := b.Repo(Workbench)
	b.copy("files/repo", first)
	b.write(filepath.Join(first, ".gitignore"), ".DS_Store\n__pycache__/\n*.key\n")
	b.git(first, "init", "-q", "-b", "main")
	b.git(first, "remote", "add", "origin", b.Remote())
	b.commit(first, "demo dotfiles")
	b.git(first, "push", "-q", "-u", "origin", "main")
	b.git(b.Dir, "clone", "-q", b.Remote(), b.Repo(Server))

	home := b.Home(Workbench)
	b.copy("files/home", home)
	b.write(filepath.Join(home, ".bash_history"), "ls\n")
	b.write(filepath.Join(home, ".cache", "demo", "blob"), "cache\n")
	old := filepath.Join(home, "old-dotfiles")
	b.copy("files/old", old)
	b.write(filepath.Join(old, "misc", ".DS_Store"), "junk\n")
	b.write(filepath.Join(old, "vim", ".vim", "__pycache__", "x.pyc"), "junk\n")
	b.git(old, "init", "-q", "-b", "main")
	b.commit(old, "years of mess")

	for _, m := range Machines {
		extras := "[]"
		if m == Workbench {
			extras = "[btop]"
			b.linkPackage(m, "btop")
		}
		b.write(b.config(m), fmt.Sprintf(
			"repo: ~/dotfiles\nprofile: %s\nextras: %s\ntheme: catppuccin-macchiato\nicons: unicode\n", m, extras))
		for _, p := range profiles[m] {
			b.linkPackage(m, p)
		}
	}
}

func (b *builder) config(machine string) string {
	return filepath.Join(b.Home(machine), ".config", "andre", "config.yml")
}

func (b *builder) empty() {
	home := b.Home(Workbench)
	for _, p := range append(slices.Clone(profiles[Workbench]), "btop") {
		b.eachFile(Workbench, p, func(rel, src string) {
			b.remove(filepath.Join(home, rel))
			if p == "bash" || p == "starship" { // real files, ready to import
				b.write(filepath.Join(home, rel), b.read(src))
			}
		})
	}
	b.remove(b.config(Workbench))
	b.removeAll(b.Repo(Workbench))
}

func (b *builder) conflict() {
	home, repo := b.Home(Workbench), b.Repo(Workbench)
	b.write(filepath.Join(home, ".config/ghostty/config"), "font-family = OpenMono\nfont-size = 18\n")
	b.write(filepath.Join(home, ".gitconfig"), b.read(filepath.Join(repo, "git/.gitconfig")))
	b.remove(filepath.Join(home, ".config/nvim/lua/plugins/lsp.lua"))
}

func (b *builder) links() {
	home, repo := b.Home(Workbench), b.Repo(Workbench)
	b.removeAll(filepath.Join(home, ".config/nvim"))
	b.link(filepath.Join(home, ".config/nvim"), filepath.Join(repo, "nvim/.config/nvim"))
	b.link(filepath.Join(home, ".config/btop/gone.theme"), filepath.Join(repo, "btop/.config/btop/gone.theme"))
	b.link(filepath.Join(home, ".vimrc"), filepath.Join(home, "old-dotfiles/vim/.vimrc"))
}

func (b *builder) clash() {
	repo := b.Repo(Workbench)
	file := filepath.Join(repo, "andre.yml")
	was := b.read(file)
	now := strings.Replace(was, "packages: [starship, ghostty]", "packages: [starship, starship-lite, ghostty]", 1)
	if now == was && b.err == nil {
		b.err = errors.New("clash: the desktop profile was not found in andre.yml")
	}
	b.write(file, now)
	b.commit(repo, "both starships")
	b.git(repo, "push", "-q")
}

func (b *builder) secret() {
	home := b.Home(Workbench)
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nfake, for tests only\n-----END OPENSSH PRIVATE KEY-----\n"
	b.write(filepath.Join(home, ".ssh/id_demo"), key)
	b.write(filepath.Join(home, ".config/demo/.env"), "API_TOKEN=fake-for-tests-only\n")
	b.write(filepath.Join(b.Repo(Workbench), "ssh/.ssh/id_demo"), key)
}

func (b *builder) gitConflict() {
	change := func(machine, limit string) string {
		file := filepath.Join(b.Repo(machine), "tmux/.tmux.conf")
		b.write(file, strings.Replace(b.read(file), "50000", limit, 1))
		return b.Repo(machine)
	}
	server := change(Server, "1000")
	b.commit(server, "less history on the server")
	b.git(server, "push", "-q")
	change(Workbench, "90000")
}

// linkPackage links each file of the package, relative, as `stow --no-folding` does.
func (b *builder) linkPackage(machine, pkg string) {
	b.eachFile(machine, pkg, func(rel, src string) {
		b.link(filepath.Join(b.Home(machine), rel), src)
	})
}

func (b *builder) eachFile(machine, pkg string, do func(rel, src string)) {
	if b.err != nil {
		return
	}
	root := filepath.Join(b.Repo(machine), pkg)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err == nil {
			do(rel, path)
		}
		return errors.Join(err, b.err)
	})
	b.keep(err)
}

func (b *builder) keep(err error) {
	if b.err == nil {
		b.err = err
	}
}

func (b *builder) link(at, to string) {
	if b.err != nil {
		return
	}
	rel, err := filepath.Rel(filepath.Dir(at), to)
	b.keep(err)
	b.keep(os.MkdirAll(filepath.Dir(at), 0o755))
	b.remove(at)
	if b.err == nil {
		b.err = os.Symlink(rel, at)
	}
}

// write replaces what is at path; it never writes through a link.
func (b *builder) write(path, text string) {
	if b.err != nil {
		return
	}
	b.keep(os.MkdirAll(filepath.Dir(path), 0o755))
	b.remove(path)
	if b.err == nil {
		b.err = os.WriteFile(path, []byte(text), 0o644)
	}
}

func (b *builder) read(path string) string {
	if b.err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	b.keep(err)
	return string(data)
}

func (b *builder) remove(path string) {
	if b.err != nil {
		return
	}
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		b.keep(err)
	}
}

func (b *builder) removeAll(path string) {
	if b.err == nil {
		b.err = os.RemoveAll(path)
	}
}

func (b *builder) copy(from, to string) {
	if b.err != nil {
		return
	}
	b.keep(fs.WalkDir(files, from, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		b.write(filepath.Join(to, strings.TrimPrefix(path, from+"/")), string(data))
		return b.err
	}))
}

func (b *builder) commit(repo, message string) {
	b.git(repo, "add", "-A")
	b.git(repo, "commit", "-q", "-m", message)
}

func (b *builder) git(dir string, args ...string) {
	if b.err != nil {
		return
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Not a machine's home: its .gitconfig may not be linked yet.
	cmd.Env = append(b.Env("none", ""),
		"GIT_AUTHOR_NAME=Demo User", "GIT_AUTHOR_EMAIL=demo@example.com", "GIT_AUTHOR_DATE=2026-01-02T03:04:05Z",
		"GIT_COMMITTER_NAME=Demo User", "GIT_COMMITTER_EMAIL=demo@example.com", "GIT_COMMITTER_DATE=2026-01-02T03:04:05Z")
	if out, err := cmd.CombinedOutput(); err != nil {
		b.err = fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, out)
	}
}
