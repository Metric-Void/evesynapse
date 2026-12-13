-- name: DeleteGuidePrices :exec
DELETE FROM guide_prices;
-- name: UpsertGuidePrice :exec
INSERT INTO guide_prices (type_id, adjusted_price, average_price)
VALUES ($1, $2, $3)
ON CONFLICT (type_id) DO UPDATE SET
    adjusted_price = excluded.adjusted_price,
    average_price  = excluded.average_price;
-- name: ListGuidePrices :many
SELECT type_id, adjusted_price, average_price FROM guide_prices
ORDER BY type_id;
-- name: GetGuidePricesMeta :one
SELECT id, fetched_at, cached_until FROM guide_prices_meta
WHERE id = 1;
-- name: UpsertGuidePricesMeta :exec
INSERT INTO guide_prices_meta (id, fetched_at, cached_until)
VALUES (1, $1, $2)
ON CONFLICT (id) DO UPDATE SET
    fetched_at   = excluded.fetched_at,
    cached_until = excluded.cached_until;

-- ---------------------------------------------------------------------
-- Guide-price wants (schema 027): the durable note a
-- kill view leaves when it has no prices to value with. One
-- singleton row -- the guide is global, so one want covers every
-- viewer -- noted at render time, answered by the worker's
-- urgent drain with a guide refresh when ESI's window allows.
-- ---------------------------------------------------------------------
-- name: NoteGuidePriceWant :exec
INSERT INTO guide_price_wants (id, wanted_at)
VALUES (1, $1)
ON CONFLICT (id) DO UPDATE SET
    wanted_at = excluded.wanted_at;
-- name: GetGuidePriceWant :one
SELECT id, wanted_at FROM guide_price_wants
WHERE id = 1;
-- name: ClearGuidePriceWant :exec
DELETE FROM guide_price_wants
WHERE id = 1;

-- ---------------------------------------------------------------------
-- Industry build planner reads. Bulk import
-- inserts stay hand-rolled in the SDE importer alongside the other
-- sde_* tables; only reads live here.
-- ---------------------------------------------------------------------
-- name: UpsertMarketHistory :exec
INSERT INTO market_history (region_id, type_id, date, average, highest, lowest, volume, order_count)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (region_id, type_id, date) DO UPDATE SET
    average     = excluded.average,
    highest     = excluded.highest,
    lowest      = excluded.lowest,
    volume      = excluded.volume,
    order_count = excluded.order_count
WHERE (market_history.average, market_history.highest, market_history.lowest, market_history.volume, market_history.order_count)
    IS DISTINCT FROM (excluded.average, excluded.highest, excluded.lowest, excluded.volume, excluded.order_count);
-- name: UpsertMarketHistoryDays :exec
-- One pair's whole history payload in one statement: ESI answers
-- about a year of days per pair, and a statement per day was most
-- of the market pass's time. The days must be distinct. Only new
-- days and days whose figures changed are written; a day already
-- stored as ESI sends it is left alone.
INSERT INTO market_history (region_id, type_id, date, average, highest, lowest, volume, order_count)
SELECT n.region_id, n.type_id, n.date, n.average, n.highest, n.lowest, n.volume, n.order_count
FROM (
    SELECT sqlc.arg(region_id)::bigint AS region_id, sqlc.arg(type_id)::bigint AS type_id,
        unnest(sqlc.arg(dates)::text[]) AS date, unnest(sqlc.arg(averages)::float8[]) AS average,
        unnest(sqlc.arg(highests)::float8[]) AS highest, unnest(sqlc.arg(lowests)::float8[]) AS lowest,
        unnest(sqlc.arg(volumes)::bigint[]) AS volume, unnest(sqlc.arg(order_counts)::bigint[]) AS order_count
) n
WHERE NOT EXISTS (
    SELECT 1 FROM market_history m
    WHERE m.region_id = n.region_id AND m.type_id = n.type_id AND m.date = n.date
      AND (m.average, m.highest, m.lowest, m.volume, m.order_count)
          IS NOT DISTINCT FROM (n.average, n.highest, n.lowest, n.volume, n.order_count)
)
ON CONFLICT (region_id, type_id, date) DO UPDATE SET
    average     = excluded.average,
    highest     = excluded.highest,
    lowest      = excluded.lowest,
    volume      = excluded.volume,
    order_count = excluded.order_count
WHERE (market_history.average, market_history.highest, market_history.lowest, market_history.volume, market_history.order_count)
    IS DISTINCT FROM (excluded.average, excluded.highest, excluded.lowest, excluded.volume, excluded.order_count);
-- name: UpsertMarketHistoryRows :exec
-- Many pairs' new and changed days in one statement: the history
-- lane works out which days changed against its in-memory copy and
-- writes a window's worth at once. A row stored as sent is left alone.
INSERT INTO market_history (region_id, type_id, date, average, highest, lowest, volume, order_count)
SELECT unnest(sqlc.arg(region_ids)::bigint[]), unnest(sqlc.arg(type_ids)::bigint[]), unnest(sqlc.arg(dates)::text[]),
       unnest(sqlc.arg(averages)::float8[]), unnest(sqlc.arg(highests)::float8[]), unnest(sqlc.arg(lowests)::float8[]),
       unnest(sqlc.arg(volumes)::bigint[]), unnest(sqlc.arg(order_counts)::bigint[])
ON CONFLICT (region_id, type_id, date) DO UPDATE SET
    average     = excluded.average,
    highest     = excluded.highest,
    lowest      = excluded.lowest,
    volume      = excluded.volume,
    order_count = excluded.order_count
WHERE (market_history.average, market_history.highest, market_history.lowest, market_history.volume, market_history.order_count)
    IS DISTINCT FROM (excluded.average, excluded.highest, excluded.lowest, excluded.volume, excluded.order_count);
-- name: ListMarketHistoryPair :many
-- One pair's every stored day in date order, to reload the in-memory
-- copy after a write that did not pass through it (a swarm peer's).
SELECT date, average, highest, lowest, volume, order_count
FROM market_history
WHERE region_id = $1 AND type_id = $2
ORDER BY date;
-- name: ListMarketHistoryRegionIDs :many
-- Every region market_history holds rows for, read by stepping
-- through the primary key's region prefix (one probe per region, no
-- table scan).
WITH RECURSIVE r AS (
    SELECT MIN(region_id) AS id FROM market_history
    UNION ALL
    SELECT (SELECT MIN(h.region_id) FROM market_history h WHERE h.region_id > r.id) FROM r WHERE r.id IS NOT NULL
)
SELECT id::bigint AS region_id FROM r WHERE id IS NOT NULL;
-- name: PruneMarketHistoryRegion :execrows
-- Drops one region's history days older than the kept window, the
-- same 400 days the daily stat rows keep (date is YYYY-MM-DD text, so
-- text order is date order); the primary key's region prefix serves it.
DELETE FROM market_history
WHERE region_id = sqlc.arg(region_id) AND date < sqlc.arg(before)::text;
-- name: ListMarketHistory :many
-- The history window is a row count, not a calendar span: the
-- chart and change math read the newest N rows of recorded
-- trades, newest first, so a sparse item's stored trades are
-- never hidden by an arbitrary date cutoff.
SELECT region_id, type_id, date, average, highest, lowest, volume, order_count
FROM market_history
WHERE region_id = $1 AND type_id = $2
ORDER BY date DESC
LIMIT sqlc.arg(row_limit)::bigint;
-- name: ListMarketRegionStatPairs :many
-- Every (region, item) the sweeps hold a stats row for in a real
-- region (K-space and the global market), the given hubs first: the
-- history lane keeps each pair's history current.
SELECT region_id, type_id FROM market_region_stats
WHERE region_id < 11000000 OR region_id = 19000001
ORDER BY (region_id = ANY(sqlc.arg(hub_regions)::bigint[])) DESC, region_id, type_id;
-- name: ListMarketHistoryPairsWithoutStats :many
-- Every (region, item) in a real region with a traded day on or after
-- since and no stats row: items with no open orders whose history is
-- still kept current. A full scan of market_history, so the history
-- lane runs it once per ESI publish day, and only when the history is
-- not held in memory.
SELECT h.region_id, h.type_id FROM market_history h
WHERE (h.region_id < 11000000 OR h.region_id = 19000001)
  AND h.date >= sqlc.arg(since)::text AND h.volume > 0
  AND NOT EXISTS (
    SELECT 1 FROM market_region_stats s
    WHERE s.region_id = h.region_id AND s.type_id = h.type_id
  )
GROUP BY h.region_id, h.type_id;
-- name: RefreshAggregateHistory :execrows
-- A made-up region's daily history from its member regions' rows, per
-- item and day from since on: volume and order count summed, the
-- volume-weighted average, the highest high and the lowest low.
INSERT INTO market_history (region_id, type_id, date, average, highest, lowest, volume, order_count)
SELECT sqlc.arg(region_id)::bigint, h.type_id, h.date,
       CASE WHEN SUM(h.volume) > 0 THEN SUM(h.average * h.volume) / SUM(h.volume) ELSE AVG(h.average) END,
       MAX(h.highest), MIN(h.lowest), SUM(h.volume)::bigint, SUM(h.order_count)::bigint
FROM market_history h
WHERE h.region_id = ANY(sqlc.arg(member_ids)::bigint[])
  AND h.type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND h.date >= sqlc.arg(since)::text
GROUP BY h.type_id, h.date
ON CONFLICT (region_id, type_id, date) DO UPDATE SET
    average     = excluded.average,
    highest     = excluded.highest,
    lowest      = excluded.lowest,
    volume      = excluded.volume,
    order_count = excluded.order_count
WHERE (market_history.average, market_history.highest, market_history.lowest, market_history.volume, market_history.order_count)
    IS DISTINCT FROM (excluded.average, excluded.highest, excluded.lowest, excluded.volume, excluded.order_count);
-- name: ListMarketStatTypeIDs :many
-- Every item a real region holds a stats row for, once.
SELECT DISTINCT type_id FROM market_region_stats
WHERE region_id < 11000000 OR region_id = 19000001
ORDER BY type_id;
-- name: UpsertMarketHistoryWant :exec
INSERT INTO market_history_wants (region_id, type_id, last_requested_at, priority)
VALUES ($1, $2, $3, sqlc.arg(priority))
ON CONFLICT (region_id, type_id) DO UPDATE SET
    last_requested_at = excluded.last_requested_at,
    priority = GREATEST(market_history_wants.priority, excluded.priority);
-- name: ListMarketHistoryWants :many
-- Typing rows spend their slice highest learned rate first (see
-- ListPilotDrains).
SELECT region_id, type_id, last_requested_at
FROM (
    SELECT region_id, type_id, last_requested_at, priority,
        ROW_NUMBER() OVER (
            PARTITION BY (priority = sqlc.arg(typing_priority)::bigint)
            ORDER BY type_rate DESC NULLS LAST, last_requested_at DESC
        ) AS typing_n
    FROM (
        SELECT hw.region_id, hw.type_id, hw.last_requested_at, hw.priority,
            ((COUNT(tg.hit_at) + sqlc.arg(typing_assumed)::float8 * sqlc.arg(typing_weight)::float8)
                / (COUNT(tg.entity_id) + sqlc.arg(typing_weight)::float8)) AS type_rate
        FROM market_history_wants hw
        LEFT JOIN typing_guesses tg
            ON tg.kind = 'market_history' AND tg.entity_id = hw.type_id AND tg.region_id = hw.region_id
            AND tg.noted_at >= sqlc.arg(typing_since)::timestamptz
        WHERE hw.last_requested_at >= $1
        GROUP BY hw.region_id, hw.type_id, hw.last_requested_at, hw.priority
    ) AS rated
) AS wants
WHERE priority != sqlc.arg(typing_priority)::bigint OR typing_n <= sqlc.arg(typing_limit)::bigint
ORDER BY priority DESC,
    CASE WHEN priority = sqlc.arg(typing_priority)::bigint THEN typing_n END ASC NULLS LAST,
    last_requested_at DESC;
-- name: ListHistoryFetchableTypeIDs :many
-- The types ESI market history can answer: published SDE types in a
-- market group, less those ESI refused while the SDE said what it says
-- now (schema 195). Anything else, such as an unpublished blueprint on
-- NPC seed orders, can only be refused, in every region.
SELECT t.type_id FROM sde_types t
WHERE t.published = 1 AND t.market_group_id > 0
  AND NOT EXISTS (
    SELECT 1 FROM market_history_untradable u
    WHERE u.type_id = t.type_id AND u.published = t.published AND u.market_group_id = t.market_group_id
  );
-- name: MarkMarketHistoryUntradable :exec
-- A type ESI refused a history read for, in any region, with its SDE
-- fields at this moment: an SDE import that changes them lifts it.
INSERT INTO market_history_untradable (type_id, published, market_group_id, detail, marked_at)
SELECT t.type_id, t.published, t.market_group_id, sqlc.arg(detail), now()
FROM sde_types t WHERE t.type_id = sqlc.arg(type_id)
ON CONFLICT (type_id) DO UPDATE SET
    published = excluded.published, market_group_id = excluded.market_group_id,
    detail = excluded.detail, marked_at = excluded.marked_at;
