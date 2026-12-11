-- Schema step 239: each watch remembers its last alert (when, which
-- way, and the item's estimated value then), so a price that hovers
-- around the threshold alerts once a week per direction instead of on
-- every crossing. Inside that week it alerts again only on a reversal
-- or a further full threshold past the alerted value (app
-- notifyWatchEvents).
ALTER TABLE market_watchlist ADD COLUMN IF NOT EXISTS alert_at timestamptz;
ALTER TABLE market_watchlist ADD COLUMN IF NOT EXISTS alert_dir SMALLINT NOT NULL DEFAULT 0;
ALTER TABLE market_watchlist ADD COLUMN IF NOT EXISTS alert_price DOUBLE PRECISION NOT NULL DEFAULT 0;

-- Backfill from the alerts standing now (the seen keys
-- watch|type|region|up and |down): the latest one per watch, dated
-- when it was last seen, priced at the current estimated value.
WITH keys AS MATERIALIZED (
    -- Only the standing watch keys, before any cast reads them.
    SELECT user_id, event_key, seen_at,
           split_part(event_key, '|', 2) AS type_text,
           split_part(event_key, '|', 3) AS region_text,
           split_part(event_key, '|', 4) AS way
    FROM notification_seen
    WHERE event_key ~ '^watch\|[0-9]+\|[0-9]+\|(up|down)$'
), latest AS (
    SELECT DISTINCT ON (user_id, type_text)
           user_id, type_text::bigint AS type_id, region_text::bigint AS region_id,
           CASE way WHEN 'up' THEN 1 ELSE -1 END AS dir, seen_at
    FROM keys
    ORDER BY user_id, type_text, seen_at DESC
)
UPDATE market_watchlist w
SET alert_at = l.seen_at, alert_dir = l.dir,
    alert_price = COALESCE((SELECT p.mark FROM market_item_prices p
                            WHERE p.type_id = l.type_id AND p.region_id = l.region_id), 0)
FROM latest l
WHERE w.user_id = l.user_id AND w.type_id = l.type_id AND w.alert_at IS NULL;
