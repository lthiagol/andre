package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"andre/internal/app"
	"andre/internal/link"
)

// The limits of a diff: more bytes or lines than these are only given as sizes.
const (
	diffBytes   = 1 << 20
	diffLines   = 2000
	diffContext = 3 // equal lines shown around a change
)

// diffOut is the object of diff: each file that was compared.
type diffOut struct {
	jsonHead
	Files []jsonDiff `json:"files"`
}

// jsonDiff is a file of the home beside its file in the repo. Diff is the text of the difference, or
// why there is none: binary, very large, or not two files. Secret says why the file may be one; its text is not in the object.
type jsonDiff struct {
	Path    string `json:"path"` // in the home
	Package string `json:"package"`
	Source  string `json:"source"` // in the repo
	State   string `json:"state"`
	Equal   bool   `json:"equal"`
	Binary  bool   `json:"binary"`
	Secret  string `json:"secret"`
	Diff    string `json:"diff"`
}

// diff shows how a file of the home differs from its file in the package, as diff -u does. Without a
// path, every conflict. Exit 1 when something differs.
func (c *cli) diff(args []string) int {
	f := flag.NewFlagSet("diff", flag.ContinueOnError)
	pkg := f.String("package", "", "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) > 1 {
		return c.usage("diff [path] [--package <name>]")
	}
	obj := &diffOut{Files: []jsonDiff{}}
	c.out = obj
	s, err := c.readable()
	if err != nil {
		return c.fail(err)
	}
	var files []link.File
	if len(names) == 1 {
		paths, err := c.fullPaths(names)
		if err != nil {
			return c.fail(err)
		}
		_, files, err = c.app.Lookup(s, paths, *pkg)
		if errors.Is(err, app.ErrSeveral) { // the one that this machine uses is meant, when it is only one
			var here [][]link.File
			for _, p := range s.Packages {
				if _, got, e := c.app.Lookup(s, paths, p.Name); e == nil && p.Here != "" {
					here = append(here, got)
				}
			}
			if len(here) == 1 {
				files, err = here[0], nil
			}
		}
		if err != nil {
			return c.fail(lookupErr(err, "--package"))
		}
	} else {
		files = conflicts(s, *pkg)
	}
	if len(files) == 0 {
		fmt.Fprintln(c.stdout, "No conflicts.")
	}
	differ := false
	for _, f := range files {
		d, err := c.diffOf(f)
		if err != nil && len(names) == 1 && len(files) == 1 {
			return c.fail(err)
		}
		if err != nil { // one of several: the others are still compared
			d.Diff = "not compared: " + plain(c.app.ShortErr(err).Error())
		}
		obj.Files = append(obj.Files, d)
		c.printDiff(d)
		differ = differ || !d.Equal
	}
	if differ {
		return exitNo
	}
	return exitOK
}

// conflicts are the files of the wanted packages that are a conflict: a file that a program replaced,
// or something else that is in the way.
func conflicts(s *app.Snapshot, pkg string) []link.File {
	var out []link.File
	for _, p := range s.Packages {
		if p.Here == "" || pkg != "" && p.Name != pkg {
			continue
		}
		inTheWay := map[string]bool{} // a folder or link over more files is said once
		for _, f := range p.Files {
			if f.State != link.Conflict || inTheWay[f.At] {
				continue
			}
			inTheWay[f.At] = true
			out = append(out, f)
		}
	}
	return out
}

// diffOf compares a file of the home with its file in the repo.
func (c *cli) diffOf(f link.File) (jsonDiff, error) {
	d := jsonDiff{Path: f.Target, Package: f.Package, Source: f.Source, State: f.State.String()}
	if f.State == link.Conflict && f.At != f.Target {
		return d, fmt.Errorf("%s is in the way of %s: nothing to compare", c.path(f.At), c.path(f.Target))
	}
	home, err := c.app.Preview(f.Target, diffBytes)
	if err != nil {
		return d, err
	}
	repo, err := c.app.Preview(f.Source, diffBytes)
	if err != nil {
		return d, err
	}
	if !home.Mode.IsRegular() {
		return d, fmt.Errorf("%s is not a file: nothing to compare", c.path(f.Target))
	}
	if !repo.Mode.IsRegular() {
		return d, fmt.Errorf("%s is not a file: nothing to compare", c.path(f.Source))
	}
	for _, path := range []string{f.Target, f.Source} {
		if d.Secret == "" {
			if d.Secret, err = c.app.SecretIn(context.Background(), path); err != nil {
				return d, err
			}
		}
	}
	d.Binary = home.Binary || repo.Binary
	if d.Equal, err = c.app.Same(f.Target, f.Source); err != nil {
		return d, err
	}
	sizes := fmt.Sprintf("here %d bytes, in the repo %d bytes", home.Size, repo.Size)
	switch {
	case d.Equal || d.Secret != "":
		// Nothing is shown: the same, or a text that is not to be shown.
	case d.Binary:
		d.Diff = "binary: not compared, " + sizes
	case home.Cut || repo.Cut || len(splitKeep(string(home.Text))) > diffLines || len(splitKeep(string(repo.Text))) > diffLines:
		d.Diff = "very large: not compared, " + sizes
	default:
		d.Diff = unified(string(repo.Text), string(home.Text), c.path(f.Source), c.path(f.Target))
	}
	return d, nil
}

