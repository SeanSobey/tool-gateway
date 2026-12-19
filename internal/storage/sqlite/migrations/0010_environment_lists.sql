-- D142, D143 and D145: environment lists on rules, whitelist entries and
-- scopes, and the command switch per environment. See docs/data-model.md,
-- section 27.
--
-- A rule, entry or scope names a list of environments in a join table (one
-- per kind), or none for every environment. An explicit marker,
-- environments_listed, says the row has a list, so an empty list can never
-- read as every environment: a row is listed when the marker is 1 or its
-- legacy environment_id is set. The legacy column stays (it has a foreign
-- key, and SQLite will not drop such a column) but is no longer written:
-- this migration copies every value it holds into a join row, and new rows
-- store null there.

-- The join tables. tenant_id repeats the parent's owner (null for the
-- platform's rules and entries), so a tenant-bound handle filters every
-- statement on it. A row is written with its parent and never changed or
-- deleted, as the parent is not.
CREATE TABLE rule_environment (
    rule_id         TEXT NOT NULL REFERENCES rule (id),
    tenant_id       TEXT REFERENCES tenant (id),
    environment_id  TEXT NOT NULL REFERENCES environment (id),
    PRIMARY KEY (rule_id, environment_id)
);
CREATE INDEX rule_environment_by_environment ON rule_environment (environment_id);

CREATE TABLE whitelist_entry_environment (
    whitelist_entry_id  TEXT NOT NULL REFERENCES whitelist_entry (id),
    tenant_id           TEXT REFERENCES tenant (id),
    environment_id      TEXT NOT NULL REFERENCES environment (id),
    PRIMARY KEY (whitelist_entry_id, environment_id)
);
CREATE INDEX whitelist_entry_environment_by_environment ON whitelist_entry_environment (environment_id);

CREATE TABLE scope_environment (
    scope_id        TEXT NOT NULL REFERENCES scope (id),
    tenant_id       TEXT NOT NULL REFERENCES tenant (id),
    environment_id  TEXT NOT NULL REFERENCES environment (id),
    PRIMARY KEY (scope_id, environment_id)
);
CREATE INDEX scope_environment_by_environment ON scope_environment (environment_id);

CREATE TRIGGER rule_environment_no_update BEFORE UPDATE ON rule_environment
BEGIN SELECT RAISE(ABORT, 'a rule''s environments are never changed: make a new policy version'); END;
CREATE TRIGGER rule_environment_no_delete BEFORE DELETE ON rule_environment
BEGIN SELECT RAISE(ABORT, 'a rule''s environments are never deleted: make a new policy version'); END;
CREATE TRIGGER whitelist_entry_environment_no_update BEFORE UPDATE ON whitelist_entry_environment
BEGIN SELECT RAISE(ABORT, 'a whitelist entry''s environments are never changed: make a new policy version'); END;
CREATE TRIGGER whitelist_entry_environment_no_delete BEFORE DELETE ON whitelist_entry_environment
BEGIN SELECT RAISE(ABORT, 'a whitelist entry''s environments are never deleted: make a new policy version'); END;
CREATE TRIGGER scope_environment_no_update BEFORE UPDATE ON scope_environment
BEGIN SELECT RAISE(ABORT, 'a scope''s environments are never changed: create a new one'); END;
CREATE TRIGGER scope_environment_no_delete BEFORE DELETE ON scope_environment
BEGIN SELECT RAISE(ABORT, 'a scope''s environments are never deleted: create a new one'); END;

-- The markers. ADD COLUMN with a constant default fills every existing row
-- without an UPDATE, so the guard triggers of 0002 and 0003 stay as they
-- are. rule_no_update and whitelist_entry_no_update refuse every update, so
-- they cover the new column; scope_fixed names its columns, so the new one
-- gets a sibling.
ALTER TABLE rule ADD COLUMN environments_listed INTEGER NOT NULL DEFAULT 0 CHECK (environments_listed IN (0, 1));
ALTER TABLE whitelist_entry ADD COLUMN environments_listed INTEGER NOT NULL DEFAULT 0 CHECK (environments_listed IN (0, 1));
ALTER TABLE scope ADD COLUMN environments_listed INTEGER NOT NULL DEFAULT 0 CHECK (environments_listed IN (0, 1));

CREATE TRIGGER scope_environments_fixed BEFORE UPDATE OF environments_listed ON scope
BEGIN SELECT RAISE(ABORT, 'a scope is never changed: create a new one'); END;

-- Every legacy environment becomes a list of one, in every policy version
-- and every scope. Nothing else is set: the legacy column already makes
-- the row listed.
INSERT INTO rule_environment (rule_id, tenant_id, environment_id)
SELECT id, tenant_id, environment_id FROM rule WHERE environment_id IS NOT NULL;
INSERT INTO whitelist_entry_environment (whitelist_entry_id, tenant_id, environment_id)
SELECT id, tenant_id, environment_id FROM whitelist_entry WHERE environment_id IS NOT NULL;
INSERT INTO scope_environment (scope_id, tenant_id, environment_id)
SELECT id, tenant_id, environment_id FROM scope WHERE environment_id IS NOT NULL;

-- command_setting gains an environment (D142): null for the row that
-- covers every environment, or the one environment the row is for. The
-- primary key cannot change in place, so the table is rebuilt; it has no
-- triggers and nothing refers to it. Every existing row is kept as an
-- every-environment row, so nothing changes for a request.
CREATE TABLE command_setting_0010 (
    tenant_id       TEXT NOT NULL REFERENCES tenant (id),
    pack_id         TEXT NOT NULL REFERENCES pack (id),
    command_path    TEXT NOT NULL,
    environment_id  TEXT REFERENCES environment (id),
    enabled         INTEGER NOT NULL DEFAULT 0,
    changed_by      TEXT REFERENCES person (id),
    changed_at      TEXT
);
INSERT INTO command_setting_0010 (tenant_id, pack_id, command_path, environment_id, enabled, changed_by, changed_at)
SELECT tenant_id, pack_id, command_path, NULL, enabled, changed_by, changed_at FROM command_setting;
DROP TABLE command_setting;
ALTER TABLE command_setting_0010 RENAME TO command_setting;
-- One row per tenant, pack, command and environment, the every-environment
-- row included (the COALESCE idiom of 0002's unique indexes).
CREATE UNIQUE INDEX command_setting_key ON command_setting (tenant_id, pack_id, command_path, COALESCE(environment_id, ''));
CREATE INDEX command_setting_by_environment ON command_setting (environment_id);
