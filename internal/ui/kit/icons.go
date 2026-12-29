package kit

// Icons is the glyph of each role, one cell wide.
type Icons struct {
	App, Machine, Packages, Profiles, Files             string
	Linked, Folded, Same, Missing, Conflict, Partial    string
	Marked, Unmarked, Inherited, Selected               string
	Folder, FolderOpen, File, Link, Git, Sync           string
	Stow, Unstow, New, Delete, Edit, Save, Search, Quit string
	Cancel, Undo, Skip, Diff, Import, Move, TakeOut     string
	Warn, Error, Info, Help                             string
}

// NerdIcons are Font Awesome glyphs of a Nerd Font, and no other set of it: those are the ones
// every version of Nerd Fonts keeps at the same code points.
var NerdIcons = Icons{
	App: "\uf135", Machine: "\uf109", Packages: "\uf1b3", Profiles: "\uf2c0", Files: "\uf0c5",
	Linked: "\uf00c", Folded: "\uf0c1", Same: "\uf24d", Missing: "\uf10c", Conflict: "\uf00d", Partial: "\uf042",
	Marked: "\uf14a", Unmarked: "\uf096", Inherited: "\uf146", Selected: "\uf0da",
	Folder: "\uf07b", FolderOpen: "\uf07c", File: "\uf15b", Link: "\uf0c1", Git: "\uf126", Sync: "\uf021",
	Stow: "\uf019", Unstow: "\uf093", New: "\uf067", Delete: "\uf1f8", Edit: "\uf040", Save: "\uf0c7",
	Search: "\uf002", Quit: "\uf08b",
	Cancel: "\uf05e", Undo: "\uf0e2", Skip: "\uf051", Diff: "\uf0ec", Import: "\uf090", Move: "\uf061", TakeOut: "\uf045",
	Warn: "\uf071", Error: "\uf057", Info: "\uf05a", Help: "\uf059",
}

// UnicodeIcons are for a terminal without a Nerd Font. None has an emoji form, which some
// terminals would draw two cells wide.
var UnicodeIcons = Icons{
	App: "◆", Machine: "◈", Packages: "▦", Profiles: "◉", Files: "≡",
	Linked: "✓", Folded: "◇", Same: "=", Missing: "○", Conflict: "✗", Partial: "◐",
	Marked: "■", Unmarked: "□", Inherited: "▣", Selected: "▸",
	Folder: "▸", FolderOpen: "▾", File: "·", Link: "→", Git: "±", Sync: "↻",
	Stow: "↓", Unstow: "↑", New: "+", Delete: "×", Edit: "✎", Save: "↧",
	Search: "⌕", Quit: "⎋",
	Cancel: "⊘", Undo: "↺", Skip: "»", Diff: "⇄", Import: "⇣", Move: "⇢", TakeOut: "⇡",
	Warn: "!", Error: "✗", Info: "i", Help: "?",
}
