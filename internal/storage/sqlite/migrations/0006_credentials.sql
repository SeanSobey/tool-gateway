-- Credential references for MCP backends (decision D52).
-- A reference names where its secrets are (the Windows Credential Manager, or
-- an env file) and which variables it supplies, never a secret. See
-- docs/data-model.md section 18.
--
-- variables: a JSON array of variable names, [] for the host provider, which
-- holds nothing. removed_at: when the reference was removed; a removed
-- reference is kept so old audit events and connections still resolve, and it
-- is never used again.

ALTER TABLE credential_ref ADD COLUMN variables TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(variables) AND json_type(variables) = 'array');
ALTER TABLE credential_ref ADD COLUMN removed_at TEXT;

-- A reference is never deleted, and a removal is never undone.
CREATE TRIGGER credential_ref_no_delete BEFORE DELETE ON credential_ref
BEGIN
    SELECT RAISE(ABORT, 'credential_ref rows are never deleted');
END;
CREATE TRIGGER credential_ref_removal_final BEFORE UPDATE OF removed_at ON credential_ref
WHEN OLD.removed_at IS NOT NULL
BEGIN
    SELECT RAISE(ABORT, 'a removed credential_ref stays removed');
END;
CREATE TRIGGER credential_ref_fixed BEFORE UPDATE OF id, tenant_id, provider, locator, variables ON credential_ref
BEGIN
    SELECT RAISE(ABORT, 'a credential_ref names its provider, locator and variables once');
END;
