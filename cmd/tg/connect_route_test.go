package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
)

// Tests of tg connect with host-target routing: the fake pack with a
// server target kind that is its connection's host (HostTarget), so a
// tenant may have a connection per server in one environment, on a
// docker-mode core in this process. No real backend or host is used.

// routeOnboarding is the fake pack's onboarding block for HostTarget: the
// verify read runs on the connection's own server.
const routeOnboarding = `onboarding:
  credential_help:
    local:
      text: Nothing to create in local mode.
    docker:
      text: A fake token for the fake backend.
  variables:
    - {name: FAKE_TOKEN, prompt: The fake token}
  verify:
    command: nodes
    args: [--label, onboarding]
  default_reads: [nodes]
`

const (
	routeHostA  = "srv-a.example.test"
	routeHostB  = "srv-b.example.test"
	routeTokenA = "fake-route-token-a-61c2"
	routeTokenB = "fake-route-token-b-94de"
)

func newRouteConnectEnv(t *testing.T) *connectEnv {
	t.Helper()
	e := newConnectEnvPack(t, fakebackend.PackOptions{HasEnvironments: true, HostTarget: true, Onboarding: routeOnboarding})
	// The servers are whitelisted in dev, as a team import would: onboarding
	// never picks the connection's host kind.
	for _, h := range []string{routeHostA, routeHostB} {
		var out, errOut bytes.Buffer
		if code := runAdmin([]string{"whitelist", "add", "--pack", "fake", "--kind", "server", "--env", "dev", "--pattern", h, "--reason", "test: the lab server"}, &out, &errOut); code != 0 {
			t.Fatalf("whitelist %s: %d\n%s\n%s", h, code, out.String(), errOut.String())
		}
	}
	return e
}

