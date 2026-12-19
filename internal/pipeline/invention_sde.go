package pipeline

import (
	"context"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

// InventionOrigin describes one stored activity that invents the requested
// output blueprint. Multiple origins remain distinct, especially for relics.
type InventionOrigin struct {
	BlueprintID, ProductBlueprintID, Runs int64
	Probability                           float64
}

// InventionOrigins does not choose among origins or infer missing probability.
func InventionOrigins(ctx context.Context, tx pgx.Tx, blueprintID int64) ([]InventionOrigin, error) {
	if blueprintID <= 0 {
		return nil, fmt.Errorf("invalid invented blueprint")
	}
	rows, err := tx.Query(ctx, `SELECT blueprint_type_id,product_type_id,runs,probability
		FROM sde_invention WHERE product_type_id=$1 ORDER BY blueprint_type_id`, blueprintID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var origins []InventionOrigin
	for rows.Next() {
		var origin InventionOrigin
		if err := rows.Scan(&origin.BlueprintID, &origin.ProductBlueprintID, &origin.Runs, &origin.Probability); err != nil {
			return nil, err
		}
		origins = append(origins, origin)
	}
	return origins, rows.Err()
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
