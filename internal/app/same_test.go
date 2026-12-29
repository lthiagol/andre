package app

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestSame: two files are the same when their bytes are, also past a piece of the read.
func TestSame(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("abc", 40000) // more than one piece
	files := map[string]string{"a": "x\n", "b": "x\n", "c": "x", "d": "", "e": "", "f": "y\n",
		"big1": big, "big2": big, "big3": big[:len(big)-1] + "d", "big4": big + "z"}
	for name, text := range files {
		write(t, filepath.Join(dir, name), text)
	}
	a := App{}
	for _, c := range []struct{ x, y string }{
		{"a", "b"}, {"d", "e"}, {"big1", "big2"}, {"b", "a"},
		{"a", "c"}, {"d", "a"}, {"a", "f"}, {"big1", "big3"}, {"big1", "big4"}, {"big4", "big1"},
	} {
		want := strings.Compare(files[c.x], files[c.y]) == 0
		got, err := a.Same(filepath.Join(dir, c.x), filepath.Join(dir, c.y))
		if err != nil || got != want {
			t.Errorf("%s and %s: same %v, %v; want %v", c.x, c.y, got, err, want)
		}
	}
	if _, err := a.Same(filepath.Join(dir, "a"), filepath.Join(dir, "nowhere")); err == nil {
		t.Error("a file that is not there: no error")
	}
}
