package main

import (
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"andre/internal/app"
)

// logShown is how many changes the list shows without -n. -n 0 shows all of them.
const logShown = 20

// logIDMin is the shortest id that finds a change.
const logIDMin = 4

// logTime is a change's time, in local time, as the list and the details show it.
const logTime = "2006-01-02 15:04"

// logOut is the object of log: the changes, newest first, and how many lines of the log could not be read.
type logOut struct {
	jsonHead
	Entries    []jsonEntry `json:"entries"`
	Unreadable int         `json:"unreadable"`
}

// jsonEntry is one change of the log. Paths are absolute; the files are the paths in the home.
type jsonEntry struct {
	ID            string        `json:"id"`
	Time          string        `json:"time"`
	From          string        `json:"from"`
	Do            string        `json:"do"`
	Title         string        `json:"title"`
	Summary       string        `json:"summary"`
	Repo          string        `json:"repo"`
	Partial       bool          `json:"partial"`
	Before        jsonChoice    `json:"before"`
	After         jsonChoice    `json:"after"`
	Steps         []jsonLogStep `json:"steps"`
	Package       string        `json:"package"`
	To            string        `json:"to"`
	Lists         []string      `json:"lists"`
	Places        []jsonPlace   `json:"places"` // delete: where the package was in each list
	Files         []string      `json:"files"`
	Had           []string      `json:"had"`         // files that were there already, so the change did not bring them
	Joined        string        `json:"joined"`      // the profile that an import put the package in
	NewPackage    bool          `json:"new_package"` // an import made the package
	FromHome      bool          `json:"from_home"`   // an import: the files came from the home
	Deleted       bool          `json:"deleted"`     // the files are gone for good, not in the trash
	Imported      []jsonImport  `json:"imported"`    // links: stopped imports that they finished
	Rest          bool          `json:"rest"`        // the facts are only of the last part of a stopped change
	Undoes        string        `json:"undoes"`      // undo: the id of the entry that it put back
	RepoBefore    string        `json:"repo_before"` // init
	How           string        `json:"how"`         // init: created, cloned or opened
	Found         []jsonFound   `json:"found"`       // init: links into the repo that were there already
	ProfileBefore *jsonEdit     `json:"profile_before"`
	ProfileAfter  *jsonEdit     `json:"profile_after"`
	Saved         []jsonSaved   `json:"saved"`
	Backup        string        `json:"backup"`
	Trash         string        `json:"trash"`
	Commit        string        `json:"commit"`
	Pulled        int           `json:"pulled"`
	Pushed        int           `json:"pushed"`
	Local         *jsonLocal    `json:"local,omitempty"` // local: the shared file, and whether its include was added
	Undo          *jsonUndo     `json:"undo,omitempty"`  // details only: whether undo can put it back
}

// jsonUndo says whether andre undo can put a change back, and why not.
type jsonUndo struct {
	Can bool   `json:"can"`
	Why string `json:"why"`
}

type jsonChoice struct {
	Profile string   `json:"profile"`
	Extras  []string `json:"extras"`
}

type jsonPlace struct {
	Profile string `json:"profile"`
	Index   int    `json:"index"`
}

type jsonImport struct {
	Package string   `json:"package"`
	Files   []string `json:"files"`
}

type jsonLogStep struct {
	Kind    string   `json:"kind"`
	Package string   `json:"package"`
	Rel     string   `json:"rel"`
	Source  string   `json:"source"`
	Target  string   `json:"target"`
	WasLink string   `json:"was_link"`
	Folder  bool     `json:"folder"` // a folder that the step made
	Inside  []string `json:"inside"` // what is in it
}

type jsonEdit struct {
	Name     string   `json:"name"`
	Includes []string `json:"includes"`
	Packages []string `json:"packages"`
}

type jsonFound struct {
	Package string `json:"package"`
	Target  string `json:"target"`
}

type jsonSaved struct {
	Path string `json:"path"`
	Copy string `json:"copy"`
}

