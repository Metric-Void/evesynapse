-- Schema step 209: the account that asked for each abyssal want.
--
-- The queue limits what one account may have waiting (pending rows per
-- user_id) instead of a daily cap per source. Signed-out appraisals and
-- API keys leave it NULL: a signed-out paste is capped per request, and
-- API keys keep their per-key daily cap. The per-source daily cap's
-- index goes with it.

ALTER TABLE abyssal_wants
    ADD COLUMN IF NOT EXISTS user_id BIGINT;

CREATE INDEX IF NOT EXISTS abyssal_wants_user_pending_idx
    ON abyssal_wants (user_id)
    WHERE state = 'pending';

DROP INDEX IF EXISTS abyssal_wants_source_requested_idx;
