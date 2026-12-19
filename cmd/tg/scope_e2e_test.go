package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/fakebackend"
	"github.com/SeanSobey/tool-gateway/internal/state"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// countExecutions counts the execution rows of every tenant.
func countExecutions(t *testing.T, db storage.Store) int {
	t.Helper()
	n := 0
	err := db.Read(context.Background(), func(tx storage.Tx) error {
		tenants, err := tx.Platform().ListTenants(storage.Page{})
		if err != nil {
			return err
		}
		for _, tn := range tenants {
			recs, err := tx.Tenant(tn.ID).ListExecutions(storage.ExecutionFilter{Limit: 1000})
			if err != nil {
				return err
			}
			n += len(recs)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

var scopeTokenRe = regexp.MustCompile(`token \(shown once\): (tg_scope_[0-9a-f]{64})`)
var scopeIDRe = regexp.MustCompile(`scope:\s+(\S+) \(`)

// TestE2EScopeForSubagent hands a subagent a scope through real tg
// processes: the parent creates it, the subagent's shell has only TG_SCOPE,
// runs what the scope allows and nothing else, and once the scope is
// revoked the client stops, never falling back to the parent's session or
// the core's own token.
func TestE2EScopeForSubagent(t *testing.T) {
	t.Parallel()
	e := newE2E(t, fakebackend.PackOptions{}, fakebackend.AllowAll)
	out, _ := e.mustTG(0, "scope", "create", "--allow", "fake echo", "--target", "fake repository a/b", "--max-calls", "5", "--ttl", "30m")
	m := scopeTokenRe.FindStringSubmatch(out)
	idm := scopeIDRe.FindStringSubmatch(out)
	if m == nil || idm == nil || !strings.Contains(out, wire.EnvScope) {
		t.Fatalf("scope create printed:\n%s", out)
	}
	tok, id := m[1], idm[1]
	if !strings.Contains(out, "'"+tok+"'") {
		t.Errorf("no line sets %s:\n%s", wire.EnvScope, out)
	}
	parentEnv := e.extra
	e.extra = append(append([]string{}, parentEnv...), wire.EnvScope+"="+tok)

	// The subagent runs the scope's command, and nothing else.
	if code, _, errOut := e.tg("fake", "echo", "--repo", "a/b"); code != 0 {
		t.Fatalf("the scope's command: exit %d: %s", code, errOut)
	}
	db := e.db()
	if rec := lastExecution(t, db); rec.ScopeID != id || rec.SessionID == "" {
		t.Errorf("the record does not name the scope and its session: %+v", rec)
	}
	_, errOut := e.mustTG(wire.ExitDenied, "fake", "show", "1", "--repo", "a/b")
	if !strings.Contains(errOut, "does not allow fake show") {
		t.Errorf("show under the scope: %s", errOut)
	}
	e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "g/x")
	_, errOut = e.mustTG(wire.ExitDenied, "admin", "tenant", "list")
	if !strings.Contains(errOut, "scope_forbidden") {
		t.Errorf("an admin read under the scope: %s", errOut)
	}
	e.mustTG(wire.ExitDenied, "admin", "connection", "add", "--pack", "fake", "--host", "x.example.test", "--name", "evil", "--reason", "a subagent tries this")
	if out, _ := e.mustTG(0, "admin", "whoami"); !strings.Contains(out, "person:") {
		t.Errorf("whoami under the scope: %s", out)
	}
	// A narrower child is fine; a wider one is refused.
	e.mustTG(exitFailed, "scope", "create", "--allow", "fake show")
	e.mustTG(exitFailed, "scope", "create", "--allow", "fake echo", "--max-calls", "50")
	// A fourth word is the parent target of a secondary pattern (D56); the
	// fake pack has no secondary kinds, so the core refuses it.
	if _, errOut := e.mustTG(exitFailed, "scope", "create", "--allow", "fake echo", "--target", "fake repository a/b a/b", "--max-calls", "1"); !strings.Contains(errOut, "invalid_parent_target") {
		t.Errorf("a target with a parent: %s", errOut)
	}
	e.mustTG(0, "scope", "create", "--allow", "fake echo", "--max-calls", "1")

	// The parent revokes it.
	e.extra = parentEnv
	if out, _ := e.mustTG(0, "scope", "revoke", id); !strings.Contains(out, "revoked 2 scope(s)") {
		t.Errorf("revoke: %s", out)
	}
	if out, _ := e.mustTG(0, "scope", "list"); !strings.Contains(out, "revoked") {
		t.Errorf("scope list: %s", out)
	}

	// With the revoked token the client stops: the attempt is denied and
	// logged under the scope, never retried as the parent.
	e.extra = append(append([]string{}, parentEnv...), wire.EnvScope+"="+tok)
	_, errOut = e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, "revoked") {
		t.Errorf("a revoked scope: %s", errOut)
	}
	if rec := lastExecution(t, db); rec.ScopeID != id || rec.Decision != execlog.Deny || rec.DecisionSource != execlog.SourceScope {
		t.Errorf("the revoked attempt: %+v", rec)
	}
	_, errOut = e.mustTG(wire.ExitDenied, "admin", "whoami")
	if !strings.Contains(errOut, "TG_SCOPE was refused") {
		t.Errorf("whoami with a revoked scope: %s", errOut)
	}
	// A token the core does not know: refused, and nothing at all is run
	// or recorded, so no other token was tried.
	before := countExecutions(t, db)
	e.extra = append(append([]string{}, parentEnv...), wire.EnvScope+"=tg_scope_"+strings.Repeat("0", 64))
	_, errOut = e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "a/b")
	if !strings.Contains(errOut, "TG_SCOPE was refused") {
		t.Errorf("an unknown scope token: %s", errOut)
	}
	if n := countExecutions(t, db); n != before {
		t.Errorf("an unknown scope token left %d execution rows", n-before)
	}
	// The parent, with no TG_SCOPE, still runs.
	e.extra = parentEnv
	e.mustTG(0, "fake", "show", "1", "--repo", "a/b")

	// An argument constraint and a limit written with tg admin apply to the
	// next command.
	e.mustTG(0, "admin", "policy", "rule", "add", "--effect", "allow", "--pack", "fake", "--command", "echo",
		"--argument-constraints", `{"flags":{"--code":{"max":5}}}`, "--limits", `{"timeout_seconds":10}`, "--reason", "e2e constraint")
	_, errOut = e.mustTG(wire.ExitDenied, "fake", "echo", "--repo", "a/b", "--code", "6")
	if !strings.Contains(errOut, "--code is above the maximum 5") {
		t.Errorf("a constrained flag: %s", errOut)
	}
	e.mustTG(5, "fake", "echo", "--repo", "a/b", "--code", "5")
	if rec := lastExecution(t, db); !strings.Contains(string(rec.EffectiveLimits), `"timeout_seconds":10`) {
		t.Errorf("effective limits %s", rec.EffectiveLimits)
	}

	// No session or scope token is in the database or the core log.
	raw, _ := os.ReadFile(filepath.Join(e.home, state.DBFile))
	wal, _ := os.ReadFile(filepath.Join(e.home, state.DBFile+"-wal"))
	cache, _ := os.ReadFile(filepath.Join(e.home, state.SessionsFile))
	sessTok := regexp.MustCompile(`tg_sess_[0-9a-f]{64}`).FindString(string(cache))
	if sessTok == "" {
		t.Fatalf("no session token cached in %s", state.SessionsFile)
	}
	all := string(raw) + string(wal) + e.coreLog()
	if strings.Contains(all, tok) || strings.Contains(all, sessTok) || strings.Contains(all, tok[len(tok)-64:]) {
		t.Error("a token is in the database or the core log")
	}
}
