package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Tests of the core onboarding API (decisions D71 to D73):
// plan, apply, rotate, targets, verify and status, on the fake pack with an
// onboarding block and on copies of the shipped packs, all run by the fake.
// No real backend, store or network is used.

// fakeOnboarding is the fake pack's onboarding block; %s is the fixed
// arguments of its listing read.
const fakeOnboarding = `onboarding:
  credential_help:
    local:
      text: Nothing to create in local mode.
    docker:
      text: A fake token for the fake backend.
      link: "https://<host>/-/tokens?name=tg&expiryDays=30"
  variables:
    - {name: FAKE_TOKEN, prompt: The fake token}
  verify:
    command: echo
    args: [--label, onboarding]
  targets_from:
    - {kind: repository, command: items, args: [%s], items: items, value: path, label: title}
  default_reads: [echo, show, items]
`

// Invented values a listing's answer holds that must never leave the core.
const (
	listingSecret  = "listing-secret-6d2f91ab"
	onboardSecret  = "onboard-token-0c4e7a19"
	onboardSecret2 = "onboard-token-2-b83f5d60"
)

type onboardOptions struct {
	// listArgs are the listing read's fixed arguments (YAML list items).
	listArgs string
	docker   bool
}

func onboardPack(o onboardOptions) fakebackend.PackOptions {
	args := o.listArgs
	if args == "" {
		args = `--count, "3"`
	}
	return fakebackend.PackOptions{HasEnvironments: true, Listing: true, Env: map[string]string{"FAKEBK_SECRET": listingSecret},
		Onboarding: fmt.Sprintf(fakeOnboarding, args)}
}

// newOnboardEnv starts a core on the fake pack with an onboarding block, no
// connection and no tenant policy (local mode), or in docker mode.
func newOnboardEnv(t *testing.T, o onboardOptions) *env {
	t.Helper()
	if o.docker {
		return newDockerEnv(t, dockerOptions{pack: onboardPack(o)})
	}
	return newEnvWith(t, envOptions{noConnection: true}, onboardPack(o), "")
}

// withOSStore makes the next core offer os_store (Windows) or not (Linux)
// for a new reference, whatever the platform the test runs on.
func withOSStore(t *testing.T, offered bool) {
	old := osStoreOffered
	osStoreOffered = offered
	t.Cleanup(func() { osStoreOffered = old })
}

// onboard sends an onboarding request as who, in a tenant, and decodes a
// 200 answer into out. It returns the status, the code and the body.
func (e *env) onboard(who *LocalUser, tenant, route string, body, out any) (int, string, []byte) {
	e.t.Helper()
	method, path := "POST", "/tenants/"+tenant+"/onboarding/"+route
	if route == "" || strings.HasPrefix(route, "?") {
		method, path = "GET", "/tenants/"+tenant+"/onboarding"+route
	}
	status, code, data := e.api(who, method, path, body)
	if status == 200 && out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}
	return status, code, data
}

func (e *env) onboardOK(who *LocalUser, tenant, route string, body, out any) []byte {
	e.t.Helper()
	status, code, data := e.onboard(who, tenant, route, body, out)
	if status != 200 {
		e.t.Fatalf("onboarding %s: %d %s: %s", route, status, code, scrub(data))
	}
	return data
}

func stepOf(t *testing.T, steps []admin.OnboardingStep, id string) admin.OnboardingStep {
	t.Helper()
	for _, s := range steps {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no step %s in %+v", id, steps)
	return admin.OnboardingStep{}
}

// wantSteps checks the states of the steps, in order.
func wantSteps(t *testing.T, what string, steps []admin.OnboardingStep, want ...string) {
	t.Helper()
	var got []string
	for _, s := range steps {
		got = append(got, s.ID+"="+s.State)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%s: steps %v, want %v", what, got, want)
	}
}

func applyBody(extra map[string]any) map[string]any {
	b := map[string]any{"pack_id": "fake", "environment": "dev", "via": "cli", "reason": "set up the fake backend in dev"}
	for k, v := range extra {
		b[k] = v
	}
	return b
}

func (e *env) statusOf(who *LocalUser, tenant, query string) admin.OnboardingStatus {
	e.t.Helper()
	var list admin.OnboardingStatusList
	e.onboardOK(who, tenant, "?"+query, nil, &list)
	if len(list.Items) != 1 {
		e.t.Fatalf("status %s: %+v", query, list.Items)
	}
	return list.Items[0]
}

// sessionKind is the client kind of an execution record's session.
func (e *env) sessionKind(tenant string, rec *execlog.Record) string {
	e.t.Helper()
	var kind string
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		s, err := tx.Tenant(tenant).GetSession(rec.SessionID)
		if err != nil {
			return err
		}
		kind = s.ClientKind
		return nil
	})
	if err != nil {
		e.t.Fatalf("the session of execution %s: %v", rec.ID, err)
	}
	return kind
}

