package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/mcp"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/version"
)

// MCP server supervision. The core keeps one server process per
// connection, started on demand when a command needs it, health-checked by
// the initialize handshake, stopped when idle, and restarted after a crash
// with back-off. Two connections never share a process, so they never share
// credentials. Everything time-related reads the core's clock (c.now), so
// tests move it instead of waiting.

// Defaults and bounds of supervision.
const (
	defaultServerStart = 30 * time.Second
	defaultServerIdle  = 15 * time.Minute
	serverStopGrace    = 2 * time.Second
	// backoffBase is the wait after the first failure; it doubles with
	// each failure in a row, up to backoffMax.
	backoffBase = time.Second
	backoffMax  = time.Minute
	// messageSlack is added to a pack's output limit to cap one message
	// from its server: the JSON around the output, and its escaping.
	messageSlack = 1 << 20
)

// errServerUnavailable wraps every reason a server could not be used: the
// request is refused as a gateway error (exit 123) and nothing ran.
var errServerUnavailable = errors.New("server unavailable")

// mcpServer is one running server, for one connection.
type mcpServer struct {
	connID      string
	connName    string
	packID      string
	fingerprint string
	idle        time.Duration
	proc        *runner.Process
	client      *mcp.Client
	dir         string   // the server's own work folder
	secrets     []string // values masked out of anything logged

	mu       sync.Mutex
	inUse    int
	lastUsed time.Time
	retired  bool // replaced or broken: stopped once no call uses it
	stopped  bool
	// wedged is set when the server failed a call (it timed out, crashed
	// or sent too much): it is stopped at once, with no grace.
	wedged bool
}

// alive reports whether the process has not exited.
func (s *mcpServer) alive() bool {
	select {
	case <-s.proc.Exited():
		return false
	default:
		return true
	}
}

// serverSlot is a connection's place in the supervisor.
type serverSlot struct {
	mu       sync.Mutex // held while a server is started or replaced
	srv      *mcpServer
	failures int
	retryAt  time.Time
}

// supervisor holds the servers of every connection.
type supervisor struct {
	c      *Core
	mu     sync.Mutex
	slots  map[string]*serverSlot
	closed bool
	// grace is how long a stopped server may take to exit after its input
	// is closed before its tree is stopped (serverStopGrace).
	grace time.Duration
	// stops counts the servers being stopped in the background, so
	// stopAll can wait for them.
	stops sync.WaitGroup
}

// goStop stops a server in the background.
func (sv *supervisor) goStop(s *mcpServer, why string) {
	sv.stops.Add(1)
	go func() {
		defer sv.stops.Done()
		sv.c.stopServer(s, why)
	}()
}

func newSupervisor(c *Core) *supervisor {
	return &supervisor{c: c, slots: map[string]*serverSlot{}, grace: serverStopGrace}
}

func (sv *supervisor) slot(connID string) (*serverSlot, error) {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if sv.closed {
		return nil, fmt.Errorf("%w: the core is stopping", errServerUnavailable)
	}
	sl := sv.slots[connID]
	if sl == nil {
		sl = &serverSlot{}
		sv.slots[connID] = sl
	}
	return sl, nil
}

// backoff is the wait after n failures in a row.
func backoff(n int) time.Duration {
	d := backoffBase
	for i := 1; i < n && d < backoffMax; i++ {
		d *= 2
	}
	if d > backoffMax {
		d = backoffMax
	}
	return d
}

