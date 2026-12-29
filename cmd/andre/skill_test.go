package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// skillRun runs andre with HOME as its only environment and returns the exit code and both outputs.
func skillRun(home string, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, strings.NewReader(""), &out, &errOut, func(k string) string {
		if k == "HOME" {
			return home
		}
		return ""
	})
	return code, out.String(), errOut.String()
}

// skillListing is listing without andre's own state folder, which a change writes to: the log, and
// the lock. Whether that is written is checked in skill_log_test.go.
func skillListing(t *testing.T, home string) string {
	t.Helper()
	var keep []string
	for _, line := range strings.SplitAfter(listing(t, home), "\n") {
		if !strings.HasPrefix(line, ".local") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "")
}

// codeSpan is what is between two backticks.
var codeSpan = regexp.MustCompile("`([^`]*)`")

func codeSpans(text string) []string {
	var out []string
	for _, m := range codeSpan.FindAllStringSubmatch(text, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestSkillGuidePrinted(t *testing.T) {
	for _, args := range [][]string{{"skill"}, {"skill", "--json"}, {"--json", "skill"}, {"--skill"}, {"-skill", "--json"}} {
		code, out, errOut := skillRun("", args...)
		if code != 0 || out != skillGuide || errOut != "" {
			t.Errorf("%q: exit %d, err %q, and the output is the guide: %v", args, code, errOut, out == skillGuide)
		}
	}
}

func TestSkillGuideNamesEveryCommand(t *testing.T) {
	named := map[string]bool{}
	for _, s := range codeSpans(skillGuide) {
		if fields := strings.Fields(s); len(fields) >= 2 && fields[0] == "andre" {
			named[fields[1]] = true
		}
	}
	commands := (&cli{}).commands()
	for name := range commands {
		if name != "" && !named[name] {
			t.Errorf("the guide does not name andre %s", name)
		}
	}
	for name := range named {
		_, ok := commands[name]
		if !ok && name != "help" && !strings.HasPrefix(name, "-") {
			t.Errorf("the guide names andre %s, which is not a command", name)
		}
	}
}

func TestSkillGuideFlagsExist(t *testing.T) {
	checked := 0
	for _, s := range codeSpans(skillGuide) {
		for _, word := range strings.Fields(s) {
			word = strings.Trim(word, "[]")
			if !strings.HasPrefix(word, "-") || word == "--" {
				continue
			}
			flag, _, _ := strings.Cut(word, "=")
			checked++
			if !strings.Contains(help, flag) {
				t.Errorf("the guide names %s, which the help does not show", flag)
			}
		}
	}
	if checked < 10 {
		t.Errorf("only %d flags in the guide: the test looks at the wrong text", checked)
	}
}

// jsonTags adds the json names of t and of the structs it holds.
func jsonTags(t reflect.Type, into map[string]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && name != "-" {
			into[name] = true
		}
		jsonTags(f.Type, into)
	}
}

func TestSkillGuideAnswerFields(t *testing.T) {
	_, section, ok := strings.Cut(skillGuide, "## Reading the answer\n")
	if !ok {
		t.Fatal("the guide has no Reading the answer section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	fields := map[string]bool{}
	jsonTags(reflect.TypeOf(statusOut{}), fields)
	jsonTags(reflect.TypeOf(changeOut{}), fields)
	jsonTags(reflect.TypeOf(syncOut{}), fields)
	jsonTags(reflect.TypeOf(logOut{}), fields)
	jsonTags(reflect.TypeOf(packagesOut{}), fields)
	jsonTags(reflect.TypeOf(packageShowOut{}), fields)
	jsonTags(reflect.TypeOf(profilesOut{}), fields)
	jsonTags(reflect.TypeOf(profileShowOut{}), fields)
	jsonTags(reflect.TypeOf(filesOut{}), fields)
	jsonTags(reflect.TypeOf(diffOut{}), fields)
	jsonTags(reflect.TypeOf(importOut{}), fields)
	jsonTags(reflect.TypeOf(localOut{}), fields)
	// Not fields: the values the guide quotes (the answer of secret, the empty here), flags and commands.
	values := []string{"mine", `""`}
	commands := (&cli{}).commands()
	checked := 0
	for _, s := range codeSpans(section) {
		if _, isCommand := commands[s]; strings.HasPrefix(s, "-") || strings.HasPrefix(s, "andre ") || isCommand || slices.Contains(values, s) {
			continue
		}
		checked++
		if !fields[s] {
			t.Errorf("the guide names %q in the answer, which is no json field", s)
		}
	}
	if checked < 20 {
		t.Errorf("only %d fields in the answer: the test looks at the wrong text", checked)
	}
}

func TestHelpNamesLog(t *testing.T) {
	if want := "  andre log [id] [-n count]    changes made here, newest first; an id shows one\n"; !strings.Contains(help, want) {
		t.Errorf("the help has no line %q", want)
	}
}

func TestHelpNamesSkill(t *testing.T) {
	if want := "  andre skill [install]        the guide for agents; install adds a skill file\n"; !strings.Contains(help, want) {
		t.Errorf("the help has no line %q", want)
	}
}

func quoted(s string) string { return strconv.Quote(s) }

// Test cases of install: what is in the home first, what andre is run with, and what it
// does. A case with want set changes the home to that listing; otherwise the home stays as it was.
func TestSkillInstall(t *testing.T) {
	const claudeSkill = "~/.claude/skills/andre/SKILL.md"
	old := skillMark + "\nan older text\n"
	tree := func(lines ...string) string { return strings.Join(lines, "\n") + "\n" }
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, home string)
		args  []string
		code  int
		out   string // stdout
		err   string // the start of stderr
		want  string // the listing of the home after, when it changes
	}{
		{name: "fresh", args: []string{"skill", "install"}, out: "Wrote " + claudeSkill + "\n",
			want: tree("./", ".claude/", ".claude/skills/", ".claude/skills/andre/", ".claude/skills/andre/SKILL.md "+quoted(skillText))},
		{name: "agents folder, when claude has none", setup: mkdirs(".agents/skills"), args: []string{"skill", "install"},
			out:  "Wrote ~/.agents/skills/andre/SKILL.md\n",
			want: tree("./", ".agents/", ".agents/skills/", ".agents/skills/andre/", ".agents/skills/andre/SKILL.md "+quoted(skillText))},
		{name: "claude folder wins over agents", setup: mkdirs(".agents/skills", ".claude/skills"), args: []string{"skill", "install"},
			out:  "Wrote " + claudeSkill + "\n",
			want: tree("./", ".agents/", ".agents/skills/", ".claude/", ".claude/skills/", ".claude/skills/andre/", ".claude/skills/andre/SKILL.md "+quoted(skillText))},
		{name: "named folder in the home", args: []string{"skill", "install", "~/custom"}, out: "Wrote ~/custom/andre/SKILL.md\n",
			want: tree("./", "custom/", "custom/andre/", "custom/andre/SKILL.md "+quoted(skillText))},
		{name: "already there", setup: write(claudeSkill, skillText), args: []string{"skill", "install"},
			out: "Already there: " + claudeSkill + "\n"},
		{name: "a file that is not ours is kept", setup: write(claudeSkill, "mine\n"), args: []string{"skill", "install"},
			code: 2, err: "andre: " + claudeSkill + " is not written by andre"},
		{name: "a link at the file is kept", setup: linkTo(claudeSkill, "/nowhere/else"), args: []string{"skill", "install"},
			code: 2, err: "andre: " + claudeSkill + " is a link"},
		{name: "a folder at the file is kept", setup: mkdirs(claudeSkill), args: []string{"skill", "install"},
			code: 2, err: "andre: " + claudeSkill + " is a folder"},
		{name: "the andre folder is a file", setup: write("~/.claude/skills/andre", "x\n"), args: []string{"skill", "install"},
			code: 2, err: "andre: ~/.claude/skills/andre is not a folder"},
		{name: "the skills folder is a file", setup: write("~/.claude/skills", "x\n"), args: []string{"skill", "install"},
			code: 2, err: "andre: ~/.claude/skills is not a folder"},
		{name: "an unknown flag", args: []string{"skill", "install", "--nope"},
			code: 2, err: "andre skill: flag provided but not defined: -nope"},
		{name: "two folders", args: []string{"skill", "install", "a", "b"}, code: 2, err: "usage: andre skill install"},
		{name: "flags first", args: []string{"skill", "--dry-run", "install"}, out: "Would write " + claudeSkill + "\n"},
		{name: "a skills folder that leads nowhere", setup: linkTo(".claude/skills", "/nowhere/else"), args: []string{"skill", "install", "--dry-run"},
			code: 2, err: "andre: ~/.claude/skills is a link that leads nowhere"},
		{name: "a folder above that leads nowhere", setup: linkTo(".claude", "/nowhere/else"), args: []string{"skill", "install", "--dry-run"},
			code: 2, err: "andre: ~/.claude is a link that leads nowhere"},
		{name: "help", args: []string{"skill", "--help"}, out: help},
		{name: "not install", args: []string{"skill", "nope"}, code: 2, err: "usage: andre skill install"},
		{name: "dry run, fresh", args: []string{"skill", "install", "--dry-run"}, out: "Would write " + claudeSkill + "\n"},
		{name: "dry run, older one of ours", setup: write(claudeSkill, old), args: []string{"skill", "install", "--dry-run"},
			out: "Would replace " + claudeSkill + "\n"},
		{name: "dry run, already there", setup: write(claudeSkill, skillText), args: []string{"skill", "install", "--dry-run"},
			out: "Already there: " + claudeSkill + "\n"},
		{name: "dry run, not ours", setup: write(claudeSkill, "mine\n"), args: []string{"skill", "install", "--dry-run"},
			code: 2, err: "andre: " + claudeSkill + " is not written by andre"},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			if c.setup != nil {
				c.setup(t, home)
			}
			before := skillListing(t, home)
			code, out, errOut := skillRun(home, c.args...)
			if code != c.code || out != c.out || !strings.HasPrefix(errOut, c.err) || (c.err == "") != (errOut == "") {
				t.Fatalf("exit %d, out %q, err %q; want exit %d, out %q, err starting %q", code, out, errOut, c.code, c.out, c.err)
			}
			after := skillListing(t, home)
			if c.want == "" && after != before {
				t.Errorf("the home changed:\nbefore\n%s\nafter\n%s", before, after)
			}
			if c.want != "" && after != c.want {
				t.Errorf("the home after:\n%s\nwant\n%s", after, c.want)
			}
		})
	}
}

