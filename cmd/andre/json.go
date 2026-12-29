package main

import (
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"andre/internal/link"
)

// jsonSchema is the version of the objects. A field that changes or goes raises it; a new one does not.
const jsonSchema = 1

// jsonOut is the object of a command with --json. Each one embeds jsonHead.
type jsonOut interface{ head() *jsonHead }

// jsonHead starts every object. Error is the error texts, joined with a newline, and is left out when there are none.
// Warnings are what did not make the command fail; it is never null.
type jsonHead struct {
	Schema   int      `json:"schema"`
	Command  string   `json:"command"`
	Exit     int      `json:"exit"`
	Error    string   `json:"error,omitempty"`
	Warnings []string `json:"warnings"`
}

func (h *jsonHead) head() *jsonHead { return h }

// takeJSON removes --json and -json from the arguments, but not after a --. --json=true is --json,
// --json=false is none, and another value is an error.
func takeJSON(args []string) (rest []string, asJSON bool, err error) {
	for i, a := range args {
		if a == "--" {
			return append(rest, args[i:]...), asJSON, nil
		}
		name, value, hasValue := strings.Cut(a, "=")
		if name != "--json" && name != "-json" {
			rest = append(rest, a)
			continue
		}
		if !hasValue {
			asJSON = true
			continue
		}
		if asJSON, err = strconv.ParseBool(value); err != nil {
			return rest, asJSON, fmt.Errorf("--json=%s: use --json=true or --json=false", plain(value))
		}
	}
	return rest, asJSON, nil
}

