-- Per-reader corporation folds keep Home bounded without making preferences
-- part of the worker's stored asset data. A marker also represents empty books.
CREATE TABLE IF NOT EXISTS corp_asset_folds (
    character_id BIGINT NOT NULL REFERENCES characters(character_id) ON DELETE CASCADE,
    corporation_id BIGINT NOT NULL,
    payload_hash TEXT NOT NULL,
    computed_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (character_id, corporation_id)
);

CREATE TABLE IF NOT EXISTS corp_asset_location_values (
    character_id BIGINT NOT NULL REFERENCES characters(character_id) ON DELETE CASCADE,
    corporation_id BIGINT NOT NULL,
    location_id BIGINT NOT NULL,
    location_type TEXT NOT NULL,
    division TEXT NOT NULL,
    est_value DOUBLE PRECISION NOT NULL,
    value_buy DOUBLE PRECISION NOT NULL,
    priced_stacks BIGINT NOT NULL,
    total_stacks BIGINT NOT NULL,
    total_items BIGINT NOT NULL,
    PRIMARY KEY (character_id, corporation_id, location_id, division)
);
