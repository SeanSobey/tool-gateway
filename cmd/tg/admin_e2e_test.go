package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/toolstore"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// mustTG runs tg and fails the test unless it exits with want.
func (e *e2e) mustTG(want int, args ...string) (string, string) {
	e.t.Helper()
	code, out, errOut := e.tg(args...)
	if code != want {
		// Tokens are masked, so none reaches the test output.
		e.t.Fatalf("tg %s: exit %d, want %d\nstdout %s\nstderr %s", strings.Join(args, " "), code, want, redact.Value(out), redact.Value(errOut))
	}
	return out, errOut
}

func jsonLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var items []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("not JSON Lines: %q: %v", line, err)
		}
		items = append(items, m)
	}
	return items
}

func TestE2EAdminCommands(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)

	out, _ := e.mustTG(0, "admin", "whoami", "--json")
	var me struct {
		Person struct {
			IsPlatformAdmin bool `json:"is_platform_admin"`
		} `json:"person"`
		SelectedTenant *struct{ Name string } `json:"selected_tenant"`
		Memberships    []any                  `json:"memberships"`
	}
	if err := json.Unmarshal([]byte(out), &me); err != nil || !me.Person.IsPlatformAdmin || me.SelectedTenant == nil || len(me.Memberships) != 1 {
		t.Fatalf("whoami: %s %v", out, err)
	}
	out, _ = e.mustTG(0, "admin", "whoami")
	if !strings.Contains(out, "platform administrator") || !strings.Contains(out, "default") {
		t.Errorf("whoami: %s", out)
	}

	out, _ = e.mustTG(0, "admin", "connection", "list")
	if !strings.Contains(out, "fake") || !strings.Contains(out, fakebackend.Host) {
		t.Errorf("connection list: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "connection", "show", "fake")
	if !strings.Contains(out, "status:                active") {
		t.Errorf("connection show: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "pack", "list")
	if !strings.Contains(out, "fake") || !strings.Contains(out, "1.2.3") || !strings.Contains(out, "installed") {
		t.Errorf("pack list: %s", out)
	}
	// The import of policy.yaml reviewed the five reads it allowed; the
	// write stays new.
	out, _ = e.mustTG(0, "admin", "command", "list", "--pack", "fake", "--review-state", "new", "--json")
	if n := len(jsonLines(t, out)); n != 1 {
		t.Errorf("new commands: %d", n)
	}
	out, _ = e.mustTG(0, "admin", "command", "list", "--pack", "fake", "--review-state", "reviewed", "--json")
	if n := len(jsonLines(t, out)); n != 5 {
		t.Errorf("reviewed commands: %d", n)
	}

	// Tenants and members.
	e.mustTG(exitUsage, "admin", "tenant", "create", "--name", "team-e2e", "--kind", "team")
	e.mustTG(0, "admin", "tenant", "create", "--name", "team-e2e", "--kind", "team", "--reason", "a team for the e2e test")
	out, _ = e.mustTG(0, "admin", "tenant", "list")
	if !strings.Contains(out, "team-e2e") {
		t.Errorf("tenant list: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "member", "add", "uid-e2e-1", "--name", "dana.tester", "--tenant", "team-e2e", "--reason", "dana joins the team", "--json")
	var added struct{ ID, Role string }
	if err := json.Unmarshal([]byte(out), &added); err != nil || added.Role != "member" {
		t.Fatalf("member add: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "member", "list", "--tenant", "team-e2e", "--json")
	if items := jsonLines(t, out); len(items) != 1 || items[0]["display_name"] != "dana.tester" {
		t.Errorf("member list: %s", out)
	}
	e.mustTG(0, "admin", "member", "remove", added.ID, "--tenant", "team-e2e", "--reason", "dana leaves the team")
	out, _ = e.mustTG(0, "admin", "member", "list", "--tenant", "team-e2e", "--json")
	if strings.TrimSpace(out) != "" {
		t.Errorf("member list after remove: %s", out)
	}

	// Running in a tenant the person does not belong to.
	e.extra = []string{wire.EnvTenant + "=team-e2e"}
	_, errOut := e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, `not a member of tenant "team-e2e"`) {
		t.Errorf("non-member run: %s", errOut)
	}
	e.extra = nil
	_, errOut = e.mustTG(wire.ExitDenied, "use", "team-e2e")
	if !strings.Contains(errOut, "not a member") {
		t.Errorf("tg use: %s", errOut)
	}
	out, _ = e.mustTG(0, "use")
	if !strings.Contains(out, "default tenant:") {
		t.Errorf("tg use: %s", out)
	}

	// Executions.
	e.mustTG(0, "fake", "echo", "--repo", "a/b")
	out, _ = e.mustTG(0, "admin", "execution", "list", "--last", "1", "--json")
	items := jsonLines(t, out)
	if len(items) != 1 || items[0]["decision"] != "allow" || items[0]["decision_source"] != "policy" {
		t.Fatalf("execution list: %s", out)
	}
	id, _ := items[0]["id"].(string)
	out, _ = e.mustTG(0, "admin", "execution", "show", id)
	if !strings.Contains(out, "decision_source:") || !strings.Contains(out, "connection:") {
		t.Errorf("execution show: %s", out)
	}
	out, _ = e.mustTG(0, "log", "show", "--last", "5")
	if !strings.Contains(out, "fake echo") {
		t.Errorf("log show: %s", out)
	}

	// Connection changes take effect on the next command.
	e.mustTG(0, "admin", "connection", "update", "fake", "--host", "other.example.test", "--reason", "the host moved")
	out, _ = e.mustTG(0, "fake", "echo", "--repo", "a/b")
	var echo fakebackend.Echo
	if err := json.Unmarshal([]byte(out), &echo); err != nil || echo.Env[fakebackend.HostEnv] != "other.example.test" {
		t.Errorf("after update: %s", out)
	}
	e.mustTG(0, "admin", "connection", "disable", "fake", "--reason", "switch it off for the test")
	_, errOut = e.mustTG(wire.ExitGatewayError, "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, "tg admin connection add --pack fake") {
		t.Errorf("after disable: %s", errOut)
	}

	// The audit trail.
	out, _ = e.mustTG(0, "admin", "audit", "list", "--all", "--json")
	actions := map[string]int{}
	for _, it := range jsonLines(t, out) {
		a, _ := it["action"].(string)
		actions[a]++
	}
	for _, a := range []string{"person.create", "tenant.create", "connection.create", "connection.update", "connection.disable", "membership.create", "membership.end"} {
		if actions[a] == 0 {
			t.Errorf("no %s event: %v", a, actions)
		}
	}
	out, _ = e.mustTG(0, "admin", "audit", "verify")
	if !strings.Contains(out, "audit chain intact") {
		t.Errorf("verify: %s", out)
	}
	e.mustTG(exitUsage, "admin", "connection", "disable", "fake")
	e.mustTG(exitUsage, "admin", "nonsense", "verb")
}

// TestE2EMemberRole: tg admin member role changes a member's role through the
// role route (D78); the tenant's last administrator is refused in plain words,
// for a role change and a removal alike, and the flags are checked before
// anything is sent.
func TestE2EMemberRole(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	out, _ := e.mustTG(0, "admin", "whoami", "--json")
	var me struct {
		Person struct{ ID string } `json:"person"`
	}
	if err := json.Unmarshal([]byte(out), &me); err != nil || me.Person.ID == "" {
		t.Fatalf("whoami: %s %v", out, err)
	}
	why := "--reason=a member role e2e test"

	// Flags are checked first.
	for _, args := range [][]string{
		{"admin", "member", "role", me.Person.ID, why},                    // no --role
		{"admin", "member", "role", me.Person.ID, "--role", "owner", why}, // not a role
		{"admin", "member", "role", me.Person.ID, "--role", "ADMIN", why}, // roles are lower case
		{"admin", "member", "role", me.Person.ID, "--role", "member"},     // no reason
		{"admin", "member", "role", me.Person.ID, "--role", "member", "--reason", "short"},
		{"admin", "member", "role", "--role", "member", why},                              // no person
		{"admin", "member", "role", me.Person.ID, "x", "--role", "member", why},           // two
		{"admin", "member", "role", me.Person.ID, "--role", "member", "--name", "n", why}, // a flag of member add
	} {
		e.mustTG(exitUsage, args...)
	}

	// The only administrator: refused, with the way out.
	for _, args := range [][]string{
		{"admin", "member", "role", me.Person.ID, "--role", "member", why},
		{"admin", "member", "remove", me.Person.ID, why},
	} {
		_, errOut := e.mustTG(exitFailed, args...)
		if !strings.Contains(errOut, "last administrator (last_admin)") || !strings.Contains(errOut, "make someone else an administrator first") {
			t.Errorf("tg %s: %s", strings.Join(args, " "), errOut)
		}
	}

	out, _ = e.mustTG(0, "admin", "member", "add", "uid-e2e-2", "--name", "dana.tester", why, "--json")
	var dana struct{ ID, Role string }
	if err := json.Unmarshal([]byte(out), &dana); err != nil || dana.Role != "member" {
		t.Fatalf("member add: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "member", "role", dana.ID, "--role", "admin", why)
	if !strings.Contains(out, "dana.tester ("+dana.ID+") is now an administrator of ") {
		t.Errorf("member role: %s", out)
	}
	// Two administrators: the caller may step down.
	out, _ = e.mustTG(0, "admin", "member", "role", me.Person.ID, "--role", "member", why, "--json")
	var mine struct{ ID, Role string }
	if err := json.Unmarshal([]byte(out), &mine); err != nil || mine.ID != me.Person.ID || mine.Role != "member" {
		t.Errorf("member role --json: %s", out)
	}
	// Dana is now the last administrator; the caller, a platform
	// administrator, still manages the tenant.
	if _, errOut := e.mustTG(exitFailed, "admin", "member", "role", dana.ID, "--role", "member", why); !strings.Contains(errOut, "last_admin") {
		t.Errorf("demote the last administrator: %s", errOut)
	}
	if _, errOut := e.mustTG(exitFailed, "admin", "member", "role", me.Person.ID, "--role", "member", why); !strings.Contains(errOut, "no_change") ||
		strings.Contains(errOut, "make someone else") {
		t.Errorf("no change: %s", errOut)
	}
	// Someone who is not a member, and ids that try to reach another route.
	for _, id := range []string{"no-such-person", "../remove", dana.ID + "/remove", "%2e%2e"} {
		if _, errOut := e.mustTG(exitFailed, "admin", "member", "role", id, "--role", "member", why); !strings.Contains(errOut, "member_not_found") {
			t.Errorf("member role %q: %s", id, errOut)
		}
	}
	out, _ = e.mustTG(0, "admin", "member", "list", "--json")
	roles := map[string]any{}
	for _, it := range jsonLines(t, out) {
		roles[it["id"].(string)] = it["role"]
	}
	if roles[dana.ID] != "admin" || roles[me.Person.ID] != "member" || len(roles) != 2 {
		t.Errorf("members after the changes: %v", roles)
	}
	out, _ = e.mustTG(0, "admin", "audit", "list", "--json")
	if n := strings.Count(out, `"membership.role.set"`); n != 2 {
		t.Errorf("%d membership.role.set events:\n%s", n, out)
	}
}

func TestE2EImportsOldConfig(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	packs := filepath.Join(t.TempDir(), "packs")
	if err := fakebackend.WritePack(packs, fakebackend.PackOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WriteLegacyConfig(home, packs); err != nil {
		t.Fatal(err)
	}
	if err := fakebackend.WritePolicy(home, fakebackend.AllowAll); err != nil {
		t.Fatal(err)
	}
	oldLog := []byte(`{"id":"old","decision":"allow"}` + "\n")
	if err := os.WriteFile(filepath.Join(home, state.ExecLog), oldLog, 0o600); err != nil {
		t.Fatal(err)
	}
	e := &e2e{t: t, home: home, cwd: t.TempDir()}
	t.Cleanup(e.stopCore)

	_, errOut := e.mustTG(0, "fake", "echo", "--repo", "a/b")
	if strings.Count(errOut, "tg: imported 1 connection(s) from config.yaml") != 1 {
		t.Errorf("first run: %s", errOut)
	}
	if _, errOut := e.mustTG(0, "fake", "echo", "--repo", "a/b"); strings.Contains(errOut, "imported") {
		t.Errorf("the notice came twice: %s", errOut)
	}
	if data, _ := os.ReadFile(filepath.Join(home, state.ExecLog)); string(data) != string(oldLog) {
		t.Errorf("executions.jsonl changed: %q", data)
	}
	if !strings.Contains(e.coreLog(), "executions.jsonl from an earlier version is left in place") {
		t.Errorf("core log: %s", e.coreLog())
	}
	out, _ := e.mustTG(0, "admin", "audit", "list", "--json")
	if !strings.Contains(out, `"connection.import"`) {
		t.Errorf("no import event: %s", out)
	}
	e.mustTG(0, "core", "stop")

	// The file still lists connections: the next start is refused.
	_, errOut = e.mustTG(wire.ExitUnavailable, "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, "connections") {
		t.Errorf("second start: %s", errOut)
	}
	if err := fakebackend.WriteConfig(home, packs); err != nil {
		t.Fatal(err)
	}
	e.mustTG(0, "fake", "echo", "--repo", "a/b")
}

func TestE2EPolicyCommands(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	why := []string{"--reason", "an end-to-end policy test"}
	cmd := func(args ...string) []string { return append(args, why...) }

	out, _ := e.mustTG(0, "admin", "policy", "show")
	if !strings.Contains(out, "version 1, current") || !strings.Contains(out, "echo") || !strings.Contains(out, "a/b") {
		t.Errorf("policy show: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "show", "--platform")
	if !strings.Contains(out, "every tenant") || !strings.Contains(out, "*") {
		t.Errorf("policy show --platform: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "list")
	if !strings.Contains(out, "platform") || !strings.Contains(out, "tenant ") {
		t.Errorf("policy list: %s", out)
	}

	// The simulator, with the command line's own flags after the options.
	out, _ = e.mustTG(0, "admin", "policy", "test", "fake", "echo", "--repo", "x/y")
	if !strings.Contains(out, "decision:        deny") || !strings.Contains(out, "source:          whitelist") {
		t.Errorf("policy test: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "--json", "--", "fake", "echo", "--repo", "a/b")
	var sim struct {
		Decision string `json:"decision"`
		WouldRun bool   `json:"would_run"`
		RuleID   string `json:"rule_id"`
	}
	if err := json.Unmarshal([]byte(out), &sim); err != nil || sim.Decision != "allow" || !sim.WouldRun || sim.RuleID == "" {
		t.Errorf("policy test --json: %s %v", out, err)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "--hint", "git_remote=x/y", "fake", "echo")
	if !strings.Contains(out, "decision:        deny") {
		t.Errorf("policy test with a hint: %s", out)
	}

	// A whitelist change applies to the next command; rollback undoes it.
	e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "x/y")
	out, _ = e.mustTG(0, cmd("admin", "whitelist", "add", "--pack", "fake", "--kind", "repository", "--pattern", "x/y")...)
	if !strings.Contains(out, "version 2") {
		t.Errorf("whitelist add: %s", out)
	}
	e.mustTG(0, "fake", "echo", "--repo", "x/y")
	out, _ = e.mustTG(0, "admin", "policy", "history", "--json")
	if n := len(jsonLines(t, out)); n != 2 {
		t.Errorf("history: %d versions", n)
	}
	out, _ = e.mustTG(0, "admin", "whitelist", "list")
	if !strings.Contains(out, "x/y") || !strings.Contains(out, "PATTERN  IN") {
		t.Errorf("whitelist list: %s", out)
	}
	// --parent is sent as the entry's parent_target (D56); the fake pack's
	// kinds are all primary, so the core refuses it.
	if _, errOut := e.mustTG(exitFailed, cmd("admin", "whitelist", "add", "--pack", "fake", "--kind", "repository", "--pattern", "x/z", "--parent", "x")...); !strings.Contains(errOut, "invalid_parent_target") {
		t.Errorf("whitelist add --parent: %s", errOut)
	}
	e.mustTG(0, cmd("admin", "policy", "rollback", "1")...)
	e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "x/y")
	_, errOut := e.mustTG(exitFailed, cmd("admin", "policy", "rollback", "1")...)
	if !strings.Contains(errOut, "already_current") {
		t.Errorf("second rollback: %s", errOut)
	}

	// An approval rule on a read is written but matches nothing, with a
	// warning (D153); a constraint that is not valid is refused
	// (validates constraints in full when they are written).
	_, errOut = e.mustTG(0, cmd("admin", "policy", "rule", "add", "--effect", "approval", "--pack", "fake", "--command", "echo")...)
	if !strings.Contains(errOut, "tg: warning (inert): ") || !strings.Contains(errOut, "names no write of pack fake") {
		t.Errorf("approval on a read: %s", errOut)
	}
	_, errOut = e.mustTG(exitFailed, cmd("admin", "policy", "rule", "add", "--effect", "allow", "--pack", "fake", "--command", "echo *", "--argument-constraints", `{"--repo":"a/*"}`)...)
	if !strings.Contains(errOut, "invalid_argument_constraints") {
		t.Errorf("constraints: %s", errOut)
	}

	// Command settings and review.
	e.mustTG(0, cmd("admin", "command", "disable", "fake", "show")...)
	_, errOut = e.mustTG(wire.ExitDenied, "fake", "show", "1", "--repo", "a/b")
	if !strings.Contains(errOut, "not enabled") {
		t.Errorf("disabled show: %s", errOut)
	}
	e.mustTG(0, cmd("admin", "command", "review", "fake", "push")...)
	_, errOut = e.mustTG(exitFailed, cmd("admin", "command", "enable", "fake", "push")...)
	if !strings.Contains(errOut, "operation_not_available") {
		t.Errorf("enable a write: %s", errOut)
	}

	// Profiles: created, chosen, stored, refused.
	e.mustTG(0, cmd("admin", "profile", "create", "--platform", "--name", "echo-only", "--description", "echo on a/b only")...)
	e.mustTG(0, cmd("admin", "policy", "rule", "add", "--platform", "--profile", "echo-only", "--effect", "allow", "--pack", "fake", "--command", "echo")...)
	e.mustTG(0, cmd("admin", "whitelist", "add", "--platform", "--profile", "echo-only", "--pack", "fake", "--kind", "repository", "--pattern", "a/b")...)
	out, _ = e.mustTG(0, "admin", "profile", "show", "echo-only")
	if !strings.Contains(out, "echo-only") || !strings.Contains(out, "a/b") {
		t.Errorf("profile show: %s", out)
	}
	out, _ = e.mustTG(0, "use", "--profile", "echo-only")
	if !strings.Contains(out, "profile: echo-only") {
		t.Errorf("tg use --profile: %s", out)
	}
	e.mustTG(wire.ExitDenied, "fake", "sleep", "--repo", "a/b")
	e.mustTG(0, "fake", "echo", "--repo", "a/b")
	e.extra = []string{wire.EnvProfile + "=no-such-profile"}
	_, errOut = e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, `no profile "no-such-profile"`) {
		t.Errorf("unknown profile: %s", errOut)
	}
	// The simulator uses the same TG_PROFILE and TG_ENV as a real command,
	// with its flags taking their place.
	e.extra = []string{wire.EnvProfile + "=no-such-profile", wire.EnvEnvironment + "=uat"}
	out, _ = e.mustTG(0, "admin", "policy", "test", "fake", "echo", "--repo", "a/b")
	if !strings.Contains(out, "decision:        deny") || !strings.Contains(out, "source:          gateway") {
		t.Errorf("policy test with TG_PROFILE: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "--profile", "echo-only", "fake", "echo", "--repo", "a/b")
	if !strings.Contains(out, "decision:        allow") {
		t.Errorf("policy test: --profile must win over TG_PROFILE, and TG_ENV is ignored by fake: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "policy", "test", "--profile", "echo-only", "--env", "uat", "fake", "echo", "--repo", "a/b")
	if !strings.Contains(out, "decision:        deny") || !strings.Contains(out, "fake has no environments") {
		t.Errorf("policy test with --env: %s", out)
	}
	e.extra = []string{wire.EnvProfile + "=echo-only"}
	out, _ = e.mustTG(0, "admin", "policy", "test", "fake", "sleep", "--repo", "a/b")
	if !strings.Contains(out, "profile echo-only policy does not allow") {
		t.Errorf("policy test with TG_PROFILE=echo-only: %s", out)
	}
	_, errOut = e.mustTG(wire.ExitDenied, "fake", "sleep", "--repo", "a/b")
	if !strings.Contains(errOut, "profile echo-only policy does not allow") {
		t.Errorf("the executor in the same shell: %s", errOut)
	}
	e.extra = nil
	out, _ = e.mustTG(0, "use", "--no-profile")
	if !strings.Contains(out, "profile: none") {
		t.Errorf("tg use --no-profile: %s", out)
	}
	e.mustTG(0, "fake", "sleep", "--repo", "a/b", "--ms", "0")

	// The environment option: glab-like packs have none.
	_, errOut = e.mustTG(wire.ExitGatewayError, "--env", "uat", "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, "fake has no environments") {
		t.Errorf("--env: %s", errOut)
	}
	e.mustTG(exitUsage, "--env")
	e.mustTG(exitUsage, "--environment", "uat", "fake", "echo")
	e.extra = []string{wire.EnvEnvironment + "=uat"}
	e.mustTG(0, "fake", "echo", "--repo", "a/b")
	e.extra = nil

	// A platform deny reaches every tenant.
	e.mustTG(0, cmd("admin", "policy", "rule", "add", "--platform", "--effect", "deny", "--pack", "fake", "--command", "echo")...)
	_, errOut = e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, "the platform policy denies fake echo") {
		t.Errorf("platform deny: %s", errOut)
	}
	out, _ = e.mustTG(0, "admin", "execution", "list", "--last", "1", "--json")
	if items := jsonLines(t, out); len(items) != 1 || items[0]["rule_id"] == nil || items[0]["policy_version_id"] == nil {
		t.Errorf("execution list: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "audit", "verify")
	if !strings.Contains(out, "audit chain intact") {
		t.Errorf("verify: %s", out)
	}
}

// TestE2ECommandReasonOptional: tg admin command enable, disable and review
// work without --reason (D54), and record no reason; a change that
// still needs one is refused without it.
func TestE2ECommandReasonOptional(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	e.mustTG(0, "admin", "command", "disable", "fake", "echo")
	e.mustTG(0, "admin", "command", "enable", "fake", "echo")
	e.mustTG(0, "admin", "command", "disable", "fake", "echo", "--reason", "ok")
	e.mustTG(0, "admin", "command", "review", "fake", "push") // a write: the import never reviews it
	out, _ := e.mustTG(0, "admin", "audit", "list", "--all", "--last", "4", "--json")
	items := jsonLines(t, out)
	if len(items) != 4 {
		t.Fatalf("%d events:\n%s", len(items), out)
	}
	reasons := map[string][]string{}
	for _, it := range items {
		a, _ := it["action"].(string)
		r, _ := it["reason"].(string)
		reasons[a] = append(reasons[a], r)
	}
	if strings.Join(reasons["command.review"], "|") != "" || strings.Join(reasons["command.enable"], "|") != "" ||
		len(reasons["command.disable"]) != 2 || !strings.Contains(strings.Join(reasons["command.disable"], "|"), "ok") {
		t.Errorf("reasons recorded: %v", reasons)
	}
	if _, errOut := e.mustTG(exitUsage, "admin", "connection", "disable", "fake"); !strings.Contains(errOut, "--reason") {
		t.Errorf("a change that needs a reason: %s", errOut)
	}
}

// TestConnectionOutputNamesTheEnvironment: tg admin connection add, show
// and list print the environment's name, not its id; --json keeps the
// id, as the API gives it.
// TestConnectionAddSaysWhichVersionItPicked: with
// no host copy of the backend, connection add with no --backend-version
// pins the tool store's installed version and says so; with
// --backend-version it pins that and adds nothing. The store version is laid
// out as an install would leave it (folder, executable and row), since a
// sync would need a download server the core here cannot be pointed at.
func TestConnectionAddSaysWhichVersionItPicked(t *testing.T) {
	t.Parallel()
	const archiveSum = "5d41402abc4b2a76b9719d911017c592aa5d41402abc4b2a76b9719d911017c5"
	lock := filepath.Join(t.TempDir(), "tools.lock.yaml")
	entry := fmt.Sprintf("schema: tg-lock/v0\ntools:\n  - pack: fake\n    version: 1.5.0\n    platform: %s\n    url: https://tools.example.test/fake-1.5.0.zip\n    sha256: %s\n    unpack: zip\n    executable: %s\n",
		toolstore.CurrentPlatform(), archiveSum, fakebackend.ExeName())
	if err := os.WriteFile(lock, []byte(entry), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, "", "tools:\n  lock_file: "+filepath.ToSlash(lock))
	dir := filepath.Join(e.home, state.ToolsDir, "fake", "1.5.0", toolstore.CurrentPlatform())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe, err := fakebackend.Install(fakeExe, dir, fakebackend.Name)
	if err != nil {
		t.Fatal(err)
	}
	exeSum, err := toolstore.HashFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	err = e.db().Write(context.Background(), func(tx storage.Tx) error {
		rows, err := tx.Platform().ListBackendVersions("fake")
		if err != nil {
			return err
		}
		for _, v := range rows {
			if v.Origin == storage.OriginStore && v.Version == "1.5.0" {
				v.Checksum, v.ExecutableChecksum = "sha256:"+archiveSum, "sha256:"+exeSum
				return tx.Platform().UpdateBackendVersion(v)
			}
		}
		return fmt.Errorf("no store row for fake 1.5.0 in %d rows", len(rows))
	})
	if err != nil {
		t.Fatal(err)
	}
	// The core started from here has no fakebk on PATH: no host copy.
	var path []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d != "" && !strings.EqualFold(filepath.Clean(d), filepath.Clean(binDir)) {
			path = append(path, d)
		}
	}
	e.extra = append(e.extra, "PATH="+strings.Join(path, string(os.PathListSeparator)))

	out, _ := e.mustTG(0, "admin", "connection", "add", "--pack", "fake", "--host", "dev.example.test", "--env", "dev", "--name", "fake-store", "--reason", "a store connection")
	if !strings.Contains(out, "picked: fake 1.5.0 from the tool store, the newest installed version its grammar accepts (no --backend-version given, and the core has no host copy of fake)\n") {
		t.Errorf("connection add with no version:\n%s\ncore log:\n%s", out, e.coreLog())
	}
	if log := e.coreLog(); !strings.Contains(log, "pack fake: served from the tool store: fake 1.5.0") {
		t.Errorf("core log:\n%s", log)
	}
	out, _ = e.mustTG(0, "admin", "connection", "add", "--pack", "fake", "--host", "test.example.test", "--env", "sit", "--name", "fake-explicit",
		"--backend-version", "1.5.0", "--reason", "an explicit version")
	if strings.Contains(out, "picked:") {
		t.Errorf("connection add with --backend-version:\n%s", out)
	}
}

func TestConnectionOutputNamesTheEnvironment(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{HasEnvironments: true}, "")
	out, _ := e.mustTG(0, "admin", "connection", "add", "--pack", "fake", "--host", "dev.example.test", "--env", "dev", "--name", "fake-dev", "--reason", "a dev connection")
	if !strings.Contains(out, "environment:           dev\n") {
		t.Errorf("connection add: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "connection", "show", "fake-dev")
	if !strings.Contains(out, "environment:           dev\n") {
		t.Errorf("connection show: %s", out)
	}
	out, _ = e.mustTG(0, "admin", "connection", "list")
	found := false
	for _, line := range strings.Split(out, "\n") {
		// ID NAME PACK ENV HOST ...
		if f := strings.Fields(line); len(f) > 3 && f[1] == "fake-dev" {
			found = f[3] == "dev"
		}
	}
	if !found {
		t.Errorf("connection list does not name the environment:\n%s", out)
	}
	out, _ = e.mustTG(0, "admin", "connection", "show", "fake-dev", "--json")
	var c struct {
		EnvironmentID string `json:"environment_id"`
	}
	if err := json.Unmarshal([]byte(out), &c); err != nil || c.EnvironmentID == "" || c.EnvironmentID == "dev" {
		t.Errorf("--json gives %q (%v)", c.EnvironmentID, err)
	}
}
