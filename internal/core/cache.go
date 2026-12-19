package core

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// The read cache and in-flight sharing (architecture.md section 10.1).
//
// Both apply only to commands whose grammar entry has cache_seconds above
// zero: the grammar is where a person decided that a result may be reused.
// Both use one key (resultKey), so a result never crosses tenants, people,
// connections, backend versions, profiles, scopes, argument lists or limits.
//
// Every request is decided in full first (decide), then counted against its
// own rate and concurrency limits and its scope's budget, then served from
// the cache, or joins a run already in flight under its key, or starts one.
// Each request writes its own execution row; cache_hit is true on every row
// whose request did not start the backend itself.
//
// What is stored: the standard output and error of a run that ended with
// exit code 0, not cut short, exactly as the caller received them (the
// gateway does not redact output, so neither does the cache), in memory
// only, until cache_seconds pass, within a total size (defaultCacheBytes)
// and a number of entries (defaultCacheEntries); the least recently used
// entries go first. Nothing is written to disk and a restart empties it.

const (
	defaultCacheBytes   = 64 << 20
	defaultCacheEntries = 4096
)

// cacheEntry is one stored result.
type cacheEntry struct {
	key     string
	stdout  []byte
	stderr  []byte
	expires time.Time
	size    int
	elem    *list.Element
}

// flightResult is what a shared run produced. res is nil when the backend
// never started; then limited says whether that was a limit (the pack's
// concurrency) and msg says why.
type flightResult struct {
	res     *runner.Result
	limited bool
	msg     string
	err     string
}

// flight is one backend run shared by the requests that joined it.
type flight struct {
	key     string
	done    chan struct{}
	out     *flightResult
	waiters int // guarded by shareGroup.mu
	ctx     context.Context
	cancel  context.CancelFunc
}

// shareGroup holds the cache and the runs in flight, under one lock, so a
// request finds either a fresh entry, a run to join, or starts one.
type shareGroup struct {
	mu         sync.Mutex
	flights    map[string]*flight
	entries    map[string]*cacheEntry
	lru        *list.List // front: most recently used
	bytes      int
	maxBytes   int
	maxEntries int
}

func newShareGroup(maxBytes, maxEntries int) *shareGroup {
	return &shareGroup{flights: map[string]*flight{}, entries: map[string]*cacheEntry{}, lru: list.New(),
		maxBytes: maxBytes, maxEntries: maxEntries}
}

// join returns a copy of a fresh cache entry for key; or else the run in
// flight under key, joined; or else a new run that the caller leads.
func (g *shareGroup) join(key string, now time.Time) (*cacheEntry, *flight, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if e, ok := g.entries[key]; ok {
		if now.Before(e.expires) {
			g.lru.MoveToFront(e.elem)
			cp := *e
			cp.stdout = append([]byte(nil), e.stdout...)
			cp.stderr = append([]byte(nil), e.stderr...)
			return &cp, nil, false
		}
		g.removeLocked(e)
	}
	if f, ok := g.flights[key]; ok {
		f.waiters++
		return nil, f, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &flight{key: key, done: make(chan struct{}), waiters: 1, ctx: ctx, cancel: cancel}
	g.flights[key] = f
	return nil, f, true
}

// wait waits for the flight's result, or for ctx to end. A caller that
// leaves stops counting as a waiter; when the last one leaves the run is
// stopped, as a run with one caller is when its client goes away.
func (g *shareGroup) wait(ctx context.Context, f *flight) (*flightResult, bool) {
	select {
	case <-f.done:
		return f.out, true
	case <-ctx.Done():
	}
	g.mu.Lock()
	f.waiters--
	last := f.waiters == 0
	if last && g.flights[f.key] == f {
		// Nobody waits: the run is stopped, and taken out at once, so a new
		// request with the same key starts its own run instead of joining
		// one that is ending.
		delete(g.flights, f.key)
	}
	g.mu.Unlock()
	if last {
		f.cancel()
	}
	return nil, false
}

// finish publishes a flight's result, and stores it when it may be reused:
// exit code 0, nothing cut short, cacheFor above zero.
func (g *shareGroup) finish(f *flight, out *flightResult, cacheFor time.Duration, now time.Time) {
	g.mu.Lock()
	if g.flights[f.key] == f {
		delete(g.flights, f.key)
	}
	// A run every caller left is not stored, even if it ended well.
	if r := out.res; r != nil && f.ctx.Err() == nil && cacheFor > 0 && r.ExitCode == 0 && !r.Overflow && !r.TimedOut && !r.Canceled {
		g.putLocked(&cacheEntry{key: f.key, stdout: append([]byte(nil), r.Stdout...), stderr: append([]byte(nil), r.Stderr...),
			expires: now.Add(cacheFor), size: len(f.key) + len(r.Stdout) + len(r.Stderr)})
	}
	f.out = out
	g.mu.Unlock()
	close(f.done)
	f.cancel()
}

func (g *shareGroup) putLocked(e *cacheEntry) {
	if old, ok := g.entries[e.key]; ok {
		g.removeLocked(old)
	}
	if e.size > g.maxBytes {
		return
	}
	for g.lru.Len() > 0 && (g.bytes+e.size > g.maxBytes || g.lru.Len() >= g.maxEntries) {
		g.removeLocked(g.lru.Back().Value.(*cacheEntry))
	}
	e.elem = g.lru.PushFront(e)
	g.entries[e.key] = e
	g.bytes += e.size
}

func (g *shareGroup) removeLocked(e *cacheEntry) {
	g.lru.Remove(e.elem)
	delete(g.entries, e.key)
	g.bytes -= e.size
}

// waiting is the number of requests waiting on runs in flight (tests).
func (g *shareGroup) waiting() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, f := range g.flights {
		n += f.waiters
	}
	return n
}

