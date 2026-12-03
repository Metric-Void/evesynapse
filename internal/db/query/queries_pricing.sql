-- ---------------------------------------------------------------------
-- Unified 3-layer microstructure pricing queries (schema 205).
--
-- Layer 2: market_history_anchors (recomputed incrementally on due
-- history upserts).
-- Layer 3: market_item_prices (live-clamped prices updated on 5-min
-- sweeps plus materialized fallback rows).
-- Daily:   market_item_price_daily (immutable daily snapshots for
-- Killmails, Market Trends, and Market Baskets).
-- ---------------------------------------------------------------------

-- name: UpsertMarketHistoryAnchors :exec
INSERT INTO market_history_anchors (
    region_id, type_id, h_sell, h_buy, h_mid,
    mad_log_sell, mad_log_buy, daily_volume_14d, flow_alpha,
    recent_high_2d, recent_low_2d, last_history_date, updated_at, trade_pos
)
SELECT
    sqlc.arg(region_id)::bigint,
    unnest(sqlc.arg(type_ids)::bigint[]),
    unnest(sqlc.arg(h_sells)::float8[]),
    unnest(sqlc.arg(h_buys)::float8[]),
    unnest(sqlc.arg(h_mids)::float8[]),
    unnest(sqlc.arg(mad_log_sells)::float8[]),
    unnest(sqlc.arg(mad_log_buys)::float8[]),
    unnest(sqlc.arg(daily_volumes)::float8[]),
    unnest(sqlc.arg(flow_alphas)::float8[]),
    unnest(sqlc.arg(recent_highs)::float8[]),
    unnest(sqlc.arg(recent_lows)::float8[]),
    unnest(sqlc.arg(last_dates)::date[]),
    sqlc.arg(updated_at)::timestamptz,
    unnest(sqlc.arg(trade_poses)::float8[])
ON CONFLICT (region_id, type_id) DO UPDATE SET
    h_sell            = excluded.h_sell,
    h_buy             = excluded.h_buy,
    h_mid             = excluded.h_mid,
    mad_log_sell      = excluded.mad_log_sell,
    mad_log_buy       = excluded.mad_log_buy,
    daily_volume_14d  = excluded.daily_volume_14d,
    flow_alpha        = excluded.flow_alpha,
    recent_high_2d    = excluded.recent_high_2d,
    recent_low_2d     = excluded.recent_low_2d,
    last_history_date = excluded.last_history_date,
    updated_at        = excluded.updated_at,
    trade_pos         = excluded.trade_pos;

-- name: GetMarketHistoryAnchor :one
SELECT region_id, type_id, h_sell, h_buy, h_mid,
    mad_log_sell, mad_log_buy, daily_volume_14d, flow_alpha,
    recent_high_2d, recent_low_2d, last_history_date, updated_at, trade_pos
FROM market_history_anchors
WHERE region_id = $1 AND type_id = $2;

-- name: ListMarketHistoryAnchorsByRegion :many
SELECT region_id, type_id, h_sell, h_buy, h_mid,
    mad_log_sell, mad_log_buy, daily_volume_14d, flow_alpha,
    recent_high_2d, recent_low_2d, last_history_date, updated_at, trade_pos
FROM market_history_anchors
WHERE region_id = $1;

-- name: ListMarketHistoryAnchorsForRegions :many
SELECT region_id, type_id, h_sell, h_buy, h_mid,
    mad_log_sell, mad_log_buy, daily_volume_14d, flow_alpha,
    recent_high_2d, recent_low_2d, last_history_date, updated_at, trade_pos
FROM market_history_anchors
WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[]);

-- name: ListMarketHistoryAnchorsForTypes :many
SELECT region_id, type_id, h_sell, h_buy, h_mid,
    mad_log_sell, mad_log_buy, daily_volume_14d, flow_alpha,
    recent_high_2d, recent_low_2d, last_history_date, updated_at, trade_pos
