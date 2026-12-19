// Package admin is the admin API under /api/v1, served by the core behind
// the same guard as the agent endpoints. It follows the conventions of the
// draft contract in api/openapi.yaml: the tenant in the path, bearer
// authentication (done by the core's guard), cursor paging and one error
// shape.
//
// Authorisation is decided per route from the route table, before the
// handler runs. A route without a rule is refused, whoever asks. The rules:
//
//   - RulePlatformAdmin: platform administrators only.
//   - RuleTenantAdmin: platform administrators, and administrators of the
//     tenant in the path.
//   - RuleTenantMember: platform administrators, and current members of the
//     tenant in the path (read only).
//   - RuleAuthenticated: any active person; the handler limits what is shown
//     to the caller's own data.
//   - RuleUnauthenticated: no token at all. Only the sign-in exchange,
//     whose code is its credential; the core's guard asks Unauthenticated.
//
// A caller who is not a member of the tenant in the path gets 404
// tenant_not_found, the same as for a tenant that does not exist. A member
// who lacks the role gets 403 forbidden.
//
// The caller is the principal the core's guard authenticated: a
// session, or a scope. A scope token is refused on every route whose scope
// rule is not ScopeAllowed (GET /me, the caller's own reads under /me
// added by D58, and creating a narrower scope), before the route's own
// rule is checked.
//
// Every change writes an audit event in the same transaction, and needs a
// reason of at least eight characters, except choosing a default tenant or
// profile and creating or revoking scopes and sessions, where it is
// optional, and marking a command reviewed and enabling or disabling a
// command, where it is optional and recorded empty when missing (D54,
// optionalReason). A team policy bundle import takes the person's
// reason like any change, recorded as "import team policy <name>
// v<version>: <reason>"; its plan writes nothing and takes none.
package admin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/export"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Base is the path every admin endpoint starts with.
const Base = "/api/v1"

// Rule says who may call a route.
type Rule int

// The rules. The zero value denies everyone.
const (
	RuleNone Rule = iota
	RuleAuthenticated
	RuleTenantMember
	RuleTenantAdmin
	RulePlatformAdmin
	// RuleUnauthenticated needs no token at all. Only the sign-in
	// exchange (POST /auth/exchange) has it: the code in its body is
	// the credential. TestOnlyTheExchangeIsUnauthenticated keeps it so.
	RuleUnauthenticated
)

func (r Rule) String() string {
	switch r {
	case RuleAuthenticated:
		return "authenticated"
	case RuleTenantMember:
		return "tenant-member"
	case RuleTenantAdmin:
		return "tenant-admin"
	case RulePlatformAdmin:
		return "platform-admin"
	case RuleUnauthenticated:
		return "unauthenticated"
	}
	return "none"
}

// MinReason is the shortest reason a change accepts.
const MinReason = 8

// MaxOptionalReason caps an optional reason (D54), in characters.
const MaxOptionalReason = 500

// Default and largest page sizes.
const (
	DefaultLimit = 25
	MaxLimit     = 200
)

// ScopeRule says whether a caller holding a scope token may call a route.
// Every route names one; the zero value, ScopeUnset, is refused
// like ScopeRefused, and the route-table test fails on it, so a new route
// cannot ship without a decision for scope callers.
type ScopeRule int

// The scope rules.
const (
	ScopeUnset ScopeRule = iota
	ScopeRefused
	ScopeAllowed
)

func (s ScopeRule) String() string {
	switch s {
	case ScopeRefused:
		return "refused"
	case ScopeAllowed:
		return "allowed"
	}
	return "unset"
}

// ScopeInput is a new scope as the API received it, before the core checks
// it against its parent.
type ScopeInput struct {
	Commands      []storage.ScopeCommand
	Targets       []storage.ScopeTarget
	EnvironmentID string // as given: an id or a name, "" for none
	TTL           time.Duration
	TTLGiven      bool
	MaxCalls      int
	MaxGiven      bool
}

