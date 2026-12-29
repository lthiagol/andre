package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strings"

	"andre/internal/app"
	"andre/internal/link"
)

// filesOut is the object of files: a folder, and what is in it.
type filesOut struct {
	jsonHead
	Folder string            `json:"folder"`
	Files  []jsonFolderEntry `json:"files"`
}

// jsonFolderEntry is one file or folder of the folder: its package and state, and what may make it junk or a secret.
type jsonFolderEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Kind    string `json:"kind"` // folder, link or file; a link to a folder is a link
	Size    int64  `json:"size"`
	Package string `json:"package"`
	State   string `json:"state"`
	Junk    string `json:"junk"`
	Secret  string `json:"secret"`
}

// fileKind is what an entry is, as the object names it.
func fileKind(e app.Entry) string {
	switch {
	case e.Link:
		return "link"
	case e.Dir:
		return "folder"
	}
	return "file"
}

func (c *cli) files(args []string) int {
	var all bool
	f := flag.NewFlagSet("files", flag.ContinueOnError)
	f.BoolVar(&all, "all", false, "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	if len(names) > 1 {
		return c.usage("files [folder] [--all]")
	}
	folder := "~"
	if len(names) == 1 {
		folder = names[0]
	}
	paths, err := c.fullPaths([]string{folder})
	if err != nil {
		return c.fail(err)
	}
	obj := &filesOut{Folder: filepath.Clean(paths[0]), Files: []jsonFolderEntry{}}
	c.out = obj
	s, err := c.readable()
	if err != nil {
		return c.fail(err)
	}
	list, err := c.app.List(context.Background(), s, obj.Folder, all)
	if err != nil {
		return c.fail(err)
	}
	for _, e := range list {
		je := jsonFolderEntry{Name: e.Name, Path: e.Path, Kind: fileKind(e), Size: e.Size, Package: e.Package, Junk: e.Junk, Secret: e.Secret}
		if e.Package != "" {
			je.State = e.State.String()
		}
		if e.Dir {
			je.Size = 0
		}
		obj.Files = append(obj.Files, je)
	}
	if len(list) == 0 {
		fmt.Fprintf(c.stdout, "Nothing in %s.\n", c.path(obj.Folder))
		return exitOK
	}
	name, pkg := 0, 0
	for _, e := range obj.Files {
		name = max(name, len([]rune(plain(e.Name))))
		pkg = max(pkg, len([]rune(plain(e.Package))))
	}
	for _, e := range obj.Files {
		size := ""
		if e.Kind != "folder" {
			size = fmt.Sprintf("%d B", e.Size)
		}
		var note []string
		if e.Junk != "" {
			note = append(note, "junk: "+e.Junk)
		}
		if e.Secret != "" {
			note = append(note, "may be a secret: "+e.Secret)
		}
		line := fmt.Sprintf("%-*s  %-6s  %8s  %-*s  %-13s  %s", name, plain(e.Name), e.Kind, size, pkg, plain(e.Package), e.State, plain(strings.Join(note, "; ")))
		fmt.Fprintln(c.stdout, strings.TrimRight(line, " "))
	}
	return exitOK
}

// fullPaths makes each path a full one: ~ is the home, and a path that is not full is from the
// current folder.
func (c *cli) fullPaths(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = c.app.Paths.Expand(p)
		if !filepath.IsAbs(p) {
			abs, err := filepath.Abs(p)
			if err != nil {
				return nil, err
			}
			p = abs
		}
		out = append(out, p)
	}
	return out, nil
}

// lookupErr adds the flag that picks the package, when more than one package has a path.
func lookupErr(err error, flag string) error {
	if errors.Is(err, app.ErrSeveral) {
		return fmt.Errorf("%w; name one with %s <package>", err, flag)
	}
	return err
}

// files of a lookup, as the rels that a move or a take-out takes.
func rels(files []link.File) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Rel)
	}
	return out
}
