// Package export ships the execution log and the audit trail off the machine
// as OpenTelemetry log records, to the OTLP/HTTP endpoint config.yaml names
// (export.otlp; decisions D103 to D110).
//
// The shipper is one goroutine in the core, started only when export is
// configured. It reads committed rows after a stored cursor (one per tenant
// for its executions, read through that tenant's handle; one for the audit
// chain, read through the platform handle), builds a batch of SDK log
// records and hands it to the OTLP exporter's Export itself: no batch
// processor and no queue, so a record exists in memory only while its batch
// is sent. A cursor moves only once the endpoint accepted the batch, so
// nothing is lost while the endpoint is down or the core is stopped (D107):
// delivery is at least once, and receivers dedupe on tg.execution.id and
// tg.audit.id.
//
//   - First enable (no audit cursor yet): every cursor starts at the newest
//     row; no history is sent (D108). A tenant made later starts at 0.
//   - A batch the endpoint refuses permanently (HTTP 4xx but 408 and 429,
//     or a 2xx that reports records it rejected) is skipped: its cursor
//     moves past it and one more skipped batch is counted with the error,
//     with a line in core.log (D108). The first skip after a success also
//     writes an export.batch_skipped audit event, in the same transaction;
//     later skips of the same episode do not, so an endpoint that refuses
//     the audit stream for good cannot make one event per round.
//   - A batch whose body (compressed) is above the size cap is never sent:
//     it is halved until a part fits; a single record that cannot fit is
//     skipped as a permanent refusal.
//   - Anything else (no answer, a timeout, 408, 429, 5xx, a redirect) keeps
//     the cursor and backs off that stream alone: from the interval,
//     doubling, at most MaxBackoff, each wait taken at random between half
//     and all of it. Rounds leave a waiting stream out and ship the others,
//     so the shipper never spins and one stream never stops another.
//   - On stop, a batch in flight gets Grace to finish; then its request is
//     cancelled. The cursor has not moved, so it is sent again later.
package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"

	"github.com/go-logr/logr"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// ServiceName is the service.name resource attribute.
const ServiceName = "tool-gateway"

// ScopeName is the instrumentation scope of every record.
const ScopeName = "tool-gateway/export"

// Defaults.
const (
	// MaxBackoff caps the wait after repeated failures.
	MaxBackoff = 5 * time.Minute
	// DefaultGrace is how long Stop lets a batch in flight finish.
	DefaultGrace = 5 * time.Second
)

// ActionSkipped is the audit action written when a stream's batches start
// being refused for good (the first skip after a success).
const ActionSkipped = "export.batch_skipped"

// ResourceVariables are the environment variables the SDK would merge into
// the records' resource; New removes them from the core's environment.
var ResourceVariables = []string{"OTEL_RESOURCE_ATTRIBUTES", "OTEL_SERVICE_NAME"}

// Options configure a shipper.
type Options struct {
	DB storage.Store
	// Config is export.otlp, resolved by config.Load.
	Config *config.OTLPConfig
	// EnvFileDirs are credentials.env_file_dirs (header references).
	EnvFileDirs []string
	// StateDir holds the HMAC key (secrets/export/HMAC_KEY).
	StateDir string
	// Mode is the core's mode (local or docker): the tg.mode resource
	// attribute. Version is the service.version attribute.
	Mode, Version string
	// Logger is core.log.
	Logger *log.Logger
	// Now is the clock; nil means time.Now. Jitter returns a number in
	// [0, 1) for the back-off; nil uses math/rand. Tests set both.
	Now    func() time.Time
	Jitter func() float64
	// Grace is how long Stop lets a batch in flight finish; 0 means
	// DefaultGrace. GraceTimer starts that wait; nil means time.After.
	// Tests set it to decide when the grace period ends.
	Grace      time.Duration
	GraceTimer func(time.Duration) <-chan time.Time
	// MaxRequestBytes caps one request's body as sent (compressed); 0
	// means DefaultMaxRequestBytes. A batch above it is split (tests set
	// a small one).
	MaxRequestBytes int
}

