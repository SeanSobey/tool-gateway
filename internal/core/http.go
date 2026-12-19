package core

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/version"
	"github.com/SeanSobey/tool-gateway/internal/webui"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Handler returns the core's HTTP handler. Every request passes the guard:
// a loopback Host, no Origin header but the core's own, a loopback peer,
// and the bearer token, except the admin UI's static files and the sign-in
// exchange, which take no token. In docker mode the Host and
// Origin take docker.names and docker.public_port over https, and the
// loopback-peer rule is replaced by TLS. The handler never sets CORS
// headers.
func (c *Core) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(wire.PathHealth, c.handleHealth)
	mux.HandleFunc(wire.PathExec, c.postExec(c.handleExec))
	mux.HandleFunc(wire.PathHelp, c.postJSON(c.handleHelp))
	mux.HandleFunc(wire.PathStop, c.postJSON(c.handleStop))
	mux.HandleFunc(wire.PathSession, postBody(c, c.handleSession))
	mux.HandleFunc(wire.PathSignInCode, postBody(c, c.handleSignInCode))
	mux.Handle("/api/v1/", c.active(c.admin))
	// The UI's static files are not counted as activity: they take no token
	// and, from another site's <img>, carry no Origin, so counting them would
	// let any page that finds the port keep the core running. The UI's API
	// calls and the sign-in exchange, under /api/v1/, count.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if isUIRequest(r) {
			c.ui.ServeHTTP(w, r)
			return
		}
		reject(w, http.StatusNotFound, "no such endpoint")
	})
	return c.guard(mux)
}

func reject(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, wire.ErrorBody{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// guard enforces the rules that keep other local software, and web pages in
// a browser, from using the core.
func (c *Core) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Admin API paths answer in the admin API's error shape.
		deny := func(status int, code, msg string) {
			if strings.HasPrefix(r.URL.Path, "/api/v1/") {
				var b struct {
					Error struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				}
				b.Error.Code, b.Error.Message = code, msg
				writeJSON(w, status, b)
				return
			}
			// The agent endpoints answer in the wire shape, with the code too.
			writeJSON(w, status, wire.ErrorBody{Error: msg, Code: code})
		}
		if !c.hostAllowed(r.Host) {
			deny(http.StatusForbidden, "host_not_allowed", "host not allowed")
			return
		}
		// The core's own origin is accepted where the browser UI goes: its
		// files and the admin API. The agent endpoints and health refuse
		// any Origin header, as before: no page has a reason to call them.
		if vals, ok := r.Header["Origin"]; ok && !(browserPath(r.URL.Path) && c.originAllowed(vals)) {
			deny(http.StatusForbidden, "origin_not_allowed", "requests from another origin are refused")
			return
		}
		if c.docker {
			// Docker mode: the peer is whatever Docker's port mapping
			// makes it, so the loopback rule is replaced by TLS (the
			// listener takes nothing else; this holds even if it did) and
			// the token below, on every request but the public ones.
			if r.TLS == nil {
				deny(http.StatusForbidden, "tls_required", "this core is served over HTTPS only")
				return
			}
		} else if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
			deny(http.StatusForbidden, "not_loopback", "only loopback clients are served")
			return
		}
		// Public: the admin UI's files, and the sign-in exchange, whose code
		// is its credential. No principal is set, and an Authorization
		// header is not read.
		if isUIRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		if c.admin.Unauthenticated(r.Method, r.URL.EscapedPath()) {
			// The exchange takes no token, so a request that sends one is a
			// mistake: refused, never read.
			if _, ok := r.Header["Authorization"]; ok {
				deny(http.StatusBadRequest, "token_not_accepted", "the sign-in exchange takes no Authorization header")
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		kind, pr, fail := c.authenticate(r)
		if fail != nil {
			w.Header().Set("WWW-Authenticate", "Bearer")
			if strings.HasPrefix(r.URL.Path, "/api/v1/") {
				deny(http.StatusUnauthorized, fail.code, fail.msg)
			} else {
				writeJSON(w, http.StatusUnauthorized, wire.ErrorBody{Error: fail.msg, Code: fail.code})
			}
			return
		}
		// Which token each endpoint takes. The core's own token only
		// obtains a session and acts on the core itself; everything else
		// needs a session or scope token.
		wrongKind := func(msg string) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			deny(http.StatusUnauthorized, wire.CodeUnauthenticated, msg)
		}
		switch r.URL.Path {
		case wire.PathHealth, wire.PathStop, wire.PathSession, wire.PathSignInCode:
			if kind != authCore {
				wrongKind("this endpoint takes the core's own token")
				return
			}
		default:
			if kind == authCore {
				wrongKind("the core's own token only obtains a session token (POST " + wire.PathSession + ")")
				return
			}
			r = r.WithContext(admin.WithPrincipal(r.Context(), pr))
		}
		next.ServeHTTP(w, r)
	})
}

