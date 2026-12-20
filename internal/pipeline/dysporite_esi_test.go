package pipeline

import (
	"reflect"
	"testing"

	"evesynapse/internal/esi"
)

const (
	dysporiteProduct   int64 = 16668
	dysporiteNormal    int64 = 46170
	dysporiteRaw       int64 = 46200
	dysporiteUnrefined int64 = 29660
	dysporiteMercury   int64 = 16646
	dysporiteInstaller int64 = 9001
	dysporiteOutputLoc int64 = 900001
	dysporiteSite      int64 = 60001
)

func dysporiteCatalog() ReprocessingCatalog {
	return ReprocessingCatalog{
		dysporiteUnrefined: {
			TypeID: dysporiteUnrefined, Category: ReprocessingScrap, PortionSize: 1,
			Outputs: []Ingredient{{dysporiteMercury, 173}, {dysporiteProduct, 73}},
		},
	}
}

func dysporiteNormalRecipe() Recipe {
	return Recipe{
		ProductID: dysporiteProduct, Output: 200,
		Inputs: []Ingredient{{4247, 5}, {dysporiteMercury, 100}, {16650, 100}},
	}
}

func dysporiteRawRecipe() UnrefinedRecipe {
	return UnrefinedRecipe{
		ScrapYield: .55,
		Entry: ReactionCatalogEntry{
			Pair: ReactionPair{
				ProductID: dysporiteProduct, NormalFormula: dysporiteNormal, NormalOutput: 200,
				RawFormula: dysporiteRaw, RawProductID: dysporiteUnrefined, RawOutput: 1, RawPortionSize: 1,
			},
			NormalInputs: []Ingredient{{4247, 5}, {dysporiteMercury, 100}, {16650, 100}},
			RawInputs:    []Ingredient{{4247, 5}, {16643, 100}, {dysporiteMercury, 100}},
			RawOutputs:   []Ingredient{{dysporiteMercury, 173}, {dysporiteProduct, 73}},
		},
	}
}

func dysporiteJob(jobID, blueprintID, productID, runs int64) esi.IndustryJob {
	return esi.IndustryJob{
		JobID: jobID, ActivityID: 9, BlueprintTypeID: blueprintID,
		ProductTypeID: productID, InstallerID: dysporiteInstaller,
		Status: "active", Runs: runs, OutputLocationID: dysporiteOutputLoc,
	}
}

func dysporiteConvert(t *testing.T, jobs esi.IndustryJobs, conversionOn bool) SupplyConversionResult {
	t.Helper()
	lots, unavailable, err := ProductionLots(jobs, map[int64]bool{dysporiteInstaller: true},
		map[int64]ProductionRecipe{
			dysporiteNormal: {BlueprintID: dysporiteNormal, ProductID: dysporiteProduct, PerRun: 200, Reaction: true},
			dysporiteRaw:    {BlueprintID: dysporiteRaw, ProductID: dysporiteUnrefined, PerRun: 1, Reaction: true},
		},
		map[int64]int64{dysporiteOutputLoc: dysporiteSite})
	if err != nil || len(unavailable) != 0 {
		t.Fatalf("ProductionLots unavailable=%v err=%v", unavailable, err)
	}
	converted, err := ConvertSupply(nil, lots, dysporiteCatalog(),
		ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: conversionOn})
	if err != nil {
		t.Fatal(err)
	}
	return converted
}

func dysporiteNet(t *testing.T, converted SupplyConversionResult, suggestRaw bool) (NetRequirement, []SupplyLot) {
	t.Helper()
	netRecipe := NetRecipe{Recipe: dysporiteNormalRecipe()}
	if suggestRaw {
		raw := dysporiteRawRecipe()
		netRecipe.Unrefined = &raw
	}
	rows, _, remaining, err := NetSupply([]Ingredient{{dysporiteProduct, 784}}, []NetRecipe{netRecipe},
		converted.Lots, dysporiteSite, false)
	if err != nil {
		t.Fatal(err)
	}
	return netRow(t, rows, dysporiteProduct), remaining
}

func dysporiteLotTotal(lots []SupplyLot, typeID int64, converted bool) int64 {
	var total int64
	for _, lot := range lots {
		if lot.TypeID == typeID && lot.Kind == Production && lot.Converted == converted {
			total += lot.Quantity
		}
	}
	return total
}

func TestDysporiteActualRegularWithRawSuggestion(t *testing.T) {
	converted := dysporiteConvert(t, esi.IndustryJobs{
		dysporiteJob(1, dysporiteNormal, dysporiteProduct, 2),
	}, true)
	row, _ := dysporiteNet(t, converted, true)
	if row.Final != 784 || row.InProduction != 400 || row.Remaining != 384 ||
		row.Runs != 10 || row.Produced != 401 || row.Unrefined == nil ||
		row.Unrefined.Runs != 10 || row.Unrefined.Output != 401 {
		t.Fatalf("regular actual with raw suggestion = %+v unrefined=%+v", row, row.Unrefined)
	}
}

