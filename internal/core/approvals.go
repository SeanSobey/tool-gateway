package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
	"github.com/SeanSobey/tool-gateway/internal/xfer"
)

// Approvals (decision D153; architecture.md section 9, "Approvals";
// data-model.md section 29). A write whose policy decision is an approval
// (an approval rule decided some layer, policy.Decision.Approval) runs only
// once a person has approved exactly that request:
//
//   - decide finds the need and writes nothing (the simulator and
//     onboarding call it); the plan carries it.
//   - execute looks for an approved, unexpired, unused request with the
//     same binding (the tenant, person, profile, environment, connection,
//     backend version and request_hash); with one, the plan runs. Without
//     one it reuses a pending request with the same binding, or makes one
//     (at most maxPendingApprovals per person, else 122), keeps the text of
//     its content values under TG_HOME/approvals/<id>/ for the person to
//     read, and answers decision approval, exit 125.
//   - run, after the limits are taken, uses the approval in one atomic
//     UPDATE (approved to used, before the deadline), and gives it back if
//     the backend never started. One approval, one run.
//   - a person approves or rejects through /me/approvals (tg approve), as
//     the requester or an administrator of the tenant, never with a scope
//     token.
//
// Policy is not bound: decide runs again on the rerun, so a rule removed
// after the approval denies the rerun.

// The approval windows and the per-person cap (D153).
const (
	approvalPendingFor  = 60 * time.Minute
	approvalApprovedFor = 15 * time.Minute
	maxPendingApprovals = 20
)

// approvalIDRe is the shape of an approval id: ap_ and an ids.New id. Only
// such an id ever names a folder under approvals/.
var approvalIDRe = regexp.MustCompile(`^ap_[0-9A-HJKMNP-TV-Z]{26}$`)

// approvalNeed is a request's need for approval, as decide found it: the
// approval rule that decided (the first, platform first) and its version.
type approvalNeed struct {
	ruleID, versionID string
}

// sideEffectFree reports whether a parsed write gives a flag its pack marks
// side_effect_free (D153, W4: a dry run), set true in the values the
// backend arguments were rebuilt from.
func sideEffectFree(cmd *pack.Command, parsed *grammar.Request) bool {
	if cmd == nil || parsed == nil || parsed.Operation != policy.OperationWrite {
		return false
	}
	for _, f := range cmd.AllFlags {
		if !f.SideEffectFree || f.Type != pack.TypeBool {
			continue
		}
		if vals := parsed.Values[f.Long]; len(vals) > 0 && vals[len(vals)-1] == "true" {
			return true
		}
	}
	return false
}

// approvalBinding is what a request's approval is bound to.
func approvalBinding(cl *call, rec *execlog.Record) storage.ApprovalBinding {
	b := storage.ApprovalBinding{TenantID: cl.tenant.ID, PersonID: cl.person.ID, EnvironmentID: rec.EnvironmentID,
		ConnectionID: rec.ConnectionID, BackendVersionID: rec.BackendVersionID, RequestHash: rec.RequestHash}
	if cl.profile != nil {
		b.ProfileID = cl.profile.ID
	}
	return b
}

// approvalsDir is the folder pending requests' content is kept in.
func (c *Core) approvalsDir() string { return filepath.Join(c.stateDir, "approvals") }

// requestFile is the kept request: the document requestHash hashes, as
// hashed, so its SHA-256 is the request's request_hash.
const requestFile = "request.json"

// maxKeptRequest caps what is read back of a kept request document: the
// arguments (at most MaxArgs, each within the parser's caps and content's
// 8 KiB) fit well inside it.
const maxKeptRequest = 4 << 20

// keepContent writes what the person reads before approving into
// approvals/<id>/: the request document (the clear rebuilt arguments, as
// requestHash hashes them; the execution log keeps them redacted), the
// text of each content value and the bytes of each file the backend would
// read (D153), one file each in the order of the request's content column.
// It returns whether it wrote anything.
func (c *Core) keepContent(id string, pl *plan) (bool, error) {
	if !approvalIDRe.MatchString(id) {
		return false, fmt.Errorf("approval id %q is not one the core made", id)
	}
	root := c.approvalsDir()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return false, err
	}
	dir := filepath.Join(root, id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return false, err
	}
	if err := state.WriteFileAtomic(dir, requestFile, requestDoc(pl.ps.pack.ID, pl.parsed, hashedFiles(pl.files))); err != nil {
		c.dropContent(id)
		return false, err
	}
	n := 0
	for _, long := range pl.parsed.Content {
		vals := pl.parsed.Values[long]
		if len(vals) == 0 {
			continue
		}
		if err := state.WriteFileAtomic(dir, contentFile(n), []byte(vals[0])); err != nil {
			c.dropContent(id)
			return false, err
		}
		n++
	}
	// The files the backend reads (D153 c), after the content values, in
	// index order: the order of the request's content column.
	for _, f := range approvalFiles(pl.files) {
		if err := state.WriteFileAtomic(dir, contentFile(n), f.Data); err != nil {
			c.dropContent(id)
			return false, err
		}
		n++
	}
	return true, nil
}