// serverFor returns the running server for a request's connection, starting
// one when there is none, its configuration changed, or it died. The caller
// must release it. Every error wraps errServerUnavailable.
func (sv *supervisor) serverFor(ctx context.Context, ps *packState, conn *storage.Connection, v *storage.BackendVersion) (*mcpServer, error) {
	c := sv.c
	cred, err := c.credentialRef(ctx, conn)
	if err != nil {
		return nil, err
	}
	fp, err := c.serverFingerprint(ps, conn, v, cred)
	if err != nil {
		return nil, err
	}
	sl, err := sv.slot(conn.ID)
	if err != nil {
		return nil, err
	}
	sl.mu.Lock()
	defer sl.mu.Unlock()
	now := c.now()
	if s := sl.srv; s != nil {
		s.mu.Lock()
		usable := s.alive() && !s.retired && s.fingerprint == fp
		dead := !s.alive() && !s.stopped && !s.retired
		if usable {
			s.inUse++
			s.lastUsed = now
			s.mu.Unlock()
			return s, nil
		}
		s.retired = true
		s.mu.Unlock()
		sl.srv = nil
		if dead {
			// It exited on its own while idle: a failure, like a crash.
			sl.failures++
			sl.retryAt = now.Add(backoff(sl.failures))
			c.logger.Printf("mcp: the %s server for connection %s exited on its own (status %d)%s", s.packID, s.connName, s.proc.ExitCode(), s.stderrNote())
		}
		sv.retire(s)
	}
	if now.Before(sl.retryAt) {
		wait := sl.retryAt.Sub(now).Round(time.Second)
		if wait < time.Second {
			wait = time.Second
		}
		return nil, fmt.Errorf("%w: the %s server for connection %s failed and is restarted with back-off; try again in %s",
			errServerUnavailable, ps.pack.Command, conn.Name, wait)
	}
	s, failed, err := c.startServer(ctx, ps, conn, v, cred, fp)
	if err != nil {
		if failed {
			sl.failures++
			sl.retryAt = c.now().Add(backoff(sl.failures))
		}
		return nil, err
	}
	s.inUse, s.lastUsed = 1, c.now()
	sl.srv = s
	return s, nil
}

// Outcomes of a call, for release.
const (
	outcomeNone     = iota // the call did not reach the server, or it was cancelled
	outcomeOK              // the server answered: failures in a row are reset
	outcomeCrashed         // the server died during the call
	outcomeBroken          // the connection cannot be used again (a message too large)
	outcomeTimedOut        // the call ran out of time: the server may be wedged
)

// release ends one use of a server. A crash counts as a failure, for
// back-off; a server that is retired or broken is stopped once unused.
func (sv *supervisor) release(s *mcpServer, outcome int) {
	c := sv.c
	sv.mu.Lock()
	sl := sv.slots[s.connID]
	sv.mu.Unlock()
	s.mu.Lock()
	if s.inUse > 0 {
		s.inUse--
	}
	s.lastUsed = c.now()
	if outcome == outcomeCrashed || outcome == outcomeBroken || outcome == outcomeTimedOut {
		s.retired, s.wedged = true, true
	}
	stop := s.retired && s.inUse == 0 && !s.stopped
	if stop {
		s.stopped = true
	}
	s.mu.Unlock()
	if sl != nil && outcome != outcomeNone {
		sl.mu.Lock()
		switch outcome {
		case outcomeOK:
			sl.failures, sl.retryAt = 0, time.Time{}
		case outcomeCrashed, outcomeTimedOut:
			sl.failures++
			sl.retryAt = c.now().Add(backoff(sl.failures))
		}
		if sl.srv == s && s.retired {
			sl.srv = nil
		}
		sl.mu.Unlock()
	}
	if stop {
		sv.goStop(s, "retired")
	}
}

// retire marks a server as replaced: it is stopped now if no call uses it,
// else when the last one releases it.
func (sv *supervisor) retire(s *mcpServer) {
	s.mu.Lock()
	s.retired = true
	stop := s.inUse == 0 && !s.stopped
	if stop {
		s.stopped = true
	}
	s.mu.Unlock()
	if stop {
		sv.goStop(s, "replaced")
	}
}

// sweep stops every server that has been unused for its idle time, as of
// now. The core's serve loop calls it on each tick; tests call it with a
// clock they moved.
func (sv *supervisor) sweep(now time.Time) {
	sv.mu.Lock()
	slots := make([]*serverSlot, 0, len(sv.slots))
	for _, sl := range sv.slots {
		slots = append(slots, sl)
	}
	sv.mu.Unlock()
	for _, sl := range slots {
		if !sl.mu.TryLock() {
			continue // a server is being started; look again next tick
		}
		s := sl.srv
		var idle *mcpServer
		if s != nil {
			s.mu.Lock()
			if s.inUse == 0 && !s.stopped && now.Sub(s.lastUsed) >= s.idle {
				s.stopped, s.retired = true, true
				idle = s
				sl.srv = nil
			}
			s.mu.Unlock()
		}
		sl.mu.Unlock()
		if idle != nil {
			sv.c.stopServer(idle, "idle")
		}
	}
}

