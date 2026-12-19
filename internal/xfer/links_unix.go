//go:build !windows

package xfer

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// LinkCount is the number of hard links of an open file, from its handle.
func LinkCount(f *os.File) (uint64, error) {
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("the file's link count cannot be read")
	}
	return uint64(st.Nlink), nil
}

// IsReparse reports false: only Windows has reparse points. A symbolic link
// shows in the mode Lstat gives.
func IsReparse(fs.FileInfo) bool { return false }
