package pipeline

import (
	"math"
	"reflect"
	"testing"
)

// Bounded fuzz targets for the pure domain. All generators cap node, edge and
// lot counts and map arbitrary bytes to a small set of edge-case quantities so
// each fuzz execution stays fast and finite. Asset/container parent cycles are
// covered separately in internal/app pipeline_asset_parent_fuzz_test.go.

func fuzzByteAt(data []byte, index int) byte {
	if len(data) == 0 {
		return 0
	}
	if index < 0 {
		index = -index
	}
	return data[index%len(data)]
}

func fuzzQtyByte(b byte) int64 {
	switch int(b) % 12 {
	case 0:
		return math.MinInt64
	case 1:
		return math.MinInt64 + 1
	case 2:
		return -2
	case 3:
		return -1
	case 4:
		return 0
	case 5:
		return 1
	case 6:
		return 2
	case 7:
		return 3
	case 8:
		return 100
	case 9:
		return math.MaxInt64 - 1
	case 10:
		return math.MaxInt64
	default:
		return int64(b) - 128
	}
}

func fuzzQtyAt(data []byte, offset int) int64 {
	return fuzzQtyByte(fuzzByteAt(data, offset))
}

func fuzzCapData(data []byte) []byte {
	if len(data) > 2048 {
		return data[:2048]
	}
	return data
}

func fuzzPlanConfigForRecipe(recipe Recipe, recipeID int64) planConfig {
	return propPlanConfig(recipe.ProductID, recipeID, recipe.Output, propCloneSlice(recipe.Inputs), 0, 0, 1, 60)
}

