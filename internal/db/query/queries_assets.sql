-- ---------------------------------------------------------------------
-- Assets page location values (schema 119). The worker folds each
-- character's stored asset snapshot into one row per place, priced
-- at the house order; the Assets page directory reads the rows.
-- ---------------------------------------------------------------------

-- name: UpsertAssetLocationValue :exec
INSERT INTO asset_location_values (
    user_id, character_id, location_id, location_type,
    est_value, value_buy, priced_stacks, total_stacks, total_items, ships, volume, computed_at
) VALUES (
    sqlc.arg(user_id), sqlc.arg(character_id), sqlc.arg(location_id), sqlc.arg(location_type),
    sqlc.arg(est_value), sqlc.arg(value_buy), sqlc.arg(priced_stacks), sqlc.arg(total_stacks), sqlc.arg(total_items),
    sqlc.arg(ships), sqlc.arg(volume), sqlc.arg(computed_at)
)
ON CONFLICT (user_id, character_id, location_id) DO UPDATE SET
    location_type = EXCLUDED.location_type,
    est_value = EXCLUDED.est_value,
    value_buy = EXCLUDED.value_buy,
    priced_stacks = EXCLUDED.priced_stacks,
    total_stacks = EXCLUDED.total_stacks,
    total_items = EXCLUDED.total_items,
    ships = EXCLUDED.ships,
    volume = EXCLUDED.volume,
    computed_at = EXCLUDED.computed_at;

-- name: DeleteAssetLocationValuesForCharacter :exec
DELETE FROM asset_location_values
WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id);

-- name: ListAssetLocationValuesByUser :many
SELECT user_id, character_id, location_id, location_type,
       est_value, value_buy, priced_stacks, total_stacks, total_items, ships, volume, computed_at
FROM asset_location_values
WHERE user_id = sqlc.arg(user_id)
ORDER BY location_id, character_id;

-- The account's most valuable places, summed over its characters,
-- highest first, for the home Net Worth split by location. A
-- non-empty character_ids keeps only those characters.
-- name: ListUserTopAssetLocations :many
SELECT location_id, MAX(location_type)::text AS location_type, SUM(est_value)::float8 AS est_value
FROM asset_location_values
WHERE user_id = sqlc.arg(user_id)
  AND (COALESCE(cardinality(sqlc.arg(character_ids)::bigint[]), 0) = 0 OR character_id = ANY(sqlc.arg(character_ids)::bigint[]))
GROUP BY location_id
ORDER BY SUM(est_value) DESC, location_id
LIMIT 8;

-- Each character's stored asset value and stack coverage, summed
-- over its places, for the home Net Worth widget. One row per
-- character, so the read is bounded by the account's size.
-- name: ListAssetValueTotalsByCharacter :many
SELECT character_id,
       SUM(est_value)::float8 AS est_value,
       SUM(priced_stacks)::bigint AS priced_stacks,
       SUM(total_stacks)::bigint AS total_stacks
FROM asset_location_values
WHERE user_id = sqlc.arg(user_id)
  AND character_id = ANY(sqlc.arg(character_ids)::bigint[])
GROUP BY character_id;

-- The newest fold for one character, for the freshness check
-- against the snapshot it was folded from.
-- name: GetAssetLocationValueLatest :one
SELECT computed_at FROM asset_location_values
WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id)
ORDER BY computed_at DESC
LIMIT 1;

-- The SDE meta group (dogma attribute 1692) of each of some
-- types, for the matrix rows' tech pips: 2 Tech II, 14 Tech III,
-- 4 faction, 6 deadspace, 5 officer, 3 storyline, 1 Tech I.
-- name: ListAssetTypeMetaGroups :many
SELECT type_id, value FROM sde_type_attributes
WHERE attribute_id = 1692
  AND type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- Places a character no longer holds anything in lose their row
-- on the next fold; the fold upserts the current set first, then
-- this sweep removes what it did not rewrite.
-- name: DeleteAssetLocationValuesExcept :exec
DELETE FROM asset_location_values
WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id)
  AND NOT (location_id = ANY(sqlc.arg(keep_location_ids)::bigint[]));

-- ---------------------------------------------------------------------
-- Blueprint buildability (schema 122): per owned blueprint, folded by
-- the worker from an account's blueprint, asset and skill snapshots.

-- name: GetBlueprintBuildableFold :one
SELECT characters, computed_at FROM blueprint_buildable_folds
WHERE user_id = $1;

