package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Approvals through the core (decision D153),
// on the wr fixture pack run by the fake backend: a write whose policy
// decision is an approval answers 125 and makes a pending request; a person
// approves it through /me/approvals; the same command run again uses it,
// once.

// wrPublish is a write with a dry-run flag (side_effect_free), appended to
// the wr grammar: a page update shaped like twg confluence content update.
const wrPublish = `  - path: confluence page publish
    summary: Publish a page body, with a dry run that changes nothing.
    operation: write
    risk: high
    cache_seconds: 0
    target:
      required: true
      from: [flag:site]
      secondary: {kind: page, required: true, from: [argument:id]}
    arguments:
      - {name: id, type: string, required: true, format: confluence-id, target: page}
    flags:
      - {long: --site, type: string, format: atlassian-site, target: site}
      - {long: --body, type: string, content: {max_bytes: 8192}}
      - {long: --dry-run, type: bool, side_effect_free: true}
`

// approvalIDPattern finds an approval id in a message.
var approvalIDPattern = regexp.MustCompile(`ap_[0-9A-HJKMNP-TV-Z]{26}`)

// newApprovalEnv starts a core with the wr pack (plus wrPublish) and its
// connection, and makes jira comment create and confluence page publish
// ready to run with approval: reviewed and enabled, an approval rule at the
// platform and an allow at the tenant naming each, the site written to at
// both, the platform's "*" ceilings for projects and pages, and the
// tenant's write entries for project ABC and page 12345.
func newApprovalEnv(t *testing.T, o wrOptions) *env {
	t.Helper()
	o.extraGrammar += wrPublish
	e := newWrEnv(t, o)
	e.packConnection("wr", wrHost, "")
	for _, path := range []string{"jira comment create", "confluence page publish"} {
		e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID(path)+"/review", map[string]string{})
		e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch(path), map[string]any{"enabled": true, "reason": reason("write in jira and confluence")})
		e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("approval", "wr", path))
		e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", path))
	}
	site := map[string]any{"pack_id": "wr", "target_kind": "site", "pattern": twgSite, "access": storage.AccessWrite, "reason": reason("write on the site")}
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", site)
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", site)
	for _, kind := range []string{"project", "page"} {
		e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", secondaryWriteBody("wr", kind, "*", twgSite))
	}
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", secondaryWriteBody("wr", "project", "ABC", twgSite))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", secondaryWriteBody("wr", "page", "12345", twgSite))
	return e
}

// comment runs wr jira comment create on an issue with a body, as alex.
func (e *env) comment(issue, body string) *wire.ExecResponse {
	e.t.Helper()
	return e.exec("wr", "jira", "comment", "create", issue, "--site", twgSite, "--body", body)
}