func FuzzCyclicRecipesBounded(f *testing.F) {
	f.Add([]byte{0})
	f.Add([]byte{1, 2, 3, 4, 5})
	f.Add([]byte{5, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{0xff, 0x80, 0x00, 0x7f, 0x01})
	f.Fuzz(func(t *testing.T, data []byte) {
		data = fuzzCapData(data)
		if len(data) == 0 {
			return
		}
		n := 1 + int(fuzzByteAt(data, 0)%6) // 1..6 ring nodes
		recipes := make([]Recipe, 0, n)
		for i := 1; i <= n; i++ {
			next := i + 1
			if next > n {
				next = 1
			}
			inputs := []Ingredient{{
				TypeID:   int64(next),
				Quantity: int64(1 + int(fuzzByteAt(data, i+1)%4)),
			}}
			if fuzzByteAt(data, i+2)%2 == 0 {
				inputs = append(inputs, Ingredient{
					TypeID:   int64(500 + i),
					Quantity: int64(1 + int(fuzzByteAt(data, i+3)%4)),
				})
			}
			recipes = append(recipes, Recipe{
				ProductID: int64(i),
				Output:    int64(1 + int(fuzzByteAt(data, i+4)%4)),
				Inputs:    inputs,
			})
		}
		targets := []Ingredient{{
			TypeID:   int64(1 + int(fuzzByteAt(data, 1))%n),
			Quantity: int64(1 + int(fuzzByteAt(data, 2)%5)),
		}}
		before := propCloneRecipes(recipes)
		if _, err := Gross(targets, recipes); err == nil {
			t.Fatalf("Gross accepted cyclic recipe graph: %+v", recipes)
		}
		if !reflect.DeepEqual(before, recipes) {
			t.Fatalf("Gross mutated recipe inputs on cycle error")
		}
		netRecipes := make([]NetRecipe, len(recipes))
		for i, recipe := range recipes {
			netRecipes[i] = NetRecipe{Recipe: recipe}
		}
		if _, _, _, err := NetSupply(targets, netRecipes, nil, 1, false); err == nil {
			t.Fatalf("NetSupply accepted cyclic recipe graph: %+v", recipes)
		}

		// The plan engine only follows made intermediates reachable from roots.
		// A root consuming node 1 reaches the whole ring and must reject it.
		inter := make(map[int64]planConfig, n)
		for i, recipe := range recipes {
			inter[recipe.ProductID] = fuzzPlanConfigForRecipe(recipe, int64(700+i))
		}
		rootRecipe := Recipe{ProductID: 1000, Output: 1, Inputs: []Ingredient{{TypeID: 1, Quantity: 1}}}
		rootCfg := propPlanConfig(1000, 9000, 1, rootRecipe.Inputs, 0, 0, 1, 60)
		if _, err := expandPlanGraph(planGraphInput{
			Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: rootCfg}},
			ResolveIntermediate: func(productID, targetID int64) (planConfig, bool, error) {
				cfg, ok := inter[productID]
				return cfg, ok, nil
			},
		}); err == nil {
			t.Fatalf("expandPlanGraph accepted cyclic intermediate graph: %+v", recipes)
		}

		// Break the ring once and check acyclic results satisfy all domain
		// invariants as well as repeated-call determinism.
		acyclic := propCloneRecipes(recipes)
		last := &acyclic[len(acyclic)-1]
		replaced := false
		for i := range last.Inputs {
			if last.Inputs[i].TypeID == 1 {
				last.Inputs[i].TypeID = 900
				replaced = true
				break
			}
		}
		if !replaced {
			last.Inputs = append(last.Inputs, Ingredient{TypeID: 900, Quantity: 1})
		}
		rows, err := Gross(targets, acyclic)
		if err != nil {
			t.Fatalf("acyclic bounded graph rejected: %v graph=%+v", err, acyclic)
		}
		propCheckGross(t, targets, acyclic, rows)
		rowsAgain, err := Gross(targets, acyclic)
		if err != nil || !reflect.DeepEqual(rows, rowsAgain) {
			t.Fatalf("acyclic gross not deterministic: %v", err)
		}
		acyclicNet := make([]NetRecipe, len(acyclic))
		for i, recipe := range acyclic {
			acyclicNet[i] = NetRecipe{Recipe: recipe}
		}
		supply := []SupplyLot{
			{TypeID: 1, LocationID: 1, Kind: Hangar, Quantity: int64(fuzzByteAt(data, 7) % 20)},
			{TypeID: 900, LocationID: 2, Kind: Production, Quantity: int64(fuzzByteAt(data, 8) % 20)},
		}
		netRows, reservations, remaining, err := NetSupply(targets, acyclicNet, supply, 1+int64(fuzzByteAt(data, 9)%2), false)
		if err != nil {
			t.Fatalf("acyclic net supply rejected: %v graph=%+v supply=%+v", err, acyclic, supply)
		}
		propCheckNetSupply(t, targets, acyclicNet, supply, netRows, reservations, remaining)
	})
}