// routeStatus is tg connect --status for the fake pack in dev, flattened.
func routeStatus(t *testing.T, extra ...string) (string, []map[string]any) {
	t.Helper()
	noTerm := connectDeps{terminal: func() bool { return false }, prompt: &scriptPrompter{t: t}, now: time.Now}
	var out, errOut bytes.Buffer
	if code := connectMain(append([]string{"--status", "fake", "--env", "dev"}, extra...), &out, &errOut, noTerm); code != 0 {
		t.Fatalf("status: %d\n%s", code, errOut.String())
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	out.Reset()
	if code := connectMain([]string{"--status", "fake", "--env", "dev", "--json"}, &out, &errOut, noTerm); code != 0 {
		t.Fatalf("status --json: %d\n%s", code, errOut.String())
	}
	if err := json.Unmarshal(out.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	connectMain([]string{"--status", "fake", "--env", "dev"}, &text, &errOut, noTerm)
	return flat(text.String()), list.Items
}

// TestConnectSecondHost: tg connect --host on another server makes a
// second connection in the environment beside the first (with a name of
// its own), each verified on its own server; without --host the plan names
// both hosts and asks for one; --status shows a line per host with the
// --host that picks it; --rotate takes --host; the same host again finds
// its connection and changes nothing.
func TestConnectSecondHost(t *testing.T) {
	e := newRouteConnectEnv(t)
	var texts []string
	// The kinds that are not the host are offered for picks; none is
	// picked (the servers are whitelisted already).
	noPicks := []qa{{want: "whitelist which repository?"}, {want: "whitelist which group?"}}
	code, out, errOut, p := e.connect(append([]qa{
		{want: "expires on", answer: ""},
		{secret: true, want: "The fake token (FAKE_TOKEN, not shown)", answer: routeTokenA},
	}, noPicks...), "fake", "--env", "dev", "--host", routeHostA)
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(flat(out), "connection created") || !strings.Contains(flat(out), "healthy on "+routeHostA+", exit 0") {
		t.Fatalf("the first host: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	// One line, no host column, as before.
	if text, items := routeStatus(t); len(items) != 1 || !strings.Contains(text, "PACK ENVIRONMENT STATE SECRET NEXT") || !strings.Contains(text, "fake dev connected") {
		t.Errorf("status with one: %s %v", text, items)
	}

	// Another host without --name: the first took the default name, so the
	// plan says to give one, and nothing is asked or written.
	code, out, errOut, _ = e.connect(nil, "fake", "--env", "dev", "--host", routeHostB)
	if code != exitUsage || !strings.Contains(flat(out), "connection needs_input give name: connection fake-dev (on "+routeHostA+") already has the default name fake-dev") ||
		!strings.Contains(errOut, "tg: give --name:") || strings.Contains(out, "== apply") {
		t.Errorf("a second host without --name: %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut, p = e.connect(append([]qa{
		{want: "expires on", answer: ""},
		{secret: true, want: "The fake token (FAKE_TOKEN, not shown)", answer: routeTokenB},
	}, noPicks...), "fake", "--env", "dev", "--host", routeHostB, "--name", "fake-b")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(flat(out), "connection create connection fake-b on "+routeHostB) || !strings.Contains(flat(out), "connection created") ||
		!strings.Contains(flat(out), "healthy on "+routeHostB+", exit 0") || strings.Contains(out, "host_differs") {
		t.Fatalf("the second host: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}

	// Two lines, each with its host and the --host that picks it.
	text, items := routeStatus(t)
	if len(items) != 2 || items[0]["host"] != routeHostA || items[1]["host"] != routeHostB || items[0]["state"] != "connected" || items[1]["state"] != "connected" ||
		!strings.Contains(text, "PACK ENVIRONMENT HOST STATE SECRET NEXT") || !strings.Contains(text, "fake dev "+routeHostA+" connected") ||
		!strings.Contains(text, "fake dev "+routeHostB+" connected") {
		t.Errorf("status with two: %s %v", text, items)
	}

	// The same host again: its connection, nothing to do but the picks.
	code, out, errOut, p = e.connect(noPicks, "fake", "--env", "dev", "--host", strings.ToUpper(routeHostB))
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(flat(out), "connection exists connection fake-b on "+routeHostB) || strings.Contains(out, "connection created") {
		t.Errorf("the second host again: %d\n%s\n%s", code, out, errOut)
	}

	// Without --host: the plan names both, the host is asked, and the
	// answer picks one.
	code, out, errOut, p = e.connect(append([]qa{{want: "upstream host", answer: routeHostA}}, noPicks...), "fake", "--env", "dev")
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(flat(out), "give host: the tenant has 2 fake connections in environment dev, one per server, on "+routeHostA+", "+routeHostB) ||
		!strings.Contains(flat(out), "healthy on "+routeHostA) || strings.Contains(out, "connection created") {
		t.Errorf("without --host: %d\n%s\n%s", code, out, errOut)
	}

	// --rotate needs the host to know which; with it, that connection's.
	code, out, errOut, _ = e.connect(nil, "fake", "--env", "dev", "--rotate")
	if code == 0 || !strings.Contains(errOut+out, "the tenant has 2 fake connections in environment dev") {
		t.Errorf("rotate without --host: %d\n%s\n%s", code, out, errOut)
	}
	code, out, errOut, p = e.connect([]qa{
		{want: "expires on", answer: ""},
		{secret: true, want: "FAKE_TOKEN", answer: routeTokenB},
	}, "fake", "--env", "dev", "--rotate", "--host", routeHostB)
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(out, "FAKE_TOKEN: set") || !strings.Contains(flat(out), "healthy on "+routeHostB) {
		t.Errorf("rotate --host: %d\n%s\n%s", code, out, errOut)
	}
	e.noSecrets([]string{routeTokenA, routeTokenB}, texts...)
}

// TestConnectAllTwoHosts: a hosts file that lists the fake pack in dev
// once per server, each with its own name, connects both in one run; the
// second server is asked its own secret (the run offers a typed secret
// again only for the same pack and host); the summary names the hosts; a
// rerun finds both and asks nothing.
func TestConnectAllTwoHosts(t *testing.T) {
	e := newRouteConnectEnv(t)
	hosts := writeHosts(t, "schema: tg-hosts/v0\nconnections:\n"+
		"  - {pack: fake, env: dev, host: "+routeHostA+", name: fake-a}\n"+
		"  - {pack: fake, env: dev, host: "+routeHostB+", name: fake-b}\n")
	code, out, errOut, p := e.connect([]qa{
		{want: "expires on", answer: ""},
		{secret: true, want: "The fake token (FAKE_TOKEN, not shown)", answer: routeTokenA},
		{want: "expires on", answer: ""},
		{secret: true, want: "The fake token (FAKE_TOKEN, not shown)", answer: routeTokenB},
	}, "--all", "--hosts", hosts)
	texts := []string{out, errOut, strings.Join(p.asked, "\n")}
	if code != 0 {
		t.Fatalf("--all: %d\n%s\n%s\n%s", code, out, errOut, e.logs.String())
	}
	for _, want := range []string{"==== fake in dev on " + routeHostA + " (1 of 2)", "==== fake in dev on " + routeHostB + " (2 of 2)",
		"healthy on " + routeHostA, "healthy on " + routeHostB,
		"==== tg connect --all PACK ENVIRONMENT HOST RESULT fake dev " + routeHostA + " connected fake dev " + routeHostB + " connected"} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("--all output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(strings.Join(p.asked, "\n"), "Use the same") {
		t.Errorf("a secret typed for %s was offered for %s", routeHostA, routeHostB)
	}
	// Each connection has its own reference.
	conns := e.api("/tenants/" + e.tenantID() + "/connections")
	var list struct {
		Items []struct {
			Name            string `json:"name"`
			UpstreamURL     string `json:"upstream_url"`
			CredentialRefID string `json:"credential_ref_id"`
		} `json:"items"`
	}
	_ = json.Unmarshal([]byte(conns), &list)
	refs := map[string]bool{}
	for _, c := range list.Items {
		refs[c.CredentialRefID] = true
	}
	if len(list.Items) != 2 || len(refs) != 2 {
		t.Errorf("connections: %s", conns)
	}

	// A rerun: both exist, nothing asked.
	code, out, errOut, p = e.connect(nil, "--all", "--hosts", hosts)
	texts = append(texts, out, errOut, strings.Join(p.asked, "\n"))
	if code != 0 || !strings.Contains(flat(out), "PACK ENVIRONMENT HOST RESULT fake dev "+routeHostA+" exists fake dev "+routeHostB+" exists") ||
		!strings.Contains(flat(out), "nothing asked (tg connect fake --env dev --host "+routeHostB+" checks it again)") {
		t.Errorf("rerun: %d\n%s\n%s", code, out, errOut)
	}
	e.noSecrets([]string{routeTokenA, routeTokenB}, texts...)
}
