package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/hostexec"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/toolstore"
)

// The tool store in the core. The lock file's entries for this
// platform are mirrored into backend_version rows with origin store: at
// every start and after every sync, in one write transaction. A row is
// declared until its version is installed; installed (with install_path,
// the archive's checksum and the executable's own checksum) once its
// folder is in place and its executable still hashes to what was recorded
// when it was installed; failed, with a reason, otherwise; and retired when
// its entry leaves the lock file (its folder stays). Only a sync installs
// anything, and only what the lock file lists.

// syncOutcome is what one sync did, by entry key.
type syncOutcome struct {
	installed map[string]*toolstore.Installed
	failed    map[string]string
}

// plannedRow is a store row as the mirror would write it.
type plannedRow struct {
	entry *toolstore.Entry
	row   *storage.BackendVersion
	isNew bool
}

// checksumText is how the store writes a SHA-256 into a row.
func checksumText(hex string) string { return "sha256:" + hex }

// storeInstallPath is a store version's install_path: the executable for a
// CLI (what the runner starts), the version's folder for an MCP server
// (the folder its server.command and server.script are found in).
func (c *Core) storeInstallPath(p *pack.Pack, e *toolstore.Entry) string {
	if p.Adapter == pack.AdapterMCP {
		return c.tools.Dir(e)
	}
	return c.tools.ExecutablePath(e)
}

// planStore works out every store row of the loaded packs from the lock
// file, the store's folders, the rows already recorded and, after a sync,
// what it did. It writes nothing.
func (c *Core) planStore(p storage.PlatformScope, lock *toolstore.Lock, out *syncOutcome, now time.Time) ([]plannedRow, []*storage.BackendVersion, error) {
	entries := lock.ForPlatform(toolstore.CurrentPlatform())
	packIDs := make([]string, 0, len(c.byID))
	for id := range c.byID {
		packIDs = append(packIDs, id)
	}
	sort.Strings(packIDs)
	var planned []plannedRow
	var retired []*storage.BackendVersion
	for _, id := range packIDs {
		ps := c.byID[id]
		rows, err := p.ListBackendVersions(id)
		if err != nil {
			return nil, nil, err
		}
		byVersion := map[string]*storage.BackendVersion{}
		for _, v := range rows {
			if v.Origin == storage.OriginStore && byVersion[v.Version] == nil {
				byVersion[v.Version] = v
			}
		}
		listed := map[string]bool{}
		for _, e := range entries {
			if e.Pack != id {
				continue
			}
			listed[e.Version] = true
			v := byVersion[e.Version]
			pr := plannedRow{entry: e}
			if v == nil {
				pr.isNew = true
				pr.row = &storage.BackendVersion{ID: ids.New(), PackID: id, Version: e.Version, Origin: storage.OriginStore}
			} else {
				cp := *v
				pr.row = &cp
			}
			c.storeState(ps, e, pr.row, out, now)
			planned = append(planned, pr)
		}
		for _, v := range rows {
			if v.Origin != storage.OriginStore || listed[v.Version] {
				continue
			}
			if v.Status != storage.VersionRetired || v.StatusReason == "" {
				cp := *v
				cp.Status, cp.StatusReason = storage.VersionRetired, "no longer in the lock file; its folder, if any, is left in place"
				retired = append(retired, &cp)
			}
		}
	}
	return planned, retired, nil
}

