package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"andre/internal/ignore"
	"andre/internal/link"
	"andre/internal/repo"
)

// localProgram is a program that andre local knows. Its shared file is in a package: the include goes
// into it, and the second file is this machine's own, beside it in a package of its own.
type localProgram struct {
	name    string
	shared  []string       // the shared file, by its path in the home: the package has one of these
	second  string         // this machine's file, by its path in the home and in its package
	reads   *regexp.Regexp // a whole line of the shared file that reads the second file; nil: git is asked
	include string         // the include, with \n; see join for the line ends
	first   bool           // the include goes first in the file, not last
	crlf    bool           // the program takes \r\n as the end of a line
	mode    fs.FileMode    // of the second file
	note    string         // the comment that the second file holds
}

// localPrograms are the programs that andre local knows, in the order of the help.
var localPrograms = []localProgram{
	{name: "git", shared: []string{".gitconfig", ".config/git/config"}, second: ".gitconfig.local",
		include: "[include]\n\tpath = ~/.gitconfig.local\n", mode: 0o644, crlf: true,
		note: "# Settings of this machine only. Read after the shared config, so its values win."},
	{name: "ssh", shared: []string{".ssh/config"}, second: ".ssh/config.local", reads: regexp.MustCompile(`(?i)^\s*include(\s+|\s*=\s*)([^\s#]\S*\s+)*"?(~/\.ssh/)?config\.local"?(\s|$)`),
		include: "Include ~/.ssh/config.local\n", first: true, mode: 0o600, crlf: true,
		note: "# Settings of this machine only. Read first, so its values win."},
	{name: "bash", shared: []string{".bashrc"}, second: ".bashrc.local", reads: shellReads(".bashrc.local"),
		include: "if [ -f ~/.bashrc.local ]; then . ~/.bashrc.local; fi\n", mode: 0o644,
		note: "# Settings of this machine only. Run after .bashrc."},
	{name: "zsh", shared: []string{".zshrc"}, second: ".zshrc.local", reads: shellReads(".zshrc.local"),
		include: "if [ -f ~/.zshrc.local ]; then . ~/.zshrc.local; fi\n", mode: 0o644,
		note: "# Settings of this machine only. Run after .zshrc."},
	{name: "tmux", shared: []string{".tmux.conf", ".config/tmux/tmux.conf"}, second: ".tmux.conf.local", reads: regexp.MustCompile(`^source(-file)?[ \t]+(-[qv]+[ \t]+)*"?~/\.tmux\.conf\.local"?[ \t]*$`),
		include: "source-file -q ~/.tmux.conf.local\n", mode: 0o644,
		note: "# Settings of this machine only. Read after the shared config."},
	{name: "ghostty", shared: []string{".config/ghostty/config"}, second: ".config/ghostty/local", reads: regexp.MustCompile(`^\s*config-file\s*=\s*"?\??(~/\.config/ghostty/)?local"?\s*$`),
		include: "config-file = ?local\n", mode: 0o644, crlf: true,
		note: "# Settings of this machine only. Read after the shared config."},
}

// localFacts is what a local change did to its shared file, for its undo. Shared is the file's path
// in its package, Base the package; Added is false when the include was there already.
type localFacts struct {
	Base   string
	Shared string
	Added  bool
	Sum    string // sha256 of the shared file as the change left it
}

// shellReads is a line of a shell file that reads the second file: alone, or when the file is there.
// Only a line that is not indented counts: another can be in a function, or under a condition.
func shellReads(second string) *regexp.Regexp {
	name := `/` + regexp.QuoteMeta(second)
	path := `(~` + name + `|"?(\$HOME|\$\{HOME\})"?` + name + `"?)` // a quoted ~ is no home
	test := `\[\[? -[efrs] ` + path + ` \]\]?`
	return regexp.MustCompile(`^(if ` + test + `; then |` + test + ` && )?(\.|source) ` + path + `(; fi)?[ \t]*([ \t]#.*)?$`)
}

// includes says whether the shared file at path, rel in its package, reads the second file already, for
// every use of it. In doubt it does not: a file that is read twice does less harm than one that is never
// read.
func (a App) includes(p localProgram, path, rel string, text []byte) (bool, error) {
	if p.reads == nil {
		all, err := a.Git.Includes(context.Background(), path)
		return slices.ContainsFunc(all, func(x string) bool {
			return x == "~/"+p.second || rel == ".gitconfig" && x == p.second // git takes it from the folder of the file
		}), err
	}
	for _, line := range strings.Split(string(text), "\n") {
		if p.name == "ssh" && sshBlock.MatchString(strings.TrimSpace(line)) {
			return false, nil // what follows is for some hosts only
		}
		if p.reads.MatchString(line) {
			return true, nil
		}
	}
	return false, nil
}

