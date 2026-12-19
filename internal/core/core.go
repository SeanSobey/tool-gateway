// Package core is the local gateway core that `tg serve` runs: an HTTP server
// on the loopback address that authenticates each request, works out the
// person, tenant and profile, finds the tenant's connection for the pack and
// environment, parses the command against the grammar for the version that
// connection pins, checks the read-only rule, the tenant's command setting,
// the policy and the whitelist, the scope of a scope token and the argument
// constraints and limits of the matching rules, takes a slot under the
// pack's concurrency limit, runs the backend and logs the result in the
// database. It also serves the admin API under /api/v1, and issues session
// tokens (auth.go).
//
// The order of the steps is in decide (exec.go) and docs/architecture.md
// section 10.1.
package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/credential"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/export"
	"github.com/SeanSobey/tool-gateway/internal/hostexec"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/runner"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/storage/sqlite"
	"github.com/SeanSobey/tool-gateway/internal/toolstore"
	"github.com/SeanSobey/tool-gateway/internal/version"
	"github.com/SeanSobey/tool-gateway/internal/webui"
)

// Options configure a core.
type Options struct {
	// StateDir is the state folder. The database and the backends' working
	// folders live in it, and an old policy.yaml to import once.
	StateDir string
	// Config is the loaded config.yaml.
	Config *config.Config
	// Logger receives the core's own messages. Nil discards them.
	Logger *log.Logger
	// DB overrides the database. Nil opens tg.db in the state folder, and
	// the core closes it on Close.
	DB storage.Store
	// LocalUser is the person the core runs as. Nil asks the operating
	// system.
	LocalUser *LocalUser
	// Identify returns the external id of the person making a request. Nil
	// means every request comes from LocalUser, which is what local mode
	// is. Tests set it to act as other people.
	Identify func(*http.Request) (string, error)
	// LegacyConnections are connections from an older config.yaml, to be
	// imported once into the local person's individual tenant.
	LegacyConnections []config.Connection
	// LegacyError is the error the strict config loader gave for that file;
	// it is returned if the connections were already imported.
	LegacyError error
	// UI overrides the admin UI's files (tests). Nil serves the embedded
	// ones; UIBuilt says whether UI is a built UI.
	UI      fs.FS
	UIBuilt bool
	// CredentialStore overrides the operating system's credential store
	// (the Windows Credential Manager) that os_store credential references
	// read and write. Tests set a credential.Memory, so no test ever
	// writes to the real store.
	CredentialStore credential.Store
	// ToolsHTTPClient downloads the tool store's archives. Nil uses
	// the system's certificate pool and HTTPS_PROXY; tests pass the client
	// of an httptest TLS server, so no test reaches a real network.
	ToolsHTTPClient *http.Client
	// ExportTick, when set (tests), drives the OpenTelemetry export's
	// rounds in place of its ticker, with no round at start, so a test
	// decides when each round runs (D107).
	ExportTick <-chan time.Time
	// ProbeTimeout, when set (tests), bounds each version probe of a pack
	// that sets no executable.version.probe_seconds in place of the default
	// (defaultProbeTimeout), so a test of a probe that hangs does not wait
	// for the real limit. A pack's own limit wins over it.
	ProbeTimeout time.Duration
	// PathSource, when set (tests), is what the core reads when it reads
	// PATH again after a program was not found (pathAgain); nil reads the
	// system's (systemPath: on Windows the registry's machine and user
	// values, elsewhere the core's own environment), so no test reads or
	// writes the real registry's PATH.
	PathSource func() (string, string, error)
	// ProbeHook, when set (tests), is called with the pack and the limit of
	// each version probe, under the pack's probe lock, before the program
	// starts and before its limit starts counting. A test that holds a probe
	// blocks in it (until ctx, which ends when the core closes), so what it
	// checks is the order of events, never whether the hold fits in the
	// probe's limit.
	ProbeHook func(ctx context.Context, packID string, limit time.Duration)
}

// defaultProbeTimeout bounds the version probe of a pack that sets no
// executable.version.probe_seconds.
const defaultProbeTimeout = pack.DefaultProbeSeconds * time.Second

// startProbeWorkers is how many start probes run at once in the background
// (startProbes). A request that needs a version whose start probe is still
// queued runs it itself (probeStart), so it never waits for the queue.
const startProbeWorkers = 4

// packState is one pack as the core uses it.
type packState struct {
	pack  *pack.Pack
	slots chan struct{}
	// pending says the pack's start probe (a pack a connection uses, or
	// one with several grammars) has not finished: New only finds the
	// program, and the version is read in the background (startProbes). A
	// request that needs the version runs or waits for that probe
	// (probeStart, probeLate, probeNow) instead of using the unread view.
	pending atomic.Bool
	// pv is what resolving the host program and the version probe found:
	// the program, the version, the grammar it picks and the host version's
	// row. A late probe, or reading PATH again (pathAgain), replaces
	// it while requests read it, so it is one immutable value swapped
	// whole; read it with view(), once per decision.
	pv atomic.Pointer[probeView]
	// storeErr makes every tool store version of the pack unusable:
	// a program environment.path names that was not found, or an MCP
	// pack's credential variable that replaces one the system needs.
	storeErr error
	// probeMu lets one late probe (probeLate) or PATH read (pathAgain) run
	// at a time; retried says a command already read a failed probe's
	// version again once (probeLate).
	probeMu sync.Mutex
	retried atomic.Bool
	// pathReadAt is when pathAgain last read PATH for the pack (under
	// probeMu).
	pathReadAt time.Time

	// Set by the mirror at start: database ids.
	grammarIDs map[string]string // grammar file (as in pack.yaml) to row id
}

// probeView is what resolving a pack's host program and its version probe
// found. It is never changed once stored: a writer stores a new one
// (packState.update).
type probeView struct {
	// exe is the host program (found on PATH, or where config.yaml says an
	// MCP server is installed), and exeErr why the pack has none.
	exe    string
	exeErr error
	// hostAbsent marks an exeErr that only says the core has no copy of
	// its own (a CLI not on PATH, an MCP server config.yaml does not name):
	// the start log then says whether the tool store serves the pack.
	hostAbsent bool
	// pathMiss marks an exeErr of a CLI pack that is a program not found
	// on PATH (the CLI, or one environment.path names), which reading PATH
	// again may fix (pathAgain).
	pathMiss bool
	// exeArgs come before the backend's arguments: the CLI's entry script,
	// when the pack starts one (D55).
	exeArgs []string
	// pathDirs is the backend's PATH: the folders holding the programs the
	// pack's environment.path names.
	pathDirs []string

	version     string
	grammar     *pack.Grammar
	grammarFile string
	verified    bool
	// hostVersionID is the backend_version row of the host CLI (the mirror).
	hostVersionID string
	// unprobed says the CLI was found on PATH but its version was not read
	// at start, because no connection used the pack and it has one grammar,
	// or was found again after a PATH read (pathAgain).
	unprobed bool
	// probeErr says the version probe ran and failed (it timed out, or its
	// output held no version): version is admin.UnknownVersion, a version
	// no connection is ever pinned to (probeLate reads it again).
	probeErr string
}