// storeState sets a row's status from its folder, its record and the
// sync's outcome.
func (c *Core) storeState(ps *packState, e *toolstore.Entry, v *storage.BackendVersion, out *syncOutcome, now time.Time) {
	p := ps.pack
	want := checksumText(e.SHA256)
	if out != nil {
		if inst := out.installed[e.Key()]; inst != nil {
			v.Checksum, v.SourceURL = want, e.URL
			v.ExecutableChecksum = checksumText(inst.ExecutableSHA256)
		}
	}
	fail := func(format string, a ...any) {
		v.Status, v.StatusReason, v.InstallPath = storage.VersionFailed, fmt.Sprintf(format, a...), ""
	}
	dir := c.tools.Dir(e)
	if !c.tools.Present(e) {
		prev, prevReason := v.Status, v.StatusReason
		sameArchive := v.Checksum == want
		v.Checksum, v.SourceURL, v.ExecutableChecksum, v.InstallPath, v.StatusReason = want, e.URL, "", "", ""
		v.Status = storage.VersionDeclared
		switch {
		case out != nil && out.failed[e.Key()] != "":
			fail("%s", out.failed[e.Key()])
		case prev == storage.VersionInstalled:
			fail("its folder %s is gone; tg tools sync installs it again", dir)
		case prev == storage.VersionFailed && sameArchive && prevReason != "":
			v.Status, v.StatusReason = storage.VersionFailed, prevReason
		}
		return
	}
	// The folder is there: it must be the one this gateway installed from
	// the archive the lock file names, unchanged.
	exe := c.tools.ExecutablePath(e)
	checked := now
	v.CheckedAt = &checked
	switch {
	case v.ExecutableChecksum == "":
		fail("the folder %s exists, but this gateway has no record of installing it; a version is never overwritten: move the folder out of the store and run tg tools sync", dir)
		return
	case v.Checksum != want:
		fail("it was installed from an archive with %s, and the lock file now gives sha256 %s; an installed version is never replaced: give the new archive a new version", v.Checksum, e.SHA256)
		return
	}
	sum, err := toolstore.HashFile(exe)
	switch {
	case err != nil:
		fail("its executable %s cannot be read: %v", exe, errText(err))
		return
	case checksumText(sum) != v.ExecutableChecksum:
		fail("its executable %s changed since it was installed (now sha256:%s, recorded %s); it is not run", exe, sum, v.ExecutableChecksum)
		return
	}
	if p.Adapter == pack.AdapterMCP {
		if _, _, err := mcpLaunch(p, dir); err != nil {
			fail("%s", errText(err))
			return
		}
	} else if what := hostexec.ShellWrapper(exe); what != "" {
		fail("its executable %s is %s, which the gateway never starts (no shell, D55)", exe, what)
		return
	}
	v.Status, v.StatusReason, v.InstallPath, v.SourceURL = storage.VersionInstalled, "", c.storeInstallPath(p, e), e.URL
}

// applyStore writes planned rows.
func applyStore(p storage.PlatformScope, planned []plannedRow, retired []*storage.BackendVersion) error {
	for _, pr := range planned {
		var err error
		if pr.isNew {
			err = p.InsertBackendVersion(pr.row)
		} else {
			err = p.UpdateBackendVersion(pr.row)
		}
		if err != nil {
			return err
		}
	}
	for _, v := range retired {
		if err := p.UpdateBackendVersion(v); err != nil {
			return err
		}
	}
	return nil
}

// mirrorStore mirrors the lock file at start (mirror calls it inside its
// transaction).
func (c *Core) mirrorStore(p storage.PlatformScope, now time.Time) error {
	planned, retired, err := c.planStore(p, c.lock, nil, now)
	if err != nil {
		return err
	}
	for _, pr := range planned {
		if pr.row.Status == storage.VersionFailed {
			c.logger.Printf("tool store: %s %s is failed: %s", pr.entry.Pack, pr.entry.Version, pr.row.StatusReason)
		}
	}
	return applyStore(p, planned, retired)
}