// stopAll stops every server and refuses new ones; the core calls it when
// it closes.
func (sv *supervisor) stopAll() {
	sv.mu.Lock()
	sv.closed = true
	var all []*mcpServer
	for _, sl := range sv.slots {
		sl.mu.Lock()
		if s := sl.srv; s != nil {
			s.mu.Lock()
			if !s.stopped {
				s.stopped, s.retired = true, true
				all = append(all, s)
			}
			s.mu.Unlock()
			sl.srv = nil
		}
		sl.mu.Unlock()
	}
	sv.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range all {
		wg.Add(1)
		go func() { defer wg.Done(); sv.c.stopServer(s, "the core is stopping") }()
	}
	wg.Wait()
	sv.stops.Wait()
}

// running lists the connection ids that have a live server (tests).
func (sv *supervisor) running() map[string]int {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	out := map[string]int{}
	for id, sl := range sv.slots {
		if s := sl.srv; s != nil && s.alive() {
			out[id] = s.proc.Pid()
		}
	}
	return out
}

// stopServer stops a server's process and removes its work folder. A
// server that failed a call is stopped at once; any other is first asked to
// exit by closing its input, and stopped after the grace. Nothing here
// waits on a write the server is not reading.
func (c *Core) stopServer(s *mcpServer, why string) {
	_ = s.client.Close()
	grace := c.servers.grace
	s.mu.Lock()
	if s.wedged {
		grace = 0
	}
	s.mu.Unlock()
	if err := s.proc.Stop(grace); err != nil {
		c.logger.Printf("mcp: stopping the %s server for connection %s: %v", s.packID, s.connName, err)
	}
	if err := state.RemoveTree(s.dir, c.workDir); err != nil {
		c.logger.Printf("mcp: removing %s: %v", s.dir, err)
	}
	c.logger.Printf("mcp: stopped the %s server for connection %s (%s)", s.packID, s.connName, why)
}

// stderrNote is the end of a server's standard error for the core's log,
// with every secret of its connection and anything shaped like one masked.
func (s *mcpServer) stderrNote() string {
	return maskedTail(s.proc.StderrTail(), s.secrets)
}

func maskedTail(tail []byte, secrets []string) string {
	text := strings.TrimSpace(maskText(string(tail), secrets))
	if text == "" {
		return ""
	}
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, text)
	if len(text) > 1000 {
		text = "..." + text[len(text)-1000:]
	}
	return "; its last output on standard error: " + text
}

// minFragment is the shortest end of a secret masked where a text starts
// with it (a tail cut through a secret).
const minFragment = 4

// maskText replaces every secret in a server's text with the mask, and the
// end of a secret where the text starts with one (the runner keeps the last
// bytes of standard error, so its first bytes can be the end of a secret),
// then applies the redaction patterns. It runs on the whole text, before
// anything is cut for display.
func maskText(text string, secrets []string) string {
	for _, sec := range secrets {
		if sec != "" {
			text = strings.ReplaceAll(text, sec, redact.Mask)
		}
	}
	for _, sec := range secrets {
		for k := len(sec) - 1; k >= minFragment; k-- {
			if strings.HasPrefix(text, sec[len(sec)-k:]) {
				text = redact.Mask + text[k:]
				break
			}
		}
	}
	return redact.Value(text)
}

// envFileDirs are the folders env files may be in (credentials.env_file_dirs
// in config.yaml, D60).
func (c *Core) envFileDirs() []string { return c.cfg.Credentials.EnvFilePaths }

