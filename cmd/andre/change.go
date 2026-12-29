package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"andre/internal/app"
	"andre/internal/importer"
	"andre/internal/link"
)

// changeFlags are the flags of every command that changes links.
type changeFlags struct {
	dryRun, yes  bool
	allowSecrets bool // the yes to --conflicts=mine for files that may be secrets
	conflicts    string
	plan         string // the id that --dry-run showed
	planSet      bool   // --plan was given, even empty
}

var errPlanFlag = errors.New("--plan needs the id that --dry-run shows, and does not go with --dry-run")

// answers are the values of --conflicts.
var answers = map[string]link.Answer{"repo": link.KeepRepo, "mine": link.KeepMine, "skip": link.Skip}

// add registers every flag. addPlan is for a change that has no conflicts to answer.
func (o *changeFlags) add(f *flag.FlagSet) {
	f.StringVar(&o.conflicts, "conflicts", "", "")
	o.addRest(f)
}

// addRest is add without --conflicts: keep answers for the user.
func (o *changeFlags) addRest(f *flag.FlagSet) {
	o.addPlan(f)
	f.BoolVar(&o.allowSecrets, "allow-secrets", false, "")
}

func (o *changeFlags) addPlan(f *flag.FlagSet) {
	f.BoolVar(&o.dryRun, "dry-run", false, "")
	f.BoolVar(&o.yes, "yes", false, "")
	f.Func("plan", "", func(v string) error {
		o.plan, o.planSet = v, true
		return nil
	})
}

func (c *cli) use(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("use", flag.ContinueOnError)
	o.add(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) != 1 {
		return c.usage("use <profile> [--dry-run] [--yes] [--conflicts=repo|mine|skip]")
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) { return c.app.Use(s, names[0]) })
}

func (c *cli) stow(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("stow", flag.ContinueOnError)
	o.add(f)
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) {
		if len(names) == 0 {
			return c.app.StowAll(s)
		}
		return c.app.Stow(s, names...)
	})
}

func (c *cli) unstow(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("unstow", flag.ContinueOnError)
	o.add(f)
	copyOut := f.Bool("copy", false, "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) == 0 {
		return c.usage("unstow <package...> [--copy] [--dry-run] [--yes]")
	}
	return c.change(o, func(s *app.Snapshot) (*app.Change, error) { return c.app.Unstow(s, *copyOut, names...) })
}

// change plans, shows, asks and applies.
func (c *cli) change(o changeFlags, plan func(*app.Snapshot) (*app.Change, error)) int {
	out := newChangeOut()
	c.out = out
	return c.changeTo(out, o, plan)
}