// approvalRows lists a tenant's approval requests, newest first.
func (e *env) approvalRows(tenantID string) []*storage.ApprovalRequest {
	e.t.Helper()
	var rows []*storage.ApprovalRequest
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		var err error
		rows, err = tx.Tenant(tenantID).ListApprovals(storage.ApprovalFilter{Limit: 1000})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

// approvalRow reads one approval request of alex's tenant.
func (e *env) approvalRow(id string) *storage.ApprovalRequest {
	e.t.Helper()
	for _, a := range e.approvalRows(e.tenant) {
		if a.ID == id {
			return a
		}
	}
	e.t.Fatalf("no approval request %s", id)
	return nil
}

// auditActions counts a tenant's audit events by action.
func (e *env) auditActions(tenantID string) map[string]int {
	e.t.Helper()
	out := map[string]int{}
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		evs, err := tx.Tenant(tenantID).ListAudit(storage.AuditFilter{Limit: 1000})
		for _, ev := range evs {
			out[ev.Action]++
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// pendingID checks a 125 answer and returns the approval id it names.
func pendingID(t *testing.T, step string, r *wire.ExecResponse) string {
	t.Helper()
	if r.ExitCode != wire.ExitApprovalPending || len(r.Stdout) != 0 || len(r.Messages) == 0 {
		t.Fatalf("%s: %s", step, brief(r))
	}
	id := approvalIDPattern.FindString(r.Messages[len(r.Messages)-1])
	if id == "" {
		t.Fatalf("%s: no approval id in %q", step, r.Messages)
	}
	return id
}

// apiIn sends an admin request as who with a tenant selected.
func (e *env) apiIn(who *LocalUser, tenantID, method, path string, body any) (int, string, []byte) {
	e.t.Helper()
	text := ""
	if body != nil {
		data, _ := json.Marshal(body)
		text = string(data)
	}
	resp, data := e.request(method, admin.Base+path, text, func(r *http.Request) {
		r.Header.Set(personHeader, who.ExternalID)
		r.Header.Set(wire.HeaderTenant, tenantID)
		if body == nil {
			r.Header.Del("Content-Type")
		}
	})
	var eb struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(data, &eb)
	return resp.StatusCode, eb.Error.Code, data
}

func approvalView(t *testing.T, data []byte) admin.ApprovalView {
	t.Helper()
	var v admin.ApprovalView
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	return v
}

// TestApprovalFlow (D153): a write that needs approval does not run: 125,
// empty output, the message naming the id and what to do, decision and
// source approval, a pending request with the content's hash (its text kept
// for the person under approvals/<id>/) and an approval.request event. The
// same command again reuses the request. Approved through the API (the
// kept text removed, approval.approve), the rerun runs once with the
// approval's id on its execution; a third run is a new request; a changed
// body is a new request; the simulator decides approval and writes nothing.
func TestApprovalFlow(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	r := e.comment("ABC-1", "Hello there.")
	id := pendingID(t, "first run", r)
	rec := e.lastRecord()
	want := "approval pending " + id + ": wr jira comment create on project ABC needs a person's approval; ask them to run tg approve " + id +
		" in their own terminal, then run exactly the same command again (same files, same contents) within 15 minutes"
	if messages(r) != want {
		t.Errorf("message %q\nwant %q", messages(r), want)
	}
	if rec.Decision != execlog.Approval || rec.DecisionSource != execlog.SourceApproval || rec.Status != execlog.StatusNotRun ||
		rec.ApprovalID != "" || rec.ExitCode != wire.ExitApprovalPending || !strings.Contains(rec.DecisionReason, id) {
		t.Errorf("record %s %s %q status %s approval %q", rec.Decision, rec.DecisionSource, rec.DecisionReason, rec.Status, rec.ApprovalID)
	}
	a := e.approvalRow(id)
	if a.State != storage.ApprovalPending || a.RequestHash != rec.RequestHash || a.ConnectionID != rec.ConnectionID ||
		a.BackendVersionID != rec.BackendVersionID || a.PersonID != e.core.LocalPerson().ID || len(a.Content) != 1 ||
		a.Content[0].Flag != "--body" || a.Content[0].Bytes != len("Hello there.") || a.SecondaryTarget != "ABC" || a.RuleID == "" ||
		!a.ExpiresAt.After(a.CreatedAt.Add(59*time.Minute)) || strings.Contains(strings.Join(a.Arguments, " "), "Hello") {
		t.Errorf("request %+v", a)
	}
	kept := filepath.Join(e.dir, "approvals", id, "content-0.txt")
	if data, err := os.ReadFile(kept); err != nil || string(data) != "Hello there." {
		t.Errorf("kept content %q %v", data, err)
	}
	if n := e.auditActions(e.tenant)[storage.ActionApprovalRequest]; n != 1 {
		t.Errorf("%d approval.request events", n)
	}

	// The same command again: the same request.
	if again := pendingID(t, "second run", e.comment("ABC-1", "Hello there.")); again != id {
		t.Errorf("the same command made a new request %s", again)
	}
	if n := len(e.approvalRows(e.tenant)); n != 1 {
		t.Errorf("%d requests after the same command twice", n)
	}

	// The person reads it, with the text, and approves it.
	v := approvalView(t, e.apiOK(alex, http.StatusOK, "GET", "/me/approvals/"+id, nil))
	if v.State != storage.ApprovalPending || len(v.Content) != 1 || v.Content[0].Text == nil || *v.Content[0].Text != "Hello there." ||
		v.Connection.Host == nil || *v.Connection.Host != wrHost || v.Command != "wr" {
		t.Errorf("view %+v", v)
	}
	var page struct {
		Items []admin.ApprovalView `json:"items"`
	}
	if err := json.Unmarshal(e.apiOK(alex, http.StatusOK, "GET", "/me/approvals?state=pending", nil), &page); err != nil || len(page.Items) != 1 ||
		page.Items[0].ID != id || page.Items[0].Content[0].Text != nil {
		t.Errorf("list %+v %v", page, err)
	}
	v = approvalView(t, e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/approve", map[string]string{}))
	if v.State != storage.ApprovalApproved || v.DecidedBy == nil || !v.ExpiresAt.Before(time.Now().Add(16*time.Minute)) {
		t.Errorf("approved %+v", v)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "approvals", id)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the kept content is still there: %v", err)
	}
	e.apiCode(alex, http.StatusConflict, "approval_not_pending", "POST", "/me/approvals/"+id+"/approve", map[string]string{})

	// The rerun runs, once.
	r = e.comment("ABC-1", "Hello there.")
	rec = e.lastRecord()
	if r.ExitCode != 0 || rec.Decision != execlog.Allow || rec.Status != execlog.StatusOK || rec.ApprovalID != id {
		t.Fatalf("rerun: %s; %s %q approval %q", brief(r), rec.Decision, rec.DecisionReason, rec.ApprovalID)
	}
	if a := e.approvalRow(id); a.State != storage.ApprovalUsed || a.ExecutionID != rec.ID || a.UsedAt == nil {
		t.Errorf("after the run %+v", a)
	}
	third := pendingID(t, "used twice", e.comment("ABC-1", "Hello there."))
	if third == id {
		t.Error("a used approval was used again")
	}
	// A changed body is another request.
	changed := pendingID(t, "changed content", e.comment("ABC-1", "Hello there!"))
	if changed == third || changed == id {
		t.Errorf("a changed body reused %s", changed)
	}
	if n := e.auditActions(e.tenant); n[storage.ActionApprovalRequest] != 3 || n[storage.ActionApprovalApprove] != 1 {
		t.Errorf("audit %v", n)
	}

	// The simulator says approval, runs nothing and writes nothing.
	rows, execs := len(e.approvalRows(e.tenant)), len(e.records())
	res := e.simulate(alex, e.tenant, admin.SimulateInput{Args: []string{"wr", "jira", "comment", "create", "ABC-2", "--site", twgSite, "--body", "x"}})
	if res.Decision != execlog.Approval || res.DecisionSource != execlog.SourceApproval || res.WouldRun || res.ExitCode != wire.ExitApprovalPending {
		t.Errorf("simulator %+v", res)
	}
	if len(e.approvalRows(e.tenant)) != rows || len(e.records()) != execs {
		t.Error("the simulator wrote a request or an execution")
	}
	// Help and the catalog say it needs approval.
	if help := e.call(wire.PathHelp, []string{"wr"}, nil); !strings.Contains(string(help.Stdout), "(needs approval)") {
		t.Errorf("help %q", help.Stdout)
	}
	if help := e.call(wire.PathHelp, []string{"wr", "jira", "comment", "create"}, nil); !strings.Contains(string(help.Stdout), "Needs approval: ") {
		t.Errorf("help on the command %q", help.Stdout)
	}
	var cat struct {
		Items []admin.CatalogItem `json:"items"`
	}
	if err := json.Unmarshal(e.apiOK(alex, http.StatusOK, "GET", "/me/catalog?pack_id=wr", nil), &cat); err != nil {
		t.Fatal(err)
	}
	for _, it := range cat.Items {
		if (it.Path == "jira comment create") != it.NeedsApproval && it.Path != "confluence page publish" {
			t.Errorf("catalog %s needs_approval %t", it.Path, it.NeedsApproval)
		}
	}
}

// TestApprovalDeciders (D153): only the requester and an administrator of
// the tenant may read or decide a request; another person, a member who is
// not an administrator, the same person in another tenant and a scope token
// cannot. A rejection needs a reason, the request never runs, and the
// rerun is a new request.
func TestApprovalDeciders(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	id := pendingID(t, "first run", e.comment("ABC-1", "Please review."))
	blairP, blairTenant := e.addPerson(blair)

	// Another person, in their own tenant, and as a member of alex's.
	e.apiCode(blair, http.StatusNotFound, "approval_not_found", "GET", "/me/approvals/"+id, nil)
	e.apiCode(blair, http.StatusNotFound, "approval_not_found", "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).AddMembership(&storage.Membership{PersonID: blairP.ID, Role: storage.RoleMember, Since: time.Now()})
	})
	if status, code, _ := e.apiIn(blair, e.tenant, "POST", "/me/approvals/"+id+"/approve", map[string]string{}); status != http.StatusNotFound || code != "approval_not_found" {
		t.Errorf("a member who is not an administrator: %d %s", status, code)
	}
	var page struct {
		Items []admin.ApprovalView `json:"items"`
	}
	_, _, data := e.apiIn(blair, e.tenant, "GET", "/me/approvals", nil)
	if err := json.Unmarshal(data, &page); err != nil || len(page.Items) != 0 {
		t.Errorf("a member lists %s %v", data, err)
	}
	// Alex in another tenant: not there.
	team := e.addTenant("team-approvals", map[string]string{e.core.LocalPerson().ID: storage.RoleAdmin})
	if status, code, _ := e.apiIn(alex, team, "GET", "/me/approvals/"+id, nil); status != http.StatusNotFound || code != "approval_not_found" {
		t.Errorf("another tenant: %d %s", status, code)
	}
	// A scope token, whatever it was made for.
	e.wrReadyToWrite()
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"wr mr list"}, nil))
	for _, c := range []struct{ method, path string }{{"GET", "/me/approvals"}, {"GET", "/me/approvals/" + id}, {"POST", "/me/approvals/" + id + "/approve"}} {
		var body any
		if c.method == "POST" {
			body = map[string]string{}
		}
		if status, code, _ := e.apiAs(sc.Token, c.method, c.path, body); status != http.StatusForbidden || code != "scope_forbidden" {
			t.Errorf("a scope token %s %s: %d %s", c.method, c.path, status, code)
		}
	}
	if a := e.approvalRow(id); a.State != storage.ApprovalPending {
		t.Fatalf("decided by someone who may not: %+v", a)
	}
	_ = blairTenant

	// A reason is required to reject; then the request is rejected and the
	// rerun is a new one.
	e.apiCode(alex, http.StatusUnprocessableEntity, "reason_required", "POST", "/me/approvals/"+id+"/reject", map[string]string{})
	e.apiCode(alex, http.StatusUnprocessableEntity, "invalid_reason", "POST", "/me/approvals/"+id+"/reject", map[string]string{"reason": "not\nthis one"})
	v := approvalView(t, e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/reject", map[string]string{"reason": reason("not this one")}))
	if v.State != storage.ApprovalRejected || v.Reason == nil {
		t.Errorf("rejected %+v", v)
	}
	if again := pendingID(t, "after the rejection", e.comment("ABC-1", "Please review.")); again == id {
		t.Error("a rejected request was reused")
	}

	// An administrator of the tenant approves another person's request.
	e.write(func(tx storage.Tx) error { return tx.Tenant(e.tenant).SetMembershipRole(blairP.ID, storage.RoleAdmin) })
	next := e.approvalRows(e.tenant)[0].ID
	if status, code, data := e.apiIn(blair, e.tenant, "POST", "/me/approvals/"+next+"/approve", map[string]string{}); status != http.StatusOK {
		t.Fatalf("a tenant administrator: %d %s %s", status, code, data)
	}
	if a := e.approvalRow(next); a.State != storage.ApprovalApproved || a.DecidedBy != blairP.ID {
		t.Errorf("approved by the administrator %+v", a)
	}
	if n := e.auditActions(e.tenant); n[storage.ActionApprovalReject] != 1 || n[storage.ActionApprovalApprove] != 1 {
		t.Errorf("audit %v", n)
	}
}

