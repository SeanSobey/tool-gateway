-- The first schema: tenancy, people, connections, the pack catalog, sessions,
-- executions and the audit trail. See docs/data-model.md.
-- Times are text in UTC with a fixed width (storage.TimeFormat). Booleans are
-- integers 0 and 1. JSON columns are text. Ids are made by the core.

CREATE TABLE tenant (
    id          TEXT PRIMARY KEY,
    kind        TEXT NOT NULL CHECK (kind IN ('individual', 'team', 'department')),
    name        TEXT NOT NULL UNIQUE,
    status      TEXT NOT NULL CHECK (status IN ('active', 'suspended')),
    created_at  TEXT NOT NULL
);

CREATE TABLE person (
    id                 TEXT PRIMARY KEY,
    display_name       TEXT NOT NULL,
    external_id        TEXT NOT NULL UNIQUE,
    is_platform_admin  INTEGER NOT NULL DEFAULT 0,
    status             TEXT NOT NULL CHECK (status IN ('active', 'suspended')),
    default_tenant_id  TEXT REFERENCES tenant (id)
);

CREATE TABLE membership (
    person_id  TEXT NOT NULL REFERENCES person (id),
    tenant_id  TEXT NOT NULL REFERENCES tenant (id),
    role       TEXT NOT NULL CHECK (role IN ('member', 'admin')),
    since      TEXT NOT NULL,
    until      TEXT,
    PRIMARY KEY (person_id, tenant_id, since)
);
CREATE INDEX membership_by_tenant ON membership (tenant_id, until, person_id);