// changeTo is change for a command whose --json object holds the change in out, as its first part.
func (c *cli) changeTo(out *changeOut, o changeFlags, plan func(*app.Snapshot) (*app.Change, error)) int {
	defer func() { out.Kept, out.Backup, out.EarlierBackup = orEmpty(c.kept), c.backup, c.earlierBackup }()
	answer, known := answers[o.conflicts]
	if o.conflicts != "" && !known {
		return c.fail(fmt.Errorf("--conflicts=%s: use repo, mine or skip", o.conflicts))
	}
	if o.planSet && (o.plan == "" || o.dryRun) {
		return c.fail(errPlanFlag)
	}
	if !o.dryRun {
		if err := c.cleanUp(); err != nil {
			return c.fail(err)
		}
	}
	s, err := c.app.Load(context.Background())
	if err != nil {
		return c.fail(err)
	}
	ch, err := plan(s)
	if err != nil {
		return c.fail(err)
	}
	var refused []error
	if known {
		for i := range ch.Plan.Conflicts {
			if err := ch.Plan.Answer(i, answer); err != nil {
				refused = append(refused, c.app.ShortErr(err))
			}
		}
	}
	c.printChange(ch)
	c.describe(out, ch)
	ch.SecretsOK = o.allowSecrets
	id := ch.ID()
	if o.planSet && o.plan != id {
		c.errln(fmt.Sprintf("andre: the plan is no longer %s: something changed, or the command is not the same. Look at it again with --dry-run. Nothing was changed.", plain(o.plan)))
		return exitError
	}
	if ch.Empty() {
		fmt.Fprintln(c.stdout, "Nothing to do.")
		return exitOK
	}
	if !ch.Plan.Ready() {
		for _, err := range refused {
			c.fail(err)
		}
		if len(refused) == 0 {
			c.errln(fmt.Sprintf("andre: resolve the conflicts in the TUI (andre), or answer them all with --conflicts=%s", strings.Join(forAll(ch.Plan), "|")))
		}
		c.errln("Nothing was changed.")
		return exitNo
	}
	if o.dryRun {
		if id != "" { // a change with parts has no id yet
			fmt.Fprintf(c.stdout, "plan     %s\n", id)
		}
		return exitOK
	}
	if !o.yes && !o.planSet {
		// --json never asks, as without a terminal.
		if c.json || !isTerminal(c.stdin) {
			c.errln("andre: there is no terminal to ask on: look with --dry-run, then apply that plan with --plan <id>, or add --yes. Nothing was changed.")
			return exitError
		}
		fmt.Fprint(c.stdout, "Apply? [y/N] ")
		// No answer (the end of the input) is a no.
		line, _ := bufio.NewReader(c.stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(c.stdout, "Nothing was changed.")
			return exitNo
		}
	}
	// ctrl+c undoes what was done, instead of leaving a half for the next run.
	stop, done := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer done()
	a := c.app
	a.Stop = stop
	rep, err := a.Apply(ch, nil)
	c.printLeft(rep)
	if errors.Is(err, importer.ErrSecret) {
		err = fmt.Errorf("%w. If the repo may have it, add --allow-secrets", err)
	}
	if rep.Backup != "" {
		c.backup = rep.Backup
		fmt.Fprintln(c.stdout, "Backup:", c.path(rep.Backup))
	}
	out.Done, out.Skipped = len(rep.Done), len(rep.Skipped)
	if err != nil {
		return c.fail(err)
	}
	out.Applied = true
	c.app.RememberLinks(s) // only here, so that a refused command leaves nothing behind
	if saved := ch.Saves(); len(rep.Done) == 0 && len(saved) > 0 {
		fmt.Fprintf(c.stdout, "Done: no link changes. Saved in %s: %s.\n", c.path(c.app.Paths.File()), plain(strings.Join(saved, ", ")))
	} else if len(rep.Done) == 0 && len(ch.Repo) > 0 {
		fmt.Fprintln(c.stdout, "Done: no link changes, only the repo.")
	} else {
		fmt.Fprintf(c.stdout, "Done: %s.\n", count(len(rep.Done), "link change"))
	}
	if n := len(rep.Skipped); n > 0 {
		fmt.Fprintf(c.stdout, "Skipped: %s, so this machine is out of sync.\n", count(n, "file"))
	}
	return exitOK
}

// cleanUp puts right what a killed run left, before anything is read.
func (c *cli) cleanUp() error {
	rep, err := c.app.CleanUp()
	if rep.Backup != "" {
		c.earlierBackup = rep.Backup
		fmt.Fprintln(c.stdout, "Backup of an earlier run that was interrupted:", c.path(rep.Backup))
	}
	c.printLeft(rep)
	return err
}

// printLeft names the files that an interrupted run or a late change left in a backup.
func (c *cli) printLeft(rep link.Report) {
	if len(rep.Moved) > 0 {
		fmt.Fprintln(c.stderr, "andre: these files could not go back to their place, and are kept here:")
		c.warnings = append(c.warnings, "some files could not go back to their place: they are in kept")
		for _, path := range rep.Moved {
			fmt.Fprintln(c.stderr, "  "+c.path(path)) // for --json they are in kept
		}
		c.kept = append(c.kept, rep.Moved...)
	}
	if rep.BadJournal != "" {
		c.warn(fmt.Sprintf("andre: the notes of an interrupted run cannot be read (%s): look for files named .andre-*.tmp", c.path(rep.BadJournal)))
	}
}

// describe puts the plan into the --json object: the same as printChange shows, as data.
func (c *cli) describe(out *changeOut, ch *app.Change) {
	out.Title = ch.Title
	out.Plan = ch.ID()
	out.Ready = ch.Plan.Ready()
	for _, s := range ch.Plan.Steps {
		out.Steps = append(out.Steps, jsonStep{Kind: jsonKinds[s.Kind], Path: s.Target, Package: s.Package, Source: s.Source, Was: s.Was, Back: s.Back, NotLinked: c.absolute(s.NotLinked)})
	}
	for i, x := range ch.Plan.Conflicts {
		out.Conflicts = append(out.Conflicts, jsonConflict{Path: x.File.Target, At: x.File.At, Package: x.File.Package, Why: x.File.Why,
			Secret: ch.SecretFor(i), Allowed: orEmpty(allowed(ch.Plan.Allowed(i))), Answer: answerName(x.Answer)})
	}
	for _, f := range ch.Plan.Left {
		out.Left = append(out.Left, jsonFile{Path: f.Target, Package: f.Package})
	}
	out.Notes = orEmpty(ch.Notes)
	out.Saves = orEmpty(ch.Saves())
	out.Repo = orEmpty(ch.Repo)
}

// absolute puts the paths that a step keeps in the repo under the home. A folder keeps its "/".
func (c *cli) absolute(rels []string) []string {
	out := make([]string, 0, len(rels))
	for _, rel := range rels {
		out = append(out, c.app.Paths.Home+"/"+rel)
	}
	return out
}

