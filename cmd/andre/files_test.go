package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFolderSize(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a/deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"a/one": "123", "a/deep/two": "4567"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A link to a file counts with what it leads to; one to a folder is not gone into.
	for name, to := range map[string]string{"a/link": "one", "a/up": "..", "b": "a"} {
		if err := os.Symlink(to, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a", "b"} {
		files, bytes, more, err := backend{}.FolderSize(context.Background(), filepath.Join(dir, name))
		if files != 4 || bytes != 10 || more || err != nil {
			t.Errorf("%s: %d files, %d bytes, more %v, %v", name, files, bytes, more, err)
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, _, _, err := (backend{}).FolderSize(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Errorf("stopped: %v", err)
	}
}
