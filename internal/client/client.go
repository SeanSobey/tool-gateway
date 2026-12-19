// Package client is the thin side of tg: it sends what the caller typed to the
// local core and prints what comes back. It parses nothing of the pack
// command and loads no pack. It also starts the core on first use, and stops
// it on request.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Client talks to the core in one state folder, or to a remote core.
type Client struct {
	// Dir is the state folder. With a remote core it holds only the
	// client's session cache.
	Dir string
	// Remote, when set, is a core the client reaches over HTTPS and never
	// starts (docker mode: TG_CORE_URL and TG_CORE_DIR).
	Remote *Remote
	// Exe is the tg executable used to start a core.
	Exe string
	// StartTimeout bounds how long the client waits for a new core to answer.
	StartTimeout time.Duration
	// FileRows is the file table (D153): nil is ShippedFileRows, the table
	// compiled into tg. Only tests set it (the wr fixture's rows); it never
	// comes from a core, a plan or a pack.
	FileRows []FileRow
}

// New returns a client for the state folder chosen by the environment, or,
// with TG_CORE_URL set, for that remote core.
func New() (*Client, error) {
	dir, err := state.Dir()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	remote, err := remoteFromEnv()
	if err != nil {
		return nil, err
	}
	if remote != nil {
		// The state folder holds only the session cache here.
		_ = state.Ensure(dir)
	}
	return &Client{Dir: dir, Exe: exe, Remote: remote, StartTimeout: 20 * time.Second}, nil
}

// readState is the core to talk to: the local state file, or the remote
// core with its token read again from its client folder.
func (c *Client) readState() (*state.CoreState, error) {
	if c.Remote != nil {
		return c.Remote.state()
	}
	return state.ReadState(c.Dir)
}