// printDiff shows a comparison for people: nothing when the files are the same.
func (c *cli) printDiff(d jsonDiff) {
	switch {
	case d.Equal:
	case d.Secret != "":
		fmt.Fprintf(c.stdout, "%s may be a secret (%s): its content is not shown\n", c.path(d.Path), plain(d.Secret))
	case strings.HasPrefix(d.Diff, "---"):
		fmt.Fprint(c.stdout, d.Diff)
	default:
		fmt.Fprintf(c.stdout, "%s: %s\n", c.path(d.Path), d.Diff)
	}
}

// diffOp is a line that is in both texts (' '), only in the repo ('-') or only in the home ('+').
type diffOp struct {
	op   byte
	line string
}

// unified is the difference of two texts in the form of diff -u: the repo first, then the home, and
// diffContext equal lines around each change. The lines are plain: a file's escape codes do not
// reach the terminal.
func unified(repo, home, repoName, homeName string) string {
	ops := lineDiff(splitKeep(repo), splitKeep(home))
	keep := make([]bool, len(ops))
	for i, o := range ops {
		if o.op == ' ' {
			continue
		}
		for k := max(0, i-diffContext); k <= min(len(ops)-1, i+diffContext); k++ {
			keep[k] = true
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", plain(repoName), plain(homeName))
	for i := 0; i < len(ops); {
		if !keep[i] {
			i++
			continue
		}
		j := i
		for j < len(ops) && keep[j] {
			j++
		}
		oldStart, newStart, oldN, newN := 1, 1, 0, 0
		for k, o := range ops {
			if k < i {
				if o.op != '+' {
					oldStart++
				}
				if o.op != '-' {
					newStart++
				}
			}
			if k >= i && k < j {
				if o.op != '+' {
					oldN++
				}
				if o.op != '-' {
					newN++
				}
			}
		}
		fmt.Fprintf(&b, "@@ -%s +%s @@\n", span(oldStart, oldN), span(newStart, newN))
		for _, o := range ops[i:j] {
			b.WriteByte(o.op)
			b.WriteString(show(o.line))
			b.WriteByte('\n')
			if !strings.HasSuffix(o.line, "\n") {
				b.WriteString("\\ No newline at end of file\n")
			}
		}
		i = j
	}
	return b.String()
}

// span is the range of a hunk in diff -u: its first line, and its count when that is not one.
func span(start, n int) string {
	switch n {
	case 0:
		return fmt.Sprintf("%d,0", start-1)
	case 1:
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d,%d", start, n)
}

// splitKeep is the lines of a text, each with its end, when it has one.
func splitKeep(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// lineDiff is the lines of a and b in order, each kept, removed or added. Of two ways, it takes the
// one with the longer common part first.
func lineDiff(a, b []string) []diffOp {
	// same[i][j] is the length of the longest common part of a[i:] and b[j:].
	same := make([][]int, len(a)+1)
	for i := range same {
		same[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				same[i][j] = same[i+1][j+1] + 1
			} else {
				same[i][j] = max(same[i+1][j], same[i][j+1])
			}
		}
	}
	var out []diffOp
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			out = append(out, diffOp{' ', a[i]})
			i, j = i+1, j+1
		case j == len(b) || i < len(a) && same[i+1][j] >= same[i][j+1]:
			out = append(out, diffOp{'-', a[i]})
			i++
		default:
			out = append(out, diffOp{'+', b[j]})
			j++
		}
	}
	return out
}

// show is a line as it is written: without its end, with carriage returns marked. Tabs stay.
func show(line string) string {
	parts := strings.Split(strings.ReplaceAll(strings.TrimSuffix(line, "\n"), "\r", "^M"), "\t")
	for i := range parts {
		parts[i] = plain(parts[i])
	}
	return strings.Join(parts, "\t")
}