var sshBlock = regexp.MustCompile(`(?i)^(host|match)(\s|=)`)

// localSupported names the shared files that andre local knows, for the refusals.
func localSupported() string {
	var out []string
	for _, p := range localPrograms {
		out = append(out, p.name+" ("+strings.Join(p.shared, " or ")+")")
	}
	return strings.Join(out, ", ")
}

// localProgramOf is the program of a package: the one shared file that the package has.
func localProgramOf(root, pkg string) (localProgram, string, error) {
	var prog localProgram
	var found []string
	for _, p := range localPrograms {
		for _, rel := range p.shared {
			if fi, err := os.Lstat(filepath.Join(root, pkg, filepath.FromSlash(rel))); err == nil && !fi.IsDir() {
				prog = p
				found = append(found, rel)
			}
		}
	}
	switch {
	case len(found) == 1:
		return prog, found[0], nil
	case len(found) == 0:
		return localProgram{}, "", fmt.Errorf("%s has none of the shared files andre local knows: %s", pkg, localSupported())
	default:
		return localProgram{}, "", fmt.Errorf("%s has %s: andre local needs one shared file, and knows %s", pkg, strings.Join(found, " and "), localSupported())
	}
}

// PlanLocal plans this machine's own file for a program: the include in the shared file of pkg, a new
// package pkg-machine with the file that the include reads, and that package in the active profile.
//
// The order, and how each step is undone:
//  1. The package and its file are made. Undo: they go.
//  2. The active profile lists the package. Undo: the old bytes.
//  3. The file of this machine is linked into the home. Undo: the link goes.
//  4. The include goes into the shared file, when it has none. Undo: the old bytes, from the backup.
//
// The include goes last: until it is there, nothing reads the file of this machine, and once it is,
// the file is linked. A run that a kill stopped leaves a package with nothing but this file in it,
// and the next run goes on from there.
func (a App) PlanLocal(s *Snapshot, pkg, machine string) (_ *Change, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	active := s.Config.Profile
	if active == "" {
		return nil, errors.New("this machine has no active profile: andre use <profile> first")
	}
	p := s.pkg(pkg)
	if p == nil {
		return nil, s.noPackage(pkg)
	}
	prog, rel, err := localProgramOf(s.Repo.PackagesDir, pkg)
	if err != nil {
		return nil, err
	}
	shared := filepath.Join(s.Repo.PackagesDir, pkg, filepath.FromSlash(rel))
	if fi, err := os.Lstat(shared); err != nil {
		return nil, err
	} else if fi.Mode()&fs.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a link in the repo: andre local does not change links", shared)
	}
	if i := slices.IndexFunc(p.Files, func(f link.File) bool { return f.Rel == rel }); i < 0 || p.Files[i].State != link.Linked {
		return nil, fmt.Errorf("%s is not linked here: run andre stow %s first", rel, pkg)
	}
	if machine == "" {
		return nil, errors.New("the machine needs a name: give one with --name")
	}
	name := pkg + "-" + machine
	dir := filepath.Join(s.Repo.PackagesDir, name)
	second := filepath.Join(dir, filepath.FromSlash(prog.second))
	resumed := exists(dir) // a stopped run of this change may have left it: see below
	if !resumed {
		if err := s.Repo.FreeName(name, ""); err != nil {
			return nil, err
		}
	}
	home := filepath.Join(a.Paths.Home, filepath.FromSlash(prog.second))
	linked := false
	if was, err := lookAt(home); err != nil {
		return nil, err
	} else if was.exists && resumed && isSameFile(home, second) {
		linked = true // a stopped run made the link already
	} else if was.exists && was.dest != "" {
		return nil, fmt.Errorf("%s is a link here already", home)
	} else if was.exists {
		return nil, fmt.Errorf("%s is a file here already: import it with andre import ~/%s --to %s", home, prog.second, name)
	}
	reached := s.reaching(active)
	for _, q := range s.Packages {
		if q.Here != "" && q.Name != name && slices.ContainsFunc(q.Files, func(f link.File) bool { return f.Rel == prog.second }) {
			return nil, fmt.Errorf("%s is in %s already: when that is of another machine, give this one a profile of its own first, with andre profile new", prog.second, q.Name)
		}
	}

	for _, q := range reached {
		for _, e := range q.Entries {
			if other := s.pkg(e.Package); other != nil && other.Name != name && slices.ContainsFunc(other.Files, func(f link.File) bool { return f.Rel == prog.second }) {
				return nil, fmt.Errorf("profile %s has %s, which has a %s too: give this machine a profile of its own first, with andre profile new", q.Name, other.Name, prog.second)
			}
		}
	}
	if err := a.sendsFile(s, name, second, prog.second); err != nil {
		return nil, err
	}

	old, err := os.ReadFile(shared)
	if err != nil {
		return nil, err
	}
	facts := &localFacts{Base: pkg, Shared: rel}
	there, err := a.includes(prog, shared, rel, old)
	if err != nil {
		return nil, err
	}
	if !there {
		facts.Added, facts.Sum = true, sumOf(prog.join(old))
	}

	c := &Change{Title: "Local " + pkg + " on " + machine, Plan: &link.Plan{}, was: s.Config, now: s.Config, root: s.Repo.PackagesDir, repo: s.Repo.Root,
		logged: Activity{Do: "local", Package: name, Lists: []string{active}, Files: []string{prog.second}, Local: facts}, LocalFile: second}
	if facts.Added {
		at := "the end"
		if prog.first {
			at = "the start"
		}
		c.Repo = append(c.Repo, fmt.Sprintf("%s/%s: the include of ~/%s goes at %s", pkg, rel, prog.second, at))
	} else {
		c.Repo = append(c.Repo, fmt.Sprintf("%s/%s: the include is there already", pkg, rel))
	}
	c.Repo = append(c.Repo, fmt.Sprintf("a new package %s, with %s", name, prog.second),
		fmt.Sprintf("%s: %s is listed in profile %s", repo.File, name, active))
	if base := filepath.Base(prog.second); facts.Added && base != "local" && bytes.Contains(old, []byte(base)) {
		c.Notes = append(c.Notes, fmt.Sprintf("%s/%s names %s already, but not as an include for every use: look at it", pkg, rel, base))
	}
	for _, q := range reached {
		c.Notes = append(c.Notes, fmt.Sprintf("every machine with profile %s gets %s", q.Name, name))
	}
	prof, _ := s.Repo.Profile(active)
	listed := slices.Contains(prof.Packages, name)
	// A package with nothing but this file is a stopped run's, unless the run was all done: then it exists.
	elsewhere := slices.ContainsFunc(s.Repo.Profiles, func(q repo.Profile) bool { return q.Name != active && slices.Contains(q.Packages, name) })
	if resumed && (elsewhere || !localLeft(dir, prog) || listed && linked && !facts.Added) {
		return nil, fmt.Errorf("%s exists: edit its file: %s", name, second)
	}
	list := prof.Packages
	if !listed {
		list = append(slices.Clone(prof.Packages), name)
	}
	set := func(e *repo.Edit) error { return e.SetPackages(active, list) }
	if !listed {
		if err := set(s.Repo.Edit()); err != nil {
			return nil, err
		}
	}
	// For the review only: the links are planned when the file is there.
	if !linked {
		c.Plan.Steps = []link.Step{{Kind: link.KindLink, Package: name, Rel: prog.second, Source: second, Target: home}}
	}

	c.parts = append(c.parts, localPackage(s, name, prog))
	if !listed {
		c.parts = append(c.parts, listsPart(s, set))
	}
	if !linked {
		c.parts = append(c.parts, a.linksPart(func() (*link.Plan, error) { return a.linkTo(s, name, []string{prog.second}, planned(c.Plan)) }))
	}
	if facts.Added {
		c.parts = append(c.parts, a.localShared(prog, shared, old))
	}
	c.tidy = []string{filepath.Join(s.Repo.PackagesDir, pkg)}
	if resumed {
		c.tidy = append(c.tidy, dir)
	}
	c.looks = append(treeOf(dir), shared, home)
	c.looks, c.yml = append(c.looks, a.repoFiles(s)...), s.Repo.Raw()
	return c, nil
}