func TestDysporiteActualRawConvertsUnderNormalSuggestion(t *testing.T) {
	converted := dysporiteConvert(t, esi.IndustryJobs{
		dysporiteJob(2, dysporiteRaw, dysporiteUnrefined, 20),
	}, true)
	if len(converted.Production.Records) != 1 || !converted.Production.Records[0].Converted ||
		converted.Production.Records[0].Portions != 20 || converted.Production.Records[0].Remainder != 0 {
		t.Fatalf("conversion records = %+v", converted.Production.Records)
	}
	if got := dysporiteLotTotal(converted.Lots, dysporiteProduct, true); got != 803 {
		t.Fatalf("converted Dysporite = %d, want 803", got)
	}
	if got := dysporiteLotTotal(converted.Lots, dysporiteMercury, true); got != 1903 {
		t.Fatalf("converted Mercury = %d, want 1903", got)
	}
	row, remaining := dysporiteNet(t, converted, false)
	if row.Final != 784 || row.InProduction != 784 || row.Remaining != 0 ||
		row.Runs != 0 || row.Produced != 0 || row.Unrefined != nil {
		t.Fatalf("converted raw coverage = %+v", row)
	}
	if got := dysporiteLotTotal(remaining, dysporiteProduct, true); got != 19 {
		t.Fatalf("leftover converted Dysporite = %d, want 19; lots=%+v", got, remaining)
	}
	if got := dysporiteLotTotal(remaining, dysporiteMercury, true); got != 1903 {
		t.Fatalf("leftover converted Mercury = %d, want 1903", got)
	}
	for _, lot := range remaining {
		if lot.TypeID == dysporiteProduct && lot.Quantity > 0 {
			if lot.Category != ReprocessingScrap ||
				!reflect.DeepEqual(lot.SourceJobs, []ProductionConversionSource{{JobID: 2, Quantity: 20}}) {
				t.Fatalf("leftover converted provenance = %+v", lot)
			}
		}
	}
}

func TestDysporiteRawActualConversionOffGivesNoCredit(t *testing.T) {
	converted := dysporiteConvert(t, esi.IndustryJobs{
		dysporiteJob(2, dysporiteRaw, dysporiteUnrefined, 20),
	}, false)
	if len(converted.Production.Records) != 1 || converted.Production.Records[0].Reason != "switch disabled" {
		t.Fatalf("switch-off records = %+v", converted.Production.Records)
	}
	if got := dysporiteLotTotal(converted.Lots, dysporiteProduct, true); got != 0 {
		t.Fatalf("switch-off converted credit = %d", got)
	}
	if got := dysporiteLotTotal(converted.Lots, dysporiteUnrefined, false); got != 20 {
		t.Fatalf("switch-off raw units = %d, want 20", got)
	}
	row, remaining := dysporiteNet(t, converted, false)
	if row.Final != 784 || row.InProduction != 0 || row.Remaining != 784 ||
		row.Runs != 4 || row.Produced != 800 || row.Unrefined != nil {
		t.Fatalf("switch-off row = %+v", row)
	}
	if got := dysporiteLotTotal(remaining, dysporiteUnrefined, false); got != 20 {
		t.Fatalf("switch-off raw remainder = %d, want 20; lots=%+v", got, remaining)
	}
}

func TestDysporiteMixedActualJobsCoverDemand(t *testing.T) {
	converted := dysporiteConvert(t, esi.IndustryJobs{
		dysporiteJob(1, dysporiteNormal, dysporiteProduct, 2),
		dysporiteJob(2, dysporiteRaw, dysporiteUnrefined, 20),
	}, true)
	if got := dysporiteLotTotal(converted.Lots, dysporiteProduct, true); got != 803 {
		t.Fatalf("converted Dysporite = %d, want 803", got)
	}
	if got := dysporiteLotTotal(converted.Lots, dysporiteProduct, false); got != 400 {
		t.Fatalf("regular Dysporite = %d, want 400", got)
	}
	row, remaining := dysporiteNet(t, converted, true)
	if row.Final != 784 || row.InProduction != 784 || row.Remaining != 0 ||
		row.Runs != 0 || row.Produced != 0 || row.Unrefined != nil {
		t.Fatalf("mixed actual coverage = %+v", row)
	}
	leftover := dysporiteLotTotal(remaining, dysporiteProduct, false) +
		dysporiteLotTotal(remaining, dysporiteProduct, true)
	if leftover != 419 {
		t.Fatalf("mixed leftover Dysporite = %d, want 419; lots=%+v", leftover, remaining)
	}
}
