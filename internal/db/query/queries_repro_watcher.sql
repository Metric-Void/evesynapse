-- Repro Watcher: saved comparison profiles and the stored-quote reads a
-- run ranks. Source quotes come from the regional top book
-- (market_book_orders, rank 0) and the per-location bests the sweep
-- distills from the full book (market_station_stats); the Jita 4-4
-- benchmark is the same station-stats table pinned to one location.

-- name: ListReproWatcherProfiles :many
SELECT id, user_id, name, revision, updated_at
FROM repro_watcher_profiles WHERE user_id = $1 ORDER BY name, id;

-- name: GetReproWatcherProfile :one
SELECT id, name, revision, settings
FROM repro_watcher_profiles WHERE id = $1 AND user_id = $2;

-- name: CreateReproWatcherProfile :one
INSERT INTO repro_watcher_profiles (user_id, name, settings)
SELECT sqlc.arg(user_id)::bigint, sqlc.arg(name)::text, sqlc.arg(settings)::jsonb
WHERE (SELECT COUNT(*) FROM repro_watcher_profiles WHERE user_id = sqlc.arg(user_id)) < 20
RETURNING id;

-- name: UpdateReproWatcherProfile :execrows
UPDATE repro_watcher_profiles
SET name = sqlc.arg(name)::text, settings = sqlc.arg(settings)::jsonb,
    revision = revision + 1, updated_at = now()
WHERE id = sqlc.arg(id)::bigint AND user_id = sqlc.arg(user_id)::bigint
  AND revision = sqlc.arg(revision)::bigint;

-- name: DeleteReproWatcherProfile :execrows
DELETE FROM repro_watcher_profiles
WHERE id = sqlc.arg(id)::bigint AND user_id = sqlc.arg(user_id)::bigint
  AND revision = sqlc.arg(revision)::bigint;

-- The catalog: published market types with at least one positive
-- reprocessing output, with the physics and meta tier the comparison
-- calculates from. Scoped to the market groups the picker resolved.
-- name: ListReproWatcherCatalog :many
SELECT t.type_id, t.name, t.market_group_id, p.volume, p.portion_size,
       COALESCE(m.meta_group_id, 0) AS meta_group_id
FROM sde_types t
JOIN sde_type_physics p ON p.type_id = t.type_id
LEFT JOIN sde_meta_types m ON m.type_id = t.type_id
WHERE t.published = 1 AND t.market_group_id = ANY(sqlc.arg(market_group_ids)::bigint[])
  AND EXISTS (SELECT 1 FROM sde_reprocessing r WHERE r.type_id = t.type_id AND r.quantity > 0)
ORDER BY t.type_id;

-- Every market group, for building the picker's tree and resolving a
-- checked group to its subtree.
-- name: ListReproWatcherMarketGroups :many
SELECT market_group_id, COALESCE(parent_group_id, 0) AS parent_group_id, name
FROM sde_market_groups
ORDER BY market_group_id;

-- Catalog counts per market group, so the tree lists only subtrees
-- that hold reprocessable items and quick toggles can split each ore
-- family by its compressed prefix.
-- name: CountReproWatcherTypesByMarketGroup :many
SELECT t.market_group_id, COUNT(*)::bigint AS types
FROM sde_types t
WHERE t.published = 1 AND t.market_group_id > 0
  AND EXISTS (SELECT 1 FROM sde_reprocessing r WHERE r.type_id = t.type_id AND r.quantity > 0)
GROUP BY t.market_group_id;

