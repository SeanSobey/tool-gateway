//go:build unix

package state

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
)

func pidSelf() int { return os.Getpid() }

// ProcessAlive reports whether a process with the pid is running.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		data, readErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		return aliveFromStat(err, data, readErr, procMounted())
	}
	return false
}

// aliveFromStat decides whether a process that answered signal 0 (signalErr
// nil or EPERM) is alive, from the read of its /proc/<pid>/stat.
//
//   - A zombie still answers the signal; it is gone.
//   - The file is missing although /proc is mounted, and the signal was
//     ours to send: the zombie was reaped between the signal and the read,
//     so the process is gone. With EPERM the process is another user's, and
//     /proc mounted with hidepid hides it while it runs, so it stays alive.
//   - No /proc (other unixes), or any other read error: the signal's answer
//     stands, and the process is alive.
func aliveFromStat(signalErr error, stat []byte, readErr error, procMounted bool) bool {
	if readErr == nil {
		f := statFields(stat)
		return len(f) == 0 || f[0] != "Z"
	}
	if errors.Is(readErr, os.ErrNotExist) && procMounted && signalErr == nil {
		return false
	}
	return true
}

// procMounted reports whether this system has a Linux-style /proc, checked
// once.
var procMounted = sync.OnceValue(func() bool {
	_, err := os.Stat("/proc/self/stat")
	return err == nil
})

// statFields returns the fields of /proc/<pid>/stat after the command name,
// starting with the state field (field 3).
func statFields(data []byte) []string {
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return nil
	}
	return strings.Fields(string(data[i+1:]))
}

// startID returns the process start time in clock ticks since boot, field 22
// of /proc/<pid>/stat. It is empty where /proc does not exist.
func startID(pid int) (string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", errNoAccess
		}
		return "", err
	}
	f := statFields(data)
	if len(f) < 20 {
		return "", errors.New("short stat line")
	}
	return f[19], nil
}

// processInfo returns the executable, start time and arguments of pid from
// /proc. Where /proc does not exist the process cannot be inspected.
func processInfo(pid int) (string, string, []string, error) {
	exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", "", nil, errNoAccess
		}
		return "", "", nil, err
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	id, err := startID(pid)
	if err != nil {
		return "", "", nil, err
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return "", "", nil, err
	}
	args := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	return exe, id, args, nil
}

func samePath(a, b string) bool {
	return normalPath(a) == normalPath(b)
}

func kill(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}
