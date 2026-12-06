-- name: ListMarketTopTraded :many
-- The market browser's opening list (schema 226 index): one region's
-- most traded items by 7-day ISK traded, with the engine's estimated
-- value and hub bests, the value's 1/7/30-day moves and Volatility
-- (30d) (market_value_moves), and traded units per day.
SELECT rs.type_id, t.name,
       COALESCE(p.mark, 0)::float8 AS mark,
       COALESCE(p.ask_best, 0)::float8 AS best_sell,
       COALESCE(p.bid_best, 0)::float8 AS best_buy,
       v.chg_1d, v.chg_7d, v.chg_30d, v.swing_30d,
       rs.isk_traded_7d,
       COALESCE(NULLIF(p.daily_volume_14d, 0), rs.avg_daily_volume_30d, 0)::float8 AS traded_per_day
FROM market_region_stats rs
JOIN sde_types t ON t.type_id = rs.type_id AND t.published = 1
LEFT JOIN market_item_prices p ON p.region_id = rs.region_id AND p.type_id = rs.type_id
LEFT JOIN market_value_moves v ON v.region_id = rs.region_id AND v.type_id = rs.type_id
WHERE rs.region_id = sqlc.arg(region_id) AND rs.isk_traded_7d > 0
ORDER BY rs.isk_traded_7d DESC, rs.type_id
LIMIT sqlc.arg(row_limit)::bigint;
