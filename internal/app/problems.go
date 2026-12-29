package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"andre/internal/link"
	"andre/internal/repo"
)

// The kinds of Problem, worst first. Snapshot.Problems is in this order.
const (
	KindProfile  = "profile"  // the active profile does not resolve
	KindStopped  = "stopped"  // a rename of a package, or a move of files, was stopped halfway
	KindImport   = "import"   // the review of an import never ended, and its copies are in the package
	KindClash    = "clash"    // two wanted packages have the same file
	KindGone     = "gone"     // a wanted package is not in the repo
	KindConflict = "conflict" // something else is in the way of a file
	KindChanged  = "changed"  // a program replaced the link with its own file: andre keep takes it into the repo
	KindMissing  = "missing"  // files without a link
	KindSame     = "same"     // real files with the package's content
	KindFolded   = "folded"   // a folder is one link into the repo
	KindLeftover = "leftover" // a package that is linked but not wanted
	KindStale    = "stale"    // a link into the repo that leads to nothing
	KindName     = "name"     // a folder of the repo that cannot be a package
)

var kinds = []string{KindProfile, KindStopped, KindImport, KindClash, KindGone, KindConflict, KindChanged, KindMissing, KindSame,
	KindFolded, KindLeftover, KindStale, KindName}

// Problem is one thing that needs the user.
type Problem struct {
	Kind    string
	Package string // "" when it is not about one package
	Path    string // absolute, "" when it is about more than one path or none
	Text    string // for people, without the package and the path
}

// findProblems fills Problems and InSync.
func (s *Snapshot) findProblems() {
	add := func(kind, pkg, path, text string) {
		s.Problems = append(s.Problems, Problem{Kind: kind, Package: pkg, Path: path, Text: text})
	}
	if s.profileErr != nil {
		add(KindProfile, "", "", s.brokenProfile(s.profileErr).Error())
	}
	for _, x := range s.stops {
		add(KindStopped, x.from, "", x.text())
	}
	for _, pkg := range slices.Sorted(maps.Keys(s.waiting)) {
		add(KindImport, pkg, "", waitingText(s.waiting[pkg]))
	}
	clashing := map[[2]string]bool{}
	for _, c := range s.clashes(names(s.wanted)) {
		clashing[[2]string{c.a, c.b}], clashing[[2]string{c.b, c.a}] = true, true
		if c.stopped == "" {
			add(KindClash, c.b, "", c.text(originIn(s.wanted)))
		}
	}

	// What andre already has at a path of the home: stow replaces it without asking.
	ours, stale := map[string]string{}, map[string]bool{}
	for _, f := range s.scan.Files {
		switch f.State {
		case link.Linked:
			ours[f.Target] = f.Package
		case link.Folded:
			ours[f.At] = f.Package
		}
	}
	for _, l := range s.Stale {
		stale[l.Path] = true
		add(KindStale, "", l.Path, "a link to a file that is gone from the repo")
	}

	for _, e := range s.wanted {
		p := s.pkg(e.Package)
		if p == nil {
			text := "listed in profile " + e.From + ", but not in the repo"
			if e.From == Extra {
				text = "an extra here, but not in the repo"
			}
			add(KindGone, e.Package, "", text)
			continue
		}
		var missing, same []string
		seen := map[string]bool{} // many files can have one folder in the way
		for _, f := range p.Files {
			switch f.State {
			case link.Missing:
				missing = append(missing, f.Target)
			case link.Same:
				same = append(same, f.Target)
			case link.Folded:
				if !seen[f.At] {
					add(KindFolded, p.Name, f.At, "a linked folder: stow makes it a real one with a link per file")
				}
				seen[f.At] = true
			case link.Conflict:
				switch owner := ours[f.At]; {
				case clashing[[2]string{owner, p.Name}]:
					// the clash says it
				case f.Ours || owner != "" || stale[f.At]:
					missing = append(missing, f.Target)
				case !seen[f.At] && s.changed[filed{p.Name, f.Target}]:
					add(KindChanged, p.Name, f.At, changedText)
				case !seen[f.At]:
					add(KindConflict, p.Name, f.At, f.Why+" is in the way")
				}
				seen[f.At] = true
			}
		}
		if path, text := several(missing, "not linked"); text != "" {
			add(KindMissing, p.Name, path, text)
		}
		if path, text := several(same, "the same content, but not a link"); text != "" {
			add(KindSame, p.Name, path, text)
		}
	}
	// Without the profile nobody knows what is left over.
	if s.profileErr == nil {
		for _, p := range s.Packages {
			if p.Here == "" && p.Linked > 0 {
				remove := "andre stow"
				if s.Config.Profile == "" {
					remove = "andre unstow " + p.Name // without a profile, stow drops nothing
				}
				add(KindLeftover, p.Name, "", fmt.Sprintf(
					"linked here, but not in the profile or the extras: andre stow %s keeps it, %s removes its links", p.Name, remove))
			}
		}
	}
	// A folder with a bad name is not wanted by anyone, so it does not count for InSync.
	s.InSync = len(s.Problems) == 0
	for _, name := range s.Repo.BadNames {
		add(KindName, "", "", fmt.Sprintf("the folder %q cannot be a package: rename it", name))
	}
	slices.SortStableFunc(s.Problems, func(a, b Problem) int {
		return slices.Index(kinds, a.Kind) - slices.Index(kinds, b.Kind)
	})
}

// changedText is the text of KindChanged: what happened, and the command that takes it in.
const changedText = "a program replaced the link with its own file: andre keep takes it into the repo"

// brokenProfile adds the next step to the error of a profile that does not resolve.
func (s *Snapshot) brokenProfile(err error) error {
	if errors.Is(err, repo.ErrNoProfile) {
		return fmt.Errorf("%w: %s", err, s.chooseProfile())
	}
	return fmt.Errorf("%w: fix it in %s", err, repo.File)
}

// chooseProfile is the next step on a machine that needs a profile.
func (s *Snapshot) chooseProfile() string {
	if len(s.Repo.Profiles) == 0 {
		return "the repo has no profiles, so add one to " + repo.File + ", or link packages by name with andre stow <package>"
	}
	return fmt.Sprintf("choose a profile with andre use <profile> (the repo has: %s)", list(s.profileNames()))
}

// several makes one problem of many files: with the path when there is only one.
func several(paths []string, text string) (path, line string) {
	switch len(paths) {
	case 0:
		return "", ""
	case 1:
		return paths[0], text
	}
	return "", fmt.Sprintf("%d files: %s", len(paths), text)
}

// sharesPlaceWithWanted reports whether p has a file where a package that is wanted here has one,
// or needs a folder.
func (s *Snapshot) sharesPlaceWithWanted(p Package) bool {
	for _, w := range s.Packages {
		if w.Here == "" || w.Name == p.Name {
			continue
		}
		for _, f := range w.Files {
			for _, g := range p.Files {
				if f.Rel == g.Rel || strings.HasPrefix(f.Rel, g.Rel+"/") || strings.HasPrefix(g.Rel, f.Rel+"/") {
					return true
				}
			}
		}
	}
	return false
}

// StowHelps says whether a change gave this machine something that a stow mends: a problem that is in
// after and was not in before, of a kind that a stow acts on.
func StowHelps(before, after *Snapshot) bool {
	return slices.ContainsFunc(after.Problems, func(p Problem) bool {
		return slices.Contains([]string{KindMissing, KindSame, KindFolded, KindLeftover, KindStale, KindConflict}, p.Kind) && !slices.Contains(before.Problems, p)
	})
}