// DefaultMaxRequestBytes is the largest request body sent, compressed.
const DefaultMaxRequestBytes = 4 << 20

// Shipper ships the two streams. Tick does one round; Start calls it on a
// ticker (StartTick on a channel the caller gives) until Stop.
type Shipper struct {
	db       storage.Store
	cfg      *config.OTLPConfig
	envDirs  []string
	key      []byte
	now      func() time.Time
	jitter   func() float64
	grace    time.Duration
	graceAt  func(time.Duration) <-chan time.Time
	maxBytes int
	errs     *errorLog
	logger   *log.Logger
	provider *sdklog.LoggerProvider
	otel     otellog.Logger
	collect  *collector
	resource *resource.Resource

	// tickMu serialises rounds; the fields below it belong to the round.
	// streams holds each stream's own failures and back-off, by stream
	// key ("audit", "execution/<tenant id>"), so one stream's failure
	// never holds up another.
	tickMu  sync.Mutex
	exp     *otlploghttp.Exporter
	expHdrs map[string]string
	streams map[string]*streamState

	stopOnce sync.Once
	stopping chan struct{}
	hardCtx  context.Context
	hardStop context.CancelFunc
	done     chan struct{}
	started  bool
}

// envMu serialises the one change the shipper makes to the process
// environment (see New).
var envMu sync.Mutex

// New prepares a shipper: it loads or makes the HMAC key and builds the
// resource and the record provider. It sends nothing and starts no
// goroutine.
func New(opts Options) (*Shipper, error) {
	if opts.DB == nil || opts.Config == nil || opts.Config.URL == nil || opts.StateDir == "" {
		return nil, errors.New("export: database, export.otlp and the state folder are required")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	jitter := opts.Jitter
	if jitter == nil {
		jitter = rand.Float64
	}
	grace := opts.Grace
	if grace <= 0 {
		grace = DefaultGrace
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(discard{}, "", 0)
	}
	key, err := loadKey(opts.StateDir)
	if err != nil {
		return nil, err
	}
	graceAt := opts.GraceTimer
	if graceAt == nil {
		graceAt = time.After
	}
	maxBytes := opts.MaxRequestBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxRequestBytes
	}
	s := &Shipper{db: opts.DB, cfg: opts.Config, envDirs: opts.EnvFileDirs, key: key, now: now, jitter: jitter,
		grace: grace, graceAt: graceAt, maxBytes: maxBytes, logger: logger, collect: &collector{}, streams: map[string]*streamState{},
		stopping: make(chan struct{}), done: make(chan struct{})}
	s.errs = newErrorLog(logger, now)
	s.errs.setSecrets(fmt.Sprintf("%x", key))
	s.hardCtx, s.hardStop = context.WithCancel(context.Background())

	// The SDK's own errors and messages go to core.log, redacted and
	// rate-limited, never to standard error as they are.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(s.errs.handle))
	otel.SetLogger(logr.New(sink{l: s.errs}))

	// The resource is built here, schemaless, from config and the build
	// alone. The SDK merges OTEL_RESOURCE_ATTRIBUTES and OTEL_SERVICE_NAME
	// into any resource a provider is given (sdk/log WithResource), with no
	// option to stop it, so the core removes those two variables from its
	// own environment first (no backend gets them: runner.BaseEnv), and the
	// shipper refuses to start if the records' resource is not exactly
	// this one.
	attrs := []attribute.KeyValue{
		attribute.String("service.name", ServiceName),
		attribute.String("service.version", opts.Version),
		attribute.String("tg.mode", opts.Mode),
	}
	if opts.Config.DeploymentEnvironment != "" {
		attrs = append(attrs, attribute.String("deployment.environment.name", opts.Config.DeploymentEnvironment))
	}
	s.resource = resource.NewSchemaless(attrs...)
	envMu.Lock()
	for _, name := range ResourceVariables {
		if _, set := os.LookupEnv(name); set {
			// The name only, never the value.
			logger.Printf("export: %s was set in the core's environment and is ignored: the records' resource comes from config.yaml alone (removed from the core's own environment, D105)", name)
		}
		_ = os.Unsetenv(name)
	}
	s.provider = sdklog.NewLoggerProvider(
		sdklog.WithResource(s.resource),
		sdklog.WithProcessor(s.collect),
		// Explicit, so OTEL_LOGRECORD_ATTRIBUTE_* change nothing: an
		// execution record has about forty attributes, and no value is
		// cut.
		sdklog.WithAttributeCountLimit(128),
		sdklog.WithAttributeValueLengthLimit(-1),
	)
	envMu.Unlock()
	s.otel = s.provider.Logger(ScopeName, otellog.WithInstrumentationVersion(opts.Version))
	// The check: one record built and its resource compared.
	var probe otellog.Record
	s.otel.Emit(context.Background(), probe)
	got := s.collect.take()
	if len(got) != 1 || got[0].Resource().Equivalent() != s.resource.Equivalent() {
		return nil, errors.New("export: the records' resource is not the one config.yaml gives (an OTEL_RESOURCE_ATTRIBUTES or OTEL_SERVICE_NAME variable was set again while the core started); export is not started")
	}
	return s, nil
}

