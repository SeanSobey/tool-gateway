package sqlite

import (
	"encoding/json"
	"fmt"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// policyRows is the handle for one owner's policy rows and profiles: a
// tenant, or the platform (owner ""). Every statement carries the owner
// condition below, which for the platform matches only rows whose tenant_id
// is null and for a tenant only that tenant's rows.
type policyRows struct {
	t        *tx
	owner    string
	platform bool
}

// ownerWhere is the owner condition; it takes the owner twice.
const ownerWhere = `((? = '' AND tenant_id IS NULL) OR tenant_id = ?)`

func (s *policyRows) Owner() string { return s.owner }

// check refuses a tenant handle with no tenant, and a row of another owner.
func (s *policyRows) check(rowTenant *string) error {
	if s.owner == "" && !s.platform {
		return errNoTenant
	}
	if rowTenant == nil {
		return nil
	}
	if *rowTenant == "" {
		*rowTenant = s.owner
		return nil
	}
	if *rowTenant != s.owner {
		return fmt.Errorf("storage: a row of owner %q written through the handle of owner %q", *rowTenant, s.owner)
	}
	return nil
}

func (s *policyRows) GetPolicy() (*storage.Policy, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	p, err := scanPolicy(s.t.q.QueryRow(`SELECT `+policyCols+` FROM policy WHERE `+ownerWhere, s.owner, s.owner))
	return p, notFound(err)
}

func (s *policyRows) InsertPolicy(p *storage.Policy) error {
	if err := s.check(&p.TenantID); err != nil {
		return err
	}
	_, err := s.t.exec(`INSERT INTO policy (`+policyCols+`) VALUES (?, ?, ?, ?, ?)`,
		p.ID, nullStr(p.TenantID), p.Name, nullStr(p.CurrentVersionID), ts(p.CreatedAt))
	return err
}

func (s *policyRows) SetCurrentVersion(policyID, versionID string) error {
	if err := s.check(nil); err != nil {
		return err
	}
	// The version must belong to this policy and this owner.
	var n int
	if err := s.t.q.QueryRow(`SELECT COUNT(*) FROM policy_version WHERE id = ? AND policy_id = ? AND `+ownerWhere,
		versionID, policyID, s.owner, s.owner).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return storage.ErrNotFound
	}
	return one(s.t.exec(`UPDATE policy SET current_version_id = ? WHERE id = ? AND `+ownerWhere, versionID, policyID, s.owner, s.owner))
}

func (s *policyRows) InsertPolicyVersion(v *storage.PolicyVersion) error {
	if err := s.check(&v.TenantID); err != nil {
		return err
	}
	_, err := s.t.exec(`INSERT INTO policy_version (`+policyVersionCols+`)
SELECT ?, id, tenant_id, ?, ?, ?, ? FROM policy WHERE id = ? AND `+ownerWhere,
		v.ID, v.Number, nullStr(v.AuthorPersonID), v.Reason, ts(v.CreatedAt), v.PolicyID, s.owner, s.owner)
	if err != nil {
		return err
	}
	// The INSERT ... SELECT wrote nothing if the policy is another owner's.
	_, err = s.GetPolicyVersion(v.ID)
	return err
}

func (s *policyRows) GetPolicyVersion(id string) (*storage.PolicyVersion, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	v, err := scanPolicyVersion(s.t.q.QueryRow(`SELECT `+policyVersionCols+` FROM policy_version WHERE id = ? AND `+ownerWhere, id, s.owner, s.owner))
	return v, notFound(err)
}

func (s *policyRows) PolicyVersionByNumber(policyID string, number int) (*storage.PolicyVersion, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	v, err := scanPolicyVersion(s.t.q.QueryRow(`SELECT `+policyVersionCols+` FROM policy_version
WHERE policy_id = ? AND number = ? AND `+ownerWhere, policyID, number, s.owner, s.owner))
	return v, notFound(err)
}

