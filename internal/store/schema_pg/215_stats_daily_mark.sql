-- Schema step 215: the estimated value's daily close for every region.
--
-- market_region_stats_daily already keeps one row per item, region and
-- day for every swept region (400 days). mark is the engine's estimated
-- value (Mark) as stored at the day's last write, so every region keeps
-- the value's daily history next to the order book's: the value moves
-- (market_value_moves, schema 214) and the order book history chart read
-- it. 0 means no value that day. Past rows are filled once from the hub
-- daily snapshots (market_item_price_daily) and, elsewhere, from market
-- history (value daily backfill v1).

ALTER TABLE market_region_stats_daily
    ADD COLUMN IF NOT EXISTS mark DOUBLE PRECISION NOT NULL DEFAULT 0;
