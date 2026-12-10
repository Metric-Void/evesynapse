-- ---------------------------------------------------------------------
-- Public discovery: the anonymous fit browser, ratings and sitemap
-- reads. Every browser filter is a SQL predicate and every page is
-- LIMIT/OFFSET bounded; Go never filters full tables. Every sort
-- spans every public fit; the default is newest first. Age is a
-- filter the visitor picks (sincedays, 0 for any time), never a
-- side effect of the sort. The rank sort is Bayesian (fit average
-- shrunk toward the global mean with weight 5, via public_fit_rank
-- in migrations 033 and 041), so one 5-star vote cannot top the
-- chart. Callers pass the global mean as (SELECT public_fit_mean()),
-- which Postgres computes once per query. Meta groups resolve
-- through dogma attribute 1692 (4 faction, 5 officer, 6 deadspace,
-- 2 tech II), the same source the fitting engine reads. The faction
-- filter is Any or No faction modules; a max price excludes only
-- fits with a known price above the cap (0 means unknown). Tags
-- match whole, whatever their case. Search matches the author a fit
-- shows (the account's first character) and no other character of
-- the account: a visitor must not learn which characters share one.
-- The filtered total rides the list query as COUNT(*) OVER(), so the
-- browser pays one round-trip and the filter text lives in one place.
-- ---------------------------------------------------------------------

-- name: ListPublicFits :many
SELECT lf.id, lf.user_id, lf.name, lf.ship_type_id, lf.items_json, lf.updated_at,
       lf.view_count, lf.total_price, lf.rating_count, lf.rating_sum,
       COALESCE(NULLIF(st.name, ''), tn.name, '')::text AS ship_name,
       COALESCE(sg.name, '')::text AS hull,
       COALESCE((SELECT c.name FROM characters c WHERE c.user_id = lf.user_id ORDER BY c.character_id LIMIT 1), '')::text AS author_name,
       COUNT(*) OVER() AS total_count
FROM local_fittings lf
LEFT JOIN type_names tn ON tn.type_id = lf.ship_type_id
LEFT JOIN sde_types st ON st.type_id = lf.ship_type_id
LEFT JOIN sde_groups sg ON sg.group_id = st.group_id
WHERE lf.is_public AND NOT lf.is_draft
  AND (sqlc.arg(sincedays)::int <= 0 OR lf.updated_at >= now() - make_interval(days => sqlc.arg(sincedays)::int))
  AND (sqlc.arg(q)::text = '' OR lf.name ILIKE '%' || sqlc.arg(q)::text || '%'
    OR COALESCE(NULLIF(st.name, ''), tn.name, '') ILIKE '%' || sqlc.arg(q)::text || '%'
    OR (SELECT c.name FROM characters c WHERE c.user_id = lf.user_id ORDER BY c.character_id LIMIT 1) ILIKE '%' || sqlc.arg(q)::text || '%')
  AND (sqlc.arg(role)::text = '' OR EXISTS (
        SELECT 1 FROM jsonb_array_elements_text(
            CASE WHEN jsonb_typeof(lf.items_json::jsonb -> 'tags') = 'array' THEN lf.items_json::jsonb -> 'tags' ELSE '[]'::jsonb END) AS t(tag)
        WHERE lower(t.tag) = lower(sqlc.arg(role)::text)))
  AND (sqlc.arg(hull)::text = '' OR sg.name = sqlc.arg(hull)::text)
  AND (sqlc.arg(hullq)::text = '' OR COALESCE(NULLIF(st.name, ''), tn.name, '') ILIKE '%' || sqlc.arg(hullq)::text || '%')
  AND (sqlc.arg(minstars)::float8 <= 0 OR (lf.rating_count > 0 AND lf.rating_sum::float8 / lf.rating_count >= sqlc.arg(minstars)::float8))
  AND (sqlc.arg(include)::bigint <= 0 OR EXISTS (
        SELECT 1 FROM jsonb_array_elements(
            CASE WHEN jsonb_typeof(lf.items_json::jsonb -> 'items') = 'array' THEN lf.items_json::jsonb -> 'items' ELSE '[]'::jsonb END) AS it
        WHERE (it->>'typeId')::bigint = sqlc.arg(include)::bigint))
  AND (sqlc.arg(exclude)::bigint <= 0 OR NOT EXISTS (
        SELECT 1 FROM jsonb_array_elements(
            CASE WHEN jsonb_typeof(lf.items_json::jsonb -> 'items') = 'array' THEN lf.items_json::jsonb -> 'items' ELSE '[]'::jsonb END) AS it
        WHERE (it->>'typeId')::bigint = sqlc.arg(exclude)::bigint))
  AND (sqlc.arg(faction)::text != 'none' OR NOT EXISTS (
        SELECT 1 FROM jsonb_array_elements(
            CASE WHEN jsonb_typeof(lf.items_json::jsonb -> 'items') = 'array' THEN lf.items_json::jsonb -> 'items' ELSE '[]'::jsonb END) AS it
        JOIN sde_type_attributes ma ON ma.type_id = (it->>'typeId')::bigint AND ma.attribute_id = 1692 AND ma.value IN (4, 5, 6)))
  AND (sqlc.arg(maxprice)::float8 <= 0 OR lf.total_price <= 0 OR lf.total_price <= sqlc.arg(maxprice)::float8)
  AND (sqlc.arg(alpha)::boolean IS NOT TRUE OR (
        sg.name IN ('Corvette', 'Frigate', 'Destroyer', 'Cruiser', 'Battlecruiser', 'Battleship', 'Industrial', 'Mining Frigate', 'Shuttle')
        AND NOT EXISTS (
            SELECT 1 FROM jsonb_array_elements(
                CASE WHEN jsonb_typeof(lf.items_json::jsonb -> 'items') = 'array' THEN lf.items_json::jsonb -> 'items' ELSE '[]'::jsonb END) AS it
            JOIN sde_type_attributes ma ON ma.type_id = (it->>'typeId')::bigint AND ma.attribute_id = 1692 AND ma.value = 2)))
  AND (sqlc.arg(tag)::text = '' OR EXISTS (
        SELECT 1 FROM jsonb_array_elements_text(
            CASE WHEN jsonb_typeof(lf.items_json::jsonb -> 'tags') = 'array' THEN lf.items_json::jsonb -> 'tags' ELSE '[]'::jsonb END) AS t(tag)
        WHERE lower(t.tag) = lower(sqlc.arg(tag)::text)))
ORDER BY
  CASE WHEN sqlc.arg(sort)::text = 'rank' THEN public_fit_rank(lf.rating_sum, lf.rating_count, (SELECT public_fit_mean())) END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'views' THEN lf.view_count END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'new' THEN lf.updated_at END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'old' THEN lf.updated_at END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'name' THEN lf.name END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'namedesc' THEN lf.name END DESC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'pricelo' THEN NULLIF(lf.total_price, 0) END ASC NULLS LAST,
  CASE WHEN sqlc.arg(sort)::text = 'pricehi' THEN NULLIF(lf.total_price, 0) END DESC NULLS LAST,
  lf.id DESC
LIMIT sqlc.arg(rlimit)::bigint OFFSET sqlc.arg(roffset)::bigint;

-- name: PublicFitHullFacets :many
SELECT sg.name::text AS hull, COUNT(*)::bigint AS fits
FROM local_fittings lf
JOIN sde_types st ON st.type_id = lf.ship_type_id
JOIN sde_groups sg ON sg.group_id = st.group_id
WHERE lf.is_public AND NOT lf.is_draft
GROUP BY sg.name
ORDER BY COUNT(*) DESC, sg.name
LIMIT 50;

-- name: PublicFitTagFacets :many
SELECT MIN(t.tag)::text AS tag, COUNT(DISTINCT lf.id)::bigint AS fits
FROM local_fittings lf,
  jsonb_array_elements_text(
    CASE WHEN jsonb_typeof(lf.items_json::jsonb -> 'tags') = 'array' THEN lf.items_json::jsonb -> 'tags' ELSE '[]'::jsonb END) AS t(tag)
WHERE lf.is_public AND NOT lf.is_draft
GROUP BY lower(t.tag)
ORDER BY COUNT(DISTINCT lf.id) DESC, MIN(t.tag)
LIMIT 30;

-- name: GetFitRating :one
SELECT fit_id, user_id, stars FROM fit_ratings
WHERE fit_id = $1 AND user_id = $2;

-- name: UpsertFitRating :exec
INSERT INTO fit_ratings (fit_id, user_id, stars, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (fit_id, user_id) DO UPDATE SET stars = EXCLUDED.stars, updated_at = now();

-- LockPublicFitForRating takes the fit's row for the rest of the
-- transaction, so two ratings of one fit run one after the other.
-- name: LockPublicFitForRating :one
SELECT id FROM local_fittings
WHERE id = $1 AND is_public AND NOT is_draft
FOR UPDATE;

-- RecountFitRatings sets a fit's aggregates to what fit_ratings
-- holds. They are never moved by a delta: a delta is only right if
-- the read behind it is still true when it lands.
-- name: RecountFitRatings :exec
UPDATE local_fittings
SET rating_count = (SELECT COUNT(*) FROM fit_ratings r WHERE r.fit_id = $1),
    rating_sum = (SELECT COALESCE(SUM(r.stars), 0) FROM fit_ratings r WHERE r.fit_id = $1)
WHERE id = $1;

-- AddFitViews adds a batch of counted views to one fit: the page
-- counts views in memory and the worker writes them here.
-- name: AddFitViews :exec
UPDATE local_fittings SET view_count = view_count + $1 WHERE id = $2;

-- name: GetPublicFitPage :one
SELECT fit_id, fit_updated_at, sde_stamp, complete, built_at, body
FROM public_fit_pages WHERE fit_id = $1;

-- name: UpsertPublicFitPage :exec
INSERT INTO public_fit_pages (fit_id, fit_updated_at, sde_stamp, complete, built_at, body)
VALUES ($1, $2, $3, $4, now(), $5)
ON CONFLICT (fit_id) DO UPDATE SET
  fit_updated_at = EXCLUDED.fit_updated_at, sde_stamp = EXCLUDED.sde_stamp,
  complete = EXCLUDED.complete, built_at = now(), body = EXCLUDED.body;

-- GetFittingPageSource reads what a public or link-shared fit's page
-- is built from.
-- name: GetFittingPageSource :one
SELECT id, items_json, updated_at FROM local_fittings
WHERE id = $1 AND (is_public OR share_token <> '') AND NOT is_draft;

-- ListPublicFitsNeedingPages lists public and link-shared fits whose
-- stored page is missing, built from an older version of the fit or
-- of the static data, or built incomplete more than ten minutes ago.
-- Missing pages come first, then the most recently updated fits.
-- name: ListPublicFitsNeedingPages :many
SELECT lf.id, lf.items_json, lf.updated_at
FROM local_fittings lf
LEFT JOIN public_fit_pages p ON p.fit_id = lf.id
WHERE (lf.is_public OR lf.share_token <> '') AND NOT lf.is_draft
  AND (p.fit_id IS NULL
    OR p.fit_updated_at <> lf.updated_at
    OR p.sde_stamp <> sqlc.arg(sde_stamp)::text
    OR (NOT p.complete AND p.built_at < now() - interval '10 minutes'))
ORDER BY (p.fit_id IS NULL) DESC, lf.updated_at DESC, lf.id DESC
LIMIT sqlc.arg(rlimit)::bigint;

-- name: SetLocalFittingPrice :exec
UPDATE local_fittings SET total_price = $1 WHERE id = $2 AND user_id = $3;

-- RepriceLocalFittings sets every fit's total_price from the house
-- values the worker passes in (the application's HouseValues: the
-- appraisal tool's sell order, so stored fit prices agree with fits,
-- appraisals and assets): the hull plus each item line, the sum
-- FitDocPrice makes when a fit is saved (0 when nothing in the fit is
-- priced). Rows whose price is unchanged are not written. updated_at
-- is left alone: a new price is not an edit.
-- name: RepriceLocalFittings :execrows
WITH hv AS (
  SELECT unnest(sqlc.arg(type_ids)::bigint[]) AS type_id, unnest(sqlc.arg(units)::float8[]) AS unit
),
lines AS (
  SELECT f.id, f.ship_type_id AS type_id, 1::numeric AS qty
  FROM local_fittings f
  UNION ALL
  SELECT f.id, (it->>'typeId')::bigint, (it->>'qty')::numeric
  FROM local_fittings f,
       jsonb_array_elements(
           CASE WHEN jsonb_typeof(f.items_json::jsonb -> 'items') = 'array' THEN f.items_json::jsonb -> 'items' ELSE '[]'::jsonb END) AS it
),
priced AS (
  SELECT l.id, COALESCE(SUM(l.qty * hv.unit), 0)::float8 AS total
  FROM lines l
  LEFT JOIN hv ON hv.type_id = l.type_id
  GROUP BY l.id
)
UPDATE local_fittings lf
SET total_price = priced.total
FROM priced
WHERE priced.id = lf.id
  AND lf.total_price IS DISTINCT FROM priced.total;

-- name: SitemapTopFits :many
SELECT lf.id, lf.updated_at
FROM local_fittings lf
WHERE lf.is_public AND NOT lf.is_draft
ORDER BY public_fit_rank(lf.rating_sum, lf.rating_count, (SELECT public_fit_mean())) DESC,
         lf.id DESC
LIMIT 1000;

-- name: SitemapTopItems :many
SELECT type_id, SUM(avg_daily_volume)::float8 AS volume
FROM market_region_stats
GROUP BY type_id
ORDER BY SUM(avg_daily_volume) DESC
LIMIT 1000;

-- name: SitemapTopShips :many
SELECT ship_type_id, COUNT(*)::bigint AS fits
FROM local_fittings
WHERE is_public AND NOT is_draft AND ship_type_id > 0
GROUP BY ship_type_id
ORDER BY COUNT(*) DESC, ship_type_id
LIMIT 200;

-- name: ListPublicHubStats :many
-- One type's best sell and buy orders at each region's hub, from the
-- engine (market_item_prices ask_best and bid_best: the hub scope,
-- bait bids removed), for the public item page and its card.
SELECT p.region_id, p.ask_best AS best_sell, p.bid_best AS best_buy,
       COALESCE(r.name, '')::text AS region_name
FROM market_item_prices p
LEFT JOIN sde_regions r ON r.region_id = p.region_id
WHERE p.type_id = $1
  AND p.source = 'region_microstructure'
  AND (p.ask_best > 0 OR p.bid_best > 0)
ORDER BY p.region_id;

-- name: ListPublicFitsForShip :many
SELECT lf.id, lf.user_id, lf.name, lf.ship_type_id, lf.items_json, lf.updated_at,
       lf.view_count, lf.total_price, lf.rating_count, lf.rating_sum,
       COALESCE(NULLIF(st.name, ''), tn.name, '')::text AS ship_name,
       COALESCE(sg.name, '')::text AS hull,
       COALESCE((SELECT c.name FROM characters c WHERE c.user_id = lf.user_id ORDER BY c.character_id LIMIT 1), '')::text AS author_name,
       COUNT(*) OVER() AS total_count
FROM local_fittings lf
LEFT JOIN type_names tn ON tn.type_id = lf.ship_type_id
LEFT JOIN sde_types st ON st.type_id = lf.ship_type_id
LEFT JOIN sde_groups sg ON sg.group_id = st.group_id
WHERE lf.is_public AND NOT lf.is_draft AND lf.ship_type_id = $1
ORDER BY public_fit_rank(lf.rating_sum, lf.rating_count, (SELECT public_fit_mean())) DESC,
         lf.id DESC
LIMIT $2;
