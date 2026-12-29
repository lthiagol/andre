package main

import (
	"bytes"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"andre/internal/repo"
)

// skillGuide is the guide for agents, as andre skill prints it. It is skill.md, as it is.
//
//go:embed skill.md
var skillGuide string

// Where skill install puts the skill: <folder>/andre/SKILL.md.
const (
	skillDir  = "andre"
	skillFile = "SKILL.md"
	// skillMark is the line that makes a file one of ours. Install replaces such a file and keeps any other.
	skillMark = `<!-- Written by "andre skill install". -->`
)

// skillText is the SKILL.md that install writes. It points to the guide, so it stays true when the guide changes.
const skillText = "---\n" +
	"name: andre\n" +
	"description: Use the andre CLI to look at and change the user's dotfiles - link or unlink packages, switch the profile of this machine, sync the dotfiles repo. Use when the user asks about their dotfiles, a config file that is a link into a dotfiles repo, or andre.\n" +
	"---\n" +
	skillMark + "\n" +
	"\n" +
	"Run `andre skill` and follow the guide it prints. It comes from the installed andre, so it fits that version.\n"

// skillOut is the object of skill install: the file, what has to be done with it (write, replace, or
// none when it is already there), and whether this run did it.
type skillOut struct {
	jsonHead
	Path    string `json:"path"`
	Action  string `json:"action"`
	Written bool   `json:"written"`
	Backup  string `json:"backup"` // where the replaced file is, "" when there was none
}

// skill runs andre skill install [folder] [--dry-run]. Without a folder the skill goes to the
// skills folder of the home.
func (c *cli) skill(args []string) int {
	var dryRun bool
	f := flag.NewFlagSet("skill", flag.ContinueOnError)
	f.BoolVar(&dryRun, "dry-run", false, "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) == 0 || names[0] != "install" || len(names) > 2 {
		return c.usage("skill install [folder] [--dry-run]")
	}
	if len(names) == 1 {
		return c.installSkill(skillsFolder(c.app.Paths.Home), false, dryRun)
	}
	dir, err := filepath.Abs(c.app.Paths.Expand(names[1]))
	if err != nil {
		return c.fail(err)
	}
	return c.installSkill(dir, true, dryRun)
}

// skillsFolder is where install puts the skill when no folder is named: ~/.claude/skills, or
// ~/.agents/skills when that one is there and ~/.claude/skills is not.
func skillsFolder(home string) string {
	claude, agents := filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".agents", "skills")
	if !present(claude) && present(agents) {
		return agents
	}
	return claude
}