-- name: GetMarketFetchState :one
SELECT kind, state, detail, attempted_at
FROM market_fetch_state
WHERE kind = $1;
-- name: ListMarketFetchStatesByKinds :many
-- The fetch states of many kinds in one read, for a pass that
-- gates thousands of candidates (a kind with no row is absent).
SELECT kind, state, detail, attempted_at
FROM market_fetch_state
WHERE kind = ANY(sqlc.arg(kinds)::text[]);
-- name: UpsertMarketFetchStates :exec
-- Many fetch outcomes in one statement (a history window's reads).
-- The kinds must be distinct.
INSERT INTO market_fetch_state (kind, state, detail, attempted_at)
SELECT unnest(sqlc.arg(kinds)::text[]), unnest(sqlc.arg(states)::text[]), unnest(sqlc.arg(details)::text[]),
       unnest(sqlc.arg(attempted_ats)::timestamptz[])
ON CONFLICT (kind) DO UPDATE SET
    state        = excluded.state,
    detail       = excluded.detail,
    attempted_at = excluded.attempted_at;
-- name: UpsertMarketFetchState :exec
INSERT INTO market_fetch_state (kind, state, detail, attempted_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (kind) DO UPDATE SET
    state        = excluded.state,
    detail       = excluded.detail,
    attempted_at = excluded.attempted_at;
-- name: ListWatchlistByUser :many
SELECT user_id, type_id, region_id, threshold_pct, created_at, alert_at, alert_dir, alert_price
FROM market_watchlist
WHERE user_id = $1
ORDER BY type_id, region_id;
-- name: ListAllWatchlistEntries :many
SELECT user_id, type_id, region_id, threshold_pct, created_at, alert_at, alert_dir, alert_price
FROM market_watchlist
ORDER BY type_id, region_id;
-- name: GetWatchlistEntry :one
SELECT user_id, type_id, region_id, threshold_pct, created_at, alert_at, alert_dir, alert_price
FROM market_watchlist
WHERE user_id = $1 AND type_id = $2 AND region_id = $3;
-- name: UpsertWatchlistEntry :exec
INSERT INTO market_watchlist (user_id, type_id, region_id, threshold_pct, created_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id, type_id, region_id) DO UPDATE SET
    threshold_pct = excluded.threshold_pct;
-- name: SetWatchlistAlert :exec
-- A watch's last alert: when, which way (1 up, -1 down) and the
-- item's estimated value then (schema 239).
UPDATE market_watchlist
SET alert_at = sqlc.arg(alert_at), alert_dir = sqlc.arg(alert_dir), alert_price = sqlc.arg(alert_price)
WHERE user_id = sqlc.arg(user_id) AND type_id = sqlc.arg(type_id) AND region_id = sqlc.arg(region_id);
-- name: DeleteWatchlistEntry :exec
DELETE FROM market_watchlist
WHERE user_id = $1 AND type_id = $2 AND region_id = $3;
-- name: UpsertOrderHealth :exec
INSERT INTO order_health (character_id, order_id, type_id, region_id, location_id, my_price, station_best, region_best, status, computed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (character_id, order_id) DO UPDATE SET
    type_id      = excluded.type_id,
    region_id    = excluded.region_id,
    location_id  = excluded.location_id,
    my_price     = excluded.my_price,
    station_best = excluded.station_best,
    region_best  = excluded.region_best,
    status       = excluded.status,
    computed_at  = excluded.computed_at;
-- name: DeleteOrderHealthForCharacter :exec
DELETE FROM order_health
WHERE character_id = $1;
-- name: DeleteOrderHealthEntry :exec
DELETE FROM order_health
WHERE character_id = $1 AND order_id = $2;
-- name: ListOrderHealthByCharacter :many
SELECT character_id, order_id, type_id, region_id, location_id, my_price, station_best, region_best, status, computed_at
FROM order_health
WHERE character_id = $1
ORDER BY type_id, order_id;
-- name: ListOrderHealthByUser :many
SELECT oh.character_id, oh.order_id, oh.type_id, oh.region_id, oh.location_id, oh.my_price, oh.station_best, oh.region_best, oh.status, oh.computed_at
FROM order_health oh
JOIN characters c ON c.character_id = oh.character_id
WHERE c.user_id = $1
ORDER BY c.name, oh.type_id, oh.order_id;

-- ---------------------------------------------------------------------
-- Player structure names (schema 014): queued when a worker-computed
-- view or the market book view meets an unresolved structure id,
-- resolved in the background via any linked character holding
-- esi-universe.read_structures.v1 (the lookup endpoint is
-- authenticated-only). 'resolved' rows re-check after 30 days
-- (structures can be renamed); 'missing' rows (403/404: private or
-- gone) re-check after 24 hours; 'pending' rows are always due.
-- A 'resolved' row with no structure_context row is also due, so
-- a name the character lookup resolved picks up the owner/system/
-- type facts that lookup carries without waiting out the rename
-- window.
-- The worker tries every eligible linked character before a
-- negative answer is cached, and 'source' (schema 023) records the
-- name's provenance so ESI truth outranks any lower-trust tier.
-- ---------------------------------------------------------------------
-- name: GetStructureName :one
SELECT structure_id, name, state, resolved_at, source
FROM structure_names
WHERE structure_id = $1;
-- name: UpsertStructuresSeen :exec
-- Queue structure ids for name resolution, one statement for a set.
INSERT INTO structure_names (structure_id)
SELECT DISTINCT unnest(sqlc.arg(ids)::bigint[])
ON CONFLICT DO NOTHING;
-- name: SetStructureName :exec
INSERT INTO structure_names (structure_id, name, state, resolved_at, source)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (structure_id) DO UPDATE SET
    name        = excluded.name,
    state       = excluded.state,
    resolved_at = excluded.resolved_at,
    source      = excluded.source;
-- name: ListStructureResolutions :many
SELECT structure_id
FROM structure_names
WHERE state = 'pending'
   OR (state = 'resolved' AND (resolved_at IS NULL OR resolved_at < sqlc.arg(resolved_cutoff)::timestamptz))
   OR (state = 'resolved' AND source != 'corp' AND NOT EXISTS (SELECT 1 FROM structure_context WHERE structure_context.structure_id = structure_names.structure_id))
   OR (state = 'missing' AND (resolved_at IS NULL OR resolved_at < sqlc.arg(missing_cutoff)::timestamptz))
ORDER BY CASE state WHEN 'pending' THEN 0 ELSE 1 END, structure_id
LIMIT sqlc.arg(resolution_limit)::bigint;

-- name: ListStructureProbes :many
-- Characters already refused for one structure within the window.
SELECT character_id
FROM structure_probes
WHERE structure_id = sqlc.arg(structure_id)::bigint
  AND asked_at >= sqlc.arg(since)::timestamptz;

-- name: RecordStructureProbe :exec
INSERT INTO structure_probes (structure_id, character_id, asked_at)
VALUES (sqlc.arg(structure_id)::bigint, sqlc.arg(character_id)::bigint, sqlc.arg(asked_at)::timestamptz)
ON CONFLICT (structure_id, character_id) DO UPDATE SET asked_at = EXCLUDED.asked_at;

-- name: ClearStructureProbes :exec
DELETE FROM structure_probes WHERE structure_id = sqlc.arg(structure_id)::bigint;

-- name: PruneStructureProbes :exec
DELETE FROM structure_probes WHERE asked_at < sqlc.arg(before)::timestamptz;

-- name: ListResolvedStructureNames :many
SELECT structure_id, name
FROM structure_names
WHERE state = 'resolved' AND name != ''
ORDER BY structure_id;

-- ---------------------------------------------------------------------
-- Structure context (schema 028): owner/system/type facts the
-- corporation structure snapshots report, persisted as the
-- snapshots are processed so the structure page renders from one
-- small row. A successful per-structure lookup writes the same
-- facts from its own payload, so structures no snapshot covers
-- still gain context. Both writers are ESI truth; the fresher
-- write wins. Names are NOT stored here (they live in
-- structure_names under provenance rules).
-- ---------------------------------------------------------------------
-- name: GetStructureContext :one
SELECT structure_id, owner_corporation_id, system_id, type_id, updated_at
FROM structure_context
WHERE structure_id = $1;
-- name: SetStructureContext :exec
INSERT INTO structure_context (structure_id, owner_corporation_id, system_id, type_id, updated_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (structure_id) DO UPDATE SET
    owner_corporation_id = excluded.owner_corporation_id,
    system_id            = excluded.system_id,
    type_id              = excluded.type_id,
    updated_at           = excluded.updated_at;

-- ---------------------------------------------------------------------
-- Planet names (schema 025): queued when a PI surface meets an
-- unresolved planet id, resolved in the background from the static
-- data (sde_celestials). 'resolved' rows
-- re-check after a long window (planet names never change);
-- 'missing' rows (404: not a planet) re-check after days;
-- 'pending' rows are always due.
-- ---------------------------------------------------------------------
-- name: GetPlanetName :one
SELECT planet_id, name, state, resolved_at
FROM planet_names
WHERE planet_id = $1;
-- name: UpsertPlanetSeen :exec
INSERT INTO planet_names (planet_id)
VALUES ($1)
ON CONFLICT DO NOTHING;
-- name: SetPlanetName :exec
INSERT INTO planet_names (planet_id, name, state, resolved_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (planet_id) DO UPDATE SET
    name        = excluded.name,
    state       = excluded.state,
    resolved_at = excluded.resolved_at;
-- name: ListPlanetResolutions :many
SELECT planet_id
FROM planet_names
WHERE state = 'pending'
   OR (state = 'resolved' AND (resolved_at IS NULL OR resolved_at < sqlc.arg(resolved_cutoff)::timestamptz))
   OR (state = 'missing' AND (resolved_at IS NULL OR resolved_at < sqlc.arg(missing_cutoff)::timestamptz))
ORDER BY CASE state WHEN 'pending' THEN 0 ELSE 1 END, planet_id
LIMIT sqlc.arg(resolution_limit)::bigint;

-- ---------------------------------------------------------------------
-- Public pilot records (schema 015): the queue behind /pilot/.
-- Pending rows are always due; ready rows re-check once their
-- fetched_at passes the stale cutoff; missing rows (ESI 404)
-- settle for good. The item details page enqueues type
-- descriptions the same way: a type_details row with no
-- fetched_at is a want.
-- ---------------------------------------------------------------------
-- name: GetPilotRecord :one
SELECT character_id, payload, state, fetched_at, priority
FROM pilot_records
WHERE character_id = $1;

-- Settled records for a set of pilots at once: a roster's
-- dossiers, read in one bounded pass.
-- name: ListPilotRecordsByIDs :many
SELECT character_id, payload, state, fetched_at
FROM pilot_records
WHERE character_id = ANY(sqlc.arg(character_ids)::bigint[])
  AND state = 'ready'
ORDER BY character_id
LIMIT sqlc.arg(max_rows)::bigint;
-- A want's priority is how close the record is to somebody (see
-- wantViewed and its fellows in worker_pagewants.go), and noted_at is
-- when it was last asked for. A want that is asked for again keeps
-- the closer of its priorities and takes the later time.
-- name: UpsertPilotWant :exec
INSERT INTO pilot_records (character_id, priority, noted_at)
VALUES ($1, sqlc.arg(priority), sqlc.arg(noted_at))
ON CONFLICT (character_id) DO UPDATE SET
    priority = GREATEST(pilot_records.priority, excluded.priority),
    noted_at = excluded.noted_at;
-- name: InsertPilotOrbitWant :exec
INSERT INTO pilot_records (character_id, priority, noted_at)
VALUES ($1, 1, sqlc.arg(noted_at))
ON CONFLICT DO NOTHING;
-- name: ListPilotRecordIDs :many
SELECT character_id
FROM pilot_records;
-- name: SetPilotRecord :exec
INSERT INTO pilot_records (character_id, payload, state, fetched_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (character_id) DO UPDATE SET
    payload    = excluded.payload,
    state      = excluded.state,
    fetched_at = excluded.fetched_at;
-- name: ListPilotDrains :many
-- Typing rows spend their slice highest learned rate first: the
-- share of recent guesses for the pilot that were opened, blended
-- with the assumed rate. Recency breaks ties; unknown pilots read
-- at the assumed rate, so a cold start drains newest first.
SELECT character_id
FROM (
    SELECT character_id, priority, noted_at, fetched_at, state,
        ROW_NUMBER() OVER (
            PARTITION BY (priority = sqlc.arg(typing_priority)::bigint)
            ORDER BY type_rate DESC NULLS LAST, noted_at DESC NULLS LAST
        ) AS typing_n
    FROM (
        SELECT pr.character_id, pr.priority, pr.noted_at, pr.fetched_at, pr.state,
            ((COUNT(tg.hit_at) + sqlc.arg(typing_assumed)::float8 * sqlc.arg(typing_weight)::float8)
                / (COUNT(tg.entity_id) + sqlc.arg(typing_weight)::float8)) AS type_rate
        FROM pilot_records pr
        LEFT JOIN typing_guesses tg
            ON tg.kind = 'pilot' AND tg.entity_id = pr.character_id
            AND tg.noted_at >= sqlc.arg(typing_since)::timestamptz
        WHERE pr.state = 'pending'
           OR (pr.state = 'ready' AND (pr.fetched_at IS NULL OR pr.fetched_at < sqlc.arg(stale_cutoff)::timestamptz))
        GROUP BY pr.character_id, pr.priority, pr.noted_at, pr.fetched_at, pr.state
    ) AS rated
) AS drains
WHERE priority != sqlc.arg(typing_priority)::bigint OR typing_n <= sqlc.arg(typing_limit)::bigint
ORDER BY CASE state WHEN 'pending' THEN 0 ELSE 1 END, priority DESC,
    CASE WHEN priority = sqlc.arg(typing_priority)::bigint THEN typing_n END ASC NULLS LAST,
    noted_at DESC NULLS LAST, fetched_at NULLS FIRST
LIMIT sqlc.arg(drain_limit)::bigint;

-- ---------------------------------------------------------------------
-- Public corporation & alliance records (schema 026): the queues
-- behind /corporation/ and /alliance/. Same posture as pilot
-- records: pending rows are always due, ready rows re-check past
-- the stale cutoff, missing rows settle for good.
-- ---------------------------------------------------------------------
-- name: GetCorporationRecord :one
SELECT corporation_id, payload, state, fetched_at, priority
FROM corporation_records
WHERE corporation_id = $1;
-- name: UpsertCorporationWant :exec
INSERT INTO corporation_records (corporation_id, priority, noted_at)
VALUES ($1, sqlc.arg(priority), sqlc.arg(noted_at))
ON CONFLICT (corporation_id) DO UPDATE SET
    priority = GREATEST(corporation_records.priority, excluded.priority),
    noted_at = excluded.noted_at;
-- name: UpsertCorporationWants :exec
-- Many corporation wants in one statement: a journal harvest
-- meets the same parties over and over, and noting each in its
-- own round trip is the N+1 the flush in name_harvest.go avoids.
INSERT INTO corporation_records (corporation_id, priority, noted_at)
SELECT unnest(sqlc.arg(corporation_ids)::bigint[]), sqlc.arg(priority)::bigint, sqlc.arg(noted_at)::timestamptz
ON CONFLICT (corporation_id) DO UPDATE SET
    priority = GREATEST(corporation_records.priority, excluded.priority),
    noted_at = excluded.noted_at;
-- name: SetCorporationRecord :exec
INSERT INTO corporation_records (corporation_id, payload, state, fetched_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (corporation_id) DO UPDATE SET
    payload    = excluded.payload,
    state      = excluded.state,
    fetched_at = excluded.fetched_at;
-- name: ListCorporationDrains :many
-- Typing rows spend their slice highest learned rate first (see
-- ListPilotDrains).
SELECT corporation_id
FROM (
    SELECT corporation_id, priority, noted_at, fetched_at, state,
        ROW_NUMBER() OVER (
            PARTITION BY (priority = sqlc.arg(typing_priority)::bigint)
            ORDER BY type_rate DESC NULLS LAST, noted_at DESC NULLS LAST
        ) AS typing_n
    FROM (
        SELECT cr.corporation_id, cr.priority, cr.noted_at, cr.fetched_at, cr.state,
            ((COUNT(tg.hit_at) + sqlc.arg(typing_assumed)::float8 * sqlc.arg(typing_weight)::float8)
                / (COUNT(tg.entity_id) + sqlc.arg(typing_weight)::float8)) AS type_rate
        FROM corporation_records cr
        LEFT JOIN typing_guesses tg
            ON tg.kind = 'corporation' AND tg.entity_id = cr.corporation_id
            AND tg.noted_at >= sqlc.arg(typing_since)::timestamptz
        WHERE cr.state = 'pending'
           OR (cr.state = 'ready' AND (cr.fetched_at IS NULL OR cr.fetched_at < sqlc.arg(stale_cutoff)::timestamptz))
        GROUP BY cr.corporation_id, cr.priority, cr.noted_at, cr.fetched_at, cr.state
    ) AS rated
) AS drains
WHERE priority != sqlc.arg(typing_priority)::bigint OR typing_n <= sqlc.arg(typing_limit)::bigint
ORDER BY CASE state WHEN 'pending' THEN 0 ELSE 1 END, priority DESC,
    CASE WHEN priority = sqlc.arg(typing_priority)::bigint THEN typing_n END ASC NULLS LAST,
    noted_at DESC NULLS LAST, fetched_at NULLS FIRST
LIMIT sqlc.arg(drain_limit)::bigint;
-- name: GetAllianceRecord :one
SELECT alliance_id, payload, state, fetched_at, priority
FROM alliance_records
WHERE alliance_id = $1;
-- name: UpsertAllianceWant :exec
INSERT INTO alliance_records (alliance_id, priority, noted_at)
VALUES ($1, sqlc.arg(priority), sqlc.arg(noted_at))
ON CONFLICT (alliance_id) DO UPDATE SET
    priority = GREATEST(alliance_records.priority, excluded.priority),
    noted_at = excluded.noted_at;
-- name: UpsertAllianceWants :exec
-- Many alliance wants in one statement: the alliance half of
-- UpsertCorporationWants (see above).
INSERT INTO alliance_records (alliance_id, priority, noted_at)
SELECT unnest(sqlc.arg(alliance_ids)::bigint[]), sqlc.arg(priority)::bigint, sqlc.arg(noted_at)::timestamptz
ON CONFLICT (alliance_id) DO UPDATE SET
    priority = GREATEST(alliance_records.priority, excluded.priority),
    noted_at = excluded.noted_at;
-- name: SetAllianceRecord :exec
INSERT INTO alliance_records (alliance_id, payload, state, fetched_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (alliance_id) DO UPDATE SET
    payload    = excluded.payload,
    state      = excluded.state,
    fetched_at = excluded.fetched_at;
-- name: ListAllianceDrains :many
-- Typing rows spend their slice highest learned rate first (see
-- ListPilotDrains).
SELECT alliance_id
FROM (
    SELECT alliance_id, priority, noted_at, fetched_at, state,
        ROW_NUMBER() OVER (
            PARTITION BY (priority = sqlc.arg(typing_priority)::bigint)
            ORDER BY type_rate DESC NULLS LAST, noted_at DESC NULLS LAST
        ) AS typing_n
    FROM (
        SELECT ar.alliance_id, ar.priority, ar.noted_at, ar.fetched_at, ar.state,
            ((COUNT(tg.hit_at) + sqlc.arg(typing_assumed)::float8 * sqlc.arg(typing_weight)::float8)
                / (COUNT(tg.entity_id) + sqlc.arg(typing_weight)::float8)) AS type_rate
        FROM alliance_records ar
        LEFT JOIN typing_guesses tg
            ON tg.kind = 'alliance' AND tg.entity_id = ar.alliance_id
            AND tg.noted_at >= sqlc.arg(typing_since)::timestamptz
        WHERE ar.state = 'pending'
           OR (ar.state = 'ready' AND (ar.fetched_at IS NULL OR ar.fetched_at < sqlc.arg(stale_cutoff)::timestamptz))
        GROUP BY ar.alliance_id, ar.priority, ar.noted_at, ar.fetched_at, ar.state
    ) AS rated
) AS drains
WHERE priority != sqlc.arg(typing_priority)::bigint OR typing_n <= sqlc.arg(typing_limit)::bigint
ORDER BY CASE state WHEN 'pending' THEN 0 ELSE 1 END, priority DESC,
    CASE WHEN priority = sqlc.arg(typing_priority)::bigint THEN typing_n END ASC NULLS LAST,
    noted_at DESC NULLS LAST, fetched_at NULLS FIRST
LIMIT sqlc.arg(drain_limit)::bigint;

-- Pilot name-resolution wants (schema 022): a topbar search for
-- a pilot name no local tier knows notes the name once; the
-- worker resolves due rows through ESI's public name lookup.
-- 'missing' and 'ready' are settled states; 'error' rows wait
-- for next_try_at so a failing lookup is not re-asked per search.
-- name: GetPilotNameWant :one
SELECT normalized_name, display_name, state, character_id, requested_at, resolved_at, next_try_at, attempts
FROM pilot_name_wants
WHERE normalized_name = $1;
-- name: UpsertPilotNameWant :exec
INSERT INTO pilot_name_wants (normalized_name, display_name, state, requested_at)
VALUES ($1, $2, 'pending', $3)
ON CONFLICT DO NOTHING;
-- name: ListDuePilotNameWants :many
SELECT normalized_name, display_name, state, character_id, requested_at, resolved_at, next_try_at, attempts
FROM pilot_name_wants
WHERE (state = 'pending' OR state = 'error')
  AND (next_try_at IS NULL OR next_try_at <= sqlc.arg(now)::timestamptz)
ORDER BY requested_at
LIMIT sqlc.arg(lim)::bigint;
-- name: SetPilotNameWantReady :exec
UPDATE pilot_name_wants
SET state = 'ready', character_id = $1, resolved_at = $2, next_try_at = NULL
WHERE normalized_name = $3;
-- name: SetPilotNameWantMissing :exec
UPDATE pilot_name_wants
SET state = 'missing', resolved_at = $1, next_try_at = NULL
WHERE normalized_name = $2;
-- name: SetPilotNameWantError :exec
UPDATE pilot_name_wants
SET state = 'error', attempts = attempts + 1, resolved_at = $1, next_try_at = $2
WHERE normalized_name = $3;
-- Region stats (schema 031): worker-written per-(region,
-- type) book statistics. A completed sweep replaces a region's
-- rows inside one transaction: delete the region, then upsert
-- the fresh measures type by type. The daily table keeps one
-- snapshot row per (region, type, day) for trend work.
-- name: DeleteMarketRegionStatsByRegion :exec
DELETE FROM market_region_stats
WHERE region_id = $1;
-- name: UpsertMarketRegionStat :exec
INSERT INTO market_region_stats (region_id, type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, avg_daily_volume, updated_at, swept_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (region_id, type_id) DO UPDATE SET
    best_sell    = excluded.best_sell,
    best_buy     = excluded.best_buy,
    sell_orders  = excluded.sell_orders,
    buy_orders   = excluded.buy_orders,
    sell_volume  = excluded.sell_volume,
    buy_volume   = excluded.buy_volume,
    avg_daily_volume = excluded.avg_daily_volume,
    updated_at   = excluded.updated_at,
    swept_at     = excluded.swept_at;
-- name: UpsertMarketRegionSweep :exec
-- Records a completed sweep of a region (schema 198): every type in
-- the region's book was fetched then, changed or not. The stats
-- readers below return the later of this and the row's own swept_at.
INSERT INTO market_region_sweeps (region_id, swept_at)
VALUES (sqlc.arg(region_id), sqlc.arg(swept_at))
ON CONFLICT (region_id) DO UPDATE SET swept_at = GREATEST(market_region_sweeps.swept_at, excluded.swept_at);
-- name: GetMarketRegionStat :one
SELECT s.region_id, s.type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, avg_daily_volume,
       volatility_30d, history_days, avg_daily_volume_30d,
       sell_spark_30d, sell_low_30d, sell_high_30d, sell_mean_30d, CAST(GREATEST(s.swept_at, w.swept_at) AS timestamptz) AS swept_at,
       sell_median_7d, sell_median_30d, mover_hold_days,
       isk_traded_7d, avg_orders_7d, avg_vol_7d, avg_vol_30d,
       isk_move_7d, daily_spread_profit, spread_pct, spread_widened, confirmed_hubs,
       traded_avg_30d, traded_avg_prev7d, worth,
       sell_far, buy_far, sell_expect_lo, sell_expect_hi, buy_expect_lo, buy_expect_hi, traded_avg_7d, ma_trend_pct
FROM market_region_stats s
LEFT JOIN market_region_sweeps w ON w.region_id = s.region_id
WHERE s.region_id = $1 AND s.type_id = $2;
-- name: ListMarketRegionStatsByType :many
SELECT s.region_id, s.type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, avg_daily_volume,
       volatility_30d, history_days, avg_daily_volume_30d,
       sell_spark_30d, sell_low_30d, sell_high_30d, sell_mean_30d, CAST(GREATEST(s.swept_at, w.swept_at) AS timestamptz) AS swept_at,
       sell_median_7d, sell_median_30d, mover_hold_days,
       isk_traded_7d, avg_orders_7d, avg_vol_7d, avg_vol_30d,
       isk_move_7d, daily_spread_profit, spread_pct, spread_widened, confirmed_hubs,
       traded_avg_30d, traded_avg_prev7d, worth,
       sell_far, buy_far, sell_expect_lo, sell_expect_hi, buy_expect_lo, buy_expect_hi, traded_avg_7d, ma_trend_pct
FROM market_region_stats s
LEFT JOIN market_region_sweeps w ON w.region_id = s.region_id
WHERE s.type_id = $1
ORDER BY s.region_id;
-- Fallback stats (schema 054): the Fuzzwork aggregate mirror.
-- One wholesale replacement per orderset inside one
-- transaction (delete, then insert), the guide-prices pattern;
-- readers pick between this table and market_region_stats at
-- read time and never see a half-written snapshot.
-- name: DeleteMarketStatsFallback :exec
DELETE FROM market_stats_fallback;
-- name: InsertMarketStatsFallback :exec
INSERT INTO market_stats_fallback (region_id, type_id, median_sell, fivepct_sell, median_buy, fivepct_buy, sell_orders, buy_orders, sell_volume, buy_volume, source, orderset_id, source_asof, fetched_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);
-- name: GetMarketStatsFallback :one
SELECT region_id, type_id, median_sell, fivepct_sell, median_buy, fivepct_buy, sell_orders, buy_orders, sell_volume, buy_volume, source, orderset_id, source_asof, fetched_at,
       wavg_sell, min_sell, max_sell, stddev_sell, wavg_buy, min_buy, max_buy, stddev_buy
FROM market_stats_fallback
WHERE region_id = $1 AND type_id = $2;
-- name: ListMarketStatsFallbackForTypes :many
SELECT region_id, type_id, median_sell, fivepct_sell, median_buy, fivepct_buy, sell_orders, buy_orders, sell_volume, buy_volume, source, orderset_id, source_asof, fetched_at,
       wavg_sell, min_sell, max_sell, stddev_sell, wavg_buy, min_buy, max_buy, stddev_buy
FROM market_stats_fallback
WHERE region_id = $1 AND type_id = ANY($2::bigint[])
ORDER BY type_id;

-- name: ListStatPackFallbackStats :many
SELECT region_id, type_id, median_sell, fivepct_sell, median_buy, fivepct_buy, sell_orders, buy_orders, sell_volume, buy_volume, source, orderset_id, source_asof, fetched_at,
       wavg_sell, min_sell, max_sell, stddev_sell, wavg_buy, min_buy, max_buy, stddev_buy
FROM market_stats_fallback;
-- name: GetMarketStatsFallbackMeta :one
SELECT id, orderset_id, fetched_at, row_count FROM market_stats_fallback_meta
WHERE id = 1;
-- name: UpsertMarketStatsFallbackMeta :exec
INSERT INTO market_stats_fallback_meta (id, orderset_id, fetched_at, row_count)
VALUES (1, $1, $2, $3)
ON CONFLICT (id) DO UPDATE SET
    orderset_id = excluded.orderset_id,
    fetched_at  = excluded.fetched_at,
    row_count   = excluded.row_count;
-- name: ListMarketRegionStatsByRegion :many
SELECT s.region_id, s.type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, avg_daily_volume,
       volatility_30d, history_days, avg_daily_volume_30d,
       sell_spark_30d, sell_low_30d, sell_high_30d, sell_mean_30d, CAST(GREATEST(s.swept_at, w.swept_at) AS timestamptz) AS swept_at,
       sell_median_7d, sell_median_30d, mover_hold_days,
       isk_traded_7d, avg_orders_7d, avg_vol_7d, avg_vol_30d,
       isk_move_7d, daily_spread_profit, spread_pct, spread_widened, confirmed_hubs,
       traded_avg_30d, traded_avg_prev7d, worth,
       sell_far, buy_far, sell_expect_lo, sell_expect_hi, buy_expect_lo, buy_expect_hi, traded_avg_7d, ma_trend_pct
FROM market_region_stats s
LEFT JOIN market_region_sweeps w ON w.region_id = s.region_id
WHERE s.region_id = $1
ORDER BY s.type_id;
-- name: ListMarketRegionStatsForTypes :many
SELECT s.region_id, s.type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, avg_daily_volume,
       volatility_30d, history_days, avg_daily_volume_30d,
       sell_spark_30d, sell_low_30d, sell_high_30d, sell_mean_30d, CAST(GREATEST(s.swept_at, w.swept_at) AS timestamptz) AS swept_at,
       sell_median_7d, sell_median_30d, mover_hold_days,
       isk_traded_7d, avg_orders_7d, avg_vol_7d, avg_vol_30d,
       isk_move_7d, daily_spread_profit, spread_pct, spread_widened, confirmed_hubs,
       traded_avg_30d, traded_avg_prev7d, worth,
       sell_far, buy_far, sell_expect_lo, sell_expect_hi, buy_expect_lo, buy_expect_hi, traded_avg_7d, ma_trend_pct
FROM market_region_stats s
LEFT JOIN market_region_sweeps w ON w.region_id = s.region_id
WHERE s.region_id = $1 AND s.type_id = ANY($2::bigint[]);
-- Swept region stats for the in-memory stat pack snapshot
-- (market_stat_pack.go), for the regions it holds: loaded once at
-- startup and kept resident.
-- name: ListStatPackRegionStats :many
SELECT s.region_id, s.type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at, avg_daily_volume,
       volatility_30d, history_days, avg_daily_volume_30d,
       sell_spark_30d, sell_low_30d, sell_high_30d, sell_mean_30d, CAST(GREATEST(s.swept_at, w.swept_at) AS timestamptz) AS swept_at,
       sell_median_7d, sell_median_30d, mover_hold_days,
       isk_traded_7d, avg_orders_7d, avg_vol_7d, avg_vol_30d,
       isk_move_7d, daily_spread_profit, spread_pct, spread_widened, confirmed_hubs,
       traded_avg_30d, traded_avg_prev7d, worth,
       sell_far, buy_far, sell_expect_lo, sell_expect_hi, buy_expect_lo, buy_expect_hi, traded_avg_7d, ma_trend_pct
FROM market_region_stats s
LEFT JOIN market_region_sweeps w ON w.region_id = s.region_id
WHERE s.region_id = ANY($1::bigint[]);
-- name: ListMarketRegionAvgVolumes :many
-- The sold-per-day figure each of a region's stats rows carries:
-- kept current at history ingest (RefreshMarketRegionStatAvgVolume),
-- so the sweep reads it instead of recomputing it from the whole
-- history table.
SELECT type_id, avg_daily_volume FROM market_region_stats WHERE region_id = $1;
-- name: ListMarketAnchorFigures :many
-- The stored figures a sweep anchors its book trim on (bookAnchor in
-- market_book.go): the 7-day traded figures the activity floors judge.
-- Read once per sweep, before the write, for the types it writes: from
-- the region itself and from the Universe region.
SELECT type_id, isk_traded_7d, avg_orders_7d, avg_vol_7d
FROM market_region_stats
WHERE region_id = sqlc.arg(region_id) AND type_id = ANY(sqlc.arg(type_ids)::bigint[]);
-- name: ListMarketAvgDailyVolumesForTypes :many
-- The sold-per-day figure for types a region's book has just gained:
-- the mean recorded daily volume over the seven calendar days
-- ending on the type's newest recorded day, read by key per type.
-- Types with no recorded history have no row and read as 0.
SELECT h.type_id AS type_id, CAST(AVG(h.volume) AS DOUBLE PRECISION) AS avg_daily_volume
FROM market_history h
JOIN (
    SELECT m.type_id, to_char(MAX(m.date)::date - INTERVAL '6 days', 'YYYY-MM-DD') AS window_start
    FROM market_history m
    WHERE m.region_id = sqlc.arg(region_id) AND m.type_id = ANY(sqlc.arg(type_ids)::bigint[])
    GROUP BY m.type_id
) w ON w.type_id = h.type_id
WHERE h.region_id = sqlc.arg(region_id) AND h.type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND h.date >= w.window_start
GROUP BY h.type_id;
-- name: PruneMarketRegionStatsDaily :exec
-- Drops one region's daily stat rows older than the kept window
-- (day is YYYY-MM-DD text, so text order is date order); the
-- (region_id, day) index serves it.
DELETE FROM market_region_stats_daily
WHERE region_id = sqlc.arg(region_id) AND day < sqlc.arg(before)::text;
-- name: UpsertMarketRegionStatDaily :exec
INSERT INTO market_region_stats_daily (region_id, type_id, day, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, mark)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (region_id, type_id, day) DO UPDATE SET
    mark         = excluded.mark,
    best_sell    = excluded.best_sell,
    best_buy     = excluded.best_buy,
    sell_orders  = excluded.sell_orders,
    buy_orders   = excluded.buy_orders,
    sell_volume  = excluded.sell_volume,
    buy_volume   = excluded.buy_volume;
-- name: ListMarketRegionStatsDaily :many
SELECT region_id, type_id, day, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume
FROM market_region_stats_daily
WHERE region_id = $1 AND type_id = $2
ORDER BY day;
-- name: ListMarketValueSparks :many
-- The stored 30-day lines of the estimated value (daily Mark closes,
-- market_value_moves) for the types a page lists, in one region: one
-- bounded read per region for a whole table's hover cards.
SELECT type_id, spark_30d, low_30d, high_30d, mean_30d
FROM market_value_moves
WHERE region_id = sqlc.arg(region_id) AND type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND spark_30d <> '';

-- name: RefreshMarketStatPackTrends :execrows
-- The stat pack's trend and mover figures (schemas 101, 188, 189),
-- derived for one region inside the sweep's own transaction, right
-- after today's daily rows land.
--
--   * history_days counts the item's stored history days.
--   * spread_pct and spread_widened are stored so Trends and Market
--     Movers never compute them at page load.
--   * The figures from market history (traded medians, mover change
--     and hold days, ISK traded, volumes, mover score, ISK move, daily
--     spread profit) are not set here: the sweep sets them next in the
--     same transaction, from the in-memory history
--     (SetMarketRegionStatHistoryFigures) or, on a low-RAM install,
--     from the table (RefreshMarketRegionStatAvgVolumes).
--
-- type_ids narrows it to the items a sweep wrote; empty means all.
WITH spread30 AS (
    SELECT dd.type_id,
           PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY (dd.best_sell - dd.best_buy) / dd.best_buy * 100.0)
               FILTER (WHERE dd.best_buy > 0 AND dd.best_sell > dd.best_buy)::double precision AS spread_median_30d
    FROM market_region_stats_daily dd
    WHERE dd.region_id = sqlc.arg(region_id)
      AND dd.day >= to_char(sqlc.arg(today)::date - 29, 'YYYY-MM-DD')
      AND dd.day <= to_char(sqlc.arg(today)::date, 'YYYY-MM-DD')
      AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR dd.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
    GROUP BY dd.type_id
)
UPDATE market_region_stats s SET
    history_days         = t.days,
    -- The book spread is the gap between the hub's best orders (the
    -- engine's ask_best and bid_best); widened against the 30-day
    -- median of the daily best-order gap.
    -- A joke bid under a tenth of the value (pricing.DegenerateBidRatio)
    -- is no buyer: no spread percentage is stored for it, so no page
    -- shows an exploded figure; the change feed reports the empty buy
    -- side instead.
    spread_pct           = CASE WHEN t.bid_best > 0 AND t.ask_best > t.bid_best
                                 AND t.bid_best >= 0.1 * COALESCE(NULLIF(t.mark, 0), t.ask_best)
                                THEN (t.ask_best - t.bid_best) / t.bid_best * 100.0 END,
    spread_widened       = (t.bid_best > 0 AND t.ask_best > t.bid_best
                            AND t.bid_best >= 0.1 * COALESCE(NULLIF(t.mark, 0), t.ask_best)
                            AND ((t.ask_best - t.bid_best) / t.bid_best * 100.0) >= 10.0
                            AND COALESCE(t.base_spread, 0) > 0
                            AND ((t.ask_best - t.bid_best) / t.bid_best * 100.0) >= 2.0 * t.base_spread)
FROM (
    SELECT r.type_id,
           sp30.spread_median_30d AS base_spread,
           COALESCE(ip.ask_best, 0)::double precision AS ask_best, COALESCE(ip.bid_best, 0)::double precision AS bid_best,
           COALESCE(ip.mark, 0)::double precision AS mark,
           COALESCE(v.days, 0) AS days
    FROM market_region_stats r
    LEFT JOIN spread30 sp30 ON sp30.type_id = r.type_id
    LEFT JOIN market_item_prices ip ON ip.region_id = r.region_id AND ip.type_id = r.type_id
    LEFT JOIN (
        -- Days of our own book record in the last 30 (volatility is
        -- written at history ingest from traded prices, schema 220).
        SELECT dd.type_id, COUNT(*) AS days
        FROM market_region_stats_daily dd
        WHERE dd.region_id = sqlc.arg(region_id)
          AND dd.day > to_char(sqlc.arg(today)::date - 30, 'YYYY-MM-DD')
          AND (dd.mark > 0 OR dd.best_sell > 0)
          AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR dd.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
        GROUP BY dd.type_id
    ) v ON v.type_id = r.type_id
    WHERE r.region_id = sqlc.arg(region_id)
      AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR r.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
) t
WHERE s.region_id = sqlc.arg(region_id) AND s.type_id = t.type_id;

-- name: RefreshMarketHubConfirmation :execrows
-- Updates confirmed_hubs across the trade hub regions for the swept
-- types: how many other hub regions show a move of at least 5% in the
-- same direction (the 7-day moving average against the 30-day, schema 220) with recorded trade activity, its sell side not
-- flagged far (schema 204). Only rows whose count changes are written. A row a hub's sweep store holds is skipped
-- (SKIP LOCKED) and set by the next refresh, so the refresh never
-- waits on a store and the two cannot deadlock.
WITH c AS (
    SELECT type_id,
           COUNT(*) FILTER (WHERE (sell_far & 1) = 0 AND isk_traded_7d > 0 AND ma_trend_pct >= 5.0)::bigint AS up_hubs,
           COUNT(*) FILTER (WHERE (sell_far & 1) = 0 AND isk_traded_7d > 0 AND ma_trend_pct <= -5.0)::bigint AS down_hubs
    FROM market_region_stats
    WHERE region_id = ANY(sqlc.arg(hub_regions)::bigint[])
      AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR type_id = ANY(sqlc.arg(type_ids)::bigint[]))
    GROUP BY type_id
), t AS (
    SELECT s.region_id, s.type_id, v.confirmed
    FROM market_region_stats s
    JOIN c ON c.type_id = s.type_id
    CROSS JOIN LATERAL (SELECT CASE
        WHEN s.ma_trend_pct > 0 THEN
            GREATEST(0, c.up_hubs - CASE WHEN (s.sell_far & 1) = 0 AND s.isk_traded_7d > 0 AND s.ma_trend_pct >= 5.0 THEN 1 ELSE 0 END)
        WHEN s.ma_trend_pct < 0 THEN
            GREATEST(0, c.down_hubs - CASE WHEN (s.sell_far & 1) = 0 AND s.isk_traded_7d > 0 AND s.ma_trend_pct <= -5.0 THEN 1 ELSE 0 END)
        ELSE 0
    END::bigint AS confirmed) v
    WHERE s.region_id = ANY(sqlc.arg(hub_regions)::bigint[])
      AND s.confirmed_hubs IS DISTINCT FROM v.confirmed
    FOR UPDATE OF s SKIP LOCKED
)
UPDATE market_region_stats s
SET confirmed_hubs = t.confirmed
FROM t
WHERE s.region_id = t.region_id AND s.type_id = t.type_id;

-- ---------------------------------------------------------------------
-- Station stats (schema 032): per-(station, type) book
-- statistics written by the same whole-region sweeps as the
-- region stats above. A completed sweep replaces the region's
-- station rows inside the sweep transaction: delete the region,
-- then upsert the fresh measures station by station. The
-- spread scanner page reads only these rows.
-- ---------------------------------------------------------------------
-- name: DeleteMarketStationStatsByRegion :exec
DELETE FROM market_station_stats
WHERE region_id = $1;
-- name: UpsertMarketStationStat :exec
INSERT INTO market_station_stats (location_id, region_id, type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (location_id, type_id) DO UPDATE SET
    region_id    = excluded.region_id,
    best_sell    = excluded.best_sell,
    best_buy     = excluded.best_buy,
    sell_orders  = excluded.sell_orders,
    buy_orders   = excluded.buy_orders,
    sell_volume  = excluded.sell_volume,
    buy_volume   = excluded.buy_volume,
    updated_at   = excluded.updated_at;
-- name: ListMarketStationStatsByRegion :many
SELECT location_id, region_id, type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at
FROM market_station_stats
WHERE region_id = $1
ORDER BY location_id, type_id;
-- name: GetMarketStationStat :one
SELECT location_id, region_id, type_id, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, updated_at
FROM market_station_stats
WHERE location_id = $1 AND type_id = $2;
-- One station's current best sell for each type asked about:
-- the appraisal tool's sell list prices 0.01 under it.
-- name: ListMarketStationBestsByTypes :many
SELECT type_id, best_sell
FROM market_station_stats
WHERE location_id = $1 AND type_id = ANY($2::bigint[])
ORDER BY type_id;

-- Station heat (schema 120): the trailing 12 hour count of times
-- the best price at a station was beaten, per item and side,
-- restated by every sweep of the region. The My Orders page reads
-- the rows for its orders' stations in one bounded read; a pair
-- with no row had no beats in the window.
-- name: ListMarketStationHeatByLocations :many
SELECT location_id, region_id, type_id, is_buy_order, beats_12h, computed_at
FROM market_station_heat
WHERE location_id = ANY($1::bigint[])
ORDER BY location_id, type_id, is_buy_order;
-- name: ListScannerOpportunities :many
-- The spread scanner's opportunities, computed and ranked in SQL:
-- one bounded read of at most scannerRowCap rows instead of
-- pulling every stored station row for the region into Go.
-- Station trading buys at the station's best buy (a buy order one
-- tick over it) and sells at its best sell (a sell order one tick
-- under it), so the spread is best buy to best sell at the station.
-- Guards keep that honest at station grain, where two lone orders
-- can make any gap: three or more orders a side; the best buy under
-- the best sell; the engine's long-shot cross-check when the region
-- has a value (a best sell more than ten times the value, or a best
-- buy under a tenth of it, pricing.DegenerateBidRatio, is a price
-- nobody pays); a best buy no higher than what the item sells for
-- (the engine's SellRef), which blocks the high buy order bait (a buy
-- order placed to lure sellers); and neither side of the region
-- flagged with its best order far from its anchor (schema 204).
-- Then the spread
-- floor, the daily-volume floor, and the tradeable size as the least
-- of what trades, what sellers hold, and what buyers want. The rank
-- is gross; the page re-ranks net of the viewer's fees on the same
-- two prices.
-- With hub_station_id set (Hub Station Only), only the hub station's
-- rows are read and their prices are the engine's hub-scoped bests
-- (market_item_prices ask_best / bid_best: sells at the hub station,
-- buys whose range reaches it, pricing.InHubScope), the buy side sized
-- by the units near that best (bid_near_vol): a station row's own best
-- buy misses the ranged buys that reach it.
SELECT type_id, location_id, best_sell, best_buy, sell_volume, buy_volume, daily_volume
FROM (
    SELECT ss.type_id, ss.location_id,
           (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.ask_best, 0) ELSE ss.best_sell END)::double precision AS best_sell,
           (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END)::double precision AS best_buy,
           ss.sell_volume,
           (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_near_vol, 0) ELSE ss.buy_volume END)::bigint AS buy_volume,
           COALESCE(rs.avg_daily_volume, 0) AS daily_volume,
           ((CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.ask_best, 0) ELSE ss.best_sell END) - (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END)) * LEAST(COALESCE(rs.avg_daily_volume, 0), ss.sell_volume::double precision, (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_near_vol, 0) ELSE ss.buy_volume END)::double precision) AS profit
    FROM market_station_stats ss
    LEFT JOIN market_region_stats rs ON rs.region_id = ss.region_id AND rs.type_id = ss.type_id
    LEFT JOIN market_item_prices p ON p.region_id = ss.region_id AND p.type_id = ss.type_id
    WHERE ss.region_id = $1
      AND (sqlc.arg(hub_station_id)::bigint <= 0 OR ss.location_id = sqlc.arg(hub_station_id)::bigint)
      AND (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END) > 0
      AND (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.ask_best, 0) ELSE ss.best_sell END) > (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END)
      AND ss.sell_orders >= 3
      AND (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN GREATEST(ss.buy_orders, COALESCE(p.bid_near_orders, 0)) ELSE ss.buy_orders END) >= 3
      AND ((CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.ask_best, 0) ELSE ss.best_sell END) - (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END)) / (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END) * 100 >= sqlc.arg(min_spread)
      AND COALESCE(rs.avg_daily_volume, 0) >= sqlc.arg(min_volume)::bigint
      AND (sqlc.arg(min_isk)::double precision <= 0 OR COALESCE(rs.isk_traded_7d, 0) >= sqlc.arg(min_isk)::double precision)
      AND LEAST(COALESCE(rs.avg_daily_volume, 0), ss.sell_volume::double precision, (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_near_vol, 0) ELSE ss.buy_volume END)::double precision) > 0
      AND (COALESCE(p.mark, 0) <= 0 OR (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.ask_best, 0) ELSE ss.best_sell END) <= p.mark * 10)
      AND (COALESCE(p.mark, 0) <= 0 OR (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END) >= 0.1 * p.mark)
      AND (COALESCE(p.sell, 0) <= 0 OR (CASE WHEN sqlc.arg(hub_station_id)::bigint > 0 THEN COALESCE(p.bid_best, 0) ELSE ss.best_buy END) <= p.sell)
      AND (COALESCE(rs.sell_far, 0) & 2) = 0
      AND (COALESCE(rs.buy_far, 0) & 2) = 0
      AND (p.type_id IS NULL OR (
          p.sell_near_orders >= 2 AND p.buy_near_orders >= 2
          AND p.sell_trust >= 0.25 AND p.buy_trust >= 0.25
          AND (p.sell <= 0 OR ABS(p.raw_best_sell - p.sell) / p.sell <= 0.25)
          AND (p.buy <= 0 OR ABS(p.raw_best_buy - p.buy) / p.buy <= 0.25)
      ))
) ranked
ORDER BY profit DESC, type_id, location_id
LIMIT sqlc.arg(row_cap)::bigint;
-- name: GetMarketStationStatsStamp :one
-- The freshest station-stat write for a region: the scanner
-- page's "prices as of" stamp without pulling the rows.
SELECT MAX(updated_at) AS stamp, COUNT(*) AS row_count
FROM market_station_stats WHERE region_id = $1;
-- name: GetMarketRegionStatsStamp :one
-- The freshest region-stat write for a region: the tradefinder
-- page's "figures last gathered" stamp without pulling rows.
SELECT MAX(updated_at) AS stamp, COUNT(*) AS row_count
FROM market_region_stats WHERE region_id = $1;
-- name: ListTradefinderRoutes :many
-- The tradefinder's routes, computed and ranked in SQL: one
-- bounded read of at most tradefinderRowCap rows. A route buys
-- from the origin hub's best sell order and sells in the
-- destination either listed at its hub's best sell (instant = 0)
-- or instantly into its hub's best buy (instant = 1): the engine's
-- best orders (market_item_prices ask_best, bid_best), the same
-- orders the page's book walks read; the blended references only
-- guard against joke books. Fresh figures on both
-- sides (3-day rule), margin above zero and over the margin-%
-- floor, long-shot routes (destination over ten times the origin)
-- only on opt-in, the destination passing the shared activity
-- floors (floor_isk ISK traded and floor_trades trades a day over
-- 7 days) and the sold-per-day floor, and the movable size as the
-- lesser of what the destination sells a day and the stock on sale
-- in the origin, and neither price from a side flagged with its best
-- order far from its anchor (schema 204). Each endpoint resolves per type: the endpoint
-- region's own row, or -- where the region carries no row for the
-- type -- the type's row on ESI's global market (global_region),
-- which is that type's own book (PLEX trades there, not in any
-- hub). A region row always wins over the global row, and the
-- serving row's own updated_at is what the freshness rule judges.
-- The rank is gross; the page re-ranks net of fees on the same
-- two prices.
SELECT o.type_id,
       op.ask_best AS origin_price,
       (CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END)::double precision AS dest_price,
       d.avg_daily_volume AS dest_daily_volume,
       o.sell_volume AS origin_sell_volume