// originAllowed accepts exactly one Origin header that is the core's own
// origin: http://127.0.0.1:<port> or http://localhost:<port>, the two
// hosts hostAllowed accepts. The comparison is exact: a browser sends its
// origin in lower case with no path, so another scheme or port, a longer
// host, a trailing slash, upper case, "null" and an empty value are all
// refused. Browsers send no Origin on a same-origin GET, and their own
// origin on a POST, PUT or PATCH made in "cors" mode. A request made with
// referrer policy no-referrer outside "cors" mode carries "null" instead
// (Fetch standard, "append a request Origin header"), which is refused
// like any other: see threat model C3.
func (c *Core) originAllowed(vals []string) bool {
	if len(vals) != 1 {
		return false
	}
	if c.docker {
		// Docker mode: https and the public names and port, exactly.
		for _, h := range c.dockerHosts() {
			if vals[0] == "https://"+h {
				return true
			}
		}
		return false
	}
	p := strconv.Itoa(c.port)
	return vals[0] == "http://127.0.0.1:"+p || vals[0] == "http://localhost:"+p
}

// browserPath reports whether a path is one the admin UI in a browser
// calls: its own files and the admin API.
func browserPath(p string) bool {
	return strings.HasPrefix(p, "/api/v1/") || webui.Serves(p)
}

// isUIRequest reports whether a request is for the admin UI's static files:
// GET or HEAD of a path that is not the admin API, an agent endpoint or
// health.
func isUIRequest(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && webui.Serves(r.URL.Path)
}

// hostAllowed accepts exactly 127.0.0.1:<port> and localhost:<port>. In
// docker mode it accepts each of docker.names with docker.public_port
// instead (a name in any case).
func (c *Core) hostAllowed(host string) bool {
	if c.docker {
		for _, h := range c.dockerHosts() {
			if strings.EqualFold(host, h) {
				return true
			}
		}
		return false
	}
	p := strconv.Itoa(c.port)
	return host == "127.0.0.1:"+p || strings.EqualFold(host, "localhost:"+p)
}

// active counts a request as in flight while it runs, so the core does not
// stop idle under it.
func (c *Core) active(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.inFlight.Add(1)
		c.lastActive.Store(time.Now().UnixNano())
		defer func() {
			c.lastActive.Store(time.Now().UnixNano())
			c.inFlight.Add(-1)
		}()
		next.ServeHTTP(w, r)
	})
}

// postJSON accepts only POST with an application/json body, decodes the
// request strictly and counts it as in flight while it runs. Only exec
// takes files (postExec): a request here that carries some is refused.
func (c *Core) postJSON(h func(http.ResponseWriter, *http.Request, *wire.ExecRequest)) http.HandlerFunc {
	return postBody(c, func(w http.ResponseWriter, r *http.Request, req *wire.ExecRequest) {
		if len(req.Files) > 0 {
			reject(w, http.StatusBadRequest, "only exec takes files")
			return
		}
		h(w, r, req)
	})
}

// postExec is postJSON for exec (D153): the body may be up to
// wire.MaxExecFilesBodyBytes (8 MiB) when the request carries files, and
// is refused above wire.MaxBodyBytes (1 MiB), counted as read, when it
// carries none.
func (c *Core) postExec(h func(http.ResponseWriter, *http.Request, *wire.ExecRequest)) http.HandlerFunc {
	return postBodyMax(c, wire.MaxExecFilesBodyBytes, func(w http.ResponseWriter, r *http.Request, req *wire.ExecRequest, n int64) {
		if len(req.Files) == 0 && n > wire.MaxBodyBytes {
			reject(w, http.StatusBadRequest, fmt.Sprintf("the body is not a valid request: it is larger than %d bytes, which only a request carrying files may be", wire.MaxBodyBytes))
			return
		}
		h(w, r, req)
	})
}

// postBody is postJSON for any request body type.
func postBody[T any](c *Core, h func(http.ResponseWriter, *http.Request, *T)) http.HandlerFunc {
	return postBodyMax(c, wire.MaxBodyBytes, func(w http.ResponseWriter, r *http.Request, req *T, _ int64) { h(w, r, req) })
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// postBodyMax is postBody with a body limit of max bytes; h also gets how
// many bytes of the body were read.
func postBodyMax[T any](c *Core, max int64, h func(http.ResponseWriter, *http.Request, *T, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			reject(w, http.StatusMethodNotAllowed, "only POST is accepted")
			return
		}
		mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mt != "application/json" {
			reject(w, http.StatusUnsupportedMediaType, "the body must be application/json")
			return
		}
		c.inFlight.Add(1)
		c.lastActive.Store(time.Now().UnixNano())
		defer func() {
			c.lastActive.Store(time.Now().UnixNano())
			c.inFlight.Add(-1)
		}()
		req := new(T)
		body := &countingReader{r: http.MaxBytesReader(w, r.Body, max)}
		dec := json.NewDecoder(body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(req); err != nil {
			reject(w, http.StatusBadRequest, "the body is not a valid request: "+err.Error())
			return
		}
		if dec.More() {
			reject(w, http.StatusBadRequest, "the body holds more than one JSON value")
			return
		}
		h(w, r, req, body.n)
	}
}

func (c *Core) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		reject(w, http.StatusMethodNotAllowed, "only GET is accepted")
		return
	}
	writeJSON(w, http.StatusOK, wire.Health{Status: "ok", PID: os.Getpid(), Version: version.Version, InFlight: c.inFlight.Load()})
}

func (c *Core) handleStop(w http.ResponseWriter, r *http.Request, _ *wire.ExecRequest) {
	writeJSON(w, http.StatusOK, wire.ExecResponse{Messages: []string{fmt.Sprintf("core %d is stopping", os.Getpid())}})
	c.Stop("stop requested")
}

// errText gives an error's message on one line, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return strings.ReplaceAll(err.Error(), "\n", "; ")
}
