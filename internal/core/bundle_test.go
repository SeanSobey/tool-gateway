package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of team policy bundles (decisions D77 and D79):
// export, import-plan and import through the admin API, on the fake
// backend. The format's own tests are in internal/policy/bundle_test.go.

func (e *env) exportBundle(who *LocalUser, tenantID, query string) admin.BundleExportView {
	e.t.Helper()
	var out admin.BundleExportView
	if err := json.Unmarshal(e.apiOK(who, http.StatusOK, "GET", "/tenants/"+tenantID+"/policy/export"+query, nil), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) planBundle(who *LocalUser, tenantID, text string) admin.BundlePlanView {
	e.t.Helper()
	var out admin.BundlePlanView
	if err := json.Unmarshal(e.apiOK(who, http.StatusOK, "POST", "/tenants/"+tenantID+"/policy/import-plan", map[string]string{"bundle": text}), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// bundleReason is the person's reason the tests import with.
const bundleReason = "test: take the team's policy"

// importBody is the body of an import of text as plan planned it.
func importBody(text string, plan admin.BundlePlanView) map[string]any {
	return map[string]any{"bundle": text, "sha256": plan.SHA256, "expect_version": plan.BaseVersion, "reason": bundleReason}
}

// importBundle imports text into a tenant as plan planned it.
func (e *env) importBundle(who *LocalUser, tenantID, text string, plan admin.BundlePlanView) admin.BundleImportView {
	e.t.Helper()
	var out admin.BundleImportView
	if err := json.Unmarshal(e.apiOK(who, http.StatusCreated, "POST", "/tenants/"+tenantID+"/policy/import", importBody(text, plan)), &out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// tenantState is what an import may change in a tenant: the current
// version, the profiles and the enabled commands.
type tenantState struct {
	version  int
	profiles []string
	enabled  []string
	audit    int
}

func (e *env) tenantState(tenantID string) tenantState {
	e.t.Helper()
	var s tenantState
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		ts := tx.Tenant(tenantID)
		if set, err := storage.CurrentSet(ts); err == nil && set.Version != nil {
			s.version = set.Version.Number
		}
		prs, err := ts.ListProfiles()
		if err != nil {
			return err
		}
		for _, p := range prs {
			s.profiles = append(s.profiles, p.Name+"/"+p.Status)
		}
		settings, err := ts.ListCommandSettings("")
		if err != nil {
			return err
		}
		for _, c := range settings {
			if c.Enabled {
				s.enabled = append(s.enabled, c.PackID+" "+c.CommandPath)
			}
		}
		events, err := ts.ListAudit(storage.AuditFilter{Limit: 1000})
		s.audit = len(events)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e *env) tenantAudit(tenantID string) []*storage.AuditEvent {
	e.t.Helper()
	var events []*storage.AuditEvent
	err := e.core.DB().Read(context.Background(), func(tx storage.Tx) error {
		var err error
		events, err = tx.Tenant(tenantID).ListAudit(storage.AuditFilter{Limit: 1000})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return events
}

// newBundleEnv is a core whose fake pack has environments and the unreviewed
// read "list"; alex's tenant (the lead's) has the AllowAll policy and its
// reads enabled, drew's (the member's) nothing yet.
func newBundleEnv(t *testing.T) (e *env, lead, member string) {
	e = newEnvWith(t, envOptions{noConnection: true}, fakebackend.PackOptions{HasEnvironments: true, OptionalTarget: true}, fakebackend.AllowAll)
	_, member = e.addPerson(drew)
	return e, e.tenant, member
}

// TestBundleExportPlanImport is the round trip: a lead exports, a member
// plans and imports, and the member's tenant then holds the lead's rules,
// entries and profiles; the plan showed what the import dropped.
func TestBundleExportPlanImport(t *testing.T) {
	t.Parallel()
	e, lead, member := newBundleEnv(t)
	dev := e.envID(lead, "dev")
	alexID := e.core.LocalPerson().ID
	// The lead's tenant: a profile, a profile rule in dev with constraints
	// and limits, a rule for one person, a deny, a profile entry in dev,
	// and a connection in dev.
	e.apiOK(alex, 201, "POST", "/tenants/"+lead+"/profiles", map[string]string{"name": "bug-analysis", "description": "Reads for bug analysis", "reason": reason("a profile")})
	e.apiOK(alex, 201, "POST", "/tenants/"+lead+"/policy/rules", map[string]any{"effect": "allow", "pack_id": "fake", "command_pattern": "show",
		"subject_kind": "profile", "subject_id": "bug-analysis", "environment_id": "dev",
		"argument_constraints": map[string]any{"arguments": map[string]any{"id": map[string]any{"max": 100}}},
		"limits":               map[string]any{"rate": map[string]any{"calls": 30, "window_seconds": 60}}, "reason": reason("profile rule")})
	e.apiOK(alex, 201, "POST", "/tenants/"+lead+"/policy/rules", ruleBody("allow", "fake", "echo", "subject_kind", "person", "subject_id", alexID))
	e.apiOK(alex, 201, "POST", "/tenants/"+lead+"/policy/rules", ruleBody("deny", "fake", "sleep"))
	e.apiOK(alex, 201, "POST", "/tenants/"+lead+"/policy/whitelist", map[string]any{"pack_id": "fake", "target_kind": "repository", "pattern": "g/team/*",
		"subject_kind": "profile", "subject_id": "bug-analysis", "environment_id": "dev", "reason": reason("profile entry")})
	conn := e.addEnvConnection(lead, "lead.example.test", dev)
	e.apiOK(alex, 200, "PUT", "/tenants/"+lead+"/command-settings/fake/sleep", map[string]any{"enabled": false})
	leadSet := e.current(lead)

	exp := e.exportBundle(alex, lead, "?name=lead-team&note="+url.QueryEscape("first team policy"))
	if exp.PersonRulesSkipped != 1 || exp.Name != "lead-team" || exp.Version != leadSet.Version.Number || exp.SHA256 != policy.BundleHash([]byte(exp.Bundle)) {
		t.Fatalf("export: %+v", exp)
	}
	// No id, host, person or tenant leaves the core in a bundle; an
	// environment's id does (D83): it names the environment everywhere.
	for _, s := range []string{lead, member, alexID, conn.ID, conn.CredentialRefID, "lead.example.test", leadSet.Version.ID, alex.ExternalID, alex.DisplayName} {
		if strings.Contains(exp.Bundle, s) {
			t.Errorf("the bundle holds %q:\n%s", s, exp.Bundle)
		}
	}
	for _, r := range leadSet.Rules {
		if strings.Contains(exp.Bundle, r.ID) {
			t.Errorf("the bundle holds rule id %s", r.ID)
		}
	}
	for _, want := range []string{"name: bug-analysis", "environments:\n  - id: " + dev + "\n    label: dev\n    production: false\n",
		"environment:\n      id: " + dev + "\n      label: dev\n", "kind: profile", "connections_wanted:", "name: " + conn.Name, "window_seconds: 60", "note: first team policy"} {
		if !strings.Contains(exp.Bundle, want) {
			t.Errorf("the bundle lacks %q:\n%s", want, exp.Bundle)
		}
	}
	leadBundle, err := policy.ParseBundle([]byte(exp.Bundle))
	if err != nil {
		t.Fatal(err)
	}
	// The same policy exports the same text.
	if again := e.exportBundle(alex, lead, "?name=lead-team&note="+url.QueryEscape("first team policy")); again.Bundle != exp.Bundle || again.SHA256 != exp.SHA256 {
		t.Errorf("a second export differs:\n%s", again.Bundle)
	}

	// The member's tenant has a rule of its own, a command the bundle
	// enables too, and one it does not list.
	e.apiOK(drew, 201, "POST", "/tenants/"+member+"/policy/rules", ruleBody("deny", "fake", "push"))
	e.enable(member, "flood")
	e.enable(member, "sleep")
	before := e.tenantState(member)

	plan := e.planBundle(drew, member, exp.Bundle)
	if after := e.tenantState(member); !reflect.DeepEqual(after, before) {
		t.Fatalf("the plan wrote: %+v -> %+v", before, after)
	}
	if plan.Tenant.ID != member || plan.SHA256 != exp.SHA256 || plan.Bundle.Name != "lead-team" || plan.BaseVersion != before.version {
		t.Errorf("plan header: %+v %+v %s %v", plan.Tenant, plan.Bundle, plan.SHA256, plan.BaseVersion)
	}
	if len(plan.Rules.Added) != len(leadBundle.Rules) || plan.Rules.Kept != 0 || len(plan.Rules.Removed) != 1 || plan.Rules.Removed[0].Command != "push" || plan.Rules.Removed[0].ID == nil {
		t.Errorf("rules diff: %+v", plan.Rules)
	}
	if len(plan.Profiles) != 1 || plan.Profiles[0].Name != "bug-analysis" || plan.Profiles[0].Action != "create" {
		t.Errorf("profiles: %+v", plan.Profiles)
	}
	if len(plan.CommandsLeftEnabled) != 1 || plan.CommandsLeftEnabled[0].Path != "sleep" {
		t.Errorf("left enabled: %+v", plan.CommandsLeftEnabled)
	}
	enableCount := 0
	for _, c := range plan.Commands {
		switch {
		case c.Path == "flood" && c.Action != "already_enabled":
			t.Errorf("flood: %+v", c)
		case c.Path != "flood" && c.Action != "enable":
			t.Errorf("command %+v", c)
		}
		if c.Action == "enable" {
			enableCount++
		}
	}
	if enableCount == 0 {
		t.Errorf("no command to enable: %+v", plan.Commands)
	}
	// The team's list: every active environment of the lead's core (D83).
	if len(plan.Environments) != 4 || plan.Environments[0].ID != dev || plan.Environments[0].Action != "exists" ||
		plan.Environments[0].LabelDiffers != nil || plan.Environments[0].ProductionDiffers != nil {
		t.Errorf("environments: %+v", plan.Environments)
	}
	if len(plan.ConnectionsWanted) != 1 || plan.ConnectionsWanted[0].State != "missing" || deref(plan.ConnectionsWanted[0].Environment) != "dev" ||
		deref(plan.ConnectionsWanted[0].EnvironmentID) != dev {
		t.Errorf("connections: %+v", plan.ConnectionsWanted)
	}
	if len(plan.Packs) != 1 || plan.Packs[0].PackID != "fake" || plan.Packs[0].State != "same" {
		t.Errorf("packs: %+v", plan.Packs)
	}
	// With an open platform policy ("allow fake *") the one warning is for
	// the rule allowing the write push: "*" never allows a write (D146), so
	// the platform must name it exactly before that rule decides anything.
	if len(plan.Warnings) != 1 || plan.Warnings[0].Code != "inert_by_ceiling" || !strings.Contains(plan.Warnings[0].Message, `fake "push"`) {
		t.Errorf("warnings with an open platform policy: %+v", plan.Warnings)
	}

	res := e.importBundle(drew, member, exp.Bundle, plan)
	after := e.tenantState(member)
	if after.version != before.version+1 || res.Policy.Version == nil || res.Policy.Version.Number != after.version {
		t.Fatalf("version: %+v -> %+v", before, after)
	}
	if !reflect.DeepEqual(after.profiles, []string{"bug-analysis/active"}) {
		t.Errorf("profiles: %v", after.profiles)
	}
	wantReason := "import team policy lead-team v" + itoa(exp.Version) + ": " + bundleReason
	if res.Policy.Version.Reason != wantReason {
		t.Errorf("version reason %q", res.Policy.Version.Reason)
	}
	for _, c := range res.Plan.Commands {
		if c.Path != "flood" && c.Action != "enabled" {
			t.Errorf("after import: %+v", c)
		}
	}
	// The member's tenant now exports the lead's rules, entries and
	// profiles; sleep stays enabled.
	memberExp := e.exportBundle(drew, member, "?name=lead-team")
	memberBundle, err := policy.ParseBundle([]byte(memberExp.Bundle))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(memberBundle.Rules, leadBundle.Rules) || !reflect.DeepEqual(memberBundle.Whitelist, leadBundle.Whitelist) || !reflect.DeepEqual(memberBundle.Profiles, leadBundle.Profiles) {
		t.Errorf("imported policy differs:\nlead:\n%s\nmember:\n%s", exp.Bundle, memberExp.Bundle)
	}
	if !strings.Contains(memberExp.Bundle, "path: sleep") {
		t.Errorf("flood no longer enabled:\n%s", memberExp.Bundle)
	}
	// The audit: profile.create, policy.version.create with the reason,
	// command.enable per command, and policy.bundle.import named by the hash.
	counts := map[string]int{}
	for _, ev := range e.tenantAudit(member)[:after.audit-before.audit] {
		counts[ev.Action]++
		if ev.Reason != wantReason {
			t.Errorf("%s reason %q", ev.Action, ev.Reason)
		}
		if ev.Action == storage.ActionPolicyBundleImport {
			if ev.ObjectKind != "policy_bundle" || ev.ObjectID != exp.SHA256 || !strings.Contains(string(ev.After), `"bundle":"lead-team"`) {
				t.Errorf("summary event %+v %s", ev, ev.After)
			}
		}
	}
	if counts[storage.ActionProfileCreate] != 1 || counts[storage.ActionPolicyVersionCreate] != 1 || counts[storage.ActionPolicyBundleImport] != 1 || counts[storage.ActionCommandEnable] != enableCount || len(counts) != 4 {
		t.Errorf("audit events: %v", counts)
	}
	// Planning the same bundle again: nothing to add or remove.
	again := e.planBundle(drew, member, exp.Bundle)
	if len(again.Rules.Added)+len(again.Rules.Removed)+len(again.Whitelist.Added)+len(again.Whitelist.Removed) != 0 || again.Profiles[0].Action != "exists" {
		t.Errorf("second plan: %+v %+v %+v", again.Rules, again.Whitelist, again.Profiles)
	}
	// Rollback is the way back.
	e.apiOK(drew, 200, "POST", "/tenants/"+member+"/policy/rollback", map[string]any{"version": before.version, "reason": reason("undo the import")})
	if set := e.current(member); len(set.Rules) != 1 || set.Rules[0].CommandPattern != "push" {
		t.Errorf("after rollback: %+v", set.Rules)
	}
}

func itoa(n int) string {
	data, _ := json.Marshal(n)
	return string(data)
}

// TestBundleAuthorisation: export, plan and import are for administrators
// of the tenant in the path (and platform administrators), never a member,
// and never another tenant.
func TestBundleAuthorisation(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	e := w.e
	exp := e.exportBundle(blair, w.team, "")
	if exp.Name != "team-t" {
		t.Errorf("default name %q", exp.Name)
	}
	text := exp.Bundle
	plan := e.planBundle(blair, w.team, text)
	routes := []struct {
		method, suffix string
		body           any
	}{
		{"GET", "/policy/export", nil},
		{"POST", "/policy/import-plan", map[string]string{"bundle": text}},
		{"POST", "/policy/import", importBody(text, plan)},
	}
	for _, rt := range routes {
		for _, c := range []struct {
			who    *LocalUser
			tenant string
			status int
			code   string
		}{
			{casey, w.team, 403, "forbidden"},              // a member
			{drew, w.team, 404, "tenant_not_found"},        // another tenant's administrator
			{blair, w.drewTenant, 404, "tenant_not_found"}, // the team's administrator, on drew's tenant
			{casey, w.drewTenant, 404, "tenant_not_found"}, // a member of another tenant
		} {
			status, code, data := e.api(c.who, rt.method, "/tenants/"+c.tenant+rt.suffix, rt.body)
			if status != c.status || code != c.code {
				t.Errorf("%s %s as %s on %s: %d %s, want %d %s: %s", rt.method, rt.suffix, c.who.DisplayName, c.tenant, status, code, c.status, c.code, data)
			}
			if strings.Contains(string(data), "bundle") && status >= 400 && strings.Contains(string(data), "schema:") {
				t.Errorf("a refusal holds the bundle: %s", data)
			}
		}
	}
	// The platform administrator, as usual, and the tenant's administrator.
	e.exportBundle(alex, w.team, "")
	e.importBundle(blair, w.team, text, plan)
	e.importBundle(alex, w.team, text, e.planBundle(alex, w.team, text))
	// Drew's own tenant is untouched by all of it.
	if set := e.current(w.drewTenant); set.Version.Number != 1 {
		t.Errorf("drew's tenant changed: version %d", set.Version.Number)
	}
}

// TestBundleCeiling: a bundle wider than the platform's policy is stored,
// the plan warns per rule the ceiling makes inert, and the rule decides no
// wider than the platform allows.
func TestBundleCeiling(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	// The platform narrows to echo only.
	added := detail(t, e.apiOK(alex, 201, "POST", "/platform/policy/rules", ruleBody("allow", "fake", "echo")))
	e.apiOK(alex, 201, "POST", "/platform/policy/rules/"+added.Rules[0].ID+"/remove", map[string]string{"reason": reason("platform allows echo only")})
	text := `schema: tg-team-policy/v1
name: wide-team
version: 7
rules:
  - {effect: allow, subject: {kind: tenant}, pack: fake, command: "*"}
  - {effect: allow, subject: {kind: tenant}, pack: fake, command: show}
  - {effect: allow, subject: {kind: tenant}, pack: fake, command: spawn}
whitelist:
  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: a/b}
commands:
  enabled:
    - {pack: fake, path: echo}
    - {pack: fake, path: show}
`
	plan := e.planBundle(alex, e.tenant, text)
	if len(plan.Warnings) != 2 || plan.Warnings[0].Rule != 1 || plan.Warnings[1].Rule != 2 || plan.Warnings[0].Code != "inert_by_ceiling" {
		t.Fatalf("warnings: %+v", plan.Warnings)
	}
	e.importBundle(alex, e.tenant, text, plan)
	set := e.current(e.tenant)
	if len(set.Rules) != 3 || set.Rules[1].CommandPattern != "show" {
		t.Fatalf("stored rules: %+v", set.Rules)
	}
	if r := e.exec("fake", "show", "1", "-R", "a/b"); r.ExitCode != wire.ExitDenied || !strings.Contains(messages(r), "the platform policy does not allow fake show") {
		t.Errorf("show after a wider import: %+v", r)
	}
	if r := e.exec("fake", "echo", "-R", "a/b"); r.ExitCode != 0 {
		t.Errorf("echo: %+v", r)
	}
	// The tenant's whitelist is the bundle's: g/x is no longer reachable.
	if r := e.exec("fake", "echo", "-R", "g/x"); r.ExitCode != wire.ExitDenied {
		t.Errorf("echo on g/x after the import: %+v", r)
	}
}

// TestBundlePlanBinding: an import carries the hash of the text that was
// planned, the policy version it was planned against and the person's
// reason. Another hash, another text, a policy changed since the plan, or a
// missing field is refused and writes nothing.
func TestBundlePlanBinding(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	exp := e.exportBundle(alex, e.tenant, "?name=team")
	plan := e.planBundle(alex, e.tenant, exp.Bundle)
	if v := e.tenantState(e.tenant).version; plan.BaseVersion != v || v == 0 {
		t.Fatalf("base_version %d, current %d", plan.BaseVersion, v)
	}
	// The tenant's policy changes after the plan: the plan's list of what
	// the import drops no longer holds this rule.
	e.apiOK(alex, 201, "POST", "/tenants/"+e.tenant+"/policy/rules", ruleBody("deny", "fake", "push"))
	before := e.tenantState(e.tenant)
	path := "/tenants/" + e.tenant + "/policy/import"
	with := func(edit func(b map[string]any)) map[string]any {
		b := importBody(exp.Bundle, plan)
		edit(b)
		return b
	}
	e.apiCode(alex, 409, "version_conflict", "POST", path, importBody(exp.Bundle, plan))
	e.apiCode(alex, 409, "version_conflict", "POST", path, with(func(b map[string]any) { b["expect_version"] = 0 }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", path, with(func(b map[string]any) { b["sha256"] = "sha256:" + strings.Repeat("0", 64) }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", path, with(func(b map[string]any) { b["bundle"] = exp.Bundle + "# changed after the plan\n" }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", path, with(func(b map[string]any) { b["sha256"] = strings.ToUpper(plan.SHA256) }))
	e.apiCode(alex, 422, "missing_field", "POST", path, with(func(b map[string]any) { delete(b, "sha256") }))
	e.apiCode(alex, 422, "missing_field", "POST", path, with(func(b map[string]any) { delete(b, "bundle") }))
	e.apiCode(alex, 422, "missing_field", "POST", path, with(func(b map[string]any) { delete(b, "expect_version") }))
	e.apiCode(alex, 422, "reason_required", "POST", path, with(func(b map[string]any) { delete(b, "reason") }))
	e.apiCode(alex, 422, "reason_required", "POST", path, with(func(b map[string]any) { b["reason"] = "short" }))
	e.apiCode(alex, 400, "invalid_body", "POST", path, with(func(b map[string]any) { b["extra"] = "an unknown field" }))
	e.apiCode(alex, 400, "invalid_body", "POST", path, with(func(b map[string]any) { b["expect_version"] = "3" }))
	e.apiCode(alex, 409, "sha256_mismatch", "POST", "/tenants/"+e.tenant+"/policy/import-plan", map[string]string{"bundle": exp.Bundle, "sha256": "sha256:00"})
	e.apiCode(alex, 400, "invalid_body", "POST", "/tenants/"+e.tenant+"/policy/import-plan", map[string]string{"bundle": exp.Bundle, "reason": "the plan takes none"})
	if after := e.tenantState(e.tenant); !reflect.DeepEqual(after, before) {
		t.Errorf("a refused import wrote: %+v -> %+v", before, after)
	}
	// Planned again, the plan shows the new rule among the removals, and
	// the import goes ahead.
	plan = e.planBundle(alex, e.tenant, exp.Bundle)
	if plan.BaseVersion != before.version || len(plan.Rules.Removed) != 1 || plan.Rules.Removed[0].Command != "push" {
		t.Fatalf("second plan: base %d, removed %+v", plan.BaseVersion, plan.Rules.Removed)
	}
	res := e.importBundle(alex, e.tenant, exp.Bundle, plan)
	if res.Policy.Version == nil || res.Policy.Version.Number != before.version+1 || res.Plan.BaseVersion != before.version {
		t.Errorf("import: %+v base %d", res.Policy.Version, res.Plan.BaseVersion)
	}
	// A tenant with no policy version plans base 0, and imports with it.
	_, own := e.addPerson(drew)
	empty := e.planBundle(drew, own, exp.Bundle)
	if empty.BaseVersion != 0 {
		t.Errorf("base for no version: %d", empty.BaseVersion)
	}
	e.importBundle(drew, own, exp.Bundle, empty)

	// Line endings aside: a CRLF checkout of the exported file has the
	// export's hash, plans with it, and imports a plan made from the LF text;
	// a text differing in anything else is still refused.
	crlf := strings.ReplaceAll(exp.Bundle, "\n", "\r\n")
	if p := e.planBundle(drew, own, crlf); p.SHA256 != exp.SHA256 {
		t.Errorf("CRLF plan hash %s, export %s", p.SHA256, exp.SHA256)
	}
	e.apiOK(drew, http.StatusOK, "POST", "/tenants/"+own+"/policy/import-plan", map[string]string{"bundle": crlf, "sha256": exp.SHA256})
	lf := e.planBundle(drew, own, exp.Bundle)
	e.importBundle(drew, own, crlf, lf)
	again := e.planBundle(drew, own, exp.Bundle)
	other := strings.Replace(crlf, "\r\n", " \r\n", 1)
	e.apiCode(drew, 409, "sha256_mismatch", "POST", "/tenants/"+own+"/policy/import", importBody(other, again))
	e.apiCode(drew, 409, "sha256_mismatch", "POST", "/tenants/"+own+"/policy/import-plan", map[string]string{"bundle": other, "sha256": exp.SHA256})
}

// TestBundleHostile sends hostile bundles (threats C16 to C20): each is
// refused before anything is written, or, for commands, refused per command
// while the rest goes on.
func TestBundleHostile(t *testing.T) {
	t.Parallel()
	e, lead, _ := newBundleEnv(t)
	e.apiOK(alex, 201, "POST", "/platform/profiles", map[string]string{"name": "platform-only", "reason": reason("a platform profile")})
	head := "schema: tg-team-policy/v1\nname: hostile\nversion: 1\n"
	rule := func(s string) string { return head + "rules:\n  - " + s + "\n" }
	refused := []struct {
		name, text string
		status     int
		code, want string
	}{
		// C16: widening through the format or the checks.
		{"approval rule", rule("{effect: approval, subject: {kind: tenant}, pack: fake, command: echo}"), 422, "invalid_bundle", "approval"},
		{"person rule", rule("{effect: allow, subject: {kind: person, name: x}, pack: fake, command: echo}"), 422, "invalid_bundle", "does not travel"},
		{"unknown pack", rule("{effect: allow, subject: {kind: tenant}, pack: nosuch, command: echo}"), 422, "unknown_pack", "rules[0]: "},
		{"environment by name only", rule("{effect: allow, subject: {kind: tenant}, pack: fake, command: echo, environment: qa}"), 422, "invalid_bundle", "rules[0].environment"},
		{"unknown environment", rule("{effect: allow, subject: {kind: tenant}, pack: fake, command: echo, environment: {id: qa00000000, label: qa}}"), 422, "invalid_bundle", "is not one of the bundle's environments"},
		{"environment label spoofed", head + "environments:\n  - {id: p0rd5x8m2k, label: prod, production: true}\nrules:\n  - {effect: allow, subject: {kind: tenant}, pack: fake, command: echo, environment: {id: p0rd5x8m2k, label: dev}}\n", 422, "invalid_bundle", "is not the label"},
		{"environment with a host", head + "environments:\n  - {id: p0rd5x8m2k, label: prod, host: x.example.test}\n", 422, "invalid_bundle", "unknown field"},
		{"environment id ../", head + "environments:\n  - {id: ../p0rd5x8, label: prod}\n", 422, "invalid_bundle", "is not an environment id"},
		{"environment label bidi", head + "environments:\n  - {id: p0rd5x8m2k, label: \"pro\u202Ed\"}\n", 422, "invalid_bundle", "bidirectional"},
		{"environment label taken here", head + "environments:\n  - {id: n3wd3v0000, label: DEV}\n", 409, "label_taken", "environments[0]: "},
		{"unknown profile", head + "profiles:\n  - {name: p}\nrules:\n  - {effect: allow, subject: {kind: profile, name: q}, pack: fake, command: echo}\n", 422, "invalid_bundle", "not one of the bundle's profiles"},
		{"constraint on a flag the command lacks", rule("{effect: allow, subject: {kind: tenant}, pack: fake, command: echo, constraints: {flags: {--nosuch: {max: 1}}}}"), 422, "invalid_argument_constraints", "rules[0]: "},
		{"constraint on a gateway-only flag", rule("{effect: allow, subject: {kind: tenant}, pack: fake, command: echo, constraints: {flags: {--host: {fixed: evil.example.test}}}}"), 422, "invalid_argument_constraints", "rules[0]: "},
		{"duplicate rule", head + "rules:\n  - {effect: allow, subject: {kind: tenant}, pack: fake, command: echo}\n  - {effect: allow, subject: {kind: tenant}, pack: fake, command: echo}\n", 409, "duplicate_rule", "rules[1]: the policy already has this rule (rules[0])"},
		{"duplicate entry", head + "whitelist:\n  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: a/b}\n  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: a/b}\n", 409, "duplicate_entry", "whitelist[1]: "},
		{"bare star entry", head + "whitelist:\n  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: \"*\"}\n", 422, "invalid_pattern", "whitelist[0]: "},
		// D150: a suffix pattern is for sf's org only.
		{"suffix entry of another kind", head + "whitelist:\n  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: \"*@sandbox.example.test\"}\n", 422, "invalid_pattern", "only target kind org"},
		{"unknown target kind", head + "whitelist:\n  - {subject: {kind: tenant}, pack: fake, target_kind: cluster, pattern: a/b}\n", 422, "unknown_target_kind", "whitelist[0]: "},
		{"platform profile's name", head + "profiles:\n  - {name: platform-only}\n", 409, "name_taken", "profiles[0]: "},
		// C18: a host, secret or address.
		{"host on a connection", head + "connections_wanted:\n  - {name: c, pack: fake, host: gitlab.example.test}\n", 422, "invalid_bundle", "unknown field"},
		{"upstream_url on a connection", head + "connections_wanted:\n  - {name: c, pack: fake, upstream_url: https://gitlab.example.test}\n", 422, "invalid_bundle", "unknown field"},
		{"a credential", head + "credentials:\n  - {provider: env_file, file: x.env}\n", 422, "invalid_bundle", "unknown field"},
		{"a tenant", head + "tenant: other\n", 422, "invalid_bundle", "unknown field"},
		// C19: names and text.
		{"../ name", "schema: tg-team-policy/v1\nname: ../../etc\nversion: 1\n", 422, "invalid_bundle", "name"},
		{"../ profile", head + "profiles:\n  - {name: ../p}\n", 422, "invalid_bundle", "profiles[0].name"},
		{"bidi note", head + "note: \"ok \u202Etxt.exe\"\n", 422, "invalid_bundle", "bidirectional"},
		{"control character", head + "profiles:\n  - {name: p, description: \"a\\u001b[2Jb\"}\n", 422, "invalid_bundle", "control character"},
		// C20: size and structure.
		{"alias bomb", head + "x: &a [1, 1]\ny: &b [*a, *a]\nz: [*b, *b]\n", 422, "invalid_bundle", "aliases"},
		{"second document", head + "---\n" + head, 422, "invalid_bundle", "more than one"},
		{"too many entries", head + "whitelist:\n" + strings.Repeat("  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: a/b}\n", policy.MaxBundleEntries+1), 422, "invalid_bundle", "at most 1000"},
	}
	before := e.tenantState(lead)
	for _, c := range refused {
		for _, route := range []string{"import-plan", "import"} {
			body := map[string]any{"bundle": c.text, "sha256": policy.BundleHash([]byte(c.text))}
			if route == "import" {
				body["expect_version"], body["reason"] = before.version, bundleReason
			}
			status, code, data := e.api(alex, "POST", "/tenants/"+lead+"/policy/"+route, body)
			if status != c.status || code != c.code || !strings.Contains(string(data), c.want) {
				t.Errorf("%s, %s: %d %s, want %d %s with %q: %s", c.name, route, status, code, c.status, c.code, c.want, data)
			}
		}
	}
	// A text over the cap is refused by the format; a body over the body
	// cap before it is read in full.
	big := head + "note: x\n" + strings.Repeat("# padding\n", policy.MaxBundleBytes/10+1)
	e.apiCode(alex, 422, "invalid_bundle", "POST", "/tenants/"+lead+"/policy/import-plan", map[string]string{"bundle": big})
	huge := head + "note: x\n" + strings.Repeat("# padding\n", 13*policy.MaxBundleBytes/10)
	e.apiCode(alex, 400, "invalid_body", "POST", "/tenants/"+lead+"/policy/import-plan", map[string]string{"bundle": huge})
	if after := e.tenantState(lead); !reflect.DeepEqual(after, before) {
		t.Fatalf("a refused bundle wrote: %+v -> %+v", before, after)
	}

	// C17: a bundle that enables a write, a command that prints a
	// credential, an unreviewed command and one that does not exist: each is
	// refused and reported, and the rest goes on.
	e.write(func(tx storage.Tx) error {
		cmd, err := tx.Platform().FindCommand("fake", "spawn")
		if err != nil {
			return err
		}
		cmd.ExposesCredentials = true
		return tx.Platform().UpdateCommand(cmd)
	})
	e.write(func(tx storage.Tx) error {
		return tx.Tenant(lead).PutCommandSetting(&storage.CommandSetting{PackID: "fake", CommandPath: "spawn", Enabled: false})
	})
	e.apiOK(alex, 200, "PUT", "/tenants/"+lead+"/command-settings/fake/show", map[string]any{"enabled": false})
	text := head + `rules:
  - {effect: allow, subject: {kind: tenant}, pack: fake, command: "*"}
whitelist:
  - {subject: {kind: tenant}, pack: fake, target_kind: repository, pattern: a/b}
commands:
  enabled:
    - {pack: fake, path: push}
    - {pack: fake, path: spawn}
    - {pack: fake, path: list}
    - {pack: fake, path: nosuch}
    - {pack: other, path: echo}
    - {pack: fake, path: show}
    - {pack: fake, path: echo}
`
	plan := e.planBundle(alex, lead, text)
	want := map[string]string{"push": "operation_not_available", "spawn": "operation_not_available", "list": "review_required", "nosuch": "command_not_found"}
	res := e.importBundle(alex, lead, text, plan)
	for _, cs := range [][]admin.BundleCommandPlan{plan.Commands, res.Plan.Commands} {
		for _, c := range cs {
			switch {
			case c.PackID == "other" && (c.Action != "refused" || deref(c.Code) != "command_not_found"):
				t.Errorf("other echo: %+v", c)
			case want[c.Path] != "" && (c.Action != "refused" || deref(c.Code) != want[c.Path]):
				t.Errorf("%s: %+v, want refused %s", c.Path, c, want[c.Path])
			}
		}
	}
	got := map[string]string{}
	for _, c := range res.Plan.Commands {
		got[c.PackID+" "+c.Path] = c.Action
	}
	if got["fake show"] != "enabled" || got["fake echo"] != "already_enabled" {
		t.Errorf("import outcomes: %v", got)
	}
	enabled := strings.Join(e.tenantState(lead).enabled, ",")
	for _, never := range []string{"fake push", "fake spawn", "fake list"} {
		if strings.Contains(enabled, never) {
			t.Errorf("%s was enabled: %s", never, enabled)
		}
	}
	if !strings.Contains(enabled, "fake show") {
		t.Errorf("show was not enabled: %s", enabled)
	}
}

// TestBundleAtTheTextCap: a policy whose export is just under the format's
// text cap is exported, planned and imported; once escaped as a JSON string
// its body is larger than the text, which the body cap must allow.
func TestBundleAtTheTextCap(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	base := e.current(e.tenant)
	alexID := e.core.LocalPerson().ID
	// version writes the tenant's AllowAll policy and entries up to the cap whose
	// patterns are extra characters longer than the shortest.
	version := func(extra int) {
		entries := append([]*storage.WhitelistEntry(nil), base.Whitelist...)
		for i := len(entries); i < policy.MaxBundleEntries; i++ {
			entries = append(entries, &storage.WhitelistEntry{SubjectKind: storage.SubjectTenant, SubjectID: e.tenant, PackID: "fake",
				TargetKind: "repository", Pattern: fmt.Sprintf("g/p%04d-%s", i, strings.Repeat("x", extra))})
		}
		e.write(func(tx storage.Tx) error {
			_, _, _, err := storage.WriteVersion(tx.Tenant(e.tenant), storage.TenantPolicyName, alexID, "test: a policy near the cap", time.Now(), base.Rules, entries)
			return err
		})
	}
	version(0)
	short := len(e.exportBundle(alex, e.tenant, "?name=big").Bundle)
	// Each extra character of a pattern adds one byte to the text.
	version((policy.MaxBundleBytes - 256 - short) / (policy.MaxBundleEntries - len(base.Whitelist)))
	exp := e.exportBundle(alex, e.tenant, "?name=big")
	if n := len(exp.Bundle); n > policy.MaxBundleBytes || n < policy.MaxBundleBytes-2048 {
		t.Fatalf("export of %d bytes, want just under %d", n, policy.MaxBundleBytes)
	}
	body, _ := json.Marshal(map[string]string{"bundle": exp.Bundle})
	if len(body) <= policy.MaxBundleBytes {
		t.Fatalf("the body is %d bytes: the test does not reach past the text cap", len(body))
	}
	_, member := e.addPerson(drew)
	plan := e.planBundle(drew, member, exp.Bundle)
	if len(plan.Whitelist.Added) != policy.MaxBundleEntries {
		t.Errorf("plan adds %d entries", len(plan.Whitelist.Added))
	}
	e.importBundle(drew, member, exp.Bundle, plan)
	if set := e.current(member); len(set.Whitelist) != policy.MaxBundleEntries {
		t.Errorf("imported %d entries", len(set.Whitelist))
	}
}
