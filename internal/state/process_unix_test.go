//go:build unix

package state

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
	"testing"
)

// TestAliveFromStat: the decision ProcessAlive takes after signal 0
// answered, for every outcome of reading /proc/<pid>/stat.
func TestAliveFromStat(t *testing.T) {
	running := []byte("4242 (tg) S 1 4242 4242 0 -1 4194560")
	zombie := []byte("4242 (tg (core)) Z 1 4242 4242 0 -1 4194560")
	notExist := &fs.PathError{Op: "open", Path: "/proc/4242/stat", Err: syscall.ENOENT}
	denied := &fs.PathError{Op: "open", Path: "/proc/4242/stat", Err: syscall.EACCES}
	for _, c := range []struct {
		name        string
		signalErr   error
		stat        []byte
		readErr     error
		procMounted bool
		want        bool
	}{
		{"running", nil, running, nil, true, true},
		{"running, another user's", syscall.EPERM, running, nil, true, true},
		{"zombie", nil, zombie, nil, true, false},
		{"zombie, another user's", syscall.EPERM, zombie, nil, true, false},
		{"unreadable stat line", nil, []byte("garbage"), nil, true, true},
		{"reaped between the signal and the read", nil, nil, notExist, true, false},
		{"hidden by hidepid while it runs", syscall.EPERM, nil, notExist, true, true},
		{"no /proc on this system", nil, nil, notExist, false, true},
		{"no /proc, another user's", syscall.EPERM, nil, notExist, false, true},
		{"permission denied", nil, nil, denied, true, true},
		{"other read error", nil, nil, errors.New("I/O error"), true, true},
	} {
		if got := aliveFromStat(c.signalErr, c.stat, c.readErr, c.procMounted); got != c.want {
			t.Errorf("%s: alive = %t, want %t", c.name, got, c.want)
		}
	}
}

// TestProcessAliveSelf: this process is alive, and a pid that cannot be
// one is not.
func TestProcessAliveSelf(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Error("this process is reported gone")
	}
	for _, pid := range []int{0, -1} {
		if ProcessAlive(pid) {
			t.Errorf("pid %d is reported alive", pid)
		}
	}
}
