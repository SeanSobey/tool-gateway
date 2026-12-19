// Package wire holds what the tg client and the local core exchange: the
// endpoint paths, the request and response bodies, and the reserved exit
// codes for gateway outcomes.
package wire

import "time"

// Endpoint paths. Every request to them carries Authorization: Bearer <token>.
//
// There are three kinds of token. The core's own token, from
// its state file, is accepted only on PathSession (to obtain a session
// token), PathSignInCode (to obtain a sign-in code for the admin UI),
// PathHealth and PathStop. Exec, help and the admin API take a session
// token or a scope token; the admin UI's static files and the sign-in
// exchange take none.
const (
	PathExec    = "/agent/v1/exec"
	PathHelp    = "/agent/v1/help"
	PathStop    = "/agent/v1/stop"
	PathSession = "/agent/v1/session"
	// PathSignInCode issues a single-use sign-in code for the admin UI
	// (tg ui). It takes the core's own token only.
	PathSignInCode = "/agent/v1/sign-in-code"
	PathHealth     = "/health"
)

// EnvScope holds a scope token. A parent agent sets it for a subagent; a
// client that has it sends it, and never falls back to a session token.
const EnvScope = "TG_SCOPE"

// SessionRequest asks for a session token for the caller, in the tenant and
// profile the selection resolves to (TG_TENANT, TG_PROFILE), for a client
// kind (TG_CLIENT).
type SessionRequest struct {
	Tenant  string `json:"tenant,omitempty"`
	Profile string `json:"profile,omitempty"`
	Client  string `json:"client,omitempty"`
}

