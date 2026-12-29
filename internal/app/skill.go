package app

import (
	"andre/internal/link"
	"andre/internal/machine"
)

// WriteSkill puts the andre skill at path. write does it, and returns the file that it replaced, ""
// when there was none. It runs under the lock that every change takes, and a write that worked is
// in the activity log. Nothing is locked or logged when write is not called, so a dry run and a
// skill that is there already leave no state folder.
func (a App) WriteSkill(path string, write func() (replaced string, err error)) (replaced string, err error) {
	unlock, err := a.lock("")
	if err != nil {
		return "", err
	}
	defer unlock()
	replaced, err = write()
	if err != nil {
		return "", err
	}
	// No config.yml is no reason to leave the skill out of the log: its facts are empty then.
	cfg, _ := machine.Load(a.Paths)
	rep := link.Report{}
	if replaced != "" {
		rep.Saved = []link.Saved{{Path: path, Copy: replaced}}
	}
	a.logChange(&Change{Title: "Install the andre skill", logged: Activity{Do: "skill", Files: []string{path}},
		was: cfg, now: cfg}, rep, false)
	return replaced, nil
}
