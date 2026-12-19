package core

import (
	"context"
	"net/http"
	"runtime"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// osStoreOffered says onboarding offers os_store for a new reference in
// local mode (D72): only where the operating system has a store the
// gateway can use, the Windows Credential Manager. Tests set it to act as
// the other platform; it is read when a core starts.
var osStoreOffered = runtime.GOOS == "windows"

// runOnboardingRead runs an onboarding read (verify, or a target
// listing) as the person who asked, in the tenant, through the same steps
// as any request: decide, then run, as the simulator decides
// (simulate.go), so a read policy, the whitelist or a command setting
// refuses is refused here too and never runs. It is not bound to the
// caller's session: like the simulator it decides as the person. The
// execution record is written as handleExec writes it, in a session of its
// own of client kind onboarding (D72), which has no token and can never
// authenticate, so the log tells these runs from an agent's.
//
// A read is never taken from the read cache or shared with another run:
// it must ask the backend now. The run's standard output is handed back
// only when the caller asked for it (a target listing, which keeps value
// and label pairs and drops the rest); standard error is dropped. Neither
// is logged.
func (c *Core) runOnboardingRead(r *http.Request, tenantID string, in *admin.OnboardRead) (*admin.OnboardReadResult, error) {
	pr := admin.PrincipalFrom(r.Context())
	if pr == nil || pr.PersonID == "" {
		return nil, &admin.Refusal{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "the caller could not be identified"}
	}
	ctx := r.Context()
	start := time.Now()
	rec := &execlog.Record{ID: execlog.NewID(), TraceID: newTraceID(), StartedAt: start.UTC(), Status: execlog.StatusNotRun}
	resp := &wire.ExecResponse{ID: rec.ID}
	req := &wire.ExecRequest{Args: in.Args, Tenant: tenantID, Env: in.Environment}
	pl, _, err := c.decide(ctx, req, rec, resp, &authInfo{personID: pr.PersonID})
	if err != nil {
		return nil, err
	}
	var backend time.Duration
	if pl != nil {
		// decide denies a command that prints a credential (B5), and the
		// write class lets a write through only with its pack's writes on
		// (D146); onboarding runs reads only, whatever decide allowed, so
		// this refuses anything else before it starts, for the one path that
		// runs a pack's command without an agent.
		if pl.cmd == nil || pl.cmd.Operation != "read" || pl.cmd.ExposesCredentials {
			gatewayError(rec, resp, "onboarding runs only reads that never print a credential")
		} else {
			cmd := *pl.cmd
			cmd.CacheSeconds = 0
			pl.cmd = &cmd
			backend = c.run(ctx, pl, rec, resp)
		}
	}
	rec.BackendMS = backend.Milliseconds()
	rec.GatewayMS = (time.Since(start) - backend).Milliseconds()
	rec.ExitCode = resp.ExitCode
	if rec.TenantID == "" {
		c.logger.Printf("onboarding execution %s not recorded in the database (no tenant): person %s, %s: %s",
			rec.ID, orDash(rec.PersonID), rec.Decision, rec.DecisionReason)
	} else {
		if err := c.onboardingSession(ctx, rec); err != nil {
			c.logger.Printf("recording the onboarding session of execution %s: %v", rec.ID, err)
		}
		if err := c.store.Append(rec); err != nil {
			c.logger.Printf("writing the execution log: %v", err)
			resp.Messages = append(resp.Messages, "could not write the execution log; see core.log")
		}
	}
	out := &admin.OnboardReadResult{ExecutionID: rec.ID, Decision: rec.Decision, DecisionSource: rec.DecisionSource, ExitCode: resp.ExitCode,
		Ran: rec.Status != execlog.StatusNotRun, Messages: append([]string{}, resp.Messages...),
		BackendMS: float64(backend.Microseconds()) / 1000, GatewayMS: float64((time.Since(start) - backend).Microseconds()) / 1000}
	if in.Output && out.Ran {
		out.Stdout = resp.Stdout
	}
	return out, nil
}

// onboardingSession writes the session an onboarding run is recorded in:
// client kind onboarding, the person and the tenant, no profile, and no
// token, so it can never authenticate; it expires as it starts.
func (c *Core) onboardingSession(ctx context.Context, rec *execlog.Record) error {
	now := c.now()
	s := &storage.Session{ID: ids.New(), PersonID: rec.PersonID, ClientKind: storage.ClientOnboarding, StartedAt: now, ExpiresAt: &now}
	err := c.db.Write(ctx, func(tx storage.Tx) error { return tx.Tenant(rec.TenantID).InsertSession(s) })
	if err == nil {
		rec.SessionID = s.ID
	}
	return err
}
