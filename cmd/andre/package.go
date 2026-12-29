package main

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	"andre/internal/app"
	"andre/internal/machine"
)

// packagesOut is the object of package list: every package of the repo.
type packagesOut struct {
	jsonHead
	Packages []jsonPackage `json:"packages"`
}

// packageShowOut is the object of package show: the package, with each of its files.
type packageShowOut struct {
	jsonHead
	Packages []jsonPackageShow `json:"packages"`
}

type jsonPackageShow struct {
	jsonPackage
	FileStates []jsonFileState `json:"file_states"`
}

// jsonFileState is one file of a package: its place in the home, its place in the repo, and its state.
type jsonFileState struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	State  string `json:"state"`
}

// packageJSON is a package for --json. A package without files has no state: the zero State is not a word for it.
func packageJSON(p app.Package) jsonPackage {
	jp := jsonPackage{Name: p.Name, Here: p.Here, In: orEmpty(p.In), Linked: p.Linked, Files: len(p.Files)}
	if len(p.Files) > 0 {
		jp.State = p.State.String()
	}
	return jp
}

// subcommand runs the one of subs that args starts with. Without one, or with another, it is a usage error.
// -h prints the help, as for any command.
func (c *cli) subcommand(name, words string, args []string, subs map[string]func([]string) int) int {
	if len(args) > 0 && slices.Contains([]string{"-h", "-help", "--help"}, args[0]) {
		fmt.Fprint(c.helpOut, help)
		c.helped = true
		return exitOK
	}
	if len(args) == 0 {
		return c.usage(name + " " + words)
	}
	run, ok := subs[args[0]]
	if !ok {
		return c.usage(name + " " + words)
	}
	c.sub = name + " " + args[0] // what --json names the command
	return run(args[1:])
}

func (c *cli) packageCmd(args []string) int {
	return c.subcommand("package", "list|show|new|rename|delete", args, map[string]func([]string) int{
		"list": c.packageList, "show": c.packageShow, "new": c.packageNew, "rename": c.packageRename, "delete": c.packageDelete,
	})
}

// readable loads this machine for a command that only reads it. Like status, it needs a machine that is set up.
func (c *cli) readable() (*app.Snapshot, error) {
	s, err := c.app.Load(context.Background())
	if err != nil {
		return nil, err
	}
	if !s.SetUp {
		return nil, fmt.Errorf("%w: run andre init, or andre init --clone <url>", machine.ErrNoConfig)
	}
	return s, nil
}

func (c *cli) packageList(args []string) int {
	names, code, ok := c.parse(flag.NewFlagSet("package list", flag.ContinueOnError), args)
	if !ok {
		return code
	}
	if len(names) > 0 {
		return c.usage("package list")
	}
	obj := &packagesOut{Packages: []jsonPackage{}}
	c.out = obj
	s, err := c.readable()
	if err != nil {
		return c.fail(err)
	}
	for _, p := range s.Packages {
		obj.Packages = append(obj.Packages, packageJSON(p))
	}
	if len(s.Packages) == 0 {
		fmt.Fprintln(c.stdout, "No packages in the repo yet: andre package new <name>")
		return exitOK
	}
	c.packageRows(s.Packages)
	return exitOK
}

// packageRows prints each package on a line: name, files, state, why it is here, and the profiles that list it.
func (c *cli) packageRows(list []app.Package) {
	name, files, here := 0, 0, 0
	tally := make([]string, len(list))
	for i, p := range list {
		name = max(name, len([]rune(plain(p.Name))))
		tally[i] = count(len(p.Files), "file")
		files = max(files, len(tally[i]))
		here = max(here, len([]rune(plain(p.Here))))
	}
	for i, p := range list {
		line := fmt.Sprintf("%-*s  %-*s  %-13s  %-*s  %s", name, plain(p.Name), files, tally[i], stateWord(p), here, plain(p.Here), plain(strings.Join(p.In, ", ")))
		fmt.Fprintln(c.stdout, strings.TrimRight(line, " "))
	}
}

// stateWord is the state of a package's links in this home, as a word; "" for a package without files.
func stateWord(p app.Package) string {
	if len(p.Files) == 0 {
		return ""
	}
	_, word, _ := packageMark(p)
	return word
}

func (c *cli) packageShow(args []string) int {
	names, code, ok := c.parse(flag.NewFlagSet("package show", flag.ContinueOnError), args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("package show <name>")
	}
	obj := &packageShowOut{Packages: []jsonPackageShow{}}
	c.out = obj
	s, err := c.readable()
	if err != nil {
		return c.fail(err)
	}
	p, err := c.app.PackageNamed(s, names[0])
	if err != nil {
		return c.fail(err)
	}
	show := jsonPackageShow{jsonPackage: packageJSON(p), FileStates: []jsonFileState{}}
	for _, f := range p.Files {
		show.FileStates = append(show.FileStates, jsonFileState{Path: f.Target, Source: f.Source, State: f.State.String()})
	}
	obj.Packages = append(obj.Packages, show)

	here := p.Here
	if here == "" {
		here = "no"
	}
	fmt.Fprintf(c.stdout, "package  %s\nhere     %s\nprofiles %s\n", plain(p.Name), plain(here), plain(orNone(strings.Join(p.In, ", "))))
	if len(p.Files) == 0 {
		fmt.Fprintln(c.stdout, "files    none")
		return exitOK
	}
	fmt.Fprintf(c.stdout, "files    %s, %s\n\n", count(len(p.Files), "file"), stateWord(p))
	width := 0
	for _, f := range p.Files {
		width = max(width, len(f.State.String()))
	}
	for _, f := range p.Files {
		fmt.Fprintf(c.stdout, "  %-*s  %s\n", width, f.State.String(), c.path(f.Target))
	}
	return exitOK
}

func (c *cli) packageNew(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("package new", flag.ContinueOnError)
	o.addPlan(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("package new <name> [--dry-run] [--yes] [--plan <id>]")
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) { return c.app.PlanNewPackage(s, names[0]) })
}

func (c *cli) packageRename(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("package rename", flag.ContinueOnError)
	o.addPlan(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 2 {
		return c.usage("package rename <old> <new> [--dry-run] [--yes] [--plan <id>]")
	}
	return c.changeAndNext(o, func(s *app.Snapshot) (*app.Change, error) { return c.app.RenamePackage(s, names[0], names[1]) })
}

func (c *cli) packageDelete(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("package delete", flag.ContinueOnError)
	o.addPlan(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("package delete <name> [--dry-run] [--yes] [--plan <id>]")
	}
	return c.changeAndNext(o, func(s *app.Snapshot) (*app.Change, error) { return c.app.DeletePackage(s, names[0]) })
}

// changeAndNext is change, and then the next step as the last line, when the change gave a stow something
// to do. Nothing is said for --json.
func (c *cli) changeAndNext(o changeFlags, plan func(*app.Snapshot) (*app.Change, error)) int {
	var before *app.Snapshot
	code := c.change(o, func(s *app.Snapshot) (*app.Change, error) {
		before = s
		return plan(s)
	})
	out, ok := c.out.(*changeOut)
	if code != exitOK || c.json || !ok || !out.Applied {
		return code
	}
	if s, err := c.app.Load(context.Background()); err == nil && app.StowHelps(before, s) {
		fmt.Fprintln(c.stdout, "Next: andre stow, to bring this machine in line with its profile.")
	}
	return code
}
