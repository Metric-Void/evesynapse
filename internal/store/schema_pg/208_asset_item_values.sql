-- Schema step 208: per-item stored asset rows for the Assets page.
--
-- One row per character per displayed asset row (top-level ships,
-- loose stacks, station containers, and items inside station
-- containers), folded alongside asset_location_values at ingest time.
-- Ships carry their full subtree value (hull, fitted modules, cargo,
-- and item-aware abyssal estimates); container cards carry their
-- inside value and counts; plain rows carry their own value and
-- abyssal provenance. The Assets page sorts, filters, and pages
-- directly in SQL with ORDER BY and LIMIT instead of pricing on
-- render.

CREATE TABLE IF NOT EXISTS asset_item_values (
    user_id           BIGINT NOT NULL,
    character_id      BIGINT NOT NULL,
    item_id           BIGINT NOT NULL,
    location_id       BIGINT NOT NULL,
    location_type     TEXT NOT NULL DEFAULT '',
    division          TEXT NOT NULL DEFAULT '',
    parent_item_id    BIGINT NOT NULL DEFAULT 0,
    ancestor_ids      BIGINT[] NOT NULL DEFAULT '{}',
    has_children      BOOLEAN NOT NULL DEFAULT FALSE,
    type_id           BIGINT NOT NULL,
    group_id          BIGINT NOT NULL DEFAULT 0,
    category_id       BIGINT NOT NULL DEFAULT 0,
    meta_group        INTEGER NOT NULL DEFAULT 0,
    is_ship           BOOLEAN NOT NULL DEFAULT FALSE,
    is_singleton      BOOLEAN NOT NULL DEFAULT FALSE,
    is_blueprint_copy BOOLEAN NOT NULL DEFAULT FALSE,
    is_abyssal        BOOLEAN NOT NULL DEFAULT FALSE,
    assembled         BOOLEAN NOT NULL DEFAULT FALSE,
    name              TEXT NOT NULL DEFAULT '',
    type_name         TEXT NOT NULL DEFAULT '',
    quantity          BIGINT NOT NULL DEFAULT 0,
    volume            DOUBLE PRECISION NOT NULL DEFAULT 0,
    est_value         DOUBLE PRECISION NOT NULL DEFAULT 0,
    value_buy         DOUBLE PRECISION NOT NULL DEFAULT 0,
    has_value         BOOLEAN NOT NULL DEFAULT FALSE,
    has_buy           BOOLEAN NOT NULL DEFAULT FALSE,
    inside_est_value  DOUBLE PRECISION NOT NULL DEFAULT 0,
    inside_value_buy  DOUBLE PRECISION NOT NULL DEFAULT 0,
    inside_volume     DOUBLE PRECISION NOT NULL DEFAULT 0,
    inside_stacks     INTEGER NOT NULL DEFAULT 0,
    inside_unpriced   INTEGER NOT NULL DEFAULT 0,
    sub_slots         INTEGER NOT NULL DEFAULT 0,
    high_slots        INTEGER NOT NULL DEFAULT 0,
    mid_slots         INTEGER NOT NULL DEFAULT 0,
    low_slots         INTEGER NOT NULL DEFAULT 0,
    rig_slots         INTEGER NOT NULL DEFAULT 0,
    cargo_stacks      INTEGER NOT NULL DEFAULT 0,
    price_tier        TEXT NOT NULL DEFAULT '',
    price_asof        TIMESTAMPTZ,
    computed_at       TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, character_id, item_id)
);

CREATE INDEX IF NOT EXISTS asset_item_values_place_idx
    ON asset_item_values (user_id, location_id, division);

CREATE INDEX IF NOT EXISTS asset_item_values_user_div_idx
    ON asset_item_values (user_id, division);

CREATE INDEX IF NOT EXISTS asset_item_values_user_item_idx
    ON asset_item_values (user_id, item_id);

CREATE INDEX IF NOT EXISTS asset_item_values_user_abyssal_idx
    ON asset_item_values (user_id, character_id)
    WHERE is_abyssal;
