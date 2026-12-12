-- name: GetUserCorpAssetSettings :one
SELECT enabled, settings, revision
FROM user_corp_asset_settings
WHERE user_id = $1 AND corporation_id = $2;

-- name: ListUserCorpAssetSettings :many
SELECT corporation_id, enabled, settings, revision
FROM user_corp_asset_settings
WHERE user_id = $1
ORDER BY corporation_id;

-- A revision of zero creates a new setting; existing settings can only
-- be updated from the revision the editor actually viewed.
-- name: CreateUserCorpAssetSettings :one
INSERT INTO user_corp_asset_settings (user_id, corporation_id, enabled, settings)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, corporation_id) DO NOTHING
RETURNING revision;

-- name: UpdateUserCorpAssetSettings :one
UPDATE user_corp_asset_settings
SET enabled = $3, settings = $4, revision = revision + 1, updated_at = now()
WHERE user_id = $1 AND corporation_id = $2 AND revision = $5
RETURNING revision;