// Options configure the API.
type Options struct {
	DB storage.Store
	// Packs are the loaded packs, by id.
	Packs map[string]*pack.Pack
	// Logger receives the API's own messages. Nil discards them.
	Logger *log.Logger
	// Simulate answers the policy simulator: what the executor would
	// decide for a command line, as the caller of r, in a tenant.
	Simulate func(r *http.Request, tenantID string, in *SimulateInput) (*SimulateResult, error)
	// CheckScope builds a new scope for a principal from what was asked
	// and refuses anything wider than the principal may do. It runs inside
	// the write transaction that then stores the scope. It returns an
	// *Refusal error for a scope it refuses.
	CheckScope func(tx storage.Tx, p *Principal, tenant *storage.Tenant, in *ScopeInput, now time.Time) (*storage.Scope, error)
	// Exchange trades a sign-in code for a session token (POST
	// /auth/exchange). It returns a *Refusal for a code it refuses. Its
	// errors never hold the code.
	Exchange func(ctx context.Context, code string) (*ExchangeResult, error)
	// Now is the clock; nil means time.Now. Tests set it.
	Now func() time.Time
	// Credentials is the store os_store credential references keep their
	// secrets in; the core passes its own. Nil refuses setting one.
	Credentials credential.Store
	// EnvFileDirs are the folders an env_file reference's file must be in
	// (credentials.env_file_dirs in config.yaml, D60).
	EnvFileDirs []string
	// Docker says the core runs in a container (mode 2): references
	// keep secrets in Volume (volume_store) or read an env file; the host
	// provider and os_store are refused, and every connection names a
	// reference that supplies its pack's secrets.
	Docker bool
	// Volume is the store volume_store references keep their secrets in
	// (docker mode). Nil refuses volume_store.
	Volume credential.Store
	// Reads answers the caller's own reads under /me (D58). Nil answers
	// them with 501 not_available.
	Reads CallerReads
	// SyncTools installs what the lock file lists into the tool store, or
	// reports its state (POST /platform/tools/sync). Nil answers 501
	// not_available.
	SyncTools SyncToolsFunc
	// ProbeBackend reads a pack's host backend version when the core has
	// not read it yet (a pack no connection used at start is not
	// probed then), so a new connection can pin it. Nil does nothing.
	ProbeBackend func(packID string)
	// AwaitVersions waits for the version probes the core started in the
	// background (a pack in use, read after the core began to answer), so
	// the integrations list shows the host versions they record. It never
	// probes a pack nobody uses. Nil does nothing.
	AwaitVersions func()
	// RunRead runs an onboarding read (verify, a target listing) as
	// the caller in a tenant, through decide and run, and records it as
	// any request is. Nil answers 501 not_available.
	RunRead func(r *http.Request, tenantID string, in *OnboardRead) (*OnboardReadResult, error)
	// OSStoreOffered says onboarding may offer os_store for a new reference
	// in local mode: the machine has an operating-system store the gateway
	// can use (the Windows Credential Manager). The core sets it.
	OSStoreOffered bool
	// OSStoreSwitchedOff is config.yaml's credentials.offer_os_store: false
	// (O follow-ups): onboarding does not offer os_store even where the
	// machine has a store, and says so when nothing else is offered. The
	// credential routes and existing references are not affected.
	OSStoreSwitchedOff bool
	// ExportStatus reads where the OpenTelemetry export stands (D107, GET
	// /platform/export/status). Nil answers 501 not_available.
	ExportStatus func(ctx context.Context) (*export.Status, error)
	// WritesEnabled is config.yaml's writes.enabled (D146): the packs whose
	// write commands a tenant administrator may enable. Bundle import,
	// onboarding and the personal policy file never enable a write,
	// whatever it holds.
	WritesEnabled map[string]bool
	// Approvals answers the approval routes under /me/approvals (D153). Nil
	// answers them with 501 not_available.
	Approvals Approvals
}

// Refusal is an error a callback returns for a request it refuses: it
// becomes a 4xx response with the code and message.
type Refusal struct {
	Status  int
	Code    string
	Message string
}

func (e *Refusal) Error() string { return e.Message }

// API is the admin API handler.
type API struct {
	db          storage.Store
	packs       map[string]*pack.Pack
	logger      *log.Logger
	simulate    func(r *http.Request, tenantID string, in *SimulateInput) (*SimulateResult, error)
	checkScope  func(tx storage.Tx, p *Principal, tenant *storage.Tenant, in *ScopeInput, now time.Time) (*storage.Scope, error)
	exchange    func(ctx context.Context, code string) (*ExchangeResult, error)
	now         func() time.Time
	routes      []route
	creds       credential.Store
	envFileDirs []string
	docker      bool
	volume      credential.Store
	reads       CallerReads
	syncToolsFn SyncToolsFunc
	probe       func(packID string)
	// writes is Options.WritesEnabled: the packs whose writes the command
	// switch may enable (D146).
	writes      map[string]bool
	awaitProbes func()
	runRead     func(r *http.Request, tenantID string, in *OnboardRead) (*OnboardReadResult, error)
	osStore     bool
	osStoreOff  bool

	exportStatusFn func(ctx context.Context) (*export.Status, error)
	approvalsFn    Approvals
}