// contentFile is the name of the n-th kept content value.
func contentFile(n int) string { return fmt.Sprintf("content-%d.txt", n) }

// dropContent removes the kept content of requests, through the guarded
// helper: only a folder named by an approval id, inside approvals/.
func (c *Core) dropContent(ids ...string) {
	root := c.approvalsDir()
	for _, id := range ids {
		if !approvalIDRe.MatchString(id) {
			continue
		}
		dir := filepath.Join(root, id)
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := state.RemoveTree(dir, root); err != nil {
			c.logger.Printf("removing the kept content of approval %s: %v", id, err)
		}
	}
}

// errKeptChanged is a kept request or content value that is missing or does
// not match the hashes the request was stored with.
var errKeptChanged = errors.New("kept content does not match the request")

// readKept reads what was kept for a pending request and checks it against
// the row: the request document's SHA-256 must be the request_hash (and
// name the row's pack and command), and each content value's length and
// SHA-256 the row's. It returns the clear rebuilt arguments and the text of
// each content value, or errKeptChanged (wrapped, saying what) when any of
// it is missing or differs: then nothing may be shown as the request, and
// the request may not be approved.
func (c *Core) readKept(a *storage.ApprovalRequest) ([]string, []*string, error) {
	if !approvalIDRe.MatchString(a.ID) {
		return nil, nil, fmt.Errorf("%w: the id is not one the core made", errKeptChanged)
	}
	dir := filepath.Join(c.approvalsDir(), a.ID)
	read := func(name string, max int64) ([]byte, error) {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, max+1))
		if err == nil && int64(len(data)) > max {
			err = fmt.Errorf("%s is larger than it can be", name)
		}
		return data, err
	}
	doc, err := read(requestFile, maxKeptRequest)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: the kept arguments cannot be read (%v)", errKeptChanged, err)
	}
	var req hashedRequest
	if hashOf(doc) != a.RequestHash || json.Unmarshal(doc, &req) != nil || req.Pack != a.PackID || req.Command != a.CommandPath {
		return nil, nil, fmt.Errorf("%w: the kept arguments do not match the request's hash", errKeptChanged)
	}
	texts := make([]*string, len(a.Content))
	for i, cv := range a.Content {
		data, err := read(contentFile(i), int64(cv.Bytes))
		if err != nil {
			return nil, nil, fmt.Errorf("%w: the text of %s cannot be read (%v)", errKeptChanged, cv.Flag, err)
		}
		if len(data) != cv.Bytes || hashOf(data) != cv.SHA256 {
			return nil, nil, fmt.Errorf("%w: the text of %s does not match its hash", errKeptChanged, cv.Flag)
		}
		s := string(data)
		texts[i] = &s
	}
	if req.Args == nil {
		req.Args = []string{}
	}
	return req.Args, texts, nil
}

// keptRefusal is the API's answer for a pending request whose kept content
// fails readKept: it cannot be shown or approved, only rejected.
func keptRefusal(id string, err error) error {
	return refused(http.StatusConflict, "approval_content_changed",
		fmt.Sprintf("approval request %s cannot be shown or approved: %v; nothing was changed. Reject it (tg approve %s --reject --reason \"<why>\") and run the command again for a new request", id, err, id))
}

