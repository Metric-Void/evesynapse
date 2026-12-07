-- Schema step 229: remembered reaction tool preferences per account.
--
-- Stores the last facility, pricing basis, market region, hauling cost,
-- Reactions skill override, and planner schedule options so signed-in
-- readers do not have to re-enter them on every visit.

CREATE TABLE IF NOT EXISTS user_reaction_prefs (
    user_id     BIGINT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    facility    TEXT NOT NULL DEFAULT '',
    region_id   BIGINT NOT NULL DEFAULT 0,
    in_basis    TEXT NOT NULL DEFAULT '',
    out_basis   TEXT NOT NULL DEFAULT '',
    haul_isk_m3 DOUBLE PRECISION NOT NULL DEFAULT 0,
    rx_level    INTEGER NOT NULL DEFAULT -1,
    max_job     TEXT NOT NULL DEFAULT '',
    stages      TEXT NOT NULL DEFAULT '',
    min_split   TEXT NOT NULL DEFAULT '',
    sub_running BOOLEAN NOT NULL DEFAULT TRUE,
    sub_hangar  BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
