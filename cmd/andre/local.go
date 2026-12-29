package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"andre/internal/app"
)

// localOut is the object of local: the change, and the file of this machine that the user fills in.
type localOut struct {
	changeOut
	Package    string `json:"package"`     // the package with the shared file
	NewPackage string `json:"new_package"` // this machine's package
	Machine    string `json:"machine"`
	File       string `json:"file"` // this machine's file, in the repo
}

// localCmd makes the file of this machine for the program of a package: an include in the shared file,
// and a package of its own with the file, in the active profile.
func (c *cli) localCmd(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("local", flag.ContinueOnError)
	o.addPlan(f)
	name := f.String("name", "", "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("local <package> [--name <machine>] [--dry-run] [--yes] [--plan <id>]")
	}
	machine := *name
	if machine == "" {
		machine = shortHost()
	}
	if machine == "" {
		return c.fail(errors.New("this machine has no short host name: give one with --name"))
	}
	obj := &localOut{Package: names[0], NewPackage: names[0] + "-" + machine, Machine: machine}
	c.out = obj
	code = c.changeTo(&obj.changeOut, o, func(s *app.Snapshot) (*app.Change, error) {
		ch, err := c.app.PlanLocal(s, names[0], machine)
		if err == nil {
			obj.File = ch.LocalFile
		}
		return ch, err
	})
	if code == exitOK && obj.Applied && !c.json {
		fmt.Fprintf(c.stdout, "Now put what only this machine needs in %s.\n", c.path(obj.File))
	}
	return code
}

// shortHost is the host name up to its first dot, in lower case; "" when there is none.
func shortHost() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}
	short, _, _ := strings.Cut(host, ".")
	return strings.ToLower(short)
}
