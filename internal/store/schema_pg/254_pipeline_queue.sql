-- Each owner has a queue revision used to reject stale queue-wide edits.
CREATE TABLE IF NOT EXISTS pipeline_queues (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0)
);

CREATE TABLE IF NOT EXISTS pipeline_jobs (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 80),
    position BIGINT NOT NULL CHECK (position >= 0),
    target_mode TEXT NOT NULL CHECK (target_mode IN ('build_new', 'stock_target')),
    max_depth INTEGER NOT NULL CHECK (max_depth BETWEEN 0 AND 32),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    copied_defaults JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(copied_defaults) = 'object'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS pipeline_jobs_owner_order ON pipeline_jobs (user_id, position, id);

CREATE TABLE IF NOT EXISTS pipeline_targets (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    job_id BIGINT NOT NULL REFERENCES pipeline_jobs(id) ON DELETE CASCADE,
    position BIGINT NOT NULL CHECK (position >= 0),
    product_type_id BIGINT NOT NULL CHECK (product_type_id > 0),
    recipe_kind TEXT NOT NULL CHECK (recipe_kind IN ('blueprint', 'reaction', 'planetary')),
    recipe_id BIGINT NOT NULL CHECK (recipe_id > 0),
    runs_per_line BIGINT NOT NULL CHECK (runs_per_line > 0),
    line_count BIGINT NOT NULL CHECK (line_count > 0)
);
CREATE INDEX IF NOT EXISTS pipeline_targets_order ON pipeline_targets (job_id, position, id);

-- These rows describe the user's statements about work, never inventory.
CREATE TABLE IF NOT EXISTS pipeline_line_progress (
    job_id BIGINT NOT NULL REFERENCES pipeline_jobs(id) ON DELETE CASCADE,
    step_key TEXT NOT NULL CHECK (length(step_key) BETWEEN 1 AND 512),
    line_key TEXT NOT NULL CHECK (length(line_key) BETWEEN 1 AND 512),
    definition_signature TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('started', 'finished')),
    note TEXT NOT NULL DEFAULT '' CHECK (length(note) <= 4000),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (job_id, step_key, line_key)
);
