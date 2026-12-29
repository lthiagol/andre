package repo

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func openFolders(t *testing.T, files map[string]string) *Repo {
	t.Helper()
	r, err := Open(repoWith(t, files))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wantError(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("error = %v, want it to contain %q", err, part)
	}
}

func TestNewPackage(t *testing.T) {
	r := openFolders(t, map[string]string{"nvim/x": "", "file": ""})
	if err := r.NewPackage("zsh"); err != nil {
		t.Fatal(err)
	}
	wantError(t, r.NewPackage("nvim"), "nvim exists")
	wantError(t, r.NewPackage("Nvim"), "nvim exists")
	wantError(t, r.NewPackage("file"), "file exists")
	wantError(t, r.NewPackage("a/b"), `bad package name "a/b"`)
	wantError(t, r.NewPackage("andre.yml"), "andre's own file")
	wantError(t, r.NewPackage("a,b"), `bad package name "a,b": no comma`)
	if err := r.FreeName("a,b", "a,b"); err != nil {
		t.Errorf("a package that had the name before: %v", err)
	}
	if got, want := names(t, r.Root), []string{"file", "nvim", "zsh"}; !slices.Equal(got, want) {
		t.Errorf("folders %v, want %v", got, want)
	}
}

func TestRenamePackageDir(t *testing.T) {
	r := openFolders(t, map[string]string{"nvim/x": "1", "zsh/": "", "bad /y": "2"})
	// zsh is empty: a plain rename would replace it.
	wantError(t, r.RenamePackageDir("nvim", "zsh"), "zsh exists")
	// On a Mac this would be the zsh folder; it is refused everywhere, from the names alone.
	wantError(t, r.RenamePackageDir("nvim", "Zsh"), "zsh exists")
	wantError(t, r.RenamePackageDir("nope", "x"), `package "nope"`)
	wantError(t, r.RenamePackageDir("../x", "x"), "bad package name")
	wantError(t, r.RenamePackageDir("nvim", "-x"), "bad package name")
	if got, want := names(t, r.Root), []string{"bad ", "nvim", "zsh"}; !slices.Equal(got, want) {
		t.Fatalf("a refused rename left %v, want %v", got, want)
	}
	for _, p := range [][2]string{{"nvim", "Nvim"}, {"bad ", "good"}} {
		if err := r.RenamePackageDir(p[0], p[1]); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := names(t, r.Root), []string{"Nvim", "good", "zsh"}; !slices.Equal(got, want) {
		t.Errorf("folders %v, want %v", got, want)
	}
	if got := read(t, filepath.Join(r.Root, "Nvim/x")); got != "1" {
		t.Errorf("the file has %q", got)
	}
}

func otherDisk(from, to string) error {
	return &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EXDEV}
}

func TestDeletePackageDir(t *testing.T) {
	for _, disk := range []string{"same", "other"} {
		t.Run(disk, func(t *testing.T) {
			r := openFolders(t, map[string]string{"p/bin/run": "#!", "p/empty/": "", "p/locked/f": "f", "q/": ""})
			p := filepath.Join(r.Root, "p")
			when := time.Unix(1_600_000_000, 0)
			if err := errors.Join(os.Symlink("../gone", filepath.Join(p, "link")), os.Chmod(filepath.Join(p, "bin/run"), 0o750),
				os.Chmod(filepath.Join(p, "empty"), 0o500), os.Chtimes(filepath.Join(p, "bin/run"), when, when)); err != nil {
				t.Fatal(err)
			}
			if disk == "other" {
				swapRename(t, otherDisk)
			}
			trash := filepath.Join(t.TempDir(), "a/b/p")
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(trash, "empty"), 0o700) })
			if err := r.DeletePackageDir("p", trash); err != nil {
				t.Fatal(err)
			}
			if got := names(t, r.Root); !slices.Equal(got, []string{"q"}) {
				t.Errorf("the repo has %v", got)
			}
			if got, want := names(t, trash), []string{"bin", "empty", "link", "locked"}; !slices.Equal(got, want) {
				t.Errorf("the trash has %v, want %v", got, want)
			}
			if got := read(t, filepath.Join(trash, "bin/run")) + read(t, filepath.Join(trash, "locked/f")); got != "#!f" {
				t.Errorf("the files have %q", got)
			}
			if dest, err := os.Readlink(filepath.Join(trash, "link")); dest != "../gone" {
				t.Errorf("the link is %q, %v", dest, err)
			}
			run, err := os.Stat(filepath.Join(trash, "bin/run"))
			if err != nil || run.Mode() != 0o750 || !run.ModTime().Equal(when) {
				t.Errorf("run is %v, %v", run, err)
			}
			if fi, err := os.Stat(filepath.Join(trash, "empty")); err != nil || fi.Mode().Perm() != 0o500 {
				t.Errorf("empty is %v, %v", fi, err)
			}
		})
	}
}

