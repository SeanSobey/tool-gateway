package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/SeanSobey/tool-gateway/internal/admin"
	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// simulate answers the policy simulator (POST /tenants/{id}/policy-test and
// tg admin policy test). It calls decide, the function the executor calls,
// as the caller in the tenant, so the two cannot disagree. It runs no
// backend, takes no concurrency slot, counts nothing against a rate limit
// or a scope's budget, and writes nothing: no execution row, no session.
//
// With a scope it decides as that scope's token would: the
// scope's session's tenant and profile, the scope and its ancestors, and
// the budget as it stands. The caller must own the scope or administer the
// tenant.
func (c *Core) simulate(r *http.Request, tenantID string, in *admin.SimulateInput) (*admin.SimulateResult, error) {
	req := &wire.ExecRequest{Args: in.Args, Hints: in.Hints, Tenant: tenantID, Profile: in.Profile, Env: in.Environment, EnvVar: in.EnvironmentVar}
	pr := admin.PrincipalFrom(r.Context())
	if pr == nil {
		return nil, &admin.Refusal{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "the caller could not be identified"}
	}
	// As the person, in the tenant asked for: the simulator is not bound
	// to the caller's session.
	au := &authInfo{personID: pr.PersonID}
	if in.Scope != "" {
		var err error
		if au, err = c.simulatedScope(r, tenantID, pr, in.Scope); err != nil {
			return nil, err
		}
	}
	return c.simulateAs(r, req, au)
}

// simulateAs runs decide for a request as au, and builds the simulator's
// answer. The admin simulator decides as the person (optionally as one of
// the tenant's scopes); the caller's own simulator (POST /me/simulate,
// D58) decides as the token itself, a session bound to its tenant and
// profile, or a scope with its chain.
func (c *Core) simulateAs(r *http.Request, req *wire.ExecRequest, au *authInfo) (*admin.SimulateResult, error) {
	rec := &execlog.Record{Status: execlog.StatusNotRun}
	resp := &wire.ExecResponse{}
	pl, cl, err := c.decide(r.Context(), req, rec, resp, au)
	if errors.Is(err, errSessionMismatch) {
		return nil, &admin.Refusal{Status: http.StatusConflict, Code: wire.CodeSessionMismatch, Message: err.Error()}
	}
	if err != nil {
		return nil, err
	}
	res := &admin.SimulateResult{
		Decision: rec.Decision, DecisionSource: rec.DecisionSource, DecisionReason: rec.DecisionReason,
		ExitCode: resp.ExitCode, Messages: resp.Messages, WouldRun: pl != nil,
		PackID: nstr(rec.PackID), CommandPath: nstr(rec.CommandPath), TargetKind: nstr(rec.TargetKind), Target: nstr(rec.Target),
		ConnectionID: nstr(rec.ConnectionID), EnvironmentID: nstr(rec.EnvironmentID), PolicyVersionID: nstr(rec.PolicyVersionID),
		RuleID: nstr(rec.RuleID), WhitelistEntryID: nstr(rec.WhitelistEntryID), Error: nstr(rec.Error),
		SecondaryTargetKind: nstr(rec.SecondaryTargetKind), SecondaryTarget: nstr(rec.SecondaryTarget),
		SecondaryWhitelistEntryID: nstr(rec.SecondaryWhitelistEntryID),
	}
	if len(rec.EffectiveLimits) > 0 {
		res.EffectiveLimits = json.RawMessage(rec.EffectiveLimits)
	}
	if res.Messages == nil {
		res.Messages = []string{}
	}
	if cl != nil && cl.profile != nil {
		res.ProfileID = nstr(cl.profile.ID)
	}
	if cl != nil && len(cl.chain) > 0 {
		res.ScopeID = nstr(cl.chain[0].ID)
	}
	if cl != nil && cl.switched {
		// The switch row that decided (D142), as commandUsable read it.
		on, by := policy.CommandSwitch(cl.settings[rec.CommandPath], rec.EnvironmentID)
		res.CommandSetting = &admin.SimulatedSetting{Enabled: on, Row: by}
		if by == policy.SwitchEnvironment {
			res.CommandSetting.EnvironmentID = nstr(rec.EnvironmentID)
		}
	}
	if pl != nil {
		// decide leaves the exit code of a request that may run at 0;
		// the executor's comes from the backend.
		res.ExitCode = 0
	}
	if pl != nil && pl.approval != nil {
		// D153: policy grants the write only with a person's approval. The
		// simulator makes no request (decide writes nothing): it says the
		// executor would answer 125 unless an approved request with the
		// same binding exists, which tg approvals shows.
		res.Decision, res.DecisionSource, res.ExitCode, res.WouldRun = execlog.Approval, execlog.SourceApproval, wire.ExitApprovalPending, false
		res.DecisionReason = fmt.Sprintf("approval: needs a person's approval (rule %s); %s", pl.approval.ruleID, rec.DecisionReason)
		res.Messages = append(res.Messages, fmt.Sprintf("needs a person's approval (rule %s): when run, the gateway makes a pending request (exit 125) for a person to approve with tg approve, unless one with the same binding is approved already", pl.approval.ruleID))
	}
	layer := ""
	if cl != nil {
		layer = cl.ruleLayer
	}
	if rec.RuleID != "" && layer == "" {
		return nil, fmt.Errorf("the decision names rule %s without the layer that matched it", rec.RuleID)
	}
	tenantID := ""
	if cl != nil && cl.tenant != nil {
		tenantID = cl.tenant.ID
	}
	if err := c.explain(r, tenantID, res, rec.RuleID, layer, rec.WhitelistEntryID, rec.SecondaryWhitelistEntryID); err != nil {
		return nil, err
	}
	return res, nil
}