// Key is the installation's HMAC key (tests).
func (s *Shipper) Key() []byte { return append([]byte(nil), s.key...) }

// Resource is the resource every record carries.
func (s *Shipper) Resource() *resource.Resource { return s.resource }

// Start runs the shipper on a ticker of the configured interval until Stop.
// The first round runs at once.
func (s *Shipper) Start() {
	t := time.NewTicker(s.cfg.Every)
	first := make(chan time.Time, 1)
	first <- time.Now()
	s.started = true
	go func() {
		defer t.Stop()
		s.run(first, t.C)
	}()
}

// StartTick runs a round on each value from tick, and none at start, until
// Stop: tests drive the shipper with their own channel (or one that never
// fires, and call Tick themselves).
func (s *Shipper) StartTick(tick <-chan time.Time) {
	s.started = true
	go s.run(nil, tick)
}

func (s *Shipper) run(first, tick <-chan time.Time) {
	defer close(s.done)
	for {
		select {
		case <-s.stopping:
			return
		case <-first:
			first = nil
		case <-tick:
		}
		_ = s.Tick(s.hardCtx)
	}
}

// Stop stops the shipper: a batch in flight gets the grace period to finish,
// then its request is cancelled. It returns once the goroutine is gone, and
// is safe to call more than once and on a shipper never started.
func (s *Shipper) Stop() {
	s.stopOnce.Do(func() { close(s.stopping) })
	if s.started {
		select {
		case <-s.done:
		case <-s.graceAt(s.grace):
			s.hardStop()
			<-s.done
		}
	}
	s.hardStop()
	// No round runs any more (a caller's own Tick is serialised here).
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	if s.exp != nil {
		_ = s.exp.Shutdown(context.Background())
	}
	_ = s.provider.Shutdown(context.Background())
}

func (s *Shipper) stopRequested() bool {
	select {
	case <-s.stopping:
		return true
	default:
		return false
	}
}

// ErrBackingOff is what Tick returns when a stream was left out of the
// round because it waits after a failure, and nothing failed.
var ErrBackingOff = errors.New("export: backing off after a failure")

// streamState is one stream's run of failures and when it may be tried
// again.
type streamState struct {
	failures int
	nextTry  time.Time
}

// keyCursors is the state of the round's own reads (the cursors, the
// tenants), which every stream needs.
const keyCursors = "cursors"

// due reports whether a stream may be tried now.
func (s *Shipper) due(key string) bool {
	st := s.streams[key]
	return st == nil || !s.now().Before(st.nextTry)
}

// failed counts a failure of a stream and starts its back-off.
func (s *Shipper) failed(key string) {
	st := s.streams[key]
	if st == nil {
		st = &streamState{}
		s.streams[key] = st
	}
	st.failures++
	st.nextTry = s.now().Add(s.backoff(st.failures))
}

