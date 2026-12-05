-- Schema step 221: the hub's best prices on each daily row.
--
-- ask_best and bid_best are the engine's best sell and best usable buy
-- order at the region's hub (market_item_prices, schema 213), written
-- beside the day's value close (mark) so the item page's order book
-- history charts the hub's best prices and the value, never the retired
-- typical prices. Past days cannot be rebuilt (no hub book is stored for
-- them): today's rows take the current figures here and every day after
-- is written by the sweeps.

ALTER TABLE market_region_stats_daily
    ADD COLUMN IF NOT EXISTS ask_best DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS bid_best DOUBLE PRECISION NOT NULL DEFAULT 0;

UPDATE market_region_stats_daily d
SET ask_best = p.ask_best, bid_best = p.bid_best
FROM market_item_prices p
WHERE d.day = to_char((now() AT TIME ZONE 'UTC')::date, 'YYYY-MM-DD')
  AND p.region_id = d.region_id AND p.type_id = d.type_id
  AND (p.ask_best > 0 OR p.bid_best > 0);
