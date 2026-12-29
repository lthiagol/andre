package app

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/repo"
)

// worldTree is everything in the world: the homes, the repos with their .git, the config and the
// state. A file is its mode and bytes, a link its target.
func worldTree(t *testing.T, w world.World) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(w.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(w.Dir, path)
		switch {
		case d.IsDir():
			out[rel] = "folder"
		case d.Type()&fs.ModeSymlink != 0:
			dest, err := os.Readlink(path)
			out[rel] = "-> " + dest
			return err
		default:
			fi, err := d.Info()
			if err != nil {
				return err
			}
			data, err := os.ReadFile(path)
			out[rel] = fmt.Sprintf("%v %q", fi.Mode(), data)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestInitPlanAgreesWithInit: for each kind of folder, a dry run and init say the same: the same
// error, or the same report. The dry run changes nothing in the world, not even the state folder.
func TestInitPlanAgreesWithInit(t *testing.T) {
	ctx := context.Background()
	home := func(w world.World, name string) string { return filepath.Join(w.Home(world.Workbench), name) }
	for _, c := range []struct {
		name, scenario string
		setup          func(t *testing.T, w world.World, a App)
		o              func(w world.World) InitOptions
		how            string // the How of the dry run and of init
		err            string // the error of both, when they refuse
	}{
		{"missing folder", "empty", nil, func(world.World) InitOptions { return InitOptions{} }, Created, ""},
		{"empty folder", "empty", func(t *testing.T, w world.World, a App) {
			if err := os.Mkdir(home(w, "dotfiles"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, func(world.World) InitOptions { return InitOptions{} }, Created, ""},
		{"a fresh git repo", "empty", func(t *testing.T, w world.World, a App) {
			if err := a.Git.Init(ctx, home(w, "dotfiles"), ""); err != nil {
				t.Fatal(err)
			}
		}, func(world.World) InitOptions { return InitOptions{} }, Opened, ""},
		{"a fresh git repo with a README and a .gitignore", "empty", func(t *testing.T, w world.World, a App) {
			if err := a.Git.Init(ctx, home(w, "dotfiles"), ""); err != nil {
				t.Fatal(err)
			}
			write(t, home(w, "dotfiles/README.md"), "hi\n")
			write(t, home(w, "dotfiles/.gitignore"), "*.log\n")
		}, func(world.World) InitOptions { return InitOptions{} }, Opened, ""},
		{"a stow repo without andre.yml", "empty", func(t *testing.T, w world.World, a App) {
			write(t, home(w, "dotfiles/vim/.vimrc"), "set nu\n")
		}, func(world.World) InitOptions { return InitOptions{} }, Opened, ""},
		{"an andre repo, set up already, with --force", "synced", nil,
			func(world.World) InitOptions { return InitOptions{Force: true} }, Opened, ""},
		{"an andre repo with links, another profile with --force", "synced", nil,
			func(world.World) InitOptions { return InitOptions{Profile: "server", Force: true} }, Opened, ""},
		{"an andre repo in another folder, with --force", "synced", nil,
			func(world.World) InitOptions { return InitOptions{Folder: "~/old-dotfiles", Force: true} }, Opened, ""},
		{"set up already, without --force", "synced", nil,
			func(world.World) InitOptions { return InitOptions{} }, "", "already set up with ~/dotfiles"},
		{"the home", "empty", nil, func(world.World) InitOptions { return InitOptions{Folder: "~"} }, "", "is your home"},
		{"a folder with other things", "empty", func(t *testing.T, w world.World, a App) {
			write(t, home(w, "stuff/note.txt"), "mine\n")
		}, func(world.World) InitOptions { return InitOptions{Folder: "~/stuff"} }, "", "holds no packages"},
		{"a clone", "empty", nil,
			func(w world.World) InitOptions { return InitOptions{Clone: w.Remote()} }, Cloned, ""},
		{"a clone into a folder with a file", "empty", func(t *testing.T, w world.World, a App) {
			write(t, home(w, "dotfiles/note.txt"), "mine\n")
		}, func(w world.World) InitOptions { return InitOptions{Clone: w.Remote()} }, "", "is not empty: choose an empty or new folder"},
		{"a new repo with a remote", "empty", nil,
			func(w world.World) InitOptions { return InitOptions{Remote: w.Remote()} }, Created, ""},
		{"an unknown profile of a new repo", "empty", nil,
			func(world.World) InitOptions { return InitOptions{Profile: "nope"} }, "", `"nope"`},
		{"an unknown profile of an andre repo", "synced", nil,
			func(world.World) InitOptions { return InitOptions{Profile: "nope", Force: true} }, "", `"nope"`},
		{"a dangling link", "empty", func(t *testing.T, w world.World, a App) {
			if err := os.Symlink("gone", home(w, "dotfiles")); err != nil {
				t.Fatal(err)
			}
		}, func(world.World) InitOptions { return InitOptions{} }, "", "gone"},
		{"a clone over a dangling link", "empty", func(t *testing.T, w world.World, a App) {
			if err := os.Symlink("gone", home(w, "dotfiles")); err != nil {
				t.Fatal(err)
			}
		}, func(w world.World) InitOptions { return InitOptions{Clone: w.Remote()} }, "", "gone"},
		{"the state folder in the repo", "empty", func(t *testing.T, w world.World, a App) {
			write(t, home(w, ".local/vim/.vimrc"), "set nu\n")
		}, func(world.World) InitOptions { return InitOptions{Folder: "~/.local"} }, "", "is in the repo"},
		{"a clone URL that is a flag", "empty", nil,
			func(world.World) InitOptions { return InitOptions{Clone: "-x"} }, "", "starts with -"},
		{"a remote that is a flag", "empty", nil,
			func(world.World) InitOptions { return InitOptions{Remote: "-x"} }, "", "starts with -"},
		{"a URL as folder", "empty", nil,
			func(world.World) InitOptions { return InitOptions{Folder: "https://example.com/x/y"} }, "", "that is a URL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.scenario)
			a := appOn(t, w, world.Workbench)
			if c.setup != nil {
				c.setup(t, w, a)
			}
			o := c.o(w)
			before := worldTree(t, w)
			plan, planErr := a.PlanInit(ctx, o)
			sameTree(t, "the dry run", before, worldTree(t, w))
			rep, err := a.Init(ctx, o)
			if (planErr == nil) != (err == nil) || planErr != nil && planErr.Error() != err.Error() {
				t.Fatalf("the dry run says %v, init says %v", planErr, err)
			}
			if planErr != nil {
				if c.err == "" || !strings.Contains(planErr.Error(), c.err) {
					t.Fatalf("error %v, want %q", planErr, c.err)
				}
				return
			}
			if c.err != "" {
				t.Fatalf("no error, want %q", c.err)
			}
			if !plan.DryRun || plan.How != c.how || rep.How != c.how || plan.Dir != rep.Dir {
				t.Fatalf("dry run %+v, init %+v, want how %s", plan, rep, c.how)
			}
			if plan.Unknown {
				return // a clone: init knows the packages, the dry run says it cannot
			}
			equal(t, "added", plan.Added, rep.Added)
			equal(t, "uncovered", plan.Uncovered, rep.Uncovered)
			if plan.OldRepo != rep.OldRepo {
				t.Errorf("old repo: dry run %q, init %q", plan.OldRepo, rep.OldRepo)
			}
			equal(t, "forgot", plan.Forgot, rep.Forgot)
			equal(t, "linked", plan.Linked, rep.Linked)
			equal(t, "leftover", plan.Leftover, rep.Leftover)
			equal(t, "clashing", plan.Clashing, rep.Clashing)
			if !reflect.DeepEqual(plan.Config, rep.Config) {
				t.Errorf("config: dry run %+v, init %+v", plan.Config, rep.Config)
			}
			if plan.Repo != nil {
				equal(t, "packages", plan.Repo.Packages, rep.Repo.Packages)
				equal(t, "profiles", repoProfiles(plan.Repo), repoProfiles(rep.Repo))
			}
		})
	}
}

// repoProfiles lists the profiles of a repo by name, in file order.
func repoProfiles(r *repo.Repo) []string {
	var out []string
	for _, p := range r.Profiles {
		out = append(out, p.Name)
	}
	return out
}

// TestInitPlanKeepsPasswordsOut: a clone's URL is shown without its user name and password.
func TestInitPlanKeepsPasswordsOut(t *testing.T) {
	a := appOn(t, newWorld(t, "empty"), world.Workbench)
	for url, want := range map[string]string{"https://me:pass@example.com/x/y.git": "https://example.com/x/y.git",
		"me:pass@example.com/x/y.git": "example.com/x/y.git"} {
		rep, err := a.PlanInit(context.Background(), InitOptions{Clone: url})
		if err != nil || rep.Clone != want || !rep.Unknown {
			t.Errorf("clone %q, unknown %v, err %v", rep.Clone, rep.Unknown, err)
		}
	}
}

// A dry run of a clone says what the old setup loses, and which profile was asked for.
func TestInitPlanOfACloneForgets(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	o := InitOptions{Folder: "~/dd", Clone: w.Remote(), Profile: "server", Force: true}
	plan, err := a.PlanInit(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := a.Init(t.Context(), o)
	if err != nil || len(rep.Forgot) == 0 {
		t.Fatalf("%v, %+v", err, rep)
	}
	equal(t, "forgot", plan.Forgot, rep.Forgot)
	if plan.OldRepo != rep.OldRepo || !reflect.DeepEqual(plan.Config, rep.Config) {
		t.Errorf("dry run %+v, init %+v", plan, rep)
	}
}

// Both refuse a place that cannot be written, each in its own words, and a machine without git.
func TestInitPlanRefusesWhatCannotBeMade(t *testing.T) {
	locked := func(name string) func(t *testing.T, a *App) {
		return func(t *testing.T, a *App) {
			if os.Getuid() == 0 {
				t.Skip("root writes everywhere")
			}
			dir := filepath.Join(a.Paths.Home, name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
		}
	}
	for _, c := range []struct {
		name, folder string
		setup        func(t *testing.T, a *App)
	}{
		{"the parent", "~/ro/dotfiles", locked("ro")},
		{"the state folder", "~/dotfiles", locked(".local/state")},
		{"the config folder", "~/dotfiles", locked(".config/andre")},
		{"no git", "~/dotfiles", func(t *testing.T, a *App) { a.Git.Env = []string{"PATH=" + t.TempDir()} }},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := appOn(t, newWorld(t, "empty"), world.Workbench)
			c.setup(t, &a)
			if _, err := a.PlanInit(t.Context(), InitOptions{Folder: c.folder}); err == nil {
				t.Error("the dry run says yes")
			}
			if _, err := a.Init(t.Context(), InitOptions{Folder: c.folder}); err == nil {
				t.Error("init says yes: the test shows nothing")
			}
		})
	}
}
