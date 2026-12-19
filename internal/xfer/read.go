package xfer

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
)

// Hooks let a test act between the steps of ReadFile: after the name was
// looked at (Lstat) and before it is opened, and after it is opened and
// before it is read. Nil hooks do nothing.
//
// Check, when set, is not a test hook: it is called with the open handle
// before anything is read, and an error from it refuses the file (the
// client checks the handle's real path against its root there).
type Hooks struct {
	AfterLstat func()
	AfterOpen  func()
	Check      func(f *os.File) error
}

// ErrNotFound is ReadFile's error for a name that does not exist.
var ErrNotFound = errors.New("the file does not exist")

// ReadFile reads the regular file name inside root, at most max bytes,
// opened once: the name must be a plain file (not a link, junction or other
// reparse point, not a folder or device); the file opened must be the very
// file looked at (so one swapped in between is refused), have one hard link
// and be at most max bytes by its open handle; it is read through a limit of
// its size plus one, and refused if it grew or shrank while it was read.
// root's own checks keep the name inside it. Errors name the rule, never the
// content.
func ReadFile(root *os.Root, name string, max int64, h Hooks) ([]byte, error) {
	before, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, errors.New("the file cannot be looked at")
	}
	if !before.Mode().IsRegular() || IsReparse(before) {
		return nil, errors.New("the path is not a plain file (a link, junction, folder or device)")
	}
	if h.AfterLstat != nil {
		h.AfterLstat()
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, errors.New("the file cannot be opened")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, errors.New("the opened file cannot be looked at")
	}
	// SameFile catches a different file only while the old one still
	// exists: a file removed and replaced may get its freed inode (Linux
	// reuses one at once) and pass. A swapped-in file is in any case held to
	// every other rule (a regular file, one hard link, its real path inside
	// the root with no dot or short-name part), so inode reuse gives nothing
	// those checks do not already refuse.
	if !st.Mode().IsRegular() || !os.SameFile(before, st) {
		return nil, errors.New("the file changed between looking at it and opening it (a link or another file in its place)")
	}
	n, err := LinkCount(f)
	if err != nil {
		return nil, errors.New("the file's hard links cannot be counted")
	}
	if n != 1 {
		return nil, errors.New("the file has more than one hard link, so it may be another file's contents")
	}
	if h.Check != nil {
		if err := h.Check(f); err != nil {
			return nil, err
		}
	}
	size := st.Size()
	if size > max {
		return nil, fmt.Errorf("the file is %d bytes, more than the %d allowed", size, max)
	}
	if h.AfterOpen != nil {
		h.AfterOpen()
	}
	data, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil {
		return nil, errors.New("the file cannot be read")
	}
	if int64(len(data)) != size {
		return nil, errors.New("the file changed size while it was read")
	}
	return data, nil
}
