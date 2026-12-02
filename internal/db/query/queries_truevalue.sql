-- True values (schema 051): the worker's bottom-up price per
-- manufacturable type. build_cost is the per-unit cost of
-- building the type at the standard pricing profile (0 for
-- types with no manufacturing blueprint, priced from contract
-- evidence alone); est_sell is the estimated sell price for
-- types with no real market -- NULL until an evidence tier
-- stands behind a figure, because a build cost is a cost and
-- is never stored as a sell price. sell_samples counts the
-- samples behind est_sell (while it is NULL, every fresh
-- sample seen); sell_source names that tier (schema 052):
-- 'fulfilled' (linked characters' finished contracts --
-- certain sales), 'vanished' (watched listings gone before
-- expiry -- likely sold), 'listing' (live public asks),
-- '' while no tier has spoken.
-- Consumers resolve: The Forge's swept typical sell, then
-- est_sell, then unpriced (the guide average is never a price).
-- Written only by the worker's true-value pass.

-- The pass's writes in one statement: the rows whose values moved.
-- An estimate is present where has_est is set (arrays carry no
-- nulls).
-- name: UpsertTrueValues :exec
INSERT INTO true_values (type_id, build_cost, est_sell, sell_samples, computed_at, profile_version, sell_source)
SELECT r.type_id, r.build_cost, CASE WHEN r.has_est THEN r.est_sell END, r.sell_samples,
       sqlc.arg(computed_at)::timestamptz, sqlc.arg(profile_version)::bigint, r.sell_source
FROM (SELECT unnest(sqlc.arg(type_ids)::bigint[]) AS type_id, unnest(sqlc.arg(build_costs)::float8[]) AS build_cost,
             unnest(sqlc.arg(est_sells)::float8[]) AS est_sell, unnest(sqlc.arg(has_ests)::bool[]) AS has_est,
             unnest(sqlc.arg(sell_samples)::bigint[]) AS sell_samples, unnest(sqlc.arg(sell_sources)::text[]) AS sell_source) r
ON CONFLICT (type_id) DO UPDATE SET
    build_cost = EXCLUDED.build_cost,
    est_sell = EXCLUDED.est_sell,
    sell_samples = EXCLUDED.sell_samples,
    computed_at = EXCLUDED.computed_at,
    profile_version = EXCLUDED.profile_version,
    sell_source = EXCLUDED.sell_source;

-- name: GetTrueValue :one
SELECT type_id, build_cost, est_sell, sell_samples, computed_at, profile_version, sell_source,
       ask_low, ask_high, ask_count
FROM true_values
WHERE type_id = $1;

-- name: ListTrueValues :many
SELECT type_id, build_cost, est_sell, sell_samples, computed_at, profile_version, sell_source,
       ask_low, ask_high, ask_count
FROM true_values
ORDER BY type_id;

-- name: RefreshTrueValueAsks :exec
-- The live single-item asks behind every type the pass left
-- unpriced (schema 137): lowest, highest and count of the public
-- contracts still listed. Priced types and types with no live ask
-- carry none. Readers show these as unverified asks, never as a
-- price. Only rows whose asks moved are written.
WITH asks AS (
    SELECT o.type_id, MIN(o.listed_price) AS lo, MAX(o.listed_price) AS hi, COUNT(*) AS n
    FROM true_value_contract_observations o
    WHERE o.vanished_at IS NULL AND o.expires_at > now()
      AND o.shape = 'single' AND o.listed_price > 0
    GROUP BY o.type_id
),
want AS (
    SELECT t.type_id, a.lo, a.hi, COALESCE(a.n, 0) AS n
    FROM true_values t
    LEFT JOIN asks a ON a.type_id = t.type_id AND t.est_sell IS NULL
)
UPDATE true_values v
SET ask_low = w.lo, ask_high = w.hi, ask_count = w.n
FROM want w
WHERE v.type_id = w.type_id
  AND (v.ask_count <> w.n OR v.ask_low IS DISTINCT FROM w.lo OR v.ask_high IS DISTINCT FROM w.hi);