-- name: UpsertBlueprintBuildableFold :exec
INSERT INTO blueprint_buildable_folds (user_id, characters, computed_at)
VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET
    characters  = excluded.characters,
    computed_at = excluded.computed_at;

-- name: UpsertBlueprintBuildable :exec
INSERT INTO blueprint_buildable (
    user_id, character_id, item_id, blueprint_type, total_materials,
    has_skills, has_materials, missing_skills, short_materials,
    any_skills, any_materials, any_missing_skills, any_short_materials,
    computed_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (character_id, item_id) DO UPDATE SET
    user_id             = excluded.user_id,
    blueprint_type      = excluded.blueprint_type,
    total_materials     = excluded.total_materials,
    has_skills          = excluded.has_skills,
    has_materials       = excluded.has_materials,
    missing_skills      = excluded.missing_skills,
    short_materials     = excluded.short_materials,
    any_skills          = excluded.any_skills,
    any_materials       = excluded.any_materials,
    any_missing_skills  = excluded.any_missing_skills,
    any_short_materials = excluded.any_short_materials,
    computed_at         = excluded.computed_at;

-- name: DeleteBlueprintBuildableOlder :exec
-- Drops the account's verdicts the latest fold did not write: the
-- blueprints its characters no longer own.
DELETE FROM blueprint_buildable
WHERE user_id = sqlc.arg(user_id) AND computed_at < sqlc.arg(fold_at);

-- name: ListBlueprintBuildable :many
-- The stored verdicts for the blueprints a page shows.
SELECT item_id, total_materials,
       has_skills, has_materials, missing_skills, short_materials,
       any_skills, any_materials, any_missing_skills, any_short_materials
FROM blueprint_buildable
WHERE user_id = sqlc.arg(user_id) AND item_id = ANY(sqlc.arg(item_ids)::bigint[]);

-- name: ListSnapshotStamps :many
-- When each of some characters' snapshots of some kinds was last
-- fetched, without their payloads: a fold's watermark check.
SELECT character_id, kind, fetched_at FROM character_snapshots
WHERE character_id = ANY(sqlc.arg(character_ids)::bigint[]) AND kind = ANY(sqlc.arg(kinds)::text[]);

-- ---------------------------------------------------------------------
-- Per-item stored asset rows (schema 208): folded alongside
-- asset_location_values so the Assets page sorts, filters, and pages
-- in SQL without pricing on render.
-- ---------------------------------------------------------------------

-- name: ListAbyssalResultingTypeIDs :many
-- Mutated type IDs present in the requested set, from abyssal_mappings.
SELECT DISTINCT resulting_type_id
FROM abyssal_mappings
WHERE resulting_type_id = ANY(sqlc.arg(type_ids)::bigint[]);

-- name: UpsertAssetItemValuesBatch :exec
INSERT INTO asset_item_values (
    user_id, character_id, item_id, location_id, location_type,
    division, parent_item_id, ancestor_ids, has_children,
    type_id, group_id, category_id, meta_group,
    is_ship, is_singleton, is_blueprint_copy, is_abyssal, assembled,
    name, type_name, quantity, volume,
    est_value, value_buy, has_value, has_buy,
    inside_est_value, inside_value_buy, inside_volume, inside_stacks, inside_unpriced,
    sub_slots, high_slots, mid_slots, low_slots, rig_slots, cargo_stacks,
    price_tier, price_asof, computed_at
)
SELECT
    sqlc.arg(user_id)::bigint,
    sqlc.arg(character_id)::bigint,
    t.item_id,
    t.location_id,
    t.location_type,
    t.division,
    t.parent_item_id,
    CASE WHEN t.ancestor_csv = '' THEN '{}'::bigint[] ELSE string_to_array(t.ancestor_csv, ',')::bigint[] END,
    t.has_children,
    t.type_id,
    t.group_id,
    t.category_id,
    t.meta_group,
    t.is_ship,
    t.is_singleton,
    t.is_blueprint_copy,
    t.is_abyssal,
    t.assembled,
    t.name,
    t.type_name,
    t.quantity,
    t.volume,
    t.est_value,
    t.value_buy,
    t.has_value,
    t.has_buy,
    t.inside_est_value,
    t.inside_value_buy,
    t.inside_volume,
    t.inside_stacks,
    t.inside_unpriced,
    t.sub_slots,
    t.high_slots,
    t.mid_slots,
    t.low_slots,
    t.rig_slots,
    t.cargo_stacks,
    t.price_tier,
    CASE WHEN t.price_asof_unix > 0 THEN to_timestamp(t.price_asof_unix) ELSE NULL END,
    sqlc.arg(computed_at)::timestamptz
FROM (
    SELECT
        unnest(sqlc.arg(item_ids)::bigint[]) AS item_id,
        unnest(sqlc.arg(location_ids)::bigint[]) AS location_id,
        unnest(sqlc.arg(location_types)::text[]) AS location_type,
        unnest(sqlc.arg(divisions)::text[]) AS division,
        unnest(sqlc.arg(parent_item_ids)::bigint[]) AS parent_item_id,
        unnest(sqlc.arg(ancestor_csvs)::text[]) AS ancestor_csv,
        unnest(sqlc.arg(has_childrens)::bool[]) AS has_children,
        unnest(sqlc.arg(type_ids)::bigint[]) AS type_id,
        unnest(sqlc.arg(group_ids)::bigint[]) AS group_id,
        unnest(sqlc.arg(category_ids)::bigint[]) AS category_id,
        unnest(sqlc.arg(meta_groups)::int[]) AS meta_group,
        unnest(sqlc.arg(is_ships)::bool[]) AS is_ship,
        unnest(sqlc.arg(is_singletons)::bool[]) AS is_singleton,
        unnest(sqlc.arg(is_blueprint_copies)::bool[]) AS is_blueprint_copy,
        unnest(sqlc.arg(is_abyssals)::bool[]) AS is_abyssal,
        unnest(sqlc.arg(assembleds)::bool[]) AS assembled,
        unnest(sqlc.arg(names)::text[]) AS name,
        unnest(sqlc.arg(type_names)::text[]) AS type_name,
        unnest(sqlc.arg(quantities)::bigint[]) AS quantity,
        unnest(sqlc.arg(volumes)::float8[]) AS volume,
        unnest(sqlc.arg(est_values)::float8[]) AS est_value,
        unnest(sqlc.arg(value_buys)::float8[]) AS value_buy,
        unnest(sqlc.arg(has_values)::bool[]) AS has_value,
        unnest(sqlc.arg(has_buys)::bool[]) AS has_buy,
        unnest(sqlc.arg(inside_est_values)::float8[]) AS inside_est_value,
        unnest(sqlc.arg(inside_value_buys)::float8[]) AS inside_value_buy,
        unnest(sqlc.arg(inside_volumes)::float8[]) AS inside_volume,
        unnest(sqlc.arg(inside_stackss)::int[]) AS inside_stacks,
        unnest(sqlc.arg(inside_unpriceds)::int[]) AS inside_unpriced,
        unnest(sqlc.arg(sub_slotss)::int[]) AS sub_slots,
        unnest(sqlc.arg(high_slotss)::int[]) AS high_slots,
        unnest(sqlc.arg(mid_slotss)::int[]) AS mid_slots,
        unnest(sqlc.arg(low_slotss)::int[]) AS low_slots,
        unnest(sqlc.arg(rig_slotss)::int[]) AS rig_slots,
        unnest(sqlc.arg(cargo_stackss)::int[]) AS cargo_stacks,
        unnest(sqlc.arg(price_tiers)::text[]) AS price_tier,
        unnest(sqlc.arg(price_asof_unixs)::bigint[]) AS price_asof_unix
) AS t
ON CONFLICT (user_id, character_id, item_id) DO UPDATE SET
    location_id       = EXCLUDED.location_id,
    location_type     = EXCLUDED.location_type,
    division          = EXCLUDED.division,
    parent_item_id    = EXCLUDED.parent_item_id,
    ancestor_ids      = EXCLUDED.ancestor_ids,
    has_children      = EXCLUDED.has_children,
    type_id           = EXCLUDED.type_id,
    group_id          = EXCLUDED.group_id,
    category_id       = EXCLUDED.category_id,
    meta_group        = EXCLUDED.meta_group,
    is_ship           = EXCLUDED.is_ship,
    is_singleton      = EXCLUDED.is_singleton,
    is_blueprint_copy = EXCLUDED.is_blueprint_copy,
    is_abyssal        = EXCLUDED.is_abyssal,
    assembled         = EXCLUDED.assembled,
    name              = EXCLUDED.name,
    type_name         = EXCLUDED.type_name,
    quantity          = EXCLUDED.quantity,
    volume            = EXCLUDED.volume,
    est_value         = EXCLUDED.est_value,
    value_buy         = EXCLUDED.value_buy,
    has_value         = EXCLUDED.has_value,
    has_buy           = EXCLUDED.has_buy,
    inside_est_value  = EXCLUDED.inside_est_value,
    inside_value_buy  = EXCLUDED.inside_value_buy,
    inside_volume     = EXCLUDED.inside_volume,
    inside_stacks     = EXCLUDED.inside_stacks,
    inside_unpriced   = EXCLUDED.inside_unpriced,
    sub_slots         = EXCLUDED.sub_slots,
    high_slots        = EXCLUDED.high_slots,
    mid_slots         = EXCLUDED.mid_slots,
    low_slots         = EXCLUDED.low_slots,
    rig_slots         = EXCLUDED.rig_slots,
    cargo_stacks      = EXCLUDED.cargo_stacks,
    price_tier        = EXCLUDED.price_tier,
    price_asof        = EXCLUDED.price_asof,
    computed_at       = EXCLUDED.computed_at
-- A row whose contents did not change is left as it is: a fold rewrites
-- only what moved.
WHERE (asset_item_values.location_id, asset_item_values.location_type, asset_item_values.division,
       asset_item_values.parent_item_id, asset_item_values.ancestor_ids, asset_item_values.has_children,
       asset_item_values.type_id, asset_item_values.group_id, asset_item_values.category_id,
       asset_item_values.meta_group, asset_item_values.is_ship, asset_item_values.is_singleton,
       asset_item_values.is_blueprint_copy, asset_item_values.is_abyssal, asset_item_values.assembled,
       asset_item_values.name, asset_item_values.type_name, asset_item_values.quantity, asset_item_values.volume,
       asset_item_values.est_value, asset_item_values.value_buy, asset_item_values.has_value, asset_item_values.has_buy,
       asset_item_values.inside_est_value, asset_item_values.inside_value_buy, asset_item_values.inside_volume,
       asset_item_values.inside_stacks, asset_item_values.inside_unpriced, asset_item_values.sub_slots,
       asset_item_values.high_slots, asset_item_values.mid_slots, asset_item_values.low_slots,
       asset_item_values.rig_slots, asset_item_values.cargo_stacks, asset_item_values.price_tier,
       asset_item_values.price_asof)
  IS DISTINCT FROM
      (EXCLUDED.location_id, EXCLUDED.location_type, EXCLUDED.division,
       EXCLUDED.parent_item_id, EXCLUDED.ancestor_ids, EXCLUDED.has_children,
       EXCLUDED.type_id, EXCLUDED.group_id, EXCLUDED.category_id,
       EXCLUDED.meta_group, EXCLUDED.is_ship, EXCLUDED.is_singleton,
       EXCLUDED.is_blueprint_copy, EXCLUDED.is_abyssal, EXCLUDED.assembled,
       EXCLUDED.name, EXCLUDED.type_name, EXCLUDED.quantity, EXCLUDED.volume,
       EXCLUDED.est_value, EXCLUDED.value_buy, EXCLUDED.has_value, EXCLUDED.has_buy,
       EXCLUDED.inside_est_value, EXCLUDED.inside_value_buy, EXCLUDED.inside_volume,
       EXCLUDED.inside_stacks, EXCLUDED.inside_unpriced, EXCLUDED.sub_slots,
       EXCLUDED.high_slots, EXCLUDED.mid_slots, EXCLUDED.low_slots,
       EXCLUDED.rig_slots, EXCLUDED.cargo_stacks, EXCLUDED.price_tier,
       EXCLUDED.price_asof);

-- name: DeleteAssetItemValuesExcept :exec
-- The rows of items the fold no longer holds (unchanged rows keep their
-- old stamp, so the fold's own item list says what stays).
DELETE FROM asset_item_values
WHERE user_id = sqlc.arg(user_id)
  AND character_id = sqlc.arg(character_id)
  AND NOT (item_id = ANY(sqlc.arg(keep_item_ids)::bigint[]));

-- name: DeleteAssetItemValuesForCharacter :exec
DELETE FROM asset_item_values
WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id);

-- name: CountAssetItemValuesByUser :one
SELECT COUNT(*) FROM asset_item_values WHERE user_id = sqlc.arg(user_id);

-- name: ListAssetItemValueCharactersIn :many
-- Which of these characters have stored per-item rows: one index probe
-- each, not a scan of the account's rows.
SELECT c::bigint AS character_id
FROM unnest(sqlc.arg(character_ids)::bigint[]) AS c
WHERE EXISTS (
    SELECT 1 FROM asset_item_values v
    WHERE v.user_id = sqlc.arg(user_id) AND v.character_id = c
);

-- name: HasAssetItemValuesForCharacter :one
SELECT EXISTS (
    SELECT 1 FROM asset_item_values
    WHERE user_id = sqlc.arg(user_id) AND character_id = sqlc.arg(character_id)
)::bool AS has_rows;

-- name: HasNewlyScoredAssetAbyssals :one
SELECT EXISTS (
    SELECT 1 FROM asset_item_values v
    JOIN abyssal_items a ON a.item_id = v.item_id
    WHERE v.user_id = sqlc.arg(user_id)
      AND v.character_id = sqlc.arg(character_id)
      AND v.is_abyssal
      AND v.price_tier = 'abyssal_pending'
      AND a.scored_at IS NOT NULL
)::bool AS has_scored;

-- name: GetAssetItemValueByItem :one
SELECT user_id, character_id, item_id, location_id, location_type,
       division, parent_item_id, ancestor_ids, has_children,
       type_id, group_id, category_id, meta_group,
       is_ship, is_singleton, is_blueprint_copy, is_abyssal, assembled,
       name, type_name, quantity, volume,
       est_value, value_buy, has_value, has_buy,
       inside_est_value, inside_value_buy, inside_volume, inside_stacks, inside_unpriced,
       sub_slots, high_slots, mid_slots, low_slots, rig_slots, cargo_stacks,
       price_tier, price_asof, computed_at
FROM asset_item_values
WHERE user_id = sqlc.arg(user_id)
  AND character_id = ANY(sqlc.arg(character_ids)::bigint[])
  AND item_id = sqlc.arg(item_id)
LIMIT 1;

-- name: ListAssetCanCards :many
SELECT item_id, character_id, location_id, name, type_name,
       inside_stacks, inside_est_value, inside_value_buy
FROM asset_item_values
WHERE user_id = sqlc.arg(user_id)
  AND character_id = ANY(sqlc.arg(character_ids)::bigint[])
  AND (sqlc.arg(location_id)::bigint = 0 OR location_id = sqlc.arg(location_id)::bigint)
  AND NOT is_ship
  AND has_children
  AND parent_item_id = sqlc.arg(can_id)::bigint
ORDER BY name ASC, item_id ASC;

-- name: CountAssetItemValueDivisions :many
SELECT division, COUNT(*)::bigint AS row_count
FROM asset_item_values
WHERE user_id = sqlc.arg(user_id)
  AND character_id = ANY(sqlc.arg(character_ids)::bigint[])
  AND (sqlc.arg(location_id)::bigint = 0 OR location_id = sqlc.arg(location_id)::bigint)
  AND (
      (sqlc.arg(can_id)::bigint = 0 AND division <> 'can_card')
      OR
      (sqlc.arg(can_id)::bigint <> 0
       AND sqlc.arg(can_id)::bigint = ANY(ancestor_ids)
       AND NOT (parent_item_id = sqlc.arg(can_id)::bigint AND NOT is_ship AND has_children))
  )
GROUP BY division;

-- name: ListAssetItemValuesPage :many
SELECT user_id, character_id, item_id, location_id, location_type,
       division, parent_item_id, ancestor_ids, has_children,
       type_id, group_id, category_id, meta_group,
       is_ship, is_singleton, is_blueprint_copy, is_abyssal, assembled,
       name, type_name, quantity, volume,
       est_value, value_buy, has_value, has_buy,
       inside_est_value, inside_value_buy, inside_volume, inside_stacks, inside_unpriced,
       sub_slots, high_slots, mid_slots, low_slots, rig_slots, cargo_stacks,
       price_tier, price_asof, computed_at
FROM asset_item_values
WHERE user_id = sqlc.arg(user_id)
  AND character_id = ANY(sqlc.arg(character_ids)::bigint[])
  AND (sqlc.arg(location_id)::bigint = 0 OR location_id = sqlc.arg(location_id)::bigint)
  AND (
      (sqlc.arg(can_id)::bigint = 0 AND division <> 'can_card')
      OR
      (sqlc.arg(can_id)::bigint <> 0
       AND sqlc.arg(can_id)::bigint = ANY(ancestor_ids)
       AND NOT (parent_item_id = sqlc.arg(can_id)::bigint AND NOT is_ship AND has_children))
  )
  AND (sqlc.arg(tab)::text = 'all' OR division = sqlc.arg(tab)::text)
ORDER BY
    CASE WHEN sqlc.arg(sort_by)::text = 'value' THEN
        (CASE WHEN sqlc.arg(buy_basis)::bool THEN has_buy ELSE has_value END)
    END DESC,
    CASE WHEN sqlc.arg(sort_by)::text = 'value' AND sqlc.arg(sort_asc)::bool THEN
        (CASE WHEN sqlc.arg(buy_basis)::bool THEN value_buy ELSE est_value END)
    END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'value' AND NOT sqlc.arg(sort_asc)::bool THEN
        (CASE WHEN sqlc.arg(buy_basis)::bool THEN value_buy ELSE est_value END)
    END DESC,
    CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_asc)::bool THEN LOWER(name) END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'name' AND NOT sqlc.arg(sort_asc)::bool THEN LOWER(name) END DESC,
    CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_asc)::bool THEN name END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'name' AND NOT sqlc.arg(sort_asc)::bool THEN name END DESC,
    CASE WHEN sqlc.arg(sort_by)::text = 'qty' AND sqlc.arg(sort_asc)::bool THEN quantity END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'qty' AND NOT sqlc.arg(sort_asc)::bool THEN quantity END DESC,
    CASE WHEN sqlc.arg(sort_by)::text = 'volume' AND sqlc.arg(sort_asc)::bool THEN volume END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'volume' AND NOT sqlc.arg(sort_asc)::bool THEN volume END DESC,
    CASE WHEN sqlc.arg(sort_by)::text = 'stacks' AND sqlc.arg(sort_asc)::bool THEN inside_stacks END ASC,
    CASE WHEN sqlc.arg(sort_by)::text = 'stacks' AND NOT sqlc.arg(sort_asc)::bool THEN inside_stacks END DESC,
    name ASC,
    item_id ASC