// logStoreServed writes the start line of each pack the core has no copy of
// its own: the tool store versions that serve it,
// which are the installed store versions connections pin and the one a new
// connection would pin (admin.DefaultVersion); or, when the store serves
// nothing, why the core has no copy, as before. It runs after the mirror, so
// the store rows are this start's.
func (c *Core) logStoreServed(ctx context.Context, packs []*pack.Pack) {
	var absent []*packState
	for _, p := range packs {
		if ps := c.byID[p.ID]; ps != nil && ps.view().hostAbsent {
			absent = append(absent, ps)
		}
	}
	if len(absent) == 0 {
		return
	}
	served := map[string][]string{}
	err := c.db.Read(ctx, func(tx storage.Tx) error {
		pinned := map[string]bool{}
		if err := eachConnection(tx, func(conn *storage.Connection) {
			if conn.BackendVersionID != "" {
				pinned[conn.BackendVersionID] = true
			}
		}); err != nil {
			return err
		}
		for _, ps := range absent {
			rows, err := tx.Platform().ListBackendVersions(ps.pack.ID)
			if err != nil {
				return err
			}
			def := admin.DefaultVersion(ps.pack, rows)
			var versions []string
			for _, v := range rows {
				if v.Origin == storage.OriginStore && v.Status == storage.VersionInstalled && (pinned[v.ID] || v == def) {
					versions = append(versions, v.Version)
				}
			}
			sort.Slice(versions, func(i, j int) bool {
				cmp, err := pack.CompareVersions(versions[i], versions[j])
				if err != nil {
					return versions[i] < versions[j]
				}
				return cmp < 0
			})
			served[ps.pack.ID] = versions
		}
		return nil
	})
	if err != nil {
		// Only a log line depends on it: say so, and log the packs as before.
		c.logger.Printf("tool store: reading which versions serve the packs: %v", err)
		served = nil
	}
	for _, ps := range absent {
		if vs := served[ps.pack.ID]; len(vs) > 0 {
			c.logger.Printf("pack %s: served from the tool store: %s %s", ps.pack.ID, ps.pack.ID, strings.Join(vs, ", "))
		} else {
			c.logger.Printf("pack %s: %v", ps.pack.ID, ps.view().exeErr)
		}
	}
}

// lockPacks are the loaded packs by id, as the lock file is checked
// against them.
func (c *Core) lockPacks() map[string]*pack.Pack {
	out := map[string]*pack.Pack{}
	for id, ps := range c.byID {
		out[id] = ps.pack
	}
	return out
}

// syncTools is POST /platform/tools/sync: it reads the lock file again,
// installs every entry for this platform whose folder is not there, then
// mirrors the result and writes the audit event in one transaction. A dry
// run reads the lock file and reports, writing nothing.
func (c *Core) syncTools(ctx context.Context, in *admin.ToolsSyncInput) (*admin.ToolsSyncResult, error) {
	if !c.syncMu.TryLock() {
		return nil, &admin.Refusal{Status: http.StatusConflict, Code: "sync_in_progress", Message: "another tools sync is running; try again when it has finished"}
	}
	defer c.syncMu.Unlock()
	// The answer names this machine's platform, which the contract limits
	// to the platforms a lock file may name; on any other the store has
	// nothing it could install, and says so.
	if plat := c.storePlatform(); !toolstore.Supported(plat) {
		return nil, &admin.Refusal{Status: http.StatusConflict, Code: "platform_not_supported", Message: fmt.Sprintf(
			"this machine is %s, and the tool store installs only for %s; there is nothing it can list or install here", plat, strings.Join(toolstore.Platforms, ", "))}
	}
	path := c.cfg.Tools.LockPath
	if path == "" {
		return nil, &admin.Refusal{Status: http.StatusConflict, Code: "no_lock_file", Message: "config.yaml names no lock file (tools.lock_file), so there is nothing to install"}
	}
	lock, err := toolstore.LoadLock(path, c.lockPacks())
	if err != nil {
		return nil, &admin.Refusal{Status: http.StatusUnprocessableEntity, Code: "lock_file_invalid", Message: "the lock file is refused, and nothing was installed:\n" + err.Error()}
	}
	out := &syncOutcome{installed: map[string]*toolstore.Installed{}, failed: map[string]string{}}
	if !in.DryRun {
		for _, e := range lock.ForPlatform(toolstore.CurrentPlatform()) {
			if c.tools.Present(e) {
				continue
			}
			inst, err := c.tools.Install(ctx, e)
			if c.afterInstall != nil {
				c.afterInstall(e)
			}
			// Recorded before the caller is looked at: a version moved into
			// place is installed whatever happens next, and its record is
			// what later starts check it against.
			switch {
			case err == nil:
				markServerExecutable(c.byID[e.Pack].pack, inst.Dir, c.logger.Printf)
				out.installed[e.Key()] = inst
				c.logger.Printf("tool store: installed %s %s into %s", e.Pack, e.Version, inst.Dir)
			case ctx.Err() == nil:
				out.failed[e.Key()] = err.Error()
				c.logger.Printf("tool store: installing %s %s failed: %v", e.Pack, e.Version, err)
			}
			if ctx.Err() != nil {
				// The caller went away: the entries not reached, and one
				// cut off by it, are tried again by the next sync.
				break
			}
		}
	}

	now := c.now()
	var planned []plannedRow
	var retired, earlier []*storage.BackendVersion
	plan := func(tx storage.Tx) error {
		var err error
		planned, retired, err = c.planStore(tx.Platform(), lock, out, now)
		return err
	}
	if in.DryRun {
		// A dry run lists every retired store version: those the next sync
		// would retire, and those retired already.
		err = c.db.Read(ctx, func(tx storage.Tx) error {
			if err := plan(tx); err != nil {
				return err
			}
			var err error
			earlier, err = c.retiredBefore(tx.Platform())
			return err
		})
	} else {
		// Written even when the caller went away, so the database matches
		// the store.
		err = c.db.Write(context.WithoutCancel(ctx), func(tx storage.Tx) error {
			if err := plan(tx); err != nil {
				return err
			}
			if err := applyStore(tx.Platform(), planned, retired); err != nil {
				return err
			}
			c.lock = lock
			return tx.Platform().AppendAudit(syncAudit(in, lock, planned, retired, out, now))
		})
	}
	if err != nil {
		return nil, err
	}
	res := syncResult(lock, planned, retired, out, in.DryRun)
	listed := map[string]bool{}
	for _, r := range res.Retired {
		listed[r.BackendVersionID] = true
	}
	for _, v := range earlier {
		if !listed[v.ID] {
			res.Retired = append(res.Retired, admin.RetiredTool{Pack: v.PackID, Version: v.Version, BackendVersionID: v.ID})
		}
	}
	return res, nil
}

