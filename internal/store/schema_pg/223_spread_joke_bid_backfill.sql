-- Schema step 223: no spread percentage on a joke bid, for every row.
--
-- The sweep stores no spread_pct when the hub's best buy sits under a
-- tenth of the value (pricing.DegenerateBidRatio): a joke bid is no
-- buyer, and the change feed reports the empty buy side instead. That
-- rule only reaches the rows a sweep rewrites, so an item whose book
-- has not changed since kept its exploded figure (12,000 hub rows on
-- 2026-12-05, up to 649,999,999,900%). This clears them once, by the
-- sweep's own rule against the engine's current hub prices; from here
-- the sweep keeps every row to it.

UPDATE market_region_stats s
SET spread_pct = NULL, spread_widened = false
FROM market_item_prices p
WHERE p.region_id = s.region_id AND p.type_id = s.type_id
  AND (s.spread_pct IS NOT NULL OR s.spread_widened)
  AND NOT (p.bid_best > 0 AND p.ask_best > p.bid_best
           AND p.bid_best >= 0.1 * COALESCE(NULLIF(p.mark, 0), p.ask_best));
