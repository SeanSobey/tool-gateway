package state

import (
	"errors"
	"syscall"
)

const errorSharingViolation syscall.Errno = 32

// tryLock opens path with no sharing allowed. A second opener, in this
// process or another, gets a sharing violation until the handle is closed.
func tryLock(path string) (func() error, bool, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, false, err
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if errors.Is(err, errorSharingViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() error { return syscall.CloseHandle(h) }, false, nil
}
