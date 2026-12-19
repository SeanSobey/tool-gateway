//go:build unix

package runner

import (
	"errors"
	"os/exec"
	"sync"
	"syscall"
)

// tree holds a backend and its descendants in a new process group, so one
// signal to the group stops all of them. A descendant that starts its own
// session escapes the group; that is accepted for local mode.
type tree struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	pid int
}

func (t *tree) prepare(cmd *exec.Cmd) {
	t.cmd = cmd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func (t *tree) attach(cmd *exec.Cmd) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pid = cmd.Process.Pid
	return nil
}

func (t *tree) kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pid > 0 {
		if err := syscall.Kill(-t.pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	if t.cmd != nil && t.cmd.Process != nil {
		return t.cmd.Process.Kill()
	}
	return nil
}

func (t *tree) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pid > 0 {
		_ = syscall.Kill(-t.pid, syscall.SIGKILL)
		t.pid = 0
	}
}
