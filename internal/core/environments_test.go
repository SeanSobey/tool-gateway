package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of environments (decisions D81 to D83): a fresh core has
// none; a platform administrator manages the list; a person names one by id
// or label; a team's bundle carries its environments and creates the
// missing ones; a member's personal file adds to the team's policy.

// environments lists the environments as who sees them; query is "" or
// "?status=...".
func (e *env) environments(who *LocalUser, query string) []admin.EnvironmentView {
	e.t.Helper()
	var out admin.EnvironmentList
	if err := json.Unmarshal(e.apiOK(who, http.StatusOK, "GET", "/environments"+query, nil), &out); err != nil {
		e.t.Fatal(err)
	}
	return out.Items
}

// addEnvironment adds an environment through the API, as alex.
func (e *env) addEnvironment(label string, production bool) admin.EnvironmentView {
	e.t.Helper()
	var out admin.EnvironmentView
	body := map[string]any{"label": label, "is_production": production, "reason": reason("add " + label)}
	if err := json.Unmarshal(e.apiOK(alex, http.StatusCreated, "POST", "/environments", body), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// changeEnvironment posts to /environments/{id}/{route} as alex with the
// field given, and returns the status, the code and the body.
func (e *env) changeEnvironment(id, route string, field string, value any) (int, string, []byte) {
	e.t.Helper()
	body := map[string]any{"reason": reason(route + " " + id)}
	if field != "" {
		body[field] = value
	}
	return e.api(alex, "POST", "/environments/"+id+"/"+route, body)
}

// platformAudit lists the platform-level audit events with an action
// starting with prefix, oldest first.
func (e *env) platformAudit(prefix string) []*storage.AuditEvent {
	e.t.Helper()
	var out []*storage.AuditEvent
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		return tx.Platform().WalkAudit(func(ev *storage.AuditEvent) error {
			if ev.TenantID == "" && strings.HasPrefix(ev.Action, prefix) {
				out = append(out, ev)
			}
			return nil
		})
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) verifyAudit() {
	e.t.Helper()
	status, _, data := e.api(alex, "GET", "/audit-events/verify", nil)
	var res storage.VerifyResult
	if err := json.Unmarshal(data, &res); err != nil || status != 200 || !res.OK {
		e.t.Errorf("verify: %d %s", status, data)
	}
}

// TestFreshCoreHasNoEnvironments: a fresh core creates no environment, nor
// does a restart, and everything that needs one says so and how to get one;
// rules without an environment still work.
func TestFreshCoreHasNoEnvironments(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, noEnvironments: true}, onboardPack(onboardOptions{}), fakebackend.AllowAll)
	if got := e.environments(alex, ""); len(got) != 0 {
		t.Fatalf("a fresh core has environments: %+v", got)
	}
	if n := len(e.platformAudit("environment.")); n != 0 {
		t.Errorf("%d environment events on a fresh core", n)
	}
	e.stopCore()
	e.start(nil)
	if got := e.environments(alex, ""); len(got) != 0 {
		t.Fatalf("a restart created environments: %+v", got)
	}
	empty := `no environment "uat" on this core; this core has no environments yet: ` + admin.NoEnvironmentsHint
	tp := "/tenants/" + e.tenant
	refusals := []struct {
		what         string
		method, path string
		body         any
	}{
		{"a connection", "POST", tp + "/connections", map[string]any{"pack_id": "fake", "name": "c-uat", "upstream_url": "uat.example.test", "environment_id": "uat", "reason": reason("a uat connection")}},
		{"a rule", "POST", tp + "/policy/rules", ruleBody("allow", "fake", "echo", "environment_id", "uat")},
		{"a platform rule", "POST", "/platform/policy/rules", ruleBody("allow", "fake", "echo", "environment_id", "uat")},
		{"a whitelist entry", "POST", tp + "/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "u/*", "environment_id": "uat", "reason": reason("an entry")}},
		{"an onboarding plan", "POST", tp + "/onboarding/plan", map[string]any{"pack_id": "fake", "environment": "uat"}},
		{"the catalog", "GET", "/me/catalog?environment=uat", nil},
	}
	for _, r := range refusals {
		status, code, data := e.api(alex, r.method, r.path, r.body)
		var eb struct {
			Error struct{ Message string } `json:"error"`
		}
		_ = json.Unmarshal(data, &eb)
		if status != 422 || code != "unknown_environment" || eb.Error.Message != empty {
			t.Errorf("%s in uat: %d %s %q", r.what, status, code, eb.Error.Message)
		}
	}
	tok := e.sessionToken(alex)
	if status, code, data := e.apiAs(tok, "POST", tp+"/scopes", scopeBody([]string{"fake echo"}, nil, "environment", "uat")); status != 422 || code != "unknown_environment" ||
		!strings.Contains(string(data), "no environments yet") {
		t.Errorf("a scope in uat: %d %s %s", status, code, data)
	}
	if r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Env: "uat"}); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), empty) {
		t.Errorf("--env uat: %+v", r)
	}
	// Onboarding a pack with environments without naming one: the plan says
	// the core has none and how to get one, and apply refuses.
	var plan admin.OnboardingPlan
	e.onboardOK(alex, e.tenant, "plan", map[string]any{"pack_id": "fake"}, &plan)
	if s := stepOf(t, plan.Steps, "connection"); s.State != "needs_input" || !strings.Contains(s.Detail, "no environments yet: "+admin.NoEnvironmentsHint) {
		t.Errorf("plan without an environment on an empty core: %+v", s)
	}
	if status, code, data := e.onboard(alex, e.tenant, "apply", map[string]any{"pack_id": "fake", "host": "x.example.test", "via": "cli", "reason": reason("apply")}, nil); status != 422 ||
		code != "environment_required" || !strings.Contains(string(data), "tg admin environment add --label NAME") {
		t.Errorf("apply on an empty core: %d %s %s", status, code, data)
	}
	// Rules and connections without an environment still work.
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("deny", "fake", "push"))
	conn := e.addConnection(e.tenant, fakebackend.Host, "")
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 || conn.EnvironmentID != "" {
		t.Errorf("echo with no environment: %+v", r)
	}
	if got := e.environments(alex, ""); len(got) != 0 {
		t.Errorf("environments appeared: %+v", got)
	}

	// A bundle that lists only environments brings them (as the demo core
	// gets its four): the import creates each, in order. A second one with
	// other ids and the same labels is refused and changes nothing.
	envsOnly := func(ids ...string) string {
		var sb strings.Builder
		sb.WriteString("schema: tg-team-policy/v1\nname: demo-environments\nversion: 1\nenvironments:\n")
		for i, label := range []string{"dev", "sit", "uat", "prod"} {
			fmt.Fprintf(&sb, "  - {id: %s, label: %s, production: %t}\n", ids[i], label, label == "prod")
		}
		return sb.String()
	}
	first := envsOnly("d3v0000000", "s1t0000000", "u4t0000000", "pr0d000000")
	e.importBundle(alex, e.tenant, first, e.planBundle(alex, e.tenant, first))
	var got []string
	for _, v := range e.environments(alex, "") {
		got = append(got, fmt.Sprintf("%s:%s:%d:%t", v.ID, v.Label, v.Position, v.IsProduction))
	}
	if strings.Join(got, " ") != "d3v0000000:dev:1:false s1t0000000:sit:2:false u4t0000000:uat:3:false pr0d000000:prod:4:true" {
		t.Errorf("environments from the bundle: %v", got)
	}
	second := envsOnly("d3v0000001", "s1t0000001", "u4t0000001", "pr0d000001")
	e.apiCode(alex, 409, "label_taken", "POST", "/tenants/"+e.tenant+"/policy/import-plan", map[string]string{"bundle": second})
	if n := len(e.environments(alex, "")); n != 4 {
		t.Errorf("%d environments after a second bundle", n)
	}
}

// TestEnvironmentManagement covers every management route for a platform
// administrator: ids, label rules, unchanged, retired, move, the production
// flag, audit events with before and after, and a scope token refused.
func TestEnvironmentManagement(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true, noEnvironments: true}, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	idForm := regexp.MustCompile(`^[a-z0-9]{10}$`)
	uat := e.addEnvironment("UAT", false)
	if !idForm.MatchString(uat.ID) || uat.Label != "UAT" || uat.Name != "UAT" || uat.Position != 1 || uat.Status != "active" || uat.IsProduction || uat.RetiredAt != nil || uat.TenantID != nil {
		t.Fatalf("new environment %+v", uat)
	}
	prod := e.addEnvironment("  Production  ", true)
	if prod.Label != "Production" || !prod.IsProduction || prod.Position != 2 || prod.ID == uat.ID || !idForm.MatchString(prod.ID) {
		t.Errorf("trimmed production environment %+v", prod)
	}
	// Labels: 1 to 64 printable characters, no control or bidi, unique
	// among active ones case aside.
	for label, want := range map[string]struct {
		status int
		code   string
	}{
		"":                      {422, "invalid_label"},
		"   ":                   {422, "invalid_label"},
		strings.Repeat("a", 65): {422, "invalid_label"},
		"de\tv":                 {422, "invalid_label"},
		"de\nv":                 {422, "invalid_label"},
		"d\u202eev":             {422, "invalid_label"},
		"de\u200bv":             {422, "invalid_label"},
		"uat":                   {409, "label_taken"},
		" PRODUCTION ":          {409, "label_taken"},
	} {
		e.apiCode(alex, want.status, want.code, "POST", "/environments", map[string]any{"label": label, "reason": reason("a bad label")})
	}
	// A label may not be an environment's id, active or retired, case aside.
	e.apiCode(alex, 422, "invalid_label", "POST", "/environments", map[string]any{"label": prod.ID, "reason": reason("an id as a label")})
	e.apiCode(alex, 422, "invalid_label", "POST", "/environments", map[string]any{"label": strings.ToUpper(uat.ID), "reason": reason("an id as a label")})
	e.apiCode(alex, 422, "missing_field", "POST", "/environments", map[string]any{"reason": reason("no label")})
	e.apiCode(alex, 422, "reason_required", "POST", "/environments", map[string]any{"label": "qa"})
	e.apiCode(alex, 422, "invalid_description", "POST", "/environments", map[string]any{"label": "qa", "description": strings.Repeat("a", 201), "reason": reason("long")})
	e.apiCode(alex, 400, "invalid_body", "POST", "/environments", map[string]any{"label": "qa", "id": "chosen0000", "reason": reason("an id of my own")})
	if got := e.environments(alex, ""); len(got) != 2 {
		t.Fatalf("refused labels were written: %+v", got)
	}

	// Label, description and production: each changes one thing, refuses
	// a change that changes nothing, and is audited.
	ok := func(status int, code string, data []byte) admin.EnvironmentView {
		t.Helper()
		var v admin.EnvironmentView
		if status != 200 || json.Unmarshal(data, &v) != nil {
			t.Fatalf("%d %s %s", status, code, data)
		}
		return v
	}
	refused := func(wantStatus int, wantCode string) func(int, string, []byte) {
		return func(status int, code string, data []byte) {
			t.Helper()
			if status != wantStatus || code != wantCode {
				t.Errorf("%d %s, want %d %s: %s", status, code, wantStatus, wantCode, data)
			}
		}
	}
	if v := ok(e.changeEnvironment(uat.ID, "label", "label", "Acceptance")); v.Label != "Acceptance" || v.ID != uat.ID {
		t.Errorf("relabelled %+v", v)
	}
	refused(409, "unchanged")(e.changeEnvironment(uat.ID, "label", "label", " Acceptance "))
	refused(409, "label_taken")(e.changeEnvironment(uat.ID, "label", "label", "production"))
	refused(422, "invalid_label")(e.changeEnvironment(uat.ID, "label", "label", ""))
	refused(422, "invalid_label")(e.changeEnvironment(uat.ID, "label", "label", prod.ID))
	refused(422, "invalid_label")(e.changeEnvironment(uat.ID, "label", "label", uat.ID))
	if v := ok(e.changeEnvironment(uat.ID, "label", "label", "acceptance")); v.Label != "acceptance" {
		t.Errorf("a change of case %+v", v)
	}
	refused(400, "invalid_body")(e.api(alex, "POST", "/environments/"+uat.ID+"/label", map[string]any{"label": "x", "description": "y", "reason": reason("two at once")}))
	refused(422, "missing_field")(e.changeEnvironment(uat.ID, "label", "", nil))
	if v := ok(e.changeEnvironment(uat.ID, "describe", "description", " User acceptance test ")); v.Description != "User acceptance test" {
		t.Errorf("described %+v", v)
	}
	refused(409, "unchanged")(e.changeEnvironment(uat.ID, "describe", "description", "User acceptance test"))
	refused(422, "invalid_description")(e.changeEnvironment(uat.ID, "describe", "description", "a\u202eb"))
	if v := ok(e.changeEnvironment(uat.ID, "production", "is_production", true)); !v.IsProduction {
		t.Errorf("production %+v", v)
	}
	refused(409, "unchanged")(e.changeEnvironment(uat.ID, "production", "is_production", true))
	if v := ok(e.changeEnvironment(uat.ID, "production", "is_production", false)); v.IsProduction {
		t.Errorf("production off %+v", v)
	}
	// The path takes the id only.
	refused(404, "environment_not_found")(e.changeEnvironment("acceptance", "label", "label", "x"))
	refused(404, "environment_not_found")(e.changeEnvironment(strings.ToUpper(uat.ID), "label", "label", "x"))

	// Move: to a 1-based position among the active ones.
	dev := e.addEnvironment("dev", false)
	if dev.Position != 3 {
		t.Errorf("appended at %d", dev.Position)
	}
	ok(e.changeEnvironment(dev.ID, "move", "position", 1))
	order := func() string {
		var s []string
		for _, v := range e.environments(alex, "") {
			s = append(s, fmt.Sprintf("%s:%d:%s", v.Label, v.Position, v.Status))
		}
		return strings.Join(s, " ")
	}
	if got := order(); got != "dev:1:active acceptance:2:active Production:3:active" {
		t.Errorf("after the move: %s", got)
	}
	refused(409, "unchanged")(e.changeEnvironment(dev.ID, "move", "position", 1))
	refused(422, "invalid_position")(e.changeEnvironment(dev.ID, "move", "position", 0))
	refused(422, "invalid_position")(e.changeEnvironment(dev.ID, "move", "position", 4))
	ok(e.changeEnvironment(dev.ID, "move", "position", 3))
	if got := order(); got != "acceptance:1:active Production:2:active dev:3:active" {
		t.Errorf("after the second move: %s", got)
	}

	// Retire: kept, listed after the active ones, never written to again;
	// its label may be used again.
	if v := ok(e.changeEnvironment(prod.ID, "retire", "", nil)); v.Status != "retired" || v.RetiredAt == nil {
		t.Errorf("retired %+v", v)
	}
	for route, field := range map[string]string{"label": "label", "describe": "description", "production": "is_production", "move": "position", "retire": ""} {
		var value any = "x"
		switch field {
		case "is_production":
			value = false
		case "position":
			value = 1
		}
		refused(409, "environment_retired")(e.changeEnvironment(prod.ID, route, field, value))
	}
	again := e.addEnvironment("production", true)
	if again.ID == prod.ID {
		t.Errorf("an id was reused")
	}
	// A retired environment's id is still no label.
	e.apiCode(alex, 422, "invalid_label", "POST", "/environments", map[string]any{"label": prod.ID, "reason": reason("a retired id as a label")})
	if got := order(); got != "acceptance:1:active dev:3:active production:4:active Production:2:retired" {
		t.Errorf("after the retire: %s", got)
	}
	if act := e.environments(alex, "?status=active"); len(act) != 3 {
		t.Errorf("active: %+v", act)
	}
	if ret := e.environments(alex, "?status=retired"); len(ret) != 1 || ret[0].ID != prod.ID {
		t.Errorf("retired: %+v", ret)
	}
	e.apiCode(alex, 400, "invalid_parameter", "GET", "/environments?status=gone", nil)

	// Audit: one platform event per change, with the row before and after
	// and the reason, and the chain verifies.
	counts := map[string]int{}
	for _, ev := range e.platformAudit("environment.") {
		counts[ev.Action]++
		if ev.ObjectKind != "environment" || ev.ActorPersonID != e.core.LocalPerson().ID || !strings.HasPrefix(ev.Reason, "test: ") || len(ev.After) == 0 ||
			(ev.Action != storage.ActionEnvironmentCreate && len(ev.Before) == 0) {
			t.Errorf("event %+v", ev)
		}
		if ev.Action == storage.ActionEnvironmentLabel && ev.ObjectID == uat.ID && strings.Contains(string(ev.Before), `"label":"UAT"`) &&
			!strings.Contains(string(ev.After), `"label":"Acceptance"`) {
			t.Errorf("label event %s -> %s", ev.Before, ev.After)
		}
	}
	// The move's after image holds the whole new order.
	moves := e.platformAudit(storage.ActionEnvironmentMove)
	if len(moves) == 0 {
		t.Fatal("no move event")
	}
	var moved struct {
		Order []struct {
			ID       string
			Position int
		}
	}
	if err := json.Unmarshal(moves[len(moves)-1].After, &moved); err != nil || len(moved.Order) != 3 || moved.Order[0].ID != uat.ID || moved.Order[1].ID != prod.ID ||
		moved.Order[2].ID != dev.ID || moved.Order[2].Position != 3 {
		t.Errorf("move image %s", moves[len(moves)-1].After)
	}
	want := map[string]int{storage.ActionEnvironmentCreate: 4, storage.ActionEnvironmentLabel: 2, storage.ActionEnvironmentDescribe: 1,
		storage.ActionEnvironmentProduction: 2, storage.ActionEnvironmentMove: 2, storage.ActionEnvironmentRetire: 1}
	if fmt.Sprint(counts) != fmt.Sprint(want) {
		t.Errorf("audit events %v, want %v", counts, want)
	}
	e.verifyAudit()

	// A restart creates nothing and changes nothing.
	before := order()
	e.stopCore()
	e.start(nil)
	if got := order(); got != before {
		t.Errorf("after a restart: %s, before %s", got, before)
	}

	// A scope token reads and changes nothing here.
	tok := e.sessionToken(alex)
	sc := e.newScope(tok, e.tenant, scopeBody([]string{"fake echo"}, nil))
	for _, r := range []struct{ method, path string }{{"GET", "/environments"}, {"POST", "/environments"}, {"POST", "/environments/" + dev.ID + "/retire"}} {
		if status, code, _ := e.apiAs(sc.Token, r.method, r.path, map[string]any{"label": "scoped", "reason": reason("as a scope")}); status != 403 || code != "scope_forbidden" {
			t.Errorf("%s %s with a scope token: %d %s", r.method, r.path, status, code)
		}
	}
}

// TestEnvironmentRetireInUse: retire is refused while an active connection,
// a rule or whitelist entry of a current policy version (the platform's, a
// tenant's, a profile's) or a live scope uses the environment, and not for
// a disabled connection, an older version, an execution, an expired or
// revoked scope.
func TestEnvironmentRetireInUse(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true}, fakebackend.AllowAll)
	fc := e.clock()
	tp := "/tenants/" + e.tenant
	tenantName := e.core.LocalPerson().DisplayName
	retire := func(id string) (int, string, string) {
		t.Helper()
		status, code, data := e.changeEnvironment(id, "retire", "", nil)
		var eb struct {
			Error struct{ Message string } `json:"error"`
		}
		_ = json.Unmarshal(data, &eb)
		return status, code, eb.Error.Message
	}
	blocked := func(id, want string) {
		t.Helper()
		if status, code, msg := retire(id); status != 409 || code != "environment_in_use" || !strings.Contains(msg, want) {
			t.Errorf("retire %s: %d %s %q, want environment_in_use with %q", id, status, code, msg, want)
		}
	}
	retired := func(id string) {
		t.Helper()
		if status, code, msg := retire(id); status != 200 {
			t.Errorf("retire %s: %d %s %s", id, status, code, msg)
		}
	}

	// An active connection, in any tenant; a disabled one does not count,
	// nor do the executions it ran.
	uat := e.envID(e.tenant, "uat")
	conn := e.addEnvConnection(e.tenant, "uat.example.test", uat)
	if r := e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Env: "uat"}); r.ExitCode != 0 {
		t.Fatalf("echo in uat: %+v", r)
	}
	blocked(uat, "1 active connection (tenant "+tenantName+")")
	if _, _, msg := retire(uat); strings.Contains(msg, "uat.example.test") || strings.Contains(msg, conn.Name) || strings.Contains(msg, conn.ID) {
		t.Errorf("the refusal names a row: %s", msg)
	}
	e.apiOK(alex, 200, "POST", tp+"/connections/"+conn.ID+"/disable", map[string]string{"reason": reason("disable uat")})
	retired(uat)
	// Views of stored rows keep showing a retired environment, by its
	// label, marked retired (D83); pickers list active ones only.
	var integ struct {
		Items []admin.IntegrationView
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/integrations", nil), &integ)
	shown := false
	for _, it := range integ.Items {
		for _, c := range it.Connections {
			if c.ID == conn.ID {
				shown = c.Environment != nil && c.Environment.ID == uat && c.Environment.Label == "uat" && c.Environment.Status == "retired"
			}
		}
		for _, v := range it.Environments {
			if v.ID == uat {
				t.Errorf("the picker lists retired uat")
			}
		}
	}
	if !shown {
		t.Errorf("the disabled connection in retired uat does not show its environment: %+v", integ.Items)
	}
	var cv admin.ConnectionView
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/connections/"+conn.ID, nil), &cv)
	if cv.Environment == nil || cv.Environment.Label != "uat" || cv.Environment.Status != "retired" {
		t.Errorf("GET connection: %+v", cv.Environment)
	}
	var execs struct {
		Items []admin.ExecutionView
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/executions", nil), &execs)
	if len(execs.Items) == 0 || execs.Items[0].Environment == nil || execs.Items[0].Environment.Label != "uat" || execs.Items[0].Environment.Status != "retired" {
		t.Errorf("executions: %+v", execs.Items)
	}

	// A tenant rule in the current version; removed, the older version
	// that holds it does not count.
	sit := e.envID(e.tenant, "sit")
	added := detail(t, e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", "fake", "echo", "environment_id", "sit")))
	var ruleID string
	for _, r := range added.Rules {
		if r.EnvironmentID != nil && *r.EnvironmentID == sit {
			ruleID = r.ID
		}
	}
	blocked(sit, "1 rule in a current policy version (tenant "+tenantName+")")
	e.apiOK(alex, 201, "POST", tp+"/policy/rules/"+ruleID+"/remove", map[string]string{"reason": reason("drop the sit rule")})
	retired(sit)
	older := detail(t, e.apiOK(alex, 200, "GET", tp+"/policy/versions/"+itoa(added.Version.Number), nil))
	found := false
	for _, r := range older.Rules {
		if r.ID == ruleID {
			found = r.Environment != nil && r.Environment.Label == "sit" && r.Environment.Status == "retired"
		}
	}
	if !found {
		t.Errorf("the older version's rule in retired sit: %+v", older.Rules)
	}

	// A whitelist entry, a profile's rule and a platform rule.
	dev := e.envID(e.tenant, "dev")
	e.apiOK(alex, 201, "POST", tp+"/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "d/*", "environment_id": "dev", "reason": reason("dev entry")})
	blocked(dev, "1 whitelist entry in a current policy version (tenant "+tenantName+")")
	qa := e.addEnvironment("qa", false)
	e.apiOK(alex, 201, "POST", tp+"/profiles", map[string]string{"name": "qa-reads", "reason": reason("a profile")})
	e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("allow", "fake", "show", "subject_kind", "profile", "subject_id", "qa-reads", "environment_id", "qa"))
	blocked(qa.ID, "1 rule in a current policy version")
	stage := e.addEnvironment("stage", false)
	e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("deny", "fake", "push", "environment_id", stage.ID))
	blocked(stage.ID, "1 rule in a current policy version (the platform)")

	// A scope until it expires; another until it is revoked.
	prod := e.envID(e.tenant, "prod")
	tok := e.sessionToken(alex)
	short := e.newScope(tok, e.tenant, scopeBody([]string{"fake echo"}, nil, "environment", "PROD", "ttl_seconds", 60))
	if short.Scope.EnvironmentID == nil || *short.Scope.EnvironmentID != prod {
		t.Fatalf("scope environment %v", short.Scope.EnvironmentID)
	}
	blocked(prod, "1 scope that is neither revoked nor expired (tenant "+tenantName+")")
	fc.add(2 * time.Minute)
	trial := e.addEnvironment("trial", false)
	long := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil, "environment", "trial"))
	blocked(trial.ID, "1 scope")
	// The caller's own policy view names the scope's environment.
	var mine admin.CallerPolicyView
	e.meRead(long.Token, "GET", "/me/policy", nil, &mine)
	if len(mine.Scopes) != 1 || mine.Scopes[0].Environment == nil || mine.Scopes[0].Environment.ID != trial.ID ||
		mine.Scopes[0].Environment.Label != "trial" || mine.Scopes[0].Environment.Status != "active" {
		t.Errorf("caller policy scopes: %+v", mine.Scopes)
	}
	retired(prod)
	e.apiOK(alex, 200, "POST", tp+"/scopes/"+long.Scope.ID+"/revoke", map[string]string{"reason": reason("revoke")})
	retired(trial.ID)
	var sv admin.ScopeView
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/scopes/"+long.Scope.ID, nil), &sv)
	if sv.Environment == nil || sv.Environment.Label != "trial" || sv.Environment.Status != "retired" {
		t.Errorf("scope in retired trial: %+v", sv.Environment)
	}
	// Audit images hold environment ids only.
	for _, ev := range e.tenantAudit(e.tenant) {
		if ev.Action == storage.ActionScopeCreate && ev.ObjectID == long.Scope.ID &&
			(!strings.Contains(string(ev.After), trial.ID) || strings.Contains(string(ev.After), "\"label\"")) {
			t.Errorf("scope.create image %s", ev.After)
		}
	}

	// A version that names a retired environment never becomes current
	// again: rollback to the one with the sit rule is refused, naming sit.
	status, code, data := e.api(alex, "POST", tp+"/policy/rollback", map[string]any{"version": added.Version.Number, "reason": reason("back to the sit rule")})
	if status != 409 || code != "environment_retired" || !strings.Contains(string(data), "sit ("+sit+")") {
		t.Errorf("rollback to a version in retired sit: %d %s %s", status, code, data)
	}
	// Export never lists a retired environment, and refuses a current
	// version that still names one (written here as an older core might
	// have left it).
	exp := e.exportBundle(alex, e.tenant, "?name=team")
	if strings.Contains(exp.Bundle, sit) || strings.Contains(exp.Bundle, uat) {
		t.Errorf("the export lists a retired environment:\n%s", exp.Bundle)
	}
	cur := e.current(e.tenant)
	rules := append([]*storage.Rule(nil), cur.Rules...)
	rules = append(rules, &storage.Rule{Effect: storage.EffectDeny, SubjectKind: storage.SubjectTenant, SubjectID: e.tenant, PackID: "fake", CommandPattern: "sleep", EnvironmentIDs: []string{sit}})
	e.write(func(tx storage.Tx) error {
		_, _, _, err := storage.WriteVersion(tx.Tenant(e.tenant), storage.TenantPolicyName, e.core.LocalPerson().ID, "test: a rule in retired sit", time.Now(), rules, cur.Whitelist)
		return err
	})
	if status, code, data := e.api(alex, "GET", tp+"/policy/export", nil); status != 409 || code != "environment_retired" || !strings.Contains(string(data), "sit ("+sit+")") {
		t.Errorf("export of a version in retired sit: %d %s %s", status, code, data)
	}
	e.verifyAudit()
}

// TestEnvironmentResolution: wherever a person names an environment, the id
// or the current label is taken (the label case aside, active ones only),
// and every refusal is the one message, with "(retired)" for a retired one.
func TestEnvironmentResolution(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, onboardPack(onboardOptions{}), fakebackend.AllowAll)
	tp := "/tenants/" + e.tenant
	uat, sit := e.envID(e.tenant, "uat"), e.envID(e.tenant, "sit")
	// By label in another case, and by id.
	var conn admin.ConnectionView
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "fake-uat", "upstream_url": "uat.example.test",
		"environment_id": "Uat", "reason": reason("by label")}), &conn)
	if conn.EnvironmentID == nil || *conn.EnvironmentID != uat {
		t.Errorf("connection by label: %+v", conn.EnvironmentID)
	}
	rules := detail(t, e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("deny", "fake", "push", "environment_id", "UAT")))
	byID := detail(t, e.apiOK(alex, 201, "POST", tp+"/policy/rules", ruleBody("deny", "fake", "spawn", "environment_id", sit)))
	envOf := func(d admin.PolicyDetailView, pattern string) string {
		for _, r := range d.Rules {
			if r.CommandPattern == pattern && r.EnvironmentID != nil {
				return *r.EnvironmentID
			}
		}
		return ""
	}
	if envOf(rules, "push") != uat || envOf(byID, "spawn") != sit {
		t.Errorf("rules: %+v", byID.Rules)
	}
	e.apiOK(alex, 201, "POST", tp+"/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "u/*", "environment_id": "uAT", "reason": reason("entry")})
	e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("deny", "fake", "flood", "environment_id", "Prod"))
	sc := e.newScope(e.sessionToken(alex), e.tenant, scopeBody([]string{"fake echo"}, nil, "environment", " uat "))
	if sc.Scope.EnvironmentID == nil || *sc.Scope.EnvironmentID != uat {
		t.Errorf("scope by label: %v", sc.Scope.EnvironmentID)
	}
	e.apiOK(alex, 200, "GET", "/me/catalog?environment=UAT", nil)
	e.apiOK(alex, 200, "GET", "/me/catalog?environment="+uat, nil)
	var plan admin.OnboardingPlan
	e.onboardOK(alex, e.tenant, "plan", map[string]any{"pack_id": "fake", "environment": "UAT"}, &plan)
	if plan.EnvironmentID == nil || *plan.EnvironmentID != uat || deref(plan.Environment) != "uat" {
		t.Errorf("onboarding plan by label: %v %v", plan.EnvironmentID, plan.Environment)
	}
	runIn := func(env, envVar string) *wire.ExecResponse {
		return e.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "-R", "a/b"}, Env: env, EnvVar: envVar})
	}
	for _, ref := range []string{"uat", "UAT", uat} {
		if r := runIn(ref, ""); r.ExitCode != 0 {
			t.Errorf("--env %s: %+v", ref, r)
		}
		if r := runIn("", ref); r.ExitCode != 0 {
			t.Errorf("TG_ENV=%s: %+v", ref, r)
		}
	}

	// A new label: the old one is refused with the one message, the new
	// one and the id work.
	e.apiOK(alex, 200, "POST", "/environments/"+uat+"/label", map[string]any{"label": "acceptance", "reason": reason("rename uat")})
	list := func() string {
		var s []string
		for _, v := range e.environments(alex, "?status=active") {
			s = append(s, v.Label+" ("+v.ID+")")
		}
		return strings.Join(s, ", ")
	}
	want := `no environment "uat" on this core; this core has: ` + list()
	if r := runIn("uat", ""); r.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(r), want) {
		t.Errorf("--env uat after the new label: %q, want %q", messages(r), want)
	}
	if r := runIn("Acceptance", ""); r.ExitCode != 0 {
		t.Errorf("--env Acceptance: %+v", r)
	}
	message := func(data []byte) string {
		var eb struct {
			Error struct{ Message string } `json:"error"`
		}
		_ = json.Unmarshal(data, &eb)
		return eb.Error.Message
	}
	if status, code, data := e.api(alex, "POST", tp+"/policy/rules", ruleBody("deny", "fake", "show", "environment_id", "uat")); status != 422 || code != "unknown_environment" || message(data) != want {
		t.Errorf("a rule in uat after the new label: %d %s %s", status, code, data)
	}

	// A retired environment: by label or id, "(retired)".
	e.apiOK(alex, 200, "POST", "/environments/"+e.envID(e.tenant, "dev")+"/retire", map[string]any{"reason": reason("retire dev")})
	retiredMsg := `no environment "dev" on this core (retired); this core has: ` + list()
	if r := runIn("dev", ""); !strings.Contains(messages(r), retiredMsg) {
		t.Errorf("--env dev retired: %q, want %q", messages(r), retiredMsg)
	}
	if status, code, data := e.api(alex, "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "fake-dev", "upstream_url": "dev.example.test",
		"environment_id": "DEV", "reason": reason("a dev connection")}); status != 422 || code != "unknown_environment" ||
		message(data) != strings.Replace(retiredMsg, `"dev"`, `"DEV"`, 1) {
		t.Errorf("a connection in retired dev: %d %s %s", status, code, data)
	}
	if status, code, data := e.apiAs(e.sessionToken(alex), "POST", tp+"/scopes", scopeBody([]string{"fake echo"}, nil, "environment", "dev")); status != 422 || code != "unknown_environment" ||
		!strings.Contains(string(data), "(retired)") {
		t.Errorf("a scope in retired dev: %d %s %s", status, code, data)
	}
	if status, code, data := e.onboard(alex, e.tenant, "plan", map[string]any{"pack_id": "fake", "environment": "dev"}, nil); status != 422 || code != "unknown_environment" ||
		message(data) != retiredMsg {
		t.Errorf("onboarding in retired dev: %d %s %s", status, code, data)
	}
	// The pickers list active environments only.
	var integ struct {
		Items []admin.IntegrationView `json:"items"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/integrations", nil), &integ)
	for _, it := range integ.Items {
		for _, v := range it.Environments {
			if v.Status != "active" || v.Label == "dev" {
				t.Errorf("integrations list %+v", v)
			}
		}
	}
}

// bundleText fills a bundle's environments: %[1]s is uat's id, %[2]s
// prod's.
func bundleText(format string, a ...any) string { return fmt.Sprintf(format, a...) }

// TestBundleEnvironments: an export lists exactly the environments it uses,
// by id with the label beside it; a plan says per environment whether it is
// here, will be created, or cannot be (retired, a label clash, a caller who
// is not a platform administrator); an import creates the missing ones with
// the same ids; a lead's bundle round-trips to an empty member core.
func TestBundleEnvironments(t *testing.T) {
	t.Parallel()
	lead := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true, OptionalTarget: true}, fakebackend.AllowAll)
	lt := "/tenants/" + lead.tenant
	uat, prod, dev := lead.envID(lead.tenant, "uat"), lead.envID(lead.tenant, "prod"), lead.envID(lead.tenant, "dev")
	lead.apiOK(alex, 200, "POST", "/environments/"+uat+"/describe", map[string]any{"description": "User acceptance test", "reason": reason("describe uat")})
	lead.apiOK(alex, 201, "POST", lt+"/policy/rules", ruleBody("allow", "fake", "show", "environment_id", "uat"))
	lead.apiOK(alex, 201, "POST", lt+"/policy/rules", ruleBody("deny", "fake", "push", "environment_id", "prod"))
	lead.apiOK(alex, 201, "POST", lt+"/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "u/*", "environment_id": "uat", "reason": reason("uat entry")})
	lead.addEnvConnection(lead.tenant, "dev.example.test", dev)
	exp := lead.exportBundle(alex, lead.tenant, "?name=lead-team")
	b, err := policy.ParseBundle([]byte(exp.Bundle))
	if err != nil {
		t.Fatal(err)
	}
	// The team's list: every active environment in order, sit too though
	// nothing names it; a retired one is not listed.
	sit := lead.envID(lead.tenant, "sit")
	qa := lead.addEnvironment("qa", false)
	lead.apiOK(alex, 200, "POST", "/environments/"+qa.ID+"/retire", map[string]any{"reason": reason("retire qa")})
	exp = lead.exportBundle(alex, lead.tenant, "?name=lead-team")
	if b, err = policy.ParseBundle([]byte(exp.Bundle)); err != nil {
		t.Fatal(err)
	}
	wantEnvs := []policy.BundleEnvironment{{ID: dev, Label: "dev"}, {ID: sit, Label: "sit"}, {ID: uat, Label: "uat", Description: "User acceptance test"}, {ID: prod, Label: "prod", Production: true}}
	if fmt.Sprint(b.Environments) != fmt.Sprint(wantEnvs) {
		t.Errorf("exported environments %+v, want %+v", b.Environments, wantEnvs)
	}
	if strings.Contains(exp.Bundle, qa.ID) {
		t.Errorf("the export lists retired qa:\n%s", exp.Bundle)
	}
	for _, s := range []string{"environment:\n      id: " + uat + "\n      label: uat\n", "environment:\n      id: " + prod + "\n      label: prod\n"} {
		if !strings.Contains(exp.Bundle, s) {
			t.Errorf("the export lacks %q:\n%s", s, exp.Bundle)
		}
	}

	// An empty member core. A tenant administrator who is not a platform
	// administrator is told a platform administrator must import, and the
	// import is refused with nothing written.
	member := newEnvWith(t, envOptions{noConnection: true, noEnvironments: true}, fakebackend.PackOptions{HasEnvironments: true, OptionalTarget: true}, "")
	_, drewTenant := member.addPerson(drew)
	dplan := member.planBundle(drew, drewTenant, exp.Bundle)
	for _, pe := range dplan.Environments {
		if pe.Action != "needs_platform_admin" || pe.Message == nil {
			t.Errorf("drew's plan %+v", pe)
		}
	}
	before := member.tenantState(drewTenant)
	if status, code, data := member.api(drew, "POST", "/tenants/"+drewTenant+"/policy/import", importBody(exp.Bundle, dplan)); status != 403 || code != "platform_admin_required" ||
		!strings.Contains(string(data), "uat ("+uat+")") {
		t.Errorf("drew's import: %d %s %s", status, code, data)
	}
	if after := member.tenantState(drewTenant); fmt.Sprint(after) != fmt.Sprint(before) || len(member.environments(alex, "")) != 0 {
		t.Errorf("a refused import wrote: %+v -> %+v", before, after)
	}

	// A label clash: this core's dev has another id. Retired, its label is
	// free again, and the plan creates the lead's dev.
	local := member.addEnvironment("DEV", false)
	if status, code, data := member.api(alex, "POST", "/tenants/"+member.tenant+"/policy/import-plan", map[string]string{"bundle": exp.Bundle}); status != 409 || code != "label_taken" ||
		!strings.Contains(string(data), "environments[0]: ") || !strings.Contains(string(data), local.ID) || !strings.Contains(string(data), dev) {
		t.Errorf("label clash: %d %s %s", status, code, data)
	}
	member.apiOK(alex, 200, "POST", "/environments/"+local.ID+"/retire", map[string]any{"reason": reason("make way for the team's dev")})

	// The platform administrator plans and imports: every environment is
	// created with the lead's id, label, description and flag, at the end
	// of the list, audited with the import's reason.
	plan := member.planBundle(alex, member.tenant, exp.Bundle)
	for i, pe := range plan.Environments {
		if pe.Action != "create" || pe.ID != wantEnvs[i].ID || pe.Source != "team" {
			t.Errorf("plan environment %d: %+v", i, pe)
		}
	}
	res := member.importBundle(alex, member.tenant, exp.Bundle, plan)
	for _, pe := range res.Plan.Environments {
		if pe.Action != "created" {
			t.Errorf("import environment %+v", pe)
		}
	}
	got := member.environments(alex, "?status=active")
	if len(got) != 4 {
		t.Fatalf("environments after the import: %+v", got)
	}
	for i, v := range got {
		w := wantEnvs[i]
		if v.ID != w.ID || v.Label != w.Label || v.Description != w.Description || v.IsProduction != w.Production || v.Position != i+2 {
			t.Errorf("created environment %d: %+v, want %+v", i, v, w)
		}
	}
	wantReason := "import team policy lead-team v" + itoa(exp.Version) + ": " + bundleReason
	creates := member.platformAudit(storage.ActionEnvironmentCreate)
	if len(creates) != 5 { // DEV by hand, then the four of the bundle
		t.Fatalf("environment.create events %d", len(creates))
	}
	for _, ev := range creates[1:] {
		if ev.Reason != wantReason {
			t.Errorf("event reason %q", ev.Reason)
		}
	}
	var summary map[string]any
	for _, ev := range member.tenantAudit(member.tenant) {
		if ev.Action == storage.ActionPolicyBundleImport {
			_ = json.Unmarshal(ev.After, &summary)
		}
	}
	if fmt.Sprint(summary["environments_created"]) != fmt.Sprint([]any{dev, sit, uat, prod}) {
		t.Errorf("summary environments_created %v", summary["environments_created"])
	}
	member.verifyAudit()
	// The round trip: the member's core now exports the lead's policy.
	mexp := member.exportBundle(alex, member.tenant, "?name=lead-team")
	mb, err := policy.ParseBundle([]byte(mexp.Bundle))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(mb.Rules, b.Rules) || !reflect.DeepEqual(mb.Whitelist, b.Whitelist) || fmt.Sprint(mb.Environments) != fmt.Sprint(wantEnvs) {
		t.Errorf("round trip:\nlead:\n%s\nmember:\n%s", exp.Bundle, mexp.Bundle)
	}
	// The rules work by the lead's ids: a member names uat as the lead does.
	if r := member.callAs(nil, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "show", "1", "-R", "u/x"}, Env: "uat"}); !strings.Contains(messages(r), "no active connection for fake in environment uat") {
		t.Errorf("show in uat on the member's core: %+v", r)
	}

	// Planned again: every environment is here. A label changed here is
	// shown and never changed by an import; drew may import now.
	member.apiOK(alex, 200, "POST", "/environments/"+uat+"/label", map[string]any{"label": "acceptance", "reason": reason("our own name")})
	again := member.planBundle(alex, member.tenant, exp.Bundle)
	for _, pe := range again.Environments {
		switch {
		case pe.Action != "exists":
			t.Errorf("second plan %+v", pe)
		case pe.ID == uat && (pe.Label != "acceptance" || pe.LabelDiffers == nil || pe.LabelDiffers.Here != "acceptance" || pe.LabelDiffers.File != "uat" ||
			pe.ProductionDiffers != nil || !strings.Contains(deref(pe.Message), "changes neither")):
			t.Errorf("label differs %+v", pe)
		case pe.ID != uat && (pe.LabelDiffers != nil || pe.ProductionDiffers != nil):
			t.Errorf("same label %+v", pe)
		}
	}
	// A file that labels this core's production environment "dev" and
	// unmarks it: the plan shows prod as this core has it, both
	// differences, and every line by this core's label.
	spoof := "schema: tg-team-policy/v1\nname: spoof\nversion: 1\nenvironments:\n  - {id: " + prod + ", label: dev, production: false}\n" +
		"rules:\n  - {effect: deny, subject: {kind: tenant}, pack: fake, command: spawn, environment: {id: " + prod + ", label: dev}}\n" +
		"whitelist:\n  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: \"s/*\", environment: {id: " + prod + ", label: dev}}\n"
	sp := member.planBundle(alex, member.tenant, spoof)
	if len(sp.Environments) != 1 {
		t.Fatalf("spoof plan environments %+v", sp.Environments)
	}
	pe := sp.Environments[0]
	if pe.Action != "exists" || pe.Label != "prod" || !pe.Production || pe.LabelDiffers == nil || pe.LabelDiffers.Here != "prod" || pe.LabelDiffers.File != "dev" ||
		pe.ProductionDiffers == nil || !pe.ProductionDiffers.Here || pe.ProductionDiffers.File {
		t.Errorf("spoofed prod %+v %+v %+v", pe, pe.LabelDiffers, pe.ProductionDiffers)
	}
	if len(sp.Rules.Added) != 1 || sp.Rules.Added[0].Environment == nil || sp.Rules.Added[0].Environment.Label != "prod" || sp.Rules.Added[0].Environment.ID != prod {
		t.Errorf("spoofed rule line %+v", sp.Rules.Added)
	}
	if len(sp.Whitelist.Added) != 1 || sp.Whitelist.Added[0].Environment == nil || sp.Whitelist.Added[0].Environment.Label != "prod" {
		t.Errorf("spoofed entry line %+v", sp.Whitelist.Added)
	}
	member.importBundle(alex, member.tenant, exp.Bundle, again)
	if v := member.environments(alex, "?status=active"); v[2].Label != "acceptance" {
		t.Errorf("an import changed a label: %+v", v)
	}
	member.importBundle(drew, drewTenant, exp.Bundle, member.planBundle(drew, drewTenant, exp.Bundle))

	// An id this core retired: refused, naming it.
	third := newEnvWith(t, envOptions{noConnection: true, noEnvironments: true}, fakebackend.PackOptions{HasEnvironments: true, OptionalTarget: true}, "")
	at := time.Now()
	third.write(func(tx storage.Tx) error {
		return tx.Platform().InsertEnvironment(&storage.Environment{ID: prod, Label: "prod", Position: 1, Status: storage.EnvironmentRetired, RetiredAt: &at})
	})
	if status, code, data := third.api(alex, "POST", "/tenants/"+third.tenant+"/policy/import-plan", map[string]string{"bundle": exp.Bundle}); status != 409 ||
		code != "environment_retired" || !strings.Contains(string(data), "environments[3]: ") || !strings.Contains(string(data), prod) {
		t.Errorf("a retired id: %d %s %s", status, code, data)
	}
	// A bundle environment whose label is an id of this core's: refused.
	idLabel := "schema: tg-team-policy/v1\nname: odd\nversion: 1\nenvironments:\n  - {id: n3w0000000, label: " + strings.ToUpper(prod) + "}\n"
	if status, code, data := third.api(alex, "POST", "/tenants/"+third.tenant+"/policy/import-plan", map[string]string{"bundle": idLabel}); status != 422 ||
		code != "invalid_label" || !strings.Contains(string(data), "environments[0]: ") {
		t.Errorf("a label that is an id here: %d %s %s", status, code, data)
	}
	// An id the import would create that is a label here, active or
	// retired, or a label in either file: refused, naming both.
	lab := third.addEnvironment("abcde12345", false)
	idIsLabel := "schema: tg-team-policy/v1\nname: odd\nversion: 1\nenvironments:\n  - {id: abcde12345, label: other}\n"
	for _, when := range []string{"active", "retired"} {
		if when == "retired" {
			third.apiOK(alex, 200, "POST", "/environments/"+lab.ID+"/retire", map[string]any{"reason": reason("retire the odd one")})
		}
		if status, code, data := third.api(alex, "POST", "/tenants/"+third.tenant+"/policy/import-plan", map[string]string{"bundle": idIsLabel}); status != 422 ||
			code != "invalid_label" || !strings.Contains(string(data), "abcde12345 is the label of this core's environment abcde12345 ("+lab.ID+")") {
			t.Errorf("an id that is a label here (%s): %d %s %s", when, status, code, data)
		}
	}
	team := "schema: tg-team-policy/v1\nname: team\nversion: 1\nenvironments:\n  - {id: q1q1q1q1q1, label: qa}\n"
	mine := "schema: tg-team-policy/v1\nname: mine\nversion: 1\nenvironments:\n  - {id: q2q2q2q2q2, label: Q1Q1Q1Q1Q1}\n"
	if status, code, data := third.api(alex, "POST", "/tenants/"+third.tenant+"/policy/import-plan", map[string]string{"bundle": team, "local": mine}); status != 422 ||
		code != "invalid_label" || !strings.Contains(string(data), "the environment id q1q1q1q1q1 is the label of local: environments[0]") {
		t.Errorf("an id that is a label in the personal file: %d %s %s", status, code, data)
	}
}

// TestPersonalPolicyFile: the member's personal file adds rules, entries,
// profiles and commands after the team's, each line marked local; it cannot
// redefine a team profile or repeat a team rule, entry or command; both
// hashes bind the import to the plan.
func TestPersonalPolicyFile(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true, OptionalTarget: true}, fakebackend.AllowAll)
	uat := e.envID(e.tenant, "uat")
	team := bundleText(`schema: tg-team-policy/v1
name: team
version: 4
environments:
  - {id: %[1]s, label: uat, production: false}
profiles:
  - {name: team-reads}
rules:
  - {effect: allow, subject: {kind: tenant}, pack: fake, command: echo, environment: {id: %[1]s, label: uat}}
  - {effect: allow, subject: {kind: profile, name: team-reads}, pack: fake, command: show}
whitelist:
  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: "team/*", environment: {id: %[1]s, label: uat}}
commands:
  enabled:
    - {pack: fake, path: echo}
`, uat)
	mine := bundleText(`schema: tg-team-policy/v1
name: mine
version: 2
environments:
  - {id: %[1]s, label: uat, production: false}
profiles:
  - {name: my-reads}
rules:
  - {effect: deny, subject: {kind: tenant}, pack: fake, command: sleep, environment: {id: %[1]s, label: uat}}
  - {effect: allow, subject: {kind: profile, name: my-reads}, pack: fake, command: flood}
  - {effect: allow, subject: {kind: tenant}, pack: fake, command: echo, environment: {id: %[1]s, label: uat}}
  - {effect: deny, subject: {kind: profile, name: team-reads}, pack: fake, command: push}
whitelist:
  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: "mine/*"}
  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: "team/*", environment: {id: %[1]s, label: uat}}
  - {subject: {kind: profile, name: team-reads}, pack: fake, target_kind: repository, pattern: "reads/*"}
commands:
  enabled:
    - {pack: fake, path: show}
    - {pack: fake, path: echo}
`, uat)
	tp := "/tenants/" + e.tenant
	planWith := func(teamText, localText string) (int, string, admin.BundlePlanView, []byte) {
		t.Helper()
		var out admin.BundlePlanView
		status, code, data := e.api(alex, "POST", tp+"/policy/import-plan", map[string]string{"bundle": teamText, "local": localText})
		if status == 200 {
			_ = json.Unmarshal(data, &out)
		}
		return status, code, out, data
	}
	status, code, plan, data := planWith(team, mine)
	if status != 200 {
		t.Fatalf("plan: %d %s %s", status, code, data)
	}
	if deref(plan.LocalSHA256) != policy.BundleHash([]byte(mine)) || plan.Local == nil || plan.Local.Name != "mine" || plan.SHA256 != policy.BundleHash([]byte(team)) {
		t.Errorf("plan header: %+v %v", plan.Local, plan.LocalSHA256)
	}
	var sources []string
	for _, r := range plan.Rules.Added {
		sources = append(sources, deref(r.Source)+":"+r.Command)
	}
	if strings.Join(sources, " ") != "team:echo team:show local:sleep local:flood local:push" {
		t.Errorf("added rules %v", sources)
	}
	// The personal file's repeats of the team's are left out and shown.
	if len(plan.Rules.Skipped) != 1 || plan.Rules.Skipped[0].Command != "echo" || deref(plan.Rules.Skipped[0].Source) != "local" ||
		deref(plan.Rules.Skipped[0].Message) != "already in the team file" {
		t.Errorf("skipped rules %+v", plan.Rules.Skipped)
	}
	if len(plan.Whitelist.Skipped) != 1 || plan.Whitelist.Skipped[0].Pattern != "team/*" || deref(plan.Whitelist.Skipped[0].Message) != "already in the team file" {
		t.Errorf("skipped entries %+v", plan.Whitelist.Skipped)
	}
	var entrySources, profileSources, commandSources []string
	for _, x := range plan.Whitelist.Added {
		entrySources = append(entrySources, deref(x.Source)+":"+x.Pattern)
	}
	for _, x := range plan.Profiles {
		profileSources = append(profileSources, x.Source+":"+x.Name)
	}
	for _, x := range plan.Commands {
		commandSources = append(commandSources, x.Source+":"+x.Path)
	}
	for _, x := range plan.Commands {
		if x.Source == "local" && x.Path == "echo" && (x.Action != "skipped" || deref(x.Message) != "already in the team file") {
			t.Errorf("a repeated command %+v", x)
		}
	}
	if strings.Join(entrySources, " ") != "team:team/* local:mine/* local:reads/*" || strings.Join(profileSources, " ") != "team:team-reads local:my-reads" ||
		strings.Join(commandSources, " ") != "team:echo local:show local:echo" {
		t.Errorf("sources: %v %v %v", entrySources, profileSources, commandSources)
	}
	for _, r := range plan.Rules.Removed {
		if r.Source != nil {
			t.Errorf("a removed rule has a source: %+v", r)
		}
	}

	// Refusals, none of which writes anything.
	before := e.tenantState(e.tenant)
	path := tp + "/policy/import"
	body := func(edit func(b map[string]any)) map[string]any {
		b := importBody(team, plan)
		b["local"], b["local_sha256"] = mine, deref(plan.LocalSHA256)
		if edit != nil {
			edit(b)
		}
		return b
	}
	e.apiCode(alex, 422, "missing_field", "POST", path, body(func(b map[string]any) { delete(b, "local_sha256") }))
	e.apiCode(alex, 422, "missing_field", "POST", path, body(func(b map[string]any) { delete(b, "local") }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", path, body(func(b map[string]any) { b["local"] = mine + "# changed after the plan\n" }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", path, body(func(b map[string]any) { b["bundle"] = team + "# changed after the plan\n" }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", path, body(func(b map[string]any) { b["local_sha256"] = plan.SHA256 }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", tp+"/policy/import-plan", map[string]string{"bundle": team, "local": mine, "local_sha256": "sha256:00"})
	refusals := []struct {
		name, local string
		status      int
		code, want  string
	}{
		{"a team profile redefined", strings.ReplaceAll(mine, "my-reads", "team-reads"), 422, "invalid_bundle", "local: profiles[0]: the team file defines a profile named"},
		{"a rule repeated within the file", strings.Replace(mine, "rules:\n", "rules:\n  - {effect: allow, subject: {kind: profile, name: my-reads}, pack: fake, command: flood}\n", 1), 409, "duplicate_rule",
			"local: rules[2]: the policy already has this rule (local: rules[0])"},
		{"a team rule repeated within the file", strings.Replace(mine, "rules:\n", "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: fake, command: echo, environment: {id: "+uat+", label: uat}}\n", 1), 409, "duplicate_rule",
			"local: rules[3]: the policy already has this rule (local: rules[0])"},
		{"an entry repeated within the file", strings.Replace(mine, "whitelist:\n", "whitelist:\n  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: \"mine/*\"}\n", 1), 409, "duplicate_entry", "local: whitelist[1]: "},
		{"a command repeated within the file", strings.Replace(mine, "    - {pack: fake, path: show}\n", "    - {pack: fake, path: show}\n    - {pack: fake, path: show}\n", 1), 422, "invalid_bundle", "listed twice"},
		{"wanted connections", mine + "connections_wanted:\n  - {name: c, pack: fake}\n", 422, "invalid_bundle", "local: connections_wanted"},
		{"an environment labelled otherwise", strings.Replace(strings.Replace(mine, "label: uat, production", "label: acceptance, production", 1), "label: uat}", "label: acceptance}", -1), 422, "invalid_bundle",
			"local: environments[0]: the team file labels the environment " + uat},
		{"an invalid file", "schema: tg-team-policy/v1\nname: Mine\nversion: 1\n", 422, "invalid_bundle", "local: bundle: name"},
		{"a host", mine + "host: x.example.test\n", 422, "invalid_bundle", "local: bundle"},
	}
	for _, c := range refusals {
		status, code, _, data := planWith(team, c.local)
		if status != c.status || code != c.code || !strings.Contains(string(data), c.want) {
			t.Errorf("%s, plan: %d %s %s, want %d %s with %q", c.name, status, code, data, c.status, c.code, c.want)
		}
		b := body(func(b map[string]any) { b["local"], b["local_sha256"] = c.local, policy.BundleHash([]byte(c.local)) })
		if status, code, data := e.api(alex, "POST", path, b); status != c.status || code != c.code {
			t.Errorf("%s, import: %d %s %s", c.name, status, code, data)
		}
	}
	e.apiCode(alex, 422, "missing_field", "POST", tp+"/policy/import-plan", map[string]string{"bundle": team, "local_sha256": plan.SHA256})
	if after := e.tenantState(e.tenant); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a refused import wrote: %+v -> %+v", before, after)
	}

	// The import: the team's rules, then the personal file's.
	var res admin.BundleImportView
	if err := json.Unmarshal(e.apiOK(alex, 201, "POST", path, body(nil)), &res); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range res.Policy.Rules {
		order = append(order, r.Effect+" "+r.CommandPattern)
	}
	if strings.Join(order, ", ") != "allow echo, allow show, deny sleep, allow flood, deny push" {
		t.Errorf("rule order %v", order)
	}
	wantReason := "import team policy team v4 with personal policy mine v2: " + bundleReason
	if res.Policy.Version == nil || res.Policy.Version.Reason != wantReason {
		t.Errorf("version reason %+v", res.Policy.Version)
	}
	found := false
	for _, ev := range e.tenantAudit(e.tenant) {
		if ev.Action != storage.ActionPolicyBundleImport {
			continue
		}
		found = true
		var after map[string]any
		_ = json.Unmarshal(ev.After, &after)
		hexs := strings.TrimPrefix(deref(plan.LocalSHA256), "sha256:")
		grouped := "sha256:" + hexs[:16] + " " + hexs[16:32] + " " + hexs[32:48] + " " + hexs[48:]
		if ev.ObjectID != plan.SHA256 || after["local_sha256"] != grouped || after["local_bundle"] != "mine" || after["bundle"] != "team" || ev.Reason != wantReason ||
			fmt.Sprint(after["local_skipped"]) != "3" {
			t.Errorf("summary event %s %s %s", ev.ObjectID, ev.After, ev.Reason)
		}
	}
	if !found {
		t.Error("no policy.bundle.import event")
	}
	e.verifyAudit()
}
