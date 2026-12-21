-- Scoped blueprint/formula defaults apply when no exact recipe default
-- matches. They are stored per scope key rather than expanded into per-recipe
-- rows, and are copied into a job's copied_defaults snapshot with the exact
-- rows. Supported scopes mirror the existing pipeline classifications:
-- 'all' (mixed blueprint/reaction catch-all), the reaction groups
-- ('unrefined_reaction', 'basic_reaction', 'advanced_reaction', 'gas'), and
-- the blueprint groups ('fuel', 'components', 'manufacturing').
CREATE TABLE IF NOT EXISTS pipeline_blueprint_default_rules (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    scope TEXT NOT NULL CHECK (scope IN (
        'all',
        'unrefined_reaction',
        'basic_reaction',
        'advanced_reaction',
        'gas',
        'fuel',
        'components',
        'manufacturing'
    )),
    make_product BOOLEAN NOT NULL DEFAULT TRUE,
    material_efficiency INTEGER NOT NULL DEFAULT 0 CHECK (material_efficiency BETWEEN 0 AND 10),
    time_efficiency INTEGER NOT NULL DEFAULT 0 CHECK (time_efficiency BETWEEN 0 AND 20),
    max_runs_per_line BIGINT NOT NULL DEFAULT 1 CHECK (max_runs_per_line > 0),
    decryptor_type_id BIGINT CHECK (decryptor_type_id > 0),
    facility_id BIGINT REFERENCES user_industry_facilities(id) ON DELETE SET NULL,
    origin_id BIGINT CHECK (origin_id > 0),
    PRIMARY KEY (user_id, scope)
);
