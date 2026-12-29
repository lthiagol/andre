package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"andre/e2e/world"
	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/machine"
)

// planCase is an import that PlanImport plans, and that ImportPlanned then makes: copied are the
// files that it copies, links whether the home files become links, and use where the package goes.
type planCase struct {
	name     string
	scenario string
	prepare  func(t *testing.T, w world.World)
	src      importer.Source
	chosen   []string
	pkg      string
	o        ImportOptions
	copied   []string
	links    bool
	use      string
}

var planCases = []planCase{
	{name: "one file into a new package of the profile", src: fromHome, chosen: []string{".inputrc"}, pkg: "readline",
		copied: []string{".inputrc"}, links: true, use: UseProfile},
	{name: "a copy only, into the profile", src: fromHome, chosen: []string{".inputrc"}, pkg: "readline",
		o: ImportOptions{CopyOnly: true, Profile: "workbench"}, copied: []string{".inputrc"}, use: UseProfile},
	{name: "a copy only is used nowhere, when nothing else is asked", src: fromHome, chosen: []string{".inputrc"}, pkg: "readline",
		o: ImportOptions{CopyOnly: true}, copied: []string{".inputrc"}, use: UseNowhere},
	{name: "an extra", src: fromHome, chosen: []string{".inputrc"}, pkg: "btop",
		o: ImportOptions{Extra: true}, copied: []string{".inputrc"}, links: true, use: UseExtra},
	{name: "a folder of the old repo, as an extra, with junk left out", src: oldRepo("vim"), chosen: []string{"."}, pkg: "vim",
		o: ImportOptions{Extra: true}, copied: []string{".vimrc"}, links: true, use: UseExtra},
	{name: "a file of the old repo into a package the profile has", src: oldRepo("vim"), chosen: []string{".vimrc"}, pkg: "nvim",
		copied: []string{".vimrc"}, links: true, use: UseNowhere},
	{name: "a file that was a link to the old repo", scenario: "links", src: oldRepo("vim"), chosen: []string{".vimrc"}, pkg: "vim",
		copied: []string{".vimrc"}, links: true, use: UseProfile},
	{name: "a package that was there, but empty, goes into the profile", prepare: func(t *testing.T, w world.World) {
		folder(t, filepath.Join(w.Repo(world.Workbench), "readline"))
	}, src: fromHome, chosen: []string{".inputrc"}, pkg: "readline", o: ImportOptions{Profile: "workbench"},
		copied: []string{".inputrc"}, links: true, use: UseProfile},
	{name: "a file in a repo of its own is only copied", prepare: func(t *testing.T, w world.World) {
		folder(t, filepath.Join(w.Home(world.Workbench), "proj", ".git"))
		write(t, filepath.Join(w.Home(world.Workbench), "proj", "x"), "x\n")
	}, src: fromHome, chosen: []string{"proj/x"}, pkg: "proj",
		copied: []string{"proj/x"}, links: false, use: UseNowhere},
	{name: "a file in a repo of its own, into a package that is used here", prepare: func(t *testing.T, w world.World) {
		folder(t, filepath.Join(w.Home(world.Workbench), "proj", ".git"))
		write(t, filepath.Join(w.Home(world.Workbench), "proj", "x"), "x\n")
	}, src: fromHome, chosen: []string{"proj/x"}, pkg: "bash",
		copied: []string{"proj/x"}, links: false, use: UseNowhere},
	{name: "a package that came to this machine with the rest of it", prepare: func(t *testing.T, w world.World) {
		write(t, filepath.Join(w.Repo(world.Workbench), "vim", ".vimrc-extra"), "extra\n")
	}, src: oldRepo("vim"), chosen: []string{".vimrc"}, pkg: "vim", o: ImportOptions{Extra: true},
		copied: []string{".vimrc"}, links: true, use: UseExtra},
}

// app is the app on workbench of the world of x, which prepare has changed.
func (x planCase) app(t *testing.T) App {
	t.Helper()
	scenario := x.scenario
	if scenario == "" {
		scenario = "synced"
	}
	w := newWorld(t, scenario)
	if x.prepare != nil {
		x.prepare(t, w)
	}
	return appOn(t, w, world.Workbench)
}

