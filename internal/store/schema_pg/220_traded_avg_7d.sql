-- Schema step 220: the 7-day moving average, stored.
--
-- traded_avg_7d is MA7, the unit-weighted traded average (sum of
-- average * volume over sum of volume) over the same 7-day window as
-- isk_traded_7d, ending at the last ESI-published day. MA30 is the
-- existing traded_avg_30d. Both are written at history ingest, so the
-- change feed, Trends, Trade ideas and the item page read one figure.
--
-- volatility_30d keeps its column and changes its source: the sample
-- standard deviation of log returns of the ESI daily traded average
-- over the 30-day window, skipping days with no trades, needing 7
-- traded days (else NULL). It was the log returns of the daily typical
-- sell. Rows take the new figure from their next history refresh.

-- ma_trend_pct is MA7 against MA30 in percent (NULL without both),
-- the trend Recent Changes, hub confirmation, the movers ranking and
-- Trends all read.

ALTER TABLE market_region_stats
    ADD COLUMN IF NOT EXISTS traded_avg_7d DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS ma_trend_pct  DOUBLE PRECISION;

UPDATE market_region_stats
SET traded_avg_7d = isk_traded_7d / avg_vol_7d
WHERE avg_vol_7d > 0 AND isk_traded_7d > 0;

UPDATE market_region_stats
SET ma_trend_pct = (traded_avg_7d - traded_avg_30d) / traded_avg_30d * 100.0
WHERE traded_avg_7d > 0 AND traded_avg_30d > 0;
