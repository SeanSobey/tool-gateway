package state

import (
	"errors"
	"path/filepath"
)

// Identity is what a pid recorded in a state file turned out to be.
type Identity int

// The possible identities of a recorded pid.
const (
	// Gone: no process has the pid.
	Gone Identity = iota
	// Other: a process has the pid, but it is not the core that wrote the
	// state file (another program, or a process this user cannot inspect).
	Other
	// Core: the process is the recorded core: same executable and same
	// creation time (Windows) or same executable, start time and `serve`
	// argument (Linux).
	Core
	// Unknown: a process has the pid and it could not be inspected well
	// enough to decide. It must not be stopped and its state file must not
	// be replaced.
	Unknown
)

// String names the identity.
func (i Identity) String() string {
	switch i {
	case Gone:
		return "gone"
	case Other:
		return "other"
	case Core:
		return "core"
	}
	return "unknown"
}

// errNoAccess is returned by processInfo when the operating system refuses to
// let this user inspect the process. A core started by this user can always be
// inspected, so such a process is not ours.
var errNoAccess = errors.New("access denied")

// Identify decides whether the pid recorded in s is still the core that
// wrote s.
func Identify(s *CoreState) Identity {
	if s == nil || s.PID <= 0 {
		return Gone
	}
	if !ProcessAlive(s.PID) {
		return Gone
	}
	exe, startID, args, err := processInfo(s.PID)
	if errors.Is(err, errNoAccess) {
		return Other
	}
	if err != nil {
		if !ProcessAlive(s.PID) {
			return Gone
		}
		return Unknown
	}
	if s.Exe == "" || !samePath(exe, s.Exe) {
		return Other
	}
	if startID != "" && s.StartID != "" && startID != s.StartID {
		return Other
	}
	if args != nil && (len(args) < 2 || args[1] != "serve") {
		return Other
	}
	if (startID == "" || s.StartID == "") && args == nil {
		return Unknown
	}
	return Core
}

// SelfStartID returns the start identifier of the current process, for the
// state file.
func SelfStartID() string {
	id, err := startID(pidSelf())
	if err != nil {
		return ""
	}
	return id
}

// StopCore stops the process recorded in s, but only after Identify confirms
// that it is that core. It returns the identity it found.
func StopCore(s *CoreState) (Identity, error) {
	id := Identify(s)
	if id != Core {
		return id, nil
	}
	return id, kill(s.PID)
}

// normalPath resolves links and short names so that two spellings of one
// file compare equal.
func normalPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	return filepath.Clean(p)
}