// syncAudit is the tools.sync event: the lock file and its hash, and what
// was installed, failed and retired. It holds no secret: the lock file is
// reviewed repository content.
func syncAudit(in *admin.ToolsSyncInput, lock *toolstore.Lock, planned []plannedRow, retired []*storage.BackendVersion, out *syncOutcome, now time.Time) *storage.AuditEvent {
	type item struct {
		Pack    string `json:"pack"`
		Version string `json:"version"`
		Reason  string `json:"reason,omitempty"`
	}
	after := struct {
		LockFile   string `json:"lock_file"`
		LockSHA256 string `json:"lock_sha256"`
		Platform   string `json:"platform"`
		Installed  []item `json:"installed"`
		Failed     []item `json:"failed"`
		Retired    []item `json:"retired"`
	}{LockFile: lock.File, LockSHA256: lock.SHA256, Platform: toolstore.CurrentPlatform(), Installed: []item{}, Failed: []item{}, Retired: []item{}}
	for _, pr := range planned {
		k := pr.entry.Key()
		switch {
		case out.installed[k] != nil && pr.row.Status == storage.VersionInstalled:
			after.Installed = append(after.Installed, item{Pack: pr.entry.Pack, Version: pr.entry.Version})
		case pr.row.Status == storage.VersionFailed && (out.failed[k] != "" || out.installed[k] != nil):
			after.Failed = append(after.Failed, item{Pack: pr.entry.Pack, Version: pr.entry.Version, Reason: pr.row.StatusReason})
		}
	}
	for _, v := range retired {
		after.Retired = append(after.Retired, item{Pack: v.PackID, Version: v.Version})
	}
	// Plain JSON: redaction would mask the hashes (long hex strings), and
	// nothing here is secret.
	data, _ := json.Marshal(after)
	return &storage.AuditEvent{ID: ids.New(), ActorPersonID: in.PersonID, Action: storage.ActionToolsSync, ObjectKind: "tool_store",
		ObjectID: lock.SHA256, After: data, Reason: strings.TrimSpace(in.Reason), At: now}
}

