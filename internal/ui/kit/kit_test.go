package kit

import (
	"flag"
	"fmt"
	"image/color"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var update = flag.Bool("update", false, "rewrite the golden screens in testdata")

func macchiato(t testing.TB) *Theme {
	t.Helper()
	theme, ok := ThemeByName("")
	if !ok {
		t.Fatal("no default theme")
	}
	return &theme
}

// sample is a whole screen: a list, two panels beside it, buttons and a bar.
func sample(t *Theme, w, h int) Block {
	icons := UnicodeIcons
	bw, bh := BodySize(w, h)
	cols := Split(bw, 2, 3)
	rows := Split(bh, 3, 2)

	list := Rect{0, 0, cols[0], bh}
	lw, lh := list.Inner()
	l := List{Cursor: 3}
	names := Block{}
	if !TooSmall(w, h) {
		names = l.Draw(t, lw, lh, true, 30, func(i int, selected bool) Row {
			return Row{
				Left:  Fg(t.OK).Render(icons.Linked) + " " + Fg(t.Text).Render(fmt.Sprintf("package-%02d", i)),
				Right: Fg(t.Dim).Render("base"),
				ID:    fmt.Sprintf("row:%d", i),
			}
		})
	}

	detail := Rect{cols[0], 0, cols[1], rows[0]}
	dw, _ := detail.Inner()
	body := Below(
		Text(dw, Fg(t.Text).Render("Seven of the eight packages of this machine are linked. The last one has a real file where its link should be."), ""),
		Beside(Bar(t, min(20, dw), 7, 8), Text(max(0, dw-20), "  7 of 8 linked")),
		Text(dw, ""),
		Buttons(t, dw, []Button{
			{ID: "stow", Icon: icons.Stow, Label: "Stow all", Tone: OK},
			{ID: "profile", Icon: icons.Profiles, Label: "Change profile", Tone: Accent},
			{ID: "delete", Icon: icons.Delete, Label: "Delete", Tone: Danger},
			{ID: "rename", Icon: icons.Edit, Label: "Rename"},
			{ID: "save", Icon: icons.Save, Label: "Save", Disabled: true},
		}),
	)
	return Frame(t, w, h,
		Header{Version: "v2.0.0", Machine: "workbench", State: "1 to fix", Tone: t.Danger},
		[]Tab{
			{ID: "machine", Icon: icons.Machine, Label: "Machine"},
			{ID: "packages", Icon: icons.Packages, Label: "Packages", Current: true},
			{ID: "profiles", Icon: icons.Profiles, Label: "Profiles"},
			{ID: "files", Icon: icons.Files, Label: "Files"},
		},
		Grid(t, bw, bh, []Panel{
			{Rect: list, ID: "list", Title: "PACKAGES 30", Note: "4/30", Body: names, Focused: true},
			{Rect: detail, ID: "detail", Title: "package-03", Body: body},
			{Rect: Rect{cols[0], rows[0], cols[1], rows[1]}, Title: "REPO", Body: Text(dw, "~/dotfiles", "main   ahead 1   behind 0")},
		}),
		[]Key{
			{Key: "↑↓", Label: "move"}, {Key: "space", Label: "mark"}, {Key: "s", Label: "stow"},
			{Key: "u", Label: "unstow"}, {Key: "n", Label: "new"}, {Key: "/", Label: "filter"},
			{Key: "?", Label: "help", Always: true}, {Key: "q", Label: "quit"},
		})
}

func sampleDialog(t *Theme) Dialog {
	return Dialog{Theme: t, Title: "DELETE package-03?", Tone: t.Danger, Width: 44,
		Body: func(w, _ int) Block {
			return Text(w, "Its four links go away first. The files stay in git history.")
		},
		Buttons: []Button{{ID: "yes", Label: "Delete", Tone: Danger}, {ID: "no", Label: "Cancel"}}}
}

func plain(b Block) string { return ansi.Strip(b.String()) + "\n" }

// `go test ./internal/ui/kit -run Golden -update` rewrites the files.
func TestGolden(t *testing.T) {
	theme := macchiato(t)
	screens := map[string]Block{"dialog-120x40": Over(sample(theme, 120, 40), sampleDialog(theme))}
	for _, size := range [][2]int{{80, 24}, {120, 40}, {200, 50}, {320, 85}} {
		screens[fmt.Sprintf("sample-%dx%d", size[0], size[1])] = sample(theme, size[0], size[1])
	}
	for name, b := range screens {
		path := filepath.Join("testdata", name+".txt")
		got := plain(b)
		if *update {
			if err := os.MkdirAll("testdata", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (run with -update to create it)", err)
		}
		if got != string(want) {
			t.Errorf("screen differs from %s; run with -update if the change is meant\n%s", path, got)
		}
	}
}

// solidBlock fails unless b is h lines of w cells, every cell on a background, every hit inside.
func solidBlock(t *testing.T, what string, b Block, w, h int) {
	t.Helper()
	if b.W != w || len(b.Lines) != h {
		t.Fatalf("%s: %d lines, W %d; want %dx%d", what, len(b.Lines), b.W, w, h)
	}
	for y, line := range b.Lines {
		if got := ansi.StringWidth(line); got != w {
			t.Fatalf("%s: line %d is %d cells, want %d: %q", what, y, got, w, ansi.Strip(line))
		}
	}
	for _, hit := range b.Hits {
		if hit.X < 0 || hit.Y < 0 || hit.W < 1 || hit.H < 1 || hit.X+hit.W > w || hit.Y+hit.H > h {
			t.Fatalf("%s: hit %+v is off the %dx%d screen", what, hit, w, h)
		}
	}
	if w == 0 || h == 0 {
		return
	}
	canvas := lipgloss.NewCanvas(w, h)
	canvas.Compose(lipgloss.NewLayer(b.String()))
	for y := range h {
		for x := range w {
			if c := canvas.CellAt(x, y); c.Width > 0 && (c.Style.Bg == nil || c.Style.Fg == nil && c.Content != " ") {
				t.Fatalf("%s: the terminal's own colours show at %d,%d: %q", what, x, y, b.Lines[y])
			}
		}
	}
}

func TestEverySizeIsFilled(t *testing.T) {
	theme := macchiato(t)
	widths := []int{1, 2, 3, 5, 12, 27, 39, 40, 41, 47, 53, 64, 79, 80, 81, 99, 100, 133, 200, 257, 330}
	heights := []int{1, 2, 3, 7, 11, 12, 13, 17, 23, 24, 25, 33, 50, 90}
	for _, w := range widths {
		for _, h := range heights {
			what := fmt.Sprintf("%dx%d", w, h)
			b := sample(theme, w, h)
			solidBlock(t, what, b, w, h)
			solidBlock(t, what+" dialog", Over(b, sampleDialog(theme)), w, h)
			if w < 80 || h < MinH {
				continue
			}
			lines := strings.Split(ansi.Strip(b.String()), "\n")
			_, bh := BodySize(w, h)
			top := h - 1 - bh
			for y := top; y < h-1; y++ {
				if r := []rune(lines[y]); !strings.ContainsRune("│╮╯", r[len(r)-1]) {
					t.Fatalf("%s: body line %d ends in %q, not a panel border", what, y, string(r[len(r)-1]))
				}
			}
			if rest := strings.Trim(lines[h-2], "╰─╯"); rest != "" {
				t.Fatalf("%s: the last body row is not all border: %q", what, lines[h-2])
			}
		}
	}
}

func TestEveryThemeIsFilled(t *testing.T) {
	for _, theme := range Themes {
		b := sample(&theme, 100, 30)
		solidBlock(t, theme.Name, b, 100, 30)
		solidBlock(t, theme.Name+" dialog", Over(b, sampleDialog(&theme)), 100, 30)
	}
}

// find is where text is drawn, in cells.
func find(t *testing.T, b Block, text string) (x, y int) {
	t.Helper()
	for y, line := range b.Lines {
		if before, _, ok := strings.Cut(ansi.Strip(line), text); ok {
			return ansi.StringWidth(before), y
		}
	}
	t.Fatalf("%q is not drawn", text)
	return 0, 0
}

func TestAtIsWhatIsDrawn(t *testing.T) {
	theme := macchiato(t)
	base := sample(theme, 120, 40)
	for text, want := range map[string]string{
		"Stow all": "stow", "Change profile": "profile", "Rename": "rename", "package-05": "row:5",
		"Seven of": "detail", "PACKAGES 30": "list", "Profiles": "profiles", "help": "key:?", "Save": "detail",
	} {
		x, y := find(t, base, text)
		if got, ok := base.At(x, y); got != want || !ok {
			t.Errorf("At %q is %q, %v; want %q", text, got, ok, want)
		}
	}
	x, y := find(t, base, "package-05")
	if got, _ := base.PanelAt(x, y); got != "list" {
		t.Errorf("the wheel over a row scrolls %q, want list", got)
	}
	if got, ok := base.At(119, 0); ok {
		t.Errorf("the header is a hit: %q", got)
	}

	over := Over(base, sampleDialog(theme))
	x, y = find(t, over, "  Delete  ")
	if got, _ := over.At(x, y); got != "yes" {
		t.Errorf("At the dialog's button is %q, want yes", got)
	}
	for y := range 40 {
		for x := range 120 {
			if got, ok := over.At(x, y); ok && got != "yes" && got != "no" {
				t.Fatalf("%q behind the dialog can be clicked at %d,%d", got, x, y)
			}
		}
	}
}

func TestAtTakesTheTopmost(t *testing.T) {
	b := Block{W: 9, Lines: []string{"123456789"}, Hits: []Hit{
		{ID: "button", X: 2, W: 2, H: 1, Z: ButtonZ}, {ID: "panel", W: 9, H: 1}, {ID: "row", W: 6, H: 1, Z: RowZ},
	}}
	for x, want := range []string{"row", "row", "button", "button", "row", "row", "panel", "panel", "panel", ""} {
		if got, ok := b.At(x, 0); got != want || ok != (want != "") {
			t.Errorf("At(%d) = %q, %v; want %q", x, got, ok, want)
		}
	}
}

func TestDialogFadesTheBase(t *testing.T) {
	theme := macchiato(t)
	line := Block{W: 40, Lines: make([]string, 9)}
	for i := range line.Lines {
		line.Lines[i] = Fg(theme.Text).Render(strings.Repeat("x", 40))
	}
	over := Over(line, Dialog{Theme: theme, Title: "HI", Width: 6, Body: func(w, _ int) Block { return Text(w, "hello") }})
	canvas := lipgloss.NewCanvas(40, 9)
	canvas.Compose(lipgloss.NewLayer(over.String()))
	if got, want := rgb(canvas.CellAt(0, 0).Style.Fg), rgb(halfway(theme.Text, theme.Bg)); got != want {
		t.Errorf("text behind the dialog is %v, want %v", got, want)
	}
	x, y := find(t, over, "╭─ HI")
	if x != 15 || y != 3 {
		t.Errorf("the dialog starts at %d,%d; want 15,3", x, y)
	}
	if got, want := rgb(canvas.CellAt(x, y).Style.Fg), rgb(theme.BorderFocus); got != want {
		t.Errorf("the dialog's border is %v, want %v", got, want)
	}
}

func rgb(c color.Color) [3]uint32 {
	r, g, b, _ := c.RGBA()
	return [3]uint32{r >> 8, g >> 8, b >> 8}
}

// A dialog taller than the screen keeps its buttons.
func TestDialogKeepsItsFoot(t *testing.T) {
	theme := macchiato(t)
	d := sampleDialog(theme)
	d.Body = func(w, _ int) Block { return Text(w, make([]string, 60)...) }
	over := Over(sample(theme, 80, 24), d)
	x, y := find(t, over, "Cancel")
	if got, _ := over.At(x, y); got != "no" || y != 22 {
		t.Errorf("At Cancel on line %d is %q; want no, on 22", y, got)
	}
}

func TestListWalk(t *testing.T) {
	theme := macchiato(t)
	rnd := rand.New(rand.NewPCG(7, 11))
	l := List{}
	for step := range 3000 {
		n, h, w := rnd.IntN(40)-1, rnd.IntN(14)-2, rnd.IntN(30)
		switch rnd.IntN(4) {
		case 0:
			l.Cursor, l.Offset = rnd.IntN(200)-100, rnd.IntN(200)-100
			l.Clamp(n, h)
		case 1:
			l.Move([]int{-1 << 62, 1 << 62}[rnd.IntN(2)], n, h)
		default:
			l.Move(rnd.IntN(21)-10, n, h)
		}
		what := fmt.Sprintf("step %d: n %d, h %d, %+v", step, n, h, l)
		if l.Cursor < 0 || l.Offset < 0 || l.Cursor > max(0, n-1) || l.Offset > max(0, n-1) {
			t.Fatalf("%s: out of range", what)
		}
		if n > 0 && h > 0 && (l.Cursor < l.Offset || l.Cursor >= l.Offset+h || l.Offset > max(0, n-h)) {
			t.Fatalf("%s: the cursor is off screen, or rows are left blank", what)
		}
		stale := List{Cursor: l.Cursor + rnd.IntN(9) - 4, Offset: l.Offset + rnd.IntN(9) - 4}
		b := stale.Draw(theme, w, h, true, n, func(i int, _ bool) Row {
			if i < 0 || i >= n {
				t.Fatalf("%s: asked for row %d", what, i)
			}
			return Row{Left: fmt.Sprint("name ", i), Right: "right", ID: fmt.Sprint(i)}
		})
		solidBlock(t, what, b, w, max(0, h))
	}
}

func TestListMove(t *testing.T) {
	l := List{}
	for _, step := range []struct{ delta, n, h, cursor, offset int }{
		{1, 10, 4, 1, 0}, {3, 10, 4, 4, 1}, {-1, 10, 4, 3, 1}, {-3, 10, 4, 0, 0}, {99, 10, 4, 9, 6},
		{-1, 5, 4, 3, 1}, // the list got shorter: from its new end
		{1, 0, 4, 0, 0}, {5, 3, 0, 2, 2},
	} {
		l.Move(step.delta, step.n, step.h)
		if l.Cursor != step.cursor || l.Offset != step.offset {
			t.Fatalf("Move(%d, %d, %d) gives %+v, want %d, %d", step.delta, step.n, step.h, l, step.cursor, step.offset)
		}
	}
}

func TestListDraw(t *testing.T) {
	theme := macchiato(t)
	draw := func(l List, w, h, n int) Block {
		return l.Draw(theme, w, h, true, n, func(i int, _ bool) Row {
			return Row{Left: fmt.Sprintf("long-name-%d", i), Right: Fg(theme.Dim).Render("base"), ID: fmt.Sprint(i)}
		})
	}
	for _, c := range []struct {
		name string
		b    Block
		want string
	}{
		{"fits", draw(List{Cursor: 1}, 22, 3, 2), "  long-name-0    base \n▸ long-name-1    base \n                      \n"},
		{"left is cut first", draw(List{}, 14, 1, 1), "▸ long-… base \n"},
		{"scrolls", draw(List{Cursor: 5, Offset: 3}, 24, 4, 8), "  long-name-3     base │\n  long-name-4     base ┃\n▸ long-name-5     base ┃\n  long-name-6     base │\n"},
		{"at the end", draw(List{Cursor: 7}, 24, 2, 8), "  long-name-6     base │\n▸ long-name-7     base ┃\n"},
		{"own marker", draw(List{Marker: ">"}, 14, 1, 1), "> long-… base \n"},
	} {
		if got := plain(c.b); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}

	b := draw(List{Cursor: 1}, 24, 2, 8)
	canvas := lipgloss.NewCanvas(24, 2)
	canvas.Compose(lipgloss.NewLayer(b.String()))
	for x := range 24 {
		if got := rgb(canvas.CellAt(x, 1).Style.Bg); got != rgb(theme.Selected) {
			t.Errorf("cell %d of the selected row is on %v", x, got)
		}
		if got := rgb(canvas.CellAt(x, 0).Style.Bg); got != rgb(theme.Bg) {
			t.Errorf("cell %d of another row is on %v", x, got)
		}
	}
}

func TestButtonsWrap(t *testing.T) {
	theme := macchiato(t)
	b := Buttons(theme, 24, []Button{
		{ID: "a", Icon: "+", Label: "New"}, {ID: "b", Label: "Open"}, {ID: "c", Label: "Delete", Tone: Danger},
		{ID: "d", Label: "a label wider than the row"}, {ID: "e", Label: "Off", Disabled: true},
	})
	want := "  + New      Open       \n  Delete                \n  a label wider than th…\n  Off                   \n"
	if got := plain(b); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	solidBlock(t, "buttons", b, 24, 4)
	for _, c := range []struct {
		x, y int
		want string
	}{{0, 0, "a"}, {8, 0, "a"}, {9, 0, ""}, {11, 0, "b"}, {18, 0, "b"}, {19, 0, ""}, {0, 1, "c"}, {23, 2, "d"}, {2, 3, ""}} {
		if got, _ := b.At(c.x, c.y); got != c.want {
			t.Errorf("At(%d, %d) = %q, want %q", c.x, c.y, got, c.want)
		}
	}
	solidBlock(t, "no buttons", Buttons(theme, 10, nil), 10, 0)
}

func TestBar(t *testing.T) {
	theme := macchiato(t)
	for _, c := range []struct {
		w, done, total int
		want           string
	}{
		{6, 4, 6, "━━━━╌╌"}, {6, 0, 6, "╌╌╌╌╌╌"}, {6, 6, 6, "━━━━━━"}, {6, 1, 100, "━╌╌╌╌╌"}, {6, 99, 100, "━━━━━╌"},
		{4, 0, 0, "╌╌╌╌"}, {4, 9, 3, "━━━━"}, {4, -1, 3, "╌╌╌╌"}, {1, 1, 2, "╌"}, {0, 1, 2, ""}, {-3, 1, 2, ""},
	} {
		b := Bar(theme, c.w, c.done, c.total)
		if got := ansi.Strip(b.String()); got != c.want {
			t.Errorf("Bar(%d, %d, %d) = %q, want %q", c.w, c.done, c.total, got, c.want)
		}
		solidBlock(t, "bar", b, max(0, c.w), 1)
	}
}

func TestFrameRows(t *testing.T) {
	theme := macchiato(t)
	row := func(w, h, y int) string { return strings.TrimRight(ansi.Strip(sample(theme, w, h).Lines[y]), " ") }
	for _, c := range []struct {
		w, h, y int
		want    string
	}{
		{80, 24, 0, " ◆ A.N.D.R.E. v2.0.0" + strings.Repeat(" ", 39) + "workbench · 1 to fix"},
		{40, 24, 0, " ◆ A.N.D.R.E. v2.0.0           1 to fix"},
		{80, 23, 0, " ◆ A.N.D.R.E.   ◈ Machine  ▦ Packages  ◉ Profiles  ≡ Files             1 to fix"},
		{40, 12, 0, " ◆   Machine  Packages  Profiles  Files"},
		{40, 24, 23, " ↑↓ move   space mark   s stow   ? help"},
	} {
		if got := row(c.w, c.h, c.y); got != c.want {
			t.Errorf("%dx%d row %d:\n%q\nwant\n%q", c.w, c.h, c.y, got, c.want)
		}
	}
	if got := row(39, 11, 5); got != "     too small: andre needs 40x12" {
		t.Errorf("too small says %q", got)
	}
	for _, c := range [][4]int{{80, 24, 80, 21}, {80, 23, 80, 21}, {40, 12, 40, 10}, {39, 40, 0, 0}, {80, 11, 0, 0}} {
		if w, h := BodySize(c[0], c[1]); w != c[2] || h != c[3] {
			t.Errorf("BodySize(%d, %d) = %d, %d", c[0], c[1], w, h)
		}
	}
}

// When there is no room for every tab, the current one is still there and can be clicked.
func TestCurrentTabStays(t *testing.T) {
	theme := macchiato(t)
	for cur := range 9 {
		tabs := make([]Tab, 9)
		for i := range tabs {
			tabs[i] = Tab{Label: fmt.Sprintf("Screen%d", i), Current: i == cur}
		}
		for _, h := range []int{12, 24} {
			b := Frame(theme, 40, h, Header{}, tabs, Block{}, nil)
			x, y := find(t, b, tabs[cur].Label)
			if got, _ := b.At(x, y); got != "tab:"+tabs[cur].Label {
				t.Errorf("At %s is %q", tabs[cur].Label, got)
			}
		}
	}
}

func TestGrid(t *testing.T) {
	theme := macchiato(t)
	b := Grid(theme, 24, 4, []Panel{
		{Rect: Rect{12, 0, 12, 4}, Title: "a long title", Note: "1/2", Body: Text(8, "right")},
		{Rect: Rect{0, 0, 12, 4}, Title: "ONE", Note: "1/2", Body: Text(20, "a body too wide")},
		{Rect: Rect{6, 1, 12, 3}, ID: "covers another", Title: "no"},
		{Rect: Rect{20, 0, 12, 4}, ID: "off the screen", Title: "no"},
	})
	want := "╭─ ONE ────╮╭─ a lon… ─╮\n│ a body … ││ right    │\n│          ││          │\n╰──────────╯╰──────────╯\n"
	if got := plain(b); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if len(b.Hits) != 0 {
		t.Errorf("a panel that is not drawn has hits: %+v", b.Hits)
	}
	b = Grid(theme, 24, 2, []Panel{{Rect: Rect{0, 0, 24, 2}, Title: "FILES", Note: "3/14"}})
	want = "╭─ FILES ─────── 3/14 ─╮\n╰──────────────────────╯\n"
	if got := plain(b); got != want {
		t.Errorf("the note: got\n%s\nwant\n%s", got, want)
	}
}

func TestText(t *testing.T) {
	long := strings.Repeat("word ", 60)
	if got := Text(300, long); len(got.Lines) != 1 || ansi.StringWidth(got.Lines[0]) != 300 {
		t.Errorf("300 cells of text take %d lines", len(got.Lines))
	}
	if got, want := plain(Text(8, "one two three", "  in")), "one two \nthree   \n  in    \n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	theme := macchiato(t)
	b := Text(3, Fg(theme.OK).Render("one two"))
	canvas := lipgloss.NewCanvas(3, 2)
	canvas.Compose(lipgloss.NewLayer(b.String()))
	if c := canvas.CellAt(0, 1); c.Content != "t" || c.Style.Fg == nil || rgb(c.Style.Fg) != rgb(theme.OK) {
		t.Errorf("the second line lost its colour: %+v", c)
	}
}

// What comes from a file cannot move the cursor, clear the screen or leave a colour on.
func TestTextFromFilesIsHarmless(t *testing.T) {
	for in, want := range map[string]string{
		"a\tb":                      "a    b      ",
		"a\nb\r":                    "a b         ",
		"a\x1b[2Jb\x1b[10;10Hc\a":   "abc         ",
		"a\x1b]0;title\x07b":        "ab          ",
		"bad \xff name":             "bad ? name  ",
		"\ufe0fname \u0600x\ufe0f":  "name x      ",
		"日本語日本語日本語":                 "日本語日本… ",
		"\x1b[7mopen":               "\x1b[7mopen\x1b[m        ",
		"\x1b[38;5;0;1mblack\x1b[m": "\x1b[38;5;0;1mblack\x1b[m       ",
	} {
		if got := fit(in, 12); got != want {
			t.Errorf("fit(%q) = %q, want %q", in, got, want)
		}
	}
}

// On a small screen the body is told its room and the buttons wrap: neither is cut off.
func TestDialogFitsASmallScreen(t *testing.T) {
	theme := macchiato(t)
	var room int
	d := Dialog{Theme: theme, Title: "PROFILE", Width: 60,
		Body: func(w, h int) Block {
			room = h
			l := List{Cursor: 14}
			l.Clamp(15, h)
			return l.Draw(theme, w, h, true, 15, func(i int, _ bool) Row { return Row{Left: fmt.Sprintf("profile-%d", i)} })
		},
		Buttons: []Button{{ID: "a", Label: "Use this profile"}, {ID: "b", Label: "Show its packages"}, {ID: "c", Label: "Cancel"}}}
	for _, size := range [][2]int{{40, 12}, {80, 12}} {
		over := Over(sample(theme, size[0], size[1]), d)
		find(t, over, "profile-14")
		x, y := find(t, over, "Cancel")
		if got, _ := over.At(x, y); got != "c" {
			t.Errorf("%v: At Cancel is %q, want c", size, got)
		}
		if room < 1 || room >= size[1] {
			t.Errorf("%v: the body was told %d lines", size, room)
		}
	}
}

func TestColoursAreReadAsNumbers(t *testing.T) {
	both := colours{true, true}
	for params, want := range map[string]colours{
		"": {}, "0": {}, "00": {}, "1;000": {}, "39": {bg: true}, "49": {fg: true}, "1": both, "x": both,
	} {
		if got := both.after(params); got != want {
			t.Errorf("after %q from both: %+v, want %+v", params, got, want)
		}
	}
	for params, want := range map[string]colours{
		"48": {}, "48;5": {}, "48;5;1": {bg: true}, "48;2;0;0;0": {bg: true}, "48;2;0;0": {}, "48:2::1:2:3": {bg: true}, "48:5:0": {bg: true},
		"38;5;0;48;5;0": both, "31": {fg: true}, "97": {fg: true}, "107": {bg: true}, "041": {bg: true}, "58;5;0": {},
	} {
		if got := (colours{}).after(params); got != want {
			t.Errorf("after %q from none: %+v, want %+v", params, got, want)
		}
	}
}

func TestPaint(t *testing.T) {
	theme := macchiato(t)
	bg, text := background(theme.Bg), foreground(theme.Text)
	button := "\x1b[1;48;2;1;0;49mgo\x1b[m"
	got := paint("a"+button+"b \x1b[38;2;0;0;49mc\x1b[m", theme.Bg, theme.Text)
	want := bg + text + "a" + button + bg + text + "b \x1b[38;2;0;0;49mc\x1b[m"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if again := paint(got, theme.Selected, theme.Dim); again != got {
		t.Errorf("painting twice changed %q", again)
	}
}

func TestWindowCutsHits(t *testing.T) {
	b := Block{W: 10, Lines: []string{"0", "1", "2", "3"}, Hits: []Hit{
		{ID: "tall", X: -2, Y: 0, W: 14, H: 4}, {ID: "above", W: 1, H: 1}, {ID: "right", X: 5, Y: 2, W: 2, H: 1},
	}}
	got := b.Window(1, 5, 2)
	want := Hit{ID: "tall", X: 0, Y: 0, W: 5, H: 2}
	if plain(got) != "1    \n2    \n" || len(got.Hits) != 1 || got.Hits[0] != want {
		t.Errorf("got %q, %+v", plain(got), got.Hits)
	}
}
