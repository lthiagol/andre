package importer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSecrets(t *testing.T) {
	// The tokens are put together here, so that no scanner takes this file for a leak.
	const v = "hunter2hunter2"
	long := strings.Repeat("a1B2", 10)
	upper := strings.Repeat("A1B2", 15)
	hex := strings.Repeat("0a1b", 16)
	for _, c := range []struct{ rel, text, want string }{
		{".ssh/id_ed25519", "x", "an SSH key by its name"},
		{".ssh/id_ed25519.pub", "ssh-ed25519 AAAA me", ""},
		{"notes/id_card", "x", ""},
		{"a/server.pem", "x", "a key or certificate by its name"},
		{"a/server.key", "x", "a key by its name"},
		{"a/pass.kdbx", "x\x00", "a password database"},
		{".env", "x", "an .env file"},
		{"app/.env.local", "x", "an .env file"},
		{".netrc", "x", "holds logins"},
		{".pgpass", "x", "holds database passwords"},
		{".aws/credentials", "x", "holds credentials"},
		{".aws/config", "region = x", ""},
		{".kube/config", "x", "holds cluster logins"},
		{".config/kube/config.d", "x", ""},
		{".docker/config.json", `{"auths":{"r":{"auth":"x"}}}`, "holds registry logins"},
		{".docker/config.json", `{"auths":{},"psFormat":"x"}`, ""},
		{".config/gh/hosts.yml", "x", "holds GitHub logins"},
		{".config/gh/config.yml", "x", ""},
		{".bash_history", "ls", "a history file: commands can hold passwords"},
		{"f", "a\n-----BEGIN OPENSSH PRIVATE KEY-----\n" + v, "line 2: a private key"}, // gitleaks:allow (made up)
		{"f", "-----BEGIN PUBLIC KEY-----", ""},
		{"f", "x AKIA" + "ABCDEFGHIJKLMNOP", "line 1: an AWS key"},
		{"f", "x ghp_" + long, "line 1: a GitHub token"},
		{"f", "x github_pat_" + long, "line 1: a GitHub token"},
		{"f", "x glpat-" + long, "line 1: a GitLab token"},
		{"f", "x xoxb-" + long, "line 1: a Slack token"},
		{"f", "x sk-" + long, "line 1: an API key"},
		{"f", "x AIza" + long[:35], "line 1: a Google API key"},
		{"f", "disk-" + long, ""},
		{"f", "\n\npassword = " + v, "line 3: a value for a password"},
		{"f", "export DB_PASSWORD='" + v + "' # x", "line 1: a value for a password"},
		{"f", "token: " + v, "line 1: a value for a token"},
		{"f", `{"api_key": "` + v + `", "a": 1}`, "line 1: a value for a api_key"},
		{"f", "//registry/:_authToken=" + v, "line 1: a value for a token"},
		{"f", "token=$TOKEN password=" + v, "line 1: a value for a password"},
		{"f", "password = short", ""},
		{"f", "password = $DB_PASSWORD", ""},
		{"f", "password=${DB_PASSWORD}", ""},
		{"f", "password=$(pass show db/main)", ""},
		{"f", `token = os.getenv("GITHUB_TOKEN")`, ""},
		{"f", "token: {{ .Values.token }}", ""},
		{"f", "password: <your password>", ""},
		{"f", "password: change-me", ""},
		{"f", "# the token: something you get from the site", ""},
		{"f", "max_tokens = 100000000", ""},
		{"f", "\x00password = " + v, ""},
		{"f", strings.Repeat("x\n", HeadSize/2) + "password = " + v, ""},
		{"f", strings.Repeat("x\n", HeadSize/2-20) + "password = " + v, fmt.Sprintf("line %d: a value for a password", HeadSize/2-19)},

		// Found by name.
		{".git-credentials", "x", "holds logins"},
		{".authinfo", "x", "holds logins"},
		{".vault-token", "x", "holds a token"},
		{".config/gcloud/credentials.db", "x\x00", "holds credentials"},
		{"a/cert.p12", "x\x00", "a key by its name"},
		{"a/cert.pfx", "x\x00", "a key by its name"},
		{"a/store.jks", "x\x00", "a key by its name"},
		{"a/key.ppk", "x", "a key by its name"},
		{".gnupg/secring.gpg", "x\x00", "a key by its name"},
		{"chromium/Default/Cookies", "x\x00", "a browser's cookies: they hold logins"},
		{"chromium/Default/Login Data", "x\x00", "a browser's passwords"},
		{"firefox/x.default/cookies.sqlite", "x\x00", "a browser's cookies: they hold logins"},
		{"firefox/x.default/key4.db", "x\x00", "a browser's key for its passwords"},
		{"keyrings/login.keyring", "x\x00", "a password database"},
		{".mylogin.cnf", "x\x00", "holds database passwords"},
		{".config/gcloud/access_tokens.db", "x\x00", "holds tokens"},
		{".secrets", "x", "holds secrets"},
		{"app/secrets.yml", "x", "holds secrets"},
		{"app/prod.env", "x", "an .env file"},
		{"app/cookies.lua", "x", ""},
		{"app/env", "x", ""},

		// Found by shape.
		{".config/sops/age/keys.txt", "# public key: age1x\nAGE-SECRET-" + "KEY-1" + upper[:58], "line 2: an age key"},
		{"f", "x sk_" + "live_" + long, "line 1: a Stripe key"},
		{"f", "x ASIA" + "ABCDEFGHIJKLMNOP", "line 1: an AWS key"},
		{"f", "x sk-" + strings.Repeat("a1b2", 8), "line 1: an API key"},
		{"f", "x\nhttps://me:" + v + "@example.com/x.git", "line 2: a password in an address"},
		{"f", "export DATABASE_URL=postgres://me:" + v + "@db/x", "line 1: a password in an address"},
		{"f", "Authorization: Bearer " + long, "line 1: a bearer token"},
		{"f", `curl -H "authorization: bearer ` + long + `"`, "line 1: a bearer token"},

		{"f", "x npm" + "_" + long, "line 1: an npm token"},
		{"f", "x pypi" + "-" + long, "line 1: a PyPI token"},
		{"f", "x hvs" + "." + long, "line 1: a Vault token"},
		{"f", "x glrt" + "-" + long, "line 1: a GitLab token"},
		{"f", "x dop_" + "v1_" + hex, "line 1: a DigitalOcean token"},
		{"f", "x SG" + "." + long[:22] + "." + long, "line 1: a SendGrid key"},
		{"f", "x ya29" + "." + long, "line 1: a Google token"},
		{"f", "x eyJ" + long + ".eyJ" + long + "." + long, "line 1: a web token"},
		{"f", "x https://hooks.slack" + ".com/services/T0A1B2C3/B0A1B2C3/" + long[:24], "line 1: a Slack webhook"},
		{"f", "x https://discord" + ".com/api/webhooks/123456789012345678/" + long, "line 1: a Discord webhook"},
		{"f", "x https://discordapp" + ".com/api/webhooks/123456789012345678/" + long, "line 1: a Discord webhook"},
		{"f", "https://hooks.slack" + ".com/services/T00000000/B00000000/" + strings.Repeat("X", 24), ""},
		{"f", "npm_config_registry_and_some_more_words_here", ""},
		{"f", "pypi-a-package-with-a-very-long-name-and-no-end", ""},

		// Found in a command.
		{"f", "alias x='curl -s -u me:" + v + " https://example.com'", "line 1: a password in a command"}, // gitleaks:allow (made up)
		{"f", `curl --user "me:` + v + `" https://example.com`, "line 1: a password in a command"},        // gitleaks:allow (made up)
		{"f", "curl -u me:$PASS https://a; curl -su me:" + v, "line 1: a password in a command"},
		{"f", "curl -u me:" + v + " https://a; curl -u me:$PASS", "line 1: a password in a command"},
		{"f", "alias x='sshpass -p " + v + " ssh me@host'", "line 1: a password in a command"},
		{"f", "sshpass -p '$uperSecret1' ssh me@host", "line 1: a password in a command"},
		{"f", "alias x='mysql -u me -p" + v + " db'", "line 1: a password in a command"},
		{"f", "mysqldump -p'" + v + "' db", "line 1: a password in a command"},
		{"f", `curl -u "$USER:$PASSWORD" https://example.com:8080/a_long_path`, ""},
		{"f", "curl -u me https://example.com:8080/a_long_path", ""},
		{"f", "curl --user-agent mozilla:compatible", ""},
		{"f", `sshpass -p "$(pass show host)" ssh me@host`, ""},
		{"f", "sshpass -f ~/.host ssh -p 2222 me@host.example.com", ""},
		{"f", "mysql -u me -p database_name", ""},
		{"f", "docker run --name mysql -p3306:3306 mysql", ""},

		// Found by the name of the setting.
		{"f", "export MYSQL_PWD=" + v, "line 1: a value for a pwd"},
		{"f", "DB_PWD=" + v, "line 1: a value for a pwd"},
		{"f", "ENCRYPTION_KEY=" + hex, "line 1: a value for a key"},
		{"f", "SIGNING_KEY=" + long, "line 1: a value for a key"},
		{"f", "set -gx SIGNING_KEY " + long, "line 1: a value for a key"},
		{"f", "STORAGE_ACCOUNT_KEY=" + long + "==", "line 1: a value for a key"},
		{"f", `X="AccountName=me;AccountKey=` + long + `==;EndpointSuffix=x"`, "line 1: a value for a accountkey"},
		{"f", `cache_key = "x password=` + v + `"`, "line 1: a value for a password"},
		{"f", `	psk="` + v + `"`, "line 1: a value for a psk"},
		{"f", "wpa_psk=" + v, "line 1: a value for a psk"},
		{"interfaces", "iface wlan0 inet dhcp\n  wpa-psk " + v, "line 2: a value for a psk"},
		{"wg0.conf", "PresharedKey = " + long + "=", "line 1: a value for a presharedkey"},
		{"f", "credential = " + v, "line 1: a value for a credential"},
		{"f", "credentials = " + v, "line 1: a value for a credentials"},
		{"f", "set -gx OPENAI_API_KEY " + v, "line 1: a value for a api_key"},
		{"f", "  set -g -x GH_TOKEN '" + v + "' # x", "line 1: a value for a token"},
		{"f", "setenv DB_PASS " + v, "line 1: a value for a pass"},
		{".msmtprc", "account x\npassword " + v, "line 2: a value for a password"},
		{".fetchmailrc", "poll mail.x proto imap user \"me\" password \"" + v + "\" ssl", "line 1: a value for a password"},
		{".fetchmailrc", "  user 'me' there with password '" + v + "'", "line 1: a value for a password"},
		{"logins", "machine mail.x login me password " + v + " port 993", "line 1: a value for a password"},
		{".config/rclone/rclone.conf", "pass = " + v, "line 1: a value for a pass"},
		{".muttrc", `set imap_pass = "` + v + `"`, "line 1: a value for a pass"},
		{"f", "DB_PASS=" + v, "line 1: a value for a pass"},
		{".npmrc", "//registry/:_auth=" + v, "line 1: a value for a _auth"},
		{"kube.yml", "    client-key-data: " + long, "line 1: a value for a client-key-data"},
		{"f", "X_TOKEN='abc(def)ghijk'", "line 1: a value for a token"},
		{"f", "X_PASSWORD='$uperSecret1'", "line 1: a value for a password"},
		{"f", `X_PASSWORD="abc(def)ghijk"`, "line 1: a value for a password"},
		{"f", `password = "ab\"cdefghijk"`, "line 1: a value for a password"},
		{"f", `password = "!Qaz2wsx3edc"`, "line 1: a value for a password"},
		{"f", "secret = /9j4AAQSkZJRg", "line 1: a value for a secret"},
		{"f", "token = eyJ" + "hbGciOi.eyJzdWIiOi.abcdefghij", "line 1: a value for a token"},
		{"f", "logins[token]=" + v, "line 1: a value for a token"},
		{"f", "token = " + strings.Repeat("abcdefghij", 4), "line 1: a value for a token"},

		// Found after something that is no secret.
		{"f", `"${GH_TOKEN:-$GITHUB_TOKEN}" password=` + v, "line 1: a value for a password"},
		{"f", `api_key = { password = "` + v + `" }`, "line 1: a value for a password"},
		{"f", "token = https://example.com/?token=" + v, "line 1: a value for a token"},
		{"f", `read -p "Password: " x; password="` + v + `"`, "line 1: a value for a password"},

		// Names that are no secret, and values that are none.
		{"f", "PWD=" + v, ""},
		{"f", "MY_PWD=$PWD OLDPWD=" + v, ""},
		{"f", "key_mgmt=wpa-psk disabled=0 priority=10", ""},
		{"f", "ENCRYPTION_KEY=" + long[:19], ""},
		{"f", "sort_key = the_name_of_some_column", ""},
		{"f", "cache_key = 123456789012345678901234", ""},
		{"f", `cache_key = "v1 of the cache for 3 machines"`, ""},
		{"f", "public_key = " + long, ""},
		{"f", `credentials: "same-origin"`, ""},
		{"f", `"token": "#ff8800aa"`, ""},
		{"f", "secret=./secret.txt", ""},
		{"f", "secret=../files/secret1.txt", ""},
		{"f", `api_key = "not-needed"`, ""},
		{"f", `api_key = "lm-studio"`, ""},
		{"f", `api_key = "sk-no-key-required"`, ""},
		{"f", "postgres://postgres:postgres@localhost", ""},
		{"f", "password = keyring:github/me", ""},
		{"f", "password = keychain:github/me", ""},
		{"f", `password = "@keyring"`, ""},

		// Ordinary config.
		{"f", `export GH_TOKEN="${GH_TOKEN:-$GITHUB_TOKEN}"`, ""},
		{"f", `gh auth "${GH_TOKEN:-$GITHUB_TOKEN}"`, ""},
		{"f", "token=$HOME/.token", ""},
		{"f", "password: '${DB_PASSWORD}'", ""},
		{"f", `export OPENAI_API_KEY="$(op read op://x/y/z)"`, ""},
		{"f", "set -gx OPENAI_API_KEY (op read op://x/y/z)", ""},
		{"f", `read -s -p "Password: " password`, ""},
		{"f", `echo "Token: $token"`, ""},
		{"f", `printf 'token: %s\n' "$token"`, ""},
		{"f", "//registry/:_authToken=${NPM_TOKEN}", ""},
		{"f", "api_key = vim.env.OPENAI_API_KEY", ""},
		{"f", "api_key = vim.env.OPENAI_API_KEY,", ""},
		{"f", `api_key = "OPENAI_API_KEY"`, ""},
		{"f", `api_key = "cmd:op read op://x/y/z"`, ""},
		{"f", `api_key = { "op", "read", "op://x/y/z" }`, ""},
		{"f", "password = config.password", ""},
		{"f", "connect(password=config.password)", ""},
		{"f", `["@lsp.type.token"] = { link = "Identifier" }`, ""},
		{"f", "-- password: something you type", ""},
		{"f", "; password: something you type", ""},
		{"f", `" password: something you type`, ""},
		{"f", `"token": "string.quoted"`, ""},
		{"f", "secret = palette.lavender", ""},
		{"f", "private_key = ~/.ssh/id_ed25519", ""},
		{"f", "private_key = /run/secrets/key", ""},
		{"f", `api_key = "{env:GITHUB_TOKEN}"`, ""},
		{"f", `api_key = "env:GITHUB_TOKEN"`, ""},
		{"f", `api_key = "file:~/.token"`, ""},
		{"f", `password = "!pass show github"`, ""},
		{"f", "# get a token: https://example.com/settings", ""},
		{"f", ".sk-fading-circle-container-main {}", ""},
		{"f", "bypass = " + v, ""},
		{"f", "https://example.com:8080/a@b", ""},
		{"f", "https://user:password@example.com", ""},
		{"f", `"https://$USER:$PASS@example.com"`, ""},
		{"f", `-H "Authorization: Bearer $GITHUB_TOKEN"`, ""},
		{"f", "password required pam_unix.so", ""},
		{"f", "Token::from_string(x)", ""},
		{"f", "'--password-file=[The file with the password]:FILE:_files'", ""},
	} {
		p := newPlace(t)
		write(t, filepath.Join(p.home, c.rel), c.text)
		pre := p.look(t, c.rel)
		if len(pre.Items) != 1 || pre.Items[0].Verdict != ToCopy {
			t.Fatalf("%s: %v", c.rel, told(pre))
		}
		got := pre.Items[0].Secret
		if got != c.want {
			t.Errorf("%s %.60q: secret %q, want %q", c.rel, c.text, got, c.want)
		}
		if strings.Contains(got, v) || strings.Contains(got, long[:8]) {
			t.Errorf("%s: the value is in %q", c.rel, got)
		}
		if _, err := p.copy(pre); (err != nil) != (c.want != "") {
			t.Errorf("%s: copy without a yes: %v", c.rel, err)
		} else if err != nil && (strings.Contains(err.Error(), v) || strings.Contains(err.Error(), long[:8])) {
			t.Errorf("%s: the value is in the error", c.rel)
		}
	}
}

