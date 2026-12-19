-- Scopes schema: session tokens, subagent scopes, and the effective limits
-- of an execution. See docs/data-model.md sections 7 and 14. Same
-- conventions as 0001: times are fixed-width UTC text, JSON as text, ids
-- made by the core.
--
-- Only the hex SHA-256 of a token is stored; the token itself is shown once
-- when it is issued.

-- A token hash names at most one session. Sessions made before tokens
-- existed have none and can never authenticate.
CREATE UNIQUE INDEX session_by_token ON session (token_hash) WHERE token_hash IS NOT NULL;

CREATE TABLE scope (
    id                TEXT PRIMARY KEY,
    tenant_id         TEXT NOT NULL REFERENCES tenant (id),
    session_id        TEXT NOT NULL REFERENCES session (id),
    parent_scope_id   TEXT REFERENCES scope (id),
    person_id         TEXT NOT NULL REFERENCES person (id),
    allowed_commands  TEXT NOT NULL,
    allowed_targets   TEXT NOT NULL,
    environment_id    TEXT REFERENCES environment (id),
    max_calls         INTEGER NOT NULL CHECK (max_calls >= 1),
    calls_used        INTEGER NOT NULL DEFAULT 0 CHECK (calls_used >= 0 AND calls_used <= max_calls),
    token_hash        TEXT NOT NULL UNIQUE,
    created_at        TEXT NOT NULL,
    expires_at        TEXT NOT NULL,
    revoked_at        TEXT
);
CREATE INDEX scope_by_tenant ON scope (tenant_id, id);
CREATE INDEX scope_by_parent ON scope (parent_scope_id);
CREATE INDEX scope_by_session ON scope (session_id);

-- The limits a request ran under, when a rule made them tighter than the
-- pack's defaults. Null otherwise.
ALTER TABLE execution ADD COLUMN effective_limits TEXT;

-- A scope and a session change only by counting a call (or giving back one
-- whose backend never started) or being revoked;
-- a revocation is never undone and a count goes down by at most one at a
-- time. Neither is
-- ever deleted.
CREATE TRIGGER scope_no_delete BEFORE DELETE ON scope
BEGIN SELECT RAISE(ABORT, 'scopes are never deleted'); END;
CREATE TRIGGER scope_fixed BEFORE UPDATE OF id, tenant_id, session_id, parent_scope_id, person_id, allowed_commands,
    allowed_targets, environment_id, max_calls, token_hash, created_at, expires_at ON scope
BEGIN SELECT RAISE(ABORT, 'a scope is never changed: create a new one'); END;
CREATE TRIGGER scope_no_unrevoke BEFORE UPDATE OF revoked_at ON scope WHEN OLD.revoked_at IS NOT NULL
BEGIN SELECT RAISE(ABORT, 'a revoked scope stays revoked'); END;
CREATE TRIGGER scope_calls_return_one BEFORE UPDATE OF calls_used ON scope WHEN NEW.calls_used < OLD.calls_used - 1
BEGIN SELECT RAISE(ABORT, 'calls_used goes down only by giving back one call'); END;
CREATE TRIGGER session_no_delete BEFORE DELETE ON session
BEGIN SELECT RAISE(ABORT, 'sessions are never deleted'); END;
CREATE TRIGGER session_fixed BEFORE UPDATE OF id, tenant_id, person_id, profile_id, client_kind, token_hash, started_at,
    expires_at ON session
BEGIN SELECT RAISE(ABORT, 'a session is never changed, only revoked'); END;
CREATE TRIGGER session_no_unrevoke BEFORE UPDATE OF revoked_at ON session WHEN OLD.revoked_at IS NOT NULL
BEGIN SELECT RAISE(ABORT, 'a revoked session stays revoked'); END;