// planned makes the plan of x and checks that the tree is the same after it.
func (x planCase) planned(t *testing.T, a App) *ImportPlan {
	t.Helper()
	s := load(t, a)
	before := snap(t, a)
	p, err := a.PlanImport(context.Background(), s, x.src, x.chosen, x.pkg, x.o)
	if err != nil {
		t.Fatal(err)
	}
	sameTree(t, "after the plan", before, snap(t, a))
	return p
}

// TestPlanImportWritesNothing: a plan changes nothing, and says what the import then does.
func TestPlanImportWritesNothing(t *testing.T) {
	for _, x := range planCases {
		t.Run(x.name, func(t *testing.T) {
			a := x.app(t)
			p := x.planned(t, a)
			if !p.Ready || p.Package != x.pkg || p.Use != x.use || p.Links != x.links {
				t.Errorf("ready %v, package %s, use %s, links %v; want use %s, links %v", p.Ready, p.Package, p.Use, p.Links, x.use, x.links)
			}
			if got := toCopyRels(p); !slices.Equal(got, x.copied) {
				t.Errorf("copies %q, want %q", got, x.copied)
			}
		})
	}
}

// TestPlanImportIsImport: the files that the plan copies are the ones Import copies, and the home
// files are links after it, or real files when the plan is a copy only.
func TestPlanImportIsImport(t *testing.T) {
	for _, x := range planCases {
		t.Run(x.name, func(t *testing.T) {
			a := x.app(t)
			p := x.planned(t, a)
			c, copied, err := a.ImportPlanned(context.Background(), load(t, a), p)
			if err == nil && (!slices.Equal(c.Notes, p.Change.Notes) || !slices.Equal(c.Repo, p.Change.Repo) || !slices.Equal(c.Saves(), p.Change.Saves())) {
				t.Errorf("the plan says %q %q %q, the import %q %q %q", p.Change.Notes, p.Change.Repo, p.Change.Saves(), c.Notes, c.Repo, c.Saves())
			}
			apply(t, a, c, err)
			if !slices.Equal(copied, x.copied) {
				t.Errorf("Import copied %q, the plan says %q", copied, x.copied)
			}
			for _, rel := range x.copied {
				fi, err := os.Lstat(filepath.Join(a.Paths.Home, rel))
				if err != nil {
					t.Fatal(err)
				}
				if linked := fi.Mode()&os.ModeSymlink != 0; linked != x.links {
					t.Errorf("%s is a link: %v, the plan says %v", rel, linked, x.links)
				}
			}
		})
	}
}

// toCopyRels lists the files of a plan that are copied.
func toCopyRels(p *ImportPlan) []string {
	var out []string
	for _, it := range p.Items {
		if it.Verdict == importer.ToCopy {
			out = append(out, it.Rel)
		}
	}
	return out
}

// TestPlanImportSecrets: a file that may be a secret is in the plan, and the import refuses it until
// the plan allows it. Then it is copied, and the ID of the plan says it was allowed.
func TestPlanImportSecrets(t *testing.T) {
	a := appOn(t, newWorld(t, "secret"), world.Workbench)
	p := (planCase{src: fromHome, chosen: []string{".config/demo/.env"}, pkg: "demo"}).planned(t, a)
	if len(p.Secrets) != 1 || !p.Ready {
		t.Fatalf("secrets %d, ready %v: want 1 and ready", len(p.Secrets), p.Ready)
	}
	before := snap(t, a)
	if _, _, err := a.ImportPlanned(context.Background(), load(t, a), p); !errors.Is(err, importer.ErrSecret) {
		t.Fatalf("without a yes: %v, want ErrSecret", err)
	}
	sameTree(t, "refused", before, snap(t, a))

	refused := p.ID()
	p.Allow()
	if p.ID() == refused {
		t.Errorf("allowing the secrets did not change the ID")
	}
	c, copied, err := a.ImportPlanned(context.Background(), load(t, a), p)
	apply(t, a, c, err)
	if !slices.Equal(copied, []string{".config/demo/.env"}) {
		t.Errorf("copied %q", copied)
	}
}

