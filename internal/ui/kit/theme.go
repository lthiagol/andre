// Package kit draws the pieces of the TUI: frame, panels, lists, buttons and dialogs. It knows
// nothing about dotfiles. Colours and icons are asked for by role.
package kit

import (
	"fmt"
	"image/color"

	"charm.land/lipgloss/v2"
)

// Theme is the colour of each role. Colours are named in this file only.
type Theme struct {
	Name        string
	Bg          color.Color // the screen
	Panel       color.Color // raised background: a neutral button
	Selected    color.Color // background of the selected row
	Border      color.Color // an unfocused panel's border
	BorderFocus color.Color // the focused panel's border
	Text        color.Color // main text
	Soft        color.Color // secondary text
	Dim         color.Color // hints and empty states
	Accent      color.Color // the current tab, the selected row's marker, links
	OK          color.Color // linked, done
	Waiting     color.Color // partly done, not saved yet
	Danger      color.Color // conflicts, errors, delete
	Warn        color.Color // warnings
	Title       color.Color // the app's name and panel titles
	OnSolid     color.Color // text on a solid button or tab
}

// DefaultTheme is the theme when none is chosen.
const DefaultTheme = "catppuccin-macchiato"

// Themes are the official palettes. A shade marked "was" had its lightness moved, hue kept, just
// enough to be readable on both Bg and Selected (theme_test.go has the limits).
var Themes = []Theme{
	{
		// The Rust default. It painted no background; Bg here is the dark it used on solid colours.
		Name: "default",
		Bg:   lipgloss.Color("#1c1c1c"), Panel: lipgloss.Color("#3a3a3a"), Selected: lipgloss.Color("#303030"),
		Border: lipgloss.Color("#5f5f5f"), BorderFocus: lipgloss.Color("#ffd75f"),
		Text: lipgloss.Color("#d0d0d0"), Soft: lipgloss.Color("#a8a8a8"), Dim: lipgloss.Color("#949494"),
		Accent: lipgloss.Color("#ffd75f"), OK: lipgloss.Color("#5fd787"), Waiting: lipgloss.Color("#87d7ff"),
		Danger: lipgloss.Color("#ff6363"), // was #ff5f5f
		Warn:   lipgloss.Color("#ff8700"), Title: lipgloss.Color("#00d7af"), OnSolid: lipgloss.Color("#1c1c1c"),
	},
	{
		// https://draculatheme.com/spec
		Name: "dracula",
		Bg:   lipgloss.Color("#282a36"), Panel: lipgloss.Color("#44475a"), Selected: lipgloss.Color("#343746"),
		Border: lipgloss.Color("#6272a4"), BorderFocus: lipgloss.Color("#bd93f9"),
		Text:   lipgloss.Color("#f8f8f2"),
		Soft:   lipgloss.Color("#95a0c0"), // was #8894b8, itself Comment mixed toward Foreground
		Dim:    lipgloss.Color("#7180ad"), // was #6272a4
		Accent: lipgloss.Color("#bd93f9"), OK: lipgloss.Color("#50fa7b"), Waiting: lipgloss.Color("#f1fa8c"),
		Danger: lipgloss.Color("#ff7575"), // was #ff5555
		Warn:   lipgloss.Color("#ffb86c"), Title: lipgloss.Color("#ff79c6"), OnSolid: lipgloss.Color("#282a36"),
	},
	{
		// https://catppuccin.com/palette, for the four flavours
		Name: "catppuccin-latte",
		Bg:   lipgloss.Color("#eff1f5"), Panel: lipgloss.Color("#ccd0da"), Selected: lipgloss.Color("#dce0e8"),
		Border: lipgloss.Color("#9ca0b0"), BorderFocus: lipgloss.Color("#1e66f5"),
		Text: lipgloss.Color("#4c4f69"), Soft: lipgloss.Color("#5c5f77"),
		Dim:     lipgloss.Color("#7b7e93"), // was #7c7f93
		Accent:  lipgloss.Color("#0a55ea"), // was #1e66f5
		OK:      lipgloss.Color("#2d711e"), // was #40a02b
		Waiting: lipgloss.Color("#8a5812"), // was #df8e1d
		Danger:  lipgloss.Color("#c60e36"), // was #d20f39
		Warn:    lipgloss.Color("#ac4001"), // was #fe640b
		Title:   lipgloss.Color("#8839ef"), OnSolid: lipgloss.Color("#eff1f5"),
	},
	{
		Name: "catppuccin-frappe",
		Bg:   lipgloss.Color("#303446"), Panel: lipgloss.Color("#51576d"), Selected: lipgloss.Color("#414559"),
		Border: lipgloss.Color("#737994"), BorderFocus: lipgloss.Color("#8caaee"),
		Text:   lipgloss.Color("#c6d0f5"),
		Soft:   lipgloss.Color("#abb2d1"), // was #a5adce
		Dim:    lipgloss.Color("#8991ab"), // was #838ba7
		Accent: lipgloss.Color("#98b3f0"), // was #8caaee
		OK:     lipgloss.Color("#a6d189"), Waiting: lipgloss.Color("#e5c890"),
		Danger: lipgloss.Color("#ed9fa1"), // was #e78284
		Warn:   lipgloss.Color("#efa179"), // was #ef9f76
		Title:  lipgloss.Color("#ca9ee6"), OnSolid: lipgloss.Color("#303446"),
	},
	{
		Name: "catppuccin-macchiato",
		Bg:   lipgloss.Color("#24273a"), Panel: lipgloss.Color("#494d64"), Selected: lipgloss.Color("#363a4f"),
		Border: lipgloss.Color("#6e738d"), BorderFocus: lipgloss.Color("#8aadf4"),
		Text: lipgloss.Color("#cad3f5"), Soft: lipgloss.Color("#a5adcb"), Dim: lipgloss.Color("#8087a2"),
		Accent: lipgloss.Color("#8aadf4"), OK: lipgloss.Color("#a6da95"), Waiting: lipgloss.Color("#eed49f"),
		Danger: lipgloss.Color("#ed8796"), Warn: lipgloss.Color("#f5a97f"),
		Title: lipgloss.Color("#c6a0f6"), OnSolid: lipgloss.Color("#24273a"),
	},
	{
		Name: "catppuccin-mocha",
		Bg:   lipgloss.Color("#1e1e2e"), Panel: lipgloss.Color("#45475a"), Selected: lipgloss.Color("#313244"),
		Border: lipgloss.Color("#6c7086"), BorderFocus: lipgloss.Color("#89b4fa"),
		Text: lipgloss.Color("#cdd6f4"), Soft: lipgloss.Color("#a6adc8"), Dim: lipgloss.Color("#7f849c"),
		Accent: lipgloss.Color("#89b4fa"), OK: lipgloss.Color("#a6e3a1"), Waiting: lipgloss.Color("#f9e2af"),
		Danger: lipgloss.Color("#f38ba8"), Warn: lipgloss.Color("#fab387"),
		Title: lipgloss.Color("#cba6f7"), OnSolid: lipgloss.Color("#1e1e2e"),
	},
	{
		// https://www.nordtheme.com/docs/colors-and-palettes
		Name: "nord",
		Bg:   lipgloss.Color("#2e3440"), Panel: lipgloss.Color("#434c5e"), Selected: lipgloss.Color("#3b4252"),
		Border: lipgloss.Color("#4c566a"), BorderFocus: lipgloss.Color("#88c0d0"),
		Text:   lipgloss.Color("#d8dee9"),
		Soft:   lipgloss.Color("#a6aebf"), // was #97a0b4, itself nord3 mixed toward nord4
		Dim:    lipgloss.Color("#818da5"), // was #7b88a1
		Accent: lipgloss.Color("#88c0d0"), OK: lipgloss.Color("#a3be8c"), Waiting: lipgloss.Color("#ebcb8b"),
		Danger:  lipgloss.Color("#d89fa4"), // was #bf616a
		Warn:    lipgloss.Color("#daa18f"), // was #d08770
		Title:   lipgloss.Color("#b690af"), // was #b48ead
		OnSolid: lipgloss.Color("#2e3440"),
	},
	{
		// https://github.com/morhetz/gruvbox, dark
		Name: "gruvbox",
		Bg:   lipgloss.Color("#282828"), Panel: lipgloss.Color("#504945"), Selected: lipgloss.Color("#3c3836"),
		Border: lipgloss.Color("#665c54"), BorderFocus: lipgloss.Color("#83a598"),
		Text:   lipgloss.Color("#ebdbb2"),
		Soft:   lipgloss.Color("#aea08c"), // was #a89984
		Dim:    lipgloss.Color("#928374"),
		Accent: lipgloss.Color("#88a99c"), // was #83a598
		OK:     lipgloss.Color("#b8bb26"), Waiting: lipgloss.Color("#fabd2f"),
		Danger: lipgloss.Color("#fc7b6c"), // was #fb4934
		Warn:   lipgloss.Color("#fe8019"), Title: lipgloss.Color("#d3869b"), OnSolid: lipgloss.Color("#282828"),
	},
}

// ThemeByName finds a theme; an empty name is DefaultTheme.
func ThemeByName(name string) (Theme, bool) {
	if name == "" {
		name = DefaultTheme
	}
	for _, t := range Themes {
		if t.Name == name {
			return t, true
		}
	}
	return Theme{}, false
}

// Fg styles text in a colour. It sets no background: the row or panel the text lands in paints it.
func Fg(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

// Bold is Fg in bold.
func Bold(c color.Color) lipgloss.Style { return Fg(c).Bold(true) }

// solid is text on a filled block.
func solid(fill, text color.Color) lipgloss.Style { return Bold(text).Background(fill) }

// background is the escape sequence that starts painting on c.
func background(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r>>8, g>>8, b>>8)
}

func foreground(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r>>8, g>>8, b>>8)
}

// halfway is the colour between a and b: what lies behind a dialog fades toward the background.
func halfway(a, b color.Color) color.Color {
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	return color.RGBA{R: uint8((ar + br) >> 9), G: uint8((ag + bg) >> 9), B: uint8((ab + bb) >> 9), A: 0xff}
}