// present says whether something is at p. A link counts, also one that leads nowhere.
func present(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// installSkill writes the skill into dir. named is set when the folder was named on the command
// line: then a link into a git repo is allowed, as the user chose it.
func (c *cli) installSkill(dir string, named, dryRun bool) int {
	target := filepath.Join(dir, skillDir, skillFile)
	if !named {
		// Every folder up to the home: stow can have made ~/.claude itself the link.
		for p := filepath.Dir(target); p != c.app.Paths.Home && p != filepath.Dir(p); p = filepath.Dir(p) {
			if root, ok := intoRepo(p); ok {
				return c.fail(fmt.Errorf("%s is a link into the git repo %s: name the folder on the command line to allow it", c.path(p), c.path(root)))
			}
		}
	}
	state, err := c.skillState(target)
	if err != nil {
		return c.fail(err)
	}
	out := &skillOut{Path: target, Action: map[string]string{skillNew: "write", skillOurs: "replace", skillSame: "none"}[state]}
	c.out = out
	switch {
	case state == skillSame:
		fmt.Fprintf(c.stdout, "Already there: %s\n", c.path(target))
	case dryRun && state == skillOurs:
		fmt.Fprintf(c.stdout, "Would replace %s\n", c.path(target))
	case dryRun:
		fmt.Fprintf(c.stdout, "Would write %s\n", c.path(target))
	default:
		backup, err := c.app.WriteSkill(target, func() (string, error) {
			backup := ""
			if state == skillOurs { // the user can have written in it
				var err error
				if backup, err = c.backUpSkill(target); err != nil {
					return "", fmt.Errorf("back up %s: %w (nothing was changed)", c.path(target), err)
				}
				fmt.Fprintf(c.stdout, "Backup: %s\n", c.path(backup))
			}
			if err := writeSkill(target, backup); err != nil {
				return "", fmt.Errorf("write %s: %w", c.path(target), err)
			}
			return backup, nil
		})
		if err != nil {
			return c.fail(err)
		}
		out.Backup = backup
		out.Written = true
		fmt.Fprintf(c.stdout, "Wrote %s\n", c.path(target))
	}
	return exitOK
}

// What is at the target of install: nothing, the text install writes, or an older file of ours.
const (
	skillNew  = ""
	skillSame = "same"
	skillOurs = "ours"
)

// skillState says what is at target, and checks that what is above it are folders, as far as they
// are there. A file that is not ours is an error: install never overwrites it.
func (c *cli) skillState(target string) (string, error) {
	for p := filepath.Dir(target); p != filepath.Dir(p); p = filepath.Dir(p) {
		fi, err := os.Stat(p)
		switch {
		case err == nil && !fi.IsDir():
			return "", fmt.Errorf("%s is not a folder", c.path(p))
		case os.IsNotExist(err) && present(p):
			return "", fmt.Errorf("%s is a link that leads nowhere", c.path(p))
		case err != nil && !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR): // that one is said for the folder above
			return "", err
		}
	}
	shown := c.path(target)
	fi, err := os.Lstat(target)
	switch {
	case os.IsNotExist(err):
		return skillNew, nil
	case err != nil:
		return "", err
	case fi.Mode()&fs.ModeSymlink != 0:
		return "", fmt.Errorf("%s is a link: andre will not write through it", shown)
	case fi.IsDir():
		return "", fmt.Errorf("%s is a folder", shown)
	case !fi.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a regular file", shown)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return "", err
	}
	switch {
	case string(data) == skillText:
		return skillSame, nil
	case slices.Contains(strings.Split(string(data), "\n"), skillMark):
		return skillOurs, nil
	}
	return "", fmt.Errorf("%s is not written by andre: move it away or remove it, andre does not overwrite it", shown)
}

// intoRepo says whether p is a link that leads into a git repo, and gives that repo's folder. A
// link that leads nowhere is not one: writing through it fails with its own error.
func intoRepo(p string) (string, bool) {
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		return "", false
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	for dir := real; ; {
		if present(filepath.Join(dir, ".git")) || present(filepath.Join(dir, repo.File)) {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// backUpSkill copies the file at target to a new folder with andre's other backups.
func (c *cli) backUpSkill(target string) (string, error) {
	data, err := os.ReadFile(target)
	if err != nil {
		return "", err
	}
	parent := filepath.Join(c.app.Paths.State, "backup")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(parent, time.Now().Format("2006-01-02T15-04-05")+"-skill-")
	if err != nil {
		return "", err
	}
	to := filepath.Join(dir, skillFile)
	return to, os.WriteFile(to, data, 0o600)
}

// writeSkill writes skillText to target: a temp file beside it, flushed, then put in place, so a
// file is never half written. backup is the copy of the file that it replaces, "" when none is
// there: a file that came or changed since the check stays, and is an error.
func writeSkill(target, backup string) (err error) {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, skillFile+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.WriteString(skillText); err != nil {
		return err
	}
	// CreateTemp makes the file 0600; the umask does not apply to Chmod, so this is exact.
	if err = tmp.Chmod(0o644); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if backup == "" {
		if err = os.Link(tmp.Name(), target); err != nil { // fails when something is there
			return err
		}
		return os.Remove(tmp.Name())
	}
	was, err := os.ReadFile(backup)
	if err != nil {
		return err
	}
	now, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	if !bytes.Equal(was, now) {
		return errors.New("it changed just now: try again")
	}
	return os.Rename(tmp.Name(), target)
}