// TestPlanImportDiffers: a file that the package has with other content is refused, and the
// package keeps its own.
func TestPlanImportDiffers(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	repoFile := filepath.Join(w.Repo(world.Workbench), "readline", ".inputrc")
	write(t, repoFile, "the repo's\n")
	p := (planCase{src: fromHome, chosen: []string{".inputrc", "Documents"}, pkg: "readline"}).planned(t, a)
	var refused []string
	for _, it := range p.Items {
		if it.Verdict == importer.Refuse {
			refused = append(refused, it.Rel+": "+it.Why)
		}
	}
	if want := []string{".inputrc: the package has another version, which stays"}; !slices.Equal(refused, want) {
		t.Fatalf("refused %q, want %q", refused, want)
	}
	// The package is not here, so its link plan asks about the home's file, which stays as it is.
	c, copied, err := a.ImportPlanned(context.Background(), load(t, a), p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.Plan.Conflicts {
		if err := c.Plan.Answer(i, link.Skip); err != nil {
			t.Fatal(err)
		}
	}
	apply(t, a, c, nil)
	if !slices.Equal(copied, []string{"Documents/notes.txt"}) {
		t.Errorf("copied %q", copied)
	}
	if got := mustRead(t, repoFile); got != "the repo's\n" {
		t.Errorf("the package's file is %q", got)
	}
	if fi, err := os.Lstat(filepath.Join(a.Paths.Home, ".inputrc")); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the home's .inputrc is not a real file: %v, %v", fi, err)
	}
}

// TestPlanImportRefusals: what cannot be planned is refused with the reason, and nothing is written.
func TestPlanImportRefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		pkg  string
		o    ImportOptions
		want string
	}{
		{"a profile and an extra", "btop", ImportOptions{Profile: "workbench", Extra: true}, "not both"},
		{"an extra that only copies", "btop", ImportOptions{Extra: true, CopyOnly: true}, "only copies"},
		{"a profile that is not the active one", "btop", ImportOptions{Profile: "server"}, "server is not the active profile"},
		{"an extra for a package that the profile brings", "nvim", ImportOptions{Extra: true}, "nvim is used here already, through profile base"},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			s := load(t, a)
			before := snap(t, a)
			if _, err := a.PlanImport(context.Background(), s, fromHome, []string{".inputrc"}, c.pkg, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			sameTree(t, "refused", before, snap(t, a))
		})
	}
}

// TestPlanImportID: the ID is the same for the same state, and another after any change of what it
// is made from: the originals, the package, andre.yml, config.yml, the options.
func TestPlanImportID(t *testing.T) {
	plan := func(t *testing.T, a App, o ImportOptions) *ImportPlan {
		t.Helper()
		p, err := a.PlanImport(context.Background(), load(t, a), fromHome, []string{".inputrc"}, "readline", o)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name   string
		change func(t *testing.T, w world.World, a App)
		o      ImportOptions
	}{
		{name: "the same state", change: func(*testing.T, world.World, App) {}},
		{name: "the original is edited", change: func(t *testing.T, w world.World, a App) {
			write(t, filepath.Join(a.Paths.Home, ".inputrc"), "a longer text\n")
		}},
		{name: "the package gets the file", change: func(t *testing.T, w world.World, a App) {
			write(t, filepath.Join(w.Repo(world.Workbench), "readline", ".inputrc"), "the same\n")
		}},
		{name: "andre.yml is edited", change: func(t *testing.T, w world.World, a App) {
			write(t, filepath.Join(w.Repo(world.Workbench), "andre.yml"), mustRead(t, filepath.Join(w.Repo(world.Workbench), "andre.yml"))+"# a note\n")
		}},
		{name: "config.yml is edited", change: func(t *testing.T, w world.World, a App) {
			setConfig(t, a, func(c *machine.Config) { c.Extras = []string{"btop"} })
		}},
		{name: "a copy only", change: func(*testing.T, world.World, App) {}, o: ImportOptions{CopyOnly: true}},
		{name: "an extra", change: func(*testing.T, world.World, App) {}, o: ImportOptions{Extra: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "synced")
			a := appOn(t, w, world.Workbench)
			base := plan(t, a, ImportOptions{})
			if again := plan(t, a, ImportOptions{}); again.ID() != base.ID() {
				t.Fatalf("planned twice: %s, then %s", base.ID(), again.ID())
			}
			was := base.ID() // before the change: an ID looks at the disk
			c.change(t, w, a)
			after := plan(t, a, c.o)
			if same := after.ID() == was; same != (c.name == "the same state") {
				t.Errorf("the ID is %s, was %s: same %v", after.ID(), was, same)
			}
		})
	}
}