// stored is the number of cache entries and their total size (tests).
func (g *shareGroup) stored() (int, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.entries), g.bytes
}

// resultKey is the key of a request's result: everything that could make
// two requests' results differ or belong to different callers. The backend
// arguments are those rebuilt after argument constraints, so they are what
// would run. The connection's credential reference and the time its secret
// was last set are part of it, so a changed credential
// never serves a result read with the old one.
func resultKey(pl *plan, credRotated string) string {
	cl := pl.cl
	k := struct {
		Tenant, Person, Profile, Scope    string
		Connection, Environment, Upstream string
		Credential, CredentialRotated     string
		BackendVersion, Executable        string
		Pack, Command                     string
		Args                              []string
		TimeoutSeconds, MaxOutputBytes    int
	}{
		Tenant: cl.tenant.ID, Person: cl.person.ID,
		Connection: pl.conn.ID, Environment: pl.conn.EnvironmentID, Upstream: pl.conn.UpstreamURL,
		Credential: pl.conn.CredentialRefID, CredentialRotated: credRotated,
		Executable: pl.exe, Pack: pl.ps.pack.ID, Command: pl.parsed.Command, Args: pl.argv,
		TimeoutSeconds: pl.limits.TimeoutSeconds, MaxOutputBytes: pl.limits.MaxOutputBytes,
	}
	if cl.profile != nil {
		k.Profile = cl.profile.ID
	}
	if len(cl.chain) > 0 {
		k.Scope = cl.chain[0].ID
	}
	if cl.version != nil {
		k.BackendVersion = cl.version.ID
	}
	data, _ := json.Marshal(k)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// runShared runs a cacheable command: counted like any run, then served
// from the cache, or joined to an identical run in flight, or run.
func (c *Core) runShared(ctx context.Context, pl *plan, rec *execlog.Record, resp *wire.ExecResponse) time.Duration {
	limits, cl := pl.limits, pl.cl
	at := c.now()
	release, why := c.limits.take(limits, cl.tenant.ID, cl.person.ID, at)
	if why != "" {
		outcome(rec, resp, execlog.Limited, execlog.SourceLimit, why, wire.ExitLimited, "limit reached: "+why+"; try again later")
		return 0
	}
	defer release()
	scoped := len(cl.chain) > 0
	if scoped && !c.useScopeCall(ctx, cl, rec, resp) {
		c.limits.giveBack(limits, cl.tenant.ID, cl.person.ID, at)
		return 0
	}

	start := time.Now()
	credRotated := ""
	if pl.conn.CredentialRefID != "" {
		cred, err := c.credentialRef(ctx, pl.conn)
		if err != nil {
			c.limits.giveBack(limits, cl.tenant.ID, cl.person.ID, at)
			if scoped {
				c.returnScopeCall(cl)
			}
			gatewayError(rec, resp, errText(err))
			return 0
		}
		if cred != nil {
			credRotated = timeText(cred.RotatedAt)
			if cred.Provider == storage.ProviderEnvFile {
				// An env file is changed by its owner, not through the
				// API: its size and time join the key, as they join an
				// MCP server's fingerprint, so a changed file never serves
				// an old result (docker mode: a CLI pack without
				// credential variables reads one there).
				credRotated += " " + credential.EnvFileStamp(cred.Locator, c.envFileDirs())
			}
		}
	}
	hit, f, leader := c.share.join(resultKey(pl, credRotated), c.now())
	if hit != nil {
		resp.Stdout, resp.Stderr = hit.stdout, hit.stderr
		rec.ResultBytes = int64(len(hit.stdout) + len(hit.stderr))
		rec.Status, rec.CacheHit = execlog.StatusOK, true
		resp.ExitCode = 0
		return 0
	}
	if leader {
		go c.lead(f, pl)
	}
	out, ok := c.share.wait(ctx, f)
	rec.CacheHit = !leader
	if !ok {
		// This caller went away. The run goes on for the others, if any.
		rec.Status, rec.Truncated = execlog.StatusCanceled, true
		rec.Error = "the client went away"
		resp.ExitCode = wire.ExitGatewayError
		return time.Since(start)
	}
	if out.res == nil {
		// The backend never started: nothing ran, so nothing is spent.
		c.limits.giveBack(limits, cl.tenant.ID, cl.person.ID, at)
		if scoped {
			c.returnScopeCall(cl)
		}
		rec.CacheHit = false
		if out.limited {
			outcome(rec, resp, execlog.Limited, execlog.SourceLimit, out.err, wire.ExitLimited, out.msg)
			return 0
		}
		rec.Error = out.err
		resp.ExitCode = wire.ExitGatewayError
		resp.Messages = append(resp.Messages, out.msg)
		return 0
	}
	res := *out.res
	res.Stdout = append([]byte(nil), out.res.Stdout...)
	res.Stderr = append([]byte(nil), out.res.Stderr...)
	c.applyResult(&res, limits, pl.ps, rec, resp)
	if leader {
		return res.Duration
	}
	return time.Since(start)
}

// lead runs the backend for a flight, under the pack's concurrency limit and
// in a working folder of its own, with a context that ends only when every
// request waiting on it has gone, then publishes the result.
func (c *Core) lead(f *flight, pl *plan) {
	ps := pl.ps
	out := &flightResult{}
	defer func() {
		c.share.finish(f, out, time.Duration(pl.cmd.CacheSeconds)*time.Second, c.now())
	}()
	if !c.takeSlot(f.ctx, ps) {
		out.limited = true
		out.err = fmt.Sprintf("concurrency limit of %d reached", ps.pack.Limits.Concurrency)
		out.msg = fmt.Sprintf("limit reached: %d %s commands are already running; try again shortly", ps.pack.Limits.Concurrency, ps.pack.Command)
		return
	}
	defer func() { <-ps.slots }()
	dir, err := os.MkdirTemp(c.workDir, "run-")
	if err != nil {
		out.err, out.msg = err.Error(), "could not create a working folder: "+err.Error()
		return
	}
	defer func() {
		if err := state.RemoveTree(dir, c.workDir); err != nil {
			c.logger.Printf("removing %s: %v", dir, err)
		}
	}()
	runEnv, err := c.runEnv(f.ctx, ps, pl.conn, dir, pl.exe)
	if err != nil {
		out.err, out.msg = errText(err), errText(err)
		return
	}
	res, err := runner.Run(f.ctx, runner.Spec{
		Path:      pl.exe,
		Args:      pl.argv,
		Env:       runEnv,
		Dir:       dir,
		Timeout:   time.Duration(pl.limits.TimeoutSeconds) * time.Second,
		MaxOutput: pl.limits.MaxOutputBytes,
	})
	if err != nil {
		out.err, out.msg = err.Error(), fmt.Sprintf("could not start %s: %v", ps.pack.Command, err)
		return
	}
	out.res = res
}
