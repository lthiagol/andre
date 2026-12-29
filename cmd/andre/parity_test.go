package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// parity is each action of the interface, by the word on its button, and the command that does the
// same, with the flags it needs. "" is an action that is only about the interface: it closes a
// dialog, marks a row or opens a screen.
var parity = map[string]string{
	"Apply":              "stow --yes",
	"Cancel":             "",
	"Close":              "",
	"Stay":               "",
	"Stop":               "", // ctrl+c
	"Use":                "use",
	"Choose":             "",
	"Plan again":         "",
	"Stow":               "stow",
	"Stow all":           "stow",
	"Use here":           "stow",
	"Finish":             "fix",
	"Unstow":             "unstow",
	"Unlink":             "unstow",
	"Remove the links":   "unstow",
	"Leave copies":       "unstow --copy",
	"Forget":             "unstow",
	"Resolve":            "stow --conflicts",
	"Keep":               "keep",
	"Choose profile":     "use",
	"Keep repo":          "stow --conflicts",
	"Keep mine":          "stow --conflicts",
	"Skip":               "stow --conflicts",
	"New":                "package new",
	"Create":             "init",
	"Clone":              "init --clone",
	"Open":               "init",
	"Rename":             "package rename",
	"Delete":             "package delete",
	"Edit":               "profile edit",
	"Save":               "profile edit",
	"Drop changes":       "",
	"Mark":               "",
	"Unmark":             "",
	"Filter":             "",
	"Add files":          "import",
	"Import":             "import",
	"Move to…":           "move --to",
	"Take out":           "take-out",
	"Choose package":     "import --to",
	"Sync":               "sync",
	"Diff":               "diff",
	"Files":              "files",
	"Leave out":          "sync --leave-out",
	"Include":            "",
	"Message":            "sync -m",
	"Use message":        "sync -m",
	"Leave them out":     "sync --leave-out",
	"Commit them (y)":    "sync --allow-secrets",
	"Put it in the repo": "stow --allow-secrets",
}

// TestEveryActionHasACommand fails when the interface gets an action that parity does not have: give
// it a command, or say there that it is only about the interface.
func TestEveryActionHasACommand(t *testing.T) {
	words := actionWords(t)
	if len(words) < 40 {
		t.Fatalf("only %d actions found in internal/ui/actions.go", len(words))
	}
	commands := (&cli{}).commands()
	for _, word := range words {
		command, ok := parity[word]
		if !ok {
			t.Errorf("the interface can %q, and parity has no command for it", word)
			continue
		}
		for i, part := range strings.Fields(command) {
			if _, known := commands[part]; i == 0 && !known {
				t.Errorf("%q: there is no command %s", word, part)
			}
			if strings.HasPrefix(part, "-") && !strings.Contains(help, part) {
				t.Errorf("%q: the help has no flag %s", word, part)
			}
		}
		if sub := strings.Fields(command); len(sub) > 1 && !strings.HasPrefix(sub[1], "-") && !strings.Contains(help, "andre "+command) {
			t.Errorf("%q: the help has no command %s", word, command)
		}
	}
	for word := range parity {
		if !slices.Contains(words, word) {
			t.Errorf("parity has %q, and the interface does not", word)
		}
	}
}

// actionWords are the words of the actions in internal/ui/actions.go.
func actionWords(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../../internal/ui/actions.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if name, ok := lit.Type.(*ast.Ident); !ok || name.Name != "action" || len(lit.Elts) == 0 {
			return true
		}
		word, ok := lit.Elts[0].(*ast.BasicLit)
		if !ok {
			t.Errorf("an action without a word of its own at %d", lit.Pos())
			return true
		}
		text, err := strconv.Unquote(word.Value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, text)
		return true
	})
	return out
}