// TestOnboardingLocalFlow: the whole flow in local mode as a platform
// administrator: plan, apply with no picks (incomplete), status, a verify
// that needs a target, a target listing, apply with a pick, a rerun that
// changes nothing, verify, and status connected; with the audit events.
func TestOnboardingLocalFlow(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	tid := e.tenant

	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "fake", "environment": "dev"}, &plan)
	if plan.Mode != "local" || !plan.Available || plan.Help == nil || plan.Help.Text != "Nothing to create in local mode." || len(plan.Variables) != 0 ||
		plan.HostImport != nil || len(plan.Providers) != 0 || plan.ConnectionID != nil {
		t.Errorf("plan %+v", plan)
	}
	wantSteps(t, "plan", plan.Steps, "credential=not_needed", "connection=needs_input", "review=create", "enable=create", "rule=create",
		"whitelist=needs_input", "verify=needs_input")
	for _, r := range plan.Reads {
		if r.State != "will_review" {
			t.Errorf("read %+v", r)
		}
	}
	listable := false
	for _, k := range plan.TargetKinds {
		listable = listable || (k.Kind == "repository" && k.Listable)
	}
	if !listable {
		t.Errorf("target kinds %+v", plan.TargetKinds)
	}

	// No host for a new connection: refused before anything is written.
	before := auditActions(t, e)
	if status, code, _ := e.onboard(alex, tid, "apply", applyBody(nil), nil); status != 422 || code != "missing_field" {
		t.Errorf("apply without a host: %d %s", status, code)
	}
	if status, code, _ := e.onboard(alex, tid, "apply", applyBody(map[string]any{"host": "x.example.test", "via": "mail"}), nil); status != 422 || code != "invalid_via" {
		t.Errorf("apply via mail: %d %s", status, code)
	}
	if status, code, _ := e.onboard(alex, tid, "apply", applyBody(map[string]any{"host": "x.example.test", "targets": []map[string]string{{"kind": "repository", "pattern": "*"}}}), nil); status != 422 || code != "invalid_pattern" {
		t.Errorf("a bare * for a primary kind: %d %s", status, code)
	}
	if status, code, _ := e.onboard(alex, tid, "apply", applyBody(map[string]any{"host": "x.example.test", "reads": []string{"push"}}), nil); status != 422 || code != "invalid_reads" {
		t.Errorf("a write among the reads: %d %s", status, code)
	}
	if after := auditActions(t, e); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("a refused apply wrote events: %v, then %v", before, after)
	}

	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host}), &res)
	wantSteps(t, "first apply", res.Steps, "credential=not_needed", "connection=created", "review=created", "enable=created", "rule=created", "whitelist=needs_input")
	if res.Outcome != "incomplete" || res.ConnectionID == nil || res.PolicyVersionNumber == nil || len(res.SecretsNeeded) != 0 || res.RunID == "" ||
		res.Next != "Pick the targets the tenant may use, then set it up again; then check that the connection works" {
		t.Errorf("first apply %+v", res)
	}
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=dev"); st.State != "needs_targets" || st.ConnectionID == nil || *st.ConnectionID != *res.ConnectionID ||
		st.NextStep != "Pick at least one repository the tenant may use (tg connect fake --env dev, or Add connection in the admin UI)" {
		t.Errorf("status after the first apply %+v", st)
	}

	// verify needs an exact repository: nothing runs.
	runs := len(e.records())
	var v admin.OnboardingVerifyResult
	e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev"}, &v)
	if v.Outcome != "needs_targets" || v.NeedsKind == nil || *v.NeedsKind != "repository" || v.ExecutionID != nil || len(e.records()) != runs {
		t.Errorf("verify without a target %+v", v)
	}

	// The listing: only the pairs leave the core.
	var tg admin.OnboardingTargets
	data := e.onboardOK(alex, tid, "targets", map[string]any{"pack_id": "fake", "environment": "dev", "kind": "repository"}, &tg)
	if tg.Outcome != "listed" || len(tg.Choices) != 3 || tg.Choices[0] != (admin.TargetChoice{Value: "g/repo-1", Label: "Repository 1"}) || tg.Truncated || tg.Skipped != 0 {
		t.Errorf("targets %+v", tg)
	}
	for _, leak := range []string{listingSecret, `"items"`, `"title"`, `"path"`, `"secret"`} {
		if strings.Contains(string(data), leak) {
			t.Errorf("the listing's answer holds %s", leak)
		}
	}
	rec := e.lastRecord()
	if rec.CommandPath != "items" || rec.Decision != execlog.Allow || rec.Status != execlog.StatusOK || tg.ExecutionID == nil || *tg.ExecutionID != rec.ID {
		t.Errorf("listing record %+v", rec)
	}
	if kind := e.sessionKind(tid, rec); kind != storage.ClientOnboarding {
		t.Errorf("the listing ran in a %s session", kind)
	}

	// A pick, then a rerun that changes nothing.
	picks := map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}, {"kind": "repository", "pattern": "g/*"}}}
	e.onboardOK(alex, tid, "apply", applyBody(picks), &res)
	wantSteps(t, "apply with picks", res.Steps, "credential=not_needed", "connection=exists", "review=exists", "enable=exists", "rule=exists", "whitelist=created")
	if res.Outcome != "complete" || res.PolicyVersionNumber == nil {
		t.Errorf("apply with picks %+v", res)
	}
	set := e.current(tid)
	e.onboardOK(alex, tid, "apply", applyBody(picks), &res)
	wantSteps(t, "rerun", res.Steps, "credential=not_needed", "connection=exists", "review=exists", "enable=exists", "rule=exists", "whitelist=exists")
	if res.Outcome != "complete" || res.PolicyVersionNumber != nil || e.current(tid).Version.ID != set.Version.ID {
		t.Errorf("a rerun wrote a policy version: %+v", res)
	}
	if n := len(set.Rules); n != 1 || set.Rules[0].CommandPattern != "*" || !slices.Equal(set.Rules[0].EnvironmentIDs, []string{e.envID(tid, "dev")}) || string(set.Rules[0].ArgumentConstraints) != "{}" {
		t.Errorf("rules %+v", set.Rules)
	}

	// verify: through decide and run, on the first exact pick.
	data = e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev"}, &v)
	if v.Outcome != "healthy" || v.Decision == nil || *v.Decision != "allow" || v.ExitCode == nil || *v.ExitCode != 0 || v.Health != storage.HealthHealthy ||
		v.Target == nil || *v.Target != "g/repo-1" || v.GatewayMS == nil || v.BackendMS == nil {
		t.Errorf("verify %+v", v)
	}
	if strings.Contains(string(data), `"args"`) || strings.Contains(string(data), "onboarding\"]") {
		t.Errorf("verify answered the backend's output: %s", data)
	}
	rec = e.lastRecord()
	if rec.CommandPath != "echo" || rec.Target != "g/repo-1" || e.sessionKind(tid, rec) != storage.ClientOnboarding {
		t.Errorf("verify record %+v", rec)
	}
	conn := e.connection(tid, *res.ConnectionID)
	if conn.LastHealthStatus != storage.HealthHealthy || conn.LastHealthAt == nil {
		t.Errorf("connection health %s %v", conn.LastHealthStatus, conn.LastHealthAt)
	}
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=dev"); st.State != "connected" || st.ExpiryState != "none" {
		t.Errorf("status %+v", st)
	}

	// Audit: three runs, one verify, and the reused steps' own events.
	after := auditActions(t, e)
	for action, n := range map[string]int{storage.ActionOnboardingApply: 3, storage.ActionOnboardingVerify: 1, storage.ActionConnectionCreate: 1,
		storage.ActionCommandReview: 3, storage.ActionCommandEnable: 3, storage.ActionCredentialCreate: 1} {
		if after[action]-before[action] != n {
			t.Errorf("%s: %d new events, want %d", action, after[action]-before[action], n)
		}
	}
	var page struct{ Items []admin.AuditView }
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", "/tenants/"+tid+"/audit-events?limit=200", nil), &page)
	found := false
	for _, ev := range page.Items {
		if ev.Action != storage.ActionOnboardingApply || ev.ObjectID != res.RunID {
			continue
		}
		found = true
		var a struct {
			RunID          string `json:"run_id"`
			Via            string
			HostImportUsed struct {
				Value          bool
				ClientAsserted bool `json:"client_asserted"`
			} `json:"host_import_used"`
			Picks []map[string]string
			Steps []map[string]string
		}
		if err := json.Unmarshal(ev.After, &a); err != nil || a.RunID != res.RunID || a.Via != "cli" || !a.HostImportUsed.ClientAsserted || len(a.Picks) != 2 || len(a.Steps) != 6 {
			t.Errorf("onboarding.apply %s: %v", ev.After, err)
		}
		if ev.Reason != "set up the fake backend in dev" {
			t.Errorf("reason %q", ev.Reason)
		}
	}
	if !found {
		t.Error("no onboarding.apply event for the last run")
	}
}

// connection reads a connection row.
func (e *env) connection(tenant, id string) *storage.Connection {
	e.t.Helper()
	var c *storage.Connection
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		var err error
		c, err = tx.Tenant(tenant).GetConnection(id)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

// TestOnboardingTenantAdminCannotReview: a tenant administrator who is not
// a platform administrator gets the review blocked (D72: no queue), the
// rest goes ahead, and a rerun after a platform administrator reviewed
// enables the reads. A member reads the status and may not plan.
func TestOnboardingTenantAdminCannotReview(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	blairP, _ := e.addPerson(blair)
	caseyP, _ := e.addPerson(casey)
	e.addPerson(drew)
	team := e.addTenant("onboard-team", map[string]string{blairP.ID: storage.RoleAdmin, caseyP.ID: storage.RoleMember})

	var plan admin.OnboardingPlan
	e.onboardOK(blair, team, "plan", map[string]any{"pack_id": "fake", "environment": "dev", "host": fakebackend.Host}, &plan)
	if s := stepOf(t, plan.Steps, "review"); s.State != "blocked" || s.ErrorCode == nil || *s.ErrorCode != "needs_platform_admin" {
		t.Errorf("plan review %+v", s)
	}
	var res admin.OnboardingResult
	body := applyBody(map[string]any{"host": fakebackend.Host, "via": "ui", "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}}})
	e.onboardOK(blair, team, "apply", body, &res)
	wantSteps(t, "tenant admin", res.Steps, "credential=not_needed", "connection=created", "review=blocked", "enable=blocked", "rule=created", "whitelist=created")
	if res.Outcome != "incomplete" || res.Next != "Ask a platform administrator to approve the new reads, then set it up again; then check that the connection works" {
		t.Errorf("result %+v", res)
	}
	if code := stepOf(t, res.Steps, "review").ErrorCode; code == nil || *code != "needs_platform_admin" {
		t.Errorf("review code %v", code)
	}
	if st := e.statusOf(casey, team, "pack_id=fake&environment=dev"); st.State != "needs_review" {
		t.Errorf("status %+v", st)
	}
	if status, code, _ := e.onboard(casey, team, "plan", map[string]any{"pack_id": "fake"}, nil); status != 403 || code != "forbidden" {
		t.Errorf("a member planned: %d %s", status, code)
	}
	if status, code, _ := e.onboard(drew, team, "", nil, nil); status != 404 || code != "tenant_not_found" {
		t.Errorf("an outsider read the status: %d %s", status, code)
	}

	// A platform administrator reviews; the tenant administrator applies again.
	var cmds struct {
		Items []struct{ ID, Path string }
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", "/tenants/"+e.tenant+"/commands?pack_id=fake&review_state=new&limit=200", nil), &cmds)
	for _, c := range cmds.Items {
		if c.Path != "push" {
			e.apiOK(alex, 200, "POST", "/commands/"+c.ID+"/review", map[string]string{})
		}
	}
	e.onboardOK(blair, team, "apply", body, &res)
	wantSteps(t, "after review", res.Steps, "credential=not_needed", "connection=exists", "review=exists", "enable=created", "rule=exists", "whitelist=exists")
	if st := e.statusOf(blair, team, "pack_id=fake&environment=dev"); st.State != "not_verified" {
		t.Errorf("status %+v", st)
	}
}

// TestOnboardingPartialFailureAndRerun: the first failed step stops the
// run, the later ones are skipped, what was done stays, and a rerun picks
// up from there.
func TestOnboardingPartialFailureAndRerun(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	tid := e.tenant
	setReview := func(path, state string) {
		e.write(func(tx storage.Tx) error {
			cmd, err := tx.Platform().FindCommand("fake", path)
			if err != nil {
				return err
			}
			cmd.ReviewState = state
			return tx.Platform().UpdateCommand(cmd)
		})
	}
	setReview("show", storage.ReviewRemoved)
	body := applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}}})
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", body, &res)
	wantSteps(t, "failed review", res.Steps, "credential=not_needed", "connection=created", "review=failed", "enable=skipped", "rule=skipped", "whitelist=skipped")
	if code := stepOf(t, res.Steps, "review").ErrorCode; res.Outcome != "failed" || code == nil || *code != "command_removed" {
		t.Errorf("result %+v", res)
	}
	if e.current(tid) != nil {
		t.Error("a policy was written after a failed step")
	}

	setReview("show", storage.ReviewNew)
	e.onboardOK(alex, tid, "apply", body, &res)
	wantSteps(t, "rerun", res.Steps, "credential=not_needed", "connection=exists", "review=created", "enable=created", "rule=created", "whitelist=created")
	if res.Outcome != "complete" {
		t.Errorf("rerun %+v", res)
	}

	// A failure in the first transaction writes nothing of it.
	name := e.connection(tid, *res.ConnectionID).Name
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"environment": "uat", "host": fakebackend.Host, "name": name}), &res)
	wantSteps(t, "name taken", res.Steps, "credential=not_needed", "connection=failed", "review=skipped", "enable=skipped", "rule=skipped", "whitelist=skipped")
	if code := stepOf(t, res.Steps, "connection").ErrorCode; code == nil || *code != "name_taken" || res.ConnectionID != nil {
		t.Errorf("name taken %+v", res)
	}
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=uat"); st.State != "not_started" {
		t.Errorf("uat status %+v", st)
	}
}

