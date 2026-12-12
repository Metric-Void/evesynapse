-- Unconstrained Estimated Value (Mark before ClampMarkToBook holds it
-- inside the live hub spread [BidBest, AskBest]) and precomputed
-- trend-vs-value verdict on market_value_moves. Existing rows keep
-- mark_unconstrained = 0 and fall back to mark on read (COALESCE/NULLIF
-- in SQL, UnconstrainedMark() in Go), avoiding a startup table rewrite.

ALTER TABLE market_item_prices
    ADD COLUMN IF NOT EXISTS mark_unconstrained DOUBLE PRECISION NOT NULL DEFAULT 0;

ALTER TABLE market_region_stats_daily
    ADD COLUMN IF NOT EXISTS mark_unconstrained DOUBLE PRECISION NOT NULL DEFAULT 0;

ALTER TABLE market_value_moves
    ADD COLUMN IF NOT EXISTS signal       TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS vs_value_pct DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS value_band   DOUBLE PRECISION;
