package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
)

// junkNames is every name that is left out when it comes along with a folder.
var junkNames = []struct {
	pattern string
	folder  bool
	what    string
}{
	{".DS_Store", false, "junk: Finder's own file"},
	{"*.swp", false, "junk: an editor's swap file"},
	{"*~", false, "junk: an editor's backup file"},
	{"*.sock", false, "junk: a socket"},
	{"*.log", false, "junk: a log"},
	{".*_history", false, "junk: a history file"},
	{".lesshst", false, "junk: a history file"},
	{".git", true, "junk: a git folder"},
	{"node_modules", true, "junk: installed packages"},
	{"__pycache__", true, "junk: a cache folder"},
	{".cache", true, "junk: a cache folder"},
	{"cache", true, "junk: a cache folder"},
	{"Cache", true, "junk: a cache folder"},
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

// junkOnTheWay says what junk a file is or is in: it is there only because it was chosen by name.
func junkOnTheWay(rel string) string {
	names := strings.Split(rel, "/")
	for i, name := range names {
		if what := junk(name, i < len(names)-1); what != "" {
			return what
		}
	}
	return ""
}

const (
	// HeadSize is how much of a file is searched for secrets when a whole home is looked at, and the
	// size of the pieces in which a whole file is.
	HeadSize = 256 << 10
	// overlap is how much of a line that is longer than a piece is searched again with the next one:
	// more than any secret with its name.
	overlap = 4 << 10
	// wholeSize is the size above which no file is searched whole.
	wholeSize = 32 << 20
)

func readHead(path string) ([]byte, error) {
	f, _, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, HeadSize))
}

// SecretIn says why what r holds, size bytes for a file at rel, may be a secret, or "". It
// searches all of it, and never repeats anything from it. More than 32 MB is not searched, and
// that is the reason then.
func SecretIn(ctx context.Context, rel string, size int64, r io.Reader) (string, error) {
	// One more than is needed, to see that it goes on.
	r = io.LimitReader(reader{ctx, r}, wholeSize+1)
	buf := make([]byte, HeadSize)
	n, err := io.ReadFull(r, buf)
	if err != nil && !ends(err) {
		return "", err
	}
	if why := secretName(rel, buf[:n]); why != "" {
		return why, nil
	}
	tooLarge := fmt.Sprintf("too large to check: only files up to %d MB are", wholeSize>>20)
	if size > wholeSize {
		return tooLarge, nil
	}
	for line, all, binary := 1, n, false; ; {
		last := ends(err)
		binary = binary || bytes.IndexByte(buf[:n], 0) >= 0
		// The rest of the last line waits for what follows it.
		done := n
		if !last {
			done = bytes.LastIndexByte(buf[:n], '\n') + 1
		}
		text := buf[:done]
		if done == 0 {
			text, done = buf[:n], n-overlap
		}
		why, scanErr := scan(ctx, text, line, binary)
		if why != "" || scanErr != nil || last {
			return why, scanErr
		}
		line += bytes.Count(buf[:done], []byte("\n"))
		kept := copy(buf, buf[done:n])
		var more int
		more, err = io.ReadFull(r, buf[kept:])
		if err != nil && !ends(err) {
			return "", err
		}
		n, all = kept+more, all+more
		if all > wholeSize { // it grew, or size was wrong
			return tooLarge, nil
		}
	}
}

// ends reports whether io.ReadFull came to the end.
func ends(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }

// secretInFile is SecretIn for the file at path.
func secretInFile(ctx context.Context, rel, path string) (string, error) {
	f, fi, err := openRegular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return SecretIn(ctx, rel, fi.Size(), f)
}

// secret says why a file may be a secret by its name and its head, or "". The only error is ctx's.
func secret(ctx context.Context, rel string, head []byte) (string, error) {
	if why := secretName(rel, head); why != "" {
		return why, nil
	}
	return scan(ctx, head, 1, bytes.IndexByte(head, 0) >= 0)
}