// TestOnboardingHostDiffers: a rerun whose host is not the existing
// connection's is refused, and nothing changes: onboarding never moves a
// connection, whose secret and whitelist would go with it to another
// server. The plan shows the connection step blocked.
func TestOnboardingHostDiffers(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	tid := e.tenant
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}}}), &res)
	before, set := auditActions(t, e), e.current(tid)
	status, code, data := e.onboard(alex, tid, "apply", applyBody(map[string]any{"host": "elsewhere.example.test", "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-2"}}}), nil)
	if status != 422 || code != "host_differs" || !strings.Contains(string(data), fakebackend.Host) || !strings.Contains(string(data), "tg admin connection update") {
		t.Errorf("another host: %d %s %s", status, code, data)
	}
	if c := e.connection(tid, *res.ConnectionID); c.UpstreamURL != fakebackend.Host {
		t.Errorf("the connection moved to %s", c.UpstreamURL)
	}
	if after := auditActions(t, e); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("a refused move wrote events: %v, then %v", before, after)
	}
	if e.current(tid).Version.ID != set.Version.ID {
		t.Error("a refused move wrote a policy version")
	}
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "fake", "environment": "dev", "host": "elsewhere.example.test"}, &plan)
	if s := stepOf(t, plan.Steps, "connection"); s.State != "blocked" || s.ErrorCode == nil || *s.ErrorCode != "host_differs" {
		t.Errorf("plan connection step %+v", s)
	}
	// The same host in another case is the same host.
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": strings.ToUpper(fakebackend.Host)}), &res)
	if s := stepOf(t, res.Steps, "connection"); s.State != "exists" {
		t.Errorf("the same host in capitals %+v", s)
	}
}

// TestOnboardingEnvironmentRequired: a pack with environments is onboarded
// in one environment: without it apply is refused and writes nothing, and
// plan says what is missing; with it, the allow rule and the picks hold in
// that environment only, never in every one (D72). Status filtered by an
// environment alone leaves out the packs that have none.
func TestOnboardingEnvironmentRequired(t *testing.T) {
	withOSStore(t, true)
	e := newCLIPacksEnv(t)
	tid := e.tenant
	body := map[string]any{"pack_id": "gcx", "host": "grafana.example.test", "choice": 1, "via": "cli", "reason": "grafana with no environment",
		"targets": []map[string]string{{"kind": "datasource", "pattern": "uid-1"}}}
	before := auditActions(t, e)
	if status, code, data := e.onboard(alex, tid, "apply", body, nil); status != 422 || code != "environment_required" || !strings.Contains(string(data), "uat") {
		t.Errorf("apply without an environment: %d %s %s", status, code, data)
	}
	if after := auditActions(t, e); fmt.Sprint(after) != fmt.Sprint(before) || e.current(tid) != nil {
		t.Errorf("a refused apply wrote something: %v, then %v", before, after)
	}
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "gcx", "host": "grafana.example.test", "choice": 1}, &plan)
	for _, id := range []string{"connection", "rule", "whitelist"} {
		if s := stepOf(t, plan.Steps, id); s.State != "needs_input" || !strings.Contains(s.Detail, "environment") {
			t.Errorf("plan %s step without an environment %+v", id, s)
		}
	}

	body["environment"] = "uat"
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", body, &res)
	if res.Outcome == "failed" {
		t.Fatalf("apply in uat %+v", res)
	}
	uat := e.envID(tid, "uat")
	set := e.current(tid)
	if len(set.Rules) != 1 || !slices.Equal(set.Rules[0].EnvironmentIDs, []string{uat}) || len(set.Whitelist) != 1 ||
		!slices.Equal(set.Whitelist[0].EnvironmentIDs, []string{uat}) {
		t.Errorf("rules %+v, whitelist %+v: want both in uat only", set.Rules, set.Whitelist)
	}

	var list admin.OnboardingStatusList
	e.onboardOK(alex, tid, "?environment=uat", nil, &list)
	for _, it := range list.Items {
		if it.PackID == "m365" || it.EnvironmentID == nil || *it.EnvironmentID != uat {
			t.Errorf("status item for environment uat %+v", it)
		}
	}
	if len(list.Items) == 0 {
		t.Error("no status items for uat")
	}
	if status, code, _ := e.onboard(alex, tid, "?environment=uat&pack_id=m365", nil, nil); status != 422 || code != "environment_not_applicable" {
		t.Errorf("m365 named with an environment: %d %s", status, code)
	}
}

// TestOnboardingReadsThroughDecide: verify and targets are decided as any
// request: a disabled command or a target outside the whitelist is a
// configuration gap and nothing runs; a read that prints a credential is
// never run, even if a pack named it.
func TestOnboardingReadsThroughDecide(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	tid := e.tenant
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}}}), &res)
	verify := map[string]any{"pack_id": "fake", "environment": "dev"}
	var v admin.OnboardingVerifyResult
	e.onboardOK(alex, tid, "verify", verify, &v)
	if v.Outcome != "healthy" {
		t.Fatalf("verify %+v", v)
	}

	// Disabled: denied, never run, the health kept.
	e.apiOK(alex, 200, "PUT", "/tenants/"+tid+"/command-settings/fake/echo", map[string]any{"enabled": false})
	e.onboardOK(alex, tid, "verify", verify, &v)
	rec := e.lastRecord()
	if v.Outcome != "configuration_gap" || v.Decision == nil || *v.Decision != execlog.Deny || v.DecisionSource == nil || *v.DecisionSource != execlog.SourceCommandSetting ||
		rec.Status != execlog.StatusNotRun || v.Health != storage.HealthHealthy {
		t.Errorf("disabled verify %+v, record %+v", v, rec)
	}
	e.apiOK(alex, 200, "PUT", "/tenants/"+tid+"/command-settings/fake/echo", map[string]any{"enabled": true})

	// A target outside the whitelist: denied by the whitelist.
	e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev", "target": "other/repo"}, &v)
	if v.Outcome != "configuration_gap" || *v.DecisionSource != execlog.SourceWhitelist || e.lastRecord().Status != execlog.StatusNotRun {
		t.Errorf("verify outside the whitelist %+v", v)
	}
	if status, code, _ := e.onboard(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev", "target": "--web"}, nil); status != 422 || code != "invalid_target" {
		t.Errorf("a target that is a flag: %d %s", status, code)
	}

	// A read that prints a credential (threat B5) is never run.
	for _, path := range []string{"echo", "items"} {
		cmd := e.core.byID["fake"].pack.Grammars[0].Grammar.FindCommand(path)
		cmd.ExposesCredentials = true
		t.Cleanup(func() { cmd.ExposesCredentials = false })
	}
	runs := len(e.records())
	if status, code, _ := e.onboard(alex, tid, "verify", verify, nil); status != 409 || code != "operation_not_available" {
		t.Errorf("verify on a credential-printing read: %d %s", status, code)
	}
	if status, code, _ := e.onboard(alex, tid, "targets", map[string]any{"pack_id": "fake", "environment": "dev", "kind": "repository"}, nil); status != 409 || code != "operation_not_available" {
		t.Errorf("a listing on a credential-printing read: %d %s", status, code)
	}
	if len(e.records()) != runs {
		t.Error("a credential-printing read was run")
	}
}

