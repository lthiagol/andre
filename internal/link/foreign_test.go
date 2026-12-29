package link

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// D16: links through a folder of the repo that is on another disk are the user's, also when that
// disk is not mounted.
func TestALinkThroughAnUnmountedFolderIsNotOurs(t *testing.T) {
	for _, mounted := range []bool{true, false} {
		f := newFixture(t)
		usb := filepath.Join(f.base, "usb")
		if mounted {
			mustWrite(t, filepath.Join(usb, "work/.rc"), "work\n")
			mustWrite(t, filepath.Join(usb, "work/.config/w/y"), "work\n")
		}
		mustWrite(t, filepath.Join(f.root, "new/.rc"), "new\n")
		mustWrite(t, filepath.Join(f.root, "new/.config/w/y"), "new\n")
		mustLink(t, filepath.Join(f.root, "work"), filepath.Join(usb, "work"))
		mustLink(t, filepath.Join(f.home, ".workrc"), "../dotfiles/work/.workrc")
		mustLink(t, filepath.Join(f.home, ".rc"), "../dotfiles/work/.rc")
		mustLink(t, filepath.Join(f.home, ".config/w"), "../../dotfiles/work/.config/w")
		p := planFor(t, f.home, f.root, Wish{Want: []string{"new"}})
		wantSteps(t, p)
		var asked []string
		for _, c := range p.Conflicts {
			asked = append(asked, c.File.Rel)
			if c.File.Ours {
				t.Errorf("mounted %v: %s is ours", mounted, c.File.Rel)
			}
		}
		if !slices.Equal(asked, []string{".config/w/y", ".rc"}) {
			t.Errorf("mounted %v: asked about %v", mounted, asked)
		}
	}
}

// D16: a file of a package that is itself a dead link is there, so a link to it is not stale.
func TestALinkToADeadPackageLinkIsNotStale(t *testing.T) {
	f := newFixture(t)
	mustLink(t, filepath.Join(f.root, "other/.dead"), "/nowhere/else")
	mustLink(t, filepath.Join(f.home, ".dead"), "../dotfiles/other/.dead")
	if res := f.scan(t); len(res.Stale) != 0 {
		t.Errorf("stale = %+v", res.Stale)
	}
}

// own is a home whose user reaches package files through links of their own: ~/.bashrc by ~/mybash,
// ~/.config/nvim by ~/nvim, and ~/.vimrc through ~/app, a link to the package.
func own(t *testing.T) (home, root string) {
	t.Helper()
	home = filepath.Join(t.TempDir(), "home")
	root = filepath.Join(home, "dot")
	for _, rel := range []string{".bashrc", ".vimrc", ".config/nvim/init", ".config/nvim/lua/x"} {
		mustWrite(t, filepath.Join(root, "app", rel), rel+"\n")
	}
	mustLink(t, filepath.Join(home, "mybash"), "dot/app/.bashrc")
	mustLink(t, filepath.Join(home, ".bashrc"), "mybash")
	mustLink(t, filepath.Join(home, "nvim"), "dot/app/.config/nvim")
	mustLink(t, filepath.Join(home, ".config/nvim"), "../nvim")
	mustLink(t, filepath.Join(home, "app"), "dot/app")
	mustLink(t, filepath.Join(home, ".vimrc"), "app/.vimrc")
	return home, root
}

// D17: dropping the package leaves the user's own links, and says why.
func TestTheUsersOwnLinksAreLeft(t *testing.T) {
	for _, copyOut := range []bool{false, true} {
		home, root := own(t)
		before := tree(t, home, true)
		p := planFor(t, home, root, Wish{Drop: []string{"app"}, CopyOut: copyOut})
		wantSteps(t, p)
		var left []string
		for _, f := range p.Left {
			if !f.Foreign {
				t.Errorf("%s is not foreign", f.Rel)
			}
			left = append(left, f.Rel+": "+f.Why)
		}
		if want := []string{".bashrc: a link to mybash", ".config/nvim/init: a link to ../nvim", ".config/nvim/lua/x: a link to ../nvim", ".vimrc: a link to app/.vimrc"}; !slices.Equal(left, want) || len(p.Conflicts) != 0 {
			t.Errorf("left %q, want %q; conflicts %v", left, want, p.Conflicts)
		}
		mustApply(t, home, p, t.TempDir())
		sameTree(t, tree(t, home, true), before)
	}
}

