-- LP store browser (schema 102): the mirrored NPC loyalty stores
-- and each offer's stored value per swept hub region.

-- name: UpsertLPStoreCorp :exec
-- Seeds a corporation from ESI's NPC corporation list; an existing
-- row keeps its state and stamp.
INSERT INTO lp_store_corps (corporation_id)
VALUES ($1)
ON CONFLICT (corporation_id) DO NOTHING;

-- name: ListDueLPStoreCorps :many
-- The stores whose offers are due a re-read, never-read first.
SELECT corporation_id FROM lp_store_corps
WHERE fetched_at IS NULL OR fetched_at < sqlc.arg(cutoff)
ORDER BY fetched_at NULLS FIRST, corporation_id
LIMIT sqlc.arg(row_cap)::bigint;

-- name: MarkLPStoreCorp :exec
UPDATE lp_store_corps SET state = $2, offer_count = $3, fetched_at = $4
WHERE corporation_id = $1;

-- name: ListUnnamedLPStoreCorps :many
SELECT corporation_id FROM lp_store_corps
WHERE name = '' AND offer_count > 0
ORDER BY corporation_id
LIMIT 500;

-- name: SetLPStoreCorpName :exec
UPDATE lp_store_corps SET name = $2 WHERE corporation_id = $1;

-- name: ListLPOffersByCorp :many
SELECT offer_id, type_id, quantity, lp_cost, isk_cost, ak_cost FROM lp_offers
WHERE corporation_id = $1
ORDER BY offer_id;

-- name: ListLPOfferRequirementsByCorp :many
SELECT offer_id, type_id, quantity FROM lp_offer_requirements
WHERE corporation_id = $1
ORDER BY offer_id, type_id;

-- name: DeleteLPOffersByCorp :exec
DELETE FROM lp_offers WHERE corporation_id = $1;

-- name: DeleteLPOfferRequirementsByCorp :exec
DELETE FROM lp_offer_requirements WHERE corporation_id = $1;

-- name: InsertLPOffer :exec
INSERT INTO lp_offers (corporation_id, offer_id, type_id, quantity, lp_cost, isk_cost, ak_cost)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (corporation_id, offer_id) DO NOTHING;

-- name: InsertLPOfferRequirement :exec
-- A requirement listed twice for one offer adds up.
INSERT INTO lp_offer_requirements (corporation_id, offer_id, type_id, quantity)
VALUES ($1, $2, $3, $4)
ON CONFLICT (corporation_id, offer_id, type_id) DO UPDATE SET
    quantity = lp_offer_requirements.quantity + excluded.quantity;

-- name: ListLPStoreCorps :many
-- The page's store picker: stores that sell something.
SELECT corporation_id, name, offer_count FROM lp_store_corps
WHERE offer_count > 0
ORDER BY CASE WHEN name = '' THEN 1 ELSE 0 END, name, corporation_id;

-- name: GetLPStoreCorp :one
SELECT corporation_id, name, offer_count FROM lp_store_corps
WHERE corporation_id = $1;

-- name: ListLPStoreCorpsByIDs :many
SELECT corporation_id, name, offer_count FROM lp_store_corps
WHERE corporation_id = ANY(sqlc.arg(corporation_ids)::bigint[])
  AND offer_count > 0;

-- name: DeleteOrphanLPOfferValuesByRegion :exec
DELETE FROM lp_offer_values v
WHERE v.region_id = $1
  AND NOT EXISTS (
      SELECT 1 FROM lp_offers o
      WHERE o.corporation_id = v.corporation_id AND o.offer_id = v.offer_id
  );