-- Contract observations (schema 052): the crawl's memory of
-- every public contract the sampler accepted, kept so later
-- exit probes can tell whether the listing sold. A
-- listing that disappears well before its expiry is marked
-- vanished (probable-sale evidence); rows are bookkeeping
-- only and are never read by a page.

-- The pass's observation writes in one statement: the listings
-- whose shape or sample moved since it last wrote them.
-- name: UpsertTVContractObservations :exec
INSERT INTO true_value_contract_observations
    (contract_id, region_id, type_id, shape, listed_price, sample_price, first_seen_at, last_seen_at, expires_at)
SELECT o.contract_id, o.region_id, o.type_id, o.shape, o.listed_price, o.sample_price, o.first_seen_at, o.first_seen_at, o.expires_at
FROM (SELECT unnest(sqlc.arg(contract_ids)::bigint[]) AS contract_id, unnest(sqlc.arg(region_ids)::bigint[]) AS region_id,
             unnest(sqlc.arg(type_ids)::bigint[]) AS type_id, unnest(sqlc.arg(shapes)::text[]) AS shape,
             unnest(sqlc.arg(listed_prices)::float8[]) AS listed_price, unnest(sqlc.arg(sample_prices)::float8[]) AS sample_price,
             unnest(sqlc.arg(first_seen_ats)::timestamptz[]) AS first_seen_at, unnest(sqlc.arg(expires_ats)::timestamptz[]) AS expires_at) o
ON CONFLICT (contract_id) DO UPDATE SET
    region_id = EXCLUDED.region_id,
    type_id = EXCLUDED.type_id,
    shape = EXCLUDED.shape,
    listed_price = EXCLUDED.listed_price,
    sample_price = EXCLUDED.sample_price,
    last_seen_at = EXCLUDED.last_seen_at,
    expires_at = EXCLUDED.expires_at;

-- name: ListTVContractObservationsByRegion :many
SELECT contract_id, region_id, type_id, shape, listed_price, sample_price, first_seen_at, last_seen_at, expires_at, vanished_at, sold, exit_status, exit_probed_at, is_copy, runs, me, te, issuer_id
FROM true_value_contract_observations
WHERE region_id = $1 AND vanished_at IS NULL AND exit_probed_at IS NULL
  AND shape NOT IN ('bp_copy', 'bp_research')
ORDER BY last_seen_at;

-- name: TouchTVContractObservation :exec
UPDATE true_value_contract_observations
SET last_seen_at = $2
WHERE contract_id = $1;

-- name: MarkTVContractObservationVanished :exec
UPDATE true_value_contract_observations
SET vanished_at = $2
WHERE contract_id = $1;

-- A watched listing ESI confirmed accepted (schema 070).
-- name: MarkTVContractObservationSold :exec
UPDATE true_value_contract_observations
SET vanished_at = $2, sold = TRUE
WHERE contract_id = $1;

-- name: DeleteTVContractObservation :exec
DELETE FROM true_value_contract_observations
WHERE contract_id = $1;

-- name: ListTVVanishedSamplesSince :many
SELECT contract_id, type_id, sample_price, vanished_at, sold
FROM true_value_contract_observations
WHERE vanished_at IS NOT NULL AND vanished_at >= $1
  AND shape NOT IN ('bp_copy', 'bp_research')
ORDER BY type_id, vanished_at;

-- Departed contracts awaiting their exit probe: watched
-- observations (the ones the corpus miner records) whose
-- contract has left the stored public-contract
-- corpus -- gone from it, or kept there stamped departed
-- (schema 096) -- and whose expiry is still near enough for
-- ESI to answer whether it was accepted (a 204 before expiry
-- is a sale; see pub_contracts_sales.go). Freshest departures
-- first: ESI's memory of an accepted contract fades.
-- Blueprint observations are excluded: their departures are
-- marked directly from pub_contracts with zero ESI probes.
-- name: ListTVExitProbes :many
SELECT o.contract_id, o.expires_at, o.type_id, o.sample_price, o.first_seen_at
FROM true_value_contract_observations o
WHERE o.vanished_at IS NULL AND o.exit_probed_at IS NULL
  AND o.shape NOT IN ('bp_copy', 'bp_research')
  AND o.expires_at > sqlc.arg(probe_after)::timestamptz
  AND NOT EXISTS (SELECT 1 FROM pub_contracts c WHERE c.contract_id = o.contract_id
                  AND c.departed_at IS NULL)
