-- Schema step 249: Repro Watcher profiles.
--
-- One row per saved comparison settings: regions and source locations
-- to search, market groups and quick toggles, tier inclusions, the
-- refine and scrapmetal efficiencies, the in-game reprocessing tax
-- percentage, the courier terms, and the side the Jita 4-4 output
-- benchmark values on. Settings are stored as a versioned JSONB blob
-- the module owns; computed rows are never persisted, they are ranked
-- from stored quotes at every run. The revision number lets a save
-- detect that another tab overwrote it.

CREATE TABLE IF NOT EXISTS repro_watcher_profiles (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 80),
    revision BIGINT NOT NULL DEFAULT 1,
    settings JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS repro_watcher_profiles_user ON repro_watcher_profiles(user_id);
