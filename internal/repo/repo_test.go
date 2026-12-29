package repo

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
)

// repoWith makes a folder with the given files. A key ending in "/" is a folder.
func repoWith(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		path := filepath.Join(root, name)
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// show lists entries as "package@profile", with " missing" after a package the repo lacks.
func show(entries []Entry) []string {
	var out []string
	for _, e := range entries {
		s := e.Package + "@" + e.From
		if e.Missing {
			s += " missing"
		}
		out = append(out, s)
	}
	return out
}

func TestOpenErrors(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		root  string // opened inside the repo folder, e.g. a file or a missing folder
		want  string // part of the error
	}{
		{"root is missing", nil, "nope", "no such file"},
		{"root is a file", map[string]string{"f": ""}, "f", "not a folder"},
		{"unknown top key", map[string]string{"andre.yml": "frob: 1\n"}, "", "andre.yml: line 1: unknown key frob"},
		{"unknown key in a profile", map[string]string{"andre.yml": "profiles:\n  base: { packages: [bash], color: red }\n"}, "",
			`line 2: unknown key "color" in profile "base"`},
		{"two documents", map[string]string{"andre.yml": "packages: .\n---\npackages: .\n"}, "", "more than one YAML document"},
		{"profile defined twice", map[string]string{"andre.yml": "profiles:\n  base: {}\n  base: {}\n"}, "",
			`line 3: profile "base" is defined twice`},
		{"packages is absolute", map[string]string{"andre.yml": "packages: /etc\n"}, "",
			`packages "/etc" must be a folder inside the repo`},
		{"packages escapes", map[string]string{"andre.yml": "packages: ../up\n"}, "",
			`packages "../up" must be a folder inside the repo`},
		{"packages is missing", map[string]string{"andre.yml": "packages: nope\n"}, "", `packages "nope"`},
		{"packages is a file", map[string]string{"andre.yml": "packages: f\n", "f": ""}, "",
			`packages "f" is not a folder`},
		{"bad profile name", map[string]string{"andre.yml": "profiles:\n  \"-x\": {}\n"}, "", `line 2: bad profile name "-x"`},
		{"bad package name", map[string]string{"andre.yml": "profiles:\n  base: { packages: [\"a/b\"] }\n"}, "",
			`line 2: bad name "a/b"`},
		{"profile is not a map", map[string]string{"andre.yml": "profiles:\n  base: bash\n"}, "",
			`line 2: profile "base" must be a map`},
		{"profiles is not a map", map[string]string{"andre.yml": "profiles: [a]\n"}, "",
			"line 1: profiles must be a map"},
		{"invalid YAML", map[string]string{"andre.yml": "profiles: [\n"}, "", "andre.yml"},
		{"packages repeated in a profile", map[string]string{"andre.yml": "profiles:\n  base:\n    packages: [bash, git]\n    packages: [nvim]\n"}, "",
			`line 4: key "packages" repeated in profile "base": keep one`},
		{"includes repeated in a profile", map[string]string{"andre.yml": "profiles:\n  base:\n    includes: []\n    includes: []\n"}, "",
			`line 4: key "includes" repeated in profile "base"`},
		{"ignore item is a comment", map[string]string{"andre.yml": "ignore:\n  - #*#\n"}, "",
			"line 2: ignore item is not a string: quote it"},
		{"ignore item is tagged", map[string]string{"andre.yml": "ignore: [.DS_Store, !keep]\n"}, "",
			"line 1: ignore item is not a string: quote it"},
		{"ignore item is a number", map[string]string{"andre.yml": "ignore: [010]\n"}, "",
			"line 1: ignore item is not a string: quote it"},
		{"ignore item is empty", map[string]string{"andre.yml": "ignore: [\"\"]\n"}, "", "line 1: ignore item is empty"},
		{"ignore is not a list", map[string]string{"andre.yml": "ignore: .DS_Store\n"}, "", "line 1: ignore must be a list"},
		{"andre.yaml without andre.yml", map[string]string{"andre.yaml": "packages: .\n"}, "", "andre reads andre.yml only: rename this file to andre.yml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := repoWith(t, c.files)
			_, err := Open(filepath.Join(dir, c.root))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Open error = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

func TestOpenIgnoreKeepsQuotedPatterns(t *testing.T) {
	dir := repoWith(t, map[string]string{"andre.yml": "ignore: [\"#*#\", '!keep', \"*.log\"]\n"})
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"#*#", "!keep", "*.log"}; !slices.Equal(r.Ignore, want) {
		t.Errorf("ignore %v, want %v", r.Ignore, want)
	}
}

func TestOpenPackagesThroughSymlinks(t *testing.T) {
	outside := repoWith(t, map[string]string{"deep/x/": ""})
	cases := []struct {
		name  string
		yml   string
		files map[string]string // folders and files in the repo
		links map[string]string // symlinks in the repo: name -> target
		want  []string          // packages, when Open succeeds
		err   bool
	}{
		{name: "packages is a link out", yml: "packages: pkgs\n", links: map[string]string{"pkgs": filepath.Join(outside, "deep")}, err: true},
		{name: "a link out in the middle", yml: "packages: a/b/deep\n", files: map[string]string{"a/": ""},
			links: map[string]string{"a/b": outside}, err: true},
		{name: "a link inside the repo", yml: "packages: pkgs\n", files: map[string]string{"sub/x/": ""},
			links: map[string]string{"pkgs": "sub"}, want: []string{"x"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"andre.yml": c.yml}
			maps.Copy(files, c.files)
			dir := repoWith(t, files)
			for name, target := range c.links {
				if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			r, err := Open(dir)
			if c.err {
				if err == nil || !strings.Contains(err.Error(), "leads outside the repo through a symlink") {
					t.Fatalf("Open error = %v, want a refusal for a link out", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Packages, c.want) {
				t.Errorf("packages %v, want %v", r.Packages, c.want)
			}
		})
	}
}

func TestOpenRepoReachedThroughSymlink(t *testing.T) {
	dir := repoWith(t, map[string]string{"andre.yml": "packages: pkgs\n", "pkgs/bash/": ""})
	link := filepath.Join(t.TempDir(), "dotfiles")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	r, err := Open(link)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Packages, []string{"bash"}) {
		t.Errorf("packages %v, want [bash]", r.Packages)
	}
}

func TestOpenDanglingSettingsIsAnError(t *testing.T) {
	dir := repoWith(t, map[string]string{"bash/": ""})
	file := filepath.Join(dir, File)
	if err := os.Symlink(filepath.Join(dir, "nowhere.yml"), file); err != nil {
		t.Fatal(err)
	}
	_, err := Open(dir)
	if err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err = %v, want an error naming the dangling %s", err, file)
	}
}

func TestOpenListsBadFolderNamesApart(t *testing.T) {
	dir := repoWith(t, map[string]string{"bash/": "", "-x/": "", "a /": "", ".git/": "", "README": ""})
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Packages, []string{"bash"}) {
		t.Errorf("packages %v, want [bash]", r.Packages)
	}
	if !slices.Equal(r.BadNames, []string{"-x", "a "}) {
		t.Errorf("bad names %q, want [\"-x\" \"a \"]", r.BadNames)
	}
}

func TestOpenWithoutSettings(t *testing.T) {
	for _, yml := range []string{"", "# nothing yet\n", "profiles:\n"} {
		dir := repoWith(t, map[string]string{"andre.yml": yml, "bash/": "", "ghostty/": "", ".git/": "", "README": ""})
		r, err := Open(dir)
		if err != nil {
			t.Fatalf("andre.yml %q: %v", yml, err)
		}
		if r.PackagesDir != dir || len(r.Profiles) != 0 || r.Ignore != nil {
			t.Errorf("andre.yml %q: PackagesDir %q, %d profiles, ignore %v", yml, r.PackagesDir, len(r.Profiles), r.Ignore)
		}
		if !slices.Equal(r.Packages, []string{"bash", "ghostty"}) {
			t.Errorf("andre.yml %q: packages %v, want [bash ghostty]", yml, r.Packages)
		}
	}
}

func TestOpenSkipsSymlinkPackages(t *testing.T) {
	dir := repoWith(t, map[string]string{"bash/": ""})
	outside := repoWith(t, map[string]string{"elsewhere/": ""})
	if err := os.Symlink(filepath.Join(outside, "elsewhere"), filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Packages, []string{"bash"}) {
		t.Errorf("packages %v, want [bash]: a symlink to a folder is not a package", r.Packages)
	}
}

func TestOpenSettings(t *testing.T) {
	dir := repoWith(t, map[string]string{
		"andre.yml":  "packages: pkgs\nignore: [.DS_Store]\nprofiles:\n  base:\n  desktop: { includes: [base] }\n",
		"pkgs/bash/": "",
		"bash/":      "",
	})
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if r.PackagesDir != filepath.Join(dir, "pkgs") {
		t.Errorf("PackagesDir %q, want %q", r.PackagesDir, filepath.Join(dir, "pkgs"))
	}
	if !slices.Equal(r.Packages, []string{"bash"}) || !slices.Equal(r.Ignore, []string{".DS_Store"}) {
		t.Errorf("packages %v, ignore %v", r.Packages, r.Ignore)
	}
	var names []string
	for _, p := range r.Profiles {
		names = append(names, p.Name)
	}
	if !slices.Equal(names, []string{"base", "desktop"}) {
		t.Errorf("profiles %v, want file order [base desktop]", names)
	}
	if base, _ := r.Profile("base"); base.Includes != nil || base.Packages != nil {
		t.Errorf("a null profile is empty, got %+v", base)
	}
	if desktop, _ := r.Profile("desktop"); !slices.Equal(desktop.Includes, []string{"base"}) {
		t.Errorf("desktop includes %v, want [base]", desktop.Includes)
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		name    string
		yml     string
		folders []string
		profile string
		want    []string
		err     string
	}{
		{
			name: "own packages first, then includes depth first",
			yml: "profiles:\n" +
				"  top: { includes: [desktop], packages: [aero] }\n" +
				"  desktop: { includes: [base], packages: [starship, ghostty] }\n" +
				"  base: { packages: [bash, git] }\n",
			folders: []string{"aero", "starship", "ghostty", "bash", "git"},
			profile: "top",
			want:    []string{"aero@top", "starship@desktop", "ghostty@desktop", "bash@base", "git@base"},
		},
		{
			name: "several includes in order, each depth first",
			yml: "profiles:\n" +
				"  top: { includes: [x, y], packages: [a] }\n" +
				"  x: { includes: [z], packages: [b] }\n" +
				"  z: { packages: [d] }\n" +
				"  y: { packages: [c] }\n",
			folders: []string{"a", "b", "c", "d"},
			profile: "top",
			want:    []string{"a@top", "b@x", "d@z", "c@y"},
		},
		{
			name: "a package listed twice keeps its first place",
			yml: "profiles:\n" +
				"  top: { includes: [x], packages: [a, a, b] }\n" +
				"  x: { packages: [b, a] }\n",
			folders: []string{"a", "b"},
			profile: "top",
			want:    []string{"a@top", "b@top"},
		},
		{
			name: "diamond is not a cycle",
			yml: "profiles:\n" +
				"  top: { includes: [l, r] }\n" +
				"  l: { includes: [base], packages: [left] }\n" +
				"  r: { includes: [base], packages: [right] }\n" +
				"  base: { packages: [bash] }\n",
			folders: []string{"left", "right", "bash"},
			profile: "top",
			want:    []string{"left@l", "bash@base", "right@r"},
		},
		{
			name: "cycle shows its path",
			yml: "profiles:\n" +
				"  a: { includes: [b] }\n" +
				"  b: { includes: [c] }\n" +
				"  c: { includes: [a] }\n",
			profile: "a",
			err:     "a → b → c → a",
		},
		{
			name:    "self-include is a cycle",
			yml:     "profiles:\n  a: { includes: [a] }\n",
			profile: "a",
			err:     "a → a",
		},
		{
			name:    "unknown include names both profiles",
			yml:     "profiles:\n  a: { includes: [nope] }\n",
			profile: "a",
			err:     `profile "a" includes "nope"`,
		},
		{
			name:    "missing package is listed, not an error",
			yml:     "profiles:\n  a: { packages: [ghost, bash] }\n",
			folders: []string{"bash"},
			profile: "a",
			want:    []string{"ghost@a missing", "bash@a"},
		},
		{
			name: "a broken profile does not stop another",
			yml: "profiles:\n" +
				"  broken: { includes: [nope] }\n" +
				"  fine: { packages: [bash] }\n",
			folders: []string{"bash"},
			profile: "fine",
			want:    []string{"bash@fine"},
		},
		{
			name:    "unknown profile",
			yml:     "profiles:\n  a: {}\n",
			profile: "work",
			err:     `no such profile: "work"`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"andre.yml": c.yml}
			for _, f := range c.folders {
				files[f+"/"] = ""
			}
			r, err := Open(repoWith(t, files))
			if err != nil {
				t.Fatal(err)
			}
			got, err := r.Resolve(c.profile)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("Resolve error = %v, want it to contain %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(show(got), c.want) {
				t.Errorf("Resolve = %v, want %v", show(got), c.want)
			}
		})
	}
}

