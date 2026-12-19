package admin

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Environments (decisions D81 to D83). One platform-wide list a
// platform administrator manages: each environment has an id that never
// changes and is never reused, an editable label (unique among active
// environments, case aside), a description, a production flag, a position
// in the list, and a status. A retired environment is never written to
// again and never deleted. A fresh core has none: a team's policy bundle
// brings its list, or a platform administrator adds them.
//
// Wherever a person types an environment (--env, TG_ENV, onboarding, a
// rule, a whitelist entry, a connection, a scope, the catalog reads) the
// id or the current label is accepted, the label case aside, active
// environments only (FindEnvironment), and every place that cannot find one
// says so with the same message (UnknownEnvironmentMessage).
//
// Routes: GET /environments (anyone signed in), and POST /environments,
// .../{id}/label, /describe, /production, /move and /retire, platform
// administrators only, each with a reason and an audit event (before and
// after) in the same transaction. {id} is the id only. A change that changes
// nothing is 409 unchanged; any write to a retired environment is 409
// environment_retired. Move takes the 1-based position among the active
// environments the environment is to have; the others close up around it.

// NoEnvironmentsHint says how a core with no environments gets some.
const NoEnvironmentsHint = "add one with tg admin environment add --label NAME, or import your team's policy (tg admin policy import)"

// FindEnvironment finds an active environment by its id or, failing that,
// its current label, the label case aside. all may hold retired ones; they
// never match. Nil when none does.
func FindEnvironment(all []*storage.Environment, ref string) *storage.Environment {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	for _, e := range all {
		if e.Status == storage.EnvironmentActive && e.ID == ref {
			return e
		}
	}
	for _, e := range all {
		if e.Status == storage.EnvironmentActive && policy.SameEnvironmentLabel(e.Label, ref) {
			return e
		}
	}
	return nil
}

// UnknownEnvironmentMessage is the one message for an environment a person
// named that this core does not have (active): it names what the core has,
// by label and id, or says it has none and how to add one, and says
// "(retired)" when the name is a retired environment's id or label.
func UnknownEnvironmentMessage(all []*storage.Environment, ref string) string {
	ref = strings.TrimSpace(ref)
	shown := ref
	if utf8.RuneCountInString(shown) > 64 {
		shown = string([]rune(shown)[:64]) + "..."
	}
	head := fmt.Sprintf("no environment %q on this core", shown)
	var active []string
	retired := false
	for _, e := range all {
		if e.Status == storage.EnvironmentActive {
			active = append(active, EnvironmentText(e))
		} else if e.ID == ref || policy.SameEnvironmentLabel(e.Label, ref) {
			retired = true
		}
	}
	if retired {
		head += " (retired)"
	}
	if len(active) == 0 {
		return head + "; this core has no environments yet: " + NoEnvironmentsHint
	}
	return head + "; this core has: " + strings.Join(active, ", ")
}

// EnvironmentText is how a message names an environment: its label and id.
func EnvironmentText(e *storage.Environment) string {
	return e.Label + " (" + e.ID + ")"
}

// unknownEnvironment is the API error for a name FindEnvironment did not
// find.
func unknownEnvironment(all []*storage.Environment, ref string) *apiError {
	return errf(http.StatusUnprocessableEntity, "unknown_environment", "%s", UnknownEnvironmentMessage(all, ref))
}

// activeEnvironments keeps the active ones.
func activeEnvironments(all []*storage.Environment) []*storage.Environment {
	var out []*storage.Environment
	for _, e := range all {
		if e.Status == storage.EnvironmentActive {
			out = append(out, e)
		}
	}
	return out
}

// EnvironmentLabels maps every environment's id, retired ones included, to
// its label, for showing a stored id.
func EnvironmentLabels(all []*storage.Environment) map[string]string {
	out := map[string]string{}
	for _, e := range all {
		out[e.ID] = e.Label
	}
	return out
}

// EnvironmentRef is the environment a stored row names, as a view shows it
// (connections, rules, whitelist entries, scopes, executions): resolved from
// every environment, so a retired one keeps its label and says so in Status
// (active or retired; "unknown" only if the id has no row, which the
// database's foreign keys rule out).
type EnvironmentRef struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"`
}

