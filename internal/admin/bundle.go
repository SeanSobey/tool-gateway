package admin

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/SeanSobey/tool-gateway/internal/ids"
	"github.com/SeanSobey/tool-gateway/internal/policy"
	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Team policy bundles (decisions D77 and D79; the format
// is internal/policy/bundle.go), with environments and the personal file
// (D81 to D83).
//
//   - GET .../policy/export writes the tenant's current policy version, its
//     profiles, its enabled commands, its active connections (name, pack
//     and environment only) and every active environment (id, label,
//     production flag, description: the team's list, D83) as a tg-team-policy/v1 bundle, with the
//     text's sha256. Rules for one person are left out and counted.
//   - POST .../policy/import-plan reads a bundle's text, and optionally a
//     personal file's (local), and says what an import would do: the
//     environments to create, rules and whitelist entries added and removed
//     against the current version, profiles to create, commands to enable
//     and those refused, connections the bundle wants that are missing here,
//     packs that differ, and a warning per allow rule the platform's ceiling
//     makes inert. Every added line says whether it comes from the team
//     file or the personal one. It writes nothing.
//   - POST .../policy/import does it, all or nothing in one write
//     transaction, and must carry the sha256 the plan returned for each
//     text.
//
// Replace only (D79): an import writes one new policy version holding
// exactly the bundle's rules and entries, then the personal file's; every
// current rule and read entry neither holds is dropped, which the plan
// lists. Write whitelist entries (D146) are the exception: a bundle never
// carries one, so bundles do not manage them, and every write entry of the
// current version is carried into the new version unchanged (the plan's
// write_kept). Approval rules (D153) likewise: a bundle never carries one,
// an export leaves them out (approval_rules_skipped), and every approval
// rule of the current version is carried into the new version unchanged,
// after the files' rules (the plan's rules.approval_kept).
// Command switches are not replaced: the files' commands are enabled through
// switchCommand (reads only; a refusal is reported per command and the rest
// go on), and commands enabled here that neither lists stay enabled. The
// tenant is the one in the path: a bundle never names one. Tenant
// administrators only; an import that creates an environment needs a
// platform administrator too (in local mode the caller is both).
//
// The personal file (D83) is the member's own policy on their own core: the
// same format and checks, adding rules (deny rules too), whitelist entries,
// profiles and enabled commands after the team's; its subjects may name the
// team file's profiles. It removes and changes nothing of the team's: a
// profile it lists may not share a team profile's name; a rule, entry or
// command the team file has already is left out and shown as skipped
// ("already in the team file"), while a repeat within the personal file is
// refused as in any file. It lists no wanted connections: those are the
// team's.

// maxBundleBody caps the body of the import routes: room for the largest
// two texts (a bundle and a personal file) once each is escaped as a JSON
// string, and the other fields. A bundle holds no control character but the
// line break, so a character escapes to at most six bytes: Go's
// encoding/json, which tg's client uses, writes "<", ">" and "&" (version
// ranges hold the first two) as a six-byte \u escape. 16 KiB is for the
// hashes, the reason and the keys. ParseBundle still caps each decoded text
// at MaxBundleBytes.
const maxBundleBody = 2*6*policy.MaxBundleBytes + 16<<10

// Command actions in a plan, and after an import.
const (
	bundleEnable         = "enable"          // plan: will be switched on
	bundleEnabled        = "enabled"         // import: switched on now
	bundleAlreadyEnabled = "already_enabled" // on already
	bundleRefused        = "refused"         // cannot be enabled: code and message say why
	bundleSkipped        = "skipped"         // a personal file's command the team file lists (D83)
)

// alreadyInTeam says why a personal file's line is skipped.
const alreadyInTeam = "already in the team file"

// Where an added line of a plan comes from.
const (
	sourceTeam  = "team"
	sourceLocal = "local"
)

// Environment actions in a plan.
const (
	envExists = "exists" // here and active: nothing to do
	envCreate = "create" // missing here: the import creates it
	// envNeedsAdmin is missing here, and the caller is not a platform
	// administrator, who alone may create one: the import is refused.
	envNeedsAdmin = "needs_platform_admin"
)

// BundleExportView is GET .../policy/export: the bundle's text and its hash.
type BundleExportView struct {
	Bundle  string `json:"bundle"`
	SHA256  string `json:"sha256"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	// PersonRulesSkipped counts the rules for one person left out: person
	// ids belong to one core.
	PersonRulesSkipped int `json:"person_rules_skipped"`
	// WriteEntriesSkipped counts the write whitelist entries left out
	// (D146): a bundle never carries one.
	WriteEntriesSkipped int `json:"write_entries_skipped"`
	// WriteSwitchesSkipped counts the enabled write commands left out
	// (D146): a bundle never enables a write, so each core's administrator
	// enables one there, with a reason.
	WriteSwitchesSkipped int `json:"write_switches_skipped"`
	// ApprovalRulesSkipped counts the tenant's approval rules left out
	// (D153): a bundle never carries one, and an import keeps each core's
	// own.
	ApprovalRulesSkipped int `json:"approval_rules_skipped"`
}

// bundleBody is the body of import-plan. SHA256 is optional: when given, it
// must be the text's; LocalSHA256 likewise for the personal file.
type bundleBody struct {
	Bundle      string `json:"bundle"`
	SHA256      string `json:"sha256"`
	Local       string `json:"local"`
	LocalSHA256 string `json:"local_sha256"`
}

// importBody is the body of import: the text, the hash and the base
// version the plan returned for it, the personal file's text and hash when
// one was planned, and the person's reason.
type importBody struct {
	Bundle      string `json:"bundle"`
	SHA256      string `json:"sha256"`
	Local       string `json:"local"`
	LocalSHA256 string `json:"local_sha256"`
	// ExpectVersion is the plan's base_version: the number of the tenant's
	// current policy version when it was planned, 0 for none.
	ExpectVersion *int   `json:"expect_version"`
	Reason        string `json:"reason"`
}

// BundleTenantView names the tenant a plan or an import is for.
type BundleTenantView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// BundleHeaderView is the bundle's name, version and note.
type BundleHeaderView struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	Note    string `json:"note"`
}

// BundlePlanRule is a rule as a bundle writes it; ID is the rule's id for
// one of the current version (a removed rule), null for the files'. Source
// is team or local for an added rule, null for a removed one.
type BundlePlanRule struct {
	ID     *string `json:"id"`
	Source *string `json:"source"`
	// Message says why a line is skipped ("already in the team file");
	// null otherwise.
	Message *string `json:"message"`
	policy.BundleRule
}

// BundlePlanEntry is a whitelist entry as a bundle writes it; ID and
// Source as for BundlePlanRule.
type BundlePlanEntry struct {
	ID      *string `json:"id"`
	Source  *string `json:"source"`
	Message *string `json:"message"`
	policy.BundleEntry
}

// BundleRuleDiff compares the files' rules with the current version's.
type BundleRuleDiff struct {
	Added   []BundlePlanRule `json:"added"`
	Removed []BundlePlanRule `json:"removed"`
	// Kept counts the rules both hold.
	Kept int `json:"kept"`
	// PersonRulesRemoved counts the removed rules for one person, which a
	// bundle never holds.
	PersonRulesRemoved int `json:"person_rules_removed"`
	// Skipped are the personal file's rules the team file has already
	// (D83): left out, never refused.
	Skipped []BundlePlanRule `json:"skipped"`
	// ApprovalKept are the current version's approval rules (D153), which
	// the import carries into the new version unchanged, after the files'
	// rules: a bundle never carries one, so bundles do not manage them.
	// Never in Removed or Kept.
	ApprovalKept []BundlePlanRule `json:"approval_kept"`
}

// approvalKeptMessage says why an approval rule is kept by an import.
const approvalKeptMessage = "kept: approval rules are not managed by bundles"

// BundleEntryDiff compares the files' whitelist with the current one.
type BundleEntryDiff struct {
	Added   []BundlePlanEntry `json:"added"`
	Removed []BundlePlanEntry `json:"removed"`
	Kept    int               `json:"kept"`
	// Skipped are the personal file's entries the team file has already.
	Skipped []BundlePlanEntry `json:"skipped"`
	// WriteKept are the current version's write entries (D146), which the
	// import carries into the new version unchanged: a bundle never carries
	// one, so bundles do not manage them. Never in Removed or Kept.
	WriteKept []BundlePlanEntry `json:"write_kept"`
}

// writeKeptMessage says why a write entry is kept by an import.
const writeKeptMessage = "kept: write entries are not managed by bundles"

// BundleEnvironmentPlan is one of the files' environments (D83).
type BundleEnvironmentPlan struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Production  bool   `json:"production"`
	Description string `json:"description"`
	Source      string `json:"source"`
	// Action is exists (here and active), create (the import creates it,
	// with this id, label, description and flag, at the end of the list) or
	// needs_platform_admin (missing, and only a platform administrator may
	// create it: the import is refused).
	Action string `json:"action"`
	// For an environment this core has (exists), ID, Label, Production and
	// Description are this core's, and LabelDiffers and ProductionDiffers
	// say where the file differs (both values); an import changes neither.
	// Null when they agree, and for an environment the import creates.
	LabelDiffers      *BundleLabelDiff      `json:"label_differs"`
	ProductionDiffers *BundleProductionDiff `json:"production_differs"`
	Message           *string               `json:"message"`
}

// BundleLabelDiff is an environment's label here and in the file.
type BundleLabelDiff struct {
	Here string `json:"here"`
	File string `json:"file"`
}

// BundleProductionDiff is an environment's production flag here and in
// the file.
type BundleProductionDiff struct {
	Here bool `json:"here"`
	File bool `json:"file"`
}

// BundleProfilePlan is one of the files' profiles.
type BundleProfilePlan struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Source      string `json:"source"`
	// Action is create, or exists (matched by name; never changed).
	Action string `json:"action"`
	// Differences says how an existing profile differs from the bundle's,
	// which an import does not change.
	Differences []string `json:"differences"`
}

// BundleCommandPlan is one of the files' commands.
type BundleCommandPlan struct {
	PackID string `json:"pack_id"`
	Path   string `json:"path"`
	Source string `json:"source"`
	// Action is enable (plan), enabled (import), already_enabled, refused,
	// or skipped (a personal file's command the team file lists: message
	// "already in the team file").
	Action  string  `json:"action"`
	Code    *string `json:"code"`
	Message *string `json:"message"`
}

// BundleConnectionPlan is one of the connections the bundle wants.
// Environment is the environment's label (this core's when it has it, the
// bundle's otherwise), EnvironmentID its id.
type BundleConnectionPlan struct {
	Name          string  `json:"name"`
	PackID        string  `json:"pack_id"`
	Environment   *string `json:"environment"`
	EnvironmentID *string `json:"environment_id"`
	Note          string  `json:"note"`
	// State is exists, disabled, differs (a connection of that name for
	// another pack or environment) or missing. An import creates none.
	State   string  `json:"state"`
	Message *string `json:"message"`
}

// BundlePackPlan compares a pack the bundle's header names with this
// core's.
type BundlePackPlan struct {
	PackID string  `json:"pack_id"`
	Bundle string  `json:"bundle"`
	Local  *string `json:"local"`
	// State is same, differs or missing (not loaded here).
	State string `json:"state"`
}

// BundleWarning is a warning about one of the files' rules.
type BundleWarning struct {
	// Rule is the rule's index in its file, Source the file.
	Rule    int    `json:"rule"`
	Source  string `json:"source"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// BundlePlanView is what an import of a bundle would do, or did.
type BundlePlanView struct {
	Tenant BundleTenantView `json:"tenant"`
	Bundle BundleHeaderView `json:"bundle"`
	SHA256 string           `json:"sha256"`
	// Local is the personal file's header, and LocalSHA256 its text's hash,
	// when one was given; null otherwise.
	Local       *BundleHeaderView `json:"local"`
	LocalSHA256 *string           `json:"local_sha256"`
	// BaseVersion is the number of the tenant's current policy version, the
	// one the import replaces; 0 when it has none. An import must carry it as
	// expect_version.
	BaseVersion  int                     `json:"base_version"`
	Environments []BundleEnvironmentPlan `json:"environments"`
	Rules        BundleRuleDiff          `json:"rules"`
	Whitelist    BundleEntryDiff         `json:"whitelist"`
	Profiles     []BundleProfilePlan     `json:"profiles"`
	Commands     []BundleCommandPlan     `json:"commands"`
	// CommandsLeftEnabled are commands enabled here that the files do not
	// list: an import leaves them enabled.
	CommandsLeftEnabled []policy.BundleCommand `json:"commands_left_enabled"`
	ConnectionsWanted   []BundleConnectionPlan `json:"connections_wanted"`
	Packs               []BundlePackPlan       `json:"packs"`
	Warnings            []BundleWarning        `json:"warnings"`
}

// BundleImportView is POST .../policy/import: what was done, and the new
// current version.
type BundleImportView struct {
	Plan   BundlePlanView   `json:"plan"`
	Policy PolicyDetailView `json:"policy"`
}

// bundleNames maps the ids a policy version holds to the names a bundle
// writes.
type bundleNames struct {
	profiles map[string]string // profile id to name
	envs     map[string]string // environment id to label
}

// envRef writes an environment id as a bundle does; ok is false when the id
// is not in names (the id is written as its label too).
func (n bundleNames) envRef(id string) (*policy.BundleEnvRef, bool) {
	if id == "" {
		return nil, true
	}
	if label, found := n.envs[id]; found {
		return &policy.BundleEnvRef{ID: id, Label: label}, true
	}
	return &policy.BundleEnvRef{ID: id, Label: id}, false
}

// localRule is a file's rule as a plan shows it: its environment by this
// core's label (the one it will be created with when it is new), never the
// file's (D83).
func localRule(br policy.BundleRule, n bundleNames) policy.BundleRule {
	if br.Environment != nil {
		br.Environment, _ = n.envRef(br.Environment.ID)
	}
	return br
}

// localEntry is localRule for a whitelist entry.
func localEntry(be policy.BundleEntry, n bundleNames) policy.BundleEntry {
	if be.Environment != nil {
		be.Environment, _ = n.envRef(be.Environment.ID)
	}
	return be
}

// bundleRuleOf writes a stored rule as a bundle does; ok is false when it
// names a profile or environment that is not in names (the id is written
// instead).
func bundleRuleOf(r *storage.Rule, n bundleNames) (br policy.BundleRule, ok bool, err error) {
	br = policy.BundleRule{Effect: r.Effect, Pack: r.PackID, Command: r.CommandPattern, VersionRange: r.VersionRange}
	br.Subject, ok = bundleSubjectOf(r.SubjectKind, r.SubjectID, n)
	// One environment per rule until the bundle writes lists. A
	// rule one cannot carry (two or more, or a hand-made listed rule with
	// no ids) is refused, never written with no environment.
	env, listOK := storage.OneEnvironment(r.EnvironmentIDs)
	if !listOK {
		return br, false, fmt.Errorf("rule %s lists the environments %q, which a bundle cannot carry yet", r.ID, r.EnvironmentIDs)
	}
	var envOK bool
	br.Environment, envOK = n.envRef(env)
	ok = ok && envOK
	if br.Constraints, err = policy.BundleObject(r.ArgumentConstraints); err != nil {
		return br, false, fmt.Errorf("rule %s: argument_constraints: %v", r.ID, err)
	}
	if br.Limits, err = policy.BundleObject(r.Limits); err != nil {
		return br, false, fmt.Errorf("rule %s: limits: %v", r.ID, err)
	}
	return br, ok, nil
}

// bundleEntryOf writes a stored whitelist entry as a bundle does; ok as for
// bundleRuleOf.
func bundleEntryOf(e *storage.WhitelistEntry, n bundleNames) (policy.BundleEntry, bool, error) {
	be := policy.BundleEntry{Pack: e.PackID, TargetKind: e.TargetKind, Pattern: e.Pattern, ParentTarget: e.ParentTarget}
	if access := storage.AccessOf(e); access != storage.AccessRead {
		// Left out for read, so a bundle's text is as before writes; only a
		// plan's write_kept shows a write entry (an export skips them).
		be.Access = access
	}
	var ok, envOK bool
	be.Subject, ok = bundleSubjectOf(e.SubjectKind, e.SubjectID, n)
	// One environment per entry until the bundle writes lists; an
	// entry one cannot carry is refused, as in bundleRuleOf.
	env, listOK := storage.OneEnvironment(e.EnvironmentIDs)
	if !listOK {
		return be, false, fmt.Errorf("whitelist entry %s lists the environments %q, which a bundle cannot carry yet", e.ID, e.EnvironmentIDs)
	}
	be.Environment, envOK = n.envRef(env)
	return be, ok && envOK, nil
}

func bundleSubjectOf(kind, id string, n bundleNames) (policy.BundleSubject, bool) {
	switch kind {
	case storage.SubjectTenant:
		return policy.BundleSubject{Kind: kind}, true
	case storage.SubjectProfile:
		if name, ok := n.profiles[id]; ok {
			return policy.BundleSubject{Kind: kind, Name: name}, true
		}
	}
	return policy.BundleSubject{Kind: kind, Name: id}, false
}

// defaultBundleName is the bundle name an export uses when none is given:
// the tenant's name in lower case with its spaces as dashes, which a tenant
// name always makes valid.
func defaultBundleName(tenantName string) string {
	return strings.ReplaceAll(strings.ToLower(tenantName), " ", "-")
}

// at puts a bundle location ("rules[3]") in front of an API error's
// message, keeping its status and code.
func at(err error, loc string) error {
	var e *apiError
	if errors.As(err, &e) {
		return errf(e.status, e.code, "%s: %s", loc, e.message)
	}
	return err
}

// exportBundle is GET /tenants/{tenant_id}/policy/export. The query's
// name (default: the tenant's name) and note go into the bundle; its
// version is the current policy version's number.
func (a *API) exportBundle(req *request) (int, any, error) {
	q := req.r.URL.Query()
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		name = defaultBundleName(req.tenant.Name)
	}
	b := &policy.Bundle{Schema: policy.BundleSchema, Name: name, Note: q.Get("note"), Packs: map[string]string{}}
	skipped, writeSkipped, switchesSkipped, approvalSkipped := 0, 0, 0, 0
	err := a.db.Read(req.ctx, func(tx storage.Tx) error {
		ts, p := tx.Tenant(req.tenant.ID), tx.Platform()
		set, err := storage.CurrentSet(ts)
		if errors.Is(err, storage.ErrNotFound) || (err == nil && set.Version == nil) {
			return errf(http.StatusNotFound, "version_not_found", "the tenant has no policy version to export")
		}
		if err != nil {
			return err
		}
		b.Version = set.Version.Number
		names := bundleNames{profiles: map[string]string{}, envs: map[string]string{}}
		profiles, err := ts.ListProfiles()
		if err != nil {
			return err
		}
		for _, pr := range profiles {
			// A value stored before the API refused it (D151's invisible
			// format characters) would make the bundle unreadable: refused
			// here, naming the field, rather than by the parse below.
			if why := policy.BadText(pr.Description); why != "" {
				return errf(http.StatusUnprocessableEntity, "invalid_bundle", "profile %s: its description %s, which a bundle cannot carry; create the profile again with a plain description", pr.Name, why)
			}
			names.profiles[pr.ID] = pr.Name
			b.Profiles = append(b.Profiles, policy.BundleProfile{Name: pr.Name, Description: pr.Description, Status: pr.Status})
		}
		envs, err := ts.AllEnvironments()
		if err != nil {
			return err
		}
		names.envs = EnvironmentLabels(envs)
		used := map[string]bool{}
		usedEnv := map[string]bool{}
		for _, r := range set.Rules {
			if r.SubjectKind == storage.SubjectPerson {
				skipped++
				continue
			}
			if r.Effect == storage.EffectApproval {
				// An approval rule never travels (D153): an import keeps the
				// core's own. Left out and counted.
				approvalSkipped++
				continue
			}
			br, ok, err := bundleRuleOf(r, names)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("rule %s names a profile or environment the tenant does not have", r.ID)
			}
			b.Rules = append(b.Rules, br)
			used[r.PackID] = true
			for _, id := range r.EnvironmentIDs {
				usedEnv[id] = true
			}
		}
		for _, e := range set.Whitelist {
			if storage.AccessOf(e) != storage.AccessRead {
				// A write entry never travels (D146): each is added on the
				// core it is for. Left out and counted.
				writeSkipped++
				continue
			}
			be, ok, err := bundleEntryOf(e, names)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("whitelist entry %s names a profile or environment the tenant does not have", e.ID)
			}
			b.Whitelist = append(b.Whitelist, be)
			used[e.PackID] = true
			for _, id := range e.EnvironmentIDs {
				usedEnv[id] = true
			}
		}
		settings, err := ts.ListCommandSettings("")
		if err != nil {
			return err
		}
		for _, s := range settings {
			// The bundle carries every-environment switches only,
			// until the export expands environment rows. A row for one
			// environment would be lost, and "on, but off in uat" would
			// export as on everywhere, so the export is refused instead.
			if s.EnvironmentID != "" {
				return fmt.Errorf("command setting %s %s for environment %s: a bundle cannot carry a switch for one environment yet", s.PackID, s.CommandPath, s.EnvironmentID)
			}
			if !s.Enabled {
				continue
			}
			// A write's switch never travels (D146): an import would refuse
			// it anyway, and each core's administrator enables a write on
			// that core, with a reason.
			cmd, err := p.FindCommand(s.PackID, s.CommandPath)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return err
			}
			if cmd != nil && cmd.Operation != policy.OperationRead {
				switchesSkipped++
				continue
			}
			b.Commands.Enabled = append(b.Commands.Enabled, policy.BundleCommand{Pack: s.PackID, Path: s.CommandPath})
			used[s.PackID] = true
		}
		policy.SortBundleCommands(b.Commands.Enabled)
		conns, err := ts.ListConnections(storage.Page{})
		if err != nil {
			return err
		}
		for _, c := range conns {
			if c.Status != storage.StatusActive {
				continue
			}
			ref, ok := names.envRef(c.EnvironmentID)
			if !ok {
				return fmt.Errorf("connection %s names an environment the tenant does not have", c.ID)
			}
			b.ConnectionsWanted = append(b.ConnectionsWanted, policy.BundleConnection{Name: c.Name, Pack: c.PackID, Environment: ref})
			used[c.PackID] = true
			usedEnv[c.EnvironmentID] = true
		}
		sort.Slice(b.ConnectionsWanted, func(i, j int) bool { return b.ConnectionsWanted[i].Name < b.ConnectionsWanted[j].Name })
		// The team's environment list (D83): every active environment, in
		// this core's order. A retired one is never listed (another core
		// would create it active); a current version that still names one
		// is refused.
		var retired []string
		for _, e := range envs {
			if e.Status != storage.EnvironmentActive && usedEnv[e.ID] {
				retired = append(retired, EnvironmentText(e))
			}
		}
		if len(retired) > 0 {
			return errf(http.StatusConflict, "environment_retired",
				"the tenant's current policy names the retired environments %s, which a bundle never carries: change those rules and entries (or its connections) to an active environment, then export again", strings.Join(retired, ", "))
		}
		for _, e := range envs {
			if e.Status != storage.EnvironmentActive {
				continue
			}
			for _, f := range []struct{ field, value, verb string }{{"label", e.Label, "label"}, {"description", e.Description, "describe"}} {
				if why := policy.BadText(f.value); why != "" {
					return errf(http.StatusUnprocessableEntity, "invalid_bundle", "environment %s: its %s %s, which a bundle cannot carry; change it with tg admin environment %s", e.ID, f.field, why, f.verb)
				}
			}
			b.Environments = append(b.Environments, policy.BundleEnvironment{ID: e.ID, Label: e.Label, Production: e.IsProduction, Description: e.Description})
		}
		for id := range used {
			row, err := p.GetPack(id)
			if errors.Is(err, storage.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			b.Packs[id] = row.ContentHash
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	text, err := policy.MarshalBundle(b)
	if err != nil {
		return 0, nil, err
	}
	// What an export writes must load as a bundle: a policy over the
	// caps, or a description a bundle refuses, is refused here, not when a
	// member imports it.
	if _, err := policy.ParseBundle(text); err != nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "invalid_bundle", "the tenant's policy does not make a valid bundle: %v", err)
	}
	return http.StatusOK, BundleExportView{Bundle: string(text), SHA256: policy.BundleHash(text), Name: b.Name, Version: b.Version, PersonRulesSkipped: skipped,
		WriteEntriesSkipped: writeSkipped, WriteSwitchesSkipped: switchesSkipped, ApprovalRulesSkipped: approvalSkipped}, nil
}

