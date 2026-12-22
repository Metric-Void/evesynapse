-- Saved plans share the pipeline_jobs table with the production queue. queued
-- marks production queue membership; existing and new jobs stay in the queue
-- by default. position remains meaningful only for queued jobs and is ignored
-- for saved plans, which are listed by name, then ID. Queue position
-- uniqueness therefore applies only to queued rows, still deferred so a
-- complete reorder can rewrite the order in one transaction.
ALTER TABLE pipeline_jobs
    ADD COLUMN IF NOT EXISTS queued BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE pipeline_jobs
    DROP CONSTRAINT IF EXISTS pipeline_jobs_owner_position_key;
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'pipeline_jobs'::regclass
          AND conname = 'pipeline_jobs_queued_position_key'
    ) THEN
        ALTER TABLE pipeline_jobs
            ADD CONSTRAINT pipeline_jobs_queued_position_key
            EXCLUDE USING btree (user_id WITH =, position WITH =)
            WHERE (queued)
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;