// EnvironmentIndex maps ids to environments, retired ones included. A nil
// index resolves nothing (Ref gives nil): the audit images use it, holding
// the id alone.
type EnvironmentIndex map[string]*storage.Environment

// EnvironmentIndexOf indexes a list of environments.
func EnvironmentIndexOf(all []*storage.Environment) EnvironmentIndex {
	x := EnvironmentIndex{}
	for _, e := range all {
		x[e.ID] = e
	}
	return x
}

// Ref is the reference to show for an id; nil for none, and for a nil index.
func (x EnvironmentIndex) Ref(id string) *EnvironmentRef {
	if id == "" || x == nil {
		return nil
	}
	if e := x[id]; e != nil {
		return &EnvironmentRef{ID: e.ID, Label: e.Label, Status: e.Status}
	}
	return &EnvironmentRef{ID: id, Label: id, Status: "unknown"}
}

// EnvironmentRefs is the references to show for a list (D143): nil for nil
// (every environment), an empty non-nil slice for a listed row with no ids.
func EnvironmentRefs(ids []string, x EnvironmentIndex) []EnvironmentRef {
	if ids == nil {
		return nil
	}
	out := make([]EnvironmentRef, 0, len(ids))
	for _, id := range ids {
		if r := x.Ref(id); r != nil {
			out = append(out, *r)
		} else {
			out = append(out, EnvironmentRef{ID: id, Label: id, Status: "unknown"})
		}
	}
	return out
}

// viewEnvironment is the one environment a view shows for a row's list.
//
// Views carry one environment until they show lists. A row whose
// list one id cannot show (two or more, or a hand-made listed row with no
// ids) is refused with an error naming the row, never shown as every
// environment (storage.OneEnvironment).
func viewEnvironment(kind, id string, ids []string) (string, error) {
	env, ok := storage.OneEnvironment(ids)
	if !ok {
		return "", fmt.Errorf("%s %s lists the environments %q, which this view cannot show yet", kind, id, ids)
	}
	return env, nil
}

// envIndexTx reads every environment in tx.
func envIndexTx(tx storage.Tx) (EnvironmentIndex, error) {
	all, err := tx.Platform().PlatformEnvironments()
	if err != nil {
		return nil, err
	}
	return EnvironmentIndexOf(all), nil
}

// envIndex reads every environment once per request.
func (a *API) envIndex(req *request) (EnvironmentIndex, error) {
	if req.envs != nil {
		return req.envs, nil
	}
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		var err error
		req.envs, err = envIndexTx(tx)
		return err
	})
	return req.envs, err
}

// labelIsAnID reports whether a label is, case aside, the id of an
// environment in all (retired ones too): a label may not be one, so an id a
// person types never means two environments (D83).
func labelIsAnID(all []*storage.Environment, label string) *storage.Environment {
	for _, e := range all {
		if strings.EqualFold(e.ID, label) {
			return e
		}
	}
	return nil
}

// labelTaken returns the active environment other than id whose label is
// label, case aside, or nil.
func labelTaken(all []*storage.Environment, label, id string) *storage.Environment {
	for _, e := range all {
		if e.ID != id && e.Status == storage.EnvironmentActive && policy.SameEnvironmentLabel(e.Label, label) {
			return e
		}
	}
	return nil
}

