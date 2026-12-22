package pipeline

import (
	"context"
	"fmt"
	"math/big"
	"sort"

	"github.com/jackc/pgx/v5"
)

// GasPair is one published normal gas to compressed gas candidate. Issue is
// empty for a usable pair and otherwise explains why the pair is disabled.
type GasPair struct {
	TypeID         int64
	CompressedID   int64
	Name           string
	CompressedName string
	Issue          string
}

// GasCatalog builds the compressed gas catalog from stored SDE data in one
// batched read. Pairs are filtered to published normal and compressed types
// where the compressed type's market group is inside the ReprocessingGas
// subtree (market group 2814). Portion size and decompression output are
// checked against sde_reprocessing; invalid or ambiguous pairs are returned
// with an Issue so callers can disable them.
func (s Store) GasCatalog(ctx context.Context, tx pgx.Tx) ([]GasPair, error) {
	type candidate struct {
		pair    GasPair
		portion int64
		outputs []Ingredient
	}
	var candidates []candidate
	index := make(map[struct{ normal, compressed int64 }]int)
	rows, err := tx.Query(ctx, `WITH RECURSIVE compressed_gas_groups AS (
		SELECT market_group_id FROM sde_market_groups WHERE market_group_id=$1
		UNION
		SELECT child.market_group_id
		FROM sde_market_groups child
		JOIN compressed_gas_groups parent ON child.parent_group_id=parent.market_group_id
	)
	SELECT c.type_id,COALESCE(n.name,''),c.compressed_type_id,COALESCE(cn.name,''),
		COALESCE(p.portion_size,0),r.type_id IS NOT NULL,
		COALESCE(r.material_type_id,0),COALESCE(r.quantity,0)
	FROM sde_compressible_types c
	LEFT JOIN sde_types n ON n.type_id=c.type_id
	LEFT JOIN sde_types cn ON cn.type_id=c.compressed_type_id
	JOIN compressed_gas_groups gas ON gas.market_group_id=cn.market_group_id
	LEFT JOIN sde_type_physics p ON p.type_id=c.compressed_type_id
	LEFT JOIN sde_reprocessing r ON r.type_id=c.compressed_type_id
	WHERE COALESCE(n.published,0)=1 AND COALESCE(cn.published,0)=1
	ORDER BY c.type_id,c.compressed_type_id,r.material_type_id`, reprocessingGroupGas)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var normalID, compressedID, portion, outputType, outputQuantity int64
		var normalName, compressedName string
		var hasOutput bool
		if err := rows.Scan(&normalID, &normalName, &compressedID, &compressedName,
			&portion, &hasOutput, &outputType, &outputQuantity); err != nil {
			rows.Close()
			return nil, err
		}
		key := struct{ normal, compressed int64 }{normalID, compressedID}
		at, seen := index[key]
		if !seen {
			pair := GasPair{
				TypeID: normalID, CompressedID: compressedID,
				Name: normalName, CompressedName: compressedName,
			}
			if normalID <= 0 || compressedID <= 0 || normalID == compressedID {
				pair.Issue = "invalid compression mapping"
			}
			at = len(candidates)
			index[key] = at
			candidates = append(candidates, candidate{pair: pair, portion: portion})
		}
		if hasOutput {
			candidates[at].outputs = append(candidates[at].outputs,
				Ingredient{TypeID: outputType, Quantity: outputQuantity})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	out := make([]GasPair, 0, len(candidates))
	if len(candidates) == 0 {
		return out, nil
	}
	normalCounts := make(map[int64]int, len(candidates))
	compressedCounts := make(map[int64]int, len(candidates))
	for _, c := range candidates {
		normalCounts[c.pair.TypeID]++
		compressedCounts[c.pair.CompressedID]++
	}
	yieldNum, yieldDen, yieldErr := stockCategoryYield(ReprocessingGas, ReprocessingSettings{})
	for _, c := range candidates {
		pair := c.pair
		if pair.Issue == "" && (normalCounts[pair.TypeID] > 1 || compressedCounts[pair.CompressedID] > 1) {
			pair.Issue = "ambiguous compression mapping"
		}
		if pair.Issue == "" {
			switch {
			case yieldErr != nil || yieldNum <= 0 || yieldDen <= 0 || yieldNum > yieldDen:
				pair.Issue = "invalid compressed gas yield"
			case c.portion <= 0:
				pair.Issue = "missing or invalid portion size"
			case c.portion != 1:
				pair.Issue = "unsupported decompression portion size"
			default:
				switch {
				case len(c.outputs) == 0:
					pair.Issue = "missing decompression output"
				case len(c.outputs) > 1:
					pair.Issue = "ambiguous decompression output"
				case c.outputs[0].TypeID <= 0 || c.outputs[0].Quantity <= 0:
					pair.Issue = "invalid decompression output"
				case c.outputs[0].TypeID != pair.TypeID:
					pair.Issue = "decompression output does not match paired gas"
				case c.outputs[0].Quantity != 1:
					pair.Issue = "unsupported decompression ratio"
				}
			}
		}
		out = append(out, pair)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].TypeID != out[j].TypeID {
			return out[i].TypeID < out[j].TypeID
		}
		return out[i].CompressedID < out[j].CompressedID
	})
	return out, nil
}