// TestApprovalExpiry (D153): a pending request cannot be approved after 60
// minutes, and an approved one does not run after 15: the rerun is a new
// request and the old one is expired, its kept content removed.
func TestApprovalExpiry(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	now := time.Now()
	e.core.SetClock(func() time.Time { return now })
	id := pendingID(t, "first run", e.comment("ABC-1", "Expires."))
	now = now.Add(61 * time.Minute)
	e.apiCode(alex, http.StatusConflict, "approval_not_pending", "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	if a := e.approvalRow(id); a.State != storage.ApprovalExpired {
		t.Errorf("after an hour %+v", a)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "approvals", id)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an expired request's content is still kept: %v", err)
	}
	second := pendingID(t, "after expiry", e.comment("ABC-1", "Expires."))
	if second == id {
		t.Fatal("an expired request was reused")
	}
	e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+second+"/approve", map[string]string{})
	now = now.Add(16 * time.Minute)
	third := pendingID(t, "approved too long ago", e.comment("ABC-1", "Expires."))
	if third == second {
		t.Error("an approval past its 15 minutes was used")
	}
	if a := e.approvalRow(second); a.State != storage.ApprovalExpired {
		t.Errorf("the approved request %+v", a)
	}
}

// TestApprovalBinding (D153): an approval is bound to the connection: with
// the connection replaced by another (same host, same pin), the rerun is a
// new request and the approval stays unused. A deny rule beats the
// approval rule (121, nothing made), whatever is approved.
func TestApprovalBinding(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	id := pendingID(t, "first run", e.comment("ABC-1", "Bound."))
	e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	old := e.lastRecord().ConnectionID
	e.write(func(tx storage.Tx) error {
		ts := tx.Tenant(e.tenant)
		c, err := ts.GetConnection(old)
		if err != nil {
			return err
		}
		c.Status = storage.StatusDisabled
		return ts.UpdateConnection(c)
	})
	e.packConnection("wr", wrHost, "")
	if other := pendingID(t, "another connection", e.comment("ABC-1", "Bound.")); other == id {
		t.Error("the approval was used on another connection")
	}
	if a := e.approvalRow(id); a.State != storage.ApprovalApproved {
		t.Errorf("the approval %+v", a)
	}

	// Deny beats approval: nothing is made and nothing runs.
	before := len(e.approvalRows(e.tenant))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("deny", "wr", "jira *"))
	r := e.comment("ABC-1", "Bound.")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitDenied || rec.DecisionSource != execlog.SourcePolicy || len(e.approvalRows(e.tenant)) != before {
		t.Errorf("deny: %s; %s %q", brief(r), rec.DecisionSource, rec.DecisionReason)
	}
}