// printJSON prints the one object of a command. An error before the command had an object prints the head alone.
func (c *cli) printJSON(w io.Writer, command string, code int) {
	var obj jsonOut = &jsonHead{}
	if c.out != nil {
		obj = c.out
	}
	*obj.head() = jsonHead{Schema: jsonSchema, Command: command, Exit: code, Error: strings.Join(c.errs, "\n"), Warnings: orEmpty(c.warnings)}
	// encoding/json writes each byte that is not UTF-8 as U+FFFD, so the name in the object is not the name on disk.
	if badUTF8(reflect.ValueOf(obj)) {
		obj.head().Warnings = append(obj.head().Warnings, "a name here is not valid UTF-8: the bytes that are not show as U+FFFD")
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(obj) // only strings, numbers and bools: it does not fail
}

// orEmpty makes a list encode as [] rather than null.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// badUTF8 reports whether a string in v, at any depth, is not valid UTF-8.
func badUTF8(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		return !v.IsNil() && badUTF8(v.Elem())
	case reflect.String:
		return !utf8.ValidString(v.String())
	case reflect.Struct:
		for i := range v.NumField() {
			if badUTF8(v.Field(i)) {
				return true
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			if badUTF8(v.Index(i)) {
				return true
			}
		}
	}
	return false
}

// jsonKinds are the kinds of a step, as the object names them.
var jsonKinds = map[link.Kind]string{
	link.KindLink: "link", link.KindReplace: "replace", link.KindBackUp: "back_up", link.KindKeepMine: "keep_mine",
	link.KindUnfold: "unfold", link.KindRemove: "remove", link.KindRemoveStale: "remove_stale", link.KindCopyOut: "copy_out",
	link.KindPutBack: "put_back", link.KindGiveBack: "give_back",
}

// answerName is the --conflicts value of an answer, "" when there is none.
func answerName(a link.Answer) string {
	for name, v := range answers {
		if v == a {
			return name
		}
	}
	return ""
}

// changeOut is the object of use, stow and unstow: the plan, and what happened to it.
type changeOut struct {
	jsonHead
	Title string `json:"title"`
	Plan  string `json:"plan"`
	Ready bool   `json:"ready"`
	// Applied: all of the change is done and saved. False after an error, even when links were made.
	Applied   bool           `json:"applied"`
	Steps     []jsonStep     `json:"steps"`
	Conflicts []jsonConflict `json:"conflicts"`
	Left      []jsonFile     `json:"left"`
	Notes     []string       `json:"notes"`
	Saves     []string       `json:"saves"`
	Repo      []string       `json:"repo"` // what the change does in the repo itself, for people
	// Entry is the change of the log that undo puts back. Only undo has one.
	Entry *jsonEntry `json:"entry,omitempty"`
	// Backup is the folder that this command's own change put files in. EarlierBackup is the one an
	// interrupted earlier run put files in, which this command cleaned up first.
	Backup        string `json:"backup"`
	EarlierBackup string `json:"earlier_backup"`
	// Done counts the link changes that were made and are still there, also when applied is false.
	Done    int      `json:"done"`
	Skipped int      `json:"skipped"`
	Kept    []string `json:"kept"`
}

func newChangeOut() *changeOut {
	return &changeOut{Steps: []jsonStep{}, Conflicts: []jsonConflict{}, Left: []jsonFile{}, Notes: []string{}, Saves: []string{}, Repo: []string{}, Kept: []string{}}
}

type jsonStep struct {
	Kind      string   `json:"kind"`
	Path      string   `json:"path"`
	Package   string   `json:"package"`
	Source    string   `json:"source"`
	Was       string   `json:"was"`
	Back      string   `json:"back,omitempty"` // undo of links only: where a replaced link leads again
	NotLinked []string `json:"not_linked"`     // absolute; a folder ends in "/"
}

type jsonConflict struct {
	Path    string   `json:"path"`
	At      string   `json:"at"`
	Package string   `json:"package"`
	Why     string   `json:"why"`
	Secret  string   `json:"secret"`
	Allowed []string `json:"allowed"`
	Answer  string   `json:"answer"`
}

type jsonFile struct {
	Path    string `json:"path"`
	Package string `json:"package"`
}

// statusOut is the object of status: this machine, and every package and profile of the repo.
type statusOut struct {
	jsonHead
	SetUp       bool          `json:"set_up"`
	InSync      bool          `json:"in_sync"`
	Profile     string        `json:"profile"`
	Extras      []string      `json:"extras"`
	Config      string        `json:"config"`
	Repo        string        `json:"repo"`
	PackagesDir string        `json:"packages_dir"`
	Packages    []jsonPackage `json:"packages"`
	Profiles    []jsonProfile `json:"profiles"`
	Problems    []jsonProblem `json:"problems"`
	Git         jsonGit       `json:"git"`
}

type jsonPackage struct {
	Name   string   `json:"name"`
	Here   string   `json:"here"`
	In     []string `json:"in"`
	State  string   `json:"state"`
	Linked int      `json:"linked"`
	Files  int      `json:"files"`
}

type jsonProfile struct {
	Name     string   `json:"name"`
	Active   bool     `json:"active"`
	Packages []string `json:"packages"`
	Error    string   `json:"error,omitempty"`
}

type jsonProblem struct {
	Kind    string `json:"kind"`
	Package string `json:"package"`
	Path    string `json:"path"`
	Text    string `json:"text"`
}

type jsonGit struct {
	Repo     bool   `json:"repo"`
	Branch   string `json:"branch"`
	Upstream string `json:"upstream"`
	Ahead    int    `json:"ahead"`
	Behind   int    `json:"behind"`
	Busy     string `json:"busy"`
	Changes  int    `json:"changes"`
	LastSync string `json:"last_sync,omitempty"` // RFC 3339; absent when not known
	Error    string `json:"error,omitempty"`
}

// syncOut is the object of sync: what it would send, and what it did. Plan is the id of what was
// looked at. Synced is true when everything was committed, pulled and pushed, also when this
// machine cannot be read after that. After an error, committed says what stayed, and links_known
// is true only when this machine was read after it.
type syncOut struct {
	jsonHead
	Repo           string         `json:"repo"`
	Branch         string         `json:"branch"`
	Message        string         `json:"message"`
	Files          []jsonSyncFile `json:"files"`
	EarlierSecrets []jsonEarlier  `json:"earlier_secrets"`
	Push           []jsonCommit   `json:"push"`
	Pull           []jsonCommit   `json:"pull"` // as of the last fetch
	NoRemote       bool           `json:"no_remote"`
	Plan           string         `json:"plan"`
	Synced         bool           `json:"synced"`
	Committed      string         `json:"committed"` // the hash of the commit made, "" when there was none
	CommittedFiles int            `json:"committed_files"`
	Pulled         int            `json:"pulled"`
	Pushed         int            `json:"pushed"`
	// ChangedLinks says the pull changed what the links need. It means nothing when links_known is false.
	ChangedLinks bool     `json:"changed_links"`
	Submodules   []string `json:"submodules"`  // the pull moved these: their folders need git submodule update
	LinksError   string   `json:"links_error"` // why the links cannot be planned after the pull, "" when they can
	Backup       string   `json:"backup"`
	// EarlierBackup is the one an interrupted earlier run put files in, which this command cleaned up first.
	EarlierBackup string   `json:"earlier_backup"`
	Kept          []string `json:"kept"`
	Resolve       []string `json:"resolve"`
	LinksKnown    bool     `json:"links_known"`
	InSync        bool     `json:"in_sync"` // false when links_known is false
}

func newSyncOut() *syncOut {
	return &syncOut{Files: []jsonSyncFile{}, EarlierSecrets: []jsonEarlier{}, Push: []jsonCommit{}, Pull: []jsonCommit{}, Submodules: []string{}, Kept: []string{}, Resolve: []string{}}
}

type jsonSyncFile struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Package string `json:"package"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
	Secret  string `json:"secret"`
	Pointer bool   `json:"pointer"`
	LeftOut bool   `json:"left_out"` // not in the commit: --leave-out, or a git repo inside
}

type jsonEarlier struct {
	Commit string `json:"commit"`
	Path   string `json:"path"`
	Secret string `json:"secret"`
}

type jsonCommit struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
}

// initOut is the object of init: the repo and this machine's set up.
type initOut struct {
	jsonHead
	How       string   `json:"how"` // created, cloned or opened
	Repo      string   `json:"repo"`
	Config    string   `json:"config"`
	Profile   string   `json:"profile"`
	Packages  int      `json:"packages"`
	Profiles  []string `json:"profiles"`
	Added     []string `json:"added"`
	Uncovered []string `json:"uncovered"`
	Forgot    []string `json:"forgot"`
	Linked    []string `json:"linked"`
	Leftover  []string `json:"leftover"`
	Clashing  []string `json:"clashing"`
	DryRun    bool     `json:"dry_run,omitempty"` // --dry-run: nothing was done
	Unknown   bool     `json:"unknown,omitempty"` // --dry-run of a clone: packages and profiles are only known after it
	Clone     string   `json:"clone,omitempty"`   // --dry-run of a clone: the URL, without user name or password
}
