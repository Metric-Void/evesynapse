package pipeline

import (
	"math/rand"
	"reflect"
	"testing"
)

func propConversionSettings(r *rand.Rand) ReprocessingSettings {
	yields := []float64{0, .55, .9, 1}
	return ReprocessingSettings{
		OreYield:           yields[r.Intn(len(yields))],
		ScrapYield:         yields[r.Intn(len(yields))],
		Ores:               r.Intn(5) != 0,
		CompressedGas:      r.Intn(5) != 0,
		Ice:                r.Intn(5) != 0,
		UnrefinedReactions: r.Intn(5) != 0,
		MoonOres:           r.Intn(5) != 0,
	}
}

func propConversionCatalog(r *rand.Rand) ReprocessingCatalog {
	categories := []ReprocessingCategory{
		ReprocessingOre, ReprocessingIce, ReprocessingMoon, ReprocessingScrap, ReprocessingGas,
	}
	count := 1 + r.Intn(3)
	catalog := make(ReprocessingCatalog, count)
	for i := 0; i < count; i++ {
		typeID := int64(100 + i)
		outputBase := int64(200 + i*10)
		outputs := []Ingredient{{TypeID: outputBase, Quantity: int64(1 + r.Intn(10))}}
		if r.Intn(2) == 0 {
			outputs = append(outputs, Ingredient{TypeID: outputBase + 1, Quantity: int64(1 + r.Intn(10))})
		}
		catalog[typeID] = ReprocessingRule{
			TypeID: typeID, Category: categories[r.Intn(len(categories))],
			PortionSize: int64(1 + r.Intn(5)), Outputs: outputs,
		}
	}
	return catalog
}

func propStockLots(r *rand.Rand, catalog ReprocessingCatalog) []StockLot {
	types := make([]int64, 0, len(catalog)+1)
	for typeID := range catalog {
		types = append(types, typeID)
	}
	types = append(types, 999)
	lots := make([]StockLot, 0, 8)
	for i := 0; i < 3+r.Intn(6); i++ {
		// Most lots share a small key space so several source lots pool into
		// one conversion group and ordering within that group is exercised.
		lot := StockLot{
			LotID: int64(i + 1), OwnerKind: "character", OwnerID: 1,
			SiteID: 1, HangarID: 1, DivisionID: 0,
			TypeID: types[r.Intn(len(types))], Quantity: int64(r.Intn(150)),
		}
		if r.Intn(5) == 0 {
			lot.OwnerKind = "corporation"
			lot.OwnerID = int64(1 + r.Intn(2))
			lot.SiteID = int64(1 + r.Intn(2))
			lot.HangarID = int64(r.Intn(3))
			lot.DivisionID = int64(r.Intn(8))
		}
		lots = append(lots, lot)
	}
	return lots
}

func propProductionLots(r *rand.Rand, catalog ReprocessingCatalog) []ProductionLot {
	types := make([]int64, 0, len(catalog)+1)
	for typeID := range catalog {
		types = append(types, typeID)
	}
	types = append(types, 999)
	lots := make([]ProductionLot, 0, 8)
	for i := 0; i < r.Intn(9); i++ {
		lot := ProductionLot{
			JobID: int64(i + 1),
			Lot:   Lot{TypeID: types[r.Intn(len(types))], LocationID: int64(1 + r.Intn(2)), Kind: Production, Quantity: int64(r.Intn(150))},
		}
		if r.Intn(2) == 1 {
			lot.OwnerKind = "character"
			lot.OwnerID = int64(1 + r.Intn(2))
		}
		lots = append(lots, lot)
	}
	return lots
}

