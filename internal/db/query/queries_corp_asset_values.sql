-- name: GetCorpAssetFold :one
SELECT payload_hash, computed_at FROM corp_asset_folds
WHERE character_id = $1 AND corporation_id = $2;

-- name: LockCorpAssetSnapshot :one
SELECT s.payload
FROM character_snapshots s
JOIN character_corporations m ON m.character_id = s.character_id
WHERE s.character_id = sqlc.arg(character_id)
  AND s.kind = 'corp_assets'
  AND s.corporation_id = sqlc.arg(corporation_id)
  AND m.corporation_id = sqlc.arg(corporation_id)
FOR UPDATE OF s;

-- name: DeleteCorpAssetLocationValues :exec
DELETE FROM corp_asset_location_values WHERE character_id = $1 AND corporation_id = $2;

-- name: InsertCorpAssetLocationValue :exec
INSERT INTO corp_asset_location_values
    (character_id, corporation_id, location_id, location_type, division, est_value, value_buy, priced_stacks, total_stacks, total_items)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10);

-- name: UpsertCorpAssetFold :exec
INSERT INTO corp_asset_folds (character_id, corporation_id, payload_hash, computed_at)
VALUES ($1,$2,$3,$4)
ON CONFLICT (character_id, corporation_id) DO UPDATE
SET payload_hash = EXCLUDED.payload_hash, computed_at = EXCLUDED.computed_at;

-- Only return a fold that still matches its verified source payload.
-- name: HasCurrentCorpAssetFold :one
SELECT EXISTS (
  SELECT 1 FROM corp_asset_folds f
  JOIN character_snapshots s ON s.character_id = f.character_id AND s.kind = 'corp_assets'
  JOIN character_corporations m ON m.character_id = f.character_id
  WHERE f.character_id = sqlc.arg(character_id)
    AND f.corporation_id = sqlc.arg(corporation_id)
    AND s.corporation_id = f.corporation_id AND m.corporation_id = f.corporation_id
    AND f.payload_hash = md5(s.payload)
);

-- name: ListCurrentCorpAssetValues :many
SELECT v.location_id, v.location_type, v.division, v.est_value, v.value_buy,
       v.priced_stacks, v.total_stacks, v.total_items
FROM corp_asset_location_values v
JOIN corp_asset_folds f ON f.character_id = v.character_id AND f.corporation_id = v.corporation_id
JOIN character_snapshots s ON s.character_id = v.character_id AND s.kind = 'corp_assets'
JOIN character_corporations m ON m.character_id = v.character_id
WHERE v.character_id = sqlc.arg(character_id)
  AND v.corporation_id = sqlc.arg(corporation_id)
  AND s.corporation_id = v.corporation_id AND m.corporation_id = v.corporation_id
  AND f.payload_hash = md5(s.payload)
ORDER BY v.location_id, v.division;