// readBundle checks the hash a body carries against a text, and parses the
// text. field names the text in the body (bundle, or local for the personal
// file), hashField its hash.
func readBundle(field, hashField, text, hash string, needHash bool) (*policy.Bundle, string, error) {
	return readText(field, hashField, text, hash, needHash, policy.ParseBundle)
}

// readText is readBundle with the parser to use.
func readText(field, hashField, text, hash string, needHash bool, parse func([]byte) (*policy.Bundle, error)) (*policy.Bundle, string, error) {
	if text == "" {
		return nil, "", errf(http.StatusUnprocessableEntity, "missing_field", "%s holds the bundle's text", field)
	}
	sum := policy.BundleHash([]byte(text))
	switch {
	case hash == "" && needHash:
		return nil, "", errf(http.StatusUnprocessableEntity, "missing_field", "%s is the hash the plan returned for this text", hashField)
	case hash != "" && hash != sum:
		// True for both routes: a plan given a hash the text does not have,
		// and an import whose text is not the one planned.
		return nil, "", errf(http.StatusConflict, "sha256_mismatch",
			"the text of %s has %s, not the %s sent with it: it is not the text that hash was taken of (line endings aside), so nothing was done; plan the text you mean to import, read the plan, and import with its hash", field, sum, hash)
	}
	b, err := parse([]byte(text))
	if err != nil {
		if field == "local" {
			return nil, "", errf(http.StatusUnprocessableEntity, "invalid_bundle", "local: %v", err)
		}
		return nil, "", errf(http.StatusUnprocessableEntity, "invalid_bundle", "%v", err)
	}
	return b, sum, nil
}

