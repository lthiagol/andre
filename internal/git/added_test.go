package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"andre/e2e/world"
)

// TestAdded: what a later commit removes is still pushed, and a merge brings only its own.
func TestAdded(t *testing.T) {
	w := mocked(t, "synced")
	g, dir := gitOn(w, world.Workbench), w.Repo(world.Workbench)
	commit := func(subject string) {
		gitIn(t, w, dir, "add", "-A")
		gitIn(t, w, dir, "commit", "-q", "-m", subject)
	}
	// The user's settings must not change what is listed.
	gitIn(t, w, dir, "config", "log.showRoot", "false")
	gitIn(t, w, dir, "config", "diff.renames", "copies")
	writeFile(t, filepath.Join(dir, "a b\n"), "one\n")
	writeFile(t, filepath.Join(dir, "empty"), "")
	if err := os.Symlink("empty", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	commit("first")
	gitIn(t, w, dir, "rm", "-q", "a b\n")
	commit("gone")
	gitIn(t, w, dir, "switch", "-q", "-c", "side")
	writeFile(t, filepath.Join(dir, "side"), "side\n")
	commit("side")
	gitIn(t, w, dir, "switch", "-q", "main")
	writeFile(t, filepath.Join(dir, "main"), "main\n")
	commit("main")
	gitIn(t, w, dir, "merge", "-q", "--no-commit", "side")
	writeFile(t, filepath.Join(dir, "evil"), "evil\n")
	commit("merge")

	commits, err := g.Outgoing(bg, dir)
	if err != nil {
		t.Fatal(err)
	}
	added, err := g.Added(bg, dir, commits)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	hashes := make([]string, len(added))
	for i, a := range added {
		hashes[i] = a.Hash
	}
	err = g.Contents(bg, dir, hashes, func(i int, size int64, r io.Reader) error {
		if added[i].Path == "side" {
			return nil // not reading must not upset the next one
		}
		text, err := io.ReadAll(r)
		got[added[i].Commit.Subject+": "+added[i].Path] = fmt.Sprint(size, " ", string(text))
		return err
	})
	want := map[string]string{"first: a b\n": "4 one\n", "first: empty": "0 ", "main: main": "5 main\n", "merge: evil": "5 evil\n"}
	if err != nil || !reflect.DeepEqual(got, want) || len(added) != 5 {
		t.Errorf("%d files, %v\ngot  %q\nwant %q", len(added), err, got, want)
	}

	// The first commit of a repo has files too.
	root := out(t, w, dir, "rev-list", "--max-parents=0", "HEAD")
	if first, err := g.Added(bg, dir, []Commit{{Hash: root}}); err != nil || len(first) == 0 || first[0].Commit.Hash != root {
		t.Errorf("of the root: %v, %v", first, err)
	}
	stop := errors.New("stop")
	if err := g.Contents(bg, dir, hashes, func(int, int64, io.Reader) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("a stop gives %v", err)
	}
	if err := g.Contents(bg, dir, []string{strings.Repeat("0", 40)}, nil); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("a missing one gives %v", err)
	}
	ctx, cancel := context.WithCancel(bg)
	cancel()
	if err := g.Contents(ctx, dir, hashes, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancel gives %v", err)
	}
}