ORDER BY o.last_seen_at DESC
LIMIT sqlc.arg(max_rows)::bigint;

-- name: PurgeTVContractObservations :exec
DELETE FROM true_value_contract_observations
WHERE (vanished_at IS NULL AND expires_at < sqlc.arg(expired_before)::timestamptz)
   OR (vanished_at IS NOT NULL
       AND shape NOT IN ('bp_copy', 'bp_research')
       AND vanished_at < sqlc.arg(vanished_before)::timestamptz)
   OR (vanished_at IS NOT NULL
       AND shape IN ('bp_copy', 'bp_research')
       AND vanished_at < sqlc.arg(bp_vanished_before)::timestamptz);

-- name: ListTrueValuesForTypes :many
SELECT type_id, build_cost, est_sell, sell_samples, computed_at, profile_version, sell_source,
       ask_low, ask_high, ask_count
FROM true_values
WHERE type_id = ANY($1::bigint[])
ORDER BY type_id;

-- The stored public-contract corpus's live item exchanges
-- carrying one type: the newest-seen contracts first, capped,
-- with every stored item line of each, so the true-value pass
-- can judge a contract's shape from the corpus exactly as it
-- judges a crawl fetch. Departed rows (schema 096) are left
-- out, so a contract's last_seen is its ask standing now.
--
-- The type's contracts are found from the item type index first and
-- only then sorted. Asked the other way round (newest contracts
-- first, each probed for the type), the planner walks the whole
-- corpus for a type on thousands of contracts: 24 ms a type against
-- 0.3 ms, and ~400 types a cycle.
-- name: ListTrueValueCorpusContracts :many
WITH typed AS MATERIALIZED (
    SELECT DISTINCT x.contract_id
    FROM pub_contract_items x
    WHERE x.type_id = $1 AND x.is_included
),
cand AS (
    SELECT c.contract_id, c.price, c.last_seen, c.region_id, c.date_expired, c.first_seen
    FROM typed
    JOIN pub_contracts c ON c.contract_id = typed.contract_id
    WHERE c.type = 'item_exchange' AND c.items_state = 'stored'
      AND c.departed_at IS NULL
      AND c.price >= $2
    ORDER BY c.last_seen DESC
    LIMIT $3
)
SELECT cand.contract_id, cand.price, cand.last_seen, cand.region_id, cand.date_expired, cand.first_seen,
       i.type_id, i.quantity, i.is_included
FROM cand
JOIN pub_contract_items i ON i.contract_id = cand.contract_id
ORDER BY cand.contract_id, i.type_id;

-- Item exchanges whose item list was stored after a moment (schema
-- 138), with the types they carry: the true-value pass mines those
-- types again, since their corpus gained a contract.
-- name: ListTVCorpusArrivals :many
SELECT c.contract_id, c.items_stored_at::timestamptz AS stored_at,
       array_agg(DISTINCT i.type_id)::bigint[] AS type_ids
FROM pub_contracts c
JOIN pub_contract_items i ON i.contract_id = c.contract_id AND i.is_included
WHERE c.items_stored_at > sqlc.arg(since)::timestamptz
  AND c.type = 'item_exchange' AND c.departed_at IS NULL
GROUP BY c.contract_id, c.items_stored_at
ORDER BY c.contract_id;

-- The cached corpus contracts that are still live, with the sweep's
-- latest sighting: a contract missing here has left the live set.
-- name: ListTVCorpusContractsLive :many
SELECT contract_id, last_seen FROM pub_contracts
WHERE contract_id = ANY(sqlc.arg(contract_ids)::bigint[]) AND departed_at IS NULL
ORDER BY contract_id;

