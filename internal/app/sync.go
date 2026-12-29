package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"andre/internal/git"
	"andre/internal/importer"
	"andre/internal/link"
	"andre/internal/machine"
)

// SyncFile is one changed file of the repo.
type SyncFile struct {
	git.Stat
	Package string // "" for a file that is in none, such as andre.yml
	Secret  string // why it may be a secret, "" when it does not look like one; never the secret itself
}

// Lines says how much of the file changed, such as "+12 -3".
func (f SyncFile) Lines() string {
	if f.Binary {
		return "binary"
	}
	var parts []string
	if f.Added > 0 {
		parts = append(parts, fmt.Sprintf("+%d", f.Added))
	}
	if f.Deleted > 0 {
		parts = append(parts, fmt.Sprintf("-%d", f.Deleted))
	}
	return strings.Join(parts, " ")
}

// EarlierSecret is a possible secret in a commit that waits to be pushed. A later commit may have
// taken it away again, but a push sends every commit.
type EarlierSecret struct {
	Commit git.Commit
	Path   string
	Secret string // as in SyncFile
}

// Where names the commit and the file.
func (e EarlierSecret) Where() string {
	return fmt.Sprintf("in an earlier commit %.7s: %s", e.Commit.Hash, e.Path)
}

// SyncLook is what a sync would send, as LookSync saw it.
type SyncLook struct {
	Files      []SyncFile      // to commit, by path
	Push, Pull []git.Commit    // newest first; as of the last fetch
	Earlier    []EarlierSecret // in Push: they cannot be left out
	Git        git.Status
	NoRemote   bool   // a sync only commits
	Blocked    string // why nothing can be synced now, and what to do about it; "" when it can

	folder string // the packages folder, from the repo
	base   string // git.Base when the look was made: "" for a look built by hand
}

// Pointers lists what a sync leaves out unless the user marks it: the git repos inside this one.
func (l *SyncLook) Pointers() []string {
	var out []string
	for _, f := range l.Files {
		if f.Pointer {
			out = append(out, f.Path)
		}
	}
	return out
}

func (l *SyncLook) paths() []string {
	var out []string
	for _, f := range l.Files {
		out = append(out, f.Path)
	}
	return out
}

// Message proposes a commit message for all files but the skipped ones.
func (l *SyncLook) Message(machine string, skip []string) string {
	var stats []git.Stat
	for _, f := range l.Files {
		if slices.Contains(skip, f.Path) {
			continue
		}
		stat := f.Stat
		if f.Package != "" {
			stat.Path = strings.TrimPrefix(f.Path, l.folder)
		}
		stats = append(stats, stat)
	}
	return git.Message(stats, machine)
}

