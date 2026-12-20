-- Stable target IDs already exist; queue/target order must also be enforced
-- by the database. Deferring the check allows a single transaction (update,
-- reorder or account merge) to rewrite the complete order atomically.
-- The whole step is replayable because older databases may lack the
-- schema_migrations record and re-run every numbered file.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'pipeline_jobs'::regclass
          AND conname = 'pipeline_jobs_owner_position_key'
    ) THEN
        ALTER TABLE pipeline_jobs
            ADD CONSTRAINT pipeline_jobs_owner_position_key UNIQUE (user_id, position)
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'pipeline_targets'::regclass
          AND conname = 'pipeline_targets_job_position_key'
    ) THEN
        ALTER TABLE pipeline_targets
            ADD CONSTRAINT pipeline_targets_job_position_key UNIQUE (job_id, position)
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;

-- Manual state is per definition signature. Keeping old signatures instead
-- of overwriting them lets a changed plan show earlier marks for review
-- rather than applying them to a different line. Only replace the primary
-- key when it still has the old columns, so replay preserves later marks.
DO $$
DECLARE
    pk_name TEXT;
    pk_columns TEXT[];
BEGIN
    SELECT c.conname, array_agg(a.attname::text ORDER BY k.ordinality)
    INTO pk_name, pk_columns
    FROM pg_constraint c
    JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS k(attnum, ordinality) ON true
    JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum
    WHERE c.conrelid = 'pipeline_line_progress'::regclass AND c.contype = 'p'
    GROUP BY c.conname;

    IF pk_name IS NOT NULL
       AND pk_columns IS DISTINCT FROM ARRAY['job_id', 'step_key', 'line_key', 'definition_signature'] THEN
        EXECUTE format('ALTER TABLE pipeline_line_progress DROP CONSTRAINT %I', pk_name);
        pk_name := NULL;
    END IF;
    IF pk_name IS NULL THEN
        ALTER TABLE pipeline_line_progress
            ADD PRIMARY KEY (job_id, step_key, line_key, definition_signature);
    END IF;
END $$;

-- Note-only rows are not started; a finished line may have no start time
-- when the user finishes it directly.
ALTER TABLE pipeline_line_progress
    DROP CONSTRAINT IF EXISTS pipeline_line_progress_status_check;
ALTER TABLE pipeline_line_progress
    ALTER COLUMN status SET DEFAULT 'not_started',
    ADD COLUMN IF NOT EXISTS started_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS finished_at TIMESTAMPTZ;
ALTER TABLE pipeline_line_progress
    ADD CONSTRAINT pipeline_line_progress_status_check
    CHECK (status IN ('not_started', 'started', 'finished'));