-- A watched listing whose exit probe got a final answer that is
-- neither a sale nor a vanish (schema 099): a 403, "Contract not
-- public". The row leaves the probe queues and never becomes a
-- sample; the status stays for a later reading of what 403 means.
-- name: MarkTVContractObservationExit :exec
UPDATE true_value_contract_observations
SET exit_status = sqlc.arg(status)::bigint, exit_probed_at = sqlc.arg(probed_at)::timestamptz
WHERE contract_id = sqlc.arg(contract_id)::bigint;

-- Ship family and market-tier classification for true-value ship pricing:
-- returns each ship type's SDE group name, market_group_id, and full market
-- group path so special-edition, unmarketable, and non-Navy faction capital
-- hulls are never priced from standard ship build-cost ladders.
-- name: ListTVShipClassifications :many
WITH RECURSIVE mg_path AS (
    SELECT market_group_id, parent_group_id, name::text AS path
    FROM sde_market_groups
    WHERE parent_group_id = 0
    UNION ALL
    SELECT c.market_group_id, c.parent_group_id, p.path || ' > ' || c.name
    FROM sde_market_groups c
    JOIN mg_path p ON p.market_group_id = c.parent_group_id
)
SELECT t.type_id,
       COALESCE(g.name, '')::text AS group_name,
       t.market_group_id,
       COALESCE(mp.path, '')::text AS market_path
FROM sde_types t
LEFT JOIN sde_groups g ON g.group_id = t.group_id
LEFT JOIN mg_path mp ON mp.market_group_id = t.market_group_id
WHERE t.type_id = ANY($1::bigint[]);

-- Single-item public contract asks (live plus vanished before expiry)
-- for contract-only items: excludes blueprint copies, researched
-- originals, blueprints (category 9), ships (category 6, priced by
-- the ship model), and mutated abyssal items.
-- name: ListTrueValueContractAskCandidates :many
WITH cand AS (
    SELECT c.contract_id, c.price,
           MIN(i.type_id) AS type_id,
           SUM(i.quantity) AS quantity
    FROM pub_contracts c
    JOIN pub_contract_items i ON i.contract_id = c.contract_id
    LEFT JOIN abyssal_items a ON a.item_id = i.item_id
    WHERE c.type = 'item_exchange'
      AND c.items_state = 'stored'
      AND (c.departed_at IS NULL OR c.date_expired > c.departed_at)
      AND c.price > 0
    GROUP BY c.contract_id, c.price
    HAVING COUNT(DISTINCT i.type_id) = 1
       AND bool_and(i.is_included)
       AND bool_and(NOT i.is_blueprint_copy)
       AND bool_and(i.quantity > 0)
       AND bool_and(COALESCE(i.material_efficiency, 0) = 0 AND COALESCE(i.time_efficiency, 0) = 0)
       AND bool_and(a.item_id IS NULL)
)
SELECT s.type_id::bigint AS type_id,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY s.price / s.quantity::float8)::float8 AS median_price,
       COUNT(*)::bigint AS sample_count
FROM cand s
LEFT JOIN sde_types t ON t.type_id = s.type_id
LEFT JOIN sde_groups g ON g.group_id = t.group_id
WHERE COALESCE(g.category_id, 0) NOT IN (6, 9)
GROUP BY s.type_id
HAVING COUNT(*) >= sqlc.arg(min_sample)::bigint
ORDER BY s.type_id;

-- One-time backfill of stored live and vanished-before-expiry single-blueprint
-- item_exchange contracts from pub_contracts into true_value_contract_observations.
-- Unresearched originals (ME = 0 and TE = 0) and copies without positive runs
-- are excluded.
-- name: IngestTVBlueprintObservationsBackfill :execrows
INSERT INTO true_value_contract_observations (
    contract_id, region_id, type_id, shape, listed_price, sample_price,
    first_seen_at, last_seen_at, expires_at, vanished_at,
    is_copy, runs, me, te, issuer_id
)
SELECT c.contract_id, c.region_id, i.type_id,
       CASE WHEN i.is_blueprint_copy THEN 'bp_copy' ELSE 'bp_research' END,
       c.price, c.price,
       c.date_issued, c.last_seen, c.date_expired,
       CASE WHEN c.departed_at IS NOT NULL AND c.date_expired > c.departed_at THEN c.departed_at END,
       i.is_blueprint_copy,
       CASE WHEN i.is_blueprint_copy THEN LEAST(i.runs, 2147483647)::integer ELSE 0 END,
       COALESCE(i.material_efficiency, 0)::smallint,
       COALESCE(i.time_efficiency, 0)::smallint,
       c.issuer_id
