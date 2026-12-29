package main

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	"andre/internal/app"
)

func (c *cli) move(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("move", flag.ContinueOnError)
	o.addPlan(f)
	from := f.String("from", "", "")
	to := f.String("to", "", "")
	paths, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(paths) == 0 || *to == "" {
		return c.usage("move <path...> [--from <package>] --to <package> [--dry-run] [--yes] [--plan <id>]")
	}
	full, err := c.fullPaths(paths)
	if err != nil {
		return c.fail(err)
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) {
		name, files, err := c.app.Lookup(s, full, *from)
		if err != nil {
			return nil, lookupErr(err, "--from")
		}
		return c.app.MoveFiles(s, name, *to, rels(files))
	})
}

func (c *cli) takeOut(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("take-out", flag.ContinueOnError)
	o.addPlan(f)
	pkg := f.String("package", "", "")
	paths, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(paths) == 0 {
		return c.usage("take-out <path...> [--package <name>] [--dry-run] [--yes] [--plan <id>]")
	}
	full, err := c.fullPaths(paths)
	if err != nil {
		return c.fail(err)
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) {
		name, files, err := c.app.Lookup(s, full, *pkg)
		if err != nil {
			return nil, lookupErr(err, "--package")
		}
		return c.app.TakeOut(s, name, rels(files))
	})
}

// fix goes on with a stopped rename or move of a package, or takes the copies of a stopped import
// out. Without a package, it is the only stopped change; with several, it names them and stops.
func (c *cli) fix(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("fix", flag.ContinueOnError)
	o.add(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) > 1 {
		return c.usage("fix [package] [--dry-run] [--yes] [--plan <id>] [--conflicts=repo|mine|skip]")
	}
	s, err := c.readable()
	if err != nil {
		return c.fail(err)
	}
	stops, err := stoppedFor(s, names)
	if err != nil {
		return c.fail(err)
	}
	if len(stops) == 0 {
		c.out = newChangeOut()
		fmt.Fprintln(c.stdout, "Nothing was stopped.")
		return exitOK
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) {
		stops, err := stoppedFor(s, names)
		if err != nil {
			return nil, err
		}
		p := stops[0]
		if n := len(stops) - 1; n > 0 {
			fmt.Fprintf(c.stdout, "%s of %s waits after this one: run andre fix again.\n", count(n, "more change"), plain(p.Package))
		}
		if p.Kind == app.KindImport {
			fmt.Fprintf(c.stdout, "Takes the copies of the stopped import out of %s.\n", plain(p.Package))
			return c.app.DropImport(s, p.Package)
		}
		fmt.Fprintf(c.stdout, "Goes on with the stopped change of %s.\n", plain(p.Package))
		return c.app.Finish(s, p)
	})
}

// stoppedFor is the stopped changes that fix can go on with: those of the package named, or all of
// them. In more than one package it is an error that names them. Fix does the first one of the package.
func stoppedFor(s *app.Snapshot, names []string) ([]app.Problem, error) {
	var out []app.Problem
	var pkgs []string
	for _, p := range s.Problems {
		if (p.Kind == app.KindStopped || p.Kind == app.KindImport) && (len(names) == 0 || p.Package == names[0]) {
			out = append(out, p)
			if !slices.Contains(pkgs, p.Package) {
				pkgs = append(pkgs, p.Package)
			}
		}
	}
	switch {
	case len(pkgs) > 1:
		return nil, fmt.Errorf("%s were stopped, in %s: name one with andre fix <package>, or finish them in the TUI (andre)",
			count(len(out), "change"), strings.Join(pkgs, ", "))
	case len(out) == 0 && len(names) == 1:
		return nil, errors.New("nothing of " + plain(names[0]) + " was stopped")
	}
	return out, nil
}
