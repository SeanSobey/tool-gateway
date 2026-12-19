package admin

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/config"
	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/redact"
	"github.com/SeanSobey/tool-gateway/internal/storage"
	"github.com/SeanSobey/tool-gateway/internal/wire"
)

// table is the route table. Every route names its rule here; a route added
// without one gets RuleNone and is refused for everyone.
func (a *API) table() []route {
	return []route{
		// In the draft contract.
		{"GET", "/tenants", RuleAuthenticated, a.listTenants, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/people", RuleTenantMember, a.listPeople, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/commands", RuleTenantMember, a.listCommands, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/executions", RuleTenantMember, a.listExecutions, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/executions/{execution_id}", RuleTenantMember, a.getExecution, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/integrations", RuleTenantMember, a.listIntegrations, ScopeRefused},

		// Added; not in the draft contract yet.
		{"GET", "/me", RuleAuthenticated, a.getMe, ScopeAllowed},
		{"PUT", "/me/default-tenant", RuleAuthenticated, a.setDefaultTenant, ScopeRefused},
		{"POST", "/tenants", RulePlatformAdmin, a.createTenant, ScopeRefused},
		{"GET", "/tenants/{tenant_id}", RuleTenantMember, a.getTenant, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/people", RuleTenantAdmin, a.addMember, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/people/{person_id}/remove", RuleTenantAdmin, a.removeMember, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/connections", RuleTenantMember, a.listConnections, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/connections", RuleTenantAdmin, a.createConnection, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/connections/{connection_id}", RuleTenantMember, a.getConnection, ScopeRefused},
		{"PATCH", "/tenants/{tenant_id}/connections/{connection_id}", RuleTenantAdmin, a.updateConnection, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/connections/{connection_id}/disable", RuleTenantAdmin, a.disableConnection, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/audit-events", RuleTenantMember, a.listTenantAudit, ScopeRefused},
		{"GET", "/audit-events", RulePlatformAdmin, a.listAllAudit, ScopeRefused},
		{"GET", "/audit-events/verify", RulePlatformAdmin, a.verifyAudit, ScopeRefused},

		// command settings and review (in the draft contract).
		{"PUT", "/tenants/{tenant_id}/command-settings/{pack_id}/{command_path}", RuleTenantAdmin, a.setCommandEnabled, ScopeRefused},
		{"POST", "/commands/{command_id}/review", RulePlatformAdmin, a.markCommandReviewed, ScopeRefused},

		// policies, whitelists, profiles and the simulator.
		{"GET", "/policies", RulePlatformAdmin, a.listPolicies, ScopeRefused},
		{"GET", "/platform/policy", RulePlatformAdmin, a.getPolicy, ScopeRefused},
		{"GET", "/platform/policy/versions", RulePlatformAdmin, a.listPolicyVersions, ScopeRefused},
		{"GET", "/platform/policy/versions/{number}", RulePlatformAdmin, a.getPolicyVersion, ScopeRefused},
		{"POST", "/platform/policy/rules", RulePlatformAdmin, a.addRule, ScopeRefused},
		{"POST", "/platform/policy/rules/{rule_id}/remove", RulePlatformAdmin, a.removeRule, ScopeRefused},
		{"POST", "/platform/policy/whitelist", RulePlatformAdmin, a.addWhitelistEntry, ScopeRefused},
		{"POST", "/platform/policy/whitelist/{entry_id}/remove", RulePlatformAdmin, a.removeWhitelistEntry, ScopeRefused},
		{"POST", "/platform/policy/rollback", RulePlatformAdmin, a.rollback, ScopeRefused},
		{"GET", "/platform/profiles", RulePlatformAdmin, a.listProfiles, ScopeRefused},
		{"POST", "/platform/profiles", RulePlatformAdmin, a.createProfile, ScopeRefused},
		{"GET", "/platform/profiles/{profile_id}", RulePlatformAdmin, a.getProfile, ScopeRefused},
		{"POST", "/platform/profiles/{profile_id}/disable", RulePlatformAdmin, a.disableProfile, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/policy", RuleTenantMember, a.getPolicy, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/policy/versions", RuleTenantMember, a.listPolicyVersions, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/policy/versions/{number}", RuleTenantMember, a.getPolicyVersion, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy/rules", RuleTenantAdmin, a.addRule, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy/rules/{rule_id}/remove", RuleTenantAdmin, a.removeRule, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy/whitelist", RuleTenantAdmin, a.addWhitelistEntry, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy/whitelist/{entry_id}/remove", RuleTenantAdmin, a.removeWhitelistEntry, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy/rollback", RuleTenantAdmin, a.rollback, ScopeRefused},
		// Team policy bundles (D77, D79), tenant administrators only.
		{"GET", "/tenants/{tenant_id}/policy/export", RuleTenantAdmin, a.exportBundle, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy/import-plan", RuleTenantAdmin, a.planBundleImport, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy/import", RuleTenantAdmin, a.importBundle, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/profiles", RuleTenantMember, a.listProfiles, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/profiles", RuleTenantAdmin, a.createProfile, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/profiles/{profile_id}", RuleTenantMember, a.getProfile, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/profiles/{profile_id}/disable", RuleTenantAdmin, a.disableProfile, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/policy-test", RuleTenantMember, a.policyTest, ScopeRefused},
		{"PUT", "/me/default-profile", RuleAuthenticated, a.setDefaultProfile, ScopeRefused},

		// Scopes and sessions. A scope token may create a
		// narrower child scope, and nothing else changes through it.
		{"POST", "/tenants/{tenant_id}/scopes", RuleTenantMember, a.createScope, ScopeAllowed},
		{"GET", "/tenants/{tenant_id}/scopes", RuleTenantMember, a.listScopes, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/scopes/{scope_id}", RuleTenantMember, a.getScope, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/scopes/{scope_id}/revoke", RuleTenantMember, a.revokeScope, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/sessions/{session_id}/revoke", RuleTenantMember, a.revokeSession, ScopeRefused},

		// The sign-in exchange (the one route that takes no token), the
		// dashboard, and changing a member's role.
		{"POST", "/auth/exchange", RuleUnauthenticated, a.exchangeCode, ScopeRefused},
		{"GET", "/tenants/{tenant_id}/dashboard", RuleTenantMember, a.getDashboard, ScopeRefused},
		{"PUT", "/tenants/{tenant_id}/people/{person_id}/role", RuleTenantAdmin, a.setMemberRole, ScopeRefused},

		// Credential references for MCP backends (D52). No route
		// returns a secret.
		{"GET", "/tenants/{tenant_id}/credentials", RuleTenantMember, a.listCredentials, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/credentials", RuleTenantAdmin, a.createCredential, ScopeRefused},
		{"PUT", "/tenants/{tenant_id}/credentials/{credential_id}/secrets/{variable}", RuleTenantAdmin, a.setCredentialSecret, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/credentials/{credential_id}/remove", RuleTenantAdmin, a.removeCredential, ScopeRefused},

		// D58: the caller's own reads, read-only, for session and scope
		// tokens alike; the core narrows every answer to the caller
		// (caller.go).
		{"GET", "/me/caller", RuleAuthenticated, a.getCaller, ScopeAllowed},
		{"GET", "/me/catalog", RuleAuthenticated, a.searchCatalog, ScopeAllowed},
		{"GET", "/me/catalog/{pack_id}/{command_path}", RuleAuthenticated, a.describeCaller, ScopeAllowed},
		{"POST", "/me/simulate", RuleAuthenticated, a.simulateCaller, ScopeAllowed},
		{"GET", "/me/executions", RuleAuthenticated, a.listCallerExecutions, ScopeAllowed},
		{"GET", "/me/policy", RuleAuthenticated, a.getCallerPolicy, ScopeAllowed},
		{"GET", "/me/scopes", RuleAuthenticated, a.listCallerScopes, ScopeAllowed},

		// D153: approvals, as the person who made a request or an
		// administrator of its tenant; never under a scope token.
		{"GET", "/me/approvals", RuleAuthenticated, a.listApprovals, ScopeRefused},
		{"GET", "/me/approvals/{approval_id}", RuleAuthenticated, a.getApproval, ScopeRefused},
		{"POST", "/me/approvals/{approval_id}/approve", RuleAuthenticated, a.approveApproval, ScopeRefused},
		{"POST", "/me/approvals/{approval_id}/reject", RuleAuthenticated, a.rejectApproval, ScopeRefused},

		// The tool store. Sync installs only what the reviewed lock
		// file lists; no route adds to it or installs from anything else.
		{"POST", "/platform/tools/sync", RulePlatformAdmin, a.syncTools, ScopeRefused},

		// D103 to D110: where the OpenTelemetry export stands. Read only;
		// no route changes it (config.yaml does).
		{"GET", "/platform/export/status", RulePlatformAdmin, a.exportStatus, ScopeRefused},

		// Guided onboarding (D71 to D73). Tenant administrators set a
		// pack up; members read where it stands. No body holds a secret.
		// D81 to D83: the environments. Anyone signed in reads the list;
		// only a platform administrator changes it.
		{"GET", "/environments", RuleAuthenticated, a.listEnvironments, ScopeRefused},
		{"POST", "/environments", RulePlatformAdmin, a.createEnvironment, ScopeRefused},
		{"POST", "/environments/{environment_id}/label", RulePlatformAdmin, a.labelEnvironment, ScopeRefused},
		{"POST", "/environments/{environment_id}/describe", RulePlatformAdmin, a.describeEnvironment, ScopeRefused},
		{"POST", "/environments/{environment_id}/production", RulePlatformAdmin, a.setEnvironmentProduction, ScopeRefused},
		{"POST", "/environments/{environment_id}/move", RulePlatformAdmin, a.moveEnvironment, ScopeRefused},
		{"POST", "/environments/{environment_id}/retire", RulePlatformAdmin, a.retireEnvironment, ScopeRefused},

		{"GET", "/tenants/{tenant_id}/onboarding", RuleTenantMember, a.onboardingStatus, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/onboarding/plan", RuleTenantAdmin, a.planOnboarding, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/onboarding/apply", RuleTenantAdmin, a.applyOnboarding, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/onboarding/rotate", RuleTenantAdmin, a.rotateOnboarding, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/onboarding/targets", RuleTenantAdmin, a.targetsOnboarding, ScopeRefused},
		{"POST", "/tenants/{tenant_id}/onboarding/verify", RuleTenantAdmin, a.verifyOnboarding, ScopeRefused},
	}
}

// audit builds an audit event for a change made by the caller.
func audit(req *request, action, kind, id string, before, after any, reason string) *storage.AuditEvent {
	return &storage.AuditEvent{ID: ids.New(), ActorPersonID: req.person.ID, Action: action, ObjectKind: kind, ObjectID: id,
		Before: redact.JSON(before), After: redact.JSON(after), Reason: strings.TrimSpace(reason), At: req.now}
}

func notFoundErr(code, what string) error {
	return errf(http.StatusNotFound, code, "no %s with that id in this tenant", what)
}

// ---- tenants ----

func (a *API) listTenants(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	var rows []*storage.Tenant
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		if req.person.IsPlatformAdmin {
			rows, err = p.ListTenants(storage.Page{After: after, Limit: n})
			return err
		}
		ms, err := p.MembershipsOf(req.person.ID)
		if err != nil {
			return err
		}
		for _, m := range ms { // ordered by tenant id
			if m.TenantID <= after {
				continue
			}
			t, err := p.GetTenant(m.TenantID)
			if err != nil {
				return err
			}
			rows = append(rows, t)
			if len(rows) > n {
				break
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(t *storage.Tenant) *storage.Tenant { return t }, func(t *storage.Tenant) string { return t.ID }), nil
}

func (a *API) getTenant(req *request) (int, any, error) {
	return http.StatusOK, req.tenant, nil
}

var tenantNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)

type createTenantBody struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func (a *API) createTenant(req *request) (int, any, error) {
	var b createTenantBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if !contains(storage.TenantKinds, b.Kind) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_kind", "kind must be one of %s", strings.Join(storage.TenantKinds, ", "))
	}
	if !tenantNameRe.MatchString(b.Name) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_name", "a tenant name is 1 to 64 letters, digits, spaces, dots, dashes or underscores")
	}
	t := &storage.Tenant{ID: ids.New(), Kind: b.Kind, Name: b.Name, Status: storage.StatusActive, CreatedAt: req.now}
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		if err := tx.Platform().InsertTenant(t); err != nil {
			return err
		}
		return tx.Tenant(t.ID).AppendAudit(audit(req, storage.ActionTenantCreate, "tenant", t.ID, nil, t, b.Reason))
	})
	if errors.Is(err, storage.ErrConflict) {
		return 0, nil, errf(http.StatusConflict, "name_taken", "a tenant with that name exists")
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, t, nil
}

// ---- me ----

func (a *API) getMe(req *request) (int, any, error) {
	envs, err := a.envIndex(req)
	if err != nil {
		return 0, nil, err
	}
	scope, err := scopeView(req.principal.Scope, req.now, envs)
	if err != nil {
		return 0, nil, err
	}
	me := MeView{Person: personView(req.person), Memberships: []TenantRole{}, DefaultTenantID: nstr(req.person.DefaultTenantID),
		DefaultProfileID: nstr(req.person.DefaultProfileID), Session: sessionView(req.principal.Session), Scope: scope}
	ref := strings.TrimSpace(req.r.Header.Get(wire.HeaderTenant))
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		ms, err := p.MembershipsOf(req.person.ID)
		if err != nil {
			return err
		}
		member := map[string]bool{}
		for _, m := range ms {
			t, err := p.GetTenant(m.TenantID)
			if err != nil {
				return err
			}
			member[t.ID] = true
			me.Memberships = append(me.Memberships, TenantRole{Tenant: t, Role: m.Role, Since: m.Since})
		}
		by := "default"
		var t *storage.Tenant
		switch {
		case ref != "":
			by = "header"
			t, err = lookupTenant(p, ref)
		case req.person.DefaultTenantID != "":
			t, err = p.GetTenant(req.person.DefaultTenantID)
		default:
			me.SelectedError = nstr("no tenant is selected; run tg use <tenant> or set TG_TENANT")
			return nil
		}
		shown := ref
		if shown == "" && t != nil {
			shown = t.Name
		}
		switch {
		case errors.Is(err, storage.ErrNotFound) || (err == nil && !member[t.ID] && !req.person.IsPlatformAdmin):
			me.SelectedError = nstr("you are not a member of tenant \"" + shown + "\"")
		case err != nil:
			return err
		default:
			me.SelectedTenant, me.SelectedBy = t, &by
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, me, nil
}

// lookupTenant finds a tenant by id, then by name.
func lookupTenant(p storage.PlatformScope, ref string) (*storage.Tenant, error) {
	if ids.Valid(ref) {
		t, err := p.GetTenant(ref)
		if err == nil || !errors.Is(err, storage.ErrNotFound) {
			return t, err
		}
	}
	return p.FindTenantByName(ref)
}

type defaultTenantBody struct {
	Tenant string `json:"tenant"`
	Reason string `json:"reason"`
}

// setDefaultTenant is what `tg use` calls. The caller must be a member of
// the tenant, platform administrator or not, because the default is used to
// run commands. The reason is optional here.
func (a *API) setDefaultTenant(req *request) (int, any, error) {
	var b defaultTenantBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	reason := strings.TrimSpace(b.Reason)
	if reason == "" {
		reason = "chosen with tg use"
	}
	var t *storage.Tenant
	var e error
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		var err error
		t, err = lookupTenant(p, strings.TrimSpace(b.Tenant))
		if err == nil {
			_, err = tx.Tenant(t.ID).Membership(req.person.ID)
		}
		if errors.Is(err, storage.ErrNotFound) {
			e = errf(http.StatusNotFound, "tenant_not_found", "you are not a member of tenant %q", b.Tenant)
			return nil
		}
		if err != nil {
			return err
		}
		if req.person.DefaultTenantID == t.ID {
			return nil
		}
		before := personView(req.person)
		if err := p.SetDefaultTenant(req.person.ID, t.ID); err != nil {
			return err
		}
		ev := audit(req, storage.ActionPersonDefault, "person", req.person.ID,
			map[string]any{"default_tenant_id": nstr(req.person.DefaultTenantID), "person": before},
			map[string]any{"default_tenant_id": t.ID, "person": before}, reason)
		if err := p.AppendAudit(ev); err != nil {
			return err
		}
		// The stored profile belongs with the default tenant: a new default
		// tenant clears it.
		if req.person.DefaultProfileID == "" {
			return nil
		}
		if err := p.SetDefaultProfile(req.person.ID, ""); err != nil {
			return err
		}
		return p.AppendAudit(audit(req, storage.ActionPersonProfile, "person", req.person.ID,
			map[string]any{"default_profile_id": req.person.DefaultProfileID, "default_tenant_id": nstr(req.person.DefaultTenantID)},
			map[string]any{"default_profile_id": nil, "default_tenant_id": t.ID}, "cleared because the default tenant changed: "+reason))
	})
	if err != nil {
		return 0, nil, err
	}
	if e != nil {
		return 0, nil, e
	}
	return http.StatusOK, t, nil
}

// ---- people ----

func (a *API) listPeople(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	var rows []*storage.Member
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		rows, err = tx.Tenant(req.tenant.ID).Members(storage.Page{After: after, Limit: n})
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(m *storage.Member) MemberView { return memberView(&m.Person, &m.Membership) },
		func(m *storage.Member) string { return m.PersonID }), nil
}

type addMemberBody struct {
	ExternalID  string `json:"external_id"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Reason      string `json:"reason"`
}

func validText(s string, max int) bool {
	if s == "" || len(s) > max || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// addMember adds a person to the tenant, creating the person the first time
// they are added anywhere.
func (a *API) addMember(req *request) (int, any, error) {
	var b addMemberBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if b.Role == "" {
		b.Role = storage.RoleMember
	}
	if !contains(storage.Roles, b.Role) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_role", "role must be member or admin")
	}
	if !validText(b.ExternalID, 256) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_external_id", "external_id must be 1 to 256 printable characters")
	}
	if b.DisplayName != "" && !validText(b.DisplayName, 128) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_display_name", "display_name must be 1 to 128 printable characters")
	}
	var view MemberView
	var e error
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		p, ts := tx.Platform(), tx.Tenant(req.tenant.ID)
		person, err := p.FindPersonByExternalID(b.ExternalID)
		if errors.Is(err, storage.ErrNotFound) {
			if b.DisplayName == "" {
				e = errf(http.StatusUnprocessableEntity, "display_name_required", "this person is new to the gateway, so display_name is required")
				return nil
			}
			person = &storage.Person{ID: ids.New(), DisplayName: b.DisplayName, ExternalID: b.ExternalID, Status: storage.StatusActive}
			if err := p.InsertPerson(person); err != nil {
				return err
			}
			if err := ts.AppendAudit(audit(req, storage.ActionPersonCreate, "person", person.ID, nil, personView(person), b.Reason)); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if _, err := ts.Membership(person.ID); err == nil {
			e = errf(http.StatusConflict, "already_member", "that person is already a member of this tenant")
			return nil
		} else if !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		m := &storage.Membership{PersonID: person.ID, Role: b.Role, Since: req.now}
		if err := ts.AddMembership(m); err != nil {
			return err
		}
		view = memberView(person, m)
		return ts.AppendAudit(audit(req, storage.ActionMembershipCreate, "membership", person.ID, nil, m, b.Reason))
	})
	if err != nil {
		return 0, nil, err
	}
	if e != nil {
		return 0, nil, e
	}
	return http.StatusCreated, view, nil
}

type reasonBody struct {
	Reason string `json:"reason"`
}

// removeMember ends a membership. The tenant's last administrator cannot be
// removed.
func (a *API) removeMember(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	personID := req.params["person_id"]
	var view MemberView
	var e error
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		p, ts := tx.Platform(), tx.Tenant(req.tenant.ID)
		m, err := ts.Membership(personID)
		if errors.Is(err, storage.ErrNotFound) {
			e = errf(http.StatusNotFound, "member_not_found", "that person is not a current member of this tenant")
			return nil
		}
		if err != nil {
			return err
		}
		if m.Role == storage.RoleAdmin {
			n, err := ts.CountAdmins()
			if err != nil {
				return err
			}
			if n <= 1 {
				e = errf(http.StatusConflict, "last_admin", "that person is the tenant's last administrator")
				return nil
			}
		}
		before := *m
		if err := ts.EndMembership(personID, req.now); err != nil {
			return err
		}
		until := req.now
		m.Until = &until
		person, err := p.GetPerson(personID)
		if err != nil {
			return err
		}
		view = memberView(person, m)
		return ts.AppendAudit(audit(req, storage.ActionMembershipEnd, "membership", personID, before, m, b.Reason))
	})
	if err != nil {
		return 0, nil, err
	}
	if e != nil {
		return 0, nil, e
	}
	return http.StatusOK, view, nil
}

// ---- connections ----

func (a *API) listConnections(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	var rows []*storage.Connection
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		rows, err = tx.Tenant(req.tenant.ID).ListConnections(storage.Page{After: after, Limit: n})
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	envs, err := a.envIndex(req)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(c *storage.Connection) ConnectionView { return connectionView(c, envs) }, func(c *storage.Connection) string { return c.ID }), nil
}

func (a *API) getConnection(req *request) (int, any, error) {
	var c *storage.Connection
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		var err error
		c, err = tx.Tenant(req.tenant.ID).GetConnection(req.params["connection_id"])
		return err
	})
	if errors.Is(err, storage.ErrNotFound) {
		return 0, nil, notFoundErr("connection_not_found", "connection")
	}
	if err != nil {
		return 0, nil, err
	}
	return a.connectionAnswer(req, http.StatusOK, c)
}

// connectionAnswer is a connection route's answer: the connection's view
// with its environment resolved.
func (a *API) connectionAnswer(req *request, status int, c *storage.Connection) (int, any, error) {
	envs, err := a.envIndex(req)
	if err != nil {
		return 0, nil, err
	}
	return status, connectionView(c, envs), nil
}

var connectionNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// connectionBody is the body of a create or an update. On update, a field
// left out is unchanged.
type connectionBody struct {
	PackID              *string          `json:"pack_id"`
	Name                *string          `json:"name"`
	UpstreamURL         *string          `json:"upstream_url"`
	EnvironmentID       *string          `json:"environment_id"`
	BackendVersionID    *string          `json:"backend_version_id"`
	RequireExactGrammar *bool            `json:"require_exact_grammar"`
	Settings            *json.RawMessage `json:"settings"`
	Status              *string          `json:"status"`
	// CredentialRefID names the tenant's credential reference the
	// connection uses; left out, a new connection gets the host
	// provider, which holds nothing.
	CredentialRefID *string `json:"credential_ref_id"`
	Reason          string  `json:"reason"`
}

// UnknownVersion is the version the core records for a host CLI whose
// version probe failed (timed out, or its output held no version). It is
// never a connection's pin: applyConnection refuses it, and the core moves
// a connection pinned to it before this rule to the pack's one verified
// installed version, when there is exactly one.
const UnknownVersion = "unknown"

// unknownVersionError is the refusal of a pin on UnknownVersion.
func unknownVersionError(packID string) error {
	return errf(http.StatusUnprocessableEntity, "backend_version_required",
		"the version of %s on this core could not be read (its version probe failed or timed out; core.log says why), and a connection is never pinned to an unknown version; the core read it again just now; check that %s answers its version command, then try again",
		packID, packID)
}

// DefaultVersion is the backend version a connection of pk pins when it
// names none: the installed host version when the core has the backend
// itself (on PATH, or an MCP server config.yaml names); otherwise, in either
// mode, the newest installed tool store version the pack's grammar accepts.
// A store row is installed only for the core's own
// platform: the store is mirrored for this platform at every start and after
// every sync, and any other row is declared, failed or retired. nil when
// there is neither.
func DefaultVersion(pk *pack.Pack, versions []*storage.BackendVersion) *storage.BackendVersion {
	var host, store *storage.BackendVersion
	for _, v := range versions {
		if v.Status != storage.VersionInstalled {
			continue
		}
		switch v.Origin {
		case storage.OriginHost:
			host = v
		case storage.OriginStore:
			if pk == nil {
				continue
			}
			if _, ok, err := pk.GrammarFor(v.Version); err != nil || !ok {
				continue
			}
			if store == nil {
				store = v
			} else if cmp, err := pack.CompareVersions(v.Version, store.Version); err == nil && cmp > 0 {
				store = v
			}
		}
	}
	if host != nil {
		return host
	}
	return store
}

// applyConnection checks the body and applies it to c, inside the write
// transaction. creating is true for a new connection.
func (a *API) applyConnection(tx storage.Tx, ts storage.TenantScope, c *storage.Connection, b *connectionBody, creating bool) error {
	if b.Name != nil {
		if !connectionNameRe.MatchString(*b.Name) {
			return errf(http.StatusUnprocessableEntity, "invalid_name", "a connection name is 1 to 64 letters, digits, dots, dashes or underscores")
		}
		c.Name = *b.Name
	}
	if b.UpstreamURL != nil {
		if !config.HostRe.MatchString(*b.UpstreamURL) {
			return errf(http.StatusUnprocessableEntity, "invalid_upstream", "upstream_url must be a host name with an optional port, with no scheme or path")
		}
		c.UpstreamURL = *b.UpstreamURL
	}
	pk := a.packs[c.PackID]
	if pk == nil {
		return errf(http.StatusUnprocessableEntity, "unknown_pack", "no pack %q is loaded", c.PackID)
	}
	// A core in a container (docker mode) refuses a pack it cannot run
	// there (Teams, or a CLI pack no supplied credential can reach) when a
	// connection of it is written, as it does at run time.
	if a.docker {
		if why := pk.ContainerProblem(); why != "" {
			return errf(http.StatusUnprocessableEntity, "not_in_container", "%s", why)
		}
	}
	if b.EnvironmentID != nil {
		ref := *b.EnvironmentID
		c.EnvironmentID = ""
		if ref != "" {
			hasEnvs := false
			for _, t := range pk.Targets {
				hasEnvs = hasEnvs || t.HasEnvironments
			}
			if !hasEnvs {
				return errf(http.StatusUnprocessableEntity, "environment_not_applicable", "pack %s has no environments, so its connections take none", pk.ID)
			}
			envs, err := ts.AllEnvironments()
			if err != nil {
				return err
			}
			e := FindEnvironment(envs, ref)
			if e == nil {
				return unknownEnvironment(envs, ref)
			}
			c.EnvironmentID = e.ID
		}
	}
	p := tx.Platform()
	if b.BackendVersionID != nil || creating {
		ref := ""
		if b.BackendVersionID != nil {
			ref = *b.BackendVersionID
		}
		versions, err := p.ListBackendVersions(c.PackID)
		if err != nil {
			return err
		}
		// An id names one row. A version text may name a host row and a
		// tool store row: one installed row is chosen, and two are
		// refused, so a pin never lands on a row the caller did not mean.
		var chosen *storage.BackendVersion
		var installed []*storage.BackendVersion
		for _, v := range versions {
			switch {
			case ref != "" && v.ID == ref:
				chosen, installed = v, nil
			case ref != "" && v.Version == ref && (chosen == nil || chosen.ID != ref):
				if v.Status == storage.VersionInstalled {
					installed = append(installed, v)
				}
				if chosen == nil || v.Status == storage.VersionInstalled {
					chosen = v
				}
			}
			if chosen != nil && chosen.ID == ref {
				break
			}
		}
		if ref == "" {
			chosen = DefaultVersion(pk, versions)
		}
		if len(installed) > 1 {
			var which []string
			for _, v := range installed {
				which = append(which, v.ID+" ("+v.Origin+")")
			}
			return errf(http.StatusUnprocessableEntity, "ambiguous_backend_version", "%s %s is installed more than once: %s; give the backend version id",
				c.PackID, ref, strings.Join(which, ", "))
		}
		if chosen == nil {
			if ref == "" {
				where := "this core has"
				if a.docker {
					where = "this core's container has"
				}
				return errf(http.StatusUnprocessableEntity, "backend_version_required",
					"no installed version of %s was found: %s no host copy of %s, and the tool store has no installed version of it that its grammar accepts; a platform administrator installs the versions the lock file lists with tg tools sync",
					c.PackID, where, c.PackID)
			}
			return errf(http.StatusUnprocessableEntity, "unknown_backend_version", "no version %q of %s", ref, c.PackID)
		}
		if chosen.Version == UnknownVersion {
			return unknownVersionError(c.PackID)
		}
		if chosen.Status != storage.VersionInstalled {
			return errf(http.StatusUnprocessableEntity, "backend_version_not_installed", "version %s of %s is %s, not installed", chosen.Version, c.PackID, chosen.Status)
		}
		c.BackendVersionID = chosen.ID
	}
	if b.CredentialRefID != nil {
		cred, err := ts.GetCredentialRef(*b.CredentialRefID)
		if errors.Is(err, storage.ErrNotFound) {
			return errf(http.StatusUnprocessableEntity, "unknown_credential", "the tenant has no credential reference %q", printable(*b.CredentialRefID))
		}
		if err != nil {
			return err
		}
		if err := a.checkConnectionCredential(pk, cred); err != nil {
			return err
		}
		// One reference per connection: two connections never share
		// secrets (threat model C1), whether the other is active or not.
		users, err := ts.ConnectionsUsingCredential(cred.ID)
		if err != nil {
			return err
		}
		for _, other := range users {
			if other.ID != c.ID {
				return errf(http.StatusConflict, "credential_shared", "connection %s already uses credential reference %s; each connection has its own", other.Name, cred.ID)
			}
		}
		c.CredentialRefID = cred.ID
	} else if creating && a.docker && !pk.RequiresNoCredential() {
		// Docker mode: no connection runs on the host provider, so every
		// new connection names the reference that supplies its secrets;
		// but for a pack whose credential variables are all optional
		// (D126), which gets the host reference that holds nothing and
		// runs with no secret.
		return errf(http.StatusUnprocessableEntity, "credential_required", "in a core in a container (docker mode) every connection names a credential reference the developer supplies (volume_store or env_file); pack %s needs one that supplies %s; add one with tg admin credential add and name it with credential_ref_id",
			pk.ID, containerNeeds(pk))
	} else if creating && pk.NeedsCredential() {
		return errf(http.StatusUnprocessableEntity, "credential_required", "pack %s needs %s from a credential reference; add one with tg admin credential add and name it with credential_ref_id",
			pk.ID, pk.CredentialNeeds())
	} else if a.docker && c.CredentialRefID != "" {
		// An update that keeps the reference: it is checked again, so a
		// connection written in docker mode never keeps a host or os_store
		// reference.
		cred, err := ts.GetCredentialRef(c.CredentialRefID)
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
		if err == nil {
			if err := a.checkConnectionCredential(pk, cred); err != nil {
				return err
			}
		}
	}
	if b.RequireExactGrammar != nil {
		c.RequireExactGrammar = *b.RequireExactGrammar
	}
	if b.Settings != nil {
		// D140: only the settings the pack declares, each one of its
		// values; the stored object is written again from what was
		// checked, so nothing else is kept.
		vals, err := pk.CheckSettings(*b.Settings)
		if err != nil {
			return errf(http.StatusUnprocessableEntity, "invalid_settings", "%s", err.Error())
		}
		data, err := json.Marshal(vals)
		if err != nil {
			return err
		}
		c.Settings = data
	}
	if b.Status != nil {
		if *b.Status != storage.StatusActive && *b.Status != storage.StatusDisabled {
			return errf(http.StatusUnprocessableEntity, "invalid_status", "status must be active or disabled")
		}
		c.Status = *b.Status
	}
	if c.Status == storage.StatusActive {
		active, err := ts.ActiveConnections(c.PackID, c.EnvironmentID)
		if err != nil {
			return err
		}
		if err := connectionExists(pk, c, active); err != nil {
			return err
		}
	}
	return nil
}

// connectionExists refuses a second active connection of a pack in an
// environment (409 connection_exists): a tenant has one, so a command
// never has to choose. A pack whose connection host is a target
// (host-target routing: sqlcmd's and psql's server) may have several, each
// on its own host, compared with case ignored as host names are; the
// command's host then picks one, so two on one host stay refused.
func connectionExists(pk *pack.Pack, c *storage.Connection, active []*storage.Connection) error {
	for _, other := range active {
		if other.ID == c.ID {
			continue
		}
		if !pk.HostRouted() {
			return errf(http.StatusConflict, "connection_exists", "the tenant already has an active connection for %s in that environment (%s)", c.PackID, other.Name)
		}
		if strings.EqualFold(other.UpstreamURL, c.UpstreamURL) {
			return errf(http.StatusConflict, "connection_exists", "the tenant already has an active %s connection on host %s in that environment (%s); a command picks its connection by host, so each host has one",
				c.PackID, other.UpstreamURL, other.Name)
		}
	}
	return nil
}

func (a *API) createConnection(req *request) (int, any, error) {
	var b connectionBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if b.PackID == nil || b.Name == nil || b.UpstreamURL == nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "pack_id, name and upstream_url are required")
	}
	if b.Status != nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_status", "a new connection is active; leave status out")
	}
	c := newConnectionRow(*b.PackID, req.now)
	a.probeFor(c.PackID)
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		return a.insertConnection(tx, req, c, &b, b.Reason)
	})
	if errors.Is(err, storage.ErrConflict) {
		return 0, nil, nameTaken()
	}
	if err != nil {
		return 0, nil, err
	}
	return a.connectionAnswer(req, http.StatusCreated, c)
}

func nameTaken() error {
	return errf(http.StatusConflict, "name_taken", "the tenant already has a connection with that name")
}

// newConnectionRow is a new, active, unchecked connection of a pack.
func newConnectionRow(packID string, now time.Time) *storage.Connection {
	return &storage.Connection{ID: ids.New(), PackID: packID, Settings: json.RawMessage("{}"), Status: storage.StatusActive,
		LastHealthStatus: storage.HealthNotChecked, CreatedAt: now}
}

// probeFor reads the pack's host version now if the core did not read it
// at start (no connection used the pack then), before the transaction that
// pins it.
func (a *API) probeFor(packID string) {
	if a.probe != nil && a.packs[packID] != nil {
		a.probe(packID)
	}
}

// insertConnection checks a new connection's body, applies it to c and
// stores it with its audit events, inside the caller's write transaction:
// with no credential reference named, a new host reference, which holds
// nothing (local mode; in docker mode only for a pack whose credential
// variables are all optional, D126, since applyConnection refuses any
// other there). The admin route and onboarding both create
// connections with it.
func (a *API) insertConnection(tx storage.Tx, req *request, c *storage.Connection, b *connectionBody, reason string) error {
	ts := tx.Tenant(req.tenant.ID)
	if err := a.applyConnection(tx, ts, c, b, true); err != nil {
		return err
	}
	if c.CredentialRefID == "" {
		// The host provider, which holds nothing.
		cred := &storage.CredentialRef{ID: ids.New(), Provider: storage.ProviderHost, Locator: storage.ProviderHost}
		if err := ts.InsertCredentialRef(cred); err != nil {
			return err
		}
		if err := ts.AppendAudit(audit(req, storage.ActionCredentialCreate, "credential_ref", cred.ID, nil, cred, reason)); err != nil {
			return err
		}
		c.CredentialRefID = cred.ID
	}
	if err := ts.InsertConnection(c); err != nil {
		return err
	}
	return ts.AppendAudit(audit(req, storage.ActionConnectionCreate, "connection", c.ID, nil, c, reason))
}

// changeConnection loads a connection, applies change to it and writes it
// with an audit event, in one transaction.
func (a *API) changeConnection(req *request, action, reason string, change func(tx storage.Tx, ts storage.TenantScope, c *storage.Connection) error) (int, any, error) {
	if err := checkReason(reason); err != nil {
		return 0, nil, err
	}
	var c *storage.Connection
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		var err error
		c, err = ts.GetConnection(req.params["connection_id"])
		if errors.Is(err, storage.ErrNotFound) {
			return notFoundErr("connection_not_found", "connection")
		}
		if err != nil {
			return err
		}
		before := *c
		if err := change(tx, ts, c); err != nil {
			return err
		}
		bj, _ := json.Marshal(connectionView(&before, nil))
		aj, _ := json.Marshal(connectionView(c, nil))
		if string(bj) == string(aj) {
			return errf(http.StatusUnprocessableEntity, "no_change", "nothing would change")
		}
		if err := ts.UpdateConnection(c); err != nil {
			return err
		}
		return ts.AppendAudit(audit(req, action, "connection", c.ID, before, c, reason))
	})
	if errors.Is(err, storage.ErrConflict) {
		return 0, nil, errf(http.StatusConflict, "name_taken", "the tenant already has a connection with that name")
	}
	if err != nil {
		return 0, nil, err
	}
	return a.connectionAnswer(req, http.StatusOK, c)
}

func (a *API) updateConnection(req *request) (int, any, error) {
	var b connectionBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if b.PackID != nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_field", "a connection's pack cannot change; disable it and add another")
	}
	if b.BackendVersionID != nil && checkReason(b.Reason) == nil {
		// A pin being moved: the host version is read now if it was not
		// read, or its probe failed, before the transaction that pins it
		// (a probe writes its own row, so never inside it).
		var packID string
		_ = a.db.Read(req.ctx, func(tx storage.Tx) error {
			c, err := tx.Tenant(req.tenant.ID).GetConnection(req.params["connection_id"])
			if err == nil {
				packID = c.PackID
			}
			return nil
		})
		if packID != "" {
			a.probeFor(packID)
		}
	}
	return a.changeConnection(req, storage.ActionConnectionUpdate, b.Reason, func(tx storage.Tx, ts storage.TenantScope, c *storage.Connection) error {
		return a.applyConnection(tx, ts, c, &b, false)
	})
}

func (a *API) disableConnection(req *request) (int, any, error) {
	var b reasonBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	return a.changeConnection(req, storage.ActionConnectionDisable, b.Reason, func(_ storage.Tx, _ storage.TenantScope, c *storage.Connection) error {
		if c.Status == storage.StatusDisabled {
			return errf(http.StatusConflict, "already_disabled", "the connection is already disabled")
		}
		c.Status = storage.StatusDisabled
		return nil
	})
}

// ---- catalog ----

func (a *API) listCommands(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	q := req.r.URL.Query()
	f := storage.CommandFilter{PackID: q.Get("pack_id"), ReviewState: q.Get("review_state"), Limit: n}
	if f.ReviewState != "" && !contains([]string{storage.ReviewNew, storage.ReviewChanged, storage.ReviewReviewed, storage.ReviewRemoved}, f.ReviewState) {
		return 0, nil, errf(http.StatusBadRequest, "invalid_parameter", "review_state must be new, changed, reviewed or removed")
	}
	if after != "" {
		var ok bool
		f.AfterPack, f.AfterPath, ok = strings.Cut(after, "\n")
		if !ok {
			return 0, nil, errf(http.StatusBadRequest, "invalid_cursor", "the cursor is not valid")
		}
	}
	var rows []*storage.Command
	ranges := map[string]string{}
	settings := map[string]*storage.CommandSetting{}
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		if rows, err = p.ListCommands(f); err != nil {
			return err
		}
		ss, err := tx.Tenant(req.tenant.ID).ListCommandSettings("")
		if err != nil {
			return err
		}
		for _, s := range ss {
			// The catalog shows the every-environment row, and
			// environment_settings beside it later.
			if s.EnvironmentID == "" {
				settings[s.PackID+"\n"+s.CommandPath] = s
			}
		}
		packs, err := p.ListPacks()
		if err != nil {
			return err
		}
		for _, pk := range packs {
			gs, err := p.ListGrammars(pk.ID)
			if err != nil {
				return err
			}
			for _, g := range gs {
				ranges[g.ID] = g.VersionRange
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(c *storage.Command) CommandView {
		return commandView(c, ranges[c.GrammarID], settingView(settings[c.PackID+"\n"+c.Path]))
	},
		func(c *storage.Command) string { return c.PackID + "\n" + c.Path }), nil
}

func (a *API) listIntegrations(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	after, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	if a.awaitProbes != nil {
		// The host rows of the packs in use come from the version probes
		// the core runs in the background after it starts: wait for them.
		a.awaitProbes()
	}
	var items []IntegrationView
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		p, ts := tx.Platform(), tx.Tenant(req.tenant.ID)
		packs, err := p.ListPacks()
		if err != nil {
			return err
		}
		// The pickers list the active environments; the connections show
		// theirs, retired ones too (D83).
		envs, err := ts.Environments()
		if err != nil {
			return err
		}
		index, err := envIndexTx(tx)
		if err != nil {
			return err
		}
		creds, err := ts.ListCredentialRefs()
		if err != nil {
			return err
		}
		conns, err := ts.ListConnections(storage.Page{})
		if err != nil {
			return err
		}
		for _, pk := range packs {
			if pk.ID <= after {
				continue
			}
			iv := IntegrationView{Pack: packView(pk, a.packs[pk.ID]), BackendVersions: []BackendVersionView{}, Connections: []ConnectionView{},
				CredentialRefs: []CredentialRefView{}, Environments: []EnvironmentView{}}
			vs, err := p.ListBackendVersions(pk.ID)
			if err != nil {
				return err
			}
			for _, v := range vs {
				iv.BackendVersions = append(iv.BackendVersions, backendVersionView(v))
			}
			if iv.Grammars, err = p.ListGrammars(pk.ID); err != nil {
				return err
			}
			if iv.Grammars == nil {
				iv.Grammars = []*storage.Grammar{}
			}
			used := map[string]bool{}
			for _, c := range conns {
				if c.PackID == pk.ID {
					iv.Connections = append(iv.Connections, connectionView(c, index))
					used[c.CredentialRefID] = true
				}
			}
			for _, c := range creds {
				if used[c.ID] {
					iv.CredentialRefs = append(iv.CredentialRefs, credentialView(c))
				}
			}
			for _, e := range envs {
				iv.Environments = append(iv.Environments, environmentView(e))
			}
			if iv.CommandCount, err = p.CountCommands(pk.ID); err != nil {
				return err
			}
			items = append(items, iv)
			if len(items) > n {
				break
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(items, n, func(i IntegrationView) IntegrationView { return i }, func(i IntegrationView) string { return i.Pack.ID }), nil
}

// ---- executions ----

func (a *API) listExecutions(req *request) (int, any, error) {
	n, err := limit(req)
	if err != nil {
		return 0, nil, err
	}
	before, err := cursor(req)
	if err != nil {
		return 0, nil, err
	}
	q := req.r.URL.Query()
	f := storage.ExecutionFilter{PackID: q.Get("pack_id"), CommandPath: q.Get("command_path"), Decision: q.Get("decision"),
		Status: q.Get("status"), PersonID: q.Get("person_id"), Target: q.Get("target"), Before: before, Limit: n}
	for name, dst := range map[string]**time.Time{"started_after": &f.StartedAfter, "started_before": &f.StartedBefore} {
		if s := q.Get(name); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return 0, nil, errf(http.StatusBadRequest, "invalid_parameter", "%s must be an ISO 8601 time", name)
			}
			*dst = &t
		}
	}
	var rows []*storage.Execution
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		rows, err = tx.Tenant(req.tenant.ID).ListExecutions(f)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	envs, err := a.envIndex(req)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, pageOf(rows, n, func(e *storage.Execution) ExecutionView { return executionView(e, envs) }, func(e *storage.Execution) string { return e.ID }), nil
}

func (a *API) getExecution(req *request) (int, any, error) {
	var d ExecutionDetailView
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		e, err := ts.GetExecution(req.params["execution_id"])
		if err != nil {
			return err
		}
		envs, err := envIndexTx(tx)
		if err != nil {
			return err
		}
		d.ExecutionView = executionView(e, envs)
		if e.PersonID != "" {
			if p, err := tx.Platform().GetPerson(e.PersonID); err == nil {
				v := personView(p)
				d.Person = &v
			}
		}
		if e.ConnectionID != "" {
			if c, err := ts.GetConnection(e.ConnectionID); err == nil {
				v := connectionView(c, envs)
				d.Connection = &v
			}
		}
		// The rule, version and entry are the tenant's, or the
		// platform's; the platform's are shown to platform
		// administrators only.
		stores := []storage.PolicyStore{ts}
		if req.person.IsPlatformAdmin {
			stores = append(stores, tx.Platform().PlatformPolicy())
		}
		for _, ps := range stores {
			if e.RuleID != "" && d.Rule == nil {
				if r, err := ps.GetRule(e.RuleID); err == nil {
					v, err := ruleView(r, envs)
					if err != nil {
						return err
					}
					d.Rule = &v
				}
			}
			if e.WhitelistEntryID != "" && d.WhitelistEntry == nil {
				if w, err := ps.GetWhitelistEntry(e.WhitelistEntryID); err == nil {
					v, err := whitelistView(w, envs)
					if err != nil {
						return err
					}
					d.WhitelistEntry = &v
				}
			}
			if e.SecondaryWhitelistEntryID != "" && d.SecondaryWhitelistEntry == nil {
				if w, err := ps.GetWhitelistEntry(e.SecondaryWhitelistEntryID); err == nil {
					v, err := whitelistView(w, envs)
					if err != nil {
						return err
					}
					d.SecondaryWhitelistEntry = &v
				}
			}
			if e.PolicyVersionID != "" && d.PolicyVersionNumber == nil {
				if v, err := ps.GetPolicyVersion(e.PolicyVersionID); err == nil {
					n := v.Number
					d.PolicyVersionNumber = &n
				}
			}
		}
		return nil
	})
	if errors.Is(err, storage.ErrNotFound) {
		return 0, nil, notFoundErr("execution_not_found", "execution")
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

// ---- audit ----

func auditFilter(req *request) (storage.AuditFilter, error) {
	n, err := limit(req)
	if err != nil {
		return storage.AuditFilter{}, err
	}
	f := storage.AuditFilter{Limit: n}
	c, err := cursor(req)
	if err != nil {
		return f, err
	}
	if c != "" {
		if f.BeforeSeq, err = strconv.ParseInt(c, 10, 64); err != nil || f.BeforeSeq <= 0 {
			return f, errf(http.StatusBadRequest, "invalid_cursor", "the cursor is not valid")
		}
	}
	return f, nil
}

func auditPage(rows []*storage.AuditEvent, n int, actors map[string]*PersonName) page[AuditView] {
	return pageOf(rows, n, func(e *storage.AuditEvent) AuditView { return auditView(e, actors[e.ActorPersonID]) }, func(e *storage.AuditEvent) string { return strconv.FormatInt(e.Seq, 10) })
}

func (a *API) listTenantAudit(req *request) (int, any, error) {
	f, err := auditFilter(req)
	if err != nil {
		return 0, nil, err
	}
	var rows []*storage.AuditEvent
	var actors map[string]*PersonName
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		if rows, err = tx.Tenant(req.tenant.ID).ListAudit(f); err != nil {
			return err
		}
		actors, err = actorNames(tx.Platform(), rows)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, auditPage(rows, f.Limit, actors), nil
}

func (a *API) listAllAudit(req *request) (int, any, error) {
	f, err := auditFilter(req)
	if err != nil {
		return 0, nil, err
	}
	var rows []*storage.AuditEvent
	var actors map[string]*PersonName
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		if rows, err = tx.Platform().ListAudit(f); err != nil {
			return err
		}
		actors, err = actorNames(tx.Platform(), rows)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, auditPage(rows, f.Limit, actors), nil
}

func (a *API) verifyAudit(req *request) (int, any, error) {
	var res *storage.VerifyResult
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		var err error
		res, err = storage.VerifyAudit(tx.Platform())
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, res, nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
