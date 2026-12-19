// Package runner starts a CLI backend with an argument list, a clean
// environment, a neutral working folder, a time limit and an output limit.
//
// It never uses a shell and never joins arguments into a string. Standard
// input is the null device, so the backend reads end-of-file at once (only a
// login import, is given its secret there instead). The
// backend and every process it starts are held together (a job object on
// Windows, a process group on Unix) so that a timeout, an output overflow or
// the end of the run stops all of them.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Spec is one run.
type Spec struct {
	Path      string        // absolute path of the program
	Args      []string      // arguments after the program name
	Env       []string      // the complete environment, NAME=value
	Dir       string        // working folder
	Timeout   time.Duration // stop after this long
	MaxOutput int           // stop when standard output and error together exceed this many bytes
	// Stdin, when not nil, is what the program reads on standard input,
	// then end-of-file: only a login import's secret, which is never
	// put into an argument, a file or the environment.
	Stdin []byte
}

// Result is what a run produced.
type Result struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
	// TimedOut and Overflow say why the run was stopped early. At most one
	// is true.
	TimedOut bool
	Overflow bool
	// Canceled is true when the caller's context ended the run.
	Canceled bool
	Duration time.Duration
}

var errOverflow = errors.New("output limit reached")

// Run runs the program and waits for it and its process tree to end. An
// error means the program could not be started; a program that ran and
// failed gives a Result with its exit code.
func Run(ctx context.Context, s Spec) (*Result, error) {
	if s.Timeout <= 0 || s.MaxOutput <= 0 {
		return nil, errors.New("runner: timeout and output limit must be set")
	}
	cctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	tctx, tcancel := context.WithTimeout(cctx, s.Timeout)
	defer tcancel()

	if n := CommandLineLength(s.Path, s.Args); n > MaxCommandLine {
		return nil, fmt.Errorf("runner: the command line would be %d characters, above the limit of %d", n, MaxCommandLine)
	}
	cmd := exec.CommandContext(tctx, s.Path, s.Args...)
	cmd.Env = s.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	cmd.Dir = s.Dir
	cmd.Stdin = nil // the null device
	if s.Stdin != nil {
		cmd.Stdin = bytes.NewReader(s.Stdin)
	}

	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd.Stdout = outW
	cmd.Stderr = errW

	t := &tree{}
	t.prepare(cmd)
	cmd.Cancel = func() error { return t.kill() }

	start := time.Now()
	err = cmd.Start()
	outW.Close()
	errW.Close()
	if err != nil {
		outR.Close()
		errR.Close()
		return nil, err
	}
	if err := t.attach(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		outR.Close()
		errR.Close()
		return nil, fmt.Errorf("runner: holding the process tree: %w", err)
	}

	c := &capture{limit: s.MaxOutput, onOverflow: func() { cancel(errOverflow) }}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); c.read(outR, &c.stdout) }()
	go func() { defer wg.Done(); c.read(errR, &c.stderr) }()
	go func() { wg.Wait(); close(done) }()

	_ = cmd.Wait()
	res := &Result{Duration: time.Since(start)}
	// Stop anything the backend left running. Its pipes then close.
	t.close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		// A process escaped the tree and still holds a pipe. Stop reading.
	}
	outR.Close()
	errR.Close()

	c.mu.Lock()
	res.Stdout = append([]byte(nil), c.stdout...)
	res.Stderr = append([]byte(nil), c.stderr...)
	res.Overflow = c.over
	c.mu.Unlock()
	res.ExitCode = -1
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	switch {
	case res.Overflow:
	case errors.Is(tctx.Err(), context.DeadlineExceeded):
		res.TimedOut = true
	case ctx.Err() != nil:
		res.Canceled = true
	}
	return res, nil
}

// capture collects standard output and error up to a combined limit, and
// keeps draining the pipes after it so the backend never blocks on a full
// pipe before it is stopped.
type capture struct {
	limit      int
	onOverflow func()

	mu     sync.Mutex
	total  int
	over   bool
	stdout []byte
	stderr []byte
}

func (c *capture) read(r io.Reader, dst *[]byte) {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			c.mu.Lock()
			room := c.limit - c.total
			take := n
			if take > room {
				take = room
			}
			if take > 0 {
				*dst = append(*dst, buf[:take]...)
				c.total += take
			}
			fire := false
			if n > take && !c.over {
				c.over = true
				fire = true
			}
			c.mu.Unlock()
			if fire {
				c.onOverflow()
			}
		}
		if err != nil {
			return
		}
	}
}

// BuildEnv builds a backend's environment from nothing: the names in base
// that are set in this process, then set (the pack's variables and the
// connection's), which win over base. Nothing else passes through.
func BuildEnv(base []string, set map[string]string) []string {
	vals := map[string]string{}
	var order []string
	put := func(k, v string) {
		key := envKey(k)
		if _, ok := vals[key]; !ok {
			order = append(order, key)
		}
		vals[key] = k + "=" + v
	}
	for _, name := range base {
		if v, ok := os.LookupEnv(name); ok {
			put(name, v)
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		put(k, set[k])
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, vals[k])
	}
	return out
}

// Probe runs a program to read its version: the first capture group of
// pattern found in its standard output, or failing that its standard error.
// The program is stopped after limit (the pack's executable.version
// .probe_seconds, or the core's default).
func Probe(ctx context.Context, path string, args, env []string, dir string, pattern *regexp.Regexp, limit time.Duration) (string, error) {
	res, err := Run(ctx, Spec{Path: path, Args: args, Env: env, Dir: dir, Timeout: limit, MaxOutput: 64 * 1024})
	if err != nil {
		return "", err
	}
	if res.TimedOut {
		return "", fmt.Errorf("version probe timed out after %s", limit)
	}
	for _, out := range [][]byte{res.Stdout, res.Stderr} {
		if m := pattern.FindSubmatch(out); m != nil && len(m) > 1 {
			return strings.TrimSpace(string(m[1])), nil
		}
	}
	return "", fmt.Errorf("version not found in the output of %s (exit code %d)", strings.Join(args, " "), res.ExitCode)
}
