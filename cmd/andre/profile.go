package main

import (
	"flag"
	"fmt"
	"slices"
	"strings"

	"andre/internal/app"
	"andre/internal/repo"
)

// profilesOut is the object of profile list: every profile of andre.yml, with its own includes and packages.
type profilesOut struct {
	jsonHead
	Profiles []jsonProfileRow `json:"profiles"`
}

// profileShowOut is the object of profile show: the profile, and all it leads to.
type profileShowOut struct {
	jsonHead
	Profiles []jsonProfileShow `json:"profiles"`
}

// jsonProfileRow is a profile of andre.yml: its own includes and packages. Error says why it does not resolve.
type jsonProfileRow struct {
	Name     string   `json:"name"`
	Active   bool     `json:"active"`
	Includes []string `json:"includes"`
	Packages []string `json:"packages"`
	Error    string   `json:"error,omitempty"`
}

type jsonProfileShow struct {
	jsonProfileRow
	LeadsTo []jsonLeads `json:"leads_to"`
}

// jsonLeads is a package that a profile leads to, and the profile it comes from.
type jsonLeads struct {
	Package string `json:"package"`
	From    string `json:"from"`
	Missing bool   `json:"missing"` // the repo has no such package
}

func profileJSON(p app.Profile) jsonProfileRow {
	row := jsonProfileRow{Name: p.Name, Active: p.Active, Includes: orEmpty(p.Includes), Packages: orEmpty(p.Packages)}
	switch {
	case p.Err != nil:
		row.Error = p.Err.Error()
	case p.Clash != nil:
		row.Error = p.Clash.Error()
	}
	return row
}

// listFlag is a flag that takes a list of names. It can be given again, and each value takes commas.
type listFlag []string

func (l *listFlag) Set(v string) error {
	for _, name := range strings.Split(v, ",") {
		if name == "" {
			return fmt.Errorf("a name is empty")
		}
		*l = append(*l, name)
	}
	return nil
}

func (l *listFlag) String() string {
	if l == nil {
		return ""
	}
	return strings.Join(*l, ",")
}

func (c *cli) profileCmd(args []string) int {
	return c.subcommand("profile", "list|show|new|edit|rename|delete", args, map[string]func([]string) int{
		"list": c.profileList, "show": c.profileShow, "new": c.profileNew, "edit": c.profileEdit, "rename": c.profileRename, "delete": c.profileDelete,
	})
}

func (c *cli) profileList(args []string) int {
	names, code, ok := c.parse(flag.NewFlagSet("profile list", flag.ContinueOnError), args)
	if !ok {
		return code
	}
	if len(names) > 0 {
		return c.usage("profile list")
	}
	obj := &profilesOut{Profiles: []jsonProfileRow{}}
	c.out = obj
	s, err := c.readable()
	if err != nil {
		return c.fail(err)
	}
	for _, p := range s.Profiles {
		obj.Profiles = append(obj.Profiles, profileJSON(p))
	}
	if len(s.Profiles) == 0 {
		fmt.Fprintln(c.stdout, "No profiles in andre.yml yet: andre profile new <name>")
		return exitOK
	}
	c.profileRows(s.Profiles)
	return exitOK
}

// profileRows prints each profile on a line, the active one marked with *: its includes and packages.
func (c *cli) profileRows(list []app.Profile) {
	name, includes := 0, 0
	for _, p := range list {
		name = max(name, len([]rune(plain(p.Name))))
		includes = max(includes, len([]rune(plain(orNone(strings.Join(p.Includes, ", "))))))
	}
	for _, p := range list {
		mark := " "
		if p.Active {
			mark = "*"
		}
		row := profileJSON(p)
		line := fmt.Sprintf("%s %-*s  includes %-*s  packages %s", mark, name, plain(p.Name), includes,
			plain(orNone(strings.Join(row.Includes, ", "))), plain(orNone(strings.Join(row.Packages, ", "))))
		if row.Error != "" {
			line += "  " + plain(row.Error)
		}
		fmt.Fprintln(c.stdout, strings.TrimRight(line, " "))
	}
}

func (c *cli) profileShow(args []string) int {
	names, code, ok := c.parse(flag.NewFlagSet("profile show", flag.ContinueOnError), args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("profile show <name>")
	}
	obj := &profileShowOut{Profiles: []jsonProfileShow{}}
	c.out = obj
	s, err := c.readable()
	if err != nil {
		return c.fail(err)
	}
	p, err := c.app.ProfileNamed(s, names[0])
	if err != nil {
		return c.fail(err)
	}
	entries, err := c.app.CheckProfile(s, app.ProfileEdit{Name: p.Name, Includes: p.Includes, Packages: p.Packages})
	show := jsonProfileShow{jsonProfileRow: profileJSON(p), LeadsTo: []jsonLeads{}}
	for _, e := range entries {
		show.LeadsTo = append(show.LeadsTo, jsonLeads{Package: e.Package, From: e.From, Missing: e.Missing})
	}
	obj.Profiles = append(obj.Profiles, show)
	c.printProfile(p, entries)
	if err != nil { // after what it has: that is what one needs to mend it
		return c.fail(err)
	}
	return exitOK
}