// view is the pack's current probe view; never nil.
func (ps *packState) view() *probeView {
	if v := ps.pv.Load(); v != nil {
		return v
	}
	return &probeView{}
}

// update stores a copy of the view with f applied. Writers are the start-up
// (one goroutine per pack, before the start probes begin) and the probes
// (under probeMu), so updates never race each other.
func (ps *packState) update(f func(*probeView)) {
	nv := *ps.view()
	f(&nv)
	ps.pv.Store(&nv)
}

// Core is a running local core.
type Core struct {
	// approvalSweptAt is when the serve loop last swept expired approvals
	// (unix nanoseconds; D153).
	approvalSweptAt atomic.Int64

	stateDir string
	workDir  string
	cfg      *config.Config
	logger   *log.Logger
	packs    map[string]*packState // by command word
	byID     map[string]*packState // by pack id
	eval     policy.Evaluator
	db       storage.Store
	ownDB    bool
	store    execlog.Store
	admin    *admin.API
	ui       *webui.Server
	signIn   signInCodes

	local    *storage.Person
	identify func(*http.Request) (string, error)

	// clock replaces time.Now in tests. tokenRefs caches where a token
	// hash points; limits holds the rate and concurrency counts of rule
	// limits, in memory.
	clock     atomic.Pointer[func() time.Time]
	tokenRefs sync.Map
	limits    *limiter
	// share holds the read cache and the runs in flight (cache.go).
	share *shareGroup
	// servers holds the MCP servers, one per connection (servers.go);
	// creds is the credential store os_store references use.
	servers *supervisor
	creds   credential.Store
	// docker is docker mode: volume is the volume_store provider's
	// store, clientDir the folder the client's token and certificate go
	// into, and publicPort the port the Host and Origin checks accept;
	// imports holds a lock per connection for its login import.
	imports sync.Map
	// configLocks holds a lock per connection for writing its isolated
	// config file.
	configLocks sync.Map
	docker      bool
	volume      credential.Store
	clientDir   string
	publicPort  int
	// writes is config.yaml's writes.enabled, checked at start (D146): the
	// packs whose write commands the write class lets through.
	writes map[string]bool
	// tools is the tool store and lock the lock file last read;
	// syncMu lets one sync run at a time, and guards lock after start.
	tools  *toolstore.Store
	lock   *toolstore.Lock
	syncMu sync.Mutex
	// shipper is the OpenTelemetry export (D103 to D110); nil when
	// config.yaml does not configure it. exportTick replaces its ticker
	// (tests).
	shipper    *export.Shipper
	exportTick <-chan time.Time
	// afterInstall, when set (tests), runs after each install a sync
	// attempts, before the sync looks at its caller's context.
	afterInstall func(*toolstore.Entry)
	// platformOverride, when set (tests), is the platform the sync route
	// takes this machine to be.
	platformOverride string
	// probeLimit bounds the version probe of a pack that sets no limit of
	// its own (probeLimitOf), in nanoseconds (a test may change it while
	// the core runs); pathSource reads PATH again
	// (Options.PathSource).
	probeLimit atomic.Int64
	pathSource func() (string, string, error)
	// probeHook is Options.ProbeHook (tests); nil otherwise.
	probeHook func(ctx context.Context, packID string, limit time.Duration)
	// The version probes. probeCtx ends every probe, a request's too, when
	// the core closes; probeRun is held for reading by each probe that runs
	// (trackProbe), and Close takes it for writing to wait for them. The
	// start probes run in the background (startProbes): probeWG counts
	// them, and probesDone is closed when every one has finished.
	// probeWaiters counts the requests waiting for a version (a test hook:
	// a test sees a request is parked before it releases a held probe).
	probeCtx     context.Context
	probeCancel  context.CancelFunc
	probeRun     sync.RWMutex
	probeWG      sync.WaitGroup
	probesDone   chan struct{}
	probeWaiters atomic.Int32

	// Compiled policy versions, by version id. Versions never change.
	cacheMu      sync.Mutex
	compiledSets map[string]*policy.Set

	noticeMu sync.Mutex
	notices  []string

	token    string
	port     int
	listener net.Listener

	inFlight   atomic.Int64
	lastActive atomic.Int64 // unix nanoseconds

	stopOnce   sync.Once
	stopCh     chan struct{}
	stopReason atomic.Value
}

