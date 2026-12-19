package policy

import (
	"encoding/json"
	"strings"
	"testing"
)

// The approval effect (D153): an approval rule is a
// grant with a condition. It matches like an allow on a write (exactly, and
// D144's production rule), never a read; within a layer deny beats approval
// and approval beats allow; every layer must grant, and an approval at any
// layer makes the decision an approval, so a tenant's allow never removes a
// platform's approval.

func approvalRule(id, subject, subjectID, pattern string, envs []string) Rule {
	return ruleFor(id, "approval", subject, subjectID, pattern, envs)
}

// TestMatchRuleApproval: an approval rule matches a write it names exactly
// and nothing else: never a read, never a wildcard, never another command.
func TestMatchRuleApproval(t *testing.T) {
	for _, c := range []struct {
		pattern, path, op string
		want              bool
	}{
		{"mr create", "mr create", OperationWrite, true},
		{"*", "mr create", OperationWrite, false},
		{"mr *", "mr create", OperationWrite, false},
		{"mr", "mr create", OperationWrite, false},
		{"mr create extra", "mr create", OperationWrite, false},
		{"mr list", "mr list", OperationRead, false},
		{"mr list", "mr list", "", false},
		{"*", "mr list", OperationRead, false},
		{"mr create", "", OperationWrite, false},
	} {
		if got := MatchRule("approval", c.pattern, c.path, c.op); got != c.want {
			t.Errorf("approval %q on %s %q: %t, want %t", c.pattern, c.op, c.path, got, c.want)
		}
	}
}

// TestApprovalDecisions: deny beats approval beats allow within a layer; a
// platform approval survives a tenant allow; a tenant approval under a
// platform allow is an approval; an approval with "*" matches no write; an
// approval on a read never matches; AllowsCommand counts an approval as a
// grant and NeedsApproval says it is one.
func TestApprovalDecisions(t *testing.T) {
	exactAllow := func(id string) Rule { return ruleFor(id, "allow", "tenant", "", "mr create", nil) }
	starAllow := func(id string) Rule { return ruleFor(id, "allow", "tenant", "", "*", nil) }
	exactApproval := func(id string) Rule { return approvalRule(id, "tenant", "", "mr create", nil) }
	for _, c := range []struct {
		name             string
		platform, tenant []Rule
		op               string
		allow, approval  bool
		rule, reason     string
	}{
		{"platform approval, tenant allow", []Rule{exactApproval("R-PA")}, []Rule{exactAllow("R-T")}, OperationWrite, true, true, "R-PA", ""},
		{"platform allow, tenant approval", []Rule{exactAllow("R-P")}, []Rule{exactApproval("R-TA")}, OperationWrite, true, true, "R-TA", ""},
		{"approval at both", []Rule{exactApproval("R-PA")}, []Rule{exactApproval("R-TA")}, OperationWrite, true, true, "R-PA", ""},
		{"allow at both", []Rule{exactAllow("R-P")}, []Rule{exactAllow("R-T")}, OperationWrite, true, false, "", ""},
		{"approval beats allow in a layer", []Rule{exactAllow("R-P"), exactApproval("R-PA")}, []Rule{exactAllow("R-T")}, OperationWrite, true, true, "R-PA", ""},
		{"deny beats approval at the tenant", []Rule{exactApproval("R-PA")}, []Rule{exactAllow("R-T"), ruleFor("R-TD", "deny", "tenant", "", "mr *", nil)}, OperationWrite, false, false, "", "tenant policy denies glab mr create (rule R-TD)"},
		{"deny beats approval in one layer", []Rule{exactApproval("R-PA"), ruleFor("R-PD", "deny", "tenant", "", "*", nil)}, []Rule{exactAllow("R-T")}, OperationWrite, false, false, "", "platform policy denies glab mr create (rule R-PD)"},
		{"approval with a star matches no write", []Rule{approvalRule("R-PA", "tenant", "", "*", nil), starAllow("R-P")}, []Rule{exactAllow("R-T")}, OperationWrite, false, false, "", "platform policy does not allow"},
		{"approval with mr star matches no write", []Rule{approvalRule("R-PA", "tenant", "", "mr *", nil)}, []Rule{exactAllow("R-T")}, OperationWrite, false, false, "", "platform policy does not allow"},
		{"approval alone at the tenant only", []Rule{starAllow("R-P")}, []Rule{exactApproval("R-TA")}, OperationWrite, false, false, "", "platform policy does not allow"},
		{"approval on a read never matches", []Rule{approvalRule("R-PA", "tenant", "", "mr list", nil)}, []Rule{starAllow("R-T")}, OperationRead, false, false, "", "platform policy does not allow"},
		{"a read beside an approval rule", []Rule{approvalRule("R-PA", "tenant", "", "mr list", nil), starAllow("R-P")}, []Rule{starAllow("R-T")}, OperationRead, true, false, "", ""},
		{"approval for another tenant", []Rule{approvalRule("R-PA", "tenant", tenantB, "mr create", nil)}, []Rule{exactAllow("R-T")}, OperationWrite, false, false, "", "platform policy does not allow"},
		{"approval for the person", []Rule{exactAllow("R-P")}, []Rule{approvalRule("R-TA", "person", personP, "mr create", nil)}, OperationWrite, true, true, "R-TA", ""},
	} {
		l := writeLayers(c.platform, c.tenant)
		r := opReq(c.op, "group/proj", false)
		d := ev.Decide(l, r)
		if d.Allow != c.allow || d.Approval != c.approval || d.ApprovalRuleID != c.rule {
			t.Errorf("%s: allow %t approval %t rule %q: %+v", c.name, d.Allow, d.Approval, d.ApprovalRuleID, d)
		}
		if !c.allow && (d.Source != SourcePolicy || !strings.Contains(d.Reason, c.reason)) {
			t.Errorf("%s: %s %q", c.name, d.Source, d.Reason)
		}
		if c.approval && !strings.Contains(d.Reason, "needs a person's approval") {
			t.Errorf("%s: reason %q", c.name, d.Reason)
		}
		if got := ev.AllowsCommand(l, r); got != c.allow {
			t.Errorf("%s: AllowsCommand %t", c.name, got)
		}
		if got := ev.NeedsApproval(l, r); got != (c.allow && c.approval) {
			t.Errorf("%s: NeedsApproval %t", c.name, got)
		}
	}
}

