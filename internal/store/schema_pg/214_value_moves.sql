-- Schema step 214: how each item's value (the engine's Mark) moved.
--
-- One row per (region, type) for every swept region, written inside
-- the region sweep from the daily value closes (market_region_stats_daily
-- mark, schema 215): the
-- change of the live Mark against its newest daily close 1-3, 7-9 and
-- 30-35 days back (percent, NULL without a close in the window), the
-- daily swing (standard deviation of the daily close-to-close change
-- over 30 days, percent, NULL under 7 changes), and the 30-day line of
-- daily closes with its low, high and mean. Trends, Market Movers,
-- the browser, the watchlist and its alerts read these, so a move is
-- always a move of the value and never of an asking-price median.
-- Filled by each region's one full rewrite (value moves seed v1).

CREATE TABLE IF NOT EXISTS market_value_moves (
    region_id  BIGINT           NOT NULL,
    type_id    BIGINT           NOT NULL,
    chg_1d     DOUBLE PRECISION,
    chg_7d     DOUBLE PRECISION,
    chg_30d    DOUBLE PRECISION,
    swing_30d  DOUBLE PRECISION,
    spark_30d  TEXT             NOT NULL DEFAULT '',
    low_30d    DOUBLE PRECISION NOT NULL DEFAULT 0,
    high_30d   DOUBLE PRECISION NOT NULL DEFAULT 0,
    mean_30d   DOUBLE PRECISION NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ      NOT NULL DEFAULT NOW(),
    PRIMARY KEY (region_id, type_id)
);
