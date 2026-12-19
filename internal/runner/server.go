package runner

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// ServerSpec is a long-running backend: an MCP server the core keeps for one
// connection. Like Run it starts the program with an argument list, a
// complete environment and a working folder, and never through a shell;
// unlike Run it does not wait, and the caller talks to it over its standard
// input and output.
type ServerSpec struct {
	Path string   // absolute path of the program
	Args []string // arguments after the program name
	Env  []string // the complete environment, NAME=value
	Dir  string   // working folder
}

// stderrTail is how much of a server's standard error is kept, the last
// bytes only, for the core's log when the server fails: 4 KiB, plus room
// for the longest secret (8 KiB), so the caller can mask a secret whole
// before it shows only the end.
const stderrTail = 4096 + 8192

// Process is a running server and every process it starts, held together
// as Run holds a backend (a job object on Windows, a process group on Unix),
// so stopping it stops all of them.
type Process struct {
	cmd    *exec.Cmd
	tree   *tree
	stdin  *os.File
	stdout *os.File

	mu       sync.Mutex
	tail     []byte
	exited   chan struct{}
	done     chan struct{}
	exitCode int
	stopped  bool
}

// StartServer starts a server. Its standard input and output are pipes the
// caller reads and writes through Stdin and Stdout; its standard error is
// drained and the last few kilobytes kept (StderrTail).
func StartServer(s ServerSpec) (*Process, error) {
	if n := CommandLineLength(s.Path, s.Args); n > MaxCommandLine {
		return nil, fmt.Errorf("runner: the command line would be %d characters, above the limit of %d", n, MaxCommandLine)
	}
	cmd := exec.Command(s.Path, s.Args...)
	cmd.Env = s.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	cmd.Dir = s.Dir

	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	t := &tree{}
	t.prepare(cmd)
	err = cmd.Start()
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return nil, err
	}
	if err := t.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		inW.Close()
		outR.Close()
		errR.Close()
		return nil, fmt.Errorf("runner: holding the process tree: %w", err)
	}
	p := &Process{cmd: cmd, tree: t, stdin: inW, stdout: outR, exited: make(chan struct{}), done: make(chan struct{}), exitCode: -1}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		buf := make([]byte, 4096)
		for {
			n, err := errR.Read(buf)
			if n > 0 {
				p.mu.Lock()
				p.tail = append(p.tail, buf[:n]...)
				if len(p.tail) > stderrTail {
					p.tail = append([]byte(nil), p.tail[len(p.tail)-stderrTail:]...)
				}
				p.mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		// Stop anything the server left running; its pipes then close.
		t.close()
		p.mu.Lock()
		if cmd.ProcessState != nil {
			p.exitCode = cmd.ProcessState.ExitCode()
		}
		p.mu.Unlock()
		close(p.exited)
		// Done waits for standard error to be read to its end, which comes
		// once every process holding it is gone: the whole tree was just
		// stopped (on Unix a descendant that started its own session
		// escapes the group, accepted for local mode, and can hold it).
		<-drained
		errR.Close()
		close(p.done)
	}()
	return p, nil
}

// Stdin is the server's standard input.
func (p *Process) Stdin() io.WriteCloser { return p.stdin }

// Stdout is the server's standard output.
func (p *Process) Stdout() io.ReadCloser { return p.stdout }

// Exited is closed when the server has exited and been collected, and the
// rest of its tree stopped.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// Done is closed after Exited, once the server's standard error has been
// read to its end, so StderrTail is complete.
func (p *Process) Done() <-chan struct{} { return p.done }

// Pid is the server's process id.
func (p *Process) Pid() int { return p.cmd.Process.Pid }

// ExitCode is the server's exit code once Done is closed; -1 before that,
// or when it was killed without one.
func (p *Process) ExitCode() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitCode
}

// StderrTail is the last bytes the server wrote to standard error.
func (p *Process) StderrTail() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]byte(nil), p.tail...)
}

// Stopped reports whether Stop was called.
func (p *Process) Stopped() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

// Stop ends the server and waits until it has exited. With a grace above
// zero it first closes the server's standard input, which tells an MCP
// server on stdio to exit, and stops the whole tree if it is still running
// after grace; with none it stops the tree at once. Closing the input runs
// on its own goroutine: a server that has stopped reading leaves a write
// blocked on that pipe, and closing it waits for the write, which ends only
// when the tree is stopped.
func (p *Process) Stop(grace time.Duration) error {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	if grace > 0 {
		go func() { _ = p.stdin.Close() }()
		t := time.NewTimer(grace)
		defer t.Stop()
		select {
		case <-p.exited:
		case <-t.C:
		}
	}
	select {
	case <-p.exited:
	default:
		_ = p.tree.kill() // a tree that is already gone gives an error; exited still closes
		<-p.exited
	}
	go func() { _ = p.stdin.Close() }()
	_ = p.stdout.Close()
	return nil
}

// Kill stops the whole tree at once, without waiting for it to exit.
func (p *Process) Kill() {
	p.mu.Lock()
	p.stopped = true
	p.mu.Unlock()
	_ = p.tree.kill()
}