func TestSecretBehindALink(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, ".ssh/id_x"), "plain")
	symlink(t, ".ssh/id_x", filepath.Join(p.home, "mine"))
	if got := p.look(t, "mine").Items[0].Secret; got != "an SSH key by its name" {
		t.Errorf("secret = %q", got)
	}
}

func TestDockerLoginsBehindALink(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, ".docker/config.json"), `{"auths":{"r":{"auth":"x"}}}`)
	symlink(t, ".docker/config.json", filepath.Join(p.home, ".dockercfg"))
	if got := p.look(t, ".dockercfg").Items[0].Secret; got != "holds registry logins" {
		t.Errorf("secret = %q", got)
	}
}

// oneLine is a text of the most that is searched, without a line break.
func oneLine(part string) []byte {
	return []byte(strings.Repeat(part, HeadSize/len(part)))
}

func TestSecretIsFastOnOneLongLine(t *testing.T) {
	for _, part := range []string{
		`{"token":"a"},`, `{"token":"string","foreground":"ce9178"},`, "token", "token=a ", "token ", "${token:", `token="`,
		"sk-", "://", "://a:", "bearer ", "password=$(", "-----BEGIN ", "set ", "api_key={",
		"curl ", "curl -u ", "curl -u a:", "sshpass -p ", "sshpass -a ", "mysql -p", "mysql ", "x_key=", "x_key=a1 ", "x_pwd=a ",
		"psk=a ", "credentials=a ", "eyJ", "eyJaaaaaaaaaaa.a", "SG.", "npm_", "pypi-", "hooks.slack.com/services/", "discord.com/api/webhooks/1",
	} {
		start := time.Now()
		why, err := secret(t.Context(), "f", oneLine(part))
		if err != nil || why != "" {
			t.Errorf("%q: %q, %v", part, why, err)
		}
		// Wide on purpose: a slow CI runner needs about a second, a search that goes back over the line far more than this.
		if took := time.Since(start); took > 10*time.Second {
			t.Errorf("%q took %v", part, took)
		}
	}
}

