-- D146 to D149: the write class. See docs/data-model.md, section 28.
--
-- A whitelist entry gains its access: read (every entry before this
-- migration, and the default) or write. A write request counts only write
-- entries and a read only read entries, so a write entry never changes a
-- read decision. ADD COLUMN with a constant default fills every existing
-- row without an UPDATE, so the guard triggers of 0002 stay as they are:
-- whitelist_entry_no_update refuses every update, so it covers the new
-- column. SQLite checks the CHECK against the existing rows.
ALTER TABLE whitelist_entry ADD COLUMN access TEXT NOT NULL DEFAULT 'read' CHECK (access IN ('read', 'write'));

-- An execution gains what a write left behind, all null by default and
-- filled before the row is inserted (rows are insert-only, 0001):
-- result_ref, the object it made ("group/project!42"); result_url, its
-- address; content, the content values it sent as JSON
-- [{"flag", "bytes", "sha256"}], whose text the log never keeps.
ALTER TABLE execution ADD COLUMN result_ref TEXT;
ALTER TABLE execution ADD COLUMN result_url TEXT;
ALTER TABLE execution ADD COLUMN content TEXT;