// newEnvironmentID draws ids until one no environment has as its id, and
// none (nor the new one, label) has as its label, case aside: an id a person
// types must name one environment (D83). Ten random characters of 36 make a
// collision unlikely; the bound keeps a broken random source from looping
// forever.
func newEnvironmentID(p storage.PlatformScope, all []*storage.Environment, label string) (string, error) {
	for i := 0; i < 16; i++ {
		id, err := rawEnvironmentID()
		if err != nil {
			return "", err
		}
		if strings.EqualFold(id, label) {
			continue
		}
		clash := false
		for _, e := range all {
			clash = clash || strings.EqualFold(e.Label, id)
		}
		if clash {
			continue
		}
		_, err = p.GetEnvironment(id)
		if errors.Is(err, storage.ErrNotFound) {
			return id, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("no free environment id was found")
}

// rawEnvironmentID draws one random id; a test replaces it to force a
// collision.
var rawEnvironmentID = policy.NewEnvironmentID

// idLabelProblem is the error for a label that is an environment's id.
func idLabelProblem(e *storage.Environment, label string) *apiError {
	return errf(http.StatusUnprocessableEntity, "invalid_label", "the label %q is the id of the environment %s; a label may not be an environment's id, so that an id always names one environment", label, EnvironmentText(e))
}

// insertEnvironment inserts e at the end of the list, with an
// environment.create event, inside tx. e.ID is drawn when empty (a bundle
// import gives the bundle's id, which must be free). The label must be
// checked already.
func insertEnvironment(tx storage.Tx, req *request, e *storage.Environment, reason string) error {
	p := tx.Platform()
	all, err := p.PlatformEnvironments()
	if err != nil {
		return err
	}
	if other := labelTaken(all, e.Label, e.ID); other != nil {
		return errf(http.StatusConflict, "label_taken", "the environment %s already has the label %q; labels are unique among active environments, case aside", EnvironmentText(other), e.Label)
	}
	if other := labelIsAnID(all, e.Label); other != nil {
		return idLabelProblem(other, e.Label)
	}
	if e.ID == "" {
		if e.ID, err = newEnvironmentID(p, all, e.Label); err != nil {
			return err
		}
	}
	max := 0
	for _, x := range all {
		if x.ID == e.ID {
			return errf(http.StatusConflict, "environment_exists", "an environment with the id %s exists (%s)", e.ID, x.Status)
		}
		if x.Position > max {
			max = x.Position
		}
	}
	e.TenantID, e.Position, e.Status, e.RetiredAt = "", max+1, storage.EnvironmentActive, nil
	if err := p.InsertEnvironment(e); errors.Is(err, storage.ErrConflict) {
		return errf(http.StatusConflict, "label_taken", "an active environment already has the label %q", e.Label)
	} else if err != nil {
		return err
	}
	return p.AppendAudit(audit(req, storage.ActionEnvironmentCreate, "environment", e.ID, nil, e, reason))
}

// EnvironmentList is GET /environments.
type EnvironmentList struct {
	Items []EnvironmentView `json:"items"`
}

func (a *API) listEnvironments(req *request) (int, any, error) {
	q, err := params(req, "status")
	if err != nil {
		return 0, nil, err
	}
	status := q.Get("status")
	switch status {
	case "", storage.EnvironmentActive, storage.EnvironmentRetired:
	default:
		return 0, nil, errf(http.StatusBadRequest, "invalid_parameter", "status is active or retired")
	}
	out := EnvironmentList{Items: []EnvironmentView{}}
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		all, err := tx.Platform().PlatformEnvironments()
		for _, e := range all {
			if status == "" || e.Status == status {
				out.Items = append(out.Items, environmentView(e))
			}
		}
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// environmentCreateBody is POST /environments.
type environmentCreateBody struct {
	Label        *string `json:"label"`
	Description  string  `json:"description"`
	IsProduction bool    `json:"is_production"`
	Reason       string  `json:"reason"`
}

func (a *API) createEnvironment(req *request) (int, any, error) {
	var b environmentCreateBody
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	if b.Label == nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "label is the environment's name, 1 to 64 characters")
	}
	label, err := policy.CheckEnvironmentLabel(*b.Label)
	if err != nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_label", "%v", err)
	}
	desc, err := policy.CheckEnvironmentDescription(b.Description)
	if err != nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_description", "%v", err)
	}
	e := &storage.Environment{Label: label, Description: desc, IsProduction: b.IsProduction}
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		return insertEnvironment(tx, req, e, b.Reason)
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, environmentView(e), nil
}

// environmentChange is the body of the change routes: the field the route
// changes, and the reason.
type environmentChange struct {
	Label        *string `json:"label"`
	Description  *string `json:"description"`
	IsProduction *bool   `json:"is_production"`
	Position     *int    `json:"position"`
	Reason       string  `json:"reason"`
}