// sweepApprovals runs when the core starts, and from the serve loop once a
// minute (sweepApprovalsEvery): in every tenant, pending and approved
// requests past their deadline become expired, and kept content of any
// request that is not pending (expired, or left by a core stopped between a
// decision and the removal) is removed.
func (c *Core) sweepApprovals(ctx context.Context) {
	root := c.approvalsDir()
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) == 0 {
		return // nothing kept: no request is pending
	}
	pending := map[string]bool{}
	now := c.now()
	err = c.db.Write(ctx, func(tx storage.Tx) error {
		after := ""
		for {
			tenants, err := tx.Platform().ListTenants(storage.Page{After: after, Limit: 1000})
			if err != nil {
				return err
			}
			for _, t := range tenants {
				ts := tx.Tenant(t.ID)
				if _, err := ts.ExpireApprovals(now); err != nil {
					return err
				}
				ids, err := ts.PendingApprovalIDs()
				if err != nil {
					return err
				}
				for _, id := range ids {
					pending[id] = true
				}
				after = t.ID
			}
			if len(tenants) <= 1000 {
				return nil
			}
		}
	})
	if err != nil {
		c.logger.Printf("reading pending approvals at start: %v; kept content left as it is", err)
		return
	}
	var stale []string
	for _, e := range entries {
		if pending[e.Name()] {
			continue
		}
		// A folder made in the last minute may belong to a request the
		// approval step has not stored yet (it keeps the content first):
		// the next sweep takes it if it is still not pending.
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) < approvalSweepEvery {
			continue
		}
		stale = append(stale, e.Name())
	}
	c.dropContent(stale...)
}

// approvalSweepEvery is how often the serve loop sweeps expired approvals.
const approvalSweepEvery = time.Minute

// sweepApprovalsEvery runs sweepApprovals from the serve loop's tick, at
// most once every approvalSweepEvery: a pending request that nobody reads
// again still has its kept content removed soon after it expires. With
// nothing kept it reads the folder and writes nothing.
func (c *Core) sweepApprovalsEvery(ctx context.Context, now time.Time) {
	last := c.approvalSweptAt.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < approvalSweepEvery {
		return
	}
	if !c.approvalSweptAt.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	c.sweepApprovals(ctx)
}

// approvalStep is the approval step of execute (and of run, when an
// approval it was given can no longer be used): it returns the id of an
// approved request with the plan's binding when useApproved and there is
// one; otherwise it reuses or makes a pending request and sets the outcome
// (decision approval, exit 125; or limited, exit 122, for a person with
// maxPendingApprovals pending), and returns "".
func (c *Core) approvalStep(ctx context.Context, pl *plan, rec *execlog.Record, resp *wire.ExecResponse, useApproved bool) string {
	cl := pl.cl
	b := approvalBinding(cl, rec)
	now := c.now()
	id := "ap_" + ids.New()
	kept, err := c.keepContent(id, pl)
	if err != nil {
		c.logger.Printf("keeping the content of approval %s: %v", id, err)
		gatewayError(rec, resp, "the gateway could not keep the request's content for a person to read; see core.log")
		return ""
	}
	var (
		approved, reused *storage.ApprovalRequest
		limited, created bool
		expired          []string
	)
	err = c.db.Write(ctx, func(tx storage.Tx) error {
		approved, reused, limited, created, expired = nil, nil, false, false, nil
		ts := tx.Tenant(b.TenantID)
		var err error
		if expired, err = ts.ExpireApprovals(now); err != nil {
			return err
		}
		if useApproved {
			a, err := ts.FindApproval(b, storage.ApprovalApproved, now)
			switch {
			case err == nil:
				approved = a
				return nil
			case !errors.Is(err, storage.ErrNotFound):
				return err
			}
		}
		a, err := ts.FindApproval(b, storage.ApprovalPending, now)
		switch {
		case err == nil:
			reused = a
			return nil
		case !errors.Is(err, storage.ErrNotFound):
			return err
		}
		n, err := ts.CountPending(b.PersonID, now)
		if err != nil {
			return err
		}
		if n >= maxPendingApprovals {
			limited = true
			return nil
		}
		nr := &storage.ApprovalRequest{ID: id, ApprovalBinding: b, PackID: rec.PackID, CommandPath: rec.CommandPath,
			TargetKind: rec.TargetKind, Target: rec.Target, SecondaryTargetKind: rec.SecondaryTargetKind, SecondaryTarget: rec.SecondaryTarget,
			Arguments: rec.Arguments, RuleID: pl.approval.ruleID, PolicyVersionID: pl.approval.versionID, Risk: rec.Risk,
			Client: approvalClient(cl), State: storage.ApprovalPending, CreatedAt: now, ExpiresAt: now.Add(approvalPendingFor)}
		for _, cv := range rec.Content {
			if cv.File && cv.Direction != xfer.DirIn {
				continue // an output carries nothing to read or approve
			}
			nr.Content = append(nr.Content, storage.ApprovalContent{Flag: cv.Flag, Bytes: cv.Bytes, SHA256: cv.SHA256, File: cv.File, Name: cv.Name})
		}
		if err := ts.InsertApproval(nr); err != nil {
			return err
		}
		if err := ts.AppendAudit(approvalAudit(cl.person.ID, storage.ActionApprovalRequest, nil, nr, "", now)); err != nil {
			return err
		}
		created = true
		return nil
	})
	c.dropContent(expired...)
	if !created && kept {
		c.dropContent(id)
	}
	switch {
	case err != nil:
		c.logger.Printf("the approval step of %s: %v", rec.ID, err)
		gatewayError(rec, resp, "the gateway could not read or write its approval requests; see core.log")
		return ""
	case approved != nil:
		return approved.ID
	case limited:
		why := fmt.Sprintf("person %s has %d requests waiting for approval in this tenant, the most there may be", cl.person.ID, maxPendingApprovals)
		outcome(rec, resp, execlog.Limited, execlog.SourceApproval, "approval: "+why, wire.ExitLimited,
			"limit reached: you have "+fmt.Sprint(maxPendingApprovals)+" requests waiting for approval; a person approves or rejects them (tg approvals lists them) or they expire after an hour")
		return ""
	}
	if reused != nil {
		id = reused.ID
	}
	what := pl.ps.pack.Command + " " + rec.CommandPath
	on := ""
	switch {
	case rec.SecondaryTarget != "":
		on = fmt.Sprintf(" on %s %s", rec.SecondaryTargetKind, rec.SecondaryTarget)
	case rec.Target != "":
		on = fmt.Sprintf(" on %s %s", rec.TargetKind, rec.Target)
	}
	reason := fmt.Sprintf("approval: pending %s (rule %s)", id, pl.approval.ruleID)
	msg := fmt.Sprintf("approval pending %s: %s%s needs a person's approval; ask them to run tg approve %s in their own terminal, then run exactly the same command again (same files, same contents) within %d minutes",
		id, what, on, id, int(approvalApprovedFor/time.Minute))
	outcome(rec, resp, execlog.Approval, execlog.SourceApproval, reason, wire.ExitApprovalPending, msg)
	return ""
}

