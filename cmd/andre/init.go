package main

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"
	"strings"

	"andre/internal/app"
	"andre/internal/repo"
)

func (c *cli) init(args []string) int {
	var o app.InitOptions
	f := flag.NewFlagSet("init", flag.ContinueOnError)
	f.StringVar(&o.Clone, "clone", "", "")
	f.StringVar(&o.Remote, "remote", "", "")
	f.StringVar(&o.Profile, "profile", "", "")
	f.BoolVar(&o.Force, "force", false, "")
	var dry bool
	f.BoolVar(&dry, "dry-run", false, "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) > 1 {
		return c.usage("init [folder] [--clone url | --remote url] [--profile name] [--force] [--dry-run]")
	}
	if len(names) == 1 {
		o.Folder = names[0]
	}
	var rep app.InitReport
	var err error
	if dry {
		rep, err = c.app.PlanInit(context.Background(), o)
	} else {
		rep, err = c.app.Init(context.Background(), o)
	}
	if err != nil {
		return c.fail(err)
	}
	var profiles []string
	packages := 0
	if r := rep.Repo; r != nil {
		packages = len(r.Packages)
		for _, p := range r.Profiles {
			profiles = append(profiles, p.Name)
		}
	} else if !rep.Unknown { // a dry run of a new repo: the starter file has one profile
		profiles = []string{rep.Config.Profile}
	}
	c.out = &initOut{How: rep.How, Repo: rep.Dir, Config: c.app.Paths.File(), Profile: rep.Config.Profile, Packages: packages,
		Profiles: orEmpty(profiles), Added: orEmpty(rep.Added), Uncovered: orEmpty(rep.Uncovered), Forgot: orEmpty(rep.Forgot),
		Linked: orEmpty(rep.Linked), Leftover: orEmpty(rep.Leftover), Clashing: orEmpty(rep.Clashing), DryRun: rep.DryRun, Unknown: rep.Unknown, Clone: rep.Clone}
	c.initText(rep, packages, profiles)
	return exitOK
}

// initText says what init did, or with a dry run what it would do: the same lines, in the future
// tense, and then that nothing was changed.
func (c *cli) initText(rep app.InitReport, packages int, profiles []string) {
	dry := rep.DryRun
	path := c.path(rep.Dir)
	switch {
	case dry && rep.Unknown:
		fmt.Fprintf(c.stdout, "Would clone %s into %s. Its packages are only known after that.\n", plain(rep.Clone), path)
		if rep.Config.Profile != "" {
			fmt.Fprintf(c.stdout, "Whether it has the profile %s is only known after that too.\n", rep.Config.Profile)
		}
	case dry && rep.How == app.Created:
		fmt.Fprintf(c.stdout, "Would make a new repo in %s, with: %s.\n", path, strings.Join(rep.Added, ", "))
	case dry && rep.Repo == nil:
		fmt.Fprintf(c.stdout, "Would open %s, a new git repo, with: %s.\n", path, strings.Join(rep.Added, ", "))
	case dry:
		fmt.Fprintf(c.stdout, "Would open %s: %s, %s.\n", path, count(packages, "package"), count(len(profiles), "profile"))
	default:
		what := "New repo in"
		switch rep.How {
		case app.Cloned:
			what = "Cloned into"
		case app.Opened:
			what = "Opened"
		}
		fmt.Fprintf(c.stdout, "%s %s: %s, %s.\n", what, path, count(packages, "package"), count(len(profiles), "profile"))
		if rep.How != app.Created && len(rep.Added) > 0 {
			fmt.Fprintf(c.stdout, "It was a new git repo, so it got: %s.\n", strings.Join(rep.Added, ", "))
		}
	}
	if len(rep.Uncovered) > 0 {
		fmt.Fprintf(c.stdout, "Your .gitignore %s and does not cover all secrets. Add to it: %s\n",
			tense(dry, "would stay as it is", "stays as it is"), strings.Join(rep.Uncovered, "  "))
	}
	fmt.Fprintf(c.stdout, "This machine %s set up in %s. No links %s.\n",
		tense(dry, "would be", "is"), c.path(c.app.Paths.File()), tense(dry, "would be made", "were made"))

	if len(rep.Forgot) > 0 {
		fmt.Fprintf(c.stdout, "%s, as they were for the old repo in %s: %s.\n",
			tense(dry, "Would forget", "Forgotten"), plain(rep.OldRepo), strings.Join(rep.Forgot, ", "))
	}

	if len(rep.Linked) > 0 {
		fmt.Fprintf(c.stdout, "Already linked in this home: %s.\n", count(len(rep.Linked), "package"))
	}
	if len(rep.Leftover) > 0 && dry { // no commands: they would work on the setup of now
		fmt.Fprintf(c.stdout, "Would not be in the profile or the extras of this machine: %s.\n", strings.Join(rep.Leftover, ", "))
	} else if len(rep.Leftover) > 0 {
		fmt.Fprintf(c.stdout, "Not in the profile or the extras of this machine: %s.\n", strings.Join(rep.Leftover, ", "))
		fmt.Fprintf(c.stdout, "First, to keep them as extras: andre stow %s\n", strings.Join(rep.Leftover, " "))
		switch {
		case rep.Config.Profile != "":
			fmt.Fprintln(c.stdout, "andre stow without a name removes the links of those you do not keep.")
		case len(profiles) > 0:
			fmt.Fprintln(c.stdout, "andre use removes the links of those that are not in the profile or the extras.")
		}
	}
	if len(rep.Clashing) > 0 {
		fmt.Fprintf(c.stdout, "Linked, but a package of the profile has the same file, so andre stow replaces it: %s.\n", strings.Join(rep.Clashing, ", "))
	}
	switch {
	case dry && len(rep.Added) > 0:
		fmt.Fprintf(c.stdout, "Its profile %s would be active here.\n", rep.Config.Profile)
	case dry:
	case len(rep.Added) > 0:
		fmt.Fprintf(c.stdout, "Its profile %s is active here. Next: import your files with andre, or add a folder per app, list them in %s and run andre stow\n",
			rep.Config.Profile, c.path(filepath.Join(rep.Dir, repo.File)))
	case rep.Config.Profile != "":
		fmt.Fprintln(c.stdout, "Next: andre stow")
	case len(profiles) > 0:
		fmt.Fprintf(c.stdout, "Next: andre use <profile> (%s)\n", strings.Join(profiles, ", "))
	case len(rep.Leftover) == 0:
		fmt.Fprintln(c.stdout, "Next: andre stow <package>")
	}
	if dry {
		fmt.Fprintln(c.stdout, "Nothing was changed.")
	}
}

// tense is now, or would when the run is a dry one.
func tense(dry bool, would, now string) string {
	if dry {
		return would
	}
	return now
}
