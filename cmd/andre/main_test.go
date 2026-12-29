package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"andre/e2e/world"
)

// getenvOf is the environment of workbench in w.
func getenvOf(w world.World) func(string) string {
	return func(key string) string {
		for _, kv := range w.Env(world.Workbench, "") {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				return v
			}
		}
		return ""
	}
}

// runIn runs andre on workbench of a world and returns the exit code and both outputs.
func runIn(t *testing.T, w world.World, stdin string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = run(args, strings.NewReader(stdin), &o, &e, getenvOf(w))
	return code, o.String(), e.String()
}

func newWorld(t *testing.T, scenario string) world.World {
	t.Helper()
	w, err := world.Build(filepath.Join(t.TempDir(), "world"), scenario)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWithoutAMachine(t *testing.T) {
	noEnv := func(string) string { return "" }
	for _, c := range []struct {
		args        []string
		code        int
		out, errOut string // the start of each
	}{
		{[]string{"--version"}, 0, "andre dev\n", ""},
		{[]string{"help"}, 0, help, ""},
		{[]string{"-h"}, 0, help, ""},
		{nil, 2, "", "andre: HOME must be"},
		{[]string{"nope"}, 2, "", "andre: unknown command \"nope\"\n\n" + help},
		{[]string{"status"}, 2, "", "andre: HOME must be"},
	} {
		var out, errOut bytes.Buffer
		code := run(c.args, strings.NewReader(""), &out, &errOut, noEnv)
		if code != c.code || !strings.HasPrefix(out.String(), c.out) || !strings.HasPrefix(errOut.String(), c.errOut) ||
			(c.out == "") != (out.Len() == 0) || (c.errOut == "") != (errOut.Len() == 0) {
			t.Errorf("%q: exit %d, out %q, err %q", c.args, code, out.String(), errOut.String())
		}
	}
}

func TestBadArguments(t *testing.T) {
	w := newWorld(t, "synced")
	for _, args := range [][]string{
		{"use"}, {"use", "a", "b"}, {"unstow"}, {"status", "x"}, {"init", "a", "b"},
		{}, {"stow", "--nope"}, {"use", "server", "--conflicts=all", "--yes"}, {"unstow", "--", "--yes"},
	} {
		if code, out, errOut := runIn(t, w, "", args...); code != 2 || out != "" || errOut == "" {
			t.Errorf("%q: exit %d, out %q, err %q; want 2 and only an error", args, code, out, errOut)
		}
	}
}

func TestQuestion(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	// Only stdin: the output stays without colour.
	isTerminal = func(f any) bool { _, ok := f.(*strings.Reader); return ok }
	for _, c := range []struct {
		answer string
		code   int
		linked bool
	}{
		{"y\n", 0, true}, {"YES\n", 0, true}, {"n\n", 1, false}, {"\n", 1, false}, {"", 1, false}, {"yep\n", 1, false},
	} {
		w := newWorld(t, "synced")
		code, out, _ := runIn(t, w, c.answer, "stow", "tmux")
		_, err := os.Lstat(filepath.Join(w.Home(world.Workbench), ".tmux.conf"))
		if code != c.code || (err == nil) != c.linked || !strings.Contains(out, "Apply? [y/N] ") {
			t.Errorf("answer %q: exit %d, link: %v\n%s", c.answer, code, err, out)
		}
	}
}

func TestIsTerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if isTerminal(null) || isTerminal(strings.NewReader("")) {
		t.Error("/dev/null or a reader counts as a terminal")
	}
}

func TestStatusColour(t *testing.T) {
	was := isTerminal
	t.Cleanup(func() { isTerminal = was })
	w := newWorld(t, "synced")
	if _, out, _ := runIn(t, w, "", "status"); strings.Contains(out, "\x1b") {
		t.Errorf("colour without a terminal: %q", out)
	}
	isTerminal = func(any) bool { return true }
	env := map[string]string{"HOME": w.Home(world.Workbench), "TERM": "xterm"}
	for _, noColor := range []string{"", "1"} {
		env["NO_COLOR"] = noColor
		var out, errOut bytes.Buffer
		run([]string{"status"}, strings.NewReader(""), &out, &errOut, func(k string) string { return env[k] })
		if strings.Contains(out.String(), "\x1b[32m✓\x1b[0m bash") != (noColor == "") {
			t.Errorf("NO_COLOR=%q: %q", noColor, out.String())
		}
	}
}

func TestPlain(t *testing.T) {
	if got := plain("a\x1b[2Jb\nc"); got != "a?[2Jb?c" {
		t.Errorf("got %q", got)
	}
}

func TestHelpFitsATerminal(t *testing.T) {
	for line := range strings.Lines(help) {
		if n := len(strings.TrimRight(line, "\n")); n > 80 {
			t.Errorf("%d columns: %s", n, line)
		}
	}
}
