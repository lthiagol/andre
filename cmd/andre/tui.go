package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"
	"unicode/utf8"

	"andre/internal/app"
	"andre/internal/link"
	"andre/internal/ui"
)

// showMax is the largest file that a diff shows.
const showMax = 1 << 20

// tui opens the full-screen interface. It needs a terminal on both ends.
func (c *cli) tui() int {
	if !isTerminal(c.stdin) || !isTerminal(c.stdout) {
		fmt.Fprintln(c.stderr, "andre: the TUI needs a terminal; andre help lists the commands")
		return exitError
	}
	// Not a reason to stay out: the screen shows how the links are, and the next apply tries again.
	if err := c.cleanUp(); err != nil && !errors.Is(err, link.ErrLocked) {
		fmt.Fprintln(c.stderr, "andre: an interrupted run is not put right yet:", plain(err.Error()))
	}
	b := newBackend(tuiApp(c.app))
	defer b.watch.close()
	err := ui.Run(b, ui.Options{
		Version: version,
		Machine: c.machineName(),
		NoColor: c.getenv("NO_COLOR") != "" || c.getenv("TERM") == "dumb",
	})
	if err != nil {
		return c.fail(err)
	}
	return exitOK
}

// machineName is ANDRE_MACHINE, or the host name without its domain.
func (c *cli) machineName() string {
	if name := strings.TrimSpace(c.getenv("ANDRE_MACHINE")); name != "" {
		return name
	}
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "this machine"
	}
	name, _, _ = strings.Cut(name, ".")
	return name
}

// backend is app.App as the TUI wants it.
type backend struct {
	app.App
	watch *watcher
	// config.yml is written by a plan and by the theme: never by both at once.
	config *sync.Mutex
}

// tuiApp is the App of the interface. Its changes are logged as its own, and a log that cannot be
// written is no message over the screen.
func tuiApp(a app.App) app.App {
	a.From = "tui"
	a.Warn = nil
	return a
}

func newBackend(a app.App) backend {
	return backend{App: a, watch: newWatcher(a.Paths), config: &sync.Mutex{}}
}

func (b backend) Short(path string) string { return b.Paths.Short(path) }

func (b backend) Load(ctx context.Context) (*app.Snapshot, error) {
	s, err := b.App.Load(ctx)
	b.RememberLinks(s)
	return s, err
}

func (b backend) Apply(c *app.Change, onStep func(done, total int, s link.Step)) (link.Report, error) {
	b.config.Lock()
	defer b.config.Unlock()
	return b.App.Apply(c, onStep)
}

// SaveProfile also writes config.yml when the active profile gets another name.
func (b backend) SaveProfile(s *app.Snapshot, old string, e app.ProfileEdit) error {
	b.config.Lock()
	defer b.config.Unlock()
	return b.App.SaveProfile(s, old, e)
}

func (b backend) SetTheme(name string) error {
	b.config.Lock()
	defer b.config.Unlock()
	return b.App.SetTheme(name)
}

// Open sets the machine up with a folder that is there: Init alone would make a missing one.
func (b backend) Open(ctx context.Context, folder string) (app.InitReport, error) {
	entries, err := os.ReadDir(b.Paths.Expand(folder))
	if errors.Is(err, fs.ErrNotExist) {
		return app.InitReport{}, fmt.Errorf("there is no folder %s: check the name, or choose New repo to make it", folder)
	}
	if err != nil {
		return app.InitReport{}, err
	}
	if len(entries) == 0 {
		return app.InitReport{}, fmt.Errorf("%s is empty: choose New repo to start one there", folder)
	}
	return b.Init(ctx, app.InitOptions{Folder: folder})
}

func (b backend) Read(path string) (ui.File, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return ui.File{}, err
	}
	f := ui.File{Size: fi.Size(), Time: fi.ModTime()}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		dest, err := os.Readlink(path)
		if err != nil {
			return ui.File{}, err
		}
		return ui.File{What: "a link to " + dest, Time: f.Time}, nil
	case fi.IsDir():
		return ui.File{What: "a folder", Time: f.Time}, nil
	case !fi.Mode().IsRegular():
		return ui.File{What: "a special file", Time: f.Time}, nil
	case f.Size > showMax:
		f.What = "too large to show"
		return f, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return ui.File{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, showMax+1)) // it may have grown since
	switch {
	case err != nil:
		return ui.File{}, fmt.Errorf("read %s: %w", path, err)
	case len(data) > showMax:
		f.What = "too large to show"
	case bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data):
		f.What = "a binary file"
	default:
		f.Text = string(data)
	}
	return f, nil
}

// Editor opens a file in $EDITOR. That may have arguments, so the shell reads it, as git does.
func (b backend) Editor(path string) (*exec.Cmd, error) {
	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		return nil, errors.New("$EDITOR is not set: put a line such as export EDITOR=vim in your shell's config, then start andre again")
	}
	return exec.Command("sh", "-c", editor+` "$@"`, editor, path), nil
}

func (b backend) Home() string { return b.Paths.Home }

// sizeMax is how many files FolderSize counts before it stops.
const sizeMax = 20_000

func (b backend) FolderSize(ctx context.Context, dir string) (files int, bytes int64, more bool, err error) {
	return b.App.FolderSize(ctx, dir, sizeMax)
}

func (b backend) Watch(s *app.Snapshot) bool { return b.watch.follow(s) }

func (b backend) Changes() <-chan struct{} { return b.watch.changes }

var _ ui.Backend = backend{}
