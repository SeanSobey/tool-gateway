package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/SeanSobey/tool-gateway/internal/storage"
)

// Helpers that turn Go values into column values and back. Empty strings and
// nil times are stored as NULL.

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return storage.FormatTime(*t)
}

func ts(t time.Time) string { return storage.FormatTime(t) }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullJSON(raw json.RawMessage) any {
	if raw == nil {
		return nil
	}
	return string(raw)
}

// timeCol reads a NOT NULL time column.
type timeCol struct{ t *time.Time }

func (c timeCol) Scan(v any) error {
	var s sql.NullString
	if err := s.Scan(v); err != nil {
		return err
	}
	if !s.Valid {
		*c.t = time.Time{}
		return nil
	}
	t, err := storage.ParseTime(s.String)
	*c.t = t
	return err
}

// ptrTimeCol reads a nullable time column.
type ptrTimeCol struct{ t **time.Time }

func (c ptrTimeCol) Scan(v any) error {
	var s sql.NullString
	if err := s.Scan(v); err != nil {
		return err
	}
	if !s.Valid {
		*c.t = nil
		return nil
	}
	t, err := storage.ParseTime(s.String)
	if err != nil {
		return err
	}
	*c.t = &t
	return nil
}

// strCol reads a nullable text column into a string ("" for NULL).
type strCol struct{ s *string }

func (c strCol) Scan(v any) error {
	var s sql.NullString
	if err := s.Scan(v); err != nil {
		return err
	}
	*c.s = s.String
	return nil
}

// boolCol reads an integer 0/1 column.
type boolCol struct{ b *bool }

func (c boolCol) Scan(v any) error {
	var n sql.NullInt64
	if err := n.Scan(v); err != nil {
		return err
	}
	*c.b = n.Int64 != 0
	return nil
}

// rawCol reads a nullable JSON text column (nil for NULL).
type rawCol struct{ r *json.RawMessage }

func (c rawCol) Scan(v any) error {
	var s sql.NullString
	if err := s.Scan(v); err != nil {
		return err
	}
	if !s.Valid {
		*c.r = nil
		return nil
	}
	*c.r = json.RawMessage(s.String)
	return nil
}

// int64Col reads a nullable integer column (0 for NULL).
type int64Col struct{ n *int64 }

func (c int64Col) Scan(v any) error {
	var n sql.NullInt64
	if err := n.Scan(v); err != nil {
		return err
	}
	*c.n = n.Int64
	return nil
}

type scanner interface{ Scan(dest ...any) error }

const tenantCols = `id, kind, name, status, created_at`

func scanTenant(s scanner) (*storage.Tenant, error) {
	t := &storage.Tenant{}
	err := s.Scan(&t.ID, &t.Kind, &t.Name, &t.Status, timeCol{&t.CreatedAt})
	return orNil(t, err)
}

const personCols = `id, display_name, external_id, is_platform_admin, status, default_tenant_id, default_profile_id`

func scanPerson(s scanner) (*storage.Person, error) {
	p := &storage.Person{}
	err := s.Scan(&p.ID, &p.DisplayName, &p.ExternalID, boolCol{&p.IsPlatformAdmin}, &p.Status, strCol{&p.DefaultTenantID}, strCol{&p.DefaultProfileID})
	return orNil(p, err)
}

const membershipCols = `person_id, tenant_id, role, since, until`

func scanMembership(s scanner) (*storage.Membership, error) {
	m := &storage.Membership{}
	err := s.Scan(&m.PersonID, &m.TenantID, &m.Role, timeCol{&m.Since}, ptrTimeCol{&m.Until})
	return orNil(m, err)
}

const environmentCols = `id, tenant_id, label, is_production, description, position, status, retired_at`

// environmentOrder lists active environments first, each group by position.
const environmentOrder = ` ORDER BY status <> 'active', position, id`

func scanEnvironment(s scanner) (*storage.Environment, error) {
	e := &storage.Environment{}
	err := s.Scan(&e.ID, strCol{&e.TenantID}, &e.Label, boolCol{&e.IsProduction}, &e.Description, &e.Position, &e.Status,
		ptrTimeCol{&e.RetiredAt})
	return orNil(e, err)
}

