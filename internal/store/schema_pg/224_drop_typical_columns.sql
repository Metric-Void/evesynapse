-- Schema step 224: the retired book typicals and raw averages leave
-- the stats tables.
--
-- Prices come from the pricing engine (market_item_prices) and the
-- traded figures from ESI history (VWAP (7d) / (30d), ma_trend_pct,
-- volatility_30d). Since 1.0.7.3 nothing reads the typical sell and
-- buy, their trim bands, the raw order averages, maxima, P5s and
-- standard deviations, the typical-based 1d/7d/30d changes, the 7-day
-- typical average, or the old median mover change and score; the sweep
-- stopped writing them in the same release as this step. Dropping a
-- column is a catalog change: no table rewrite.

ALTER TABLE market_region_stats
    DROP COLUMN IF EXISTS typical_sell,
    DROP COLUMN IF EXISTS sell_band,
    DROP COLUMN IF EXISTS typical_buy,
    DROP COLUMN IF EXISTS buy_band,
    DROP COLUMN IF EXISTS sell_avg,
    DROP COLUMN IF EXISTS sell_max,
    DROP COLUMN IF EXISTS sell_p5,
    DROP COLUMN IF EXISTS sell_stddev,
    DROP COLUMN IF EXISTS buy_avg,
    DROP COLUMN IF EXISTS buy_min,
    DROP COLUMN IF EXISTS buy_p5,
    DROP COLUMN IF EXISTS buy_stddev,
    DROP COLUMN IF EXISTS sell_chg_1d,
    DROP COLUMN IF EXISTS sell_chg_7d,
    DROP COLUMN IF EXISTS sell_chg_30d,
    DROP COLUMN IF EXISTS buy_chg_1d,
    DROP COLUMN IF EXISTS buy_chg_7d,
    DROP COLUMN IF EXISTS buy_chg_30d,
    DROP COLUMN IF EXISTS sell_avg_7d,
    DROP COLUMN IF EXISTS mover_chg_7v30,
    DROP COLUMN IF EXISTS mover_score;

ALTER TABLE market_region_stats_daily
    DROP COLUMN IF EXISTS typical_sell,
    DROP COLUMN IF EXISTS sell_band,
    DROP COLUMN IF EXISTS typical_buy,
    DROP COLUMN IF EXISTS buy_band,
    DROP COLUMN IF EXISTS sell_avg,
    DROP COLUMN IF EXISTS sell_max,
    DROP COLUMN IF EXISTS sell_p5,
    DROP COLUMN IF EXISTS sell_stddev,
    DROP COLUMN IF EXISTS buy_avg,
    DROP COLUMN IF EXISTS buy_min,
    DROP COLUMN IF EXISTS buy_p5,
    DROP COLUMN IF EXISTS buy_stddev;

ALTER TABLE market_station_stats
    DROP COLUMN IF EXISTS typical_sell,
    DROP COLUMN IF EXISTS typical_buy;
