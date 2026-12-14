CREATE TABLE IF NOT EXISTS stock_watch_profiles (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 80)
);
CREATE INDEX IF NOT EXISTS stock_watch_owner ON stock_watch_profiles(user_id, name, id);

CREATE TABLE IF NOT EXISTS stock_watch_sources (
    profile_id BIGINT NOT NULL REFERENCES stock_watch_profiles(id) ON DELETE CASCADE,
    owner_kind TEXT NOT NULL,
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    location_id BIGINT NOT NULL CHECK (location_id > 0),
    division INTEGER NOT NULL,
    CHECK ((owner_kind = 'character' AND division = 0) OR
           (owner_kind = 'corporation' AND division BETWEEN 1 AND 7)),
    PRIMARY KEY (profile_id, owner_kind, owner_id, location_id, division)
);

CREATE TABLE IF NOT EXISTS stock_watch_targets (
    profile_id BIGINT NOT NULL REFERENCES stock_watch_profiles(id) ON DELETE CASCADE,
    type_id BIGINT NOT NULL,
    target_qty BIGINT NOT NULL CHECK (target_qty > 0),
    PRIMARY KEY (profile_id, type_id)
);