const credentialCols = `id, tenant_id, provider, locator, expires_at, rotated_at, last_check_at, last_check_status, variables, removed_at`

func scanCredential(s scanner) (*storage.CredentialRef, error) {
	c := &storage.CredentialRef{}
	var vars string
	err := s.Scan(&c.ID, &c.TenantID, &c.Provider, &c.Locator, ptrTimeCol{&c.ExpiresAt}, ptrTimeCol{&c.RotatedAt},
		ptrTimeCol{&c.LastCheckAt}, strCol{&c.LastCheckStatus}, &vars, ptrTimeCol{&c.RemovedAt})
	if err == nil {
		if jerr := json.Unmarshal([]byte(vars), &c.Variables); jerr != nil {
			err = fmt.Errorf("credential_ref %s: variables: %w", c.ID, jerr)
		}
	}
	if c.Variables == nil {
		c.Variables = []string{}
	}
	return orNil(c, err)
}

const connectionCols = `id, tenant_id, pack_id, environment_id, name, upstream_url, credential_ref_id, backend_version_id,
    require_exact_grammar, settings, status, last_health_at, last_health_status, created_at`

func scanConnection(s scanner) (*storage.Connection, error) {
	c := &storage.Connection{}
	err := s.Scan(&c.ID, &c.TenantID, &c.PackID, strCol{&c.EnvironmentID}, &c.Name, &c.UpstreamURL, &c.CredentialRefID,
		strCol{&c.BackendVersionID}, boolCol{&c.RequireExactGrammar}, rawCol{&c.Settings}, &c.Status,
		ptrTimeCol{&c.LastHealthAt}, &c.LastHealthStatus, timeCol{&c.CreatedAt})
	return orNil(c, err)
}

const packCols = `id, adapter_kind, title, target_kinds, content_hash, loaded_at`

func scanPack(s scanner) (*storage.Pack, error) {
	p := &storage.Pack{}
	var kinds string
	if err := s.Scan(&p.ID, &p.AdapterKind, &p.Title, &kinds, &p.ContentHash, timeCol{&p.LoadedAt}); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(kinds), &p.TargetKinds); err != nil {
		return nil, err
	}
	if p.TargetKinds == nil {
		p.TargetKinds = []string{}
	}
	return p, nil
}

const backendVersionCols = `id, pack_id, version, origin, source_url, checksum, install_path, status, checked_at,
    executable_checksum, status_reason`

func scanBackendVersion(s scanner) (*storage.BackendVersion, error) {
	v := &storage.BackendVersion{}
	err := s.Scan(&v.ID, &v.PackID, &v.Version, &v.Origin, strCol{&v.SourceURL}, strCol{&v.Checksum}, &v.InstallPath,
		&v.Status, ptrTimeCol{&v.CheckedAt}, strCol{&v.ExecutableChecksum}, strCol{&v.StatusReason})
	return orNil(v, err)
}

const grammarCols = `id, pack_id, file, version_range, content_hash, loaded_at`

func scanGrammar(s scanner) (*storage.Grammar, error) {
	g := &storage.Grammar{}
	err := s.Scan(&g.ID, &g.PackID, &g.File, &g.VersionRange, &g.ContentHash, timeCol{&g.LoadedAt})
	return orNil(g, err)
}

const commandCols = `id, grammar_id, pack_id, path, operation, risk, target_args, exposes_credentials, needs_local_files,
    cache_seconds, schema, schema_hash, description, review_state, first_seen_at, changed_at, free_form`

func scanCommand(s scanner) (*storage.Command, error) {
	c := &storage.Command{}
	err := s.Scan(&c.ID, &c.GrammarID, &c.PackID, &c.Path, &c.Operation, &c.Risk, rawCol{&c.TargetArgs},
		boolCol{&c.ExposesCredentials}, boolCol{&c.NeedsLocalFiles}, &c.CacheSeconds, rawCol{&c.Schema}, &c.SchemaHash,
		&c.Description, &c.ReviewState, timeCol{&c.FirstSeenAt}, timeCol{&c.ChangedAt}, boolCol{&c.FreeForm})
	return orNil(c, err)
}