// TestOnboardingTargetCaps: a listing keeps at most 500 pairs (truncated),
// and skips values it cannot use rather than cutting them.
func TestOnboardingTargetCaps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args      string
		choices   int
		truncated bool
		skipped   int
	}{
		{`--count, "600"`, admin.MaxChoices, true, 0},
		{`--hostile`, 5, false, 5},
	} {
		e := newOnboardEnv(t, onboardOptions{listArgs: c.args})
		e.onboardOK(alex, e.tenant, "apply", applyBody(map[string]any{"host": fakebackend.Host}), nil)
		var tg admin.OnboardingTargets
		data := e.onboardOK(alex, e.tenant, "targets", map[string]any{"pack_id": "fake", "environment": "dev", "kind": "repository"}, &tg)
		if tg.Outcome != "listed" || len(tg.Choices) != c.choices || tg.Truncated != c.truncated || tg.Skipped != c.skipped {
			t.Errorf("%s: %s %d choices, truncated %t, skipped %d", c.args, tg.Outcome, len(tg.Choices), tg.Truncated, tg.Skipped)
		}
		for _, ch := range tg.Choices {
			if len([]rune(ch.Value)) > admin.MaxChoiceRunes || len([]rune(ch.Label)) > admin.MaxChoiceRunes || strings.ContainsAny(ch.Value+ch.Label, "\n\a") {
				t.Errorf("%s: choice %q %q", c.args, ch.Value, ch.Label)
			}
		}
		if strings.Contains(string(data), listingSecret) {
			t.Errorf("%s: the answer holds the listing's secret", c.args)
		}
		if c.args == "--hostile" && (tg.Choices[3].Value != "42" || tg.Choices[4].Value != "g/long-label" || len([]rune(tg.Choices[4].Label)) != admin.MaxChoiceRunes) {
			t.Errorf("hostile choices %+v", tg.Choices[3:])
		}
	}
}

// TestOnboardingDockerUnavailableForM365: a pack a container cannot run is
// not available in docker mode, with its container.refused reason.
func TestOnboardingDockerUnavailableForM365(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{m365: true})
	var plan admin.OnboardingPlan
	e.onboardOK(alex, e.tenant, "plan", map[string]any{"pack_id": "m365"}, &plan)
	want := e.core.byID["m365"].pack.ContainerRefusal()
	if plan.Available || plan.UnavailableReason == nil || *plan.UnavailableReason != want || want == "" || plan.Mode != "docker" || len(plan.Steps) != 0 {
		t.Errorf("plan %+v", plan)
	}
	if status, code, _ := e.onboard(alex, e.tenant, "apply", map[string]any{"pack_id": "m365", "host": "graph.example.test", "via": "ui", "reason": "teams in docker mode"}, nil); status != 422 || code != "onboarding_unavailable" {
		t.Errorf("apply: %d %s", status, code)
	}
}

// TestOnboardingChoiceDiffers: a pack with one_of sets (gcx) needs a
// choice; once its reference exists, another choice is refused. With
// os_store offered (Windows), it is the default provider; every default
// read is enabled, the free-form queries included (D73).
func TestOnboardingChoiceDiffers(t *testing.T) {
	withOSStore(t, true)
	e := newCLIPacksEnv(t)
	tid := e.tenant
	base := map[string]any{"pack_id": "gcx", "environment": "uat", "host": "grafana.example.test"}
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", base, &plan)
	if len(plan.Choices) != 2 || plan.Choices[1].Variables[0] != "GRAFANA_TOKEN" || len(plan.Providers) != 2 || plan.Providers[0].Provider != storage.ProviderOSStore ||
		!plan.Providers[0].Default || plan.Help == nil || plan.Help.Link == nil || *plan.Help.Link != "https://grafana.example.test/org/serviceaccounts" {
		t.Errorf("plan %+v", plan)
	}
	if s := stepOf(t, plan.Steps, "credential"); s.State != "needs_input" {
		t.Errorf("credential without a choice %+v", s)
	}
	body := func(choice int) map[string]any {
		b := map[string]any{"via": "ui", "reason": "set up grafana in uat", "choice": choice}
		for k, v := range base {
			b[k] = v
		}
		return b
	}
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", body(1), &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "created" || !strings.Contains(s.Detail, "os_store") || strings.Join(res.SecretsNeeded, ",") != "GRAFANA_TOKEN" {
		t.Errorf("apply %+v", res)
	}
	if status, code, _ := e.onboard(alex, tid, "apply", body(0), nil); status != 409 || code != "choice_differs" {
		t.Errorf("another choice: %d %s", status, code)
	}
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "gcx", "environment": "uat", "choice": 0}, &plan)
	if s := stepOf(t, plan.Steps, "credential"); s.State != "blocked" || s.ErrorCode == nil || *s.ErrorCode != "choice_differs" {
		t.Errorf("plan with another choice %+v", s)
	}
	b := body(1)
	delete(b, "choice")
	e.onboardOK(alex, tid, "apply", b, &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "exists" {
		t.Errorf("rerun without a choice %+v", s)
	}
	e.write(func(tx storage.Tx) error {
		s, err := tx.Tenant(tid).GetCommandSetting("gcx", "metrics query", "")
		if err != nil || !s.Enabled {
			t.Errorf("metrics query (free-form, D73) is not enabled: %+v %v", s, err)
		}
		return nil
	})

	// Without its secret, verify is a gap the gateway names; with it, the
	// read runs. gcx's datasource listing is not a list on the fake: the
	// answer is refused without being quoted.
	var v admin.OnboardingVerifyResult
	e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "gcx", "environment": "uat"}, &v)
	if v.Outcome != "configuration_gap" || !strings.Contains(strings.Join(v.Messages, " "), "GRAFANA_TOKEN") {
		t.Errorf("verify without the secret %+v", v)
	}
	e.apiOK(alex, 200, "PUT", "/tenants/"+tid+"/credentials/"+*res.CredentialRefID+"/secrets/GRAFANA_TOKEN", map[string]string{"value": grafanaPass, "reason": reason("the token")})
	e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "gcx", "environment": "uat"}, &v)
	if v.Outcome != "healthy" {
		t.Errorf("verify %+v", v)
	}
	var tg admin.OnboardingTargets
	data := e.onboardOK(alex, tid, "targets", map[string]any{"pack_id": "gcx", "environment": "uat", "kind": "datasource"}, &tg)
	if tg.Outcome != "failed" || len(tg.Choices) != 0 || strings.Contains(string(data), grafanaPass) || strings.Contains(string(data), "GRAFANA") {
		t.Errorf("gcx listing %s", scrub(data))
	}
	if status, code, _ := e.onboard(alex, tid, "targets", map[string]any{"pack_id": "gcx", "environment": "uat", "kind": "cluster"}, nil); status != 422 || code != "not_listable" {
		t.Errorf("a kind no read lists: %d %s", status, code)
	}
}

