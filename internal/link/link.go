// Package link reads, and never writes, what is in the home for each file of the packages:
// linked, folded into a linked folder, a real copy, missing, or something in the way. A
// package file belongs at the same path under the home, as in GNU Stow.
package link

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"andre/internal/ignore"
)

// State is what is at a file's place in the home.
type State int

const (
	Linked   State = iota // the link leads to the package's file
	Folded                // a parent folder in the home is one link to the package's folder
	Same                  // a real file with the same content
	Missing               // nothing is there
	Conflict              // something else is there
)

var stateNames = [...]string{"linked", "folded", "same", "missing", "conflict"}

func (s State) String() string {
	if s < 0 || int(s) >= len(stateNames) {
		return fmt.Sprintf("State(%d)", int(s))
	}
	return stateNames[s]
}

// Package is what to scan: a name and its folder.
type Package struct{ Name, Dir string }

// File is one file of a package and what is at its place in the home.
type File struct {
	Package string
	Rel     string // slash-separated, relative to the package and to the home
	Source  string // absolute, in the package
	Target  string // absolute, in the home
	State   State
	At      string // Folded: the linked folder in the home. Conflict: the path in the way (a parent or Target)
	Via     string // Linked, Folded: the other package that the link's text names, when its file leads here too
	Foreign bool   // Linked, Folded: the link's own text does not lead into the repo but to another link of the user: it is not andre's to remove
	Ours    bool   // Conflict: a link into the repo is in the way, so a plan replaces it without asking
	Why     string // Conflict and Foreign only, for people: "a different file", "a folder", "a link to <dest>", "a file where a folder is needed"

	original string // the file that will be copied to Source; "" when Source is there already
}

// content is the path to read for what Source holds, or will hold.
func (f File) content() string {
	if f.original != "" {
		return f.original
	}
	return f.Source
}

// Stale is a link in the home that leads into the repo but to nothing.
type Stale struct{ Path, Dest string }

type Result struct {
	Files []File  // by package in the order given, then by Rel
	Stale []Stale // by Path
	// Packages are the names scanned, also of packages without files. When it is nil, the
	// packages of Files count.
	Packages []string
}