FROM market_history_anchors
WHERE region_id = sqlc.arg(region_id)::bigint
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: ListRecentMarketHistoryPair :many
-- Last 14 active trading days for one (region_id, type_id), newest first.
SELECT region_id, type_id, date, average, highest, lowest, volume, order_count
FROM market_history
WHERE region_id = $1 AND type_id = $2 AND volume > 0 AND highest > 0 AND lowest > 0
ORDER BY date DESC
LIMIT 14;

-- name: UpsertMarketItemPrices :exec
INSERT INTO market_item_prices (
    region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
    h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
    sell_near_orders, buy_near_orders, daily_volume_14d,
    confidence, source, updated_at,
    ask_best, bid_best, ask, bid, ask_near_vol, bid_near_vol,
    ask_near_orders, bid_near_orders
)
SELECT
    sqlc.arg(region_id)::bigint,
    unnest(sqlc.arg(type_ids)::bigint[]),
    unnest(sqlc.arg(buys)::float8[]),
    unnest(sqlc.arg(sells)::float8[]),
    unnest(sqlc.arg(marks)::float8[]),
    unnest(sqlc.arg(raw_best_buys)::float8[]),
    unnest(sqlc.arg(raw_best_sells)::float8[]),
    unnest(sqlc.arg(h_sells)::float8[]),
    unnest(sqlc.arg(h_buys)::float8[]),
    unnest(sqlc.arg(h_mids)::float8[]),
    unnest(sqlc.arg(flow_alphas)::float8[]),
    unnest(sqlc.arg(sell_trusts)::float8[]),
    unnest(sqlc.arg(buy_trusts)::float8[]),
    unnest(sqlc.arg(sell_near_orders)::integer[]),
    unnest(sqlc.arg(buy_near_orders)::integer[]),
    unnest(sqlc.arg(daily_volumes)::float8[]),
    unnest(sqlc.arg(confidences)::text[]),
    unnest(sqlc.arg(sources)::text[]),
    sqlc.arg(updated_at)::timestamptz,
    unnest(sqlc.arg(ask_bests)::float8[]),
    unnest(sqlc.arg(bid_bests)::float8[]),
    unnest(sqlc.arg(asks)::float8[]),
    unnest(sqlc.arg(bids)::float8[]),
    unnest(sqlc.arg(ask_near_vols)::bigint[]),
    unnest(sqlc.arg(bid_near_vols)::bigint[]),
    unnest(sqlc.arg(ask_near_orders)::integer[]),
    unnest(sqlc.arg(bid_near_orders)::integer[])