// TestOnboardingLinuxLocalWithoutEnvFiles: on a machine with no store the
// gateway can use (Linux), a pack that needs secrets is offered env_file
// only when config.yaml lists credentials.env_file_dirs; without, plan says
// it is unavailable and how to set it up. A pack on the developer's own
// login is available either way.
func TestOnboardingLinuxLocalWithoutEnvFiles(t *testing.T) {
	withOSStore(t, false)
	installNode(t)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, onboardPack(onboardOptions{})); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "gcx", gcxCopy())
	if err := fakebackend.WriteConfig(dir, packs); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	var plan admin.OnboardingPlan
	e.onboardOK(alex, e.tenant, "plan", map[string]any{"pack_id": "gcx", "environment": "uat"}, &plan)
	if plan.Available || plan.Setup == nil || !strings.Contains(*plan.Setup, "credentials.env_file_dirs") || len(plan.Providers) != 0 {
		t.Errorf("plan %+v", plan)
	}
	if status, code, _ := e.onboard(alex, e.tenant, "apply", map[string]any{"pack_id": "gcx", "environment": "uat", "host": "grafana.example.test", "choice": 1,
		"via": "cli", "reason": "grafana on linux"}, nil); status != 422 || code != "onboarding_unavailable" {
		t.Errorf("apply: %d %s", status, code)
	}
	e.onboardOK(alex, e.tenant, "plan", map[string]any{"pack_id": "fake", "environment": "dev"}, &plan)
	if !plan.Available {
		t.Errorf("the fake pack on the developer's own login: %+v", plan)
	}

	// With an env file folder: env_file is offered, and needs its file.
	e2 := newCLIPacksEnv(t)
	e2.onboardOK(alex, e2.tenant, "plan", map[string]any{"pack_id": "gcx", "environment": "uat"}, &plan)
	if !plan.Available || len(plan.Providers) != 1 || plan.Providers[0].Provider != storage.ProviderEnvFile {
		t.Errorf("plan with env files %+v", plan)
	}
	body := map[string]any{"pack_id": "gcx", "environment": "uat", "host": "grafana.example.test", "choice": 1, "via": "cli", "reason": "grafana on linux"}
	if status, code, _ := e2.onboard(alex, e2.tenant, "apply", body, nil); status != 422 || code != "missing_field" {
		t.Errorf("env_file without a file: %d %s", status, code)
	}
	file := filepath.Join(e2.envDir, "grafana.env")
	if err := os.WriteFile(file, []byte("GRAFANA_TOKEN="+grafanaPass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body["file"] = file
	var res admin.OnboardingResult
	e2.onboardOK(alex, e2.tenant, "apply", body, &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "created" || !strings.Contains(s.Detail, "env_file") || len(res.SecretsNeeded) != 0 {
		t.Errorf("env_file apply %+v", res)
	}
	if status, code, _ := e2.onboard(alex, e2.tenant, "rotate", map[string]any{"pack_id": "gcx", "environment": "uat", "reason": "rotate the token"}, nil); status != 409 || code != "env_file_reference" {
		t.Errorf("rotate an env file reference: %d %s", status, code)
	}
}

// newOSStoreSwitchEnv starts a local core on the fake pack and a copy of
// gcx (which needs secrets in every mode), with config.yaml's credentials
// section as given (empty: none).
func newOSStoreSwitchEnv(t *testing.T, credentials string) *env {
	t.Helper()
	installNode(t)
	dir := t.TempDir()
	packs := filepath.Join(dir, "packs")
	if err := fakebackend.WritePack(packs, onboardPack(onboardOptions{})); err != nil {
		t.Fatal(err)
	}
	copyRepoPack(t, packs, "gcx", gcxCopy())
	var extra []string
	if credentials != "" {
		extra = append(extra, "credentials:\n"+credentials)
	}
	if err := fakebackend.WriteConfig(dir, packs, extra...); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, packs: packs}
	e.start(nil)
	e.tenant = e.core.LocalPerson().DefaultTenantID
	return e
}

// TestOnboardingOSStoreSwitch (O follow-ups): credentials.offer_os_store:
// false stops onboarding offering os_store for a new reference, on a
// machine with a store (Windows) and one without (Linux), with and without
// an env file folder; the reason names the switch only where it is what
// stops the set-up. An existing os_store reference keeps working: its
// connection is still available, applies, takes its secret and rotates.
func TestOnboardingOSStoreSwitch(t *testing.T) {
	envDir := filepath.ToSlash(t.TempDir())
	dirs := "  env_file_dirs: [\"" + envDir + "\"]\n"
	off := "  offer_os_store: false\n"
	on := "  offer_os_store: true\n"
	for _, c := range []struct {
		name        string
		windows     bool
		credentials string
		providers   string // the providers offered, in order; "" for none
		why         string // part of unavailable_reason when none is offered
	}{
		{"windows, switch absent", true, "", "os_store", ""},
		{"windows, switch on", true, on, "os_store", ""},
		{"windows, switch off", true, off, "", "credentials.offer_os_store: false"},
		{"windows, switch absent, env files", true, dirs, "os_store env_file", ""},
		{"windows, switch off, env files", true, dirs + off, "env_file", ""},
		{"linux, switch absent", false, "", "", "no credential store the gateway can use"},
		{"linux, switch off", false, off, "", "no credential store the gateway can use"},
		{"linux, switch off, env files", false, dirs + off, "env_file", ""},
		{"linux, switch on, env files", false, dirs + on, "env_file", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			withOSStore(t, c.windows)
			e := newOSStoreSwitchEnv(t, c.credentials)
			var plan admin.OnboardingPlan
			e.onboardOK(alex, e.tenant, "plan", map[string]any{"pack_id": "gcx", "environment": "uat", "host": "grafana.example.test"}, &plan)
			var got []string
			for _, p := range plan.Providers {
				got = append(got, p.Provider)
			}
			if strings.Join(got, " ") != c.providers || plan.Available != (c.providers != "") {
				t.Errorf("providers %v (available %t), want %q", got, plan.Available, c.providers)
			}
			if c.why != "" && (plan.UnavailableReason == nil || !strings.Contains(*plan.UnavailableReason, c.why) ||
				plan.Setup == nil || !strings.Contains(*plan.Setup, "credentials.env_file_dirs")) {
				t.Errorf("unavailable %v, setup %v; want a reason holding %q", plan.UnavailableReason, plan.Setup, c.why)
			}
			if c.why != "" && c.windows != strings.Contains(deref(plan.Setup), "offer_os_store") {
				t.Errorf("setup %q: the switch is named only where it is what stops the set-up", deref(plan.Setup))
			}
			body := map[string]any{"pack_id": "gcx", "environment": "uat", "host": "grafana.example.test", "choice": 1, "via": "cli", "reason": "grafana in uat", "provider": "os_store"}
			status, code, _ := e.onboard(alex, e.tenant, "apply", body, nil)
			switch {
			case strings.HasPrefix(c.providers, "os_store"):
				if status != 200 {
					t.Errorf("apply with os_store offered: %d %s", status, code)
				}
			case c.providers == "":
				if status != 422 || code != "onboarding_unavailable" {
					t.Errorf("apply with nothing offered: %d %s", status, code)
				}
			default:
				if status != 422 || code != "provider_not_offered" {
					t.Errorf("apply asking os_store where it is not offered: %d %s", status, code)
				}
			}
		})
	}

	// An existing os_store reference with the switch off: the connection is
	// available, apply keeps it, its secret is set, status and rotate work.
	withOSStore(t, true)
	e := newOSStoreSwitchEnv(t, off)
	tid := e.tenant
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "gcx", "environment": "uat"}, &plan)
	if plan.Available || plan.EnvironmentID == nil {
		t.Fatalf("plan before the connection %+v", plan)
	}
	ref := e.credRef(tid, storage.ProviderOSStore, "", "GRAFANA_TOKEN")
	e.mcpConnection(tid, "gcx", "grafana.example.test", *plan.EnvironmentID, ref)
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "gcx", "environment": "uat"}, &plan)
	if !plan.Available || len(plan.Providers) != 0 || stepOf(t, plan.Steps, "credential").State != "exists" {
		t.Errorf("plan with the os_store connection %+v", plan)
	}
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", map[string]any{"pack_id": "gcx", "environment": "uat", "via": "ui", "reason": "grafana in uat again"}, &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "exists" || strings.Join(res.SecretsNeeded, ",") != "GRAFANA_TOKEN" {
		t.Errorf("apply %+v", res)
	}
	e.apiOK(alex, 200, "PUT", "/tenants/"+tid+"/credentials/"+ref+"/secrets/GRAFANA_TOKEN", map[string]string{"value": grafanaPass, "reason": reason("the token")})
	if st := e.statusOf(alex, tid, "pack_id=gcx&environment=uat"); st.State == "secret_missing" || st.Provider == nil || *st.Provider != storage.ProviderOSStore {
		t.Errorf("status %+v", st)
	}
	var rot admin.OnboardingRotation
	e.onboardOK(alex, tid, "rotate", map[string]any{"pack_id": "gcx", "environment": "uat", "reason": "rotate the grafana token"}, &rot)
	if rot.CredentialRefID != ref || rot.Provider != storage.ProviderOSStore {
		t.Errorf("rotate %+v", rot)
	}
}

