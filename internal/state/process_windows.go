package state

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

const (
	processQueryLimitedInformation = 0x1000
	processTerminate               = 0x0001
	stillActive                    = 259
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
)

func pidSelf() int { return os.Getpid() }

func openProcess(pid int, access uint32) (syscall.Handle, error) {
	h, err := syscall.OpenProcess(access, false, uint32(pid))
	if err != nil {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			return 0, errNoAccess
		}
		return 0, err
	}
	return h, nil
}

// ProcessAlive reports whether a process with the pid is running.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := openProcess(pid, processQueryLimitedInformation)
	if errors.Is(err, errNoAccess) {
		return true // it exists, but belongs to someone else
	}
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

func imagePath(h syscall.Handle) (string, error) {
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	r, _, err := procQueryFullProcessImageNameW.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r == 0 {
		return "", err
	}
	return syscall.UTF16ToString(buf[:n]), nil
}

func creationTime(h syscall.Handle) (string, error) {
	var created, exited, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return "", err
	}
	return strconv.FormatInt(created.Nanoseconds(), 10), nil
}

func startID(pid int) (string, error) {
	h, err := openProcess(pid, processQueryLimitedInformation)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(h)
	return creationTime(h)
}

// processInfo returns the executable and creation time of pid. Windows gives
// no cheap way to read another process's arguments, so args is nil; the
// creation time recorded by the core itself identifies the run instead.
func processInfo(pid int) (string, string, []string, error) {
	h, err := openProcess(pid, processQueryLimitedInformation)
	if err != nil {
		return "", "", nil, err
	}
	defer syscall.CloseHandle(h)
	exe, err := imagePath(h)
	if err != nil {
		return "", "", nil, err
	}
	id, err := creationTime(h)
	if err != nil {
		return "", "", nil, err
	}
	return exe, id, nil, nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(normalPath(a), normalPath(b))
}

func kill(pid int) error {
	h, err := openProcess(pid, processTerminate)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	return syscall.TerminateProcess(h, 1)
}
