package core

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// TestDashboard checks every figure of the dashboard against the database:
// command counts, connection health, the 24 hourly buckets by decision
// (an execution older than the window, and another tenant's, left out) and
// the gateway time percentiles.
func TestDashboard(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	// Executions in alex's tenant: allowed, refused by the grammar, denied.
	e.exec("fake", "echo", "-R", "a/b")
	e.exec("fake", "echo", "-R", "g/x")
	e.exec("fake", "nonsense")
	e.exec("fake", "echo", "-R", "elsewhere/x")
	recs := e.records()
	// Copies of the first record: three hours ago (counted), 25 hours ago
	// (not counted).
	now := time.Now().UTC()
	threeAgo, old := *recs[0], *recs[0]
	threeAgo.ID, threeAgo.StartedAt, threeAgo.GatewayMS = ids.New(), now.Add(-3*time.Hour), 400
	old.ID, old.StartedAt, old.GatewayMS = ids.New(), now.Add(-25*time.Hour), 9000
	e.write(func(tx storage.Tx) error {
		if err := tx.Tenant(e.tenant).InsertExecution(&threeAgo); err != nil {
			return err
		}
		return tx.Tenant(e.tenant).InsertExecution(&old)
	})
	status, _, data := e.api(alex, http.MethodGet, "/tenants/"+e.tenant+"/dashboard", nil)
	if status != http.StatusOK {
		t.Fatalf("dashboard: %d %s", status, data)
	}
	var d admin.DashboardView
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	var raw map[string]map[string]any
	_ = json.Unmarshal(data, &raw)
	if _, ok := raw["connection_health"]["not_checked"]; !ok || raw["connection_health"]["unknown"] != nil {
		t.Errorf("connection_health keys: %v", raw["connection_health"])
	}

	// Expected figures, from the rows.
	counted := e.records() // with the two copies; the old one is skipped below
	first := d.GeneratedAt.Truncate(time.Hour).Add(-23 * time.Hour)
	want := make([]admin.VolumeBucket, 24)
	var ms []int64
	for i := range want {
		want[i].Hour = first.Add(time.Duration(i) * time.Hour)
	}
	for _, r := range counted {
		if r.ID == old.ID {
			continue
		}
		i := int(r.StartedAt.Truncate(time.Hour).Sub(first) / time.Hour)
		if i < 0 || i > 23 {
			t.Fatalf("a record outside the window: %s", r.StartedAt)
		}
		switch r.Decision {
		case execlog.Allow:
			want[i].Allow++
		case execlog.Deny:
			want[i].Deny++
		case execlog.Refused:
			want[i].Refused++
		case execlog.Limited:
			want[i].Limited++
		}
		ms = append(ms, r.GatewayMS)
	}
	if len(d.Volume24h) != 24 {
		t.Fatalf("%d buckets", len(d.Volume24h))
	}
	for i := range want {
		if !d.Volume24h[i].Hour.Equal(want[i].Hour) || d.Volume24h[i].Allow != want[i].Allow || d.Volume24h[i].Deny != want[i].Deny ||
			d.Volume24h[i].Refused != want[i].Refused || d.Volume24h[i].Limited != want[i].Limited {
			t.Errorf("bucket %d: %+v, want %+v", i, d.Volume24h[i], want[i])
		}
	}
	if d.Volume24h[20].Allow+d.Volume24h[20].Deny+d.Volume24h[20].Refused+d.Volume24h[20].Limited < 1 {
		t.Errorf("the execution three hours ago is not in bucket 20: %+v", d.Volume24h[20])
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
	rank := func(p int) int64 { return ms[(p*len(ms)+99)/100-1] }
	if d.GatewayMS.P50 != rank(50) || d.GatewayMS.P95 != rank(95) || d.GatewayMS.Samples != len(ms) || d.GatewayMS.BudgetMS != 50 {
		t.Errorf("gateway_ms %+v, want p50 %d p95 %d of %d", d.GatewayMS, rank(50), rank(95), len(ms))
	}
	if d.GatewayMS.P95 != 400 {
		t.Errorf("p95 %d: the 400 ms row three hours ago should be the slowest counted", d.GatewayMS.P95)
	}

	// Command counts and health.
	var wantCounts admin.CommandCounts
	var health admin.ConnectionHealth
	_ = e.core.DB().Read(t.Context(), func(tx storage.Tx) error {
		cmds, err := tx.Platform().ListCommands(storage.CommandFilter{})
		if err != nil {
			return err
		}
		live := map[string]bool{}
		for _, c := range cmds {
			if c.ReviewState != storage.ReviewRemoved {
				wantCounts.Discovered++
				live[c.PackID+" "+c.Path] = true
			}
			if c.ReviewState == storage.ReviewNew || c.ReviewState == storage.ReviewChanged {
				wantCounts.AwaitingReview++
			}
		}
		ss, err := tx.Tenant(e.tenant).ListCommandSettings("")
		for _, s := range ss {
			if s.Enabled && live[s.PackID+" "+s.CommandPath] {
				wantCounts.Enabled++
			}
		}
		conns, _ := tx.Tenant(e.tenant).ListConnections(storage.Page{})
		for _, c := range conns {
			if c.Status == storage.StatusActive && c.LastHealthStatus == storage.HealthNotChecked {
				health.NotChecked++
			}
		}
		return err
	})
	if d.CommandCounts != wantCounts || wantCounts.Discovered == 0 || wantCounts.Enabled == 0 {
		t.Errorf("command counts %+v, want %+v", d.CommandCounts, wantCounts)
	}
	if d.ConnectionHealth != health || health.NotChecked != 1 {
		t.Errorf("health %+v, want %+v", d.ConnectionHealth, health)
	}

	// Another tenant's dashboard does not count alex's executions.
	status, _, data = e.api(drew, http.MethodGet, "/tenants/"+w.drewTenant+"/dashboard", nil)
	var dd admin.DashboardView
	if status != http.StatusOK || json.Unmarshal(data, &dd) != nil {
		t.Fatalf("drew's dashboard: %d %s", status, data)
	}
	total := 0
	for _, b := range dd.Volume24h {
		total += b.Allow + b.Deny + b.Refused + b.Limited
	}
	if total != 1 || dd.GatewayMS.Samples != 1 {
		t.Errorf("drew's dashboard counts %d executions, want his one", total)
	}
	if status, code, _ := e.api(drew, http.MethodGet, "/tenants/"+e.tenant+"/dashboard", nil); status != http.StatusNotFound || code != "tenant_not_found" {
		t.Errorf("an outsider's dashboard: %d %s", status, code)
	}
}

// TestPercentiles checks the nearest-rank percentiles on counted values.
func TestPercentiles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in       []storage.ValueCount
		p50, p95 int64
		n        int
	}{
		{nil, 0, 0, 0},
		{[]storage.ValueCount{{Value: 7, Count: 1}}, 7, 7, 1},
		{[]storage.ValueCount{{Value: 1, Count: 1}, {Value: 2, Count: 1}}, 1, 2, 2},
		{[]storage.ValueCount{{Value: 1, Count: 95}, {Value: 100, Count: 5}}, 1, 1, 100},
		{[]storage.ValueCount{{Value: 1, Count: 94}, {Value: 100, Count: 6}}, 1, 100, 100},
		{[]storage.ValueCount{{Value: 3, Count: 10}, {Value: 5, Count: 10}}, 3, 5, 20},
	}
	for _, c := range cases {
		p50, p95, n := admin.Percentiles(c.in)
		if p50 != c.p50 || p95 != c.p95 || n != c.n {
			t.Errorf("%v: %d %d %d, want %d %d %d", c.in, p50, p95, n, c.p50, c.p95, c.n)
		}
	}
}