// TestOnboardingPlainNext (O follow-ups): what apply, rotate and status tell
// a person to do next is in plain words, naming tg connect and the admin
// UI's Add connection, never an API path; and the plan carries the pack's
// example host.
func TestOnboardingPlainNext(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{docker: true})
	tid := e.tenant
	apiWords := func(what, s string) {
		t.Helper()
		for _, w := range []string{"PUT", "POST", "/tenants", "/credentials", "/secrets", "<variable>", "onboarding plan", "onboarding verify", "onboarding rotate", "onboarding targets", "apply again"} {
			if strings.Contains(s, w) {
				t.Errorf("%s %q holds %q", what, s, w)
			}
		}
	}
	st := e.statusOf(alex, tid, "pack_id=fake")
	if st.State != "not_started" || st.NextStep != "Not set up yet: set it up with tg connect fake --env <environment> or Add connection in the admin UI" {
		t.Errorf("not started %+v", st)
	}
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host}), &res)
	apiWords("apply's next", res.Next)
	if res.Next != "Set the secret FAKE_TOKEN; then check that the connection works" {
		t.Errorf("apply's next %q", res.Next)
	}
	st = e.statusOf(alex, tid, "pack_id=fake&environment=dev")
	apiWords("status", st.NextStep)
	if st.State != "secret_missing" || st.NextStep != "Set the secret FAKE_TOKEN (tg connect fake --env dev, or Add connection in the admin UI)" {
		t.Errorf("secret missing %+v", st)
	}
	var rot admin.OnboardingRotation
	e.onboardOK(alex, tid, "rotate", map[string]any{"pack_id": "fake", "environment": "dev", "reason": "rotate the fake token"}, &rot)
	apiWords("rotate's next", rot.Next)
	if rot.Next != "Set the new secret FAKE_TOKEN, with its expiry date if it has one; then check that the connection works" {
		t.Errorf("rotate's next %q", rot.Next)
	}
	e.apiOK(alex, 200, "PUT", "/tenants/"+tid+"/credentials/"+*res.CredentialRefID+"/secrets/FAKE_TOKEN",
		map[string]string{"value": onboardSecret, "reason": reason("the token"), "expires_at": time.Now().UTC().AddDate(0, 0, 3).Format(time.DateOnly)})
	st = e.statusOf(alex, tid, "pack_id=fake&environment=dev")
	apiWords("status", st.NextStep)
	if st.State != "not_verified" || !strings.HasPrefix(st.NextStep, "Check that the connection works (tg connect fake --env dev, or Add connection in the admin UI)") ||
		!strings.HasSuffix(st.NextStep, "; the secret expires soon: replace it with tg connect fake --env dev --rotate, or Replace secret in the admin UI") {
		t.Errorf("not verified, expiring %+v", st)
	}

	// The plan's example host: the pack's onboarding.host_example, or null.
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "fake", "environment": "dev"}, &plan)
	if plan.HostExample != nil {
		t.Errorf("the fake pack gives no example host: %q", *plan.HostExample)
	}
}

// TestOnboardingDockerExpiryAndRotate: in docker mode a new reference is a
// volume_store one; the secret goes through the secret route with an
// optional person-entered expiry, which status shows; rotate names the
// reference and its variables.
func TestOnboardingDockerExpiryAndRotate(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{docker: true})
	tid := e.tenant
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "fake", "environment": "dev", "host": fakebackend.Host}, &plan)
	if plan.Mode != "docker" || len(plan.Variables) != 1 || *plan.Variables[0].Name != "FAKE_TOKEN" || plan.Variables[0].Prompt != "The fake token" ||
		plan.Providers[0].Provider != storage.ProviderVolumeStore || plan.SuggestedExpiryDays == nil || *plan.SuggestedExpiryDays != 30 ||
		plan.Help.Link == nil || *plan.Help.Link != "https://"+fakebackend.Host+"/-/tokens?name=tg&expiryDays=30" {
		t.Errorf("plan %+v", plan)
	}
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "a/b"}}}), &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "created" || strings.Join(res.SecretsNeeded, ",") != "FAKE_TOKEN" {
		t.Fatalf("apply %+v", res)
	}
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=dev"); st.State != "secret_missing" || st.Provider == nil || *st.Provider != storage.ProviderVolumeStore {
		t.Errorf("status %+v", st)
	}
	secret := "/tenants/" + tid + "/credentials/" + *res.CredentialRefID + "/secrets/FAKE_TOKEN"
	day := func(n int) string { return time.Now().UTC().AddDate(0, 0, n).Format(time.DateOnly) }
	for _, bad := range []string{"2020-01-01", day(0), "tomorrow", day(admin.MaxExpiryDays + 2), "2027-02-30"} {
		e.apiCode(alex, 422, "invalid_expiry", "PUT", secret, map[string]string{"value": onboardSecret, "reason": reason("a bad expiry"), "expires_at": bad})
	}
	e.apiOK(alex, 200, "PUT", secret, map[string]string{"value": onboardSecret, "reason": reason("the token"), "expires_at": day(10)})
	st := e.statusOf(alex, tid, "pack_id=fake&environment=dev")
	if st.ExpiryState != "expiring" || st.ExpiresAt == nil || st.ExpiresAt.Format(time.DateOnly) != day(10) || st.SecretAgeDays == nil || *st.SecretAgeDays != 0 ||
		st.State != "not_verified" || !strings.Contains(st.NextStep, "rotate") {
		t.Errorf("status with an expiry in 10 days %+v", st)
	}
	var v admin.OnboardingVerifyResult
	e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev"}, &v)
	if v.Outcome != "healthy" {
		t.Errorf("verify %+v", v)
	}
	e.apiOK(alex, 200, "PUT", secret, map[string]string{"value": onboardSecret2, "reason": reason("a new token"), "expires_at": day(40)})
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=dev"); st.ExpiryState != "ok" || st.State != "not_verified" {
		t.Errorf("status after a new secret %+v", st)
	}
	e.apiOK(alex, 200, "PUT", secret, map[string]string{"value": onboardSecret2, "reason": reason("no expiry"), "expires_at": ""})
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=dev"); st.ExpiryState != "none" || st.ExpiresAt != nil {
		t.Errorf("status with the expiry cleared %+v", st)
	}
	e.apiOK(alex, 200, "PUT", secret, map[string]string{"value": onboardSecret2, "reason": reason("expiry kept")})

	var rot admin.OnboardingRotation
	e.onboardOK(alex, tid, "rotate", map[string]any{"pack_id": "fake", "environment": "dev", "reason": "rotate the fake token"}, &rot)
	if rot.CredentialRefID != *res.CredentialRefID || strings.Join(rot.Variables, ",") != "FAKE_TOKEN" || rot.Provider != storage.ProviderVolumeStore ||
		rot.SuggestedExpiryDays == nil || *rot.SuggestedExpiryDays != 30 || rot.RotatedAt == nil {
		t.Errorf("rotate %+v", rot)
	}
	if status, code, _ := e.onboard(alex, tid, "rotate", map[string]any{"pack_id": "fake", "environment": "dev"}, nil); status != 422 || code != "reason_required" {
		t.Errorf("rotate without a reason: %d %s", status, code)
	}
	if status, code, _ := e.onboard(alex, tid, "rotate", map[string]any{"pack_id": "fake", "environment": "uat", "reason": "rotate the fake token"}, nil); status != 404 || code != "connection_not_found" {
		t.Errorf("rotate with no connection: %d %s", status, code)
	}
	if n := auditActions(t, e)[storage.ActionOnboardingRotate]; n != 1 {
		t.Errorf("%d onboarding.rotate events", n)
	}
}

// TestOnboardingRotateHostLogin: a connection on the developer's own login
// has nothing to rotate.
func TestOnboardingRotateHostLogin(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	e.onboardOK(alex, e.tenant, "apply", applyBody(map[string]any{"host": fakebackend.Host}), nil)
	if status, code, _ := e.onboard(alex, e.tenant, "rotate", map[string]any{"pack_id": "fake", "environment": "dev", "reason": "rotate the login"}, nil); status != 409 || code != "nothing_to_rotate" {
		t.Errorf("rotate the host provider: %d %s", status, code)
	}
}

// TestOnboardingVerifyReason: verify's reason is optional; a given one is
// checked as D54's are, and a missing one is recorded as a default text.
func TestOnboardingVerifyReason(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	e.onboardOK(alex, e.tenant, "apply", applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}}}), nil)
	for _, bad := range []string{"two\nlines", strings.Repeat("x", admin.MaxOptionalReason+1)} {
		if status, code, _ := e.onboard(alex, e.tenant, "verify", map[string]any{"pack_id": "fake", "environment": "dev", "reason": bad}, nil); status != 422 || code != "invalid_reason" {
			t.Errorf("reason %.10q: %d %s", bad, status, code)
		}
	}
	e.onboardOK(alex, e.tenant, "verify", map[string]any{"pack_id": "fake", "environment": "dev"}, nil)
	e.onboardOK(alex, e.tenant, "verify", map[string]any{"pack_id": "fake", "environment": "dev", "reason": "ok"}, nil)
	events := teamEvents(t, e, e.tenant, 2)
	if events[0].Action != storage.ActionOnboardingVerify || events[0].Reason != "ok" || events[1].Reason != "verified with onboarding" {
		t.Errorf("events %+v", events)
	}
}

