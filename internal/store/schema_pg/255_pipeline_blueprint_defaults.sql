-- User preferences are copied into a new job; changing them later does not
-- silently change an existing job. Facility references are optional.
CREATE TABLE IF NOT EXISTS pipeline_blueprint_defaults (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    recipe_kind TEXT NOT NULL CHECK (recipe_kind IN ('blueprint', 'reaction')),
    recipe_id BIGINT NOT NULL CHECK (recipe_id > 0),
    make_product BOOLEAN NOT NULL DEFAULT TRUE,
    material_efficiency INTEGER NOT NULL DEFAULT 0 CHECK (material_efficiency BETWEEN 0 AND 10),
    time_efficiency INTEGER NOT NULL DEFAULT 0 CHECK (time_efficiency BETWEEN 0 AND 20),
    max_runs_per_line BIGINT NOT NULL DEFAULT 1 CHECK (max_runs_per_line > 0),
    decryptor_type_id BIGINT CHECK (decryptor_type_id > 0),
    facility_id BIGINT REFERENCES user_industry_facilities(id) ON DELETE SET NULL,
    PRIMARY KEY (user_id, recipe_kind, recipe_id)
);
