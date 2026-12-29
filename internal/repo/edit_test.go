package repo

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func openWith(t *testing.T, yml string) *Repo {
	t.Helper()
	r, err := Open(repoWith(t, map[string]string{"andre.yml": yml}))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// The edits of the tables below.
type editFunc = func(*Edit) error

func add(name string) editFunc       { return func(e *Edit) error { return e.AddProfile(name) } }
func del(name string) editFunc       { return func(e *Edit) error { return e.DeleteProfile(name) } }
func ren(old, new string) editFunc   { return func(e *Edit) error { return e.RenameProfile(old, new) } }
func renPk(old, new string) editFunc { return func(e *Edit) error { return e.RenamePackage(old, new) } }
func drop(name string) editFunc      { return func(e *Edit) error { return e.DropPackage(name) } }
func pkgs(p string, l ...string) editFunc {
	return func(e *Edit) error { return e.SetPackages(p, l) }
}
func incs(p string, l ...string) editFunc {
	return func(e *Edit) error { return e.SetIncludes(p, l) }
}

const flowFile = `# andre.yml
packages: .                      # where the packages are
ignore: [.DS_Store, "*.swp"]

profiles:
  base:      { packages: [bash, 'git', ssh] }   # everywhere

  # with a screen
  desktop:   { includes: [base], packages: [starship, ghostty] }
  notebook:  { includes: [desktop] }
`

const blockFile = `profiles:
  base:
    packages: # shells
      # the shell
      - bash   # five
      - "git"

      # remote
      - ssh # keys
      # after
  desktop:
    includes:
      - base
    packages:
      - ghostty
# end
`

const wrapped = `profiles:
  base:
    packages: [
      bash, # five
      # own
      git,
      ssh # keys
    ]
`

func TestEditText(t *testing.T) {
	// from -> to replaces that text in the input: the rest must come out byte for byte.
	cases := []struct {
		name, in string
		edits    []editFunc
		swaps    []string // pairs of old and new text
	}{
		{"flow: add a profile", flowFile, []editFunc{add("server")},
			[]string{"[desktop] }\n", "[desktop] }\n  server: {}\n"}},
		{"flow: rename a profile and its includes", flowFile, []editFunc{ren("base", "core")},
			[]string{"  base: ", "  core: ", "[base]", "[core]"}},
		{"flow: delete a profile, not the comment above", flowFile, []editFunc{del("notebook")},
			[]string{"  notebook:  { includes: [desktop] }\n", ""}},
		{"flow: append", flowFile, []editFunc{pkgs("base", "bash", "git", "ssh", "nvim", "tmux")},
			[]string{"ssh]", "ssh, nvim, tmux]"}},
		{"flow: remove the first", flowFile, []editFunc{pkgs("base", "git", "ssh")}, []string{"[bash, ", "["}},
		{"flow: remove the last", flowFile, []editFunc{pkgs("base", "bash", "git")}, []string{", ssh]", "]"}},
		{"flow: reorder keeps quotes", flowFile, []editFunc{pkgs("base", "ssh", "git", "bash")},
			[]string{"[bash, 'git', ssh]", "[ssh, 'git', bash]"}},
		{"flow: empty is removed", flowFile, []editFunc{pkgs("desktop")}, []string{", packages: [starship, ghostty]", ""}},
		{"flow: the only list goes", flowFile, []editFunc{incs("notebook")}, []string{"{ includes: [desktop] }", "{}"}},
		{"flow: includes go first", flowFile, []editFunc{add("x"), incs("base", "x")},
			[]string{"{ packages: [bash", "{ includes: [x], packages: [bash", "[desktop] }\n", "[desktop] }\n  x: {}\n"}},
		{"flow: a list is added", flowFile, []editFunc{pkgs("notebook", "btop")},
			[]string{"[desktop] }", "[desktop], packages: [btop] }"}},
		{"flow: rename a package keeps quotes", flowFile, []editFunc{renPk("git", "git-lite")},
			[]string{"'git'", "'git-lite'"}},
		{"flow: rename onto a listed package", flowFile, []editFunc{renPk("ssh", "bash")}, []string{", ssh]", "]"}},
		{"flow: drop a package", flowFile, []editFunc{drop("ghostty")}, []string{", ghostty", ""}},
		{"a package that has a comma already", "profiles:\n  a: { packages: [\"x,y\", z] }\n", []editFunc{pkgs("a", "x,y")}, []string{", z]", "]"}},
		{"no change", flowFile, []editFunc{pkgs("base", "bash", "git", "ssh"), drop("nope"), renPk("nope", "x")}, nil},

		{"block: append", blockFile, []editFunc{pkgs("base", "bash", "git", "ssh", "nvim")},
			[]string{"- ssh # keys\n", "- ssh # keys\n      - nvim\n"}},
		{"block: remove keeps comments between", blockFile, []editFunc{pkgs("base", "bash", "ssh")},
			[]string{"      - \"git\"\n", ""}},
		{"block: reorder moves line comments along", blockFile, []editFunc{pkgs("base", "ssh", "git", "bash")},
			[]string{"- bash   # five", "- @", "- ssh # keys", "- bash   # five", "- @", "- ssh # keys"}},
		{"block: a new one in the middle", blockFile, []editFunc{pkgs("base", "bash", "zsh", "git", "ssh")},
			[]string{"# five\n", "# five\n      - zsh\n"}},
		{"block: empty, key without a comment", blockFile, []editFunc{pkgs("desktop")},
			[]string{"    packages:\n      - ghostty\n", ""}},
		{"block: empty, key with a comment stays", blockFile, []editFunc{pkgs("base")},
			[]string{"packages: #", "packages: [] #", "      - bash   # five\n      - \"git\"\n", "", "      - ssh # keys\n", ""}},
		{"block: add a list like the others", blockFile, []editFunc{add("x"), incs("base", "x")},
			[]string{"    packages: # shells", "    includes:\n      - x\n    packages: # shells", "- ghostty\n", "- ghostty\n  x: {}\n"}},
		{"block: add after the last one's comment", "profiles:\n  a:\n    packages:\n      - x\n      # more\n# end\n", []editFunc{add("b")},
			[]string{"# more\n", "# more\n  b: {}\n"}},
		{"block: delete", blockFile, []editFunc{del("desktop")},
			[]string{"  desktop:\n    includes:\n      - base\n    packages:\n      - ghostty\n", ""}},
		{"block: rename", blockFile, []editFunc{ren("base", "core"), renPk("git", "yes")},
			[]string{"  base:", "  core:", "- base", "- core", `"git"`, `"yes"`}},
		{"block: list at the key's column", "profiles:\n  a:\n    packages:\n    -   x\n  b:\n", []editFunc{pkgs("a", "x", "w"), pkgs("b", "z")},
			[]string{"-   x\n", "-   x\n    -   w\n", "  b:\n", "  b:\n    packages:\n    -   z\n"}},

		{"wrapped: append", wrapped, []editFunc{pkgs("base", "bash", "git", "ssh", "nvim")},
			[]string{"ssh # keys\n", "ssh, # keys\n      nvim\n"}},
		{"wrapped: remove the last", wrapped, []editFunc{pkgs("base", "bash", "git")}, []string{"git,\n      ssh # keys\n", "git\n"}},
		{"wrapped: remove the first", wrapped, []editFunc{pkgs("base", "git", "ssh")}, []string{"\n      bash, # five", ""}},
		{"wrapped: reorder", wrapped, []editFunc{pkgs("base", "ssh", "git", "bash")},
			[]string{"bash, # five", "@", "ssh # keys", "bash # five", "@", "ssh, # keys"}},
		{"wrapped: empty keeps an own comment", wrapped, []editFunc{pkgs("base")},
			[]string{"\n      bash, # five", "", "      git,\n      ssh # keys\n", ""}},
		{"wrapped without comments", "profiles:\n  a: { packages: [x, y,\n      z] }\n", []editFunc{pkgs("a", "x", "z")},
			[]string{"x, y,\n      z", "x, z"}},
		{"last comma stays", "profiles: {a: {packages: [x,]}}\n", []editFunc{pkgs("a", "x", "w"), add("b")},
			[]string{"[x,]", "[x, w,]", "}}\n", "}, b: {}}\n"}},

		{"mixed: each list keeps its form", "profiles:\n  a:\n    includes: [b]\n    packages:\n      - x\n  b: {}\n",
			[]editFunc{pkgs("a", "x", "w"), add("c"), incs("a", "b", "c")},
			[]string{"[b]", "[b, c]", "- x\n", "- x\n      - w\n", "b: {}\n", "b: {}\n  c: {}\n"}},

		{"empty: {} filled", "profiles:\n  a: {} # c\n", []editFunc{pkgs("a", "x")}, []string{"{}", "{ packages: [x] }"}},
		{"empty: bare name filled", "profiles:\n  a:   # c\n", []editFunc{pkgs("a", "x"), incs("a")}, []string{"a:", "a: { packages: [x] }"}},
		{"empty: bare name filled as a block", "profiles:\n  a: # c\n  b:\n    packages: [y]\n", []editFunc{pkgs("a", "x")},
			[]string{"# c\n", "# c\n    packages: [x]\n"}},
		{"empty: ~ filled", "profiles:\n  a: ~\n", []editFunc{pkgs("a", "x")}, []string{"~", "{ packages: [x] }"}},
		{"empty: bare key filled", "profiles:\n  a:\n    packages:\n", []editFunc{pkgs("a", "x")}, []string{"packages:", "packages: [x]"}},
		{"empty: [] filled", "profiles:\n  a: { packages: [] }\n", []editFunc{pkgs("a", "x", "w")}, []string{"[]", "[x, w]"}},
		{"empty: [] where the file has it", "profiles:\n  a: { packages: [x] }\n  b: { packages: [] }\n", []editFunc{pkgs("a")},
			[]string{"[x]", "[]"}},
		{"empty: added as a bare name like the others", "profiles:\n  a:\n", []editFunc{add("b")}, []string{"a:\n", "a:\n  b:\n"}},
		{"empty: flow keys without a value", "profiles: {a, b: }\n", []editFunc{pkgs("a", "x"), pkgs("b", "w")},
			[]string{"{a,", "{a: { packages: [x] },", "b: }", "b: { packages: [w] } }"}},
		{"no profiles key", "# c\npackages: .\n\n# end\n", []editFunc{add("a")}, []string{"packages: .\n", "packages: .\nprofiles:\n  a: {}\n"}},
		{"bare profiles key", "profiles: # c\nignore: []\n", []editFunc{add("a")}, []string{"# c\n", "# c\n  a: {}\n"}},
		{"profiles is {}", "profiles: {}\n", []editFunc{add("a")}, []string{"{}", "{ a: {} }"}},
		{"only a comment", "# c", []editFunc{add("a")}, []string{"# c", "# c\nprofiles:\n  a: {}"}},
		{"empty file", "", []editFunc{add("a")}, []string{"", "profiles:\n  a: {}\n"}},
		{"the last profile goes", "profiles:\n  a: {}\n", []editFunc{del("a"), add("b")}, []string{"a", "b"}},

		{"no last newline: append", "profiles:\n  a:\n    packages:\n      - x", []editFunc{pkgs("a", "x", "w")}, []string{"- x", "- x\n      - w"}},
		{"no last newline: remove", "profiles:\n  a:\n    packages:\n      - x\n      - y", []editFunc{pkgs("a", "x")}, []string{"\n      - y", ""}},
		{"letters of many bytes", "profiles:\n  é: { packages: [ñ, x] } # ü\n", []editFunc{pkgs("é", "ñ", "x", "ß")}, []string{"x]", "x, ß]"}},
		{"byte order mark", "\ufeffprofiles: {a: {}}\n", []editFunc{ren("a", "b")}, []string{"a: {}", "b: {}"}},
		{"names that need quotes", "profiles:\n  a: {}\n", []editFunc{pkgs("a", "yes", "1.0", "null", "a: b", "x#y", `q"q`, "c++", "a b", "010"), ren("a", "no")},
			[]string{"a: {}", `"no": { packages: ["yes", "1.0", "null", "a: b", "x#y", "q\"q", c++, a b, "010"] }`}},
		{"rename, then set its packages", flowFile, []editFunc{ren("base", "core"), pkgs("core", "bash")},
			[]string{"  base: ", "  core: ", "[bash, 'git', ssh]", "[bash]", "[base]", "[core]"}},
	}
	for _, c := range cases {
		want := c.in
		for i := 0; i < len(c.swaps); i += 2 {
			if !strings.Contains(want, c.swaps[i]) {
				t.Fatalf("%s: the case is wrong: no %q", c.name, c.swaps[i])
			}
			want = strings.Replace(want, c.swaps[i], c.swaps[i+1], 1)
		}
		for _, end := range []string{"\n", "\r\n"} {
			t.Run(fmt.Sprintf("%s %q", c.name, end), func(t *testing.T) {
				in, want := strings.ReplaceAll(c.in, "\n", end), strings.ReplaceAll(want, "\n", end)
				if !strings.Contains(c.in, "\n") {
					want = strings.ReplaceAll(want, "\r\n", "\n") // no line end to follow
				}
				r := openWith(t, in)
				e := r.Edit()
				for i, f := range c.edits {
					if err := f(e); err != nil {
						t.Fatalf("edit %d: %v", i, err)
					}
				}
				if err := e.Save(); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(r.Root, File))
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("got:\n%s\nwant:\n%s", got, want)
				}
			})
		}
	}
}