// approvalClient is the client kind of the session the request was made
// in, for the person to see who asked.
func approvalClient(cl *call) string {
	if cl.session != nil {
		return cl.session.ClientKind
	}
	return ""
}

// approvalImage is what an approval audit event records of a request: no
// content text (the row holds none), only what binds it and its state.
type approvalImage struct {
	ID              string                    `json:"id"`
	State           string                    `json:"state"`
	PackID          string                    `json:"pack_id"`
	CommandPath     string                    `json:"command_path"`
	Target          string                    `json:"target,omitempty"`
	SecondaryTarget string                    `json:"secondary_target,omitempty"`
	RequestHash     string                    `json:"request_hash"`
	ConnectionID    string                    `json:"connection_id"`
	EnvironmentID   string                    `json:"environment_id,omitempty"`
	RuleID          string                    `json:"rule_id,omitempty"`
	Content         []storage.ApprovalContent `json:"content,omitempty"`
	ExpiresAt       time.Time                 `json:"expires_at"`
}

func imageOf(a *storage.ApprovalRequest) *approvalImage {
	if a == nil {
		return nil
	}
	return &approvalImage{ID: a.ID, State: a.State, PackID: a.PackID, CommandPath: a.CommandPath, Target: a.Target,
		SecondaryTarget: a.SecondaryTarget, RequestHash: a.RequestHash, ConnectionID: a.ConnectionID, EnvironmentID: a.EnvironmentID,
		RuleID: a.RuleID, Content: a.Content, ExpiresAt: a.ExpiresAt}
}

// approvalAudit builds an approval audit event.
func approvalAudit(actor, action string, before, after *storage.ApprovalRequest, reason string, at time.Time) *storage.AuditEvent {
	e := &storage.AuditEvent{ID: ids.New(), ActorPersonID: actor, Action: action, ObjectKind: "approval_request", Reason: reason, At: at}
	if after != nil {
		e.ObjectID = after.ID
	} else if before != nil {
		e.ObjectID = before.ID
	}
	if before != nil {
		e.Before = redact.JSON(imageOf(before))
	}
	if after != nil {
		e.After = redact.JSON(imageOf(after))
	}
	return e
}

// useApproval uses the plan's approval for this run (approved to used, one
// atomic UPDATE before its deadline) and reports whether it may run.
func (c *Core) useApproval(ctx context.Context, pl *plan, rec *execlog.Record) (bool, error) {
	var ok bool
	err := c.db.Write(ctx, func(tx storage.Tx) error {
		var err error
		ok, err = tx.Tenant(pl.cl.tenant.ID).UseApproval(pl.approvalID, rec.ID, c.now())
		return err
	})
	return ok, err
}

