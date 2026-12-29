package app

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"andre/internal/importer"
	"andre/internal/link"
)

// Note is something to know about a package. Unlike a Problem, nothing is out of sync.
type Note struct{ Package, Text string }

// noteMemo keeps the notes of one snapshot, which does not change.
type noteMemo struct {
	once sync.Once
	all  []Note
}

// Notes says what is not quite clean in the repo: a package without files or in no profile, junk,
// and possible secrets.
func (s *Snapshot) Notes() []Note {
	if s.Repo == nil {
		return nil
	}
	if s.notes == nil { // a snapshot that Load did not make
		return s.findNotes()
	}
	s.notes.once.Do(func() { s.notes.all = s.findNotes() })
	return s.notes.all
}

func (s *Snapshot) findNotes() []Note {
	var sources []string
	for _, p := range s.Packages {
		for _, f := range p.Files {
			sources = append(sources, f.Source)
		}
	}
	// Without an answer there is no note: what cannot be read is a problem of its own.
	secrets, _ := s.app.secretsIn(context.Background(), s, sources)
	var out []Note
	for _, p := range s.Packages {
		add := func(format string, args ...any) { out = append(out, Note{p.Name, fmt.Sprintf(format, args...)}) }
		if len(p.Files) == 0 {
			add("empty: import files into it, or delete it")
		}
		if len(p.In) == 0 && len(s.Repo.Profiles) > 0 {
			if p.Here == Extra {
				add("in no profile, only an extra here: add it to a profile, so that other machines get it")
			} else {
				add("in no profile: add it to one, or delete it")
			}
		}
		for _, f := range p.Files {
			if what := junkOnTheWay(f.Rel); what != "" {
				add("%s is junk (%s): take it out", f.Rel, what)
			}
			if why := secrets[f.Source]; why != "" {
				add("%s may be a secret (%s): take it out, unless the repo is private", f.Rel, why)
			}
		}
	}
	return out
}

// seenSecret is what was found in a file when it had this size and time.
type seenSecret struct {
	size, mod int64
	why       string
}

// secretCache is for the whole program: a snapshot is made again after every change on disk, and
// reading every file each time would be slow. The key is the file's real path.
var secretCache sync.Map

// secretsIn says for each path why it may be a secret. Only files that are new or changed since
// the last time are read; the rules are the importer's.
func (a App) secretsIn(ctx context.Context, s *Snapshot, paths []string) (map[string]string, error) {
	out := map[string]string{}
	stamps := map[string]seenSecret{}
	asked := map[string][]string{} // by real path, without the first slash
	var todo []string
	dirs := map[string]string{}
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		dir := filepath.Dir(p)
		if _, ok := dirs[dir]; !ok {
			dirs[dir] = realFolder(dir)
		}
		at := filepath.Join(dirs[dir], filepath.Base(p))
		now := seenSecret{size: fi.Size(), mod: fi.ModTime().UnixNano()}
		if was, ok := secretCache.Load(at); ok {
			if was := was.(seenSecret); was.size == now.size && was.mod == now.mod {
				out[p] = was.why
				continue
			}
		}
		rel := strings.TrimPrefix(at, "/")
		if len(asked[rel]) == 0 {
			todo = append(todo, rel)
		}
		asked[rel], stamps[rel] = append(asked[rel], p), now
	}
	if len(todo) == 0 {
		return out, nil
	}
	// A package that is not there: nothing is compared, so only the start of each file is read.
	none := link.Package{Name: "none", Dir: filepath.Join(s.Repo.PackagesDir, ".andre-none")}
	look, err := importer.Look(ctx, importer.Source{Dir: "/"}, todo, none, nil,
		importer.Options{Home: a.Paths.Home, Root: s.Repo.PackagesDir})
	if err != nil {
		return out, err
	}
	for _, it := range look.Items {
		if it.Verdict == importer.Refuse {
			continue // not readable now; look again next time
		}
		now := stamps[it.Rel]
		now.why = it.Secret
		secretCache.Store("/"+it.Rel, now)
		for _, p := range asked[it.Rel] {
			out[p] = it.Secret
		}
	}
	return out, nil
}

// junkNames is what the Files tab hides and Notes reports. It is the importer's list, and the
// folders of a home that hold only what programs can make again.
var junkNames = []struct {
	pattern string
	folder  bool
	what    string
}{
	{".DS_Store", false, "Finder's own file"},
	{"*.swp", false, "an editor's swap file"},
	{"*~", false, "an editor's backup file"},
	{"*.sock", false, "a socket"},
	{"*.log", false, "a log"},
	{".*_history", false, "a history file"},
	{".lesshst", false, "a history file"},
	{".viminfo", false, "a history file"},
	{".zcompdump*", false, "a cache"},
	{".git", true, "a git folder"},
	{"node_modules", true, "installed packages"},
	{"__pycache__", true, "a cache"},
	{".cache", true, "a cache"},
	{"cache", true, "a cache"},
	{"Cache", true, "a cache"},
	{".npm", true, "a cache"},
	{".Trash", true, "the trash"},
	{".zsh_sessions", true, "a history"},
}

// junk says what kind of junk a name is, or "".
func junk(name string, folder bool) string {
	for _, j := range junkNames {
		if ok, _ := path.Match(j.pattern, name); ok && j.folder == folder {
			return j.what
		}
	}
	return ""
}

// junkOnTheWay says what junk a file is or is in, or "".
func junkOnTheWay(rel string) string {
	all := strings.Split(rel, "/")
	for i, name := range all {
		if what := junk(name, i < len(all)-1); what != "" {
			return what
		}
	}
	return ""
}
