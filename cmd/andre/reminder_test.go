package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"andre/e2e/world"
)

// TestStatusSaysWhatWaitsForASync: the line is there while something waits, and a dry run does not
// make it go; a sync that ends well does, and the json has the time.
func TestStatusSaysWhatWaitsForASync(t *testing.T) {
	w := newWorld(t, "synced")
	workbenchEnv(t, w)
	reminder := func() string {
		t.Helper()
		code, out, errOut := runIn(t, w, "", "status")
		if code != 0 || errOut != "" {
			t.Fatalf("status: exit %d, %q", code, errOut)
		}
		_, line, found := strings.Cut(out, "\nsync     ")
		if !found {
			return ""
		}
		line, _, _ = strings.Cut(line, "\n")
		return line
	}
	if got := reminder(); got != "" {
		t.Fatalf("nothing waits, but: %q", got)
	}
	bashrcChanged(t, w)
	if got := reminder(); got != "1 file changed; never synced from here" {
		t.Fatalf("waiting: %q", got)
	}
	if code, _, _ := runIn(t, w, "", "sync", "--dry-run"); code != 0 {
		t.Fatalf("dry run: exit %d", code)
	}
	if got := reminder(); got != "1 file changed; never synced from here" {
		t.Fatalf("after a dry run: %q", got)
	}
	if code, _, errOut := runIn(t, w, "", "sync", "--yes"); code != 0 {
		t.Fatalf("sync: exit %d, %q", code, errOut)
	}
	if got := reminder(); got != "" {
		t.Fatalf("after the sync: %q", got)
	}
	writeText(t, filepath.Join(w.Repo(world.Workbench), "bash/.bashrc"), "export B=2\n", 0o644)
	if got := reminder(); got != "1 file changed; last sync just now" {
		t.Fatalf("waiting again: %q", got)
	}
}

// TestStatusJSONHasTheLastSync: absent until a sync ends well, then the time in RFC 3339.
func TestStatusJSONHasTheLastSync(t *testing.T) {
	w := newWorld(t, "synced")
	workbenchEnv(t, w)
	type git struct {
		Changes  int     `json:"changes"`
		LastSync *string `json:"last_sync"`
	}
	read := func() git {
		t.Helper()
		_, out, _ := runIn(t, w, "", "status", "--json")
		var s struct {
			Git git `json:"git"`
		}
		if err := json.Unmarshal([]byte(out), &s); err != nil {
			t.Fatal(err)
		}
		return s.Git
	}
	if g := read(); g.LastSync != nil {
		t.Fatalf("before a sync: %q", *g.LastSync)
	}
	bashrcChanged(t, w)
	if g := read(); g.Changes != 1 || g.LastSync != nil {
		t.Fatalf("waiting: %+v", g)
	}
	before := time.Now().Add(-time.Minute)
	if code, _, errOut := runIn(t, w, "", "sync", "--yes"); code != 0 {
		t.Fatalf("sync: exit %d, %q", code, errOut)
	}
	g := read()
	if g.LastSync == nil {
		t.Fatal("after a sync: null")
	}
	at, err := time.Parse(time.RFC3339, *g.LastSync)
	if err != nil || at.Before(before) || at.After(time.Now().Add(time.Minute)) {
		t.Errorf("last_sync %q, %v", *g.LastSync, err)
	}
}
