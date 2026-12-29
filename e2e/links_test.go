//go:build e2e

package e2e

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"andre/e2e/world"
	"andre/internal/link"
)

// TestFreshLinksAreWhatStowMakes links each package alone into an empty home, once with andre
// and once with stow, and compares every link and folder.
func TestFreshLinksAreWhatStowMakes(t *testing.T) {
	w := newWorld(t, "synced")
	repo := w.Repo(world.Workbench)
	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	packages := 0
	for _, e := range entries {
		if !e.IsDir() || e.Name()[0] == '.' {
			continue
		}
		packages++
		t.Run(e.Name(), func(t *testing.T) {
			homes := map[string]string{}
			for _, by := range []string{"andre", "stow"} {
				homes[by] = filepath.Join(w.Dir, "homes", by+"-"+e.Name())
				if err := os.Mkdir(homes[by], 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if out, code := on(t, w, world.Workbench, "stow", "--no-folding", "-d", repo, "-t", homes["stow"], e.Name()); code != 0 {
				t.Fatalf("stow: exit %d\n%s", code, out)
			}

			scan, err := link.Scan(homes["andre"], repo, []link.Package{{Name: e.Name(), Dir: filepath.Join(repo, e.Name())}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := link.NewPlan(homes["andre"], repo, scan, link.Wish{Want: []string{e.Name()}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := link.Apply(homes["andre"], plan, link.Options{State: t.TempDir()}); err != nil {
				t.Fatal(err)
			}

			got, want := linksIn(t, homes["andre"]), linksIn(t, homes["stow"])
			if len(want) < 2 || !maps.Equal(got, want) {
				t.Errorf("andre made %v\nstow made %v", got, want)
			}
		})
	}
	if packages < 10 {
		t.Errorf("only %d packages compared", packages)
	}
}

// linksIn lists a home by path: where each link leads, or "folder".
func linksIn(t *testing.T, home string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		what := "folder"
		if !d.IsDir() {
			if what, err = os.Readlink(path); err != nil {
				return err
			}
		}
		rel, err := filepath.Rel(home, path)
		out[rel] = what
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestLinksWhereTheRepoIsInASharedFolder has the repo in a folder of the home that packages use
// too: stow still climbs to the home first and goes down from there.
func TestLinksWhereTheRepoIsInASharedFolder(t *testing.T) {
	w := newWorld(t, "synced")
	for _, c := range []struct {
		repo string
		want map[string]string
	}{
		{".config/dot", map[string]string{".rc": ".config/dot/p/.rc", ".config/x": "../.config/dot/p/.config/x", ".local/bin/t": "../../.config/dot/p/.local/bin/t"}},
		{".local/share/dot", map[string]string{".rc": ".local/share/dot/p/.rc", ".config/x": "../.local/share/dot/p/.config/x", ".local/bin/t": "../../.local/share/dot/p/.local/bin/t"}},
	} {
		t.Run(c.repo, func(t *testing.T) {
			made := map[string]map[string]string{}
			for _, by := range []string{"andre", "stow"} {
				home := filepath.Join(w.Dir, "homes", by+"-"+filepath.Base(filepath.Dir(c.repo)))
				repo := filepath.Join(home, c.repo)
				for rel := range c.want {
					file := filepath.Join(repo, "p", rel)
					if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if by == "stow" {
					if out, code := on(t, w, world.Workbench, "stow", "--no-folding", "-d", repo, "-t", home, "p"); code != 0 {
						t.Fatalf("stow: exit %d\n%s", code, out)
					}
				} else {
					scan, err := link.Scan(home, repo, []link.Package{{Name: "p", Dir: filepath.Join(repo, "p")}}, nil)
					if err != nil {
						t.Fatal(err)
					}
					plan, err := link.NewPlan(home, repo, scan, link.Wish{Want: []string{"p"}})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := link.Apply(home, plan, link.Options{State: t.TempDir()}); err != nil {
						t.Fatal(err)
					}
				}
				made[by] = map[string]string{}
				for rel := range c.want {
					to, err := os.Readlink(filepath.Join(home, rel))
					if err != nil {
						t.Fatal(err)
					}
					made[by][rel] = to
				}
			}
			if !maps.Equal(made["andre"], c.want) || !maps.Equal(made["stow"], c.want) {
				t.Errorf("andre made %v\nstow made %v\nwant %v", made["andre"], made["stow"], c.want)
			}
		})
	}
}

// TestStowsLinksAreOurs has stow make the links, with and without linked folders, in homes and
// repos that are reached through links. andre takes each for its own and can remove it.
func TestStowsLinksAreOurs(t *testing.T) {
	w := newWorld(t, "synced")
	for _, c := range []struct {
		name, home, repo string
		links            map[string]string // made first
	}{
		{"plain", "home", "home/dot", nil},
		{"outside", "home", "srv/dot", nil},
		{"linked-home", "home", "home/dot", map[string]string{"home": "disk/users/me"}},
		{"linked-home-outside", "home", "srv/dot", map[string]string{"home": "disk/users/me"}},
		{"linked-parent", "home/me", "home/me/dot", map[string]string{"home": "usr/home"}},
		{"linked-both", "var/me", "var/dot", map[string]string{"var": "private/var"}},
		{"linked-repo", "home", "home/dot", map[string]string{"home/dot": "../srv/real"}},
		{"linked-repo-outside", "home", "srv/dot", map[string]string{"srv/dot": "real"}},
	} {
		for _, folding := range []string{"--no-folding", "--verbose=0"} { // the second is stow as it comes
			t.Run(c.name+folding, func(t *testing.T) {
				base := filepath.Join(w.Dir, "homes", c.name+folding)
				for at, to := range c.links {
					at = filepath.Join(base, at)
					if err := os.MkdirAll(filepath.Join(filepath.Dir(at), to), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(to, at); err != nil {
						t.Fatal(err)
					}
				}
				home, repo := filepath.Join(base, c.home), filepath.Join(base, c.repo)
				for _, rel := range []string{".rc", ".config/x/one", ".config/x/two"} {
					file := filepath.Join(repo, "p", rel)
					if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.MkdirAll(home, 0o755); err != nil {
					t.Fatal(err)
				}
				if out, code := on(t, w, world.Workbench, "stow", folding, "-d", repo, "-t", home, "p"); code != 0 {
					t.Fatalf("stow: exit %d\n%s", code, out)
				}
				scan, err := link.Scan(home, repo, []link.Package{{Name: "p", Dir: filepath.Join(repo, "p")}}, nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range scan.Files {
					want := link.Linked
					if f.Rel != ".rc" && folding != "--no-folding" {
						want = link.Folded
					}
					if f.State != want || f.Foreign {
						t.Errorf("%s: %v, foreign %v, want %v of andre", f.Rel, f.State, f.Foreign, want)
					}
				}
				plan, err := link.NewPlan(home, repo, scan, link.Wish{Drop: []string{"p"}})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := link.Apply(home, plan, link.Options{State: t.TempDir()}); err != nil {
					t.Fatal(err)
				}
				for _, at := range []string{".rc", ".config/x/one"} {
					if _, err := os.Lstat(filepath.Join(home, at)); !os.IsNotExist(err) {
						t.Errorf("%s is still there: %v", at, err)
					}
				}
			})
		}
	}
}