// route is one endpoint.
type route struct {
	method  string
	pattern string // relative to Base, with {name} segments
	rule    Rule
	handle  func(*request) (int, any, error)
	scope   ScopeRule
}

// RouteInfo describes a route for tests and documentation.
type RouteInfo struct {
	Method, Pattern string
	Rule            Rule
	Scope           ScopeRule
}

// New returns the API.
func New(opts Options) *API {
	a := &API{db: opts.DB, packs: opts.Packs, logger: opts.Logger, simulate: opts.Simulate, checkScope: opts.CheckScope, exchange: opts.Exchange, now: opts.Now, creds: opts.Credentials, envFileDirs: opts.EnvFileDirs, docker: opts.Docker, volume: opts.Volume, reads: opts.Reads, syncToolsFn: opts.SyncTools, probe: opts.ProbeBackend,
		awaitProbes: opts.AwaitVersions, runRead: opts.RunRead, osStore: opts.OSStoreOffered, osStoreOff: opts.OSStoreSwitchedOff, exportStatusFn: opts.ExportStatus,
		writes: opts.WritesEnabled, approvalsFn: opts.Approvals}
	if a.logger == nil {
		a.logger = log.New(discardWriter{}, "", 0)
	}
	if a.now == nil {
		a.now = time.Now
	}
	a.routes = a.table()
	return a
}

// SetClock replaces the clock. Tests use it.
func (a *API) SetClock(now func() time.Time) { a.now = now }

// Routes lists every route with its rules.
func (a *API) Routes() []RouteInfo {
	out := make([]RouteInfo, 0, len(a.routes))
	for _, r := range a.routes {
		out = append(out, RouteInfo{Method: r.method, Pattern: r.pattern, Rule: r.rule, Scope: r.scope})
	}
	return out
}

// Unauthenticated reports whether a request names a route that needs no
// token (RuleUnauthenticated: only the sign-in exchange). The core's guard
// asks this before it authenticates, so the route table is the one place
// that decides it.
func (a *API) Unauthenticated(method, escapedPath string) bool {
	rel, ok := strings.CutPrefix(escapedPath, Base)
	if !ok {
		return false
	}
	rt, _, _ := a.match(method, rel)
	return rt != nil && rt.rule == RuleUnauthenticated
}

// request is one call as a handler sees it.
type request struct {
	ctx        context.Context
	r          *http.Request
	params     map[string]string
	principal  *Principal
	person     *storage.Person
	tenant     *storage.Tenant     // the tenant in the path, if any
	membership *storage.Membership // the caller's in that tenant, if any
	now        time.Time
	// envs is every environment, read once by envIndex when a view needs
	// it.
	envs EnvironmentIndex
}

// apiError is an error with an HTTP status and a stable code.
type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.message }

func errf(status int, code, format string, a ...any) *apiError {
	return &apiError{status: status, code: code, message: fmt.Sprintf(format, a...)}
}

// errorBody is the one error shape.
type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		TraceID string `json:"trace_id,omitempty"`
	} `json:"error"`
}

func traceID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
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

func writeError(w http.ResponseWriter, e *apiError, trace string) {
	var b errorBody
	b.Error.Code, b.Error.Message, b.Error.TraceID = e.code, e.message, trace
	writeJSON(w, e.status, b)
}

// match finds the route for a method and path. It returns the route and the
// path parameters, or the methods the path allows when only the method is
// wrong.
func (a *API) match(method, path string) (*route, map[string]string, []string) {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	var allowed []string
	for i := range a.routes {
		rt := &a.routes[i]
		params, ok := matchPattern(rt.pattern, segs)
		if !ok {
			continue
		}
		if rt.method == method {
			return rt, params, nil
		}
		allowed = append(allowed, rt.method)
	}
	return nil, nil, allowed
}

func matchPattern(pattern string, segs []string) (map[string]string, bool) {
	ps := strings.Split(strings.Trim(pattern, "/"), "/")
	if len(ps) != len(segs) {
		return nil, false
	}
	params := map[string]string{}
	for i, p := range ps {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if segs[i] == "" {
				return nil, false
			}
			params[p[1:len(p)-1]] = segs[i]
			continue
		}
		if p != segs[i] {
			return nil, false
		}
	}
	return params, true
}

