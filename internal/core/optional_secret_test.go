package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// Tests of D126, the optional secret: a pack whose credential variables are
// all optional (the fake pack with OptionalToken: FAKE_TOKEN is in
// connection.credential.optional_variables) has connections that supply it
// or not, in docker mode too, and its backend gets it only when supplied.

// TestOptionalSecretDocker: in docker mode a connection of such a pack may
// name no reference: it gets the host reference, which holds nothing, and
// its backend runs with no FAKE_TOKEN; an update keeps it. A connection that
// names a volume_store reference supplying the variable gets it. A
// reference that names it with no secret set is refused at run time, and
// an empty secret is never stored. A pack that requires its secret still
// refuses a connection with none.
func TestOptionalSecretDocker(t *testing.T) {
	// The core's own environment holds the variable: a connection that
	// supplies none must still give its backend none (threat model C27).
	const coreToken = "core-env-token-4b19d7e2"
	t.Setenv("FAKE_TOKEN", coreToken)
	e := newDockerEnv(t, dockerOptions{pack: fakebackend.PackOptions{OptionalToken: true}})
	tp := "/tenants/" + e.tenant
	var conn struct {
		ID              string
		CredentialRefID string `json:"credential_ref_id"`
	}
	_ = json.Unmarshal(e.apiOK(alex, 201, "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "fake-open",
		"upstream_url": fakebackend.Host, "reason": reason("a connection with no token")}), &conn)
	var refs struct {
		Items []struct {
			ID, Provider string
			Variables    []string
		}
	}
	_ = json.Unmarshal(e.apiOK(alex, 200, "GET", tp+"/credentials", nil), &refs)
	found := false
	for _, r := range refs.Items {
		if r.ID == conn.CredentialRefID {
			found = true
			if r.Provider != storage.ProviderHost || len(r.Variables) != 0 {
				t.Errorf("the connection's reference: %+v", r)
			}
		}
	}
	if !found {
		t.Errorf("the connection's reference %q is not listed", conn.CredentialRefID)
	}
	r := e.exec("fake", "echo", "--repo", "a/b")
	if r.ExitCode != 0 {
		t.Fatalf("echo with no token: %s\n%s", brief(r), e.logs.String())
	}
	echo := echoOf(t, r)
	if _, ok := echo.Env["FAKE_TOKEN"]; ok {
		t.Error("the backend got FAKE_TOKEN with no reference supplying it")
	}
	for k, v := range echo.Env {
		if strings.Contains(v, coreToken) {
			t.Errorf("the backend got the core's own FAKE_TOKEN in %s", k)
		}
	}
	// An update re-checks the reference it keeps, and keeps this one.
	e.apiOK(alex, 200, "PATCH", tp+"/connections/"+conn.ID, map[string]any{"name": "fake-open-2", "reason": reason("rename it")})

	// Another tenant's connection supplies the token.
	_, bt := e.addPerson(blair)
	e.enableMCP(bt, "fake")
	e.whitelistIn(bt, "fake", "repository", "a/b", "")
	e.apiConnection(bt, "fake-token", e.volumeRef(bt, map[string]string{"FAKE_TOKEN": dockerTokenB}, "FAKE_TOKEN"))
	rb := e.callAs(blair, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "--repo", "a/b"}})
	if rb.ExitCode != 0 || echoOf(t, rb).Env["FAKE_TOKEN"] != dockerTokenB {
		t.Errorf("echo with the token: %s", brief(rb))
	}

	// A reference that names the optional variable must hold it.
	_, ct := e.addPerson(casey)
	e.enableMCP(ct, "fake")
	e.whitelistIn(ct, "fake", "repository", "a/b", "")
	empty := e.volumeRef(ct, nil, "FAKE_TOKEN")
	e.apiConnection(ct, "fake-unset", empty)
	// D134: only spaces or tabs is refused as an empty value is, with its message.
	for _, blank := range []string{"", "   ", "\t", " \t "} {
		status, code, data := e.api(alex, "PUT", "/tenants/"+ct+"/credentials/"+empty+"/secrets/FAKE_TOKEN", map[string]string{"value": blank, "reason": reason("a blank token")})
		if status != 422 || code != "invalid_secret" || !strings.Contains(string(data), "the secret is empty") {
			t.Errorf("PUT %q: %d %s %s", blank, status, code, data)
		}
	}
	rc := e.callAs(casey, wire.PathExec, wire.ExecRequest{Args: []string{"fake", "echo", "--repo", "a/b"}})
	if rc.ExitCode != wire.ExitGatewayError || !strings.Contains(messages(rc), "holds no secret for FAKE_TOKEN") {
		t.Errorf("echo on a reference with no secret set: %s", brief(rc))
	}
	if strings.Contains(e.logs.String(), dockerTokenB) {
		t.Error("the core's log holds the token")
	}
}