// TestApprovalLayers (D153): a tenant's approval rule under the platform's
// allow makes the write need approval; an approval rule with "*" matches no
// write (the platform then grants nothing: 121); a read beside an approval
// rule runs without one.
func TestApprovalLayers(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{})
	e.packConnection("wr", wrHost, "")
	e.wrSecondaryReady()
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", secondaryWriteBody("wr", "project", "ABC", twgSite))
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", secondaryWriteBody("wr", "project", "*", twgSite))
	// Plain allows at both: it runs, and makes no request.
	if r := e.comment("ABC-1", "Plain."); r.ExitCode != 0 {
		t.Fatalf("plain allow: %s", brief(r))
	}
	if n := len(e.approvalRows(e.tenant)); n != 0 {
		t.Errorf("a plain allow made %d requests", n)
	}
	// The tenant adds an approval rule: the platform's allow does not lift it.
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("approval", "wr", "jira comment create"))
	pendingID(t, "tenant approval", e.comment("ABC-1", "Layered."))

	// An approval with "*" at the platform, and no exact platform rule.
	f := newWrEnv(t, wrOptions{})
	f.packConnection("wr", wrHost, "")
	f.wrReadyToWrite()
	f.apiOK(alex, http.StatusOK, "POST", "/commands/"+f.wrCommandID("jira comment create")+"/review", map[string]string{})
	f.apiOK(alex, http.StatusOK, "PUT", f.wrSwitch("jira comment create"), map[string]any{"enabled": true, "reason": reason("comments")})
	var d admin.PolicyDetailView
	if err := json.Unmarshal(f.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("approval", "wr", "*")), &d); err != nil ||
		len(d.Warnings) != 1 || d.Warnings[0].Code != "inert" {
		t.Errorf("a star approval rule: warnings %+v %v", d.Warnings, err)
	}
	f.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+f.tenant+"/policy/rules", ruleBody("allow", "wr", "jira comment create"))
	site := map[string]any{"pack_id": "wr", "target_kind": "site", "pattern": twgSite, "access": storage.AccessWrite, "reason": reason("site")}
	f.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", site)
	f.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+f.tenant+"/policy/whitelist", site)
	f.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", secondaryWriteBody("wr", "project", "*", twgSite))
	f.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+f.tenant+"/policy/whitelist", secondaryWriteBody("wr", "project", "ABC", twgSite))
	r := f.comment("ABC-1", "Star.")
	rec := f.lastRecord()
	if r.ExitCode != wire.ExitDenied || !strings.Contains(rec.DecisionReason, "the platform policy does not allow") || len(f.approvalRows(f.tenant)) != 0 {
		t.Errorf("a star approval: %s; %q", brief(r), rec.DecisionReason)
	}
	// An approval rule on a read is inert: the read runs under "wr *".
	if err := json.Unmarshal(f.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("approval", "wr", "mr list")), &d); err != nil ||
		len(d.Warnings) != 1 || d.Warnings[0].Code != "inert" {
		t.Errorf("an approval rule on a read: warnings %+v %v", d.Warnings, err)
	}
	if r := f.exec("wr", "mr", "list", "-R", "group/project"); r.ExitCode != 0 {
		t.Errorf("the read: %s", brief(r))
	}
	// An exact approval rule on a write gives no warning.
	var exact admin.PolicyDetailView
	if err := json.Unmarshal(f.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("approval", "wr", "jira comment create")), &exact); err != nil || len(exact.Warnings) != 0 {
		t.Errorf("an exact approval rule: warnings %+v %v", exact.Warnings, err)
	}
	pendingID(t, "exact platform approval", f.comment("ABC-1", "Star."))
}

// TestApprovalProduction (D144): an approval rule with no environment list
// does not match a write in a production environment (121); one that names
// the environment does (125).
func TestApprovalProduction(t *testing.T) {
	t.Parallel()
	e := newWrEnv(t, wrOptions{envs: true, extraGrammar: wrPublish})
	prod := e.envID(e.tenant, "prod")
	e.packConnection("wr", wrHost, prod)
	path := "jira comment create"
	e.apiOK(alex, http.StatusOK, "POST", "/commands/"+e.wrCommandID(path)+"/review", map[string]string{})
	e.apiOK(alex, http.StatusOK, "PUT", e.wrSwitch(path), map[string]any{"enabled": true, "reason": reason("comments in prod")})
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("approval", "wr", path))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("allow", "wr", path, "environment_id", "prod"))
	site := map[string]any{"pack_id": "wr", "target_kind": "site", "pattern": twgSite, "access": storage.AccessWrite, "reason": reason("site")}
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", site)
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", site)
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/whitelist", secondaryWriteBody("wr", "project", "*", twgSite))
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/whitelist", secondaryWriteBody("wr", "project", "ABC", twgSite))
	run := func() *wire.ExecResponse {
		return e.runIn("prod", "wr", "jira", "comment", "create", "ABC-1", "--site", twgSite)
	}
	if r := run(); r.ExitCode != wire.ExitDenied || !strings.Contains(e.lastRecord().DecisionReason, "the platform policy does not allow") {
		t.Errorf("an unlisted approval in production: %s; %q", brief(r), e.lastRecord().DecisionReason)
	}
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("approval", "wr", path, "environment_id", "prod"))
	pendingID(t, "a listed approval in production", run())
}