// returnApproval gives an approval back for a run whose backend never
// started.
func (c *Core) returnApproval(pl *plan, rec *execlog.Record) {
	err := c.db.Write(context.Background(), func(tx storage.Tx) error {
		return tx.Tenant(pl.cl.tenant.ID).ReturnApproval(pl.approvalID, rec.ID)
	})
	if err != nil {
		c.logger.Printf("giving back approval %s: %v", pl.approvalID, err)
	}
}

// ---- the API under /me/approvals ----

// approvalsAPI answers the approval routes (admin.Approvals) as the caller
// of each request, in the tenant of the caller's session.
type approvalsAPI struct{ c *Core }

var _ admin.Approvals = approvalsAPI{}

// approver resolves the caller and whether they administer the tenant.
func (ap approvalsAPI) approver(r *http.Request) (*call, bool, error) {
	c := ap.c
	cl, err := c.meCall(r, nil, "")
	if err != nil {
		return nil, false, err
	}
	if len(cl.chain) > 0 {
		// The route refuses a scope token before this; never decide one.
		return nil, false, refused(http.StatusForbidden, "scope_forbidden", "a scope token cannot read or decide approvals")
	}
	isAdmin := false
	err = c.db.Read(r.Context(), func(tx storage.Tx) error {
		m, err := tx.Tenant(cl.tenant.ID).Membership(cl.person.ID)
		switch {
		case errors.Is(err, storage.ErrNotFound):
			return nil
		case err != nil:
			return err
		}
		isAdmin = m.Role == storage.RoleAdmin
		return nil
	})
	return cl, isAdmin, err
}

func approvalNotFound() error {
	return refused(http.StatusNotFound, "approval_not_found", "no approval request with that id that you may decide in this tenant")
}

// view builds the API's view of a request.
func (ap approvalsAPI) view(ctx context.Context, cl *call, a *storage.ApprovalRequest, texts []*string) (admin.ApprovalView, error) {
	c := ap.c
	person := admin.PersonName{ID: a.PersonID}
	var profile *admin.NamedRef
	conn := admin.ApprovalConnection{ID: a.ConnectionID}
	var env *admin.EnvironmentRef
	err := c.db.Read(ctx, func(tx storage.Tx) error {
		p, err := tx.Platform().GetPerson(a.PersonID)
		if err == nil {
			person.DisplayName = p.DisplayName
		} else if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		ts := tx.Tenant(cl.tenant.ID)
		if a.ProfileID != "" {
			profile = &admin.NamedRef{ID: a.ProfileID, Name: a.ProfileID}
			for _, ps := range []storage.PolicyStore{ts, tx.Platform().PlatformPolicy()} {
				if pr, err := ps.GetProfile(a.ProfileID); err == nil {
					profile.Name = pr.Name
					break
				}
			}
		}
		if cn, err := ts.GetConnection(a.ConnectionID); err == nil {
			conn.Name, conn.Host = nstr(cn.Name), nstr(cn.UpstreamURL)
		} else if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		all, err := tx.Platform().PlatformEnvironments()
		if err != nil {
			return err
		}
		env = admin.EnvironmentIndexOf(all).Ref(a.EnvironmentID)
		return nil
	})
	if err != nil {
		return admin.ApprovalView{}, err
	}
	word := a.PackID
	if ps := c.byID[a.PackID]; ps != nil {
		word = ps.pack.Command
	}
	return admin.ApprovalViewOf(a, admin.NamedRef{ID: cl.tenant.ID, Name: cl.tenant.Name}, person, profile, word, env, conn, texts), nil
}

// expireNow marks the tenant's requests past their deadline expired and
// removes their kept content.
func (ap approvalsAPI) expireNow(ctx context.Context, tenantID string) error {
	var expired []string
	err := ap.c.db.Write(ctx, func(tx storage.Tx) error {
		var err error
		expired, err = tx.Tenant(tenantID).ExpireApprovals(ap.c.now())
		return err
	})
	ap.c.dropContent(expired...)
	return err
}

