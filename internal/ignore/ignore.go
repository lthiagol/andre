// Package ignore says which files of a package are never linked. It follows GNU Stow 2.4
// (Stow.pm: get_ignore_regexps, compile_ignore_regexps, ignore) and adds the repo's own
// glob patterns on top. Patterns are Go regexps, not Perl: "." matches a rune, not a byte,
// so accented names can differ from stow. Also different: a{,3} is literal, and \Q...\E quotes.
package ignore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// LocalFile is a package's own ignore list. When present it replaces the global and
// built-in lists.
const LocalFile = ".stow-local-ignore"

// GlobalFile is the ignore list in the home folder, used by packages without a LocalFile.
const GlobalFile = ".stow-global-ignore"

// defaultText is GNU Stow 2.4.1's built-in list: the __DATA__ block of Stow.pm, verbatim.
const defaultText = `# Comments and blank lines are allowed.

RCS
.+,v

CVS
\.\#.+       # CVS conflict files / emacs lock files
\.cvsignore

\.svn
_darcs
\.hg

\.git
\.gitignore
\.gitmodules

.+~          # emacs backup files
\#.*\#       # emacs autosave files

^/README.*
^/LICENSE.*
^/COPYING
`

type source int

const (
	sourceLocal source = iota
	sourceGlobal
	sourceBuiltin
)

// Rules says which files of one package are never linked.
type Rules struct {
	source  source
	path    *regexp.Regexp // stow patterns with a "/", matched against "/" + rel
	segment *regexp.Regexp // stow patterns without one, matched against the basename
	extra   []string       // the repo's glob patterns, on top of any stow list
}

// Load reads the rules of the package at dir: its own LocalFile, else GlobalFile in home,
// else stow's built-in list. The first list found is used whole; nothing is merged. extra
// are the repo's own glob patterns and always apply.
func Load(dir, home string, extra []string) (*Rules, error) {
	r, err := loadStow(dir, home)
	if err != nil {
		return nil, err
	}
	for _, g := range extra {
		if err := checkExtra(g); err != nil {
			return nil, err
		}
		// "secrets/" is how people write a folder; no path here ends in a slash.
		r.extra = append(r.extra, strings.TrimRight(g, "/"))
	}
	return r, nil
}

// checkExtra refuses a repo pattern that could never match a path in the package, so the
// mistake shows at Open instead of as a file that stays linked.
func checkExtra(g string) error {
	switch {
	case g == "":
		return fmt.Errorf("extra ignore pattern %q is empty: remove it", g)
	case strings.HasPrefix(g, "!"):
		return fmt.Errorf("extra ignore pattern %q: ! (negation) is not supported", g)
	case strings.HasPrefix(g, "/"), strings.HasPrefix(g, "./"), strings.HasPrefix(g, "../"):
		return fmt.Errorf("extra ignore pattern %q: paths start inside the package, so drop the leading / or ./ or ../", g)
	case slices.Contains(strings.Split(g, "/"), "**"):
		return fmt.Errorf("extra ignore pattern %q: ** is not supported, use * for one folder level", g)
	case strings.TrimRight(g, "/") == "~" || strings.HasPrefix(g, "~/"):
		return fmt.Errorf("extra ignore pattern %q: ~ is not expanded here, so write the path inside the package", g)
	}
	// A part that is ".", ".." or empty never matches: a path in the package has none of them.
	if slices.ContainsFunc(strings.Split(strings.TrimRight(g, "/"), "/"), func(part string) bool {
		return part == "." || part == ".." || part == ""
	}) {
		return fmt.Errorf("extra ignore pattern %q: write the path with single / between names and no . or .. parts", g)
	}
	if _, err := path.Match(strings.TrimRight(g, "/"), ""); err != nil {
		return fmt.Errorf("extra ignore pattern %q: %w", g, err)
	}
	return nil
}

func loadStow(dir, home string) (*Rules, error) {
	local := filepath.Join(dir, LocalFile)
	text, found, err := readList(local)
	if err != nil {
		return nil, err
	}
	if found {
		return fromText(text, sourceLocal, local)
	}
	// An empty home means no global list; never read one from the working folder.
	if home != "" {
		global := filepath.Join(home, GlobalFile)
		text, found, err := readList(global)
		if err != nil {
			return nil, err
		}
		if found {
			return fromText(text, sourceGlobal, global)
		}
	}
	return fromText(defaultText, sourceBuiltin, "the built-in ignore list")
}