// ServeHTTP routes, authorises and runs one request.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	trace := traceID()
	rel, ok := strings.CutPrefix(r.URL.EscapedPath(), Base)
	if !ok {
		writeError(w, errf(http.StatusNotFound, "not_found", "no such endpoint"), trace)
		return
	}
	// Path parameters may be escaped (a command path holds a space).
	rt, rawParams, allowed := a.match(r.Method, rel)
	if rt == nil {
		if len(allowed) > 0 {
			w.Header().Set("Allow", strings.Join(allowed, ", "))
			writeError(w, errf(http.StatusMethodNotAllowed, "method_not_allowed", "this endpoint does not take %s", r.Method), trace)
			return
		}
		writeError(w, errf(http.StatusNotFound, "not_found", "no such endpoint"), trace)
		return
	}
	params := map[string]string{}
	for k, v := range rawParams {
		u, err := url.PathUnescape(v)
		if err != nil {
			writeError(w, errf(http.StatusBadRequest, "invalid_parameter", "path parameter %s is not valid", k), trace)
			return
		}
		params[k] = u
	}
	req := &request{ctx: r.Context(), r: r, params: params, now: a.now().UTC()}
	if e := a.authorise(rt, req); e != nil {
		if e.status >= 500 {
			a.logger.Printf("admin %s %s: %v (trace %s)", rt.method, rt.pattern, e.message, trace)
			e = errf(e.status, e.code, "the gateway failed; see core.log (trace %s)", trace)
		}
		writeError(w, e, trace)
		return
	}
	status, body, err := rt.handle(req)
	if err != nil {
		var e *apiError
		var rf *Refusal
		if errors.As(err, &rf) {
			e = errf(rf.Status, rf.Code, "%s", rf.Message)
		}
		if e == nil && !errors.As(err, &e) {
			a.logger.Printf("admin %s %s: %v (trace %s)", rt.method, rt.pattern, err, trace)
			e = errf(http.StatusInternalServerError, "internal", "the gateway failed; see core.log (trace %s)", trace)
		}
		writeError(w, e, trace)
		return
	}
	writeJSON(w, status, body)
}

// authorise loads the caller and the tenant in the path and applies the
// route's rule.
//
// The caller is the principal the core's guard put in the context: the
// person of a session, or of a scope's session. A scope token that is
// revoked or expired is refused here, and a usable one only on routes whose
// scope rule allows it.
func (a *API) authorise(rt *route, req *request) *apiError {
	if rt.rule == RuleUnauthenticated {
		// The sign-in exchange: no caller yet. Its handler checks the
		// code, and nothing else runs without a token.
		return nil
	}
	pr := PrincipalFrom(req.ctx)
	if pr == nil || pr.PersonID == "" {
		return errf(http.StatusUnauthorized, "unauthenticated", "the caller could not be identified")
	}
	if pr.Scope != nil {
		if pr.ScopeError != "" {
			return errf(http.StatusUnauthorized, "scope_unusable", "the scope token cannot be used: %s", pr.ScopeError)
		}
		if rt.scope != ScopeAllowed {
			return errf(http.StatusForbidden, "scope_forbidden", "a scope token may only use the read-only routes under /me and create a narrower scope")
		}
	}
	req.principal = pr
	tenantID, hasTenant := req.params["tenant_id"]
	var e *apiError
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		person, err := p.GetPerson(pr.PersonID)
		if errors.Is(err, storage.ErrNotFound) {
			e = errf(http.StatusUnauthorized, "unauthenticated", "you are not known to this gateway")
			return nil
		}
		if err != nil {
			return err
		}
		if person.Status != storage.StatusActive {
			e = errf(http.StatusForbidden, "forbidden", "your account is suspended")
			return nil
		}
		req.person = person
		if !hasTenant {
			return nil
		}
		t, err := p.GetTenant(tenantID)
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		req.tenant = t
		m, err := tx.Tenant(t.ID).Membership(person.ID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		req.membership = m
		return nil
	})
	if err != nil {
		return errf(http.StatusInternalServerError, "internal", "%v", err)
	}
	if e != nil {
		return e
	}
	admin := req.person.IsPlatformAdmin
	notFound := errf(http.StatusNotFound, "tenant_not_found", "no tenant %q that you belong to", tenantID)
	forbidden := errf(http.StatusForbidden, "forbidden", "you may not do this")
	switch rt.rule {
	case RuleAuthenticated:
		return nil
	case RulePlatformAdmin:
		if admin {
			return nil
		}
		return errf(http.StatusForbidden, "forbidden", "only a platform administrator may do this")
	case RuleTenantMember, RuleTenantAdmin:
		if !hasTenant {
			return forbidden // a tenant rule on a route without a tenant is a mistake: deny
		}
		if req.tenant == nil || (!admin && req.membership == nil) {
			return notFound
		}
		if rt.rule == RuleTenantAdmin && !admin && req.membership.Role != storage.RoleAdmin {
			return errf(http.StatusForbidden, "forbidden", "only an administrator of this tenant may do this")
		}
		return nil
	}
	return forbidden
}

