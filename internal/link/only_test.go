package link

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanOnlyReadsOnlyWhatIsAskedFor(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	home := t.TempDir()
	root := filepath.Join(home, "dotfiles")
	for _, rel := range []string{".a", ".b"} {
		mustWrite(t, filepath.Join(root, "app", rel), "x")
		mustWrite(t, filepath.Join(home, rel), "x")
	}
	mustLink(t, filepath.Join(home, ".gone"), "dotfiles/app/.gone")
	if err := os.Chmod(filepath.Join(home, ".b"), 0); err != nil {
		t.Fatal(err)
	}
	res, err := ScanOnly(home, root, packagesIn(root, "app")[0], nil, func(rel string) bool { return rel == ".a" })
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].Rel != ".a" || res.Files[0].State != Same || res.Stale != nil {
		t.Errorf("result %+v", res)
	}
}
