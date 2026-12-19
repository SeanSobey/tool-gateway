package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// maxCoreLog is the size at which core.log is set aside as core.log.old when
// a new core starts.
const maxCoreLog = 5 << 20

// Ensure returns a running core, starting one if none answers. Starting is
// serialised by a lock file, so two clients starting at once end up with one
// core. A state file whose core does not answer is replaced only after
// confirming its pid is gone or is not a tg core; a confirmed tg core that
// does not answer is stopped first.
func (c *Client) Ensure() (*state.CoreState, error) {
	if c.Remote != nil {
		return c.ensureRemote()
	}
	if s, err := state.ReadState(c.Dir); err == nil {
		if _, err := Health(s, time.Second); err == nil {
			return s, nil
		}
	}
	if err := state.Ensure(c.Dir); err != nil {
		return nil, err
	}
	lock, err := state.Lock(filepath.Join(c.Dir, state.LockFile), c.StartTimeout+5*time.Second)
	if err != nil {
		return nil, err
	}
	defer lock.Unlock()

	// Another client may have started a core while this one waited.
	s, err := state.ReadState(c.Dir)
	if err == nil {
		if err := c.clearStale(s); err != nil {
			if errors.Is(err, errHealthy) {
				return s, nil
			}
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		// An unreadable state file names no process; it is safe to replace.
		if err := state.RemoveStale(c.Dir); err != nil {
			return nil, err
		}
	}
	return c.start()
}

var errHealthy = errors.New("the core is healthy")

// ensureRemote is Ensure for a remote core: it checks that the core
// answers, over HTTPS with its pinned certificate and its token, and never
// starts one: a core in a container is started by Docker.
func (c *Client) ensureRemote() (*state.CoreState, error) {
	s, err := c.Remote.state()
	if err != nil {
		return nil, err
	}
	if _, err := Health(s, 5*time.Second); err != nil {
		if IsUnavailable(err) {
			return nil, err // a refused certificate, not a core that does not answer
		}
		return nil, fmt.Errorf("the core at %s does not answer (%v); tg never starts a core it reaches over %s: start its container", c.Remote.Base, err, wire.EnvCoreURL)
	}
	return s, nil
}

// clearStale decides what to do with a state file whose core did not
// answer at first try. It returns errHealthy if the core answers after all.
func (c *Client) clearStale(s *state.CoreState) error {
	for i := 0; i < 3; i++ {
		if _, err := Health(s, time.Second); err == nil {
			return errHealthy
		}
	}
	switch id := state.Identify(s); id {
	case state.Gone, state.Other:
		return state.RemoveStale(c.Dir)
	case state.Core:
		// Confirmed to be the recorded tg serve, but it does not answer.
		if _, err := state.StopCore(s); err != nil {
			return fmt.Errorf("the core (pid %d) does not answer and could not be stopped: %v", s.PID, err)
		}
		for i := 0; i < 100 && state.ProcessAlive(s.PID); i++ {
			time.Sleep(20 * time.Millisecond)
		}
		return state.RemoveStale(c.Dir)
	default:
		return fmt.Errorf("the core recorded in %s (pid %d) does not answer, and that process could not be checked; stop it, or remove the file once you know it is not a tg core",
			filepath.Join(c.Dir, state.StateFile), s.PID)
	}
}

// start launches `tg serve` detached, logging to core.log, and waits until it
// answers, it exits, or the start timeout passes.
func (c *Client) start() (*state.CoreState, error) {
	logPath := filepath.Join(c.Dir, state.CoreLog)
	if st, err := os.Stat(logPath); err == nil && st.Size() > maxCoreLog {
		_ = os.Rename(logPath, logPath+".old")
	}
	logf, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	defer logf.Close()

	newCmd := func() *exec.Cmd {
		cmd := exec.Command(c.Exe, "serve")
		cmd.Dir = c.Dir
		cmd.Stdout = logf
		cmd.Stderr = logf
		// The core inherits this environment (it needs PATH to find the
		// backends), without any token, and is pinned to the same state
		// folder.
		cmd.Env = coreEnv(os.Environ(), c.Dir)
		return cmd
	}
	cmd, err := startDetached(newCmd)
	if err != nil {
		return nil, fmt.Errorf("starting the core: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	deadline := time.Now().Add(c.StartTimeout)
	for {
		select {
		case err := <-exited:
			return nil, fmt.Errorf("the core exited during start (%v); last lines of %s:\n%s", err, logPath, tail(logPath, 8))
		default:
		}
		if s, err := state.ReadState(c.Dir); err == nil && s.PID == cmd.Process.Pid {
			if _, err := Health(s, 500*time.Millisecond); err == nil {
				return s, nil
			}
		}
		if time.Now().After(deadline) {
			// This process started it, so it is certainly ours to stop.
			_ = cmd.Process.Kill()
			return nil, fmt.Errorf("the core did not answer within %s; see %s", c.StartTimeout, logPath)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// tail returns the last n lines of a file, indented.
func tail(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return "  (no log)"
	}
	if len(data) > 8192 {
		data = data[len(data)-8192:]
	}
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i := range lines {
		lines[i] = "  " + strings.TrimRight(lines[i], "\r")
	}
	return strings.Join(lines, "\n")
}

// Start starts a core if none is running and prints its status.
func (c *Client) Start(stdout, stderr io.Writer) int {
	s, err := c.Ensure()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", unavailable(err))
		return wire.ExitUnavailable
	}
	if c.Remote != nil {
		return c.remoteStatus(stdout, stderr)
	}
	printStatus(stdout, c.Dir, s)
	return 0
}

// Status prints whether a core is running. It exits 0 when one answers and 1
// when none does.
func (c *Client) Status(stdout, stderr io.Writer) int {
	if c.Remote != nil {
		return c.remoteStatus(stdout, stderr)
	}
	s, err := state.ReadState(c.Dir)
	if err != nil {
		fmt.Fprintf(stdout, "not running (state folder %s)\n", c.Dir)
		return 1
	}
	if _, err := Health(s, 2*time.Second); err != nil {
		fmt.Fprintf(stdout, "not answering: pid %d recorded in %s is %s (%v)\n", s.PID, filepath.Join(c.Dir, state.StateFile), state.Identify(s), err)
		return 1
	}
	printStatus(stdout, c.Dir, s)
	return 0
}

// remoteStatus prints a remote core's status: 0 when it answers, 1 when
// it does not (its container is stopped, say), and 124 with the same tg:
// line as every other command when the client refuses it: a missing token
// or a certificate that does not match.
func (c *Client) remoteStatus(stdout, stderr io.Writer) int {
	s, err := c.Remote.state()
	var h *wire.Health
	if err == nil {
		h, err = Health(s, 5*time.Second)
	}
	switch {
	case IsUnavailable(err):
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	case err != nil:
		fmt.Fprintf(stdout, "not answering: the core at %s (%v)\n", c.Remote.Base, err)
		return 1
	}
	fmt.Fprintf(stdout, "running: the core at %s (docker mode), pid %d in its container, version %s\nclient folder: %s\n", c.Remote.Base, h.PID, h.Version, c.Remote.Dir)
	return 0
}

func printStatus(w io.Writer, dir string, s *state.CoreState) {
	fmt.Fprintf(w, "running: pid %d, port %d, version %s, started %s\nstate folder: %s\n",
		s.PID, s.Port, s.Version, s.StartedAt.Local().Format(time.RFC3339), dir)
}

// Stop asks the core to stop and waits for it to exit. A core that does not
// answer is stopped only after confirming its pid is the recorded tg serve.
func (c *Client) Stop(stdout, stderr io.Writer) int {
	if c.Remote != nil {
		return c.stopRemote(stdout, stderr)
	}
	s, err := state.ReadState(c.Dir)
	if err != nil {
		fmt.Fprintln(stdout, "not running")
		return 0
	}
	resp := &wire.ExecResponse{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := post(ctx, s, wire.PathStop, s.Token, struct{}{}, resp); err != nil {
		switch id, kerr := state.StopCore(s); {
		case kerr != nil:
			fmt.Fprintf(stderr, "tg: the core (pid %d) does not answer and could not be stopped: %v\n", s.PID, kerr)
			return wire.ExitGatewayError
		case id == state.Unknown:
			fmt.Fprintf(stderr, "tg: the core (pid %d) does not answer and that process could not be checked; it was left alone\n", s.PID)
			return wire.ExitGatewayError
		default:
			_ = state.RemoveStale(c.Dir)
			if id == state.Core {
				fmt.Fprintf(stdout, "stopped core %d, which did not answer\n", s.PID)
			} else {
				fmt.Fprintf(stdout, "not running (removed a stale state file for pid %d, which is %s)\n", s.PID, id)
			}
			return 0
		}
	}
	// Requests in flight finish first, so allow for a backend's timeout.
	deadline := time.Now().Add(90 * time.Second)
	for state.ProcessAlive(s.PID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if state.ProcessAlive(s.PID) {
		fmt.Fprintf(stderr, "tg: core %d was asked to stop and is still running\n", s.PID)
		return wire.ExitGatewayError
	}
	fmt.Fprintf(stdout, "stopped core %d\n", s.PID)
	return 0
}

// coreEnv is the environment of a core the client starts: the client's,
// pinned to the state folder, without TG_SCOPE or any other TG_ variable
// that names a token (D58). A core started by a subagent's tg (tg mcp
// included) must never hold that subagent's scope token: the core reads
// tokens only from requests, and its environment reaches every process
// it starts and anything that can read it. Names are compared ignoring
// case, as Windows does.
func coreEnv(environ []string, home string) []string {
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		up := strings.ToUpper(name)
		if up == wire.EnvScope || up == state.EnvHome || (strings.HasPrefix(up, "TG_") && strings.Contains(up, "TOKEN")) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, state.EnvHome+"="+home)
}

// stopRemote asks a remote core to stop. Its process is in its
// container, so the client cannot wait for it or stop it any other way;
// Docker's restart policy decides what happens next.
func (c *Client) stopRemote(stdout, stderr io.Writer) int {
	s, err := c.Remote.state()
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitUnavailable
	}
	resp := &wire.ExecResponse{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := post(ctx, s, wire.PathStop, s.Token, struct{}{}, resp); err != nil {
		if IsUnavailable(err) {
			fmt.Fprintf(stderr, "tg: %v\n", err)
			return wire.ExitUnavailable
		}
		fmt.Fprintf(stderr, "tg: the core at %s did not take the stop: %v\n", c.Remote.Base, err)
		return wire.ExitGatewayError
	}
	fmt.Fprintf(stdout, "asked the core at %s to stop\n", c.Remote.Base)
	return 0
}
