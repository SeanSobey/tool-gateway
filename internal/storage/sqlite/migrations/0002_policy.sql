-- Policy schema: profiles, versioned policies with their rules and
-- whitelists, and per-tenant command settings. See docs/data-model.md
-- sections 6 and 13. Same conventions as 0001: times are fixed-width UTC
-- text, booleans 0/1, JSON as text, ids made by the core.
--
-- tenant_id is null for platform rows (the platform policy and its
-- versions, rules and whitelist entries; platform profiles). It is repeated
-- on policy_version, rule and whitelist_entry so a tenant-bound handle can
-- filter every statement on it.

CREATE TABLE profile (
    id           TEXT PRIMARY KEY,
    tenant_id    TEXT REFERENCES tenant (id),
    name         TEXT NOT NULL,
    description  TEXT NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('active', 'disabled')),
    created_at   TEXT NOT NULL
);
CREATE UNIQUE INDEX profile_by_owner_name ON profile (COALESCE(tenant_id, ''), name);

CREATE TABLE policy (
    id                  TEXT PRIMARY KEY,
    tenant_id           TEXT REFERENCES tenant (id),
    name                TEXT NOT NULL,
    current_version_id  TEXT REFERENCES policy_version (id),
    created_at          TEXT NOT NULL
);
-- One policy per owner: the platform, or one tenant.
CREATE UNIQUE INDEX policy_by_owner ON policy (COALESCE(tenant_id, ''));

CREATE TABLE policy_version (
    id                TEXT PRIMARY KEY,
    policy_id         TEXT NOT NULL REFERENCES policy (id),
    tenant_id         TEXT REFERENCES tenant (id),
    number            INTEGER NOT NULL CHECK (number >= 1),
    author_person_id  TEXT REFERENCES person (id),
    reason            TEXT NOT NULL,
    created_at        TEXT NOT NULL,
    UNIQUE (policy_id, number)
);
CREATE INDEX policy_version_by_tenant ON policy_version (tenant_id, policy_id, number);

CREATE TABLE rule (
    id                    TEXT PRIMARY KEY,
    policy_version_id     TEXT NOT NULL REFERENCES policy_version (id),
    tenant_id             TEXT REFERENCES tenant (id),
    position              INTEGER NOT NULL,
    effect                TEXT NOT NULL CHECK (effect IN ('allow', 'deny')),
    subject_kind          TEXT NOT NULL CHECK (subject_kind IN ('tenant', 'profile', 'person')),
    subject_id            TEXT,
    pack_id               TEXT NOT NULL REFERENCES pack (id),
    command_pattern       TEXT NOT NULL,
    version_range         TEXT,
    environment_id        TEXT REFERENCES environment (id),
    argument_constraints  TEXT NOT NULL DEFAULT '{}',
    limits                TEXT NOT NULL DEFAULT '{}',
    UNIQUE (policy_version_id, position)
);
CREATE INDEX rule_by_version ON rule (tenant_id, policy_version_id, position);

CREATE TABLE whitelist_entry (
    id                 TEXT PRIMARY KEY,
    policy_version_id  TEXT NOT NULL REFERENCES policy_version (id),
    tenant_id          TEXT REFERENCES tenant (id),
    position           INTEGER NOT NULL,
    subject_kind       TEXT NOT NULL CHECK (subject_kind IN ('tenant', 'profile')),
    subject_id         TEXT,
    pack_id            TEXT NOT NULL REFERENCES pack (id),
    target_kind        TEXT NOT NULL,
    pattern            TEXT NOT NULL,
    environment_id     TEXT REFERENCES environment (id),
    UNIQUE (policy_version_id, position)
);
CREATE INDEX whitelist_entry_by_version ON whitelist_entry (tenant_id, policy_version_id, position);

CREATE TABLE command_setting (
    tenant_id     TEXT NOT NULL REFERENCES tenant (id),
    pack_id       TEXT NOT NULL REFERENCES pack (id),
    command_path  TEXT NOT NULL,
    enabled       INTEGER NOT NULL DEFAULT 0,
    changed_by    TEXT REFERENCES person (id),
    changed_at    TEXT,
    PRIMARY KEY (tenant_id, pack_id, command_path)
);

-- The profile `tg use --profile` chose, for the person's default tenant.
ALTER TABLE person ADD COLUMN default_profile_id TEXT REFERENCES profile (id);

-- Nothing is edited in place: a change is a new version, a rollback moves
-- policy.current_version_id. Profiles are disabled, never deleted.
CREATE TRIGGER profile_no_delete BEFORE DELETE ON profile
BEGIN SELECT RAISE(ABORT, 'profiles are never deleted'); END;
CREATE TRIGGER policy_no_delete BEFORE DELETE ON policy
BEGIN SELECT RAISE(ABORT, 'policies are never deleted'); END;
CREATE TRIGGER policy_version_no_update BEFORE UPDATE ON policy_version
BEGIN SELECT RAISE(ABORT, 'policy versions are never changed'); END;
CREATE TRIGGER policy_version_no_delete BEFORE DELETE ON policy_version
BEGIN SELECT RAISE(ABORT, 'policy versions are never deleted'); END;
CREATE TRIGGER rule_no_update BEFORE UPDATE ON rule
BEGIN SELECT RAISE(ABORT, 'rules are never changed: make a new policy version'); END;
CREATE TRIGGER rule_no_delete BEFORE DELETE ON rule
BEGIN SELECT RAISE(ABORT, 'rules are never deleted: make a new policy version'); END;
CREATE TRIGGER whitelist_entry_no_update BEFORE UPDATE ON whitelist_entry
BEGIN SELECT RAISE(ABORT, 'whitelist entries are never changed: make a new policy version'); END;
CREATE TRIGGER whitelist_entry_no_delete BEFORE DELETE ON whitelist_entry
BEGIN SELECT RAISE(ABORT, 'whitelist entries are never deleted: make a new policy version'); END;
