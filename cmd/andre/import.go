package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"andre/internal/app"
	"andre/internal/importer"
)

// importLeftMax is how many left-out files the text names; the rest are a count.
const importLeftMax = 10

// importOut is the object of import: the plan, and after a run what it did to the links.
type importOut struct {
	changeOut
	Package    string           `json:"package"`
	NewPackage bool             `json:"new_package"`
	Use        string           `json:"use"`     // profile, extra or nowhere
	Profile    string           `json:"profile"` // the active profile, when use is profile
	Here       string           `json:"here"`    // why the package is here already: a profile's name, or "extra"
	Links      bool             `json:"links"`
	CopyOnly   string           `json:"copy_only"` // why the originals stay as they are; "" when they can become links
	Files      []jsonImportFile `json:"files"`
}

type jsonImportFile struct {
	Path    string `json:"path"` // absolute, as it is in the source
	Rel     string `json:"rel"`
	Verdict string `json:"verdict"`
	Why     string `json:"why"`
	Secret  string `json:"secret"`
	Size    int64  `json:"size"`
}

// importCmd copies files into a package, as the import dialog does, and links the originals back.
func (c *cli) importCmd(args []string) int {
	var o changeFlags
	f := flag.NewFlagSet("import", flag.ContinueOnError)
	o.add(f)
	to := f.String("to", "", "")
	from := f.String("from", "", "")
	copyOnly := f.Bool("copy-only", false, "")
	profile := f.Bool("profile", false, "")
	extra := f.Bool("extra", false, "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) == 0 || *to == "" {
		return c.usage("import <path...> --to <package> [--from <folder>] [--copy-only] [--profile | --extra] [--allow-secrets] [--conflicts=repo|mine|skip] [--dry-run] [--yes] [--plan <id>]")
	}
	if *profile && *extra {
		return c.fail(errors.New("--profile and --extra: choose one"))
	}
	answer, known := answers[o.conflicts]
	if o.conflicts != "" && !known {
		return c.fail(fmt.Errorf("--conflicts=%s: use repo, mine or skip", o.conflicts))
	}
	if o.planSet && (o.plan == "" || o.dryRun) {
		return c.fail(errPlanFlag)
	}
	out := &importOut{changeOut: *newChangeOut()}
	c.out = out
	defer func() { out.Kept, out.Backup, out.EarlierBackup = orEmpty(c.kept), c.backup, c.earlierBackup }()
	if !o.dryRun {
		if err := c.cleanUp(); err != nil {
			return c.fail(err)
		}
	}
	s, err := c.app.Load(context.Background())
	if err != nil {
		return c.fail(err)
	}
	// The files are looked at, and copied, under ctrl+c: a copy that is stopped is taken back.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	src := importer.Source{Dir: c.app.Paths.Home, Home: true}
	if *from != "" {
		dir, err := filepath.Abs(c.app.Paths.Expand(*from))
		if err != nil {
			return c.fail(err)
		}
		src = importer.Source{Dir: dir}
	}
	if *from == "" { // files of the home, named from the current folder as for every command
		if names, err = c.fullPaths(names); err != nil {
			return c.fail(err)
		}
	}
	rels, err := c.importRels(names, src.Dir)
	if err != nil {
		return c.fail(err)
	}
	opts := app.ImportOptions{CopyOnly: *copyOnly, Extra: *extra}
	if *profile {
		if s.Config.Profile == "" {
			return c.fail(errors.New("--profile needs an active profile: use one first, with andre use <profile>"))
		}
		opts.Profile = s.Config.Profile
	}
	plan, err := c.app.PlanImport(ctx, s, src, rels, *to, opts)
	if err != nil {
		return c.fail(err)
	}
	if o.allowSecrets {
		plan.Allow()
	}
	ch := plan.Change
	var refused []error
	if known {
		for i := range ch.Plan.Conflicts {
			if err := ch.Plan.Answer(i, answer); err != nil {
				refused = append(refused, c.app.ShortErr(err))
			}
		}
	}
	c.describeImport(out, plan)
	c.printImport(plan)
	if len(plan.Secrets) > 0 && !o.allowSecrets {
		return c.fail(secretsError(plan.Secrets))
	}
	if !plan.Ready {
		return c.fail(errors.New("nothing to import: see the files above, and what is left out"))
	}
	if o.planSet && o.plan != plan.ID() {
		c.errln(fmt.Sprintf("andre: the plan is no longer %s: something changed, or the command is not the same. Look at it again with --dry-run. Nothing was changed.", plain(o.plan)))
		return exitError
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
	if err := plan.CheckSecrets(); err != nil {
		return c.fail(fmt.Errorf("%w. If the repo may have it, add --allow-secrets", c.app.ShortErr(err)))
	}
	if o.dryRun {
		fmt.Fprintf(c.stdout, "plan     %s\n", plan.ID())
		return exitOK
	}
	if !o.yes && !o.planSet {
		if c.json || !isTerminal(c.stdin) {
			c.errln("andre: there is no terminal to ask on: look with --dry-run, then apply that plan with --plan <id>, or add --yes. Nothing was changed.")
			return exitError
		}
		// Nothing is copied before the answer. No answer (the end of the input, or ctrl+c) is a no.
		fmt.Fprint(c.stdout, "Apply? [y/N] ")
		answer := make(chan string, 1)
		go func() {
			line, _ := bufio.NewReader(c.stdin).ReadString('\n')
			answer <- strings.ToLower(strings.TrimSpace(line))
		}()
		var a string
		select {
		case <-ctx.Done():
			fmt.Fprintln(c.stdout)
		case a = <-answer:
		}
		if a != "y" && a != "yes" {
			fmt.Fprintln(c.stdout, "Nothing was changed.")
			return exitNo
		}
	}
	ch, copied, err := c.app.ImportPlanned(ctx, s, plan)
	if err != nil { // it says whether the copies were all taken out again
		if ctx.Err() != nil {
			err = errors.New(strings.ReplaceAll(err.Error(), context.Canceled.Error(), "stopped"))
		}
		return c.fail(err)
	}
	if ch.Empty() { // nothing to link: the copies are kept, as the import is in the log
		out.Applied = true
		fmt.Fprintf(c.stdout, "Done: %s copied into %s.\n", count(len(copied), "file"), plain(*to))
		return exitOK
	}
	a := c.app
	a.Stop = ctx // ctrl+c undoes the links that were made, and then the copies go too
	rep, err := a.Apply(ch, nil)
	c.printLeft(rep)
	if rep.Backup != "" {
		c.backup = rep.Backup
		fmt.Fprintln(c.stdout, "Backup:", c.path(rep.Backup))
	}
	out.Done, out.Skipped = len(rep.Done), len(rep.Skipped)
	if err != nil {
		if len(rep.Done) == 0 { // no link is left to point into the copies
			if left := c.app.UndoImport(ch); left != nil {
				err = fmt.Errorf("%w\nnot every copy was taken out of %s: %w. See andre status", err, *to, left)
			}
		}
		return c.fail(err)
	}
	out.Applied = true
	c.app.RememberLinks(s)
	fmt.Fprintf(c.stdout, "Done: %s copied into %s, %s.\n", count(len(copied), "file"), plain(*to), count(len(rep.Done), "link change"))
	if n := len(rep.Skipped); n > 0 {
		fmt.Fprintf(c.stdout, "Skipped: %s, so this machine is out of sync.\n", count(n, "file"))
	}
	return exitOK
}

// importRels are the paths of an import, relative to the folder they are in: a path that is
// absolute, or starts with ~, is made relative to it.
func (c *cli) importRels(names []string, dir string) ([]string, error) {
	var out []string
	for _, name := range names {
		p := c.app.Paths.Expand(name)
		if filepath.IsAbs(p) {
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return nil, err
			}
			p = rel
		}
		p = filepath.Clean(p)
		if p == ".." || strings.HasPrefix(p, "../") {
			return nil, fmt.Errorf("%s is not in %s", c.path(c.app.Paths.Expand(name)), c.path(dir))
		}
		out = append(out, filepath.ToSlash(p))
	}
	return out, nil
}

