-- Market baskets (schema 103): presets (user_id NULL) and players'
-- own baskets, their items, and each basket's stored daily value.

-- name: ListMarketBasketsFor :many
-- The basket list: the presets, then the reader's own baskets
-- (user_id 0 reads presets only), each with its latest stored value.
SELECT b.id, b.user_id, b.preset_key, b.name, b.region_id, b.updated_at,
       (SELECT COUNT(*) FROM market_basket_items i WHERE i.basket_id = b.id) AS item_count,
       COALESCE(v.day, '') AS value_day, COALESCE(v.value_sell, 0) AS value_sell,
       COALESCE(v.priced_items, 0) AS priced_items
FROM market_baskets b
LEFT JOIN LATERAL (
    SELECT d.day, d.value_sell, d.priced_items FROM market_basket_values_daily d
    WHERE d.basket_id = b.id ORDER BY d.day DESC LIMIT 1
) v ON true
WHERE b.user_id IS NULL OR b.user_id = sqlc.arg(user_id)::bigint
ORDER BY (b.user_id IS NULL) DESC, b.name, b.id
LIMIT 200;

-- name: GetMarketBasket :one
SELECT id, user_id, preset_key, name, region_id, created_at, updated_at
FROM market_baskets WHERE id = $1;

-- name: CountMarketBasketsForUser :one
SELECT COUNT(*) FROM market_baskets WHERE user_id = $1;

-- name: CreateMarketBasket :one
INSERT INTO market_baskets (user_id, name, region_id)
VALUES ($1, $2, $3)
RETURNING id;

-- name: UpdateMarketBasket :exec
UPDATE market_baskets SET name = $3, region_id = $4, updated_at = now()
WHERE id = $1 AND user_id = $2;

-- name: DeleteMarketBasket :exec
DELETE FROM market_baskets WHERE id = $1 AND user_id = $2;

-- name: DeleteMarketBasketItems :exec
DELETE FROM market_basket_items WHERE basket_id = $1;

-- name: InsertMarketBasketItem :exec
INSERT INTO market_basket_items (basket_id, type_id, quantity)
VALUES ($1, $2, $3)
ON CONFLICT (basket_id, type_id) DO UPDATE SET
    quantity = market_basket_items.quantity + excluded.quantity;

-- name: ListMarketBasketItems :many
SELECT type_id, quantity FROM market_basket_items
WHERE basket_id = $1
ORDER BY type_id
LIMIT 500;

-- name: DeleteMarketBasketValues :exec
DELETE FROM market_basket_values_daily WHERE basket_id = $1;

-- name: RebuildMarketBasketValues :execrows
-- One basket's value history inside the window the pages read
-- (bookTrendDays), from the house-order unit values stored for its
-- region (schema 203). Only days where every item has a stored value
-- are written, so a new or edited basket's line starts where all its
-- items were priced and never jumps when an item joins.
INSERT INTO market_basket_values_daily (basket_id, day, value_sell, value_buy, priced_items, item_count, house)
SELECT b.id, v.day,
       SUM(i.quantity * COALESCE(v.unit_sell, 0)),
       SUM(i.quantity * COALESCE(v.unit_buy, 0)),
       COUNT(*) FILTER (WHERE v.unit_sell > 0),
       COUNT(*),
       true
FROM market_baskets b
JOIN market_basket_items i ON i.basket_id = b.id
JOIN market_basket_type_values_daily v ON v.region_id = b.region_id AND v.type_id = i.type_id
WHERE b.id = sqlc.arg(basket_id) AND v.day >= sqlc.arg(since)::text
GROUP BY b.id, v.day
HAVING COUNT(*) = (SELECT COUNT(*) FROM market_basket_items c WHERE c.basket_id = b.id)
ON CONFLICT (basket_id, day) DO UPDATE SET
    value_sell = excluded.value_sell, value_buy = excluded.value_buy,
    priced_items = excluded.priced_items, item_count = excluded.item_count,
    house = true;

-- name: RefreshMarketBasketValuesForRegion :execrows
-- Today's value of every basket priced in one region, from the
-- house-order unit values just stored for the day (schema 203).
INSERT INTO market_basket_values_daily (basket_id, day, value_sell, value_buy, priced_items, item_count, house)
SELECT b.id, sqlc.arg(day)::text,
       SUM(i.quantity * COALESCE(v.unit_sell, 0)),
       SUM(i.quantity * COALESCE(v.unit_buy, 0)),
       COUNT(*) FILTER (WHERE v.unit_sell > 0),
       COUNT(*),
       true
FROM market_baskets b
JOIN market_basket_items i ON i.basket_id = b.id
LEFT JOIN market_basket_type_values_daily v
  ON v.region_id = b.region_id AND v.type_id = i.type_id AND v.day = sqlc.arg(day)::text