func propCheckStockConversion(t *testing.T, lots []StockLot, result StockConversionResult) {
	t.Helper()
	inputByLot := make(map[int64]int64, len(lots))
	for _, lot := range lots {
		if _, duplicate := inputByLot[lot.LotID]; duplicate {
			t.Fatalf("fixture duplicate lot ID %d", lot.LotID)
		}
		inputByLot[lot.LotID] = lot.Quantity
	}
	consumed := make(map[int64]int64)
	retained := make(map[int64]int64)
	var convertedOutputs int64
	for _, record := range result.Records {
		if record.PortionSize <= 0 || record.InputQuantity <= 0 || record.Remainder < 0 || record.Portions < 0 {
			t.Fatalf("invalid stock conversion record: %+v", record)
		}
		var sourceTotal int64
		for _, source := range record.Sources {
			if source.Quantity <= 0 {
				t.Fatalf("nonpositive stock source: %+v", source)
			}
			if _, ok := inputByLot[source.LotID]; !ok {
				t.Fatalf("source lot %d was not an input lot", source.LotID)
			}
			sum, err := checkedAdd(sourceTotal, source.Quantity)
			if err != nil {
				t.Fatalf("source total overflow: %v", err)
			}
			sourceTotal = sum
		}
		if record.Converted {
			consumedRaw, ok := checkedMul(record.Portions, record.PortionSize)
			if !ok {
				t.Fatalf("record consumed raw overflow: %+v", record)
			}
			total, err := checkedAdd(consumedRaw, record.Remainder)
			if err != nil || total != record.InputQuantity {
				t.Fatalf("stock record input accounting: input=%d consumed=%d remainder=%d err=%v record=%+v",
					record.InputQuantity, consumedRaw, record.Remainder, err, record)
			}
			if record.Remainder != record.InputQuantity%record.PortionSize || sourceTotal != consumedRaw {
				t.Fatalf("stock record portion/remainder mismatch: %+v sourceTotal=%d", record, sourceTotal)
			}
			if len(record.Outputs) == 0 {
				t.Fatalf("converted stock record has no outputs: %+v", record)
			}
			seenOutput := make(map[int64]bool)
			hasPositive := false
			for _, output := range record.Outputs {
				if output.TypeID <= 0 || output.Quantity < 0 || seenOutput[output.TypeID] {
					t.Fatalf("invalid converted stock output: %+v record=%+v", output, record)
				}
				seenOutput[output.TypeID] = true
				if output.Quantity > 0 {
					hasPositive = true
				}
				var err error
				convertedOutputs, err = checkedAdd(convertedOutputs, output.Quantity)
				if err != nil {
					t.Fatalf("output total overflow: %v", err)
				}
			}
			if !hasPositive {
				t.Fatalf("converted stock record has no positive output: %+v", record)
			}
			for _, source := range record.Sources {
				sum, err := checkedAdd(consumed[source.LotID], source.Quantity)
				if err != nil {
					t.Fatalf("consumed lot sum overflow: %v", err)
				}
				consumed[source.LotID] = sum
			}
		} else {
			if record.Portions != 0 || record.Remainder != record.InputQuantity ||
				sourceTotal != record.InputQuantity || len(record.Outputs) != 0 {
				t.Fatalf("non-converted stock record changed raw quantities: %+v sourceTotal=%d", record, sourceTotal)
			}
		}
	}
	var holdingConverted int64
	for _, holding := range result.Holdings {
		if holding.TypeID <= 0 || holding.Quantity <= 0 {
			t.Fatalf("invalid stock holding: %+v", holding)
		}
		if holding.Converted {
			if holding.Category == "" || len(holding.SourceLots) == 0 {
				t.Fatalf("converted stock holding missing provenance: %+v", holding)
			}
			var err error
			holdingConverted, err = checkedAdd(holdingConverted, holding.Quantity)
			if err != nil {
				t.Fatalf("holding output sum overflow: %v", err)
			}
			continue
		}
		if holding.Category != "" || len(holding.SourceLots) == 0 {
			t.Fatalf("raw stock holding has converted metadata: %+v", holding)
		}
		var sourceTotal int64
		for _, source := range holding.SourceLots {
			if source.Quantity <= 0 {
				t.Fatalf("nonpositive retained source: %+v", source)
			}
			sum, err := checkedAdd(sourceTotal, source.Quantity)
			if err != nil || sum < sourceTotal {
				t.Fatalf("retained source sum overflow: %v", err)
			}
			sourceTotal = sum
			allocated, err := checkedAdd(retained[source.LotID], source.Quantity)
			if err != nil {
				t.Fatalf("retained lot sum overflow: %v", err)
			}
			retained[source.LotID] = allocated
		}
		if sourceTotal != holding.Quantity {
			t.Fatalf("raw holding sources sum=%d quantity=%d: %+v", sourceTotal, holding.Quantity, holding)
		}
	}
	if holdingConverted != convertedOutputs {
		t.Fatalf("converted stock holdings total=%d record outputs=%d", holdingConverted, convertedOutputs)
	}
	for lotID, quantity := range inputByLot {
		sum, err := checkedAdd(consumed[lotID], retained[lotID])
		if err != nil || sum != quantity {
			t.Fatalf("stock lot %d conservation: consumed=%d retained=%d input=%d err=%v",
				lotID, consumed[lotID], retained[lotID], quantity, err)
		}
	}
	for lotID := range consumed {
		if _, ok := inputByLot[lotID]; !ok {
			t.Fatalf("consumed unknown lot %d", lotID)
		}
	}
	for lotID := range retained {
		if _, ok := inputByLot[lotID]; !ok {
			t.Fatalf("retained unknown lot %d", lotID)
		}
	}
}

