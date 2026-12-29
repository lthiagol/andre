package ignore

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// write puts text in a new folder as the named file and returns the folder.
func write(t *testing.T, name, text string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func fromTestText(t *testing.T, text string) *Rules {
	t.Helper()
	r, err := fromText(text, sourceLocal, "test")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParsePatterns(t *testing.T) {
	got := parsePatterns("# header\n\n  .DS_Store  \nfoo # trailing\n\\#literal\nbar #\nx#y\n")
	want := []entry{
		{3, ".DS_Store"},
		{4, "foo"},
		{5, "#literal"},
		// `bar #` keeps its `#`: nothing follows it, so it is not a comment (GNU Stow).
		{6, "bar #"},
		// `#` with no space before it is part of the pattern.
		{7, "x#y"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestBuiltinListMatchesGnuDefaults(t *testing.T) {
	r, err := Load(t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.source != sourceBuiltin {
		t.Fatalf("source = %v, want builtin", r.source)
	}
	for _, rel := range []string{
		"README.md", "LICENSE", "COPYING", "notes.txt~", "#draft#", "foo,v",
		"CVS", "sub/.git", "sub/.gitignore", "sub/.cvsignore", ".hg",
	} {
		if !r.Excluded(rel) {
			t.Errorf("%s should be ignored", rel)
		}
	}
	// Top-level-only anchors: a nested README is linked.
	for _, rel := range []string{"docs/README.md", ".bashrc"} {
		if r.Excluded(rel) {
			t.Errorf("%s should be linked", rel)
		}
	}
}

func TestGnuManualExampleMatchesAsDocumented(t *testing.T) {
	// Stow manual, "Types And Syntax Of Ignore Lists": file bazqux in foo/bar.
	const file = "foo/bar/bazqux"
	cases := []struct {
		pattern string
		want    bool
	}{
		{"bazqux", true},
		{"baz.*", true},
		{".*qux", true},
		{"bar/.*x", true},
		{"^/foo/.*qux", true},
		{"bar", false},
		{"baz", false},
		{"qux", false},
		{"o/bar/b", false},
	}
	for _, c := range cases {
		if got := fromTestText(t, c.pattern).ignored(file); got != c.want {
			t.Errorf("pattern %q: ignored(%s) = %v, want %v", c.pattern, file, got, c.want)
		}
	}
}

func TestDirectoryPatternExcludesEverythingBelowIt(t *testing.T) {
	r := fromTestText(t, "bar\n")
	if !r.Excluded("foo/bar/bazqux") {
		t.Error("a folder named bar should exclude what is under it")
	}
	if r.ignored("foo/bar/bazqux") {
		t.Error("the file itself is not named bar")
	}
}

func TestSlashPatternMatchesAnySubpathUnlessCaretAnchored(t *testing.T) {
	cases := []struct {
		pattern, rel string
		want         bool
	}{
		{"^/foo/.*", "foo/x", true},
		{"^/foo/.*", "sub/foo/x", false},
		{"sub/foo", "sub/foo", true},
		{"sub/foo", "other/sub/foo/x", true},
	}
	for _, c := range cases {
		if got := fromTestText(t, c.pattern).ignored(c.rel); got != c.want {
			t.Errorf("pattern %q: ignored(%s) = %v, want %v", c.pattern, c.rel, got, c.want)
		}
	}
}

func TestLocalListReplacesBuiltinDefaults(t *testing.T) {
	dir := write(t, LocalFile, "secret\n")
	r, err := Load(dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.source != sourceLocal {
		t.Fatalf("source = %v, want local", r.source)
	}
	if !r.Excluded("secret") {
		t.Error("secret should be ignored")
	}
	if r.Excluded("README.md") || r.Excluded(".git") {
		t.Error("builtin defaults must not apply")
	}
	if !r.Excluded(LocalFile) {
		t.Errorf("%s at the package root should be ignored", LocalFile)
	}
}

func TestNestedLocalIgnoreFileIsLinkedLikeGnu(t *testing.T) {
	r := fromTestText(t, "foo\n")
	if r.Excluded("sub/" + LocalFile) {
		t.Errorf("a nested %s should be linked", LocalFile)
	}
}

func TestGlobalListUsedWhenPackageHasNone(t *testing.T) {
	home := write(t, GlobalFile, "# global\nhidden\n")
	pkg := t.TempDir()
	r, err := Load(pkg, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.source != sourceGlobal {
		t.Fatalf("source = %v, want global", r.source)
	}
	if !r.Excluded("hidden") {
		t.Error("hidden should be ignored")
	}
	if r.Excluded("README.md") {
		t.Error("the global list replaces the builtin defaults")
	}
}

func TestLocalListWinsOverGlobal(t *testing.T) {
	home := write(t, GlobalFile, "hidden\n")
	pkg := write(t, LocalFile, "other\n")
	r, err := Load(pkg, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.source != sourceLocal {
		t.Fatalf("source = %v, want local", r.source)
	}
	if r.Excluded("hidden") {
		t.Error("the global list must not be merged into the local one")
	}
}

func TestInvalidPatternNamesLineAndPattern(t *testing.T) {
	_, err := fromText("ok\nfoo(\n", sourceLocal, "x")
	if err == nil {
		t.Fatal("want an error for foo(")
	}
	for _, want := range []string{"line 2", "foo(", "of x"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestLookAroundAndBackreferencesAreRejected(t *testing.T) {
	for _, p := range []string{"foo(?=bar)", `(a)\1`} {
		if _, err := fromText(p+"\n", sourceLocal, "x"); err == nil {
			t.Errorf("pattern %q should be rejected", p)
		}
	}
}

func TestEmptyLocalListHasNoStowRulesButItsOwn(t *testing.T) {
	dir := write(t, LocalFile, "")
	r, err := Load(dir, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Excluded("README.md") || r.Excluded(".git") || r.Excluded("secret") {
		t.Error("an empty local list ignores nothing but itself")
	}
	if !r.Excluded(LocalFile) {
		t.Errorf("%s at the package root should be ignored", LocalFile)
	}
	if r.Excluded("sub/" + LocalFile) {
		t.Errorf("a nested %s should be linked", LocalFile)
	}
}

func TestLocalListIsAnErrorWhenItCannotBeRead(t *testing.T) {
	dir := t.TempDir()
	local := filepath.Join(dir, LocalFile)
	if err := os.Mkdir(local, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir, "", nil)
	if err == nil || !strings.Contains(err.Error(), local) {
		t.Fatalf("err = %v, want an error naming %s", err, local)
	}
}

func TestExtraWithoutSlashMatchesBasename(t *testing.T) {
	r, err := Load(t.TempDir(), "", []string{"*.log"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Excluded("a.log") || !r.Excluded("sub/deep/a.log") {
		t.Error("*.log should match a file at any depth")
	}
	if r.Excluded("a.txt") {
		t.Error("a.txt should be linked")
	}
}

func TestExtraWithSlashMatchesWholePath(t *testing.T) {
	r, err := Load(t.TempDir(), "", []string{"sub/*.log"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Excluded("sub/a.log") {
		t.Error("sub/a.log should be ignored")
	}
	if r.Excluded("other/sub/a.log") {
		t.Error("a slash pattern is not matched below another folder")
	}
	if r.Excluded("sub/deep/a.log") {
		t.Error("* does not cross a folder boundary")
	}
}

func TestExtraExcludesEverythingBelowAMatchingFolder(t *testing.T) {
	r, err := Load(t.TempDir(), "", []string{"cache", "build/out"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Excluded("cache/x/y") {
		t.Error("cache/x/y should be ignored under the cache folder")
	}
	if !r.Excluded("build/out/x") {
		t.Error("build/out/x should be ignored under build/out")
	}
	if r.Excluded("build/x") {
		t.Error("build/x is not build/out")
	}
}

func TestExtraAppliesWhicheverListIsUsed(t *testing.T) {
	dir := write(t, LocalFile, "secret\n")
	r, err := Load(dir, "", []string{"*.bak"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Excluded("notes.bak") {
		t.Error("the extra pattern should apply with a local list")
	}
}

func TestBadExtraGlobIsAnErrorNamingIt(t *testing.T) {
	_, err := Load(t.TempDir(), "", []string{"ok", "["})
	if err == nil || !strings.Contains(err.Error(), `"["`) {
		t.Fatalf("err = %v, want an error naming the pattern [", err)
	}
}

func TestExtraWithTrailingSlashMatchesTheFolder(t *testing.T) {
	r, err := Load(t.TempDir(), "", []string{"secrets/", ".config/app/cache/"})
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]bool{
		"secrets/key":             true,
		".config/secrets/key":     true,
		".config/app/cache/blob":  true,
		".config/app/config.toml": false,
	} {
		if got := r.Excluded(rel); got != want {
			t.Errorf("Excluded(%q) = %v, want %v", rel, got, want)
		}
	}
}

func TestExtraPatternsThatCannotMatchAreRefused(t *testing.T) {
	cases := []struct {
		pattern string
		want    string // part of the error, saying why
	}{
		{"", "is empty"},
		{"/secrets", "drop the leading"},
		{"./secrets", "drop the leading"},
		{"../secrets", "drop the leading"},
		{"!top.log", "negation"},
		{"**/x", "** is not supported"},
		{"a/**/b", "** is not supported"},
		{"~", "~ is not expanded"},
		{"~/", "~ is not expanded"},
		{"~/secrets", "~ is not expanded"},
		{".", "no . or .. parts"},
		{"a/./logs", "no . or .. parts"},
		{"a//logs", "no . or .. parts"},
		{"a/../logs", "no . or .. parts"},
		// The trailing slash is stripped before the glob is checked, so the check must come after.
		{`x\/`, "syntax error"},
	}
	for _, c := range cases {
		_, err := Load(t.TempDir(), "", []string{c.pattern})
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), fmt.Sprintf("%q", c.pattern)) {
			t.Errorf("pattern %q: err = %v, want it to name the pattern and contain %q", c.pattern, err, c.want)
		}
	}
}

func TestExtraPatternsThatMatchAreAccepted(t *testing.T) {
	// A name that starts with ~ or has dots inside is a plain name, not a path part to refuse.
	if _, err := Load(t.TempDir(), "", []string{"~backup", "a..b/c", ".config/app/"}); err != nil {
		t.Fatalf("Load: %v, want the patterns accepted", err)
	}
}

func TestDanglingIgnoreListIsAnError(t *testing.T) {
	link := func(t *testing.T, dir, name string) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.Symlink(filepath.Join(dir, "nowhere"), file); err != nil {
			t.Fatal(err)
		}
		return file
	}
	t.Run("local", func(t *testing.T) {
		pkg := t.TempDir()
		file := link(t, pkg, LocalFile)
		_, err := Load(pkg, "", nil)
		if err == nil || !strings.Contains(err.Error(), file) {
			t.Fatalf("err = %v, want an error naming %s", err, file)
		}
	})
	t.Run("global", func(t *testing.T) {
		home := t.TempDir()
		file := link(t, home, GlobalFile)
		_, err := Load(t.TempDir(), home, nil)
		if err == nil || !strings.Contains(err.Error(), file) {
			t.Fatalf("err = %v, want an error naming %s", err, file)
		}
	})
}

func TestEmptyHomeReadsNoGlobalList(t *testing.T) {
	// The working folder holds a global list; an empty home must not read it.
	t.Chdir(write(t, GlobalFile, "hidden\n"))
	r, err := Load(t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.source != sourceBuiltin {
		t.Fatalf("source = %v, want builtin", r.source)
	}
	if r.Excluded("hidden") {
		t.Error("a .stow-global-ignore in the working folder must not apply")
	}
}

func TestNewlineAndTrailingSpaceMatchLikeStow(t *testing.T) {
	r, err := Load(t.TempDir(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Perl's $ matches before a final newline, so these names are ignored too.
	for _, rel := range []string{"README\n", "x~\n"} {
		if !r.Excluded(rel) {
			t.Errorf("%q should be ignored", rel)
		}
	}
	// Only ASCII space is trimmed: a no-break space stays part of the pattern.
	nbsp := fromTestText(t, "foo\u00a0\n")
	if nbsp.Excluded("foo") || !nbsp.Excluded("foo\u00a0") {
		t.Error("a pattern ending in a no-break space must keep it")
	}
	if !fromTestText(t, " foo \t\n").Excluded("foo") {
		t.Error("ASCII spaces and tabs around a pattern must be trimmed")
	}
}

func TestPerlOnlySyntaxFollowsGoNotStow(t *testing.T) {
	// The package comment names both as differences from stow.
	if !fromTestText(t, `\Qaaa\E`).Excluded("aaa") {
		t.Error(`\Q...\E should quote the pattern`)
	}
	r := fromTestText(t, "a{,3}\n")
	if !r.Excluded("a{,3}") || r.Excluded("aaa") {
		t.Error("a{,3} is literal in Go, not a quantifier as in stow")
	}
}
