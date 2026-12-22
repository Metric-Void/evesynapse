-- Account-owned material costing and gas sourcing preferences for pipeline
-- plans. The revision guards inline edits against stale submissions. Gas
-- choices are stored only for compressed selections; missing rows mean the
-- normal (uncompressed) gas. SDE validation happens in the application so
-- stale choices can be surfaced without silently switching them.
CREATE TABLE IF NOT EXISTS pipeline_material_settings (
    user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    default_source TEXT NOT NULL DEFAULT 'sell'
        CHECK (default_source IN ('buy', 'sell', 'estimated', 'fixed')),
    default_fixed DOUBLE PRECISION NOT NULL DEFAULT 0
        CHECK (default_fixed >= 0 AND default_fixed < 'Infinity'::double precision),
    default_percent DOUBLE PRECISION NOT NULL DEFAULT 100
        CHECK (default_percent >= 0 AND default_percent < 'Infinity'::double precision),
    default_courier BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE TABLE IF NOT EXISTS pipeline_material_overrides (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    type_id BIGINT NOT NULL CHECK (type_id > 0),
    source TEXT NOT NULL CHECK (source IN ('buy', 'sell', 'estimated', 'fixed')),
    fixed DOUBLE PRECISION NOT NULL DEFAULT 0
        CHECK (fixed >= 0 AND fixed < 'Infinity'::double precision),
    percent DOUBLE PRECISION NOT NULL DEFAULT 100
        CHECK (percent >= 0 AND percent < 'Infinity'::double precision),
    courier BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (user_id, type_id)
);

CREATE TABLE IF NOT EXISTS pipeline_gas_choices (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    gas_type_id BIGINT NOT NULL CHECK (gas_type_id > 0),
    compressed_type_id BIGINT NOT NULL CHECK (compressed_type_id > 0),
    PRIMARY KEY (user_id, gas_type_id),
    CHECK (gas_type_id <> compressed_type_id)
);