// TestPlanImportQuestions: a file that comes from another folder, and that the home has with other
// content, is a question of the review: the plan names it, and the link asks which to keep.
func TestPlanImportQuestions(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	write(t, filepath.Join(a.Paths.Home, ".vimrc"), "mine\n")
	p := (planCase{src: oldRepo("vim"), chosen: []string{".vimrc"}, pkg: "nvim"}).planned(t, a)
	if x := p.Change.Plan.Conflicts; len(x) != 1 || x[0].File.Rel != ".vimrc" || !x[0].CanKeepMine {
		t.Fatalf("the plan has %d conflicts, want the one of .vimrc", len(x))
	}
	c, _, err := a.ImportPlanned(context.Background(), load(t, a), p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Plan.Conflicts) != 1 || c.Plan.Conflicts[0].File.Rel != ".vimrc" {
		t.Errorf("the review has %d conflicts, want the one of .vimrc", len(c.Plan.Conflicts))
	}
	for i := range c.Plan.Conflicts {
		c.Plan.Answer(i, link.Skip)
	}
	apply(t, a, c, nil)
	if got := mustRead(t, filepath.Join(a.Paths.Home, ".vimrc")); got != "mine\n" {
		t.Errorf("the home's .vimrc is %q", got)
	}
}

// during is a context that does something once a file is there: while an import copies.
type during struct {
	context.Context
	path string
	do   func() error
}

func (d *during) Err() error {
	if exists(d.path) && d.do != nil {
		do := d.do
		d.do = nil
		return do()
	}
	return nil
}

// TestImportPlannedTakesTheCopiesOut: when the home changes while the files are copied, or the import
// is stopped, no copy stays.
func TestImportPlannedTakesTheCopiesOut(t *testing.T) {
	for _, stop := range []bool{false, true} {
		w := newWorld(t, "synced")
		a := appOn(t, w, world.Workbench)
		mine := filepath.Join(a.Paths.Home, ".vimrc")
		write(t, mine, "mine\n")
		p := (planCase{src: oldRepo("vim"), chosen: []string{".vimrc"}, pkg: "nvim"}).planned(t, a)
		if err := p.Change.Plan.Answer(0, link.KeepRepo); err != nil {
			t.Fatal(err)
		}
		copied := filepath.Join(w.Repo(world.Workbench), "nvim/.vimrc")
		want := link.ErrChanged
		ctx := &during{context.Background(), copied, func() error { write(t, mine, "mine, edited\n"); return nil }}
		if stop {
			want = context.Canceled
			ctx.do = func() error { return context.Canceled }
		}
		if _, _, err := a.ImportPlanned(ctx, load(t, a), p); !errors.Is(err, want) {
			t.Errorf("stop %v: %v, want %v", stop, err, want)
		}
		if exists(copied) {
			t.Errorf("stop %v: the copy stayed", stop)
		}
	}
}

// TestPlanImportOfLinks: originals and folders that are links. The plan says what the import then
// finds, or ImportPlanned would refuse it.
func TestPlanImportOfLinks(t *testing.T) {
	for _, c := range []struct {
		name    string
		file    string // in ~/from
		prepare func(t *testing.T, home string)
		steps   int
		ask     []string // the answers that the one conflict allows
	}{
		{name: "the original is a link, the home has other content", file: ".abc", prepare: func(t *testing.T, home string) {
			write(t, filepath.Join(home, ".abc"), "mine\n")
		}, ask: []string{"keep repo", "keep mine", "skip"}},
		{name: "the original is a link, the home has the same content", file: ".abc", prepare: func(t *testing.T, home string) {
			write(t, filepath.Join(home, ".abc"), "text\n")
		}, steps: 1},
		{name: "the folder in the home is a link to elsewhere", file: ".config/abc/f", prepare: func(t *testing.T, home string) {
			folder(t, filepath.Join(home, "elsewhere"))
			if err := os.Symlink(filepath.Join(home, "elsewhere"), filepath.Join(home, ".config/abc")); err != nil {
				t.Fatal(err)
			}
		}, ask: []string{"skip"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := appOn(t, newWorld(t, "synced"), world.Workbench)
			from := filepath.Join(a.Paths.Home, "from")
			write(t, filepath.Join(from, "real"), "text\n")
			at := filepath.Join(from, c.file)
			folder(t, filepath.Dir(at))
			if err := os.Symlink(filepath.Join(from, "real"), at); err != nil {
				t.Fatal(err)
			}
			c.prepare(t, a.Paths.Home)
			p := (planCase{src: importer.Source{Dir: from}, chosen: []string{c.file}, pkg: "abc", o: ImportOptions{Extra: true}}).planned(t, a)
			plan := p.Change.Plan
			var ask []string
			for i := range plan.Conflicts {
				for _, x := range plan.Allowed(i) {
					ask = append(ask, x.String())
				}
				if err := plan.Answer(i, link.Skip); err != nil {
					t.Fatal(err)
				}
			}
			if len(plan.Steps) != c.steps || !slices.Equal(ask, c.ask) {
				t.Errorf("%d steps, answers %q; want %d and %q", len(plan.Steps), ask, c.steps, c.ask)
			}
			ch, _, err := a.ImportPlanned(context.Background(), load(t, a), p)
			apply(t, a, ch, err)
		})
	}
}