// httpClient never uses a proxy and gives up quickly when nothing listens.
var httpClient = &http.Client{
	Transport: &http.Transport{
		Proxy:             nil,
		DialContext:       (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
		DisableKeepAlives: true,
	},
}

// Unavailable is the error for a core the client cannot use: none answers
// and none could be started, or, for a remote core, its address, its
// token or its certificate is refused. It is the one place that says so:
// every client command prints "tg: " and its text, and exits 124
// (wire.ExitUnavailable), whichever command met it.
type Unavailable struct{ Err error }

func (e *Unavailable) Error() string { return "the core is not available: " + e.Err.Error() }

func (e *Unavailable) Unwrap() error { return e.Err }

// IsUnavailable reports whether err means the core is not available.
func IsUnavailable(err error) bool {
	var u *Unavailable
	return errors.As(err, &u)
}

// unavailable wraps err as Unavailable, unless it already is one.
func unavailable(err error) error {
	if IsUnavailable(err) {
		return err
	}
	return &Unavailable{Err: err}
}

// errStatus is a response with a status other than 200.
type errStatus struct {
	code   int
	msg    string
	reason string // the error body's code, for a refused token
}

func (e *errStatus) Error() string {
	return fmt.Sprintf("the core answered %d: %s", e.code, e.msg)
}

// isDialError reports whether err means nothing accepted the connection, so
// the request was certainly not handled and may be sent again.
func isDialError(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

func baseURL(s *state.CoreState) string {
	if s.URL != "" {
		return s.URL
	}
	return "http://127.0.0.1:" + strconv.Itoa(s.Port)
}

// clientFor is the HTTP client for a core: the pinned one for a remote
// core, else the loopback one.
func clientFor(s *state.CoreState) *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return httpClient
}

// post sends one JSON request to the core and decodes the response.
func post(ctx context.Context, s *state.CoreState, path, tok string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL(s)+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	return do(s, req, out)
}

func do(s *state.CoreState, req *http.Request, out any) error {
	resp, err := clientFor(s).Do(req)
	if err != nil {
		return certificateRefused(s, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		eb := wire.ErrorBody{}
		_ = json.Unmarshal(raw, &eb)
		if eb.Error == "" {
			eb.Error = http.StatusText(resp.StatusCode)
		}
		return &errStatus{code: resp.StatusCode, msg: eb.Error, reason: eb.Code}
	}
	return json.Unmarshal(raw, out)
}

// Health asks the core named in s whether it is up, and checks that the core
// that answers is the one s names.
func Health(s *state.CoreState, timeout time.Duration) (*wire.Health, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL(s)+wire.PathHealth, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	h := &wire.Health{}
	if err := do(s, req, h); err != nil {
		return nil, err
	}
	// A remote core's pid is its container's; the pinned certificate and
	// the token say which core answered.
	if s.URL == "" && h.PID != s.PID {
		return nil, fmt.Errorf("a different core (pid %d) answered on port %d", h.PID, s.Port)
	}
	return h, nil
}

// Exec sends a command to the core, starting the core if needed, and prints
// the result. env is the gateway option --env, "" when not given. It
// returns the exit code tg should end with.
//
// A file flag in the client's file table (D153) is handled here: a file
// going in is read and sent with the request, its argument replaced by a
// placeholder; a file coming out is written, when the core returns it, only
// to the path the caller gave. A file argument the rules refuse stops the
// command before anything is sent (exit 120); an output that cannot be
// written is reported, and a run that otherwise succeeded then exits 123.
// An output that did not come back is reported (and exits 123) only when
// the command exited 0: a refusal, an approval asked for or a failed run
// ends with its own exit and no word about the file.
func (c *Client) Exec(args []string, env string, stdout, stderr io.Writer) int {
	hints := Hints(context.Background())
	fe := c.fileEnv()
	at, err := fe.attach(args)
	if err != nil {
		fmt.Fprintf(stderr, "tg: %v\n", err)
		return wire.ExitRefused
	}
	req := c.request(at.args, hints, env)
	req.Files = at.files
	resp, code := c.send(wire.PathExec, req, stdout, stderr)
	if resp == nil || (len(resp.Files) == 0 && len(at.outs) == 0) {
		return code
	}
	// Refused, waiting for approval or failed, with nothing back: the
	// command's own exit says so, and a missing output is no news.
	if resp.ExitCode != 0 && len(resp.Files) == 0 {
		return code
	}
	for _, e := range fe.save(at, resp.Files) {
		fmt.Fprintf(stderr, "tg: %v\n", e)
		if code == 0 {
			code = wire.ExitGatewayError
		}
	}
	return code
}

// Help asks the core for help on a pack, a group of commands or one command.
func (c *Client) Help(args []string, env string, stdout, stderr io.Writer) int {
	_, code := c.send(wire.PathHelp, c.request(args, nil, env), stdout, stderr)
	return code
}

// request builds what the client sends: the arguments, the hints, and the
// selections from the environment (TG_TENANT, TG_CLIENT, TG_ENV,
// TG_PROFILE).
func (c *Client) request(args []string, hints map[string]string, env string) *wire.ExecRequest {
	return &wire.ExecRequest{Args: args, Hints: hints, Tenant: envTenant(), Client: envClient(), Env: env,
		EnvVar: strings.TrimSpace(os.Getenv(wire.EnvEnvironment)), Profile: strings.TrimSpace(os.Getenv(wire.EnvProfile))}
}

func envTenant() string { return strings.TrimSpace(os.Getenv(wire.EnvTenant)) }

// envClient is TG_CLIENT as one of the known client kinds; anything else is
// "other", as the core records it, so one session serves each kind.
func envClient() string {
	v := strings.TrimSpace(os.Getenv(wire.EnvClient))
	for _, k := range storage.ClientKinds {
		if v == k {
			return v
		}
	}
	return storage.ClientOther
}

// APIError is an error response from the admin API.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return fmt.Sprintf("%s (%s)", e.Message, e.Code)
}

// ScopeRefused is the error when the core refuses the scope token in
// TG_SCOPE. The client does not try any other token. Status and Code are
// the core's answer (401 and scope_unusable for a revoked or expired
// scope, for example); the message never holds the token.
type ScopeRefused struct {
	Message string
	Status  int
	Code    string
}

func (e *ScopeRefused) Error() string {
	return "the scope token in " + wire.EnvScope + " was refused: " + e.Message
}

// statusOf returns the HTTP status and code of a refusal, if err is one.
func statusOf(err error) (int, string, bool) {
	var es *errStatus
	if errors.As(err, &es) {
		return es.code, es.reason, true
	}
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Status, ae.Code, true
	}
	return 0, "", false
}