// New loads the packs, resolves each backend, opens the database, creates
// the local person and tenant on first start, mirrors the packs into the
// database and imports any connections from an older config.yaml. It does
// not listen yet, and does not wait for the version probes: those start as
// it returns and run in the background (startProbes).
func New(opts Options) (*Core, error) {
	if opts.Config == nil || opts.StateDir == "" {
		return nil, errors.New("core: state folder and config are required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.New(discard{}, "", 0)
	}
	c := &Core{
		stateDir: opts.StateDir,
		workDir:  filepath.Join(opts.StateDir, state.WorkDir),
		cfg:      opts.Config,
		logger:   logger,
		packs:    map[string]*packState{},
		byID:     map[string]*packState{},
		stopCh:   make(chan struct{}),
		eval:     policy.Default{},
		limits:   newLimiter(),
		share:    newShareGroup(defaultCacheBytes, defaultCacheEntries),

		compiledSets: map[string]*policy.Set{},
		creds:        opts.CredentialStore,
		pathSource:   opts.PathSource,
		probeHook:    opts.ProbeHook,
		probesDone:   make(chan struct{}),
	}
	c.probeCtx, c.probeCancel = context.WithCancel(context.Background())
	c.probeLimit.Store(int64(defaultProbeTimeout))
	if opts.ProbeTimeout > 0 {
		c.probeLimit.Store(int64(opts.ProbeTimeout))
	}
	if c.pathSource == nil {
		c.pathSource = systemPath
		if processPathOnly.Load() {
			// A test binary said so (UseProcessPath): it never reads the
			// machine's PATH, where a backend installed there (the owner's
			// gcx, consul) would be found and its version probe run.
			c.pathSource = processPath
		}
	}
	if c.creds == nil && !opts.Config.IsDocker() {
		c.creds = credential.OSStore()
	}
	if c.creds == nil {
		// Docker mode: os_store is refused there, and a core in a
		// container never touches an operating system's credential store.
		c.creds = credential.NoStore(errors.New("os_store is not available in a core in a container (docker mode)"))
	}
	if opts.Config.IsDocker() {
		c.docker = true
		c.volume = &credential.Volume{Root: filepath.Join(opts.StateDir, credential.SecretsDir)}
		c.clientDir = ClientDir(opts.Config, opts.StateDir)
		// config.yaml checked it against its own folder; this is the state
		// folder the core runs in.
		if err := config.CheckClientDir(opts.StateDir, c.clientDir); err != nil {
			return nil, fmt.Errorf("docker.client_dir: %w", err)
		}
	}
	c.servers = newSupervisor(c)
	c.lastActive.Store(time.Now().UnixNano())

	packs, err := pack.LoadDir(opts.Config.PacksPath)
	if err != nil {
		return nil, fmt.Errorf("loading packs from %s:\n%w", opts.Config.PacksPath, err)
	}
	if len(packs) == 0 {
		return nil, fmt.Errorf("no packs found in %s", opts.Config.PacksPath)
	}
	byID := map[string]*pack.Pack{}
	for _, p := range packs {
		byID[p.ID] = p
	}
	for _, conn := range opts.LegacyConnections {
		if _, ok := byID[conn.Pack]; !ok {
			return nil, fmt.Errorf("config.yaml names a connection for pack %q, which is not loaded", conn.Pack)
		}
	}
	// The packs whose writes are on (D146): each a loaded pack with a write,
	// or the core does not start.
	if c.writes, err = checkWrites(opts.Config.Writes.Enabled, byID); err != nil {
		return nil, err
	}
	// The tool store and the lock file, which is refused whole, like
	// config.yaml, when any entry is wrong.
	tc := opts.Config.Tools
	c.tools = &toolstore.Store{Root: filepath.Join(opts.StateDir, state.ToolsDir), Client: opts.ToolsHTTPClient,
		Timeout: tc.Timeout, MaxDownload: tc.MaxDownloadBytes, MaxUnpacked: tc.MaxUnpackedBytes}
	if c.lock, err = toolstore.LoadLock(tc.LockPath, byID); err != nil {
		return nil, fmt.Errorf("the lock file is refused:\n%w", err)
	}
	if err := c.tools.CleanPartial(); err != nil {
		logger.Printf("tool store: removing what an interrupted sync left: %v", err)
	}

	// Start from a clean work folder. Anything in it is left from a core
	// that did not stop cleanly.
	if err := state.RemoveTree(c.workDir, c.stateDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Printf("could not clear %s: %v", c.workDir, err)
	}
	if err := os.MkdirAll(c.workDir, 0o700); err != nil {
		return nil, err
	}

	c.db = opts.DB
	if c.db == nil {
		db, err := sqlite.Open(filepath.Join(opts.StateDir, state.DBFile))
		if err != nil {
			return nil, fmt.Errorf("opening the database: %w", err)
		}
		c.db, c.ownDB = db, true
	}
	fail := func(err error) (*Core, error) {
		c.probeCancel()
		if c.ownDB {
			_ = c.db.Close()
		}
		return nil, err
	}

	// Only a pack that is wanted is version-probed at start: one a
	// connection uses, or one with more than one grammar, whose version
	// picks the grammar. Another pack whose program is merely on PATH is
	// probed when a connection is first written for it (probeLate), so
	// start-up never runs a backend nobody uses. A wanted pack's probe runs
	// in the background once New is done (startProbes), so the core
	// answers at once however slow a cold CLI is; a request that needs the
	// version waits for it. Only a pack an older config.yaml's connection
	// names is probed here, before New returns: the one-time import pins
	// the version it reads.
	wanted, err := c.wantedPacks(context.Background())
	if err != nil {
		return fail(fmt.Errorf("reading which packs connections use: %w", err))
	}
	legacy := map[string]bool{}
	for _, conn := range opts.LegacyConnections {
		legacy[conn.Pack] = true
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, p := range packs {
		ps := &packState{pack: p, slots: make(chan struct{}, p.Limits.Concurrency), grammarIDs: map[string]string{}}
		c.packs[p.Command] = ps
		c.byID[p.ID] = ps
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.resolve(ps, legacy[p.ID])
			c.resolveStore(ps)
			pv := ps.view()
			if pv.unprobed && (wanted[p.ID] || len(p.Grammars) > 1) {
				ps.pending.Store(true)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case pv.hostAbsent:
				// Logged after the mirror (logStoreServed), which knows
				// whether the tool store serves the pack instead.
			case pv.exeErr != nil:
				logger.Printf("pack %s: %v", p.ID, pv.exeErr)
			case ps.pending.Load():
				logger.Printf("pack %s: %s found; its version is read in the background, and a command that needs it waits for it", p.ID, pv.exe)
			case pv.unprobed:
				logger.Printf("pack %s: %s found; no connection uses it, so its version is read when a connection is first added", p.ID, pv.exe)
			case pv.probeErr != "":
				logger.Printf("pack %s: %s version unknown (%s); it is read again when a connection is added, or once when the first command needs it", p.ID, pv.exe, pv.probeErr)
			default:
				logger.Printf("pack %s: %s version %s, grammar %s, verified %t", p.ID, pv.exe, pv.version, pv.grammarFile, pv.verified)
			}
		}()
	}
	wg.Wait()

	user := opts.LocalUser
	if user == nil && c.docker {
		// Docker mode: the one developer the core is set up for, by the
		// name config.yaml gives, under a fixed external id.
		user = &LocalUser{ExternalID: dockerOwnerID, DisplayName: opts.Config.Docker.Owner}
	}
	if user == nil {
		if user, err = CurrentUser(); err != nil {
			return fail(fmt.Errorf("finding the operating-system user: %w", err))
		}
	}
	ctx := context.Background()
	if c.local, err = Bootstrap(ctx, c.db, user, time.Now()); err != nil {
		return fail(fmt.Errorf("creating the local person and tenant: %w", err))
	}
	// D85: environments from before short ids get short ones, once.
	if n, err := RekeyEnvironments(ctx, c.db, c.local.ID, time.Now()); err != nil {
		return fail(fmt.Errorf("giving the environments short ids: %w", err))
	} else if n > 0 {
		logger.Printf("gave %d environment(s) short ids (D85); audit events environment.rekey name the old and new ids", n)
	}
	c.identify = opts.Identify
	if c.identify == nil {
		ext := c.local.ExternalID
		c.identify = func(*http.Request) (string, error) { return ext, nil }
	}
	if err := c.mirror(ctx, time.Now()); err != nil {
		return fail(fmt.Errorf("recording the packs in the database: %w", err))
	}
	c.logStoreServed(ctx, packs)
	if len(opts.LegacyConnections) > 0 {
		if err := c.importLegacy(ctx, opts.LegacyConnections, opts.LegacyError); err != nil {
			return fail(err)
		}
	}
	// A connection pinned to a version that could not be read moves to the
	// pack's one verified installed version, if it has exactly one. A pack
	// whose start probe is still to run is left to that probe, which moves
	// them once it has read the version: its host rows are not this
	// machine's yet.
	for _, p := range packs {
		if c.byID[p.ID].pending.Load() {
			continue
		}
		if err := c.moveUnknownPins(ctx, p); err != nil {
			return fail(fmt.Errorf("moving connections pinned to an unknown version of %s: %w", p.ID, err))
		}
	}
	if _, err := os.Stat(filepath.Join(opts.StateDir, state.ExecLog)); err == nil {
		logger.Printf("%s from an earlier version is left in place, untouched; executions are now recorded in %s", state.ExecLog, state.DBFile)
	}

	// Policy is in the database. The platform gets its policy on the first
	// start that has none, then an old policy.yaml is imported once.
	if err := c.ensurePlatformPolicy(ctx, time.Now()); err != nil {
		return fail(fmt.Errorf("creating the platform policy: %w", err))
	}
	if err := c.importPolicyFile(ctx, byID, time.Now()); err != nil {
		return fail(err)
	}
	// Which packs have writes on: in core.log, and in the audit trail when
	// the set changed since it was last recorded (config.writes).
	if err := c.recordWrites(ctx, time.Now()); err != nil {
		return fail(fmt.Errorf("recording config.yaml writes.enabled: %w", err))
	}
	// Approvals (D153): requests past their deadline expire, and content
	// kept for a request no longer pending is removed.
	c.sweepApprovals(ctx)
	c.store = execlog.NewDB(c.db)
	c.admin = admin.New(admin.Options{
		DB:          c.db,
		Packs:       byID,
		Logger:      logger,
		Simulate:    c.simulate,
		CheckScope:  c.checkScope,
		Exchange:    c.exchangeSignInCode,
		Credentials: c.creds,
		EnvFileDirs: opts.Config.Credentials.EnvFilePaths,
		Docker:      c.docker,
		Volume:      c.volume,
		Now:         c.now,
		Reads:       callerReads{c},
		Approvals:   approvalsAPI{c},
		SyncTools:   c.syncTools,
		RunRead:     c.runOnboardingRead,
		// os_store is offered by onboarding only where the operating
		// system has a store the gateway can use (D72).
		OSStoreOffered: osStoreOffered && !c.docker,
		// ... and not when config.yaml switches it off
		// (credentials.offer_os_store: false; the demo core does).
		OSStoreSwitchedOff: !opts.Config.Credentials.OSStoreOffered(),
		// The integrations list (tg admin pack list) shows the host rows
		// the start probes record, so it waits for the pending ones.
		AwaitVersions: c.awaitVersions,
		ProbeBackend: func(packID string) {
			if ps := c.byID[packID]; ps != nil {
				// A connection is being written: a CLI not found at start
				// is looked for on PATH again, and a version not read, or
				// read and failed, is read now (never pinned unknown).
				// At most one probe per write: a CLI found on PATH just
				// now has had its version read (or failed) already.
				ctx := context.Background()
				if c.pathAgain(ctx, ps) == pathNotMissing {
					c.probeNow(ctx, ps)
				}
			}
		},
		ExportStatus: func(ctx context.Context) (*export.Status, error) {
			return export.ReadStatus(ctx, c.db, opts.Config.Export.OTLP)
		},
		// Only the admin route's switch may enable a write, of these packs.
		WritesEnabled: c.writes,
	})

	// The OpenTelemetry export (D103 to D110), when config.yaml configures
	// it: prepared here (the HMAC key, the record provider), started by
	// Serve.
	if o := opts.Config.Export.OTLP; o != nil {
		if c.shipper, err = export.New(export.Options{DB: c.db, Config: o, EnvFileDirs: opts.Config.Credentials.EnvFilePaths,
			StateDir: c.stateDir, Mode: opts.Config.Mode, Version: version.Version, Logger: logger, Now: c.now}); err != nil {
			return fail(fmt.Errorf("export.otlp: %w", err))
		}
		c.exportTick = opts.ExportTick
	}

	c.ui = webui.New(webui.Options{Files: opts.UI, Built: opts.UIBuilt, BrandDir: opts.Config.UI.BrandPath, Logger: logger,
		Warn: func(msg string) {
			logger.Printf("tg: %s", msg)
			c.addNotice(msg)
		}})

	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		return fail(err)
	}
	c.token = hex.EncodeToString(tok)
	c.startProbes()
	return c, nil
}

