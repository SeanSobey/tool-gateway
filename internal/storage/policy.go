package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/ids"
)

// PolicySet is the whole content of one policy version.
type PolicySet struct {
	Policy    *Policy
	Version   *PolicyVersion
	Rules     []*Rule
	Whitelist []*WhitelistEntry
}

// CurrentSet reads the owner's policy and its current version's rules and
// whitelist. It returns ErrNotFound when the owner has no policy.
func CurrentSet(ps PolicyStore) (*PolicySet, error) {
	pol, err := ps.GetPolicy()
	if err != nil {
		return nil, err
	}
	if pol.CurrentVersionID == "" {
		return &PolicySet{Policy: pol}, nil
	}
	v, err := ps.GetPolicyVersion(pol.CurrentVersionID)
	if err != nil {
		return nil, err
	}
	return VersionSet(ps, pol, v)
}

// VersionSet reads the rules and whitelist of one version.
func VersionSet(ps PolicyStore, pol *Policy, v *PolicyVersion) (*PolicySet, error) {
	rules, err := ps.ListRules(v.ID)
	if err != nil {
		return nil, err
	}
	wl, err := ps.ListWhitelist(v.ID)
	if err != nil {
		return nil, err
	}
	return &PolicySet{Policy: pol, Version: v, Rules: rules, Whitelist: wl}, nil
}

// WriteVersion makes a new version of the owner's policy that holds exactly
// rules and entries, in that order, and makes it current. Every row is
// written anew, with a new id and positions 1, 2, 3: nothing is edited in
// place. When the owner has no policy yet, one named name is created first
// and created is true. The version number is one more than the highest so
// far, so a version made after a rollback never reuses a number.
//
// A rule or entry with a non-nil EnvironmentIDs is written as listed
// (migration 0010): its environments as rows of rule_environment or
// whitelist_entry_environment beside it, the legacy environment_id
// column left null. A non-nil empty list is ErrNoEnvironments, refused
// before anything is written; an id listed twice is ErrConflict and an
// unknown one a foreign key error, both from the store (the caller's
// transaction then writes nothing).
func WriteVersion(ps PolicyStore, name, authorID, reason string, now time.Time, rules []*Rule, entries []*WhitelistEntry) (pol *Policy, v *PolicyVersion, created bool, err error) {
	for _, r := range rules {
		if r.EnvironmentIDs != nil && len(r.EnvironmentIDs) == 0 {
			return nil, nil, false, fmt.Errorf("rule %s %s: %w", r.PackID, r.CommandPattern, ErrNoEnvironments)
		}
	}
	for _, e := range entries {
		if e.EnvironmentIDs != nil && len(e.EnvironmentIDs) == 0 {
			return nil, nil, false, fmt.Errorf("whitelist entry %s %s: %w", e.PackID, e.Pattern, ErrNoEnvironments)
		}
	}
	pol, err = ps.GetPolicy()
	if errors.Is(err, ErrNotFound) {
		pol = &Policy{ID: ids.New(), Name: name, CreatedAt: now}
		if err = ps.InsertPolicy(pol); err != nil {
			return nil, nil, false, err
		}
		created = true
	} else if err != nil {
		return nil, nil, false, err
	}
	versions, err := ps.ListPolicyVersions(pol.ID)
	if err != nil {
		return nil, nil, false, err
	}
	number := 1
	if len(versions) > 0 {
		number = versions[0].Number + 1
	}
	v = &PolicyVersion{ID: ids.New(), PolicyID: pol.ID, Number: number, AuthorPersonID: authorID, Reason: reason, CreatedAt: now}
	if err = ps.InsertPolicyVersion(v); err != nil {
		return nil, nil, false, err
	}
	for i, r := range rules {
		c := *r
		c.ID, c.PolicyVersionID, c.TenantID, c.Position = ids.New(), v.ID, "", i+1
		c.EnvironmentIDs = copyList(r.EnvironmentIDs)
		if len(c.ArgumentConstraints) == 0 {
			c.ArgumentConstraints = json.RawMessage("{}")
		}
		if len(c.Limits) == 0 {
			c.Limits = json.RawMessage("{}")
		}
		if err = ps.InsertRule(&c); err != nil {
			return nil, nil, false, err
		}
	}
	for i, e := range entries {
		c := *e
		c.ID, c.PolicyVersionID, c.TenantID, c.Position = ids.New(), v.ID, "", i+1
		c.EnvironmentIDs = copyList(e.EnvironmentIDs)
		if err = ps.InsertWhitelistEntry(&c); err != nil {
			return nil, nil, false, err
		}
	}
	if err = ps.SetCurrentVersion(pol.ID, v.ID); err != nil {
		return nil, nil, false, err
	}
	pol.CurrentVersionID = v.ID
	pol.TenantID = ps.Owner()
	v.TenantID = ps.Owner()
	return pol, v, created, nil
}

// copyList copies an environment list, keeping nil nil and empty empty.
func copyList(ids []string) []string {
	if ids == nil {
		return nil
	}
	return append([]string{}, ids...)
}

// SameEnvironments reports whether two environment lists name the same set
// of environments, order aside. nil (every environment) equals only nil,
// so a listed row is never the same as an unlisted one.
func SameEnvironments(a, b []string) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	set := map[string]bool{}
	for _, id := range a {
		set[id] = true
	}
	other := map[string]bool{}
	for _, id := range b {
		if !set[id] {
			return false
		}
		other[id] = true
	}
	return len(other) == len(set)
}

// EnvironmentList is the environment list for at most one environment id:
// nil (every environment) for "", else a list of one.
//
// A bridge for the admin API, bundle and onboarding callers that
// still take one environment (moved evaluation, scopes and the
// switch to lists); they move to lists and this goes.
func EnvironmentList(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}

// OneEnvironment is the one environment a list names, for a caller that can
// show or carry only one: ("", true) for nil (every environment), (id,
// true) for a list of one. ok is false for a listed row with no ids (only a
// hand-made row) and for a list of two or more: one id would read as every
// environment, or as fewer than the row holds, so the caller refuses,
// naming the row, rather than fail open.
//
// A bridge for the admin views, the bundle and the core's caller
// views, which carry one environment give them lists;
// evaluation, scopes and the switch read lists. Then this goes.
func OneEnvironment(ids []string) (id string, ok bool) {
	switch {
	case ids == nil:
		return "", true
	case len(ids) == 1:
		return ids[0], true
	}
	return "", false
}
