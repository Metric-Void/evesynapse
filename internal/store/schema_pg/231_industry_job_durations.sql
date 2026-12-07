-- Schema step 231: store industry job durations in ledger_jobs and sum
-- slot_seconds in industry_bp_summary so Industry Profit can report
-- realized ISK per slot-day without scanning raw jobs at render time.

ALTER TABLE ledger_jobs
    ADD COLUMN IF NOT EXISTS duration_seconds BIGINT NOT NULL DEFAULT 0;

ALTER TABLE industry_bp_summary
    ADD COLUMN IF NOT EXISTS slot_seconds BIGINT NOT NULL DEFAULT 0;

-- Backfill existing landed jobs from their install and completion times.
UPDATE ledger_jobs
SET duration_seconds = GREATEST(0, EXTRACT(EPOCH FROM (at - installed_at))::bigint)
WHERE duration_seconds = 0 AND installed_at IS NOT NULL AND at > installed_at;

-- Backfill existing per-character industry summaries from their landed jobs.
UPDATE industry_bp_summary s
SET slot_seconds = COALESCE((
    SELECT SUM(CASE WHEN j.duration_seconds > 0 THEN j.duration_seconds
                    WHEN j.installed_at IS NOT NULL AND j.at > j.installed_at
                    THEN EXTRACT(EPOCH FROM (j.at - j.installed_at))::bigint
                    ELSE 0 END)
    FROM ledger_jobs j
    WHERE j.owner_kind = 'char'
      AND j.owner_id = s.pool_id
      AND j.blueprint_type_id = s.blueprint_type_id
      AND j.activity_id IN (1, 11)
), 0)
WHERE s.pool_kind = 'char' AND s.slot_seconds = 0;

-- Backfill account-pooled industry summaries across all characters on the account.
UPDATE industry_bp_summary s
SET slot_seconds = COALESCE((
    SELECT SUM(CASE WHEN j.duration_seconds > 0 THEN j.duration_seconds
                    WHEN j.installed_at IS NOT NULL AND j.at > j.installed_at
                    THEN EXTRACT(EPOCH FROM (j.at - j.installed_at))::bigint
                    ELSE 0 END)
    FROM ledger_jobs j
    JOIN characters c ON c.character_id = j.owner_id
    WHERE j.owner_kind = 'char'
      AND c.user_id = s.pool_id
      AND j.blueprint_type_id = s.blueprint_type_id
      AND j.activity_id IN (1, 11)
), 0)
WHERE s.pool_kind = 'account' AND s.slot_seconds = 0;