LIMIT sqlc.arg(row_limit)::int OFFSET sqlc.arg(row_offset)::int;

-- name: FindAssetItemValueRank :one
WITH ranked AS (
    SELECT item_id,
           ROW_NUMBER() OVER (
               ORDER BY
                   CASE WHEN sqlc.arg(sort_by)::text = 'value' THEN
                       (CASE WHEN sqlc.arg(buy_basis)::bool THEN has_buy ELSE has_value END)
                   END DESC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'value' AND sqlc.arg(sort_asc)::bool THEN
                       (CASE WHEN sqlc.arg(buy_basis)::bool THEN value_buy ELSE est_value END)
                   END ASC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'value' AND NOT sqlc.arg(sort_asc)::bool THEN
                       (CASE WHEN sqlc.arg(buy_basis)::bool THEN value_buy ELSE est_value END)
                   END DESC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_asc)::bool THEN LOWER(name) END ASC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'name' AND NOT sqlc.arg(sort_asc)::bool THEN LOWER(name) END DESC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_asc)::bool THEN name END ASC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'name' AND NOT sqlc.arg(sort_asc)::bool THEN name END DESC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'qty' AND sqlc.arg(sort_asc)::bool THEN quantity END ASC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'qty' AND NOT sqlc.arg(sort_asc)::bool THEN quantity END DESC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'volume' AND sqlc.arg(sort_asc)::bool THEN volume END ASC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'volume' AND NOT sqlc.arg(sort_asc)::bool THEN volume END DESC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'stacks' AND sqlc.arg(sort_asc)::bool THEN inside_stacks END ASC,
                   CASE WHEN sqlc.arg(sort_by)::text = 'stacks' AND NOT sqlc.arg(sort_asc)::bool THEN inside_stacks END DESC,
                   name ASC,
                   item_id ASC
           )::bigint AS rn
    FROM asset_item_values
    WHERE user_id = sqlc.arg(user_id)
      AND character_id = ANY(sqlc.arg(character_ids)::bigint[])
      AND (sqlc.arg(location_id)::bigint = 0 OR location_id = sqlc.arg(location_id)::bigint)
      AND (
          (sqlc.arg(can_id)::bigint = 0 AND division <> 'can_card')
          OR
          (sqlc.arg(can_id)::bigint <> 0
           AND sqlc.arg(can_id)::bigint = ANY(ancestor_ids)
           AND NOT (parent_item_id = sqlc.arg(can_id)::bigint AND NOT is_ship AND has_children))
      )
      AND (sqlc.arg(tab)::text = 'all' OR division = sqlc.arg(tab)::text)
)
SELECT rn FROM ranked WHERE item_id = sqlc.arg(target_item_id)::bigint LIMIT 1;