// reaching are the profiles whose machines get what the profile lists: itself, and each that includes
// it, also through another.
func (s *Snapshot) reaching(profile string) []Profile {
	found := map[string]bool{profile: true}
	for grew := true; grew; {
		grew = false
		for _, p := range s.Profiles {
			if !found[p.Name] && slices.ContainsFunc(p.Includes, func(x string) bool { return found[x] }) {
				found[p.Name], grew = true, true
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(s.Profiles), func(p Profile) bool { return !found[p.Name] })
}

// sendsFile refuses a file of this machine that git or andre ignores: it would never be sent or linked,
// while the profile and the shared file count on it.
func (a App) sendsFile(s *Snapshot, pkg, path, rel string) error {
	ignored, err := a.Git.Ignored(context.Background(), s.Repo.Root, path)
	if err != nil {
		return err
	}
	if ignored {
		return fmt.Errorf("git ignores %s, so no sync would send it: git check-ignore -v %s names the rule", path, a.shellPath(path))
	}
	rules, err := ignore.Load(filepath.Join(s.Repo.PackagesDir, pkg), a.Paths.Home, s.Repo.Ignore)
	if err != nil {
		return err
	}
	if rules.Excluded(rel) {
		return fmt.Errorf("andre ignores %s in %s, so it would not be linked: see ignore in %s, or the ignore files of stow", rel, pkg, repo.File)
	}
	return nil
}

// localLeft says whether dir holds nothing but the file of this machine, with its text: what a stopped
// run of local leaves in it.
func localLeft(dir string, prog localProgram) bool {
	file := filepath.Join(dir, filepath.FromSlash(prog.second))
	ok := true
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			ok = false
		case path == dir || d.IsDir() || ourTemp.MatchString(d.Name()):
		case path != file:
			ok = false
		default:
			data, err := os.ReadFile(path)
			ok = ok && err == nil && string(data) == prog.note+"\n"
		}
		return nil
	})
	return ok
}

