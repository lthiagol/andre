package main

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"time"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/machine"
)

// The colours of status, by what they say.
const (
	good = "32"
	warn = "33"
	bad  = "31"
)

func (c *cli) status(args []string) int {
	names, code, ok := c.parse(flag.NewFlagSet("status", flag.ContinueOnError), args)
	if !ok {
		return code
	}
	if len(names) > 0 {
		return c.usage("status")
	}
	s, err := c.app.Load(context.Background())
	if err != nil {
		return c.fail(err)
	}
	c.out = c.statusJSON(s)
	if !s.SetUp {
		return c.fail(fmt.Errorf("%w: run andre init, or andre init --clone <url>", machine.ErrNoConfig))
	}

	paint := func(_, text string) string { return text }
	if isTerminal(c.stdout) && c.getenv("NO_COLOR") == "" && c.getenv("TERM") != "dumb" {
		paint = func(colour, text string) string { return "\x1b[" + colour + "m" + text + "\x1b[0m" }
	}
	state := paint(good, "in sync")
	if !s.InSync {
		state = paint(warn, "out of sync")
	}
	profile := s.Config.Profile
	if profile == "" {
		profile = "none, choose one with andre use <profile>"
		if len(s.Repo.Profiles) == 0 {
			profile = "none, and the repo has none: add one to andre.yml, or link packages by name with andre stow <package>"
		}
	}
	fmt.Fprintf(c.stdout, "profile  %s\nstate    %s\n", profile, state)

	width := 0
	for _, p := range s.Packages {
		if p.Here != "" {
			width = max(width, len([]rune(p.Name)))
		}
	}
	if width > 0 {
		fmt.Fprintln(c.stdout)
	}
	for _, p := range s.Packages {
		if p.Here == "" {
			continue
		}
		mark, word, colour := packageMark(p)
		tally := fmt.Sprintf("%d/%d", p.Linked, len(p.Files))
		fmt.Fprintf(c.stdout, "%s %-*s  %-13s  %-5s  %s\n", paint(colour, mark), width, p.Name, word, tally, p.Here)
	}

	if len(s.Problems) > 0 {
		fmt.Fprintln(c.stdout, "\nproblems")
	}
	for _, p := range s.Problems {
		var about []string
		if p.Package != "" {
			about = append(about, p.Package)
		}
		if p.Path != "" {
			about = append(about, c.path(p.Path))
		}
		line := plain(problemText(p))
		if len(about) > 0 {
			line = strings.Join(about, "  ") + ": " + line
		}
		fmt.Fprintf(c.stdout, "  %s  %s\n", paint(problemColour(p.Kind), fmt.Sprintf("%-8s", p.Kind)), line)
	}
	fmt.Fprintf(c.stdout, "\ngit      %s\n", gitLine(s))
	if r := s.Reminder(time.Now()); r != "" {
		fmt.Fprintf(c.stdout, "sync     %s\n", plain(r))
	}
	if !s.InSync {
		return exitNo
	}
	return exitOK
}

// statusJSON is what status says, as data for --json.
func (c *cli) statusJSON(s *app.Snapshot) *statusOut {
	o := &statusOut{SetUp: s.SetUp, InSync: s.InSync, Profile: s.Config.Profile, Extras: orEmpty(s.Config.Extras),
		Config: c.app.Paths.File(), Packages: []jsonPackage{}, Profiles: []jsonProfile{}, Problems: []jsonProblem{}}
	if s.Repo != nil {
		o.Repo, o.PackagesDir = s.Repo.Root, s.Repo.PackagesDir
	}
	for _, p := range s.Packages {
		o.Packages = append(o.Packages, packageJSON(p))
	}
	for _, p := range s.Profiles {
		jp := jsonProfile{Name: p.Name, Active: p.Active, Packages: []string{}}
		for _, e := range p.Entries {
			jp.Packages = append(jp.Packages, e.Package)
		}
		switch {
		case p.Err != nil:
			jp.Error = p.Err.Error()
		case p.Clash != nil:
			jp.Error = p.Clash.Error()
		}
		o.Profiles = append(o.Profiles, jp)
	}
	for _, p := range s.Problems {
		o.Problems = append(o.Problems, jsonProblem{Kind: p.Kind, Package: p.Package, Path: p.Path, Text: problemText(p)})
	}
	g := s.Git
	o.Git = jsonGit{Repo: g.Repo, Branch: g.Branch, Upstream: g.Upstream, Ahead: g.Ahead, Behind: g.Behind, Busy: g.Busy, Changes: len(g.Changes)}
	if !s.Waiting.Last.IsZero() {
		o.Git.LastSync = s.Waiting.Last.Format(time.RFC3339)
	}
	if s.GitErr != nil {
		o.Git.Error = s.GitErr.Error()
	}
	return o
}

// problemText is the text of a problem, for people and for --json. A stopped rename, move or import
// is ended by andre fix, which names its package.
func problemText(p app.Problem) string {
	if p.Kind == app.KindStopped || p.Kind == app.KindImport {
		return p.Text + ", with andre fix " + p.Package
	}
	return p.Text
}

// packageMark is how a package shows: a mark, a word and a colour.
func packageMark(p app.Package) (mark, word, colour string) {
	switch {
	case p.State == link.Conflict:
		return "✗", "conflict", bad
	case p.State == link.Linked:
		return "✓", "linked", good
	case p.State == link.Folded:
		return "◐", "folded", warn
	case p.Partial():
		return "◐", "partly linked", warn
	}
	return "○", "not linked", warn
}

func problemColour(kind string) string {
	switch kind {
	case app.KindProfile, app.KindStopped, app.KindImport, app.KindClash, app.KindGone, app.KindConflict:
		return bad
	}
	return warn
}

func gitLine(s *app.Snapshot) string {
	g := s.Git
	switch {
	case s.GitErr != nil:
		return plain(s.GitErr.Error())
	case !g.Repo:
		return "not a git repo"
	}
	branch := g.Branch
	if branch == "" {
		branch = "no branch"
	}
	parts := []string{plain(branch)}
	if g.Busy != "" {
		parts = append(parts, "a "+g.Busy+" is not finished")
	}
	if g.Upstream == "" {
		parts = append(parts, "no upstream")
	}
	if g.Ahead > 0 {
		parts = append(parts, fmt.Sprintf("ahead %d", g.Ahead))
	}
	if g.Behind > 0 {
		parts = append(parts, fmt.Sprintf("behind %d", g.Behind))
	}
	if n := len(g.Changes); n > 0 {
		parts = append(parts, count(n, "changed file"))
	} else {
		parts = append(parts, "clean")
	}
	return strings.Join(parts, ", ")
}