-- name: RefreshLPOfferValues :execrows
-- Values every mirrored offer in one region from the stat pack's
-- stored rows, upserting only rows whose computed figures changed.
-- Prices are the engine's (market_item_prices): the product is listed
-- at the hub's best sell order (net of broker fee and sales tax via
-- sell_net_factor) or sold at once for its Bid (net of sales tax via
-- buy_net_factor); every required item is bought at its Ask, what a
-- typical order costs now. An item with no real market, or nothing on
-- sale, takes its estimated value (Mark); it has no instant sale. Unpriced when the product is a
-- blueprint copy (its original's market is not its price), when the
-- product has neither price, or when any required item has nothing on
-- sale.
INSERT INTO lp_offer_values (region_id, corporation_id, offer_id, type_id, quantity, lp_cost, isk_cost,
    required_cost, unit_sell, unit_buy, isk_per_lp_sell, isk_per_lp_buy, unpriced_reason,
    daily_volume, sell_chg_7d, volatility_30d, prices_at, updated_at)
SELECT sqlc.arg(region_id)::bigint, v.corporation_id, v.offer_id, v.type_id, v.quantity, v.lp_cost, v.isk_cost,
       v.required_cost, v.unit_sell, v.unit_buy,
       CASE WHEN v.reason = '' AND v.lp_cost > 0 AND v.unit_sell > 0
            THEN (v.quantity * v.unit_sell * sqlc.arg(sell_net_factor)::double precision - v.isk_cost - v.required_cost) / v.lp_cost END,
       CASE WHEN v.reason = '' AND v.lp_cost > 0 AND v.unit_buy > 0
            THEN (v.quantity * v.unit_buy * sqlc.arg(buy_net_factor)::double precision - v.isk_cost - v.required_cost) / v.lp_cost END,
       v.reason, v.daily_volume, v.sell_chg_7d, v.volatility_30d, v.prices_at, sqlc.arg(now)::timestamptz
FROM (
    SELECT o.corporation_id, o.offer_id, o.type_id, o.quantity, o.lp_cost, o.isk_cost,
           COALESCE(r.cost, 0) AS required_cost,
           (CASE WHEN COALESCE(p.no_market, false) OR COALESCE(p.ask_best, 0) <= 0 THEN COALESCE(p.mark, 0) ELSE p.ask_best END)::double precision AS unit_sell,
           (CASE WHEN COALESCE(p.no_market, false) THEN 0 ELSE COALESCE(p.bid, 0) END)::double precision AS unit_buy,
           CASE
               WHEN COALESCE(g.category_id, 0) = 9 THEN 'blueprint copy'
               WHEN (CASE WHEN COALESCE(p.no_market, false) OR COALESCE(p.ask_best, 0) <= 0 THEN COALESCE(p.mark, 0) ELSE p.ask_best END) <= 0 AND (CASE WHEN COALESCE(p.no_market, false) THEN 0 ELSE COALESCE(p.bid, 0) END) <= 0 THEN 'no market for the item'
               WHEN COALESCE(r.missing, 0) > 0 THEN 'a required item has no market'
               ELSE ''
           END AS reason,
           COALESCE(NULLIF(p.daily_volume_14d, 0), s.avg_daily_volume, 0)::double precision AS daily_volume,
           -- The value's 7-day change (market_value_moves); the stored
           -- column keeps its old name until the typical columns go.
           mv.chg_7d AS sell_chg_7d, mv.swing_30d AS volatility_30d, COALESCE(p.updated_at, s.updated_at) AS prices_at
    FROM lp_offers o
    LEFT JOIN market_item_prices p ON p.region_id = sqlc.arg(region_id)::bigint AND p.type_id = o.type_id
    LEFT JOIN market_region_stats s ON s.region_id = sqlc.arg(region_id)::bigint AND s.type_id = o.type_id
    LEFT JOIN market_value_moves mv ON mv.region_id = sqlc.arg(region_id)::bigint AND mv.type_id = o.type_id
    LEFT JOIN sde_types t ON t.type_id = o.type_id
    LEFT JOIN sde_groups g ON g.group_id = t.group_id
    LEFT JOIN (
        SELECT q.corporation_id, q.offer_id,
               SUM(q.quantity * (CASE WHEN COALESCE(rp.no_market, false) OR COALESCE(rp.ask, 0) <= 0 THEN COALESCE(rp.mark, 0) ELSE rp.ask END)) AS cost,
               COUNT(*) FILTER (WHERE (CASE WHEN COALESCE(rp.no_market, false) OR COALESCE(rp.ask, 0) <= 0 THEN COALESCE(rp.mark, 0) ELSE rp.ask END) <= 0) AS missing
        FROM lp_offer_requirements q
        LEFT JOIN market_item_prices rp ON rp.region_id = sqlc.arg(region_id)::bigint AND rp.type_id = q.type_id
        LEFT JOIN market_region_stats rs ON rs.region_id = sqlc.arg(region_id)::bigint AND rs.type_id = q.type_id
        GROUP BY q.corporation_id, q.offer_id
    ) r ON r.corporation_id = o.corporation_id AND r.offer_id = o.offer_id
) v
ON CONFLICT (region_id, corporation_id, offer_id) DO UPDATE SET
    type_id         = EXCLUDED.type_id,
    quantity        = EXCLUDED.quantity,
    lp_cost         = EXCLUDED.lp_cost,
    isk_cost        = EXCLUDED.isk_cost,
    required_cost   = EXCLUDED.required_cost,
    unit_sell       = EXCLUDED.unit_sell,
    unit_buy        = EXCLUDED.unit_buy,
    isk_per_lp_sell = EXCLUDED.isk_per_lp_sell,
    isk_per_lp_buy  = EXCLUDED.isk_per_lp_buy,
    unpriced_reason = EXCLUDED.unpriced_reason,
    daily_volume    = EXCLUDED.daily_volume,
    sell_chg_7d     = EXCLUDED.sell_chg_7d,
    volatility_30d  = EXCLUDED.volatility_30d,
    prices_at       = EXCLUDED.prices_at,
    updated_at      = EXCLUDED.updated_at
WHERE lp_offer_values.type_id         IS DISTINCT FROM EXCLUDED.type_id
   OR lp_offer_values.quantity        IS DISTINCT FROM EXCLUDED.quantity
   OR lp_offer_values.lp_cost         IS DISTINCT FROM EXCLUDED.lp_cost
   OR lp_offer_values.isk_cost        IS DISTINCT FROM EXCLUDED.isk_cost
   OR lp_offer_values.required_cost   IS DISTINCT FROM EXCLUDED.required_cost
   OR lp_offer_values.unit_sell       IS DISTINCT FROM EXCLUDED.unit_sell
   OR lp_offer_values.unit_buy        IS DISTINCT FROM EXCLUDED.unit_buy
   OR lp_offer_values.isk_per_lp_sell IS DISTINCT FROM EXCLUDED.isk_per_lp_sell
   OR lp_offer_values.isk_per_lp_buy  IS DISTINCT FROM EXCLUDED.isk_per_lp_buy
   OR lp_offer_values.unpriced_reason IS DISTINCT FROM EXCLUDED.unpriced_reason
   OR lp_offer_values.daily_volume    IS DISTINCT FROM EXCLUDED.daily_volume
   OR lp_offer_values.sell_chg_7d     IS DISTINCT FROM EXCLUDED.sell_chg_7d
   OR lp_offer_values.volatility_30d  IS DISTINCT FROM EXCLUDED.volatility_30d
   OR lp_offer_values.prices_at       IS DISTINCT FROM EXCLUDED.prices_at;

-- name: RefreshLPOfferValuesForTypes :execrows
-- Revalues only the offers whose product or a required item moved in
-- the sweep, skipping rows whose computed figures did not change.
WITH affected AS (
    SELECT o.corporation_id, o.offer_id
    FROM lp_offers o
    WHERE o.type_id = ANY(sqlc.arg(type_ids)::bigint[])
    UNION
    SELECT q.corporation_id, q.offer_id
    FROM lp_offer_requirements q
    WHERE q.type_id = ANY(sqlc.arg(type_ids)::bigint[])
)
INSERT INTO lp_offer_values (region_id, corporation_id, offer_id, type_id, quantity, lp_cost, isk_cost,
    required_cost, unit_sell, unit_buy, isk_per_lp_sell, isk_per_lp_buy, unpriced_reason,
    daily_volume, sell_chg_7d, volatility_30d, prices_at, updated_at)
SELECT sqlc.arg(region_id)::bigint, v.corporation_id, v.offer_id, v.type_id, v.quantity, v.lp_cost, v.isk_cost,
       v.required_cost, v.unit_sell, v.unit_buy,
       CASE WHEN v.reason = '' AND v.lp_cost > 0 AND v.unit_sell > 0
            THEN (v.quantity * v.unit_sell * sqlc.arg(sell_net_factor)::double precision - v.isk_cost - v.required_cost) / v.lp_cost END,
       CASE WHEN v.reason = '' AND v.lp_cost > 0 AND v.unit_buy > 0
            THEN (v.quantity * v.unit_buy * sqlc.arg(buy_net_factor)::double precision - v.isk_cost - v.required_cost) / v.lp_cost END,
       v.reason, v.daily_volume, v.sell_chg_7d, v.volatility_30d, v.prices_at, sqlc.arg(now)::timestamptz
FROM (
    SELECT o.corporation_id, o.offer_id, o.type_id, o.quantity, o.lp_cost, o.isk_cost,
           COALESCE(r.cost, 0) AS required_cost,
           (CASE WHEN COALESCE(p.no_market, false) OR COALESCE(p.ask_best, 0) <= 0 THEN COALESCE(p.mark, 0) ELSE p.ask_best END)::double precision AS unit_sell,
           (CASE WHEN COALESCE(p.no_market, false) THEN 0 ELSE COALESCE(p.bid, 0) END)::double precision AS unit_buy,
           CASE
               WHEN COALESCE(g.category_id, 0) = 9 THEN 'blueprint copy'
               WHEN (CASE WHEN COALESCE(p.no_market, false) OR COALESCE(p.ask_best, 0) <= 0 THEN COALESCE(p.mark, 0) ELSE p.ask_best END) <= 0 AND (CASE WHEN COALESCE(p.no_market, false) THEN 0 ELSE COALESCE(p.bid, 0) END) <= 0 THEN 'no market for the item'
               WHEN COALESCE(r.missing, 0) > 0 THEN 'a required item has no market'
               ELSE ''
           END AS reason,
           COALESCE(NULLIF(p.daily_volume_14d, 0), s.avg_daily_volume, 0)::double precision AS daily_volume,
           -- The value's 7-day change (market_value_moves); the stored
           -- column keeps its old name until the typical columns go.
           mv.chg_7d AS sell_chg_7d, mv.swing_30d AS volatility_30d, COALESCE(p.updated_at, s.updated_at) AS prices_at
    FROM affected af
    JOIN lp_offers o ON o.corporation_id = af.corporation_id AND o.offer_id = af.offer_id
    LEFT JOIN market_item_prices p ON p.region_id = sqlc.arg(region_id)::bigint AND p.type_id = o.type_id
    LEFT JOIN market_region_stats s ON s.region_id = sqlc.arg(region_id)::bigint AND s.type_id = o.type_id
    LEFT JOIN market_value_moves mv ON mv.region_id = sqlc.arg(region_id)::bigint AND mv.type_id = o.type_id
    LEFT JOIN sde_types t ON t.type_id = o.type_id
    LEFT JOIN sde_groups g ON g.group_id = t.group_id
    LEFT JOIN (
        SELECT q.corporation_id, q.offer_id,
               SUM(q.quantity * (CASE WHEN COALESCE(rp.no_market, false) OR COALESCE(rp.ask, 0) <= 0 THEN COALESCE(rp.mark, 0) ELSE rp.ask END)) AS cost,
               COUNT(*) FILTER (WHERE (CASE WHEN COALESCE(rp.no_market, false) OR COALESCE(rp.ask, 0) <= 0 THEN COALESCE(rp.mark, 0) ELSE rp.ask END) <= 0) AS missing
        FROM affected af2
        JOIN lp_offer_requirements q ON q.corporation_id = af2.corporation_id AND q.offer_id = af2.offer_id
        LEFT JOIN market_item_prices rp ON rp.region_id = sqlc.arg(region_id)::bigint AND rp.type_id = q.type_id
        LEFT JOIN market_region_stats rs ON rs.region_id = sqlc.arg(region_id)::bigint AND rs.type_id = q.type_id
        GROUP BY q.corporation_id, q.offer_id
    ) r ON r.corporation_id = o.corporation_id AND r.offer_id = o.offer_id
) v
ON CONFLICT (region_id, corporation_id, offer_id) DO UPDATE SET
    type_id         = EXCLUDED.type_id,
    quantity        = EXCLUDED.quantity,
    lp_cost         = EXCLUDED.lp_cost,
    isk_cost        = EXCLUDED.isk_cost,
    required_cost   = EXCLUDED.required_cost,
    unit_sell       = EXCLUDED.unit_sell,
    unit_buy        = EXCLUDED.unit_buy,
    isk_per_lp_sell = EXCLUDED.isk_per_lp_sell,
    isk_per_lp_buy  = EXCLUDED.isk_per_lp_buy,
    unpriced_reason = EXCLUDED.unpriced_reason,
    daily_volume    = EXCLUDED.daily_volume,
    sell_chg_7d     = EXCLUDED.sell_chg_7d,
    volatility_30d  = EXCLUDED.volatility_30d,
    prices_at       = EXCLUDED.prices_at,
    updated_at      = EXCLUDED.updated_at
WHERE lp_offer_values.type_id         IS DISTINCT FROM EXCLUDED.type_id
   OR lp_offer_values.quantity        IS DISTINCT FROM EXCLUDED.quantity
   OR lp_offer_values.lp_cost         IS DISTINCT FROM EXCLUDED.lp_cost
   OR lp_offer_values.isk_cost        IS DISTINCT FROM EXCLUDED.isk_cost
   OR lp_offer_values.required_cost   IS DISTINCT FROM EXCLUDED.required_cost
   OR lp_offer_values.unit_sell       IS DISTINCT FROM EXCLUDED.unit_sell
   OR lp_offer_values.unit_buy        IS DISTINCT FROM EXCLUDED.unit_buy
   OR lp_offer_values.isk_per_lp_sell IS DISTINCT FROM EXCLUDED.isk_per_lp_sell
   OR lp_offer_values.isk_per_lp_buy  IS DISTINCT FROM EXCLUDED.isk_per_lp_buy
   OR lp_offer_values.unpriced_reason IS DISTINCT FROM EXCLUDED.unpriced_reason
   OR lp_offer_values.daily_volume    IS DISTINCT FROM EXCLUDED.daily_volume
   OR lp_offer_values.sell_chg_7d     IS DISTINCT FROM EXCLUDED.sell_chg_7d
   OR lp_offer_values.volatility_30d  IS DISTINCT FROM EXCLUDED.volatility_30d
   OR lp_offer_values.prices_at       IS DISTINCT FROM EXCLUDED.prices_at;

-- name: ListLPOfferValues :many
-- The browser's rows: one region, optionally one store, priced
-- offers over the daily-volume floor, best ISK per LP first.
-- Ranked on the sell side or the instant-sale side.
SELECT v.corporation_id, c.name AS corporation_name, v.offer_id, v.type_id, v.quantity, v.lp_cost, v.isk_cost,
       v.required_cost, v.unit_sell, v.unit_buy, v.isk_per_lp_sell, v.isk_per_lp_buy,
       v.daily_volume, v.sell_chg_7d, v.volatility_30d, v.prices_at
FROM lp_offer_values v
JOIN lp_store_corps c ON c.corporation_id = v.corporation_id
WHERE v.region_id = sqlc.arg(region_id)
  AND (sqlc.arg(corporation_id)::bigint = 0 OR v.corporation_id = sqlc.arg(corporation_id)::bigint)
  AND v.unpriced_reason = ''
  AND v.daily_volume >= sqlc.arg(min_volume)::double precision
  AND (CASE WHEN sqlc.arg(instant)::bool THEN v.isk_per_lp_buy ELSE v.isk_per_lp_sell END) IS NOT NULL
  AND (sqlc.narg(min_isk_lp)::double precision IS NULL OR (CASE WHEN sqlc.arg(instant)::bool THEN v.isk_per_lp_buy ELSE v.isk_per_lp_sell END) >= sqlc.narg(min_isk_lp)::double precision)
  AND (sqlc.narg(max_isk_lp)::double precision IS NULL OR (CASE WHEN sqlc.arg(instant)::bool THEN v.isk_per_lp_buy ELSE v.isk_per_lp_sell END) <= sqlc.narg(max_isk_lp)::double precision)
  AND (sqlc.narg(min_lp)::bigint IS NULL OR v.lp_cost >= sqlc.narg(min_lp)::bigint)
  AND (sqlc.narg(max_lp)::bigint IS NULL OR v.lp_cost <= sqlc.narg(max_lp)::bigint)
  AND (sqlc.arg(type_ids)::bigint[] IS NULL OR cardinality(sqlc.arg(type_ids)::bigint[]) = 0 OR v.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
ORDER BY (CASE WHEN sqlc.arg(instant)::bool THEN v.isk_per_lp_buy ELSE v.isk_per_lp_sell END) DESC, v.type_id, v.corporation_id
LIMIT sqlc.arg(row_cap)::bigint;

-- name: CountLPOfferValuesUnpriced :one
-- How many of the region's offers (in the chosen store) stand
-- unpriced, for the page's honest-gap line.
SELECT COUNT(*) FROM lp_offer_values
WHERE region_id = sqlc.arg(region_id)
  AND (sqlc.arg(corporation_id)::bigint = 0 OR corporation_id = sqlc.arg(corporation_id)::bigint)
  AND unpriced_reason <> '';

-- name: ListLPOfferRequirementsFor :many
SELECT corporation_id, offer_id, type_id, quantity FROM lp_offer_requirements
WHERE corporation_id = ANY(sqlc.arg(corporation_ids)::bigint[])
  AND offer_id = ANY(sqlc.arg(offer_ids)::bigint[])
ORDER BY corporation_id, offer_id, type_id;

-- name: ListLPRequirementPrices :many
-- The engine's buy price (Ask, else the estimated value) and instant
-- sale (Bid) for LP requirement tooltips in one bounded read.
SELECT s.type_id,
       (CASE WHEN COALESCE(p.no_market, false) OR COALESCE(p.ask, 0) <= 0 THEN COALESCE(p.mark, 0) ELSE p.ask END)::double precision AS best_sell,
       (CASE WHEN COALESCE(p.no_market, false) THEN 0 ELSE COALESCE(p.bid, 0) END)::double precision AS best_buy
FROM market_region_stats s
LEFT JOIN market_item_prices p ON p.region_id = s.region_id AND p.type_id = s.type_id
WHERE s.region_id = $1 AND s.type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: ListLPOffersForType :many
-- NPC loyalty store offers for one item type, joined with stored
-- per-region valuation when available. Uses lp_offers_type_idx.
SELECT o.corporation_id,
       COALESCE(c.name, '')::text AS corporation_name,
       o.offer_id, o.quantity, o.lp_cost, o.isk_cost, o.ak_cost,
       COALESCE(v.required_cost, 0)::double precision AS required_cost,
       v.isk_per_lp_sell, v.isk_per_lp_buy,
       COALESCE(v.unpriced_reason, '')::text AS unpriced_reason
FROM lp_offers o
JOIN lp_store_corps c ON c.corporation_id = o.corporation_id
LEFT JOIN lp_offer_values v
  ON v.region_id = sqlc.arg(region_id)::bigint
 AND v.corporation_id = o.corporation_id
 AND v.offer_id = o.offer_id
WHERE o.type_id = sqlc.arg(type_id)::bigint
ORDER BY o.lp_cost ASC, o.isk_cost ASC, c.name ASC, o.corporation_id ASC, o.offer_id ASC
LIMIT sqlc.arg(row_limit)::bigint OFFSET sqlc.arg(row_offset)::bigint;

-- name: CountLPOffersForType :one
SELECT COUNT(*) FROM lp_offers WHERE type_id = $1;
