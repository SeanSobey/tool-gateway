package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// unknownPinReason is the reason of the connection.update events written
// when a pin on an unknown version moves (moveUnknownPins).
const unknownPinReason = "the connection was pinned to a version whose probe failed (unknown); moved to the pack's one verified installed version"

// moveUnknownPins moves every connection, of any tenant, that pins a
// version of pk recorded as admin.UnknownVersion (a version probe that timed
// out or failed, before connections were refused such a pin) to the pack's
// installed version, when the pack has exactly one installed version that a
// grammar covers exactly (verified). With none, or more than one, nothing
// moves: the gateway never guesses which. Each move is logged and audited
// (connection.update, by the core's own person). It runs at start, after the
// mirror, and after a late probe reads a version.
func (c *Core) moveUnknownPins(ctx context.Context, pk *pack.Pack) error {
	var moved []string
	err := c.db.Write(ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		rows, err := p.ListBackendVersions(pk.ID)
		if err != nil {
			return err
		}
		unknown := map[string]bool{}
		var target *storage.BackendVersion
		candidates := 0
		for _, v := range rows {
			if v.Version == admin.UnknownVersion {
				unknown[v.ID] = true
				continue
			}
			if v.Status != storage.VersionInstalled {
				continue
			}
			if _, verified, err := pk.GrammarFor(v.Version); err != nil || !verified {
				continue
			}
			candidates++
			target = v
		}
		if len(unknown) == 0 || candidates != 1 {
			return nil
		}
		now := c.now()
		return eachTenantConnection(tx, func(tenantID string, conn *storage.Connection) error {
			if conn.PackID != pk.ID || !unknown[conn.BackendVersionID] {
				return nil
			}
			before := *conn
			conn.BackendVersionID = target.ID
			ts := tx.Tenant(tenantID)
			if err := ts.UpdateConnection(conn); err != nil {
				return err
			}
			moved = append(moved, conn.Name+" (tenant "+tenantID+")")
			return ts.AppendAudit(&storage.AuditEvent{ID: ids.New(), ActorPersonID: c.local.ID, Action: storage.ActionConnectionUpdate,
				ObjectKind: "connection", ObjectID: conn.ID, Before: redact.JSON(before), After: redact.JSON(conn), Reason: unknownPinReason, At: now})
		})
	})
	if err != nil {
		return err
	}
	if len(moved) > 0 {
		c.logger.Printf("pack %s: %d connection(s) pinned to an unknown version moved to the one verified installed version: %s",
			pk.ID, len(moved), strings.Join(moved, ", "))
	}
	return nil
}

// eachTenantConnection calls fn with every connection of every tenant,
// active or not, and its tenant's id, each read through its tenant's handle.
// fn may write through that tenant's handle.
func eachTenantConnection(tx storage.Tx, fn func(tenantID string, conn *storage.Connection) error) error {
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
				if err := fn(t.ID, conn); err != nil {
					return err
				}
			}
			after = t.ID
		}
	}
}

// pathAgain looks again for a CLI pack's program, or a program its
// environment.path names, that was not found on PATH (pathMiss): the core
// keeps the PATH it started with, so a backend installed after the core
// started stays "not found" until this. It reads PATH again (pathSource: on
// Windows the registry's machine and user values, on Linux the core's own
// environment only), logs that it did, and, when the program is found now,
// replaces the pack's view (version unread, so probeLate reads it next). The
// PATH read is used only to find the programs: backends still get no PATH
// but the folders of the programs environment.path names. It runs once per
// request that would otherwise be refused (a command on a host pin, a
// connection being written), at most once per pathReadEvery for a pack, so
// an agent retrying in a loop neither floods core.log nor waits on slow
// folders each time; a request inside that interval is refused as before,
// without a read or a log line. It reports what it did: pathFound means the
// program was found now and its version read (probeLate) already.
func (c *Core) pathAgain(ctx context.Context, ps *packState) pathOutcome {
	v := ps.view()
	if !v.pathMiss || ps.pack.Adapter != pack.AdapterCLI {
		// Nothing missing that PATH could fix: no lock, so a probe in
		// flight never holds this up.
		return pathNotMissing
	}
	ps.probeMu.Lock()
	v = ps.view()
	if !v.pathMiss {
		ps.probeMu.Unlock()
		return pathNotMissing
	}
	now := c.now()
	if !ps.pathReadAt.IsZero() && now.Sub(ps.pathReadAt) < pathReadEvery {
		ps.probeMu.Unlock()
		return pathStillMissing
	}
	ps.pathReadAt = now
	path, from, err := c.pathSource()
	if err != nil {
		ps.probeMu.Unlock()
		c.logger.Printf("pack %s: %v; reading PATH again (%s) failed: %v", ps.pack.ID, v.exeErr, from, err)
		return pathStillMissing
	}
	lookPath := func(name string) (string, error) { return lookPathIn(name, path) }
	nv := probeView{}
	c.resolveHost(ps, &nv, lookPath, "when the core read it again ("+from+")")
	if nv.exeErr != nil {
		// Still not there: the view the core started with stays, so a tool
		// store version keeps the folders it was given.
		ps.probeMu.Unlock()
		c.logger.Printf("pack %s: read PATH again (%s): %v; read again at most every %s", ps.pack.ID, from, nv.exeErr, pathReadEvery)
		return pathStillMissing
	}
	nv.unprobed = true
	ps.pv.Store(&nv)
	ps.retried.Store(false)
	ps.probeMu.Unlock()
	c.logger.Printf("pack %s: %s found after reading PATH again (%s); it was not on the PATH the core started with", ps.pack.ID, nv.exe, from)
	// The version, its row and the grammar it picks, now.
	c.probeLate(ctx, ps)
	return pathFound
}

// pathReadEvery is the shortest time between two PATH reads for one pack.
const pathReadEvery = 30 * time.Second

// pathOutcome is what pathAgain did.
type pathOutcome int

const (
	// pathNotMissing: no program of the pack was missing from PATH.
	pathNotMissing pathOutcome = iota
	// pathStillMissing: PATH was read again (or was read too recently to
	// read again) and the program is still missing.
	pathStillMissing
	// pathFound: found on the PATH read again; its version was read.
	pathFound
)

// processPath is the core's own PATH, what a test binary reads again in
// place of systemPath.
func processPath() (string, string, error) {
	return os.Getenv("PATH"), "the core's own environment (a test binary)", nil
}

// processPathOnly is set by UseProcessPath.
var processPathOnly atomic.Bool

// UseProcessPath is for test binaries only, called first in their TestMain
// (cmd/tg's, before it acts as tg, so a core started as a child process is
// covered too): every core this process creates afterwards without
// Options.PathSource reads its own PATH again (processPath), never the
// registry's machine and user PATH, so no test can find and probe a backend
// installed on the machine. A production core never calls it and reads the
// registry (systemPath).
func UseProcessPath() { processPathOnly.Store(true) }

// lookPathIn finds a program by name in the folders of a PATH value, as
// exec.LookPath does on the core's own PATH (on Windows trying PATHEXT's
// extensions when the name has none). Folders that are not absolute are
// skipped, so nothing is found relative to the core's working folder.
func lookPathIn(name, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		dir = strings.Trim(strings.TrimSpace(dir), `"`)
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		if found, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return found, nil
		}
	}
	return "", errors.New(name + " not found")
}