// MaxBody caps a request body, in bytes; decodeLimit takes a lower cap
// for a route that needs one.
const MaxBody = 1 << 20

// decode reads a JSON body strictly into v.
func decode(req *request, v any) error {
	return decodeLimit(req, v, MaxBody)
}

// decodeLimit is decode with a cap of max bytes on the body. A longer body
// is refused 400 invalid_body.
func decodeLimit(req *request, v any, max int64) error {
	mt, _, err := mime.ParseMediaType(req.r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return errf(http.StatusUnsupportedMediaType, "unsupported_media_type", "the body must be application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, req.r.Body, max))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errf(http.StatusBadRequest, "invalid_body", "the body is not valid: %v", err)
	}
	if dec.More() {
		return errf(http.StatusBadRequest, "invalid_body", "the body holds more than one JSON value")
	}
	return nil
}

// checkReason enforces the reason every change needs.
func checkReason(reason string) error {
	if len(strings.TrimSpace(reason)) < MinReason {
		return errf(http.StatusUnprocessableEntity, "reason_required", "a reason of at least %d characters is required", MinReason)
	}
	return nil
}

// optionalReason checks the reason of a change whose reason is optional
// (decision D54: marking a command reviewed, and enabling or
// disabling a command for a tenant). A missing, empty or blank reason is
// no reason, recorded as empty in the audit event. A reason that is given
// is trimmed and kept, of any length from one character up to
// MaxOptionalReason, with no control characters; anything else is refused
// with 422 invalid_reason. Every other change keeps checkReason.
func optionalReason(reason string) (string, error) {
	r := strings.TrimSpace(reason)
	if r == "" {
		return "", nil
	}
	if utf8.RuneCountInString(r) > MaxOptionalReason {
		return "", errf(http.StatusUnprocessableEntity, "invalid_reason", "a reason is at most %d characters", MaxOptionalReason)
	}
	for _, c := range r {
		if c < 0x20 || (c >= 0x7f && c <= 0x9f) {
			return "", errf(http.StatusUnprocessableEntity, "invalid_reason", "a reason cannot hold control characters, line breaks included")
		}
	}
	return r, nil
}

// limit reads the limit query parameter.
func limit(req *request) (int, error) {
	s := req.r.URL.Query().Get("limit")
	if s == "" {
		return DefaultLimit, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > MaxLimit {
		return 0, errf(http.StatusBadRequest, "invalid_parameter", "limit must be from 1 to %d", MaxLimit)
	}
	return n, nil
}

// cursor reads the opaque cursor query parameter.
func cursor(req *request) (string, error) {
	s := req.r.URL.Query().Get("cursor")
	if s == "" {
		return "", nil
	}
	data, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(data) == 0 {
		return "", errf(http.StatusBadRequest, "invalid_cursor", "the cursor is not valid")
	}
	return string(data), nil
}

func makeCursor(s string) *string {
	c := base64.RawURLEncoding.EncodeToString([]byte(s))
	return &c
}

// page is a list response.
type page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// pageOf cuts rows (fetched with one extra) to n and sets the cursor from
// the last row kept.
// pageOfErr is pageOf for a view that can refuse a row: the first error is
// returned and no page.
func pageOfErr[R any, T any](rows []R, n int, view func(R) (T, error), key func(R) string) (page[T], error) {
	var err error
	p := pageOf(rows, n, func(r R) T {
		var v T
		if err == nil {
			v, err = view(r)
		}
		return v
	}, key)
	if err != nil {
		return page[T]{}, err
	}
	return p, nil
}

func pageOf[R any, T any](rows []R, n int, view func(R) T, key func(R) string) page[T] {
	p := page[T]{Items: []T{}}
	more := len(rows) > n
	if more {
		rows = rows[:n]
	}
	for _, r := range rows {
		p.Items = append(p.Items, view(r))
	}
	if more && len(rows) > 0 {
		p.NextCursor = makeCursor(key(rows[len(rows)-1]))
	}
	return p
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
