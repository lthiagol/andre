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
	"slices"
	"strings"
	"syscall"

	"andre/internal/app"
)

func (c *cli) sync(args []string) int {
	f := flag.NewFlagSet("sync", flag.ContinueOnError)
	message := f.String("m", "", "")
	yes := f.Bool("yes", false, "")
	secretsOK := f.Bool("allow-secrets", false, "")
	dryRun := f.Bool("dry-run", false, "")
	plan, planSet := "", false // --plan: the id that --dry-run showed
	f.Func("plan", "", func(v string) error {
		plan, planSet = v, true
		return nil
	})
	var leave []string // --leave-out: files that stay uncommitted
	f.Func("leave-out", "", func(v string) error {
		if v == "" {
			return errors.New("a path is empty")
		}
		leave = append(leave, v)
		return nil
	})
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) > 0 {
		return c.usage("sync [-m message] [--leave-out path] [--dry-run] [--plan id] [--yes] [--allow-secrets]")
	}
	out := newSyncOut()
	c.out = out
	defer func() { out.Kept, out.EarlierBackup = orEmpty(c.kept), c.earlierBackup }()
	if planSet && (plan == "" || *dryRun) {
		return c.fail(errPlanFlag)
	}
	// A file of an interrupted run could be in a package, and would be committed. A dry run changes nothing.
	if !*dryRun {
		if err := c.cleanUp(); err != nil {
			return c.fail(err)
		}
	}
	s, err := c.app.Load(context.Background())
	if err != nil {
		return c.fail(err)
	}
	look, err := c.app.LookSync(context.Background(), s)
	if err != nil {
		return c.fail(err)
	}
	out.Repo, out.Branch = s.Repo.Root, look.Git.Branch
	if look.Blocked != "" {
		return c.fail(errors.New(look.Blocked))
	}
	skip := look.Pointers()
	for _, path := range leave {
		files, err := c.leftOut(s, look, path)
		if err != nil {
			return c.fail(err)
		}
		skip = append(skip, files...)
	}
	slices.Sort(skip)
	skip = slices.Compact(skip)
	if strings.TrimSpace(*message) == "" {
		*message = look.Message(c.machineName(), skip)
	}
	id := look.ID(*message, skip)
	syncObject(out, look, skip, *message, id)
	secrets := c.printLook(s, look, skip, *message)
	c.warnHalf(look, skip)
	if *dryRun {
		fmt.Fprintf(c.stdout, "plan     %s\n", id)
		return exitOK
	}
	if planSet && plan != id {
		c.errln(fmt.Sprintf("andre: the plan is no longer %s: something changed, or the command is not the same. Look at it again with --dry-run. Nothing was committed.", plain(plan)))
		return exitError
	}
	if look.NoRemote && len(look.Files) == len(skip) {
		fmt.Fprintln(c.stdout, "Nothing to commit, and there is no remote to sync with: add one with git remote add origin <url>")
		out.Synced = true
		return c.afterSync(out, s)
	}

	in := bufio.NewReader(c.stdin)
	ask := func(question string) bool {
		fmt.Fprint(c.stdout, question+" [y/N] ")
		// No answer (the end of the input) is a no.
		line, _ := in.ReadString('\n')
		a := strings.ToLower(strings.TrimSpace(line))
		return a == "y" || a == "yes"
	}
	// --plan was approved already, and --json never asks: as without a terminal.
	if secrets > 0 && !*secretsOK && (*yes || planSet || c.json || !isTerminal(c.stdin)) {
		return c.fail(errors.New("possible secrets need a separate yes: take them out of the repo, or add --allow-secrets. Nothing was committed"))
	}
	if !*yes && !planSet && (c.json || !isTerminal(c.stdin)) {
		return c.fail(errors.New("there is no terminal to ask on: look with --dry-run, then sync that plan with --plan <id>, or add --yes. Nothing was committed"))
	}
	if secrets > 0 && !*secretsOK {
		what := ": commit anyway?"
		if len(look.Earlier) > 0 {
			what = ": push anyway?"
		}
		if !ask(count(secrets, "possible secret") + what) {
			fmt.Fprintln(c.stdout, "Nothing was committed.")
			return exitNo
		}
		*secretsOK = true
	}
	question := "Sync?"
	if look.NoRemote {
		question = "Commit?"
	}
	if !*yes && !planSet && !ask(question) {
		fmt.Fprintln(c.stdout, "Nothing was committed.")
		return exitNo
	}

	// Ctrl+C lets git clean up first: it runs in a process group of its own.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rep, err := c.app.Sync(ctx, s, app.SyncRequest{Look: look, Message: *message, Skip: skip, SecretsOK: *secretsOK})
	c.syncResult(out, rep)
	if err != nil {
		code := c.fail(errors.New(strings.Join(rep.Explain(err), "\n")))
		if rep.Relink { // the pull was done before that
			c.afterSync(out, rep.Snapshot)
		}
		return code
	}
	fmt.Fprintln(c.stdout, rep.Done())
	return c.afterSync(out, rep.Snapshot)
}

// leftOut are the files that --leave-out names: from the current folder, as for every command. From a
// folder outside the repo it can also be a path as the list of files has it.
func (c *cli) leftOut(s *app.Snapshot, l *app.SyncLook, path string) ([]string, error) {
	full, err := c.fullPaths([]string{path})
	if err != nil {
		return nil, err
	}
	files, err := c.app.Named(s, l, full[0])
	if err == nil {
		return files, nil
	}
	if _, statErr := os.Lstat(full[0]); statErr == nil {
		return nil, err // it names a file from here, only not one of these
	}
	here, hereErr := os.Getwd()
	if hereErr == nil {
		here, hereErr = filepath.EvalSymlinks(here)
	}
	root, rootErr := filepath.EvalSymlinks(s.Repo.Root)
	if hereErr == nil && rootErr == nil && here != root && !strings.HasPrefix(here, root+"/") {
		if files, repoErr := c.app.Named(s, l, path); repoErr == nil {
			return files, nil
		}
	}
	return nil, err
}