// TestApprovalDryRun (D153, W4): a write that gives a flag its pack marks
// side_effect_free needs no approval and runs, its execution saying
// dry_run; without the flag it needs approval; --dry-run=false is no dry
// run.
func TestApprovalDryRun(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	publish := func(extra ...string) *wire.ExecResponse {
		return e.exec(append([]string{"wr", "confluence", "page", "publish", "12345", "--site", twgSite, "--body", "<p>x</p>"}, extra...)...)
	}
	r := publish("--dry-run")
	rec := e.lastRecord()
	if r.ExitCode != 0 || !rec.DryRun || rec.ApprovalID != "" || rec.Decision != execlog.Allow || len(e.approvalRows(e.tenant)) != 0 {
		t.Fatalf("a dry run: %s; dry %t approval %q %s", brief(r), rec.DryRun, rec.ApprovalID, rec.Decision)
	}
	pendingID(t, "without the dry run", publish())
	if rec := e.lastRecord(); rec.DryRun {
		t.Error("a write without the flag says dry_run")
	}
	pendingID(t, "dry run false", publish("--dry-run=false"))
}

// TestApprovalPendingCap (D153): a person has at most 20 requests pending
// in a tenant; the 21st is refused (122, source approval), and makes none.
func TestApprovalPendingCap(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	for i := 0; i < maxPendingApprovals; i++ {
		pendingID(t, fmt.Sprintf("request %d", i+1), e.comment("ABC-1", fmt.Sprintf("Body %d.", i)))
	}
	r := e.comment("ABC-1", "One too many.")
	rec := e.lastRecord()
	if r.ExitCode != wire.ExitLimited || rec.Decision != execlog.Limited || rec.DecisionSource != execlog.SourceApproval || !strings.Contains(messages(r), "20 requests waiting") {
		t.Errorf("the 21st: %s; %s %s %q", brief(r), rec.Decision, rec.DecisionSource, rec.DecisionReason)
	}
	if n := len(e.approvalRows(e.tenant)); n != maxPendingApprovals {
		t.Errorf("%d requests", n)
	}
	entries, err := os.ReadDir(filepath.Join(e.dir, "approvals"))
	if err != nil || len(entries) != maxPendingApprovals {
		t.Errorf("kept content folders %d %v", len(entries), err)
	}
}

// TestPlainAllowMakesNoApproval (D147): glab mr create from the real glab
// pack, under its plain exact allows, runs and never makes an approval
// request.
func TestPlainAllowMakesNoApproval(t *testing.T) {
	t.Parallel()
	e, _ := newGlabWriteEnv(t, "gitlab.example.test")
	r := e.exec("glab", "mr", "create", "-R", "group/project", "-t", "Fix the parser", "-s", "feature/x")
	rec := e.lastRecord()
	if r.ExitCode != 0 || rec.Decision != execlog.Allow || rec.ApprovalID != "" || rec.DryRun {
		t.Fatalf("glab mr create: %s; %s %q", brief(r), rec.Decision, rec.DecisionReason)
	}
	if n := len(e.approvalRows(e.tenant)); n != 0 {
		t.Errorf("a plain allow made %d approval requests", n)
	}
}

// TestApprovalGivenBack (D153): when the backend never starts, the approval
// the run used goes back to approved and the execution names none; the
// next run uses it. A plan that needs approval and has none never runs.
func TestApprovalGivenBack(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	args := []string{"wr", "jira", "comment", "create", "ABC-1", "--site", twgSite, "--body", "Given back."}
	id := pendingID(t, "first run", e.exec(args...))
	e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	ctx := context.Background()
	plan := func() (*plan, *execlog.Record, *wire.ExecResponse) {
		t.Helper()
		rec := &execlog.Record{ID: execlog.NewID(), Status: execlog.StatusNotRun}
		resp := &wire.ExecResponse{}
		pl, _, err := e.core.decide(ctx, &wire.ExecRequest{Args: args}, rec, resp, &authInfo{personID: e.core.LocalPerson().ID})
		if err != nil || pl == nil || pl.approval == nil {
			t.Fatalf("decide: %v %+v %s", err, pl, brief(resp))
		}
		return pl, rec, resp
	}
	// No approval to use: run refuses it.
	pl, rec, resp := plan()
	e.core.run(ctx, pl, rec, resp)
	if resp.ExitCode != wire.ExitGatewayError || rec.ApprovalID != "" {
		t.Errorf("a plan with no approval: %s", brief(resp))
	}
	// The backend cannot start: given back.
	pl, rec, resp = plan()
	if pl.approvalID = e.core.approvalStep(ctx, pl, rec, resp, true); pl.approvalID != id {
		t.Fatalf("the approval step found %q: %s", pl.approvalID, brief(resp))
	}
	pl.exe = filepath.Join(t.TempDir(), "missing-backend.exe")
	e.core.run(ctx, pl, rec, resp)
	if resp.ExitCode != wire.ExitGatewayError || rec.ApprovalID != "" {
		t.Errorf("a backend that cannot start: %s, approval %q", brief(resp), rec.ApprovalID)
	}
	if a := e.approvalRow(id); a.State != storage.ApprovalApproved || a.ExecutionID != "" || a.UsedAt != nil {
		t.Errorf("not given back: %+v", a)
	}
	// The next run uses it.
	if r := e.exec(args...); r.ExitCode != 0 || e.lastRecord().ApprovalID != id {
		t.Errorf("the rerun: %s", brief(r))
	}
}

