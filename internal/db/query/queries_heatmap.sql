-- name: RefreshMarketSectorHeat :exec
-- The Sector HMAP's tiles for one hub region (schema 225), rewritten
-- in the sweep's transaction after the change feed. Each item with an
-- estimated value and ISK traded in the last 7 days falls in at most
-- one sector by its SDE group or category; the top 30 of each sector by
-- 7-day ISK traded are kept. Unchanged rows are skipped and items that
-- left the top are deleted, so a pass writes only what moved. An item
-- the region has no price for but the Global PLEX market does (PLEX
-- trades there and nowhere else) takes that market's figures, so PLEX
-- shows on every hub's map.
WITH src AS (
    SELECT x.type_id, x.sector,
           row_number() OVER (PARTITION BY x.sector ORDER BY x.isk_traded_7d DESC, x.type_id)::integer AS rank,
           x.mark, x.best_sell, x.best_buy, x.chg_1d, x.chg_7d, x.chg_30d, x.vwap_30d, x.volatility_30d,
           x.sigma_1d, x.isk_traded_7d, x.depth_isk, x.supply_down
    FROM (
        SELECT p.type_id,
               CASE
                   WHEN t.type_id = 40519 OR g.group_id IN (1739, 1875) THEN 'plex'
                   WHEN g.group_id = 18 THEN 'minerals'
                   WHEN g.category_id = 6 THEN 'ships'
                   WHEN g.category_id = 43 OR g.group_id IN (423, 1136) THEN 'pi_fuel'
                   WHEN g.group_id IN (427, 428, 429, 974) THEN 'moon'
                   WHEN g.category_id IN (7, 20, 32) THEN 'modules'
               END AS sector,
               p.mark,
               COALESCE(p.ask_best, 0)::double precision AS best_sell,
               COALESCE(p.bid_best, 0)::double precision AS best_buy,
               v.chg_1d, v.chg_7d, v.chg_30d,
               COALESCE(rs.traded_avg_30d, 0)::double precision AS vwap_30d,
               v.swing_30d AS volatility_30d,
               CASE WHEN v.swing_30d > 0 AND v.chg_1d > -100
                    THEN LN(1.0 + v.chg_1d / 100.0) * 100.0 / v.swing_30d END AS sigma_1d,
               rs.isk_traded_7d,
               (COALESCE(p.ask_best * p.ask_near_vol, 0) + COALESCE(p.bid_best * p.bid_near_vol, 0))::double precision AS depth_isk,
               EXISTS (SELECT 1 FROM market_changes c
                       WHERE c.region_id = p.region_id AND c.type_id = p.type_id AND c.kind = 'supply_down'
                         AND c.detected_at >= sqlc.arg(now)::timestamptz - interval '48 hours') AS supply_down
        FROM market_item_prices p
        JOIN market_region_stats rs ON rs.region_id = p.region_id AND rs.type_id = p.type_id
        JOIN sde_types t ON t.type_id = p.type_id
        JOIN sde_groups g ON g.group_id = t.group_id
        LEFT JOIN market_value_moves v ON v.region_id = p.region_id AND v.type_id = p.type_id
        WHERE p.region_id IN (sqlc.arg(region_id)::bigint, 19000001) AND p.mark > 0 AND rs.isk_traded_7d > 0
          AND (p.region_id = sqlc.arg(region_id)::bigint
               OR NOT EXISTS (SELECT 1 FROM market_item_prices own
                              WHERE own.region_id = sqlc.arg(region_id)::bigint AND own.type_id = p.type_id AND own.mark > 0))
    ) x
    WHERE x.sector IS NOT NULL
),
kept AS (
    SELECT * FROM src WHERE rank <= 30
),
up AS (
    INSERT INTO market_sector_heat AS h (region_id, type_id, sector, rank, mark, best_sell, best_buy, chg_1d, chg_7d, chg_30d,
                                         vwap_30d, volatility_30d, sigma_1d, isk_traded_7d, depth_isk, supply_down, updated_at)
    SELECT sqlc.arg(region_id)::bigint, k.type_id, k.sector, k.rank, k.mark, k.best_sell, k.best_buy, k.chg_1d, k.chg_7d, k.chg_30d,
           k.vwap_30d, k.volatility_30d, k.sigma_1d, k.isk_traded_7d, k.depth_isk, k.supply_down, sqlc.arg(now)::timestamptz
    FROM kept k
    ON CONFLICT (region_id, type_id) DO UPDATE SET
        sector = excluded.sector, rank = excluded.rank, mark = excluded.mark,
        best_sell = excluded.best_sell, best_buy = excluded.best_buy,
        chg_1d = excluded.chg_1d, chg_7d = excluded.chg_7d, chg_30d = excluded.chg_30d,
        vwap_30d = excluded.vwap_30d, volatility_30d = excluded.volatility_30d, sigma_1d = excluded.sigma_1d,
        isk_traded_7d = excluded.isk_traded_7d, depth_isk = excluded.depth_isk, supply_down = excluded.supply_down,
        updated_at = excluded.updated_at
    WHERE (h.sector, h.rank, h.mark, h.best_sell, h.best_buy, h.chg_1d, h.chg_7d, h.chg_30d, h.vwap_30d,
           h.volatility_30d, h.sigma_1d, h.isk_traded_7d, h.depth_isk, h.supply_down)
          IS DISTINCT FROM
          (excluded.sector, excluded.rank, excluded.mark, excluded.best_sell, excluded.best_buy, excluded.chg_1d,
           excluded.chg_7d, excluded.chg_30d, excluded.vwap_30d, excluded.volatility_30d, excluded.sigma_1d,
           excluded.isk_traded_7d, excluded.depth_isk, excluded.supply_down)
    RETURNING 1
)
DELETE FROM market_sector_heat h
WHERE h.region_id = sqlc.arg(region_id)
  AND NOT EXISTS (SELECT 1 FROM kept k WHERE k.type_id = h.type_id);

