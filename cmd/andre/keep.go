package main

import (
	"flag"
	"path/filepath"

	"andre/internal/app"
)

// keep takes the files that a program replaced the link of into the repo, and links them again. With
// no path, every changed file. The conflicts are answered mine: the file is the one the user has.
func (c *cli) keep(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("keep", flag.ContinueOnError)
	o.addRest(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	paths := make([]string, 0, len(names))
	for _, name := range names {
		if name == "" {
			return c.usage("keep [path...] [--dry-run] [--yes] [--plan <id>] [--allow-secrets]")
		}
		path, err := filepath.Abs(c.app.Paths.Expand(name))
		if err != nil {
			return c.fail(err)
		}
		paths = append(paths, path)
	}
	o.conflicts = "mine"
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) { return c.app.Keep(s, paths...) })
}