WHERE b.region_id = sqlc.arg(region_id)
GROUP BY b.id
ON CONFLICT (basket_id, day) DO UPDATE SET
    value_sell = excluded.value_sell, value_buy = excluded.value_buy,
    priced_items = excluded.priced_items, item_count = excluded.item_count,
    house = true;

-- name: ListMarketBasketTypesForRegion :many
-- Every type held by a basket priced in one region: the types whose
-- house-order values are stored each day.
SELECT DISTINCT i.type_id
FROM market_baskets b
JOIN market_basket_items i ON i.basket_id = b.id
WHERE b.region_id = $1
ORDER BY i.type_id;

-- name: PruneMarketBasketTypeValues :exec
DELETE FROM market_basket_type_values_daily
WHERE region_id = sqlc.arg(region_id) AND day < sqlc.arg(before)::text;

-- name: ListMarketBasketTypeValues :many
-- Stored house-order unit values for a set of types in one region from
-- a start day on, oldest first per type: the item changes.
SELECT type_id, day, unit_sell
FROM market_basket_type_values_daily
WHERE region_id = sqlc.arg(region_id) AND type_id = ANY(sqlc.arg(type_ids)::bigint[]) AND day >= sqlc.arg(since)::text
ORDER BY type_id, day;

-- name: ListMarketBasketValues :many
-- A basket's value over time, oldest first, from a start day on.
SELECT day, value_sell, value_buy, priced_items, item_count
FROM market_basket_values_daily
WHERE basket_id = sqlc.arg(basket_id) AND day >= sqlc.arg(since) AND house
ORDER BY day
LIMIT 400;

