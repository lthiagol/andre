// Command andre manages a dotfiles repo and the links from a home into it.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode"

	"andre/internal/app"
	"andre/internal/machine"
)

// version is set by the Makefile from git.
var version = "dev"

// Exit codes.
const (
	exitOK    = 0
	exitNo    = 1 // out of sync, a conflict, or the answer was no
	exitError = 2
)

const help = `andre links the dotfiles of a repo into your home.

  andre                        the full-screen interface
  andre status                 state of each package; exit 1 when out of sync
  andre use <profile>          make a profile active and link it
  andre stow [package...]      no package: all that the profile has
  andre unstow <package...>    remove links (--copy leaves real files)
  andre sync                   commit, pull and push; exit 1 when links are old
  andre log [id] [-n count]    changes made here, newest first; an id shows one
  andre undo [id]              undo the newest change, or the one with that id
  andre import <path...>       copy files into a package and link them back
  andre local <package>        a file of this machine beside a shared file of it
  andre files [folder]         what is in a folder: packages, state, junk
  andre diff [path]            a file of the home beside its file in the repo
  andre move <path...>         files to another package: --from and --to
  andre take-out <path...>     files out of their package, into the trash
  andre fix [package]          finish or clean up a stopped change
  andre package list           packages: files, state here, profiles
  andre package show <name>    one package, and each file with its state
  andre package new <name>     an empty package
  andre package rename <a> <b> a package, its profiles and links
  andre package delete <name>  a package, to the trash; its links go
  andre profile list           profiles: includes, packages; * is active
  andre profile show <name>    one profile, and all it leads to
  andre profile new <name>     a profile; --include and --package
  andre profile edit <name>    its name, packages or includes
  andre profile rename <a> <b> a profile; config.yml follows if it is active
  andre profile delete <name>  a profile; its packages stay
  andre keep [path...]         take files that a program replaced into the repo
  andre init [folder]          set this machine up: a new repo, or one there
  andre skill [install]        the guide for agents; install adds a skill file
  andre help                   this text
  andre --version              the version
  --json                       one JSON object, for scripts and agents

use, stow, unstow, undo, keep, import, move, take-out, fix, and the
package and profile changes show the plan and ask first:
  --dry-run                    only show the plan
  --yes                        do not ask
  --plan <id>                  apply the plan that --dry-run showed,
                               if it is still the same
  --conflicts=repo|mine|skip   answer all conflicts: repo backs up your file,
                               mine copies it into the package
  --allow-secrets              let mine copy files that look like secrets

files, diff, move and take-out:
  --all                        files: also what is hidden: caches, history
  --package <name>             the package, when more have the path
  --from <package>             move: the package the files are in
  --to <package>               move: the package the files go to

sync shows the files and asks first:
  -m <message>                 the commit message; without it andre proposes one
  --leave-out <path>           keep a file or folder out; can be repeated
  --yes                        do not ask
  --allow-secrets              also commit files that may be secrets
  --dry-run                    only show the plan, and its id
  --plan <id>                  sync the plan that --dry-run showed,
                               if it is still the same

init:
  --clone <url>                clone a repo
  --remote <url>               the git remote of a new repo
  --profile <name>             the profile of this machine
  --force                      set up again
  --dry-run                    only show what init would do

local: the package has one shared file: git, ssh, bash, zsh, tmux or ghostty
  --name <machine>             the machine's name; default: the host name

import: paths are files of the home, or of the folder --from
  --to <package>               the package; a new one is made
  --from <folder>              a folder to copy from; paths are relative to it
  --copy-only                  copy the files, and link nothing
  --profile                    put the package in the active profile
  --extra                      make the package an extra: only on this machine
  --allow-secrets              let files that may be secrets be copied

profile new and profile edit; a list takes commas, and can be repeated:
  --include a,b                the includes of a new profile
  --package x,y                the packages of a new profile
  --name <new>                 rename the profile (edit)
  --add-package x,y            add packages, at the end (edit)
  --remove-package x,y         take packages out (edit)
  --add-include a,b            add includes, at the end (edit)
  --remove-include a,b         take includes out (edit)
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

// cli is one run of the command.
type cli struct {
	app            app.App
	stdin          io.Reader
	stdout, stderr io.Writer
	getenv         func(string) string

	json bool    // --json: stdout gets one object, and the text for people goes nowhere
	out  jsonOut // the command's object, when it has one
	// What the object says besides: errors, warnings, files that could not go back, and the backup
	// folders of this command and of an earlier run.
	errs, warnings, kept  []string
	backup, earlierBackup string
	// helpOut is stdout as it is. -h after a command prints the help there, and then there is no object.
	helpOut io.Writer
	helped  bool
	// sub is a command with its subcommand, "package list", which --json names. "" for the others.
	sub string
}

// run is main without the process: it returns the exit code.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	args, asJSON, err := takeJSON(args)
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if err != nil {
		c := &cli{stdout: io.Discard, stderr: stderr, json: true}
		c.errln("andre: " + err.Error())
		c.printJSON(stdout, name, exitError)
		return exitError
	}
	switch name {
	case "--version", "-version":
		fmt.Fprintln(stdout, "andre", version)
		return exitOK
	case "--skill", "-skill":
		fmt.Fprint(stdout, skillGuide)
		return exitOK
	case "skill":
		if len(args) == 1 {
			fmt.Fprint(stdout, skillGuide)
			return exitOK
		}
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, help)
		return exitOK
	}
	c := &cli{stdin: stdin, stdout: stdout, stderr: stderr, getenv: getenv, json: asJSON, helpOut: stdout}
	if asJSON {
		c.stdout = io.Discard
	}
	code := c.dispatch(args)
	if asJSON && !c.helped {
		if c.sub != "" {
			name = c.sub
		}
		c.printJSON(stdout, name, code)
	}
	return code
}

// commands are the commands of the repo. No name is the TUI.
func (c *cli) commands() map[string]func([]string) int {
	return map[string]func([]string) int{
		"": func([]string) int { return c.tui() }, "status": c.status, "use": c.use, "stow": c.stow, "unstow": c.unstow, "sync": c.sync, "log": c.log, "undo": c.undo, "keep": c.keep, "import": c.importCmd, "local": c.localCmd, "init": c.init,
		"package": c.packageCmd, "profile": c.profileCmd,
		"files": c.files, "diff": c.diff, "move": c.move, "take-out": c.takeOut, "fix": c.fix,
	}
}

// dispatch runs the command that args name, and returns its exit code. No name is the TUI.
func (c *cli) dispatch(args []string) int {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	command, ok := c.commands()[name]
	switch {
	case c.json && name == "":
		c.errln("andre --json needs a command: see andre help")
		return exitError
	case !ok && name != "skill": // skill is not run until it has the paths, below
		c.errln(fmt.Sprintf("andre: unknown command %q", name))
		fmt.Fprintf(c.stderr, "\n%s", help)
		return exitError
	}
	paths, err := machine.FindPaths(c.getenv)
	if err != nil {
		return c.fail(err)
	}
	c.app = app.App{Paths: paths, From: "command", Warn: func(err error) { c.warn("andre: " + plain(err.Error())) }}
	if name == "skill" {
		return c.skill(args[1:])
	}
	if len(args) == 0 {
		return command(nil)
	}
	return command(args[1:])
}

// fail prints an error and returns its exit code.
func (c *cli) fail(err error) int {
	// An error may span lines, so only its other control characters go.
	lines := strings.Split(err.Error(), "\n")
	for i := range lines {
		lines[i] = plain(lines[i])
	}
	c.errln("andre: " + strings.Join(lines, "\n"))
	return exitError
}

// errln prints a line to stderr and keeps it as an error text for --json. The text is plain: its
// callers have made it so. For --json the "andre: " at its start is left out.
func (c *cli) errln(line string) {
	c.errs = append(c.errs, strings.TrimPrefix(line, "andre: "))
	fmt.Fprintln(c.stderr, line)
}

// warn is errln for what does not make the command fail.
func (c *cli) warn(line string) {
	c.warnings = append(c.warnings, strings.TrimPrefix(line, "andre: "))
	fmt.Fprintln(c.stderr, line)
}

// parse reads flags and names in any order: the flag package alone stops at the first name.
// ok is false when the command is over, with its exit code.
func (c *cli) parse(f *flag.FlagSet, args []string) (names []string, code int, ok bool) {
	f.SetOutput(io.Discard)
	for {
		err := f.Parse(args)
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(c.helpOut, help)
			c.helped = true
			return nil, exitOK, false
		}
		if err != nil {
			c.errln(fmt.Sprintf("andre %s: %v; see andre help", f.Name(), err))
			return nil, exitError, false
		}
		rest := f.Args()
		if len(rest) == 0 {
			return names, exitOK, true
		}
		if used := len(args) - len(rest); used > 0 && args[used-1] == "--" {
			return append(names, rest...), exitOK, true
		}
		names, args = append(names, rest[0]), rest[1:]
	}
}

func (c *cli) usage(text string) int {
	c.errln("usage: andre " + text)
	return exitError
}

// path shows a path for people: with ~, and safe for a terminal.
func (c *cli) path(p string) string { return plain(c.app.Paths.Short(p)) }

// plain replaces control characters: a file name must not be able to drive the terminal.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// isTerminal reports whether f is a terminal. Tests swap it. /dev/null is a character device
// too, and it is what a script has as stdin.
var isTerminal = func(f any) bool {
	file, ok := f.(*os.File)
	if !ok {
		return false
	}
	fi, err := file.Stat()
	if err != nil || fi.Mode()&fs.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(fi, null)
}

// count is "1 file", "2 files".
func count(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}