// TestApprovalBoundToTheCaller (D153, threat model C30): with alex's
// request approved, the same command run by another person of the tenant,
// under a profile, in another environment, or after the connection's pin
// moved, never runs on it: each makes a new pending request (125), and
// alex's approval stays approved and unused.
func TestApprovalBoundToTheCaller(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{envs: true})
	dev, sit := e.envID(e.tenant, "dev"), e.envID(e.tenant, "sit")
	devConn := e.packConnection("wr", wrHost, dev)
	e.packConnection("wr", wrHost, sit)
	args := []string{"wr", "jira", "comment", "create", "ABC-1", "--site", twgSite, "--body", "Bound to the caller."}
	run := func(who *LocalUser, req wire.ExecRequest) *wire.ExecResponse {
		t.Helper()
		req.Args = args
		return e.callAs(who, wire.PathExec, req)
	}
	id := pendingID(t, "alex in dev", run(nil, wire.ExecRequest{Env: "dev"}))
	e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	unused := func(step string) {
		t.Helper()
		if a := e.approvalRow(id); a.State != storage.ApprovalApproved || a.ExecutionID != "" {
			t.Fatalf("%s: the approval was used: %+v", step, a)
		}
	}
	other := func(step string, r *wire.ExecResponse) {
		t.Helper()
		if got := pendingID(t, step, r); got == id {
			t.Errorf("%s: alex's request was reused", step)
		}
		unused(step)
	}

	// Another person of the tenant.
	blairP, _ := e.addPerson(blair)
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(e.tenant).AddMembership(&storage.Membership{PersonID: blairP.ID, Role: storage.RoleMember, Since: time.Now()})
	})
	other("another person", run(blair, wire.ExecRequest{Env: "dev", Tenant: e.tenant}))
	// Another environment.
	other("another environment", run(nil, wire.ExecRequest{Env: "sit"}))
	// A profile of the tenant, allowed and whitelisted for the write.
	tp := "/tenants/" + e.tenant
	e.apiOK(alex, http.StatusCreated, "POST", tp+"/profiles", map[string]string{"name": "writers", "reason": reason("a profile that writes")})
	e.apiOK(alex, http.StatusCreated, "POST", tp+"/policy/rules", ruleBody("allow", "wr", "jira comment create", "subject_kind", "profile", "subject_id", "writers"))
	site := map[string]any{"pack_id": "wr", "target_kind": "site", "pattern": twgSite, "access": storage.AccessWrite, "subject_kind": "profile",
		"subject_id": "writers", "reason": reason("the profile writes on the site")}
	e.apiOK(alex, http.StatusCreated, "POST", tp+"/policy/whitelist", site)
	e.apiOK(alex, http.StatusCreated, "POST", tp+"/policy/whitelist", secondaryWriteBody("wr", "project", "ABC", twgSite, "subject_kind", "profile", "subject_id", "writers"))
	other("a profile", run(nil, wire.ExecRequest{Env: "dev", Profile: "writers"}))
	// A moved pin: the dev connection pinned to a store version of the same
	// program, which runs.
	pv := e.core.byID["wr"].view()
	moved := &storage.BackendVersion{ID: ids.New(), PackID: "wr", Version: "1.9.9", Origin: storage.OriginStore, InstallPath: pv.exe, Status: storage.VersionInstalled}
	e.write(func(tx storage.Tx) error {
		if err := tx.Platform().InsertBackendVersion(moved); err != nil {
			return err
		}
		c, err := tx.Tenant(e.tenant).GetConnection(devConn.ID)
		if err != nil {
			return err
		}
		c.BackendVersionID = moved.ID
		return tx.Tenant(e.tenant).UpdateConnection(c)
	})
	other("a moved pin", run(nil, wire.ExecRequest{Env: "dev"}))
	if rec := e.lastRecord(); rec.BackendVersionID != moved.ID {
		t.Errorf("the moved pin was not the one decided on: %s", rec.BackendVersionID)
	}
}

// TestApprovalConcurrentRuns (D153): two runs of the same command at once on
// one approval: one runs and uses it, the other is a new pending request.
func TestApprovalConcurrentRuns(t *testing.T) {
	e := newApprovalEnv(t, wrOptions{})
	args := []string{"wr", "jira", "comment", "create", "ABC-1", "--site", twgSite, "--body", "Twice at once."}
	id := pendingID(t, "first run", e.exec(args...))
	e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	results := make(chan *wire.ExecResponse, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			body, _ := json.Marshal(wire.ExecRequest{Args: args})
			resp, data := e.request(http.MethodPost, wire.PathExec, string(body), nil)
			out := &wire.ExecResponse{ExitCode: -1}
			if resp.StatusCode == http.StatusOK {
				_ = json.Unmarshal(data, out)
			}
			results <- out
		}()
	}
	close(start)
	codes := map[int]int{}
	for i := 0; i < 2; i++ {
		codes[(<-results).ExitCode]++
	}
	if codes[0] != 1 || codes[wire.ExitApprovalPending] != 1 {
		t.Fatalf("exit codes %v, want one 0 and one 125", codes)
	}
	used := 0
	for _, rec := range e.records() {
		if rec.ApprovalID == id {
			used++
		}
	}
	if a := e.approvalRow(id); a.State != storage.ApprovalUsed || used != 1 {
		t.Errorf("the approval %+v, used by %d runs", a, used)
	}
	if n := len(e.approvalRows(e.tenant)); n != 2 {
		t.Errorf("%d requests, want the used one and one new", n)
	}
}