// TestOnboardingShippedPacksInDocker: the plan of the shipped packs in
// docker mode: sf's host import with the executable data the client needs,
// twg's suggested expiry and glab's link.
func TestOnboardingShippedPacksInDocker(t *testing.T) {
	t.Parallel()
	e := newM7bEnv(t, true, "")
	tid := e.tenant
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "sf", "environment": "dev"}, &plan)
	hi := plan.HostImport
	if hi == nil || hi.Variable != "SFDX_AUTH_URL" || hi.Value != "result.sfdxAuthUrl" || hi.Answers["org"] != "result.username" || !hi.ClientOnly ||
		strings.Join(hi.Args, " ") != "org display --verbose --json --target-org <org>" || hi.Executable.Linux == "" {
		t.Errorf("sf host import %+v", hi)
	}
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "twg", "host": "site.example.test"}, &plan)
	if plan.SuggestedExpiryDays == nil || *plan.SuggestedExpiryDays != 30 || plan.HostImport != nil {
		t.Errorf("twg plan %+v", plan)
	}
	if deref(plan.HostExample) != "jira.example.test" {
		t.Errorf("twg's example host %v", plan.HostExample)
	}
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "glab"}, &plan)
	if plan.Help == nil || plan.Help.Link != nil || !plan.Help.LinkNeedsHost {
		t.Errorf("glab plan without a host %+v", plan.Help)
	}
	// Each pack's own example host for the host field (onboarding.host_example).
	if deref(plan.HostExample) != "gitlab.example.test" {
		t.Errorf("glab's example host %v", plan.HostExample)
	}
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "glab", "host": "gitlab.example.test"}, &plan)
	if plan.Help.Link == nil || !strings.HasPrefix(*plan.Help.Link, "https://gitlab.example.test/-/user_settings/personal_access_tokens?") {
		t.Errorf("glab link %+v", plan.Help)
	}

	// Every pack with a block is listed; one without a connection is
	// not_started.
	var list admin.OnboardingStatusList
	e.onboardOK(alex, tid, "", nil, &list)
	got := map[string]string{}
	for _, it := range list.Items {
		got[it.PackID] = it.State
	}
	if got["twg"] != "not_started" || got["fake"] != "" {
		t.Errorf("status list %v", got)
	}
}

// TestOnboardingEnablesOnlySafeReads (threats C15 and
// C17): applying onboarding for every shipped pack (copies run by the fake,
// in the cores whose tests already carry them: docker mode for twg, gcx, sf,
// and glab; local mode for gcx, rd and m365, for the fake MCP pack, and for consul) enables exactly the pack's default reads, and
// every command enabled afterwards is a read that never prints a credential
// or reads the caller's working folder. The loader's side is
// TestOnboardingNamesSafeReadsOnly in internal/pack.
func TestOnboardingEnablesOnlySafeReads(t *testing.T) {
	withOSStore(t, true)
	extra := map[string]map[string]any{
		"gcx": {"choice": 1},
	}
	done := map[string]bool{}
	for _, e := range []*env{newM7bEnv(t, true, ""), newCLIPacksEnv(t), newM5Env(t, m5Options{}), newConsulEnv(t)} {
		tid := e.tenant
		var packIDs []string
		for id := range e.core.byID {
			packIDs = append(packIDs, id)
		}
		sort.Strings(packIDs)
		for _, id := range packIDs {
			p := e.core.byID[id].pack
			if p.Onboarding == nil || (e.core.Docker() && p.ContainerRefusal() != "") {
				continue
			}
			mode := map[bool]string{true: "docker", false: "local"}[e.core.Docker()]
			b := map[string]any{"pack_id": id, "host": id + ".example.test", "via": "cli", "reason": "onboard " + id + " to check what it enables"}
			if policy.HasEnvironments(p) {
				b["environment"] = "uat"
			}
			for k, v := range extra[id] {
				b[k] = v
			}
			var res admin.OnboardingResult
			if status, code, data := e.onboard(alex, tid, "apply", b, &res); status != 200 {
				t.Errorf("%s (%s): apply %d %s: %s", id, mode, status, code, scrub(data))
				continue
			}
			if s := stepOf(t, res.Steps, "enable"); s.State != "created" && s.State != "exists" {
				t.Errorf("%s (%s): enable step %+v", id, mode, s)
			}
			var cmds struct {
				Items []admin.CommandView `json:"items"`
			}
			if err := json.Unmarshal(e.apiOK(alex, 200, "GET", "/tenants/"+tid+"/commands?pack_id="+id+"&limit=200", nil), &cmds); err != nil || len(cmds.Items) == 0 {
				t.Fatalf("%s: commands: %v", id, err)
			}
			enabled := map[string]bool{}
			for _, c := range cmds.Items {
				if c.Setting == nil || !c.Setting.Enabled {
					continue
				}
				enabled[c.Path] = true
				if c.Operation != "read" || c.ExposesCredentials || c.NeedsLocalFiles {
					t.Errorf("%s (%s): onboarding enabled %q, a %s command (prints a credential: %t, reads the working folder: %t)",
						id, mode, c.Path, c.Operation, c.ExposesCredentials, c.NeedsLocalFiles)
				}
				if !slices.Contains(p.Onboarding.DefaultReads, c.Path) {
					t.Errorf("%s (%s): onboarding enabled %q, which is not a default read", id, mode, c.Path)
				}
			}
			for _, r := range p.Onboarding.DefaultReads {
				if !enabled[r] {
					t.Errorf("%s (%s): the default read %q is not enabled", id, mode, r)
				}
			}
			done[id] = true
		}
	}
	shipped, err := pack.LoadDir(filepath.Join("..", "..", "packs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range shipped {
		if p.Onboarding != nil && !done[p.ID] {
			t.Errorf("pack %s was not onboarded by this test", p.ID)
		}
	}
}

// TestOnboardingRunsReadsOnly (threat C15): the verify
// and listing reads run only a read that never prints a credential or reads
// the caller's working folder, and apply never enables anything else, even
// when the pack in memory says otherwise (the loader refuses such a block;
// this is the core's own check behind it): the verify command turned into a
// write or a working-folder read, the block's verify or listing naming a
// write, and default_reads naming a write, a credential-printing read or a
// working-folder read, which plan and apply refuse before anything is read
// or written (D96). Nothing runs, and the write is never reviewed or
// enabled.
func TestOnboardingRunsReadsOnly(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{})
	tid := e.tenant
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}}}), nil)
	verify := map[string]any{"pack_id": "fake", "environment": "dev"}
	listing := map[string]any{"pack_id": "fake", "environment": "dev", "kind": "repository"}
	var v admin.OnboardingVerifyResult
	if e.onboardOK(alex, tid, "verify", verify, &v); v.Outcome != "healthy" {
		t.Fatalf("verify %+v", v)
	}
	fake := e.core.byID["fake"].pack
	g := fake.Grammars[0].Grammar
	ob := fake.Onboarding
	runs := len(e.records())
	refused := func(what, route string, body map[string]any) {
		t.Helper()
		if status, code, _ := e.onboard(alex, tid, route, body, nil); status != 409 || code != "operation_not_available" {
			t.Errorf("%s: %s answered %d %s, want 409 operation_not_available", what, route, status, code)
		}
	}
	for _, c := range []struct {
		what string
		path string
		set  func(*pack.Command)
	}{
		{"the verify read made a write", "echo", func(c *pack.Command) { c.Operation = "write" }},
		{"the verify read made a working-folder read", "echo", func(c *pack.Command) { c.NeedsLocalFiles = true }},
		{"the listing read made a write", "items", func(c *pack.Command) { c.Operation = "write" }},
	} {
		cmd := g.FindCommand(c.path)
		saved := *cmd
		c.set(cmd)
		route, body := "verify", verify
		if c.path == "items" {
			route, body = "targets", listing
		}
		refused(c.what, route, body)
		*cmd = saved
	}
	// The block naming the grammar's write as its verify or listing read.
	savedVerify, savedTargets := ob.Verify, ob.TargetsFrom
	ob.Verify = &pack.OnboardingRead{Command: "push"}
	refused("verify names push", "verify", verify)
	ob.Verify = savedVerify
	ob.TargetsFrom = []pack.TargetsFrom{{Kind: "repository", OnboardingRead: pack.OnboardingRead{Command: "push"}, Items: "items", Value: "path"}}
	refused("the listing names push", "targets", listing)
	ob.TargetsFrom = savedTargets
	if n := len(e.records()); n != runs {
		t.Errorf("%d reads ran or were recorded after the refusals", n-runs)
	}
	for _, rec := range e.records() {
		if rec.CommandPath == "push" {
			t.Errorf("push was decided: %+v", rec)
		}
	}

	// default_reads naming the write, or a read that prints a credential
	// (D96): plan and apply refuse the whole run before anything is read or
	// written. No step runs, no event is written, push is neither reviewed
	// nor enabled, and the tenant's policy is unchanged.
	pushState := func() (review string, enabled bool) {
		e.write(func(tx storage.Tx) error {
			c, err := tx.Platform().FindCommand("fake", "push")
			if err != nil {
				return err
			}
			review = c.ReviewState
			s, err := tx.Tenant(tid).GetCommandSetting("fake", "push", "")
			enabled = err == nil && s.Enabled
			return nil
		})
		return review, enabled
	}
	reviewBefore, _ := pushState()
	if reviewBefore == storage.ReviewReviewed {
		t.Fatal("push is reviewed before the test; it could not show a review")
	}
	savedReads := ob.DefaultReads
	t.Cleanup(func() { ob.DefaultReads = savedReads })
	before, set := auditActions(t, e), e.current(tid)
	for _, c := range []struct {
		what  string
		reads []string
		mark  func(bool)
	}{
		{"push among the default reads", append(append([]string(nil), savedReads...), "push"), func(bool) {}},
		{"a default read that prints a credential", savedReads, func(on bool) { g.FindCommand("show").ExposesCredentials = on }},
		{"a default read of the working folder", savedReads, func(on bool) { g.FindCommand("show").NeedsLocalFiles = on }},
	} {
		ob.DefaultReads = c.reads
		c.mark(true)
		for route, body := range map[string]map[string]any{
			"plan":  {"pack_id": "fake", "environment": "dev", "host": fakebackend.Host},
			"apply": applyBody(map[string]any{"host": fakebackend.Host}),
		} {
			if status, code, _ := e.onboard(alex, tid, route, body, nil); status != 409 || code != "operation_not_available" {
				t.Errorf("%s: %s answered %d %s, want 409 operation_not_available", c.what, route, status, code)
			}
		}
		c.mark(false)
		ob.DefaultReads = savedReads
	}
	if after := auditActions(t, e); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("a refused apply wrote events: %v, then %v", before, after)
	}
	if e.current(tid).Version.ID != set.Version.ID {
		t.Error("a refused apply wrote a policy version")
	}
	if review, enabled := pushState(); review != reviewBefore || enabled {
		t.Errorf("push after the refused applies: review %s (was %s), enabled %t", review, reviewBefore, enabled)
	}
	if n := len(e.records()); n != runs {
		t.Errorf("%d reads ran after the refused applies", n-runs)
	}
}