// cancelling is cancelled once it was asked left times.
type cancelling struct {
	context.Context
	left int
	at   time.Time
}

func (c *cancelling) Err() error {
	if c.left--; c.left > 0 {
		return nil
	}
	if c.at.IsZero() {
		c.at = time.Now()
	}
	return context.Canceled
}

func TestSecretStopsWhenCancelled(t *testing.T) {
	for name, text := range map[string][]byte{
		"many lines":  []byte(strings.Repeat("token\n", 10_000)),
		"one line":    oneLine(`{"token":"a"},`),
		"many shapes": oneLine("sk-x "),
	} {
		ctx := &cancelling{Context: t.Context(), left: 1000}
		why, err := secret(ctx, "f", text)
		if why != "" || !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %q, %v", name, why, err)
		}
		if took := time.Since(ctx.at); ctx.at.IsZero() || took > 100*time.Millisecond {
			t.Errorf("%s: cancelled at %v, came back after %v", name, ctx.at, took)
		}
		if ctx.left != 0 {
			t.Errorf("%s: went on %d times after the cancel", name, -ctx.left)
		}
	}
}

func TestLookStopsInsideAFile(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, "f"), string(oneLine(`{"token":"a"},`)))
	ctx := &cancelling{Context: t.Context(), left: 1000}
	if pre, err := Look(ctx, p.src, []string{"f"}, p.pkg, p.all, p.o); pre != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("%v, error %v", pre, err)
	}
	if took := time.Since(ctx.at); took > 100*time.Millisecond {
		t.Errorf("came back after %v", took)
	}
}