ON CONFLICT (region_id, type_id) DO UPDATE SET
    buy              = CASE WHEN market_item_prices.source = 'contract_history'
                             AND (excluded.sell <= 0 OR (excluded.daily_volume_14d <= 0 AND excluded.sell_near_orders < 2))
                             AND market_item_prices.sell > 0 AND excluded.buy > market_item_prices.sell
                            THEN CASE WHEN excluded.raw_best_buy > 0 AND excluded.raw_best_buy <= market_item_prices.sell
                                      THEN excluded.raw_best_buy ELSE market_item_prices.sell END
                            ELSE excluded.buy END,
    sell             = CASE WHEN market_item_prices.source = 'contract_history'
                             AND (excluded.sell <= 0 OR (excluded.daily_volume_14d <= 0 AND excluded.sell_near_orders < 2))
                            THEN market_item_prices.sell ELSE excluded.sell END,
    mark             = CASE WHEN market_item_prices.source = 'contract_history'
                             AND (excluded.sell <= 0 OR (excluded.daily_volume_14d <= 0 AND excluded.sell_near_orders < 2))
                            -- The kept contract Mark is held inside the new hub
                            -- spread, as ClampMarkToBook does in Go.
                            THEN CASE WHEN market_item_prices.mark <= 0
                                       OR (excluded.bid_best > 0 AND excluded.ask_best > 0 AND excluded.bid_best >= excluded.ask_best)
                                      THEN market_item_prices.mark
                                      ELSE GREATEST(LEAST(market_item_prices.mark,
                                                          CASE WHEN excluded.ask_best > 0 THEN excluded.ask_best ELSE market_item_prices.mark END),
                                                    CASE WHEN excluded.bid_best > 0 THEN excluded.bid_best ELSE 0 END)
                                 END
                            ELSE excluded.mark END,
    raw_best_buy     = excluded.raw_best_buy,
    raw_best_sell    = excluded.raw_best_sell,
    ask_best         = excluded.ask_best,
    bid_best         = excluded.bid_best,
    ask              = excluded.ask,
    bid              = excluded.bid,
    ask_near_vol     = excluded.ask_near_vol,
    bid_near_vol     = excluded.bid_near_vol,
    ask_near_orders  = excluded.ask_near_orders,
    bid_near_orders  = excluded.bid_near_orders,
    h_sell           = excluded.h_sell,
    h_buy            = excluded.h_buy,
    h_mid            = excluded.h_mid,
    flow_alpha       = excluded.flow_alpha,
    sell_trust       = excluded.sell_trust,
    buy_trust        = excluded.buy_trust,
    sell_near_orders = excluded.sell_near_orders,
    buy_near_orders  = excluded.buy_near_orders,
    daily_volume_14d = excluded.daily_volume_14d,
    confidence       = CASE WHEN market_item_prices.source = 'contract_history'
                             AND (excluded.sell <= 0 OR (excluded.daily_volume_14d <= 0 AND excluded.sell_near_orders < 2))
                            THEN market_item_prices.confidence ELSE excluded.confidence END,
    source           = CASE WHEN market_item_prices.source = 'contract_history'
                             AND (excluded.sell <= 0 OR (excluded.daily_volume_14d <= 0 AND excluded.sell_near_orders < 2))
                            THEN market_item_prices.source ELSE excluded.source END,
    updated_at       = CASE WHEN market_item_prices.source = 'contract_history'
                             AND (excluded.sell <= 0 OR (excluded.daily_volume_14d <= 0 AND excluded.sell_near_orders < 2))
                            THEN market_item_prices.updated_at ELSE excluded.updated_at END;

-- name: UpsertMarketItemPricesFallback :exec
-- Materializes fallback rows (contract_history, outside_fallback,
-- build_cost) without clobbering liquid own region_microstructure or
-- hub_microstructure rows. Contract history upgrades thin or buy-only
-- regional books (e.g. Titans, Supercarriers, AT ships) while keeping
-- live buy-side telemetry (capped at contract sell to prevent inverted
-- buy > sell spreads from stale history).
INSERT INTO market_item_prices (
    region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
    h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
    sell_near_orders, buy_near_orders, daily_volume_14d,
    confidence, source, updated_at
)
SELECT
    sqlc.arg(region_id)::bigint,
    unnest(sqlc.arg(type_ids)::bigint[]),
    unnest(sqlc.arg(buys)::float8[]),
    unnest(sqlc.arg(sells)::float8[]),
    unnest(sqlc.arg(marks)::float8[]),
    0::float8, 0::float8, 0::float8, 0::float8, 0::float8,
    0.5::float8, 0::float8, 0::float8, 0::integer, 0::integer, 0::float8,
    unnest(sqlc.arg(confidences)::text[]),
    unnest(sqlc.arg(sources)::text[]),
    unnest(sqlc.arg(updated_ats)::timestamptz[])