// TestImportWhereADeadLinkLeads: the home has a link that led to the package's file, or its folder,
// before that was gone. The copy makes it right again, and the import is not refused for it.
func TestImportWhereADeadLinkLeads(t *testing.T) {
	for _, c := range []struct{ name, file, link, text string }{
		{"a relative link", ".q", ".q", "dotfiles/q/.q"},
		{"an absolute link", ".q", ".q", "ROOT/q/.q"},
		{"a link over another link", ".q", ".q", "HOME/.via"},
		{"a linked folder", ".config/q/f", ".config/q", "../dotfiles/q/.config/q"},
	} {
		for _, there := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, package there %v", c.name, there), func(t *testing.T) {
				w := newWorld(t, "synced")
				a := appOn(t, w, world.Workbench)
				if there {
					folder(t, filepath.Join(w.Repo(world.Workbench), "q"))
				}
				from := filepath.Join(a.Paths.Home, "from")
				folder(t, filepath.Dir(filepath.Join(from, c.file)))
				write(t, filepath.Join(from, c.file), "text\n")
				text := strings.NewReplacer("ROOT", w.Repo(world.Workbench), "HOME", a.Paths.Home).Replace(c.text)
				for at, to := range map[string]string{c.link: text, ".via": "dotfiles/q/.q"} {
					if err := os.Symlink(to, filepath.Join(a.Paths.Home, at)); err != nil {
						t.Fatal(err)
					}
				}
				p := (planCase{src: importer.Source{Dir: from}, chosen: []string{c.file}, pkg: "q", o: ImportOptions{Extra: true}}).planned(t, a)
				for i := range p.Change.Plan.Conflicts {
					if err := p.Change.Plan.Answer(i, link.KeepRepo); err != nil {
						t.Fatal(err)
					}
				}
				ch, _, err := a.ImportPlanned(context.Background(), load(t, a), p)
				apply(t, a, ch, err)
				if got := mustRead(t, filepath.Join(a.Paths.Home, c.file)); got != "text\n" {
					t.Errorf("the home has %q", got)
				}
				if s := load(t, a); s.pkg("q").State != link.Linked {
					t.Errorf("q is %v", s.pkg("q").State)
				}
			})
		}
	}
}

// TestImportStopsAtItsLinks: ctrl+c while the links are made puts everything back, also when the
// package goes into the profile.
func TestImportStopsAtItsLinks(t *testing.T) {
	w := newWorld(t, "synced")
	a := appOn(t, w, world.Workbench)
	for _, name := range []string{"1", "2", "3"} {
		folder(t, filepath.Join(a.Paths.Home, "many"))
		write(t, filepath.Join(a.Paths.Home, "many", name), name)
	}
	before := mustRead(t, filepath.Join(w.Repo(world.Workbench), "andre.yml"))
	p := (planCase{src: fromHome, chosen: []string{"many"}, pkg: "many", o: ImportOptions{Profile: "workbench"}}).planned(t, a)
	c, _, err := a.ImportPlanned(context.Background(), load(t, a), p)
	if err != nil {
		t.Fatal(err)
	}
	stop, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.Stop = stop
	rep, err := a.Apply(c, func(done, total int, _ link.Step) { cancel() })
	if err == nil || len(rep.Done) != 0 || mustRead(t, filepath.Join(w.Repo(world.Workbench), "andre.yml")) != before {
		t.Errorf("%v, %d links stay", err, len(rep.Done))
	}
}
