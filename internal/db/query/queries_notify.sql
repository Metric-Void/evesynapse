-- ---------------------------------------------------------------------
-- Notifications (schema 012). The worker writes; pages read and mark
-- read. notification_seen is the worker's memory of the events it
-- has already considered.
-- ---------------------------------------------------------------------

-- name: ListNotificationSeenKeys :many
SELECT event_key FROM notification_seen
WHERE user_id = sqlc.arg(user_id) AND event_key = ANY(sqlc.arg(event_keys)::text[]);

-- name: InsertNotificationSeen :exec
INSERT INTO notification_seen (user_id, event_key, seen_at)
SELECT sqlc.arg(user_id), unnest(sqlc.arg(event_keys)::text[]), sqlc.arg(seen_at)
ON CONFLICT DO NOTHING;

-- Keys still current are kept alive; touched at most once a day each.
-- name: TouchNotificationSeen :exec
UPDATE notification_seen SET seen_at = sqlc.arg(seen_at)
WHERE user_id = sqlc.arg(user_id)
  AND event_key = ANY(sqlc.arg(event_keys)::text[])
  AND seen_at < sqlc.arg(stale_before);

-- A state that has cleared is forgotten, so it is announced again
-- the next time it holds.
-- name: ForgetNotificationSeenExcept :exec
DELETE FROM notification_seen
WHERE user_id = sqlc.arg(user_id)
  AND event_key LIKE sqlc.arg(key_pattern)
  AND NOT (event_key = ANY(sqlc.arg(keep_keys)::text[]));

-- name: PruneNotificationSeen :exec
DELETE FROM notification_seen WHERE seen_at < sqlc.arg(seen_before);

-- name: InsertNotification :one
INSERT INTO notifications (user_id, character_id, kind, title, url, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING id;

-- One row per kind with something unread: how many, and the newest
-- one's text and address. This is the top-bar icon's whole read.
-- name: ListUnreadNotificationSummary :many
SELECT DISTINCT ON (kind) kind, title, url,
       (COUNT(*) OVER (PARTITION BY kind))::bigint AS unread,
       (MIN(url) OVER (PARTITION BY kind) = MAX(url) OVER (PARTITION BY kind))::boolean AS same_url
FROM notifications
WHERE user_id = $1 AND read_at IS NULL
ORDER BY kind, id DESC;

-- name: ListNotifications :many
SELECT id, user_id, character_id, kind, title, url, created_at, read_at FROM notifications
WHERE user_id = $1
ORDER BY id DESC
LIMIT $2;

-- name: ListNotificationsByKind :many
SELECT id, user_id, character_id, kind, title, url, created_at, read_at FROM notifications
WHERE user_id = $1 AND kind = $2
ORDER BY id DESC
LIMIT $3;

-- name: ListNotificationKindsByUser :many
SELECT DISTINCT kind FROM notifications
WHERE user_id = $1
ORDER BY kind;

-- The character sheet's trained-since-last-visit banner: this
-- pilot's skill rows that are unread, or were read within the
-- caller's window. Following a notification's link marks the
-- kind read on the way in, so a just-read row still counts.
-- name: ListRecentSkillNotifications :many
SELECT id, user_id, character_id, kind, title, url, created_at, read_at FROM notifications
WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id) AND kind = sqlc.arg(kind)
  AND (read_at IS NULL OR read_at >= sqlc.arg(read_since))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: MarkNotificationsRead :exec
UPDATE notifications SET read_at = sqlc.arg(read_at)
WHERE user_id = sqlc.arg(user_id) AND read_at IS NULL;

-- name: MarkNotificationsReadByKind :exec
UPDATE notifications SET read_at = sqlc.arg(read_at)
WHERE user_id = sqlc.arg(user_id) AND kind = sqlc.arg(kind) AND read_at IS NULL;

-- Read ones go after a while; unread ones are kept longer but not
-- for ever.
-- name: PruneNotifications :exec
DELETE FROM notifications
WHERE (read_at IS NOT NULL AND read_at < sqlc.arg(read_before))
   OR created_at < sqlc.arg(created_before);

-- ---------------------------------------------------------------------
-- Browser push subscriptions (schema 013).
-- ---------------------------------------------------------------------

-- name: UpsertPushSubscription :exec
INSERT INTO push_subscriptions (user_id, endpoint, p256dh, auth, created_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (endpoint) DO UPDATE SET
    user_id  = excluded.user_id,
    p256dh   = excluded.p256dh,
    auth     = excluded.auth,
    failures = 0;

-- name: ListPushSubscriptionsByUser :many
SELECT id, user_id, endpoint, p256dh, auth, created_at, last_ok_at, failures FROM push_subscriptions
WHERE user_id = $1
ORDER BY id;

-- name: CountPushSubscriptionsByUser :one
SELECT COUNT(*)::bigint FROM push_subscriptions WHERE user_id = $1;

-- name: DeletePushSubscription :exec
DELETE FROM push_subscriptions WHERE user_id = $1 AND endpoint = $2;

-- name: DeletePushSubscriptionByID :exec
DELETE FROM push_subscriptions WHERE id = $1;

-- name: MarkPushSubscriptionOK :exec
UPDATE push_subscriptions SET last_ok_at = sqlc.arg(at), failures = 0 WHERE id = sqlc.arg(id);

-- name: MarkPushSubscriptionFailed :one
UPDATE push_subscriptions SET failures = failures + 1 WHERE id = $1
RETURNING failures;

-- name: DismissBriefingLine :exec
INSERT INTO briefing_dismissals (user_id, line_key)
VALUES ($1, $2)
ON CONFLICT (user_id, line_key) DO NOTHING;

-- name: ListBriefingDismissals :many
SELECT line_key FROM briefing_dismissals
WHERE user_id = $1
ORDER BY line_key;

-- name: DeleteBriefingDismissal :exec
DELETE FROM briefing_dismissals WHERE user_id = $1 AND line_key = $2;

-- name: UpsertTrainedBannerDismissal :exec
-- The sheet banner's dismiss hides only the entries on screen:
-- one row per dismissed notification, keyed by the
-- notification's own title, so later finishes still announce.
INSERT INTO trained_banner_dismissals (user_id, character_id, entry_key)
VALUES (sqlc.arg(user_id), sqlc.arg(character_id), sqlc.arg(entry_key))
ON CONFLICT (user_id, character_id, entry_key) DO UPDATE SET dismissed_at = now();

-- name: ListTrainedBannerDismissals :many
SELECT entry_key FROM trained_banner_dismissals
WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id);

-- name: DeleteTrainedBannerDismissal :exec
DELETE FROM trained_banner_dismissals
WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id) AND entry_key = sqlc.arg(entry_key);
-- name: PushDeliverySummary :one
-- The public status summary's push line (core_status.go): how
-- many browsers are subscribed, how many of them refused their
-- last send, and when any send was last accepted (epoch: never).
SELECT COUNT(*)::bigint AS total,
       COUNT(*) FILTER (WHERE failures > 0)::bigint AS failing,
       COALESCE(MAX(last_ok_at), 'epoch'::timestamptz)::timestamptz AS last_ok_at
FROM push_subscriptions;
