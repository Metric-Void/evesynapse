-- ---------------------------------------------------------------------
-- Reactions tool: demand figures for formula products and saved
-- facilities (user_industry_facilities, schema 227).
-- ---------------------------------------------------------------------
-- name: ListReactionDemand :many
-- The stored 7-day traded figures for a set of types in one region:
-- daily volume and ISK traded, the VWAPs and trend for the value read.
SELECT s.type_id, s.avg_vol_7d, s.isk_traded_7d, s.traded_avg_7d, s.traded_avg_30d, s.ma_trend_pct,
       COALESCE(v.swing_30d, s.volatility_30d) AS volatility_30d,
       COALESCE(v.signal, '')::text AS signal, v.vs_value_pct, v.value_band
FROM market_region_stats s
LEFT JOIN market_value_moves v ON v.region_id = s.region_id AND v.type_id = s.type_id
WHERE s.region_id = sqlc.arg(region_id) AND s.type_id = ANY(sqlc.arg(type_ids)::bigint[]);
-- name: ListUserIndustryFacilities :many
SELECT id, user_id, name, structure_id, system_id, hull_type_id, activity, me_rig, te_rig,
       facility_tax_pct, sci_override_pct, is_default, created_at, updated_at,
       courier_isk, courier_m3, courier_jita_sell_pct, rig_fit_mode, service_fit_mode,
       eligible_for_auto
FROM user_industry_facilities
WHERE user_id = $1
ORDER BY activity, is_default DESC, name, id
LIMIT 200;
-- name: InsertUserIndustryFacility :one
INSERT INTO user_industry_facilities (user_id, name, structure_id, system_id, hull_type_id, activity,
                                      me_rig, te_rig, facility_tax_pct, sci_override_pct, is_default,
                                      courier_isk, courier_m3, courier_jita_sell_pct, eligible_for_auto)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
RETURNING id;
-- name: UpdateUserIndustryFacility :exec
UPDATE user_industry_facilities
SET name = $3, structure_id = $4, system_id = $5, hull_type_id = $6, activity = $7, me_rig = $8, te_rig = $9,
    facility_tax_pct = $10, sci_override_pct = $11, is_default = $12,
    courier_isk = $13, courier_m3 = $14, courier_jita_sell_pct = $15,
    eligible_for_auto = $16, updated_at = now()
WHERE id = $1 AND user_id = $2;
-- name: ClearUserIndustryFacilityDefault :exec
-- One default per activity: setting a new one clears the others.
UPDATE user_industry_facilities SET is_default = FALSE, updated_at = now()
WHERE user_id = $1 AND activity = $2 AND id <> $3 AND is_default;
-- name: DeleteUserIndustryFacility :exec
DELETE FROM user_industry_facilities WHERE id = $1 AND user_id = $2;
-- name: ListReactionCostIndexMedians :many
-- The median reaction cost index per security band over the systems
-- that run reactions (above the index floor every idle system sits
-- on): the presets' SCI when no system is picked. Read once an hour.
SELECT CAST(CASE WHEN s.system_id BETWEEN 31000000 AND 31999999 THEN 'wh'
                 WHEN s.security <= 0 THEN 'null' ELSE 'low' END AS text) AS band,
       CAST(percentile_cont(0.5) WITHIN GROUP (ORDER BY i.cost_index) AS float8) AS median
FROM industry_cost_indices i
JOIN sde_systems s ON s.system_id = i.solar_system_id
WHERE i.activity = 'reaction' AND s.security < 0.45
  AND i.cost_index > (SELECT MIN(f.cost_index) FROM industry_cost_indices f WHERE f.activity = 'reaction')
GROUP BY 1;
-- name: GetReactionUses :one
-- Whether a published reaction formula makes the type, and how many
-- published reaction formulas consume it: the market page's line.
SELECT
    CAST(EXISTS (SELECT 1 FROM sde_blueprints b
                 JOIN sde_types f ON f.type_id = b.blueprint_type_id AND f.published = 1
                 WHERE b.is_reaction AND b.product_type_id = $1) AS boolean) AS reacted,
    CAST((SELECT COUNT(DISTINCT m.blueprint_type_id) FROM sde_blueprint_materials m
          JOIN sde_blueprints b ON b.blueprint_type_id = m.blueprint_type_id AND b.is_reaction
          JOIN sde_types f ON f.type_id = b.blueprint_type_id AND f.published = 1
          WHERE m.material_type_id = $1) AS bigint) AS used_in;
-- name: GetUserReactionPrefs :one
SELECT user_id, facility, region_id, in_basis, out_basis, haul_isk_m3, rx_level,
       max_job, stages, min_split, sub_running, sub_hangar, updated_at
FROM user_reaction_prefs
WHERE user_id = $1;
-- name: UpsertUserReactionPrefs :exec
INSERT INTO user_reaction_prefs (
    user_id, facility, region_id, in_basis, out_basis, haul_isk_m3, rx_level,
    max_job, stages, min_split, sub_running, sub_hangar, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, now())
ON CONFLICT (user_id) DO UPDATE SET
    facility    = EXCLUDED.facility,
    region_id   = EXCLUDED.region_id,
    in_basis    = EXCLUDED.in_basis,
    out_basis   = EXCLUDED.out_basis,
    haul_isk_m3 = EXCLUDED.haul_isk_m3,
    rx_level    = EXCLUDED.rx_level,
    max_job     = EXCLUDED.max_job,
    stages      = EXCLUDED.stages,
    min_split   = EXCLUDED.min_split,
    sub_running = EXCLUDED.sub_running,
    sub_hangar  = EXCLUDED.sub_hangar,
    updated_at  = now();
-- name: UpsertCorpStructureRig :exec
INSERT INTO corp_structure_rigs (structure_id, corp_id, me_rig, te_rig, rigs_known, updated_at)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (structure_id) DO UPDATE SET
    corp_id    = EXCLUDED.corp_id,
    me_rig     = EXCLUDED.me_rig,
    te_rig     = EXCLUDED.te_rig,
    rigs_known = EXCLUDED.rigs_known,
    updated_at = now();
-- name: ListCorpStructureRigs :many
SELECT structure_id, corp_id, me_rig, te_rig, rigs_known, updated_at
FROM corp_structure_rigs
WHERE structure_id = ANY(sqlc.arg(structure_ids)::bigint[]);