// startProbes reads, in the background, the version of every pack whose
// start probe is pending, at most startProbeWorkers at once, so the core
// listens and answers without waiting for a slow CLI (a cold sf through
// node). Each probe is probeStart: a request that needs the version first
// runs or waits for the same probe, never a second one.
func (c *Core) startProbes() {
	var list []*packState
	for _, ps := range c.sortedPacks() {
		if ps.pending.Load() {
			list = append(list, ps)
		}
	}
	slots := make(chan struct{}, startProbeWorkers)
	for _, ps := range list {
		c.probeWG.Add(1)
		go func() {
			defer c.probeWG.Done()
			select {
			case slots <- struct{}{}:
			case <-c.probeCtx.Done():
				return
			}
			defer func() { <-slots }()
			c.probeStart(ps, false)
		}()
	}
	go func() {
		c.probeWG.Wait()
		close(c.probesDone)
	}()
}

// probeStart reads a pack's version if its start probe is still pending,
// under the pack's probe lock: a caller that comes while the probe runs
// waits for it (bounded by the probe's limit), and the first caller runs it
// itself when no worker has started it yet. It returns at once when the
// start probe is done. A failed start probe keeps the earlier probe rules: the
// version is unknown, never pinned, and the first command reads it again
// once (probeLate). request marks a request's call, which counts as a
// waiter (probeWaiters) while it waits for the lock.
func (c *Core) probeStart(ps *packState, request bool) {
	if !ps.pending.Load() {
		return
	}
	c.lockProbe(ps, request)
	defer ps.probeMu.Unlock()
	if !ps.pending.Load() {
		return
	}
	v := ps.view()
	if !v.unprobed {
		ps.pending.Store(false)
		return
	}
	release, ok := c.trackProbe()
	if !ok {
		return
	}
	defer release()
	nv, ok := c.readAndRecord(ps, v)
	if !ok {
		return
	}
	pk := ps.pack
	if nv.probeErr != "" {
		c.logger.Printf("pack %s: %s version unknown (%s); it is read again when a connection is added, or once when the first command needs it", pk.ID, nv.exe, nv.probeErr)
	} else {
		c.logger.Printf("pack %s: %s version %s, grammar %s, verified %t (read at start, in the background)", pk.ID, nv.exe, nv.version, nv.grammarFile, nv.verified)
	}
	// Whether the probe read a version or not, as the start-time move did:
	// with the host's version unknown, a pin can still move to the pack's
	// one verified installed tool store version.
	c.movePinsAfterProbe(pk)
}

// lockProbe takes a pack's probe lock. A request that has to wait for it
// counts as a waiter (probeWaiters) meanwhile.
func (c *Core) lockProbe(ps *packState, request bool) {
	if !request {
		ps.probeMu.Lock()
		return
	}
	c.probeWaiters.Add(1)
	ps.probeMu.Lock()
	c.probeWaiters.Add(-1)
}

// trackProbe registers a probe that is about to run, so Close stops
// (probeCtx) and waits for it, request probes included, before the work
// folder and the database go. It reports false, and the probe must not
// run, when the core is closing. Take it inside the pack's probe lock,
// never before: Close's write lock waits for the probes that hold it.
func (c *Core) trackProbe() (func(), bool) {
	c.probeRun.RLock()
	if c.probeCtx.Err() != nil {
		c.probeRun.RUnlock()
		return nil, false
	}
	return c.probeRun.RUnlock, true
}