func (s *policyRows) ListPolicyVersions(policyID string) ([]*storage.PolicyVersion, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanPolicyVersion, `SELECT `+policyVersionCols+` FROM policy_version
WHERE policy_id = ? AND `+ownerWhere+` ORDER BY number DESC`, policyID, s.owner, s.owner)
}

func jsonText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

// versionOwned checks that a version belongs to this owner before a row is
// added to it.
func (s *policyRows) versionOwned(versionID string) error {
	_, err := s.GetPolicyVersion(versionID)
	return err
}

// InsertRule writes a rule and, for a listed one (non-nil
// EnvironmentIDs), its environments as rule_environment rows; the legacy
// environment_id column is written null (migration 0010).
func (s *policyRows) InsertRule(r *storage.Rule) error {
	if err := s.check(&r.TenantID); err != nil {
		return err
	}
	if r.EnvironmentIDs != nil && len(r.EnvironmentIDs) == 0 {
		return storage.ErrNoEnvironments
	}
	if err := s.versionOwned(r.PolicyVersionID); err != nil {
		return err
	}
	effect, approval := storedEffect(r.Effect)
	if _, err := s.t.exec(`INSERT INTO rule (`+ruleCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?)`,
		r.ID, r.PolicyVersionID, nullStr(r.TenantID), r.Position, effect, r.SubjectKind, nullStr(r.SubjectID), r.PackID,
		r.CommandPattern, nullStr(r.VersionRange), jsonText(r.ArgumentConstraints), jsonText(r.Limits),
		b2i(r.EnvironmentIDs != nil), approval); err != nil {
		return err
	}
	for _, env := range r.EnvironmentIDs {
		// Written only beside a listed rule of this owner.
		if err := one(s.t.exec(`INSERT INTO rule_environment (rule_id, tenant_id, environment_id)
SELECT id, tenant_id, ? FROM rule WHERE id = ? AND environments_listed = 1 AND `+ownerWhere, env, r.ID, s.owner, s.owner)); err != nil {
			return fmt.Errorf("rule %s, environment %q: %w", r.ID, env, err)
		}
	}
	return nil
}

func (s *policyRows) ListRules(versionID string) ([]*storage.Rule, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	rules, err := collect(s.t.q, scanRule, `SELECT `+ruleCols+` FROM rule WHERE policy_version_id = ? AND `+ownerWhere+` ORDER BY position`,
		versionID, s.owner, s.owner)
	if err != nil {
		return nil, err
	}
	lists, err := environmentLists(s.t.q, `SELECT j.rule_id, j.environment_id FROM rule_environment j
JOIN rule p ON p.id = j.rule_id
JOIN environment e ON e.id = j.environment_id
WHERE p.policy_version_id = ? AND `+ownerOf("p")+` AND `+ownerOf("j")+environmentListOrder,
		versionID, s.owner, s.owner, s.owner, s.owner)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		r.EnvironmentIDs = fillList(r.EnvironmentIDs, lists[r.ID])
	}
	return rules, nil
}

func (s *policyRows) GetRule(id string) (*storage.Rule, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	r, err := scanRule(s.t.q.QueryRow(`SELECT `+ruleCols+` FROM rule WHERE id = ? AND `+ownerWhere, id, s.owner, s.owner))
	if err != nil {
		return nil, notFound(err)
	}
	lists, err := environmentLists(s.t.q, `SELECT j.rule_id, j.environment_id FROM rule_environment j
JOIN rule p ON p.id = j.rule_id
JOIN environment e ON e.id = j.environment_id
WHERE j.rule_id = ? AND `+ownerOf("p")+` AND `+ownerOf("j")+environmentListOrder,
		id, s.owner, s.owner, s.owner, s.owner)
	if err != nil {
		return nil, err
	}
	r.EnvironmentIDs = fillList(r.EnvironmentIDs, lists[r.ID])
	return r, nil
}

// InsertWhitelistEntry writes an entry and its environments, as InsertRule.
func (s *policyRows) InsertWhitelistEntry(e *storage.WhitelistEntry) error {
	if err := s.check(&e.TenantID); err != nil {
		return err
	}
	if e.EnvironmentIDs != nil && len(e.EnvironmentIDs) == 0 {
		return storage.ErrNoEnvironments
	}
	if err := s.versionOwned(e.PolicyVersionID); err != nil {
		return err
	}
	// An entry built without an access is a read entry (migration 0011);
	// the column's CHECK refuses anything but read and write.
	e.Access = storage.AccessOf(e)
	if _, err := s.t.exec(`INSERT INTO whitelist_entry (`+whitelistCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
		e.ID, e.PolicyVersionID, nullStr(e.TenantID), e.Position, e.SubjectKind, nullStr(e.SubjectID), e.PackID, e.TargetKind,
		e.Pattern, nullStr(e.ParentTarget), b2i(e.EnvironmentIDs != nil), e.Access); err != nil {
		return err
	}
	for _, env := range e.EnvironmentIDs {
		if err := one(s.t.exec(`INSERT INTO whitelist_entry_environment (whitelist_entry_id, tenant_id, environment_id)
SELECT id, tenant_id, ? FROM whitelist_entry WHERE id = ? AND environments_listed = 1 AND `+ownerWhere, env, e.ID, s.owner, s.owner)); err != nil {
			return fmt.Errorf("whitelist entry %s, environment %q: %w", e.ID, env, err)
		}
	}
	return nil
}

func (s *policyRows) ListWhitelist(versionID string) ([]*storage.WhitelistEntry, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	entries, err := collect(s.t.q, scanWhitelist, `SELECT `+whitelistCols+` FROM whitelist_entry WHERE policy_version_id = ? AND `+ownerWhere+` ORDER BY position`,
		versionID, s.owner, s.owner)
	if err != nil {
		return nil, err
	}
	lists, err := environmentLists(s.t.q, `SELECT j.whitelist_entry_id, j.environment_id FROM whitelist_entry_environment j
JOIN whitelist_entry p ON p.id = j.whitelist_entry_id
JOIN environment e ON e.id = j.environment_id
WHERE p.policy_version_id = ? AND `+ownerOf("p")+` AND `+ownerOf("j")+environmentListOrder,
		versionID, s.owner, s.owner, s.owner, s.owner)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		e.EnvironmentIDs = fillList(e.EnvironmentIDs, lists[e.ID])
	}
	return entries, nil
}

func (s *policyRows) GetWhitelistEntry(id string) (*storage.WhitelistEntry, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	e, err := scanWhitelist(s.t.q.QueryRow(`SELECT `+whitelistCols+` FROM whitelist_entry WHERE id = ? AND `+ownerWhere, id, s.owner, s.owner))
	if err != nil {
		return nil, notFound(err)
	}
	lists, err := environmentLists(s.t.q, `SELECT j.whitelist_entry_id, j.environment_id FROM whitelist_entry_environment j
JOIN whitelist_entry p ON p.id = j.whitelist_entry_id
JOIN environment e ON e.id = j.environment_id
WHERE j.whitelist_entry_id = ? AND `+ownerOf("p")+` AND `+ownerOf("j")+environmentListOrder,
		id, s.owner, s.owner, s.owner, s.owner)
	if err != nil {
		return nil, err
	}
	e.EnvironmentIDs = fillList(e.EnvironmentIDs, lists[e.ID])
	return e, nil
}

func (s *policyRows) InsertProfile(p *storage.Profile) error {
	if err := s.check(&p.TenantID); err != nil {
		return err
	}
	_, err := s.t.exec(`INSERT INTO profile (`+profileCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, nullStr(p.TenantID), p.Name, p.Description, p.Status, ts(p.CreatedAt))
	return err
}

func (s *policyRows) SetProfileStatus(id, status string) error {
	if err := s.check(nil); err != nil {
		return err
	}
	return one(s.t.exec(`UPDATE profile SET status = ? WHERE id = ? AND `+ownerWhere, status, id, s.owner, s.owner))
}

func (s *policyRows) GetProfile(id string) (*storage.Profile, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	p, err := scanProfile(s.t.q.QueryRow(`SELECT `+profileCols+` FROM profile WHERE id = ? AND `+ownerWhere, id, s.owner, s.owner))
	return p, notFound(err)
}

func (s *policyRows) FindProfileByName(name string) (*storage.Profile, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	p, err := scanProfile(s.t.q.QueryRow(`SELECT `+profileCols+` FROM profile WHERE name = ? AND `+ownerWhere, name, s.owner, s.owner))
	return p, notFound(err)
}

func (s *policyRows) ListProfiles() ([]*storage.Profile, error) {
	if err := s.check(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanProfile, `SELECT `+profileCols+` FROM profile WHERE `+ownerWhere+` ORDER BY name`, s.owner, s.owner)
}

func (s *policyRows) AppendAudit(e *storage.AuditEvent) error {
	if err := s.check(nil); err != nil {
		return err
	}
	return appendAudit(s.t, s.owner, e)
}

// ---- command settings (tenant only) ----

// GetCommandSetting reads one row: environmentID "" is the row that covers
// every environment (environment_id null), never an environment's.
func (s *tenantScope) GetCommandSetting(packID, path, environmentID string) (*storage.CommandSetting, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	c, err := scanCommandSetting(s.t.q.QueryRow(`SELECT `+commandSettingCols+` FROM command_setting
WHERE tenant_id = ? AND pack_id = ? AND command_path = ? AND COALESCE(environment_id, '') = ?`, s.id, packID, path, environmentID))
	return c, notFound(err)
}

func (s *tenantScope) ListCommandSettings(packID string) ([]*storage.CommandSetting, error) {
	if err := s.bind(nil); err != nil {
		return nil, err
	}
	return collect(s.t.q, scanCommandSetting, `SELECT `+commandSettingCols+` FROM command_setting
WHERE tenant_id = ? AND (? = '' OR pack_id = ?) ORDER BY pack_id, command_path, COALESCE(environment_id, '')`, s.id, packID, packID)
}

// PutCommandSetting upserts on the unique index command_setting_key (tenant,
// pack, path, and the environment with null read as the empty text): an
// expression index as the conflict target, which SQLite's upsert takes when
// the target matches the index exactly (TestCommandSettingPerEnvironment).
func (s *tenantScope) PutCommandSetting(c *storage.CommandSetting) error {
	if err := s.bind(&c.TenantID); err != nil {
		return err
	}
	_, err := s.t.exec(`INSERT INTO command_setting (`+commandSettingCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (tenant_id, pack_id, command_path, COALESCE(environment_id, '')) DO UPDATE SET enabled = excluded.enabled,
    changed_by = excluded.changed_by, changed_at = excluded.changed_at`,
		c.TenantID, c.PackID, c.CommandPath, nullStr(c.EnvironmentID), b2i(c.Enabled), nullStr(c.ChangedBy), nullTime(c.ChangedAt))
	return err
}

// ---- scanning ----

const profileCols = `id, tenant_id, name, description, status, created_at`

func scanProfile(s scanner) (*storage.Profile, error) {
	p := &storage.Profile{}
	err := s.Scan(&p.ID, strCol{&p.TenantID}, &p.Name, &p.Description, &p.Status, timeCol{&p.CreatedAt})
	return orNil(p, err)
}

const policyCols = `id, tenant_id, name, current_version_id, created_at`

func scanPolicy(s scanner) (*storage.Policy, error) {
	p := &storage.Policy{}
	err := s.Scan(&p.ID, strCol{&p.TenantID}, &p.Name, strCol{&p.CurrentVersionID}, timeCol{&p.CreatedAt})
	return orNil(p, err)
}

const policyVersionCols = `id, policy_id, tenant_id, number, author_person_id, reason, created_at`

func scanPolicyVersion(s scanner) (*storage.PolicyVersion, error) {
	v := &storage.PolicyVersion{}
	err := s.Scan(&v.ID, &v.PolicyID, strCol{&v.TenantID}, &v.Number, strCol{&v.AuthorPersonID}, &v.Reason, timeCol{&v.CreatedAt})
	return orNil(v, err)
}

// ruleCols: environment_id is the legacy column (migration 0010), written
// null and read only to tell whether the row is listed; approval is
// migration 0012's (an approval rule is effect allow with approval 1).
const ruleCols = `id, policy_version_id, tenant_id, position, effect, subject_kind, subject_id, pack_id, command_pattern,
    version_range, environment_id, argument_constraints, limits, environments_listed, approval`

// scanRule reads a rule with an empty, non-nil EnvironmentIDs when it is
// listed (listedOf), nil otherwise; the caller fills the list. A row with
// approval set reads as effect approval (D153, migration 0012).
func scanRule(s scanner) (*storage.Rule, error) {
	r := &storage.Rule{}
	var legacy string
	var listed, approval bool
	err := s.Scan(&r.ID, &r.PolicyVersionID, strCol{&r.TenantID}, &r.Position, &r.Effect, &r.SubjectKind, strCol{&r.SubjectID},
		&r.PackID, &r.CommandPattern, strCol{&r.VersionRange}, strCol{&legacy}, rawCol{&r.ArgumentConstraints}, rawCol{&r.Limits},
		boolCol{&listed}, boolCol{&approval})
	r.EnvironmentIDs = listedOf(listed, legacy)
	if err == nil && approval {
		if r.Effect != storage.EffectAllow {
			// The column's CHECK refuses it; never read one as a grant.
			return nil, fmt.Errorf("storage: rule %s has approval set on effect %q", r.ID, r.Effect)
		}
		r.Effect = storage.EffectApproval
	}
	return orNil(r, err)
}

// storedEffect is how a rule's effect is written (migration 0012): an
// approval rule as effect allow with approval 1, any other as it is.
func storedEffect(effect string) (string, int) {
	if effect == storage.EffectApproval {
		return storage.EffectAllow, 1
	}
	return effect, 0
}

// whitelistCols: environment_id is the legacy column, as for ruleCols;
// access is migration 0011's.
const whitelistCols = `id, policy_version_id, tenant_id, position, subject_kind, subject_id, pack_id, target_kind, pattern, environment_id,
    parent_target, environments_listed, access`

func scanWhitelist(s scanner) (*storage.WhitelistEntry, error) {
	e := &storage.WhitelistEntry{}
	var legacy string
	var listed bool
	err := s.Scan(&e.ID, &e.PolicyVersionID, strCol{&e.TenantID}, &e.Position, &e.SubjectKind, strCol{&e.SubjectID}, &e.PackID,
		&e.TargetKind, &e.Pattern, strCol{&legacy}, strCol{&e.ParentTarget}, boolCol{&listed}, &e.Access)
	e.EnvironmentIDs = listedOf(listed, legacy)
	return orNil(e, err)
}

const commandSettingCols = `tenant_id, pack_id, command_path, environment_id, enabled, changed_by, changed_at`

func scanCommandSetting(s scanner) (*storage.CommandSetting, error) {
	c := &storage.CommandSetting{}
	err := s.Scan(&c.TenantID, &c.PackID, &c.CommandPath, strCol{&c.EnvironmentID}, boolCol{&c.Enabled}, strCol{&c.ChangedBy},
		ptrTimeCol{&c.ChangedAt})
	return orNil(c, err)
}