func TestEditRefuses(t *testing.T) {
	chain := "profiles:\n  a: { includes: [b] }\n  b: { includes: [c] }\n  c: {}\n  d: { includes: [c, gone] }\n"
	cases := []struct {
		name, in string
		edit     editFunc
		want     string
	}{
		{"add an existing one", chain, add("a"), `profile "a" exists`},
		{"add a bad name", chain, add("-x"), `bad profile name "-x"`},
		{"rename onto one", chain, ren("a", "b"), `profile "b" exists`},
		{"rename to a bad name", chain, ren("a", "x/y"), `bad profile name "x/y"`},
		{"rename an unknown one", chain, ren("x", "y"), `no such profile: "x"`},
		{"delete an included one", chain, del("c"), `profile "c" is included by b, d`},
		{"delete an unknown one", chain, del("x"), `no such profile: "x"`},
		{"packages of an unknown one", chain, pkgs("x"), `no such profile: "x"`},
		{"a bad package", chain, pkgs("a", ".x"), `bad package name ".x"`},
		{"rename to a bad package", chain, renPk("a", ""), `bad package name ""`},
		{"a new profile with a comma", chain, add("x,y"), `bad profile name "x,y": no comma`},
		{"rename to a comma", chain, ren("a", "x,y"), `bad profile name "x,y": no comma`},
		{"rename a package to a comma", chain, renPk("a", "x,y"), `bad package name "x,y": no comma`},
		{"include an unknown one", chain, incs("a", "x"), `profile "a" includes "x": no such included profile`},
		{"include itself", chain, incs("a", "a"), "profiles include each other: a → a"},
		{"include in a circle", chain, incs("c", "a"), "profiles include each other: c → a → b → c"},
		{"anchor", "profiles:\n  a: &x { packages: [y] }\n", pkgs("a"), "line 2: andre cannot change a file with the anchor &x"},
		{"tag", "profiles:\n  a: { packages: [!!str y] }\n", add("c"), "line 2: andre cannot change a file with the tag !!str"},
		{"tab before an item", "profiles:\n  a: { packages: [x,\n\ty] }\n", add("c"), "line 3: indented with a tab"},
		{"mixed line ends", "profiles:\r\n  a: {}\n", add("c"), "mixes kinds of line ends"},
		{"name over two lines", "profiles:\n  a: { packages: [\"x\n    y\"] }\n", pkgs("a"), "line 2: andre cannot change this layout"},
		{"question mark key", "profiles:\n  ? a\n  : {}\n", del("a"), "line 2: andre cannot change this layout"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := repoWith(t, map[string]string{"andre.yml": c.in})
			r, err := Open(root)
			if err != nil {
				t.Fatal(err)
			}
			e := r.Edit()
			if err := c.edit(e); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want it to contain %q", err, c.want)
			}
			if text, err := e.Text(); err != nil || string(text) != c.in {
				t.Errorf("a refused edit left %q, %v", text, err)
			}
		})
	}
}

