package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"andre/internal/link"
)

// checkLinksTo refuses to take files away from where they are while another file of the repo is a
// link to one of them: it would lead to nothing, and so would the link to it in a home. files are
// Rels of the package, nil for all of it. With move, the files keep their text at a new place;
// without it they go away.
func (s *Snapshot) checkLinksTo(pkg string, files []string, move bool) error {
	dir := realFolder(filepath.Join(s.Repo.PackagesDir, pkg))
	inPackage := func(path string) bool { return path == dir || within(dir, path) }
	leaves := func(path string, end bool) bool {
		if files == nil {
			return inPackage(path)
		}
		return slices.ContainsFunc(files, func(rel string) bool {
			at := filepath.Join(dir, filepath.FromSlash(rel))
			return path == at || end && within(path, at) // a link to a folder shows the files in it
		})
	}
	for _, p := range s.Packages {
		for _, f := range p.Files {
			if _, err := os.Readlink(f.Source); err != nil {
				continue
			}
			goes := p.Name == pkg && (files == nil || slices.Contains(files, f.Rel))
			if goes && !move {
				continue
			}
			if _, err := os.Stat(f.Source); err != nil {
				continue // it leads to nothing already
			}
			way := wayOf(f.Source)
			// A link that goes along still works, unless its way leaves the package and comes back.
			out := !goes
			for i, at := range way[1:] {
				if !inPackage(at) {
					out = true
				}
				if out && leaves(at, i == len(way)-2) {
					return fmt.Errorf("the file %s of the package %s is a link to %s, and would lead to nothing: change that link or take it out first",
						f.Rel, p.Name, strings.TrimPrefix(at, realFolder(s.Repo.PackagesDir)+"/"))
				}
			}
		}
	}
	return nil
}

// checkOwnLinks refuses to take files away from where they are while the home reaches one by a link
// of the user's own: andre does not change that link, so it would lead to nothing.
func (a App) checkOwnLinks(s *Snapshot, files []link.File) error {
	home, root := realFolder(a.Paths.Home), realFolder(s.Repo.PackagesDir)
	for _, f := range files {
		if !f.Foreign {
			continue
		}
		at := f.Target
		if f.At != "" {
			at = f.At
		}
		dest, err := os.Readlink(at)
		if err != nil {
			return fmt.Errorf("%s: %w", at, link.ErrChanged)
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(at), dest)
		}
		// Once this link is gone, nothing here shows the ones behind it.
		var behind []string
		for _, on := range wayOf(at)[1:] {
			if _, err := os.Readlink(on); err == nil && within(home, on) && !within(root, on) && within(root, realFolder(on)) {
				behind = append(behind, a.Paths.Short(a.Paths.Home+strings.TrimPrefix(on, home)))
			}
		}
		next := "remove it first"
		if len(behind) > 0 {
			next += fmt.Sprintf(", and look at %s, which leads into the package too", list(unique(behind)))
		}
		return fmt.Errorf("%s is your own link to %s, and would lead to nothing: %s", at, dest, next)
	}
	return nil
}

// wayOf lists every path on the way from path to what it leads to, itself first: each folder that
// is passed, and each link. All of them are real paths, so links on the way are seen too.
func wayOf(path string) []string {
	at := realFolder(filepath.Dir(path))
	todo := []string{filepath.Base(path)}
	var way []string
	for links := 0; len(todo) > 0; {
		name := todo[0]
		todo = todo[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			at = filepath.Dir(at)
			way = append(way, at)
			continue
		}
		at = filepath.Join(at, name)
		way = append(way, at)
		dest, err := os.Readlink(at)
		if err != nil {
			continue
		}
		if links++; links > 255 { // a circle; the kernel gives up much sooner
			break
		}
		at = filepath.Dir(at)
		if filepath.IsAbs(dest) {
			at = "/"
		}
		todo = append(strings.Split(dest, "/"), todo...)
	}
	return way
}
