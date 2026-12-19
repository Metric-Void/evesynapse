-- Installer selections include their jobs by default; individual unrelated
-- jobs can be excluded without changing the ESI snapshot.
CREATE TABLE IF NOT EXISTS pipeline_job_exclusions (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('character', 'corporation')),
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    job_id BIGINT NOT NULL CHECK (job_id > 0),
    PRIMARY KEY (user_id, owner_kind, owner_id, job_id)
);