func TestEditPreview(t *testing.T) {
	r, err := Open(repoWith(t, map[string]string{"bash/": "", "andre.yml": "profiles:\n  a: { packages: [bash] }\n"}))
	if err != nil {
		t.Fatal(err)
	}
	e := r.Edit()
	if err := errors.Join(e.AddProfile("b"), e.SetIncludes("b", []string{"a"}), e.SetPackages("b", []string{"zsh"})); err != nil {
		t.Fatal(err)
	}
	// Made after Open: Preview does not look at the folders again.
	if err := r.NewPackage("zsh"); err != nil {
		t.Fatal(err)
	}
	p, err := e.Preview()
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Resolve("b")
	if want := []string{"zsh@b missing", "bash@a"}; err != nil || !slices.Equal(show(got), want) {
		t.Errorf("resolved %v, %v, want %v", show(got), err, want)
	}
	if len(r.Profiles) != 1 {
		t.Errorf("the edit changed the opened repo: %v", r.Profiles)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// names lists a folder.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestSaveWithoutAFile(t *testing.T) {
	r, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := r.Edit()
	if err := errors.Join(e.AddProfile("a"), e.SetPackages("a", []string{"x"}), e.Save()); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, filepath.Join(r.Root, File)), "packages: .\nprofiles:\n  a: { packages: [x] }\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := names(t, r.Root); !slices.Equal(got, []string{File}) {
		t.Errorf("left %v", got)
	}
}