func FuzzCyclicMarketGroupParentsBounded(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3})
	f.Add([]byte{7, 0, 1, 2, 3, 4, 5, 6, 7, 8})
	f.Add([]byte{2, 4, 1, 3, 0, 5, 7})
	f.Add([]byte{0xff, 0x00, 0x80, 0x7f, 0x01, 0x02})
	known := []struct {
		id       int64
		category ReprocessingCategory
	}{
		{reprocessingGroupOres, ReprocessingOre},
		{reprocessingGroupIce, ReprocessingIce},
		{reprocessingGroupMoon, ReprocessingMoon},
		{reprocessingGroupGas, ReprocessingGas},
		{reprocessingGroupScrap, ReprocessingScrap},
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		data = fuzzCapData(data)
		if len(data) == 0 {
			return
		}
		n := 1 + int(fuzzByteAt(data, 0)%8)
		nodes := make([]int64, n)
		for i := range nodes {
			nodes[i] = int64(1000 + i)
		}
		parents := make(map[int64]int64, n)
		for i, id := range nodes {
			switch fuzzByteAt(data, i+1) % 5 {
			case 0:
				parents[id] = 0
			case 1:
				parents[id] = known[fuzzByteAt(data, i+2)%byte(len(known))].id
			case 2:
				parents[id] = id
			default:
				parents[id] = nodes[fuzzByteAt(data, i+3)%byte(n)]
			}
		}
		snapshot := make(map[int64]int64, len(parents))
		for id, parent := range parents {
			snapshot[id] = parent
		}
		for _, id := range nodes {
			first := classifyStockMarketGroup(id, parents)
			second := classifyStockMarketGroup(id, parents)
			if first != second {
				t.Fatalf("classifyStockMarketGroup nondeterministic for %d: %q vs %q", id, first, second)
			}
		}
		for _, item := range known {
			if got := classifyStockMarketGroup(item.id, parents); got != item.category {
				t.Fatalf("known group %d classified as %q, want %q", item.id, got, item.category)
			}
		}
		if !reflect.DeepEqual(snapshot, parents) {
			t.Fatalf("classifyStockMarketGroup mutated parent map: before=%+v after=%+v", snapshot, parents)
		}
		// A closed cycle containing no known group must not classify, and a
		// chain entering the cycle must terminate with no category.
		cycle := make(map[int64]int64, n)
		for i, id := range nodes {
			cycle[id] = nodes[(i+1)%n]
		}
		if got := classifyStockMarketGroup(nodes[0], cycle); got != "" {
			t.Fatalf("cyclic ancestry classified as %q", got)
		}
		if n > 1 {
			chain := map[int64]int64{9000: nodes[0]}
			for id, parent := range cycle {
				chain[id] = parent
			}
			if got := classifyStockMarketGroup(9000, chain); got != "" {
				t.Fatalf("chain into cyclic ancestry classified as %q", got)
			}
		}
		self := map[int64]int64{9001: 9001}
		if got := classifyStockMarketGroup(9001, self); got != "" {
			t.Fatalf("self cycle classified as %q", got)
		}
	})
}

