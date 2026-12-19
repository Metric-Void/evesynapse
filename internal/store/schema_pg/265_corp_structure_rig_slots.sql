-- Exact rig slot observations from authorized corporation structure and
-- asset snapshots. This is observation provenance only and is never copied
-- into user_industry_facilities or industry_facility_rigs.

CREATE TABLE IF NOT EXISTS corp_structure_rig_slots (
    structure_id BIGINT NOT NULL,
    corp_id      BIGINT NOT NULL,
    slot         SMALLINT NOT NULL CHECK (slot BETWEEN 0 AND 2),
    rig_type_id  BIGINT NOT NULL CHECK (rig_type_id > 0),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (structure_id, slot)
);

CREATE INDEX IF NOT EXISTS corp_structure_rig_slots_corp_idx
    ON corp_structure_rig_slots (corp_id);
