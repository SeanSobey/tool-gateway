package admin

import (
	"context"
	"net/http"
)

// The tool store's one route: POST /platform/tools/sync. It installs only
// what the reviewed lock file lists, so an administrator (or anything acting
// as one) can at most install a version someone reviewed, with its
// checksum. There is no route that adds, edits or installs from anything
// but the lock file; TestNoRouteInstallsFromElsewhere keeps it so. The
// route is for platform administrators, and refuses scope tokens (D58).

// ToolsSyncInput is a sync request as the core receives it.
type ToolsSyncInput struct {
	// DryRun reports the state of every lock entry and changes nothing:
	// no download, no database write, no audit event (tg tools list).
	DryRun bool
	// Reason is the caller's reason, kept in the audit event.
	Reason string
	// PersonID is the caller, for the audit event.
	PersonID string
}

// ToolEntry is one lock entry and its state.
type ToolEntry struct {
	Pack       string `json:"pack"`
	Version    string `json:"version"`
	Platform   string `json:"platform"`
	URL        string `json:"url"`
	SHA256     string `json:"sha256"`
	Unpack     string `json:"unpack"`
	Executable string `json:"executable"`
	// State is the backend version's status (declared, installed, failed)
	// or other_platform for an entry this machine does not install.
	State string `json:"state"`
	// Action is what this sync did: installed, failed or none.
	Action           string  `json:"action"`
	Reason           *string `json:"reason"`
	BackendVersionID *string `json:"backend_version_id"`
	InstallPath      *string `json:"install_path"`
}

// RetiredTool is a store version no longer in the lock file. Its folder
// stays; removal is a later, explicit command. A sync lists the versions it
// retired; a dry run lists every retired store version, with Pending
// true for one the next sync will retire, which is still recorded with its
// earlier status until then.
type RetiredTool struct {
	Pack             string `json:"pack"`
	Version          string `json:"version"`
	BackendVersionID string `json:"backend_version_id"`
	Pending          bool   `json:"pending"`
}

// ToolsSyncResult is what a sync, or a dry run, reports.
type ToolsSyncResult struct {
	LockFile   string        `json:"lock_file"`
	LockSHA256 string        `json:"lock_sha256"`
	Platform   string        `json:"platform"`
	DryRun     bool          `json:"dry_run"`
	Entries    []ToolEntry   `json:"entries"`
	Retired    []RetiredTool `json:"retired"`
}

func (a *API) syncTools(req *request) (int, any, error) {
	var b struct {
		Reason string `json:"reason"`
		DryRun bool   `json:"dry_run"`
	}
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if !b.DryRun {
		if err := checkReason(b.Reason); err != nil {
			return 0, nil, err
		}
	}
	if a.syncToolsFn == nil {
		return 0, nil, errf(http.StatusNotImplemented, "not_available", "this gateway has no tool store")
	}
	res, err := a.syncToolsFn(req.ctx, &ToolsSyncInput{DryRun: b.DryRun, Reason: b.Reason, PersonID: req.person.ID})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, res, nil
}

// SyncToolsFunc is the core's sync (Options.SyncTools).
type SyncToolsFunc func(ctx context.Context, in *ToolsSyncInput) (*ToolsSyncResult, error)

// exportStatus answers GET /platform/export/status (D107): where the
// OpenTelemetry export of each stream stands. Platform administrators
// only, a scope token refused; the answer holds no header value, no key
// and no record.
func (a *API) exportStatus(req *request) (int, any, error) {
	if a.exportStatusFn == nil {
		return 0, nil, errf(http.StatusNotImplemented, "not_available", "this gateway has no export")
	}
	st, err := a.exportStatusFn(req.ctx)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, st, nil
}