-- name: ListMarketBasketValuesForBaskets :many
-- Recent stored values for a set of baskets at once (the list
-- page's change figures), oldest first per basket.
SELECT basket_id, day, value_sell, value_buy, priced_items, item_count
FROM market_basket_values_daily
WHERE basket_id = ANY(sqlc.arg(basket_ids)::bigint[]) AND day >= sqlc.arg(since) AND house
ORDER BY basket_id, day
LIMIT 2000;

-- name: ListMarketBasketOutsideMovers :many
-- The biggest movers outside a basket: types in the same market
-- groups as its items, in its region, that it does not hold, gated
-- by the shared Trends activity floors (7-day average ISK traded
-- and daily trade count) and ranked by mover_score (or the same
-- volume-weighted move score for 1-day and 30-day windows).
SELECT s.type_id, COALESCE(NULLIF(p.mark, 0), NULLIF(p.sell, 0), s.typical_sell)::double precision AS typical_sell,
       s.sell_chg_1d, s.sell_chg_7d, s.sell_chg_30d,
       s.mover_chg_7v30, s.avg_daily_volume_30d, s.isk_traded_7d, s.avg_orders_7d, s.mover_score
FROM market_region_stats s
LEFT JOIN market_item_prices p ON p.region_id = s.region_id AND p.type_id = s.type_id
JOIN sde_types t ON t.type_id = s.type_id
WHERE s.region_id = sqlc.arg(region_id)
  AND t.market_group_id IN (
      SELECT DISTINCT bt.market_group_id FROM market_basket_items bi
      JOIN sde_types bt ON bt.type_id = bi.type_id
      WHERE bi.basket_id = sqlc.arg(basket_id) AND bt.market_group_id > 0)
  AND s.type_id NOT IN (SELECT bi.type_id FROM market_basket_items bi WHERE bi.basket_id = sqlc.arg(basket_id))
  AND s.typical_sell > 0
  AND s.isk_traded_7d >= sqlc.arg(min_isk)::double precision
  AND s.avg_orders_7d >= sqlc.arg(min_trades)::double precision
  AND (CASE sqlc.arg(period)::int
       WHEN 1 THEN CASE WHEN s.sell_chg_1d IS NOT NULL AND s.sell_chg_1d <> 0 THEN ABS(s.sell_chg_1d) * LN(1.0 + GREATEST(s.isk_traded_7d, 0)) END
       WHEN 30 THEN CASE WHEN s.sell_chg_30d IS NOT NULL AND s.sell_chg_30d <> 0 THEN ABS(s.sell_chg_30d) * LN(1.0 + GREATEST(s.isk_traded_7d, 0)) END
       ELSE CASE WHEN s.mover_score IS NOT NULL AND s.mover_score > 0 THEN s.mover_score END
       END) IS NOT NULL
ORDER BY (CASE sqlc.arg(period)::int
          WHEN 1 THEN ABS(s.sell_chg_1d) * LN(1.0 + GREATEST(s.isk_traded_7d, 0))
          WHEN 30 THEN ABS(s.sell_chg_30d) * LN(1.0 + GREATEST(s.isk_traded_7d, 0))
          ELSE s.mover_score
          END) DESC, s.type_id
LIMIT 10;

-- name: ResolveTypeNamesExact :many
-- Exact, case-insensitive type names to ids (published market types
-- first) for a pasted basket list.
SELECT DISTINCT ON (lower(name)) type_id, name
FROM sde_types
WHERE lower(name) = ANY(sqlc.arg(names)::text[])
ORDER BY lower(name), (market_group_id > 0) DESC, published DESC, type_id;

-- name: ListMarketBasketsWithoutHistory :many
-- Baskets in a region with no stored value yet (a fresh preset, or
-- one created before its region's first sweep): their history is
-- rebuilt from the daily rows before today's value lands.
SELECT b.id FROM market_baskets b
WHERE b.region_id = $1
  AND EXISTS (SELECT 1 FROM market_basket_items i WHERE i.basket_id = b.id)
  AND NOT EXISTS (SELECT 1 FROM market_basket_values_daily v WHERE v.basket_id = b.id)
ORDER BY b.id
LIMIT 200;

-- name: UpsertWatchlistBasket :exec
INSERT INTO market_watchlist_baskets (user_id, basket_id, threshold_pct)
VALUES ($1, $2, $3)
ON CONFLICT (user_id, basket_id) DO UPDATE SET
    threshold_pct = excluded.threshold_pct;

-- name: DeleteWatchlistBasket :exec
DELETE FROM market_watchlist_baskets
WHERE user_id = $1 AND basket_id = $2;

-- name: ListWatchlistBasketsByUser :many
-- The baskets a player watches that they can still see: their own
-- and the presets. A basket that stops being visible drops off.
SELECT w.basket_id, b.name, b.region_id, w.threshold_pct
FROM market_watchlist_baskets w
JOIN market_baskets b ON b.id = w.basket_id
WHERE w.user_id = $1
  AND (b.user_id IS NULL OR b.user_id = $1)
ORDER BY b.name, w.basket_id;

-- ---------------------------------------------------------------------
-- Stored basket figures (schema 123), derived where values are written.

-- name: ListMarketBasketIDsForRegion :many
SELECT id FROM market_baskets WHERE region_id = $1 ORDER BY id;

-- name: ListMarketBasketItemsForBaskets :many
SELECT basket_id, type_id, quantity FROM market_basket_items
WHERE basket_id = ANY(sqlc.arg(basket_ids)::bigint[])
ORDER BY basket_id, type_id;

-- name: ListMarketBasketRegions :many
SELECT id, region_id FROM market_baskets WHERE id = ANY(sqlc.arg(basket_ids)::bigint[]);

-- name: DeleteMarketBasketItemStats :exec
DELETE FROM market_basket_item_stats WHERE basket_id = ANY(sqlc.arg(basket_ids)::bigint[]);

-- name: ListMarketBasketSummaries :many
SELECT basket_id, value_sell, value_buy, priced_items, item_count,
       chg_1d, chg_7d, chg_30d, delta_1d, delta_7d, delta_30d,
       line_30d, line_dir, spark_30d, low_30d, high_30d, mean_30d
FROM market_basket_summary
WHERE basket_id = ANY(sqlc.arg(basket_ids)::bigint[]);

-- name: ListMarketBasketItemStats :many
-- One basket's items, worth first (bounded by the basket item cap).
SELECT type_id, priced, unit, value, share_pct,
       chg_1d, chg_7d, chg_30d, impact_1d, impact_7d, impact_30d
FROM market_basket_item_stats
WHERE basket_id = $1
ORDER BY value DESC, type_id
LIMIT 500;

-- name: ListMarketBasketMovers :many
-- The items that moved the basket most over a period, up (sign 1) or
-- down (sign -1), ranked by the ISK they moved it.
SELECT type_id, unit,
       COALESCE(CASE sqlc.arg(period)::int WHEN 1 THEN chg_1d WHEN 30 THEN chg_30d ELSE chg_7d END, 'NaN')::float8 AS chg,
       COALESCE(CASE sqlc.arg(period)::int WHEN 1 THEN impact_1d WHEN 30 THEN impact_30d ELSE impact_7d END, 0)::float8 AS impact
FROM market_basket_item_stats
WHERE basket_id = sqlc.arg(basket_id)
  AND sqlc.arg(sign)::int * (CASE sqlc.arg(period)::int WHEN 1 THEN impact_1d WHEN 30 THEN impact_30d ELSE impact_7d END) > 0
ORDER BY sqlc.arg(sign)::int * (CASE sqlc.arg(period)::int WHEN 1 THEN impact_1d WHEN 30 THEN impact_30d ELSE impact_7d END) DESC
LIMIT 5;