// testKey is put together here, so that no scanner takes this file for a leak.
const testKey = "-----BEGIN OPENSSH " + "PRIVATE KEY-----"

func TestSecretInSearchesTheWholeFile(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1B2", 10)
	password := `"password": "hunter2hunter2"`
	lines := strings.Repeat("x\n", 150_000)
	for _, c := range []struct{ name, text, want string }{
		{"empty", "", ""},
		{"nothing", lines, ""},
		{"after the head", lines + testKey + "\n", "line 150001: a private key"},
		{"in the last line", lines + password, "line 150001: a value for a password"},
		{"binary", "\x00\x01\x02" + testKey, "a private key"},
		{"binary, far", "\x00" + lines + " " + token, "a GitHub token"},
		{"binary only far on", lines + "\x00 " + token, "a GitHub token"},
		{"binary, a text of a program", "\x00://%s:%s@ ://user:hunter2hunter2@x password=hunter2hunter2 bearer hunter2hunter2hunter2", ""},
	} {
		if got, err := SecretIn(t.Context(), "f", int64(len(c.text)), strings.NewReader(c.text)); got != c.want || err != nil {
			t.Errorf("%s: %q, %v, want %q", c.name, got, err, c.want)
		}
	}
	// Wherever the end of a piece cuts it, in a long line and in short ones.
	for _, fill := range []string{"-", "-\n"} {
		for at := HeadSize - 60; at < HeadSize+5; at++ {
			text := strings.Repeat(fill, at/len(fill)) + " " + password + strings.Repeat(fill, 5000)
			if got, err := SecretIn(t.Context(), "f", int64(len(text)), strings.NewReader(text)); !strings.HasSuffix(got, "a value for a password") || err != nil {
				t.Fatalf("%q at %d: %q, %v", fill, at, got, err)
			}
		}
	}
}

