package policy

import (
	"slices"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Environment lists (D143) and the command switch per environment (D142).
//
// A rule, a whitelist entry or a scope names a list of environments: nil
// for every environment, else the ids it holds. A non-nil empty list is a
// listed row with no ids, which only a hand-made row can be (the admin API,
// the bundle and storage.WriteVersion refuse one). It fails closed, as a
// version range that cannot be evaluated does: a deny rule matches every
// request, an allow rule and a whitelist entry match none, and a scope
// allows nothing.

// InEnvironments reports whether a request in environment envID ("" for
// none) is inside a list: every request for nil, else only a listed id. A
// listed row with no ids holds no request.
func InEnvironments(list []string, envID string) bool {
	if list == nil {
		return true
	}
	return slices.Contains(list, envID)
}

// EnvironmentsMeet reports whether two lists can hold a request in a common
// environment: nil meets every list but a listed one with no ids, which
// meets nothing.
func EnvironmentsMeet(a, b []string) bool {
	if (a != nil && len(a) == 0) || (b != nil && len(b) == 0) {
		return false
	}
	if a == nil || b == nil {
		return true
	}
	for _, id := range a {
		if slices.Contains(b, id) {
			return true
		}
	}
	return false
}

// EnvironmentsCover reports whether every request environment inner holds
// is also in outer: outer nil covers everything; inner nil (every
// environment) is covered only by nil.
func EnvironmentsCover(outer, inner []string) bool {
	if outer == nil {
		return true
	}
	if inner == nil {
		return false
	}
	for _, id := range inner {
		if !slices.Contains(outer, id) {
			return false
		}
	}
	return true
}

// IntersectEnvironments is the environments every listed one of lists
// holds, in the order of the first listed one: nil when none of them is
// listed (no restriction), and a non-nil empty list when they have none in
// common, which allows nothing.
func IntersectEnvironments(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		if l == nil {
			continue
		}
		if out == nil {
			out = append([]string{}, l...)
			continue
		}
		out = slices.DeleteFunc(out, func(id string) bool { return !slices.Contains(l, id) })
	}
	return out
}

// Which row decided a command's switch, as CommandSwitch gives it and the
// simulator shows it (command_setting.row).
const (
	SwitchEnvironment = "environment" // the row for the request's environment
	SwitchEvery       = "every"       // the row that covers every environment
	SwitchNone        = "none"        // no row: the command is disabled
)

// CommandSwitch decides a tenant's switch for one command (D142) from its
// rows (every row of the command, any environment): the row for envID when
// the request has an environment and such a row exists, otherwise the row
// that covers every environment, otherwise disabled. Specific wins over
// general. A request with no environment (a pack without environments, or
// a connection with none) sees only the every-environment row. decidedBy
// is SwitchEnvironment, SwitchEvery or SwitchNone.
//
// The switch is not the whole of a command's usability: the command's
// review state is checked after it, whatever row decided.
func CommandSwitch(rows []*storage.CommandSetting, envID string) (enabled bool, decidedBy string) {
	var every *storage.CommandSetting
	for _, r := range rows {
		switch {
		case r == nil:
		case r.EnvironmentID == "":
			if every == nil {
				every = r
			}
		case envID != "" && r.EnvironmentID == envID:
			return r.Enabled, SwitchEnvironment
		}
	}
	if every != nil {
		return every.Enabled, SwitchEvery
	}
	return false, SwitchNone
}
