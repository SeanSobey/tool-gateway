package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// NewHTTP returns a client for a server that speaks streamable HTTP at
// endpoint, which must be an http URL on a loopback address (the gateway
// starts the server itself and talks to it only on this machine). Each
// request is a POST; the answer is one JSON message or an event stream.
// Redirects are never followed, no proxy is used, and no message larger
// than maxMessage bytes is read.
func NewHTTP(endpoint string, maxMessage int) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("the MCP endpoint must be a plain http URL")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return nil, errors.New("the MCP endpoint must be on a loopback address")
	}
	t := &streamable{
		endpoint: endpoint,
		max:      maxMessage,
		client: &http.Client{
			Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
				MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	return &Client{t: t, http: true}, nil
}

type streamable struct {
	endpoint string
	max      int
	client   *http.Client

	mu       sync.Mutex
	session  string
	protocol string
	closed   bool
}

func (t *streamable) headers(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.session != "" {
		req.Header.Set("Mcp-Session-Id", t.session)
	}
	if t.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", t.protocol)
	}
}

func (t *streamable) post(ctx context.Context, body []byte) (*http.Response, error) {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	t.headers(req)
	resp, err := t.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrClosed, err)
	}
	return resp, nil
}

func (t *streamable) roundTrip(ctx context.Context, id int64, req []byte, onOther func(*message)) (*message, error) {
	resp, err := t.post(ctx, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := t.status(resp); err != nil {
		return nil, err
	}
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		if !validSession(sid) {
			return nil, errors.New("the server sent a session id with characters outside visible ASCII")
		}
		t.mu.Lock()
		if t.session == "" {
			t.session = sid
		}
		t.mu.Unlock()
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch mt {
	case "application/json":
		data, err := io.ReadAll(io.LimitReader(resp.Body, int64(t.max)+1))
		if err != nil {
			return nil, t.readErr(ctx, err)
		}
		if len(data) > t.max {
			return nil, ErrTooLarge
		}
		var m message
		if err := json.Unmarshal(data, &m); err != nil {
			return nil, errors.New("the server's answer is not a JSON-RPC message")
		}
		if n, ok := idOf(m.ID); !ok || n != id || m.Method != "" {
			return nil, errors.New("the server answered another request")
		}
		return &m, nil
	case "text/event-stream":
		return t.events(ctx, resp.Body, id, onOther)
	}
	return nil, fmt.Errorf("the server answered with content type %q", printable(resp.Header.Get("Content-Type")))
}

// status turns an unexpected HTTP status into an error.
func (t *streamable) status(resp *http.Response) error {
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted:
		return nil
	case resp.StatusCode == http.StatusNotFound && t.hasSession():
		return fmt.Errorf("%w: the server no longer knows the session", ErrClosed)
	}
	return fmt.Errorf("the server answered HTTP %d", resp.StatusCode)
}

func (t *streamable) hasSession() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session != ""
}

func (t *streamable) readErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %v", ErrClosed, err)
}

// events reads an event stream until the response with id arrives. Each
// event's data lines make one message; other messages go to onOther.
func (t *streamable) events(ctx context.Context, body io.Reader, id int64, onOther func(*message)) (*message, error) {
	limit := int64(t.max)*4 + 64*1024
	lr := &io.LimitedReader{R: body, N: limit}
	br := bufio.NewReaderSize(lr, 64*1024)
	var data []byte
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > t.max+64 {
			return nil, ErrTooLarge
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && len(line) == 0 {
			if lr.N <= 0 {
				return nil, ErrTooLarge
			}
			return nil, t.readErr(ctx, err)
		}
		text := strings.TrimRight(string(line), "\r\n")
		line = line[:0]
		switch {
		case text == "":
			if len(data) > 0 {
				var m message
				if json.Unmarshal(data, &m) == nil && m.JSONRPC == "2.0" {
					if n, ok := idOf(m.ID); ok && n == id && m.Method == "" {
						return &m, nil
					}
					if onOther != nil {
						go onOther(&m)
					}
				}
				data = data[:0]
			}
		case strings.HasPrefix(text, "data:"):
			v := strings.TrimPrefix(strings.TrimPrefix(text, "data:"), " ")
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, v...)
			if len(data) > t.max {
				return nil, ErrTooLarge
			}
		}
		if err != nil {
			if lr.N <= 0 {
				return nil, ErrTooLarge
			}
			return nil, t.readErr(ctx, err)
		}
	}
}

func (t *streamable) notify(ctx context.Context, msg []byte) error {
	resp, err := t.post(ctx, msg)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	return t.status(resp)
}

func (t *streamable) setSession(protocol string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.protocol = protocol
}

// close ends the session (a DELETE, when the server gave one) and stops
// using the endpoint.
func (t *streamable) close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	sid := t.session
	t.mu.Unlock()
	if sid != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if req, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.endpoint, nil); err == nil {
			req.Header.Set("Mcp-Session-Id", sid)
			if resp, err := t.client.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	}
	t.client.CloseIdleConnections()
	return nil
}

// validSession reports whether a session id is visible ASCII only, as the
// specification requires.
func validSession(s string) bool {
	if len(s) > 1024 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