func TestSaveRefusesAChangedFile(t *testing.T) {
	const before = "profiles:\n  a: {}\n"
	cases := []struct {
		name   string
		file   bool // andre.yml is there at Open
		change func(path string) error
		want   []string // files afterwards
	}{
		{"changed", true, func(p string) error { return os.WriteFile(p, []byte(before+"# mine\n"), 0o644) }, []string{File}},
		{"vanished", true, os.Remove, nil},
		{"appeared", false, func(p string) error { return os.WriteFile(p, []byte(before), 0o644) }, []string{File}},
		{"appeared as a dead link", false, func(p string) error { return os.Symlink("nope", p) }, []string{File}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			if c.file {
				files[File] = before
			}
			r, err := Open(repoWith(t, files))
			if err != nil {
				t.Fatal(err)
			}
			e := r.Edit()
			if err := e.AddProfile("b"); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(r.Root, File)
			if err := c.change(path); err != nil {
				t.Fatal(err)
			}
			now, _ := os.ReadFile(path)
			if err := e.Save(); !errors.Is(err, ErrChanged) {
				t.Fatalf("Save = %v, want ErrChanged", err)
			}
			if after, _ := os.ReadFile(path); string(after) != string(now) {
				t.Errorf("Save wrote %q", after)
			}
			if got := names(t, r.Root); !slices.Equal(got, c.want) {
				t.Errorf("files %v, want %v", got, c.want)
			}
		})
	}
}

