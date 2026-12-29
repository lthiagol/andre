package ui

import "andre/internal/ui/kit"

// action is what a button does: its word, its icon and its tone are the same on every screen.
type action struct {
	word string
	icon func(kit.Icons) string
	tone kit.Tone
}

// Every button is made from this table, and no two words mean the same thing.
var (
	// Going on, or not.
	actApply     = action{"Apply", func(i kit.Icons) string { return i.Linked }, kit.OK}
	actCancel    = action{"Cancel", func(i kit.Icons) string { return i.Cancel }, kit.Neutral}
	actClose     = action{"Close", func(i kit.Icons) string { return i.Cancel }, kit.Neutral}
	actStay      = action{"Stay", func(i kit.Icons) string { return i.Cancel }, kit.Neutral}
	actStop      = action{"Stop", func(i kit.Icons) string { return i.Cancel }, kit.Neutral}
	actUse       = action{"Use", func(i kit.Icons) string { return i.Linked }, kit.Accent}
	actChoose    = action{"Choose", func(i kit.Icons) string { return i.Linked }, kit.Accent}
	actPlanAgain = action{"Plan again", func(i kit.Icons) string { return i.Sync }, kit.Accent}

	// Links.
	actStow          = action{"Stow", func(i kit.Icons) string { return i.Stow }, kit.Accent}
	actStowAll       = action{"Stow all", func(i kit.Icons) string { return i.Stow }, kit.Accent}
	actUseHere       = action{"Use here", func(i kit.Icons) string { return i.Stow }, kit.Accent}
	actFinish        = action{"Finish", func(i kit.Icons) string { return i.Linked }, kit.Accent}
	actUnstow        = action{"Unstow", func(i kit.Icons) string { return i.Unstow }, kit.Neutral}
	actUnlink        = action{"Unlink", func(i kit.Icons) string { return i.Unstow }, kit.Accent}
	actRemoveLinks   = action{"Remove the links", func(i kit.Icons) string { return i.Unstow }, kit.Accent}
	actLeaveCopies   = action{"Leave copies", func(i kit.Icons) string { return i.Files }, kit.Neutral}
	actForget        = action{"Forget", func(i kit.Icons) string { return i.Unstow }, kit.Accent}
	actResolve       = action{"Resolve", func(i kit.Icons) string { return i.Diff }, kit.Accent}
	actKeep          = action{"Keep", func(i kit.Icons) string { return i.Diff }, kit.Accent}
	actChooseProfile = action{"Choose profile", func(i kit.Icons) string { return i.Profiles }, kit.Accent}

	// The answers to a conflict. The chosen one gets the tone OK.
	actKeepRepo = action{"Keep repo", func(i kit.Icons) string { return i.Git }, kit.Neutral}
	actKeepMine = action{"Keep mine", func(i kit.Icons) string { return i.Machine }, kit.Neutral}
	actSkip     = action{"Skip", func(i kit.Icons) string { return i.Skip }, kit.Neutral}

	// Packages, profiles and files.
	actNew         = action{"New", func(i kit.Icons) string { return i.New }, kit.Neutral}
	actCreate      = action{"Create", func(i kit.Icons) string { return i.New }, kit.Accent}
	actClone       = action{"Clone", func(i kit.Icons) string { return i.Git }, kit.Accent}
	actOpen        = action{"Open", func(i kit.Icons) string { return i.FolderOpen }, kit.Accent}
	actRename      = action{"Rename", func(i kit.Icons) string { return i.Edit }, kit.Neutral}
	actDelete      = action{"Delete", func(i kit.Icons) string { return i.Delete }, kit.Danger}
	actEdit        = action{"Edit", func(i kit.Icons) string { return i.Edit }, kit.Neutral}
	actSave        = action{"Save", func(i kit.Icons) string { return i.Save }, kit.Accent}
	actDropChanges = action{"Drop changes", func(i kit.Icons) string { return i.Undo }, kit.Danger}
	actMark        = action{"Mark", func(i kit.Icons) string { return i.Marked }, kit.Neutral}
	actUnmark      = action{"Unmark", func(i kit.Icons) string { return i.Unmarked }, kit.Neutral}
	actFilter      = action{"Filter", func(i kit.Icons) string { return i.Search }, kit.Neutral}
	actAddFiles    = action{"Add files", func(i kit.Icons) string { return i.Import }, kit.Neutral}
	actImport      = action{"Import", func(i kit.Icons) string { return i.Import }, kit.Accent}
	actMoveTo      = action{"Move to…", func(i kit.Icons) string { return i.Move }, kit.Neutral}
	actTakeOut     = action{"Take out", func(i kit.Icons) string { return i.TakeOut }, kit.Neutral}
	actPackage     = action{"Choose package", func(i kit.Icons) string { return i.FolderOpen }, kit.Neutral}

	// Git.
	actSync         = action{"Sync", func(i kit.Icons) string { return i.Sync }, kit.Neutral}
	actDiff         = action{"Diff", func(i kit.Icons) string { return i.Diff }, kit.Neutral}
	actFiles        = action{"Files", func(i kit.Icons) string { return i.Files }, kit.Neutral}
	actLeaveOut     = action{"Leave out", func(i kit.Icons) string { return i.Skip }, kit.Neutral}
	actInclude      = action{"Include", func(i kit.Icons) string { return i.Marked }, kit.Neutral}
	actMessage      = action{"Message", func(i kit.Icons) string { return i.Edit }, kit.Neutral}
	actUseMessage   = action{"Use message", func(i kit.Icons) string { return i.Save }, kit.Accent}
	actLeaveThemOut = action{"Leave them out", func(i kit.Icons) string { return i.Skip }, kit.Accent}
	actCommitThem   = action{"Commit them (y)", func(i kit.Icons) string { return i.Git }, kit.Danger}
	actPutInRepo    = action{"Put it in the repo", func(i kit.Icons) string { return i.Git }, kit.Danger}
)

// as is the action in another tone: the main button of a dialog, or one that has nothing to do.
func (a action) as(tone kit.Tone) action { a.tone = tone; return a }

// called is the action with words that say more, such as what it waits for.
func (a action) called(word string) action { a.word = word; return a }

// button is a button that is the same as its key.
func (s *shell) button(key string, a action, disabled bool) kit.Button {
	label := a.word
	if s.o.NoColor && disabled {
		label = "(" + label + ")"
	} else if s.o.NoColor {
		label = "[" + label + "]"
	}
	return kit.Button{ID: "key:" + key, Icon: a.icon(s.icons), Label: label, Tone: a.tone, Disabled: disabled}
}