FROM market_region_stats o
JOIN market_region_stats d
  ON d.type_id = o.type_id
 AND d.region_id IN (sqlc.arg(dest_region), sqlc.arg(global_region))
 AND (d.region_id = sqlc.arg(dest_region)
      OR NOT EXISTS (SELECT 1 FROM market_region_stats dd
                     WHERE dd.region_id = sqlc.arg(dest_region) AND dd.type_id = o.type_id))
JOIN market_item_prices op ON op.region_id = o.region_id AND op.type_id = o.type_id
JOIN market_item_prices dp ON dp.region_id = d.region_id AND dp.type_id = d.type_id
WHERE o.region_id IN (sqlc.arg(origin_region), sqlc.arg(global_region))
  AND (o.region_id = sqlc.arg(origin_region)
       OR NOT EXISTS (SELECT 1 FROM market_region_stats oo
                      WHERE oo.region_id = sqlc.arg(origin_region) AND oo.type_id = o.type_id))
  AND op.ask_best > 0 AND (CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) > op.ask_best
  AND (o.sell_far & 2) = 0
  AND ((CASE WHEN sqlc.arg(instant)::bigint = 1 THEN d.buy_far ELSE d.sell_far END) & 2) = 0
  AND (op.type_id IS NULL OR (op.sell_near_orders >= 2 AND op.sell_trust >= 0.25 AND (op.sell <= 0 OR ABS(op.raw_best_sell - op.sell) / op.sell <= 0.25)))
  AND (dp.type_id IS NULL OR (CASE WHEN sqlc.arg(instant)::bigint = 1
        THEN dp.buy_near_orders >= 2 AND dp.buy_trust >= 0.25 AND (dp.buy <= 0 OR ABS(dp.raw_best_buy - dp.buy) / dp.buy <= 0.25)
        ELSE dp.sell_near_orders >= 2 AND dp.sell_trust >= 0.25 AND (dp.sell <= 0 OR ABS(dp.raw_best_sell - dp.sell) / dp.sell <= 0.25) END))
  AND (sqlc.arg(include_lowball)::bigint = 1 OR (CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) <= op.ask_best * 10)
  AND ((CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) - op.ask_best) / op.ask_best * 100 >= sqlc.arg(min_margin)
  AND d.avg_daily_volume >= sqlc.arg(min_volume)::bigint
  AND (sqlc.arg(min_isk)::double precision <= 0 OR d.isk_traded_7d >= sqlc.arg(min_isk)::double precision)
  AND d.isk_traded_7d >= sqlc.arg(floor_isk)::double precision
  AND d.avg_orders_7d >= sqlc.arg(floor_trades)::double precision
  AND LEAST(d.avg_daily_volume, o.sell_volume::double precision) > 0
  AND o.updated_at >= sqlc.arg(cutoff) AND d.updated_at >= sqlc.arg(cutoff)