// Tick is one round: it makes any missing cursor, then ships batches from
// every stream that is not backing off until none is left. A stream that
// fails backs off on its own; the others go on. It returns the failures,
// ErrBackingOff when a stream was left out and nothing failed, or nil.
func (s *Shipper) Tick(ctx context.Context) error {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	if !s.due(keyCursors) {
		return ErrBackingOff
	}
	return s.round(ctx)
}

// backoff is the wait after n failures in a row: the interval doubled n-1
// times, at most MaxBackoff, then a random part of it from half to all.
func (s *Shipper) backoff(n int) time.Duration {
	d := s.cfg.Every
	for i := 1; i < n && d < MaxBackoff; i++ {
		d *= 2
	}
	if d > MaxBackoff {
		d = MaxBackoff
	}
	return d/2 + time.Duration(s.jitter()*float64(d/2))
}

// NextTry is the earliest time a stream backing off will be tried again
// (zero when none is backing off).
func (s *Shipper) NextTry() time.Time {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	var next time.Time
	for _, st := range s.streams {
		if next.IsZero() || st.nextTry.Before(next) {
			next = st.nextTry
		}
	}
	return next
}

// NextTryOf is when one stream ("audit", or "execution/<tenant id>") will
// be tried again (zero when it is not backing off).
func (s *Shipper) NextTryOf(key string) time.Time {
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	if st := s.streams[key]; st != nil {
		return st.nextTry
	}
	return time.Time{}
}