-- The regional top book's best order per side for a batch of types:
-- rank 0 is the lowest sell and the highest buy that passed the
-- engine's margin-scam hygiene when the sweep stored it.
-- The source bands one order location sits in, an NPC station or a
-- player structure alike: highsec at 0.5 and above, lowsec to 0.1,
-- everything below is nullsec. "unknown" is a location whose system
-- nobody has resolved; it belongs to no band.
-- name: ListReproWatcherRegionBests :many
-- Per (region, type, side) the best stored order inside the ticked
-- security bands. An empty (or NULL) band list admits every order:
-- with all bands ticked the best stored order is rank zero, exactly
-- the old top-of-book read, because the stored ranks follow the
-- price. Reading every rank (not just zero) lets a region whose top
-- order sits outside the bands fall through to its best allowed one.
SELECT region_id, type_id, is_buy_order, price, location_id
FROM (
  SELECT DISTINCT ON (b.region_id, b.type_id, b.is_buy_order)
    b.region_id, b.type_id, b.is_buy_order, b.price, b.location_id
  FROM market_book_orders b
  LEFT JOIN sde_stations st ON st.station_id = b.location_id
  LEFT JOIN structure_context sc ON sc.structure_id = b.location_id
  LEFT JOIN sde_systems sys ON sys.system_id = COALESCE(st.system_id, sc.system_id)
  WHERE b.region_id = ANY(sqlc.arg(region_ids)::bigint[])
    AND b.type_id = ANY(sqlc.arg(type_ids)::bigint[])
    AND (COALESCE(cardinality(sqlc.arg(securities)::text[]), 0) = 0 OR CASE
      WHEN sys.security >= 0.5 THEN 'highsec'
      WHEN sys.security >= 0.1 THEN 'lowsec'
      WHEN sys.security IS NOT NULL THEN 'nullsec'
      ELSE 'unknown' END = ANY(sqlc.arg(securities)::text[]))
  ORDER BY b.region_id, b.type_id, b.is_buy_order,
    (CASE WHEN b.is_buy_order = 1 THEN -b.price ELSE b.price END), b.rank, b.location_id
) best
ORDER BY region_id, type_id, is_buy_order;

-- name: ListReproWatcherOrders :many
-- Match RegionBests' band filter before limiting the regional snapshot.
SELECT b.price, b.volume_remain, b.location_id, s.swept_at
FROM market_book_orders b
JOIN market_region_sweeps s ON s.region_id = b.region_id
LEFT JOIN sde_stations st ON st.station_id = b.location_id
LEFT JOIN structure_context sc ON sc.structure_id = b.location_id
LEFT JOIN sde_systems sys ON sys.system_id = COALESCE(st.system_id, sc.system_id)
WHERE b.region_id = sqlc.arg(region_id) AND b.type_id = sqlc.arg(type_id)
  AND b.is_buy_order = sqlc.arg(is_buy_order)
  AND (COALESCE(cardinality(sqlc.arg(securities)::text[]), 0) = 0 OR CASE
    WHEN sys.security >= 0.5 THEN 'highsec'
    WHEN sys.security >= 0.1 THEN 'lowsec'
    WHEN sys.security IS NOT NULL THEN 'nullsec'
    ELSE 'unknown' END = ANY(sqlc.arg(securities)::text[]))
ORDER BY b.rank
LIMIT 10;

-- Regional input-item trading totals for exact (region, type) pairs
-- across two optional inclusive date windows (the previous N complete
-- UTC days): region_ids and type_ids are parallel arrays, each position
-- one wanted pair, not a region x type cross-product. Both windows
-- end yesterday. Read the longer range once, limiting only the
-- shorter aggregates. ISO date text sorts bytewise; use the default
-- collation for the indexed bounds. Units is summed daily volume, turnover the
-- estimated ISK traded sum(volume * average), and days the stored row
-- count (date is part of the primary key, so no DISTINCT is needed).
-- A missing pair means neither window has any stored rows;
-- zero units means no stored volume. No ordering is needed.
-- name: ListReproWatcherHistoryTotals :many
SELECT h.region_id, h.type_id,
       SUM(h.volume)::bigint AS units,
       SUM(h.volume * h.average)::float8 AS turnover,
       COUNT(*)::bigint AS days,
       COALESCE(SUM(h.volume) FILTER (WHERE h.date COLLATE "C" >= sqlc.arg(short_start)::text), 0)::bigint AS short_units,
       COALESCE(SUM(h.volume * h.average) FILTER (WHERE h.date COLLATE "C" >= sqlc.arg(short_start)::text), 0)::float8 AS short_turnover,
       COUNT(*) FILTER (WHERE h.date COLLATE "C" >= sqlc.arg(short_start)::text)::bigint AS short_days