func TestSaveKeepsModeAndLink(t *testing.T) {
	root := repoWith(t, map[string]string{"conf/real.yml": "profiles:\n  a: {}\n"})
	real := filepath.Join(root, "conf/real.yml")
	if err := errors.Join(os.Chmod(real, 0o640), os.Symlink("conf/real.yml", filepath.Join(root, File))); err != nil {
		t.Fatal(err)
	}
	r, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	e := r.Edit()
	if err := errors.Join(e.RenameProfile("a", "b"), e.Save()); err != nil {
		t.Fatal(err)
	}
	if got := read(t, real); got != "profiles:\n  b: {}\n" {
		t.Errorf("the file has %q", got)
	}
	if dest, err := os.Readlink(filepath.Join(root, File)); dest != "conf/real.yml" {
		t.Errorf("the link is %q, %v", dest, err)
	}
	if fi, err := os.Stat(real); err != nil || fi.Mode() != 0o640 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
}

func TestSaveRefusesALinkOut(t *testing.T) {
	out := filepath.Join(repoWith(t, map[string]string{"x.yml": "profiles:\n  a: {}\n"}), "x.yml")
	root := t.TempDir()
	if err := os.Symlink(out, filepath.Join(root, File)); err != nil {
		t.Fatal(err)
	}
	r, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	e := r.Edit()
	if err := e.AddProfile("b"); err != nil {
		t.Fatal(err)
	}
	if err := e.Save(); err == nil || !strings.Contains(err.Error(), "outside the repo") {
		t.Errorf("Save = %v", err)
	}
	if got := read(t, out); got != "profiles:\n  a: {}\n" {
		t.Errorf("wrote %q outside the repo", got)
	}
}