// TestMemberRole changes a member's role: an administrator promotes and
// demotes with a reason and an audit event; the last administrator cannot
// be demoted; nothing changes for the same role or a bad one.
func TestMemberRole(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	path := func(p *storage.Person) string { return "/tenants/" + w.team + "/people/" + p.ID + "/role" }
	body := func(role string) map[string]string {
		return map[string]string{"role": role, "reason": "role change for the test"}
	}
	if status, code, _ := e.api(blair, http.MethodPut, path(w.blairP), body("member")); status != http.StatusConflict || code != "last_admin" {
		t.Errorf("demoting the last administrator: %d %s", status, code)
	}
	if status, code, _ := e.api(casey, http.MethodPut, path(w.caseyP), body("admin")); status != http.StatusForbidden {
		t.Errorf("a member promoting themself: %d %s", status, code)
	}
	for _, b := range []map[string]string{{"role": "admin"}, {"role": "owner", "reason": "a bad role here"}, {"role": "member", "reason": "same role as now"}} {
		if status, code, _ := e.api(blair, http.MethodPut, path(w.caseyP), b); status != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d %s", b, status, code)
		}
	}
	if status, code, _ := e.api(blair, http.MethodPut, "/tenants/"+w.team+"/people/"+w.drewP.ID+"/role", body("admin")); status != http.StatusNotFound || code != "member_not_found" {
		t.Errorf("a person who is not a member: %d %s", status, code)
	}
	status, _, data := e.api(blair, http.MethodPut, path(w.caseyP), body("admin"))
	var m admin.MemberView
	if status != http.StatusOK || json.Unmarshal(data, &m) != nil || m.Role != storage.RoleAdmin || m.ID != w.caseyP.ID {
		t.Fatalf("promoting casey: %d %s", status, data)
	}
	// Two administrators now: blair may step down, casey may not after.
	if status, _, data := e.api(blair, http.MethodPut, path(w.blairP), body("member")); status != http.StatusOK {
		t.Errorf("demoting blair with casey an administrator: %d %s", status, data)
	}
	if status, code, _ := e.api(casey, http.MethodPut, path(w.caseyP), body("member")); status != http.StatusConflict || code != "last_admin" {
		t.Errorf("demoting the new last administrator: %d %s", status, code)
	}
	// The events, with their before and after.
	status, _, data = e.api(casey, http.MethodGet, "/tenants/"+w.team+"/audit-events", nil)
	var page struct{ Items []admin.AuditView }
	if status != http.StatusOK || json.Unmarshal(data, &page) != nil {
		t.Fatalf("audit: %d", status)
	}
	n := 0
	for _, ev := range page.Items {
		if ev.Action == storage.ActionMembershipRole {
			n++
			if ev.Reason != "role change for the test" || ev.Actor == nil {
				t.Errorf("event %+v", ev)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d membership.role.set events, want 2", n)
	}
}

// TestNamesOfPeopleOutsideTheTenant: a member reads audit events and
// policy versions written by a person who is not a member (a platform
// administrator), and sees that person's display name, not only the id.
func TestNamesOfPeopleOutsideTheTenant(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	// alex, platform administrator and no member of team, changes it.
	if status, _, data := e.api(alex, http.MethodPost, "/tenants/"+w.team+"/people", map[string]string{"external_id": "uid-new-1", "display_name": "new.person", "reason": "added by the platform"}); status != http.StatusCreated {
		t.Fatalf("adding a member: %d %s", status, data)
	}
	status, _, data := e.api(casey, http.MethodGet, "/tenants/"+w.team+"/audit-events", nil)
	var page struct{ Items []admin.AuditView }
	if status != http.StatusOK || json.Unmarshal(data, &page) != nil || len(page.Items) == 0 {
		t.Fatalf("audit: %d %s", status, data)
	}
	ev := page.Items[0]
	if ev.Actor == nil || ev.Actor.ID != e.core.LocalPerson().ID || ev.Actor.DisplayName != "alex.tester" {
		t.Errorf("actor %+v", ev.Actor)
	}
	var rawPage struct{ Items []map[string]any }
	_ = json.Unmarshal(data, &rawPage)
	if actor, ok := rawPage.Items[0]["actor"].(map[string]any); !ok || len(actor) != 2 {
		t.Errorf("actor carries more than id and display name: %v", rawPage.Items[0]["actor"])
	}
	// The team's policy versions were written by alex (the test grant).
	status, _, data = e.api(casey, http.MethodGet, "/tenants/"+w.team+"/policy/versions", nil)
	var versions struct{ Items []admin.PolicyVersionView }
	if status != http.StatusOK || json.Unmarshal(data, &versions) != nil || len(versions.Items) == 0 {
		t.Fatalf("versions: %d %s", status, data)
	}
	if a := versions.Items[0].Author; a == nil || a.DisplayName != "alex.tester" {
		t.Errorf("author %+v", a)
	}
	status, _, data = e.api(casey, http.MethodGet, "/tenants/"+w.team+"/policy", nil)
	var detail admin.PolicyDetailView
	if status != http.StatusOK || json.Unmarshal(data, &detail) != nil || detail.Version == nil || detail.Version.Author == nil || detail.Version.Author.DisplayName != "alex.tester" {
		t.Errorf("policy detail author: %d %s", status, data)
	}
}

// TestSimulatorNamesTheDecidingRule: a tenant member who simulates a
// command a platform rule denies sees that rule, its layer and subject,
// though they cannot read the platform's policy; an allow shows the
// tenant's rule and the whitelist entry; a profile's rule, the platform's or the
// tenant's, is the profile layer.
func TestSimulatorNamesTheDecidingRule(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	if status, _, data := e.api(alex, http.MethodPost, "/platform/policy/rules", map[string]string{"effect": "deny", "pack_id": "fake", "command_pattern": "show", "reason": "no show anywhere"}); status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("platform deny rule: %d %s", status, data)
	}
	if status, _, _ := e.api(casey, http.MethodGet, "/platform/policy", nil); status != http.StatusForbidden {
		t.Errorf("casey reads the platform policy: %d", status)
	}
	sim := func(args ...string) admin.SimulateResult {
		status, _, data := e.api(casey, http.MethodPost, "/tenants/"+w.team+"/policy-test", map[string]any{"args": args})
		var r admin.SimulateResult
		if status != http.StatusOK || json.Unmarshal(data, &r) != nil {
			t.Fatalf("simulate %v: %d %s", args, status, data)
		}
		return r
	}
	r := sim("fake", "show", "1", "-R", "a/b")
	if r.Decision != execlog.Deny || r.Rule == nil || r.RuleID == nil || r.Rule.ID != *r.RuleID {
		t.Fatalf("deny: %+v", r)
	}
	if r.Rule.Layer != admin.LayerPlatform || r.Rule.Effect != "deny" || r.Rule.CommandPattern != "show" || r.Rule.TenantID != nil || r.Rule.SubjectKind == "" {
		t.Errorf("deciding rule %+v", r.Rule)
	}
	if r.WhitelistEntry != nil {
		t.Errorf("a denial names a whitelist entry: %+v", r.WhitelistEntry)
	}
	r = sim("fake", "echo", "-R", "a/b")
	if r.Decision != execlog.Allow || r.Rule == nil || r.Rule.Layer != admin.LayerTenant || r.Rule.Effect != "allow" {
		t.Errorf("allow: %+v %+v", r, r.Rule)
	}
	if r.WhitelistEntry == nil || r.WhitelistEntryID == nil || r.WhitelistEntry.ID != *r.WhitelistEntryID || r.WhitelistEntry.Pattern != "a/b" {
		t.Errorf("whitelist entry %+v", r.WhitelistEntry)
	}
	r = sim("fake", "nonsense")
	if r.Rule != nil || r.WhitelistEntry != nil {
		t.Errorf("a refused command names a rule: %+v", r)
	}
	// A platform profile's rule sits in the platform's policy but is the
	// profile layer, as the evaluator matched it; so is a tenant profile's.
	mustAPI := func(who *LocalUser, path string, body map[string]string) {
		t.Helper()
		if status, _, data := e.api(who, http.MethodPost, path, body); status != http.StatusCreated && status != http.StatusOK {
			t.Fatalf("POST %s: %d %s", path, status, data)
		}
	}
	mustAPI(alex, "/platform/profiles", map[string]string{"name": "echo-only", "reason": "a platform profile for the test"})
	mustAPI(alex, "/platform/policy/rules", map[string]string{"effect": "deny", "pack_id": "fake", "command_pattern": "echo",
		"subject_kind": "profile", "subject_id": "echo-only", "reason": "the platform profile denies echo"})
	mustAPI(blair, "/tenants/"+w.team+"/profiles", map[string]string{"name": "team-echo", "reason": "a tenant profile for the test"})
	mustAPI(blair, "/tenants/"+w.team+"/policy/rules", map[string]string{"effect": "deny", "pack_id": "fake", "command_pattern": "echo",
		"subject_kind": "profile", "subject_id": "team-echo", "reason": "the tenant profile denies echo"})
	simAs := func(profile string, args ...string) admin.SimulateResult {
		status, _, data := e.api(casey, http.MethodPost, "/tenants/"+w.team+"/policy-test", map[string]any{"args": args, "profile": profile})
		var r admin.SimulateResult
		if status != http.StatusOK || json.Unmarshal(data, &r) != nil {
			t.Fatalf("simulate %s %v: %d %s", profile, args, status, data)
		}
		return r
	}
	for _, c := range []struct {
		profile    string
		platform   bool
		reasonPart string
	}{{"echo-only", true, "profile echo-only policy denies"}, {"team-echo", false, "profile team-echo policy denies"}} {
		r := simAs(c.profile, "fake", "echo", "-R", "a/b")
		if r.Decision != execlog.Deny || r.Rule == nil || !strings.Contains(r.DecisionReason, c.reasonPart) {
			t.Fatalf("%s: %+v", c.profile, r)
		}
		if r.Rule.Layer != admin.LayerProfile || r.Rule.SubjectKind != storage.SubjectProfile || (r.Rule.TenantID == nil) != c.platform {
			t.Errorf("%s: deciding rule %+v, want the profile layer", c.profile, r.Rule)
		}
	}
}

// TestPackEnvironments: the integrations list says which packs, and which
// of their target kinds, have environments.
func TestPackEnvironments(t *testing.T) {
	t.Parallel()
	for _, envs := range []bool{false, true} {
		e := newEnvWith(t, envOptions{}, fakebackend.PackOptions{HasEnvironments: envs}, fakebackend.AllowAll)
		status, _, data := e.api(alex, http.MethodGet, "/tenants/"+e.tenant+"/integrations", nil)
		var page struct{ Items []admin.IntegrationView }
		if status != http.StatusOK || json.Unmarshal(data, &page) != nil || len(page.Items) != 1 {
			t.Fatalf("integrations: %d %s", status, data)
		}
		p := page.Items[0].Pack
		want := []string{}
		if envs {
			want = []string{"repository"}
		}
		if p.HasEnvironments != envs || len(p.EnvironmentTargetKinds) != len(want) || (envs && p.EnvironmentTargetKinds[0] != "repository") || p.ID != "fake" {
			t.Errorf("environments %t: %+v", envs, p)
		}
	}
}