ORDER BY ((CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) - op.ask_best) * LEAST(d.avg_daily_volume, o.sell_volume::double precision) DESC, o.type_id
LIMIT sqlc.arg(row_cap)::bigint;
-- name: ListTradefinderPendingRoutes :many
-- Routes that pass every price rule but have no sold-per-day
-- figure at the destination yet (no recorded history there, so no
-- activity floors to pass either): the tradefinder lists them apart
-- and queues their history, ranked by margin times the origin's
-- stock on sale as a rough potential. Prices and endpoint rows
-- resolve exactly as in ListTradefinderRoutes.
SELECT o.type_id,
       op.ask_best AS origin_price,
       (CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END)::double precision AS dest_price
FROM market_region_stats o
JOIN market_region_stats d
  ON d.type_id = o.type_id
 AND d.region_id IN (sqlc.arg(dest_region), sqlc.arg(global_region))
 AND (d.region_id = sqlc.arg(dest_region)
      OR NOT EXISTS (SELECT 1 FROM market_region_stats dd
                     WHERE dd.region_id = sqlc.arg(dest_region) AND dd.type_id = o.type_id))
JOIN market_item_prices op ON op.region_id = o.region_id AND op.type_id = o.type_id
JOIN market_item_prices dp ON dp.region_id = d.region_id AND dp.type_id = d.type_id
WHERE o.region_id IN (sqlc.arg(origin_region), sqlc.arg(global_region))
  AND (o.region_id = sqlc.arg(origin_region)
       OR NOT EXISTS (SELECT 1 FROM market_region_stats oo
                      WHERE oo.region_id = sqlc.arg(origin_region) AND oo.type_id = o.type_id))
  AND op.ask_best > 0 AND (CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) > op.ask_best
  AND (o.sell_far & 2) = 0
  AND ((CASE WHEN sqlc.arg(instant)::bigint = 1 THEN d.buy_far ELSE d.sell_far END) & 2) = 0
  AND (op.type_id IS NULL OR (op.sell_near_orders >= 2 AND op.sell_trust >= 0.25 AND (op.sell <= 0 OR ABS(op.raw_best_sell - op.sell) / op.sell <= 0.25)))
  AND (dp.type_id IS NULL OR (CASE WHEN sqlc.arg(instant)::bigint = 1
        THEN dp.buy_near_orders >= 2 AND dp.buy_trust >= 0.25 AND (dp.buy <= 0 OR ABS(dp.raw_best_buy - dp.buy) / dp.buy <= 0.25)
        ELSE dp.sell_near_orders >= 2 AND dp.sell_trust >= 0.25 AND (dp.sell <= 0 OR ABS(dp.raw_best_sell - dp.sell) / dp.sell <= 0.25) END))
  AND (sqlc.arg(include_lowball)::bigint = 1 OR (CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) <= op.ask_best * 10)
  AND ((CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) - op.ask_best) / op.ask_best * 100 >= sqlc.arg(min_margin)
  AND d.avg_daily_volume = 0
  AND o.sell_volume > 0
  AND o.updated_at >= sqlc.arg(cutoff) AND d.updated_at >= sqlc.arg(cutoff)