-- name: ListMarketSectorHeat :many
-- One hub region's stored tiles (schema 225) up to a rank in each
-- sector, in sector and rank order: at most 6 x 30 rows.
SELECT h.type_id, t.name, h.sector, h.rank, h.mark, h.best_sell, h.best_buy, h.chg_1d, h.chg_7d, h.chg_30d,
       h.vwap_30d, h.volatility_30d, h.sigma_1d, h.isk_traded_7d, h.depth_isk, h.supply_down, h.updated_at
FROM market_sector_heat h
JOIN sde_types t ON t.type_id = h.type_id
WHERE h.region_id = sqlc.arg(region_id) AND h.rank <= sqlc.arg(max_rank)::integer
ORDER BY h.sector, h.rank;

-- name: ListMarketSectorHeatWatched :many
-- A signed-in pilot's watched items in one region as tiles: the stored
-- tile where the item ranks in its sector, else the same figures read
-- for that one item (bounded by the watchlist). PLEX reads the Global
-- PLEX market, its only market, as the stored tiles do.
SELECT p.type_id, t.name,
       COALESCE(h.sector, '') AS sector,
       p.mark,
       COALESCE(p.ask_best, 0)::double precision AS best_sell,
       COALESCE(p.bid_best, 0)::double precision AS best_buy,
       v.chg_1d, v.chg_7d, v.chg_30d,
       COALESCE(rs.traded_avg_30d, 0)::double precision AS vwap_30d,
       v.swing_30d AS volatility_30d,
       CASE WHEN v.swing_30d > 0 AND v.chg_1d > -100
            THEN LN(1.0 + v.chg_1d / 100.0) * 100.0 / v.swing_30d END::double precision AS sigma_1d,
       COALESCE(rs.isk_traded_7d, 0)::double precision AS isk_traded_7d,
       (COALESCE(p.ask_best * p.ask_near_vol, 0) + COALESCE(p.bid_best * p.bid_near_vol, 0))::double precision AS depth_isk,
       COALESCE(h.supply_down, false) AS supply_down
FROM (SELECT DISTINCT wl.type_id FROM market_watchlist wl WHERE wl.user_id = sqlc.arg(user_id)) w
JOIN market_item_prices p ON p.type_id = w.type_id
     AND (p.region_id = sqlc.arg(region_id)
          OR (p.region_id = 19000001 AND NOT EXISTS (SELECT 1 FROM market_item_prices own
                                                     WHERE own.region_id = sqlc.arg(region_id) AND own.type_id = w.type_id AND own.mark > 0)))
JOIN sde_types t ON t.type_id = p.type_id
LEFT JOIN market_region_stats rs ON rs.region_id = p.region_id AND rs.type_id = p.type_id
LEFT JOIN market_value_moves v ON v.region_id = p.region_id AND v.type_id = p.type_id
LEFT JOIN market_sector_heat h ON h.region_id = sqlc.arg(region_id) AND h.type_id = p.type_id
WHERE p.mark > 0
ORDER BY COALESCE(rs.isk_traded_7d, 0) DESC, p.type_id
LIMIT 60;
