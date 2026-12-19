-- OpenTelemetry export (decisions D103 to D110): an integer sequence
-- on executions, the positions of their free-form arguments, and the
-- shipper's cursors. See docs/data-model.md, section 26.
--
-- Executions stay append-only: the columns are added, never filled in for
-- old rows (the append-only trigger refuses any UPDATE, and this migration
-- leaves it as it is). Rows written before this migration keep a null seq
-- and are never shipped: export starts at the newest row when it is first
-- enabled (D108), so no older row is ever wanted.

-- seq: given at insert from execution_seq, inside the write transaction that
-- inserts the row, so it rises in commit order (one writer at a time in
-- SQLite; in PostgreSQL the counter row's lock is held until commit, which
-- gives the same order). Not SQLite's rowid.
ALTER TABLE execution ADD COLUMN seq INTEGER;
-- free_form_positions: a JSON array of the positions in arguments that hold
-- a free-form value (a query), from the grammar; null when there are none.
ALTER TABLE execution ADD COLUMN free_form_positions TEXT
    CHECK (free_form_positions IS NULL OR (json_valid(free_form_positions) AND json_type(free_form_positions) = 'array'));

CREATE UNIQUE INDEX execution_by_seq ON execution (seq) WHERE seq IS NOT NULL;
CREATE INDEX execution_by_tenant_seq ON execution (tenant_id, seq);

-- The one counter row executions take their seq from.
CREATE TABLE execution_seq (
    id    INTEGER PRIMARY KEY CHECK (id = 1),
    last  INTEGER NOT NULL CHECK (last >= 0)
);
INSERT INTO execution_seq (id, last) VALUES (1, 0);
CREATE TRIGGER execution_seq_no_delete BEFORE DELETE ON execution_seq
BEGIN SELECT RAISE(ABORT, 'the execution counter is never deleted'); END;
CREATE TRIGGER execution_seq_forward BEFORE UPDATE OF last ON execution_seq
WHEN NEW.last <= OLD.last
BEGIN SELECT RAISE(ABORT, 'the execution counter only rises'); END;

-- The shipper's cursors: one per tenant for its executions (stream
-- 'execution', tenant_id set) and one for the audit chain (stream 'audit',
-- tenant_id null). position is the last seq the endpoint accepted (or that
-- was skipped after a permanent refusal, D108); last_hash, for the audit
-- stream, is the hash of that row.
CREATE TABLE export_cursor (
    stream           TEXT NOT NULL CHECK (stream IN ('execution', 'audit')),
    tenant_id        TEXT REFERENCES tenant (id),
    position         INTEGER NOT NULL CHECK (position >= 0),
    last_hash        TEXT NOT NULL DEFAULT '',
    enabled_at       TEXT NOT NULL,
    last_success_at  TEXT,
    last_error       TEXT,
    last_error_at    TEXT,
    skipped_batches  INTEGER NOT NULL DEFAULT 0 CHECK (skipped_batches >= 0),
    -- refusing: 1 from a skip until the next accepted batch, so only the
    -- first skip of such an episode writes an audit event.
    refusing         INTEGER NOT NULL DEFAULT 0 CHECK (refusing IN (0, 1)),
    CHECK ((stream = 'audit') = (tenant_id IS NULL))
);
CREATE UNIQUE INDEX export_cursor_key ON export_cursor (stream, COALESCE(tenant_id, ''));

-- A cursor is never deleted, never moves back, and keeps its stream, tenant
-- and the time export was first enabled for it.
CREATE TRIGGER export_cursor_no_delete BEFORE DELETE ON export_cursor
BEGIN SELECT RAISE(ABORT, 'export cursors are never deleted'); END;
CREATE TRIGGER export_cursor_forward BEFORE UPDATE OF position ON export_cursor
WHEN NEW.position < OLD.position
BEGIN SELECT RAISE(ABORT, 'an export cursor never moves back'); END;
CREATE TRIGGER export_cursor_fixed BEFORE UPDATE OF stream, tenant_id, enabled_at ON export_cursor
BEGIN SELECT RAISE(ABORT, 'an export cursor keeps its stream, tenant and start'); END;
CREATE TRIGGER export_cursor_skips_rise BEFORE UPDATE OF skipped_batches ON export_cursor
WHEN NEW.skipped_batches < OLD.skipped_batches
BEGIN SELECT RAISE(ABORT, 'skipped batches are never uncounted'); END;