// warnHalf warns when only the removal of a file would be sent and a new file stays behind: a renamed
// file is both.
func (c *cli) warnHalf(l *app.SyncLook, skip []string) {
	var gone, stays string
	for _, f := range l.Files {
		switch out := slices.Contains(skip, f.Path); {
		case !out && f.Code == "D":
			gone = f.Path
		case out && !f.Pointer && (f.Code == "?" || f.Code == "A"):
			stays = f.Path
		}
	}
	if gone != "" && stays != "" {
		c.warn(fmt.Sprintf("andre: %s would be removed from the repo while %s stays here: when they are one renamed file, leave out both", plain(gone), plain(stays)))
	}
}

// syncObject puts what the look found into the --json object.
func syncObject(out *syncOut, l *app.SyncLook, skip []string, message, id string) {
	out.Message, out.NoRemote, out.Plan = message, l.NoRemote, id
	for _, f := range l.Files {
		out.Files = append(out.Files, jsonSyncFile{Path: f.Path, Code: f.Code, Package: f.Package, Added: f.Added, Deleted: f.Deleted,
			Binary: f.Binary, Secret: f.Secret, Pointer: f.Pointer, LeftOut: slices.Contains(skip, f.Path)})
	}
	for _, e := range l.Earlier {
		out.EarlierSecrets = append(out.EarlierSecrets, jsonEarlier{Commit: e.Commit.Hash, Path: e.Path, Secret: e.Secret})
	}
	for _, x := range l.Push {
		out.Push = append(out.Push, jsonCommit{Hash: x.Hash, Subject: x.Subject})
	}
	for _, x := range l.Pull {
		out.Pull = append(out.Pull, jsonCommit{Hash: x.Hash, Subject: x.Subject})
	}
}

// syncResult puts what a sync did into the object. After an error it says what stayed. The sync is
// done once the last step ran, even when this machine cannot be read after it.
func (c *cli) syncResult(out *syncOut, rep app.SyncReport) {
	out.Committed, out.CommittedFiles = rep.Committed, rep.Files
	out.Pulled, out.Pushed, out.ChangedLinks = rep.Pulled, rep.Pushed, rep.Relink
	out.Synced, out.Submodules = rep.Last == app.SyncCheck, orEmpty(rep.Submodules)
	if rep.LinksErr != nil {
		out.LinksError = rep.LinksErr.Error()
	}
	if rep.Backup != "" { // the report has it with ~; the object has the whole path
		out.Backup = c.app.Paths.Expand(rep.Backup)
	}
	out.Resolve = orEmpty(rep.Resolve)
	if rep.Snapshot != nil {
		out.LinksKnown, out.InSync = true, rep.Snapshot.InSync
	}
}

// afterSync says what the links need now, in the object too, and returns the exit code.
func (c *cli) afterSync(out *syncOut, s *app.Snapshot) int {
	out.LinksKnown, out.InSync = true, s.InSync
	if s.InSync {
		return exitOK
	}
	next := "andre stow"
	if all, err := c.app.StowAll(s); err != nil {
		out.LinksError = err.Error()
		fmt.Fprintln(c.stdout, plain(err.Error()))
		next = "andre status"
	} else if len(all.Plan.Steps)+len(all.Plan.Conflicts) == 0 { // stow would change nothing
		next = "andre status"
	}
	fmt.Fprintf(c.stdout, "The links of this machine are out of date. Next: %s\n", next)
	return exitNo
}

// printLook shows what a sync would do, and returns how many possible secrets it would send.
func (c *cli) printLook(s *app.Snapshot, l *app.SyncLook, skip []string, message string) (secrets int) {
	fmt.Fprintf(c.stdout, "Sync %s (%s)\n\n", c.path(s.Repo.Root), plain(l.Git.Branch))
	for _, f := range l.Files {
		line := "  " + f.Code + " " + plain(f.Path) + "  " + f.Lines()
		if f.Pointer {
			line += "  a git repo inside: not synced"
		} else if slices.Contains(skip, f.Path) {
			line += "  left out"
		}
		if !slices.Contains(skip, f.Path) && f.Secret != "" {
			secrets++
			line += "  ! may be a secret: " + plain(f.Secret)
		}
		fmt.Fprintln(c.stdout, strings.TrimRight(line, " "))
	}
	for _, e := range l.Earlier {
		secrets++
		fmt.Fprintf(c.stdout, "  %s  ! may be a secret: %s\n", plain(e.Where()), plain(e.Secret))
	}
	files := len(l.Files) - len(skip)
	if files > 0 {
		fmt.Fprintf(c.stdout, "\nmessage  %s\n", plain(message))
	}
	fmt.Fprintf(c.stdout, "commit   %s\n", count(files, "file"))
	if !l.NoRemote {
		fmt.Fprintf(c.stdout, "push     %s\n", count(len(l.Push), "earlier commit"))
		fmt.Fprintf(c.stdout, "pull     %s, as of the last fetch\n", count(len(l.Pull), "commit"))
	}
	fmt.Fprintln(c.stdout)
	return secrets
}
