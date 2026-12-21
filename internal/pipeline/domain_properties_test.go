package pipeline

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"
)

// Bounded generated property tests for the pure planning domain. Helpers keep
// each assertion explicit while avoiding repeated error plumbing.

func propNeed(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Fatalf(format, args...)
	}
}

func propAdd(t *testing.T, a, b int64) int64 {
	t.Helper()
	v, err := checkedAdd(a, b)
	propNeed(t, err == nil, "quantity overflow: %v", err)
	return v
}

func propMul(t *testing.T, a, b int64) int64 {
	t.Helper()
	v, ok := checkedMul(a, b)
	propNeed(t, ok, "quantity overflow")
	return v
}

func propCloneSlice[T any](in []T) []T {
	if in == nil {
		return nil
	}
	out := make([]T, len(in))
	copy(out, in)
	return out
}

func propCloneRecipes(in []Recipe) []Recipe {
	out := make([]Recipe, len(in))
	for i, r := range in {
		out[i] = r
		out[i].Inputs = propCloneSlice(r.Inputs)
	}
	return out
}

func propCloneNetRecipes(in []NetRecipe) []NetRecipe {
	out := make([]NetRecipe, len(in))
	for i, r := range in {
		out[i] = r
		out[i].Recipe.Inputs = propCloneSlice(r.Recipe.Inputs)
	}
	return out
}

func propCloneSupplyLots(in []SupplyLot) []SupplyLot {
	out := make([]SupplyLot, len(in))
	for i, lot := range in {
		out[i] = lot
		out[i].SourceLots = propCloneSlice(lot.SourceLots)
		out[i].SourceJobs = propCloneSlice(lot.SourceJobs)
		out[i].Evidence = propCloneSlice(lot.Evidence)
	}
	return out
}