// scan looks for the first secret in the lines of a text, of which the first is line n. In a
// binary file it only looks for keys and tokens that show by themselves.
func scan(ctx context.Context, b []byte, n int, binary bool) (string, error) {
	text, low := string(b), lower(b)
	words := secretWords
	if binary {
		words = keyWords
	}
	// Where each word is next: most files have none of them, and most lines of the others neither.
	next := make([]int, len(words))
	for i, w := range words {
		next[i] = indexFrom(low, w, 0)
	}
	for counted := 0; ; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		at := slices.Min(next)
		if at == len(low) {
			return "", nil
		}
		start, end := strings.LastIndexByte(low[:at], '\n')+1, indexFrom(low, "\n", at)
		n += strings.Count(low[counted:start], "\n")
		counted = start
		what, err := secretLine(ctx, strings.TrimRight(text[start:end], "\r"), strings.TrimRight(low[start:end], "\r"), binary)
		if err != nil {
			return "", err
		}
		if what != "" && binary { // it has no lines
			return what, nil
		}
		if what != "" {
			return fmt.Sprintf("line %d: %s", n, what), nil
		}
		for i, w := range words {
			if next[i] < end {
				next[i] = indexFrom(low, w, end)
			}
		}
	}
}

// lower changes only ASCII, so that a place in the result is the same place in the text.
func lower(b []byte) string {
	low := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		low[i] = c
	}
	return string(low)
}

// indexFrom is where word is in s, not before from, or the length of s.
func indexFrom(s, word string, from int) int {
	if i := strings.Index(s[from:], word); i >= 0 {
		return from + i
	}
	return len(s)
}

// secretNames are patterns for the end of a path: as many names as the pattern has.
var secretNames = []struct{ pattern, what string }{
	{"*.pem", "a key or certificate by its name"},
	{"*.key", "a key by its name"},
	{"*.p12", "a key by its name"},
	{"*.pfx", "a key by its name"},
	{"*.jks", "a key by its name"},
	{"*.ppk", "a key by its name"},
	{"secring.gpg", "a key by its name"},
	{"*.kdbx", "a password database"},
	{".env", "an .env file"},
	{".env.*", "an .env file"},
	{"*.env", "an .env file"},
	{".secrets", "holds secrets"},
	{"secrets.*", "holds secrets"},
	{".netrc", "holds logins"},
	{".authinfo", "holds logins"},
	{".git-credentials", "holds logins"},
	{".vault-token", "holds a token"},
	{".pgpass", "holds database passwords"},
	{"credentials", "holds credentials"},
	{"credentials.*", "holds credentials"},
	{"access_tokens.db", "holds tokens"},
	{".mylogin.cnf", "holds database passwords"},
	{"*.keyring", "a password database"},
	{"key4.db", "a browser's key for its passwords"},
	{"Login Data", "a browser's passwords"},
	{"Cookies", "a browser's cookies: they hold logins"},
	{"cookies.sqlite", "a browser's cookies: they hold logins"},
	{".kube/config", "holds cluster logins"},
	{"gh/hosts.yml", "holds GitHub logins"},
	{"*history", "a history file: commands can hold passwords"},
}

func secretName(rel string, head []byte) string {
	names := strings.Split(rel, "/")
	base := names[len(names)-1]
	if strings.HasPrefix(base, "id_") && !strings.HasSuffix(base, ".pub") && strings.Contains("/"+rel, "/.ssh/") {
		return "an SSH key by its name"
	}
	if strings.HasSuffix("/"+rel, "/.docker/config.json") && dockerLogins(head) {
		return "holds registry logins"
	}
	for _, s := range secretNames {
		last := names[max(0, len(names)-1-strings.Count(s.pattern, "/")):]
		if ok, _ := path.Match(s.pattern, strings.Join(last, "/")); ok {
			return s.what
		}
	}
	return ""
}

func dockerLogins(head []byte) bool {
	var c struct {
		Auths map[string]json.RawMessage `json:"auths"`
	}
	if err := json.Unmarshal(head, &c); err != nil {
		return bytes.Contains(head, []byte(`"auths"`))
	}
	return len(c.Auths) > 0
}

// shape is a secret that shows without a name before it.
type shape struct {
	word   string         // in lower case; the expression is tried only where it is
	re     *regexp.Regexp // from the word on
	inWord bool           // it may follow a letter or a digit
	inText bool           // not in a binary file: a program has texts that look like it
	real   func(m []string) bool
	what   string
}

var (
	awsKey      = regexp.MustCompile(`^(AKIA|ASIA)[0-9A-Z]{16}\b`)
	githubToken = regexp.MustCompile(`^gh[pousr]_[A-Za-z0-9]{30}`)
	stripeKey   = regexp.MustCompile(`^[rs]k_live_[A-Za-z0-9]{10}`)
	discordHook = regexp.MustCompile(`^discord(?:app)?\.com/api/webhooks/\d+/([A-Za-z0-9_-]{20,100})`)
)