func propCheckProductionConversion(t *testing.T, lots []ProductionLot, result ProductionConversionResult) {
	t.Helper()
	inputByJob := make(map[int64]int64, len(lots))
	for _, lot := range lots {
		if _, duplicate := inputByJob[lot.JobID]; duplicate {
			t.Fatalf("fixture duplicate production job %d", lot.JobID)
		}
		inputByJob[lot.JobID] = lot.Lot.Quantity
	}
	consumed := make(map[int64]int64)
	retained := make(map[int64]int64)
	var convertedOutputs int64
	for _, record := range result.Records {
		if record.PortionSize <= 0 || record.InputQuantity <= 0 || record.Remainder < 0 || record.Portions < 0 {
			t.Fatalf("invalid production conversion record: %+v", record)
		}
		var sourceTotal int64
		for _, source := range record.Sources {
			if source.JobID <= 0 || source.Quantity <= 0 {
				t.Fatalf("invalid production source: %+v", source)
			}
			if _, ok := inputByJob[source.JobID]; !ok {
				t.Fatalf("source job %d was not an input job", source.JobID)
			}
			sum, err := checkedAdd(sourceTotal, source.Quantity)
			if err != nil {
				t.Fatalf("production source sum overflow: %v", err)
			}
			sourceTotal = sum
		}
		if record.Converted {
			consumedRaw, ok := checkedMul(record.Portions, record.PortionSize)
			if !ok {
				t.Fatalf("production consumed raw overflow: %+v", record)
			}
			total, err := checkedAdd(consumedRaw, record.Remainder)
			if err != nil || total != record.InputQuantity {
				t.Fatalf("production record input accounting: input=%d consumed=%d remainder=%d err=%v record=%+v",
					record.InputQuantity, consumedRaw, record.Remainder, err, record)
			}
			if record.Remainder != record.InputQuantity%record.PortionSize || sourceTotal != consumedRaw {
				t.Fatalf("production portion/remainder mismatch: %+v sourceTotal=%d", record, sourceTotal)
			}
			if len(record.Outputs) == 0 {
				t.Fatalf("converted production record has no outputs: %+v", record)
			}
			seenOutput := make(map[int64]bool)
			hasPositive := false
			for _, output := range record.Outputs {
				if output.TypeID <= 0 || output.Quantity < 0 || seenOutput[output.TypeID] {
					t.Fatalf("invalid production output: %+v record=%+v", output, record)
				}
				seenOutput[output.TypeID] = true
				if output.Quantity > 0 {
					hasPositive = true
				}
				var err error
				convertedOutputs, err = checkedAdd(convertedOutputs, output.Quantity)
				if err != nil {
					t.Fatalf("production output total overflow: %v", err)
				}
			}
			if !hasPositive {
				t.Fatalf("converted production record has no positive output: %+v", record)
			}
			for _, source := range record.Sources {
				sum, err := checkedAdd(consumed[source.JobID], source.Quantity)
				if err != nil {
					t.Fatalf("consumed job sum overflow: %v", err)
				}
				consumed[source.JobID] = sum
			}
		} else {
			if record.Portions != 0 || record.Remainder != record.InputQuantity ||
				sourceTotal != record.InputQuantity || len(record.Outputs) != 0 {
				t.Fatalf("non-converted production record changed raw quantities: %+v sourceTotal=%d", record, sourceTotal)
			}
		}
	}
	var holdingConverted int64
	for _, holding := range result.Holdings {
		if holding.TypeID <= 0 || holding.Quantity <= 0 {
			t.Fatalf("invalid production holding: %+v", holding)
		}
		if holding.Converted {
			if holding.Category == "" || len(holding.SourceJobs) == 0 {
				t.Fatalf("converted production holding missing provenance: %+v", holding)
			}
			var err error
			holdingConverted, err = checkedAdd(holdingConverted, holding.Quantity)
			if err != nil {
				t.Fatalf("production holding output overflow: %v", err)
			}
			continue
		}
		if holding.Category != "" || len(holding.SourceJobs) == 0 {
			t.Fatalf("raw production holding has converted metadata: %+v", holding)
		}
		var sourceTotal int64
		for _, source := range holding.SourceJobs {
			if source.JobID <= 0 || source.Quantity <= 0 {
				t.Fatalf("invalid retained production source: %+v", source)
			}
			sum, err := checkedAdd(sourceTotal, source.Quantity)
			if err != nil {
				t.Fatalf("retained job sum overflow: %v", err)
			}
			sourceTotal = sum
			allocated, err := checkedAdd(retained[source.JobID], source.Quantity)
			if err != nil {
				t.Fatalf("retained job total overflow: %v", err)
			}
			retained[source.JobID] = allocated
		}
		if sourceTotal != holding.Quantity {
			t.Fatalf("raw production holding sources sum=%d quantity=%d: %+v", sourceTotal, holding.Quantity, holding)
		}
	}
	if holdingConverted != convertedOutputs {
		t.Fatalf("converted production holdings total=%d record outputs=%d", holdingConverted, convertedOutputs)
	}
	for jobID, quantity := range inputByJob {
		sum, err := checkedAdd(consumed[jobID], retained[jobID])
		if err != nil || sum != quantity {
			t.Fatalf("production job %d conservation: consumed=%d retained=%d input=%d err=%v",
				jobID, consumed[jobID], retained[jobID], quantity, err)
		}
	}
	for jobID := range consumed {
		if _, ok := inputByJob[jobID]; !ok {
			t.Fatalf("consumed unknown production job %d", jobID)
		}
	}
	for jobID := range retained {
		if _, ok := inputByJob[jobID]; !ok {
			t.Fatalf("retained unknown production job %d", jobID)
		}
	}
}