func (ap approvalsAPI) ListApprovals(r *http.Request, state, before string, limit int) ([]admin.ApprovalView, error) {
	cl, isAdmin, err := ap.approver(r)
	if err != nil {
		return nil, err
	}
	if err := ap.expireNow(r.Context(), cl.tenant.ID); err != nil {
		return nil, err
	}
	f := storage.ApprovalFilter{State: state, Before: before, Limit: limit}
	if !isAdmin {
		f.PersonID = cl.person.ID
	}
	var rows []*storage.ApprovalRequest
	err = ap.c.db.Read(r.Context(), func(tx storage.Tx) error {
		var err error
		rows, err = tx.Tenant(cl.tenant.ID).ListApprovals(f)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]admin.ApprovalView, 0, len(rows))
	for _, a := range rows {
		v, err := ap.view(r.Context(), cl, a, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// get reads one request the caller may decide.
func (ap approvalsAPI) get(r *http.Request, cl *call, isAdmin bool, id string) (*storage.ApprovalRequest, error) {
	if !approvalIDRe.MatchString(id) {
		return nil, approvalNotFound()
	}
	var a *storage.ApprovalRequest
	err := ap.c.db.Read(r.Context(), func(tx storage.Tx) error {
		var err error
		a, err = tx.Tenant(cl.tenant.ID).GetApproval(id)
		return err
	})
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return nil, approvalNotFound()
	case err != nil:
		return nil, err
	case a.PersonID != cl.person.ID && !isAdmin:
		return nil, approvalNotFound()
	}
	return a, nil
}

func (ap approvalsAPI) GetApproval(r *http.Request, id string) (*admin.ApprovalView, error) {
	cl, isAdmin, err := ap.approver(r)
	if err != nil {
		return nil, err
	}
	if err := ap.expireNow(r.Context(), cl.tenant.ID); err != nil {
		return nil, err
	}
	a, err := ap.get(r, cl, isAdmin, id)
	if err != nil {
		return nil, err
	}
	var args []string
	var texts []*string
	if a.State == storage.ApprovalPending {
		// What the person reads is checked against the row's hashes first;
		// a request whose kept content changed is not shown as the request.
		if args, texts, err = ap.c.readKept(a); err != nil {
			return nil, keptRefusal(a.ID, err)
		}
	}
	v, err := ap.view(r.Context(), cl, a, texts)
	if err != nil {
		return nil, err
	}
	v.RequestArguments = args
	return &v, nil
}

func (ap approvalsAPI) DecideApproval(r *http.Request, id string, approve bool, reason string) (*admin.ApprovalView, error) {
	c := ap.c
	cl, isAdmin, err := ap.approver(r)
	if err != nil {
		return nil, err
	}
	if err := ap.expireNow(r.Context(), cl.tenant.ID); err != nil {
		return nil, err
	}
	cur, err := ap.get(r, cl, isAdmin, id)
	if err != nil {
		return nil, err
	}
	if approve && cur.State == storage.ApprovalPending {
		// Only what the person could read is approved: the kept arguments
		// and content must still match the request's hashes. A reject needs
		// neither.
		if _, _, err := c.readKept(cur); err != nil {
			return nil, keptRefusal(cur.ID, err)
		}
	}
	state, action := storage.ApprovalRejected, storage.ActionApprovalReject
	if approve {
		state, action = storage.ApprovalApproved, storage.ActionApprovalApprove
	}
	now := c.now()
	var after *storage.ApprovalRequest
	var notPending string
	err = c.db.Write(r.Context(), func(tx storage.Tx) error {
		after, notPending = nil, ""
		ts := tx.Tenant(cl.tenant.ID)
		before, err := ts.GetApproval(id)
		if err != nil {
			return err
		}
		if before.PersonID != cl.person.ID && !isAdmin {
			return approvalNotFound()
		}
		moved, err := ts.DecideApproval(id, state, cl.person.ID, reason, now, now.Add(approvalApprovedFor))
		if err != nil {
			return err
		}
		if !moved {
			notPending = before.State
			return nil
		}
		if after, err = ts.GetApproval(id); err != nil {
			return err
		}
		return ts.AppendAudit(approvalAudit(cl.person.ID, action, before, after, reason, now))
	})
	if err != nil {
		return nil, err
	}
	if notPending == storage.ApprovalPending {
		// Pending but past its deadline: the next read marks it expired.
		notPending = storage.ApprovalExpired
	}
	if notPending != "" {
		return nil, refused(http.StatusConflict, "approval_not_pending",
			fmt.Sprintf("approval request %s is %s, not pending; only a pending request can be approved or rejected", id, notPending))
	}
	// Decided: the kept text is no longer wanted.
	c.dropContent(id)
	v, err := ap.view(r.Context(), cl, after, nil)
	if err != nil {
		return nil, err
	}
	return &v, nil
}
