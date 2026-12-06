-- Schema step 227: user_industry_facilities, the structures a pilot
-- saves once and picks in the Reactions tool (refineries) and the
-- Build Planner (engineering complexes). Corp refineries are read
-- live from the corp structures snapshot and are not stored here; a
-- saved row may point at one (structure_id) to keep its own tax.
-- sci_override_pct stands in for the system cost index where ESI has
-- none (wormhole space). User data: nothing to backfill.
CREATE TABLE IF NOT EXISTS user_industry_facilities (
    id               BIGSERIAL PRIMARY KEY,
    user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    structure_id     BIGINT,
    system_id        BIGINT NOT NULL,
    hull_type_id     BIGINT NOT NULL,
    activity         TEXT NOT NULL CHECK (activity IN ('reaction', 'manufacturing')),
    me_rig           TEXT NOT NULL DEFAULT 'none' CHECK (me_rig IN ('none', 't1', 't2')),
    te_rig           TEXT NOT NULL DEFAULT 'none' CHECK (te_rig IN ('none', 't1', 't2')),
    facility_tax_pct DOUBLE PRECISION NOT NULL DEFAULT 0,
    sci_override_pct DOUBLE PRECISION,
    is_default       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS user_industry_facilities_user_idx ON user_industry_facilities (user_id, activity);
