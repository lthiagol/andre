package kit

import (
	"reflect"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// The characters below U+3000 that have an emoji form, a little wider than the standard's list in
// the 2600 block. Above U+1F000 everything is one.
var emoji = &unicode.RangeTable{R16: []unicode.Range16{
	{Lo: 0x203c, Hi: 0x203c, Stride: 1}, {Lo: 0x2049, Hi: 0x2049, Stride: 1}, {Lo: 0x2122, Hi: 0x2122, Stride: 1},
	{Lo: 0x2139, Hi: 0x2139, Stride: 1}, {Lo: 0x2194, Hi: 0x2199, Stride: 1}, {Lo: 0x21a9, Hi: 0x21aa, Stride: 1},
	{Lo: 0x231a, Hi: 0x231b, Stride: 1}, {Lo: 0x2328, Hi: 0x2328, Stride: 1}, {Lo: 0x23cf, Hi: 0x23cf, Stride: 1},
	{Lo: 0x23e9, Hi: 0x23fa, Stride: 1}, {Lo: 0x24c2, Hi: 0x24c2, Stride: 1}, {Lo: 0x25aa, Hi: 0x25ab, Stride: 1},
	{Lo: 0x25b6, Hi: 0x25b6, Stride: 1}, {Lo: 0x25c0, Hi: 0x25c0, Stride: 1}, {Lo: 0x25fb, Hi: 0x25fe, Stride: 1},
	{Lo: 0x2600, Hi: 0x26ff, Stride: 1}, {Lo: 0x2702, Hi: 0x270d, Stride: 1}, {Lo: 0x270f, Hi: 0x270f, Stride: 1},
	{Lo: 0x2712, Hi: 0x2712, Stride: 1}, {Lo: 0x2714, Hi: 0x2714, Stride: 1}, {Lo: 0x2716, Hi: 0x2716, Stride: 1},
	{Lo: 0x271d, Hi: 0x271d, Stride: 1}, {Lo: 0x2721, Hi: 0x2721, Stride: 1}, {Lo: 0x2728, Hi: 0x2728, Stride: 1},
	{Lo: 0x2733, Hi: 0x2734, Stride: 1}, {Lo: 0x2744, Hi: 0x2747, Stride: 1}, {Lo: 0x274c, Hi: 0x2757, Stride: 1},
	{Lo: 0x2763, Hi: 0x2764, Stride: 1}, {Lo: 0x2795, Hi: 0x27bf, Stride: 1}, {Lo: 0x2934, Hi: 0x2935, Stride: 1},
	{Lo: 0x2b05, Hi: 0x2b55, Stride: 1},
}}

func TestIcons(t *testing.T) {
	eachIcon := func(set Icons, check func(role, glyph string, r rune)) {
		v := reflect.ValueOf(set)
		for i := range v.NumField() {
			role, glyph := v.Type().Field(i).Name, v.Field(i).String()
			r, _ := utf8.DecodeRuneInString(glyph)
			if utf8.RuneCountInString(glyph) != 1 || ansi.StringWidth(glyph) != 1 {
				t.Errorf("%s is %q, %d cells wide; want one glyph of one cell", role, glyph, ansi.StringWidth(glyph))
			}
			check(role, glyph, r)
		}
	}
	eachIcon(NerdIcons, func(role, glyph string, r rune) {
		if r < 0xf000 || r > 0xf2e0 {
			t.Errorf("nerd %s is %U, not Font Awesome", role, r)
		}
	})
	eachIcon(UnicodeIcons, func(role, glyph string, r rune) {
		if r >= 0xe000 || unicode.Is(emoji, r) {
			t.Errorf("unicode %s is %q %U: private use or emoji", role, glyph, r)
		}
	})
}