ON CONFLICT (region_id, type_id) DO UPDATE SET
    buy              = CASE
                           WHEN excluded.buy > 0 THEN excluded.buy
                           WHEN excluded.source = 'contract_history' AND excluded.sell > 0 AND market_item_prices.buy > excluded.sell
                               THEN CASE WHEN market_item_prices.raw_best_buy > 0 AND market_item_prices.raw_best_buy <= excluded.sell
                                         THEN market_item_prices.raw_best_buy ELSE excluded.sell END
                           ELSE market_item_prices.buy
                       END,
    sell             = excluded.sell,
    -- A contract Mark is held inside the stored hub spread (book fields
    -- stay from the last sweep), as ClampMarkToBook does in Go.
    mark             = CASE WHEN excluded.source <> 'contract_history' OR excluded.mark <= 0
                             OR (market_item_prices.bid_best > 0 AND market_item_prices.ask_best > 0
                                 AND market_item_prices.bid_best >= market_item_prices.ask_best)
                            THEN excluded.mark
                            ELSE GREATEST(LEAST(excluded.mark,
                                                CASE WHEN market_item_prices.ask_best > 0 THEN market_item_prices.ask_best ELSE excluded.mark END),
                                          CASE WHEN market_item_prices.bid_best > 0 THEN market_item_prices.bid_best ELSE 0 END)
                       END,
    confidence       = excluded.confidence,
    source           = excluded.source,
    updated_at       = excluded.updated_at
WHERE (
    excluded.source = 'contract_history'
    AND (
        market_item_prices.source NOT IN ('region_microstructure', 'hub_microstructure')
        OR market_item_prices.sell <= 0
        OR (market_item_prices.daily_volume_14d <= 0 AND market_item_prices.sell_near_orders < 2)
    )
) OR (
    excluded.source = 'outside_fallback'
    AND (
        market_item_prices.source NOT IN ('region_microstructure', 'hub_microstructure', 'contract_history')
        OR (market_item_prices.source IN ('region_microstructure', 'hub_microstructure')
            AND market_item_prices.updated_at < sqlc.arg(own_stale_cutoff)::timestamptz)
    )
) OR (
    excluded.source = 'build_cost'
    AND market_item_prices.source = 'build_cost'
);

-- name: ClearBuyOnlyUnbackedMarks :exec
-- Clears fake Mark values on buy-only microstructure rows that have no
-- sell orders and no traded history.
UPDATE market_item_prices
SET mark = 0
WHERE region_id = sqlc.arg(region_id)::bigint
  AND source IN ('region_microstructure', 'hub_microstructure')
  AND sell <= 0
  AND h_mid <= 0
  AND mark > 0;

-- name: ClearExpiredHistoryOnlyPrices :exec
-- Clears stale history-only carry-forward values on rows with no live sell
-- orders whose last market history trade is older than cutoff_date (90d),
-- restoring live raw_best_buy when present.
UPDATE market_item_prices p
SET sell   = 0,
    mark   = 0,
    buy    = CASE WHEN p.raw_best_buy > 0 THEN p.raw_best_buy ELSE 0 END,
    h_sell = 0,
    h_buy  = 0,
    h_mid  = 0
FROM market_history_anchors a
WHERE p.region_id = sqlc.arg(region_id)::bigint
  AND p.region_id = a.region_id
  AND p.type_id = a.type_id
  AND p.source IN ('region_microstructure', 'hub_microstructure')
  AND p.raw_best_sell <= 0
  AND a.last_history_date < sqlc.arg(cutoff_date)::date
  AND (p.sell > 0 OR p.mark > 0 OR p.h_mid > 0);

-- name: DeleteEmptyStaleContractHistoryPrices :exec
-- Removes contract_history rows that have no live orders and whose
-- true_values contract estimate was withdrawn or invalidated.
DELETE FROM market_item_prices p
WHERE p.region_id = sqlc.arg(region_id)::bigint
  AND p.source = 'contract_history'
  AND p.raw_best_sell <= 0
  AND p.raw_best_buy <= 0
  AND NOT EXISTS (
      SELECT 1 FROM true_values tv
      WHERE tv.type_id = p.type_id
        AND tv.est_sell IS NOT NULL
        AND tv.est_sell > 0
        AND tv.sell_source <> ''
  );