// movePinsAfterProbe moves the connections pinned to an unknown version of
// a pack after a probe (moveUnknownPins), logging a failure.
func (c *Core) movePinsAfterProbe(pk *pack.Pack) {
	if err := c.moveUnknownPins(c.probeCtx, pk); err != nil && c.probeCtx.Err() == nil {
		c.logger.Printf("pack %s: moving connections pinned to an unknown version: %v", pk.ID, err)
	}
}

// awaitVersion waits for the pack's start probe when it is still pending
// (running it now when no worker has), so a request that needs the
// version never reads the unread view. Other packs' probes do not delay
// it.
func (c *Core) awaitVersion(ps *packState) {
	if ps.pending.Load() {
		c.probeStart(ps, true)
	}
}

// awaitVersions waits for the start probes (the background workers, at
// most startProbeWorkers at once; it starts none of its own), so the
// mirror's host rows (tg admin pack list) hold every version they read.
// Packs nobody uses are not probed.
func (c *Core) awaitVersions() {
	select {
	case <-c.probesDone:
		return
	default:
	}
	c.probeWaiters.Add(1)
	defer c.probeWaiters.Add(-1)
	<-c.probesDone
}

// resolve finds the pack's executable on PATH and picks the grammar. With
// probe true (a pack an older config.yaml's connection names, for its
// one-time import) it also reads the version now. Otherwise the CLI is
// found and checked but not run (unprobed): its version is read in the
// background (startProbes) for a pack in use, or later, by probeLate, for
// one nobody uses. The version probes are the only time the core
// runs a backend without a request.
func (c *Core) resolve(ps *packState, probe bool) {
	nv := *ps.view()
	c.resolveHost(ps, &nv, exec.LookPath, "when the core started")
	if nv.exeErr == nil && ps.pack.Adapter == pack.AdapterCLI {
		if probe {
			// Inside New, which the client gives 20 s to answer: never
			// longer than the default limit, whatever the pack's own
			// (sf's 60 s).
			limit := min(c.probeLimitOf(ps), time.Duration(c.probeLimit.Load()))
			c.readVersion(context.Background(), ps, &nv, limit)
		} else {
			nv.unprobed = true
		}
	}
	ps.pv.Store(&nv)
}