// isSameFile says whether the paths are the same file, through links.
func isSameFile(path, other string) bool {
	a, err := os.Stat(path)
	if err != nil {
		return false
	}
	b, err := os.Stat(other)
	return err == nil && os.SameFile(a, b)
}

// join is the text of a file with the include in it; its other bytes stay as they are. The include has
// the line end of the line beside it, when the program takes that.
func (p localProgram) join(text []byte) []byte {
	old := string(text)
	beside, _, _ := strings.Cut(old, "\n")
	if !p.first {
		beside = strings.TrimSuffix(old, "\n")
		beside = beside[strings.LastIndex(beside, "\n")+1:]
		if !strings.HasSuffix(old, "\n") { // the line before it has one
			beside, _, _ = strings.Cut(old, "\n")
		}
	}
	eol := "\n"
	if p.crlf && strings.HasSuffix(beside, "\r") {
		eol = "\r\n"
	}
	inc := strings.ReplaceAll(p.include, "\n", eol)
	if p.first {
		return []byte(inc + old)
	}
	if old != "" && !strings.HasSuffix(old, "\n") {
		old += eol
	}
	if strings.HasSuffix(strings.TrimRight(old, "\r\n"), "\\") {
		old += eol // the backslash takes the next line as its own: an empty one
	}
	return []byte(old + inc)
}

// sumOf is the sha256 of data, as hex.
func sumOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// localShared puts the include into the shared file. The old version goes to a backup folder first,
// and the undo of the change takes its bytes from there.
func (a App) localShared(prog localProgram, path string, old []byte) part {
	return filePart("the shared file", path, func(j *job) error {
		now, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(now, old) {
			return fmt.Errorf("%s: %w", path, link.ErrChanged)
		}
		fi, err := os.Stat(path)
		if err != nil {
			return err
		}
		dir := a.backupFolder()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		copied := filepath.Join(dir, filepath.Base(path))
		if err := writeFresh(copied, bytes.NewReader(old), fi.Mode().Perm()); err != nil {
			return err
		}
		j.rep.Backup = dir
		j.rep.Saved = append(j.rep.Saved, link.Saved{Path: path, Copy: copied})
		return putFile(path, prog.join(old))
	})
}

// putFile puts data in place of the file at path, through a temporary file beside it. The file
// keeps its mode.
func putFile(path string, data []byte) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp := tempName(path)
	if err := writeFresh(tmp, bytes.NewReader(data), fi.Mode().Perm()); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// localPackage makes the package of this machine with its file, unless a stopped run made them. Its