// swapRename replaces rename for one test.
func swapRename(t *testing.T, f func(from, to string) error) {
	t.Helper()
	old := rename
	rename = f
	t.Cleanup(func() { rename = old })
}

func TestSaveFailureLeavesNothing(t *testing.T) {
	r := openWith(t, "profiles:\n  a: {}\n")
	e := r.Edit()
	if err := e.AddProfile("b"); err != nil {
		t.Fatal(err)
	}
	swapRename(t, func(_, _ string) error { return fs.ErrPermission })
	if err := e.Save(); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Save = %v", err)
	}
	if got := names(t, r.Root); !slices.Equal(got, []string{File}) {
		t.Errorf("left %v", got)
	}
	if got := read(t, filepath.Join(r.Root, File)); got != "profiles:\n  a: {}\n" {
		t.Errorf("the file has %q", got)
	}
}

// walk makes random files and edits. Every comment has a number, and those that belong to
// something also name it: "pN" the profile by its number, "=name" the package on the line.
type walk struct {
	*rand.Rand
	n    int
	ids  map[string]string // profile name -> pN
	next int
}

func (w *walk) comment(owner string) string {
	w.n++
	return fmt.Sprintf("# c%d%s", w.n, owner)
}

func (w *walk) maybe(s string) string {
	if w.IntN(3) == 0 {
		return s
	}
	return ""
}

// fresh is a name no file has yet; some need quotes.
func (w *walk) fresh() string {
	w.next++
	forms := []string{"n%d", "n%d", "n%d", "%d", "%d.5", "é%d", "a b%d", "x: %d", "it's%d", "#%d"}
	return fmt.Sprintf(forms[w.IntN(len(forms))], w.next)
}

func (w *walk) list(key, indent, id string, names []string) string {
	switch w.IntN(3) {
	case 0:
		var toks []string
		for _, n := range names {
			toks = append(toks, token(n, w.maybe("'")))
		}
		return indent + key + ": [" + strings.Join(toks, ", ") + "]" + w.maybe(" "+w.comment(id)) + "\n"
	case 1:
		s := indent + key + ": [" + w.maybe(" "+w.comment(id)) + "\n"
		for i, n := range names {
			s += w.maybe(indent + "  " + w.comment(id) + "\n")
			s += indent + "  " + token(n, "")
			if i+1 < len(names) || w.IntN(2) == 0 {
				s += ","
			}
			s += w.maybe(" "+w.comment(id+"="+n)) + "\n"
		}
		return s + indent + "]\n"
	}
	if len(names) == 0 {
		return indent + key + ":\n"
	}
	s := indent + key + ":" + w.maybe(" "+w.comment(id)) + "\n"
	for _, n := range names {
		s += w.maybe(indent+"  "+w.comment(id)+"\n") + w.maybe("\n")
		s += indent + "  - " + token(n, "") + w.maybe("  "+w.comment(id+"="+n)) + "\n"
	}
	return s
}

func (w *walk) file() string {
	w.ids = map[string]string{}
	s := w.maybe(w.comment("") + "\n")
	s += w.maybe("packages: . " + w.comment("") + "\n")
	s += "profiles:" + w.maybe(" "+w.comment("")) + "\n"
	var made []string
	for range 1 + w.IntN(4) {
		name := w.fresh()
		id := fmt.Sprintf(" p%d", w.next)
		w.ids[name] = id
		var pk, inc []string
		for range w.IntN(5) {
			pk = append(pk, w.fresh())
		}
		if len(made) > 0 && w.IntN(2) == 0 {
			inc = append(inc, made[w.IntN(len(made))])
		}
		made = append(made, name)
		s += w.maybe("\n") + w.maybe("  "+w.comment("")+"\n")
		end := w.maybe(" "+w.comment(id)) + "\n"
		switch key := "  " + token(name, ""); w.IntN(4) {
		case 0:
			s += key + ":" + w.maybe(" {}") + end
		case 1:
			s += key + ": { packages: " + flowList(match(nil, pk)) + w.maybe(", includes: "+flowList(match(nil, inc))) + " }" + end
		default:
			s += key + ":" + end
			s += w.list("packages", "    ", id, pk)
			if len(inc) > 0 {
				s += w.list("includes", "    ", id, inc)
			}
		}
	}
	return s + w.maybe(w.comment("")+"\n") + "ignore: ['*.swp']" + w.maybe("\n")
}

