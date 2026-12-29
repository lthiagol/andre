package machine

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// testPaths is a fresh home, so no test reaches the real one.
func testPaths(t *testing.T) Paths {
	t.Helper()
	home := t.TempDir()
	p, err := FindPaths(func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// writeConfig writes text as config.yml, making its folder first.
func writeConfig(t *testing.T, p Paths, text string) {
	t.Helper()
	if err := os.MkdirAll(p.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.File(), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readConfig returns config.yml as text.
func readConfig(t *testing.T, p Paths) string {
	t.Helper()
	data, err := os.ReadFile(p.File())
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// names lists the files in the config folder.
func names(t *testing.T, p Paths) []string {
	t.Helper()
	entries, err := os.ReadDir(p.Config)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestFindPaths(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want Paths
		err  bool
	}{
		{"defaults", map[string]string{"HOME": "/h"},
			Paths{Home: "/h", Config: "/h/.config/andre", State: "/h/.local/state/andre"}, false},
		{"XDG folders", map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "/x", "XDG_STATE_HOME": "/s"},
			Paths{Home: "/h", Config: "/x/andre", State: "/s/andre"}, false},
		{"relative and empty XDG are ignored", map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "x", "XDG_STATE_HOME": ""},
			Paths{Home: "/h", Config: "/h/.config/andre", State: "/h/.local/state/andre"}, false},
		{"HOME is missing", map[string]string{}, Paths{}, true},
		{"HOME is relative", map[string]string{"HOME": "h"}, Paths{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := FindPaths(func(k string) string { return c.env[k] })
			if (err != nil) != c.err {
				t.Fatalf("err = %v, want error: %v", err, c.err)
			}
			if got != c.want {
				t.Errorf("paths = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestExpand(t *testing.T) {
	p := Paths{Home: "/h"}
	for in, want := range map[string]string{
		"~":          "/h",
		"~/dotfiles": "/h/dotfiles",
		"/etc":       "/etc",
		"~user/x":    "~user/x",
		"dotfiles":   "dotfiles",
	} {
		if got := p.Expand(in); got != want {
			t.Errorf("Expand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShort(t *testing.T) {
	p := Paths{Home: "/h"}
	for in, want := range map[string]string{
		"/h":          "~",
		"/h/dotfiles": "~/dotfiles",
		"/hx/y":       "/hx/y",
		"/etc":        "/etc",
	} {
		if got := p.Short(in); got != want {
			t.Errorf("Short(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoadMissing(t *testing.T) {
	p := testPaths(t)
	if _, err := Load(p); !errors.Is(err, ErrNoConfig) {
		t.Fatalf("err = %v, want ErrNoConfig", err)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string // part of the error
	}{
		{"repo is missing", "profile: workbench\n", "repo is empty"},
		{"repo is relative", "repo: dotfiles\n", `repo "dotfiles" must be an absolute path or start with ~/`},
		{"repo is a list", "repo: [a]\n", "line 1: cannot construct"},
		{"unknown key", "repo: /d\nfrob: 1\n", "config.yml: line 2: unknown key frob"},
		{"bad profile", "repo: /d\nprofile: -x\n", `profile "-x" is not a valid name`},
		{"bad extra", "repo: /d\nextras: [a/b]\n", `extra "a/b" is not a valid name`},
		{"unknown icons", "repo: /d\nicons: emoji\n", `icons "emoji" must be "nerd" or "unicode"`},
		{"two documents", "repo: /d\n---\nrepo: /d\n", "more than one YAML document"},
		{"invalid YAML", "repo: [\n", "yaml: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			writeConfig(t, p, c.text)
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to contain %q", err, c.want)
			}
			if !strings.Contains(err.Error(), p.File()) {
				t.Errorf("err = %v, want it to name %s", err, p.File())
			}
		})
	}
}

func TestRoundTrip(t *testing.T) {
	cases := []Config{
		{Repo: "~/dotfiles", Profile: "workbench", Extras: []string{"btop"}, Theme: "catppuccin-macchiato", Icons: "nerd"},
		{Repo: "/srv/dots", Icons: "unicode"},
	}
	for _, c := range cases {
		p := testPaths(t)
		if err := Save(p, c); err != nil {
			t.Fatal(err)
		}
		got, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, c) {
			t.Errorf("Load after Save = %+v, want %+v", got, c)
		}
		fi, err := os.Stat(p.File())
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o644 {
			t.Errorf("mode = %o, want 644", fi.Mode().Perm())
		}
	}
}

func TestSaveEmptyFiles(t *testing.T) {
	cases := []struct {
		name string
		text string // "" when there is no file
		want string
	}{
		{"no file", "", "repo: /d\n"},
		{"empty file", "\n", "\nrepo: /d\n"},
		{"only a comment", "# just a note\n", "# just a note\nrepo: /d\n"},
		{"comment without a newline", "# just a note", "# just a note\nrepo: /d\n"},
		{"only null", "~\n", "repo: /d\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			if c.text != "" {
				writeConfig(t, p, c.text)
			}
			// Keys that are empty are not written at all.
			if err := Save(p, Config{Repo: "/d"}); err != nil {
				t.Fatal(err)
			}
			if got := readConfig(t, p); got != c.want {
				t.Errorf("file = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSaveKeepsCommentsAndOrder(t *testing.T) {
	p := testPaths(t)
	writeConfig(t, p, "# written by hand\nicons: nerd\ntheme: nord\nrepo: ~/dotfiles # the repo\nprofile: old\n")
	err := Save(p, Config{Repo: "~/dotfiles", Profile: "workbench", Icons: "nerd"})
	if err != nil {
		t.Fatal(err)
	}
	want := "# written by hand\nicons: nerd\nrepo: ~/dotfiles # the repo\nprofile: workbench\n"
	if got := readConfig(t, p); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func TestSaveExtras(t *testing.T) {
	p := testPaths(t)
	writeConfig(t, p, "repo: /d\nextras: [btop] # keep\n")
	if err := Save(p, Config{Repo: "/d"}); err != nil {
		t.Fatal(err)
	}
	// An empty list stays as [] when the key was there.
	if got, want := readConfig(t, p), "repo: /d\nextras: [] # keep\n"; got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func TestSaveRefusesBrokenFile(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{"invalid YAML", "repo: [\n"},
		{"unknown key", "repo: /d\nfrob: 1\n"},
		{"two documents", "repo: /d\n---\nrepo: /d\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			writeConfig(t, p, c.text)
			if err := Save(p, Config{Repo: "/e"}); err == nil {
				t.Fatal("Save wrote over a file it cannot read")
			}
			if got := readConfig(t, p); got != c.text {
				t.Errorf("file = %q, want it unchanged", got)
			}
			if got := names(t, p); !reflect.DeepEqual(got, []string{"config.yml"}) {
				t.Errorf("folder = %v, want only config.yml", got)
			}
		})
	}
}

func TestSaveRefusesSymlink(t *testing.T) {
	p := testPaths(t)
	target := filepath.Join(t.TempDir(), "elsewhere.yml")
	if err := os.WriteFile(target, []byte("repo: /elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.Config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.File()); err != nil {
		t.Fatal(err)
	}
	err := Save(p, Config{Repo: "/e"})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err = %v, want a symlink refusal", err)
	}
	if data, _ := os.ReadFile(target); string(data) != "repo: /elsewhere\n" {
		t.Errorf("target = %q, want it unchanged", data)
	}
	if got := names(t, p); !reflect.DeepEqual(got, []string{"config.yml"}) {
		t.Errorf("folder = %v, want only the link", got)
	}
}

func TestSaveRefusesBadConfig(t *testing.T) {
	p := testPaths(t)
	if err := Save(p, Config{Repo: "dotfiles"}); err == nil {
		t.Fatal("Save accepted a relative repo")
	}
	if _, err := os.Stat(p.File()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat after refused save = %v, want no file", err)
	}
}

func TestSaveFailedRenameLeavesNoTemp(t *testing.T) {
	p := testPaths(t)
	writeConfig(t, p, "repo: /d\n")
	old := rename
	rename = func(string, string) error { return errors.New("disk on fire") }
	t.Cleanup(func() { rename = old })
	err := Save(p, Config{Repo: "/e"})
	if err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Fatalf("err = %v, want the rename error", err)
	}
	if got := names(t, p); !reflect.DeepEqual(got, []string{"config.yml"}) {
		t.Errorf("folder = %v, want only config.yml", got)
	}
	if got := readConfig(t, p); got != "repo: /d\n" {
		t.Errorf("file = %q, want it unchanged", got)
	}
}

func TestSaveRefusesConfigInsideRepo(t *testing.T) {
	folder := func(t *testing.T, path string) string {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	link := func(t *testing.T, target, name string) string {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
		return name
	}
	cases := []struct {
		name string
		// setup makes the folders for one case; it returns the repo as written and the config folder.
		setup   func(t *testing.T, home string) (repo, config string)
		refused bool
	}{
		{"config folder inside the repo", func(t *testing.T, home string) (string, string) {
			repo := folder(t, filepath.Join(home, "dotfiles"))
			return repo, filepath.Join(repo, "andre")
		}, true},
		{"config folder is the repo", func(t *testing.T, home string) (string, string) {
			repo := folder(t, filepath.Join(home, "dotfiles"))
			return repo, repo
		}, true},
		{"config folder not made yet, under the repo", func(t *testing.T, home string) (string, string) {
			repo := folder(t, filepath.Join(home, "dotfiles"))
			return repo, filepath.Join(repo, "new", "andre")
		}, true},
		{"config folder reached through a link into the repo", func(t *testing.T, home string) (string, string) {
			repo := folder(t, filepath.Join(home, "dotfiles"))
			return repo, filepath.Join(link(t, repo, filepath.Join(home, "link")), "andre")
		}, true},
		{"repo reached through a link", func(t *testing.T, home string) (string, string) {
			repo := folder(t, filepath.Join(home, "dotfiles"))
			return link(t, repo, filepath.Join(home, "link")), filepath.Join(repo, "andre")
		}, true},
		{"config folder next to the repo", func(t *testing.T, home string) (string, string) {
			return folder(t, filepath.Join(home, "dotfiles")), filepath.Join(home, "andre")
		}, false},
		// A repo that does not exist cannot contain the config folder.
		{"repo does not exist yet", func(t *testing.T, home string) (string, string) {
			return filepath.Join(home, "dotfiles"), filepath.Join(home, "dotfiles", "andre")
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			repo, config := c.setup(t, p.Home)
			p.Config = config
			err := Save(p, Config{Repo: repo})
			if !c.refused {
				if err != nil {
					t.Fatalf("Save: %v, want it to write", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "inside the repo") {
				t.Fatalf("err = %v, want a refusal for a config folder inside the repo", err)
			}
			if _, statErr := os.Stat(p.File()); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("stat after refused save = %v, want no config.yml", statErr)
			}
		})
	}
}

func TestSaveKeepsCommentsWhenSettingsGo(t *testing.T) {
	cases := []struct {
		name string
		text string
		c    Config
		want string
	}{
		{"header stays on top when its key goes", "# header\nprofile: work\nrepo: /d\n", Config{Repo: "/d"},
			"# header\nrepo: /d\n"},
		{"comments of a removed key move to the next key", "repo: /d\n# about profile\nprofile: work # the laptop\ntheme: nord\n",
			Config{Repo: "/d", Theme: "nord"}, "repo: /d\n# about profile\n# the laptop\ntheme: nord\n"},
		{"comments after the last key go to the end", "repo: /d\nprofile: work\n# icons: unicode\n",
			Config{Repo: "/d"}, "repo: /d\n# icons: unicode\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			writeConfig(t, p, c.text)
			if err := Save(p, c.c); err != nil {
				t.Fatal(err)
			}
			if got := readConfig(t, p); got != c.want {
				t.Errorf("file = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSaveKeepsCommentsOfKeptExtras(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		extras []string
		want   string
	}{
		{"block list gains an item", "repo: /d\nextras:\n  - btop # keep\n", []string{"btop", "tmux", "nvim"},
			"repo: /d\nextras:\n  - btop # keep\n  - tmux\n  - nvim\n"},
		{"block list loses an item, the others keep their comments", "repo: /d\nextras:\n  - btop\n  - tmux # keep\n", []string{"tmux", "nvim"},
			"repo: /d\nextras:\n  - tmux # keep\n  - nvim\n"},
		{"a removed item's comment moves to the next one", "repo: /d\nextras:\n  # for the studio\n  - btop\n  - tmux\n", []string{"tmux"},
			"repo: /d\nextras:\n  # for the studio\n  - tmux\n"},
		{"the last item goes, with a key after the list", "repo: /d\nextras: # my extras\n  - btop\n  - tmux # keep\ntheme: nord\n", nil,
			"repo: /d\nextras: [] # my extras\n# keep\ntheme: nord\n"},
		{"the last item goes, at the end of the file", "repo: /d\nextras: # my extras\n  # why\n  - tmux # keep\n", nil,
			"repo: /d\nextras: [] # my extras\n# why\n# keep\n"},
		{"flow list keeps its style", "repo: /d\nextras: [btop, tmux] # keep\n", []string{"tmux", "nvim"},
			"repo: /d\nextras: [tmux, nvim] # keep\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			writeConfig(t, p, c.text)
			if err := Save(p, Config{Repo: "/d", Extras: c.extras, Theme: themeIn(c.text)}); err != nil {
				t.Fatal(err)
			}
			if got := readConfig(t, p); got != c.want {
				t.Errorf("file = %q, want %q", got, c.want)
			}
		})
	}
}

// themeIn keeps the theme of a case that has one, so that Save changes only the extras.
func themeIn(text string) string {
	if strings.Contains(text, "theme: nord") {
		return "nord"
	}
	return ""
}

func TestLoadAndSaveRefuseAliasesAndMerges(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string // part of the error
	}{
		{"alias, which needs its anchor", "theme: &t nord\nprofile: *t\nrepo: /d\n", "anchor &t is not supported"},
		{"anchor", "repo: &r /d\n", "anchor &r is not supported"},
		{"merge key", "<<: {profile: work}\nrepo: /d\n", "merge key << is not supported"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			writeConfig(t, p, c.text)
			if _, err := Load(p); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Load: err = %v, want it to contain %q", err, c.want)
			}
			if err := Save(p, Config{Repo: "/e"}); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Save: err = %v, want it to contain %q", err, c.want)
			}
			if got := readConfig(t, p); got != c.text {
				t.Errorf("file = %q, want it unchanged", got)
			}
		})
	}
}

func TestEncodeRefusesTextThatReadsBackAsOther(t *testing.T) {
	doc := newDoc()
	setScalar(doc.Content[0], "repo", "/d")
	// The document says /d; a Config that says /e must not be written.
	if _, err := encode("config.yml", doc, nil, Config{Repo: "/e"}); err == nil || !strings.Contains(err.Error(), "would read back as other settings") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if got, err := encode("config.yml", doc, nil, Config{Repo: "/d"}); err != nil || string(got) != "repo: /d\n" {
		t.Errorf("encode = %q, %v, want repo: /d", got, err)
	}
}

func TestSaveRefusesLinkedConfigIntoRepo(t *testing.T) {
	// repo makes a folder that is a dotfiles repo, marked by mark.
	repo := func(t *testing.T, path, mark string) string {
		t.Helper()
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if mark == ".git" {
			if err := os.Mkdir(filepath.Join(path, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(filepath.Join(path, mark), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cases := []struct {
		name    string
		setup   func(t *testing.T, p *Paths) // makes folders under p.Home and may change p.Config
		refused bool
	}{
		{"config folder reached through a link into a git repo", func(t *testing.T, p *Paths) {
			old := repo(t, filepath.Join(p.Home, "old"), ".git")
			if err := os.MkdirAll(filepath.Join(old, ".config"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(old, ".config"), filepath.Join(p.Home, ".config")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"config folder reached through a link into an andre repo", func(t *testing.T, p *Paths) {
			old := repo(t, filepath.Join(p.Home, "old"), "andre.yml")
			if err := os.Symlink(old, filepath.Join(p.Home, ".config")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"config folder outside the home, reached through a link into a repo", func(t *testing.T, p *Paths) {
			old := repo(t, filepath.Join(p.Home, "old"), ".git")
			link := filepath.Join(t.TempDir(), "cfg")
			if err := os.Symlink(old, link); err != nil {
				t.Fatal(err)
			}
			p.Config = filepath.Join(link, "andre")
		}, true},
		{"config folder reached through a link to a folder with no repo", func(t *testing.T, p *Paths) {
			plain := filepath.Join(p.Home, "plain")
			if err := os.MkdirAll(filepath.Join(plain, ".config"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(plain, ".config"), filepath.Join(p.Home, ".config")); err != nil {
				t.Fatal(err)
			}
		}, false},
		// Without a link, a home that is itself a repo is fine: config.yml is not in it.
		{"home is a git repo and no link is involved", func(t *testing.T, p *Paths) {
			repo(t, p.Home, ".git")
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := testPaths(t)
			c.setup(t, &p)
			err := Save(p, Config{Repo: "/e"})
			if !c.refused {
				if err != nil {
					t.Fatalf("Save: %v, want it to write", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "is a dotfiles repo") {
				t.Fatalf("err = %v, want a refusal naming the repo", err)
			}
			if _, statErr := os.Stat(filepath.Join(p.Config, "config.yml")); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("stat after refused save = %v, want no config.yml", statErr)
			}
		})
	}
}

// TestCheckWritable: the place is checked before the repo is there, and nothing is made.
func TestCheckWritable(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(t *testing.T, p Paths)
		repo string
		want string // part of the error; "" is none
	}{
		{"a normal place", func(*testing.T, Paths) {}, "~/dotfiles", ""},
		{"inside a repo that is still to be made", func(*testing.T, Paths) {}, "~/.config", "is inside the repo"},
		{"through a link into another repo", func(t *testing.T, p Paths) {
			old := filepath.Join(p.Home, "old")
			if err := os.MkdirAll(filepath.Join(old, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(old, filepath.Join(p.Home, ".config")); err != nil {
				t.Fatal(err)
			}
		}, "~/dotfiles", "is a dotfiles repo"},
		{"config.yml is a link", func(t *testing.T, p Paths) {
			if err := os.MkdirAll(p.Config, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/nowhere", p.File()); err != nil {
				t.Fatal(err)
			}
		}, "~/dotfiles", "is a symlink"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			p := Paths{Home: home, Config: filepath.Join(home, ".config", "andre"), State: filepath.Join(home, "state")}
			c.do(t, p)
			err := CheckWritable(p, c.repo)
			if (err == nil) != (c.want == "") || (err != nil && !strings.Contains(err.Error(), c.want)) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
			if _, err := os.Lstat(filepath.Join(home, "dotfiles")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the repo was made: %v", err)
			}
		})
	}
}