ORDER BY ((CASE WHEN sqlc.arg(instant)::bigint = 1 THEN dp.bid_best ELSE dp.ask_best END) - op.ask_best) * o.sell_volume::double precision DESC, o.type_id
LIMIT sqlc.arg(row_cap)::bigint;
-- name: SetMarketRegionStatHistoryFigures :execrows
-- Many pairs' history figures in one statement, worked out from the
-- in-memory history (historyFigures, the same rules as
-- RefreshMarketRegionStatAvgVolume below): the movers, spread and
-- traded figures follow from them here exactly as there.
UPDATE market_region_stats s SET
    avg_daily_volume     = f.avg_daily_volume,
    avg_daily_volume_30d = f.avg_daily_volume_30d,
    sell_median_7d       = f.sell_median_7d,
    sell_median_30d      = f.sell_median_30d,
    mover_hold_days      = f.hold_days,
    isk_traded_7d        = f.isk_traded_7d,
    avg_orders_7d        = f.avg_orders_7d,
    avg_vol_7d           = f.avg_vol_7d,
    avg_vol_30d          = f.avg_vol_30d,
    traded_avg_30d       = f.traded_avg_30d,
    traded_avg_prev7d    = f.traded_avg_prev7d,
    traded_avg_7d        = f.traded_avg_7d,
    ma_trend_pct         = CASE WHEN f.traded_avg_30d > 0 AND f.traded_avg_7d > 0
                                THEN (f.traded_avg_7d - f.traded_avg_30d) / f.traded_avg_30d * 100.0 END,
    volatility_30d       = CASE WHEN f.has_volatility THEN f.volatility_30d END,
    isk_move_7d          = CASE WHEN f.sell_median_7d > 0 AND f.sell_median_30d > 0
                                THEN ABS(f.sell_median_7d - f.sell_median_30d) * GREATEST(f.avg_vol_7d, 0)
                                ELSE 0 END,
    -- What a station trader clears a day at the hub's best orders
    -- (the engine's ask_best and bid_best), never the typical medians.
    daily_spread_profit  = COALESCE((SELECT CASE WHEN p.bid_best > 0 AND p.ask_best > p.bid_best
                                     -- a joke bid (under a tenth of the value, pricing.DegenerateBidRatio)
                                     -- is no buyer: no spread to clear
                                     AND p.bid_best >= 0.1 * COALESCE(NULLIF(p.mark, 0), p.ask_best)
                                THEN (p.ask_best - p.bid_best) * LEAST(GREATEST(f.avg_vol_7d, 0), s.sell_volume::double precision, s.buy_volume::double precision) END
                                FROM market_item_prices p WHERE p.region_id = s.region_id AND p.type_id = s.type_id), 0)
FROM (
    SELECT unnest(sqlc.arg(region_ids)::bigint[]) AS region_id, unnest(sqlc.arg(type_ids)::bigint[]) AS type_id,
           unnest(sqlc.arg(avg_daily_volumes)::float8[]) AS avg_daily_volume,
           unnest(sqlc.arg(avg_daily_volumes_30d)::float8[]) AS avg_daily_volume_30d,
           unnest(sqlc.arg(sell_medians_7d)::float8[]) AS sell_median_7d,
           unnest(sqlc.arg(sell_medians_30d)::float8[]) AS sell_median_30d,
           unnest(sqlc.arg(hold_days)::bigint[]) AS hold_days,
           unnest(sqlc.arg(isk_traded_7d)::float8[]) AS isk_traded_7d,
           unnest(sqlc.arg(avg_orders_7d)::float8[]) AS avg_orders_7d,
           unnest(sqlc.arg(avg_vols_7d)::float8[]) AS avg_vol_7d,
           unnest(sqlc.arg(avg_vols_30d)::float8[]) AS avg_vol_30d,
           unnest(sqlc.arg(traded_avgs_30d)::float8[]) AS traded_avg_30d,
           unnest(sqlc.arg(traded_avgs_prev7d)::float8[]) AS traded_avg_prev7d,
           unnest(sqlc.arg(traded_avgs_7d)::float8[]) AS traded_avg_7d,
           unnest(sqlc.arg(volatilities_30d)::float8[]) AS volatility_30d,
           unnest(sqlc.arg(has_volatilities)::bool[]) AS has_volatility
) f
WHERE s.region_id = f.region_id AND s.type_id = f.type_id
  -- only_changed leaves a row whose history figures are already these
  -- (a sweep passes false: its book moves the spread profit).
  AND (NOT sqlc.arg(only_changed)::boolean OR
       (s.avg_daily_volume, s.avg_daily_volume_30d, s.sell_median_7d, s.sell_median_30d, s.mover_hold_days,
        s.isk_traded_7d, s.avg_orders_7d, s.avg_vol_7d, s.avg_vol_30d, s.traded_avg_30d, s.traded_avg_prev7d,
        s.traded_avg_7d, s.volatility_30d)
       IS DISTINCT FROM
       (f.avg_daily_volume, f.avg_daily_volume_30d, f.sell_median_7d, f.sell_median_30d, f.hold_days,
        f.isk_traded_7d, f.avg_orders_7d, f.avg_vol_7d, f.avg_vol_30d, f.traded_avg_30d, f.traded_avg_prev7d,
        f.traded_avg_7d, CASE WHEN f.has_volatility THEN f.volatility_30d END));
-- name: RefreshMarketRegionStatAvgVolume :exec
-- Recomputes one region stat's traded-volume, traded-price medians,
-- hold days, and mover-activity figures from its stored history right
-- after a history fetch, so neither the scanner/tradefinder nor
-- Trends/Movers wait for the next region sweep.
WITH hr AS (
    SELECT CASE WHEN MAX(m.date)::date >= (now() AT TIME ZONE 'UTC')::date - 2
                 AND MAX(m.date)::date <= (now() AT TIME ZONE 'UTC')::date
                THEN MAX(m.date)::date
                ELSE (now() AT TIME ZONE 'UTC')::date - 1
           END AS ref_date,
           MAX(m.date)::date AS max_date
    FROM market_history m
    WHERE m.region_id = sqlc.arg(region_id) AND m.type_id = sqlc.arg(type_id)
),
agg AS (
    SELECT COALESCE(AVG(h.volume) FILTER (WHERE h.date >= to_char(hr.max_date - 6, 'YYYY-MM-DD')), 0)::double precision AS avg_daily_volume,
           COALESCE(AVG(h.volume) FILTER (WHERE h.date >= to_char(hr.max_date - 29, 'YYYY-MM-DD')), 0)::double precision AS avg_daily_volume_30d,
           COALESCE(SUM(h.volume::double precision * h.average)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 7.0 AS isk_traded_7d,
           COALESCE(SUM(h.order_count::double precision)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 7.0 AS avg_orders_7d,
           COALESCE(SUM(h.volume::double precision)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 7.0 AS avg_vol_7d,
           COALESCE(SUM(h.volume::double precision)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 30.0 AS avg_vol_30d,
           COALESCE(SUM(h.volume::double precision * h.average)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD'))
               / NULLIF(SUM(h.volume::double precision)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0), 0)::double precision AS traded_avg_30d,
           COALESCE(SUM(h.volume::double precision * h.average)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 13, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date - 7, 'YYYY-MM-DD'))
               / NULLIF(SUM(h.volume::double precision)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 13, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date - 7, 'YYYY-MM-DD')), 0), 0)::double precision AS traded_avg_prev7d,
           COALESCE(SUM(h.volume::double precision * h.average)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD'))
               / NULLIF(SUM(h.volume::double precision)
               FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0), 0)::double precision AS traded_avg_7d,
           COALESCE(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END)
               FILTER (WHERE (CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END) > 0 AND h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision AS sell_median_7d,
           COALESCE(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END)
               FILTER (WHERE (CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END) > 0 AND h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision AS sell_median_30d
    FROM hr
    LEFT JOIN market_history h
      ON h.region_id = sqlc.arg(region_id)
     AND h.type_id = sqlc.arg(type_id)
     AND hr.max_date IS NOT NULL
     AND h.date >= to_char(LEAST(hr.ref_date - 29, hr.max_date - 29), 'YYYY-MM-DD')
),
-- Volatility: the sample standard deviation of log returns of the ESI
-- daily traded average over the 30-day window, days with no trades
-- skipped, needing 7 traded days (schema 220).
vol AS (
    SELECT CASE WHEN COUNT(*) >= 7 THEN STDDEV_SAMP(x.r) * 100.0 END::double precision AS volatility_30d
    FROM (
        SELECT LN(h.average / LAG(h.average) OVER (ORDER BY h.date)) AS r
        FROM hr
        JOIN market_history h
          ON h.region_id = sqlc.arg(region_id) AND h.type_id = sqlc.arg(type_id)
         AND h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')
         AND h.volume > 0 AND h.average > 0
    ) x
),
-- Hold days: of the window's last 7 days, those whose traded average sits
-- past the midpoint of MA30 and MA7 on MA7's side (the stored MA trend).
hold AS (
    SELECT COALESCE(COUNT(*) FILTER (WHERE
               (agg.traded_avg_7d > agg.traded_avg_30d
                AND h.average >= agg.traded_avg_30d + 0.5 * (agg.traded_avg_7d - agg.traded_avg_30d))
            OR (agg.traded_avg_7d < agg.traded_avg_30d
                AND h.average <= agg.traded_avg_30d + 0.5 * (agg.traded_avg_7d - agg.traded_avg_30d))
           ), 0)::bigint AS hold_days
    FROM hr
    CROSS JOIN agg
    LEFT JOIN market_history h
      ON h.region_id = sqlc.arg(region_id)
     AND h.type_id = sqlc.arg(type_id)
     AND hr.max_date IS NOT NULL
     AND h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD')
     AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')
     AND h.volume > 0 AND h.average > 0
     AND agg.traded_avg_7d > 0
     AND agg.traded_avg_30d > 0
)
UPDATE market_region_stats s SET
    avg_daily_volume     = agg.avg_daily_volume,
    avg_daily_volume_30d = agg.avg_daily_volume_30d,
    sell_median_7d       = agg.sell_median_7d,
    sell_median_30d      = agg.sell_median_30d,
    mover_hold_days      = hold.hold_days,
    isk_traded_7d        = agg.isk_traded_7d,
    avg_orders_7d        = agg.avg_orders_7d,
    avg_vol_7d           = agg.avg_vol_7d,
    avg_vol_30d          = agg.avg_vol_30d,
    traded_avg_30d       = agg.traded_avg_30d,
    traded_avg_prev7d    = agg.traded_avg_prev7d,
    traded_avg_7d        = agg.traded_avg_7d,
    ma_trend_pct         = CASE WHEN agg.traded_avg_30d > 0 AND agg.traded_avg_7d > 0
                                THEN (agg.traded_avg_7d - agg.traded_avg_30d) / agg.traded_avg_30d * 100.0 END,
    volatility_30d       = vol.volatility_30d,
    isk_move_7d          = CASE WHEN agg.sell_median_7d > 0 AND agg.sell_median_30d > 0
                                THEN ABS(agg.sell_median_7d - agg.sell_median_30d) * GREATEST(agg.avg_vol_7d, 0)
                                ELSE 0 END,
    -- What a station trader clears a day at the hub's best orders
    -- (the engine's ask_best and bid_best), never the typical medians.
    daily_spread_profit  = COALESCE((SELECT CASE WHEN p.bid_best > 0 AND p.ask_best > p.bid_best
                                     -- a joke bid (under a tenth of the value, pricing.DegenerateBidRatio)
                                     -- is no buyer: no spread to clear
                                     AND p.bid_best >= 0.1 * COALESCE(NULLIF(p.mark, 0), p.ask_best)
                                THEN (p.ask_best - p.bid_best) * LEAST(GREATEST(agg.avg_vol_7d, 0), s.sell_volume::double precision, s.buy_volume::double precision) END
                                FROM market_item_prices p WHERE p.region_id = s.region_id AND p.type_id = s.type_id), 0)
FROM agg, hold, vol
WHERE s.region_id = sqlc.arg(region_id) AND s.type_id = sqlc.arg(type_id);
-- name: RefreshMarketRegionStatAvgVolumes :execrows
-- RefreshMarketRegionStatAvgVolume for several types of one region (an
-- empty list means every type with history) in one statement, updating traded-volume, traded medians, hold days,
-- and mover-activity metrics for rows whose figures changed.
WITH hr AS (
    -- The newest stored day of each item the region has a stats row
    -- for (the rows this statement updates): one backward probe of the
    -- primary key per item, not a pass over the region's whole history.
    SELECT st.type_id,
           CASE WHEN mx.max_date >= (now() AT TIME ZONE 'UTC')::date - 2
                 AND mx.max_date <= (now() AT TIME ZONE 'UTC')::date
                THEN mx.max_date
                ELSE (now() AT TIME ZONE 'UTC')::date - 1
           END AS ref_date,
           mx.max_date
    FROM market_region_stats st
    CROSS JOIN LATERAL (
        SELECT m.date::date AS max_date
        FROM market_history m
        WHERE m.region_id = st.region_id AND m.type_id = st.type_id
        ORDER BY m.date DESC
        LIMIT 1
    ) mx
    WHERE st.region_id = sqlc.arg(region_id) AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR st.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
),
agg AS (
    -- Each item's window by a range of the primary key (about 30 rows
    -- an item), not a scan of the region's whole history.
    SELECT hr.type_id, w.*
    FROM hr
    CROSS JOIN LATERAL (
        SELECT
               COALESCE(AVG(h.volume) FILTER (WHERE h.date >= to_char(hr.max_date - 6, 'YYYY-MM-DD')), 0)::double precision AS avg_daily_volume,
               COALESCE(AVG(h.volume) FILTER (WHERE h.date >= to_char(hr.max_date - 29, 'YYYY-MM-DD')), 0)::double precision AS avg_daily_volume_30d,
               COALESCE(SUM(h.volume::double precision * h.average)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 7.0 AS isk_traded_7d,
               COALESCE(SUM(h.order_count::double precision)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 7.0 AS avg_orders_7d,
               COALESCE(SUM(h.volume::double precision)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 7.0 AS avg_vol_7d,
               COALESCE(SUM(h.volume::double precision)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision / 30.0 AS avg_vol_30d,
               COALESCE(SUM(h.volume::double precision * h.average)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD'))
                   / NULLIF(SUM(h.volume::double precision)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0), 0)::double precision AS traded_avg_30d,
               COALESCE(SUM(h.volume::double precision * h.average)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 13, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date - 7, 'YYYY-MM-DD'))
                   / NULLIF(SUM(h.volume::double precision)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 13, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date - 7, 'YYYY-MM-DD')), 0), 0)::double precision AS traded_avg_prev7d,
               COALESCE(SUM(h.volume::double precision * h.average)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD'))
                   / NULLIF(SUM(h.volume::double precision)
                   FILTER (WHERE h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0), 0)::double precision AS traded_avg_7d,
               COALESCE(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END)
                   FILTER (WHERE (CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END) > 0 AND h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision AS sell_median_7d,
               COALESCE(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END)
                   FILTER (WHERE (CASE WHEN h.highest > 0 AND h.lowest > 0 THEN 0.5 * (h.highest + h.lowest) ELSE h.average END) > 0 AND h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')), 0)::double precision AS sell_median_30d
        FROM market_history h
        WHERE h.region_id = sqlc.arg(region_id) AND h.type_id = hr.type_id
          AND h.date >= to_char(LEAST(hr.ref_date - 29, hr.max_date - 29), 'YYYY-MM-DD')
        HAVING COUNT(*) > 0
    ) w
),
-- Volatility per item (schema 220): log returns of the ESI daily traded
-- average over its 30-day window, days with no trades skipped, needing
-- 7 traded days.
vol AS (
    SELECT x.type_id, CASE WHEN COUNT(*) >= 7 THEN STDDEV_SAMP(x.r) * 100.0 END::double precision AS volatility_30d
    FROM (
        SELECT h.type_id, LN(h.average / LAG(h.average) OVER (PARTITION BY h.type_id ORDER BY h.date)) AS r
        FROM market_history h
        JOIN hr ON hr.type_id = h.type_id
        WHERE h.region_id = sqlc.arg(region_id)
          AND h.date >= to_char(hr.ref_date - 29, 'YYYY-MM-DD') AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')
          AND h.volume > 0 AND h.average > 0
    ) x
    GROUP BY x.type_id
),
-- Hold days: of the window's last 7 days, those whose traded average sits
-- past the midpoint of MA30 and MA7 on MA7's side (the stored MA trend).
hold AS (
    SELECT h.type_id,
           COUNT(*) FILTER (WHERE
               (agg.traded_avg_7d > agg.traded_avg_30d
                AND h.average >= agg.traded_avg_30d + 0.5 * (agg.traded_avg_7d - agg.traded_avg_30d))
            OR (agg.traded_avg_7d < agg.traded_avg_30d
                AND h.average <= agg.traded_avg_30d + 0.5 * (agg.traded_avg_7d - agg.traded_avg_30d))
           )::bigint AS hold_days
    FROM market_history h
    JOIN hr ON hr.type_id = h.type_id
    JOIN agg ON agg.type_id = h.type_id
    WHERE h.region_id = sqlc.arg(region_id)
      AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR h.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
      AND h.date >= to_char(hr.ref_date - 6, 'YYYY-MM-DD')
      AND h.date <= to_char(hr.ref_date, 'YYYY-MM-DD')
      AND h.volume > 0 AND h.average > 0
      AND agg.traded_avg_7d > 0
      AND agg.traded_avg_30d > 0
    GROUP BY h.type_id
)
UPDATE market_region_stats s SET
    avg_daily_volume     = v.avg_daily_volume,
    avg_daily_volume_30d = v.avg_daily_volume_30d,
    sell_median_7d       = v.sell_median_7d,
    sell_median_30d      = v.sell_median_30d,
    mover_hold_days      = v.hold_days,
    isk_traded_7d        = v.isk_traded_7d,
    avg_orders_7d        = v.avg_orders_7d,
    avg_vol_7d           = v.avg_vol_7d,
    avg_vol_30d          = v.avg_vol_30d,
    traded_avg_30d       = v.traded_avg_30d,
    traded_avg_prev7d    = v.traded_avg_prev7d,
    traded_avg_7d        = v.traded_avg_7d,
    ma_trend_pct         = CASE WHEN v.traded_avg_30d > 0 AND v.traded_avg_7d > 0
                                THEN (v.traded_avg_7d - v.traded_avg_30d) / v.traded_avg_30d * 100.0 END,
    volatility_30d       = v.volatility_30d,
    isk_move_7d          = CASE WHEN v.sell_median_7d > 0 AND v.sell_median_30d > 0
                                THEN ABS(v.sell_median_7d - v.sell_median_30d) * GREATEST(v.avg_vol_7d, 0)
                                ELSE 0 END,
    -- What a station trader clears a day at the hub's best orders
    -- (the engine's ask_best and bid_best), never the typical medians.
    daily_spread_profit  = COALESCE((SELECT CASE WHEN p.bid_best > 0 AND p.ask_best > p.bid_best
                                     -- a joke bid (under a tenth of the value, pricing.DegenerateBidRatio)
                                     -- is no buyer: no spread to clear
                                     AND p.bid_best >= 0.1 * COALESCE(NULLIF(p.mark, 0), p.ask_best)
                                THEN (p.ask_best - p.bid_best) * LEAST(GREATEST(v.avg_vol_7d, 0), s.sell_volume::double precision, s.buy_volume::double precision) END
                                FROM market_item_prices p WHERE p.region_id = s.region_id AND p.type_id = s.type_id), 0)
FROM (
    SELECT a.type_id, a.avg_daily_volume, a.avg_daily_volume_30d,
           a.sell_median_7d, a.sell_median_30d,
           a.isk_traded_7d, a.avg_orders_7d, a.avg_vol_7d, a.avg_vol_30d,
           a.traded_avg_30d, a.traded_avg_prev7d, a.traded_avg_7d, vo.volatility_30d,
           COALESCE(hd.hold_days, 0)::bigint AS hold_days
    FROM agg a
    LEFT JOIN hold hd ON hd.type_id = a.type_id
    LEFT JOIN vol vo ON vo.type_id = a.type_id
) v
WHERE s.region_id = sqlc.arg(region_id)
  AND s.type_id = v.type_id
  AND (
      s.avg_daily_volume <> v.avg_daily_volume
      OR s.isk_traded_7d <> v.isk_traded_7d
      OR s.avg_orders_7d <> v.avg_orders_7d
      OR s.sell_median_7d <> v.sell_median_7d
      OR s.sell_median_30d <> v.sell_median_30d
      OR s.mover_hold_days <> v.hold_days
      OR s.traded_avg_30d <> v.traded_avg_30d
      OR s.traded_avg_prev7d <> v.traded_avg_prev7d
      OR s.traded_avg_7d <> v.traded_avg_7d
      OR s.volatility_30d IS DISTINCT FROM v.volatility_30d
  );
-- name: ListCheapestSellStations :many
-- Per-type cheapest-sell station rows for a bounded type list:
-- the tradefinder's "cheapest at" hints without pulling the
-- region's whole station grain.
SELECT DISTINCT ON (type_id) type_id, location_id, best_sell
FROM market_station_stats
WHERE region_id = $1 AND type_id = ANY(sqlc.arg(type_ids)::bigint[]) AND best_sell > 0
ORDER BY type_id, best_sell, location_id;
-- name: ListBestBuyStations :many
-- Per-type highest-buy station rows for a bounded type list:
-- the tradefinder's "best buyer at" hints without pulling the
-- region's whole station grain.
SELECT DISTINCT ON (type_id) type_id, location_id, best_buy
FROM market_station_stats
WHERE region_id = $1 AND type_id = ANY(sqlc.arg(type_ids)::bigint[]) AND best_buy > 0
ORDER BY type_id, best_buy DESC, location_id;

-- ---------------------------------------------------------------------
-- Order lifecycle (schema 033): append-only per-order history
-- distilled from order snapshots. The worker upserts open orders,
-- closes rows whose order has left the snapshot, and prunes old
-- closed rows; the Orders page reads only these rows.
-- ---------------------------------------------------------------------
-- name: GetOrderLifecycle :one
SELECT *
FROM order_lifecycle
WHERE character_id = $1 AND order_id = $2;
-- name: UpsertOrderLifecycle :exec
INSERT INTO order_lifecycle (character_id, order_id, type_id, location_id, region_id, is_buy_order, listed_price, volume_total, volume_remain_last, first_seen_at, last_seen_at, closed_at, close_kind, outbid_events, beaten_now)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NULL, '', 0, 0)
ON CONFLICT (character_id, order_id) DO UPDATE SET
    type_id            = excluded.type_id,
    location_id        = excluded.location_id,
    region_id          = excluded.region_id,
    is_buy_order       = excluded.is_buy_order,
    listed_price       = excluded.listed_price,
    volume_total       = excluded.volume_total,
    volume_remain_last = excluded.volume_remain_last,
    last_seen_at       = excluded.last_seen_at;
-- name: ListOrderLifecycleStates :many
-- The ledger rows of many (character, order) pairs in one read: what
-- the order-health pass needs of each before it upserts them.
SELECT l.character_id, l.order_id, l.closed_at, l.outbid_events, l.beaten_now,
       l.beating_price, l.beating_volume, l.suggested_price, l.unit_cost, l.margin_pct, l.tax_rate
FROM order_lifecycle l
JOIN (SELECT unnest(sqlc.arg(character_ids)::bigint[]) AS character_id,
             unnest(sqlc.arg(order_ids)::bigint[]) AS order_id) k
  ON l.character_id = k.character_id AND l.order_id = k.order_id;
-- name: UpsertOrderLifecycles :exec
-- UpsertOrderLifecycle for every open order of a pass in one
-- statement. The (character, order) pairs must be distinct.
INSERT INTO order_lifecycle (character_id, order_id, type_id, location_id, region_id, is_buy_order, listed_price, volume_total, volume_remain_last, first_seen_at, last_seen_at, closed_at, close_kind, outbid_events, beaten_now)
SELECT unnest(sqlc.arg(character_ids)::bigint[]), unnest(sqlc.arg(order_ids)::bigint[]),
    unnest(sqlc.arg(type_ids)::bigint[]), unnest(sqlc.arg(location_ids)::bigint[]),
    unnest(sqlc.arg(region_ids)::bigint[]), unnest(sqlc.arg(is_buy_orders)::bigint[]),
    unnest(sqlc.arg(listed_prices)::float8[]), unnest(sqlc.arg(volume_totals)::bigint[]),
    unnest(sqlc.arg(volume_remains)::bigint[]),
    sqlc.arg(seen_at)::timestamptz, sqlc.arg(seen_at)::timestamptz, NULL, '', 0, 0
ON CONFLICT (character_id, order_id) DO UPDATE SET
    type_id            = excluded.type_id,
    location_id        = excluded.location_id,
    region_id          = excluded.region_id,
    is_buy_order       = excluded.is_buy_order,
    listed_price       = excluded.listed_price,
    volume_total       = excluded.volume_total,
    volume_remain_last = excluded.volume_remain_last,
    last_seen_at       = excluded.last_seen_at;
-- name: CloseOrderLifecycle :exec
UPDATE order_lifecycle
SET closed_at = sqlc.arg(closed_at)::timestamptz, close_kind = sqlc.arg(close_kind), beaten_now = 0
WHERE character_id = sqlc.arg(character_id) AND order_id = sqlc.arg(order_id) AND closed_at IS NULL;
-- name: ListOpenOrderLifecycleByCharacter :many
SELECT *
FROM order_lifecycle
WHERE character_id = $1 AND closed_at IS NULL
ORDER BY order_id;
-- name: ListOrderLifecycleByUser :many
SELECT ol.*
FROM order_lifecycle ol
JOIN characters c ON c.character_id = ol.character_id
WHERE c.user_id = $1
ORDER BY ol.closed_at DESC NULLS LAST, ol.first_seen_at DESC, ol.order_id DESC;
-- name: GetOrderLifecycleSummary :one
-- One character's lifecycle summary strip in one aggregate: orders
-- tracked, outbid events, closed orders filled and ended, and the
-- median time from first seen to filled (seconds; averages the two
-- middle values on an even count).
SELECT
    COUNT(*)::bigint AS tracked,
    COALESCE(SUM(outbid_events), 0)::bigint AS outbid_events,
    (COUNT(*) FILTER (WHERE closed_at IS NOT NULL AND close_kind = 'filled'))::bigint AS filled,
    (COUNT(*) FILTER (WHERE closed_at IS NOT NULL AND close_kind <> 'filled'))::bigint AS ended,
    COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM closed_at - first_seen_at))
        FILTER (WHERE closed_at IS NOT NULL AND close_kind = 'filled' AND closed_at >= first_seen_at), -1)::float8 AS median_fill_seconds
FROM order_lifecycle
WHERE character_id = $1;
-- name: ListClosedOrderLifecycleByCharacter :many
SELECT *
FROM order_lifecycle
WHERE character_id = $1 AND closed_at IS NOT NULL
ORDER BY closed_at DESC, order_id DESC
LIMIT sqlc.arg(row_limit)::bigint;
-- name: PruneOldOrderLifecycle :exec
DELETE FROM order_lifecycle
WHERE id IN (
    SELECT ol.id FROM order_lifecycle AS ol
    WHERE ol.closed_at < sqlc.arg(closed_before)::timestamptz
    ORDER BY ol.closed_at
    LIMIT sqlc.arg(row_limit)::bigint
);

-- ---------------------------------------------------------------------
-- Stored book (schema 050): the top orders per side a completed
-- sweep keeps, so the Market page can show an order book to
-- visitors who never fetch (anonymous readers among them). The
-- sweep's store replaces the rows of every item it writes,
-- exactly like the region stats distilled beside them; figures
-- over the whole book (best, typical, depth) stay on
-- market_region_stats, these rows are only the displayed top.
-- ---------------------------------------------------------------------
-- name: ListMarketBookOrders :many
SELECT region_id, type_id, is_buy_order, rank, price, volume_remain, location_id, system_id, updated_at, min_volume, order_range
FROM market_book_orders
WHERE region_id = $1 AND type_id = $2
ORDER BY is_buy_order, rank;
-- name: ListMarketBookSideOrdersForTypes :many
-- One side of the stored books for a set of types, best order first
-- (rank 0 is the highest buy or the lowest sell). The sweep only
-- rewrites rows that changed, so a row is as fresh as the later of its
-- own write and the region's last sweep, which verified it (schema 198).
SELECT b.region_id, b.type_id, b.rank, b.price, b.volume_remain, b.min_volume, b.location_id, b.system_id, b.order_range,
       GREATEST(b.updated_at, COALESCE(s.swept_at, b.updated_at))::timestamptz AS updated_at
FROM market_book_orders b
LEFT JOIN market_region_sweeps s ON s.region_id = b.region_id
WHERE b.region_id = sqlc.arg(region_id) AND b.type_id = ANY(sqlc.arg(type_ids)::bigint[]) AND b.is_buy_order = sqlc.arg(is_buy_order)
ORDER BY b.type_id, b.rank;

-- ---------------------------------------------------------------------
-- Site settings (schema 050): live operator switches, one row
-- per key, flipped from the Admin page without a restart. An
-- environment variable may carry the boot default; the stored
-- row wins once it exists.
-- ---------------------------------------------------------------------
-- name: GetSiteSetting :one
SELECT key, value, updated_at
FROM site_settings
WHERE key = $1;
-- name: UpsertSiteSetting :exec
INSERT INTO site_settings (key, value, updated_at)
VALUES ($1, $2, $3)
ON CONFLICT (key) DO UPDATE SET
    value      = excluded.value,
    updated_at = excluded.updated_at;

-- ---------------------------------------------------------------------
-- Station leaderboard (schema_pg 002): per-station open-order
-- counts and open ISK value per side, distilled by the same
-- whole-region sweeps as the stats above. A completed sweep
-- replaces the region's leaderboard rows inside the sweep
-- transaction: delete the region, then upsert the fresh measures
-- station by station. The sweep sums them from the book it read,
-- grouped only by place: the open value needs price times
-- remaining volume per order, which the type-grain aggregates
-- cannot reconstruct. The leaderboard page
-- reads only these rows. A region argument of 0 means every
-- region.
-- ---------------------------------------------------------------------
-- name: DeleteMarketStationLeaderboardByRegion :exec
DELETE FROM market_station_leaderboard
WHERE region_id = $1;
-- name: UpsertMarketStationLeaderboard :exec
INSERT INTO market_station_leaderboard (region_id, location_id, sell_orders, buy_orders, sell_value, buy_value, open_orders, open_value, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $3::bigint + $4::bigint, $5::double precision + $6::double precision, $7)
ON CONFLICT (region_id, location_id) DO UPDATE SET
    sell_orders = excluded.sell_orders,
    buy_orders  = excluded.buy_orders,
    sell_value  = excluded.sell_value,
    buy_value   = excluded.buy_value,
    open_orders = excluded.open_orders,
    open_value  = excluded.open_value,
    updated_at  = excluded.updated_at;
-- name: ListMarketStationLeaderboardByValue :many
-- Top stations ranked by band-filtered open ISK value in SQL with LIMIT.
SELECT region_id, location_id, sell_orders, buy_orders, sell_value, buy_value, updated_at, open_orders, open_value, trade_worth
FROM market_station_leaderboard
WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[])
ORDER BY open_value DESC, open_orders DESC, location_id ASC
LIMIT sqlc.arg(row_limit)::bigint;
-- name: ListMarketStationLeaderboardByOrders :many
-- Top stations ranked by open-order count in SQL with LIMIT.
SELECT region_id, location_id, sell_orders, buy_orders, sell_value, buy_value, updated_at, open_orders, open_value, trade_worth
FROM market_station_leaderboard
WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[])
ORDER BY open_orders DESC, open_value DESC, location_id ASC
LIMIT sqlc.arg(row_limit)::bigint;
-- name: GetMarketStationLeaderboardStamp :one
SELECT MAX(updated_at) AS stamp
FROM market_station_leaderboard
WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[]);
-- name: GetMarketStationLeaderboardByLocation :one
SELECT region_id, location_id, sell_orders, buy_orders, sell_value, buy_value, updated_at, open_orders, open_value, trade_worth
FROM market_station_leaderboard
WHERE region_id = $1 AND location_id = $2;
-- name: ListMarketStationLeaderboardByLocations :many
SELECT location_id, sell_orders, buy_orders, sell_value, buy_value, updated_at, open_orders, open_value, trade_worth
FROM market_station_leaderboard
WHERE region_id = $1 AND location_id = ANY(sqlc.arg(location_ids)::bigint[]);

