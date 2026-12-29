package kit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"image/color"
	"math"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var hexColour = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b`)

// TestColoursAreOnlyInTheme: no file but theme.go names a colour, as a call, a literal or a string.
func TestColoursAreOnlyInTheme(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile(`^(Bright)?(Black|Red|Green|Yellow|Blue|Magenta|Cyan|White)$`)
	for _, f := range files {
		name := f.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "theme.go" {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				x, ok := n.X.(*ast.Ident)
				if !ok {
					return true
				}
				made := (x.Name == "lipgloss" || x.Name == "ansi") && (n.Sel.Name == "Color" || named.MatchString(n.Sel.Name))
				if made || x.Name == "color" && n.Sel.Name != "Color" {
					t.Errorf("%s: %s.%s outside theme.go; draw with a role of the theme", name, x.Name, n.Sel.Name)
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING && hexColour.MatchString(n.Value) {
					t.Errorf("%s: colour %s outside theme.go", name, n.Value)
				}
			}
			return true
		})
	}
}

func TestThemeByName(t *testing.T) {
	want := []string{"default", "dracula", "catppuccin-latte", "catppuccin-frappe", "catppuccin-macchiato",
		"catppuccin-mocha", "nord", "gruvbox"}
	var got []string
	for _, theme := range Themes {
		got = append(got, theme.Name)
		if found, ok := ThemeByName(theme.Name); !ok || found != theme {
			t.Errorf("ThemeByName(%q) = %q, %v", theme.Name, found.Name, ok)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("themes %q, want %q", got, want)
	}
	if theme, ok := ThemeByName(""); !ok || theme.Name != "catppuccin-macchiato" {
		t.Errorf("the empty name gives %q, %v", theme.Name, ok)
	}
	if _, ok := ThemeByName("solarized"); ok {
		t.Error("an unknown name was found")
	}
}

func TestEveryRoleIsSet(t *testing.T) {
	for _, theme := range Themes {
		v := reflect.ValueOf(theme)
		for i := range v.NumField() {
			if v.Field(i).IsZero() {
				t.Errorf("%s: %s is not set", theme.Name, v.Type().Field(i).Name)
			}
		}
	}
}

func TestContrast(t *testing.T) {
	for _, theme := range Themes {
		check := func(what string, fg, bg color.Color, least float64) {
			if got := contrast(fg, bg); got < least {
				t.Errorf("%s: %s is %.2f:1, needs %.1f", theme.Name, what, got, least)
			}
		}
		roles := map[string]color.Color{"Text": theme.Text, "Soft": theme.Soft, "OK": theme.OK, "Waiting": theme.Waiting,
			"Danger": theme.Danger, "Warn": theme.Warn, "Accent": theme.Accent}
		for name, c := range roles {
			check(name+" on Bg", c, theme.Bg, 4.5)
			check(name+" on Selected", c, theme.Selected, 4.5)
		}
		check("Dim on Bg", theme.Dim, theme.Bg, 3)
		check("Dim on Selected", theme.Dim, theme.Selected, 3)
		check("Title on Bg", theme.Title, theme.Bg, 4.5)
		check("Text on Panel", theme.Text, theme.Panel, 4.5)
		for _, name := range []string{"OK", "Danger", "Accent", "Waiting", "Warn"} {
			check("OnSolid on "+name, theme.OnSolid, roles[name], 4.5)
		}
	}
}

// contrast is the WCAG ratio, 1 to 21.
func contrast(a, b color.Color) float64 {
	luminance := func(c color.Color) float64 {
		r, g, b, _ := c.RGBA()
		linear := func(v uint32) float64 {
			x := float64(v) / 0xffff
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*linear(r) + 0.7152*linear(g) + 0.0722*linear(b)
	}
	x, y := luminance(a), luminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}