var secretShapes = []shape{
	{word: "-----begin ", re: regexp.MustCompile(`^-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`), inWord: true, what: "a private key"},
	{word: "age-secret-key-1", re: regexp.MustCompile(`^AGE-SECRET-KEY-1[0-9A-Z]{20}`), what: "an age key"},
	{word: "akia", re: awsKey, what: "an AWS key"},
	{word: "asia", re: awsKey, what: "an AWS key"},
	{word: "ghp_", re: githubToken, what: "a GitHub token"},
	{word: "gho_", re: githubToken, what: "a GitHub token"},
	{word: "ghu_", re: githubToken, what: "a GitHub token"},
	{word: "ghs_", re: githubToken, what: "a GitHub token"},
	{word: "ghr_", re: githubToken, what: "a GitHub token"},
	{word: "github_pat_", re: regexp.MustCompile(`^github_pat_[A-Za-z0-9_]{22}`), what: "a GitHub token"},
	{word: "glpat-", re: regexp.MustCompile(`^glpat-[A-Za-z0-9_-]{20}`), what: "a GitLab token"},
	{word: "xox", re: regexp.MustCompile(`^xox[baprs]-[A-Za-z0-9-]{10}`), what: "a Slack token"},
	{word: "sk-", re: regexp.MustCompile(`^sk-([A-Za-z0-9_-]{20,100})`), real: apiKey, what: "an API key"},
	{word: "sk_live_", re: stripeKey, what: "a Stripe key"},
	{word: "rk_live_", re: stripeKey, what: "a Stripe key"},
	{word: "aiza", re: regexp.MustCompile(`^AIza[0-9A-Za-z_-]{35}`), what: "a Google API key"},
	{word: "npm_", re: regexp.MustCompile(`^npm_[A-Za-z0-9]{36}`), what: "an npm token"},
	{word: "pypi-", re: regexp.MustCompile(`^pypi-([A-Za-z0-9_-]{40,100})`), real: apiKey, what: "a PyPI token"},
	{word: "hvs.", re: regexp.MustCompile(`^hvs\.([A-Za-z0-9_-]{24,100})`), real: apiKey, what: "a Vault token"},
	{word: "glrt-", re: regexp.MustCompile(`^glrt-[A-Za-z0-9_-]{20}`), what: "a GitLab token"},
	{word: "dop_v1_", re: regexp.MustCompile(`^dop_v1_[0-9a-f]{40}`), what: "a DigitalOcean token"},
	{word: "sg.", re: regexp.MustCompile(`^SG\.[A-Za-z0-9_-]{16,64}\.[A-Za-z0-9_-]{16}`), what: "a SendGrid key"},
	{word: "ya29.", re: regexp.MustCompile(`^ya29\.[A-Za-z0-9_-]{20}`), what: "a Google token"},
	{word: "eyj", re: regexp.MustCompile(`^eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10}`), what: "a web token"},
	{word: "hooks.slack.com/services/", re: regexp.MustCompile(`^hooks\.slack\.com/services/\w+/\w+/(\w{16,100})`), real: literal, what: "a Slack webhook"},
	{word: "discord.com/api/webhooks/", re: discordHook, real: literal, what: "a Discord webhook"},
	{word: "discordapp.com/api/webhooks/", re: discordHook, real: literal, what: "a Discord webhook"},
	{word: "://", re: regexp.MustCompile(`^://([^\s/:@"'<>]*):([^\s/@"'<>]+)@`), inWord: true, inText: true, real: ownPassword, what: "a password in an address"},
	{word: "bearer", re: regexp.MustCompile(`^(?i:bearer)\s+["']?([A-Za-z0-9._~+/=-]{16,})`), inText: true, real: literal, what: "a bearer token"},
}

// apiKey tells a key from a CSS class like sk-fading-circle: it has digits, and capitals or one
// long run without a dash.
func apiKey(m []string) bool {
	return strings.ContainsAny(m[1], "0123456789") &&
		(strings.ContainsAny(m[1], "ABCDEFGHIJKLMNOPQRSTUVWXYZ") || !strings.ContainsAny(m[1], "-_"))
}

func literal(m []string) bool { return !reference(m[1], '"') && !placeholder.MatchString(m[1]) }

// ownPassword leaves out postgres:postgres and the like, the open door of a local server.
func ownPassword(m []string) bool { return m[1] != m[2] && literal(m[1:]) }

