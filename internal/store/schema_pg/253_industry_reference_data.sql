-- Reference datasets used by the industry importer and facility settings.
-- They are rebuilt transactionally by the SDE importer.
CREATE TABLE IF NOT EXISTS sde_schematic_types (
    schematic_id BIGINT NOT NULL,
    type_id BIGINT NOT NULL,
    is_input BOOLEAN NOT NULL,
    quantity BIGINT NOT NULL CHECK (quantity > 0),
    PRIMARY KEY (schematic_id, type_id, is_input)
);
CREATE INDEX IF NOT EXISTS sde_schematic_types_output ON sde_schematic_types (type_id, schematic_id) WHERE NOT is_input;

CREATE TABLE IF NOT EXISTS sde_industry_filters (
    filter_id BIGINT PRIMARY KEY,
    name TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sde_industry_filter_members (
    filter_id BIGINT NOT NULL,
    member_kind TEXT NOT NULL CHECK (member_kind IN ('category', 'group')),
    member_id BIGINT NOT NULL,
    PRIMARY KEY (filter_id, member_kind, member_id)
);
CREATE TABLE IF NOT EXISTS sde_industry_modifiers (
    type_id BIGINT NOT NULL,
    activity TEXT NOT NULL,
    dimension TEXT NOT NULL,
    attribute_id BIGINT NOT NULL,
    filter_id BIGINT NOT NULL,
    PRIMARY KEY (type_id, activity, dimension, attribute_id, filter_id)
);
CREATE INDEX IF NOT EXISTS sde_industry_filter_member_lookup ON sde_industry_filter_members (member_kind, member_id, filter_id);

CREATE TABLE IF NOT EXISTS sde_industry_lines (
    line_id BIGINT PRIMARY KEY,
    activity_id BIGINT NOT NULL,
    name TEXT NOT NULL,
    base_material DOUBLE PRECISION NOT NULL,
    base_time DOUBLE PRECISION NOT NULL,
    base_cost DOUBLE PRECISION
);
CREATE TABLE IF NOT EXISTS sde_industry_line_details (
    line_id BIGINT NOT NULL,
    member_kind TEXT NOT NULL CHECK (member_kind IN ('category', 'group', 'type_list')),
    member_id BIGINT NOT NULL,
    material_multiplier DOUBLE PRECISION,
    time_multiplier DOUBLE PRECISION,
    cost_multiplier DOUBLE PRECISION,
    PRIMARY KEY (line_id, member_kind, member_id)
);
CREATE TABLE IF NOT EXISTS sde_industry_installation_lines (
    type_id BIGINT NOT NULL,
    line_id BIGINT NOT NULL,
    PRIMARY KEY (type_id, line_id)
);
CREATE INDEX IF NOT EXISTS sde_industry_installation_line_lookup ON sde_industry_installation_lines (line_id, type_id);

CREATE TABLE IF NOT EXISTS sde_type_lists (
    list_id BIGINT PRIMARY KEY,
    name TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sde_type_list_members (
    list_id BIGINT NOT NULL,
    member_kind TEXT NOT NULL CHECK (member_kind IN ('category', 'group', 'type')),
    member_id BIGINT NOT NULL,
    excluded BOOLEAN NOT NULL,
    PRIMARY KEY (list_id, member_kind, member_id, excluded)
);
CREATE INDEX IF NOT EXISTS sde_type_list_member_lookup ON sde_type_list_members (member_kind, member_id, list_id);
CREATE TABLE IF NOT EXISTS sde_industry_activities (
    activity_id BIGINT PRIMARY KEY,
    name TEXT NOT NULL,
    description TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sde_compressible_types (
    type_id BIGINT PRIMARY KEY,
    compressed_type_id BIGINT NOT NULL UNIQUE
);
ALTER TABLE user_industry_facilities
    ADD COLUMN IF NOT EXISTS courier_isk DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS courier_m3 DOUBLE PRECISION NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS courier_jita_sell_pct DOUBLE PRECISION NOT NULL DEFAULT 0;
