package admin

import (
	"errors"
	"net/http"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/execlog"
	"github.com/SeanSobey/tool-gateway/internal/pack"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// The sign-in exchange, the dashboard, a member's role, and the views
// the admin UI needs to name people and explain a simulated decision.

// ---- names ----

// PersonName is a person as another record names them: id and display
// name only. Audit events and policy versions embed it so the UI can name a
// person who is not a current member of a tenant the reader can see,
// without a general person lookup and without the external id.
type PersonName struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

// personNames looks up display names in one transaction, each person once.
type personNames struct {
	p    storage.PlatformScope
	seen map[string]*PersonName
	// envs is every environment, read when a view first needs it.
	envs EnvironmentIndex
}

// environments indexes every environment, once.
func (n *personNames) environments() (EnvironmentIndex, error) {
	if n.envs == nil {
		all, err := n.p.PlatformEnvironments()
		if err != nil {
			return nil, err
		}
		n.envs = EnvironmentIndexOf(all)
	}
	return n.envs, nil
}

func newNames(p storage.PlatformScope) *personNames {
	return &personNames{p: p, seen: map[string]*PersonName{}}
}

// of names a person, or nil for "" or a person id with no row.
func (n *personNames) of(id string) (*PersonName, error) {
	if id == "" || n == nil {
		return nil, nil
	}
	if v, ok := n.seen[id]; ok {
		return v, nil
	}
	p, err := n.p.GetPerson(id)
	if errors.Is(err, storage.ErrNotFound) {
		n.seen[id] = nil
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := &PersonName{ID: p.ID, DisplayName: p.DisplayName}
	n.seen[id] = v
	return v, nil
}

// actorNames names the actors of audit events, by person id.
func actorNames(p storage.PlatformScope, rows []*storage.AuditEvent) (map[string]*PersonName, error) {
	names := newNames(p)
	out := map[string]*PersonName{}
	for _, e := range rows {
		v, err := names.of(e.ActorPersonID)
		if err != nil {
			return nil, err
		}
		out[e.ActorPersonID] = v
	}
	return out, nil
}

// ---- packs ----

// PackView is a pack with what the UI needs to know about environments:
// which of its target kinds belong to an environment (as the pack declares
// it, per target kind), and whether any does. A pack whose target kinds have
// no environments refuses an environment on a connection, a rule, a
// whitelist entry and --env (environment_not_applicable).
type PackView struct {
	*storage.Pack
	HasEnvironments        bool     `json:"has_environments"`
	EnvironmentTargetKinds []string `json:"environment_target_kinds"`
	// HostTarget is the target kind the connection's host is
	// (connection.host.target), or null: a pack with one may have several
	// active connections in an environment, one per host, and a command
	// runs on the one whose host it names (host-target routing).
	HostTarget *string `json:"host_target"`
	// ConnectionSettings are the settings a connection of the pack may
	// carry (D140), each a closed list of values with a default.
	ConnectionSettings []*pack.ConnectionSetting `json:"connection_settings"`
}

// packView reads the environment declarations from the loaded pack. A pack
// row the core has not loaded has none.
func packView(row *storage.Pack, loaded *pack.Pack) PackView {
	v := PackView{Pack: row, EnvironmentTargetKinds: []string{}, ConnectionSettings: []*pack.ConnectionSetting{}}
	if loaded == nil {
		return v
	}
	v.HostTarget = nstr(loaded.Connection.Host.Target)
	for _, s := range loaded.Connection.Settings {
		if s != nil {
			v.ConnectionSettings = append(v.ConnectionSettings, s)
		}
	}
	for _, t := range loaded.Targets {
		if t.HasEnvironments {
			v.EnvironmentTargetKinds = append(v.EnvironmentTargetKinds, t.Kind)
			v.HasEnvironments = true
		}
	}
	return v
}

// ---- the simulator's explanation ----

// Rule layers.
const (
	LayerPlatform = policy.LayerPlatform
	LayerTenant   = policy.LayerTenant
	LayerProfile  = policy.LayerProfile
)

// DecidingRule is the rule a simulated decision names, with the layer it
// belongs to. It is shown to every tenant member, a platform rule included:
// showing the rule that decided is what makes a decision explainable
// (architecture section 9), and it shows no other rule of the platform's.
type DecidingRule struct {
	RuleView
	Layer string `json:"layer"`
}

// DecidingRuleOf builds the view of a rule with the layer the evaluator
// matched it in (policy.Decision.RuleLayer). The layer is never worked out
// from the rule's shape: a platform profile's rules sit in the platform's
// policy, yet they are the profile layer.
//
// An error for a rule whose environment list the view cannot show
// (viewEnvironment).
func DecidingRuleOf(r *storage.Rule, layer string, envs EnvironmentIndex) (*DecidingRule, error) {
	if r == nil {
		return nil, nil
	}
	v, err := ruleView(r, envs)
	if err != nil {
		return nil, err
	}
	return &DecidingRule{RuleView: v, Layer: layer}, nil
}

// WhitelistEntryOf builds the view of a whitelist entry, or nil.
//
// An error for an entry whose list the view cannot show.
func WhitelistEntryOf(e *storage.WhitelistEntry, envs EnvironmentIndex) (*WhitelistEntryView, error) {
	if e == nil {
		return nil, nil
	}
	v, err := whitelistView(e, envs)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// ---- sign-in ----

type exchangeBody struct {
	Code string `json:"code"`
}

// ExchangeResult is a session token for the admin UI, shown this once.
type ExchangeResult struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// exchangeCode trades a sign-in code from `tg ui` for a session token. It
// is the one route that takes no token (RuleUnauthenticated); the core
// checks the code, its expiry, that it was not used, and the rate of failed
// attempts.
func (a *API) exchangeCode(req *request) (int, any, error) {
	var b exchangeBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if a.exchange == nil {
		return 0, nil, errf(http.StatusNotImplemented, "not_available", "sign-in is not available")
	}
	res, err := a.exchange(req.ctx, b.Code)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, res, nil
}

// ---- members ----

type memberRoleBody struct {
	Role   string `json:"role"`
	Reason string `json:"reason"`
}

// setMemberRole makes a current member an administrator or a member. The
// tenant's last administrator cannot be demoted, as they cannot be removed.
func (a *API) setMemberRole(req *request) (int, any, error) {
	var b memberRoleBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if !contains(storage.Roles, b.Role) {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_role", "role must be member or admin")
	}
	personID := req.params["person_id"]
	var view MemberView
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		m, err := ts.Membership(personID)
		if errors.Is(err, storage.ErrNotFound) {
			return errf(http.StatusNotFound, "member_not_found", "that person is not a current member of this tenant")
		}
		if err != nil {
			return err
		}
		if m.Role == b.Role {
			return errf(http.StatusUnprocessableEntity, "no_change", "that person already has the role %s", b.Role)
		}
		if m.Role == storage.RoleAdmin {
			n, err := ts.CountAdmins()
			if err != nil {
				return err
			}
			if n <= 1 {
				return errf(http.StatusConflict, "last_admin", "that person is the tenant's last administrator")
			}
		}
		before := *m
		if err := ts.SetMembershipRole(personID, b.Role); err != nil {
			return err
		}
		m.Role = b.Role
		person, err := tx.Platform().GetPerson(personID)
		if err != nil {
			return err
		}
		view = memberView(person, m)
		return ts.AppendAudit(audit(req, storage.ActionMembershipRole, "membership", personID, before, m, b.Reason))
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, view, nil
}

// ---- dashboard ----

// GatewayBudgetMS is the gateway's own overhead budget per command in local
// mode (architecture section 11).
const GatewayBudgetMS = 50

// DashboardView is GET /tenants/{tenant_id}/dashboard.
type DashboardView struct {
	GeneratedAt      time.Time        `json:"generated_at"`
	CommandCounts    CommandCounts    `json:"command_counts"`
	ConnectionHealth ConnectionHealth `json:"connection_health"`
	Volume24h        []VolumeBucket   `json:"volume_24h"`
	GatewayMS        GatewayMS        `json:"gateway_ms"`
}

// CommandCounts are the catalog's commands as one tenant sees them.
type CommandCounts struct {
	// Discovered is every catalog command not removed, in every pack.
	Discovered int `json:"discovered"`
	// Enabled is the tenant's settings switched on for such a command.
	Enabled int `json:"enabled"`
	// AwaitingReview is the catalog's commands that are new or changed.
	AwaitingReview int `json:"awaiting_review"`
}

// ConnectionHealth counts the tenant's active connections by their last
// health status.
type ConnectionHealth struct {
	Healthy    int `json:"healthy"`
	Degraded   int `json:"degraded"`
	Failing    int `json:"failing"`
	NotChecked int `json:"not_checked"`
}

// VolumeBucket is one hour of the tenant's executions by decision.
type VolumeBucket struct {
	Hour    time.Time `json:"hour"`
	Allow   int       `json:"allow"`
	Deny    int       `json:"deny"`
	Refused int       `json:"refused"`
	Limited int       `json:"limited"`
}

// GatewayMS is the gateway's own time per request in the window.
type GatewayMS struct {
	P50      int64 `json:"p50"`
	P95      int64 `json:"p95"`
	BudgetMS int64 `json:"budget_ms"`
	Samples  int   `json:"samples"`
}

// getDashboard builds the dashboard from the database in one read
// transaction of aggregate queries: command counts by review state (one
// GROUP BY over the catalog), the tenant's enabled settings (a count over
// its settings joined to the catalog), its active connections by health (a
// GROUP BY), and its executions of the last 24 hours (two GROUP BY queries
// over a range of the (tenant_id, id) index that starts at the window's
// first id). No row of the window is read into the core.
func (a *API) getDashboard(req *request) (int, any, error) {
	now := req.now
	first := now.Truncate(time.Hour).Add(-23 * time.Hour)
	d := DashboardView{GeneratedAt: now, Volume24h: make([]VolumeBucket, 24), GatewayMS: GatewayMS{BudgetMS: GatewayBudgetMS}}
	for i := range d.Volume24h {
		d.Volume24h[i].Hour = first.Add(time.Duration(i) * time.Hour)
	}
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		ts := tx.Tenant(req.tenant.ID)
		states, err := tx.Platform().CommandReviewCounts()
		if err != nil {
			return err
		}
		for state, n := range states {
			if state != storage.ReviewRemoved {
				d.CommandCounts.Discovered += n
			}
			if state == storage.ReviewNew || state == storage.ReviewChanged {
				d.CommandCounts.AwaitingReview += n
			}
		}
		if d.CommandCounts.Enabled, err = ts.CountEnabledCommands(); err != nil {
			return err
		}
		health, err := ts.ConnectionHealth()
		if err != nil {
			return err
		}
		for status, n := range health {
			switch status {
			case storage.HealthHealthy:
				d.ConnectionHealth.Healthy += n
			case storage.HealthDegraded:
				d.ConnectionHealth.Degraded += n
			case storage.HealthFailing:
				d.ConnectionHealth.Failing += n
			default: // not_checked, and any status this core does not know
				d.ConnectionHealth.NotChecked += n
			}
		}
		stats, err := ts.ExecutionStats(first)
		if err != nil {
			return err
		}
		for _, c := range stats.ByHour {
			i := int(c.Hour.Sub(first) / time.Hour)
			if i < 0 || i >= len(d.Volume24h) {
				continue // started after now: a clock that moved back
			}
			b := &d.Volume24h[i]
			switch c.Decision {
			case execlog.Allow:
				b.Allow += c.Count
			case execlog.Deny:
				b.Deny += c.Count
			case execlog.Refused:
				b.Refused += c.Count
			case execlog.Limited:
				b.Limited += c.Count
			}
		}
		d.GatewayMS.P50, d.GatewayMS.P95, d.GatewayMS.Samples = Percentiles(stats.GatewayMS)
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

// Percentiles gives the 50th and 95th percentiles, by the nearest-rank
// method, of values given as counts per value in ascending order, and the
// number of values. With no values both are 0.
func Percentiles(counts []storage.ValueCount) (p50, p95 int64, n int) {
	for _, c := range counts {
		n += c.Count
	}
	if n == 0 {
		return 0, 0, 0
	}
	rank := func(p int) int { return (p*n + 99) / 100 } // ceil(p/100 * n)
	r50, r95 := rank(50), rank(95)
	seen := 0
	found50 := false
	for _, c := range counts {
		seen += c.Count
		if !found50 && seen >= r50 {
			p50, found50 = c.Value, true
		}
		if seen >= r95 {
			p95 = c.Value
			break
		}
	}
	return p50, p95, n
}
