-- The tool store. A store version's row records, besides the
-- archive's checksum (checksum), the SHA-256 of the file it starts
-- (executable_checksum), taken when it was installed and checked again at
-- every start, and why a version is failed (status_reason). See
-- docs/data-model.md, backend_version.
--
-- Rows written before this migration (host versions) keep nulls.

ALTER TABLE backend_version ADD COLUMN executable_checksum TEXT;
ALTER TABLE backend_version ADD COLUMN status_reason TEXT;