// SessionResponse carries a new session token, shown this once.
type SessionResponse struct {
	Token     string    `json:"token"`
	SessionID string    `json:"session_id"`
	TenantID  string    `json:"tenant_id"`
	ProfileID string    `json:"profile_id,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Codes in the error body of a refused session or scope token. A client
// holding a session token gets a new one and sends the request again once;
// a client holding a scope token stops.
const (
	CodeSessionExpired  = "session_expired"
	CodeSessionRevoked  = "session_revoked"
	CodeSessionMismatch = "session_mismatch"
	CodeUnauthenticated = "unauthenticated"
)

// Reserved exit codes. A backend that itself exits with one of these is
// passed through unchanged, so the code alone cannot tell them apart; the
// tg: lines on standard error can.
const (
	ExitRefused      = 120 // the grammar refused the command
	ExitDenied       = 121 // policy, or the read-only rule, denied it
	ExitLimited      = 122 // a limit was reached, or the backend timed out or overflowed
	ExitGatewayError = 123 // the gateway failed
	ExitUnavailable  = 124 // the core could not be reached or started
	// ExitApprovalPending (D153): the command needs a person's approval
	// (tg approve <id> in their own terminal), then to be run again exactly
	// as it was. Nothing ran.
	ExitApprovalPending = 125
)

// MaxBodyBytes caps a request body.
const MaxBodyBytes = 1 << 20

// MaxExecFilesBodyBytes caps the body of an exec request that carries files
// (D153): 8 MiB, room for the 2 MiB files in base64. An exec request without
// files is held to MaxBodyBytes, checked after it is decoded.
const MaxExecFilesBodyBytes = 8 << 20

// Environment variables the client reads and sends with every request.
const (
	// EnvTenant chooses the tenant, by id or name, for this shell. When it
	// is not set the core uses the person's default tenant (tg use).
	EnvTenant = "TG_TENANT"
	// EnvClient names the agent: claude-code, kiro or other (the default).
	EnvClient = "TG_CLIENT"
	// EnvEnvironment chooses the environment of a command when the gateway
	// option --env is not given. Packs without environments ignore it.
	EnvEnvironment = "TG_ENV"
	// EnvProfile chooses the profile for this shell, by id or name. When it
	// is not set the core uses the profile tg use --profile stored, in the
	// default tenant only.
	EnvProfile = "TG_PROFILE"
)

// A core the client reaches over HTTPS instead of starting one (docker
// mode). With EnvCoreURL set (https://<name>:<port>), the client reads
// the core's token and certificate from the folder EnvCoreDir names, the
// core's client folder on the host, trusts that certificate and nothing
// else, and never starts a core.
const (
	EnvCoreURL = "TG_CORE_URL"
	EnvCoreDir = "TG_CORE_DIR"
	// ClientTokenFile and ClientCertFile are what a docker-mode core writes
	// into its client folder: its own token (as core.json holds it in local
	// mode) and its certificate, the public part only.
	ClientTokenFile = "core.token"
	ClientCertFile  = "core.crt"
)

// Headers that carry the same values on admin API requests.
const (
	HeaderTenant = "X-TG-Tenant"
	HeaderClient = "X-TG-Client"
	// HeaderProfile carries TG_PROFILE (D58). The caller's own reads
	// under /me resolve the caller as a command is resolved, and a
	// profile named here must be the one the token's session is bound to.
	HeaderProfile = "X-TG-Profile"
)

// ExecRequest asks the core to run, or describe, one command. Args are what
// the caller typed after "tg" and its gateway options, starting with the
// pack's command word. Tenant and Client come from TG_TENANT and TG_CLIENT.
type ExecRequest struct {
	Args   []string          `json:"args"`
	Hints  map[string]string `json:"hints,omitempty"`
	Tenant string            `json:"tenant,omitempty"`
	Client string            `json:"client,omitempty"`
	// Env is the gateway option --env (tg --env <name> <pack> ...), and
	// EnvVar is TG_ENV. The option wins; a pack without environments
	// refuses the option and ignores the variable.
	Env    string `json:"env,omitempty"`
	EnvVar string `json:"env_var,omitempty"`
	// Profile is TG_PROFILE.
	Profile string `json:"profile,omitempty"`
	// Files are the files the client attached (D148, D153): one for each
	// file flag the caller gave, whose value in Args the client replaced by
	// the file's placeholder (tg-file:<n> for a file the backend reads,
	// tg-out:<n> for one it writes). Only exec takes them.
	Files []File `json:"files,omitempty"`
}

// File is a file a request carries (D153). Index is the n of its
// placeholder; Flag the file flag's long name; Direction "in" (the client
// read it and Data holds it) or "out" (the backend writes it; no data);
// Name its path inside the client's root, with forward slashes, for display
// and for its extension. For "in", Bytes and SHA256 ("sha256:" and hex)
// describe Data. Data travels as base64 (encoding/json's form for []byte).
type File struct {
	Index     int    `json:"index"`
	Flag      string `json:"flag"`
	Direction string `json:"direction"`
	Name      string `json:"name"`
	SHA256    string `json:"sha256,omitempty"`
	Bytes     int64  `json:"bytes"`
	Data      []byte `json:"data,omitempty"`
}

// OutFile is a file the backend wrote for a tg-out:<n> placeholder, as the
// core read it back from the run's folder: the client writes it only to the
// path the caller gave for that index.
type OutFile struct {
	Index  int    `json:"index"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Data   []byte `json:"data,omitempty"`
}

// ExecResponse is the outcome. When the backend ran, ExitCode is its own
// exit code; otherwise it is one of the reserved codes. Messages are printed
// by the client to standard error, each prefixed "tg: ".
type ExecResponse struct {
	ID        string   `json:"id,omitempty"`
	Decision  string   `json:"decision,omitempty"`
	ExitCode  int      `json:"exit_code"`
	Stdout    []byte   `json:"stdout,omitempty"`
	Stderr    []byte   `json:"stderr,omitempty"`
	Messages  []string `json:"messages,omitempty"`
	GatewayMS float64  `json:"gateway_ms"`
	BackendMS float64  `json:"backend_ms"`
	// Files are the output files the backend wrote (D153), by index.
	Files []OutFile `json:"files,omitempty"`
}

// Health is the body of GET /health.
type Health struct {
	Status   string `json:"status"`
	PID      int    `json:"pid"`
	Version  string `json:"version"`
	InFlight int64  `json:"in_flight"`
}

// ErrorBody is the body of a request the core rejected before handling it.
type ErrorBody struct {
	Error string `json:"error"`
	// Code is set when a token was refused: one of the Code
	// constants.
	Code string `json:"code,omitempty"`
}

// SignInCodeRequest asks for a sign-in code for the admin UI. It has
// no fields: the code is for the person the core identifies.
type SignInCodeRequest struct{}

// SignInCodeResponse carries a single-use sign-in code, valid until
// ExpiresAt (at most a minute). The admin UI exchanges it for a session
// token with POST /api/v1/auth/exchange.
type SignInCodeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}
