CREATE TABLE IF NOT EXISTS market_maintenance_profiles (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    location_id BIGINT NOT NULL CHECK (location_id > 0),
    character_id BIGINT REFERENCES characters(character_id) ON DELETE SET NULL
);

CREATE INDEX IF NOT EXISTS market_maintenance_profiles_user ON market_maintenance_profiles(user_id);

CREATE TABLE IF NOT EXISTS market_maintenance_targets (
    profile_id BIGINT NOT NULL REFERENCES market_maintenance_profiles(id) ON DELETE CASCADE,
    type_id BIGINT NOT NULL,
    target_qty BIGINT NOT NULL CHECK (target_qty >= 0),
    PRIMARY KEY (profile_id, type_id)
);

-- A source is either an authenticated structure (account, character, structure,
-- 0) or a public regional item book (0, 0, region, type). A structure
-- response must never be read under a different account or character.
CREATE TABLE IF NOT EXISTS market_maintenance_books (
    user_id BIGINT NOT NULL,
    character_id BIGINT NOT NULL,
    market_id BIGINT NOT NULL,
    type_id BIGINT NOT NULL,
    system_id BIGINT NOT NULL DEFAULT 0,
    location_name TEXT NOT NULL DEFAULT '',
    orders TEXT NOT NULL DEFAULT '[]',
    fetched_at TIMESTAMPTZ,
    next_fetch TIMESTAMPTZ NOT NULL,
    fetch_error TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (user_id, character_id, market_id, type_id)
);

-- The queue is driven by configuration, not by visits to the page. Shared
-- sources are listed just once, and removing the last target drops demand.
CREATE OR REPLACE VIEW market_maintenance_sources AS
SELECT DISTINCT p.user_id, c.character_id, p.location_id AS market_id, 0::bigint AS type_id
FROM market_maintenance_profiles p
JOIN characters c ON c.character_id = p.character_id AND c.user_id = p.user_id
WHERE p.location_id > 1000000000000
  AND EXISTS (SELECT 1 FROM market_maintenance_targets t WHERE t.profile_id = p.id)
UNION
SELECT DISTINCT 0::bigint, 0::bigint, sys.region_id, t.type_id
FROM market_maintenance_profiles p
JOIN market_maintenance_targets t ON t.profile_id = p.id
LEFT JOIN sde_stations st ON st.station_id = p.location_id
LEFT JOIN characters c ON c.character_id = p.character_id AND c.user_id = p.user_id
LEFT JOIN market_maintenance_books b ON b.user_id = p.user_id AND b.character_id = c.character_id
    AND b.market_id = p.location_id AND b.type_id = 0 AND b.fetch_error = ''
JOIN sde_systems sys ON sys.system_id = COALESCE(st.system_id, b.system_id)
WHERE sys.region_id > 0;
