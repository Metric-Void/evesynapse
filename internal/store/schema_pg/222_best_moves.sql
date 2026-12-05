-- Step 222: the hub's Best Sell and Best Buy move against their daily
-- bests (market_region_stats_daily ask_best / bid_best, schema 221)
-- 1-3, 7-9 and 30-35 days back, in percent, written with the value
-- moves at each sweep (RefreshMarketValueMoves). NULL until the daily
-- rows hold that day or with no real price (a joke bid). Rows fill at
-- their region's next sweep.

ALTER TABLE market_value_moves
    ADD COLUMN IF NOT EXISTS ask_chg_1d  DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS ask_chg_7d  DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS ask_chg_30d DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS bid_chg_1d  DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS bid_chg_7d  DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS bid_chg_30d DOUBLE PRECISION;