// shuffled drops some names, adds some, and sometimes changes the order.
func (w *walk) shuffled(list, from []string) []string {
	var out []string
	for _, n := range list {
		if w.IntN(4) > 0 {
			out = append(out, n)
		}
	}
	for _, n := range from {
		if w.IntN(3) == 0 && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if w.IntN(3) == 0 {
		w.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	}
	return out
}

var commentRE = regexp.MustCompile(`# c\d+( p\d+)?(=.*)?`)

func TestEditRandomWalk(t *testing.T) {
	w := &walk{Rand: rand.New(rand.NewPCG(5, 1))}
	done := 0
	for file := 0; done < 3000; file++ {
		src := w.file()
		if file%3 == 0 {
			src = strings.ReplaceAll(src, "\n", "\r\n")
		}
		c, err := parse([]byte(src))
		if err != nil {
			t.Fatalf("generated a bad file: %v\n%s", err, src)
		}
		e := (&Repo{Root: "/repo", hasFile: true, raw: []byte(src)}).Edit()
		model := cloneProfiles(c.Profiles)
		for step := 0; step < 12; step++ {
			before := string(e.text)
			what := ""
			var lost func(comment string) bool // may this comment go?
			keep := func(string) bool { return false }
			from, to := -1, -1 // the profile the edit is about
			var i int
			if len(model) > 0 {
				i = w.IntN(len(model))
			}
			op := w.IntN(7)
			if len(model) == 0 {
				op = 0
			}
			var renamed, newName string
			switch op {
			case 0:
				name := w.fresh()
				w.ids[name] = fmt.Sprintf(" p%d", w.next)
				what, err = "add "+name, e.AddProfile(name)
				model, lost = append(model, Profile{Name: name}), keep
			case 1:
				old, name := model[i].Name, w.fresh()
				what, err = "rename "+old+" to "+name, e.RenameProfile(old, name)
				w.ids[name] = w.ids[old]
				model[i].Name = name
				for _, p := range model {
					for j := range p.Includes {
						if p.Includes[j] == old {
							p.Includes[j] = name
						}
					}
				}
				lost, renamed, newName = keep, old, name
			case 2:
				name := model[i].Name
				what, err = "delete "+name, e.DeleteProfile(name)
				used := slices.ContainsFunc(model, func(p Profile) bool { return p.Name != name && slices.Contains(p.Includes, name) })
				if used != (err != nil) {
					t.Fatalf("%s: included %v, error %v\n%s", what, used, err, before)
				}
				if used {
					continue
				}
				id := w.ids[name]
				lost = func(c string) bool { m := commentRE.FindStringSubmatch(c); return m[1] == id }
				from, to = i, i
				model = slices.Delete(model, i, i+1)
			case 3, 4:
				p := &model[i]
				set := w.shuffled(p.Packages, []string{w.fresh(), w.fresh()})
				what, err = fmt.Sprintf("packages of %s: %q", p.Name, set), e.SetPackages(p.Name, set)
				id := w.ids[p.Name]
				lost = func(c string) bool {
					m := commentRE.FindStringSubmatch(c)
					return m[1] == id && m[2] != "" && !slices.Contains(set, m[2][1:])
				}
				p.Packages, from, to = set, i, i
			case 5:
				p := &model[i]
				var earlier []string // only profiles above: never a circle
				for _, q := range model[:i] {
					earlier = append(earlier, q.Name)
				}
				set := w.shuffled(nil, earlier)
				what, err = fmt.Sprintf("includes of %s: %q", p.Name, set), e.SetIncludes(p.Name, set)
				id := w.ids[p.Name]
				gone := len(p.Includes) > 0
				lost = func(c string) bool {
					m := commentRE.FindStringSubmatch(c)
					return gone && m[1] == id && m[2] != "" && !slices.Contains(p.Packages, m[2][1:])
				}
				p.Includes, from, to = set, i, i
			case 6:
				if len(model[i].Packages) == 0 {
					continue
				}
				old, name := model[i].Packages[0], w.fresh()
				if w.IntN(2) == 0 {
					what, err = "rename package "+old, e.RenamePackage(old, name)
					model[i].Packages[0] = name
					lost, renamed, newName = keep, old, name
				} else {
					what, err = "drop package "+old, e.DropPackage(old)
					model[i].Packages = model[i].Packages[1:]
					lost = func(c string) bool { return strings.HasSuffix(c, "="+old) }
					from, to = i, i
				}
			}
			after := string(e.text)
			fail := func(format string, args ...any) {
				t.Helper()
				t.Fatalf("file %d step %d, %s: %s\nbefore:\n%s\nafter:\n%s", file, step, what, fmt.Sprintf(format, args...), before, after)
			}
			if err != nil {
				fail("%v", err)
			}
			done++
			if err := says(e.text, content{Packages: c.Packages, Ignore: c.Ignore, Profiles: model}); err != nil {
				fail("%v", err)
			}
			left := commentRE.FindAllString(strings.ReplaceAll(after, "\r", ""), -1)
			for _, line := range strings.Split(strings.ReplaceAll(before, "\r", ""), "\n") {
				if c := commentRE.FindString(line); c != "" && !slices.Contains(left, c) && !lost(c) {
					fail("lost the comment %q", c)
				}
			}
			if strings.Contains(src, "\r") != strings.Contains(after, "\r") || strings.Count(after, "\r\n") != strings.Count(after, "\r") {
				fail("line ends changed")
			}
			checkUntouched(before, after, renamed, from, to, fail)
			if renamed != "" {
				// The comments still have the old name: put the new one there, for the steps after.
				re := regexp.MustCompile(`(?m)=` + regexp.QuoteMeta(renamed) + `(\r?)$`)
				after = re.ReplaceAllString(after, "="+newName+"${1}")
				e.text = []byte(after)
			}
			// A kept item keeps its comment.
			for _, line := range strings.Split(strings.ReplaceAll(after, "\r", ""), "\n") {
				item, _, _ := strings.Cut(line, "# c")
				if m := commentRE.FindStringSubmatch(line); m != nil && m[2] != "" && !strings.Contains(strings.ReplaceAll(item, "''", "'"), m[2][1:]) {
					fail("the comment %q left its item", m[0])
				}
			}
		}
	}
}

// checkUntouched compares lines. A rename may change only lines that have the old name; the other
// edits only lines of profile number from, or none.
func checkUntouched(before, after, renamed string, from, to int, fail func(string, ...any)) {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	if renamed != "" {
		if len(a) != len(b) {
			fail("a rename changed the number of lines")
		}
		for i := range a {
			// In single quotes a ' is written twice.
			if a[i] != b[i] && !strings.Contains(strings.ReplaceAll(a[i], "''", "'"), renamed) {
				fail("changed line %d", i+1)
			}
		}
		return
	}
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	if head+tail == len(a) {
		return // nothing but new lines
	}
	if from < 0 {
		fail("changed lines %d to %d", head+1, len(a)-tail)
	}
	d, err := newDoc([]byte(strings.ReplaceAll(before, "\r", "")))
	if err != nil {
		fail("%v", err)
	}
	ps := d.profiles()
	first, last := ps.Content[2*from].Line, len(a)
	if 2*to+2 < len(ps.Content) {
		last = ps.Content[2*to+2].Line - 1
	} else if k, _ := get(d.root, "ignore"); k != nil {
		last = k.Line - 1
	}
	if head+1 < first || len(a)-tail > last {
		fail("changed lines %d to %d, the profile has %d to %d", head+1, len(a)-tail, first, last)
	}
}
