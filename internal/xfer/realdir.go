package xfer

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

// RealDir is the real path of an existing folder: opened, checked to be a
// folder, and its path taken from the handle (FinalPath), so a junction,
// a symbolic link or a short (8.3) name anywhere on it is resolved. Roots
// and the folders they are compared with are taken in this form, so a
// working folder reached through a junction is judged by where it really is.
func RealDir(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", errors.New("it is not a folder")
	}
	real, err := FinalPath(f)
	if err != nil {
		return "", err
	}
	return filepath.Clean(real), nil
}

// shortNameRe matches a Windows short (8.3) name: a "~" and digits at the
// end of the name or just before its extension (CLAUDE~1, PROGRA~2.TXT).
var shortNameRe = regexp.MustCompile(`~[0-9]+(\.[^.]*)?$`)

// ShortName reports whether a path segment looks like a Windows short (8.3)
// name. Windows gives one to most long names, and a dot folder's short name
// has no leading dot (.claude is CLAUDE~1), so such a name could open a
// dot folder past the dot rule. Refused on every platform, on purpose.
func ShortName(seg string) bool { return shortNameRe.MatchString(seg) }