func propShuffle[T any](r *rand.Rand, in []T) []T {
	out := propCloneSlice(in)
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func propPlanConfig(productID, recipeID, output int64, inputs []Ingredient, me, te, cap, base int64) planConfig {
	return planConfig{
		Route:       Route{ProductID: productID, Kind: "blueprint", RecipeID: recipeID},
		Recipe:      Recipe{ProductID: productID, Output: output, Inputs: inputs},
		BaseSeconds: base, ME: me, TE: te, MaxRunsPerLine: cap,
		Site:   Site{ID: 1, Name: "Property Site", Source: "explicit", Material: 1, Time: 1, Cost: 1},
		Source: "target", MESource: "target", TESource: "target", CapSource: "target",
		DecryptorSource: "none", OriginSource: "none",
	}
}

type propRecipeGraph struct {
	recipes []Recipe
	targets []Ingredient
}

func propGenerateRecipeGraph(r *rand.Rand) propRecipeGraph {
	n := 2 + r.Intn(6)
	include := make([]bool, n)
	for i := range include {
		include[i] = r.Intn(5) != 0
	}
	include[0] = true
	recipes := make([]Recipe, 0, n)
	for i := 0; i < n; i++ {
		if !include[i] {
			continue
		}
		candidates := make([]int64, 0, n-i+1)
		for j := i + 1; j < n; j++ {
			candidates = append(candidates, int64(j+1))
		}
		candidates = append(candidates, int64(1000+i*10), int64(1001+i*10))
		candidates = propShuffle(r, candidates)
		count := min(1+r.Intn(3), len(candidates))
		inputs := make([]Ingredient, 0, count)
		for _, typ := range candidates[:count] {
			inputs = append(inputs, Ingredient{TypeID: typ, Quantity: int64(1 + r.Intn(5))})
		}
		recipes = append(recipes, Recipe{ProductID: int64(i + 1), Output: int64(1 + r.Intn(5)), Inputs: inputs})
	}
	targets := make([]Ingredient, 0, 3)
	for i := 0; i < 1+r.Intn(3); i++ {
		targets = append(targets, Ingredient{TypeID: int64(1 + r.Intn(n)), Quantity: int64(1 + r.Intn(30))})
	}
	return propRecipeGraph{recipes: recipes, targets: targets}
}

func propCheckGross(t *testing.T, targets []Ingredient, recipes []Recipe, rows []Requirement) {
	t.Helper()
	byProduct := make(map[int64]Recipe, len(recipes))
	for _, recipe := range recipes {
		byProduct[recipe.ProductID] = recipe
	}
	wantFinal := make(map[int64]int64)
	for _, target := range targets {
		wantFinal[target.TypeID] = propAdd(t, wantFinal[target.TypeID], target.Quantity)
	}
	rowByType := make(map[int64]Requirement, len(rows))
	for i, row := range rows {
		propNeed(t, row.TypeID > 0 && row.Final >= 0 && row.Intermediate >= 0 && row.Runs >= 0 && row.Produced >= 0,
			"invalid gross row %+v", row)
		propNeed(t, i == 0 || rows[i-1].TypeID < row.TypeID, "gross rows not sorted/unique: %+v", rows)
		propNeed(t, rowByType[row.TypeID].TypeID == 0, "duplicate gross row for type %d", row.TypeID)
		propNeed(t, row.Final == wantFinal[row.TypeID], "gross final for %d = %d, want %d", row.TypeID, row.Final, wantFinal[row.TypeID])
		rowByType[row.TypeID] = row
	}
	wantIntermediate := make(map[int64]int64)
	for _, row := range rows {
		demand := propAdd(t, row.Final, row.Intermediate)
		recipe, made := byProduct[row.TypeID]
		if !made || demand == 0 {
			propNeed(t, row.Runs == 0 && row.Produced == 0, "bought/empty gross row made output: %+v", row)
			continue
		}
		wantRuns := demand / recipe.Output
		if demand%recipe.Output != 0 {
			wantRuns++
		}
		propNeed(t, row.Runs == wantRuns && row.Produced == propMul(t, wantRuns, recipe.Output),
			"gross rounding for %d: got runs=%d produced=%d want runs=%d", row.TypeID, row.Runs, row.Produced, wantRuns)
		for _, input := range recipe.Inputs {
			qty := propMul(t, wantRuns, input.Quantity)
			wantIntermediate[input.TypeID] = propAdd(t, wantIntermediate[input.TypeID], qty)
		}
	}
	for id, want := range wantIntermediate {
		row, ok := rowByType[id]
		propNeed(t, ok && row.Intermediate == want, "gross intermediate for %d: row=%+v ok=%v want=%d", id, row, ok, want)
	}
	for id := range rowByType {
		propNeed(t, wantFinal[id] != 0 || wantIntermediate[id] != 0, "unexpected gross row for unreferenced type %d", id)
	}
}

func propGenerateSupply(r *rand.Rand, graph propRecipeGraph) []SupplyLot {
	typeSet := map[int64]bool{}
	var types []int64
	add := func(id int64) {
		if !typeSet[id] {
			typeSet[id] = true
			types = append(types, id)
		}
	}
	for _, recipe := range graph.recipes {
		add(recipe.ProductID)
		for _, input := range recipe.Inputs {
			add(input.TypeID)
		}
	}
	if len(types) == 0 {
		types = append(types, 1)
	}
	lots := make([]SupplyLot, 0, 8)
	for i := 0; i < r.Intn(9); i++ {
		kind := Hangar
		if r.Intn(2) == 1 {
			kind = Production
		}
		lot := SupplyLot{TypeID: types[r.Intn(len(types))], LocationID: int64(1 + r.Intn(3)), Kind: kind, Quantity: int64(r.Intn(50))}
		if kind == Production {
			lot.SourceJobs = []ProductionConversionSource{{JobID: int64(i + 1), Quantity: lot.Quantity}}
		} else {
			lot.SourceLots = []StockConversionSource{{LotID: int64(i + 1), Quantity: lot.Quantity}}
		}
		lots = append(lots, lot)
	}
	return lots
}

func propAddBig(total *big.Int, value int64) {
	total.Add(total, big.NewInt(value))
}

func propCheckNetSupply(t *testing.T, targets []Ingredient, recipes []NetRecipe, supply []SupplyLot, rows []NetRequirement, reservations []NetReservation, remaining []SupplyLot) {
	t.Helper()
	byProduct := make(map[int64]NetRecipe, len(recipes))
	for _, recipe := range recipes {
		byProduct[recipe.Recipe.ProductID] = recipe
	}
	wantFinal := make(map[int64]int64)
	for _, target := range targets {
		wantFinal[target.TypeID] = propAdd(t, wantFinal[target.TypeID], target.Quantity)
	}
	rowByType := make(map[int64]NetRequirement, len(rows))
	for i, row := range rows {
		propNeed(t, row.TypeID > 0 && row.Final >= 0 && row.Intermediate >= 0 && row.Stock >= 0 &&
			row.InProduction >= 0 && row.Remaining >= 0 && row.Runs >= 0 && row.Produced >= 0, "invalid net row %+v", row)
		propNeed(t, i == 0 || rows[i-1].TypeID < row.TypeID, "net rows not strictly sorted/unique: %+v", rows)
		propNeed(t, rowByType[row.TypeID].TypeID == 0, "duplicate net row for type %d", row.TypeID)
		propNeed(t, row.Final == wantFinal[row.TypeID], "net final for %d = %d, want %d", row.TypeID, row.Final, wantFinal[row.TypeID])
		left := propAdd(t, row.Final, row.Intermediate)
		right := propAdd(t, propAdd(t, row.Stock, row.InProduction), row.Remaining)
		propNeed(t, left == right, "net conservation for %d: demand=%d allocated+remaining=%d row=%+v", row.TypeID, left, right, row)
		rowByType[row.TypeID] = row
	}
	wantIntermediate := make(map[int64]int64)
	for _, row := range rows {
		recipe, made := byProduct[row.TypeID]
		if !made || row.Remaining == 0 {
			propNeed(t, row.Runs == 0 && row.Produced == 0, "unneeded net production for %d: %+v", row.TypeID, row)
			continue
		}
		wantRuns := row.Remaining / recipe.Recipe.Output
		if row.Remaining%recipe.Recipe.Output != 0 {
			wantRuns++
		}
		propNeed(t, row.Runs == wantRuns && row.Produced == propMul(t, wantRuns, recipe.Recipe.Output),
			"net rounding for %d: got runs=%d produced=%d want runs=%d", row.TypeID, row.Runs, row.Produced, wantRuns)
		for _, input := range netRecipeInputs(recipe) {
			qty := propMul(t, wantRuns, input.Quantity)
			wantIntermediate[input.TypeID] = propAdd(t, wantIntermediate[input.TypeID], qty)
		}
	}
	for id, want := range wantIntermediate {
		row, ok := rowByType[id]
		propNeed(t, ok && row.Intermediate == want, "net intermediate for %d: row=%+v ok=%v want=%d", id, row, ok, want)
	}
	for id := range rowByType {
		propNeed(t, wantFinal[id] != 0 || wantIntermediate[id] != 0, "unexpected net row for unreferenced type %d", id)
	}
	propNeed(t, len(remaining) == len(supply), "remaining supply length %d != %d", len(remaining), len(supply))
	reservedByLot := make([]int64, len(supply))
	reservedByType := make(map[int64]int64)
	var reservationTotal big.Int
	for _, reservation := range reservations {
		propNeed(t, reservation.Quantity > 0 && reservation.LotIndex >= 0 && reservation.LotIndex < len(supply), "invalid net reservation %+v", reservation)
		lot := supply[reservation.LotIndex]
		propNeed(t, reservation.TypeID == lot.TypeID, "reservation type %d does not match lot type %d", reservation.TypeID, lot.TypeID)
		reservedByLot[reservation.LotIndex] = propAdd(t, reservedByLot[reservation.LotIndex], reservation.Quantity)
		reservedByType[reservation.TypeID] = propAdd(t, reservedByType[reservation.TypeID], reservation.Quantity)
		propAddBig(&reservationTotal, reservation.Quantity)
	}
	var initialTotal, remainingTotal big.Int
	for i, lot := range supply {
		left := remaining[i]
		propNeed(t, left.TypeID == lot.TypeID && left.LocationID == lot.LocationID && left.Kind == lot.Kind,
			"remaining lot %d identity changed: %+v -> %+v", i, lot, left)
		propNeed(t, left.Quantity >= 0 && left.Quantity <= lot.Quantity, "remaining lot %d quantity out of range: %+v from %+v", i, left, lot)
		propNeed(t, propAdd(t, reservedByLot[i], left.Quantity) == lot.Quantity,
			"lot %d conservation: reserved=%d remaining=%d input=%d", i, reservedByLot[i], left.Quantity, lot.Quantity)
		propAddBig(&initialTotal, lot.Quantity)
		propAddBig(&remainingTotal, left.Quantity)
	}
	propNeed(t, new(big.Int).Sub(&initialTotal, &reservationTotal).Cmp(&remainingTotal) == 0,
		"total supply conservation: initial=%s reserved=%s remaining=%s", initialTotal.String(), reservationTotal.String(), remainingTotal.String())
	for _, row := range rows {
		propNeed(t, reservedByType[row.TypeID] == propAdd(t, row.Stock, row.InProduction),
			"reserved type %d = %d, want stock+incoming=%d for row %+v", row.TypeID, reservedByType[row.TypeID], propAdd(t, row.Stock, row.InProduction), row)
	}
}

type propPoolKey struct {
	TypeID, LocationID int64
	Kind               SupplyKind
}

type propReservationKey struct {
	TypeID int64
	Kind   SupplyKind
	Ship   bool
}

func propNetPoolTotals(supply []SupplyLot) map[propPoolKey]int64 {
	out := map[propPoolKey]int64{}
	for _, lot := range supply {
		out[propPoolKey{lot.TypeID, lot.LocationID, lot.Kind}] += lot.Quantity
	}
	return out
}

func propNetReservationTotals(reservations []NetReservation, supply []SupplyLot) map[propReservationKey]int64 {
	out := map[propReservationKey]int64{}
	for _, r := range reservations {
		out[propReservationKey{r.TypeID, supply[r.LotIndex].Kind, r.NeedsShipping}] += r.Quantity
	}
	return out
}

func TestPropertyGrossAndNetSupplyOrderingConservation(t *testing.T) {
	for seed := 0; seed < 120; seed++ {
		r := rand.New(rand.NewSource(int64(seed) + 7000))
		graph := propGenerateRecipeGraph(r)
		recipesBefore := propCloneRecipes(graph.recipes)
		targetsBefore := propCloneSlice(graph.targets)

		rows, err := Gross(graph.targets, graph.recipes)
		propNeed(t, err == nil, "seed %d gross error: %v", seed, err)
		propCheckGross(t, graph.targets, graph.recipes, rows)
		propNeed(t, reflect.DeepEqual(recipesBefore, graph.recipes) && reflect.DeepEqual(targetsBefore, graph.targets), "seed %d gross mutated inputs", seed)
		reordered := propCloneRecipes(propShuffle(r, graph.recipes))
		for i := range reordered {
			reordered[i].Inputs = propShuffle(r, reordered[i].Inputs)
		}
		rowsReordered, err := Gross(propShuffle(r, graph.targets), reordered)
		propNeed(t, err == nil && reflect.DeepEqual(rows, rowsReordered), "seed %d gross order dependence: err=%v rows=%+v reordered=%+v", seed, err, rows, rowsReordered)
		rowsAgain, err := Gross(graph.targets, graph.recipes)
		propNeed(t, err == nil && reflect.DeepEqual(rows, rowsAgain), "seed %d gross repeated call changed: %v", seed, err)

		netRecipes := make([]NetRecipe, len(graph.recipes))
		for i, recipe := range graph.recipes {
			netRecipes[i] = NetRecipe{Recipe: recipe}
		}
		netRecipesBefore := propCloneNetRecipes(netRecipes)
		supply := propGenerateSupply(r, graph)
		supplyBefore := propCloneSupplyLots(supply)
		destination := int64(1 + r.Intn(3))
		buildNew := r.Intn(2) == 1
		netRows, reservations, remaining, err := NetSupply(graph.targets, netRecipes, supply, destination, buildNew)
		propNeed(t, err == nil, "seed %d net supply error: %v", seed, err)
		propCheckNetSupply(t, graph.targets, netRecipes, supply, netRows, reservations, remaining)
		propNeed(t, reflect.DeepEqual(netRecipesBefore, netRecipes) && reflect.DeepEqual(supplyBefore, supply), "seed %d net supply mutated inputs", seed)
		reorderedNet := propCloneNetRecipes(propShuffle(r, netRecipes))
		for i := range reorderedNet {
			reorderedNet[i].Recipe.Inputs = propShuffle(r, reorderedNet[i].Recipe.Inputs)
		}
		reorderedSupply := propShuffle(r, supply)
		netRows2, reservations2, remaining2, err := NetSupply(propShuffle(r, graph.targets), reorderedNet, reorderedSupply, destination, buildNew)
		propNeed(t, err == nil && reflect.DeepEqual(netRows, netRows2), "seed %d net supply order dependence: err=%v rows=%+v reordered=%+v", seed, err, netRows, netRows2)
		propNeed(t, reflect.DeepEqual(propNetPoolTotals(remaining), propNetPoolTotals(remaining2)), "seed %d net remaining pool changed with order", seed)
		propNeed(t, reflect.DeepEqual(propNetReservationTotals(reservations, supply), propNetReservationTotals(reservations2, reorderedSupply)), "seed %d net reservation totals changed with order", seed)
		netRowsAgain, reservationsAgain, remainingAgain, err := NetSupply(graph.targets, netRecipes, supply, destination, buildNew)
		propNeed(t, err == nil && reflect.DeepEqual(netRows, netRowsAgain) &&
			reflect.DeepEqual(reservations, reservationsAgain) && reflect.DeepEqual(remaining, remainingAgain), "seed %d net repeated call changed: %v", seed, err)
	}
}

func propCheckAllocation(t *testing.T, demands []Demand, lots []Lot, reservations []Reservation, unfilled []int64, remaining []Lot) {
	t.Helper()
	propNeed(t, len(unfilled) == len(demands) && len(remaining) == len(lots), "allocation lengths unfilled=%d/%d remaining=%d/%d", len(unfilled), len(demands), len(remaining), len(lots))
	allocatedByDemand := make([]int64, len(demands))
	allocatedByLot := make([]int64, len(lots))
	seenPair := make(map[struct{ demand, lot int }]bool, len(reservations))
	for _, r := range reservations {
		propNeed(t, r.Quantity > 0 && r.DemandIndex >= 0 && r.DemandIndex < len(demands) &&
			r.LotIndex >= 0 && r.LotIndex < len(lots), "invalid reservation %+v", r)
		pair := struct{ demand, lot int }{r.DemandIndex, r.LotIndex}
		propNeed(t, !seenPair[pair], "duplicate reservation for demand %d lot %d", pair.demand, pair.lot)
		seenPair[pair] = true
		demand, lot := demands[r.DemandIndex], lots[r.LotIndex]
		propNeed(t, !(demand.IgnoreFinalStock && lot.Kind == Hangar), "build-new hangar reservation used ignored stock: %+v demand=%+v lot=%+v", r, demand, lot)
		propNeed(t, r.NeedsShipping == (lot.LocationID != demand.LocationID), "shipping flag mismatch: %+v demand=%+v lot=%+v", r, demand, lot)
		allocatedByDemand[r.DemandIndex] = propAdd(t, allocatedByDemand[r.DemandIndex], r.Quantity)
		allocatedByLot[r.LotIndex] = propAdd(t, allocatedByLot[r.LotIndex], r.Quantity)
	}
	for i, demand := range demands {
		propNeed(t, unfilled[i] >= 0, "negative unfilled demand %d: %d", i, unfilled[i])
		propNeed(t, propAdd(t, allocatedByDemand[i], unfilled[i]) == demand.Quantity,
			"demand %d conservation: allocated=%d unfilled=%d requested=%d", i, allocatedByDemand[i], unfilled[i], demand.Quantity)
	}
	for i, lot := range lots {
		propNeed(t, remaining[i].TypeID == lot.TypeID && remaining[i].LocationID == lot.LocationID &&
			remaining[i].Kind == lot.Kind, "remaining lot %d identity changed: %+v -> %+v", i, lot, remaining[i])
		propNeed(t, remaining[i].Quantity >= 0 && remaining[i].Quantity <= lot.Quantity, "remaining lot %d out of range: %+v from %+v", i, remaining[i], lot)
		propNeed(t, propAdd(t, allocatedByLot[i], remaining[i].Quantity) == lot.Quantity,
			"lot %d conservation: allocated=%d remaining=%d input=%d", i, allocatedByLot[i], remaining[i].Quantity, lot.Quantity)
	}
}

type propQueueRun struct {
	results      [][]planAllocationResult
	reservations [][]QueueReservation
	remaining    []int64
}

func propRunQueueScenario(t *testing.T, lots []SupplyLot, jobs [][]planAllocationDemand) propQueueRun {
	t.Helper()
	allocator, err := newQueueSupplyAllocator(lots)
	propNeed(t, err == nil, "new allocator: %v", err)
	initial := make([]int64, len(allocator.lots))
	for i := range allocator.lots {
		initial[i] = allocator.lots[i].initial
		propNeed(t, allocator.lots[i].remaining == allocator.lots[i].initial, "allocator lot %d did not start full", i)
	}
	out := propQueueRun{results: make([][]planAllocationResult, 0, len(jobs)), reservations: make([][]QueueReservation, 0, len(jobs))}
	totalReserved := make([]int64, len(allocator.lots))
	for jobIndex, demands := range jobs {
		jobID := int64(jobIndex + 1)
		before := make([]int64, len(allocator.lots))
		for i := range allocator.lots {
			before[i] = allocator.lots[i].remaining
		}
		results, reservations, err := allocator.allocateDemands(jobID, demands, true)
		propNeed(t, err == nil, "allocate job %d: %v", jobID, err)
		propNeed(t, len(results) == len(demands), "job %d result count %d != demands %d", jobID, len(results), len(demands))
		var reserved, decrease, allocatedTotal int64
		for _, r := range reservations {
			propNeed(t, r.Quantity > 0 && r.JobID == jobID, "invalid queue reservation %+v", r)
			reserved = propAdd(t, reserved, r.Quantity)
		}
		for i := range allocator.lots {
			state := &allocator.lots[i]
			propNeed(t, state.remaining >= 0 && state.remaining <= state.initial, "lot %d negative/overflow balance %+v", i, *state)
			propNeed(t, state.remaining <= before[i], "lot %d balance increased %d -> %d", i, before[i], state.remaining)
			delta := before[i] - state.remaining
			decrease = propAdd(t, decrease, delta)
			totalReserved[i] = propAdd(t, totalReserved[i], delta)
		}
		propNeed(t, reserved == decrease, "job %d reserved %d != pool decrease %d", jobID, reserved, decrease)
		for i, demand := range demands {
			result := results[i]
			propNeed(t, result.AllocatedHangar >= 0 && result.AllocatedIncoming >= 0 && result.Remaining >= 0, "job %d demand %d negative result %+v", jobID, i, result)
			propNeed(t, propAdd(t, propAdd(t, result.AllocatedHangar, result.AllocatedIncoming), result.Remaining) == demand.Quantity,
				"job %d demand %d conservation: result=%+v requested=%d", jobID, i, result, demand.Quantity)
			allocatedTotal = propAdd(t, propAdd(t, allocatedTotal, result.AllocatedHangar), result.AllocatedIncoming)
		}
		propNeed(t, allocatedTotal == reserved, "job %d results allocated %d != reservations %d", jobID, allocatedTotal, reserved)
		out.results = append(out.results, results)
		out.reservations = append(out.reservations, reservations)
	}
	out.remaining = make([]int64, len(allocator.lots))
	for i := range allocator.lots {
		out.remaining[i] = allocator.lots[i].remaining
		propNeed(t, allocator.lots[i].remaining >= 0 && allocator.lots[i].remaining <= initial[i], "final lot %d invalid balance %d (initial %d)", i, allocator.lots[i].remaining, initial[i])
		propNeed(t, propAdd(t, totalReserved[i], allocator.lots[i].remaining) == initial[i], "final lot %d conservation: used=%d remaining=%d initial=%d", i, totalReserved[i], allocator.lots[i].remaining, initial[i])
	}
	return out
}

func propQueueLots(r *rand.Rand, typeIDs []int64, count int) []SupplyLot {
	lots := make([]SupplyLot, 0, count)
	for i := 0; i < count; i++ {
		kind := Hangar
		if r.Intn(2) == 1 {
			kind = Production
		}
		lot := SupplyLot{TypeID: typeIDs[r.Intn(len(typeIDs))], LocationID: int64(1 + r.Intn(2)), Kind: kind, Quantity: int64(r.Intn(60))}
		lot.OwnerKind, lot.OwnerID = "character", int64(i+1)
		if kind == Hangar {
			lot.SiteID, lot.HangarID, lot.DivisionID = lot.LocationID, int64(i%3), int64(i%8)
			lot.SourceLots = []StockConversionSource{{LotID: int64(100 + i), Quantity: lot.Quantity}}
		} else {
			lot.SourceJobs = []ProductionConversionSource{{JobID: int64(100 + i), Quantity: lot.Quantity}}
			lot.ETA = time.Date(2026, 12, 20, 8, i%3, 0, 0, time.UTC)
		}
		lots = append(lots, lot)
	}
	return lots
}

func TestPropertyAllocationAndQueueSupplyConservationOrdering(t *testing.T) {
	siteLocations := map[int64]int64{1: 1, 2: 2}
	for seed := 0; seed < 120; seed++ {
		r := rand.New(rand.NewSource(int64(seed) + 11000))
		demands := make([]Demand, 0, 4)
		for i := 0; i < 1+r.Intn(4); i++ {
			demands = append(demands, Demand{TypeID: int64(1 + r.Intn(3)), LocationID: int64(1 + r.Intn(2)), Quantity: int64(r.Intn(80)), IgnoreFinalStock: r.Intn(2) == 1})
		}
		lots := make([]Lot, 0, 8)
		for i := 0; i < r.Intn(8); i++ {
			kind := Hangar
			if r.Intn(2) == 1 {
				kind = Production
			}
			lots = append(lots, Lot{TypeID: int64(1 + r.Intn(3)), LocationID: int64(1 + r.Intn(2)), Kind: kind, Quantity: int64(r.Intn(80))})
		}
		demandsBefore, lotsBefore := propCloneSlice(demands), propCloneSlice(lots)
		reservations, unfilled, remaining, err := Allocate(demands, lots)
		propNeed(t, err == nil, "seed %d allocate error: %v", seed, err)
		propCheckAllocation(t, demands, lots, reservations, unfilled, remaining)
		propNeed(t, reflect.DeepEqual(demandsBefore, demands) && reflect.DeepEqual(lotsBefore, lots), "seed %d allocate mutated inputs", seed)
		againRes, againUnfilled, againRemaining, err := Allocate(demands, lots)
		propNeed(t, err == nil && reflect.DeepEqual(reservations, againRes) && reflect.DeepEqual(unfilled, againUnfilled) && reflect.DeepEqual(remaining, againRemaining), "seed %d allocate not deterministic: %v", seed, err)
		coverage, err := StockCoverage(demands, lots, true)
		propNeed(t, err == nil && len(coverage) == len(demands), "seed %d stock coverage error=%v length=%d", seed, err, len(coverage))
		checkDemands := propCloneSlice(demands)
		for i := range checkDemands {
			checkDemands[i].IgnoreFinalStock = false
		}
		var checkLots []Lot
		for _, lot := range lots {
			if lot.Kind == Hangar {
				checkLots = append(checkLots, lot)
			}
		}
		_, expectedCoverage, _, err := Allocate(checkDemands, checkLots)
		propNeed(t, err == nil && reflect.DeepEqual(coverage, expectedCoverage), "seed %d stock coverage mismatch: got=%v want=%v err=%v", seed, coverage, expectedCoverage, err)
		propNeed(t, reflect.DeepEqual(lotsBefore, lots), "seed %d stock coverage mutated lots", seed)
		_, err = StockCoverage(demands, lots, false)
		propNeed(t, err != nil, "seed %d incomplete stock coverage accepted", seed)

		typeIDs := []int64{1, 2, 3}
		queueLots := propQueueLots(r, typeIDs, r.Intn(8))
		jobs := make([][]planAllocationDemand, 0, 3)
		for jobIndex := 0; jobIndex < 1+r.Intn(3); jobIndex++ {
			jobDemands := make([]planAllocationDemand, 0, 3)
			for d := 0; d < 1+r.Intn(3); d++ {
				siteID := int64(1 + r.Intn(2))
				jobDemands = append(jobDemands, planAllocationDemand{
					ProductID: typeIDs[r.Intn(len(typeIDs))], Quantity: int64(r.Intn(50)),
					DestinationSiteID: siteID, DestinationLocationID: siteLocations[siteID],
					ConsumerKey: fmt.Sprintf("job:%d:consumer:%d", jobIndex+1, d), StepKey: fmt.Sprintf("job:%d:step:%d", jobIndex+1, d),
					TargetIDs: []int64{int64(d + 1)}, TargetOrder: int64(d), SkipHangar: r.Intn(2) == 1,
				})
			}
			jobs = append(jobs, jobDemands)
		}
		queueLotsBefore := propCloneSupplyLots(queueLots)
		run1 := propRunQueueScenario(t, queueLots, jobs)
		run2 := propRunQueueScenario(t, queueLots, jobs)
		propNeed(t, reflect.DeepEqual(queueLotsBefore, queueLots), "seed %d queue allocation mutated lots", seed)
		propNeed(t, reflect.DeepEqual(run1, run2), "seed %d queue allocation not deterministic", seed)
		shuffledLots := propShuffle(r, queueLots)
		runReordered := propRunQueueScenario(t, shuffledLots, jobs)
		propNeed(t, reflect.DeepEqual(run1.results, runReordered.results) && reflect.DeepEqual(run1.reservations, runReordered.reservations), "seed %d queue allocation results depend on lot input order", seed)
		remainingKey := func(lots []SupplyLot, remaining []int64) map[struct {
			Kind SupplyKind
			ID   int64
		}]int64 {
			out := make(map[struct {
				Kind SupplyKind
				ID   int64
			}]int64)
			for i, lot := range lots {
				id := firstSourceLotID(lot)
				if lot.Kind == Production {
					id = firstSourceJobID(lot)
				}
				out[struct {
					Kind SupplyKind
					ID   int64
				}{lot.Kind, id}] = remaining[i]
			}
			return out
		}
		propNeed(t, reflect.DeepEqual(remainingKey(queueLots, run1.remaining), remainingKey(shuffledLots, runReordered.remaining)), "seed %d queue remaining balances depend on lot input order", seed)
	}
}

type propPlanFixture struct {
	roots     []planRoot
	inter     map[int64]planConfig
	cfgByProd map[int64]planConfig
	types     []int64
}

func propPickIngredients(r *rand.Rand, candidates []int64) []Ingredient {
	candidates = propShuffle(r, candidates)
	count := min(1+r.Intn(3), len(candidates))
	inputs := make([]Ingredient, 0, count)
	for _, typ := range candidates[:count] {
		inputs = append(inputs, Ingredient{TypeID: typ, Quantity: int64(1 + r.Intn(5))})
	}
	return inputs
}

func propGeneratePlanFixture(r *rand.Rand) propPlanFixture {
	n := 1 + r.Intn(5)
	inter := make(map[int64]planConfig, n)
	cfgByProd := make(map[int64]planConfig, n+3)
	var types []int64
	for i := 1; i <= n; i++ {
		candidates := make([]int64, 0, n-i+2)
		for j := i + 1; j <= n; j++ {
			candidates = append(candidates, int64(j))
		}
		rawBase := int64(1000 + i*10)
		candidates = append(candidates, rawBase, rawBase+1)
		inputs := propPickIngredients(r, candidates)
		cfg := propPlanConfig(int64(i), int64(100+i), int64(1+r.Intn(4)), inputs, int64(r.Intn(11)), int64(r.Intn(21)), int64(1+r.Intn(4)), int64(1+r.Intn(90)))
		inter[int64(i)], cfgByProd[int64(i)] = cfg, cfg
		types = append(types, int64(i))
		for _, input := range inputs {
			types = append(types, input.TypeID)
		}
	}
	roots := make([]planRoot, 0, 1+r.Intn(3))
	for k := 0; k < 1+r.Intn(3); k++ {
		candidates := make([]int64, 0, n+2)
		for i := 1; i <= n; i++ {
			candidates = append(candidates, int64(i))
		}
		rawBase := int64(2000 + k*10)
		candidates = append(candidates, rawBase, rawBase+1)
		inputs := propPickIngredients(r, candidates)
		rootProduct := int64(500 + k)
		cfg := propPlanConfig(rootProduct, int64(5000+k), int64(1+r.Intn(4)), inputs, int64(r.Intn(11)), int64(r.Intn(21)), int64(1+r.Intn(3)), int64(10+r.Intn(190)))
		cfgByProd[rootProduct] = cfg
		types = append(types, rootProduct)
		for _, input := range inputs {
			types = append(types, input.TypeID)
		}
		roots = append(roots, planRoot{TargetID: int64(10 + k), RunsPerLine: int64(1 + r.Intn(3)), Lines: int64(1 + r.Intn(3)), Config: cfg})
	}
	sort.SliceStable(types, func(i, j int) bool { return types[i] < types[j] })
	unique := types[:0]
	for _, typ := range types {
		if len(unique) == 0 || unique[len(unique)-1] != typ {
			unique = append(unique, typ)
		}
	}
	return propPlanFixture{roots: roots, inter: inter, cfgByProd: cfgByProd, types: unique}
}

func propPlanResolver(inter map[int64]planConfig) planIntermediateFunc {
	return func(productID, targetID int64) (planConfig, bool, error) {
		cfg, ok := inter[productID]
		return cfg, ok, nil
	}
}

func propPermutePlanFixture(r *rand.Rand, fixture propPlanFixture) propPlanFixture {
	out := propPlanFixture{
		roots: make([]planRoot, len(fixture.roots)), inter: make(map[int64]planConfig, len(fixture.inter)),
		cfgByProd: make(map[int64]planConfig, len(fixture.cfgByProd)), types: propCloneSlice(fixture.types),
	}
	for id, cfg := range fixture.inter {
		cfg.Recipe.Inputs = propShuffle(r, cfg.Recipe.Inputs)
		out.inter[id] = cfg
	}
	for id, cfg := range fixture.cfgByProd {
		cfg.Recipe.Inputs = propShuffle(r, cfg.Recipe.Inputs)
		out.cfgByProd[id] = cfg
	}
	for i, root := range fixture.roots {
		root.Config.Recipe.Inputs = propShuffle(r, root.Config.Recipe.Inputs)
		out.roots[i] = root
	}
	return out
}

func propCheckLayout(t *testing.T, layout Layout, cfgByProd map[int64]planConfig, allowCovered bool) {
	t.Helper()
	propNeed(t, len(layout.Lines) <= MaxGrossLines, "layout lines %d exceed limit %d", len(layout.Lines), MaxGrossLines)
	stepByKey := make(map[string]Step, len(layout.Steps))
	for _, step := range layout.Steps {
		propNeed(t, step.Key != "" && stepByKey[step.Key].Key == "", "empty or duplicate step key %q: %+v", step.Key, step)
		propNeed(t, len(step.TargetIDs) > 0, "step %q has no target IDs", step.Key)
		for i := 1; i < len(step.TargetIDs); i++ {
			propNeed(t, step.TargetIDs[i-1] < step.TargetIDs[i], "step %q target IDs not sorted/unique: %v", step.Key, step.TargetIDs)
		}
		propNeed(t, step.Runs >= 0 && step.Output >= 0 && step.Need >= 0 && step.Seconds >= 0, "negative step quantity: %+v", step)
		propNeed(t, !(step.Runs > 0 && step.Need == 0), "running step with zero need: %+v", step)
		propNeed(t, step.Surplus == step.Output-step.Need && step.Surplus >= 0, "step surplus mismatch: %+v", step)
		stepByKey[step.Key] = step
	}
	linesByStep := make(map[string][]GrossLine, len(layout.Steps))
	seenLineKey := make(map[string]bool, len(layout.Lines))
	for _, line := range layout.Lines {
		step, ok := stepByKey[line.StepKey]
		propNeed(t, ok, "orphan line with unknown step %q: %+v", line.StepKey, line)
		propNeed(t, line.LineKey != "" && line.Runs > 0 && line.Output >= 0 && line.Seconds >= 0, "invalid gross line: %+v", line)
		propNeed(t, line.ProductID == step.ProductID && ((step.Root && line.TargetID == step.TargetID) || (!step.Root && line.TargetID == 0)), "line identity mismatch: line=%+v step=%+v", line, step)
		propNeed(t, line.Signature != "", "line missing signature: %+v", line)
		key := line.StepKey + "\x00" + line.LineKey
		propNeed(t, !seenLineKey[key], "duplicate line key %q", key)
		seenLineKey[key] = true
		linesByStep[line.StepKey] = append(linesByStep[line.StepKey], line)
		cfg, ok := cfgByProd[line.ProductID]
		propNeed(t, ok, "line product %d has no config", line.ProductID)
		propNeed(t, line.Output == propMul(t, line.Runs, cfg.Recipe.Output), "line output mismatch for %d: got=%d", line.ProductID, line.Output)
	}
	for _, step := range layout.Steps {
		lines := linesByStep[step.Key]
		if len(lines) == 0 {
			propNeed(t, allowCovered && step.Runs == 0 && step.Output == 0 && step.Need == 0 && step.Surplus == 0 && step.Seconds == 0,
				"step %q has no lines but active values: %+v", step.Key, step)
			continue
		}
		var sumRuns, sumOutput, sumSeconds int64
		for i, line := range lines {
			propNeed(t, line.Slot == int64(i), "step %q line %d has slot %d", step.Key, i, line.Slot)
			sumRuns, sumOutput, sumSeconds = propAdd(t, sumRuns, line.Runs), propAdd(t, sumOutput, line.Output), propAdd(t, sumSeconds, line.Seconds)
		}
		propNeed(t, sumRuns == step.Runs && sumOutput == step.Output && sumSeconds == step.Seconds,
			"step %q line sums runs=%d/%d output=%d/%d seconds=%d/%d", step.Key, sumRuns, step.Runs, sumOutput, step.Output, sumSeconds, step.Seconds)
		cfg, ok := cfgByProd[step.ProductID]
		propNeed(t, ok && step.Output == propMul(t, step.Runs, cfg.Recipe.Output), "step output mismatch for %d: got=%d", step.ProductID, step.Output)
	}
	edgeSums := make(map[int64]int64)
	seenEdge := make(map[struct {
		ConsumerKey string
		ProducerKey string
		ProductID   int64
	}]bool, len(layout.Edges))
	for _, edge := range layout.Edges {
		propNeed(t, edge.ConsumerKey != "" && edge.ProductID > 0 && edge.Quantity > 0, "invalid edge: %+v", edge)
		_, consumerOK := stepByKey[edge.ConsumerKey]
		propNeed(t, consumerOK, "edge consumer missing: %+v", edge)
		if edge.ProducerKey != "" {
			_, producerOK := stepByKey[edge.ProducerKey]
			propNeed(t, producerOK, "edge producer missing: %+v", edge)
		}
		key := struct {
			ConsumerKey string
			ProducerKey string
			ProductID   int64
		}{edge.ConsumerKey, edge.ProducerKey, edge.ProductID}
		propNeed(t, !seenEdge[key], "duplicate edge: %+v", edge)
		seenEdge[key] = true
		propNeed(t, len(edge.LineQuantities) > 0, "edge missing per-line quantities: %+v", edge)
		var lineSum int64
		for _, qty := range edge.LineQuantities {
			propNeed(t, qty >= 0, "negative edge line quantity: %+v", edge)
			lineSum = propAdd(t, lineSum, qty)
		}
		propNeed(t, lineSum == edge.Quantity, "edge line quantity sum = %d, want %d: %+v", lineSum, edge.Quantity, edge)
		edgeSums[edge.ProductID] = propAdd(t, edgeSums[edge.ProductID], edge.Quantity)
	}
	stepRuns, stepOutput, stepFinal := map[int64]int64{}, map[int64]int64{}, map[int64]int64{}
	for _, step := range layout.Steps {
		stepRuns[step.ProductID] = propAdd(t, stepRuns[step.ProductID], step.Runs)
		stepOutput[step.ProductID] = propAdd(t, stepOutput[step.ProductID], step.Output)
		if step.Root {
			stepFinal[step.ProductID] = propAdd(t, stepFinal[step.ProductID], step.Need)
		}
	}
	rowTypes := make(map[int64]bool, len(layout.Rows))
	for i, row := range layout.Rows {
		propNeed(t, row.TypeID > 0 && row.Final >= 0 && row.Intermediate >= 0 && row.Runs >= 0 && row.Produced >= 0, "invalid layout row: %+v", row)
		propNeed(t, i == 0 || layout.Rows[i-1].TypeID < row.TypeID, "layout rows not sorted/unique: %+v", layout.Rows)
		propNeed(t, row.Final == stepFinal[row.TypeID] && row.Intermediate == edgeSums[row.TypeID] &&
			row.Runs == stepRuns[row.TypeID] && row.Produced == stepOutput[row.TypeID], "layout row total mismatch for %d: got=%+v", row.TypeID, row)
		rowTypes[row.TypeID] = true
	}
	for id := range edgeSums {
		propNeed(t, rowTypes[id], "edge product %d missing from rows", id)
	}
	for _, step := range layout.Steps {
		propNeed(t, rowTypes[step.ProductID], "step product %d missing from rows", step.ProductID)
	}
}

func propCheckPolicyStats(t *testing.T, layout Layout, policy *planSupplyPolicy) {
	t.Helper()
	linesByStep := make(map[string][]int64)
	for _, line := range layout.Lines {
		linesByStep[line.StepKey] = append(linesByStep[line.StepKey], line.Runs)
	}
	for _, step := range layout.Steps {
		stat, ok := policy.stats[step.Key]
		propNeed(t, ok && stat != nil, "missing policy stat for step %q", step.Key)
		propNeed(t, stat.Requested >= 0 && stat.AllocatedHangar >= 0 && stat.AllocatedIncoming >= 0 &&
			stat.Remaining >= 0 && stat.Runs >= 0 && stat.Output >= 0 && stat.BatchExcess >= 0 &&
			stat.Lines >= 0 && stat.LeftInPool >= 0, "negative policy stat for %q: %+v", step.Key, stat)
		allocated := propAdd(t, stat.AllocatedHangar, stat.AllocatedIncoming)
		propNeed(t, propAdd(t, allocated, stat.Remaining) == stat.Requested, "policy stat conservation for %q: %+v", step.Key, stat)
		propNeed(t, stat.Runs == step.Runs && stat.Output == step.Output && stat.Remaining == step.Need, "policy stat vs step mismatch for %q: stat=%+v step=%+v", step.Key, stat, step)
		propNeed(t, stat.Lines == int64(len(linesByStep[step.Key])) && reflect.DeepEqual(stat.LineRuns, linesByStep[step.Key]),
			"policy stat lines mismatch for %q: stat=%+v", step.Key, stat)
		var runSum int64
		for _, runs := range stat.LineRuns {
			propNeed(t, runs > 0, "nonpositive stat line run for %q: %+v", step.Key, stat.LineRuns)
			runSum = propAdd(t, runSum, runs)
		}
		propNeed(t, runSum == stat.Runs, "stat line runs sum for %q = %d, want %d", step.Key, runSum, stat.Runs)
		wantExcess := int64(0)
		if stat.Output >= stat.Remaining {
			wantExcess = stat.Output - stat.Remaining
		}
		propNeed(t, stat.BatchExcess == wantExcess, "policy batch excess for %q = %d, want %d", step.Key, stat.BatchExcess, wantExcess)
		propNeed(t, len(stat.Consumers) > 0, "policy stat for %q has no consumers", step.Key)
		var reqSum, hangarSum, incomingSum, remainingSum int64
		for _, c := range stat.Consumers {
			propNeed(t, c.Requested >= 0 && c.AllocatedHangar >= 0 && c.AllocatedIncoming >= 0 && c.Remaining >= 0, "negative consumer stat: %+v", c)
			propNeed(t, propAdd(t, propAdd(t, c.AllocatedHangar, c.AllocatedIncoming), c.Remaining) == c.Requested, "consumer conservation: %+v", c)
			reqSum, hangarSum = propAdd(t, reqSum, c.Requested), propAdd(t, hangarSum, c.AllocatedHangar)
			incomingSum, remainingSum = propAdd(t, incomingSum, c.AllocatedIncoming), propAdd(t, remainingSum, c.Remaining)
		}
		propNeed(t, reqSum == stat.Requested && hangarSum == stat.AllocatedHangar && incomingSum == stat.AllocatedIncoming && remainingSum == stat.Remaining,
			"policy consumer sums mismatch for %q: stat=%+v", step.Key, stat)
		propNeed(t, !(policy.targetMode == ProjectionModeBuildNew && step.Root && stat.AllocatedHangar != 0), "build-new root %q used hangar stock: %+v", step.Key, stat)
	}
}

func TestPropertyPlanLayoutLineSumsDeterminismAndSupplyConservation(t *testing.T) {
	for seed := 0; seed < 50; seed++ {
		r := rand.New(rand.NewSource(int64(seed) + 17000))
		fixture := propGeneratePlanFixture(r)
		input := planGraphInput{Roots: fixture.roots, ResolveIntermediate: propPlanResolver(fixture.inter)}
		layout, err := expandPlanGraph(input)
		propNeed(t, err == nil, "seed %d gross plan error: %v", seed, err)
		propCheckLayout(t, layout, fixture.cfgByProd, false)
		again, err := expandPlanGraph(input)
		propNeed(t, err == nil && reflect.DeepEqual(layout, again), "seed %d gross plan not deterministic: %v", seed, err)
		permuted := propPermutePlanFixture(r, fixture)
		permutedLayout, err := expandPlanGraph(planGraphInput{Roots: permuted.roots, ResolveIntermediate: propPlanResolver(permuted.inter)})
		propNeed(t, err == nil && reflect.DeepEqual(layout, permutedLayout), "seed %d gross plan depends on recipe input order: %v", seed, err)

		mode := ProjectionModeStockTarget
		if r.Intn(2) == 1 {
			mode = ProjectionModeBuildNew
		}
		supply := propQueueLots(r, fixture.types, r.Intn(9))
		for i := range supply {
			if supply[i].LocationID == 1 {
				supply[i].LocationID = 10
			} else {
				supply[i].LocationID = 20
			}
			supply[i].SiteID = supply[i].LocationID
		}
		supplyBefore := propCloneSupplyLots(supply)
		supplyInput := planGraphInput{Roots: fixture.roots, ResolveIntermediate: propPlanResolver(fixture.inter)}
		newLivePolicy := func() *planSupplyPolicy {
			allocator, err := newQueueSupplyAllocator(supply)
			propNeed(t, err == nil, "seed %d allocator error: %v", seed, err)
			return &planSupplyPolicy{allocator: allocator, jobID: 1, targetMode: mode, siteLocations: map[int64]int64{1: 10}, recordReservations: true}
		}
		var initialTotal int64
		for _, lot := range supply {
			initialTotal += lot.Quantity
		}
		policy := newLivePolicy()
		live, err := expandPlanGraphWithSupply(supplyInput, policy)
		propNeed(t, err == nil, "seed %d supply plan error: %v", seed, err)
		propCheckLayout(t, live, fixture.cfgByProd, true)
		propCheckPolicyStats(t, live, policy)
		propNeed(t, reflect.DeepEqual(supplyBefore, supply), "seed %d supply plan mutated input lots", seed)
		var remainingTotal, reservationTotal int64
		for _, state := range policy.allocator.lots {
			propNeed(t, state.remaining >= 0 && state.remaining <= state.initial, "seed %d allocator lot balance invalid: %+v", seed, state)
			remainingTotal += state.remaining
		}
		for _, reservation := range policy.reservations {
			propNeed(t, reservation.Quantity > 0, "seed %d nonpositive reservation: %+v", seed, reservation)
			reservationTotal += reservation.Quantity
		}
		propNeed(t, remainingTotal+reservationTotal == initialTotal, "seed %d supply conservation: remaining=%d reserved=%d initial=%d", seed, remainingTotal, reservationTotal, initialTotal)
		liveAgain, err := expandPlanGraphWithSupply(supplyInput, newLivePolicy())
		propNeed(t, err == nil && reflect.DeepEqual(live, liveAgain), "seed %d supply plan not deterministic: %v", seed, err)
	}
}

func TestPropertySplitRunsAndProgressLineSums(t *testing.T) {
	for seed := 0; seed < 200; seed++ {
		r := rand.New(rand.NewSource(int64(seed) + 23000))
		runs := int64(0)
		if seed%7 != 0 {
			runs = int64(1 + r.Intn(500))
		}
		maxRuns := int64(1 + r.Intn(50))
		parts, err := SplitRuns(runs, maxRuns)
		propNeed(t, err == nil, "seed %d SplitRuns(%d,%d): %v", seed, runs, maxRuns, err)
		wantCount := runs / maxRuns
		if runs%maxRuns != 0 {
			wantCount++
		}
		propNeed(t, int64(len(parts)) == wantCount, "seed %d split count %d want %d", seed, len(parts), wantCount)
		var sum int64
		for i, part := range parts {
			propNeed(t, part > 0 && part <= maxRuns, "seed %d invalid part %d: %v", seed, part, parts)
			propNeed(t, i == len(parts)-1 || part == maxRuns, "seed %d non-full earlier part %d: %v", seed, part, parts)
			sum += part
		}
		propNeed(t, sum == runs, "seed %d split sum %d want %d", seed, sum, runs)

		type stepSpec struct {
			key                     string
			productID, targetID     int64
			runs, perRun, secPerRun int64
		}
		stepCount := 1 + r.Intn(5)
		specs := make([]stepSpec, 0, stepCount)
		for i := 0; i < stepCount; i++ {
			specs = append(specs, stepSpec{fmt.Sprintf("step:%d", i), int64(100 + i), int64(1000 + i), int64(1 + r.Intn(100)), int64(1 + r.Intn(5)), int64(1 + r.Intn(10))})
		}
		definition := func(idx int) string {
			spec := specs[idx]
			return fmt.Sprintf("gross:v1;root;product=%d;recipe=blueprint:%d;per_run=%d;me=10;te=0;factor=90/100;decryptor=none;site_id=1", spec.productID, int64(3000+idx), spec.perRun)
		}
		buildLines := func(order []int, splitIntoTwo bool) []GrossLine {
			var lines []GrossLine
			for _, idx := range order {
				spec := specs[idx]
				partsForStep := []int64{spec.runs}
				if splitIntoTwo && spec.runs > 1 {
					first := spec.runs / 2
					partsForStep = []int64{first, spec.runs - first}
				}
				for slot, runsPart := range partsForStep {
					raw := fmt.Sprintf("%s;runs_per_line=%d;lines=%d;runs=%d;max_runs=%d", definition(idx), runsPart, len(partsForStep), runsPart, runsPart)
					lines = append(lines, GrossLine{
						StepKey: spec.key, LineKey: fmt.Sprintf("slot:%d", slot), Signature: raw,
						ProductID: spec.productID, TargetID: spec.targetID, Slot: int64(slot),
						Runs: runsPart, Output: runsPart * spec.perRun, Seconds: runsPart * spec.secPerRun,
					})
				}
			}
			return lines
		}
		order := make([]int, len(specs))
		for i := range order {
			order[i] = i
		}
		linesA := buildLines(order, false)
		before := append([]GrossLine(nil), linesA...)
		gotA := StepProgressLines(linesA)
		propNeed(t, reflect.DeepEqual(linesA, before), "seed %d StepProgressLines mutated input", seed)
		propNeed(t, len(gotA) == len(specs), "seed %d progress lines %d want %d", seed, len(gotA), len(specs))
		for i, line := range gotA {
			spec := specs[order[i]]
			propNeed(t, line.StepKey == spec.key && line.LineKey == "step" && line.Slot == 0 &&
				line.ProductID == spec.productID && line.TargetID == spec.targetID, "seed %d progress identity %+v want %+v", seed, line, spec)
			propNeed(t, line.Runs == spec.runs && line.Output == spec.runs*spec.perRun && line.Seconds == spec.runs*spec.secPerRun,
				"seed %d progress sums %+v want runs=%d", seed, line, spec.runs)
		}
		stepsB := propShuffle(r, order)
		gotB := StepProgressLines(buildLines(stepsB, true))
		byKeyA := map[string]GrossLine{}
		for _, line := range gotA {
			byKeyA[line.StepKey] = line
		}
		propNeed(t, len(gotB) == len(gotA), "seed %d resplit progress count %d want %d", seed, len(gotB), len(gotA))
		for _, line := range gotB {
			want := byKeyA[line.StepKey]
			propNeed(t, want.StepKey != "" && line.Signature == want.Signature && line.Runs == want.Runs &&
				line.Output == want.Output && line.Seconds == want.Seconds, "seed %d resplit changed step %q: got=%+v want=%+v", seed, line.StepKey, line, want)
		}
		overflow := StepProgressLines([]GrossLine{
			{StepKey: "overflow", LineKey: "slot:0", ProductID: 1, Signature: definition(0), Runs: math.MaxInt64, Output: math.MaxInt64, Seconds: math.MaxInt64},
			{StepKey: "overflow", LineKey: "slot:1", ProductID: 1, Signature: definition(0), Runs: 1, Output: 1, Seconds: 1},
		})
		propNeed(t, len(overflow) == 1 && overflow[0].Runs == math.MaxInt64 && overflow[0].Output == math.MaxInt64 && overflow[0].Seconds == math.MaxInt64,
			"seed %d progress overflow wrapped: %+v", seed, overflow)
	}
}

func TestPropertyStepProgressMarksArePure(t *testing.T) {
	baseTime := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	cloneProgress := func(mark Progress) Progress {
		out := mark
		if mark.StartedAt != nil {
			v := *mark.StartedAt
			out.StartedAt = &v
		}
		if mark.FinishedAt != nil {
			v := *mark.FinishedAt
			out.FinishedAt = &v
		}
		return out
	}
	for seed := 0; seed < 120; seed++ {
		r := rand.New(rand.NewSource(int64(seed) + 29000))
		baseSignature := fmt.Sprintf("gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=10;te=20;factor=90/100;decryptor=none;site_id=%d", 100+seed%3)
		marks := make([]Progress, 0, 6)
		for i := 0; i < 2+r.Intn(5); i++ {
			mark := Progress{
				StepKey: fmt.Sprintf("step:%d", i%3), LineKey: "step", Signature: baseSignature,
				Status: []string{"", "not_started", "started", "finished"}[r.Intn(4)],
				Note:   fmt.Sprintf("note-%d", seed+i), UpdatedAt: baseTime.Add(time.Duration(seed*17+i) * time.Second),
			}
			switch r.Intn(4) {
			case 1:
				v := baseTime.Add(time.Duration(i) * time.Hour)
				mark.StartedAt = &v
			case 2:
				v := baseTime.Add(time.Duration(i+1) * time.Hour)
				mark.FinishedAt = &v
			}
			if i%2 == 1 {
				mark.Signature = baseSignature + fmt.Sprintf(";runs_total=%d", i+1)
			}
			marks = append(marks, cloneProgress(mark))
		}
		before := make([]Progress, len(marks))
		for i := range marks {
			before[i] = cloneProgress(marks[i])
		}
		for i := range marks {
			propNeed(t, StepProgressMarkMatches(marks[i].StepKey, baseSignature, marks[i]) ==
				(marks[i].LineKey == "step" && StepSignatureMatches(baseSignature, marks[i].Signature)), "seed %d mark match mismatch", seed)
			for j := range marks {
				got := BetterStepProgressMark(baseSignature, marks[i], marks[j])
				propNeed(t, got == BetterStepProgressMark(baseSignature, marks[i], marks[j]), "seed %d mark comparator not deterministic", seed)
				propNeed(t, !(got && BetterStepProgressMark(baseSignature, marks[j], marks[i])), "seed %d mark comparator is not antisymmetric", seed)
			}
		}
		for i := range marks {
			propNeed(t, reflect.DeepEqual(before[i], cloneProgress(marks[i])), "seed %d progress mark mutated on calculation", seed)
			propNeed(t, before[i].StartedAt == nil || *before[i].StartedAt == *marks[i].StartedAt, "seed %d started timestamp mutated", seed)
			propNeed(t, before[i].FinishedAt == nil || *before[i].FinishedAt == *marks[i].FinishedAt, "seed %d finished timestamp mutated", seed)
		}
		baseMarks := make([]Progress, 0, len(marks))
		for _, mark := range marks {
			if StepProgressMarkMatches(mark.StepKey, baseSignature, mark) {
				baseMarks = append(baseMarks, mark)
			}
		}
		if len(baseMarks) >= 2 {
			choose := func(order []Progress) Progress {
				best := order[0]
				for _, mark := range order[1:] {
					if BetterStepProgressMark(baseSignature, mark, best) {
						best = mark
					}
				}
				return best
			}
			want := choose(baseMarks)
			for perm := 0; perm < 12; perm++ {
				propNeed(t, reflect.DeepEqual(choose(propShuffle(r, baseMarks)), want), "seed %d effective mark depends on candidate order", seed)
			}
		}
	}
}

func TestPropertyDuplicateAndNegativeInputsAreRejected(t *testing.T) {
	for _, value := range []int64{math.MinInt64, -2, -1, 0} {
		_, err := Gross([]Ingredient{{TypeID: 1, Quantity: value}}, nil)
		propNeed(t, err != nil, "gross accepted target quantity %d", value)
		_, err = Gross([]Ingredient{{TypeID: value, Quantity: 1}}, nil)
		propNeed(t, err != nil, "gross accepted target type %d", value)
		_, err = Gross([]Ingredient{{1, 1}}, []Recipe{{ProductID: 1, Output: value}})
		propNeed(t, err != nil, "gross accepted recipe output %d", value)
		_, err = Gross([]Ingredient{{1, 1}}, []Recipe{{1, 1, []Ingredient{{2, value}}}})
		propNeed(t, err != nil, "gross accepted input quantity %d", value)
		_, _, _, err = NetSupply([]Ingredient{{1, value}}, nil, nil, 1, false)
		propNeed(t, err != nil, "net accepted target quantity %d", value)
		_, _, _, err = NetSupply([]Ingredient{{1, 1}}, nil, []SupplyLot{{TypeID: 1, LocationID: 1, Kind: Hangar, Quantity: value}}, 1, false)
		propNeed(t, !(err == nil && value < 0), "net accepted negative supply %d", value)
		_, _, _, err = Allocate([]Demand{{TypeID: 1, LocationID: 1, Quantity: value}}, nil)
		propNeed(t, (err != nil) == (value < 0), "allocate demand quantity %d error=%v", value, err)
		_, _, _, err = Allocate([]Demand{{TypeID: 1, LocationID: 1, Quantity: 1}}, []Lot{{TypeID: 1, LocationID: 1, Kind: Hangar, Quantity: value}})
		propNeed(t, (err != nil) == (value < 0), "allocate lot quantity %d error=%v", value, err)
		_, _, err = Convert(Conversion{InputType: 1, PortionSize: 1, Outputs: []Ingredient{{2, 1}}}, value, 1, 1)
		propNeed(t, (err != nil) == (value < 0), "convert quantity %d error=%v", value, err)
		_, err = SplitRuns(value, 1)
		propNeed(t, !(err == nil && value < 0), "split accepted runs %d", value)
		_, err = SplitRuns(1, value)
		propNeed(t, err != nil, "split accepted max %d", value)
		_, err = (UnrefinedRecipe{}).ForRuns(value)
		propNeed(t, !(err == nil && value < 0), "unrefined accepted runs %d", value)
		_, err = (UnrefinedRecipe{}).ForDemand(value)
		propNeed(t, !(err == nil && value < 0), "unrefined accepted demand %d", value)
		_, err = ConvertStock([]StockLot{{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 1, HangarID: 1, TypeID: 1, Quantity: value}}, nil, ReprocessingSettings{})
		propNeed(t, !(err == nil && value < 0), "stock accepted quantity %d", value)
		_, err = ConvertProduction([]ProductionLot{{JobID: 1, Lot: Lot{TypeID: 1, LocationID: 1, Kind: Production, Quantity: value}}}, nil, ReprocessingSettings{})
		propNeed(t, !(err == nil && value < 0), "production accepted quantity %d", value)
		cfg := propPlanConfig(1, 2, 1, []Ingredient{{2, 1}}, 0, 0, 1, 10)
		_, err = expandPlanGraph(planGraphInput{Roots: []planRoot{{TargetID: 1, RunsPerLine: value, Lines: 1, Config: cfg}}})
		propNeed(t, err != nil, "plan accepted runs per line %d", value)
		_, err = expandPlanGraph(planGraphInput{Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: value, Config: cfg}}})
		propNeed(t, err != nil, "plan accepted lines %d", value)
	}

	_, err := Gross([]Ingredient{{1, 1}}, []Recipe{{1, 1, nil}, {1, 1, nil}})
	propNeed(t, err != nil, "gross accepted duplicate recipe")
	_, _, _, err = NetSupply([]Ingredient{{1, 1}}, []NetRecipe{{Recipe: Recipe{ProductID: 1, Output: 1}}, {Recipe: Recipe{ProductID: 1, Output: 1}}}, nil, 1, false)
	propNeed(t, err != nil, "net accepted duplicate recipe")
	_, err = GrossLines([]RootBatch{{1, 1, 1}}, []ConfiguredRecipe{
		{Recipe: Recipe{ProductID: 1, Output: 1}, FactorNumerator: 1, FactorDenominator: 1, MaxRunsPerLine: 1},
		{Recipe: Recipe{ProductID: 1, Output: 1}, FactorNumerator: 1, FactorDenominator: 1, MaxRunsPerLine: 1},
	})
	propNeed(t, err != nil, "gross lines accepted duplicate recipe")
	_, _, err = Convert(Conversion{InputType: 1, PortionSize: 1, Outputs: []Ingredient{{2, 1}, {2, 1}}}, 1, 1, 1)
	propNeed(t, err != nil, "convert accepted duplicate outputs")
	_, err = ConvertProduction([]ProductionLot{
		{JobID: 1, Lot: Lot{TypeID: 1, LocationID: 1, Kind: Production, Quantity: 1}},
		{JobID: 1, Lot: Lot{TypeID: 1, LocationID: 1, Kind: Production, Quantity: 1}},
	}, nil, ReprocessingSettings{})
	propNeed(t, err != nil, "production accepted duplicate job")
	_, err = expandPlanGraph(planGraphInput{Roots: []planRoot{
		{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: propPlanConfig(1, 2, 1, nil, 0, 0, 1, 10)},
		{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: propPlanConfig(1, 2, 1, nil, 0, 0, 1, 10)},
	}})
	propNeed(t, err != nil, "plan accepted duplicate target")
	stockLot := StockLot{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 1, HangarID: 1, TypeID: 100, Quantity: 5}
	result, err := ConvertStock([]StockLot{stockLot}, ReprocessingCatalog{100: {
		TypeID: 100, Category: ReprocessingScrap, PortionSize: 1, Outputs: []Ingredient{{200, 2}, {200, 3}},
	}}, ReprocessingSettings{ScrapYield: .9, UnrefinedReactions: true})
	propNeed(t, err == nil && len(result.Records) == 1 && !result.Records[0].Converted &&
		testStockTotal(result.Holdings, 100, false) == 5 && testStockTotal(result.Holdings, 200, true) == 0,
		"duplicate stock outputs double-counted: result=%+v err=%v", result, err)
}

