// Package ui is the TUI: a frame with four tabs, a review that every change passes through, and
// the first run. It never touches files, git or links: all of that goes through Backend.
package ui

import (
	"context"
	"time"

	"andre/internal/app"
	"andre/internal/link"
)

// Backend is what the TUI needs from andre. Each call may be slow: the TUI makes them all in a
// tea.Cmd, except Short and Changes.
type Backend interface {
	packagesBackend
	filesBackend
	profilesBackend

	Load(ctx context.Context) (*app.Snapshot, error)

	Use(s *app.Snapshot, profile string) (*app.Change, error)
	StowAll(s *app.Snapshot) (*app.Change, error)
	Stow(s *app.Snapshot, packages ...string) (*app.Change, error)
	Unstow(s *app.Snapshot, copyOut bool, packages ...string) (*app.Change, error)
	Finish(s *app.Snapshot, p app.Problem) (*app.Change, error)
	Keep(s *app.Snapshot, paths ...string) (*app.Change, error)
	Apply(c *app.Change, onStep func(done, total int, s link.Step)) (link.Report, error)

	// Init makes a new repo or clones one. Open only accepts a folder that is already there.
	Init(ctx context.Context, o app.InitOptions) (app.InitReport, error)
	Open(ctx context.Context, folder string) (app.InitReport, error)

	// SetTheme saves the theme in config.yml.
	SetTheme(name string) error
	// Read is what is at path, to show in a diff.
	Read(path string) (File, error)
	// Short is a path for people, with ~ for the home.
	Short(path string) string

	// Watch looks at everything that s was read from; Changes then gets a value after a change.
	// It is false when that cannot be watched: the TUI then polls.
	Watch(s *app.Snapshot) bool
	Changes() <-chan struct{}

	syncBackend
	historyBackend
}

// File is what is at a path. Text is empty when there is a reason not to show it: What.
type File struct {
	What string // "a folder", "a link to x", "a binary file", "too large to show"; empty for text
	Text string
	Size int64
	Time time.Time
}

// Options is what the TUI shows but does not find out itself.
type Options struct {
	Version string
	Machine string // the name of this machine
	NoColor bool   // tabs and buttons then get brackets
}