-- name: ClearStaleContractHistoryPrices :exec
-- Demotes contract_history rows that still have live orders when their
-- true_values contract estimate was withdrawn or invalidated.
UPDATE market_item_prices p
SET sell       = CASE WHEN p.raw_best_sell > 0 THEN p.raw_best_sell ELSE 0 END,
    mark       = CASE WHEN p.raw_best_sell > 0 THEN p.raw_best_sell ELSE 0 END,
    buy        = CASE WHEN p.raw_best_buy > 0 THEN p.raw_best_buy ELSE 0 END,
    source     = 'region_microstructure',
    confidence = 'low'
WHERE p.region_id = sqlc.arg(region_id)::bigint
  AND p.source = 'contract_history'
  AND NOT EXISTS (
      SELECT 1 FROM true_values tv
      WHERE tv.type_id = p.type_id
        AND tv.est_sell IS NOT NULL
        AND tv.est_sell > 0
        AND tv.sell_source <> ''
  );

-- name: DeleteBuildCostItemPricesForTypes :exec
-- Removes materialized build_cost rows for ship classes whose SDE recipes
-- do not represent real market value (Special Edition, Unmarketable, and
-- non-Navy Faction Capitals).
DELETE FROM market_item_prices
WHERE region_id = sqlc.arg(region_id)::bigint
  AND source = 'build_cost'
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: GetMarketItemPrice :one
SELECT region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
    h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
    sell_near_orders, buy_near_orders, daily_volume_14d,
    confidence, source, updated_at,
    ask_best, bid_best, ask, bid, ask_near_vol, bid_near_vol, ask_near_orders, bid_near_orders
FROM market_item_prices
WHERE region_id = $1 AND type_id = $2;

-- name: ListMarketItemPricesForTypes :many
SELECT region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
    h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
    sell_near_orders, buy_near_orders, daily_volume_14d,
    confidence, source, updated_at,
    ask_best, bid_best, ask, bid, ask_near_vol, bid_near_vol, ask_near_orders, bid_near_orders
FROM market_item_prices
WHERE region_id = sqlc.arg(region_id)::bigint
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: ListMarketItemPricesByRegion :many
SELECT region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
    h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
    sell_near_orders, buy_near_orders, daily_volume_14d,
    confidence, source, updated_at,
    ask_best, bid_best, ask, bid, ask_near_vol, bid_near_vol, ask_near_orders, bid_near_orders
FROM market_item_prices
WHERE region_id = $1;

-- name: ListMarketItemPricesForRegions :many
SELECT region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
    h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
    sell_near_orders, buy_near_orders, daily_volume_14d,
    confidence, source, updated_at,
    ask_best, bid_best, ask, bid, ask_near_vol, bid_near_vol, ask_near_orders, bid_near_orders
FROM market_item_prices
WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[]);

-- name: ListMarketItemPricesByType :many
SELECT region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
    h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust,
    sell_near_orders, buy_near_orders, daily_volume_14d,
    confidence, source, updated_at,
    ask_best, bid_best, ask, bid, ask_near_vol, bid_near_vol, ask_near_orders, bid_near_orders
FROM market_item_prices
WHERE type_id = $1
ORDER BY region_id;

-- name: SnapshotMarketItemPricesDaily :execrows
-- Immutable daily rollup: ON CONFLICT DO NOTHING guarantees historical
-- Killmail valuations are never overwritten once written.
INSERT INTO market_item_price_daily (
    price_date, region_id, type_id, buy, sell, mark, h_mid,
    flow_alpha, daily_volume, confidence, source
)
SELECT
    sqlc.arg(price_date)::date,
    region_id, type_id, buy, sell, mark, h_mid,
    flow_alpha, daily_volume_14d, confidence, source
FROM market_item_prices
WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[])
  AND (mark > 0 OR sell > 0 OR buy > 0)
ON CONFLICT (region_id, type_id, price_date) DO NOTHING;

