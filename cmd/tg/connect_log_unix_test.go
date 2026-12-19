//go:build unix

package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestConnectLogFIFO: a FIFO named by --log is refused at once: the open
// does not wait for a reader (O_NONBLOCK; with no reader it fails), and
// were it to succeed the check after it refuses anything but a regular
// file.
func TestConnectLogFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo.log")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("no FIFO here: %v", err)
	}
	lf, err := openConnectLog(fifo, io.Discard)
	if err == nil {
		lf.close()
		t.Fatal("a FIFO was opened as the log")
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a FIFO: %v", err)
	}
}
