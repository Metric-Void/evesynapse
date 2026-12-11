-- name: ListMarketMaintenanceProfiles :many
SELECT * FROM market_maintenance_profiles WHERE user_id = $1 ORDER BY name, id;

-- name: SuggestMaintenanceStations :many
SELECT station_id, name FROM sde_stations
WHERE strpos(lower(name), lower(sqlc.arg(term)::text)) > 0
ORDER BY (lower(name) = lower(sqlc.arg(term)::text)) DESC, name, station_id
LIMIT 12;

-- name: CreateMarketMaintenanceProfile :one
INSERT INTO market_maintenance_profiles (user_id, name, location_id, character_id)
SELECT sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(location_id), sqlc.narg(character_id)
WHERE (sqlc.narg(character_id)::bigint IS NULL OR EXISTS (
    SELECT 1 FROM characters c WHERE c.character_id = sqlc.narg(character_id) AND c.user_id = sqlc.arg(user_id)
))
AND (SELECT COUNT(*) FROM market_maintenance_profiles WHERE user_id = sqlc.arg(user_id)) < 20
RETURNING id;

-- name: UpdateMarketMaintenanceProfile :execrows
UPDATE market_maintenance_profiles p SET name = sqlc.arg(name), character_id = sqlc.narg(character_id)
WHERE p.id = sqlc.arg(id) AND p.user_id = sqlc.arg(user_id)
AND (sqlc.narg(character_id)::bigint IS NULL OR EXISTS (
    SELECT 1 FROM characters c WHERE c.character_id = sqlc.narg(character_id) AND c.user_id = sqlc.arg(user_id)
));

-- name: DeleteMarketMaintenanceProfile :exec
DELETE FROM market_maintenance_profiles WHERE id = $1 AND user_id = $2;

-- name: LockMarketMaintenanceProfile :one
SELECT id FROM market_maintenance_profiles WHERE id = $1 AND user_id = $2 FOR UPDATE;

-- name: ListMarketMaintenanceTargets :many
SELECT t.type_id, t.target_qty, COALESCE(s.name, '')::text AS name
FROM market_maintenance_targets t
JOIN market_maintenance_profiles p ON p.id = t.profile_id
LEFT JOIN sde_types s ON s.type_id = t.type_id
WHERE p.id = $1 AND p.user_id = $2
ORDER BY s.name, t.type_id;

-- name: SaveMarketMaintenanceTarget :execrows
INSERT INTO market_maintenance_targets (profile_id, type_id, target_qty)
SELECT p.id, s.type_id, sqlc.arg(target_qty)
FROM market_maintenance_profiles p CROSS JOIN sde_types s
WHERE p.id = sqlc.arg(profile_id) AND p.user_id = sqlc.arg(user_id) AND s.type_id = sqlc.arg(type_id)
AND (EXISTS (
    SELECT 1 FROM market_maintenance_targets t WHERE t.profile_id = p.id AND t.type_id = s.type_id
) OR (SELECT COUNT(*) FROM market_maintenance_targets t WHERE t.profile_id = p.id) < 100)
ON CONFLICT (profile_id, type_id) DO UPDATE SET target_qty = excluded.target_qty;

-- name: DeleteMarketMaintenanceTarget :exec
DELETE FROM market_maintenance_targets t USING market_maintenance_profiles p
WHERE t.profile_id = p.id AND p.id = sqlc.arg(profile_id) AND p.user_id = sqlc.arg(user_id)
  AND t.type_id = sqlc.arg(type_id);

-- name: GetMarketMaintenanceBook :one
SELECT * FROM market_maintenance_books
WHERE user_id = $1 AND character_id = $2 AND market_id = $3 AND type_id = $4;

-- name: ListMarketMaintenancePublicBooks :many
SELECT * FROM market_maintenance_books
WHERE user_id = 0 AND character_id = 0 AND market_id = sqlc.arg(region_id)
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: NextMarketMaintenanceSource :one
SELECT s.user_id::bigint, s.character_id::bigint, s.market_id::bigint, s.type_id::bigint
FROM market_maintenance_sources s
LEFT JOIN market_maintenance_books b USING (user_id, character_id, market_id, type_id)
WHERE s.character_id > 0 AND (b.next_fetch IS NULL OR b.next_fetch <= now())
ORDER BY b.next_fetch NULLS FIRST, s.user_id, s.character_id, s.market_id, s.type_id
LIMIT 1;

-- name: ListMarketMaintenanceRegionalTypes :many
SELECT s.type_id::bigint AS type_id
FROM market_maintenance_sources s
WHERE s.user_id = 0 AND s.character_id = 0 AND s.market_id = $1;

-- name: SaveMarketMaintenanceRegionalBooks :exec
INSERT INTO market_maintenance_books
    (user_id, character_id, market_id, type_id, orders, fetched_at, next_fetch)
SELECT 0, 0, s.market_id, s.type_id, incoming.orders, sqlc.arg(fetched_at)::timestamptz, sqlc.arg(next_fetch)
FROM (SELECT unnest(sqlc.arg(type_ids)::bigint[]) AS type_id, unnest(sqlc.arg(payloads)::text[]) AS orders) incoming
JOIN market_maintenance_sources s ON s.type_id = incoming.type_id
WHERE s.user_id = 0 AND s.character_id = 0 AND s.market_id = sqlc.arg(region_id)
ON CONFLICT (user_id, character_id, market_id, type_id) DO UPDATE SET
    orders = excluded.orders, fetched_at = excluded.fetched_at, next_fetch = excluded.next_fetch
WHERE market_maintenance_books.fetched_at IS NULL OR market_maintenance_books.fetched_at <= excluded.fetched_at;

-- name: SaveMarketMaintenanceBook :exec
INSERT INTO market_maintenance_books
    (user_id, character_id, market_id, type_id, system_id, location_name, orders, fetched_at, next_fetch, fetch_error)
SELECT s.user_id, s.character_id, s.market_id, s.type_id,
       sqlc.arg(system_id), sqlc.arg(location_name), sqlc.arg(orders), sqlc.narg(fetched_at),
       sqlc.arg(next_fetch), sqlc.arg(fetch_error)
FROM market_maintenance_sources s
WHERE s.user_id = sqlc.arg(user_id) AND s.character_id = sqlc.arg(character_id)
  AND s.market_id = sqlc.arg(market_id) AND s.type_id = sqlc.arg(type_id)
ON CONFLICT (user_id, character_id, market_id, type_id) DO UPDATE SET
    system_id = CASE WHEN excluded.system_id > 0 THEN excluded.system_id ELSE market_maintenance_books.system_id END,
    location_name = COALESCE(NULLIF(excluded.location_name, ''), market_maintenance_books.location_name),
    orders = CASE WHEN excluded.fetched_at IS NOT NULL THEN excluded.orders
                  WHEN excluded.fetch_error = 'access' THEN '[]' ELSE market_maintenance_books.orders END,
    fetched_at = CASE WHEN excluded.fetch_error = 'access' THEN NULL
                      ELSE COALESCE(excluded.fetched_at, market_maintenance_books.fetched_at) END,
    next_fetch = excluded.next_fetch,
    fetch_error = excluded.fetch_error;

-- name: PruneMarketMaintenanceBooks :exec
DELETE FROM market_maintenance_books b
WHERE NOT EXISTS (SELECT 1 FROM market_maintenance_sources s
    WHERE (s.user_id, s.character_id, s.market_id, s.type_id) = (b.user_id, b.character_id, b.market_id, b.type_id));
