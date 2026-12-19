CREATE TABLE IF NOT EXISTS pipeline_reprocessing_settings (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    ore_yield DOUBLE PRECISION NOT NULL DEFAULT 0.5 CHECK (ore_yield BETWEEN 0 AND 1),
    scrap_yield DOUBLE PRECISION NOT NULL DEFAULT 0.5 CHECK (scrap_yield BETWEEN 0 AND 1),
    fee_fraction DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (fee_fraction BETWEEN 0 AND 1),
    ores BOOLEAN NOT NULL DEFAULT FALSE,
    compressed_gas BOOLEAN NOT NULL DEFAULT FALSE,
    ice BOOLEAN NOT NULL DEFAULT FALSE,
    unrefined_reactions BOOLEAN NOT NULL DEFAULT FALSE,
    moon_ores BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE TABLE IF NOT EXISTS pipeline_reaction_routes (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    product_type_id BIGINT NOT NULL CHECK (product_type_id > 0),
    normal_formula_id BIGINT NOT NULL CHECK (normal_formula_id > 0),
    raw_formula_id BIGINT NOT NULL CHECK (raw_formula_id > 0),
    use_raw BOOLEAN NOT NULL,
    PRIMARY KEY (user_id, product_type_id)
);