func TestPropertyConversionConservationAndDeterminism(t *testing.T) {
	for seed := 0; seed < 120; seed++ {
		r := rand.New(rand.NewSource(int64(seed) + 31000))
		catalog := propConversionCatalog(r)
		settings := propConversionSettings(r)
		stock := propStockLots(r, catalog)
		stockBefore := propCloneSlice(stock)
		stockResult, err := ConvertStock(stock, catalog, settings)
		if err != nil {
			t.Fatalf("seed %d ConvertStock error: %v", seed, err)
		}
		propCheckStockConversion(t, stock, stockResult)
		if !reflect.DeepEqual(stockBefore, stock) {
			t.Fatalf("seed %d ConvertStock mutated input lots", seed)
		}
		stockAgain, err := ConvertStock(stock, catalog, settings)
		if err != nil || !reflect.DeepEqual(stockResult, stockAgain) {
			t.Fatalf("seed %d ConvertStock not deterministic: %v", seed, err)
		}
		reorderedStock := propShuffle(r, stock)
		reorderedResult, err := ConvertStock(reorderedStock, catalog, settings)
		if err != nil || !reflect.DeepEqual(stockResult, reorderedResult) {
			t.Fatalf("seed %d ConvertStock depends on lot input order: %v", seed, err)
		}

		incoming := propProductionLots(r, catalog)
		incomingBefore := propCloneSlice(incoming)
		productionResult, err := ConvertProduction(incoming, catalog, settings)
		if err != nil {
			t.Fatalf("seed %d ConvertProduction error: %v", seed, err)
		}
		propCheckProductionConversion(t, incoming, productionResult)
		if !reflect.DeepEqual(incomingBefore, incoming) {
			t.Fatalf("seed %d ConvertProduction mutated input lots", seed)
		}
		productionAgain, err := ConvertProduction(incoming, catalog, settings)
		if err != nil || !reflect.DeepEqual(productionResult, productionAgain) {
			t.Fatalf("seed %d ConvertProduction not deterministic: %v", seed, err)
		}
		reorderedIncoming := propShuffle(r, incoming)
		reorderedProduction, err := ConvertProduction(reorderedIncoming, catalog, settings)
		if err != nil || !reflect.DeepEqual(productionResult, reorderedProduction) {
			t.Fatalf("seed %d ConvertProduction depends on lot input order: %v", seed, err)
		}

		supply, err := ConvertSupply(stock, incoming, catalog, settings)
		if err != nil {
			t.Fatalf("seed %d ConvertSupply error: %v", seed, err)
		}
		if !reflect.DeepEqual(stockBefore, stock) || !reflect.DeepEqual(incomingBefore, incoming) {
			t.Fatalf("seed %d ConvertSupply mutated inputs", seed)
		}
		for _, lot := range supply.Lots {
			if lot.TypeID <= 0 || lot.LocationID <= 0 || lot.Quantity <= 0 ||
				(lot.Kind != Hangar && lot.Kind != Production) {
				t.Fatalf("seed %d invalid converted supply lot: %+v", seed, lot)
			}
		}
		supplyAgain, err := ConvertSupply(propShuffle(r, stock), propShuffle(r, incoming), catalog, settings)
		if err != nil || !reflect.DeepEqual(supply, supplyAgain) {
			t.Fatalf("seed %d ConvertSupply depends on input order: %v", seed, err)
		}
	}
}

