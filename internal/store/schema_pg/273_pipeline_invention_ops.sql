-- Manual invention operations are tracked per job and stable logical
-- operation key, independently of ESI snapshots and physical progress.
-- Ownership is enforced through the owning pipeline job; account merges move
-- the job and its operation rows stay attached, while deleting a job removes
-- its operations with it.
CREATE TABLE IF NOT EXISTS pipeline_invention_ops (
    job_id BIGINT NOT NULL REFERENCES pipeline_jobs(id) ON DELETE CASCADE,
    operation_key TEXT NOT NULL CHECK (length(operation_key) BETWEEN 1 AND 512),
    status TEXT NOT NULL CHECK (status IN ('not_started', 'started', 'paused', 'finished')),
    started_at TIMESTAMPTZ,
    paused_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (job_id, operation_key)
);
