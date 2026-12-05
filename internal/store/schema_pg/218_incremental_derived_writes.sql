-- Schema step 218: derived tables written incrementally.
--
-- The ranked movers and the kill leaderboards were rebuilt in full on
-- every pass (delete everything, insert everything), so every row was
-- written again even when nothing about it changed. They now merge:
-- a row whose values did not change is not written, and only the keys
-- that left the set are deleted. The contents stay exactly what the
-- full rebuild produced.
--
-- market_movers_stamps holds the time each region's movers were last
-- ranked. The Trends page's "updated" stamp read updated_at from any
-- one row, which was the same on every row only while every row was
-- rewritten. Existing regions start from the newest stamp their rows
-- hold.
--
-- The two stage tables are per-run scratch space, like
-- kill_leaders_win and kill_leaders_att (step 155): a run fills one,
-- merges it into the stored table and empties it in one transaction,
-- so nothing in them outlives a run and they are unlogged.

CREATE TABLE IF NOT EXISTS market_movers_stamps (
    region_id BIGINT PRIMARY KEY,
    ranked_at TIMESTAMPTZ NOT NULL
);

INSERT INTO market_movers_stamps (region_id, ranked_at)
SELECT region_id, MAX(updated_at)
FROM market_movers_ranked
GROUP BY region_id
ON CONFLICT (region_id) DO NOTHING;

CREATE UNLOGGED TABLE IF NOT EXISTS kill_leaders_totals_stage (
    day       DATE NOT NULL,
    board     SMALLINT NOT NULL,
    scope     SMALLINT NOT NULL,
    scope_id  BIGINT NOT NULL,
    entity_id BIGINT NOT NULL,
    kills     INTEGER NOT NULL DEFAULT 0,
    solo      INTEGER NOT NULL DEFAULT 0,
    isk       DOUBLE PRECISION NOT NULL DEFAULT 0,
    PRIMARY KEY (day, board, scope, scope_id, entity_id)
);

CREATE UNLOGGED TABLE IF NOT EXISTS kill_leaders_stage (
    period     TEXT NOT NULL,
    scope_kind TEXT NOT NULL,
    scope_id   BIGINT NOT NULL,
    board      TEXT NOT NULL,
    entity_id  BIGINT NOT NULL,
    kills      BIGINT NOT NULL DEFAULT 0,
    solo       BIGINT NOT NULL DEFAULT 0,
    isk        DOUBLE PRECISION NOT NULL DEFAULT 0,
    rank_kills INTEGER NOT NULL,
    rank_isk   INTEGER NOT NULL,
    PRIMARY KEY (period, scope_kind, scope_id, board, entity_id)
);
