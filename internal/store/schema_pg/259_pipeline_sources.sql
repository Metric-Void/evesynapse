-- Selections are independent from Stock Watch and corporate net-worth
-- settings. The owner must be reauthorized against current snapshots when
-- the planner reads these rows.
CREATE TABLE IF NOT EXISTS pipeline_hangar_sources (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('character', 'corporation')),
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    location_id BIGINT NOT NULL CHECK (location_id > 0),
    division INTEGER NOT NULL,
    CHECK ((owner_kind = 'character' AND division = 0) OR
           (owner_kind = 'corporation' AND division BETWEEN 1 AND 7)),
    PRIMARY KEY (user_id, owner_kind, owner_id, location_id, division)
);
CREATE TABLE IF NOT EXISTS pipeline_job_sources (
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    owner_kind TEXT NOT NULL CHECK (owner_kind IN ('character', 'corporation')),
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    installer_id BIGINT NOT NULL CHECK (installer_id > 0),
    CHECK (owner_kind <> 'character' OR owner_id = installer_id),
    PRIMARY KEY (user_id, owner_kind, owner_id, installer_id)
);