// resolved is a fresh folder with its real path, so the paths andre shows match the ones it reads.
func resolved(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return home
}

// mkdirs makes folders in the home, at paths relative to it or starting with ~/.
func mkdirs(paths ...string) func(*testing.T, string) {
	return func(t *testing.T, home string) {
		for _, p := range paths {
			if err := os.MkdirAll(filepath.Join(home, strings.TrimPrefix(p, "~/")), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// write makes a file at path in the home, with its folders.
func write(path, text string) func(*testing.T, string) {
	return func(t *testing.T, home string) {
		p := filepath.Join(home, strings.TrimPrefix(path, "~/"))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// linkTo makes a link at path in the home, to target.
func linkTo(path, target string) func(*testing.T, string) {
	return func(t *testing.T, home string) {
		p := filepath.Join(home, strings.TrimPrefix(path, "~/"))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSkillInstallModes: the file is 0644 and the folders it makes are 0755.
func TestSkillInstallModes(t *testing.T) {
	home := t.TempDir()
	if code, _, _ := skillRun(home, "skill", "install"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, p := range []string{".claude", ".claude/skills", ".claude/skills/andre"} {
		fi, err := os.Stat(filepath.Join(home, p))
		if err != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v, %v", p, fi, err)
		}
	}
	fi, err := os.Stat(filepath.Join(home, ".claude/skills/andre/SKILL.md"))
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Errorf("SKILL.md: %v, %v", fi, err)
	}
}

// TestSkillInstallNamedFolder: a folder named on the command line may be anywhere, and a link
// into a git repo is followed there, as the user chose it.
func TestSkillInstallNamedFolder(t *testing.T) {
	home, elsewhere := t.TempDir(), t.TempDir()
	code, out, errOut := skillRun(home, "skill", "install", elsewhere)
	want := filepath.Join(elsewhere, "andre", "SKILL.md")
	if code != 0 || out != "Wrote "+want+"\n" || errOut != "" {
		t.Errorf("exit %d, out %q, err %q", code, out, errOut)
	}
	if data, err := os.ReadFile(want); err != nil || string(data) != skillText {
		t.Errorf("the file: %q, %v", data, err)
	}
}

// TestSkillInstallThroughLinks: a link to a folder that is not a repo is followed; a link into a
// git repo is refused unless the folder is named.
func TestSkillInstallThroughLinks(t *testing.T) {
	setup := func(t *testing.T) string {
		home := resolved(t)
		mkdirs("dots/.git", "dots/skills", "plain", ".claude")(t, home)
		linkTo(".claude/skills", filepath.Join(home, "dots/skills"))(t, home)
		return home
	}
	t.Run("refused into a repo", func(t *testing.T) {
		home := setup(t)
		before := listing(t, home)
		code, out, errOut := skillRun(home, "skill", "install")
		if code != 2 || out != "" || errOut != "andre: ~/.claude/skills is a link into the git repo ~/dots: name the folder on the command line to allow it\n" {
			t.Errorf("exit %d, out %q, err %q", code, out, errOut)
		}
		if after := listing(t, home); after != before {
			t.Errorf("the home changed:\n%s", after)
		}
	})
	t.Run("refused when a folder above is the link", func(t *testing.T) {
		for _, mark := range []string{"dots/.git/HEAD", "dots/andre.yml"} {
			home := resolved(t)
			write("~/"+mark, "x\n")(t, home)
			mkdirs("dots/claude")(t, home)
			linkTo(".claude", filepath.Join(home, "dots/claude"))(t, home)
			before := listing(t, home)
			code, _, errOut := skillRun(home, "skill", "install")
			if code != 2 || errOut != "andre: ~/.claude is a link into the git repo ~/dots: name the folder on the command line to allow it\n" || listing(t, home) != before {
				t.Errorf("%s: exit %d, err %q", mark, code, errOut)
			}
		}
	})
	t.Run("named folder goes through the link", func(t *testing.T) {
		home := setup(t)
		code, out, _ := skillRun(home, "skill", "install", "~/.claude/skills")
		if _, err := os.Stat(filepath.Join(home, "dots/skills/andre/SKILL.md")); code != 0 || out != "Wrote ~/.claude/skills/andre/SKILL.md\n" || err != nil {
			t.Errorf("exit %d, out %q, %v", code, out, err)
		}
	})
	t.Run("a link to a folder that is not a repo is followed", func(t *testing.T) {
		home := resolved(t)
		mkdirs("plain", ".claude")(t, home)
		linkTo(".claude/skills", filepath.Join(home, "plain"))(t, home)
		code, out, _ := skillRun(home, "skill", "install")
		if _, err := os.Stat(filepath.Join(home, "plain/andre/SKILL.md")); code != 0 || out != "Wrote ~/.claude/skills/andre/SKILL.md\n" || err != nil {
			t.Errorf("exit %d, out %q, %v", code, out, err)
		}
	})
	t.Run("the andre folder is a link into a repo", func(t *testing.T) {
		home := resolved(t)
		mkdirs("dots/.git", "dots/andre", ".claude/skills")(t, home)
		linkTo(".claude/skills/andre", filepath.Join(home, "dots/andre"))(t, home)
		code, out, errOut := skillRun(home, "skill", "install")
		if code != 2 || out != "" || errOut != "andre: ~/.claude/skills/andre is a link into the git repo ~/dots: name the folder on the command line to allow it\n" {
			t.Errorf("exit %d, out %q, err %q", code, out, errOut)
		}
	})
}

// An older file of ours can have notes of the user in it: it goes to the backup.
func TestSkillInstallBacksUpWhatItReplaces(t *testing.T) {
	home := resolved(t)
	target, old := filepath.Join(home, ".claude/skills/andre/SKILL.md"), skillMark+"\nMY NOTES\n"
	write("~/.claude/skills/andre/SKILL.md", old)(t, home)
	code, out, errOut := skillRun(home, "skill", "install")
	backups, _ := filepath.Glob(filepath.Join(home, ".local/state/andre/backup/*/SKILL.md"))
	if code != 0 || errOut != "" || len(backups) != 1 {
		t.Fatalf("exit %d, out %q, err %q, backups %q", code, out, errOut, backups)
	}
	if want := "Backup: ~" + strings.TrimPrefix(backups[0], home) + "\nWrote ~/.claude/skills/andre/SKILL.md\n"; out != want {
		t.Errorf("out %q, want %q", out, want)
	}
	saved, _ := os.ReadFile(backups[0])
	now, _ := os.ReadFile(target)
	if string(saved) != old || string(now) != skillText {
		t.Errorf("saved %q, now %q", saved, now)
	}
}

// What came or changed after the check stays.
func TestWriteSkillKeepsWhatCameSince(t *testing.T) {
	dir := t.TempDir()
	target, backup := filepath.Join(dir, "SKILL.md"), filepath.Join(dir, "backup")
	for p, text := range map[string]string{target: "new of the user\n", backup: "as it was\n"} {
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range []string{"", backup} {
		err := writeSkill(target, b)
		data, _ := os.ReadFile(target)
		left, _ := filepath.Glob(filepath.Join(dir, "*.tmp"))
		if err == nil || string(data) != "new of the user\n" || len(left) != 0 {
			t.Errorf("backup %q: %v, %q, left %q", b, err, data, left)
		}
	}
}

func TestSkillInstallJSON(t *testing.T) {
	const claudeSkill = "/.claude/skills/andre/SKILL.md"
	for _, c := range []struct {
		name  string
		setup func(*testing.T, string)
		args  []string
		code  int
		want  map[string]any
	}{
		{"written", nil, []string{"skill", "install", "--json"}, 0,
			map[string]any{"schema": 1.0, "command": "skill", "exit": 0.0, "warnings": []any{}, "path": claudeSkill, "action": "write", "written": true, "backup": ""}},
		{"dry run", nil, []string{"skill", "install", "--dry-run", "--json"}, 0,
			map[string]any{"schema": 1.0, "command": "skill", "exit": 0.0, "warnings": []any{}, "path": claudeSkill, "action": "write", "written": false, "backup": ""}},
		{"older one of ours", write("~/.claude/skills/andre/SKILL.md", "old\n"+skillMark+"\n"), []string{"skill", "install", "--dry-run", "--json"}, 0,
			map[string]any{"schema": 1.0, "command": "skill", "exit": 0.0, "warnings": []any{}, "path": claudeSkill, "action": "replace", "written": false, "backup": ""}},
		{"already there", write("~/.claude/skills/andre/SKILL.md", skillText), []string{"skill", "install", "--json"}, 0,
			map[string]any{"schema": 1.0, "command": "skill", "exit": 0.0, "warnings": []any{}, "path": claudeSkill, "action": "none", "written": false, "backup": ""}},
		{"refused", write("~/.claude/skills/andre/SKILL.md", "mine\n"), []string{"skill", "install", "--json"}, 2,
			map[string]any{"schema": 1.0, "command": "skill", "exit": 2.0, "error": "~/.claude/skills/andre/SKILL.md is not written by andre: move it away or remove it, andre does not overwrite it", "warnings": []any{}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			if c.setup != nil {
				c.setup(t, home)
			}
			code, out, errOut := skillRun(home, c.args...)
			var got map[string]any
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("stdout is not one object: %q: %v", out, err)
			}
			if c.want["path"] != nil {
				c.want["path"] = home + c.want["path"].(string)
			}
			if code != c.code || !reflect.DeepEqual(got, c.want) {
				t.Errorf("exit %d, err %q, object %v; want exit %d and %v", code, errOut, got, c.code, c.want)
			}
		})
	}
}