func (s *Shipper) round(ctx context.Context) error {
	if err := s.ensureCursors(ctx); err != nil {
		s.errs.Printf("cursors", "starting the export cursors: %v", err)
		s.failed(keyCursors)
		return err
	}
	tenants, err := s.tenants(ctx)
	if err != nil {
		s.failed(keyCursors)
		return err
	}
	delete(s.streams, keyCursors)
	type stream struct {
		key  string
		ship func() (bool, error)
	}
	streams := []stream{{storage.ExportAudit, func() (bool, error) { return s.shipAudit(ctx) }}}
	for _, t := range tenants {
		streams = append(streams, stream{storage.ExportExecutions + "/" + t, func() (bool, error) { return s.shipTenant(ctx, t) }})
	}
	var errs []error
	waiting := false
	for len(streams) > 0 {
		var again []stream
		for _, st := range streams {
			if s.stopRequested() {
				return errors.Join(errs...)
			}
			if !s.due(st.key) {
				waiting = true
				continue
			}
			more, err := st.ship()
			if err != nil {
				// This stream backs off; the others go on.
				s.failed(st.key)
				errs = append(errs, err)
				continue
			}
			delete(s.streams, st.key)
			if more {
				again = append(again, st)
			}
		}
		streams = again
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if waiting {
		return ErrBackingOff
	}
	return nil
}

// tenants lists every tenant id.
func (s *Shipper) tenants(ctx context.Context) ([]string, error) {
	var out []string
	err := s.db.Read(ctx, func(tx storage.Tx) error {
		after := ""
		for {
			ts, err := tx.Platform().ListTenants(storage.Page{After: after, Limit: 500})
			if err != nil {
				return err
			}
			if len(ts) > 500 {
				ts = ts[:500]
			}
			for _, t := range ts {
				out = append(out, t.ID)
				after = t.ID
			}
			if len(ts) < 500 {
				return nil
			}
		}
	})
	return out, err
}

// ensureCursors makes the cursors that are missing, in one write
// transaction. With no audit cursor, export is enabled for the first time:
// every cursor starts at its stream's newest row (D108). Otherwise a tenant
// without one (made since) starts at 0, so none of its rows is missed.
func (s *Shipper) ensureCursors(ctx context.Context) error {
	tenants, err := s.tenants(ctx)
	if err != nil {
		return err
	}
	missing := false
	err = s.db.Read(ctx, func(tx storage.Tx) error {
		if _, err := tx.Platform().GetExportCursor(); errors.Is(err, storage.ErrNotFound) {
			missing = true
			return nil
		} else if err != nil {
			return err
		}
		for _, id := range tenants {
			if _, err := tx.Tenant(id).GetExportCursor(); errors.Is(err, storage.ErrNotFound) {
				missing = true
				return nil
			} else if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || !missing {
		return err
	}
	at := s.now().UTC()
	first := false
	err = s.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		_, err := p.GetExportCursor()
		switch {
		case errors.Is(err, storage.ErrNotFound):
			first = true
			var pos int64
			hash := ""
			newest, err := p.ListAudit(storage.AuditFilter{Limit: 1})
			if err != nil {
				return err
			}
			if len(newest) > 0 {
				pos, hash = newest[0].Seq, newest[0].Hash
			}
			if err := p.CreateExportCursor(pos, hash, at); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		for _, id := range tenants {
			ts := tx.Tenant(id)
			if _, err := ts.GetExportCursor(); err == nil {
				continue
			} else if !errors.Is(err, storage.ErrNotFound) {
				return err
			}
			var pos int64
			if first {
				if pos, err = ts.MaxExecutionSeq(); err != nil {
					return err
				}
			}
			if err := ts.CreateExportCursor(pos, "", at); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && first {
		s.logger.Printf("export: enabled for the first time; shipping starts at the newest execution and audit event (no history, D108)")
	}
	return err
}

// shipAudit ships one batch of the audit chain. It reports whether a full
// batch went, so more may be waiting.
func (s *Shipper) shipAudit(ctx context.Context) (bool, error) {
	var cur *storage.ExportCursor
	var rows []*storage.AuditEvent
	err := s.db.Read(ctx, func(tx storage.Tx) error {
		var err error
		if cur, err = tx.Platform().GetExportCursor(); err != nil {
			return err
		}
		rows, err = tx.Platform().AuditAfter(cur.Position, s.cfg.Batch)
		return err
	})
	if err != nil || len(rows) == 0 {
		return false, err
	}
	if cur.LastHash != "" && rows[0].PrevHash != cur.LastHash {
		s.errs.Printf("audit-chain", "the audit event after the last one shipped (seq %d) does not continue from its hash: the local chain changed after it was shipped (threat model C4); shipping goes on", cur.Position)
	}
	marks := make([]mark, 0, len(rows))
	for _, e := range rows {
		s.otel.Emit(ctx, auditRecord(e))
		marks = append(marks, mark{e.Seq, e.Hash})
	}
	return s.deliver(ctx, s.collect.take(), marks, len(rows) == s.cfg.Batch, cur, "the audit chain",
		func(tx storage.Tx) storage.ExportCursorStore { return tx.Platform() },
		func(tx storage.Tx, e *storage.AuditEvent) error { return tx.Platform().AppendAudit(e) }, storage.ExportAudit)
}

// mark is where a record's row is: its seq, and for an audit event its hash.
type mark struct {
	seq  int64
	hash string
}

// shipTenant ships one batch of one tenant's executions, read through that
// tenant's own handle.
func (s *Shipper) shipTenant(ctx context.Context, tenantID string) (bool, error) {
	var cur *storage.ExportCursor
	var rows []*storage.Execution
	kinds := map[string]string{}
	err := s.db.Read(ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(tenantID)
		var err error
		if cur, err = ts.GetExportCursor(); err != nil {
			return err
		}
		if rows, err = ts.ExecutionsAfter(cur.Position, s.cfg.Batch); err != nil {
			return err
		}
		for _, e := range rows {
			if e.SessionID == "" {
				continue
			}
			if _, ok := kinds[e.SessionID]; ok {
				continue
			}
			sess, err := ts.GetSession(e.SessionID)
			if errors.Is(err, storage.ErrNotFound) {
				kinds[e.SessionID] = ""
				continue
			}
			if err != nil {
				return err
			}
			kinds[e.SessionID] = sess.ClientKind
		}
		return nil
	})
	if errors.Is(err, storage.ErrNotFound) {
		// A tenant made after this round's cursors: the next round makes
		// its cursor.
		return false, nil
	}
	if err != nil || len(rows) == 0 {
		return false, err
	}
	marks := make([]mark, 0, len(rows))
	for _, e := range rows {
		if e.TenantID != tenantID {
			_ = s.collect.take()
			return false, fmt.Errorf("export: tenant %s's handle returned a row of tenant %s", tenantID, e.TenantID)
		}
		s.otel.Emit(ctx, executionRecord(s.key, e, kinds[e.SessionID]))
		marks = append(marks, mark{e.Seq, ""})
	}
	return s.deliver(ctx, s.collect.take(), marks, len(rows) == s.cfg.Batch, cur, "the executions of tenant "+tenantID,
		func(tx storage.Tx) storage.ExportCursorStore { return tx.Tenant(tenantID) },
		func(tx storage.Tx, e *storage.AuditEvent) error { return tx.Tenant(tenantID).AppendAudit(e) },
		storage.ExportExecutions+"/"+tenantID)
}

// deliver sends a stream's records. A request whose body is above the size
// cap is never sent: the batch is halved until it fits, and the part that
// fits is sent; a single record that cannot fit is skipped as a permanent
// refusal (D108). It reports whether more may be waiting (a full batch, or
// a part held back by a split).
func (s *Shipper) deliver(ctx context.Context, recs []sdklog.Record, marks []mark, full bool, cur *storage.ExportCursor, what string,
	cursor func(storage.Tx) storage.ExportCursorStore, audit func(storage.Tx, *storage.AuditEvent) error, objectID string) (bool, error) {
	n := len(recs)
	var code int
	var err error
	for {
		code, err = s.send(ctx, recs[:n])
		if !errors.Is(err, errTooLarge) || n == 1 {
			break
		}
		n /= 2
	}
	last := marks[n-1]
	return full || n < len(recs), s.settle(n, code, err, cur, last.seq, last.hash, what, cursor, audit, objectID)
}

// Outcomes of one export.
const (
	outcomeAccepted = iota
	outcomeRefused  // permanent: skip the batch (D108)
	outcomeFailed   // passing: keep the cursor and back off
)

// classify sorts an export's result by the HTTP status the transport saw.
func classify(code int, err error) int {
	switch {
	case err == nil:
		return outcomeAccepted
	case errors.Is(err, errTooLarge):
		// One record above the size cap: it can never be sent.
		return outcomeRefused
	case code >= 200 && code < 300:
		// The endpoint took the request but reported records it rejected
		// (a partial success): sending them again would be refused again.
		return outcomeRefused
	case code >= 400 && code < 500 && code != 408 && code != 429:
		return outcomeRefused
	default:
		return outcomeFailed
	}
}

// settle moves, skips or keeps the cursor after count records were sent
// (or refused before sending) with this result. Every error text goes
// through the one sanitiser (errorLog.Redact) before it reaches the
// cursor, core.log or an audit event.
func (s *Shipper) settle(count, code int, err error, cur *storage.ExportCursor, to int64, lastHash, what string,
	cursor func(storage.Tx) storage.ExportCursorStore, audit func(storage.Tx, *storage.AuditEvent) error, objectID string) error {
	at := s.now().UTC()
	wctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch classify(code, err) {
	case outcomeAccepted:
		werr := s.db.Write(wctx, func(tx storage.Tx) error {
			return cursor(tx).AdvanceExportCursor(storage.ExportAdvance{From: cur.Position, To: to, LastHash: lastHash, At: at})
		})
		if errors.Is(werr, storage.ErrNotFound) {
			s.errs.Printf("moved:"+objectID, "the cursor of %s moved while a batch was sent (another core?); it is read again", what)
			return nil
		}
		return werr
	case outcomeRefused:
		msg := s.errs.Redact(describe(code, err))
		// Only the first skip after a success writes the audit event (a
		// change of state): an endpoint that refuses every batch, the skip
		// events' own included, writes one per episode, not one per round.
		// Every skip is counted and logged.
		first := false
		werr := s.db.Write(wctx, func(tx storage.Tx) error {
			c := cursor(tx)
			now, err := c.GetExportCursor()
			if err != nil {
				return err
			}
			first = !now.Refusing
			if err := c.AdvanceExportCursor(storage.ExportAdvance{From: cur.Position, To: to, LastHash: lastHash, At: at,
				Skipped: true, Error: msg}); err != nil {
				return err
			}
			if !first {
				return nil
			}
			return audit(tx, &storage.AuditEvent{ID: ids.New(), Action: ActionSkipped, ObjectKind: "export_cursor", ObjectID: objectID,
				Reason: fmt.Sprintf("the export endpoint refused %d record(s) of %s, seq %d to %d, for good; they were skipped and are only in the local database; later refusals until a batch is accepted are counted on the cursor, not written here (D108)",
					count, what, cur.Position+1, to),
				After: skippedImage(cur.Position+1, to, code, msg), At: at})
		})
		if werr != nil {
			if errors.Is(werr, storage.ErrNotFound) {
				return nil
			}
			return werr
		}
		// One line per stream a minute at most; the exact count is the
		// cursor's skipped_batches.
		if first {
			s.errs.Printf("skip:"+objectID, "skipped seq %d to %d of %s: the endpoint refused them for good (%s); an %s audit event records it", cur.Position+1, to, what, msg, ActionSkipped)
		} else {
			s.errs.Printf("skip:"+objectID, "skipped seq %d to %d of %s: the endpoint refused them for good (%s); still refusing since the last %s event, counted in skipped_batches", cur.Position+1, to, what, msg, ActionSkipped)
		}
		return nil
	default:
		msg := s.errs.Redact(describe(code, err))
		s.errs.Printf("failed:"+objectID+fmt.Sprint(code), "sending %s failed (%s); kept, sent again after a pause", what, msg)
		_ = s.db.Write(wctx, func(tx storage.Tx) error { return cursor(tx).NoteExportError(msg, at) })
		return fmt.Errorf("export: %s: %s", what, msg)
	}
}

// skippedImage is the after image of export.batch_skipped, always valid
// JSON (msg is already sanitised; encoding/json escapes the rest).
func skippedImage(from, to int64, code int, msg string) json.RawMessage {
	data, err := json.Marshal(struct {
		FromSeq    int64  `json:"from_seq"`
		ToSeq      int64  `json:"to_seq"`
		HTTPStatus int    `json:"http_status"`
		Error      string `json:"error"`
	}{from, to, code, msg})
	if err != nil {
		return nil
	}
	return data
}

// describe is one line for an export's failure.
func describe(code int, err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, errTooLarge):
		return "a single record is larger than the request size cap, so it can never be sent"
	case code != 0:
		return fmt.Sprintf("HTTP %d: %v", code, err)
	}
	return err.Error()
}

// send exports one batch and returns the HTTP status of the answer (0 when
// there was none) and the exporter's error. The header values are read
// again first, so a rotated env file is picked up; the exporter is rebuilt
// when they changed.
func (s *Shipper) send(ctx context.Context, recs []sdklog.Record) (int, error) {
	hdrs, err := readHeaders(s.cfg, s.envDirs)
	if err != nil {
		return 0, err
	}
	if s.exp == nil || !sameHeaders(hdrs, s.expHdrs) {
		vals := []string{fmt.Sprintf("%x", s.key)}
		for _, v := range hdrs {
			vals = append(vals, v)
		}
		s.errs.setSecrets(vals...)
		exp, err := newExporter(s.cfg, hdrs, s.maxBytes)
		if err != nil {
			return 0, err
		}
		if s.exp != nil {
			_ = s.exp.Shutdown(context.Background())
		}
		s.exp, s.expHdrs = exp, hdrs
	}
	box := &statusBox{}
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, statusKey{}, box), s.cfg.Wait)
	defer cancel()
	err = s.exp.Export(ctx, recs)
	if box.tooLarge {
		// The transport refused the body before sending it.
		return 0, errTooLarge
	}
	return box.code, err
}

func sameHeaders(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