// TestOnboardingRefusesHostileHosts (threat C15): plan
// and apply refuse a host value that could move a credential link off the
// connection's host (a user name, a path, a backslash, a query, a fragment,
// a scheme, a trailing dot, white space, NUL, a right-to-left override)
// with invalid_upstream, and apply writes nothing; a host with a port is
// accepted, and the link keeps that host. The link check for every shipped
// pack is TestOnboardingLinksStayOnTheHost in internal/admin.
func TestOnboardingRefusesHostileHosts(t *testing.T) {
	t.Parallel()
	e := newM7bEnv(t, true, "")
	tid := e.tenant
	before := auditActions(t, e)
	for _, host := range []string{
		"alex@gitlab.example.test", "gitlab.example.test/evil.example.test", "gitlab.example.test\\evil.example.test",
		"gitlab.example.test?evil.example.test", "gitlab.example.test#evil.example.test", "https://gitlab.example.test", "//evil.example.test",
		"evil.example.test:443@gitlab.example.test", "gitlab.example.test.", " gitlab.example.test", "gitlab.example.test\x00",
		"gitlab.example.test\u202E", "\u202Egitlab.example.test",
	} {
		for _, packID := range []string{"glab", "gcx"} {
			b := map[string]any{"pack_id": packID, "host": host}
			if packID == "gcx" {
				b["environment"] = "uat"
			}
			if status, code, _ := e.onboard(alex, tid, "plan", b, nil); status != 422 || code != "invalid_upstream" {
				t.Errorf("%s plan, host %q: %d %s", packID, host, status, code)
			}
			b["via"], b["reason"] = "cli", "a hostile host"
			if packID == "gcx" {
				b["choice"] = 1
			}
			if status, code, _ := e.onboard(alex, tid, "apply", b, nil); status != 422 || code != "invalid_upstream" {
				t.Errorf("%s apply, host %q: %d %s", packID, host, status, code)
			}
		}
	}
	if after := auditActions(t, e); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("a refused apply wrote events: %v, then %v", before, after)
	}
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "glab", "host": "gitlab.example.test:8443"}, &plan)
	if plan.Help == nil || plan.Help.Link == nil || !strings.HasPrefix(*plan.Help.Link, "https://gitlab.example.test:8443/-/") {
		t.Errorf("glab plan with a port %+v", plan.Help)
	}
}

// TestOnboardingSecretsAppearNowhere extends TestSecretsAppearNowhere to
// onboarding: after plan, apply, the secret route, rotate, a listing and
// verify (whose backend's output holds the secret), no secret is in an
// onboarding answer, any other API answer, an execution row, an audit
// event, the core log or the database file.
func TestOnboardingSecretsAppearNowhere(t *testing.T) {
	t.Parallel()
	e := newOnboardEnv(t, onboardOptions{docker: true})
	tid := e.tenant
	var answers []string
	keep := func(data []byte) { answers = append(answers, string(data)) }
	keep(e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "fake", "environment": "dev", "host": fakebackend.Host}, nil))
	var res admin.OnboardingResult
	keep(e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "g/repo-1"}}}), &res))
	secret := "/tenants/" + tid + "/credentials/" + *res.CredentialRefID + "/secrets/FAKE_TOKEN"
	keep(e.apiOK(alex, 200, "PUT", secret, map[string]string{"value": onboardSecret, "reason": reason("the token")}))
	var tg admin.OnboardingTargets
	keep(e.onboardOK(alex, tid, "targets", map[string]any{"pack_id": "fake", "environment": "dev", "kind": "repository"}, &tg))
	if tg.Outcome != "listed" || len(tg.Choices) != 3 {
		t.Errorf("targets %+v", tg)
	}
	var v admin.OnboardingVerifyResult
	keep(e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev"}, &v))
	if v.Outcome != "healthy" {
		t.Errorf("verify %+v", v)
	}
	keep(e.onboardOK(alex, tid, "rotate", map[string]any{"pack_id": "fake", "environment": "dev", "reason": "rotate the token"}, nil))
	keep(e.apiOK(alex, 200, "PUT", secret, map[string]string{"value": onboardSecret2, "reason": reason("the new token"), "expires_at": time.Now().UTC().AddDate(0, 0, 20).Format(time.DateOnly)}))
	keep(e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev"}, nil))
	keep(e.onboardOK(alex, tid, "targets", map[string]any{"pack_id": "fake", "environment": "dev", "kind": "repository"}, nil))
	keep(e.onboardOK(alex, tid, "?pack_id=fake", nil, nil))
	// A refused secret's body is never quoted either.
	_, _, data := e.api(alex, "PUT", secret, map[string]any{"value": onboardSecret, "reason": reason("bad"), "expires_at": 7})
	keep(data)
	for _, p := range []string{"/tenants/" + tid + "/credentials", "/tenants/" + tid + "/connections", "/tenants/" + tid + "/integrations?limit=200",
		"/tenants/" + tid + "/executions?limit=200", "/tenants/" + tid + "/audit-events?limit=200", "/audit-events?limit=200", "/tenants/" + tid + "/dashboard"} {
		keep(e.apiOK(alex, 200, "GET", p, nil))
	}
	for _, rec := range e.records() {
		data, _ := json.Marshal(rec)
		keep(data)
	}
	keep([]byte(e.logs.String()))
	for _, name := range []string{"tg.db", "tg.db-wal"} {
		if data, err := os.ReadFile(filepath.Join(e.dir, name)); err == nil {
			keep(data)
		}
	}
	for i, a := range answers {
		for _, s := range []string{onboardSecret, onboardSecret2, listingSecret} {
			if strings.Contains(a, s) {
				t.Errorf("answer %d holds a secret", i) // the text itself is not printed
			}
		}
	}
}