// endless gives the same byte n times.
type endless struct{ n int }

func (e *endless) Read(p []byte) (int, error) {
	if e.n == 0 {
		return 0, io.EOF
	}
	n := min(e.n, len(p))
	for i := range n {
		p[i] = "x\n"[i%2]
	}
	e.n -= n
	return n, nil
}

func TestSecretInSaysWhatIsTooLarge(t *testing.T) {
	const want = "too large to check: only files up to 32 MB are"
	for _, c := range []struct {
		size, real int
		want       string
	}{{wholeSize, wholeSize, ""}, {wholeSize + 1, 0, want}, {5, wholeSize + 1, want}} {
		if got, err := SecretIn(t.Context(), "f", int64(c.size), &endless{c.real}); got != c.want || err != nil {
			t.Errorf("%d bytes: %q, %v, want %q", c.size, got, err, c.want)
		}
	}
	if got, _ := SecretIn(t.Context(), "a/x.pem", wholeSize+1, &endless{0}); got != "a key or certificate by its name" {
		t.Errorf("the name says nothing: %q", got)
	}
	ctx := &cancelling{Context: t.Context(), left: 20}
	if got, err := SecretIn(ctx, "f", wholeSize, &endless{wholeSize}); got != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %q, %v", got, err)
	}
}

// TestLookSearchesAChosenFileWhole: what only comes along with a folder is searched at the start.
func TestLookSearchesAChosenFileWhole(t *testing.T) {
	p := newPlace(t)
	write(t, filepath.Join(p.home, "d/big"), strings.Repeat("x\n", HeadSize)+testKey)
	secretOf := func(chosen string) string { return p.look(t, chosen).Items[0].Secret }
	if got := secretOf("d/big"); got != "" {
		t.Errorf("without Whole: %q", got)
	}
	p.o.Whole = true
	if got, want := secretOf("d/big"), fmt.Sprintf("line %d: a private key", HeadSize+1); got != want {
		t.Errorf("chosen: %q, want %q", got, want)
	}
	if got := secretOf("d"); got != "" {
		t.Errorf("in a folder: %q", got)
	}
}
