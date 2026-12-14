-- name: LockStockWatchAccount :one
SELECT id FROM users WHERE id = $1 FOR UPDATE;

-- name: ListStockWatchProfiles :many
SELECT p.*,
       (SELECT count(*) FROM stock_watch_sources s WHERE s.profile_id = p.id) AS hangars,
       (SELECT count(*) FROM stock_watch_targets t WHERE t.profile_id = p.id) AS targets
FROM stock_watch_profiles p WHERE p.user_id = $1 ORDER BY p.name, p.id;

-- name: CreateStockWatchProfile :one
INSERT INTO stock_watch_profiles (user_id, name) VALUES ($1, $2) RETURNING id;

-- name: LockStockWatchProfile :one
SELECT id FROM stock_watch_profiles WHERE id = $1 AND user_id = $2 FOR UPDATE;

-- name: RenameStockWatchProfile :exec
UPDATE stock_watch_profiles SET name = $1 WHERE id = $2 AND user_id = $3;

-- name: DeleteStockWatchProfile :exec
DELETE FROM stock_watch_profiles WHERE id = $1 AND user_id = $2;

-- name: ListStockWatchSources :many
SELECT s.* FROM stock_watch_sources s JOIN stock_watch_profiles p ON p.id = s.profile_id
WHERE p.id = $1 AND p.user_id = $2 ORDER BY s.owner_kind, s.owner_id, s.location_id, s.division;

-- name: AddStockWatchSource :execrows
INSERT INTO stock_watch_sources (profile_id, owner_kind, owner_id, location_id, division)
SELECT p.id, $3, $4, $5, $6 FROM stock_watch_profiles p
WHERE p.id = $1 AND p.user_id = $2
AND (SELECT count(*) FROM stock_watch_sources s WHERE s.profile_id = p.id) < 50
ON CONFLICT DO NOTHING;

-- name: RemoveStockWatchSource :exec
DELETE FROM stock_watch_sources s USING stock_watch_profiles p
WHERE s.profile_id = p.id AND p.id = $1 AND p.user_id = $2
AND s.owner_kind = $3 AND s.owner_id = $4 AND s.location_id = $5 AND s.division = $6;

-- name: ListStockWatchTargets :many
SELECT t.type_id, t.target_qty, COALESCE(s.name, '')::text AS name
FROM stock_watch_targets t
JOIN stock_watch_profiles p ON p.id = t.profile_id
LEFT JOIN sde_types s ON s.type_id = t.type_id
WHERE p.id = $1 AND p.user_id = $2
ORDER BY s.name, t.type_id;

-- name: SaveStockWatchTarget :execrows
INSERT INTO stock_watch_targets (profile_id, type_id, target_qty)
SELECT p.id, s.type_id, sqlc.arg(target_qty)
FROM stock_watch_profiles p CROSS JOIN sde_types s
WHERE p.id = sqlc.arg(profile_id) AND p.user_id = sqlc.arg(user_id) AND s.type_id = sqlc.arg(type_id)
AND (EXISTS (
    SELECT 1 FROM stock_watch_targets t WHERE t.profile_id = p.id AND t.type_id = s.type_id
) OR (SELECT COUNT(*) FROM stock_watch_targets t WHERE t.profile_id = p.id) < 100)
ON CONFLICT (profile_id, type_id) DO UPDATE SET target_qty = excluded.target_qty;

-- name: DeleteStockWatchTarget :exec
DELETE FROM stock_watch_targets t USING stock_watch_profiles p
WHERE t.profile_id = p.id AND p.id = sqlc.arg(profile_id) AND p.user_id = sqlc.arg(user_id)
  AND t.type_id = sqlc.arg(type_id);
