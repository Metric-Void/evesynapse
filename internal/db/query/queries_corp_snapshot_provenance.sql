-- name: GetVerifiedCorpSnapshot :one
SELECT s.character_id, s.kind, s.payload, s.fetched_at, s.cached_until, s.etag
FROM character_snapshots s
JOIN character_corporations m ON m.character_id = s.character_id
WHERE s.character_id = sqlc.arg(character_id)
  AND s.kind = sqlc.arg(kind)
  AND s.corporation_id = sqlc.arg(corporation_id)
  AND m.corporation_id = sqlc.arg(corporation_id);

-- name: GetVerifiedCorpSnapshotStamp :one
SELECT s.fetched_at
FROM character_snapshots s
JOIN character_corporations m ON m.character_id = s.character_id
WHERE s.character_id = sqlc.arg(character_id)
  AND s.kind = sqlc.arg(kind)
  AND s.corporation_id = sqlc.arg(corporation_id)
  AND m.corporation_id = sqlc.arg(corporation_id);

-- Writes are rejected if the character moved while ESI was in flight, or
-- if a later response already won. The payload and its provenance are one
-- atomic row. Legacy unlabelled snapshots are deliberately not trusted.
-- name: UpsertVerifiedCorpSnapshot :execrows
INSERT INTO character_snapshots
    (character_id, kind, payload, fetched_at, cached_until, etag, corporation_id)
SELECT sqlc.arg(character_id), sqlc.arg(kind), sqlc.arg(payload),
       sqlc.arg(fetched_at), sqlc.arg(cached_until), sqlc.arg(etag), sqlc.arg(corporation_id)
WHERE EXISTS (
    SELECT 1 FROM character_corporations m
    WHERE m.character_id = sqlc.arg(character_id) AND m.corporation_id = sqlc.arg(corporation_id)
      AND m.membership_generation = sqlc.arg(membership_generation)
)
ON CONFLICT (character_id, kind) DO UPDATE
SET payload = EXCLUDED.payload, fetched_at = EXCLUDED.fetched_at,
    cached_until = EXCLUDED.cached_until, etag = EXCLUDED.etag,
    corporation_id = EXCLUDED.corporation_id
WHERE character_snapshots.fetched_at <= EXCLUDED.fetched_at;

-- name: TouchVerifiedCorpSnapshot :execrows
UPDATE character_snapshots s
SET fetched_at = sqlc.arg(fetched_at), cached_until = sqlc.arg(cached_until)
WHERE s.character_id = sqlc.arg(character_id)
  AND s.kind = sqlc.arg(kind)
  AND s.corporation_id = sqlc.arg(corporation_id)
  AND s.etag = sqlc.arg(etag)
  AND s.fetched_at <= sqlc.arg(fetched_at)
  AND EXISTS (
    SELECT 1 FROM character_corporations m
    WHERE m.character_id = s.character_id AND m.corporation_id = sqlc.arg(corporation_id)
      AND m.membership_generation = sqlc.arg(membership_generation)
  );

-- name: SetCorpSnapshotAccess :exec
INSERT INTO corp_snapshot_access (character_id, corporation_id, kind, allowed, checked_at)
SELECT sqlc.arg(character_id), sqlc.arg(corporation_id), sqlc.arg(kind), sqlc.arg(allowed), sqlc.arg(checked_at)
WHERE EXISTS (
    SELECT 1 FROM character_corporations m
    WHERE m.character_id = sqlc.arg(character_id) AND m.corporation_id = sqlc.arg(corporation_id)
      AND m.membership_generation = sqlc.arg(membership_generation)
)
ON CONFLICT (character_id, corporation_id, kind) DO UPDATE
SET allowed = EXCLUDED.allowed, checked_at = EXCLUDED.checked_at
WHERE corp_snapshot_access.checked_at <= EXCLUDED.checked_at;

-- name: GetCorpSnapshotAccess :one
SELECT allowed, checked_at FROM corp_snapshot_access
WHERE character_id = $1 AND corporation_id = $2 AND kind = $3;

-- name: GetFreshVerifiedSiblingCorpSnapshot :one
SELECT s.payload, s.fetched_at, s.cached_until, s.etag
FROM character_snapshots s
JOIN character_corporations m ON m.character_id = s.character_id
WHERE m.corporation_id = sqlc.arg(corporation_id)
  AND s.corporation_id = sqlc.arg(corporation_id)
  AND s.kind = sqlc.arg(kind)
  AND s.character_id <> sqlc.arg(character_id)
  AND s.cached_until > sqlc.arg(now)
ORDER BY s.fetched_at DESC, s.character_id
LIMIT 1;