const executionCols = `id, tenant_id, person_id, session_id, scope_id, trace_id, pack_id, command_path, connection_id,
    environment_id, backend_version_id, grammar_id, unverified_version, target_kind, target, operation, risk,
    arguments, request_hash, decision, decision_source, policy_version_id, rule_id, whitelist_entry_id,
    decision_reason, status, exit_code, started_at, gateway_ms, backend_ms, result_bytes, truncated, cache_hit, error,
    effective_limits, secondary_target_kind, secondary_target, secondary_whitelist_entry_id, seq, free_form_positions,
    result_ref, result_url, content, approval_id, dry_run`

func scanExecution(s scanner) (*storage.Execution, error) {
	e := &storage.Execution{}
	var args, freeForm, content json.RawMessage
	var exit int64
	err := s.Scan(&e.ID, &e.TenantID, strCol{&e.PersonID}, strCol{&e.SessionID}, strCol{&e.ScopeID}, &e.TraceID,
		strCol{&e.PackID}, strCol{&e.CommandPath}, strCol{&e.ConnectionID}, strCol{&e.EnvironmentID},
		strCol{&e.BackendVersionID}, strCol{&e.GrammarID}, boolCol{&e.Unverified}, strCol{&e.TargetKind},
		strCol{&e.Target}, strCol{&e.Operation}, strCol{&e.Risk}, rawCol{&args}, strCol{&e.RequestHash},
		&e.Decision, &e.DecisionSource, strCol{&e.PolicyVersionID}, strCol{&e.RuleID}, strCol{&e.WhitelistEntryID},
		&e.DecisionReason, &e.Status, int64Col{&exit}, timeCol{&e.StartedAt}, &e.GatewayMS, int64Col{&e.BackendMS},
		&e.ResultBytes, boolCol{&e.Truncated}, boolCol{&e.CacheHit}, strCol{&e.Error}, rawCol{&e.EffectiveLimits},
		strCol{&e.SecondaryTargetKind}, strCol{&e.SecondaryTarget}, strCol{&e.SecondaryWhitelistEntryID},
		int64Col{&e.Seq}, rawCol{&freeForm}, strCol{&e.ResultRef}, strCol{&e.ResultURL}, rawCol{&content},
		strCol{&e.ApprovalID}, boolCol{&e.DryRun})
	if err != nil {
		return nil, err
	}
	if content != nil {
		if err := json.Unmarshal(content, &e.Content); err != nil {
			return nil, err
		}
	}
	e.ExitCode = int(exit)
	if args != nil {
		if err := json.Unmarshal(args, &e.Arguments); err != nil {
			return nil, err
		}
	}
	if freeForm != nil {
		if err := json.Unmarshal(freeForm, &e.FreeFormPositions); err != nil {
			return nil, err
		}
	}
	return e, nil
}

const auditCols = `seq, id, tenant_id, actor_person_id, action, object_kind, object_id, before, after, reason, at, prev_hash, hash`

func scanAudit(s scanner) (*storage.AuditEvent, error) {
	e := &storage.AuditEvent{}
	err := s.Scan(&e.Seq, &e.ID, strCol{&e.TenantID}, strCol{&e.ActorPersonID}, &e.Action, &e.ObjectKind, &e.ObjectID,
		rawCol{&e.Before}, rawCol{&e.After}, &e.Reason, timeCol{&e.At}, &e.PrevHash, &e.Hash)
	return orNil(e, err)
}

// collect runs a query and scans every row with fn.
func collect[T any](q *sql.Tx, fn func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, err := fn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// limitOf gives the number of rows to fetch for a page: one more than asked,
// so the caller can tell whether another page follows.
func limitOf(n int) int {
	if n <= 0 || n > 1000 {
		n = 1000
	}
	return n + 1
}

// orNil returns the row, or nil with the error, so a failed scan never
// hands back a zero row that looks real.
func orNil[T any](row *T, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	return row, nil
}