// commands are programs that take a password as an argument: its quote and the password.
var commands = []struct {
	word string // in lower case; the expression is tried only on a line with it
	re   *regexp.Regexp
}{
	// FindAll goes on after each match, so the first one in a line has to be the nearest.
	{"curl", regexp.MustCompile(`\bcurl\s(?:.*?\s)??(?:-[A-Za-z]*u\s*|--user[\s=]\s*)(["']?)[^\s:"']+:([^\s"']+)`)},
	{"sshpass", regexp.MustCompile(`\bsshpass\s+(?:-\S+\s+)*?-p\s*(["']?)([^\s"']+)`)},
	// Not only digits and colons: those are the ports of a docker run.
	{"mysql", regexp.MustCompile(`\bmysql(?:dump|admin)?\s(?:.*?\s)??-p(["']?)([\d:]*[^\s"'\d:][^\s"']*)`)},
}

func secretCommand(line, low string) bool {
	for _, c := range commands {
		if !strings.Contains(low, c.word) {
			continue
		}
		for _, m := range c.re.FindAllStringSubmatch(line, -1) {
			quote := byte('"') // without one it is no code either
			if m[1] != "" {
				quote = m[1][0]
			}
			if len(m[2]) >= shortest && !reference(m[2], quote) && !placeholder.MatchString(m[2]) {
				return true
			}
		}
	}
	return false
}

// settingWords are the words without which no line has a setting for a secret.
var settingWords = []string{
	"pass", "secret", "token", "_auth", "client-key-data",
	"api_key", "api-key", "apikey", "access_key", "access-key", "accesskey", "private_key", "private-key", "privatekey",
	"_pwd", "psk", "preshared", "pre-shared", "pre_shared", "credential", "_key", "accountkey",
}

var secretWords = func() []string {
	words := slices.Clone(settingWords)
	for _, s := range secretShapes {
		words = append(words, s.word)
	}
	for _, c := range commands {
		words = append(words, c.word)
	}
	return words
}()

// keyWords are those that count in a binary file.
var keyWords = func() []string {
	var words []string
	for _, s := range secretShapes {
		if !s.inText {
			words = append(words, s.word)
		}
	}
	return words
}()

const (
	// shortest is the length from which a value counts as a secret.
	shortest = 8
	// longest is how much of a value is looked at, so that the time stays in line with the text.
	longest = 512
	// shortestKey is the same as shortest for a name that only ends in "key".
	shortestKey = 20
)

func secretLine(ctx context.Context, line, low string, binary bool) (string, error) {
	for _, s := range secretShapes {
		if binary && s.inText {
			continue
		}
		for at := indexFrom(low, s.word, 0); at < len(low); at = indexFrom(low, s.word, at+len(s.word)) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if !s.inWord && at > 0 && wordByte(line[at-1]) {
				continue
			}
			if m := s.re.FindStringSubmatch(line[at:min(len(line), at+longest)]); m != nil && (s.real == nil || s.real(m)) {
				return s.what, nil
			}
		}
	}
	if binary {
		return "", nil
	}
	if secretCommand(line, low) {
		return "a password in a command", nil
	}
	for _, w := range settingWords {
		if strings.Contains(low, w) {
			return secretSetting(ctx, line, low)
		}
	}
	return "", nil
}

func wordByte(c byte) bool {
	return c == '_' || '0' <= c && c <= '9' || 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z'
}

// secretKeys is a name for a secret, in lower case.
const secretKeys = `(password|passwd|passphrase|pass|pwd|secret|token|_auth|client-key-data|psk|credentials?|` +
	`(?:api|access|secret|private|pre[_-]?shared)[_-]?key|_key|accountkey)`

// anyKey reports whether a name is that of any key: a cache or a table has one too.
func anyKey(name string) bool { return name == "_key" || name == "accountkey" }

func valueFor(name string) string {
	if name == "_key" {
		name = "key"
	}
	return "a value for a " + name
}

var (
	// setting is a name for a secret and what stands between it and its value. "]:" is no setting:
	// zsh completions have it after a description.
	setting = regexp.MustCompile(secretKeys + `["']?(?:\]\s*=|\s*(?::=|=>|=|:))(\s*)`)
	// shellSet is fish's and csh's way to set a variable, without a "=".
	shellSet = regexp.MustCompile(`^\s*(?:set|setenv)\s+(?:-\S+\s+)*[\w@]*?` + secretKeys + `\s+`)
	// machineLogin is a line of .netrc or .fetchmailrc, and login one with nothing after the password.
	machineLogin = regexp.MustCompile(`^\s*(?:machine|poll)\s.*?\s(password)\s+`)
	// wifi is a line of Debian's network/interfaces.
	wifi  = regexp.MustCompile(`^\s*wpa-(psk)\s+`)
	login = regexp.MustCompile(`^\s*(?:(?:default\s+)?(?:login|user|username)\s+\S+\s+(?:(?:there|with|has|is)\s+)*)?(password)\s+`)
)

