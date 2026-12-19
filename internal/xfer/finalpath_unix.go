//go:build !windows

package xfer

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

// FinalPath is the path an open file or folder really has, every symbolic
// link resolved: from /proc where there is one, else by resolving the name
// and checking it is still the open file. An error means the real path
// cannot be had, and the caller refuses.
func FinalPath(f *os.File) (string, error) {
	if p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd()))); err == nil && filepath.IsAbs(p) {
		return p, nil
	}
	p, err := filepath.EvalSymlinks(f.Name())
	if err != nil {
		return "", err
	}
	a, err1 := f.Stat()
	b, err2 := os.Stat(p)
	if err1 != nil || err2 != nil || !os.SameFile(a, b) {
		return "", errors.New("the real path cannot be had")
	}
	return p, nil
}