// Named are the files of the look that a path names: a path in the repo as the look has it, or a full
// path of a file or a folder, or of a link in the home that leads to one. A link of the repo is itself
// the file. An error says that a path names none.
func (a App) Named(s *Snapshot, l *SyncLook, path string) (_ []string, err error) {
	defer a.short(&err)
	rel := filepath.Clean(path)
	if at := a.Paths.Expand(path); filepath.IsAbs(at) {
		root, err := filepath.EvalSymlinks(s.Repo.Root)
		if err != nil {
			return nil, err
		}
		at = onDisk(at)
		for range 40 { // as many links as the system follows
			next := textOf(at)
			if at == root || within(root, at) || next == "" {
				break
			}
			at = onDisk(next)
		}
		if rel, err = filepath.Rel(root, at); err != nil {
			return nil, err
		}
	}
	rel = filepath.ToSlash(rel)
	var out []string
	for _, f := range l.Files {
		if f.Path == rel || rel == "." || strings.HasPrefix(f.Path, rel+"/") {
			out = append(out, f.Path)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s is not among the files that a sync would commit", path)
	}
	return out, nil
}

// onDisk is path with the links of its folder resolved, but not path itself, also when folders at the
// end of it are gone: a deleted file.
func onDisk(path string) string {
	dir := filepath.Dir(path)
	if dir == path {
		return path
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(real, filepath.Base(path))
	}
	return filepath.Join(onDisk(dir), filepath.Base(path))
}

// ID is a short id of what a sync would do with this look, this message and without the skipped files. The same state gives
// the same id; a sync with --plan <id> goes ahead only while it is still the same.
func (l *SyncLook) ID(message string, skip []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%q\n%q\n%q\n%t\n%q\n", l.Git.Branch, l.Git.Upstream, l.base, l.NoRemote, l.Blocked)
	fmt.Fprintf(h, "%d\n", len(l.Files))
	for _, f := range l.Files {
		fmt.Fprintf(h, "%q %q %d %d %t %d %q %q %t %q %q\n", f.Path, f.Code, f.Added, f.Deleted, f.Binary, f.Size, f.Hash, f.Mode, f.Pointer, f.Package, f.Secret)
	}
	fmt.Fprintf(h, "%d\n", len(l.Push))
	for _, c := range l.Push {
		fmt.Fprintf(h, "%q %q\n", c.Hash, c.Subject)
	}
	fmt.Fprintf(h, "%d\n", len(l.Pull))
	for _, c := range l.Pull {
		fmt.Fprintf(h, "%q %q\n", c.Hash, c.Subject)
	}
	fmt.Fprintf(h, "%d\n", len(l.Earlier))
	for _, e := range l.Earlier {
		fmt.Fprintf(h, "%q %q %q\n", e.Commit.Hash, e.Path, e.Secret)
	}
	fmt.Fprintf(h, "%q\n", message)
	left := slices.DeleteFunc(l.paths(), func(p string) bool { return !slices.Contains(skip, p) })
	fmt.Fprintf(h, "%q\n", left)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// SyncStep is a part of a sync, as people see it.
type SyncStep int

const (
	SyncCommit SyncStep = iota
	SyncPull
	SyncPush
	SyncCheck // of the links
)

// SyncRequest says what to sync.
type SyncRequest struct {
	Look      *SyncLook // what the user saw: nothing else is committed
	Message   string
	Skip      []string       // paths of the look that stay uncommitted
	SecretsOK bool           // the separate yes to the possible secrets of Look, in files and in commits
	OnStep    func(SyncStep) // a push that lost a race goes back to SyncPull
}

// SyncReport is what a sync did, also after an error.
type SyncReport struct {
	git.SyncResult
	Files    int       // in the commit
	Last     SyncStep  // the last step that was started
	Snapshot *Snapshot // this machine after it; after an error only when the pull changed files
	Relink   bool      // the pull changed what must be linked: StowAll says what
	LinksErr error     // with Relink: why StowAll cannot say it
	Unread   error     // why this machine cannot be read after the sync
	Resolve  []string  // after a conflict: the commands that resolve it

	began bool // a step was started
}

// SyncBlocked says why the repo cannot be synced now and what to do about it, or "".
func (s *Snapshot) SyncBlocked() string {
	if s.GitErr != nil {
		return s.GitErr.Error()
	}
	return syncBlocked(s.Git)
}

func syncBlocked(g git.Status) string {
	switch {
	case !g.Repo:
		return "the dotfiles folder is not a git repo: run git init in it first"
	case g.Busy != "":
		return fmt.Sprintf("a %s is not finished: finish it, or run git %s --abort", g.Busy, g.Busy)
	case slices.ContainsFunc(g.Changes, func(c git.Change) bool { return c.Code == "U" }):
		return "a git conflict is not resolved: edit the files, then git add them"
	case g.Branch == "":
		return "no branch is checked out: run git switch <branch>"
	}
	return ""
}

// LookSync says what a sync would commit, push and pull. It changes and fetches nothing.
func (a App) LookSync(ctx context.Context, s *Snapshot) (_ *SyncLook, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return nil, err
	}
	l := &SyncLook{folder: s.packagesPrefix()}
	// First of all: what changes after this is not what was looked at.
	var baseErr error
	l.base, baseErr = a.Git.Base(ctx, s.Repo.Root)
	if l.Git, err = a.Git.Status(ctx, s.Repo.Root); err != nil {
		return nil, err
	}
	l.NoRemote = l.Git.Remote == "" && l.Git.Upstream == ""
	if l.Blocked = syncBlocked(l.Git); l.Blocked != "" {
		return l, nil
	}
	if baseErr != nil {
		return nil, baseErr
	}
	if l.Blocked, err = a.Git.Blocked(ctx, s.Repo.Root, l.Git); err != nil {
		return nil, err
	}
	if l.Blocked != "" {
		return l, nil
	}
	if l.Files, err = a.syncFiles(ctx, s); err != nil {
		return nil, err
	}
	if err := a.syncSecrets(ctx, s, l.Files); err != nil {
		return nil, err
	}
	if l.Push, err = a.Git.Outgoing(ctx, s.Repo.Root); err != nil {
		return nil, err
	}
	if l.Earlier, err = a.earlierSecrets(ctx, s.Repo.Root, l.Push); err != nil {
		return nil, err
	}
	if l.Pull, err = a.Git.Incoming(ctx, s.Repo.Root); err != nil {
		return nil, err
	}
	return l, nil
}

// SyncDiff is the diff of one file of a look, at most max bytes of it; the bool says it was cut.
func (a App) SyncDiff(ctx context.Context, s *Snapshot, path string, max int) (_ string, cut bool, err error) {
	defer a.short(&err)
	return a.Git.Diff(ctx, s.Repo.Root, path, max)
}

// packagesPrefix is what the path of each package starts with in the repo: "" or "folder/".
func (s *Snapshot) packagesPrefix() string {
	rel, err := filepath.Rel(s.Repo.Root, s.Repo.PackagesDir)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel) + "/"
}