// undo takes back what this part made.
func localPackage(s *Snapshot, name string, prog localProgram) part {
	dir := filepath.Join(s.Repo.PackagesDir, name)
	file := filepath.Join(dir, filepath.FromSlash(prog.second))
	var folders []string // made for the file, outermost first
	wrote := false
	return part{name: "the new package",
		do: func(*job) error {
			wrote, folders = false, nil
			if !exists(dir) {
				if err := s.Repo.NewPackage(name); err != nil {
					return err
				}
				folders = append(folders, dir)
			}
			var missing []string
			for d := filepath.Dir(file); d != dir && !exists(d); d = filepath.Dir(d) {
				missing = append(missing, d)
			}
			for _, d := range slices.Backward(missing) {
				if err := os.Mkdir(d, 0o755); err != nil {
					return err
				}
				folders = append(folders, d)
			}
			if exists(file) {
				return nil
			}
			// Whole or not at all: half a file would look like the user's own to the next run.
			tmp := tempName(file)
			err := writeFresh(tmp, strings.NewReader(prog.note+"\n"), prog.mode)
			if err == nil {
				err = os.Rename(tmp, file)
			}
			if err != nil {
				os.Remove(tmp)
				return err
			}
			wrote = true
			return nil
		},
		undo: func(*job) error {
			if wrote {
				if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			}
			removeEmpty(folders)
			return nil
		},
	}
}

// undoLocal takes a local change back: its links, its package and its place in the profile, as
// DeletePackage takes them, and the include when the shared file still has what the change left in
// it. Else the include stays, and the note says so.
func (a App) undoLocal(s *Snapshot, x Activity, killed bool) (*Change, error) {
	var c *Change
	switch {
	case s.pkg(x.Package) != nil:
		if len(x.Lists) == 1 {
			if err := s.notListed(x.Package, x.Lists[0]); err != nil {
				return nil, err
			}
		}
		var err error
		if c, err = a.DeletePackage(s, x.Package); err != nil {
			return nil, err
		}
	case killed:
		c = a.logOnly(s)
	default:
		return nil, fmt.Errorf("%w: %s is not in the repo now", ErrNoUndo, x.Package)
	}
	if x.Local == nil || !x.Local.Added {
		return c, nil
	}
	for _, q := range s.Packages {
		if q.Name != x.Package && slices.ContainsFunc(q.Files, func(f link.File) bool { return slices.Contains(x.Files, f.Rel) }) {
			c.Notes = append(c.Notes, fmt.Sprintf("the include stays in %s/%s: %s needs it", x.Local.Base, x.Local.Shared, q.Name))
			return c, nil
		}
	}
	path := filepath.Join(s.Repo.PackagesDir, x.Local.Base, filepath.FromSlash(x.Local.Shared))
	c.tidy = append(c.tidy, filepath.Join(s.Repo.PackagesDir, x.Local.Base))
	i := slices.IndexFunc(x.Saved, func(sv link.Saved) bool { return sv.Path == path })
	if i < 0 {
		return nil, fmt.Errorf("%w: the old %s is not in the log", ErrNoUndo, path)
	}
	old, err := os.ReadFile(x.Saved[i].Copy)
	if err != nil {
		return nil, fmt.Errorf("%w: the backup of %s: %w", ErrNoUndo, path, err)
	}
	now, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	label := x.Local.Base + "/" + x.Local.Shared
	switch sum := sumOf(now); {
	case sum == x.Local.Sum:
		c.parts = append(c.parts, filePart("the shared file", path, func(*job) error { return putFile(path, old) }))
		c.Repo = append(c.Repo, label+": the include leaves")
	case sum == sumOf(old): // a killed undo put it back already
	default:
		c.Notes = append(c.Notes, label+" was changed since, so its include stays: take it out by hand")
	}
	return c, nil
}

// localWire is localFacts as the log writes it.
type localWire struct {
	Base, Shared, Sum exact
	Added             bool
}

func localToWire(x *localFacts) *localWire {
	if x == nil {
		return nil
	}
	return &localWire{Base: exact(x.Base), Shared: exact(x.Shared), Sum: exact(x.Sum), Added: x.Added}
}

func (w *localWire) facts() *localFacts {
	if w == nil {
		return nil
	}
	return &localFacts{Base: string(w.Base), Shared: string(w.Shared), Sum: string(w.Sum), Added: w.Added}
}