func FuzzInvalidQuantitiesBounded(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15})
	f.Add([]byte{5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5, 5})
	f.Add([]byte{10, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	f.Add([]byte{15, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15})
	f.Fuzz(func(t *testing.T, data []byte) {
		data = fuzzCapData(data)
		if len(data) < 64 {
			padded := make([]byte, 64)
			copy(padded, data)
			data = padded
		}
		// Gross with arbitrary output, input and target quantities.
		recipeCount := 1 + int(data[0]%4)
		recipes := make([]Recipe, 0, recipeCount)
		for i := 0; i < recipeCount; i++ {
			inputs := make([]Ingredient, 0, 2)
			for k := 0; k < 1+int(data[1+i]%2); k++ {
				inputs = append(inputs, Ingredient{
					TypeID:   int64(100 + i*2 + k),
					Quantity: fuzzQtyAt(data, 8+i*4+k),
				})
			}
			if data[2+i]%3 == 0 {
				// Repeated input types must aggregate, never double count.
				inputs = append(inputs, Ingredient{TypeID: 100, Quantity: 1})
			}
			recipes = append(recipes, Recipe{
				ProductID: int64(1 + i),
				Output:    fuzzQtyAt(data, 24+i),
				Inputs:    inputs,
			})
		}
		targets := []Ingredient{{TypeID: 1, Quantity: fuzzQtyAt(data, 28)}}
		if data[3]%2 == 0 {
			targets = append(targets, Ingredient{TypeID: int64(1 + int(data[4]%uint8(recipeCount))), Quantity: fuzzQtyAt(data, 29)})
		}
		recipesBefore := propCloneRecipes(recipes)
		grossRows, grossErr := Gross(targets, recipes)
		if grossErr == nil {
			propCheckGross(t, targets, recipes, grossRows)
		}
		if !reflect.DeepEqual(recipesBefore, recipes) {
			t.Fatalf("Gross mutated recipes on generated input")
		}

		// NetSupply with arbitrary target, recipe output/input and supply
		// quantities (including negative and overflow edges).
		netRecipe := NetRecipe{Recipe: Recipe{
			ProductID: 1,
			Output:    fuzzQtyAt(data, 30),
			Inputs:    []Ingredient{{TypeID: 200, Quantity: fuzzQtyAt(data, 31)}},
		}}
		netTargets := []Ingredient{{TypeID: 1, Quantity: fuzzQtyAt(data, 32)}}
		supply := []SupplyLot{{
			TypeID: 1, LocationID: 1, Kind: Hangar, Quantity: fuzzQtyAt(data, 33),
		}}
		destination := int64(1)
		if data[34]%3 == 0 {
			destination = fuzzQtyAt(data, 34)
		}
		supplyBefore := propCloneSupplyLots(supply)
		netRows, reservations, remaining, netErr := NetSupply(netTargets, []NetRecipe{netRecipe}, supply, destination, data[35]%2 == 0)
		if netErr == nil {
			propCheckNetSupply(t, netTargets, []NetRecipe{netRecipe}, supply, netRows, reservations, remaining)
		}
		if !reflect.DeepEqual(supplyBefore, supply) {
			t.Fatalf("NetSupply mutated supply on generated input")
		}

		// Allocate arbitrary demand and lot quantities.
		demands := make([]Demand, 0, 3)
		for i := 0; i < 1+int(data[36]%3); i++ {
			demands = append(demands, Demand{
				TypeID:           int64(1 + int(data[37+i]%3)),
				LocationID:       int64(1 + int(data[38+i]%2)),
				Quantity:         fuzzQtyAt(data, 40+i*2),
				IgnoreFinalStock: (data[39+i] & 1) == 1,
			})
		}
		lots := make([]Lot, 0, 3)
		for i := 0; i < int(data[47]%4); i++ {
			kind := Hangar
			if data[48+i]&1 == 1 {
				kind = Production
			}
			lots = append(lots, Lot{
				TypeID:     int64(1 + int(data[49+i]%3)),
				LocationID: int64(1 + int(data[50+i]%2)),
				Kind:       kind,
				Quantity:   fuzzQtyAt(data, 52+i),
			})
		}
		demandsBefore := propCloneSlice(demands)
		lotsBefore := propCloneSlice(lots)
		allocRes, unfilled, remainingLots, allocErr := Allocate(demands, lots)
		if allocErr == nil {
			propCheckAllocation(t, demands, lots, allocRes, unfilled, remainingLots)
		}
		if !reflect.DeepEqual(demandsBefore, demands) || !reflect.DeepEqual(lotsBefore, lots) {
			t.Fatalf("Allocate mutated generated inputs")
		}

		// Convert with arbitrary quantities, portion sizes and yield edges.
		conversion := Conversion{
			InputType:   int64(1 + int(data[55]%3)),
			PortionSize: fuzzQtyAt(data, 56),
			Outputs: []Ingredient{
				{TypeID: int64(1 + int(data[57]%3)), Quantity: fuzzQtyAt(data, 58)},
			},
		}
		if data[59]&1 == 1 {
			conversion.Outputs = append(conversion.Outputs, Ingredient{TypeID: 9, Quantity: fuzzQtyAt(data, 60)})
		}
		outputsBefore := propCloneSlice(conversion.Outputs)
		conversionOutputs, remainder, convertErr := Convert(conversion, fuzzQtyAt(data, 61), int64(data[62]%4), int64(1+data[63]%4))
		if convertErr == nil {
			if conversion.PortionSize <= 0 || remainder < 0 || remainder >= conversion.PortionSize {
				t.Fatalf("Convert returned invalid portion/remainder: c=%+v remainder=%d", conversion, remainder)
			}
			for _, output := range conversionOutputs {
				if output.Quantity < 0 {
					t.Fatalf("Convert returned negative output: %+v", output)
				}
			}
		}
		if !reflect.DeepEqual(outputsBefore, conversion.Outputs) {
			t.Fatalf("Convert mutated output slice")
		}

		// Unrefined reactions must reject invalid run/demand quantities.
		unrefined := UnrefinedRecipe{
			ScrapYield: .55,
			Entry: ReactionCatalogEntry{
				Pair: ReactionPair{
					ProductID: 16667, NormalFormula: 46176, NormalOutput: 200,
					RawFormula: 46199, RawProductID: 29661, RawOutput: 1, RawPortionSize: 1,
				},
				RawOutputs: []Ingredient{{16646, 173}, {16667, 73}},
			},
		}
		for _, value := range []int64{fuzzQtyAt(data, 61), fuzzQtyAt(data, 62), fuzzQtyAt(data, 63)} {
			if batch, err := unrefined.ForRuns(value); err == nil {
				if value < 0 || batch.Runs != value || batch.Output < 0 {
					t.Fatalf("ForRuns(%d) returned invalid batch %+v", value, batch)
				}
			}
			if batch, err := unrefined.ForDemand(value); err == nil {
				if value < 0 || batch.Output < value || batch.Runs < 0 {
					t.Fatalf("ForDemand(%d) returned invalid batch %+v", value, batch)
				}
			}
		}

		// SplitRuns: bounded because candidate values are small or fail the
		// explicit line limit before allocation.
		runs := fuzzQtyAt(data, 61)
		maxRuns := fuzzQtyAt(data, 62)
		parts, splitErr := SplitRuns(runs, maxRuns)
		if splitErr == nil {
			if runs < 0 || maxRuns <= 0 {
				t.Fatalf("SplitRuns accepted invalid runs=%d max=%d", runs, maxRuns)
			}
			var sum int64
			for _, part := range parts {
				if part <= 0 || part > maxRuns {
					t.Fatalf("SplitRuns returned invalid part %d for runs=%d max=%d", part, runs, maxRuns)
				}
				if sum > math.MaxInt64-part {
					t.Fatalf("SplitRuns overflowed")
				}
				sum += part
			}
			if sum != runs {
				t.Fatalf("SplitRuns sum=%d want=%d", sum, runs)
			}
		}

		// Plan engine with arbitrary root/recipe quantities still either
		// rejects or yields a layout satisfying the same invariants.
		rootCfg := propPlanConfig(1, 2, fuzzQtyAt(data, 30), []Ingredient{{TypeID: 2, Quantity: fuzzQtyAt(data, 31)}},
			int64(data[4]%11), int64(data[5]%21), int64(1+data[6]%3), 60)
		runsPerLine := int64(1 + data[7]%3)
		lines := int64(1 + data[8]%3)
		if data[9]%5 == 0 {
			runsPerLine = fuzzQtyAt(data, 9)
		}
		if data[10]%5 == 0 {
			lines = fuzzQtyAt(data, 10)
		}
		layout, layoutErr := expandPlanGraph(planGraphInput{Roots: []planRoot{{
			TargetID: 1, RunsPerLine: runsPerLine, Lines: lines, Config: rootCfg,
		}}})
		if layoutErr == nil {
			propCheckLayout(t, layout, map[int64]planConfig{1: rootCfg}, false)
		}

		// Stock conversion rejects negative quantities and conserves valid
		// ones without mutating input lots.
		stockLot := StockLot{
			LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 1, HangarID: 1,
			TypeID: 1, Quantity: fuzzQtyAt(data, 33),
		}
		stockBefore := propCloneSlice([]StockLot{stockLot})
		stockResult, stockErr := ConvertStock([]StockLot{stockLot}, ReprocessingCatalog{1: {
			TypeID: 1, Category: ReprocessingOre, PortionSize: 1, Outputs: []Ingredient{{2, 1}},
		}}, ReprocessingSettings{OreYield: .9, Ores: true})
		if stockErr == nil {
			propCheckStockConversion(t, []StockLot{stockLot}, stockResult)
		} else if stockLot.Quantity >= 0 {
			t.Fatalf("ConvertStock rejected nonnegative quantity %d: %v", stockLot.Quantity, stockErr)
		}
		if !reflect.DeepEqual(stockBefore, []StockLot{stockLot}) {
			t.Fatalf("ConvertStock mutated input lot")
		}

	})
}