// readLocal reads the personal file a body may carry: none when both its
// text and hash are empty. Its subjects may name team's profiles.
func readLocal(text, hash string, needHash bool, team *policy.Bundle) (*policy.Bundle, string, error) {
	if text == "" {
		if hash != "" {
			return nil, "", errf(http.StatusUnprocessableEntity, "missing_field", "local_sha256 was sent without local, the personal file's text")
		}
		return nil, "", nil
	}
	return readText("local", "local_sha256", text, hash, needHash, func(data []byte) (*policy.Bundle, error) {
		return policy.ParseLocalBundle(data, team)
	})
}

// planBundleImport is POST /tenants/{tenant_id}/policy/import-plan.
func (a *API) planBundleImport(req *request) (int, any, error) {
	var body bundleBody
	if err := decodeLimit(req, &body, maxBundleBody); err != nil {
		return 0, nil, err
	}
	b, sum, err := readBundle("bundle", "sha256", body.Bundle, body.SHA256, false)
	if err != nil {
		return 0, nil, err
	}
	local, localSum, err := readLocal(body.Local, body.LocalSHA256, false, b)
	if err != nil {
		return 0, nil, err
	}
	var w *bundleWork
	err = a.db.Read(req.ctx, func(tx storage.Tx) error {
		var err error
		w, err = a.workBundle(tx, req, b, sum, local, localSum)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, w.view, nil
}

// importBundle is POST /tenants/{tenant_id}/policy/import. It needs the
// person's reason, and the hashes and base version the plan returned: an
// import is refused when the tenant's policy has moved on since the plan,
// whose list of removals would no longer be what the import drops.
func (a *API) importBundle(req *request) (int, any, error) {
	var body importBody
	if err := decodeLimit(req, &body, maxBundleBody); err != nil {
		return 0, nil, err
	}
	if err := checkReason(body.Reason); err != nil {
		return 0, nil, err
	}
	if body.ExpectVersion == nil {
		return 0, nil, errf(http.StatusUnprocessableEntity, "missing_field", "expect_version is the base_version the plan returned (0 when the tenant had no policy version)")
	}
	b, sum, err := readBundle("bundle", "sha256", body.Bundle, body.SHA256, true)
	if err != nil {
		return 0, nil, err
	}
	local, localSum, err := readLocal(body.Local, body.LocalSHA256, true, b)
	if err != nil {
		return 0, nil, err
	}
	// The files' names and versions say what was imported; the reason is
	// the person's. The notes stay in the plan and the audit images.
	what := fmt.Sprintf("import team policy %s v%d", b.Name, b.Version)
	if local != nil {
		what += fmt.Sprintf(" with personal policy %s v%d", local.Name, local.Version)
	}
	reason := what + ": " + strings.TrimSpace(body.Reason)
	var out BundleImportView
	err = a.db.Write(req.ctx, func(tx storage.Tx) error {
		w, err := a.workBundle(tx, req, b, sum, local, localSum)
		if err != nil {
			return err
		}
		if w.view.BaseVersion != *body.ExpectVersion {
			return errf(http.StatusConflict, "version_conflict",
				"the tenant's policy is at version %d, not %d as planned: plan the bundle again and read what the import would drop", w.view.BaseVersion, *body.ExpectVersion)
		}
		var needAdmin []string
		for _, e := range w.view.Environments {
			if e.Action == envNeedsAdmin {
				needAdmin = append(needAdmin, e.Label+" ("+e.ID+")")
			}
		}
		if len(needAdmin) > 0 {
			return errf(http.StatusForbidden, "platform_admin_required",
				"the import would create the environments %s, and only a platform administrator may create an environment: ask one to import this bundle, or to add them (tg admin environment add); nothing was imported", strings.Join(needAdmin, ", "))
		}
		var envsCreated []string
		for _, e := range w.createEnvs {
			if err := insertEnvironment(tx, req, e, reason); err != nil {
				return err
			}
			envsCreated = append(envsCreated, e.ID)
		}
		ts := tx.Tenant(req.tenant.ID)
		var created []string
		for _, pr := range w.create {
			if err := ts.InsertProfile(pr); errors.Is(err, storage.ErrConflict) {
				return errf(http.StatusConflict, "name_taken", "a profile named %q exists", pr.Name)
			} else if err != nil {
				return err
			}
			if err := ts.AppendAudit(audit(req, storage.ActionProfileCreate, "profile", pr.ID, nil, pr, reason)); err != nil {
				return err
			}
			created = append(created, pr.Name)
		}
		var before any
		if w.current != nil && w.current.Version != nil {
			before = versionSummary(w.current.Version, len(w.current.Rules), len(w.current.Whitelist), "")
		}
		pol, v, isNew, err := storage.WriteVersion(ts, storage.TenantPolicyName, req.person.ID, reason, req.now, w.rules, w.entries)
		if err != nil {
			return err
		}
		if isNew {
			if err := ts.AppendAudit(audit(req, storage.ActionPolicyCreate, "policy", pol.ID, nil, pol, reason)); err != nil {
				return err
			}
		}
		after := versionSummary(v, len(w.rules), len(w.entries), "import team policy")
		after["bundle"] = map[string]any{"name": b.Name, "version": b.Version, "note": b.Note}
		if local != nil {
			after["local_bundle"] = map[string]any{"name": local.Name, "version": local.Version, "note": local.Note}
		}
		if err := ts.AppendAudit(audit(req, storage.ActionPolicyVersionCreate, "policy_version", v.ID, before, after, reason)); err != nil {
			return err
		}
		enabled, refused := []string{}, []map[string]string{}
		for i := range w.view.Commands {
			cp := &w.view.Commands[i]
			if cp.Action == bundleEnable {
				// No writes set: a bundle never enables a write (D146).
				_, changed, err := switchCommand(tx, req, cp.PackID, cp.Path, true, reason, nil)
				var e *apiError
				switch {
				case errors.As(err, &e):
					cp.Action, cp.Code, cp.Message = bundleRefused, nstr(e.code), nstr(e.message)
				case err != nil:
					return err
				case changed:
					cp.Action = bundleEnabled
					enabled = append(enabled, cp.PackID+" "+cp.Path)
				default:
					cp.Action = bundleAlreadyEnabled
				}
			}
			if cp.Action == bundleRefused {
				refused = append(refused, map[string]string{"command": cp.PackID + " " + cp.Path, "code": deref(cp.Code)})
			}
		}
		var missing []string
		for _, c := range w.view.ConnectionsWanted {
			if c.State != "exists" {
				missing = append(missing, c.Name)
			}
		}
		summary := map[string]any{
			"policy_version_id": v.ID, "number": v.Number, "base_version": w.view.BaseVersion, "bundle": b.Name, "bundle_version": b.Version, "bundle_note": b.Note,
			"rules": len(w.rules), "whitelist_entries": len(w.entries),
			"rules_added": len(w.view.Rules.Added), "rules_removed": len(w.view.Rules.Removed),
			"entries_added": len(w.view.Whitelist.Added), "entries_removed": len(w.view.Whitelist.Removed),
			"write_entries_kept":   len(w.view.Whitelist.WriteKept),
			"approval_rules_kept":  len(w.view.Rules.ApprovalKept),
			"environments_created": envsCreated, "profiles_created": created, "commands_enabled": enabled, "commands_refused": refused,
			"connections_not_here": missing, "warnings": len(w.view.Warnings),
		}
		if local != nil {
			// The team text's hash is the event's object id. The personal
			// file's is here, its hex digits in four groups of 16: the
			// redactor masks any unbroken run of 40 characters in an image.
			summary["local_bundle"], summary["local_bundle_version"], summary["local_sha256"] = local.Name, local.Version, groupedHash(localSum)
			skipped := len(w.view.Rules.Skipped) + len(w.view.Whitelist.Skipped)
			for _, c := range w.view.Commands {
				if c.Action == bundleSkipped {
					skipped++
				}
			}
			summary["local_skipped"] = skipped
		}
		if err := ts.AppendAudit(audit(req, storage.ActionPolicyBundleImport, "policy_bundle", sum, nil, summary, reason)); err != nil {
			return err
		}
		for i := range w.view.Environments {
			if w.view.Environments[i].Action == envCreate {
				w.view.Environments[i].Action = "created"
			}
		}
		set, err := storage.VersionSet(ts, pol, v)
		if err != nil {
			return err
		}
		out.Plan = w.view
		out.Policy, err = detailOf(newNames(tx.Platform()), set, v)
		return err
	})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

// groupedHash writes "sha256:<64 hex>" as "sha256:" and the digits in four
// groups of 16 separated by spaces, which an audit image keeps whole.
func groupedHash(sum string) string {
	hex, ok := strings.CutPrefix(sum, "sha256:")
	if !ok || len(hex) != 64 {
		return sum
	}
	return "sha256:" + hex[:16] + " " + hex[16:32] + " " + hex[32:48] + " " + hex[48:]
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// bundleWork is an import worked out in a transaction: the plan, and what
// to write.
type bundleWork struct {
	view       BundlePlanView
	rules      []*storage.Rule
	entries    []*storage.WhitelistEntry
	create     []*storage.Profile
	createEnvs []*storage.Environment
	// current is the version the import replaces; nil when none.
	current *storage.PolicySet
}

// bundleFile is one of the texts of an import: the team's bundle, or the
// member's personal file.
type bundleFile struct {
	b      *policy.Bundle
	source string
}

// loc names a place in a file in a message: "rules[3]" in the team's, "local:
// rules[3]" in the personal file.
func (f bundleFile) loc(format string, a ...any) string {
	s := fmt.Sprintf(format, a...)
	if f.source == sourceLocal {
		return "local: " + s
	}
	return s
}

// workBundle resolves a parsed bundle, and a personal file when local is
// not nil, against the tenant in the route, in tx, and works out the plan.
// It writes nothing. A rule or entry that names an unknown pack, profile or
// environment, or that the rule and whitelist routes would refuse, stops it
// with that route's error, its message prefixed with the place in the file.
func (a *API) workBundle(tx storage.Tx, req *request, b *policy.Bundle, sum string, local *policy.Bundle, localSum string) (*bundleWork, error) {
	ts, p := tx.Tenant(req.tenant.ID), tx.Platform()
	w := &bundleWork{view: BundlePlanView{
		Tenant:       BundleTenantView{ID: req.tenant.ID, Name: req.tenant.Name},
		Bundle:       BundleHeaderView{Name: b.Name, Version: b.Version, Note: b.Note},
		SHA256:       sum,
		Environments: []BundleEnvironmentPlan{},
		Rules:        BundleRuleDiff{Added: []BundlePlanRule{}, Removed: []BundlePlanRule{}, Skipped: []BundlePlanRule{}, ApprovalKept: []BundlePlanRule{}},
		Whitelist:    BundleEntryDiff{Added: []BundlePlanEntry{}, Removed: []BundlePlanEntry{}, Skipped: []BundlePlanEntry{}, WriteKept: []BundlePlanEntry{}},
		Profiles:     []BundleProfilePlan{}, Commands: []BundleCommandPlan{}, CommandsLeftEnabled: []policy.BundleCommand{},
		ConnectionsWanted: []BundleConnectionPlan{}, Packs: []BundlePackPlan{}, Warnings: []BundleWarning{},
	}}
	files := []bundleFile{{b: b, source: sourceTeam}}
	if local != nil {
		w.view.Local = &BundleHeaderView{Name: local.Name, Version: local.Version, Note: local.Note}
		w.view.LocalSHA256 = nstr(localSum)
		files = append(files, bundleFile{b: local, source: sourceLocal})
		if len(local.ConnectionsWanted) > 0 {
			return nil, errf(http.StatusUnprocessableEntity, "invalid_bundle",
				"local: connections_wanted: a personal file adds rules, whitelist entries, profiles and commands; the connections a team needs are the team file's")
		}
	}
	tenantID := req.tenant.ID

	// Environments (D83): found by id. Present and active: nothing to do;
	// present and retired: refused; missing: created with the same id,
	// unless an active one here has the label (refused), and only by a
	// platform administrator.
	all, err := p.PlatformEnvironments()
	if err != nil {
		return nil, err
	}
	names := bundleNames{profiles: map[string]string{}, envs: EnvironmentLabels(all)}
	byID := map[string]*storage.Environment{}
	for _, e := range all {
		byID[e.ID] = e
	}
	planned := map[string]policy.BundleEnvironment{} // id to the file's environment
	envFrom := map[string]string{}                   // id to the file that listed it first
	// fileLabels are the labels both files give, for the check that an id
	// the import creates is no label (D83).
	type fileLabel struct{ id, label, loc string }
	var fileLabels []fileLabel
	for _, f := range files {
		for i, be := range f.b.Environments {
			fileLabels = append(fileLabels, fileLabel{be.ID, be.Label, f.loc("environments[%d]", i)})
		}
	}
	for _, f := range files {
		for i, be := range f.b.Environments {
			loc := f.loc("environments[%d]", i)
			if prev, ok := planned[be.ID]; ok {
				if prev.Label != be.Label {
					return nil, errf(http.StatusUnprocessableEntity, "invalid_bundle", "%s: the %s file labels the environment %s %q, not %q", loc, envFrom[be.ID], be.ID, prev.Label, be.Label)
				}
				continue
			}
			for id, prev := range planned {
				if policy.SameEnvironmentLabel(prev.Label, be.Label) {
					return nil, errf(http.StatusUnprocessableEntity, "invalid_bundle", "%s: the %s file gives the label %q to another environment (%s)", loc, envFrom[id], be.Label, id)
				}
			}
			planned[be.ID], envFrom[be.ID] = be, f.source
			ep := BundleEnvironmentPlan{ID: be.ID, Label: be.Label, Production: be.Production, Description: be.Description, Source: f.source}
			here := byID[be.ID]
			switch {
			case here != nil && here.Status != storage.EnvironmentActive:
				return nil, errf(http.StatusConflict, "environment_retired",
					"%s: the environment %s is retired on this core, and a retired environment is never used again: ask the team to move its rules to another environment", loc, EnvironmentText(here))
			case here != nil:
				// Shown as this core has it: a file cannot present this
				// core's production environment under another label or
				// flag. Where it differs, both values are shown.
				ep.Action = envExists
				ep.Label, ep.Production, ep.Description = here.Label, here.IsProduction, here.Description
				var diffs []string
				if here.Label != be.Label {
					ep.LabelDiffers = &BundleLabelDiff{Here: here.Label, File: be.Label}
					diffs = append(diffs, fmt.Sprintf("labels it %q (here %q)", be.Label, here.Label))
				}
				if here.IsProduction != be.Production {
					ep.ProductionDiffers = &BundleProductionDiff{Here: here.IsProduction, File: be.Production}
					diffs = append(diffs, fmt.Sprintf("marks it production %t (here %t)", be.Production, here.IsProduction))
				}
				if len(diffs) > 0 {
					ep.Message = nstr("the file " + strings.Join(diffs, " and ") + "; an import changes neither, and every line names it by this core's label")
				}
			default:
				// An id the import creates may be no label, here (retired
				// ones too) or in either file, case aside.
				for _, e := range all {
					if strings.EqualFold(e.Label, be.ID) {
						return nil, errf(http.StatusUnprocessableEntity, "invalid_label",
							"%s: the file's environment id %s is the label of this core's environment %s; an id may not be a label, so the import cannot create it", loc, be.ID, EnvironmentText(e))
					}
				}
				for _, fl := range fileLabels {
					if fl.id != be.ID && strings.EqualFold(fl.label, be.ID) {
						return nil, errf(http.StatusUnprocessableEntity, "invalid_label",
							"%s: the environment id %s is the label of %s (%s, id %s); an id may not be a label", loc, be.ID, fl.loc, fl.label, fl.id)
					}
				}
				if other := labelIsAnID(all, be.Label); other != nil {
					return nil, at(idLabelProblem(other, be.Label), loc)
				}
				for id := range planned {
					if strings.EqualFold(id, be.Label) {
						return nil, errf(http.StatusUnprocessableEntity, "invalid_label", "%s: the label %q is the id of another environment the files list; a label may not be an environment's id", loc, be.Label)
					}
				}
				if other := labelTaken(all, be.Label, be.ID); other != nil {
					return nil, errf(http.StatusConflict, "label_taken",
						"%s: the file's environment %s and this core's %s have the same label, so neither could be told from the other: change the label of this core's %s first, or start again with a fresh state folder",
						loc, be.Label+" ("+be.ID+")", EnvironmentText(other), other.ID)
				}
				ep.Action = envCreate
				if !req.person.IsPlatformAdmin {
					ep.Action = envNeedsAdmin
					ep.Message = nstr("only a platform administrator may create an environment: a platform administrator must import this bundle, or add the environment first")
				}
				w.createEnvs = append(w.createEnvs, &storage.Environment{ID: be.ID, Label: be.Label, Description: be.Description, IsProduction: be.Production})
				names.envs[be.ID] = be.Label
			}
			w.view.Environments = append(w.view.Environments, ep)
		}
	}
	// envOf finds a rule's or entry's environment by id: one this core has,
	// or one the import creates. The file's own check made sure the id is
	// one of its environments, with that label.
	envOf := func(hasEnvs bool, packID string, ref *policy.BundleEnvRef) (string, error) {
		if ref == nil {
			return "", nil
		}
		if !hasEnvs {
			return "", errf(http.StatusUnprocessableEntity, "environment_not_applicable", "pack %s has no environments", packID)
		}
		if _, ok := planned[ref.ID]; !ok {
			return "", unknownEnvironment(all, ref.ID)
		}
		return ref.ID, nil
	}

	// Profiles: matched by name among the tenant's own, else created. A
	// personal file's may not share a team profile's name.
	own, err := ts.ListProfiles()
	if err != nil {
		return nil, err
	}
	byName := map[string]*storage.Profile{}
	for _, pr := range own {
		byName[pr.Name] = pr
		names.profiles[pr.ID] = pr.Name
	}
	profileID := map[string]string{}
	teamProfile := map[string]bool{}
	for _, f := range files {
		for i, bp := range f.b.Profiles {
			loc := f.loc("profiles[%d]", i)
			if f.source == sourceLocal && teamProfile[bp.Name] {
				return nil, errf(http.StatusUnprocessableEntity, "invalid_bundle",
					"%s: the team file defines a profile named %q; a personal file adds profiles of its own and cannot redefine the team's", loc, bp.Name)
			}
			if f.source == sourceTeam {
				teamProfile[bp.Name] = true
			}
			status := bp.Status
			if status == "" {
				status = storage.StatusActive
			}
			pp := BundleProfilePlan{Name: bp.Name, Description: bp.Description, Status: status, Source: f.source, Differences: []string{}}
			if pr := byName[bp.Name]; pr != nil {
				pp.Action = "exists"
				if pr.Description != bp.Description {
					pp.Differences = append(pp.Differences, "the description here differs; an import does not change it")
				}
				if pr.Status != status {
					pp.Differences = append(pp.Differences, fmt.Sprintf("the profile is %s here; an import does not change it", pr.Status))
				}
				profileID[bp.Name] = pr.ID
			} else {
				if err := profileNameFree(tx, req, bp.Name); err != nil {
					return nil, at(err, loc)
				}
				pr := &storage.Profile{ID: ids.New(), Name: bp.Name, Description: bp.Description, Status: status, CreatedAt: req.now}
				w.create = append(w.create, pr)
				profileID[bp.Name] = pr.ID
				names.profiles[pr.ID] = pr.Name
				pp.Action = "create"
			}
			w.view.Profiles = append(w.view.Profiles, pp)
		}
	}

	subjectOf := func(s policy.BundleSubject) (string, error) {
		switch s.Kind {
		case storage.SubjectTenant:
			return tenantID, nil
		case storage.SubjectProfile:
			if id, ok := profileID[s.Name]; ok {
				return id, nil
			}
			return "", errf(http.StatusUnprocessableEntity, "unknown_profile", "no profile %q is in the bundle", s.Name)
		}
		return "", errf(http.StatusUnprocessableEntity, "invalid_subject", "subject kind must be tenant or profile")
	}

	// The platform's current version: the ceiling the warnings are about.
	var ceiling *policy.Set
	if set, err := storage.CurrentSet(p.PlatformPolicy()); err == nil {
		ceiling = policy.Compile(set)
	} else if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}

	// Rules: the checks addRule makes, each against the rules before it,
	// the team file's first (the version the import writes holds only
	// these). ruleFile and ruleIndex say where each came from.
	var addedRules []BundlePlanRule
	teamRules := 0
	var localRules []*storage.Rule // the personal file's, skipped ones too
	for _, f := range files {
		if f.source == sourceLocal {
			teamRules = len(w.rules)
		}
		for i, br := range f.b.Rules {
			loc := f.loc("rules[%d]", i)
			constraints, err := policy.BundleObjectJSON(br.Constraints)
			if err != nil {
				return nil, errf(http.StatusUnprocessableEntity, "invalid_bundle", "%s.constraints: %v", loc, err)
			}
			limits, err := policy.BundleObjectJSON(br.Limits)
			if err != nil {
				return nil, errf(http.StatusUnprocessableEntity, "invalid_bundle", "%s.limits: %v", loc, err)
			}
			cr, err := a.checkRule(ruleInput{Effect: br.Effect, PackID: br.Pack, CommandPattern: br.Command, VersionRange: br.VersionRange,
				ArgumentConstraints: constraints, Limits: limits})
			if err != nil {
				return nil, at(err, loc)
			}
			subject, err := subjectOf(br.Subject)
			if err != nil {
				return nil, at(err, loc)
			}
			env, err := envOf(policy.HasEnvironments(cr.pk), cr.pk.ID, br.Environment)
			if err != nil {
				return nil, at(err, loc)
			}
			// The id names the rule in a message until the version is written,
			// which gives every row a new id. One environment per
			// rule until the bundle reads lists.
			nr := &storage.Rule{ID: loc, Effect: br.Effect, SubjectKind: br.Subject.Kind, SubjectID: subject, PackID: br.Pack, CommandPattern: br.Command,
				VersionRange: br.VersionRange, EnvironmentIDs: storage.EnvironmentList(env), ArgumentConstraints: cr.constraints, Limits: cr.limits}
			if f.source == sourceLocal {
				// A repeat within the personal file is refused as in one
				// file; one of the team file's is left out (D83).
				for _, r := range localRules {
					if sameRule(r, nr) {
						return nil, errf(http.StatusConflict, "duplicate_rule", "%s: the policy already has this rule (%s)", loc, r.ID)
					}
				}
				localRules = append(localRules, nr)
				team := false
				for _, r := range w.rules[:teamRules] {
					team = team || sameRule(r, nr)
				}
				if team {
					w.view.Rules.Skipped = append(w.view.Rules.Skipped, BundlePlanRule{Source: nstr(sourceLocal), Message: nstr(alreadyInTeam), BundleRule: localRule(br, names)})
					continue
				}
			}
			if err := cr.fits(w.rules, nr); err != nil {
				return nil, at(err, loc)
			}
			w.rules = append(w.rules, nr)
			addedRules = append(addedRules, BundlePlanRule{Source: nstr(f.source), BundleRule: localRule(br, names)})
			if br.Effect == storage.EffectAllow {
				// The commands the rule itself can allow: a write only when
				// the rule names it exactly (D146).
				ops := policy.CoveredOperations(cr.pk, br.Command)
				var paths []string
				for _, p := range policy.CoveredPaths(cr.pk, br.Command) {
					if policy.MatchRule(br.Effect, br.Command, p, ops[p]) {
						paths = append(paths, p)
					}
				}
				if len(paths) > 0 && !policy.CeilingAllows(ceiling, tenantID, br.Pack, paths, ops, nr.EnvironmentIDs) {
					w.view.Warnings = append(w.view.Warnings, BundleWarning{Rule: i, Source: f.source, Code: "inert_by_ceiling",
						Message: fmt.Sprintf("the platform's policy allows this tenant none of the commands %s %q covers, so the rule is stored but allows nothing", br.Pack, br.Command)})
				}
			}
		}
	}

	// Whitelist entries: the checks addWhitelistEntry makes.
	var addedEntries []BundlePlanEntry
	teamEntries := 0
	var localEntries []*storage.WhitelistEntry
	for _, f := range files {
		if f.source == sourceLocal {
			teamEntries = len(w.entries)
		}
		for i, be := range f.b.Whitelist {
			loc := f.loc("whitelist[%d]", i)
			pk, err := a.checkPack(be.Pack)
			if err != nil {
				return nil, at(err, loc)
			}
			if !policy.HasTargetKind(pk, be.TargetKind) {
				return nil, errf(http.StatusUnprocessableEntity, "unknown_target_kind", "%s: pack %s has no target kind %q", loc, pk.ID, be.TargetKind)
			}
			if err := checkTargetLevel(pk, be.TargetKind, be.ParentTarget, be.Pattern); err != nil {
				return nil, at(err, loc)
			}
			subject, err := subjectOf(be.Subject)
			if err != nil {
				return nil, at(err, loc)
			}
			env, err := envOf(policy.HasEnvironments(pk), pk.ID, be.Environment)
			if err != nil {
				return nil, at(err, loc)
			}
			// One environment per entry until the bundle reads
			// lists.
			// A file's entry is a read entry: ParseBundle refused any other
			// access (D146).
			if be.Access != "" && be.Access != storage.AccessRead {
				return nil, errf(http.StatusUnprocessableEntity, "invalid_bundle", "%s: access %q: write entries do not travel in a bundle", loc, be.Access)
			}
			ne := &storage.WhitelistEntry{ID: loc, SubjectKind: be.Subject.Kind, SubjectID: subject, PackID: be.Pack, TargetKind: be.TargetKind,
				Pattern: be.Pattern, EnvironmentIDs: storage.EnvironmentList(env), ParentTarget: be.ParentTarget, Access: storage.AccessRead}
			if f.source == sourceLocal {
				for _, e := range localEntries {
					if sameEntry(e, ne) {
						return nil, errf(http.StatusConflict, "duplicate_entry", "%s: the whitelist already has this entry (%s)", loc, e.ID)
					}
				}
				localEntries = append(localEntries, ne)
				team := false
				for _, e := range w.entries[:teamEntries] {
					team = team || sameEntry(e, ne)
				}
				if team {
					w.view.Whitelist.Skipped = append(w.view.Whitelist.Skipped, BundlePlanEntry{Source: nstr(sourceLocal), Message: nstr(alreadyInTeam), BundleEntry: localEntry(be, names)})
					continue
				}
			}
			for _, e := range w.entries {
				if sameEntry(e, ne) {
					return nil, errf(http.StatusConflict, "duplicate_entry", "%s: the whitelist already has this entry (%s)", loc, e.ID)
				}
			}
			w.entries = append(w.entries, ne)
			addedEntries = append(addedEntries, BundlePlanEntry{Source: nstr(f.source), BundleEntry: localEntry(be, names)})
		}
	}

	// The difference from the current version: what the import adds, and
	// every current rule and entry it drops.
	cur, err := storage.CurrentSet(ts)
	switch {
	case errors.Is(err, storage.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		w.current = cur
		if cur.Version != nil {
			n := cur.Version.Number
			w.view.BaseVersion = n
		}
	}
	var curRules []*storage.Rule
	var curEntries []*storage.WhitelistEntry
	if w.current != nil {
		curRules, curEntries = w.current.Rules, w.current.Whitelist
	}
	matched := make([]bool, len(curRules))
	for i, nr := range w.rules {
		found := false
		for j, r := range curRules {
			if !matched[j] && sameRule(r, nr) {
				matched[j], found = true, true
				break
			}
		}
		if found {
			w.view.Rules.Kept++
		} else {
			w.view.Rules.Added = append(w.view.Rules.Added, addedRules[i])
		}
	}
	// The files never hold an approval rule (ParseBundle refuses the
	// effect), so a current one never matched above. Bundles do not manage
	// approval rules (D153): each is carried into the new version
	// unchanged, after the files' rules, and the plan lists it as kept. It
	// must still fit beside the files' rules (fits: two rules never fill one
	// name differently), or the import is refused, naming it.
	var carriedRules []*storage.Rule
	for j, r := range curRules {
		if matched[j] {
			continue
		}
		br, _, err := bundleRuleOf(r, names)
		if err != nil {
			return nil, err
		}
		if r.Effect == storage.EffectApproval {
			c := *r
			if pk := a.packs[r.PackID]; pk != nil {
				cr := &checkedRule{pk: pk, constraints: r.ArgumentConstraints, limits: r.Limits}
				if err := cr.fits(append(append([]*storage.Rule{}, w.rules...), carriedRules...), &c); err != nil {
					return nil, at(err, "the tenant's approval rule "+r.ID+", which the import keeps")
				}
			}
			carriedRules = append(carriedRules, &c)
			w.view.Rules.ApprovalKept = append(w.view.Rules.ApprovalKept, BundlePlanRule{ID: nstr(r.ID), Message: nstr(approvalKeptMessage), BundleRule: br})
			continue
		}
		w.view.Rules.Removed = append(w.view.Rules.Removed, BundlePlanRule{ID: nstr(r.ID), BundleRule: br})
		if r.SubjectKind == storage.SubjectPerson {
			w.view.Rules.PersonRulesRemoved++
		}
	}
	w.rules = append(w.rules, carriedRules...)
	matched = make([]bool, len(curEntries))
	for i, ne := range w.entries {
		found := false
		for j, e := range curEntries {
			if !matched[j] && sameEntry(e, ne) {
				matched[j], found = true, true
				break
			}
		}
		if found {
			w.view.Whitelist.Kept++
		} else {
			w.view.Whitelist.Added = append(w.view.Whitelist.Added, addedEntries[i])
		}
	}
	// The files' entries are read entries (ParseBundle refuses any other),
	// so a current write entry never matched one above. Bundles do not
	// manage write entries (D146): each is carried into the new version
	// unchanged, after the files' entries, and the plan lists it as kept.
	var carried []*storage.WhitelistEntry
	for j, e := range curEntries {
		if matched[j] {
			continue
		}
		be, _, err := bundleEntryOf(e, names)
		if err != nil {
			return nil, err
		}
		if storage.AccessOf(e) == storage.AccessWrite {
			c := *e
			carried = append(carried, &c)
			w.view.Whitelist.WriteKept = append(w.view.Whitelist.WriteKept, BundlePlanEntry{ID: nstr(e.ID), Message: nstr(writeKeptMessage), BundleEntry: be})
			continue
		}
		w.view.Whitelist.Removed = append(w.view.Whitelist.Removed, BundlePlanEntry{ID: nstr(e.ID), BundleEntry: be})
	}
	w.entries = append(w.entries, carried...)

	// Commands: enabled as PUT .../command-settings enables them. A command
	// the team file lists is left out of the personal file's (skipped).
	listed := map[policy.BundleCommand]bool{}
	for _, f := range files {
		for _, c := range f.b.Commands.Enabled {
			if listed[c] {
				// Within one file a repeat is refused by the format; the
				// personal file's repeat of the team's is left out.
				w.view.Commands = append(w.view.Commands, BundleCommandPlan{PackID: c.Pack, Path: c.Path, Source: f.source, Action: bundleSkipped, Message: nstr(alreadyInTeam)})
				continue
			}
			listed[c] = true
			cp := BundleCommandPlan{PackID: c.Pack, Path: c.Path, Source: f.source}
			refuse := func(code, msg string) { cp.Action, cp.Code, cp.Message = bundleRefused, nstr(code), nstr(msg) }
			cmd, err := p.FindCommand(c.Pack, c.Path)
			switch {
			case errors.Is(err, storage.ErrNotFound):
				refuse("command_not_found", fmt.Sprintf("no command %q in pack %q", c.Path, c.Pack))
			case err != nil:
				return nil, err
			default:
				if e := enableRefusal(cmd, c.Pack, c.Path, nil); e != nil {
					refuse(e.code, e.message)
					break
				}
				// The every-environment row, until the bundle
				// carries commands per environment.
				s, err := ts.GetCommandSetting(c.Pack, c.Path, "")
				if err != nil && !errors.Is(err, storage.ErrNotFound) {
					return nil, err
				}
				if s != nil && s.Enabled {
					cp.Action = bundleAlreadyEnabled
				} else {
					cp.Action = bundleEnable
				}
			}
			w.view.Commands = append(w.view.Commands, cp)
		}
	}
	settings, err := ts.ListCommandSettings("")
	if err != nil {
		return nil, err
	}
	for _, s := range settings {
		c := policy.BundleCommand{Pack: s.PackID, Path: s.CommandPath}
		// Every-environment rows only, until the plan reports
		// per environment.
		if s.Enabled && s.EnvironmentID == "" && !listed[c] {
			w.view.CommandsLeftEnabled = append(w.view.CommandsLeftEnabled, c)
		}
	}
	policy.SortBundleCommands(w.view.CommandsLeftEnabled)

	// Connections the bundle wants: reported, never created. Compared by
	// environment id; shown by this core's label where it has one.
	conns, err := ts.ListConnections(storage.Page{})
	if err != nil {
		return nil, err
	}
	connByName := map[string]*storage.Connection{}
	for _, c := range conns {
		connByName[c.Name] = c
	}
	for _, bc := range b.ConnectionsWanted {
		cp := BundleConnectionPlan{Name: bc.Name, PackID: bc.Pack, Note: bc.Note}
		envID := ""
		if bc.Environment != nil {
			envID = bc.Environment.ID
			cp.EnvironmentID = nstr(envID)
			cp.Environment = nstr(names.envs[envID])
		}
		c := connByName[bc.Name]
		switch {
		case c == nil:
			cp.State = "missing"
		case c.PackID != bc.Pack || c.EnvironmentID != envID:
			cp.State = "differs"
			env := names.envs[c.EnvironmentID]
			if env == "" {
				env = "none"
			}
			cp.Message = nstr(fmt.Sprintf("the connection %s here is for pack %s, environment %s", c.Name, c.PackID, env))
		case c.Status != storage.StatusActive:
			cp.State = "disabled"
		default:
			cp.State = "exists"
		}
		w.view.ConnectionsWanted = append(w.view.ConnectionsWanted, cp)
	}

	// The packs the exporting core had: informational. A personal file's
	// header adds the packs the team's does not name.
	packHash := map[string]string{}
	for _, f := range files {
		for id, h := range f.b.Packs {
			if _, ok := packHash[id]; !ok {
				packHash[id] = h
			}
		}
	}
	packIDs := make([]string, 0, len(packHash))
	for id := range packHash {
		packIDs = append(packIDs, id)
	}
	sort.Strings(packIDs)
	for _, id := range packIDs {
		pp := BundlePackPlan{PackID: id, Bundle: packHash[id], State: "missing"}
		if a.packs[id] != nil {
			row, err := p.GetPack(id)
			switch {
			case errors.Is(err, storage.ErrNotFound):
			case err != nil:
				return nil, err
			default:
				pp.Local = nstr(row.ContentHash)
				pp.State = "differs"
				if row.ContentHash == pp.Bundle {
					pp.State = "same"
				}
			}
		}
		w.view.Packs = append(w.view.Packs, pp)
	}
	return w, nil
}