FROM (
  SELECT CAST(unnest(sqlc.arg(region_ids)::bigint[]) AS bigint) AS region_id,
         CAST(unnest(sqlc.arg(type_ids)::bigint[]) AS bigint) AS type_id
) w
JOIN market_history h ON h.region_id = w.region_id AND h.type_id = w.type_id
WHERE h.date BETWEEN sqlc.arg(start_date)::text AND sqlc.arg(end_date)::text
GROUP BY h.region_id, h.type_id;

-- Per (region, type) the best sell and best buy among a set of
-- selected locations, each side's winning location kept: the sweep
-- distilled these from the full regional book, so a station's best
-- counts even when no order of it made the region's top book.
-- side: 0 = sell (lowest price wins), 1 = buy (highest price wins).
-- The chosen security bands apply here too: a place in a system
-- outside them is no source, however explicitly it was picked.
-- name: ListReproWatcherLocationBests :many
SELECT region_id, type_id, side, price, location_id
FROM (
  SELECT DISTINCT ON (region_id, type_id, side) region_id, type_id, side, price, location_id
  FROM (
    SELECT s.region_id, s.type_id, 0::bigint AS side, s.best_sell AS price, s.location_id
    FROM market_station_stats s
    LEFT JOIN sde_stations st ON st.station_id = s.location_id
    LEFT JOIN structure_context sc ON sc.structure_id = s.location_id
    LEFT JOIN sde_systems sys ON sys.system_id = COALESCE(st.system_id, sc.system_id)
    WHERE s.location_id = ANY(sqlc.arg(location_ids)::bigint[])
      AND s.type_id = ANY(sqlc.arg(type_ids)::bigint[]) AND s.best_sell > 0
      AND (COALESCE(cardinality(sqlc.arg(securities)::text[]), 0) = 0 OR CASE
        WHEN sys.security >= 0.5 THEN 'highsec'
        WHEN sys.security >= 0.1 THEN 'lowsec'
        WHEN sys.security IS NOT NULL THEN 'nullsec'
        ELSE 'unknown' END = ANY(sqlc.arg(securities)::text[]))
    UNION ALL
    SELECT s.region_id, s.type_id, 1::bigint AS side, s.best_buy AS price, s.location_id
    FROM market_station_stats s
    LEFT JOIN sde_stations st ON st.station_id = s.location_id
    LEFT JOIN structure_context sc ON sc.structure_id = s.location_id
    LEFT JOIN sde_systems sys ON sys.system_id = COALESCE(st.system_id, sc.system_id)
    WHERE s.location_id = ANY(sqlc.arg(location_ids)::bigint[])
      AND s.type_id = ANY(sqlc.arg(type_ids)::bigint[]) AND s.best_buy > 0
      AND (COALESCE(cardinality(sqlc.arg(securities)::text[]), 0) = 0 OR CASE
        WHEN sys.security >= 0.5 THEN 'highsec'
        WHEN sys.security >= 0.1 THEN 'lowsec'
        WHEN sys.security IS NOT NULL THEN 'nullsec'
        ELSE 'unknown' END = ANY(sqlc.arg(securities)::text[]))
  ) q
  ORDER BY region_id, type_id, side, (CASE WHEN side = 1 THEN -price ELSE price END), location_id
) best
ORDER BY region_id, type_id, side;

-- One location's stored bests for a batch of types: the Jita 4-4
-- benchmark reads its output quotes and courier basis here.
-- name: ListReproWatcherStationBests :many
SELECT type_id, best_sell, best_buy
FROM market_station_stats
WHERE location_id = sqlc.arg(location_id)::bigint AND type_id = ANY(sqlc.arg(type_ids)::bigint[])
ORDER BY type_id;