func secretSetting(ctx context.Context, line, low string) (string, error) {
	comment := isComment(line)
	for _, re := range []*regexp.Regexp{shellSet, machineLogin, wifi, login} {
		start := low[:min(len(low), longest)]
		m := re.FindStringSubmatchIndex(start)
		if m == nil || m[1] == len(start) || !wholeKey(low, m[2], m[3]) {
			continue
		}
		v, quote, end := value(line[m[1]:], false)
		if rest := strings.TrimSpace(line[m[1]+end:]); re == login && rest != "" && rest[0] != '#' {
			continue
		}
		if isSecret(low[m[2]:m[3]], v, quote, comment) {
			return valueFor(low[m[2]:m[3]]), nil
		}
	}
	for at := 0; ; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		m := setting.FindStringSubmatchIndex(low[at:])
		if m == nil {
			return "", nil
		}
		from, to, start, spaced := at+m[2], at+m[3], at+m[1], m[5] > m[4]
		at = start
		if start == len(line) {
			return "", nil
		}
		if !wholeKey(low, from, to) {
			continue
		}
		if open := variableAt(line, from); open >= 0 {
			at = max(start, open+variableEnd(line[open:]))
			continue
		}
		// A comparison or a path like Token::new, not a setting.
		if !spaced && strings.IndexByte("=~:", line[start]) >= 0 && line[start-1] != '>' {
			continue
		}
		v, quote, end := value(line[start:], spaced)
		if isSecret(low[from:to], v, quote, comment) {
			return valueFor(low[from:to]), nil
		}
		// What follows any key may be a text with a setting in it.
		if !anyKey(low[from:to]) {
			at = start + end
		}
	}
}

// wholeKey reports whether the name at from is more than the end of a word like bypass, OLDPWD or
// public_key.
func wholeKey(low string, from, to int) bool {
	switch low[from:to] {
	case "pass", "_auth", "psk":
		return from == 0 || low[from-1] == '_' || !wordByte(low[from-1])
	case "pwd":
		return from > 0 && low[from-1] == '_'
	case "_key":
		return !strings.HasSuffix(low[:from], "public") && !strings.HasSuffix(low[:from], "pub")
	}
	return true
}

// variableAt is where the ${ of the name around at is, or -1.
func variableAt(line string, at int) int {
	first := at
	for first > 0 && at-first < longest && wordByte(line[first-1]) {
		first--
	}
	if strings.HasSuffix(line[:first], "${") {
		return first - 2
	}
	return -1
}

