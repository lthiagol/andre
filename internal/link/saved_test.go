package link

import (
	"io/fs"
	"slices"
	"testing"
)

func TestKeepSavedOnlyWhatIsStillDone(t *testing.T) {
	saved := []Saved{{Path: "/h/a", Copy: "/b/a"}, {Path: "/h/b", Copy: "/b/b"}}
	got := KeepSaved(saved, []Step{{Source: "/p/a", Target: "/h/a"}})
	if !slices.Equal(got, []Saved{{Path: "/h/a", Copy: "/b/a"}}) {
		t.Errorf("kept %+v, want only /h/a", got)
	}
	if got := KeepSaved(saved, nil); got != nil {
		t.Errorf("nothing is done, but %+v is kept", got)
	}
}

func TestWasLinkIsTheLinkThatWasThere(t *testing.T) {
	link := Step{Target: "/h/x", was: snap{exists: true, mode: fs.ModeSymlink, dest: "/p/old"}}
	if got := link.WasLink(); got != "/p/old" {
		t.Errorf("WasLink %q, want the old link", got)
	}
	file := Step{Target: "/h/x", was: snap{exists: true, mode: 0o644}}
	if got := file.WasLink(); got != "" {
		t.Errorf("WasLink %q for a real file, want none", got)
	}
}