// withToken runs one request with the right token: the scope token, or the
// selection's session token. It starts the core when none answers (nothing
// was handled, so the request may be sent again), and replaces a refused
// session token once. A refused scope token is final.
func (c *Client) withToken(do func(s *state.CoreState, tok string) error) error {
	s, err := c.readState()
	if err != nil {
		if s, err = c.Ensure(); err != nil {
			return unavailable(err)
		}
	}
	attempt := func(fresh bool) (bool, error) {
		tok, scoped, err := c.credential(s, fresh)
		if err == nil {
			err = do(s, tok)
		}
		return scoped, err
	}
	scoped, err := attempt(false)
	if err != nil && isDialError(err) {
		if s, err = c.Ensure(); err != nil {
			return unavailable(err)
		}
		scoped, err = attempt(false)
	}
	if status, code, ok := statusOf(err); ok && refreshable(status, code) {
		if scoped {
			msg := err.Error()
			var es *errStatus
			var ae *APIError
			if errors.As(err, &es) {
				msg = es.msg
			} else if errors.As(err, &ae) {
				msg = ae.Message
			}
			return &ScopeRefused{Message: msg, Status: status, Code: code}
		}
		_, err = attempt(true)
	}
	return err
}

// API sends one admin API request (path relative to /api/v1, with any query)
// to the core, starting the core if needed, and decodes a successful
// response into out. TG_TENANT, TG_PROFILE and TG_CLIENT go with it as
// headers.
func (c *Client) API(method, path string, body, out any) error {
	return c.withToken(func(s *state.CoreState, tok string) error {
		return c.apiOnce(s, tok, method, path, body, out)
	})
}

func (c *Client) apiOnce(s *state.CoreState, tok, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, baseURL(s)+"/api/v1"+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if t := envTenant(); t != "" {
		req.Header.Set(wire.HeaderTenant, t)
	}
	if p := strings.TrimSpace(os.Getenv(wire.EnvProfile)); p != "" {
		req.Header.Set(wire.HeaderProfile, p)
	}
	req.Header.Set(wire.HeaderClient, envClient())
	resp, err := clientFor(s).Do(req)
	if err != nil {
		return certificateRefused(s, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var eb struct {
			Error json.RawMessage `json:"error"`
			Code  string          `json:"code"`
		}
		ae := &APIError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
		if json.Unmarshal(raw, &eb) == nil && len(eb.Error) > 0 {
			var obj struct{ Code, Message string }
			var text string
			if json.Unmarshal(eb.Error, &obj) == nil && obj.Message != "" {
				ae.Code, ae.Message = obj.Code, obj.Message
			} else if json.Unmarshal(eb.Error, &text) == nil && text != "" {
				ae.Code, ae.Message = eb.Code, text
			}
		}
		return ae
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// send posts a request, prints what came back and returns the response (nil
// when none came) and the exit code tg should end with.
func (c *Client) send(path string, req *wire.ExecRequest, stdout, stderr io.Writer) (*wire.ExecResponse, int) {
	resp := &wire.ExecResponse{}
	err := c.withToken(func(s *state.CoreState, tok string) error {
		return post(context.Background(), s, path, tok, req, resp)
	})
	if err != nil {
		var sr *ScopeRefused
		var es *errStatus
		switch {
		case errors.As(err, &sr):
			fmt.Fprintf(stderr, "tg: %v\n", err)
			return nil, wire.ExitDenied
		case errors.As(err, &es) && es.code == http.StatusForbidden:
			fmt.Fprintf(stderr, "tg: %s\n", es.msg)
			return nil, wire.ExitDenied
		case errors.As(err, &es):
			fmt.Fprintf(stderr, "tg: %v\n", err)
			return nil, wire.ExitGatewayError
		case IsUnavailable(err):
			fmt.Fprintf(stderr, "tg: %v\n", err)
			return nil, wire.ExitUnavailable
		}
		fmt.Fprintf(stderr, "tg: the core is not available: %v\n", err)
		return nil, wire.ExitUnavailable
	}
	_, _ = stdout.Write(resp.Stdout)
	_, _ = stderr.Write(resp.Stderr)
	for _, m := range resp.Messages {
		fmt.Fprintf(stderr, "tg: %s\n", m)
	}
	return resp, resp.ExitCode
}
