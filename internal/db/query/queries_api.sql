-- Market API (schema 108): keys, usage, and abyssal wants.

-- name: CreateAPIKey :one
INSERT INTO api_keys (user_id, name, prefix, key_hash)
VALUES ($1, $2, $3, $4)
RETURNING id;

-- name: CountLiveAPIKeys :one
SELECT COUNT(*) FROM api_keys WHERE user_id = $1 AND revoked_at IS NULL;

-- name: CountAPIKeysCreatedSince :one
SELECT COUNT(*) FROM api_keys WHERE user_id = $1 AND created_at >= sqlc.arg(since)::timestamptz;

-- name: ListAPIKeys :many
SELECT k.id, k.name, k.prefix, k.daily_quota, k.created_at, k.last_used_at,
       COALESCE(u.requests, 0)::bigint AS today_requests
FROM api_keys k
LEFT JOIN api_key_usage u ON u.key_id = k.id AND u.day = sqlc.arg(day)::text
WHERE k.user_id = sqlc.arg(user_id) AND k.revoked_at IS NULL
ORDER BY k.created_at DESC
LIMIT 20;

-- name: RevokeAPIKey :execrows
UPDATE api_keys SET revoked_at = now()
WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: GetLiveAPIKeyByHash :one
SELECT k.id, k.user_id, k.daily_quota
FROM api_keys k
WHERE k.key_hash = $1 AND k.revoked_at IS NULL;

-- name: GetAPIKeyUsage :one
SELECT requests FROM api_key_usage WHERE key_id = $1 AND day = $2;

-- name: AddAPIKeyUsage :exec
INSERT INTO api_key_usage (key_id, day, requests, refused)
VALUES ($1, $2, $3, $4)
ON CONFLICT (key_id, day) DO UPDATE SET
    requests = api_key_usage.requests + excluded.requests,
    refused  = api_key_usage.refused + excluded.refused;

-- name: TouchAPIKey :exec
UPDATE api_keys SET last_used_at = $2 WHERE id = $1;

-- name: PruneAPIKeyUsage :exec
DELETE FROM api_key_usage WHERE day < sqlc.arg(before_day)::text;

-- name: AddAbyssalWant :execrows
-- A caller's request to price a mutated item the corpus has not
-- seen; a repeat request for the same item adds nothing.
INSERT INTO abyssal_wants (item_id, type_id, key_id, source, user_id, requested_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (item_id) DO NOTHING;

-- name: CountAbyssalWantsSince :one
SELECT COUNT(*) FROM abyssal_wants
WHERE key_id = sqlc.arg(key_id)::bigint
  AND requested_at >= sqlc.arg(since)::timestamptz;

-- name: CountPendingAbyssalWantsByUser :one
-- How many items one account has waiting (schema 209).
SELECT COUNT(*) FROM abyssal_wants
WHERE user_id = sqlc.arg(user_id)::bigint AND state = 'pending';

-- name: CountPendingAbyssalWants :one
SELECT COUNT(*) FROM abyssal_wants WHERE state = 'pending';

-- name: GetAbyssalWant :one
SELECT item_id, type_id, state, attempts FROM abyssal_wants WHERE item_id = $1;

-- name: ListAbyssalWantsByItems :many
SELECT item_id, type_id, state, attempts FROM abyssal_wants WHERE item_id = ANY(sqlc.arg(item_ids)::bigint[]);

-- name: ListPendingAbyssalWants :many
SELECT item_id, type_id, attempts FROM abyssal_wants
WHERE state = 'pending' AND (tried_at IS NULL OR tried_at < sqlc.arg(retry_before)::timestamptz)
-- Items a character owns are real (ESI listed them), so they go first;
-- pasted links and API requests follow.
ORDER BY (source = 'assets') DESC, requested_at
LIMIT sqlc.arg(row_cap)::bigint;

-- name: SetAbyssalWantState :exec
UPDATE abyssal_wants SET state = $2, attempts = attempts + 1, tried_at = $3 WHERE item_id = $1;

-- name: PruneAbyssalWants :exec
DELETE FROM abyssal_wants WHERE state <> 'pending' AND tried_at < sqlc.arg(before)::timestamptz;