-- Industry cost indices per (system, activity).
-- name: UpsertIndustryCostIndex :exec
INSERT INTO industry_cost_indices (solar_system_id, activity, cost_index, fetched_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (solar_system_id, activity) DO UPDATE SET
    cost_index = excluded.cost_index,
    fetched_at = excluded.fetched_at;
-- name: ListIndustryCostIndices :many
SELECT solar_system_id, activity, cost_index, fetched_at
FROM industry_cost_indices
ORDER BY activity, cost_index ASC;
-- name: ListIndustryCostIndicesForSystem :many
SELECT activity, cost_index, fetched_at
FROM industry_cost_indices
WHERE solar_system_id = $1
ORDER BY activity ASC;
-- name: GetIndustryCostIndex :one
SELECT solar_system_id, activity, cost_index, fetched_at
FROM industry_cost_indices
WHERE solar_system_id = $1 AND activity = $2;
-- name: GetIndustryCostIndicesStamp :one
-- The freshest cost-index write: the refresh gate (an hour's
-- cadence when ESI's Expires is missing) without pulling rows.
SELECT MAX(fetched_at) AS stamp, COUNT(*) AS row_count
FROM industry_cost_indices;

-- Restock planner targets.
-- name: UpsertRestockTarget :exec
INSERT INTO restock_targets (user_id, type_id, target_qty, min_margin_pct, updated_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (user_id, type_id) DO UPDATE SET
    target_qty     = excluded.target_qty,
    min_margin_pct = excluded.min_margin_pct,
    updated_at     = excluded.updated_at;
-- name: ListRestockTargets :many
SELECT user_id, type_id, target_qty, min_margin_pct, updated_at
FROM restock_targets
WHERE user_id = $1
ORDER BY type_id;
-- name: DeleteRestockTarget :exec
DELETE FROM restock_targets
WHERE user_id = $1 AND type_id = $2;
-- name: ListMarketRegionStatsDailyRecent :many
-- One (region, type)'s stat pack history from a start day on,
-- oldest first: the item page's order book history chart, the hub's
-- best prices (ask_best, bid_best, schema 221) and the estimated
-- value's daily close (mark). The caller bounds the window: at most
-- row_limit rows.
SELECT day, ask_best, bid_best, best_sell, best_buy, sell_orders, buy_orders, sell_volume, buy_volume, mark, mark_unconstrained
FROM market_region_stats_daily
WHERE region_id = sqlc.arg(region_id) AND type_id = sqlc.arg(type_id) AND day >= sqlc.arg(since)
ORDER BY day
LIMIT sqlc.arg(row_limit);
-- name: ListMarketRegionStatsDailyFirstSince :many
-- For a set of types in one region, each type's first stat pack day
-- on or after a start day: the profit page's price drift, one read
-- for its held positions (the key's type, day order bounds each).
SELECT DISTINCT ON (type_id) type_id, day, mark
FROM market_region_stats_daily
WHERE region_id = sqlc.arg(region_id) AND type_id = ANY(sqlc.arg(type_ids)::bigint[]) AND day >= sqlc.arg(since)
  AND mark > 0
ORDER BY type_id, day;

-- name: SetMarketRegionStatsDailyMarks :execrows
-- Writes the estimated value (the stored Mark, after the sweep's item
-- price upsert and any contract-history merge) and the hub's best prices
-- (schema 221) onto today's daily rows of the written items (schema
-- 215): each day's last write is its close.
-- type_ids narrows it to the items a sweep wrote; empty means all.
UPDATE market_region_stats_daily d
SET mark = p.mark,
    mark_unconstrained = COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark),
    ask_best = p.ask_best,
    bid_best = p.bid_best
FROM market_item_prices p
WHERE d.region_id = sqlc.arg(region_id) AND d.day = sqlc.arg(day)::text
  AND p.region_id = d.region_id AND p.type_id = d.type_id AND p.mark > 0
  AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR d.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
  AND (d.mark, d.mark_unconstrained, d.ask_best, d.bid_best)
      IS DISTINCT FROM (p.mark, COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark), p.ask_best, p.bid_best);

-- name: RefreshMarketValueMoves :execrows
-- How each item's value (Mark) moved (schema 214), derived for one
-- region inside the sweep's transaction right after today's daily value
-- closes land and before the ranked movers read it: the live Mark against
-- its newest daily close (market_region_stats_daily mark) 1-3, 7-9 and
-- 30-35 days back, the daily swing (the traded volatility stored at
-- history ingest, else the sample standard deviation of the log
-- close-to-close change over the last 30 days, under 7 changes none), and
-- the 30-day line of daily closes as polyline points in the 100 by 28
-- sparkline box with its low, high and mean. The hub's Best Sell and
-- Best Buy move the same way against their daily bests (ask_best /
-- bid_best, schema 221; schema 222), joke-bid days and a live joke bid
-- left out. type_ids narrows it to the items a sweep wrote; empty means
-- all.
INSERT INTO market_value_moves (region_id, type_id, chg_1d, chg_7d, chg_30d, swing_30d, spark_30d, low_30d, high_30d, mean_30d, updated_at,
                                ask_chg_1d, ask_chg_7d, ask_chg_30d, bid_chg_1d, bid_chg_7d, bid_chg_30d,
                                signal, vs_value_pct, value_band)
SELECT p.region_id, p.type_id,
       CASE WHEN d1.mark > 0 THEN (vt.val - d1.mark) / d1.mark * 100.0 END,
       CASE WHEN d7.mark > 0 THEN (vt.val - d7.mark) / d7.mark * 100.0 END,
       CASE WHEN d30.mark > 0 THEN (vt.val - d30.mark) / d30.mark * 100.0 END,
       -- The one volatility figure (schema 220): the traded volatility
       -- stored at history ingest, else, under 7 traded days, the log
       -- returns of the daily value closes.
       vt.vol,
       COALESCE(sp.pts, ''), COALESCE(sp.lo, 0), COALESCE(sp.hi, 0), COALESCE(sp.mean, 0),
       sqlc.arg(now)::timestamptz,
       CASE WHEN p.ask_best > 0 AND d1.ask > 0 THEN (p.ask_best - d1.ask) / d1.ask * 100.0 END,
       CASE WHEN p.ask_best > 0 AND d7.ask > 0 THEN (p.ask_best - d7.ask) / d7.ask * 100.0 END,
       CASE WHEN p.ask_best > 0 AND d30.ask > 0 THEN (p.ask_best - d30.ask) / d30.ask * 100.0 END,
       CASE WHEN p.bid_best >= 0.1 * p.mark AND p.bid_best > 0 AND d1.bid > 0 THEN (p.bid_best - d1.bid) / d1.bid * 100.0 END,
       CASE WHEN p.bid_best >= 0.1 * p.mark AND p.bid_best > 0 AND d7.bid > 0 THEN (p.bid_best - d7.bid) / d7.bid * 100.0 END,
       CASE WHEN p.bid_best >= 0.1 * p.mark AND p.bid_best > 0 AND d30.bid > 0 THEN (p.bid_best - d30.bid) / d30.bid * 100.0 END,
       -- Single-source trend-vs-value verdict (matching markethistory.ReadValueTrend):
       -- unconstrained mark against 7d VWAP, judged against GREATEST(2%, volatility_30d)
       -- (or 5% when volatility is unavailable) and paired with 7d-vs-30d VWAP trend.
       CASE
           WHEN vt.gap IS NULL OR vt.trend IS NULL THEN ''
           WHEN vt.trend >= sqlc.arg(trend_min)::double precision AND vt.gap > vt.band THEN 'Stretched'
           WHEN vt.trend >= sqlc.arg(trend_min)::double precision AND vt.gap < -vt.band THEN 'Pullback'
           WHEN vt.trend >= sqlc.arg(trend_min)::double precision THEN 'Supported'
           WHEN vt.trend <= -sqlc.arg(trend_min)::double precision AND vt.gap < -vt.band THEN 'Discount'
           WHEN vt.trend <= -sqlc.arg(trend_min)::double precision AND vt.gap > vt.band THEN 'Rebound'
           WHEN vt.trend <= -sqlc.arg(trend_min)::double precision THEN 'Falling'
           ELSE 'Range'
       END,
       vt.gap,
       vt.band
FROM market_item_prices p
LEFT JOIN market_region_stats rs ON rs.region_id = p.region_id AND rs.type_id = p.type_id
LEFT JOIN LATERAL (
    SELECT (array_agg(COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) ORDER BY dd.day DESC) FILTER (WHERE COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) > 0))[1]::double precision AS mark,
           (array_agg(dd.ask_best ORDER BY dd.day DESC) FILTER (WHERE dd.ask_best > 0))[1]::double precision AS ask,
           (array_agg(dd.bid_best ORDER BY dd.day DESC) FILTER (WHERE dd.bid_best > 0
               AND dd.bid_best >= 0.1 * COALESCE(NULLIF(dd.mark, 0), dd.ask_best)))[1]::double precision AS bid
    FROM market_region_stats_daily dd
    WHERE dd.region_id = p.region_id AND dd.type_id = p.type_id
      AND dd.day <= to_char(sqlc.arg(today)::date - 1, 'YYYY-MM-DD')
      AND dd.day >= to_char(sqlc.arg(today)::date - 3, 'YYYY-MM-DD')
) d1 ON true
LEFT JOIN LATERAL (
    SELECT (array_agg(COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) ORDER BY dd.day DESC) FILTER (WHERE COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) > 0))[1]::double precision AS mark,
           (array_agg(dd.ask_best ORDER BY dd.day DESC) FILTER (WHERE dd.ask_best > 0))[1]::double precision AS ask,
           (array_agg(dd.bid_best ORDER BY dd.day DESC) FILTER (WHERE dd.bid_best > 0
               AND dd.bid_best >= 0.1 * COALESCE(NULLIF(dd.mark, 0), dd.ask_best)))[1]::double precision AS bid
    FROM market_region_stats_daily dd
    WHERE dd.region_id = p.region_id AND dd.type_id = p.type_id
      AND dd.day <= to_char(sqlc.arg(today)::date - 7, 'YYYY-MM-DD')
      AND dd.day >= to_char(sqlc.arg(today)::date - 9, 'YYYY-MM-DD')
) d7 ON true
LEFT JOIN LATERAL (
    SELECT (array_agg(COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) ORDER BY dd.day DESC) FILTER (WHERE COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) > 0))[1]::double precision AS mark,
           (array_agg(dd.ask_best ORDER BY dd.day DESC) FILTER (WHERE dd.ask_best > 0))[1]::double precision AS ask,
           (array_agg(dd.bid_best ORDER BY dd.day DESC) FILTER (WHERE dd.bid_best > 0
               AND dd.bid_best >= 0.1 * COALESCE(NULLIF(dd.mark, 0), dd.ask_best)))[1]::double precision AS bid
    FROM market_region_stats_daily dd
    WHERE dd.region_id = p.region_id AND dd.type_id = p.type_id
      AND dd.day <= to_char(sqlc.arg(today)::date - 30, 'YYYY-MM-DD')
      AND dd.day >= to_char(sqlc.arg(today)::date - 35, 'YYYY-MM-DD')
) d30 ON true
LEFT JOIN (
    SELECT x.type_id, CASE WHEN COUNT(x.ret) >= 7 THEN STDDEV_SAMP(x.ret) * 100.0 END AS swing
    FROM (
        SELECT dd.type_id, LN(COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) / NULLIF(LAG(COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark)) OVER (PARTITION BY dd.type_id ORDER BY dd.day), 0)) AS ret
        FROM market_region_stats_daily dd
        WHERE dd.region_id = sqlc.arg(region_id) AND COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) > 0
          AND dd.day > to_char(sqlc.arg(today)::date - 31, 'YYYY-MM-DD')
          AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR dd.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
    ) x
    GROUP BY x.type_id
) sw ON sw.type_id = p.type_id
LEFT JOIN (
    SELECT x.type_id,
           MIN(x.lo) AS lo, MIN(x.hi) AS hi, AVG(x.v) AS mean,
           string_agg(
               to_char(2 + x.rn * 96.0 / (x.n - 1), 'FM9990.0') || ',' ||
               to_char(CASE WHEN x.hi > x.lo THEN 26 - (x.v - x.lo) / (x.hi - x.lo) * 24 ELSE 14 END, 'FM9990.0'),
               ' ' ORDER BY x.rn) AS pts
    FROM (
        SELECT dd.type_id, COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) AS v,
               ROW_NUMBER() OVER w - 1 AS rn,
               COUNT(*) OVER (PARTITION BY dd.type_id) AS n,
               MIN(COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark)) OVER (PARTITION BY dd.type_id) AS lo,
               MAX(COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark)) OVER (PARTITION BY dd.type_id) AS hi
        FROM market_region_stats_daily dd
        WHERE dd.region_id = sqlc.arg(region_id) AND COALESCE(NULLIF(dd.mark_unconstrained, 0), dd.mark) > 0
          AND dd.day > to_char(sqlc.arg(today)::date - 30, 'YYYY-MM-DD')
          AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR dd.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
        WINDOW w AS (PARTITION BY dd.type_id ORDER BY dd.day)
    ) x
    WHERE x.n >= 2
    GROUP BY x.type_id
) sp ON sp.type_id = p.type_id
CROSS JOIN LATERAL (
    SELECT COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark)::double precision AS val,
           COALESCE(rs.volatility_30d, sw.swing)::double precision AS vol,
           COALESCE(rs.ma_trend_pct,
                    CASE WHEN rs.traded_avg_7d > 0 AND rs.traded_avg_30d > 0
                         THEN (rs.traded_avg_7d - rs.traded_avg_30d) / rs.traded_avg_30d * 100.0 END)::double precision AS trend,
           CASE WHEN COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark) > 0 AND rs.traded_avg_7d > 0
                THEN (COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark) - rs.traded_avg_7d) / rs.traded_avg_7d * 100.0 END::double precision AS gap,
           CASE WHEN COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark) > 0 AND rs.traded_avg_7d > 0
                THEN CASE WHEN COALESCE(rs.volatility_30d, sw.swing) > 0
                          THEN GREATEST(sqlc.arg(band_floor)::double precision, COALESCE(rs.volatility_30d, sw.swing))
                          ELSE sqlc.arg(band_no_vol)::double precision END END::double precision AS band
) vt
WHERE p.region_id = sqlc.arg(region_id) AND vt.val > 0
  AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR p.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
ON CONFLICT (region_id, type_id) DO UPDATE SET
    chg_1d = EXCLUDED.chg_1d, chg_7d = EXCLUDED.chg_7d, chg_30d = EXCLUDED.chg_30d,
    swing_30d = EXCLUDED.swing_30d, spark_30d = EXCLUDED.spark_30d,
    low_30d = EXCLUDED.low_30d, high_30d = EXCLUDED.high_30d, mean_30d = EXCLUDED.mean_30d,
    updated_at = EXCLUDED.updated_at,
    ask_chg_1d = EXCLUDED.ask_chg_1d, ask_chg_7d = EXCLUDED.ask_chg_7d, ask_chg_30d = EXCLUDED.ask_chg_30d,
    bid_chg_1d = EXCLUDED.bid_chg_1d, bid_chg_7d = EXCLUDED.bid_chg_7d, bid_chg_30d = EXCLUDED.bid_chg_30d,
    signal = EXCLUDED.signal, vs_value_pct = EXCLUDED.vs_value_pct, value_band = EXCLUDED.value_band;

-- name: BackfillStatsDailyMarksFromItemDaily :execrows
-- The one value daily backfill (schema 215) for a region with daily
-- value snapshots (the hubs and the global market): each stored daily
-- row without a value takes that day's snapshot Mark.
UPDATE market_region_stats_daily d SET mark = pd.mark, mark_unconstrained = CASE WHEN d.mark_unconstrained = 0 THEN pd.mark ELSE d.mark_unconstrained END
FROM market_item_price_daily pd
WHERE d.region_id = sqlc.arg(region_id) AND d.mark = 0
  AND pd.region_id = d.region_id AND pd.type_id = d.type_id
  AND pd.price_date = d.day::date AND pd.mark > 0;

-- name: SetStatsDailyMarksBatch :execrows
-- The one value daily backfill (schema 215) from market history for the
-- rows the snapshots did not fill: each (type, day) value the history
-- series gives lands on a stored daily row that has none.
UPDATE market_region_stats_daily d SET mark = u.m, mark_unconstrained = CASE WHEN d.mark_unconstrained = 0 THEN u.m ELSE d.mark_unconstrained END
FROM (SELECT unnest(sqlc.arg(type_ids)::bigint[]) AS t, unnest(sqlc.arg(days)::text[]) AS dy, unnest(sqlc.arg(marks)::float8[]) AS m) u
WHERE d.region_id = sqlc.arg(region_id) AND d.type_id = u.t AND d.day = u.dy
  AND d.mark = 0 AND u.m > 0;

-- name: ListStatsDailyRegions :many
-- The regions keeping daily stat rows: the value daily backfill walks them.
SELECT DISTINCT region_id FROM market_region_stats ORDER BY region_id;

