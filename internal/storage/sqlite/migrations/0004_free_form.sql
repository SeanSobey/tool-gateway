-- The free-form marker of a command (D49). A free-form command
-- carries a query or other input that the gateway passes on without looking
-- inside, so enabling it allows any such input the backend's login can run
-- against a whitelisted target. See docs/data-model.md section 16.

ALTER TABLE command ADD COLUMN free_form INTEGER NOT NULL DEFAULT 0 CHECK (free_form IN (0, 1));