// readList returns the text of an ignore file. A missing file is not an error; any other
// failure, such as a folder or an unreadable file, is, so it is never taken for "no rules".
func readList(file string) (string, bool, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		// A dangling symlink exists but cannot be read: that is an error, not "no file".
		if _, lerr := os.Lstat(file); lerr == nil {
			return "", false, fmt.Errorf("read ignore list %s: a symlink to a missing file: point it at a list or remove it", file)
		}
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read ignore list %s: %w", file, err)
	}
	return string(b), true, nil
}

// fromText compiles the stow patterns in text. origin names the list in error messages.
func fromText(text string, src source, origin string) (*Rules, error) {
	var withSlash, withoutSlash []string
	for _, e := range parsePatterns(text) {
		if _, err := regexp.Compile("(?:" + e.text + ")"); err != nil {
			return nil, fmt.Errorf("invalid pattern %q on line %d of %s: %w", e.text, e.line, origin, err)
		}
		if strings.Contains(e.text, "/") {
			withSlash = append(withSlash, e.text)
		} else {
			withoutSlash = append(withoutSlash, e.text)
		}
	}
	if src != sourceBuiltin {
		// Stow never links its own local list, so every list it reads ignores it.
		withSlash = append(withSlash, "^/"+regexp.QuoteMeta(LocalFile)+"$")
	}
	// Perl's $ also matches before a final newline, so a name ending in one still matches.
	pathRe, err := compile(withSlash, func(alt string) string { return "(^|/)(" + alt + `)(/|\n?$)` })
	if err != nil {
		return nil, fmt.Errorf("ignore list %s: %w", origin, err)
	}
	segmentRe, err := compile(withoutSlash, func(alt string) string { return "^(" + alt + `)\n?$` })
	if err != nil {
		return nil, fmt.Errorf("ignore list %s: %w", origin, err)
	}
	return &Rules{source: src, path: pathRe, segment: segmentRe}, nil
}

// Excluded reports whether rel (slash-separated, relative to the package) or any folder
// above it is ignored, so the walk never enters an ignored folder.
func (r *Rules) Excluded(rel string) bool {
	var parts []string
	for _, p := range strings.Split(rel, "/") {
		if p != "" && p != "." && p != ".." {
			parts = append(parts, p)
		}
	}
	for n := 1; n <= len(parts); n++ {
		if r.ignored(strings.Join(parts[:n], "/")) {
			return true
		}
	}
	return false
}

// ignored reports whether rel itself is ignored. It does not look at ancestors.
func (r *Rules) ignored(rel string) bool {
	base := rel[strings.LastIndexByte(rel, '/')+1:]
	if r.path != nil && r.path.MatchString("/"+rel) {
		return true
	}
	if r.segment != nil && r.segment.MatchString(base) {
		return true
	}
	for _, g := range r.extra {
		target := rel
		if !strings.Contains(g, "/") {
			target = base
		}
		// Load has already checked every glob, so the error is nil here.
		if ok, _ := path.Match(g, target); ok {
			return true
		}
	}
	return false
}

type entry struct {
	line int
	text string
}

// asciiSpace is what Perl's \s matches, and so what stow trims. Go's unicode.IsSpace also
// takes no-break space, which stow keeps as part of the pattern.
const asciiSpace = " \t\n\r\f\v"

// parsePatterns returns the pattern lines with their 1-based line numbers, read the way
// GNU Stow's get_ignore_regexps_from_fh reads them.
func parsePatterns(text string) []entry {
	var out []entry
	for i, raw := range strings.Split(text, "\n") {
		line := strings.Trim(raw, asciiSpace)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, entry{line: i + 1, text: strings.ReplaceAll(stripComment(line), `\#`, "#")})
	}
	return out
}

// stripComment drops a trailing " #comment": whitespace, "#", then at least one more
// character. A "#" with nothing after it is kept, as GNU Stow keeps it.
func stripComment(line string) string {
	for at := range len(line) {
		if line[at] != '#' {
			continue
		}
		head := line[:at]
		kept := strings.TrimRight(head, asciiSpace)
		if len(kept) < len(head) && at+1 < len(line) {
			return kept
		}
	}
	return line
}

// compile joins the patterns into one regex. Each pattern is wrapped on its own, so a
// pattern cannot change how the others parse. Nil when there are no patterns.
func compile(patterns []string, wrap func(alt string) string) (*regexp.Regexp, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	wrapped := make([]string, len(patterns))
	for i, p := range patterns {
		wrapped[i] = "(?:" + p + ")"
	}
	return regexp.Compile(wrap(strings.Join(wrapped, "|")))
}