func TestResolveNoProfileIsSentinel(t *testing.T) {
	r, err := Open(repoWith(t, map[string]string{"andre.yml": "profiles:\n  a: { includes: [nope] }\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Resolve("work"); !errors.Is(err, ErrNoProfile) {
		t.Errorf("unknown name: %v, want ErrNoProfile", err)
	}
	if _, err := r.Resolve("a"); !errors.Is(err, ErrNoInclude) || errors.Is(err, ErrNoProfile) {
		t.Errorf("unknown include: %v, want ErrNoInclude and not ErrNoProfile", err)
	}
}

func TestValidName(t *testing.T) {
	long := strings.Repeat("x", 64)
	cases := map[string]bool{
		"bash":          true,
		"starship-lite": true,
		"a b":           true,
		long:            true,
		"":              false,
		".":             false,
		"..":            false,
		".hidden":       false,
		"-x":            false,
		"a/b":           false,
		`a\b`:           false,
		" a":            false,
		"a\n":           false,
		"a\tb":          false,
		long + "x":      false,
		"\xff":          false,
	}
	for name, want := range cases {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestMockedWorldRepo opens the repo of the mocked world, which the rest of the tests use too.
func TestMockedWorldRepo(t *testing.T) {
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), "synced")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Open(w.Repo(world.Workbench))
	if err != nil {
		t.Fatal(err)
	}
	wantPackages := []string{"aerospace", "bash", "btop", "ghostty", "git", "nvim", "ssh", "starship", "starship-lite", "tmux"}
	if !slices.Equal(r.Packages, wantPackages) {
		t.Errorf("packages %v, want %v", r.Packages, wantPackages)
	}
	got, err := r.Resolve("workbench")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"aerospace@workbench", "starship@desktop", "ghostty@desktop", "bash@base", "git@base", "ssh@base", "nvim@base"}
	if !slices.Equal(show(got), want) {
		t.Errorf("workbench resolves to %v, want %v", show(got), want)
	}
}
