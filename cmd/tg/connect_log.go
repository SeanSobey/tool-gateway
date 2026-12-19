package main

import (
	"fmt"
	"io"
	"os"
)

// tg connect --log FILE: the connect window an agent opens
// for the person shows tg's failure lines on standard error, which must
// stay the terminal (the questions are asked there), so the agent could
// read only standard output. With --log, every line tg connect prints on
// standard output and standard error is also appended to the file, the
// tg: lines included. The questions are not: the prompter writes them to
// the terminal itself, and a refused answer's reason (which may quote the
// answer) goes to the terminal only (connectRun.asked). A secret typed at a
// hidden prompt is never printed anywhere, so it is never in the file; but
// a visible answer that a step took on (a host, an instance NAME, a
// whitelist pick, a host import's username in its error) is in the step
// lines that print it, as on the terminal.

// connectLog is the file --log names, opened for appending.
type connectLog struct {
	f    *os.File
	path string
	// warn is the terminal, told once when a write to the file fails.
	warn   io.Writer
	failed bool
}

// openConnectLog opens path for appending, creating it when it is missing
// (mode 0600; on Windows the folder's access list applies). It must be a
// regular file: a link, a folder or a device is refused. The file is
// opened first and then checked, so nothing can swap the path between the
// check and the open: what was opened must be a regular file and the same
// file as the path itself names (Lstat, so a link is never followed to
// pass). On Unix the open also refuses a link (O_NOFOLLOW) and does not
// wait on a FIFO (O_NONBLOCK); see logOpenFlags.
func openConnectLog(path string, warn io.Writer) (*connectLog, error) {
	notRegular := fmt.Errorf("%s is not a regular file (a link, a folder or a device is refused)", path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|logOpenFlags, 0o600)
	if err != nil {
		// A folder, a device or (on Unix) a link fails to open: say why
		// in the same words as the checks below.
		if st, lerr := os.Lstat(path); lerr == nil && !st.Mode().IsRegular() {
			return nil, notRegular
		}
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	named, err := os.Lstat(path)
	if err != nil {
		f.Close()
		return nil, err
	}
	if !opened.Mode().IsRegular() || !named.Mode().IsRegular() || !os.SameFile(opened, named) {
		f.Close()
		return nil, notRegular
	}
	return &connectLog{f: f, path: path, warn: warn}, nil
}

// write appends p; after a failure it says so once on the terminal and
// writes nothing more, and tg connect carries on.
func (l *connectLog) write(p []byte) {
	if l.failed || len(p) == 0 {
		return
	}
	if _, err := l.f.Write(p); err != nil {
		l.failed = true
		fmt.Fprintf(l.warn, "tg: the log %s cannot be written (%v); tg connect carries on without it\n", l.path, err)
	}
}

func (l *connectLog) close() { _ = l.f.Close() }

// teeWriter writes to w, and what w took to the log too.
type teeWriter struct {
	w   io.Writer
	log *connectLog
}

func (t teeWriter) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	t.log.write(p[:n])
	return n, err
}
