-- D81 to D83: environments are a list a platform administrator manages.
-- Each keeps the id it has (new ones get ten characters of [a-z0-9]); the
-- name column becomes the label, which may change; a description, a
-- position (display order) and a status (active or retired) are added.
-- Nothing is deleted: a retired environment stays, so every row that names
-- it keeps naming it. See docs/data-model.md, environment.

ALTER TABLE environment RENAME COLUMN name TO label;
ALTER TABLE environment ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE environment ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
ALTER TABLE environment ADD COLUMN status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'retired'));
ALTER TABLE environment ADD COLUMN retired_at TEXT;

-- Positions from the names the rows had: dev, sit, uat, prod first when
-- present, then the others by name.
UPDATE environment SET position = (
    SELECT n FROM (
        SELECT id, ROW_NUMBER() OVER (
            PARTITION BY COALESCE(tenant_id, '')
            ORDER BY CASE label WHEN 'dev' THEN 1 WHEN 'sit' THEN 2 WHEN 'uat' THEN 3 WHEN 'prod' THEN 4 ELSE 5 END, label, id
        ) AS n
        FROM environment
    ) AS ranked WHERE ranked.id = environment.id
);

-- A label is unique among active environments, case aside (lower() folds
-- ASCII; the core compares the rest). A retired environment's label may be
-- used again.
CREATE UNIQUE INDEX environment_active_label ON environment (COALESCE(tenant_id, ''), lower(label)) WHERE status = 'active';

-- An environment is never deleted: rules, entries, connections, scopes and
-- executions refer to it.
CREATE TRIGGER environment_no_delete BEFORE DELETE ON environment
BEGIN
    SELECT RAISE(ABORT, 'environment rows are never deleted; retire one instead');
END;