// resolveHost fills nv with the pack's host program, its leading arguments
// and its PATH folders, or the reason it has none (exeErr), and the grammar
// the pack picks with no version. lookPath finds a program by name (the
// core's PATH at start; the PATH read again in pathAgain), and when says in
// a "not found" message which PATH was looked at.
func (c *Core) resolveHost(ps *packState, nv *probeView, lookPath func(string) (string, error), when string) {
	p := ps.pack
	ref, verified, err := p.GrammarFor("")
	if err != nil {
		nv.exeErr = err
		return
	}
	nv.grammar, nv.grammarFile, nv.verified = ref.Grammar, ref.File, verified
	if p.Adapter == pack.AdapterMCP && p.Server != nil {
		c.resolveMCP(ps, nv)
		return
	}
	if p.Adapter != pack.AdapterCLI || p.Executable == nil {
		nv.exeErr = fmt.Errorf("adapter %q is not built yet", p.Adapter)
		return
	}
	name := p.Executable.Linux
	if runtime.GOOS == "windows" {
		name = p.Executable.Windows
	}
	path, err := lookPath(name)
	if err != nil {
		nv.exeErr = fmt.Errorf("%s was not found on PATH %s", name, when)
		nv.hostAbsent, nv.pathMiss = true, true
		return
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	var exe string
	var args []string
	if p.Executable.Java != nil {
		exe, args, err = javaLaunch(p.Executable.Java, path, c.cfg.Runtimes.JavaPath)
	} else {
		exe, args, err = hostexec.EntryScript(p, path)
	}
	if err != nil {
		nv.exeErr = err
		return
	}
	// D55: no backend is started through a shell, whatever starts it: the
	// program itself, a script's interpreter or java. Go would hand a batch
	// file to cmd.exe, and a #! line naming a shell starts one; either reads
	// the arguments again.
	if what := hostexec.ShellWrapper(exe); what != "" {
		nv.exeErr = fmt.Errorf("%s is %s, which the gateway never starts (no shell, D55); the pack needs an entry script or a Java launch it can start directly", exe, what)
		return
	}
	dirs, missing, err := findPathDirs(p, lookPath, when)
	if err != nil {
		nv.exeErr, nv.pathMiss = err, missing
		return
	}
	nv.exe, nv.exeArgs, nv.pathDirs = exe, args, dirs
}

// readVersion runs the CLI's version probe and fills nv with the version
// found (admin.UnknownVersion, with probeErr, when it cannot be read) and the
// grammar it picks. nv is a copy the caller stores when it is complete.
func (c *Core) readVersion(ctx context.Context, ps *packState, nv *probeView, limit time.Duration) {
	p := ps.pack
	v, err := c.probe(ctx, ps, nv, limit)
	if err != nil {
		if ctx.Err() != nil {
			// The core is closing (a start probe stopped): the caller
			// records nothing.
			return
		}
		c.logger.Printf("pack %s: reading the version of %s: %v", p.ID, nv.exe, err)
		nv.version, nv.probeErr = admin.UnknownVersion, err.Error()
		return
	}
	nv.version, nv.probeErr = v, ""
	if ref, verified, err := p.GrammarFor(v); err == nil {
		nv.grammar, nv.grammarFile, nv.verified = ref.Grammar, ref.File, verified
	}
}

// probeLate reads the version of a CLI found at start but not probed then
// (or a start probe not yet run in the background), and records it as
// the pack's host backend version, once. It runs before a run on a host
// pin, so nothing waits for it at start. A probe
// that failed (on a cold start a CLI started through node can take longer
// than the probe's limit) is read again here once, by the first command
// that needs it: its program is warm by then. A failed probe is never read
// again on every command, which would make each wait for the limit. The
// probe runs under the core's probeCtx, not the request's context, so a
// client that goes away never leaves a half-recorded version, and Close
// stops and waits for it (trackProbe); ctx is not used for it.
func (c *Core) probeLate(ctx context.Context, ps *packState) {
	c.probeWhen(ps, false)
}

// probeNow is probeLate for a connection being written (the admin route,
// onboarding): a failed probe is read again every time, since a person
// waits for it and a connection is never pinned to an unknown version.
func (c *Core) probeNow(ctx context.Context, ps *packState) {
	c.probeWhen(ps, true)
}

func (c *Core) probeWhen(ps *packState, onDemand bool) {
	// Fast path, without the lock: nothing to read, or a command whose one
	// retry is spent. A command never waits behind another probe of a
	// failed version (an admin's that hangs, say): it goes on with the view
	// it has. Only a version never read yet is waited for, so a run on its
	// pin sees the version the late probe reads; that includes a start
	// probe running in the background (pending), which holds the lock, so
	// the command waits for it rather than running a second one. Should
	// that probe fail, the command then reads it again once, as after a
	// failed start probe.
	v := ps.view()
	switch {
	case v.unprobed:
		c.lockProbe(ps, true)
	case v.probeErr == "" || v.exeErr != nil:
		return
	case onDemand:
		c.lockProbe(ps, true)
	case ps.retried.Load() || !ps.probeMu.TryLock():
		return
	}
	defer ps.probeMu.Unlock()
	v = ps.view()
	again := false
	switch {
	case v.unprobed:
	case v.probeErr != "" && v.exeErr == nil && (onDemand || !ps.retried.Load()):
		again = true
		if !onDemand {
			ps.retried.Store(true)
		}
	default:
		return
	}
	release, ok := c.trackProbe()
	if !ok {
		return
	}
	defer release()
	nv, ok := c.readAndRecord(ps, v)
	if !ok {
		return
	}
	how := "read when first needed"
	if again {
		how = "read again after the last probe failed"
	}
	c.logger.Printf("pack %s: %s version %s, grammar %s, verified %t (%s)", ps.pack.ID, nv.exe, nv.version, nv.grammarFile, nv.verified, how)
	// Read or not: a failed host probe can still leave one verified
	// installed tool store version to move an unknown pin to.
	c.movePinsAfterProbe(ps.pack)
}

// readAndRecord reads the version of the program v names, records it as the
// pack's host backend version and stores the new view, under the caller's
// probe lock and trackProbe. The new view is built aside and stored whole
// once the version is recorded, so a request sees either the old view or
// the complete new one, never a version without its grammar or row. Once a
// view is stored the start probe is no longer pending. It reports false,
// having stored nothing, when the version could not be recorded, or when
// the core is closing (probeCtx ended: a probe stopped then records
// nothing).
func (c *Core) readAndRecord(ps *packState, v *probeView) (*probeView, bool) {
	ctx := c.probeCtx
	nv := *v
	if ps.pack.Adapter == pack.AdapterCLI {
		c.readVersion(ctx, ps, &nv, c.probeLimitOf(ps))
	}
	if ctx.Err() != nil {
		return nil, false
	}
	nv.unprobed = false
	now := c.now()
	err := c.db.Write(ctx, func(tx storage.Tx) error {
		return c.mirrorHost(tx.Platform(), ps, &nv, now)
	})
	if err != nil {
		c.logger.Printf("pack %s: recording version %s: %v", ps.pack.ID, nv.version, err)
		return nil, false
	}
	ps.pv.Store(&nv)
	ps.pending.Store(false)
	return &nv, true
}

// wantedPacks is the set of packs some connection of any tenant names,
// active or not, read through each tenant's own handle.
func (c *Core) wantedPacks(ctx context.Context) (map[string]bool, error) {
	wanted := map[string]bool{}
	err := c.db.Read(ctx, func(tx storage.Tx) error {
		return eachConnection(tx, func(conn *storage.Connection) { wanted[conn.PackID] = true })
	})
	return wanted, err
}

// eachConnection calls fn with every connection of every tenant, active or
// not, each read through its tenant's handle.
func eachConnection(tx storage.Tx, fn func(*storage.Connection)) error {
	after := ""
	for {
		tenants, err := tx.Platform().ListTenants(storage.Page{After: after, Limit: 500})
		if err != nil || len(tenants) == 0 {
			return err
		}
		for _, t := range tenants {
			conns, err := tx.Tenant(t.ID).ListConnections(storage.Page{})
			if err != nil {
				return err
			}
			for _, conn := range conns {
				fn(conn)
			}
			after = t.ID
		}
	}
}

// probe runs a backend's version command (the program nv names) in an empty
// folder, within limit (the pack's, probeLimitOf; the in-New legacy probe
// caps it). parent ends it early when the core closes.
func (c *Core) probe(parent context.Context, ps *packState, nv *probeView, limit time.Duration) (string, error) {
	re, err := regexp.Compile(ps.pack.Executable.Version.Pattern)
	if err != nil {
		return "", err
	}
	if c.probeHook != nil {
		c.probeHook(parent, ps.pack.ID, limit)
		if err := parent.Err(); err != nil {
			return "", err
		}
	}
	dir, err := os.MkdirTemp(c.workDir, "probe-")
	if err != nil {
		return "", err
	}
	defer func() { _ = state.RemoveTree(dir, c.workDir) }()
	// The runner stops the program at the limit; the context, a little
	// later, bounds the runner itself.
	ctx, cancel := context.WithTimeout(parent, limit+probeGrace)
	defer cancel()
	args := append(append([]string(nil), nv.exeArgs...), ps.pack.Executable.Version.Args...)
	files, err := gatewayFiles(ps.pack, dir)
	if err != nil {
		return "", err
	}
	v, err := runner.Probe(ctx, nv.exe, args, c.backendEnv(ps, nv.pathDirs, nil, files), dir, re, limit)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		// The core's own bound stopped the runner.
		return "", fmt.Errorf("version probe timed out after %s", limit)
	}
	return v, err
}

// probeGrace is how much longer than a probe's limit the core gives the
// runner to stop the program and report.
const probeGrace = 5 * time.Second

// probeLimitOf is a pack's version probe limit: its own
// executable.version.probe_seconds, else the core's default (probeLimit:
// defaultProbeTimeout, or Options.ProbeTimeout in tests).
func (c *Core) probeLimitOf(ps *packState) time.Duration {
	def := time.Duration(c.probeLimit.Load())
	if ps.pack.Executable == nil {
		return def
	}
	return ps.pack.Executable.Version.Limit(def)
}

// backendEnv is the complete environment a pack's backend receives: the
// fixed base list, the variables the pack's environment.pass names (from the
// core's own environment, when set), PATH made of the folders holding the
// programs environment.path names (and nothing else), the pack's
// environment.set, the connection's host variable (checked as the admin API
// checks it, and made a URL when the pack names a scheme) and extra: the
// files the gateway wrote for the run (environment.gateway) and, for a CLI
// pack that declares credential variables, the secrets the connection's
// credential reference supplies. A pack started through Java never gets
// the variables that would add JVM switches or pick another JDK (D61). In local mode the pack's isolated-credential
// and config-folder variables are not set, so a pack without credential
// variables uses the developer's own login and configuration. pathDirs are
// the pack's PATH folders (probeView.pathDirs).
func (c *Core) backendEnv(ps *packState, pathDirs []string, conn *storage.Connection, secrets map[string]string) []string {
	set := map[string]string{}
	if len(pathDirs) > 0 {
		set["PATH"] = strings.Join(pathDirs, string(os.PathListSeparator))
	}
	for k, v := range ps.pack.Environment.Set {
		set[k] = v
	}
	if conn != nil && ps.pack.Connection.Host.Env != "" {
		if host, err := upstreamValue(ps.pack, conn); err == nil {
			set[ps.pack.Connection.Host.Env] = host
		}
	}
	for k, v := range secrets {
		set[k] = v
	}
	base := append(append([]string(nil), runner.BaseEnv...), ps.pack.Environment.Pass...)
	env := runner.BuildEnv(base, set)
	if ps.pack.Executable != nil && ps.pack.Executable.Java != nil {
		env = withoutJavaEnvironment(env)
	}
	return env
}

