//go:build !windows

package credential

import (
	"os"
	"path/filepath"
	"strconv"
)

// finalPath is the path an open file or folder really has, every symbolic
// link resolved: from /proc where there is one, else by resolving the name.
func finalPath(f *os.File) (string, error) {
	if p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd()))); err == nil {
		return p, nil
	}
	return filepath.EvalSymlinks(f.Name())
}
