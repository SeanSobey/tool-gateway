package policy

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/grammar"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

func TestTargetPatternCovers(t *testing.T) {
	cases := []struct {
		outer, inner string
		want         bool
	}{
		{"group/project", "group/project", true},
		{"group/project", "group/other", false},
		{"group/project", "group/*", false},
		{"group/*", "group/project", true},
		{"group/*", "group/sub/project", true},
		{"group/*", "group/*", true},
		{"group/*", "group/sub/*", true},
		{"group/sub/*", "group/*", false},
		{"group/*", "group", false},
		{"group/*", "group-evil/*", false},
		{"group/*", "groupx/a", false},
		{"group/*", "Group/a", false},
		{"group/*", "group/../other", false},
		{"group/*", "*", false},
		{"bad//pattern", "bad//pattern", false},
	}
	for _, kind := range []string{"repository", SuffixKind} {
		for _, c := range cases {
			if got := TargetPatternCovers(kind, c.outer, c.inner); got != c.want {
				t.Errorf("TargetPatternCovers(%s, %q, %q) = %t, want %t", kind, c.outer, c.inner, got, c.want)
			}
		}
	}
}

func TestCheckScopesChain(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	parent := &storage.Scope{ID: "p", Commands: []storage.ScopeCommand{{PackID: "glab", Pattern: "mr *"}},
		Targets: []storage.ScopeTarget{{PackID: "glab", TargetKind: "repository", Pattern: "group/*"}}, MaxCalls: 10, ExpiresAt: now.Add(time.Hour)}
	child := &storage.Scope{ID: "c", ParentScopeID: "p", Commands: []storage.ScopeCommand{{PackID: "glab", Pattern: "mr list"}, {PackID: "glab", Pattern: "ci status"}},
		MaxCalls: 2, ExpiresAt: now.Add(30 * time.Minute)}
	req := func(cmd, kind, value string) *Request {
		return &Request{Pack: "glab", Command: cmd, HasTarget: true, Target: &grammar.Target{Kind: kind, Value: value}}
	}
	chain := []*storage.Scope{child, parent}
	for _, c := range []struct {
		r     *Request
		allow bool
	}{
		{req("mr list", "repository", "group/project"), true},
		{req("ci status", "repository", "group/project"), false}, // the parent does not allow it
		{req("mr view", "repository", "group/project"), false},   // the child does not allow it
		{req("mr list", "repository", "other/project"), false},   // the parent's targets
		{req("mr list", "group", "group"), false},                // a kind the parent lists none for
	} {
		if d := CheckScopes(chain, c.r, false, now); d.Allow != c.allow || d.Limited {
			t.Errorf("%s %s: %+v", c.r.Command, c.r.Target.Value, d)
		}
	}
	child.CallsUsed = 2
	if d := CheckScopes(chain, req("mr list", "repository", "group/x"), false, now); d.Allow || !d.Limited {
		t.Errorf("a spent child: %+v", d)
	}
	child.CallsUsed = 0
	// Expiry, and revocation of an ancestor, end the chain.
	if d := CheckScopes(chain, req("mr list", "repository", "group/x"), false, now.Add(30*time.Minute)); d.Allow || !strings.Contains(d.Reason, "expired") {
		t.Errorf("expired: %+v", d)
	}
	at := now
	parent.RevokedAt = &at
	if d := CheckScopes(chain, req("mr list", "repository", "group/x"), false, now); d.Allow || !strings.Contains(d.Reason, "revoked") {
		t.Errorf("revoked parent: %+v", d)
	}
}

// TestConstraintsFailClosed checks that a constraint that cannot be
// evaluated denies: stored text that does not decode, and a flag the
// matched command does not have (as a later grammar might drop it).
func TestConstraintsFailClosed(t *testing.T) {
	cmd := &pack.Command{Path: "mr list", AllFlags: []*pack.Flag{{Long: "--per-page", Spec: pack.Spec{Type: pack.TypeInt}}}}
	req := &grammar.Request{Command: "mr list", Values: map[string][]string{"--per-page": {"5"}}}
	if _, err := ParseConstraints(json.RawMessage(`{"flags":{"--per-page":{"max":"x"}}}`)); err == nil {
		t.Error("bad stored constraints decoded")
	}
	if _, err := ParseLimits(json.RawMessage(`{"concurrency":0}`)); err == nil {
		t.Error("a zero limit decoded")
	}
	broken := RuleConstraints{RuleID: "r1", Err: json.Unmarshal([]byte("{"), &struct{}{})}
	if d := ApplyConstraints(cmd, req, []RuleConstraints{broken}); d == nil || d.RuleID != "r1" {
		t.Errorf("unreadable constraints: %+v", d)
	}
	gone := RuleConstraints{RuleID: "r2", C: &Constraints{Flags: map[string]*Constraint{"--state": {Forbidden: true}}}}
	if d := ApplyConstraints(cmd, req, []RuleConstraints{gone}); d == nil || !strings.Contains(d.Reason, "cannot be evaluated") {
		t.Errorf("a flag the command lacks: %+v", d)
	}
	max := 9
	ok := RuleConstraints{RuleID: "r3", C: &Constraints{Flags: map[string]*Constraint{"--per-page": {Max: &max}}}}
	if d := ApplyConstraints(cmd, req, []RuleConstraints{ok}); d != nil {
		t.Errorf("within the constraint: %+v", d)
	}
	if _, err := EffectiveLimits(pack.Limits{TimeoutSeconds: 60, MaxOutputBytes: 1000, Concurrency: 4}, []RuleLimits{{RuleID: "r4", Err: broken.Err}}); err == nil {
		t.Error("unreadable limits gave effective limits")
	}
}

func TestEffectiveLimitsStrictest(t *testing.T) {
	ten, five, two, one := 10, 5, 2, 1
	e, err := EffectiveLimits(pack.Limits{TimeoutSeconds: 60, MaxOutputBytes: 1000, Concurrency: 4}, []RuleLimits{
		{RuleID: "a", L: &Limits{TimeoutSeconds: &ten, Concurrency: &two}},
		{RuleID: "b", L: &Limits{TimeoutSeconds: &five, MaxOutputBytes: &ten, Concurrency: &one, Rate: &Rate{Calls: 3, WindowSeconds: 60}}},
		{RuleID: "c", L: &Limits{}},
	})
	if err != nil || e.TimeoutSeconds != 5 || e.MaxOutputBytes != 10 || len(e.Concurrency) != 2 || len(e.Rates) != 1 || !e.Tighter {
		t.Errorf("%+v %v", e, err)
	}
	loose := 100
	e, _ = EffectiveLimits(pack.Limits{TimeoutSeconds: 60, MaxOutputBytes: 1000, Concurrency: 4}, []RuleLimits{{RuleID: "d", L: &Limits{TimeoutSeconds: &loose}}})
	if e.TimeoutSeconds != 60 || e.Tighter {
		t.Errorf("a looser rule loosened the pack's limit: %+v", e)
	}
}