// Files lists the files of a package that andre links: rel paths, sorted, without the ignored ones.
func Files(p Package, home string, extra []string) ([]string, error) {
	rules, err := ignore.Load(p.Dir, home, extra)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", p.Name, err)
	}
	var out []string
	err = filepath.WalkDir(p.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == p.Dir {
			return nil
		}
		rel, err := filepath.Rel(p.Dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rules.Excluded(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// What a run that was killed left behind is not the package's.
		if isTemp(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Sockets, pipes and devices cannot be linked, so they are not listed.
		if d.Type().IsRegular() || d.Type()&fs.ModeSymlink != 0 {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", p.Name, err)
	}
	slices.Sort(out)
	return out, nil
}

// Scan reads the state of every file of pkgs. root is the folder that holds all packages.
func Scan(home, root string, pkgs []Package, extra []string) (Result, error) {
	return ScanWith(home, root, pkgs, extra, nil)
}

// ScanWith is Scan that also looks for stale links in dirs, folders of the home. Remembered
// gives the ones that andre made links in.
func ScanWith(home, root string, pkgs []Package, extra, dirs []string) (Result, error) {
	return scan(home, root, pkgs, extra, dirs, nil, nil)
}

// ScanOnly is Scan for the files of one package that only wants. The others are not read, and
// Stale stays empty.
func ScanOnly(home, root string, p Package, extra []string, only func(rel string) bool) (Result, error) {
	return scan(home, root, []Package{p}, extra, nil, only, nil)
}

// ScanCopies is ScanOnly as it will be once some files were copied into the package, which may not be
// there yet: copies has the original of each, by rel. A plan from it says what will change, and
// cannot be applied before the copies are made.
func ScanCopies(home, root string, p Package, extra []string, only func(rel string) bool, copies map[string]string) (Result, error) {
	return scan(home, root, []Package{p}, extra, nil, only, copies)
}

func scan(home, root string, pkgs []Package, extra, dirs []string, only func(rel string) bool, copies map[string]string) (Result, error) {
	home, err := filepath.Abs(home)
	if err != nil {
		return Result{}, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return Result{}, err
	}
	there := pkgs
	if copies != nil { // the package can be new
		there = slices.DeleteFunc(slices.Clone(pkgs), func(p Package) bool { _, err := os.Lstat(p.Dir); return errors.Is(err, fs.ErrNotExist) })
	}
	if err := checkLayout(home, root, there); err != nil {
		return Result{}, err
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Result{}, fmt.Errorf("read %s: %w", root, err)
	}
	res := Result{Packages: []string{}}
	for _, p := range pkgs {
		dir, err := filepath.Abs(p.Dir)
		if err != nil {
			return Result{}, err
		}
		p.Dir = dir
		res.Packages = append(res.Packages, p.Name)
		var rels []string
		if slices.ContainsFunc(there, func(x Package) bool { return x.Name == p.Name }) {
			if rels, err = Files(p, home, extra); err != nil {
				return Result{}, err
			}
		}
		rels = slices.DeleteFunc(rels, func(rel string) bool { return copies[rel] != "" })
		rels = append(rels, slices.Collect(maps.Keys(copies))...)
		slices.Sort(rels)
		for _, rel := range rels {
			if only != nil && !only(rel) {
				continue
			}
			f := File{
				Package: p.Name,
				Rel:     rel,
				Source:  filepath.Join(dir, filepath.FromSlash(rel)),
				Target:  filepath.Join(home, filepath.FromSlash(rel)),

				original: copies[rel],
			}
			if err := classify(&f, dir, home, rootReal); err != nil {
				return Result{}, err
			}
			res.Files = append(res.Files, f)
		}
	}
	if only != nil {
		return res, nil
	}
	res.Stale, err = stale(home, rootReal, res.Files, dirs)
	if err != nil {
		return Result{}, err
	}
	return res, nil
}

// checkLayout refuses a home that is the packages folder, a package folder, or inside the
// packages folder: links would then be made in the repo itself. The packages folder inside
// the home is the normal case.
func checkLayout(home, root string, pkgs []Package) error {
	rootInfo, err := os.Stat(root)
	if err != nil {
		return fmt.Errorf("read %s: %w", root, err)
	}
	homeInfo, err := os.Stat(home)
	if err != nil {
		return fmt.Errorf("read %s: %w", home, err)
	}
	// The home may be a link, so its real folder and each folder above it are compared.
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return fmt.Errorf("read %s: %w", home, err)
	}
	if in, err := within(realHome, rootInfo); err != nil {
		return err
	} else if in {
		return fmt.Errorf("home %s is the packages folder %s or inside it: check the home path", home, root)
	}
	for _, p := range pkgs {
		fi, err := os.Stat(p.Dir)
		if err != nil {
			return fmt.Errorf("package %s: %w", p.Name, err)
		}
		if os.SameFile(fi, homeInfo) {
			return fmt.Errorf("home %s is the folder of package %s: check the home path", home, p.Name)
		}
	}
	return nil
}

// within reports whether path, with its links resolved, is the folder or inside it. What does
// not exist yet is judged by the folders above it.
func within(path string, folder fs.FileInfo) (bool, error) {
	for {
		fi, err := os.Stat(path)
		if err != nil && !missing(err) {
			return false, fmt.Errorf("read %s: %w", path, err)
		}
		if err == nil && os.SameFile(fi, folder) {
			return true, nil
		}
		up := filepath.Dir(path)
		if up == path {
			return false, nil
		}
		path = up
	}
}

// PackageState is the worst state of a package's files, by the order Linked < Folded < Same < Missing < Conflict. No files: Linked.
func PackageState(files []File) State {
	worst := Linked
	for _, f := range files {
		worst = max(worst, f.State)
	}
	return worst
}