// variableEnd is the length of the ${...} at the start of the text, with those inside it.
func variableEnd(text string) int {
	text = text[:min(len(text), longest)]
	depth := 0
	for i := range len(text) {
		switch text[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
	}
	return len(text)
}

// isComment reports whether a line is one in a shell, C, Lua, an ini file or Vim.
func isComment(line string) bool {
	line = strings.TrimSpace(line[:min(len(line), longest)])
	for _, mark := range []string{"#", "//", "--", ";"} {
		if strings.HasPrefix(line, mark) {
			return true
		}
	}
	// A quote that is closed again starts a string, as in JSON.
	return strings.HasPrefix(line, `"`) && strings.Count(line, `"`)%2 == 1
}

// value cuts the value out of the text after "name =", with its quote, and says where to go on.
// Without a space there, as in a shell, it ends at the first one.
func value(text string, spaced bool) (v string, quote byte, next int) {
	text = text[:min(len(text), longest)]
	if text == "" {
		return "", 0, 0
	}
	if q := text[0]; q == '"' || q == '\'' {
		end, closed := 1, false
		for ; end < len(text); end++ {
			if closed = text[end] == q; closed {
				break
			}
			if text[end] == '\\' && q == '"' {
				end++
			}
		}
		end = min(end, len(text))
		v = text[1:end]
		// The quote ends a prompt that the name is in: "Password: " password.
		if strings.HasPrefix(v, " ") || !closed && len(text) < longest && strings.Contains(v, " ") {
			return "", 0, 1
		}
		if n := inside(v, q); n > 0 {
			return v, q, 1 + n
		}
		if closed {
			end++
		}
		return v, q, end
	}
	v = text
	if at := strings.IndexAny(v, " \t"); !spaced && at >= 0 && !strings.HasPrefix(v, "$(") {
		v = v[:at]
	}
	for _, stop := range []string{" #", ", ", "; "} {
		v, _, _ = strings.Cut(v, stop)
	}
	v = strings.TrimRight(v, " \t,;")
	if n := inside(v, 0); n > 0 {
		return v, 0, n
	}
	if at := strings.IndexAny(v, " \t"); at >= 0 {
		return v, 0, at
	}
	return v, 0, len(v)
}

// inside is how much of a value to pass when more settings can follow in it: a whole variable, or
// only the start of a command, a table or an address. It is 0 for any other value.
func inside(v string, quote byte) int {
	switch {
	case strings.HasPrefix(v, "http://"), strings.HasPrefix(v, "https://"):
		return strings.Index(v, "://") + 3
	case strings.HasPrefix(v, "{"):
		return 1
	case quote == '\'':
		return 0
	case strings.HasPrefix(v, "${"):
		return variableEnd(v)
	case strings.HasPrefix(v, "$("):
		return 2
	case strings.HasPrefix(v, "`"):
		return 1
	}
	return len(variable.FindString(v))
}

var (
	variable = regexp.MustCompile(`^\$[A-Za-z_]\w*`)
	// expanded is a value that the shell fills in: a variable or a command. Not in single quotes.
	expanded = regexp.MustCompile("^(\\$[A-Za-z_{(]|`)")
	// elsewhere is a value that says where the secret is: a template, a path, a command, an address,
	// a keyring or the NAME of a variable. A colour is no secret either.
	elsewhere = regexp.MustCompile(`^(%\w+%|%\(.*|%[-\d.]*[a-z](\W.*)?|\{.*\}|<.*>|~/.*|\.\.?/.*|#[0-9A-Fa-f]{3,8}|@keyring|/[A-Za-z][a-z_.-]*(/.*)?|` +
		`![A-Za-z_./~-]+(\s.*)?|(cmd|env|file|keyring|keychain):.*|(op|https?)://.*|[A-Z][A-Z0-9]*(_[A-Z0-9]+)+)$`)
	// code is a value without quotes that a program works out: a call, a field, a table.
	code = regexp.MustCompile(`^([A-Za-z_][\w.:]*[(\[](.*[)\]].*|["'].*)|` + field + `(\.` + field + `)+([\s)\]},;].*)?|\{.*|\([a-z][\w./-]*([ )].*)?)$`)
	// words are what a theme or a text has after "token" and "secret".
	words = regexp.MustCompile(`^[A-Za-z]{1,20}([ ._-]+[A-Za-z]{1,20})*\.*$`)
	// template is a whole ${NAME}: config files have it in single quotes too, for the app to fill in.
	template = regexp.MustCompile(`^\$\{[A-Za-z_]\w*\}$`)
	// placeholder is a value that waits for a real one, or that a local model gets for a key.
	placeholder = regexp.MustCompile(`(?i)^(x+|\*+|\.+|your[-_ ].*|change[-_ ]?(me|this)|placeholder|redacted|pass|password|token|secret|undefined|required|optional|disabled|` +
		`not[-_ ]needed|lm[-_ ]?studio|(sk-)?no-key-required)$`)
)

// field is a name with a digit or two at most: more of them make a token with dots in it.
const field = `[A-Za-z_]+\d{0,2}[A-Za-z_]*`

// reference reports whether a value names the secret instead of holding it.
func reference(v string, quote byte) bool {
	return elsewhere.MatchString(v) || template.MatchString(v) || quote != '\'' && expanded.MatchString(v) || quote == 0 && code.MatchString(v)
}

func isSecret(name, v string, quote byte, comment bool) bool {
	switch {
	case len(v) < shortest:
		return false
	case strings.HasPrefix(v, "eyJ"): // a JSON web token looks like a field or like words
		return true
	case reference(v, quote), placeholder.MatchString(v):
		return false
	case comment && strings.Contains(v, " "): // prose
		return false
	case anyKey(name):
		return len(v) >= shortestKey && !strings.ContainsAny(v, " \t") && strings.ContainsAny(v, "0123456789") &&
			strings.ContainsAny(lower([]byte(v)), "abcdefghijklmnopqrstuvwxyz")
	case name == "token", name == "secret", strings.HasPrefix(name, "credential"):
		return !words.MatchString(v)
	}
	return true
}