-- name: MergeMarketMoversRankedForRegion :execrows
-- Precomputes ranked mover rows for one region across all sort modes,
-- directions (including combined 'both' for the tall Market Movers
-- widget), and periods (0 for volatile). Run inside the region sweep
-- transaction after the value moves (RefreshMarketValueMoves) and
-- history refreshes so renders read with LIMIT only. A move is a move
-- of the value (Mark) against its daily close (market_value_moves);
-- the volume-confirmed sort also wants the 7-day volume at or over the
-- 30-day, and for 7 and 30 days the 7-day moving average of the price
-- paid against the 30-day one (schema 220) moving the same way (with 4
-- of 7 days held for 7 days). Every mode needs 5
-- or more sell orders and a sell side not flagged far (sell_far bit 1,
-- schema 204): a thin or far book is no market move.
WITH base AS (
    SELECT s.type_id, s.isk_traded_7d, s.avg_orders_7d, s.avg_vol_7d, s.avg_vol_30d,
           s.mover_hold_days, s.daily_spread_profit,
           s.ma_trend_pct AS ma_trend,
           COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark)::double precision AS mark,
           v.chg_1d, v.chg_7d, v.chg_30d,
           COALESCE(v.signal, '') AS signal,
           -- The volatile ranking reads the stored ESI log-return figure
           -- (schema 220) first; the value moves' swing only stands in
           -- where the stats row has none yet.
           COALESCE(s.volatility_30d, v.swing_30d) AS swing_30d,
           GREATEST(COALESCE(s.volatility_30d, v.swing_30d, 5.0), 2.0)::double precision AS vol_norm,
           LN(1.0 + GREATEST(s.isk_traded_7d, 0) / 10000000.0) AS liq_w,
           (p.confidence IN ('high', 'medium') OR p.sell_near_orders >= 3) AS trusted
    FROM market_region_stats s
    JOIN market_item_prices p
      ON p.region_id = s.region_id AND p.type_id = s.type_id
    JOIN market_value_moves v
      ON v.region_id = s.region_id AND v.type_id = s.type_id
    WHERE s.region_id = sqlc.arg(region_id)
      AND s.sell_orders >= 5
      AND (s.sell_far & 1) = 0
      AND COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark) > 0
),
candidates AS (
    SELECT s.type_id, s.isk_traded_7d, s.avg_orders_7d,
           b.sort_by, b.mode, b.period, b.score
    FROM base s
    CROSS JOIN LATERAL (
        SELECT 'confirmed'::text AS sort_by, 'rising'::text AS mode, 1::integer AS period, CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.avg_vol_7d >= s.avg_vol_30d AND s.chg_1d > 0 THEN (ABS(s.chg_1d) / s.vol_norm) * s.liq_w * CASE WHEN s.signal = 'Stretched' THEN 0.7 ELSE 1.0 END END AS score
        UNION ALL SELECT 'confirmed', 'falling',  1,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.avg_vol_7d >= s.avg_vol_30d AND s.chg_1d < 0 THEN (ABS(s.chg_1d) / s.vol_norm) * s.liq_w * CASE WHEN s.signal = 'Rebound' THEN 0.7 ELSE 1.0 END END
        UNION ALL SELECT 'confirmed', 'rising',   7,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.avg_vol_7d >= s.avg_vol_30d AND s.mover_hold_days >= 4 AND s.chg_7d > 0 AND s.ma_trend > 0 THEN (ABS(s.chg_7d) / s.vol_norm) * s.liq_w * CASE WHEN s.signal = 'Stretched' THEN 0.7 ELSE 1.0 END END
        UNION ALL SELECT 'confirmed', 'falling',  7,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.avg_vol_7d >= s.avg_vol_30d AND s.mover_hold_days >= 4 AND s.chg_7d < 0 AND s.ma_trend < 0 THEN (ABS(s.chg_7d) / s.vol_norm) * s.liq_w * CASE WHEN s.signal = 'Rebound' THEN 0.7 ELSE 1.0 END END
        UNION ALL SELECT 'confirmed', 'both',     7,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.avg_vol_7d >= s.avg_vol_30d AND s.mover_hold_days >= 4 AND ((s.chg_7d > 0 AND s.ma_trend > 0) OR (s.chg_7d < 0 AND s.ma_trend < 0)) THEN (ABS(s.chg_7d) / s.vol_norm) * s.liq_w * CASE WHEN (s.chg_7d > 0 AND s.signal = 'Stretched') OR (s.chg_7d < 0 AND s.signal = 'Rebound') THEN 0.7 ELSE 1.0 END END
        UNION ALL SELECT 'confirmed', 'rising',   30, CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.avg_vol_7d >= s.avg_vol_30d AND s.chg_30d > 0 AND s.ma_trend > 0 THEN (ABS(s.chg_30d) / s.vol_norm) * s.liq_w * CASE WHEN s.signal = 'Stretched' THEN 0.7 ELSE 1.0 END END
        UNION ALL SELECT 'confirmed', 'falling',  30, CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.avg_vol_7d >= s.avg_vol_30d AND s.chg_30d < 0 AND s.ma_trend < 0 THEN (ABS(s.chg_30d) / s.vol_norm) * s.liq_w * CASE WHEN s.signal = 'Rebound' THEN 0.7 ELSE 1.0 END END
        UNION ALL SELECT 'confirmed', 'volatile', 0,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.swing_30d > 0 THEN s.swing_30d * s.liq_w END
        UNION ALL SELECT 'isk_move', 'rising',   1,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.chg_1d > 0 THEN ABS(s.mark - s.mark / (1.0 + s.chg_1d / 100.0)) * s.avg_vol_7d END
        UNION ALL SELECT 'isk_move', 'falling',  1,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.chg_1d < 0 AND s.chg_1d > -100.0 THEN ABS(s.mark - s.mark / (1.0 + s.chg_1d / 100.0)) * s.avg_vol_7d END
        UNION ALL SELECT 'isk_move', 'rising',   7,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.chg_7d > 0 THEN ABS(s.mark - s.mark / (1.0 + s.chg_7d / 100.0)) * s.avg_vol_7d END
        UNION ALL SELECT 'isk_move', 'falling',  7,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.chg_7d < 0 AND s.chg_7d > -100.0 THEN ABS(s.mark - s.mark / (1.0 + s.chg_7d / 100.0)) * s.avg_vol_7d END
        UNION ALL SELECT 'isk_move', 'both',     7,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.chg_7d <> 0 AND s.chg_7d > -100.0 THEN ABS(s.mark - s.mark / (1.0 + s.chg_7d / 100.0)) * s.avg_vol_7d END
        UNION ALL SELECT 'isk_move', 'rising',   30, CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.chg_30d > 0 THEN ABS(s.mark - s.mark / (1.0 + s.chg_30d / 100.0)) * s.avg_vol_7d END
        UNION ALL SELECT 'isk_move', 'falling',  30, CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.chg_30d < 0 AND s.chg_30d > -100.0 THEN ABS(s.mark - s.mark / (1.0 + s.chg_30d / 100.0)) * s.avg_vol_7d END
        UNION ALL SELECT 'isk_move', 'volatile', 0,  CASE WHEN s.trusted AND s.avg_vol_7d > 0 AND s.swing_30d > 0 THEN s.mark * s.avg_vol_7d * (s.swing_30d / 100.0) END
        UNION ALL SELECT 'spread_profit', 'rising',   1,  CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.chg_1d > 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'spread_profit', 'falling',  1,  CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.chg_1d < 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'spread_profit', 'rising',   7,  CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.chg_7d > 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'spread_profit', 'falling',  7,  CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.chg_7d < 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'spread_profit', 'both',     7,  CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.chg_7d <> 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'spread_profit', 'rising',   30, CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.chg_30d > 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'spread_profit', 'falling',  30, CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.chg_30d < 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'spread_profit', 'volatile', 0,  CASE WHEN s.trusted AND s.daily_spread_profit > 0 AND s.swing_30d > 0 THEN s.daily_spread_profit END
        UNION ALL SELECT 'raw_pct', 'rising',   1,  CASE WHEN s.chg_1d > 0 THEN s.chg_1d END
        UNION ALL SELECT 'raw_pct', 'falling',  1,  CASE WHEN s.chg_1d < 0 THEN -s.chg_1d END
        UNION ALL SELECT 'raw_pct', 'rising',   7,  CASE WHEN s.chg_7d > 0 THEN s.chg_7d END
        UNION ALL SELECT 'raw_pct', 'falling',  7,  CASE WHEN s.chg_7d < 0 THEN -s.chg_7d END
        UNION ALL SELECT 'raw_pct', 'both',     7,  CASE WHEN s.chg_7d <> 0 THEN ABS(s.chg_7d) END
        UNION ALL SELECT 'raw_pct', 'rising',   30, CASE WHEN s.chg_30d > 0 THEN s.chg_30d END
        UNION ALL SELECT 'raw_pct', 'falling',  30, CASE WHEN s.chg_30d < 0 THEN -s.chg_30d END
        UNION ALL SELECT 'raw_pct', 'volatile', 0,  CASE WHEN s.swing_30d > 0 THEN s.swing_30d END
    ) b
    WHERE b.score IS NOT NULL
      AND b.score > 0
),
ranked AS (
    SELECT sort_by, mode, period, type_id, score, isk_traded_7d, avg_orders_7d,
           ROW_NUMBER() OVER (PARTITION BY sort_by, mode, period ORDER BY score DESC, type_id ASC)::integer AS rank
    FROM candidates
),
fresh AS (
    SELECT sort_by, mode, period, rank, type_id, score, isk_traded_7d, avg_orders_7d
    FROM ranked
    WHERE sort_by <> 'raw_pct' OR rank <= 100 OR isk_traded_7d > 0
),
-- The merge (schema 218): a rank whose row did not change is not
-- touched at all, and only ranks that left the set are deleted, so
-- the table ends exactly as a full rebuild would leave it while an
-- unchanged region writes nothing. updated_at is when the row last
-- changed; the region's ranking time is market_movers_stamps.
-- The region's stored ranks are read once and hash-joined: a join
-- against the table probed its primary key once per fresh row (150k
-- probes for The Forge, a fifth of the run).
cur AS MATERIALIZED (
    SELECT sort_by, mode, period, rank, type_id, score, isk_traded_7d, avg_orders_7d
    FROM market_movers_ranked
    WHERE region_id = sqlc.arg(region_id)
),
upserted AS (
    INSERT INTO market_movers_ranked AS m (region_id, sort_by, mode, period, rank, type_id, score, isk_traded_7d, avg_orders_7d, updated_at)
    SELECT sqlc.arg(region_id), f.sort_by, f.mode, f.period, f.rank, f.type_id, f.score, f.isk_traded_7d, f.avg_orders_7d, sqlc.arg(now)
    FROM fresh f
    -- Unchanged rows are filtered out here, not by the conflict
    -- clause: ON CONFLICT locks every row it meets, and each lock is
    -- written to the WAL even when the update is skipped.
    LEFT JOIN cur
      ON cur.sort_by = f.sort_by AND cur.mode = f.mode
     AND cur.period = f.period AND cur.rank = f.rank
    WHERE cur.sort_by IS NULL
       OR (cur.type_id, cur.score, cur.isk_traded_7d, cur.avg_orders_7d)
          IS DISTINCT FROM (f.type_id, f.score, f.isk_traded_7d, f.avg_orders_7d)
    ON CONFLICT (region_id, sort_by, mode, period, rank) DO UPDATE SET
        type_id       = EXCLUDED.type_id,
        score         = EXCLUDED.score,
        isk_traded_7d = EXCLUDED.isk_traded_7d,
        avg_orders_7d = EXCLUDED.avg_orders_7d,
        updated_at    = EXCLUDED.updated_at
    WHERE (m.type_id, m.score, m.isk_traded_7d, m.avg_orders_7d)
          IS DISTINCT FROM (EXCLUDED.type_id, EXCLUDED.score, EXCLUDED.isk_traded_7d, EXCLUDED.avg_orders_7d)
    RETURNING 1
)
DELETE FROM market_movers_ranked m
WHERE m.region_id = sqlc.arg(region_id)
  AND NOT EXISTS (
      SELECT 1 FROM fresh f
      WHERE f.sort_by = m.sort_by AND f.mode = m.mode AND f.period = m.period AND f.rank = m.rank
  );

-- name: UpsertMarketMoversStamp :exec
-- When a region's movers were last ranked (schema 218), written once
-- per ranking whether or not any row changed.
INSERT INTO market_movers_stamps (region_id, ranked_at)
VALUES (sqlc.arg(region_id), sqlc.arg(ranked_at))
ON CONFLICT (region_id) DO UPDATE SET ranked_at = EXCLUDED.ranked_at;

-- name: ListRankedMarketMovers :many
-- Reads pre-ranked movers for the Trends screen and Market Movers widget
-- directly from market_movers_ranked in primary-key rank order with LIMIT.
-- The activity floors apply in every sort, raw % included. Prices are
-- the engine's: the value (Mark), its moves and line (market_value_moves)
-- and the hub's best orders; isk_move_7d is the value moved over 7 days
-- times units traded a day.
SELECT m.rank, m.score,
       s.type_id,
       COALESCE(p.mark, 0)::double precision AS value,
       COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark, 0)::double precision AS mark_unconstrained,
       COALESCE(p.ask_best, 0)::double precision AS best_sell,
       COALESCE(p.bid_best, 0)::double precision AS best_buy,
       COALESCE(p.flow_alpha, 0.5)::double precision AS flow_alpha,
       COALESCE(p.confidence, '')::text AS confidence,
       s.sell_orders, s.avg_daily_volume_30d,
       -- The moving-average trend (schema 220): MA7 against MA30, the
       -- unit-weighted 7 and 30-day traded averages.
       s.traded_avg_7d, s.traded_avg_30d,
       s.ma_trend_pct,
       s.mover_hold_days,
       tv.est_sell AS true_value,
       s.isk_traded_7d, s.avg_orders_7d, s.avg_vol_7d, s.avg_vol_30d,
       COALESCE(CASE WHEN v.chg_7d > -100.0 THEN ABS(COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark) - COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark) / (1.0 + v.chg_7d / 100.0)) * s.avg_vol_7d END, 0)::double precision AS isk_move_7d,
       s.daily_spread_profit, s.spread_pct, s.spread_widened, s.confirmed_hubs,
       v.chg_1d, v.chg_7d, v.chg_30d, COALESCE(s.volatility_30d, v.swing_30d) AS swing_30d, s.updated_at,
       COALESCE(v.spark_30d, '')::text AS spark_30d, COALESCE(v.low_30d, 0)::double precision AS low_30d,
       COALESCE(v.high_30d, 0)::double precision AS high_30d, COALESCE(v.mean_30d, 0)::double precision AS mean_30d,
       COALESCE(v.signal, '')::text AS signal, v.vs_value_pct, v.value_band
FROM market_movers_ranked m
JOIN market_region_stats s
  ON s.region_id = m.region_id AND s.type_id = m.type_id
LEFT JOIN market_item_prices p
  ON p.region_id = m.region_id AND p.type_id = m.type_id
LEFT JOIN market_value_moves v
  ON v.region_id = m.region_id AND v.type_id = m.type_id
LEFT JOIN true_values tv
  ON tv.type_id = m.type_id AND tv.sell_source <> ''
WHERE m.region_id = sqlc.arg(region_id)
  AND m.sort_by = sqlc.arg(sort_by)::text
  AND m.mode = sqlc.arg(mode)::text
  AND m.period = sqlc.arg(period)::int
  AND m.isk_traded_7d >= sqlc.arg(min_isk)::double precision
  AND m.avg_orders_7d >= sqlc.arg(min_trades)::double precision
  AND (sqlc.arg(signal_filter)::text = '' OR COALESCE(v.signal, '') = sqlc.arg(signal_filter)::text)
  AND (NOT sqlc.arg(multi_hub_only)::boolean OR s.confirmed_hubs >= 1)
  AND (NOT sqlc.arg(hide_buy_dump)::boolean OR COALESCE(p.flow_alpha, 0.5) >= 0.25)
ORDER BY m.rank
LIMIT sqlc.arg(row_cap)::bigint;

-- name: GetMarketTrendStamp :one
-- Checks whether pre-ranked movers exist for a region and when they were
-- last ranked (market_movers_stamps, schema 218), in two index probes.
SELECT st.ranked_at FROM market_movers_stamps st
WHERE st.region_id = sqlc.arg(region_id)
  AND EXISTS (SELECT 1 FROM market_movers_ranked m WHERE m.region_id = sqlc.arg(region_id));
-- name: ListSDERegionNames :many
SELECT region_id, name FROM sde_regions WHERE region_id = ANY(sqlc.arg(region_ids)::bigint[]);
-- name: ListMarketBrowseTypes :many
-- The market browser's item list: every marketable type under a
-- market group (its whole subtree; 0 = every group), with the
-- engine's best sell and buy orders at the region's hub (the item
-- page's own figures), its value's 7-day move (market_value_moves:
-- the hubs and the global market) and the region's stat pack row for
-- volume and swing, filtered by name and traded volume, sorted and
-- paged in SQL.
-- A type with no price lists with no figures and sorts after priced
-- ones. A type the region does not carry reads the global market's
-- rows (region 19000001: PLEX trades there and nowhere else).
WITH RECURSIVE tree AS (
    SELECT g.market_group_id FROM sde_market_groups g
    WHERE (sqlc.arg(group_id)::bigint = 0 AND g.parent_group_id = 0) OR g.market_group_id = sqlc.arg(group_id)::bigint
    UNION ALL
    SELECT c.market_group_id FROM sde_market_groups c JOIN tree t ON c.parent_group_id = t.market_group_id
)
SELECT t.type_id, t.name,
       COALESCE(NULLIF(rp.ask_best, 0), NULLIF(gp.ask_best, 0), 0)::float8 AS best_sell,
       COALESCE(NULLIF(rp.bid_best, 0), NULLIF(gp.bid_best, 0), 0)::float8 AS best_buy,
       COALESCE(rp.flow_alpha, gp.flow_alpha, 0.5)::float8 AS flow_alpha,
       COALESCE(rp.confidence, gp.confidence, '')::text AS confidence,
       COALESCE(rp.source, gp.source, '')::text AS source,
       COALESCE(rv.chg_7d, gv.chg_7d) AS value_chg_7d,
       -- The one volatility figure (schema 220): market_value_moves swing_30d.
       COALESCE(rv.swing_30d, gv.swing_30d) AS volatility_30d,
       COALESCE(NULLIF(rp.daily_volume_14d, 0), NULLIF(gp.daily_volume_14d, 0), rs.avg_daily_volume_30d, gs.avg_daily_volume_30d, 0)::float8 AS traded_per_day,
       COALESCE(rs.sell_orders, gs.sell_orders, 0)::bigint AS sell_orders
FROM sde_types t
LEFT JOIN market_item_prices rp ON rp.region_id = sqlc.arg(region_id)::bigint AND rp.type_id = t.type_id
LEFT JOIN market_item_prices gp ON gp.region_id = 19000001 AND gp.type_id = t.type_id AND rp.type_id IS NULL
LEFT JOIN market_region_stats rs ON rs.region_id = sqlc.arg(region_id)::bigint AND rs.type_id = t.type_id
LEFT JOIN market_region_stats gs ON gs.region_id = 19000001 AND gs.type_id = t.type_id AND rs.type_id IS NULL
LEFT JOIN market_value_moves rv ON rv.region_id = sqlc.arg(region_id)::bigint AND rv.type_id = t.type_id
LEFT JOIN market_value_moves gv ON gv.region_id = 19000001 AND gv.type_id = t.type_id AND rv.type_id IS NULL
WHERE t.published = 1 AND t.market_group_id IN (SELECT market_group_id FROM tree)
  AND (sqlc.arg(name_like)::text = '' OR t.name ILIKE sqlc.arg(name_like)::text)
  AND COALESCE(rs.avg_daily_volume_30d, gs.avg_daily_volume_30d, 0) >= sqlc.arg(min_volume)::float8
  AND (sqlc.arg(min_isk)::float8 <= 0 OR COALESCE(rs.isk_traded_7d, gs.isk_traded_7d, 0) >= sqlc.arg(min_isk)::float8)
  AND (sqlc.arg(min_trades)::float8 <= 0 OR COALESCE(rs.avg_orders_7d, gs.avg_orders_7d, 0) >= sqlc.arg(min_trades)::float8)
ORDER BY
  -- Best match (a name search's default): the exact name, then names
  -- that start with the words, then a word in the name that starts
  -- with them, then any name holding them; blueprints after their
  -- items unless the search asks for one; then what trades the most
  -- ISK a day.
  CASE WHEN sqlc.arg(sort)::text = 'match' THEN
    CASE WHEN lower(t.name) = sqlc.arg(match_name)::text THEN 0
         WHEN lower(t.name) LIKE sqlc.arg(match_prefix)::text THEN 1
         WHEN strpos(' ' || regexp_replace(lower(t.name), '[^a-z0-9]+', ' ', 'g'), ' ' || sqlc.arg(match_words)::text) > 0 THEN 2
         ELSE 3 END END,
  CASE WHEN sqlc.arg(sort)::text = 'match' AND strpos(sqlc.arg(match_name)::text, 'blueprint') = 0 AND lower(t.name) LIKE '% blueprint' THEN 1 END NULLS FIRST,
  CASE WHEN sqlc.arg(sort)::text = 'match' THEN NULLIF(COALESCE(rs.isk_traded_7d, gs.isk_traded_7d, 0), 0) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'name' THEN t.name END,
  CASE WHEN sqlc.arg(sort)::text = 'price' THEN NULLIF(COALESCE(NULLIF(rp.ask_best, 0), gp.ask_best), 0) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'cheap' THEN NULLIF(COALESCE(NULLIF(rp.ask_best, 0), gp.ask_best), 0) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'buy' THEN NULLIF(COALESCE(NULLIF(rp.bid_best, 0), gp.bid_best), 0) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'buycheap' THEN NULLIF(COALESCE(NULLIF(rp.bid_best, 0), gp.bid_best), 0) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'rising' THEN COALESCE(rv.chg_7d, gv.chg_7d) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'falling' THEN COALESCE(rv.chg_7d, gv.chg_7d) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'volume' THEN COALESCE(rs.avg_daily_volume_30d, gs.avg_daily_volume_30d) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'volatile' THEN COALESCE(rv.swing_30d, gv.swing_30d) END DESC NULLS LAST,
  t.name, t.type_id
LIMIT sqlc.arg(row_limit)::bigint OFFSET sqlc.arg(row_offset)::bigint;
-- name: CountMarketBrowseTypes :one
WITH RECURSIVE tree AS (
    SELECT g.market_group_id FROM sde_market_groups g
    WHERE (sqlc.arg(group_id)::bigint = 0 AND g.parent_group_id = 0) OR g.market_group_id = sqlc.arg(group_id)::bigint
    UNION ALL
    SELECT c.market_group_id FROM sde_market_groups c JOIN tree t ON c.parent_group_id = t.market_group_id
)
SELECT COUNT(*) FROM sde_types t
LEFT JOIN market_region_stats rs ON rs.region_id = sqlc.arg(region_id)::bigint AND rs.type_id = t.type_id
LEFT JOIN market_region_stats gs ON gs.region_id = 19000001 AND gs.type_id = t.type_id AND rs.type_id IS NULL
WHERE t.published = 1 AND t.market_group_id IN (SELECT market_group_id FROM tree)
  AND (sqlc.arg(name_like)::text = '' OR t.name ILIKE sqlc.arg(name_like)::text)
  AND COALESCE(rs.avg_daily_volume_30d, gs.avg_daily_volume_30d, 0) >= sqlc.arg(min_volume)::float8
  AND (sqlc.arg(min_isk)::float8 <= 0 OR COALESCE(rs.isk_traded_7d, gs.isk_traded_7d, 0) >= sqlc.arg(min_isk)::float8)
  AND (sqlc.arg(min_trades)::float8 <= 0 OR COALESCE(rs.avg_orders_7d, gs.avg_orders_7d, 0) >= sqlc.arg(min_trades)::float8);
-- name: UpdateOrderLifecycleBook :exec
-- The order-health pass's verdict on one open order's station book
-- (schema 105): beaten state and count, when it was beaten, what
-- beat it, the suggested reprice, and the margin at that price.
UPDATE order_lifecycle SET
    beaten_at = CASE
        WHEN sqlc.arg(beaten)::bigint = 1 AND (beaten_now = 0 OR beaten_at IS NULL) THEN sqlc.arg(checked_at)::timestamptz
        WHEN sqlc.arg(beaten)::bigint = 0 THEN NULL
        ELSE beaten_at END,
    beaten_now      = sqlc.arg(beaten)::bigint,
    outbid_events   = sqlc.arg(outbid_events)::bigint,
    beating_price   = sqlc.arg(beating_price)::float8,
    beating_volume  = sqlc.arg(beating_volume)::bigint,
    suggested_price = sqlc.arg(suggested_price)::float8,
    unit_cost       = sqlc.arg(unit_cost)::float8,
    margin_pct      = sqlc.narg(margin_pct)::float8,
    tax_rate        = sqlc.arg(tax_rate)::float8,
    beaten_checked  = sqlc.arg(checked_at)::timestamptz
WHERE character_id = sqlc.arg(character_id) AND order_id = sqlc.arg(order_id) AND closed_at IS NULL;
-- name: TouchOrderLifecycleChecked :exec
-- The book pass re-checked this order and its verdict stands: only
-- the freshness stamp moves, not the verdict columns.
UPDATE order_lifecycle SET beaten_checked = sqlc.arg(checked_at)::timestamptz
WHERE character_id = sqlc.arg(character_id) AND order_id = sqlc.arg(order_id) AND closed_at IS NULL;

-- name: ListBeatenOrders :many
-- The account's open orders beaten at their own station, most
-- recently beaten first: the My Orders page's beaten section.
SELECT l.character_id, c.name AS character_name, l.order_id, l.type_id, l.location_id, l.region_id,
       l.is_buy_order, l.listed_price, l.volume_total, l.volume_remain_last, l.beaten_at, l.outbid_events,
       l.beating_price, l.beating_volume, l.suggested_price, l.unit_cost, l.margin_pct, l.tax_rate, l.beaten_checked
FROM order_lifecycle l
JOIN characters c ON c.character_id = l.character_id
WHERE c.user_id = sqlc.arg(user_id) AND l.beaten_now = 1 AND l.closed_at IS NULL
  AND (sqlc.arg(character_id)::bigint = 0 OR l.character_id = sqlc.arg(character_id)::bigint)
ORDER BY l.beaten_at DESC NULLS LAST, l.order_id
LIMIT 100;
-- name: DetectMarketChanges :execrows
-- The change feed (schema 106) for one region, inside its sweep
-- transaction after the trend figures:
--   * price_up / price_down compare the 7-day moving average against
--     the 30-day one (traded_avg_7d vs traded_avg_30d: unit-weighted ESI
--     traded averages over windows ending at the last published day,
--     schema 220), gated by hub-scaled min_move and 3x the item's daily
--     volatility (market_value_moves swing_30d, the one volatility figure).
--   * supply_down and spread_wide compare current book supply and
--     spread against the trailing 7-day daily sweep median baseline.
--     The spread baseline reads the hub's daily bests (ask_best /
--     bid_best, schema 221), the same book spread_pct reads, never the
--     region-wide bests (range buys there can cross the hub's asks);
--     joke-bid days and spread_pct with a joke bid are left out.
--   * buy_gap: the hub's best buy is under a tenth of the value
--     (pricing.DegenerateBidRatio) while the item has sellers and trades:
--     the buy side is empty, a gap a buyer could fill. before is the
--     value (Mark), after the best buy order (0 with none). BuyRef is not
--     used: with no buy history it is the joke bid itself.
--   * Every kind enforces the shared min_isk (7d average ISK traded
--     per day) and min_trades (7d average trades per day) floors, needs
--     an engine value (Mark), and skips a row whose sell side is flagged
--     far (schema 204).
-- type_ids narrows it to the items a sweep wrote; empty means all.
-- Edge-triggered: a kind fires once, on the day it first clears its
-- threshold. While it keeps clearing it, the row goes to the open
-- event's day (an earlier row of the same kind seen within 48 hours),
-- so the conflict refreshes only that event's detected_at (last seen):
-- its figures stay the ones it fired with. A same-day sweep refines
-- that day's figures. After 48 quiet hours it can fire again.
INSERT INTO market_changes (region_id, type_id, day, kind, before, after, pct, detected_at)
SELECT sqlc.arg(region_id)::bigint, c.type_id, COALESCE(o.day, sqlc.arg(day)::text), c.kind, c.before, c.after, c.pct, sqlc.arg(now)::timestamptz
FROM (
    SELECT s.type_id, v.swing_30d, k.kind, k.before, k.after, k.pct
    FROM market_region_stats s
    JOIN market_item_prices p ON p.region_id = s.region_id AND p.type_id = s.type_id AND p.mark > 0
    LEFT JOIN market_value_moves v ON v.region_id = s.region_id AND v.type_id = s.type_id
    LEFT JOIN LATERAL (
        SELECT PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY dd.sell_volume)
                   FILTER (WHERE dd.sell_volume > 0)::double precision AS base_supply,
               PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY (dd.ask_best - dd.bid_best) / dd.bid_best * 100.0)
                   FILTER (WHERE dd.bid_best > 0 AND dd.ask_best > dd.bid_best
                     AND dd.bid_best >= 0.1 * COALESCE(NULLIF(dd.mark, 0), dd.ask_best))::double precision AS base_spread
        FROM market_region_stats_daily dd
        WHERE dd.region_id = s.region_id AND dd.type_id = s.type_id
          AND dd.day < sqlc.arg(day)::text
          AND dd.day >= to_char(sqlc.arg(day)::date - 7, 'YYYY-MM-DD')
    ) d ON true
    CROSS JOIN LATERAL (VALUES
        (CASE WHEN s.ma_trend_pct > 0 THEN 'price_up' ELSE 'price_down' END,
         CASE WHEN s.ma_trend_pct IS NOT NULL THEN s.traded_avg_30d END,
         CASE WHEN s.ma_trend_pct IS NOT NULL THEN s.traded_avg_7d END,
         s.ma_trend_pct),
        ('supply_down', d.base_supply, s.sell_volume::float8,
         CASE WHEN d.base_supply > 0 THEN (s.sell_volume::float8 - d.base_supply) / d.base_supply * 100.0 END),
        ('spread_wide',
         d.base_spread,
         s.spread_pct,
         CASE WHEN s.spread_pct IS NOT NULL AND d.base_spread IS NOT NULL THEN s.spread_pct - d.base_spread END),
        ('buy_gap',
         CASE WHEN p.ask_best > 0 AND p.bid_best < 0.1 * p.mark THEN p.mark END,
         CASE WHEN p.ask_best > 0 AND p.bid_best < 0.1 * p.mark THEN p.bid_best END,
         CASE WHEN p.ask_best > 0 AND p.bid_best < 0.1 * p.mark THEN (p.bid_best - p.mark) / p.mark * 100.0 END)
    ) AS k (kind, before, after, pct)
    WHERE s.region_id = sqlc.arg(region_id)::bigint
      AND (COALESCE(cardinality(sqlc.arg(type_ids)::bigint[]), 0) = 0 OR s.type_id = ANY(sqlc.arg(type_ids)::bigint[]))
      AND s.isk_traded_7d >= sqlc.arg(min_isk)::double precision
      AND s.avg_orders_7d >= sqlc.arg(min_trades)::double precision
      AND (s.sell_far & 1) = 0
) c
LEFT JOIN LATERAL (
    SELECT m.day FROM market_changes m
    WHERE m.region_id = sqlc.arg(region_id)::bigint AND m.type_id = c.type_id AND m.kind = c.kind
      AND m.day < sqlc.arg(day)::text
      AND m.detected_at >= sqlc.arg(now)::timestamptz - INTERVAL '48 hours'
    ORDER BY m.day DESC
    LIMIT 1
) o ON true
WHERE c.before IS NOT NULL AND c.after IS NOT NULL AND c.pct IS NOT NULL AND (
       (c.kind IN ('price_up', 'price_down') AND ABS(c.pct) >= GREATEST(sqlc.arg(min_move)::float8,
            3.0 * COALESCE(c.swing_30d, 0)))
    OR (c.kind = 'supply_down' AND c.before >= 10 AND c.pct <= -50)
    OR (c.kind = 'spread_wide' AND c.before > 0 AND c.after >= 10 AND c.after >= 2 * c.before)
    OR (c.kind = 'buy_gap' AND c.before > 0)
)
ON CONFLICT (region_id, type_id, day, kind) DO UPDATE SET
    before = CASE WHEN market_changes.day = sqlc.arg(day)::text THEN excluded.before ELSE market_changes.before END,
    after = CASE WHEN market_changes.day = sqlc.arg(day)::text THEN excluded.after ELSE market_changes.after END,
    pct = CASE WHEN market_changes.day = sqlc.arg(day)::text THEN excluded.pct ELSE market_changes.pct END,
    detected_at = excluded.detected_at;