// group is a part of the printed plan.
type group struct {
	name, mark string
	kinds      []link.Kind
}

var groups = []group{
	{"remove", "-", []link.Kind{link.KindRemove, link.KindRemoveStale, link.KindCopyOut}},
	{"replace", "~", []link.Kind{link.KindReplace, link.KindBackUp, link.KindKeepMine, link.KindUnfold, link.KindPutBack, link.KindGiveBack}},
	{"link", "+", []link.Kind{link.KindLink}},
}

func (c *cli) printChange(ch *app.Change) {
	fmt.Fprintln(c.stdout, ch.Title)
	c.printPlan(ch)
}

// printPlan is a change without its title.
func (c *cli) printPlan(ch *app.Change) {
	var counts []string
	for _, g := range groups {
		n := 0
		for _, s := range ch.Plan.Steps {
			if !slices.Contains(g.kinds, s.Kind) {
				continue
			}
			if n == 0 {
				fmt.Fprintf(c.stdout, "\n%s\n", g.name)
			}
			n++
			c.printStep(g.mark, s)
		}
		if n > 0 {
			counts = append(counts, fmt.Sprintf("%d to %s", n, g.name))
		}
	}
	if n := len(ch.Plan.Conflicts); n > 0 {
		counts = append(counts, count(n, "conflict"))
		fmt.Fprintln(c.stdout, "\nconflicts")
		for i, x := range ch.Plan.Conflicts {
			why := plain(x.File.Why)
			if x.File.At != x.File.Target {
				why += " at " + c.path(x.File.At)
			}
			what := "can be: " + strings.Join(allowed(ch.Plan.Allowed(i)), ", ")
			if x.Answer != link.Unanswered {
				what = x.Answer.String()
			}
			if secret := ch.SecretFor(i); secret != "" {
				what += "; yours may be a secret: " + plain(secret)
			}
			fmt.Fprintf(c.stdout, "  ! %s  %s: %s (%s)\n", c.path(x.File.Target), x.File.Package, why, what)
		}
	}
	if len(ch.Plan.Left) > 0 {
		fmt.Fprintln(c.stdout, "\nleft alone, not links of andre")
		for _, f := range ch.Plan.Left {
			fmt.Fprintf(c.stdout, "    %s  %s\n", c.path(f.Target), f.Package)
		}
	}
	if len(ch.Repo) > 0 {
		fmt.Fprintln(c.stdout, "\nin the repo")
		for _, line := range ch.Repo {
			fmt.Fprintf(c.stdout, "  %s\n", plain(line))
		}
	}
	if len(ch.Notes) > 0 {
		fmt.Fprintln(c.stdout)
		for _, n := range ch.Notes {
			fmt.Fprintln(c.stdout, plain(n))
		}
	}
	fmt.Fprintln(c.stdout)
	if len(counts) > 0 {
		fmt.Fprintln(c.stdout, strings.Join(counts, ", "))
	}
}

func (c *cli) printStep(mark string, s link.Step) {
	line := "  " + mark + " " + c.path(s.Target)
	if s.Package != "" {
		line += "  " + s.Package
	}
	switch s.Kind {
	case link.KindReplace:
		line += ": "
		if s.Back != "" {
			line += "back to " + plain(s.Back) + ", "
		}
		line += "was " + plain(s.Was)
	case link.KindBackUp:
		line += ": the same content, goes to the backup"
	case link.KindUnfold:
		line += ": a linked folder becomes a real one"
	case link.KindRemoveStale:
		line += ": leads to nothing"
	case link.KindCopyOut:
		line += ": a real copy stays"
	case link.KindPutBack:
		line += ": the file from the backup comes back"
	case link.KindGiveBack:
		line += ": your file stays as a real one, and the package gets its own back"
	}
	fmt.Fprintln(c.stdout, line)
	for _, rel := range s.NotLinked {
		fmt.Fprintf(c.stdout, "      %s stays in the repo, without a link\n", plain("~/"+rel))
	}
}

// allowed lists the --conflicts values that fit.
func allowed(can []link.Answer) []string {
	var out []string
	for _, name := range []string{"repo", "mine", "skip"} {
		if slices.Contains(can, answers[name]) {
			out = append(out, name)
		}
	}
	return out
}

// forAll lists the --conflicts values that fit every conflict.
func forAll(p *link.Plan) []string {
	out := allowed([]link.Answer{link.KeepRepo, link.KeepMine, link.Skip})
	for i := range p.Conflicts {
		can := allowed(p.Allowed(i))
		out = slices.DeleteFunc(out, func(name string) bool { return !slices.Contains(can, name) })
	}
	return out
}