func (c *cli) log(args []string) int {
	f := flag.NewFlagSet("log", flag.ContinueOnError)
	n := f.Int("n", logShown, "")
	names, code, ok := c.parse(f, args)
	if !ok {
		return code
	}
	nSet := false
	f.Visit(func(fl *flag.Flag) { nSet = nSet || fl.Name == "n" })
	switch {
	case len(names) > 1 || (len(names) == 1 && nSet):
		return c.usage("log [id] [-n count]")
	case *n < 0:
		c.errln("andre log: -n is a count of changes, 0 for all of them")
		return exitError
	}
	list, bad, err := c.app.Activities()
	if err != nil {
		return c.fail(err)
	}
	if bad > 0 {
		c.warn("andre: " + count(bad, "line") + " of the activity log could not be read")
	}
	obj := &logOut{Entries: []jsonEntry{}, Unreadable: bad}
	c.out = obj
	if len(names) == 1 {
		return c.logOne(obj, list, names[0])
	}
	shown := list
	if *n > 0 {
		shown = shown[:min(*n, len(shown))]
	}
	for _, x := range shown {
		obj.Entries = append(obj.Entries, c.entryJSON(x))
	}
	if len(list) == 0 {
		fmt.Fprintln(c.stdout, "Nothing yet.")
		return exitOK
	}
	c.logRows(shown)
	return exitOK
}

// logOne shows the change whose id starts with id, and only that one.
func (c *cli) logOne(obj *logOut, list []app.Activity, id string) int {
	if len(id) < logIDMin {
		c.errln(fmt.Sprintf("andre log: an id has at least %d characters", logIDMin))
		return exitError
	}
	var found []app.Activity
	for _, x := range list {
		if strings.HasPrefix(x.ID, id) {
			found = append(found, x)
		}
	}
	switch {
	case len(found) == 0:
		c.errln(fmt.Sprintf("andre log: no change starts with %q; see andre log", id))
		return exitError
	case len(found) > 1:
		c.errln(fmt.Sprintf("andre log: %s start with %q; give more of the id", count(len(found), "change"), id))
		return exitError
	}
	why := c.app.CanUndo(found[0], list)
	obj.Entries = []jsonEntry{c.entryJSON(found[0])}
	obj.Entries[0].Undo = &jsonUndo{Can: why == "", Why: why}
	c.logDetails(found[0], why)
	return exitOK
}

// logRows prints the changes, one a line: id, time, from, title and summary.
func (c *cli) logRows(list []app.Activity) {
	from, title := 0, 0
	for _, x := range list {
		from = max(from, len([]rune(plain(x.From))))
		title = max(title, len([]rune(plain(x.Title))))
	}
	for _, x := range list {
		line := fmt.Sprintf("%s  %s  %-*s  %-*s  %s", plain(x.ID), x.Time.Local().Format(logTime),
			from, plain(x.From), title, plain(x.Title), plain(x.Summary()))
		fmt.Fprintln(c.stdout, strings.TrimRight(line, " "))
	}
}

// logDetails prints one change: its facts, then each step, file and saved original, and where the
// copies, the backup and the commit are. undo is why it cannot be put back, "" when it can.
func (c *cli) logDetails(x app.Activity, undo string) {
	var rows [][2]string
	add := func(label, value string) { rows = append(rows, [2]string{plain(label), plain(value)}) }
	add("id", x.ID)
	add("time", x.Time.Local().Format(logTime))
	add("from", x.From)
	add("title", x.Title)
	add("summary", x.Summary())
	add("repo", c.path(x.Repo))
	if undo == "" {
		add("undo", "andre undo "+x.ID)
	} else {
		add("undo", "no, "+undo)
	}
	if x.Before.Profile != x.After.Profile {
		add("profile before", orNone(x.Before.Profile))
		add("profile after", orNone(x.After.Profile))
	}
	if !slices.Equal(x.Before.Extras, x.After.Extras) {
		add("extras before", orNone(strings.Join(x.Before.Extras, ", ")))
		add("extras after", orNone(strings.Join(x.After.Extras, ", ")))
	}
	if x.Package != "" {
		add("package", x.Package)
	}
	if x.To != "" {
		add("to", x.To)
	}
	if len(x.Lists) > 0 {
		add("lists", strings.Join(x.Lists, ", "))
	}
	for _, s := range x.Steps {
		add(s.Kind, c.path(s.Target))
	}
	for _, f := range x.Files {
		add("file", c.path(c.homePath(f)))
	}
	for _, f := range x.Had {
		add("already there", c.path(c.homePath(f)))
	}
	if x.Joined != "" {
		add("added to", x.Joined)
	}
	for _, i := range x.Imported {
		add("import", i.Package)
	}
	if x.RepoBefore != "" && x.RepoBefore != x.Repo {
		add("repo before", c.path(x.RepoBefore))
	}
	for _, s := range x.Saved {
		add("saved", c.path(s.Path))
		add("copy", c.path(s.Copy))
	}
	if x.Backup != "" {
		add("backup", c.path(x.Backup))
	}
	if x.Trash != "" {
		add("trash", c.path(x.Trash))
	}
	if x.Commit != "" {
		add("commit", x.Commit)
	}
	width := 0
	for _, r := range rows {
		width = max(width, len([]rune(r[0])))
	}
	for _, r := range rows {
		fmt.Fprintf(c.stdout, "%-*s  %s\n", width, r[0], r[1])
	}
}