// credentialRef reads the connection's credential reference.
func (c *Core) credentialRef(ctx context.Context, conn *storage.Connection) (*storage.CredentialRef, error) {
	if conn.CredentialRefID == "" {
		return nil, nil
	}
	var cred *storage.CredentialRef
	err := c.db.Read(ctx, func(tx storage.Tx) error {
		var err error
		cred, err = tx.Tenant(conn.TenantID).GetCredentialRef(conn.CredentialRefID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("%w: reading the credential reference of connection %s: %v", errServerUnavailable, conn.Name, err)
	}
	return cred, nil
}

// serverFingerprint is what a running server was started from. When it
// changes (the connection's address or credential reference, a secret set
// again, the env file changed, the pin moved), the next call starts a new
// server. It holds no secret.
func (c *Core) serverFingerprint(ps *packState, conn *storage.Connection, v *storage.BackendVersion, cred *storage.CredentialRef) (string, error) {
	pv := ps.view()
	parts := []string{conn.ID, conn.UpstreamURL, conn.CredentialRefID, pv.exe, strings.Join(pv.exeArgs, "\x00")}
	if v != nil {
		parts = append(parts, v.ID, v.Version)
	}
	if cred != nil {
		parts = append(parts, cred.Provider, cred.Locator, strings.Join(cred.Variables, ","), timeText(cred.RotatedAt), timeText(cred.RemovedAt))
		if cred.Provider == storage.ProviderEnvFile {
			// Only a file that passes the D60 check is looked at.
			parts = append(parts, credential.EnvFileStamp(cred.Locator, c.envFileDirs()))
		}
	}
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func timeText(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// credentialsFor reads the secrets a connection's credential reference
// supplies to its backend (an MCP server, or a CLI pack with credential
// variables): from the operating system's store, or an env
// file. Every variable must be one the pack allows, and every variable the
// pack requires must be there. The errors name variables, never values.
//
// In docker mode the reference must be one the developer supplies
// (volume_store or env_file): the host provider and os_store are refused
// here as when a connection is written, and the variables are the pack's
// credential variables or, for a CLI pack that declares none, its isolated
// route's secret variable (pack.ContainerVariable). volume_store is read
// only in docker mode. A pack whose credential variables are all optional
// (D126) also runs there on the host reference, holding nothing: the
// backend then gets none of them.
func (c *Core) credentialsFor(ps *packState, conn *storage.Connection, cred *storage.CredentialRef) (map[string]string, error) {
	p := ps.pack
	out := map[string]string{}
	if cred != nil && cred.RemovedAt != nil {
		return nil, fmt.Errorf("connection %s names credential reference %s, which was removed; name another with tg admin connection update %s --credential <id>", conn.Name, cred.ID, conn.Name)
	}
	allowed, required := p.CredentialVariable, p.Connection.Credential.Variables
	if c.docker {
		allowed, required = p.ContainerVariable, p.ContainerRequired()
		// A pack whose credential variables are all optional (D126) runs
		// on a connection that gives none: the host reference, which holds
		// nothing, so the backend gets no secret.
		none := p.RequiresNoCredential() && (cred == nil || (cred.Provider == storage.ProviderHost && len(cred.Variables) == 0))
		if !none && (cred == nil || (cred.Provider != storage.ProviderVolumeStore && cred.Provider != storage.ProviderEnvFile)) {
			provider := "no"
			if cred != nil {
				provider = "the " + cred.Provider
			}
			return nil, fmt.Errorf("connection %s has %s credential reference, and a core in a container (docker mode) runs a connection only on a credential the developer supplies: a volume_store reference (tg admin credential add --provider volume_store, then tg admin credential set) or an env_file reference (a file in a folder mounted into the container and listed under credentials.env_file_dirs); name it with tg admin connection update %s --credential <id>",
				conn.Name, provider, conn.Name)
		}
	}
	// One of several sets: exactly one, whole, checked by name before
	// any value is read.
	var names []string
	if cred != nil {
		names = cred.Variables
	}
	if why := p.OneOfProblem(names); why != "" {
		return nil, fmt.Errorf("connection %s's credential reference does not fit %s: %s; give the connection one that does (tg admin credential add, then tg admin connection update %s --credential <id>)", conn.Name, p.Command, why, conn.Name)
	}
	if cred != nil {
		for _, name := range cred.Variables {
			if !allowed(name) {
				return nil, fmt.Errorf("credential reference %s supplies %s, which pack %s does not take (connection.credential in its pack.yaml)", cred.ID, name, p.ID)
			}
		}
		switch cred.Provider {
		case storage.ProviderHost:
		case storage.ProviderOSStore, storage.ProviderVolumeStore:
			store := c.creds
			if cred.Provider == storage.ProviderVolumeStore {
				if !c.docker {
					return nil, fmt.Errorf("credential reference %s is a volume_store reference, which only a core in a container (docker mode) reads", cred.ID)
				}
				store = c.volume
			}
			for _, name := range cred.Variables {
				v, err := store.Get(credential.Target(cred.ID, name))
				if errors.Is(err, credential.ErrNotFound) {
					return nil, fmt.Errorf("credential reference %s holds no secret for %s; set it with: tg admin credential set %s %s --reason \"<why>\"", cred.ID, name, cred.ID, name)
				}
				if err != nil {
					return nil, fmt.Errorf("reading %s of credential reference %s: %v", name, cred.ID, err)
				}
				out[name] = v
			}
		case storage.ProviderEnvFile:
			vals, err := credential.ReadEnvFile(cred.Locator, c.envFileDirs(), cred.Variables)
			if err != nil {
				return nil, fmt.Errorf("credential reference %s: %v", cred.ID, err)
			}
			for k, v := range vals {
				out[k] = v
			}
		default:
			return nil, fmt.Errorf("credential reference %s has provider %q, which local mode does not read", cred.ID, cred.Provider)
		}
	}
	for _, name := range required {
		if _, ok := out[name]; !ok {
			return nil, fmt.Errorf("%s needs %s, and connection %s's credential reference does not supply it; give the connection one that does (tg admin credential add, then tg admin connection update %s --credential <id>)",
				p.Command, name, conn.Name, conn.Name)
		}
	}
	for name, v := range out {
		if err := credential.CheckSecret(v); err != nil {
			return nil, fmt.Errorf("%s of credential reference %s: %v", name, cred.ID, err)
		}
	}
	return out, nil
}

// upstreamValue is what goes into the pack's host variable: the
// connection's upstream address, as a URL when the pack names a scheme. It
// must pass the same check the admin API makes when the address is
// written, or the server is not started. The host is lower-cased (host
// names are case-insensitive, and a target compared with it, such as
// twg's --site, is always lower case).
func upstreamValue(p *pack.Pack, conn *storage.Connection) (string, error) {
	if p.Connection.Host.Env == "" {
		return "", nil
	}
	if conn.UpstreamURL == "" || !config.HostRe.MatchString(conn.UpstreamURL) {
		return "", fmt.Errorf("connection %s has no valid upstream address, and %s is never started without one in %s (it would fall back to a host or configuration of its own); set it with tg admin connection update %s --host <host>",
			conn.Name, p.Command, p.Connection.Host.Env, conn.Name)
	}
	host := strings.ToLower(conn.UpstreamURL)
	if p.Connection.Host.Scheme != "" {
		return p.Connection.Host.Scheme + "://" + host, nil
	}
	return host, nil
}

// startServer starts and initializes a server for a connection. failed is
// true when the server itself failed (it would not start, exited, or
// failed the handshake), which counts for back-off; a configuration
// problem (no address, a missing secret) does not.
func (c *Core) startServer(ctx context.Context, ps *packState, conn *storage.Connection, v *storage.BackendVersion, cred *storage.CredentialRef, fp string) (*mcpServer, bool, error) {
	p := ps.pack
	fail := func(failed bool, format string, a ...any) (*mcpServer, bool, error) {
		return nil, failed, fmt.Errorf("%w: "+format, append([]any{errServerUnavailable}, a...)...)
	}
	// The program: from the install folder config.yaml names (a host
	// pin), or from the pinned tool store version's folder.
	pv := ps.view()
	program, args := pv.exe, pv.exeArgs
	if v != nil && v.Origin == storage.OriginStore {
		if ps.storeErr != nil {
			return fail(false, "cannot run %s %s: %s", p.Command, v.Version, errText(ps.storeErr))
		}
		var err error
		if program, args, err = mcpLaunch(p, v.InstallPath); err != nil {
			return fail(false, "cannot run %s %s from the tool store: %s", p.Command, v.Version, errText(err))
		}
	} else if pv.exeErr != nil {
		return fail(false, "cannot run %s: %s", p.Command, errText(pv.exeErr))
	}
	host, err := upstreamValue(p, conn)
	if err != nil {
		return fail(false, "%v", err)
	}
	secrets, err := c.credentialsFor(ps, conn, cred)
	if err != nil {
		return fail(false, "%v", err)
	}
	set := map[string]string{}
	if len(pv.pathDirs) > 0 {
		set["PATH"] = strings.Join(pv.pathDirs, string(os.PathListSeparator))
	}
	for k, v := range p.Environment.Set {
		set[k] = v
	}
	if p.Connection.Host.Env != "" {
		set[p.Connection.Host.Env] = host
	}
	for k, v := range secrets {
		set[k] = v
	}
	// Docker mode: the connection's own config folder as the server's
	// home, so two connections' servers never share one.
	iso, err := c.isolationEnv(p, conn)
	if err != nil {
		return fail(false, "%v", err)
	}
	for k, v := range iso {
		set[k] = v
	}
	endpoint := ""
	if p.Server.Transport == pack.TransportHTTP {
		port, err := freePort()
		if err != nil {
			return fail(false, "finding a free port for the %s server: %v", p.Command, err)
		}
		set[p.Server.HTTP.PortEnv] = strconv.Itoa(port)
		endpoint = "http://127.0.0.1:" + strconv.Itoa(port) + p.Server.HTTP.Path
	}
	base := append(append([]string(nil), runner.BaseEnv...), p.Environment.Pass...)
	env := runner.BuildEnv(base, set)
	masks := make([]string, 0, len(secrets))
	for _, v := range secrets {
		masks = append(masks, v)
	}

	dir, err := os.MkdirTemp(c.workDir, "mcp-")
	if err != nil {
		return fail(false, "creating a working folder for the %s server: %v", p.Command, err)
	}
	proc, err := runner.StartServer(runner.ServerSpec{Path: program, Args: args, Env: env, Dir: dir})
	if err != nil {
		_ = state.RemoveTree(dir, c.workDir)
		return fail(true, "could not start the %s server: %v", p.Command, err)
	}
	limit := p.Limits.MaxOutputBytes + messageSlack
	var client *mcp.Client
	if endpoint == "" {
		client = mcp.NewStdio(proc.Stdin(), proc.Stdout(), limit)
	} else if client, err = mcp.NewHTTP(endpoint, limit); err != nil {
		_ = proc.Stop(0)
		_ = state.RemoveTree(dir, c.workDir)
		return fail(true, "%v", err)
	}
	s := &mcpServer{connID: conn.ID, connName: conn.Name, packID: p.ID, fingerprint: fp, proc: proc, client: client, dir: dir,
		secrets: masks, idle: serverIdle(p)}
	startBy := serverStartTime(p)
	sctx, cancel := context.WithTimeout(ctx, startBy)
	defer cancel()
	info, err := initializeServer(sctx, client, proc, endpoint != "", p.Server.Name)
	if err != nil {
		_ = client.Close()
		_ = proc.Stop(0)
		// The whole of its standard error, once the stopped tree has let go
		// of it (or the caller has left).
		select {
		case <-proc.Done():
		case <-ctx.Done():
		}
		_ = state.RemoveTree(dir, c.workDir)
		// The error can quote the server (a JSON-RPC message): masked like
		// its standard error.
		why := maskText(err.Error(), masks)
		c.logger.Printf("mcp: the %s server for connection %s failed to start: %s%s", p.ID, conn.Name, why, maskedTail(proc.StderrTail(), masks))
		if ctx.Err() != nil {
			return fail(false, "the caller went away while the %s server was starting", p.Command)
		}
		return fail(true, "the %s server for connection %s failed to start (%s); see core.log", p.Command, conn.Name, why)
	}
	c.logger.Printf("mcp: started the %s server for connection %s: pid %d, %s %s, protocol %s", p.ID, conn.Name, proc.Pid(),
		printableName(info.Name), printableName(info.Version), info.Protocol)
	return s, false, nil
}

// initializeServer runs the handshake. Over HTTP the server needs a moment
// to listen: connection failures are retried until ctx ends. A server that
// exits during the handshake fails it at once.
func initializeServer(ctx context.Context, client *mcp.Client, proc *runner.Process, overHTTP bool, wantName string) (*mcp.ServerInfo, error) {
	for {
		info, err := client.Initialize(ctx, version.Version, wantName)
		if err == nil {
			return info, nil
		}
		select {
		case <-proc.Exited():
			return nil, fmt.Errorf("the server exited (status %d)", proc.ExitCode())
		default:
		}
		if !overHTTP || !errors.Is(err, mcp.ErrClosed) || ctx.Err() != nil {
			if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, errors.New("no answer to initialize in time")
			}
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, errors.New("no answer to initialize in time")
		case <-proc.Exited():
			return nil, fmt.Errorf("the server exited (status %d)", proc.ExitCode())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func serverStartTime(p *pack.Pack) time.Duration {
	if p.Server.StartSeconds > 0 {
		return time.Duration(p.Server.StartSeconds) * time.Second
	}
	return defaultServerStart
}

func serverIdle(p *pack.Pack) time.Duration {
	if p.Server.IdleSeconds > 0 {
		return time.Duration(p.Server.IdleSeconds) * time.Second
	}
	return defaultServerIdle
}

// freePort asks the operating system for a free loopback port.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func printableName(s string) string {
	if len(s) > 80 {
		s = s[:80]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// resolveMCP finds an MCP pack's server where config.yaml says it is
// installed: the install folder, the entry script inside it, and the
// program (in the folder, else on the core's PATH). The version is the one
// config.yaml gives. Anything missing makes the pack unusable, with a
// message that says what to fix. A tool store version is found the
// same way in its own folder when a connection pinned to it starts its
// server (mcpLaunch).
func (c *Core) resolveMCP(ps *packState, nv *probeView) {
	p := ps.pack
	if err := checkMCPCredentialVars(p); err != nil {
		nv.exeErr = err
		return
	}
	cfg := c.cfg.MCPServers[p.ID]
	if cfg == nil || cfg.Path == "" {
		nv.exeErr = fmt.Errorf("config.yaml does not say where its server is installed: add mcp_servers.%s with dir and version", p.ID)
		nv.hostAbsent = true
		return
	}
	program, args, err := mcpLaunch(p, cfg.Path)
	if err != nil {
		nv.exeErr = err
		return
	}
	dirs, _, err := findPathDirs(p, exec.LookPath, "when the core started")
	if err != nil {
		nv.exeErr = err
		return
	}
	nv.exe, nv.exeArgs, nv.pathDirs = program, args, dirs
	nv.version = cfg.Version
	if ref, verified, err := p.GrammarFor(cfg.Version); err == nil {
		nv.grammar, nv.grammarFile, nv.verified = ref.Grammar, ref.File, verified
	}
}

// checkMCPCredentialVars refuses a credential variable that would replace
// one the operating system needs.
func checkMCPCredentialVars(p *pack.Pack) error {
	for _, name := range p.CredentialNames() {
		for _, b := range runner.BaseEnv {
			if strings.EqualFold(b, name) {
				return fmt.Errorf("credential variable %s is one the operating system needs; the pack may not replace it", name)
			}
		}
	}
	return nil
}

// mcpLaunch is how an MCP pack's server starts from an install folder: the
// program (server.command, found in the folder, else on the core's PATH)
// and its arguments (the entry script inside the folder, made absolute,
// then server.args). The folder must exist and the script be a file in it.
func mcpLaunch(p *pack.Pack, dir string) (string, []string, error) {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return "", nil, fmt.Errorf("the server's install folder %s is not a folder", dir)
	}
	var args []string
	if p.Server.Script != "" {
		script := filepath.Join(dir, filepath.FromSlash(p.Server.Script))
		if st, err := os.Stat(script); err != nil || !st.Mode().IsRegular() {
			return "", nil, fmt.Errorf("the server's entry script %s was not found in its install folder", script)
		}
		args = append(args, script)
	}
	args = append(args, p.Server.Args...)
	for _, name := range []string{p.Server.Command, p.Server.Command + ".exe"} {
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() && (runtime.GOOS != "windows" || strings.HasSuffix(strings.ToLower(name), ".exe")) {
			return cand, args, nil
		}
	}
	found, err := exec.LookPath(p.Server.Command)
	if err != nil {
		return "", nil, fmt.Errorf("%s, which starts the server, was found neither in %s nor on PATH", p.Server.Command, dir)
	}
	program, err := filepath.Abs(found)
	if err != nil {
		return "", nil, err
	}
	return program, args, nil
}