// syncResult is the route's answer: every lock entry with its state, and
// the versions retired.
func syncResult(lock *toolstore.Lock, planned []plannedRow, retired []*storage.BackendVersion, out *syncOutcome, dry bool) *admin.ToolsSyncResult {
	res := &admin.ToolsSyncResult{LockFile: lock.File, LockSHA256: lock.SHA256, Platform: toolstore.CurrentPlatform(), DryRun: dry,
		Entries: []admin.ToolEntry{}, Retired: []admin.RetiredTool{}}
	byKey := map[string]*storage.BackendVersion{}
	for _, pr := range planned {
		byKey[pr.entry.Key()] = pr.row
	}
	for _, e := range lock.Entries {
		te := admin.ToolEntry{Pack: e.Pack, Version: e.Version, Platform: e.Platform, URL: e.URL, SHA256: e.SHA256, Unpack: e.Unpack,
			Executable: e.Executable, State: "other_platform", Action: "none"}
		if v := byKey[e.Key()]; v != nil {
			te.State = v.Status
			id := v.ID
			te.BackendVersionID = &id
			if v.StatusReason != "" {
				r := v.StatusReason
				te.Reason = &r
			}
			if v.InstallPath != "" {
				p := v.InstallPath
				te.InstallPath = &p
			}
			switch {
			case out.installed[e.Key()] != nil && v.Status == storage.VersionInstalled:
				te.Action = "installed"
			case out.failed[e.Key()] != "" || out.installed[e.Key()] != nil:
				te.Action = "failed"
			}
		}
		res.Entries = append(res.Entries, te)
	}
	for _, v := range retired {
		res.Retired = append(res.Retired, admin.RetiredTool{Pack: v.PackID, Version: v.Version, BackendVersionID: v.ID, Pending: dry})
	}
	return res
}

// storePlatform is this machine's platform (a test may set another).
func (c *Core) storePlatform() string {
	if c.platformOverride != "" {
		return c.platformOverride
	}
	return toolstore.CurrentPlatform()
}

// retiredBefore lists the store versions of the loaded packs already
// recorded retired, for a dry run's answer: with the ones the next
// sync would retire, it is every retired store version.
func (c *Core) retiredBefore(p storage.PlatformScope) ([]*storage.BackendVersion, error) {
	ids := make([]string, 0, len(c.byID))
	for id := range c.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []*storage.BackendVersion
	for _, id := range ids {
		rows, err := p.ListBackendVersions(id)
		if err != nil {
			return nil, err
		}
		for _, v := range rows {
			if v.Origin == storage.OriginStore && v.Status == storage.VersionRetired {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

// resolveStore prepares what every store version of a pack needs whatever
// the host has: the folders of the programs environment.path names (when
// the host CLI was not found, resolve never looked them up), and, for an
// MCP pack, the check of its credential variables. A problem here makes
// every store version of the pack unusable, with this message.
func (c *Core) resolveStore(ps *packState) {
	p := ps.pack
	if p.Adapter == pack.AdapterMCP {
		if err := checkMCPCredentialVars(p); err != nil {
			ps.storeErr = err
			return
		}
	}
	dirs, _, err := findPathDirs(p, exec.LookPath, "when the core started")
	if err != nil {
		ps.storeErr = err
		return
	}
	if ps.view().pathDirs == nil {
		ps.update(func(v *probeView) { v.pathDirs = dirs })
	}
}

// markServerExecutable makes an MCP pack's server.command executable on
// Linux when the version's folder holds it (a server shipped with its own
// runtime): Install sets the bit only on the lock entry's executable. The
// file is not hashed (threat model B1: only the executable is).
func markServerExecutable(p *pack.Pack, dir string, logf func(string, ...any)) {
	if runtime.GOOS == "windows" || p.Adapter != pack.AdapterMCP || p.Server == nil {
		return
	}
	name := p.Server.Command
	if name == "" || filepath.Base(name) != name || !filepath.IsLocal(name) {
		return
	}
	prog := filepath.Join(dir, name)
	if st, err := os.Lstat(prog); err != nil || !st.Mode().IsRegular() {
		return
	}
	if err := os.Chmod(prog, 0o755); err != nil {
		logf("tool store: making %s executable: %v", prog, err)
	}
}