// orNone is what a profile or a list of extras shows when it is empty.
func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// jsonLocal is what a local change did to its shared file: the file in the package, and whether the
// change added the include.
type jsonLocal struct {
	Shared string `json:"shared"`
	Added  bool   `json:"added"`
}

// entryJSON is one change for --json.
func (c *cli) entryJSON(x app.Activity) jsonEntry {
	e := jsonEntry{ID: x.ID, Time: x.Time.Format(time.RFC3339), From: x.From, Do: x.Do, Title: x.Title,
		Summary: x.Summary(), Repo: x.Repo, Partial: x.Partial, Before: choiceJSON(x.Before), After: choiceJSON(x.After),
		Steps: []jsonLogStep{}, Package: x.Package, To: x.To, Lists: orEmpty(x.Lists), Places: []jsonPlace{}, Files: c.homePaths(x.Files),
		Had: c.homePaths(x.Had), Joined: x.Joined, NewPackage: x.NewPackage, FromHome: x.FromHome, Deleted: x.Deleted, Rest: x.Rest, Undoes: x.Undoes, Imported: []jsonImport{}, RepoBefore: x.RepoBefore, How: x.How,
		ProfileBefore: editJSON(x.ProfileBefore), ProfileAfter: editJSON(x.ProfileAfter), Saved: []jsonSaved{}, Found: []jsonFound{},
		Backup: x.Backup, Trash: x.Trash, Commit: x.Commit, Pulled: x.Pulled, Pushed: x.Pushed}
	for _, s := range x.Steps {
		e.Steps = append(e.Steps, jsonLogStep{Kind: jsonStepKind(s.Kind), Package: s.Package, Rel: s.Rel,
			Source: s.Source, Target: s.Target, WasLink: s.WasLink, Folder: s.Folder, Inside: c.homePaths(s.Inside)})
	}
	for _, p := range x.Places {
		e.Places = append(e.Places, jsonPlace{Profile: p.Profile, Index: p.Index})
	}
	if x.Local != nil {
		e.Local = &jsonLocal{Shared: x.Local.Base + "/" + x.Local.Shared, Added: x.Local.Added}
	}
	for _, i := range x.Imported {
		e.Imported = append(e.Imported, jsonImport{Package: i.Package, Files: c.homePaths(i.Files)})
	}
	for _, f := range x.Found {
		e.Found = append(e.Found, jsonFound(f))
	}
	for _, s := range x.Saved {
		e.Saved = append(e.Saved, jsonSaved{Path: s.Path, Copy: s.Copy})
	}
	return e
}

// homePath is the path in the home of a file of the log. The file of a skill is absolute already.
func (c *cli) homePath(rel string) string {
	if filepath.IsAbs(rel) {
		return rel
	}
	return filepath.Join(c.app.Paths.Home, rel)
}

func (c *cli) homePaths(rels []string) []string {
	out := make([]string, len(rels))
	for i, rel := range rels {
		out[i] = c.homePath(rel)
	}
	return out
}

// jsonStepKind is the name of a step kind in the objects of the other commands.
func jsonStepKind(kind string) string {
	for k, name := range jsonKinds {
		if k.String() == kind {
			return name
		}
	}
	return kind
}

func choiceJSON(ch app.Choice) jsonChoice {
	return jsonChoice{Profile: ch.Profile, Extras: orEmpty(ch.Extras)}
}

// editJSON is a profile as it was saved, or null when there was none.
func editJSON(e *app.ProfileEdit) *jsonEdit {
	if e == nil {
		return nil
	}
	return &jsonEdit{Name: e.Name, Includes: orEmpty(e.Includes), Packages: orEmpty(e.Packages)}
}
