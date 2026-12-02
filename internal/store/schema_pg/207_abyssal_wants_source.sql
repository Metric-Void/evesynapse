-- Schema step 207: allow non-API callers (appraisal tool, assets) to queue
-- mutated items in abyssal_wants without an API key.
--
-- API callers keep key_id (enforced by CHECK) and their per-key daily cap;
-- appraisal and asset callers pass NULL key_id with their own source label
-- and per-source daily cap.

ALTER TABLE abyssal_wants
    ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'api';

ALTER TABLE abyssal_wants
    ALTER COLUMN key_id DROP NOT NULL;

ALTER TABLE abyssal_wants
    DROP CONSTRAINT IF EXISTS abyssal_wants_source_key_check;

ALTER TABLE abyssal_wants
    ADD CONSTRAINT abyssal_wants_source_key_check
    CHECK (source <> 'api' OR key_id IS NOT NULL);

CREATE INDEX IF NOT EXISTS abyssal_wants_source_requested_idx
    ON abyssal_wants (source, requested_at);