func TestDeletePackageDirRefuses(t *testing.T) {
	r := openFolders(t, map[string]string{"p/f": "1"})
	taken := t.TempDir()
	wantError(t, r.DeletePackageDir("p", taken), "exists")
	wantError(t, r.DeletePackageDir("p", "trash"), "absolute")
	wantError(t, r.DeletePackageDir("p", filepath.Join(r.Root, "p/deep/trash")), "inside the package")
	wantError(t, r.DeletePackageDir(".git", filepath.Join(taken, "x")), "bad package name")
	if err := os.Symlink("p", filepath.Join(r.Root, "link")); err != nil {
		t.Fatal(err)
	}
	wantError(t, r.DeletePackageDir("link", filepath.Join(taken, "x")), "is a link")
	if got := names(t, filepath.Join(r.Root, "p")); !slices.Equal(got, []string{"f"}) {
		t.Errorf("the package has %v", got)
	}
	if got := names(t, taken); got != nil {
		t.Errorf("the trash has %v", got)
	}
}

// A package that cannot be copied whole stays, and its half copy goes.
func TestDeletePackageDirFailedCopy(t *testing.T) {
	r := openFolders(t, map[string]string{"p/a": "1"})
	if err := syscall.Mkfifo(filepath.Join(r.Root, "p/pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapRename(t, otherDisk)
	trash := filepath.Join(t.TempDir(), "p")
	wantError(t, r.DeletePackageDir("p", trash), "not a file, folder or link")
	if _, err := os.Lstat(trash); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a copy was left: %v", err)
	}
	if got := names(t, filepath.Join(r.Root, "p")); !slices.Equal(got, []string{"a", "pipe"}) {
		t.Errorf("the package has %v", got)
	}
}

// A folder that appears at the trash path is somebody else's.
func TestMoveByCopyLeavesATakenPlaceAlone(t *testing.T) {
	r := openFolders(t, map[string]string{"p/a": "1"})
	trash := t.TempDir()
	if err := os.WriteFile(filepath.Join(trash, "theirs"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantError(t, moveByCopy(filepath.Join(r.Root, "p"), trash), "exists")
	if got := names(t, trash); !slices.Equal(got, []string{"theirs"}) {
		t.Errorf("the taken folder has %v", got)
	}
}

func TestRemoveTreeKeepsWhatWasSavedSince(t *testing.T) {
	dir := repoWith(t, map[string]string{"a": "1", "locked/b": "2"})
	if err := os.Chmod(filepath.Join(dir, "locked"), 0o500); err != nil {
		t.Fatal(err)
	}
	tree, err := listTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantError(t, removeTree(tree, dir), "changed since it was copied")
	if got := read(t, filepath.Join(dir, "a")); got != "new" {
		t.Errorf("a has %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "locked")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the read-only folder was not removed: %v", err)
	}
}

func TestCheckCopy(t *testing.T) {
	from := repoWith(t, map[string]string{"a": "1", "d/b": "2"})
	tree, err := listTree(from)
	if err != nil {
		t.Fatal(err)
	}
	for name, copy := range map[string]map[string]string{
		"other bytes": {"a": "1", "d/b": "3"}, "longer": {"a": "1", "d/b": "22"}, "missing": {"a": "1", "d/": ""}, "same": {"a": "1", "d/b": "2"},
	} {
		if err := checkCopy(tree, from, repoWith(t, copy)); (err == nil) != (name == "same") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