// TestOptionalSecretRequiredStillRequired: the fake pack as shipped to
// tests, whose FAKE_TOKEN is the isolated route's secret (required), still
// refuses a docker-mode connection with no reference, and a reference that
// supplies nothing.
func TestOptionalSecretRequiredStillRequired(t *testing.T) {
	t.Parallel()
	e := newDockerEnv(t, dockerOptions{})
	tp := "/tenants/" + e.tenant
	e.apiCode(alex, 422, "credential_required", "POST", tp+"/connections", map[string]any{"pack_id": "fake", "name": "fake-open",
		"upstream_url": fakebackend.Host, "reason": reason("a connection with no token")})
}

// TestOptionalSecretOnboarding: onboarding in docker mode offers the
// optional variable (required false); with no provider and no variables the
// credential step is not_needed and the connection runs with no secret;
// with a provider and no variable it is refused; naming the variable makes
// a reference as for a required one. Status never says secret_missing for a
// connection that gave none, and rotate says how to add one by hand.
func TestOptionalSecretOnboarding(t *testing.T) {
	t.Parallel()
	p := onboardPack(onboardOptions{})
	p.OptionalToken = true
	e := newDockerEnv(t, dockerOptions{pack: p})
	tid := e.tenant
	var plan admin.OnboardingPlan
	e.onboardOK(alex, tid, "plan", map[string]any{"pack_id": "fake", "environment": "dev", "host": fakebackend.Host}, &plan)
	if !plan.Available || len(plan.Variables) != 1 || *plan.Variables[0].Name != "FAKE_TOKEN" || plan.Variables[0].Required || len(plan.Providers) == 0 {
		t.Errorf("plan %+v", plan)
	}
	if s := stepOf(t, plan.Steps, "credential"); s.State != "not_needed" || !strings.Contains(s.Detail, "FAKE_TOKEN is optional") {
		t.Errorf("plan's credential step %+v", s)
	}
	if status, code, _ := e.onboard(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host, "provider": storage.ProviderVolumeStore}), nil); status != 422 || code != "invalid_variables" {
		t.Errorf("a provider with no variable: %d %s", status, code)
	}
	var res admin.OnboardingResult
	e.onboardOK(alex, tid, "apply", applyBody(map[string]any{"host": fakebackend.Host, "targets": []map[string]string{{"kind": "repository", "pattern": "a/b"}}}), &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "not_needed" || len(res.SecretsNeeded) != 0 || stepOf(t, res.Steps, "connection").State != "created" {
		t.Fatalf("apply with no token %+v", res)
	}
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=dev"); st.State == "secret_missing" || st.Provider == nil || *st.Provider != storage.ProviderHost {
		t.Errorf("status with no token %+v", st)
	}
	var v admin.OnboardingVerifyResult
	e.onboardOK(alex, tid, "verify", map[string]any{"pack_id": "fake", "environment": "dev"}, &v)
	if v.Outcome != "healthy" {
		t.Errorf("verify with no token %+v\n%s", v, e.logs.String())
	}
	// A rerun keeps the connection as it is; naming the variable now is a
	// change onboarding does not make.
	e.onboardOK(alex, tid, "apply", applyBody(nil), &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "not_needed" {
		t.Errorf("rerun %+v", s)
	}
	if status, code, _ := e.onboard(alex, tid, "apply", applyBody(map[string]any{"variables": []string{"FAKE_TOKEN"}}), nil); status != 409 || code != "choice_differs" {
		t.Errorf("naming the token on the existing connection: %d %s", status, code)
	}
	status, code, data := e.onboard(alex, tid, "rotate", map[string]any{"pack_id": "fake", "environment": "dev", "reason": "rotate the fake token"}, nil)
	if status != 409 || code != "nothing_to_rotate" || !strings.Contains(string(data), "without a secret") {
		t.Errorf("rotate with no token: %d %s %s", status, code, data)
	}

	// In another environment the token is given: a volume_store reference
	// supplying it, and its secret is what is left to set.
	body := applyBody(map[string]any{"environment": "sit", "host": fakebackend.Host, "variables": []string{"FAKE_TOKEN"}})
	e.onboardOK(alex, tid, "apply", body, &res)
	if s := stepOf(t, res.Steps, "credential"); s.State != "created" || strings.Join(res.SecretsNeeded, ",") != "FAKE_TOKEN" {
		t.Fatalf("apply with the token %+v", res)
	}
	if st := e.statusOf(alex, tid, "pack_id=fake&environment=sit"); st.State != "secret_missing" {
		t.Errorf("status before the token is set %+v", st)
	}
}