-- Which of these materials are market-traded types: published and
-- in a market group. A recipe output outside that set has no market
-- value at all, however plausibly its stale order rows read: the
-- decompressed dregs of compressed gas are published out of the
-- market while their orders linger.
-- name: ListReproWatcherMarketMaterials :many
SELECT type_id, (published = 1 AND market_group_id > 0) AS market
FROM sde_types
WHERE type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- Location picker feeds: NPC stations by name, publicly dockable
-- player structures by their resolved name (a public structure whose
-- name nobody has resolved is matched by exact ID only, server-side).
-- name: SuggestReproWatcherStations :many
SELECT station_id, name FROM sde_stations
WHERE strpos(lower(name), lower(sqlc.arg(term)::text)) > 0
ORDER BY (lower(name) = lower(sqlc.arg(term)::text)) DESC, name, station_id
LIMIT 8;

-- name: SuggestReproWatcherStructures :many
SELECT ps.structure_id, sn.name
FROM public_structures ps
JOIN structure_names sn ON sn.structure_id = ps.structure_id
WHERE sn.state = 'resolved' AND sn.name <> ''
  AND lower(sn.name) LIKE '%' || lower(sqlc.arg(term)::text) || '%'
ORDER BY (lower(sn.name) = lower(sqlc.arg(term)::text)) DESC, sn.name
LIMIT 6;

-- A submitted structure ID is usable only while CCP's public list
-- still carries it; the row's location label comes from the name
-- caches later, not from here.
-- name: GetReproWatcherPublicStructure :one
SELECT structure_id FROM public_structures WHERE structure_id = $1;

-- After the public-directory refresh: quoted player structures whose
-- name no character has resolved yet, oldest id first, bounded so one
-- refresh queues a batch rather than the backlog.
-- name: ListUnresolvedQuotedPublicStructures :many
SELECT ps.structure_id
FROM public_structures ps
LEFT JOIN structure_names sn ON sn.structure_id = ps.structure_id
WHERE sn.structure_id IS NULL
  AND EXISTS (SELECT 1 FROM market_station_stats s
              WHERE s.location_id = ps.structure_id AND (s.best_buy > 0 OR s.best_sell > 0))
ORDER BY ps.structure_id
LIMIT sqlc.arg(row_limit)::bigint;

-- The picker tree's leaves: every published reprocessable type with
-- its group and meta, unfiltered — the picker itself trims to the
-- chosen tiers. Same shape as the catalog read.
-- name: ListReproWatcherTreeTypes :many
SELECT t.type_id, t.name, t.market_group_id, COALESCE(m.meta_group_id, 0) AS meta_group_id
FROM sde_types t
LEFT JOIN sde_meta_types m ON m.type_id = t.type_id
WHERE t.published = 1 AND t.market_group_id > 0
  AND EXISTS (SELECT 1 FROM sde_reprocessing r WHERE r.type_id = t.type_id AND r.quantity > 0)
ORDER BY t.name, t.type_id;

-- The catalog rows for individually picked types, for a run whose
-- selection lists items outside the ticked groups.
-- name: ListReproWatcherCatalogByTypes :many
SELECT t.type_id, t.name, t.market_group_id, p.volume, p.portion_size,
       COALESCE(m.meta_group_id, 0) AS meta_group_id
FROM sde_types t
JOIN sde_type_physics p ON p.type_id = t.type_id
LEFT JOIN sde_meta_types m ON m.type_id = t.type_id
WHERE t.published = 1
  AND t.type_id = ANY(sqlc.arg(type_ids)::bigint[])
  AND EXISTS (SELECT 1 FROM sde_reprocessing r WHERE r.type_id = t.type_id AND r.quantity > 0)
ORDER BY t.type_id;
