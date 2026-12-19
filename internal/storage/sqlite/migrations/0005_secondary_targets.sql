-- Secondary targets (decision D56). A Jira project or a
-- Confluence space is a target inside an Atlassian site. See
-- docs/data-model.md section 17.
--
-- Rows written before this migration keep nulls: their whitelist entries
-- are primary entries and their executions name no secondary target.

-- The primary target a secondary whitelist entry belongs to (the site of a
-- project or space entry); null for a primary entry. The admin API checks
-- the level against the pack's declared kinds when the entry is written.
ALTER TABLE whitelist_entry ADD COLUMN parent_target TEXT CHECK (parent_target IS NULL OR parent_target <> '');

-- The secondary target kind the command acts in inside its target, the one
-- it named (null when it named none), and the whitelist entry that let it
-- through (null when no whitelist lists that kind for the target).
ALTER TABLE execution ADD COLUMN secondary_target_kind TEXT;
ALTER TABLE execution ADD COLUMN secondary_target TEXT;
ALTER TABLE execution ADD COLUMN secondary_whitelist_entry_id TEXT;