-- name: PruneMarketChanges :exec
DELETE FROM market_changes WHERE region_id = $1 AND day < sqlc.arg(before_day)::text;
-- name: ListMarketChangesForRegion :many
-- A region's change feed from a day on, with the active ISK traded/day
-- and trades/day floors applied in SQL against market_region_stats.
-- Shared by the Trends change feed and the public market changes API.
SELECT c.type_id, c.day, c.kind, c.before, c.after, c.pct, c.detected_at,
       COALESCE(s.isk_traded_7d, 0)::double precision AS isk_traded_7d,
       COALESCE(s.avg_orders_7d, 0)::double precision AS avg_orders_7d,
       COALESCE(s.confirmed_hubs, 0)::bigint AS confirmed_hubs,
       COALESCE(s.spread_widened, false)::boolean AS spread_widened
FROM market_changes c
LEFT JOIN market_region_stats s
  ON s.region_id = c.region_id AND s.type_id = c.type_id
WHERE c.region_id = sqlc.arg(region_id)
  AND c.day >= sqlc.arg(since)::text
  AND (sqlc.arg(kind)::text = '' OR c.kind = sqlc.arg(kind)::text)
  AND (sqlc.arg(min_isk)::double precision <= 0 OR COALESCE(s.isk_traded_7d, 0) >= sqlc.arg(min_isk)::double precision)
  AND (sqlc.arg(min_trades)::double precision <= 0 OR COALESCE(s.avg_orders_7d, 0) >= sqlc.arg(min_trades)::double precision)
ORDER BY c.day DESC, ABS(c.pct) DESC, c.type_id
LIMIT sqlc.arg(row_limit)::bigint OFFSET sqlc.arg(row_offset)::bigint;
-- name: CountMarketChangesForRegion :one
-- How many rows ListMarketChangesForRegion pages through (same filters).
SELECT COUNT(*)::bigint
FROM market_changes c
LEFT JOIN market_region_stats s
  ON s.region_id = c.region_id AND s.type_id = c.type_id
WHERE c.region_id = sqlc.arg(region_id)
  AND c.day >= sqlc.arg(since)::text
  AND (sqlc.arg(kind)::text = '' OR c.kind = sqlc.arg(kind)::text)
  AND (sqlc.arg(min_isk)::double precision <= 0 OR COALESCE(s.isk_traded_7d, 0) >= sqlc.arg(min_isk)::double precision)
  AND (sqlc.arg(min_trades)::double precision <= 0 OR COALESCE(s.avg_orders_7d, 0) >= sqlc.arg(min_trades)::double precision);
-- name: ListMarketChangesForType :many
-- One type's recent changes in a region: the item page.
SELECT day, kind, before, after, pct, detected_at
FROM market_changes
WHERE region_id = $1 AND type_id = $2
ORDER BY day DESC, kind
LIMIT 20;
-- name: ListMarketChangesForWatchlist :many
-- Today's changes on a user's watched items (each in its watched
-- region): the notification pass.
SELECT m.type_id, m.region_id, m.day, m.kind, m.before, m.after, m.pct
FROM market_changes m
JOIN market_watchlist w ON w.type_id = m.type_id AND w.region_id = m.region_id
WHERE w.user_id = sqlc.arg(user_id) AND m.day >= sqlc.arg(since)::text
ORDER BY m.day DESC, m.type_id
LIMIT 100;
-- name: GetMarketValueWatch :one
-- A watched item's estimated value (the engine's Mark) and its 7- and
-- 30-day moves against its daily closes (market_value_moves), the
-- stored MA7-vs-MA30 trend of the traded price (schema 220), with when
-- its region's stats row was last swept (the later of its own
-- stamp and its region's).
SELECT p.mark, v.chg_7d, v.chg_30d, s.ma_trend_pct,
       CAST(GREATEST(s.swept_at, w.swept_at) AS timestamptz) AS swept_at
FROM market_item_prices p
JOIN market_region_stats s ON s.region_id = p.region_id AND s.type_id = p.type_id
LEFT JOIN market_value_moves v ON v.region_id = p.region_id AND v.type_id = p.type_id
LEFT JOIN market_region_sweeps w ON w.region_id = p.region_id
WHERE p.region_id = $1 AND p.type_id = $2;

-- name: ListMarketRegionStatsDailyMarks :many
-- One (region, type)'s estimated value daily closes (schema 215) from a
-- start day on: the item page's price history chart draws them beside
-- ESI's daily average. Bounded by the chart's own range.
SELECT day, mark
FROM market_region_stats_daily
WHERE region_id = sqlc.arg(region_id) AND type_id = sqlc.arg(type_id)
  AND day >= sqlc.arg(since)::text AND mark > 0
ORDER BY day;

-- name: ListMarketValueMovesByType :many
-- One type's stored value moves (schema 214) in the regions asked for:
-- the item page's regions table reads its 7-day value change here (the
-- live value against its daily close 7-9 days back), never at render.
SELECT region_id, chg_7d
FROM market_value_moves
WHERE type_id = sqlc.arg(type_id) AND region_id = ANY(sqlc.arg(region_ids)::bigint[]);

-- name: ListTypeTradedRegions :many
-- The regions where one type has traded over the last 30 days, The
-- Forge first, then by units traded a day: the item page charts its
-- price history in the first. Bounded by the market's regions.
SELECT region_id, avg_daily_volume_30d
FROM market_region_stats
WHERE type_id = sqlc.arg(type_id) AND avg_daily_volume_30d > 0
ORDER BY (region_id = 10000002) DESC, avg_daily_volume_30d DESC, region_id
LIMIT 5;

-- name: ListMarketValueMovesForTypes :many
-- The stored value moves and volatility (schemas 214, 220) and the hub
-- best moves (schema 222) for the types one request lists in one
-- region: the market API's trend figures and the item page's summary.
SELECT type_id, chg_1d, chg_7d, chg_30d, swing_30d,
       ask_chg_1d, ask_chg_7d, ask_chg_30d, bid_chg_1d, bid_chg_7d, bid_chg_30d,
       signal, vs_value_pct, value_band
FROM market_value_moves
WHERE region_id = sqlc.arg(region_id) AND type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: ListValueTrendForTypes :many
-- The estimated value (Mark), the stored VWAP (7d) / VWAP (30d) and
-- their trend (schema 220), the value's 7-day move and Volatility (30d)
-- (schema 214) and the stored true value (contract evidence; NULL with none) for a bounded
-- list of types in one region: Trade Ideas pairs momentum
-- with the value anchor (markethistory.ReadValueTrend) on its rows.
SELECT p.type_id, p.mark,
       COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark)::double precision AS mark_unconstrained,
       COALESCE(s.traded_avg_7d, 0)::double precision AS traded_avg_7d,
       COALESCE(s.traded_avg_30d, 0)::double precision AS traded_avg_30d,
       s.ma_trend_pct, v.chg_7d, v.swing_30d, COALESCE(v.signal, '')::text AS signal, v.vs_value_pct, v.value_band, tv.est_sell AS true_value
FROM market_item_prices p
LEFT JOIN market_region_stats s ON s.region_id = p.region_id AND s.type_id = p.type_id
LEFT JOIN market_value_moves v ON v.region_id = p.region_id AND v.type_id = p.type_id
LEFT JOIN true_values tv ON tv.type_id = p.type_id AND tv.sell_source <> ''
WHERE p.region_id = sqlc.arg(region_id) AND p.type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: ListTradeIdeasSupplement :many
-- Wide-margin and thin-book Forge station opportunities passing the same
-- depth, liquidity, and outlier guards as ListScannerOpportunities,
-- ranked by gross spread % so niche flips and supply-gap candidates
-- reach Trade Ideas alongside the highest raw-ISK-profit items.
SELECT type_id, location_id, best_sell, best_buy, sell_volume, buy_volume, daily_volume
FROM (
    SELECT ss.type_id, ss.location_id,
           ss.best_sell::double precision AS best_sell,
           ss.best_buy::double precision AS best_buy,
           ss.sell_volume,
           ss.buy_volume,
           COALESCE(rs.avg_daily_volume, 0)::double precision AS daily_volume,
           (ss.best_sell - ss.best_buy) / ss.best_buy * 100.0 AS spread_pct
    FROM market_station_stats ss
    LEFT JOIN market_region_stats rs ON rs.region_id = ss.region_id AND rs.type_id = ss.type_id
    LEFT JOIN market_item_prices p ON p.region_id = ss.region_id AND p.type_id = ss.type_id
    WHERE ss.region_id = $1
      AND ss.best_buy > 0
      AND ss.best_sell > ss.best_buy
      AND ss.sell_orders >= 3
      AND ss.buy_orders >= 3
      AND (ss.best_sell - ss.best_buy) / ss.best_buy * 100.0 >= sqlc.arg(min_spread)
      AND COALESCE(rs.avg_daily_volume, 0) > 0
      AND (sqlc.arg(min_isk)::double precision <= 0 OR COALESCE(rs.isk_traded_7d, 0) >= sqlc.arg(min_isk)::double precision)
      AND LEAST(COALESCE(rs.avg_daily_volume, 0), ss.sell_volume::double precision, ss.buy_volume::double precision) > 0
      AND (COALESCE(p.mark, 0) <= 0 OR ss.best_sell <= p.mark * 10)
      AND (COALESCE(p.mark, 0) <= 0 OR ss.best_buy >= 0.1 * p.mark)
      AND (COALESCE(p.sell, 0) <= 0 OR ss.best_buy <= p.sell)
      AND (COALESCE(rs.sell_far, 0) & 2) = 0
      AND (COALESCE(rs.buy_far, 0) & 2) = 0
      AND (p.type_id IS NULL OR (
          p.sell_near_orders >= 2 AND p.buy_near_orders >= 2
          AND p.sell_trust >= 0.25 AND p.buy_trust >= 0.25
          AND (p.sell <= 0 OR ABS(p.raw_best_sell - p.sell) / p.sell <= 0.25)
          AND (p.buy <= 0 OR ABS(p.raw_best_buy - p.buy) / p.buy <= 0.25)
      ))
) ranked
ORDER BY spread_pct DESC, type_id, location_id
LIMIT sqlc.arg(row_cap)::bigint;

-- name: ListTradeIdeasEnrichment :many
-- Precomputed station-book depth, 12-hour undercut heat, regional
-- turnover, volume acceleration, volatility, fair value, momentum,
-- and contract true value for a bounded candidate set in one region.
SELECT ss.location_id, ss.type_id,
       ss.sell_orders, ss.buy_orders,
       COALESCE((SELECT SUM(h.beats_12h) FROM market_station_heat h
                 WHERE h.location_id = ss.location_id AND h.type_id = ss.type_id), 0)::bigint AS beats_12h,
       COALESCE(s.isk_traded_7d, 0)::double precision AS isk_traded_7d,
       COALESCE(s.avg_orders_7d, 0)::double precision AS avg_orders_7d,
       COALESCE(s.avg_vol_7d, 0)::double precision AS avg_vol_7d,
       COALESCE(s.avg_vol_30d, 0)::double precision AS avg_vol_30d,
       COALESCE(s.traded_avg_7d, 0)::double precision AS traded_avg_7d,
       COALESCE(s.traded_avg_30d, 0)::double precision AS traded_avg_30d,
       s.ma_trend_pct,
       COALESCE(p.mark, 0)::double precision AS mark,
       COALESCE(NULLIF(p.mark_unconstrained, 0), p.mark, 0)::double precision AS mark_unconstrained,
       v.chg_7d, v.chg_30d, v.swing_30d,
       COALESCE(v.signal, '')::text AS signal, v.vs_value_pct, v.value_band,
       tv.est_sell AS true_value
FROM market_station_stats ss
LEFT JOIN market_region_stats s ON s.region_id = ss.region_id AND s.type_id = ss.type_id
LEFT JOIN market_item_prices p ON p.region_id = ss.region_id AND p.type_id = ss.type_id
LEFT JOIN market_value_moves v ON v.region_id = ss.region_id AND v.type_id = ss.type_id
LEFT JOIN true_values tv ON tv.type_id = ss.type_id AND tv.sell_source <> ''
WHERE ss.region_id = sqlc.arg(region_id)
  AND ss.type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND ss.location_id = ANY(sqlc.arg(location_ids)::bigint[]);

-- name: ListTradeIdeasHubArb :many
-- Fresh, liquid destination-hub sell prices for a bounded list of
-- candidate types, using the same trust and liquidity floors as
-- ListTradefinderRoutes so Trade Ideas can spot real inter-hub spreads.
SELECT dp.type_id, dp.region_id,
       dp.ask_best::double precision AS ask_best,
       ds.avg_daily_volume::double precision AS avg_daily_volume,
       ds.isk_traded_7d::double precision AS isk_traded_7d
FROM market_item_prices dp
JOIN market_region_stats ds ON ds.region_id = dp.region_id AND ds.type_id = dp.type_id
WHERE dp.region_id = ANY(sqlc.arg(dest_regions)::bigint[])
  AND dp.type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND dp.ask_best > 0
  AND ds.updated_at >= sqlc.arg(cutoff)
  AND (ds.sell_far & 2) = 0
  AND dp.sell_near_orders >= 2
  AND dp.sell_trust >= 0.25
  AND (dp.sell <= 0 OR ABS(dp.raw_best_sell - dp.sell) / dp.sell <= 0.25)
  AND ds.avg_daily_volume > 0
  AND ds.isk_traded_7d >= sqlc.arg(min_isk)::double precision
  AND ds.avg_orders_7d >= sqlc.arg(min_trades)::double precision;
