package link

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// foldersFile, in State, lists the folders that andre made links in, one quoted path per line. A
// package can lose its last file in such a folder, and then only this list leads to the dead link.
const foldersFile = "folders"

// Remembered lists the folders of the home that andre made links in, for ScanWith.
func Remembered(state string) []string {
	data, err := os.ReadFile(filepath.Join(state, foldersFile))
	if err != nil {
		return nil
	}
	var out []string
	for line := range strings.Lines(string(data)) {
		if dir, err := strconv.Unquote(strings.TrimSpace(line)); err == nil {
			out = append(out, dir)
		}
	}
	return out
}

// remember adds the folder of every link that steps make to the list. It runs before the first change: a run that is killed has made links too.
func remember(state string, steps []Step) error {
	var add []string
	for _, s := range steps {
		switch {
		case s.folder:
			for _, e := range s.inside {
				if e.link != "" {
					at := filepath.Join(strings.TrimSuffix(s.Target, filepath.FromSlash(s.Rel)), filepath.FromSlash(e.rel))
					add = append(add, filepath.Dir(at))
				}
			}
		case s.Kind == KindLink, s.Kind == KindReplace, s.Kind == KindBackUp, s.Kind == KindKeepMine:
			add = append(add, filepath.Dir(s.Target))
		}
	}
	return Remember(state, add)
}

// Remember adds folders of the home to the list, and drops those that are gone. It is for links
// that andre did not make, before their files leave the repo. The caller holds andre's lock.
func Remember(state string, add []string) error {
	if len(add) == 0 {
		return nil
	}
	old := Remembered(state)
	all := slices.DeleteFunc(slices.Clone(old), func(dir string) bool {
		now, err := take(dir)
		return err == nil && !now.mode.IsDir()
	})
	all = append(all, add...)
	slices.Sort(all)
	all = slices.Compact(all)
	if slices.Equal(all, old) {
		return nil
	}
	var text strings.Builder
	for _, dir := range all {
		text.WriteString(strconv.Quote(dir) + "\n")
	}
	if err := writeAtomic(filepath.Join(state, foldersFile), text.String()); err != nil {
		return fmt.Errorf("write down the linked folders: %w", err)
	}
	return nil
}

// writeAtomic replaces a file of State. The lock is held, so one temp name is enough.
func writeAtomic(path, text string) error {
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = syncFile(f)
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return syncDir(filepath.Dir(path))
}