FROM pub_contracts c
JOIN pub_contract_items i ON i.contract_id = c.contract_id
WHERE c.type = 'item_exchange'
  AND c.items_state = 'stored'
  AND c.price > 0
  AND (c.departed_at IS NULL OR c.date_expired > c.departed_at)
  AND i.is_included
  AND i.quantity = 1
  AND (
      (i.is_blueprint_copy AND i.runs IS NOT NULL AND i.runs > 0)
      OR (NOT i.is_blueprint_copy
          AND (COALESCE(i.material_efficiency, 0) > 0 OR COALESCE(i.time_efficiency, 0) > 0))
  )
  AND NOT EXISTS (
      SELECT 1 FROM pub_contract_items x
      WHERE x.contract_id = i.contract_id AND x.record_id <> i.record_id
  )
ON CONFLICT (contract_id) DO NOTHING;

-- Incremental ingest of newly stored single-blueprint item_exchange contracts
-- since the cursor (indexed on pub_contracts.items_stored_at).
-- name: IngestTVBlueprintObservationsSince :execrows
INSERT INTO true_value_contract_observations (
    contract_id, region_id, type_id, shape, listed_price, sample_price,
    first_seen_at, last_seen_at, expires_at, vanished_at,
    is_copy, runs, me, te, issuer_id
)
SELECT c.contract_id, c.region_id, i.type_id,
       CASE WHEN i.is_blueprint_copy THEN 'bp_copy' ELSE 'bp_research' END,
       c.price, c.price,
       c.date_issued, c.last_seen, c.date_expired,
       CASE WHEN c.departed_at IS NOT NULL AND c.date_expired > c.departed_at THEN c.departed_at END,
       i.is_blueprint_copy,
       CASE WHEN i.is_blueprint_copy THEN LEAST(i.runs, 2147483647)::integer ELSE 0 END,
       COALESCE(i.material_efficiency, 0)::smallint,
       COALESCE(i.time_efficiency, 0)::smallint,
       c.issuer_id
FROM pub_contracts c
JOIN pub_contract_items i ON i.contract_id = c.contract_id
WHERE c.items_stored_at > sqlc.arg(since)::timestamptz
  AND c.type = 'item_exchange'
  AND c.items_state = 'stored'
  AND c.price > 0
  AND (c.departed_at IS NULL OR c.date_expired > c.departed_at)
  AND i.is_included
  AND i.quantity = 1
  AND (
      (i.is_blueprint_copy AND i.runs IS NOT NULL AND i.runs > 0)
      OR (NOT i.is_blueprint_copy
          AND (COALESCE(i.material_efficiency, 0) > 0 OR COALESCE(i.time_efficiency, 0) > 0))
  )
  AND NOT EXISTS (
      SELECT 1 FROM pub_contract_items x
      WHERE x.contract_id = i.contract_id AND x.record_id <> i.record_id
  )
ON CONFLICT (contract_id) DO NOTHING;

-- Mark live blueprint observations that departed pub_contracts before expiry
-- as vanished, using one bounded SQL update and zero ESI exit probes.
-- name: MarkTVBlueprintObservationsVanished :execrows
UPDATE true_value_contract_observations o
SET vanished_at = c.departed_at,
    last_seen_at = GREATEST(o.last_seen_at, c.last_seen)
FROM pub_contracts c
WHERE o.contract_id = c.contract_id
  AND o.shape IN ('bp_copy', 'bp_research')
  AND o.vanished_at IS NULL
  AND c.departed_at IS NOT NULL
  AND c.date_expired > c.departed_at;

-- Mark single-blueprint observations confirmed sold from linked characters'
-- finished contracts (zero extra ESI calls).
-- name: MarkTVBlueprintObservationsSold :execrows
UPDATE true_value_contract_observations o
SET sold = TRUE,
    vanished_at = COALESCE(o.vanished_at, m.completed_at)
