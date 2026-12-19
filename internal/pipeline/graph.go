// Package pipeline contains planning calculations independent of persistence
// and ESI. Quantities here are gross requirements, not inventory or progress.
package pipeline

import (
	"fmt"
	"math"
	"sort"
)

// Ingredient is the quantity consumed for one recipe run.
type Ingredient struct {
	TypeID   int64
	Quantity int64
}

// Recipe describes one explicitly selected route for a product.
type Recipe struct {
	ProductID int64
	Output    int64
	Inputs    []Ingredient
}

// Requirement separates requested final products from intermediate demand.
type Requirement struct {
	TypeID       int64
	Final        int64
	Intermediate int64
	Runs         int64
	Produced     int64
}

// Gross aggregates shared demands before rounding recipe runs. A missing
// recipe is a purchased leaf. All supplied recipes must be acyclic, including
// recipes that are not reachable from the requested targets.
func Gross(targets []Ingredient, recipes []Recipe) ([]Requirement, error) {
	byProduct := make(map[int64]Recipe, len(recipes))
	for _, r := range recipes {
		if r.ProductID <= 0 || r.Output <= 0 {
			return nil, fmt.Errorf("invalid recipe for product %d", r.ProductID)
		}
		if _, exists := byProduct[r.ProductID]; exists {
			return nil, fmt.Errorf("duplicate recipe for product %d", r.ProductID)
		}
		for _, in := range r.Inputs {
			if in.TypeID <= 0 || in.Quantity <= 0 {
				return nil, fmt.Errorf("invalid input for product %d", r.ProductID)
			}
		}
		byProduct[r.ProductID] = r
	}
	// A topological ordering ensures all parents contribute before a shared
	// child is rounded. Sorting makes errors and results deterministic.
	ids := make([]int64, 0, len(byProduct))
	for id := range byProduct {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	state := make(map[int64]uint8)
	var order []int64
	var visit func(int64) error
	visit = func(id int64) error {
		if state[id] == 1 {
			return fmt.Errorf("recipe cycle at product %d", id)
		}
		if state[id] == 2 {
			return nil
		}
		state[id] = 1
		for _, in := range byProduct[id].Inputs {
			if _, ok := byProduct[in.TypeID]; ok {
				if err := visit(in.TypeID); err != nil {
					return err
				}
			}
		}
		state[id] = 2
		order = append(order, id)
		return nil
	}
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	items := make(map[int64]*Requirement)
	item := func(id int64) *Requirement {
		if items[id] == nil {
			items[id] = &Requirement{TypeID: id}
		}
		return items[id]
	}
	for _, target := range targets {
		if target.TypeID <= 0 || target.Quantity <= 0 {
			return nil, fmt.Errorf("invalid target %d", target.TypeID)
		}
		row := item(target.TypeID)
		if target.Quantity > math.MaxInt64-row.Final {
			return nil, fmt.Errorf("target quantity overflow for %d", target.TypeID)
		}
		row.Final += target.Quantity
	}
	for i := len(order) - 1; i >= 0; i-- {
		id := order[i]
		row := items[id]
		if row == nil {
			continue
		}
		if row.Intermediate > math.MaxInt64-row.Final {
			return nil, fmt.Errorf("demand overflow for %d", id)
		}
		demand := row.Final + row.Intermediate
		r := byProduct[id]
		row.Runs = demand / r.Output
		if demand%r.Output != 0 {
			row.Runs++
		}
		if row.Runs > math.MaxInt64/r.Output {
			return nil, fmt.Errorf("output overflow for %d", id)
		}
		row.Produced = row.Runs * r.Output
		for _, in := range r.Inputs {
			if row.Runs > math.MaxInt64/in.Quantity {
				return nil, fmt.Errorf("input overflow for %d", in.TypeID)
			}
			qty := row.Runs * in.Quantity
			child := item(in.TypeID)
			if qty > math.MaxInt64-child.Intermediate {
				return nil, fmt.Errorf("demand overflow for %d", in.TypeID)
			}
			child.Intermediate += qty
		}
	}
	result := make([]Requirement, 0, len(items))
	for _, row := range items {
		result = append(result, *row)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].TypeID < result[j].TypeID })
	return result, nil
}
