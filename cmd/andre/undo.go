package main

import (
	"flag"
	"fmt"
	"slices"
	"strings"

	"andre/internal/app"
)

// undo puts back a change of the log, as a plan: the one that the id names, or else the newest that
// can be put back. The flags are those of stow.
func (c *cli) undo(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("undo", flag.ContinueOnError)
	o.add(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) > 1 || len(names) == 1 && names[0] == "" {
		return c.usage("undo [id] [--dry-run] [--yes] [--plan <id>] [--conflicts=repo|mine|skip]")
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) {
		list, bad, err := c.app.Activities()
		if err != nil {
			return nil, err
		}
		if bad > 0 {
			c.warn("andre: " + count(bad, "line") + " of the activity log could not be read")
		}
		x, err := chosen(list, names)
		if err != nil {
			return nil, err
		}
		// The entry is named before the plan, also with --yes. A refusal of it is then the error.
		entry := c.entryJSON(x)
		c.out.(*changeOut).Entry = &entry
		fmt.Fprintf(c.stdout, "Undoes %s  %s  %s\n", x.ID, x.Time.Local().Format(logTime), plain(x.Title))
		return c.app.Undo(s, x.ID)
	})
}

// chosen is the change that undo puts back: the one with the id, given as a prefix when only one
// change starts with it, or else the newest change that undo takes. Nothing older is taken when the
// newest one cannot be put back: Undo refuses it, with the reason.
func chosen(list []app.Activity, names []string) (app.Activity, error) {
	if len(names) == 0 {
		for _, x := range list {
			if undoable(x, list) {
				return x, nil
			}
		}
		return app.Activity{}, fmt.Errorf("%w: there is no change to undo in the log", app.ErrNoUndo)
	}
	var found []app.Activity
	for _, x := range list {
		if x.ID == names[0] {
			return x, nil
		}
		if strings.HasPrefix(x.ID, names[0]) {
			found = append(found, x)
		}
	}
	switch {
	case len(found) == 0:
		return app.Activity{}, fmt.Errorf("%w: there is no change %s in the log", app.ErrNoUndo, plain(names[0]))
	case len(found) > 1:
		var ids []string
		for _, x := range found {
			ids = append(ids, x.ID+" "+plain(x.Title))
		}
		return app.Activity{}, fmt.Errorf("%s start with %q: %s; give more of the id", count(len(found), "change"), plain(names[0]), strings.Join(ids, ", "))
	}
	return found[0], nil
}

// undoable says whether undo takes x when no id is given: it is not an undo, a sync, an init or a
// skill, and it was not undone already.
func undoable(x app.Activity, list []app.Activity) bool {
	switch x.Do {
	case "undo", "sync", "init", "skill":
		return false
	}
	return !slices.ContainsFunc(list, func(y app.Activity) bool { return y.Do == "undo" && y.Undoes == x.ID && !y.Partial })
}