// TestConvertStockSourceOrderIsDeterministic pins the regression where input
// lot slice order changed source traces and remainders inside one group.
func TestConvertStockSourceOrderIsDeterministic(t *testing.T) {
	catalog := ReprocessingCatalog{1230: {
		TypeID: 1230, Category: ReprocessingOre, PortionSize: 100,
		Outputs: []Ingredient{{34, 400}},
	}}
	settings := ReprocessingSettings{OreYield: .9, Ores: true}
	lots := []StockLot{
		{LotID: 2, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 2, TypeID: 1230, Quantity: 100},
		{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 2, TypeID: 1230, Quantity: 150},
	}
	result, err := ConvertStock(lots, catalog, settings)
	if err != nil {
		t.Fatal(err)
	}
	tritanium := testStockHolding(result.Holdings, 34, true)
	if len(tritanium) != 1 || !reflect.DeepEqual(tritanium[0].SourceLots, []StockConversionSource{
		{LotID: 1, Quantity: 150}, {LotID: 2, Quantity: 50},
	}) {
		t.Fatalf("converted sources did not sort by LotID: %+v", tritanium)
	}
	raw := testStockHolding(result.Holdings, 1230, false)
	if len(raw) != 1 || !reflect.DeepEqual(raw[0].SourceLots, []StockConversionSource{{LotID: 2, Quantity: 50}}) {
		t.Fatalf("raw remainder did not follow LotID order: %+v", raw)
	}
	reversed, err := ConvertStock([]StockLot{lots[1], lots[0]}, catalog, settings)
	if err != nil || !reflect.DeepEqual(result, reversed) {
		t.Fatalf("reordered stock changed conversion: err=%v\nfirst=%+v\nsecond=%+v", err, result, reversed)
	}
}