// secretsError names the files that may be secrets, and why.
func secretsError(items []importer.Item) error {
	var parts []string
	for _, it := range items {
		parts = append(parts, plain(it.Rel)+" ("+plain(it.Secret)+")")
	}
	return fmt.Errorf("may be a secret: %s. Nothing was copied. Add --allow-secrets only when the repo may have it", strings.Join(parts, ", "))
}

// describeImport puts the plan into the --json object: the change that follows the copies, and the files.
func (c *cli) describeImport(out *importOut, p *app.ImportPlan) {
	c.describe(&out.changeOut, p.Change)
	out.Plan = p.ID()
	out.Ready = p.Ready && p.Change.Plan.Ready()
	out.Package, out.NewPackage, out.Use, out.Profile, out.Here = p.Package, p.NewPackage, p.Use, p.Profile, p.Here
	out.Links, out.CopyOnly = p.Links, p.CopyOnly
	out.Files = []jsonImportFile{}
	for _, it := range p.Items {
		out.Files = append(out.Files, jsonImportFile{Path: it.From, Rel: it.Rel, Verdict: it.Verdict.String(), Why: it.Why, Secret: it.Secret, Size: it.Size})
	}
}

// printImport says what the import would do: the files, where they go, and the change that follows.
func (c *cli) printImport(p *app.ImportPlan) {
	head := "Import into " + plain(p.Package)
	if p.NewPackage {
		head += ", a new package"
	}
	fmt.Fprintln(c.stdout, head)
	marks := map[importer.Verdict]string{importer.ToCopy: "+", importer.Already: "="}
	var left []importer.Item
	copies, already := 0, 0
	for _, it := range p.Items {
		if it.Verdict == importer.Skip || it.Verdict == importer.Refuse {
			left = append(left, it)
			continue
		}
		switch it.Verdict {
		case importer.ToCopy:
			copies++
		case importer.Already:
			already++
		}
		line := "  " + marks[it.Verdict] + " " + plain(it.Rel)
		if it.Verdict == importer.Already {
			line += "  there already"
		}
		if it.Secret != "" {
			line += "  may be a secret: " + plain(it.Secret)
		}
		fmt.Fprintln(c.stdout, line)
	}
	if len(left) > 0 {
		fmt.Fprintln(c.stdout, "\nleft out")
		for i, it := range left {
			if i == importLeftMax {
				fmt.Fprintf(c.stdout, "  and %d more\n", len(left)-importLeftMax)
				break
			}
			fmt.Fprintf(c.stdout, "  %s  %s\n", plain(it.Rel), plain(it.Why))
		}
	}
	fmt.Fprintln(c.stdout)
	switch p.Use {
	case app.UseProfile:
		fmt.Fprintf(c.stdout, "in profile %s, on every machine that has it\n", plain(p.Profile))
	case app.UseExtra:
		fmt.Fprintln(c.stdout, "only on this machine, as an extra")
	case app.UseNowhere:
		if p.Here != "" {
			fmt.Fprintf(c.stdout, "used here already, through profile %s\n", plain(p.Here))
		} else {
			fmt.Fprintln(c.stdout, "used by no machine yet")
		}
	}
	switch {
	case p.CopyOnly != "":
		fmt.Fprintf(c.stdout, "copy only: %s. Stowing %s later replaces these files by links.\n", plain(p.CopyOnly), plain(p.Package))
	case !p.Links:
		fmt.Fprintln(c.stdout, "copy only: nothing is linked")
	case p.From.Home:
		fmt.Fprintln(c.stdout, "the originals become links into the repo")
	default:
		fmt.Fprintln(c.stdout, "links in the home point to the copies")
	}
	fmt.Fprintln(c.stdout)
	counts := []string{count(copies, "file") + " to copy"}
	if already > 0 {
		counts = append(counts, count(already, "file")+" there already")
	}
	if len(left) > 0 {
		counts = append(counts, count(len(left), "file")+" left out")
	}
	fmt.Fprintln(c.stdout, strings.Join(counts, ", "))
	c.printPlan(p.Change)
}
