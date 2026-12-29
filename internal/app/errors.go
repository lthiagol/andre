package app

import "strings"

// shortErr is an error that shows the home folder as ~.
type shortErr struct {
	error
	text string
}

func (e shortErr) Error() string { return e.text }
func (e shortErr) Unwrap() error { return e.error }

// ShortErr is err for people: the home folder in its text becomes ~. Every method of App already
// returns its errors so.
func (a App) ShortErr(err error) error {
	if err == nil {
		return nil
	}
	if text := shortText(err.Error(), a.Paths.Home); text != err.Error() {
		return shortErr{err, text}
	}
	return err
}

// short is ShortErr for a defer.
func (a App) short(err *error) { *err = a.ShortErr(*err) }

// shortText replaces home where it is a whole path or the start of one: not inside a longer
// path, and not at the start of a longer name.
func shortText(text, home string) string {
	if len(home) < 2 {
		return text
	}
	const around = " \t\n\"'`(),;:"
	var out strings.Builder
	for start := 0; ; {
		i := strings.Index(text[start:], home)
		if i < 0 {
			return out.String() + text[start:]
		}
		i += start
		end := i + len(home)
		out.WriteString(text[start:i])
		if (i == 0 || strings.IndexByte(around, text[i-1]) >= 0) &&
			(end == len(text) || text[end] == '/' || strings.IndexByte(around, text[end]) >= 0) {
			out.WriteByte('~')
		} else {
			out.WriteString(home)
		}
		start = end
	}
}