// TestApprovalKeptChecked (D153): what the person reads is checked against
// the request's hashes. The clear arguments come with a pending request; a
// changed content text or argument document makes the request unreadable
// and unapprovable (409 approval_content_changed, nothing marked), and it
// can still be rejected.
func TestApprovalKeptChecked(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	id := pendingID(t, "first run", e.comment("ABC-1", "Checked text."))
	v := approvalView(t, e.apiOK(alex, http.StatusOK, "GET", "/me/approvals/"+id, nil))
	want := []string{"jira", "comment", "create", "ABC-1", "--site", twgSite, "--body", "Checked text."}
	if !slices.Equal(v.RequestArguments, want) {
		t.Errorf("request arguments %q, want %q", v.RequestArguments, want)
	}
	if rec := e.lastRecord(); slices.Contains(rec.Arguments, "Checked text.") {
		t.Errorf("the execution log holds the text: %q", rec.Arguments)
	}
	dir := filepath.Join(e.dir, "approvals", id)
	for _, c := range []struct{ file, text string }{
		{"content-0.txt", "Checked text!"},
		{"request.json", strings.Replace(mustReadFile(t, filepath.Join(dir, "request.json")), "ABC-1", "ABC-2", 1)},
	} {
		before := mustReadFile(t, filepath.Join(dir, c.file))
		if err := os.WriteFile(filepath.Join(dir, c.file), []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		e.apiCode(alex, http.StatusConflict, "approval_content_changed", "GET", "/me/approvals/"+id, nil)
		e.apiCode(alex, http.StatusConflict, "approval_content_changed", "POST", "/me/approvals/"+id+"/approve", map[string]string{})
		if a := e.approvalRow(id); a.State != storage.ApprovalPending || a.DecidedAt != nil {
			t.Fatalf("%s changed: the request was marked: %+v", c.file, a)
		}
		if err := os.WriteFile(filepath.Join(dir, c.file), []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Removed: the same.
	if err := os.Remove(filepath.Join(dir, "content-0.txt")); err != nil {
		t.Fatal(err)
	}
	e.apiCode(alex, http.StatusConflict, "approval_content_changed", "POST", "/me/approvals/"+id+"/approve", map[string]string{})
	// It can be rejected.
	e.apiOK(alex, http.StatusOK, "POST", "/me/approvals/"+id+"/reject", map[string]string{"reason": reason("its kept text changed")})
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestApprovalSweptOnTimer (D153): the serve loop's sweep marks a pending
// request past its deadline expired and removes its kept content, though
// nobody reads it again; it runs at most once a minute.
func TestApprovalSweptOnTimer(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	now := time.Now()
	e.core.SetClock(func() time.Time { return now })
	id := pendingID(t, "first run", e.comment("ABC-1", "Swept."))
	dir := filepath.Join(e.dir, "approvals", id)
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(dir, old, old); err != nil {
		t.Fatal(err)
	}
	now = now.Add(61 * time.Minute)
	e.core.approvalSweptAt.Store(0)
	e.core.sweepApprovalsEvery(context.Background(), time.Now())
	if a := e.approvalRow(id); a.State != storage.ApprovalExpired {
		t.Errorf("after the sweep %+v", a)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the expired request's content is still kept: %v", err)
	}
	// Within the minute, a second sweep does nothing.
	second := pendingID(t, "second run", e.comment("ABC-1", "Swept again."))
	now = now.Add(61 * time.Minute)
	e.core.sweepApprovalsEvery(context.Background(), time.Now())
	if a := e.approvalRow(second); a.State != storage.ApprovalPending {
		t.Errorf("a sweep within the minute ran: %+v", a)
	}
}

// TestApprovalRulesBundle (D153): an export leaves the tenant's approval
// rules out and counts them, so its text is the text of the same policy
// without them (the version number aside); an import plan lists each as
// kept (never removed), and the import (a team file, and one with a
// personal file) carries it into the new version unchanged, after the
// files' rules, and counts it in its audit summary; the platform's policy
// is not touched. A kept approval rule whose fill disagrees with a file's
// rule for a command both cover stops the import.
func TestApprovalRulesBundle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	tp := "/tenants/" + e.tenant + "/policy/rules"
	plain := e.exportBundle(alex, e.tenant, "")
	if plain.ApprovalRulesSkipped != 0 {
		t.Fatalf("export with no approval rules %+v", plain)
	}
	n := e.current(e.tenant).Version.Number
	e.apiOK(alex, http.StatusCreated, "POST", tp, ruleBody("approval", "fake", "push"))
	e.apiOK(alex, http.StatusCreated, "POST", "/platform/policy/rules", ruleBody("approval", "fake", "push"))
	platformBefore := e.current("")
	with := e.exportBundle(alex, e.tenant, "")
	versionLine := func(v int) string { return fmt.Sprintf("\nversion: %d\n", v) }
	if with.ApprovalRulesSkipped != 1 || with.Version != n+1 || strings.Contains(with.Bundle, "approval") ||
		strings.Replace(with.Bundle, versionLine(n+1), versionLine(n), 1) != plain.Bundle {
		t.Fatalf("export with an approval rule: skipped %d, version %d\n%s", with.ApprovalRulesSkipped, with.Version, with.Bundle)
	}
	approvals := func(set *storage.PolicySet) []string {
		var out []string
		for i, r := range set.Rules {
			if r.Effect == storage.EffectApproval {
				out = append(out, fmt.Sprintf("%d/%d %s %s %s %v", i+1, len(set.Rules), r.SubjectKind, r.PackID, r.CommandPattern, r.EnvironmentIDs))
			}
		}
		return out
	}
	want := approvals(e.current(e.tenant))
	plan := e.planBundle(alex, e.tenant, plain.Bundle)
	if len(plan.Rules.ApprovalKept) != 1 || len(plan.Rules.Removed) != 0 || plan.Rules.ApprovalKept[0].Effect != storage.EffectApproval ||
		plan.Rules.ApprovalKept[0].ID == nil || plan.Rules.ApprovalKept[0].Source != nil || plan.Rules.ApprovalKept[0].Message == nil ||
		*plan.Rules.ApprovalKept[0].Message != "kept: approval rules are not managed by bundles" {
		t.Fatalf("plan rules %+v", plan.Rules)
	}
	before := len(e.tenantAudit(e.tenant))
	imp := e.importBundle(alex, e.tenant, plain.Bundle, plan)
	if len(imp.Plan.Rules.ApprovalKept) != 1 {
		t.Errorf("import plan %+v", imp.Plan.Rules)
	}
	if got := approvals(e.current(e.tenant)); len(got) != 1 || len(want) != 1 || got[0] != want[0] {
		t.Errorf("approval rules after the import %v, want %v (last, after the file's rules)", got, want)
	}
	summary := ""
	for _, ev := range e.tenantAudit(e.tenant)[:len(e.tenantAudit(e.tenant))-before] {
		if ev.Action == storage.ActionPolicyBundleImport {
			summary = string(ev.After)
		}
	}
	if !strings.Contains(summary, `"approval_rules_kept":1`) {
		t.Errorf("import summary %s", summary)
	}
	if p := e.current(""); p.Version.ID != platformBefore.Version.ID {
		t.Errorf("the platform's policy changed: %+v", p.Version)
	}
	// A personal file's import keeps it too.
	local := "schema: tg-team-policy/v1\nname: mine\nversion: 1\nwhitelist:\n  - subject:\n      kind: tenant\n    pack: fake\n    target_kind: repository\n    pattern: p/q\n"
	var lp admin.BundlePlanView
	_ = json.Unmarshal(e.apiOK(alex, http.StatusOK, "POST", "/tenants/"+e.tenant+"/policy/import-plan", map[string]string{"bundle": plain.Bundle, "local": local}), &lp)
	if len(lp.Rules.ApprovalKept) != 1 || len(lp.Rules.Removed) != 0 || lp.LocalSHA256 == nil {
		t.Fatalf("a plan with a personal file: %+v", lp.Rules)
	}
	body := importBody(plain.Bundle, lp)
	body["local"], body["local_sha256"] = local, *lp.LocalSHA256
	e.apiOK(alex, http.StatusCreated, "POST", "/tenants/"+e.tenant+"/policy/import", body)
	if got := approvals(e.current(e.tenant)); len(got) != 1 || got[0] != want[0] {
		t.Errorf("approval rules after the personal import %v, want %v", got, want)
	}

	// A kept approval rule's fill that disagrees with a file's rule.
	f := newApprovalEnv(t, wrOptions{})
	ftp := "/tenants/" + f.tenant + "/policy/rules"
	fill := func(effect, title string) map[string]any {
		b := ruleBody(effect, "wr", "confluence page update")
		b["argument_constraints"] = flags(map[string]any{"--title": map[string]any{"values": []string{"From the team.", "From this core."}, "absent": map[string]any{"fill": title}}})
		return b
	}
	var d admin.PolicyDetailView
	_ = json.Unmarshal(f.apiOK(alex, http.StatusCreated, "POST", ftp, fill("allow", "From the team.")), &d)
	team := f.exportBundle(alex, f.tenant, "")
	var allowID string
	for _, r := range d.Rules {
		if r.Effect == storage.EffectAllow && r.CommandPattern == "confluence page update" {
			allowID = r.ID
		}
	}
	f.apiOK(alex, http.StatusCreated, "POST", ftp+"/"+allowID+"/remove", map[string]string{"reason": reason("swap for an approval")})
	f.apiOK(alex, http.StatusCreated, "POST", ftp, fill("approval", "From this core."))
	status, code, data := f.api(alex, "POST", "/tenants/"+f.tenant+"/policy/import-plan", map[string]string{"bundle": team.Bundle})
	if status != http.StatusUnprocessableEntity || code != "invalid_argument_constraints" || !strings.Contains(string(data), "approval rule") ||
		!strings.Contains(string(data), "which the import keeps") {
		t.Errorf("a disagreeing kept approval rule: %d %s %s", status, code, data)
	}
	// Without the disagreeing fill in the file, the same import plans.
	f.planBundle(alex, f.tenant, plainOf(t, team.Bundle))
}

// plainOf drops the argument constraints of every rule from an exported
// bundle's text.
func plainOf(t *testing.T, text string) string {
	t.Helper()
	const block = "    constraints:\n      flags:\n        --title:\n          absent:\n            fill: From the team.\n          values:\n            - From the team.\n            - From this core.\n"
	if !strings.Contains(text, block) {
		t.Fatalf("the export holds no constraints block as expected:\n%s", text)
	}
	return strings.Replace(text, block, "", 1)
}

// TestApprovalSweepAtStart: a core that starts removes kept content of
// requests that are no longer pending (left by a core stopped between a
// decision and the removal) and leaves a pending one's.
func TestApprovalSweepAtStart(t *testing.T) {
	t.Parallel()
	e := newApprovalEnv(t, wrOptions{})
	keep := pendingID(t, "pending", e.comment("ABC-1", "Kept."))
	stray := filepath.Join(e.dir, "approvals", "ap_01JFQ7Z3K4M5N6P7Q8R9S0T1V2")
	if err := os.MkdirAll(stray, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stray, "content-0.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A folder made in the last minute may be a request being stored: the
	// sweep leaves it. Two minutes old, it goes.
	young := filepath.Join(e.dir, "approvals", "ap_01JFQ7Z3K4M5N6P7Q8R9S0T1V3")
	if err := os.MkdirAll(young, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(stray, old, old); err != nil {
		t.Fatal(err)
	}
	e.stopCore()
	e.start(nil)
	if _, err := os.Stat(stray); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a stray content folder is still there: %v", err)
	}
	if _, err := os.Stat(young); err != nil {
		t.Errorf("a folder made in the last minute was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "approvals", keep, "content-0.txt")); err != nil {
		t.Errorf("a pending request's content was removed: %v", err)
	}
}
