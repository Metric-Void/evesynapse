-- A row is an explicit per-job decision to make an intermediate. No row
-- means buy until the user elects to expand it. Target recipes remain fixed.
CREATE TABLE IF NOT EXISTS pipeline_recipe_choices (
    job_id BIGINT NOT NULL REFERENCES pipeline_jobs(id) ON DELETE CASCADE,
    product_type_id BIGINT NOT NULL CHECK (product_type_id > 0),
    recipe_kind TEXT NOT NULL CHECK (recipe_kind IN ('blueprint', 'reaction', 'planetary')),
    recipe_id BIGINT NOT NULL CHECK (recipe_id > 0),
    PRIMARY KEY (job_id, product_type_id)
);
