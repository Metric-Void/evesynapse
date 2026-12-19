-- Existing tier-only settings remain estimates; they are not exact fittings.
ALTER TABLE user_industry_facilities
    ADD COLUMN IF NOT EXISTS rig_fit_mode TEXT NOT NULL DEFAULT 'legacy'
    CHECK (rig_fit_mode IN ('legacy', 'exact'));

CREATE TABLE IF NOT EXISTS industry_facility_rigs (
    facility_id BIGINT NOT NULL REFERENCES user_industry_facilities(id) ON DELETE CASCADE,
    slot SMALLINT NOT NULL CHECK (slot BETWEEN 0 AND 2),
    rig_type_id BIGINT NOT NULL CHECK (rig_type_id > 0),
    PRIMARY KEY (facility_id, slot)
);
