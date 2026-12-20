package pipeline

import (
	"fmt"
	"math"
	"sort"
)

// NetRecipe selects one recipe for a product during net calculation. When
// Unrefined is non-nil, Recipe still describes the logical normal product but
// the recommendation uses the paired raw reaction formula: UnrefinedRecipe
// ForDemand determines the exact whole-batch run count and output yield, and
// its RawInputs are expanded at that run count.
type NetRecipe struct {
	Recipe    Recipe
	Unrefined *UnrefinedRecipe
}

func netRecipeInputs(recipe NetRecipe) []Ingredient {
	if recipe.Unrefined != nil {
		return recipe.Unrefined.Entry.RawInputs
	}
	return recipe.Recipe.Inputs
}

func validateNetRecipe(recipe NetRecipe) error {
	if recipe.Recipe.ProductID <= 0 || recipe.Recipe.Output <= 0 {
		return fmt.Errorf("invalid recipe for product %d", recipe.Recipe.ProductID)
	}
	if recipe.Unrefined != nil {
		if recipe.Unrefined.Entry.Pair.ProductID != recipe.Recipe.ProductID {
			return fmt.Errorf("invalid unrefined recipe for product %d", recipe.Recipe.ProductID)
		}
		if _, err := recipe.Unrefined.ForRuns(0); err != nil {
			return fmt.Errorf("invalid unrefined recipe for product %d: %w", recipe.Recipe.ProductID, err)
		}
		for _, input := range recipe.Unrefined.Entry.RawInputs {
			if input.TypeID <= 0 || input.Quantity <= 0 {
				return fmt.Errorf("invalid input for product %d", recipe.Recipe.ProductID)
			}
		}
		return nil
	}
	for _, input := range recipe.Recipe.Inputs {
		if input.TypeID <= 0 || input.Quantity <= 0 {
			return fmt.Errorf("invalid input for product %d", recipe.Recipe.ProductID)
		}
	}
	return nil
}

// NetSupply calculates one job at one destination from already-converted
// physical and incoming supply. Supply is allocated before any production runs
// are recommended, so normal product stock and converted unrefined supply
// always cover normal product demand regardless of the selected route. When a
// recipe selects an unrefined route, the residual demand is solved with
// UnrefinedRecipe.ForDemand (not a per-run approximation) and the raw formula
// inputs are added as child demand.
//
// Supply lots are never modified in place. Physical hangar supply stays
// distinct from incoming production in requirement and reservation accounting,
// and remaining lots retain their kind and conversion/job/stock provenance.
// This function never maps ESI jobs to plan lines and never converts outputs
// recursively.
func NetSupply(targets []Ingredient, recipes []NetRecipe, supply []SupplyLot, destination int64, buildNew bool) ([]NetRequirement, []NetReservation, []SupplyLot, error) {
	if destination <= 0 {
		return nil, nil, nil, fmt.Errorf("invalid destination")
	}
	byProduct := make(map[int64]NetRecipe, len(recipes))
	inputsByProduct := make(map[int64][]Ingredient, len(recipes))
	for _, recipe := range recipes {
		if err := validateNetRecipe(recipe); err != nil {
			id := recipe.Recipe.ProductID
			if id <= 0 {
				return nil, nil, nil, fmt.Errorf("invalid recipe for product %d", id)
			}
			return nil, nil, nil, err
		}
		if _, ok := byProduct[recipe.Recipe.ProductID]; ok {
			return nil, nil, nil, fmt.Errorf("duplicate recipe for product %d", recipe.Recipe.ProductID)
		}
		byProduct[recipe.Recipe.ProductID] = recipe
		inputsByProduct[recipe.Recipe.ProductID] = netRecipeInputs(recipe)
	}
	for i, lot := range supply {
		if lot.TypeID <= 0 || lot.LocationID <= 0 || lot.Quantity < 0 ||
			(lot.Kind != Hangar && lot.Kind != Production) {
			return nil, nil, nil, fmt.Errorf("invalid supply lot %d", i)
		}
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
		for _, input := range inputsByProduct[id] {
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

	remainingSupply := append([]SupplyLot(nil), supply...)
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
		lots := make([]Lot, len(remainingSupply))
		for j, lot := range remainingSupply {
			lots[j] = Lot{TypeID: lot.TypeID, LocationID: lot.LocationID, Kind: lot.Kind, Quantity: lot.Quantity}
		}
		used, unfilled, _, err := Allocate(demands, lots)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, use := range used {
			lot := remainingSupply[use.LotIndex]
			if lot.Kind == Hangar {
				row.Stock += use.Quantity
			} else {
				row.InProduction += use.Quantity
			}
			remainingSupply[use.LotIndex].Quantity -= use.Quantity
			reservations = append(reservations, NetReservation{TypeID: id, LotIndex: use.LotIndex, Quantity: use.Quantity, NeedsShipping: use.NeedsShipping})
		}
		row.Remaining = unfilled[0] + unfilled[1]
		recipe, makeIt := byProduct[id]
		if !makeIt || row.Remaining == 0 {
			continue
		}
		if recipe.Unrefined != nil {
			batch, err := recipe.Unrefined.ForDemand(row.Remaining)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("unrefined demand for product %d: %w", id, err)
			}
			if batch.Output < row.Remaining {
				return nil, nil, nil, fmt.Errorf("unrefined batch does not cover demand for product %d", id)
			}
			row.Runs = batch.Runs
			row.Produced = batch.Output
			row.Unrefined = &batch
			for _, input := range recipe.Unrefined.Entry.RawInputs {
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
			continue
		}
		row.Runs = row.Remaining / recipe.Recipe.Output
		if row.Remaining%recipe.Recipe.Output != 0 {
			row.Runs++
		}
		if row.Runs > math.MaxInt64/recipe.Recipe.Output {
			return nil, nil, nil, fmt.Errorf("output overflow for %d", id)
		}
		row.Produced = row.Runs * recipe.Recipe.Output
		for _, input := range recipe.Recipe.Inputs {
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
	return result, reservations, remainingSupply, nil
}