// TestApprovalWithAProfile: a profile's approval rule makes the run need
// approval under platform and tenant allows; the decision names the
// profile's rule as the approval and the profile layer.
func TestApprovalWithAProfile(t *testing.T) {
	l := writeLayers([]Rule{ruleFor("R-P", "allow", "tenant", "", "mr create", nil)},
		[]Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", nil), approvalRule("R-B", "profile", profBug, "mr create", nil)})
	d := ev.Decide(l, opReq(OperationWrite, "group/proj", true))
	if !d.Allow || !d.Approval || d.ApprovalRuleID != "R-B" || d.ApprovalRuleLayer != LayerProfile {
		t.Errorf("%+v", d)
	}
}

// TestApprovalProduction (D144): an approval rule with no environment list
// does not match a write in a production environment, as an allow does
// not; one whose list names it does.
func TestApprovalProduction(t *testing.T) {
	tenant := []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", []string{envProd})}
	for _, c := range []struct {
		name     string
		platform []Rule
		allow    bool
	}{
		{"unlisted approval", []Rule{approvalRule("R-PA", "tenant", "", "mr create", nil)}, false},
		{"listed approval", []Rule{approvalRule("R-PA", "tenant", "", "mr create", []string{envProd})}, true},
		{"listed approval with no ids", []Rule{approvalRule("R-PA", "tenant", "", "mr create", []string{})}, false},
	} {
		l := writeLayers(c.platform, tenant)
		r := opReq(OperationWrite, "group/proj", false)
		r.EnvironmentID, r.EnvironmentProduction = envProd, true
		d := ev.Decide(l, r)
		if d.Allow != c.allow || (c.allow && !d.Approval) {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
	// Outside production the unlisted approval matches.
	l := writeLayers([]Rule{approvalRule("R-PA", "tenant", "", "mr create", nil)}, []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", nil)})
	r := opReq(OperationWrite, "group/proj", false)
	r.EnvironmentID = envUAT
	if d := ev.Decide(l, r); !d.Allow || !d.Approval {
		t.Errorf("uat: %+v", d)
	}
}

// TestApprovalNeverDropsInProduction (D153, D144; review): D144 limits what
// a rule with no environment list grants, never what an approval rule
// demands. A platform approval rule with no list beside a platform allow
// that names production still makes the write in production need approval,
// naming the approval rule; in uat the approval rule grants and demands as
// before; alone in production (nothing else grants) it is no grant.
func TestApprovalNeverDropsInProduction(t *testing.T) {
	platform := []Rule{approvalRule("R-PA", "tenant", "", "mr create", nil), ruleFor("R-PP", "allow", "tenant", "", "mr create", []string{envProd})}
	tenant := []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", []string{envProd}), ruleFor("R-TU", "allow", "tenant", "", "mr create", []string{envUAT})}
	for _, c := range []struct {
		name       string
		env        string
		production bool
	}{{"production", envProd, true}, {"uat", envUAT, false}} {
		r := opReq(OperationWrite, "group/proj", false)
		r.EnvironmentID, r.EnvironmentProduction = c.env, c.production
		d := ev.Decide(writeLayers(platform, tenant), r)
		if !d.Allow || !d.Approval || d.ApprovalRuleID != "R-PA" || !ev.NeedsApproval(writeLayers(platform, tenant), r) {
			t.Errorf("%s: %+v", c.name, d)
		}
		found := false
		for _, rl := range d.Limits {
			found = found || rl.RuleID == "R-PA"
		}
		if !found {
			t.Errorf("%s: the approval rule's limits do not apply: %+v", c.name, d.Limits)
		}
	}
	// Alone in production, the unlisted approval rule grants nothing.
	r := opReq(OperationWrite, "group/proj", false)
	r.EnvironmentID, r.EnvironmentProduction = envProd, true
	if d := ev.Decide(writeLayers(platform[:1], tenant), r); d.Allow || d.Approval {
		t.Errorf("an unlisted approval alone in production: %+v", d)
	}
}

// TestApprovalLimitsApply: an approval rule's constraints and limits apply
// as an allow's do: the decision carries them beside the allow's.
func TestApprovalLimitsApply(t *testing.T) {
	ap := approvalRule("R-PA", "tenant", "", "mr create", nil)
	var err error
	if ap.Limits, err = ParseLimits(json.RawMessage(`{"timeout_seconds": 5}`)); err != nil {
		t.Fatal(err)
	}
	l := writeLayers([]Rule{ap}, []Rule{ruleFor("R-T", "allow", "tenant", "", "mr create", nil)})
	d := ev.Decide(l, opReq(OperationWrite, "group/proj", false))
	if !d.Allow || !d.Approval {
		t.Fatalf("%+v", d)
	}
	found := false
	for _, rl := range d.Limits {
		if rl.RuleID == "R-PA" && rl.L != nil && rl.L.TimeoutSeconds != nil && *rl.L.TimeoutSeconds == 5 {
			found = true
		}
	}
	if !found || len(d.Limits) != 2 || len(d.Constraints) != 2 {
		t.Errorf("limits %+v constraints %+v", d.Limits, d.Constraints)
	}
}

// TestCeilingAllowsApproval: a platform approval rule naming a write counts
// as allowing it for the ceiling warning, as the evaluator grants with it;
// one with "*" does not, nor one for a read.
func TestCeilingAllowsApproval(t *testing.T) {
	ops := map[string]string{"mr create": OperationWrite, "mr list": OperationRead}
	for _, c := range []struct {
		name    string
		rule    Rule
		command string
		want    bool
	}{
		{"exact approval on the write", approvalRule("R-PA", "tenant", "", "mr create", nil), "mr create", true},
		{"star approval on the write", approvalRule("R-PA", "tenant", "", "*", nil), "mr create", false},
		{"approval on the read", approvalRule("R-PA", "tenant", "", "mr list", nil), "mr list", false},
	} {
		platform := set("", "V-PLAT", []Rule{c.rule}, nil)
		if got := CeilingAllows(platform, tenantA, "glab", []string{c.command}, ops, nil); got != c.want {
			t.Errorf("%s: %t", c.name, got)
		}
	}
}