func (c *cli) printProfile(p app.Profile, entries []repo.Entry) {
	active := "no"
	if p.Active {
		active = "yes"
	}
	fmt.Fprintf(c.stdout, "profile  %s\nactive   %s\nincludes %s\npackages %s\n", plain(p.Name), active,
		plain(orNone(strings.Join(p.Includes, ", "))), plain(orNone(strings.Join(p.Packages, ", "))))
	if len(entries) == 0 {
		if p.Err == nil {
			fmt.Fprintln(c.stdout, "\nleads to none")
		}
		return
	}
	width := 0
	for _, e := range entries {
		width = max(width, len([]rune(plain(e.Package))))
	}
	fmt.Fprintln(c.stdout, "\nleads to")
	for _, e := range entries {
		line := fmt.Sprintf("  %-*s  %s", width, plain(e.Package), plain(e.From))
		if e.Missing {
			line += "  missing from the repo"
		}
		fmt.Fprintln(c.stdout, line)
	}
}

func (c *cli) profileNew(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("profile new", flag.ContinueOnError)
	o.addPlan(f)
	var includes, packages listFlag
	f.Var(&includes, "include", "")
	f.Var(&packages, "package", "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("profile new <name> [--include a,b] [--package x,y] [--dry-run] [--yes] [--plan <id>]")
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) {
		return c.app.PlanSaveProfile(s, "", app.ProfileEdit{Name: names[0], Includes: includes, Packages: packages})
	})
}

func (c *cli) profileEdit(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("profile edit", flag.ContinueOnError)
	o.addPlan(f)
	var rename string
	var addPackages, removePackages, addIncludes, removeIncludes listFlag
	f.StringVar(&rename, "name", "", "")
	f.Var(&addPackages, "add-package", "")
	f.Var(&removePackages, "remove-package", "")
	f.Var(&addIncludes, "add-include", "")
	f.Var(&removeIncludes, "remove-include", "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	given := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { given[fl.Name] = true })
	edits := slices.ContainsFunc([]string{"name", "add-package", "remove-package", "add-include", "remove-include"}, func(n string) bool { return given[n] })
	if len(names) != 1 || !edits {
		return c.usage("profile edit <name> [--name <new>] [--add-package x,y] [--remove-package x,y] [--add-include a,b] [--remove-include a,b] [--dry-run] [--yes] [--plan <id>]")
	}
	return c.changeAndNext(o, func(s *app.Snapshot) (*app.Change, error) {
		p, err := c.app.ProfileNamed(s, names[0])
		if err != nil {
			return nil, err
		}
		// The lists are copies: editList changes them, and the profile as it is must stay as it was.
		e := app.ProfileEdit{Name: p.Name, Includes: slices.Clone(p.Includes), Packages: slices.Clone(p.Packages)}
		if given["name"] {
			e.Name = rename
		}
		if e.Packages, err = editList(p.Name, "package", e.Packages, addPackages, removePackages); err != nil {
			return nil, err
		}
		if e.Includes, err = editList(p.Name, "include", e.Includes, addIncludes, removeIncludes); err != nil {
			return nil, err
		}
		return c.app.PlanSaveProfile(s, p.Name, e)
	})
}

// editList takes out the names in remove, which must all be in the list, then adds those in add that
// are not there yet, at the end and in the order given. kind is what the names are, for the error.
func editList(profile, kind string, list []string, add, remove []string) ([]string, error) {
	for _, name := range remove {
		if slices.Contains(add, name) {
			return nil, fmt.Errorf("%q is in both --add-%s and --remove-%s", name, kind, kind)
		}
		if !slices.Contains(list, name) {
			return nil, fmt.Errorf("profile %s has no %s %q to remove", profile, kind, name)
		}
	}
	list = slices.DeleteFunc(list, func(name string) bool { return slices.Contains(remove, name) })
	for _, name := range add {
		if !slices.Contains(list, name) {
			list = append(list, name)
		}
	}
	return list, nil
}

func (c *cli) profileRename(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("profile rename", flag.ContinueOnError)
	o.addPlan(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 2 {
		return c.usage("profile rename <old> <new> [--dry-run] [--yes] [--plan <id>]")
	}
	return c.changeAndNext(o, func(s *app.Snapshot) (*app.Change, error) {
		p, err := c.app.ProfileNamed(s, names[0])
		if err != nil {
			return nil, err
		}
		return c.app.PlanSaveProfile(s, p.Name, app.ProfileEdit{Name: names[1], Includes: p.Includes, Packages: p.Packages})
	})
}

func (c *cli) profileDelete(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("profile delete", flag.ContinueOnError)
	o.addPlan(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("profile delete <name> [--dry-run] [--yes] [--plan <id>]")
	}
	return c.changeAndNext(o, func(s *app.Snapshot) (*app.Change, error) { return c.app.PlanDeleteProfile(s, names[0]) })
}