CREATE TABLE environment (
    id             TEXT PRIMARY KEY,
    tenant_id      TEXT REFERENCES tenant (id),
    name           TEXT NOT NULL,
    is_production  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX environment_by_tenant ON environment (tenant_id, name);

CREATE TABLE credential_ref (
    id                 TEXT PRIMARY KEY,
    tenant_id          TEXT NOT NULL REFERENCES tenant (id),
    provider           TEXT NOT NULL,
    locator            TEXT NOT NULL,
    expires_at         TEXT,
    rotated_at         TEXT,
    last_check_at      TEXT,
    last_check_status  TEXT
);
CREATE INDEX credential_ref_by_tenant ON credential_ref (tenant_id);

CREATE TABLE pack (
    id            TEXT PRIMARY KEY,
    adapter_kind  TEXT NOT NULL,
    title         TEXT NOT NULL,
    target_kinds  TEXT NOT NULL,
    content_hash  TEXT NOT NULL,
    loaded_at     TEXT NOT NULL
);

CREATE TABLE backend_version (
    id            TEXT PRIMARY KEY,
    pack_id       TEXT NOT NULL REFERENCES pack (id),
    version       TEXT NOT NULL,
    origin        TEXT NOT NULL,
    source_url    TEXT,
    checksum      TEXT,
    install_path  TEXT NOT NULL,
    status        TEXT NOT NULL,
    checked_at    TEXT
);
CREATE INDEX backend_version_by_pack ON backend_version (pack_id, origin, version);

CREATE TABLE grammar (
    id             TEXT PRIMARY KEY,
    pack_id        TEXT NOT NULL REFERENCES pack (id),
    file           TEXT NOT NULL,
    version_range  TEXT NOT NULL,
    content_hash   TEXT NOT NULL,
    loaded_at      TEXT NOT NULL,
    UNIQUE (pack_id, file)
);

CREATE TABLE command (
    id                   TEXT PRIMARY KEY,
    grammar_id           TEXT NOT NULL REFERENCES grammar (id),
    pack_id              TEXT NOT NULL REFERENCES pack (id),
    path                 TEXT NOT NULL,
    operation            TEXT NOT NULL,
    risk                 TEXT NOT NULL,
    target_args          TEXT NOT NULL,
    exposes_credentials  INTEGER NOT NULL DEFAULT 0,
    needs_local_files    INTEGER NOT NULL DEFAULT 0,
    cache_seconds        INTEGER NOT NULL DEFAULT 0,
    schema               TEXT NOT NULL,
    schema_hash          TEXT NOT NULL,
    description          TEXT NOT NULL,
    review_state         TEXT NOT NULL CHECK (review_state IN ('new', 'changed', 'reviewed', 'removed')),
    first_seen_at        TEXT NOT NULL,
    changed_at           TEXT NOT NULL,
    UNIQUE (pack_id, path)
);

CREATE TABLE connection (
    id                     TEXT PRIMARY KEY,
    tenant_id              TEXT NOT NULL REFERENCES tenant (id),
    pack_id                TEXT NOT NULL REFERENCES pack (id),
    environment_id         TEXT REFERENCES environment (id),
    name                   TEXT NOT NULL,
    upstream_url           TEXT NOT NULL,
    credential_ref_id      TEXT NOT NULL REFERENCES credential_ref (id),
    backend_version_id     TEXT REFERENCES backend_version (id),
    require_exact_grammar  INTEGER NOT NULL DEFAULT 0,
    settings               TEXT NOT NULL,
    status                 TEXT NOT NULL CHECK (status IN ('active', 'disabled')),
    last_health_at         TEXT,
    last_health_status     TEXT NOT NULL,
    created_at             TEXT NOT NULL,
    UNIQUE (tenant_id, name)
);
CREATE INDEX connection_by_pack ON connection (tenant_id, pack_id, status);

CREATE TABLE session (
    id           TEXT PRIMARY KEY,
    tenant_id    TEXT NOT NULL REFERENCES tenant (id),
    person_id    TEXT NOT NULL REFERENCES person (id),
    profile_id   TEXT,
    client_kind  TEXT NOT NULL,
    token_hash   TEXT,
    started_at   TEXT NOT NULL,
    expires_at   TEXT,
    revoked_at   TEXT
);
CREATE INDEX session_by_tenant ON session (tenant_id, person_id);

CREATE TABLE execution (
    id                  TEXT PRIMARY KEY,
    tenant_id           TEXT NOT NULL REFERENCES tenant (id),
    person_id           TEXT REFERENCES person (id),
    session_id          TEXT REFERENCES session (id),
    scope_id            TEXT,
    trace_id            TEXT NOT NULL,
    pack_id             TEXT,
    command_path        TEXT,
    connection_id       TEXT REFERENCES connection (id),
    environment_id      TEXT REFERENCES environment (id),
    backend_version_id  TEXT REFERENCES backend_version (id),
    grammar_id          TEXT REFERENCES grammar (id),
    unverified_version  INTEGER NOT NULL DEFAULT 0,
    target_kind         TEXT,
    target              TEXT,
    operation           TEXT,
    risk                TEXT,
    arguments           TEXT,
    request_hash        TEXT,
    decision            TEXT NOT NULL,
    decision_source     TEXT NOT NULL,
    policy_version_id   TEXT,
    rule_id             TEXT,
    whitelist_entry_id  TEXT,
    decision_reason     TEXT NOT NULL,
    status              TEXT NOT NULL,
    exit_code           INTEGER,
    started_at          TEXT NOT NULL,
    gateway_ms          INTEGER NOT NULL,
    backend_ms          INTEGER,
    result_bytes        INTEGER NOT NULL DEFAULT 0,
    truncated           INTEGER NOT NULL DEFAULT 0,
    cache_hit           INTEGER NOT NULL DEFAULT 0,
    error               TEXT
);
CREATE INDEX execution_by_tenant ON execution (tenant_id, id);
CREATE INDEX execution_by_tenant_pack ON execution (tenant_id, pack_id, id);
CREATE INDEX execution_by_session ON execution (session_id);
CREATE INDEX execution_by_trace ON execution (trace_id);

CREATE TABLE audit_event (
    seq              INTEGER PRIMARY KEY,
    id               TEXT NOT NULL UNIQUE,
    tenant_id        TEXT REFERENCES tenant (id),
    actor_person_id  TEXT REFERENCES person (id),
    action           TEXT NOT NULL,
    object_kind      TEXT NOT NULL,
    object_id        TEXT NOT NULL,
    before           TEXT,
    after            TEXT,
    reason           TEXT NOT NULL,
    at               TEXT NOT NULL,
    prev_hash        TEXT NOT NULL,
    hash             TEXT NOT NULL
);
CREATE INDEX audit_event_by_tenant ON audit_event (tenant_id, seq);
CREATE INDEX audit_event_by_action ON audit_event (action);

-- No deletes of people, tenants or connections: they are retired with a
-- status or an end time. Executions and audit events are append-only.
CREATE TRIGGER tenant_no_delete BEFORE DELETE ON tenant
BEGIN SELECT RAISE(ABORT, 'tenants are never deleted'); END;
CREATE TRIGGER person_no_delete BEFORE DELETE ON person
BEGIN SELECT RAISE(ABORT, 'people are never deleted'); END;
CREATE TRIGGER connection_no_delete BEFORE DELETE ON connection
BEGIN SELECT RAISE(ABORT, 'connections are never deleted'); END;
CREATE TRIGGER execution_no_update BEFORE UPDATE ON execution
BEGIN SELECT RAISE(ABORT, 'executions are append-only'); END;
CREATE TRIGGER execution_no_delete BEFORE DELETE ON execution
BEGIN SELECT RAISE(ABORT, 'executions are append-only'); END;
CREATE TRIGGER audit_event_no_update BEFORE UPDATE ON audit_event
BEGIN SELECT RAISE(ABORT, 'audit events are append-only'); END;
CREATE TRIGGER audit_event_no_delete BEFORE DELETE ON audit_event
BEGIN SELECT RAISE(ABORT, 'audit events are append-only'); END;