// runEnv is the environment of one CLI run on a connection: backendEnv
// with the connection's secrets, when the pack declares credential
// variables (a D52 case: rd and gcx have no personal
// login). The secrets are read now, from the operating system's store or
// an env file, and go only into this environment: never into the plan, a
// log, the database, an error or the cache key. The error names variables,
// never values.
//
// In docker mode every run also gets its connection's own config
// folder (isolationEnv) and reads its connection's credential reference:
// the pack's credential variables, or for a CLI pack that declares none,
// its isolated route's secret variable (glab's GITLAB_TOKEN, twg's
// TWG_TOKEN). For a pack with a login import (sf) the reference's
// secret never enters the environment: it goes to the import's standard
// input (ensureImported) before the run, when its stamp changed. exe is the
// program the run starts.
func (c *Core) runEnv(ctx context.Context, ps *packState, conn *storage.Connection, dir, exe string) ([]string, error) {
	extra, err := gatewayFiles(ps.pack, dir)
	if err != nil {
		return nil, err
	}
	iso, err := c.isolationEnv(ps.pack, conn)
	if err != nil {
		return nil, err
	}
	for k, v := range iso {
		extra[k] = v
	}
	pathDirs := ps.view().pathDirs
	if !ps.pack.HasCredentialVariables() && !c.docker {
		return c.backendEnv(ps, pathDirs, conn, extra), nil
	}
	cred, err := c.credentialRef(ctx, conn)
	if err != nil {
		return nil, err
	}
	secrets, err := c.credentialsFor(ps, conn, cred)
	if err != nil {
		return nil, err
	}
	importSecret := ""
	if name := ps.pack.ImportSecret(); c.docker && name != "" {
		importSecret = secrets[name]
		delete(secrets, name)
	}
	for k, v := range secrets {
		extra[k] = v
	}
	env := c.backendEnv(ps, pathDirs, conn, extra)
	if importSecret != "" {
		if err := c.ensureImported(ctx, ps, conn, cred, exe, env, importSecret); err != nil {
			return nil, err
		}
	}
	return env, nil
}

// gatewayFiles writes the files a pack's environment.gateway names into the
// run's own working folder dir (created by the core for this run and
// removed after it) and returns the variables that point at them. The one
// kind, empty_config, is a file holding "{}", so a backend such as gcx reads
// that config and no file of the developer's. The file is
// named after the variable, so two variables never share one.
func gatewayFiles(p *pack.Pack, dir string) (map[string]string, error) {
	out := map[string]string{}
	for name, kind := range p.Environment.Gateway {
		if kind != pack.GatewayEnvEmptyConfig {
			return nil, fmt.Errorf("environment.gateway.%s: %q is not a value the gateway can set", name, kind)
		}
		file := filepath.Join(dir, "tg-"+strings.ToLower(name)+".yaml")
		if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
			return nil, fmt.Errorf("writing the empty config file for %s: %v", name, err)
		}
		out[name] = file
	}
	return out, nil
}

// javaLaunch is the Java launch form (decision D61): the program
// found on PATH (rd.bat, rd) is a wrapper that is never run; it says where
// the CLI is installed (its folder must be named wrapper_dir, and that
// folder's parent is the install folder). The program started is the JDK's
// java that config.yaml names (runtimes.java), which must be a real
// executable: an .exe on Windows, and on Linux a file that is not a script.
// Its arguments are exactly -cp <class path> <main class>, then the rebuilt
// arguments: the class path is every regular .jar file directly in the
// pack's class_path folder, sorted by name, joined with the platform's list
// separator, with no wildcard. Nothing else goes before the main class.
func javaLaunch(j *pack.JavaLaunch, wrapper, java string) (string, []string, error) {
	if java == "" {
		return "", nil, fmt.Errorf("the pack is started through Java, and config.yaml names no java program (runtimes.java)")
	}
	st, err := os.Stat(java)
	if err != nil || !st.Mode().IsRegular() {
		return "", nil, fmt.Errorf("runtimes.java (%s) is not a file", java)
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(java), ".exe") {
		return "", nil, fmt.Errorf("runtimes.java (%s) is not an .exe; give the JDK's own java.exe, not a shim", java)
	}
	if runtime.GOOS != "windows" {
		if first := hostexec.FirstLine(java); strings.HasPrefix(first, "#!") {
			return "", nil, fmt.Errorf("runtimes.java (%s) is a script; give the JDK's own java program", java)
		}
		if st.Mode().Perm()&0o111 == 0 {
			return "", nil, fmt.Errorf("runtimes.java (%s) is not executable", java)
		}
	}
	binDir := filepath.Dir(wrapper)
	same := filepath.Base(binDir) == j.WrapperDir
	if runtime.GOOS == "windows" {
		same = strings.EqualFold(filepath.Base(binDir), j.WrapperDir)
	}
	if !same {
		return "", nil, fmt.Errorf("%s is not in a folder named %s, so the pack cannot tell where the CLI is installed", wrapper, j.WrapperDir)
	}
	lib := filepath.Join(filepath.Dir(binDir), filepath.FromSlash(j.ClassPath))
	entries, err := os.ReadDir(lib)
	if err != nil {
		return "", nil, fmt.Errorf("the CLI's class path folder %s cannot be read: %v", lib, err)
	}
	var jars []string
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.EqualFold(filepath.Ext(e.Name()), ".jar") {
			continue
		}
		jar := filepath.Join(lib, e.Name())
		if strings.ContainsRune(jar, os.PathListSeparator) {
			return "", nil, fmt.Errorf("%s holds the class path separator %q, so it cannot be put on the class path", jar, os.PathListSeparator)
		}
		jars = append(jars, jar)
	}
	if len(jars) == 0 {
		return "", nil, fmt.Errorf("the CLI's class path folder %s holds no .jar file", lib)
	}
	sort.Strings(jars)
	return java, []string{"-cp", strings.Join(jars, string(os.PathListSeparator)), j.MainClass}, nil
}

