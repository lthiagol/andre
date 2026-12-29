package app

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"andre/internal/link"
)

// ErrSeveral is a path that more than one package has, when no package was named.
var ErrSeveral = errors.New("in more than one package")

// Lookup finds the package files that the paths name, and the package they are in. A path is a file
// of the home, the file in the repo, or a file under a linked folder; a folder is every file of the
// packages under it. pkg, when it is not "", is the only package to look in. Each path is refused by
// name when no package has it, and all of them must be in one package.
func (a App) Lookup(s *Snapshot, paths []string, pkg string) (_ string, _ []link.File, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return "", nil, err
	}
	if pkg != "" && s.pkg(pkg) == nil {
		return "", nil, s.noPackage(pkg)
	}
	var name string
	var owners []string
	var files []link.File
	for _, path := range paths {
		path = a.Paths.Expand(path)
		if !filepath.IsAbs(path) {
			return "", nil, fmt.Errorf("%s is not a full path: start it with / or ~/", path)
		}
		path = filepath.Clean(path)
		here := s.named(path, pkg)
		if len(here) == 0 { // a real path, as readlink -f gives it, when the home or the repo is behind a link
			here = s.named(a.unresolved(s, realPath(path)), pkg)
		}
		if len(here) == 0 {
			if pkg != "" {
				return "", nil, fmt.Errorf("%s is not in %s", a.Paths.Short(path), pkg)
			}
			return "", nil, fmt.Errorf("%s is in no package", a.Paths.Short(path))
		}
		var have []string
		for _, f := range here {
			if !slices.Contains(have, f.Package) {
				have = append(have, f.Package)
			}
		}
		if len(have) > 1 {
			return "", nil, fmt.Errorf("%s is %w: %s", a.Paths.Short(path), ErrSeveral, list(have))
		}
		if !slices.Contains(owners, have[0]) {
			owners = append(owners, have[0])
		}
		name = have[0]
		for _, f := range here {
			if !slices.ContainsFunc(files, func(x link.File) bool { return x.Package == name && x.Rel == f.Rel }) {
				files = append(files, f)
			}
		}
	}
	if len(owners) > 1 {
		return "", nil, fmt.Errorf("the paths are in more than one package: %s: do one package at a time", list(owners))
	}
	return name, files, nil
}

// named are the files that path names, in one package or in all.
func (s *Snapshot) named(path, pkg string) []link.File {
	var out []link.File
	for _, p := range s.Packages {
		if pkg != "" && p.Name != pkg {
			continue
		}
		for _, f := range p.Files {
			if named(f, path) {
				out = append(out, f)
			}
		}
	}
	return out
}

// unresolved is a real path as andre writes it: through the packages folder and the home as they are
// configured.
func (a App) unresolved(s *Snapshot, path string) string {
	for _, dir := range []string{s.Repo.PackagesDir, a.Paths.Home} {
		real := realFolder(dir)
		if rel, err := filepath.Rel(real, path); err == nil && (path == real || within(real, path)) {
			return filepath.Join(dir, rel)
		}
	}
	return path
}

// named says whether path is the file, or a folder over it: by its place in the home, or in the repo.
func named(f link.File, path string) bool {
	for _, at := range []string{f.Target, f.Source} {
		if path == at || within(path, at) {
			return true
		}
	}
	return false
}
