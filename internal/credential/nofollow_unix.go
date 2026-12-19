//go:build unix

package credential

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// openNoFollow opens the regular file name in the folder dir for reading
// without following a link at either step: the folder is opened with
// O_NOFOLLOW and O_DIRECTORY, the file relative to that open folder with
// O_NOFOLLOW (and O_NONBLOCK, so a planted pipe cannot block the open), and
// the opened file must be a regular file. A link swapped in after the
// caller's Lstat is refused with errNotPlain.
func openNoFollow(dir, name string) (*os.File, error) {
	dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, noFollowErr("open", dir, err)
	}
	defer unix.Close(dfd)
	p := filepath.Join(dir, name)
	fd, err := unix.Openat(dfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, noFollowErr("open", p, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return nil, &os.PathError{Op: "stat", Path: p, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		return nil, errNotPlain
	}
	if err := unix.SetNonblock(fd, false); err != nil {
		unix.Close(fd)
		return nil, &os.PathError{Op: "open", Path: p, Err: err}
	}
	return os.NewFile(uintptr(fd), p), nil
}

// noFollowErr turns the refusal of a link into errNotPlain: ELOOP from
// O_NOFOLLOW (EMLINK on the BSDs), ENOTDIR from O_DIRECTORY.
func noFollowErr(op, p string, err error) error {
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) || errors.Is(err, unix.ENOTDIR) {
		return errNotPlain
	}
	return &os.PathError{Op: op, Path: p, Err: err}
}