// syncFiles lists the changed files, not yet with their secrets.
func (a App) syncFiles(ctx context.Context, s *Snapshot) ([]SyncFile, error) {
	stats, err := a.Git.Changes(ctx, s.Repo.Root)
	if err != nil {
		return nil, err
	}
	prefix := s.packagesPrefix()
	var out []SyncFile
	for _, stat := range stats {
		f := SyncFile{Stat: stat}
		if rel, ok := strings.CutPrefix(stat.Path, prefix); ok {
			if name, _, inside := strings.Cut(rel, "/"); inside && !strings.HasPrefix(name, ".") {
				f.Package = name
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// inRepoWhy starts the importer's words for a file of the repo that it did look into.
const inRepoWhy = "it is already in the repo"

// syncSecrets marks the files that may be secrets, by the importer's rules. One that those rules
// leave out unread is marked too: git would commit it all the same.
func (a App) syncSecrets(ctx context.Context, s *Snapshot, files []SyncFile) error {
	// The importer does not go through links on the way.
	root := realFolder(s.Repo.Root)
	at := map[string]int{}
	var rels []string
	for i, f := range files {
		full := filepath.Join(root, filepath.FromSlash(f.Path))
		// Of a link git keeps only where it leads.
		if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		rel := strings.TrimPrefix(filepath.ToSlash(full), "/")
		switch path.Base(f.Path) {
		case ".gitignore", ".gitmodules", ".gitattributes": // the importer leaves them out
			var err error
			if files[i].Secret, err = secretAt(ctx, rel, full); err != nil {
				return err
			}
			continue
		}
		at[rel], rels = i, append(rels, rel)
	}
	if len(rels) == 0 {
		return nil
	}
	none := link.Package{Name: "none", Dir: filepath.Join(s.Repo.PackagesDir, ".andre-none")}
	look, err := importer.Look(ctx, importer.Source{Dir: "/"}, rels, none, nil,
		importer.Options{Home: a.Paths.Home, Root: s.Repo.PackagesDir, Whole: true})
	if err != nil {
		return err
	}
	for _, it := range look.Items {
		i, ok := at[it.Rel]
		if !ok {
			continue
		}
		files[i].Secret = it.Secret
		left := it.Verdict == importer.Refuse || it.Verdict == importer.Skip && !strings.HasPrefix(it.Why, inRepoWhy)
		if left && it.Secret == "" {
			files[i].Secret = "not checked: " + it.Why
		}
	}
	return nil
}

func secretAt(ctx context.Context, rel, path string) (string, error) {
	f, fi, err := openRegular(path)
	if err != nil {
		return "not checked: it cannot be read", ctx.Err()
	}
	defer f.Close()
	why, err := importer.SecretIn(ctx, rel, fi.Size(), f)
	if err != nil {
		return "not checked: it cannot be read", ctx.Err()
	}
	return why, nil
}

// versionSecrets remembers, for as long as the program runs, why a version in a commit may be a
// secret: by path and hash it never changes. The rules look at the name too.
var versionSecrets sync.Map

type versionKey struct{ path, hash string }

// earlierSecrets looks for secrets in what the commits bring, by the importer's rules.
func (a App) earlierSecrets(ctx context.Context, root string, commits []git.Commit) ([]EarlierSecret, error) {
	added, err := a.Git.Added(ctx, root, commits)
	if err != nil {
		return nil, err
	}
	var todo []git.Added
	var hashes []string
	for _, f := range added {
		if _, known := versionSecrets.Load(versionKey{f.Path, f.Hash}); !known {
			todo, hashes = append(todo, f), append(hashes, f.Hash)
		}
	}
	err = a.Git.Contents(ctx, root, hashes, func(i int, size int64, r io.Reader) error {
		why, err := importer.SecretIn(ctx, todo[i].Path, size, r)
		if err == nil {
			versionSecrets.Store(versionKey{todo[i].Path, todo[i].Hash}, why)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []EarlierSecret
	for _, f := range added {
		if why, _ := versionSecrets.Load(versionKey{f.Path, f.Hash}); why != "" {
			out = append(out, EarlierSecret{f.Commit, f.Path, why.(string)})
		}
	}
	return out, nil
}

// backupFolder is a folder for this run's backups that is not there yet. Who needs it makes it.
func (a App) backupFolder() string {
	base := filepath.Join(a.Paths.State, "backup", a.now().Format("2006-01-02T15-04-05"))
	dir := base
	for n := 2; exists(dir); n++ {
		dir = fmt.Sprintf("%s-%d", base, n)
	}
	return dir
}

// linkedFolders lists the folders of the home that hold a link into the repo.
func (s *Snapshot) linkedFolders() []string {
	var out []string
	for _, f := range s.scan.Files {
		switch f.State {
		case link.Linked:
			out = append(out, filepath.Dir(f.Target))
		case link.Folded:
			out = append(out, filepath.Dir(f.At))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// RememberLinks writes down, in andre's own state folder, where this machine has links that andre
// did not make: a package can leave the repo by a git pull, and then nothing else leads to them.
// It is for the next load only, so a problem with it is none for the caller.
func (a App) RememberLinks(s *Snapshot) {
	if s == nil || !s.SetUp {
		return
	}
	known, folders := link.Remembered(a.Paths.State), s.linkedFolders()
	if !slices.ContainsFunc(folders, func(dir string) bool { return !slices.Contains(known, dir) }) {
		return
	}
	unlock, err := a.lock(s.Repo.Root)
	if err != nil {
		return
	}
	defer unlock()
	link.Remember(a.Paths.State, folders)
}

// stillToPush fails when a commit waits to be pushed that the look does not have.
func (a App) stillToPush(ctx context.Context, root string, l *SyncLook) error {
	now, err := a.Git.Outgoing(ctx, root)
	if err != nil {
		return err
	}
	for _, c := range now {
		if !slices.Contains(l.Push, c) {
			return fmt.Errorf("%w: there is a new commit to push, %.7s %s. Nothing was committed or pushed", git.ErrChangedSince, c.Hash, c.Subject)
		}
	}
	return nil
}

// stillBased fails when the branch, its last commit or a git setting of its remotes is not as the
// look saw it.
func (a App) stillBased(ctx context.Context, root string, l *SyncLook) error {
	base, err := a.Git.Base(ctx, root)
	if err != nil {
		return err
	}
	if base != l.base {
		return fmt.Errorf("%w: the branch, its last commit or a git remote is not as it was. Nothing was committed or pushed", git.ErrChangedSince)
	}
	return nil
}

// Sync commits what the request's look has, pulls and pushes, then reads this machine again. When
// one of those files is not as in the look, or there is another commit to push, or the branch or
// its remotes changed, it does nothing and the error is git.ErrChangedSince.
func (a App) Sync(ctx context.Context, s *Snapshot, r SyncRequest) (rep SyncReport, err error) {
	defer a.short(&err)
	if err := s.ready(); err != nil {
		return rep, err
	}
	files, err := r.reviewed()
	if err != nil {
		return rep, err
	}
	cfg, unlock, err := a.begin(s)
	if err != nil {
		return rep, err
	}
	defer unlock()
	defer func() { a.logSync(s, cfg, rep, err) }()
	step := func(n SyncStep) {
		if rep.began && rep.Last == n {
			return
		}
		rep.Last, rep.began = n, true
		if r.OnStep != nil {
			r.OnStep(n)
		}
	}
	root := s.Repo.Root
	if err := a.stillToPush(ctx, root, r.Look); err != nil {
		return rep, err
	}
	if err := a.stillBased(ctx, root, r.Look); err != nil {
		return rep, err
	}
	// A pull can take away the last file of a package: then only this leads to its dead links.
	if err := link.Remember(a.Paths.State, s.linkedFolders()); err != nil {
		return rep, err
	}
	rep.SyncResult, err = a.Git.Sync(ctx, root, git.SyncOptions{Message: r.Message, Reviewed: files, Push: append([]git.Commit{}, r.Look.Push...), Backup: a.backupFolder(), OnStep: func(n git.Step) {
		step(map[git.Step]SyncStep{git.StepCommit: SyncCommit, git.StepFetch: SyncPull, git.StepRebase: SyncPull, git.StepPush: SyncPush}[n])
	}})
	if rep.Committed != "" {
		rep.Files = len(files)
	}
	if rep.Backup != "" {
		rep.Backup = a.Paths.Short(rep.Backup)
	}
	if err != nil {
		var conflict git.ConflictError
		if errors.As(err, &conflict) {
			rep.Resolve = a.resolveCommands(root, conflict)
		}
		if len(rep.Changed) == 0 {
			return rep, err
		}
	} else {
		step(SyncCheck)
	}
	// What was pulled stays, also when the push failed or was stopped: a cancel must not hide what
	// it did to the links, and the next sync would not see it.
	after, loadErr := a.Load(context.WithoutCancel(ctx))
	if loadErr != nil {
		text := "the sync is done, but this machine cannot be read"
		if err != nil {
			text = "this machine cannot be read after the pull"
		}
		loadErr = fmt.Errorf("%s: %w", text, loadErr)
		if len(rep.Changed) > 0 {
			loadErr = fmt.Errorf("%w\nFix it there, or fetch a repair once the remote has one:\n  git -C %s pull --rebase", loadErr, a.shellPath(root))
		}
		rep.Unread = a.ShortErr(loadErr)
		if err == nil {
			err = loadErr
		}
		return rep, err
	}
	rep.Snapshot = after
	if len(rep.Changed) > 0 {
		rep.Relink, rep.LinksErr = a.newLinks(s, after)
	}
	if err == nil && !r.Look.NoRemote { // without one nothing was sent
		a.noteSync(root, a.now())
	}
	return rep, err
}

// logSync writes a sync that committed, pulled or pushed something, or replaced files of the user
// with a backup. One that failed after the commit is partial: what it made stays. cfg is config.yml
// as the sync found it under the lock.
func (a App) logSync(s *Snapshot, cfg machine.Config, rep SyncReport, err error) {
	if rep.Committed == "" && rep.Pulled == 0 && rep.Pushed == 0 && rep.Backup == "" {
		return
	}
	c := &Change{Title: "Sync", was: cfg, now: cfg, repo: s.Repo.Root,
		logged: Activity{Do: "sync", Commit: rep.Committed, Pulled: rep.Pulled, Pushed: rep.Pushed}}
	var links link.Report
	if rep.Backup != "" { // files of the user that the pull replaced
		links.Backup = a.Paths.Expand(rep.Backup)
	}
	a.logChange(c, links, err != nil)
}

// reviewed lists what to commit. It is never nil: to git that means everything.
func (r SyncRequest) reviewed() ([]git.Stat, error) {
	if r.Look == nil {
		return nil, errors.New("look at the changes first")
	}
	if r.Look.Blocked != "" {
		return nil, errors.New(r.Look.Blocked)
	}
	files := []git.Stat{}
	var secrets []string
	for _, f := range r.Look.Files {
		if slices.Contains(r.Skip, f.Path) {
			continue
		}
		files = append(files, f.Stat)
		if f.Secret != "" {
			secrets = append(secrets, fmt.Sprintf("%s (%s)", f.Path, f.Secret))
		}
	}
	for _, p := range r.Skip {
		if !slices.ContainsFunc(r.Look.Files, func(f SyncFile) bool { return f.Path == p }) {
			return nil, fmt.Errorf("%s cannot be left out: it is not one of the changes", p)
		}
	}
	for _, e := range r.Look.Earlier {
		secrets = append(secrets, fmt.Sprintf("%s (%s)", e.Where(), e.Secret))
	}
	if len(secrets) > 0 && !r.SecretsOK {
		return nil, fmt.Errorf("%w: %s. Nothing was committed", importer.ErrSecret, list(secrets))
	}
	if len(files) > 0 && strings.TrimSpace(r.Message) == "" {
		return nil, errors.New("the commit needs a message")
	}
	return files, nil
}

// SameFiles reports whether two looks have the same files with the same content.
func (l *SyncLook) SameFiles(other *SyncLook) bool {
	return slices.EqualFunc(l.Files, other.Files, func(x, y SyncFile) bool { return x.Stat == y.Stat })
}

// SamePlace reports whether two looks start at the same commit and go to the same place.
func (l *SyncLook) SamePlace(other *SyncLook) bool { return l.base == other.base }

// SameToSend reports whether two looks have the same files and the same commits to push, and the
// same place to send them to.
func (l *SyncLook) SameToSend(other *SyncLook) bool {
	return l.SameFiles(other) && slices.Equal(l.Push, other.Push) && l.SamePlace(other)
}

// newLinks reports whether after needs a change of links that before did not need, and the error
// when nothing can say which.
func (a App) newLinks(before, after *Snapshot) (bool, error) {
	todo := func(s *Snapshot) (map[string]bool, error) {
		c, err := a.StowAll(s)
		if err != nil {
			return nil, err
		}
		out := map[string]bool{}
		for _, x := range c.Plan.Steps {
			out[fmt.Sprintf("%v\x00%s\x00%s", x.Kind, x.Source, x.Target)] = true
		}
		for _, x := range c.Plan.Conflicts {
			out[fmt.Sprintf("conflict\x00%s\x00%s", x.File.Source, x.File.Target)] = true
		}
		return out, nil
	}
	was, wasErr := todo(before)
	now, nowErr := todo(after)
	if nowErr != nil {
		if wasErr != nil && wasErr.Error() == nowErr.Error() {
			return false, nil
		}
		return true, nowErr
	}
	for x := range now {
		if !was[x] {
			return true, nil
		}
	}
	return false, nil
}

var safeWord = regexp.MustCompile(`^[\pL\pN_./~+@%:,=-]+$`)

// shellWord quotes a word for a shell when it needs that.
func shellWord(word string) string {
	if safeWord.MatchString(word) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// shellPath is a path for a command that people copy.
func (a App) shellPath(path string) string {
	if short := a.Paths.Short(path); safeWord.MatchString(short) {
		return short
	}
	return shellWord(path) // in quotes a shell leaves ~ as it is
}

func (a App) resolveCommands(root string, c git.ConflictError) []string {
	add := "git add"
	for _, f := range c.Files {
		add += " " + shellWord(f)
	}
	return []string{"cd " + a.shellPath(root), c.Pull, add, "git rebase --continue"}
}

// some is "1 file", "2 files".
func some(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// Done says what a sync without an error did.
func (r SyncReport) Done() string {
	var parts []string
	if r.Committed != "" {
		parts = append(parts, "committed "+some(r.Files, "file"))
	}
	if r.Pulled > 0 {
		parts = append(parts, "pulled "+some(r.Pulled, "commit"))
	}
	if r.Pushed > 0 {
		parts = append(parts, "pushed "+some(r.Pushed, "commit"))
	}
	text := strings.Join(parts, ", ") + "."
	switch {
	case len(parts) > 0:
		text = strings.ToUpper(text[:1]) + text[1:]
	case r.NoRemote:
		text = "Nothing to commit."
	default:
		text = "Nothing to send or fetch: the remote has the same."
	}
	if r.NoRemote {
		text += " There is no remote, so nothing was pushed."
	}
	if len(r.Submodules) > 0 {
		text += fmt.Sprintf(" The pull moved %s: run %s in the repo.", list(r.Submodules), git.UpdateSubmodules)
	}
	return text + r.backedUp()
}

// backedUp names the backup of what an earlier sync, stopped in its pull, had left in the files.
func (r SyncReport) backedUp() string {
	if r.Backup == "" {
		return ""
	}
	return fmt.Sprintf(" An earlier sync was stopped halfway: what was in %s then is in the backup %s.", list(r.BackedUp), r.Backup)
}

// Explain says what went wrong, how things stand now and what to do, a line each.
func (r SyncReport) Explain(err error) []string {
	out := r.explain(err)
	if r.Unread != nil && r.Last != SyncCheck { // else it is err
		out = append(append(out, ""), strings.Split(r.Unread.Error(), "\n")...)
	}
	if text := strings.TrimSpace(r.backedUp()); text != "" && !strings.Contains(strings.Join(out, "\n"), r.Backup) {
		out = append(out, text)
	}
	return out
}

func (r SyncReport) explain(err error) []string {
	var conflict git.ConflictError
	var removed git.RemovedError
	var gone git.BranchGoneError
	switch {
	case errors.As(err, &gone):
		return []string{fmt.Sprintf("Nothing was pushed: the branch %s is gone from %s. It was deleted or renamed there.", gone.Branch, gone.Remote),
			"", r.stands(), "", "If it was renamed, in the repo:", "  " + gone.Follow,
			"To make it again on the remote:", "  " + gone.Again, "", "Then sync again."}
	case errors.As(err, &removed):
		out := []string{"Nothing was pushed: someone removed these commits from the remote, and they are still here."}
		for _, c := range removed.Commits {
			out = append(out, fmt.Sprintf("  %.7s %s", c.Hash, c.Subject))
		}
		if r.Committed != "" || r.Pulled > 0 {
			out = append(out, "", r.stands())
		}
		out = append(out, putAside(removed.Open)...)
		return append(out, "", "To drop them here too, in the repo:", "  "+removed.Drop,
			"To keep them, look at them first, then:", "  "+removed.Keep, "", "Then sync again.")
	case errors.As(err, &conflict):
		out := []string{"Nothing was pushed: these files were changed here and on the remote."}
		for _, f := range conflict.Files {
			out = append(out, "  "+f)
		}
		where := r.stands()
		out = append(out, "", where)
		if where != standsBoth && r.Pulled == 0 {
			out = append(out, "Your files are as they were.")
		}
		out = append(out, putAside(conflict.Open)...)
		out = append(out, "", "To resolve it, in a terminal:")
		for i, c := range r.Resolve {
			if i == 2 {
				out = append(out, "  (edit the files: keep what you want between <<<<<<< and >>>>>>>)")
			}
			out = append(out, "  "+c)
		}
		return append(out, "", "Then sync again.")
	case errors.Is(err, context.Canceled) && r.Last == SyncPush:
		return []string{"Stopped during the push: it may have arrived. The next sync finds out.", r.stands()}
	case errors.Is(err, context.Canceled):
		return []string{"Stopped. Nothing was pushed.", r.stands()}
	case !r.began:
		return strings.Split(err.Error(), "\n")
	}
	return append(strings.Split(err.Error(), "\n"), r.stands())
}

// putAside says what to do about files that are not committed: git does not rebase over them.
func putAside(open []string) []string {
	if len(open) == 0 {
		return nil
	}
	out := []string{"", "These files are not committed. Commit them first, or put them aside with git stash:"}
	for _, f := range open {
		out = append(out, "  "+f)
	}
	return out
}

// standsBoth is what stands says when nothing was committed or pulled in this run.
const standsBoth = "Your files and commits are as they were."

// stands says where the user's work is after a sync that stopped.
func (r SyncReport) stands() string {
	pull := ""
	if r.Pulled > 0 {
		pull = fmt.Sprintf("The pull is done (%s). ", some(r.Pulled, "commit"))
	}
	switch {
	case r.Last == SyncCheck:
		return r.Done()
	case r.Committed != "":
		return pull + fmt.Sprintf("Your commit %.7s is safe here.", r.Committed)
	case pull != "":
		return pull + "Your commits are safe here."
	case !r.began || r.Last == SyncCommit:
		return "Nothing was committed: your changes are still in the files."
	}
	return standsBoth
}