// changeEnvironment runs one change route: it reads the body, loads the
// environment in a write transaction, refuses a retired one, lets apply
// change a copy (apply returns false when nothing changed), writes it and
// the audit event.
func (a *API) changeEnvironment(req *request, field, action string, apply func(tx storage.Tx, all []*storage.Environment, e *storage.Environment, b *environmentChange) (bool, error)) (int, any, error) {
	return a.changeEnvironmentWith(req, field, action, apply, nil)
}

// changeEnvironmentWith is changeEnvironment whose audit after image is
// afterImage's, when given, instead of the row.
func (a *API) changeEnvironmentWith(req *request, field, action string, apply func(tx storage.Tx, all []*storage.Environment, e *storage.Environment, b *environmentChange) (bool, error), afterImage func(next *storage.Environment) any) (int, any, error) {
	var b environmentChange
	if err := decode(req, &b); err != nil {
		return 0, nil, err
	}
	if err := checkReason(b.Reason); err != nil {
		return 0, nil, err
	}
	given := map[string]bool{"label": b.Label != nil, "description": b.Description != nil, "is_production": b.IsProduction != nil, "position": b.Position != nil}
	for name, ok := range given {
		if ok && name != field {
			return 0, nil, errf(http.StatusBadRequest, "invalid_body", "this route changes %s only; %s is changed by its own route", field, name)
		}
	}
	if field != "" && !given[field] {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "%s is required", field)
	}
	var out *storage.Environment
	err := a.db.Write(req.ctx, func(tx storage.Tx) error {
		p := tx.Platform()
		all, err := p.PlatformEnvironments()
		if err != nil {
			return err
		}
		var cur *storage.Environment
		for _, e := range all {
			if e.ID == req.params["environment_id"] {
				cur = e
			}
		}
		if cur == nil {
			return errf(http.StatusNotFound, "environment_not_found", "no environment with that id; the routes under /environments/{id} take the id, not the label")
		}
		if cur.Status != storage.EnvironmentActive {
			return errf(http.StatusConflict, "environment_retired", "the environment %s is retired: a retired environment is never changed", EnvironmentText(cur))
		}
		before := *cur
		next := *cur
		changed, err := apply(tx, all, &next, &b)
		if err != nil {
			return err
		}
		if !changed {
			return errf(http.StatusConflict, "unchanged", "the environment %s already is as asked; nothing was changed", EnvironmentText(cur))
		}
		if err := p.UpdateEnvironment(&next); errors.Is(err, storage.ErrConflict) {
			return errf(http.StatusConflict, "label_taken", "an active environment already has the label %q", next.Label)
		} else if err != nil {
			return err
		}
		var after any = next
		if afterImage != nil {
			after = afterImage(&next)
		}
		if err := p.AppendAudit(audit(req, action, "environment", next.ID, before, after, b.Reason)); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, environmentView(out), nil
}

func (a *API) labelEnvironment(req *request) (int, any, error) {
	return a.changeEnvironment(req, "label", storage.ActionEnvironmentLabel, func(_ storage.Tx, all []*storage.Environment, e *storage.Environment, b *environmentChange) (bool, error) {
		label, err := policy.CheckEnvironmentLabel(*b.Label)
		if err != nil {
			return false, errf(http.StatusUnprocessableEntity, "invalid_label", "%v", err)
		}
		if label == e.Label {
			return false, nil
		}
		if other := labelIsAnID(all, label); other != nil {
			return false, idLabelProblem(other, label)
		}
		if other := labelTaken(all, label, e.ID); other != nil {
			return false, errf(http.StatusConflict, "label_taken", "the environment %s already has the label %q; labels are unique among active environments, case aside", EnvironmentText(other), label)
		}
		e.Label = label
		return true, nil
	})
}

func (a *API) describeEnvironment(req *request) (int, any, error) {
	return a.changeEnvironment(req, "description", storage.ActionEnvironmentDescribe, func(_ storage.Tx, _ []*storage.Environment, e *storage.Environment, b *environmentChange) (bool, error) {
		desc, err := policy.CheckEnvironmentDescription(*b.Description)
		if err != nil {
			return false, errf(http.StatusUnprocessableEntity, "invalid_description", "%v", err)
		}
		if desc == e.Description {
			return false, nil
		}
		e.Description = desc
		return true, nil
	})
}

func (a *API) setEnvironmentProduction(req *request) (int, any, error) {
	return a.changeEnvironment(req, "is_production", storage.ActionEnvironmentProduction, func(_ storage.Tx, _ []*storage.Environment, e *storage.Environment, b *environmentChange) (bool, error) {
		if *b.IsProduction == e.IsProduction {
			return false, nil
		}
		e.IsProduction = *b.IsProduction
		return true, nil
	})
}

// moveEnvironment puts an active environment at a 1-based position among the
// active ones, and numbers them all 1, 2, 3 in the new order. Retired ones
// keep their numbers and are listed after the active ones.
func (a *API) moveEnvironment(req *request) (int, any, error) {
	// The after image records the whole new order: the other environments
	// are renumbered without events of their own.
	type place struct {
		ID       string `json:"id"`
		Label    string `json:"label"`
		Position int    `json:"position"`
	}
	var newOrder []place
	after := func(next *storage.Environment) any {
		return map[string]any{"environment": next, "order": newOrder}
	}
	return a.changeEnvironmentWith(req, "position", storage.ActionEnvironmentMove, func(tx storage.Tx, all []*storage.Environment, e *storage.Environment, b *environmentChange) (bool, error) {
		active := activeEnvironments(all)
		to := *b.Position
		if to < 1 || to > len(active) {
			return false, errf(http.StatusUnprocessableEntity, "invalid_position", "position is from 1 to %d, the number of active environments", len(active))
		}
		order := make([]*storage.Environment, 0, len(active))
		from := 0
		for i, x := range active {
			if x.ID == e.ID {
				from = i + 1
				continue
			}
			order = append(order, x)
		}
		if from == to {
			return false, nil
		}
		order = append(order[:to-1], append([]*storage.Environment{e}, order[to-1:]...)...)
		p := tx.Platform()
		for i, x := range order {
			newOrder = append(newOrder, place{ID: x.ID, Label: x.Label, Position: i + 1})
			if x.ID == e.ID {
				e.Position = i + 1
				continue
			}
			if x.Position != i+1 {
				y := *x
				y.Position = i + 1
				if err := p.UpdateEnvironment(&y); err != nil {
					return false, err
				}
			}
		}
		return true, nil
	}, after)
}

// retireEnvironment retires an environment nothing uses now (409
// environment_in_use otherwise, naming counts per kind and tenants only).
func (a *API) retireEnvironment(req *request) (int, any, error) {
	return a.changeEnvironment(req, "", storage.ActionEnvironmentRetire, func(tx storage.Tx, _ []*storage.Environment, e *storage.Environment, _ *environmentChange) (bool, error) {
		use, err := tx.Platform().EnvironmentUse(e.ID, req.now)
		if err != nil {
			return false, err
		}
		if use.InUse() {
			return false, errf(http.StatusConflict, "environment_in_use", "the environment %s is in use: %s; retire it once nothing uses it", EnvironmentText(e), useText(use))
		}
		at := req.now
		e.Status, e.RetiredAt = storage.EnvironmentRetired, &at
		return true, nil
	})
}

// useText says what uses an environment: counts per kind and the tenants'
// names, never a row's content.
func useText(u *storage.EnvironmentUse) string {
	var parts []string
	add := func(n int, one, many string, tenants []string) {
		if n == 0 {
			return
		}
		what := many
		if n == 1 {
			what = one
		}
		names := make([]string, 0, len(tenants))
		for _, t := range tenants {
			if t == "" {
				t = "the platform"
			} else {
				t = "tenant " + t
			}
			names = append(names, t)
		}
		sort.Strings(names)
		parts = append(parts, fmt.Sprintf("%d %s (%s)", n, what, strings.Join(names, ", ")))
	}
	add(u.Connections, "active connection", "active connections", u.ConnectionTenants)
	add(u.Rules, "rule in a current policy version", "rules in current policy versions", u.RuleTenants)
	add(u.WhitelistEntries, "whitelist entry in a current policy version", "whitelist entries in current policy versions", u.WhitelistTenants)
	add(u.Scopes, "scope that is neither revoked nor expired", "scopes that are neither revoked nor expired", u.ScopeTenants)
	return strings.Join(parts, ", ")
}
