package pipeline

// NetRequirement records demand and distinct physical and expected supply.
// A missing recipe means the remaining amount is purchased, not produced.
// Unrefined is set only when the remaining demand used a selected paired raw
// formula, and reports the exact whole-batch yield that produced Runs/Produced.
type NetRequirement struct {
	TypeID       int64
	Final        int64
	Intermediate int64
	Stock        int64
	InProduction int64
	Remaining    int64
	Runs         int64
	Produced     int64
	Unrefined    *UnrefinedBatch
}

// NetReservation retains the input lot index for transfer explanations.
type NetReservation struct {
	TypeID        int64
	LotIndex      int
	Quantity      int64
	NeedsShipping bool
}

// Net calculates one job at one destination from unconverted quantity-only
// lots. It expands only the uncovered quantity of each selected recipe; shared
// child demand is aggregated before rounding. Remaining lots carry into the
// next job. For supply that has already passed through ConvertSupply and for
// unrefined route recommendations, use NetSupply.
// Build-new excludes final hangar stock but still counts selected production.
func Net(targets []Ingredient, recipes []Recipe, lots []Lot, destination int64, buildNew bool) ([]NetRequirement, []NetReservation, []Lot, error) {
	netRecipes := make([]NetRecipe, len(recipes))
	for i := range recipes {
		netRecipes[i] = NetRecipe{Recipe: recipes[i]}
	}
	supply := make([]SupplyLot, len(lots))
	for i, lot := range lots {
		supply[i] = SupplyLot{TypeID: lot.TypeID, LocationID: lot.LocationID, Kind: lot.Kind, Quantity: lot.Quantity}
	}
	rows, reservations, remaining, err := NetSupply(targets, netRecipes, supply, destination, buildNew)
	if err != nil {
		return nil, nil, nil, err
	}
	remainingLots := make([]Lot, len(remaining))
	for i, lot := range remaining {
		remainingLots[i] = Lot{TypeID: lot.TypeID, LocationID: lot.LocationID, Kind: lot.Kind, Quantity: lot.Quantity}
	}
	return rows, reservations, remainingLots, nil
}
