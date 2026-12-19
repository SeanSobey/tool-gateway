-- D153: approvals. See docs/data-model.md, section 29,
-- and architecture.md section 9, "Approvals". Same conventions as 0001:
-- times are fixed-width UTC text, JSON as text, ids made by the core.
--
-- One row per request that needed a person's approval. It is reached only
-- through the tenant-bound handle. The binding (tenant, person, profile,
-- environment, connection, backend version and request_hash) and what the
-- person was shown never change after the insert. Decisions are audit
-- events in the tenant's chain (approval.request, approval.approve,
-- approval.reject, approval.cancel), not a second table. The text of a
-- content value is never here: content holds lengths and hashes, and the
-- text a person reads before approving is kept in the state folder
-- (TG_HOME/approvals/<id>/) until the request is decided or expires.
--
-- environment_id, connection_id and backend_version_id carry no foreign
-- key: they are a snapshot of what the request was decided under, and a
-- re-key of the environments (D85) or a moved pin makes them name nothing
-- the next request has, so the approval matches no rerun (fails closed).
CREATE TABLE approval_request (
    id                    TEXT PRIMARY KEY,
    tenant_id             TEXT NOT NULL REFERENCES tenant (id),
    person_id             TEXT NOT NULL REFERENCES person (id),
    profile_id            TEXT,
    environment_id        TEXT,
    connection_id         TEXT NOT NULL,
    backend_version_id    TEXT,
    request_hash          TEXT NOT NULL,
    pack_id               TEXT NOT NULL,
    command_path          TEXT NOT NULL,
    target_kind           TEXT,
    target                TEXT,
    secondary_target_kind TEXT,
    secondary_target      TEXT,
    arguments             TEXT NOT NULL,
    content               TEXT,
    rule_id               TEXT,
    policy_version_id     TEXT,
    risk                  TEXT,
    client                TEXT,
    state                 TEXT NOT NULL CHECK (state IN ('pending', 'approved', 'rejected', 'expired', 'cancelled', 'used')),
    created_at            TEXT NOT NULL,
    expires_at            TEXT NOT NULL,
    decided_at            TEXT,
    decided_by            TEXT REFERENCES person (id),
    reason                TEXT,
    used_at               TEXT,
    execution_id          TEXT
);
CREATE INDEX approval_request_by_tenant ON approval_request (tenant_id, id);
CREATE INDEX approval_request_by_binding ON approval_request (tenant_id, person_id, request_hash, state);
CREATE INDEX approval_request_by_state ON approval_request (tenant_id, state, expires_at);

-- A rule's approval effect. rule.effect's CHECK (0002) takes allow and deny
-- only, and SQLite cannot widen a CHECK without rebuilding the table, which
-- rule_environment references (0010) and the guard triggers cover. So an
-- approval rule is stored as effect 'allow' with approval = 1, and the
-- store reads it back as effect approval (storage.EffectApproval); a deny
-- is never an approval. rule_no_update (0002) covers the new column. A core
-- older than this migration refuses the database (storage.ErrTooNew), so
-- none ever reads an approval rule as a plain allow.
ALTER TABLE rule ADD COLUMN approval INTEGER NOT NULL DEFAULT 0 CHECK (approval IN (0, 1) AND (approval = 0 OR effect = 'allow'));

-- An execution names the approval it used (null when none) and says whether
-- it was a dry run (a flag the pack marks side_effect_free, which made the
-- write need no approval). Both are filled before the insert: execution
-- rows are insert-only (0001), and execution_no_update covers the new
-- columns.
ALTER TABLE execution ADD COLUMN approval_id TEXT;
ALTER TABLE execution ADD COLUMN dry_run INTEGER NOT NULL DEFAULT 0 CHECK (dry_run IN (0, 1));

-- A request is never deleted, and what binds it or what the person was
-- shown never changes.
CREATE TRIGGER approval_request_no_delete BEFORE DELETE ON approval_request
BEGIN SELECT RAISE(ABORT, 'approval requests are never deleted'); END;
CREATE TRIGGER approval_request_fixed BEFORE UPDATE OF id, tenant_id, person_id, profile_id, environment_id, connection_id,
    backend_version_id, request_hash, pack_id, command_path, target_kind, target, secondary_target_kind, secondary_target,
    arguments, content, rule_id, policy_version_id, risk, client, created_at ON approval_request
BEGIN SELECT RAISE(ABORT, 'an approval request is never changed: a changed request is a new one'); END;

-- The state moves only forward: pending to approved, rejected, cancelled or
-- expired; approved to used or expired. The one move back: used to
-- approved, when the backend never started, which clears used_at and
-- execution_id.
CREATE TRIGGER approval_request_state BEFORE UPDATE OF state ON approval_request
WHEN NOT ((OLD.state = 'pending' AND NEW.state IN ('approved', 'rejected', 'cancelled', 'expired'))
       OR (OLD.state = 'approved' AND NEW.state IN ('used', 'expired'))
       OR (OLD.state = 'used' AND NEW.state = 'approved' AND NEW.used_at IS NULL AND NEW.execution_id IS NULL))
BEGIN SELECT RAISE(ABORT, 'an approval request moves only from pending to approved, rejected, cancelled or expired, and from approved to used or expired'); END;

-- Who decided, when and why is written once, when a pending request is
-- decided.
CREATE TRIGGER approval_request_decided BEFORE UPDATE OF decided_at, decided_by, reason ON approval_request
WHEN OLD.state <> 'pending' OR NEW.state NOT IN ('approved', 'rejected', 'cancelled')
BEGIN SELECT RAISE(ABORT, 'a decision is recorded once, when a pending request is decided'); END;

-- The deadline changes once: when a pending request is approved, it becomes
-- the time by which the approved one must be used.
CREATE TRIGGER approval_request_expiry BEFORE UPDATE OF expires_at ON approval_request
WHEN NOT (OLD.state = 'pending' AND NEW.state = 'approved')
BEGIN SELECT RAISE(ABORT, 'an approval request''s deadline changes only when it is approved'); END;

-- The run that used an approval is written when it is used, and cleared
-- only when that run's backend never started.
CREATE TRIGGER approval_request_use BEFORE UPDATE OF used_at, execution_id ON approval_request
WHEN NOT ((OLD.state = 'approved' AND NEW.state = 'used') OR (OLD.state = 'used' AND NEW.state = 'approved'))
BEGIN SELECT RAISE(ABORT, 'an approval request''s run is written only when it is used, or given back'); END;