-- name: InsertMarketItemPriceDailyBatch :exec
INSERT INTO market_item_price_daily (
    price_date, region_id, type_id, buy, sell, mark, h_mid,
    flow_alpha, daily_volume, confidence, source
)
SELECT
    unnest(sqlc.arg(price_dates)::date[]),
    sqlc.arg(region_id)::bigint,
    unnest(sqlc.arg(type_ids)::bigint[]),
    unnest(sqlc.arg(buys)::float8[]),
    unnest(sqlc.arg(sells)::float8[]),
    unnest(sqlc.arg(marks)::float8[]),
    unnest(sqlc.arg(h_mids)::float8[]),
    unnest(sqlc.arg(flow_alphas)::float8[]),
    unnest(sqlc.arg(daily_volumes)::float8[]),
    unnest(sqlc.arg(confidences)::text[]),
    unnest(sqlc.arg(sources)::text[])
ON CONFLICT (region_id, type_id, price_date) DO NOTHING;

-- name: ListMarketItemPriceDailyAtDate :many
-- Immutable kill-date price lookup: latest snapshot on or before
-- price_date within the lookback window (14 days) for each type.
SELECT DISTINCT ON (type_id)
    price_date, region_id, type_id, buy, sell, mark, h_mid,
    flow_alpha, daily_volume, confidence, source
FROM market_item_price_daily
WHERE region_id = sqlc.arg(region_id)::bigint
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND price_date <= sqlc.arg(price_date)::date
  AND price_date >= sqlc.arg(min_date)::date
ORDER BY type_id, price_date DESC;

-- name: ListMarketItemPriceDailySeries :many
SELECT price_date, region_id, type_id, buy, sell, mark, h_mid,
    flow_alpha, daily_volume, confidence, source
FROM market_item_price_daily
WHERE region_id = sqlc.arg(region_id)::bigint
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND price_date >= sqlc.arg(since_date)::date
ORDER BY type_id, price_date ASC;

-- name: ListMarketItemPriceDailyFirstSince :many
-- Earliest daily Mark on or after since_date per type (for Profit
-- Tracking period valuation comparisons).
SELECT DISTINCT ON (type_id)
    type_id, price_date, mark, sell, buy
FROM market_item_price_daily
WHERE region_id = sqlc.arg(region_id)::bigint
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND price_date >= sqlc.arg(since_date)::date
  AND mark > 0
ORDER BY type_id, price_date ASC;

-- name: ListMarketHistoryTypeChunk :many
-- Streams market_history for a bounded batch of types in one region
-- (used by LOW_RAM_MODE=1 cold-start backfill of market_item_price_daily).
SELECT region_id, type_id, date, average, highest, lowest, volume, order_count
FROM market_history
WHERE region_id = sqlc.arg(region_id)::bigint
  AND type_id > sqlc.arg(after_type_id)::bigint
  AND type_id <= sqlc.arg(max_type_id)::bigint
  AND date >= sqlc.arg(since_date)::text
ORDER BY type_id, date ASC;

-- name: ListMarketHistoryTypeIDsAfter :many
SELECT DISTINCT type_id
FROM market_history
WHERE region_id = sqlc.arg(region_id)::bigint
  AND type_id > sqlc.arg(after_type_id)::bigint
ORDER BY type_id ASC
LIMIT sqlc.arg(batch_limit)::bigint;

-- name: ListMarketItemPriceMarksAt :many
-- One type's stored daily Mark close in each of a few regions on one
-- day: the item page's regions table compares today's value against
-- it (Value, 7d). Primary-key lookups, one per region.
SELECT region_id, mark
FROM market_item_price_daily
WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[])
  AND type_id = sqlc.arg(type_id)::bigint
  AND price_date = sqlc.arg(price_date)::date
  AND mark > 0;

-- name: ListMarketItemPriceRegions :many
-- The regions market_item_prices holds rows for: the maintenance
-- passes walk them one at a time under each region's sweep lock.
SELECT DISTINCT region_id FROM market_item_prices ORDER BY region_id;
