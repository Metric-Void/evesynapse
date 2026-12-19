package pipeline

import (
	"fmt"
	"math"
	"sort"
)

// NetRequirement records demand and distinct physical and expected supply.
// A missing recipe means the remaining amount is purchased, not produced.
type NetRequirement struct {
	TypeID       int64
	Final        int64
	Intermediate int64
	Stock        int64
	InProduction int64
	Remaining    int64
	Runs         int64
	Produced     int64
}

// NetReservation retains the input lot index for transfer explanations.
type NetReservation struct {
	TypeID        int64
	LotIndex      int
	Quantity      int64
	NeedsShipping bool
}

// Net calculates one job at one destination. It expands only the uncovered
// quantity of each selected recipe; shared child demand is aggregated before
// rounding. Remaining lots carry into the next job. It does not model facility
// factors, multi-location recipes, byproducts, progress, or source selection.
// Build-new excludes final hangar stock but still counts selected production.
func Net(targets []Ingredient, recipes []Recipe, lots []Lot, destination int64, buildNew bool) ([]NetRequirement, []NetReservation, []Lot, error) {
	if destination <= 0 {
		return nil, nil, nil, fmt.Errorf("invalid destination")
	}
	byProduct := make(map[int64]Recipe, len(recipes))
	for _, recipe := range recipes {
		if recipe.ProductID <= 0 || recipe.Output <= 0 {
			return nil, nil, nil, fmt.Errorf("invalid recipe for product %d", recipe.ProductID)
		}
		if _, ok := byProduct[recipe.ProductID]; ok {
			return nil, nil, nil, fmt.Errorf("duplicate recipe for product %d", recipe.ProductID)
		}
		for _, input := range recipe.Inputs {
			if input.TypeID <= 0 || input.Quantity <= 0 {
				return nil, nil, nil, fmt.Errorf("invalid input for product %d", recipe.ProductID)
			}
		}
		byProduct[recipe.ProductID] = recipe
	}
	// Reverse postorder puts all consumers ahead of a shared ingredient.
	state := map[int64]uint8{}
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
		for _, input := range byProduct[id].Inputs {
			if err := visit(input.TypeID); err != nil {
				return err
			}
		}
		state[id] = 2
		order = append(order, id)
		return nil
	}
	ids := make([]int64, 0, len(byProduct)+len(targets))
	for id := range byProduct {
		ids = append(ids, id)
	}
	for _, target := range targets {
		ids = append(ids, target.TypeID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, nil, nil, err
		}
	}
	requirements := make(map[int64]*NetRequirement)
	get := func(id int64) *NetRequirement {
		if requirements[id] == nil {
			requirements[id] = &NetRequirement{TypeID: id}
		}
		return requirements[id]
	}
	for _, target := range targets {
		if target.TypeID <= 0 || target.Quantity <= 0 {
			return nil, nil, nil, fmt.Errorf("invalid target %d", target.TypeID)
		}
		row := get(target.TypeID)
		if target.Quantity > math.MaxInt64-row.Final {
			return nil, nil, nil, fmt.Errorf("target quantity overflow for %d", target.TypeID)
		}
		row.Final += target.Quantity
	}
	remainingLots := append([]Lot(nil), lots...)
	var reservations []NetReservation
	for i := len(order) - 1; i >= 0; i-- {
		id := order[i]
		row := requirements[id]
		if row == nil {
			continue
		}
		if row.Intermediate > math.MaxInt64-row.Final {
			return nil, nil, nil, fmt.Errorf("demand overflow for %d", id)
		}
		demands := []Demand{
			{TypeID: id, LocationID: destination, Quantity: row.Final, IgnoreFinalStock: buildNew},
			{TypeID: id, LocationID: destination, Quantity: row.Intermediate},
		}
		used, unfilled, next, err := Allocate(demands, remainingLots)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, use := range used {
			lot := remainingLots[use.LotIndex]
			if lot.Kind == Hangar {
				row.Stock += use.Quantity
			} else {
				row.InProduction += use.Quantity
			}
			reservations = append(reservations, NetReservation{id, use.LotIndex, use.Quantity, use.NeedsShipping})
		}
		remainingLots = next
		row.Remaining = unfilled[0] + unfilled[1]
		recipe, makeIt := byProduct[id]
		if !makeIt || row.Remaining == 0 {
			continue
		}
		row.Runs = row.Remaining / recipe.Output
		if row.Remaining%recipe.Output != 0 {
			row.Runs++
		}
		if row.Runs > math.MaxInt64/recipe.Output {
			return nil, nil, nil, fmt.Errorf("output overflow for %d", id)
		}
		row.Produced = row.Runs * recipe.Output
		for _, input := range recipe.Inputs {
			if row.Runs > math.MaxInt64/input.Quantity {
				return nil, nil, nil, fmt.Errorf("input overflow for %d", input.TypeID)
			}
			qty := row.Runs * input.Quantity
			child := get(input.TypeID)
			if qty > math.MaxInt64-child.Intermediate {
				return nil, nil, nil, fmt.Errorf("demand overflow for %d", input.TypeID)
			}
			child.Intermediate += qty
		}
	}
	result := make([]NetRequirement, 0, len(requirements))
	for _, row := range requirements {
		result = append(result, *row)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].TypeID < result[j].TypeID })
	return result, reservations, remainingLots, nil
}
