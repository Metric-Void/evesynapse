package pipeline

import (
	"fmt"
	"math"
	"sort"
)

// ConfiguredRecipe supplies the resolved per-line material factor and the
// maximum runs for intermediate lines. It does not infer facility support.
type ConfiguredRecipe struct {
	Recipe
	FactorNumerator, FactorDenominator int64
	MaxRunsPerLine                     int64
}

// RootBatch preserves the user's explicit final lines instead of pooling
// them with intermediate demand for the same product.
type RootBatch struct {
	ProductID, RunsPerLine, Lines int64
}

// GrossLines aggregates compatible intermediate demand, splits it into
// lines and rounds every input per line. Root lines retain their chosen split.
// It does not use physical stock, production, timing, costs or progress.
func GrossLines(roots []RootBatch, configs []ConfiguredRecipe) ([]Requirement, error) {
	recipes := make([]Recipe, 0, len(configs))
	byID := make(map[int64]ConfiguredRecipe, len(configs))
	for _, config := range configs {
		if config.FactorNumerator <= 0 || config.FactorDenominator <= 0 || config.MaxRunsPerLine <= 0 {
			return nil, fmt.Errorf("invalid recipe line settings")
		}
		recipes = append(recipes, config.Recipe)
		byID[config.ProductID] = config
	}
	// Validate recipe IDs, positive materials and cycles without doing a
	// fictitious unsplit gross expansion.
	if _, err := Gross(nil, recipes); err != nil {
		return nil, err
	}
	state := map[int64]bool{}
	var order []int64
	var visit func(int64)
	visit = func(id int64) {
		if state[id] {
			return
		}
		state[id] = true
		for _, input := range byID[id].Inputs {
			visit(input.TypeID)
		}
		order = append(order, id)
	}
	var ids []int64
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		visit(id)
	}
	rows := map[int64]*Requirement{}
	get := func(id int64) *Requirement {
		if rows[id] == nil {
			rows[id] = &Requirement{TypeID: id}
		}
		return rows[id]
	}
	byRoot := map[int64][]RootBatch{}
	for _, root := range roots {
		config, ok := byID[root.ProductID]
		if !ok || root.RunsPerLine <= 0 || root.Lines <= 0 || root.RunsPerLine > math.MaxInt64/root.Lines {
			return nil, fmt.Errorf("invalid root line")
		}
		runs := root.RunsPerLine * root.Lines
		if runs > math.MaxInt64/config.Output {
			return nil, fmt.Errorf("root output overflow")
		}
		qty := runs * config.Output
		row := get(root.ProductID)
		if qty > math.MaxInt64-row.Final {
			return nil, fmt.Errorf("root demand overflow")
		}
		row.Final += qty
		byRoot[root.ProductID] = append(byRoot[root.ProductID], root)
	}
	addLines := func(row *Requirement, config ConfiguredRecipe, runsPerLine, lines int64) error {
		if runsPerLine <= 0 || lines <= 0 || runsPerLine > math.MaxInt64/lines {
			return fmt.Errorf("line run overflow")
		}
		runs := runsPerLine * lines
		if runs > math.MaxInt64-row.Runs || runs > math.MaxInt64/config.Output ||
			runs*config.Output > math.MaxInt64-row.Produced {
			return fmt.Errorf("recipe output overflow")
		}
		row.Runs += runs
		row.Produced += runs * config.Output
		for _, input := range config.Inputs {
			qty, err := MaterialForLine(input.Quantity, runsPerLine, config.FactorNumerator, config.FactorDenominator)
			if err != nil || qty > math.MaxInt64/lines {
				return fmt.Errorf("material line overflow for %d", input.TypeID)
			}
			qty *= lines
			child := get(input.TypeID)
			if qty > math.MaxInt64-child.Intermediate {
				return fmt.Errorf("material demand overflow for %d", input.TypeID)
			}
			child.Intermediate += qty
		}
		return nil
	}
	for i := len(order) - 1; i >= 0; i-- {
		id := order[i]
		row := rows[id]
		if row == nil {
			continue
		}
		config, makeIt := byID[id]
		if !makeIt {
			continue
		}
		for _, root := range byRoot[id] {
			if err := addLines(row, config, root.RunsPerLine, root.Lines); err != nil {
				return nil, err
			}
		}
		// Extra intermediate demand is distinct from a final target of the
		// same product: the target's explicit lines are not pooled into it.
		runs := row.Intermediate / config.Output
		if row.Intermediate%config.Output != 0 {
			runs++
		}
		full, tail := runs/config.MaxRunsPerLine, runs%config.MaxRunsPerLine
		if full > 0 {
			if err := addLines(row, config, config.MaxRunsPerLine, full); err != nil {
				return nil, err
			}
		}
		if tail > 0 {
			if err := addLines(row, config, tail, 1); err != nil {
				return nil, err
			}
		}
	}
	out := make([]Requirement, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TypeID < out[j].TypeID })
	return out, nil
}
