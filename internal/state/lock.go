package state

import (
	"errors"
	"fmt"
	"time"
)

// ErrLockTimeout is returned when another process holds the lock for longer
// than the caller is willing to wait.
var ErrLockTimeout = errors.New("timed out waiting for the start lock")

// FileLock is an exclusive lock on a file, held by this process. The
// operating system releases it if the process dies, so a crashed client never
// leaves a lock behind. The lock file itself is never removed.
type FileLock struct {
	release func() error
}

// Lock takes the exclusive lock on path, creating the file if needed, and
// waits up to timeout for another holder to let go.
func Lock(path string, timeout time.Duration) (*FileLock, error) {
	deadline := time.Now().Add(timeout)
	for {
		release, busy, err := tryLock(path)
		if err != nil {
			return nil, fmt.Errorf("taking the start lock: %w", err)
		}
		if !busy {
			return &FileLock{release: release}, nil
		}
		if time.Now().After(deadline) {
			return nil, ErrLockTimeout
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Unlock releases the lock.
func (l *FileLock) Unlock() error {
	if l == nil || l.release == nil {
		return nil
	}
	r := l.release
	l.release = nil
	return r()
}