func validateGasChoices(catalog []GasPair, choices map[int64]int64) error {
	expected := make(map[int64]GasPair, len(catalog))
	for _, pair := range catalog {
		if _, duplicate := expected[pair.TypeID]; duplicate {
			return fmt.Errorf("%w: ambiguous gas catalog", ErrConflict)
		}
		expected[pair.TypeID] = pair
	}
	if len(choices) != len(expected) {
		return fmt.Errorf("%w: gas choices are incomplete or contain unknown gas types", ErrConflict)
	}
	for typeID, compressedID := range choices {
		pair, ok := expected[typeID]
		if !ok {
			return fmt.Errorf("%w: unknown gas type", ErrConflict)
		}
		if compressedID == 0 {
			continue
		}
		if pair.Issue != "" || compressedID != pair.CompressedID {
			return fmt.Errorf("%w: gas choice is unavailable or stale", ErrConflict)
		}
	}
	return nil
}

func resolveSavedGasChoices(stored map[int64]int64, catalog []GasPair) map[int64]int64 {
	byNormal := make(map[int64]GasPair, len(catalog))
	for _, pair := range catalog {
		if _, exists := byNormal[pair.TypeID]; !exists {
			byNormal[pair.TypeID] = pair
		}
	}
	out := make(map[int64]int64, len(stored))
	for typeID, compressedID := range stored {
		if compressedID <= 0 {
			continue
		}
		pair, ok := byNormal[typeID]
		if !ok || pair.Issue != "" || pair.CompressedID != compressedID {
			out[typeID] = -compressedID
			continue
		}
		out[typeID] = compressedID
	}
	return out
}

// CompressedGasRequired converts a normal gas quantity into the smallest whole
// compressed batch whose floored decompression output covers it:
// ceil(quantity * 100 / 95), using the existing compressed gas yield constants.
func CompressedGasRequired(quantity int64) (int64, error) {
	if quantity < 0 {
		return 0, fmt.Errorf("invalid gas quantity")
	}
	if quantity == 0 {
		return 0, nil
	}
	if compressedGasYieldNumerator <= 0 || compressedGasYieldDenominator <= 0 {
		return 0, fmt.Errorf("invalid compressed gas yield")
	}
	numerator := new(big.Int).Mul(big.NewInt(quantity), big.NewInt(compressedGasYieldDenominator))
	numerator.Add(numerator, big.NewInt(compressedGasYieldNumerator-1))
	numerator.Quo(numerator, big.NewInt(compressedGasYieldNumerator))
	if !numerator.IsInt64() {
		return 0, fmt.Errorf("compressed gas quantity overflow")
	}
	return numerator.Int64(), nil
}