// TestAllocateRemoteLotsUseCanonicalOrder pins the deterministic remote-phase
// ordering used by NetSupply and stock coverage.
func TestAllocateRemoteLotsUseCanonicalOrder(t *testing.T) {
	demands := []Demand{{TypeID: 1, LocationID: 1, Quantity: 3}}
	byLocation := func(lots []Lot) map[int64]int64 {
		t.Helper()
		reservations, unfilled, remaining, err := Allocate(demands, lots)
		propNeed(t, err == nil && len(unfilled) == 1 && unfilled[0] == 0 && len(reservations) == 1 &&
			reservations[0].Quantity == 3 && reservations[0].NeedsShipping,
			"allocate reservations=%+v unfilled=%v remaining=%+v err=%v", reservations, unfilled, remaining, err)
		propNeed(t, lots[reservations[0].LotIndex].LocationID == 2, "remote allocation used location %d, want canonical lowest remote location 2", lots[reservations[0].LotIndex].LocationID)
		out := map[int64]int64{}
		for i, lot := range remaining {
			out[lots[i].LocationID] += lot.Quantity
		}
		return out
	}
	a := []Lot{{TypeID: 1, LocationID: 3, Kind: Hangar, Quantity: 5}, {TypeID: 1, LocationID: 2, Kind: Hangar, Quantity: 5}}
	want := map[int64]int64{2: 2, 3: 5}
	propNeed(t, reflect.DeepEqual(byLocation(a), want), "remaining by location = %v, want %v", byLocation(a), want)
	propNeed(t, reflect.DeepEqual(byLocation([]Lot{a[1], a[0]}), want), "reordered remaining by location = %v, want %v", byLocation([]Lot{a[1], a[0]}), want)
}
