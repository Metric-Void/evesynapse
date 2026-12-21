package pipeline

import (
	"context"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

// inventionOriginRecord is the batched reference data for one published
// invention origin. Relic origins intentionally have no sde_blueprints row;
// HasBlueprint is false while GroupID still identifies group 997 origins.
type inventionOriginRecord struct {
	InventionOrigin
	Name                      string
	GroupID                   int64
	HasBlueprint              bool
	IsReaction                bool
	MaxProductionLimit        int64
	CopyingTimeSeconds        int64
	BlueprintInventionSeconds int64
	CopyingActivitySeconds    int64
	InventionActivitySeconds  int64
	HasCopyingActivity        bool
	HasInventionActivity      bool
	Materials                 []Ingredient
	MaterialsInvalid          bool
}

type inventionBlueprintDetail struct {
	IsReaction         bool
	MaxProductionLimit int64
	CopyingSeconds     int64
	InventionSeconds   int64
}

func uniquePositiveIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// loadPublishedInventionOrigins reads all published origins for the requested
// destination blueprints in one query. It never joins sde_blueprints: relic
// origins (group 997) have no manufacturing blueprint row.
func loadPublishedInventionOrigins(ctx context.Context, tx pgx.Tx, blueprintIDs []int64) (map[int64][]inventionOriginRecord, error) {
	ids := uniquePositiveIDs(blueprintIDs)
	out := make(map[int64][]inventionOriginRecord)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT i.blueprint_type_id,i.product_type_id,i.runs,i.probability,t.name,t.group_id
		FROM sde_invention i
		JOIN sde_types t ON t.type_id=i.blueprint_type_id AND t.published=1
		WHERE i.product_type_id=ANY($1::bigint[])
		ORDER BY i.product_type_id,i.blueprint_type_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var record inventionOriginRecord
		if err := rows.Scan(&record.BlueprintID, &record.ProductBlueprintID, &record.Runs,
			&record.Probability, &record.Name, &record.GroupID); err != nil {
			return nil, err
		}
		out[record.ProductBlueprintID] = append(out[record.ProductBlueprintID], record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadInventionBlueprintDetails batches the optional blueprint-row details
// (copying and activity times). Missing rows are expected for relic origins.
func loadInventionBlueprintDetails(ctx context.Context, tx pgx.Tx, originIDs []int64) (map[int64]inventionBlueprintDetail, error) {
	ids := uniquePositiveIDs(originIDs)
	out := make(map[int64]inventionBlueprintDetail)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT blueprint_type_id,CASE WHEN is_reaction THEN true ELSE false END,
		max_production_limit,copying_time_seconds,invention_time_seconds
		FROM sde_blueprints WHERE blueprint_type_id=ANY($1::bigint[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var detail inventionBlueprintDetail
		if err := rows.Scan(&id, &detail.IsReaction, &detail.MaxProductionLimit,
			&detail.CopyingSeconds, &detail.InventionSeconds); err != nil {
			return nil, err
		}
		out[id] = detail
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadInventionActivities batches invention and copying activity times. Relic
// origins have only an invention activity row and no blueprint row.
func loadInventionActivities(ctx context.Context, tx pgx.Tx, originIDs []int64) (map[int64]map[string]int64, error) {
	ids := uniquePositiveIDs(originIDs)
	out := make(map[int64]map[string]int64)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT blueprint_type_id,activity,time FROM sde_blueprint_activities
		WHERE blueprint_type_id=ANY($1::bigint[]) AND activity IN ('invention','copying')`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var activity string
		var seconds int64
		if err := rows.Scan(&id, &activity, &seconds); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = make(map[string]int64)
		}
		out[id][activity] = seconds
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// loadInventionMaterialBatch reads per-attempt invention materials for every
// origin in one query. invalid reports malformed stored rows rather than
// silently dropping them.
func loadInventionMaterialBatch(ctx context.Context, tx pgx.Tx, originIDs []int64) (map[int64][]Ingredient, map[int64]bool, error) {
	ids := uniquePositiveIDs(originIDs)
	out := make(map[int64][]Ingredient)
	invalid := make(map[int64]bool)
	if len(ids) == 0 {
		return out, invalid, nil
	}
	rows, err := tx.Query(ctx, `SELECT blueprint_type_id,material_type_id,quantity
		FROM sde_invention_materials WHERE blueprint_type_id=ANY($1::bigint[])
		ORDER BY blueprint_type_id,material_type_id`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var originID int64
		var material Ingredient
		if err := rows.Scan(&originID, &material.TypeID, &material.Quantity); err != nil {
			return nil, nil, err
		}
		if originID <= 0 || material.TypeID <= 0 || material.Quantity <= 0 {
			if originID > 0 {
				invalid[originID] = true
			}
			continue
		}
		out[originID] = append(out[originID], material)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return out, invalid, nil
}

// loadInventionDecryptors reads only the requested published decryptors. A
// missing or malformed record is omitted so callers can report it as an
// explicit warning instead of failing an otherwise valid plan.
func loadInventionDecryptors(ctx context.Context, tx pgx.Tx, decryptorIDs []int64) (map[int64]Decryptor, error) {
	ids := uniquePositiveIDs(decryptorIDs)
	out := make(map[int64]Decryptor)
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT t.type_id,t.name,
		max(a.value) FILTER (WHERE a.attribute_id=1112),
		max(a.value) FILTER (WHERE a.attribute_id=1113),
		max(a.value) FILTER (WHERE a.attribute_id=1114),
		max(a.value) FILTER (WHERE a.attribute_id=1124)
		FROM sde_types t LEFT JOIN sde_type_attributes a ON a.type_id=t.type_id
		WHERE t.type_id=ANY($1::bigint[]) AND t.group_id=1304 AND t.published=1
		GROUP BY t.type_id,t.name ORDER BY t.type_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d Decryptor
		var probability, me, te, runs *float64
		if err := rows.Scan(&d.TypeID, &d.Name, &probability, &me, &te, &runs); err != nil {
			return nil, err
		}
		integer := func(v *float64) bool {
			return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v == math.Trunc(*v) && *v >= -1000 && *v <= 1000
		}
		if probability == nil || math.IsNaN(*probability) || math.IsInf(*probability, 0) || *probability <= 0 ||
			!integer(me) || !integer(te) || !integer(runs) {
			continue
		}
		d.Probability, d.MaterialDelta, d.TimeDelta, d.RunsDelta = *probability, int64(*me), int64(*te), int64(*runs)
		out[d.TypeID] = d
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// InventionOrigin describes one stored activity that invents the requested
// output blueprint. Multiple origins remain distinct, especially for relics.
type InventionOrigin struct {
	BlueprintID, ProductBlueprintID, Runs int64
	Probability                           float64
}

// InventionOriginsBatch returns published invention origins for every requested
// destination blueprint in one query. Each recipe keeps the same
// blueprint_type_id order as InventionOrigins; missing recipes have no entry.
func InventionOriginsBatch(ctx context.Context, tx pgx.Tx, blueprintIDs []int64) (map[int64][]InventionOrigin, error) {
	ids := uniquePositiveIDs(blueprintIDs)
	out := make(map[int64][]InventionOrigin, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT i.blueprint_type_id,i.product_type_id,i.runs,i.probability
		FROM sde_invention i
		JOIN sde_types origin ON origin.type_id=i.blueprint_type_id AND origin.published=1
		JOIN sde_types destination ON destination.type_id=i.product_type_id AND destination.published=1
		WHERE i.product_type_id=ANY($1::bigint[])
		ORDER BY i.product_type_id,i.blueprint_type_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var origin InventionOrigin
		if err := rows.Scan(&origin.BlueprintID, &origin.ProductBlueprintID, &origin.Runs, &origin.Probability); err != nil {
			return nil, err
		}
		out[origin.ProductBlueprintID] = append(out[origin.ProductBlueprintID], origin)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// InventionOrigins does not choose among origins or infer missing probability.
func InventionOrigins(ctx context.Context, tx pgx.Tx, blueprintID int64) ([]InventionOrigin, error) {
	if blueprintID <= 0 {
		return nil, fmt.Errorf("invalid invented blueprint")
	}
	origins, err := InventionOriginsBatch(ctx, tx, []int64{blueprintID})
	if err != nil {
		return nil, err
	}
	return origins[blueprintID], nil
}

// InventionMaterials reads inputs per attempt for the explicitly chosen
// source blueprint; an empty result means reference data is incomplete.
func InventionMaterials(ctx context.Context, tx pgx.Tx, originID int64) ([]Ingredient, error) {
	if originID <= 0 {
		return nil, fmt.Errorf("invalid invention origin")
	}
	rows, err := tx.Query(ctx, `SELECT material_type_id,quantity FROM sde_invention_materials
		WHERE blueprint_type_id=$1 ORDER BY material_type_id`, originID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var materials []Ingredient
	for rows.Next() {
		var material Ingredient
		if err := rows.Scan(&material.TypeID, &material.Quantity); err != nil {
			return nil, err
		}
		if material.TypeID <= 0 || material.Quantity <= 0 {
			return nil, fmt.Errorf("invalid stored invention material")
		}
		materials = append(materials, material)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(materials) == 0 {
		return nil, fmt.Errorf("invention materials unavailable for %d", originID)
	}
	return materials, nil
}

// Decryptor contains the stored dogma modifiers used by invention.
type Decryptor struct {
	TypeID                   int64
	Name                     string
	Probability              float64
	MaterialDelta, TimeDelta int64
	RunsDelta                int64
}

// Decryptors only returns complete, valid stored dogma records. Missing or
// malformed modifiers are errors rather than silently assuming neutral values.
// Attributes 1112, 1113, 1114 and 1124 are invention probability multiplier,
// material efficiency, time efficiency and run modifiers respectively.
func Decryptors(ctx context.Context, tx pgx.Tx) ([]Decryptor, error) {
	rows, err := tx.Query(ctx, `SELECT t.type_id,t.name,
		max(a.value) FILTER (WHERE a.attribute_id=1112),
		max(a.value) FILTER (WHERE a.attribute_id=1113),
		max(a.value) FILTER (WHERE a.attribute_id=1114),
		max(a.value) FILTER (WHERE a.attribute_id=1124)
		FROM sde_types t LEFT JOIN sde_type_attributes a ON a.type_id=t.type_id
		WHERE t.group_id=1304 AND t.published=1
		GROUP BY t.type_id,t.name ORDER BY t.name,t.type_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Decryptor
	for rows.Next() {
		var d Decryptor
		var probability, me, te, runs *float64
		if err := rows.Scan(&d.TypeID, &d.Name, &probability, &me, &te, &runs); err != nil {
			return nil, err
		}
		integer := func(v *float64) bool {
			return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v == math.Trunc(*v) && *v >= -1000 && *v <= 1000
		}
		if probability == nil || math.IsNaN(*probability) || math.IsInf(*probability, 0) || *probability <= 0 ||
			!integer(me) || !integer(te) || !integer(runs) {
			return nil, fmt.Errorf("incomplete decryptor attributes for %d", d.TypeID)
		}
		d.Probability, d.MaterialDelta, d.TimeDelta, d.RunsDelta = *probability, int64(*me), int64(*te), int64(*runs)
		out = append(out, d)
	}
	return out, rows.Err()
}
