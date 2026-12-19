package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

// notifyTimeout bounds a notification or a reply to a server's request.
const notifyTimeout = 5 * time.Second

// NewStdio returns a client for a server on stdio: messages are single lines
// of JSON, written to w and read from r. One reader goroutine reads every
// line and hands each response to the call waiting for its id, so calls can
// overlap. A line longer than maxMessage bytes ends the connection with
// ErrTooLarge, since the rest of the stream can no longer be trusted.
//
// A server that stops reading its input makes a write block once the pipe
// is full. No caller ever waits on that: each write runs on its own
// goroutine, and a call or notification gives up when its context ends or
// the connection does. Closing the client never touches w (it would wait for
// the blocked write); whoever started the server closes w or stops the
// process, which ends the blocked write.
func NewStdio(w io.Writer, r io.Reader, maxMessage int) *Client {
	t := &stdio{w: w, pending: map[int64]chan *message{}, done: make(chan struct{}), max: maxMessage}
	go t.read(r)
	return &Client{t: t}
}

type stdio struct {
	w   io.Writer
	wmu sync.Mutex
	max int

	mu      sync.Mutex
	pending map[int64]chan *message
	others  func(*message)
	err     error
	done    chan struct{}
}

func (t *stdio) write(msg []byte) error {
	if bytes.ContainsAny(msg, "\r\n") {
		return errors.New("a message may not hold a line break") // json.Marshal never writes one
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	select {
	case <-t.done:
		return ErrClosed
	default:
	}
	_, err := t.w.Write(append(msg, '\n'))
	if err != nil {
		return ErrClosed
	}
	return nil
}

func (t *stdio) roundTrip(ctx context.Context, id int64, req []byte, onOther func(*message)) (*message, error) {
	ch := make(chan *message, 1)
	t.mu.Lock()
	if t.err != nil {
		err := t.err
		t.mu.Unlock()
		return nil, err
	}
	t.pending[id] = ch
	t.others = onOther
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		delete(t.pending, id)
		t.mu.Unlock()
	}()
	if err := t.send(ctx, req); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, t.closedErr(err)
	}
	select {
	case m := <-ch:
		return m, nil
	case <-t.done:
		return nil, t.closedErr(ErrClosed)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// closedErr is the reason the connection ended, once it has.
func (t *stdio) closedErr(fallback error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return t.err
	}
	return fallback
}

func (t *stdio) notify(ctx context.Context, msg []byte) error {
	return t.send(ctx, msg)
}

// send writes one message on a goroutine of its own and waits until it is
// written, the context ends or the connection ends, whichever is first. A
// write left blocked by a server that does not read ends when the server's
// input is closed or the server is stopped.
func (t *stdio) send(ctx context.Context, msg []byte) error {
	errc := make(chan error, 1)
	go func() { errc <- t.write(msg) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return t.closedErr(ErrClosed)
	}
}

func (t *stdio) setSession(string) {}

// close ends the connection without waiting on a write: every call waiting
// gets ErrClosed. The server's input is not closed here (see NewStdio).
func (t *stdio) close() error {
	t.fail(ErrClosed)
	return nil
}

// fail ends the connection with err, once.
func (t *stdio) fail(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return
	}
	t.err = err
	close(t.done)
}

// read reads messages until the stream ends or a line is too long.
func (t *stdio) read(r io.Reader) {
	t.fail(readLines(r, t.max, t.handle))
}

// readLines reads one JSON-RPC message per line from r and hands each,
// trimmed, to handle, until the stream ends (ErrClosed; a last line with no
// line break is dropped) or a line is longer than max bytes (ErrTooLarge:
// the rest of the stream can no longer be trusted). The client reads a
// server's output with it, and the server (server.go) a client's input.
func readLines(r io.Reader, max int, handle func([]byte)) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > max+1 {
			return ErrTooLarge
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return ErrClosed
		}
		handle(bytes.TrimSpace(line))
		line = line[:0]
	}
}

// handle routes one line: a response to the call waiting for its id,
// anything else to the current call's handler of other messages. A line
// that is not a JSON-RPC message is ignored (some servers log to stdout).
func (t *stdio) handle(line []byte) {
	if len(line) == 0 {
		return
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
		return
	}
	if m.Method == "" && len(m.ID) > 0 {
		if id, ok := idOf(m.ID); ok {
			t.mu.Lock()
			ch := t.pending[id]
			t.mu.Unlock()
			if ch != nil {
				select {
				case ch <- &m:
				default: // a second answer to one id is dropped
				}
			}
		}
		return
	}
	t.mu.Lock()
	h := t.others
	t.mu.Unlock()
	if h != nil {
		go h(&m)
	}
}