// explain embeds the rule and whitelist entry a simulated decision names,
// with the layer the evaluator matched the rule in, so a tenant member can
// read a platform rule that decided. Ids are
// unique across owners: the tenant's policy is searched first, then the
// platform's. Only the one rule and the entries are shown: the one that let
// the target through and, for a secondary target (D56), the one that let it
// through.
func (c *Core) explain(r *http.Request, tenantID string, res *admin.SimulateResult, ruleID, layer, entryID, secondaryID string) error {
	if ruleID == "" && entryID == "" && secondaryID == "" {
		return nil
	}
	return c.db.Read(r.Context(), func(tx storage.Tx) error {
		all, err := tx.Platform().PlatformEnvironments()
		if err != nil {
			return err
		}
		envs := admin.EnvironmentIndexOf(all)
		for _, ps := range []storage.PolicyStore{tx.Tenant(tenantID), tx.Platform().PlatformPolicy()} {
			if ruleID != "" && res.Rule == nil {
				rl, err := ps.GetRule(ruleID)
				if err != nil && !errors.Is(err, storage.ErrNotFound) {
					return err
				}
				if rl != nil {
					// The rule's whole list (D143): null for none.
					res.RuleEnvironments = admin.EnvironmentRefs(rl.EnvironmentIDs, envs)
				}
				if res.Rule, err = admin.DecidingRuleOf(rl, layer, envs); err != nil {
					return err
				}
			}
			if entryID != "" && res.WhitelistEntry == nil {
				w, err := ps.GetWhitelistEntry(entryID)
				if err != nil && !errors.Is(err, storage.ErrNotFound) {
					return err
				}
				if res.WhitelistEntry, err = admin.WhitelistEntryOf(w, envs); err != nil {
					return err
				}
			}
			if secondaryID != "" && res.SecondaryWhitelistEntry == nil {
				w, err := ps.GetWhitelistEntry(secondaryID)
				if err != nil && !errors.Is(err, storage.ErrNotFound) {
					return err
				}
				if res.SecondaryWhitelistEntry, err = admin.WhitelistEntryOf(w, envs); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// simulatedScope reads a scope for the simulator, with its session and
// ancestors, as the scope's token would present them.
func (c *Core) simulatedScope(r *http.Request, tenantID string, pr *admin.Principal, scopeID string) (*authInfo, error) {
	notFound := &admin.Refusal{Status: http.StatusNotFound, Code: "scope_not_found", Message: "no scope with that id that you may see in this tenant"}
	var au *authInfo
	err := c.db.Read(r.Context(), func(tx storage.Tx) error {
		ts := tx.Tenant(tenantID)
		sc, err := ts.GetScope(scopeID)
		if errors.Is(err, storage.ErrNotFound) {
			return notFound
		}
		if err != nil {
			return err
		}
		if sc.PersonID != pr.PersonID {
			person, err := tx.Platform().GetPerson(pr.PersonID)
			if err != nil {
				return err
			}
			m, err := ts.Membership(pr.PersonID)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return err
			}
			if !person.IsPlatformAdmin && (m == nil || m.Role != storage.RoleAdmin) {
				return notFound
			}
		}
		sp, err := c.scopePrincipal(ts, sc, c.now())
		if err != nil {
			return err
		}
		au = authOf(sp)
		return nil
	})
	return au, err
}

func nstr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