FROM (
    SELECT unnest(sqlc.arg(contract_ids)::bigint[]) AS contract_id,
           unnest(sqlc.arg(completed_ats)::timestamptz[]) AS completed_at
) m
WHERE o.contract_id = m.contract_id
  AND o.shape IN ('bp_copy', 'bp_research')
  AND NOT o.sold;

-- Aggregated blueprint contract medians by (type_id, is_copy, runs, me, te, evidence)
-- across three evidence tiers: confirmed_sale (sold = TRUE), likely_sale (vanished
-- before expiry, excluding same-issuer 24h strictly-lower-price relists), and
-- ask_only (live plus recent vanished asks). For copies, emits both exact
-- (type_id, is_copy, runs, me, te) rows and ME/TE-pooled (me = -1, te = -1) rows.
-- name: ListTVBlueprintEvidenceMedians :many
WITH bp_obs AS (
    SELECT o.contract_id, o.type_id, o.is_copy, o.runs, o.me, o.te,
           o.sample_price, o.issuer_id, o.first_seen_at, o.expires_at,
           o.vanished_at, o.sold,
           (o.vanished_at IS NOT NULL AND NOT o.sold AND o.issuer_id > 0 AND EXISTS (
               SELECT 1
               FROM true_value_contract_observations r
               WHERE r.shape IN ('bp_copy', 'bp_research')
                 AND r.issuer_id = o.issuer_id
                 AND r.type_id = o.type_id
                 AND r.is_copy = o.is_copy
                 AND r.runs = o.runs
                 AND r.me = o.me
                 AND r.te = o.te
                 AND r.contract_id <> o.contract_id
                 AND r.first_seen_at >= o.first_seen_at
                 AND r.first_seen_at >= o.vanished_at - INTERVAL '2 hours'
                 AND r.first_seen_at <= o.vanished_at + INTERVAL '24 hours'
                 AND r.sample_price < o.sample_price
           )) AS is_undercut_relist
    FROM true_value_contract_observations o
    WHERE o.shape IN ('bp_copy', 'bp_research')
      AND o.sample_price > 0
      AND (
          (o.vanished_at IS NULL AND o.expires_at > sqlc.arg(as_of)::timestamptz)
          OR (o.vanished_at IS NOT NULL AND o.vanished_at >= sqlc.arg(vanished_since)::timestamptz)
      )
),
expanded AS (
    SELECT type_id, is_copy, runs, me, te, sample_price, vanished_at, sold, is_undercut_relist
    FROM bp_obs
    UNION ALL
    SELECT type_id, is_copy, runs, (-1)::smallint AS me, (-1)::smallint AS te,
           sample_price, vanished_at, sold, is_undercut_relist
    FROM bp_obs
    WHERE is_copy
)
SELECT type_id, is_copy, runs, me, te, 'confirmed_sale'::text AS evidence,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY sample_price)::float8 AS median_price,
       COUNT(*)::bigint AS sample_count
FROM expanded
WHERE sold AND vanished_at IS NOT NULL
GROUP BY type_id, is_copy, runs, me, te
HAVING COUNT(*) >= sqlc.arg(min_confirmed)::bigint
UNION ALL
SELECT type_id, is_copy, runs, me, te, 'likely_sale'::text AS evidence,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY sample_price)::float8 AS median_price,
       COUNT(*)::bigint AS sample_count
FROM expanded
WHERE vanished_at IS NOT NULL AND NOT is_undercut_relist
GROUP BY type_id, is_copy, runs, me, te
HAVING COUNT(*) >= sqlc.arg(min_likely)::bigint
UNION ALL
SELECT type_id, is_copy, runs, me, te, 'ask_only'::text AS evidence,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY sample_price)::float8 AS median_price,
       COUNT(*)::bigint AS sample_count
FROM expanded
WHERE vanished_at IS NULL OR vanished_at >= sqlc.arg(ask_since)::timestamptz
GROUP BY type_id, is_copy, runs, me, te
HAVING COUNT(*) >= sqlc.arg(min_ask)::bigint
ORDER BY type_id, is_copy, runs, me, te, evidence;
