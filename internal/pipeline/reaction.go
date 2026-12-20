package pipeline

import (
	"context"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
)

// ReactionPair is discovered from direct reaction output and the reprocessing
// products of a different formula, never from translated item names.
type ReactionPair struct {
	ProductID      int64
	NormalFormula  int64
	NormalOutput   int64
	RawFormula     int64
	RawProductID   int64
	RawOutput      int64
	RawPortionSize int64
}

type ReactionCatalogEntry struct {
	Pair         ReactionPair
	NormalInputs []Ingredient
	RawInputs    []Ingredient
	RawOutputs   []Ingredient
}

// DiscoverReactionPairs reads a consistent SDE transaction and returns every
// unique, valid published candidate pair. If one normal product has more than
// one candidate, all of them are returned so callers can flag the ambiguity;
// none is silently preferred and other reaction alternatives remain explicit
// choices, not automatic route switches.
func DiscoverReactionPairs(ctx context.Context, tx pgx.Tx) ([]ReactionPair, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT normal.product_type_id,normal.blueprint_type_id,normal.product_quantity,
		alt.blueprint_type_id,alt.product_type_id,alt.product_quantity,p.portion_size
		FROM sde_blueprints normal
		JOIN sde_blueprints alt ON normal.is_reaction AND alt.is_reaction AND alt.blueprint_type_id<>normal.blueprint_type_id
		JOIN sde_reprocessing r ON r.type_id=alt.product_type_id AND r.material_type_id=normal.product_type_id AND r.quantity>0
		JOIN sde_type_physics p ON p.type_id=alt.product_type_id
		JOIN sde_types n ON n.type_id=normal.blueprint_type_id AND n.published=1
		JOIN sde_types a ON a.type_id=alt.blueprint_type_id AND a.published=1
		ORDER BY normal.product_type_id,normal.blueprint_type_id,alt.blueprint_type_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pairs []ReactionPair
	seen := make(map[ReactionPair]bool)
	for rows.Next() {
		var p ReactionPair
		if err := rows.Scan(&p.ProductID, &p.NormalFormula, &p.NormalOutput,
			&p.RawFormula, &p.RawProductID, &p.RawOutput, &p.RawPortionSize); err != nil {
			return nil, err
		}
		if p.ProductID <= 0 || p.NormalFormula <= 0 || p.RawFormula <= 0 || p.RawProductID <= 0 ||
			p.NormalOutput <= 0 || p.RawOutput <= 0 || p.RawPortionSize <= 0 {
			return nil, fmt.Errorf("incomplete reaction pair")
		}
		if p.NormalFormula == p.RawFormula {
			return nil, fmt.Errorf("incomplete reaction pair")
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		pairs = append(pairs, p)
	}
	return pairs, rows.Err()
}

// ReactionCatalog loads material and byproduct rows in batches for every
// discovered pair, under the same caller-owned SDE read transaction.
func ReactionCatalog(ctx context.Context, tx pgx.Tx) ([]ReactionCatalogEntry, error) {
	pairs, err := DiscoverReactionPairs(ctx, tx)
	if err != nil {
		return nil, err
	}
	var formulas, rawIDs []int64
	seenFormula, seenRaw := map[int64]bool{}, map[int64]bool{}
	for _, pair := range pairs {
		for _, id := range []int64{pair.NormalFormula, pair.RawFormula} {
			if !seenFormula[id] {
				formulas = append(formulas, id)
				seenFormula[id] = true
			}
		}
		if !seenRaw[pair.RawProductID] {
			rawIDs = append(rawIDs, pair.RawProductID)
			seenRaw[pair.RawProductID] = true
		}
	}
	rows, err := tx.Query(ctx, `SELECT blueprint_type_id,material_type_id,quantity FROM sde_blueprint_materials
		WHERE blueprint_type_id=ANY($1::bigint[]) ORDER BY blueprint_type_id,material_type_id`, formulas)
	if err != nil {
		return nil, err
	}
	materials := make(map[int64][]Ingredient)
	for rows.Next() {
		var id int64
		var item Ingredient
		if err := rows.Scan(&id, &item.TypeID, &item.Quantity); err != nil {
			rows.Close()
			return nil, err
		}
		materials[id] = append(materials[id], item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `SELECT type_id,material_type_id,quantity FROM sde_reprocessing
		WHERE type_id=ANY($1::bigint[]) AND quantity>0 ORDER BY type_id,material_type_id`, rawIDs)
	if err != nil {
		return nil, err
	}
	reprocessed := make(map[int64][]Ingredient)
	for rows.Next() {
		var id int64
		var item Ingredient
		if err := rows.Scan(&id, &item.TypeID, &item.Quantity); err != nil {
			rows.Close()
			return nil, err
		}
		reprocessed[id] = append(reprocessed[id], item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	entries := make([]ReactionCatalogEntry, 0, len(pairs))
	for _, pair := range pairs {
		if len(materials[pair.NormalFormula]) == 0 || len(materials[pair.RawFormula]) == 0 || len(reprocessed[pair.RawProductID]) == 0 {
			return nil, fmt.Errorf("incomplete reaction data for product %d", pair.ProductID)
		}
		entries = append(entries, ReactionCatalogEntry{
			Pair: pair, NormalInputs: materials[pair.NormalFormula], RawInputs: materials[pair.RawFormula], RawOutputs: reprocessed[pair.RawProductID],
		})
	}
	return entries, nil
}

type ReactionValue struct {
	InputCost    float64
	OutputValue  float64
	ReprocessFee float64
	ProfitRatio  float64
}

// ValueReaction computes (output minus input minus fee)/input for actual
// quantities. Both sides use the supplied estimated-value map. Reprocessing
// fees use adjusted prices for recovered outputs; absent prices are errors.
// Courier costs and installation fees are intentionally not inferred here.
func ValueReaction(inputs, outputs []Ingredient, estimated, adjusted map[int64]float64, feeFraction float64) (ReactionValue, error) {
	var out ReactionValue
	if len(inputs) == 0 || len(outputs) == 0 || feeFraction < 0 || feeFraction > 1 ||
		math.IsNaN(feeFraction) || math.IsInf(feeFraction, 0) {
		return out, fmt.Errorf("invalid reaction comparison")
	}
	value := func(items []Ingredient, prices map[int64]float64) (float64, error) {
		var total float64
		for _, item := range items {
			if item.TypeID <= 0 || item.Quantity < 0 {
				return 0, fmt.Errorf("invalid quantity for %d", item.TypeID)
			}
			if item.Quantity == 0 {
				continue
			}
			price, ok := prices[item.TypeID]
			if !ok || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
				return 0, fmt.Errorf("missing price or invalid quantity for %d", item.TypeID)
			}
			total += float64(item.Quantity) * price
			if math.IsInf(total, 0) || math.IsNaN(total) {
				return 0, fmt.Errorf("reaction value overflow")
			}
		}
		return total, nil
	}
	var err error
	if out.InputCost, err = value(inputs, estimated); err != nil {
		return ReactionValue{}, fmt.Errorf("missing input value: %w", err)
	}
	if out.InputCost <= 0 {
		return ReactionValue{}, fmt.Errorf("reaction input value must be positive")
	}
	if out.OutputValue, err = value(outputs, estimated); err != nil {
		return ReactionValue{}, err
	}
	if feeFraction > 0 {
		base, err := value(outputs, adjusted)
		if err != nil {
			return ReactionValue{}, err
		}
		out.ReprocessFee = base * feeFraction
	}
	out.ProfitRatio = (out.OutputValue - out.InputCost - out.ReprocessFee) / out.InputCost
	return out, nil
}