// D17: a wanted file that is there is fine; the user's folder link goes only after a yes, with a
// backup. A file of another package in that folder has the same one question.
func TestTheUsersFolderLinkIsAskedAbout(t *testing.T) {
	for _, c := range []struct {
		answer Answer
		noSwap bool
	}{{KeepRepo, false}, {KeepRepo, true}, {Skip, false}} {
		t.Run(c.answer.String(), func(t *testing.T) {
			home, root := own(t)
			mustWrite(t, filepath.Join(root, "more/.config/nvim/more"), "more\n")
			want := tree(t, home, false)
			w := Wish{Want: []string{"more", "app"}}
			p := planFor(t, home, root, w)
			wantSteps(t, p)
			folder := filepath.Join(home, ".config/nvim")
			if len(p.Conflicts) != 1 {
				t.Fatalf("conflicts %+v", p.Conflicts)
			}
			if got := p.Conflicts[0].File; got != (File{Package: "app", Rel: ".config/nvim", Source: filepath.Join(root, "app/.config/nvim"),
				Target: folder, State: Folded, At: folder, Foreign: true, Why: "a link to ../nvim"}) {
				t.Errorf("asked about %+v", got)
			}
			if got := p.Allowed(0); !slices.Equal(got, []Answer{KeepRepo, Skip}) || p.Ready() {
				t.Errorf("allowed %v, ready %v", got, p.Ready())
			}
			answerAll(t, p, c.answer)
			state := t.TempDir()
			rep, err := Apply(home, p, Options{State: state, Now: now, noSwap: c.noSwap})
			if err != nil {
				t.Fatal(err)
			}
			if c.answer == Skip {
				if len(rep.Skipped) != 1 || len(rep.Done) != 0 {
					t.Errorf("report %+v", rep)
				}
				sameTree(t, tree(t, home, false), want)
				return
			}
			want[".config/nvim"], want[".config/nvim/lua"] = "drwxr-xr-x", "drwxr-xr-x"
			want[".config/nvim/init"] = "-> ../../dot/app/.config/nvim/init"
			want[".config/nvim/lua/x"] = "-> ../../../dot/app/.config/nvim/lua/x"
			want[".config/nvim/more"] = "-> ../../dot/more/.config/nvim/more"
			sameTree(t, tree(t, home, false), want)
			if len(rep.Done) != 1 || rep.Done[0].Kind != KindBackUp || len(rep.Done[0].Inside) != 3 {
				t.Errorf("done %+v", rep.Done)
			}
			if got := tree(t, rep.Backup, false)["home/.config/nvim"]; got != "-> ../nvim" {
				t.Errorf("the backup is %q", got)
			}
			if p := planFor(t, home, root, w); !p.Empty() {
				t.Errorf("still to do: %v, %+v", told(p), p.Conflicts)
			}
		})
	}
}

// D17: a dead link by way of the user's own link is the user's too.
func TestADeadLinkThroughTheUsersLinkIsNotStale(t *testing.T) {
	home, root := own(t)
	mustLink(t, filepath.Join(home, ".gone"), "app/.gone")
	mustLink(t, filepath.Join(home, ".ours"), "dot/app/.ours")
	res, err := Scan(home, root, packagesIn(root, "app"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stale) != 1 || res.Stale[0].Path != filepath.Join(home, ".ours") {
		t.Errorf("stale = %+v", res.Stale)
	}
}

// layouts are the ways to have a home and a repo: home and repo are the paths that andre is given,
// and links are made first.
var layouts = []struct {
	name, home, repo string
	links            map[string]string
}{
	{"the repo in the home", "home", "home/dot", nil},
	{"the repo outside", "home", "srv/dot", nil},
	{"the repo in a folder that packages use", "home", "home/.config/dot", nil},
	{"the home is a link", "home", "home/dot", map[string]string{"home": "disk/users/me"}},
	{"the home is a link, the repo outside", "home", "srv/dot", map[string]string{"home": "disk/users/me"}},
	{"the folder of the home is a link", "home/me", "home/me/dot", map[string]string{"home": "usr/home"}},
	{"the folder of all is a link", "var/me", "var/dot", map[string]string{"var": "private/var"}},
	{"the repo is a link in the home", "home", "home/dot", map[string]string{"home/dot": "../srv/real"}},
	{"the repo is a link outside", "home", "srv/dot", map[string]string{"srv/dot": "real"}},
}

// Every way to write a link into the repo counts as ours in every layout: as stow does, as andre
// did before (both ends resolved), and with the full path, as given and resolved.
func TestLinksOfStowAndOlderAndreAreOurs(t *testing.T) {
	for _, l := range layouts {
		t.Run(l.name, func(t *testing.T) {
			base := t.TempDir()
			for at, to := range l.links {
				at = filepath.Join(base, at)
				mustMkdirAll(t, filepath.Join(filepath.Dir(at), to))
				mustLink(t, at, to)
			}
			home, repo := filepath.Join(base, l.home), filepath.Join(base, l.repo)
			rel := ".config/app/rc"
			mustWrite(t, filepath.Join(repo, "app", rel), "x\n")
			mustMkdirAll(t, filepath.Join(home, ".config/app"))
			real := func(path string) string {
				t.Helper()
				out, err := filepath.EvalSymlinks(path)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			// Both a link to the file and one to its folder.
			for _, at := range []string{rel, ".config/app"} {
				target, source := filepath.Join(home, at), filepath.Join(repo, "app", at)
				older, err := filepath.Rel(real(filepath.Dir(target)), real(source))
				if err != nil {
					t.Fatal(err)
				}
				down, err := filepath.Rel(real(home), real(source))
				if err != nil {
					t.Fatal(err)
				}
				stow := strings.Repeat("../", strings.Count(at, "/")) + down
				for _, text := range []string{stow, older, source, real(source)} {
					if err := os.RemoveAll(target); err != nil {
						t.Fatal(err)
					}
					mustLink(t, target, text)
					p := planFor(t, home, repo, Wish{Drop: []string{"app"}})
					if got := told(p); len(got) != 1 || !strings.HasPrefix(got[0], "remove "+at) || len(p.Left) != 0 {
						t.Errorf("%s -> %s: steps %v, left %+v", at, text, got, p.Left)
					}
				}
			}
		})
	}
}