// findPathDirs finds each program a pack's environment.path names with
// lookPath (the core's own PATH, or the PATH read again) and returns the
// folders that hold them, in order, without repeats. A program that is not
// found is an error, with missing true: the backend would fail in a less
// clear way. when says which PATH was looked at, for the message.
func findPathDirs(p *pack.Pack, lookPath func(string) (string, error), when string) (dirs []string, missing bool, err error) {
	seen := map[string]bool{}
	for _, name := range p.Environment.Path {
		path, err := lookPath(name)
		if err != nil {
			return nil, true, fmt.Errorf("%s, which the backend needs on its PATH, was not found on PATH %s", name, when)
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		// The backend finds this program by name on the PATH given here; a
		// shim that is a batch file or a shell script would start a shell
		// (D55), so the pack is unusable instead.
		if what := hostexec.ShellWrapper(path); what != "" {
			return nil, false, fmt.Errorf("%s, which the backend needs on its PATH, is found as %s, %s, which the gateway never lets a backend start (no shell, D55); put the real program first on PATH", name, path, what)
		}
		dir := filepath.Dir(path)
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(dir)
		}
		if !seen[key] {
			seen[key] = true
			dirs = append(dirs, dir)
		}
	}
	return dirs, false, nil
}

// Listen binds the loopback address on a port the operating system picks.
// In docker mode it listens on docker.listen with TLS only instead, and
// writes the client's token and certificate into the client folder
// (docker.go).
func (c *Core) Listen() error {
	if c.docker {
		return c.listenDocker()
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	c.listener = l
	c.port = l.Addr().(*net.TCPAddr).Port
	return nil
}

// Port is the port the core listens on, after Listen.
func (c *Core) Port() int { return c.port }

// Token is the core's own bearer token, from its state file. It obtains a
// session token and acts on the core itself (health, stop). It is never
// logged.
func (c *Core) Token() string { return c.token }

// SetClock replaces the core's clock, for tests of expiry and rate limits.
// It is safe to call while the core serves.
func (c *Core) SetClock(now func() time.Time) { c.clock.Store(&now) }

// DB is the core's database.
func (c *Core) DB() storage.Store { return c.db }

// LocalPerson is the person the core runs as.
func (c *Core) LocalPerson() *storage.Person { return c.local }

// Stop asks the core to stop. Requests in flight finish first.
func (c *Core) Stop(reason string) {
	c.stopOnce.Do(func() {
		c.stopReason.Store(reason)
		close(c.stopCh)
	})
}

// Serve serves requests until ctx ends, Stop is called, or the core has been
// idle for the configured time with nothing in flight. It returns why it
// stopped.
func (c *Core) Serve(ctx context.Context) string {
	srv := &http.Server{
		Handler:           c.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       30 * time.Second,
		ErrorLog:          c.logger,
	}
	// The idle period counts from when the core starts serving, not from
	// when New began: start-up (migrations, the mirror, the
	// platform policy and the policy.yaml import) takes a variable time, and
	// counting it would let a core with a short idle timeout stop before its
	// first request could arrive.
	c.lastActive.Store(time.Now().UnixNano())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(c.listener) }()
	if c.shipper != nil {
		// Stopped below once requests in flight are done: a batch in flight
		// gets its grace period, and the cursors keep the rest (D107).
		if c.exportTick != nil {
			c.shipper.StartTick(c.exportTick)
		} else {
			c.shipper.Start()
		}
		defer c.shipper.Stop()
	}

	period := c.cfg.Idle / 10
	if period < 20*time.Millisecond {
		period = 20 * time.Millisecond
	}
	if period > 15*time.Second {
		period = 15 * time.Second
	}
	tick := time.NewTicker(period)
	defer tick.Stop()
	reason := ""
loop:
	for {
		select {
		case <-ctx.Done():
			reason = "signal"
			break loop
		case <-c.stopCh:
			reason, _ = c.stopReason.Load().(string)
			break loop
		case err := <-errCh:
			reason = fmt.Sprintf("server error: %v", err)
			break loop
		case <-tick.C:
			c.servers.sweep(c.now())
			c.sweepApprovalsEvery(ctx, time.Now())
			if c.idleStop(time.Now()) {
				reason = fmt.Sprintf("idle for %s", c.cfg.Idle)
				break loop
			}
		}
	}
	// Let requests in flight finish; a backend is bounded by its own timeout.
	sctx, cancel := context.WithTimeout(context.Background(), c.maxTimeout()+10*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	return reason
}

// idleStop reports whether the core should stop at now for being idle:
// nothing in flight and no activity for the configured time. In docker mode
// the core is the container's main process and never stops idle.
func (c *Core) idleStop(now time.Time) bool {
	if c.docker {
		return false
	}
	return c.inFlight.Load() == 0 && now.Sub(time.Unix(0, c.lastActive.Load())) >= c.cfg.Idle
}

func (c *Core) maxTimeout() time.Duration {
	max := time.Duration(0)
	for _, ps := range c.packs {
		if d := time.Duration(ps.pack.Limits.TimeoutSeconds) * time.Second; d > max {
			max = d
		}
	}
	return max
}

// Close releases the work folder and, when the core opened it, the
// database.
func (c *Core) Close() error {
	// Every probe still running, a request's or a start probe, is stopped
	// and records nothing; Close waits for them (probeRun) and for the
	// start workers before the work folder and the database go.
	c.probeCancel()
	c.probeRun.Lock() // a barrier: every probe that held it has finished
	c.probeRun.Unlock()
	c.probeWG.Wait()
	if c.shipper != nil {
		c.shipper.Stop()
	}
	if c.servers != nil {
		c.servers.stopAll()
	}
	if c.ui != nil {
		_ = c.ui.Close()
	}
	_ = state.RemoveTree(c.workDir, c.stateDir)
	if c.ownDB && c.db != nil {
		return c.db.Close()
	}
	return nil
}

// addNotice queues a message for the next response the client prints.
func (c *Core) addNotice(msg string) {
	c.noticeMu.Lock()
	defer c.noticeMu.Unlock()
	c.notices = append(c.notices, msg)
}

// takeNotices returns the queued messages, once.
func (c *Core) takeNotices() []string {
	c.noticeMu.Lock()
	defer c.noticeMu.Unlock()
	n := c.notices
	c.notices = nil
	return n
}

// PackSummary describes a loaded pack for the core's log and status.
type PackSummary struct {
	ID, Command, Executable, Version, Grammar string
	Verified                                  bool
	Error                                     string
}

// Packs describes the loaded packs, sorted by id.
func (c *Core) Packs() []PackSummary {
	var out []PackSummary
	for _, ps := range c.packs {
		pv := ps.view()
		s := PackSummary{ID: ps.pack.ID, Command: ps.pack.Command, Executable: pv.exe, Version: pv.version, Grammar: pv.grammarFile, Verified: pv.verified}
		if pv.exeErr != nil {
			s.Error = pv.exeErr.Error()
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// now is the core's clock: time.Now unless a test set another.
func (c *Core) now() time.Time {
	if f := c.clock.Load(); f != nil {
		return (*f)()
	}
	return time.Now()
}

// withoutJavaEnvironment removes from a built environment every variable
// that would add JVM switches or class path entries or pick another JDK
// (pack.JavaEnvironment), in any case. The loader already refuses a Java
// pack that sets or passes one; this holds whatever the base list holds.
func withoutJavaEnvironment(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, j := range pack.JavaEnvironment {
			drop = drop || strings.EqualFold(name, j)
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}
