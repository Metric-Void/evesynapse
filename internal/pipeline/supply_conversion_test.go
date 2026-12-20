package pipeline

import (
	"reflect"
	"strings"
	"testing"
)

func scrapNeoCatalog(portion int64) ReprocessingCatalog {
	return ReprocessingCatalog{29661: {
		TypeID: 29661, Category: ReprocessingScrap, PortionSize: portion,
		Outputs: []Ingredient{{16646, 173}, {16667, 73}},
	}}
}

func TestConvertProductionUsesGlobalUnrefinedSwitchAndProvenance(t *testing.T) {
	lots := []ProductionLot{
		{JobID: 1, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 5}},
		{JobID: 2, Lot: Lot{TypeID: 29661, LocationID: 11, Kind: Production, Quantity: 5}},
	}
	settings := ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: true}
	result, err := ConvertProduction(lots, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 2 {
		t.Fatalf("records = %+v", result.Records)
	}
	for _, record := range result.Records {
		if !record.Converted || record.Portions != 5 || record.Remainder != 0 ||
			record.YieldNumerator != 11 || record.YieldDenominator != 20 ||
			!reflect.DeepEqual(record.Outputs, []Ingredient{{16646, 475}, {16667, 200}}) {
			t.Fatalf("record = %+v", record)
		}
	}
	if len(result.Holdings) != 4 {
		t.Fatalf("holdings = %+v", result.Holdings)
	}
	// Jobs at different sites are separate eligible pools. Pooling both sites
	// (10 raw) would yield 401 Neo Mercurite rather than 400.
	if got := testProductionTotal(result.Holdings, 16667, 10, true); got != 200 {
		t.Fatalf("job 1 product = %d, want 200", got)
	}
	if got := testProductionTotal(result.Holdings, 16667, 11, true); got != 200 {
		t.Fatalf("job 2 product = %d, want 200", got)
	}
	if got := testProductionTotal(result.Holdings, 16646, 10, true); got != 475 {
		t.Fatalf("job 1 byproduct = %d, want 475", got)
	}
	if got := testProductionTotal(result.Holdings, 16646, 11, true); got != 475 {
		t.Fatalf("job 2 byproduct = %d, want 475", got)
	}
	for _, holding := range result.Holdings {
		if holding.Category != ReprocessingScrap || len(holding.SourceJobs) != 1 ||
			holding.SourceJobs[0].Quantity != 5 ||
			(holding.LocationID == 10 && holding.SourceJobs[0].JobID != 1) ||
			(holding.LocationID == 11 && holding.SourceJobs[0].JobID != 2) {
			t.Fatalf("provenance = %+v", holding)
		}
	}

	// Turning the global unrefined switch off retains each job's raw output.
	settings.UnrefinedReactions = false
	off, err := ConvertProduction(lots, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(off.Holdings) != 2 {
		t.Fatalf("switch-off holdings = %+v", off.Holdings)
	}
	for i, holding := range off.Holdings {
		wantJob := int64(i + 1)
		if holding.TypeID != 29661 || holding.Quantity != 5 || holding.Converted ||
			holding.Category != "" ||
			!reflect.DeepEqual(holding.SourceJobs, []ProductionConversionSource{{JobID: wantJob, Quantity: 5}}) {
			t.Fatalf("switch-off holding = %+v", holding)
		}
	}
	for _, record := range off.Records {
		if record.Converted || record.Reason != "switch disabled" {
			t.Fatalf("switch-off record = %+v", record)
		}
	}
}

func testProductionTotal(holdings []ProductionHolding, typeID, locationID int64, converted bool) int64 {
	var total int64
	for _, holding := range holdings {
		if holding.TypeID == typeID && holding.LocationID == locationID && holding.Converted == converted {
			total += holding.Quantity
		}
	}
	return total
}

func TestConvertProductionRemainderInvalidAndOnePass(t *testing.T) {
	// Portion size two consumes four raw units from five and retains one raw
	// unit with job provenance. The yielded type 101 is itself eligible but
	// must not be converted a second time in the same pass.
	catalog := ReprocessingCatalog{
		100: {TypeID: 100, Category: ReprocessingScrap, PortionSize: 2, Outputs: []Ingredient{{101, 2}}},
		101: {TypeID: 101, Category: ReprocessingScrap, PortionSize: 1, Outputs: []Ingredient{{102, 1}}},
	}
	lot := ProductionLot{JobID: 9, Lot: Lot{TypeID: 100, LocationID: 10, Kind: Production, Quantity: 5}}
	settings := ReprocessingSettings{ScrapYield: .5, UnrefinedReactions: true}
	result, err := ConvertProduction([]ProductionLot{lot}, catalog, settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Records) != 1 || !result.Records[0].Converted || result.Records[0].Portions != 2 ||
		result.Records[0].Remainder != 1 ||
		!reflect.DeepEqual(result.Records[0].Sources, []ProductionConversionSource{{JobID: 9, Quantity: 4}}) {
		t.Fatalf("record = %+v", result.Records)
	}
	if got := testProductionTotal(result.Holdings, 101, 10, true); got != 2 {
		t.Fatalf("converted 101 = %d, want 2", got)
	}
	if got := testProductionTotal(result.Holdings, 102, 10, true); got != 0 {
		t.Fatalf("recursively converted 102 = %d, want 0", got)
	}
	if raw := testProductionHolding(result.Holdings, 100, false); len(raw) != 1 || raw[0].Quantity != 1 ||
		!reflect.DeepEqual(raw[0].SourceJobs, []ProductionConversionSource{{JobID: 9, Quantity: 1}}) {
		t.Fatalf("raw remainder = %+v", raw)
	}

	// Invalid rule data and zero yield retain the predicted output.
	for _, tc := range []struct {
		name     string
		catalog  ReprocessingCatalog
		settings ReprocessingSettings
		reason   string
	}{
		{"invalid rule", ReprocessingCatalog{100: {TypeID: 100, Category: ReprocessingScrap, PortionSize: 0, Outputs: []Ingredient{{101, 2}}}}, settings, "invalid conversion data"},
		{"zero yield", catalog, ReprocessingSettings{ScrapYield: 0, UnrefinedReactions: true}, "zero yield"},
	} {
		got, err := ConvertProduction([]ProductionLot{lot}, tc.catalog, tc.settings)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Records) != 1 || got.Records[0].Converted ||
			!strings.Contains(got.Records[0].Reason, tc.reason) ||
			len(got.Holdings) != 1 || got.Holdings[0].TypeID != 100 || got.Holdings[0].Quantity != 5 ||
			!reflect.DeepEqual(got.Holdings[0].SourceJobs, []ProductionConversionSource{{JobID: 9, Quantity: 5}}) {
			t.Fatalf("%s result = %+v", tc.name, got)
		}
	}
	if _, err := ConvertProduction([]ProductionLot{lot, lot}, catalog, settings); err == nil {
		t.Fatal("duplicate production job accepted")
	}
}

func testProductionHolding(holdings []ProductionHolding, typeID int64, converted bool) []ProductionHolding {
	var out []ProductionHolding
	for _, holding := range holdings {
		if holding.TypeID == typeID && holding.Converted == converted {
			out = append(out, holding)
		}
	}
	return out
}

func TestConvertProductionPoolsCompatibleIncomingBeforeRounding(t *testing.T) {
	// One twenty-unit lot and twenty one-unit jobs at the same site/type are
	// one eligible pool. With 73 base and 55% scrap yield, twenty units yield
	// floored 20*73*.55 = 803 and 20*173*.55 = 1903, not 20 * 40 / 95.
	oneLot := []ProductionLot{
		{JobID: 100, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 20}},
	}
	manyLots := make([]ProductionLot, 0, 20)
	for id := int64(1); id <= 20; id++ {
		manyLots = append(manyLots, ProductionLot{
			JobID: id, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 1},
		})
	}
	settings := ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: true}
	for name, lots := range map[string][]ProductionLot{"one lot": oneLot, "twenty jobs": manyLots} {
		result, err := ConvertProduction(lots, scrapNeoCatalog(1), settings)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Records) != 1 || !result.Records[0].Converted ||
			result.Records[0].InputQuantity != 20 || result.Records[0].Portions != 20 ||
			!reflect.DeepEqual(result.Records[0].Outputs, []Ingredient{{16646, 1903}, {16667, 803}}) {
			t.Fatalf("%s records = %+v", name, result.Records)
		}
		if got := testProductionTotal(result.Holdings, 16667, 10, true); got != 803 {
			t.Fatalf("%s product = %d, want 803", name, got)
		}
		if got := testProductionTotal(result.Holdings, 16646, 10, true); got != 1903 {
			t.Fatalf("%s byproduct = %d, want 1903", name, got)
		}
		if len(result.Records[0].Sources) != len(lots) {
			t.Fatalf("%s source count = %d, want %d", name, len(result.Records[0].Sources), len(lots))
		}
	}

	// Switch off leaves the raw output alone; no product or byproduct credit.
	settings.UnrefinedReactions = false
	off, err := ConvertProduction(manyLots, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if testProductionTotal(off.Holdings, 16667, 10, true) != 0 ||
		testProductionTotal(off.Holdings, 16646, 10, true) != 0 ||
		testProductionTotal(off.Holdings, 29661, 10, false) != 20 {
		t.Fatalf("switch-off credit = %+v", off.Holdings)
	}
	if len(off.Records) != 1 || off.Records[0].Converted || off.Records[0].Reason != "switch disabled" {
		t.Fatalf("switch-off records = %+v", off.Records)
	}

	// Different sites are not pooled: ten units at each site yield 401 each
	// (802 total), not the 803 from a twenty-unit pool.
	var split []ProductionLot
	for id := int64(1); id <= 20; id++ {
		location := int64(10)
		if id > 10 {
			location = 11
		}
		split = append(split, ProductionLot{
			JobID: id, Lot: Lot{TypeID: 29661, LocationID: location, Kind: Production, Quantity: 1},
		})
	}
	settings.UnrefinedReactions = true
	bySite, err := ConvertProduction(split, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(bySite.Records) != 2 {
		t.Fatalf("site records = %+v", bySite.Records)
	}
	for _, location := range []int64{10, 11} {
		if got := testProductionTotal(bySite.Holdings, 16667, location, true); got != 401 {
			t.Fatalf("site %d product = %d, want 401", location, got)
		}
		if got := testProductionTotal(bySite.Holdings, 16646, location, true); got != 951 {
			t.Fatalf("site %d byproduct = %d, want 951", location, got)
		}
	}
	if got := testProductionTotal(bySite.Holdings, 16667, 10, true) +
		testProductionTotal(bySite.Holdings, 16667, 11, true); got != 802 {
		t.Fatalf("split-site product total = %d, want 802", got)
	}

	// Known owners are preserved and form separate pools even at one site/type.
	var owners []ProductionLot
	for id := int64(1); id <= 10; id++ {
		owners = append(owners, ProductionLot{
			JobID: id, OwnerKind: "character", OwnerID: 1,
			Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 1},
		})
	}
	for id := int64(11); id <= 20; id++ {
		owners = append(owners, ProductionLot{
			JobID: id, OwnerKind: "character", OwnerID: 2,
			Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 1},
		})
	}
	owned, err := ConvertProduction(owners, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(owned.Records) != 2 {
		t.Fatalf("owner records = %+v", owned.Records)
	}
	var ownerProducts, ownerByproducts int64
	for _, holding := range owned.Holdings {
		if holding.OwnerKind != "character" || holding.OwnerID == 0 {
			t.Fatalf("owner provenance = %+v", holding)
		}
		if holding.TypeID == 16667 && holding.Converted {
			ownerProducts += holding.Quantity
		}
		if holding.TypeID == 16646 && holding.Converted {
			ownerByproducts += holding.Quantity
		}
	}
	if ownerProducts != 802 || ownerByproducts != 1902 {
		t.Fatalf("owner-separated outputs product=%d byproduct=%d", ownerProducts, ownerByproducts)
	}
	for _, record := range owned.Records {
		if record.OwnerKind != "character" || record.OwnerID == 0 {
			t.Fatalf("owner record provenance = %+v", record)
		}
	}

	// Known incoming ownership survives the ConvertSupply mapping as well.
	known := []ProductionLot{{
		JobID: 50, OwnerKind: "corporation", OwnerID: 9,
		Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 20},
	}}
	supply, err := ConvertSupply(nil, known, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(supply.Lots) != 2 {
		t.Fatalf("known-owner supply = %+v", supply.Lots)
	}
	for _, lot := range supply.Lots {
		if lot.Kind != Production || lot.OwnerKind != "corporation" || lot.OwnerID != 9 ||
			!lot.Converted || len(lot.SourceJobs) != 1 || lot.SourceJobs[0].JobID != 50 {
			t.Fatalf("known-owner supply lot = %+v", lot)
		}
	}
}

func TestConvertSupplyKeepsPhysicalIncomingAndOwnersDistinct(t *testing.T) {
	stock := []StockLot{
		{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 29661, Quantity: 5},
		{LotID: 2, OwnerKind: "character", OwnerID: 2, SiteID: 10, HangarID: 1, TypeID: 29661, Quantity: 5},
	}
	incoming := []ProductionLot{
		{JobID: 3, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 5}},
	}
	settings := ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: true}
	result, err := ConvertSupply(stock, incoming, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Stock.Records) != 2 || len(result.Production.Records) != 1 {
		t.Fatalf("records stock=%+v production=%+v", result.Stock.Records, result.Production.Records)
	}
	var physicalProduct, physicalByproduct, incomingProduct, incomingByproduct int64
	for _, lot := range result.Lots {
		if lot.TypeID == 16667 {
			if lot.Kind == Hangar {
				physicalProduct += lot.Quantity
				if !lot.Converted || lot.Category != ReprocessingScrap || lot.OwnerID == 0 ||
					len(lot.SourceLots) != 1 || lot.SourceLots[0].Quantity != 5 ||
					len(lot.SourceJobs) != 0 {
					t.Fatalf("physical product provenance = %+v", lot)
				}
			} else if lot.Kind == Production {
				incomingProduct += lot.Quantity
				if !lot.Converted || lot.Category != ReprocessingScrap || lot.OwnerID != 0 ||
					len(lot.SourceJobs) != 1 || lot.SourceJobs[0].JobID != 3 ||
					lot.SourceJobs[0].Quantity != 5 || len(lot.SourceLots) != 0 {
					t.Fatalf("incoming product provenance = %+v", lot)
				}
			}
		}
		if lot.TypeID == 16646 {
			if lot.Kind == Hangar {
				physicalByproduct += lot.Quantity
			} else if lot.Kind == Production {
				incomingByproduct += lot.Quantity
			}
		}
	}
	// Three separate owner/incoming groups must not pool into 15 raw units.
	if physicalProduct != 400 || incomingProduct != 200 ||
		physicalByproduct != 950 || incomingByproduct != 475 {
		t.Fatalf("separate groups product=%d/%d byproduct=%d/%d lots=%+v",
			physicalProduct, incomingProduct, physicalByproduct, incomingByproduct, result.Lots)
	}

	settings.UnrefinedReactions = false
	off, err := ConvertSupply(stock, incoming, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	if len(off.Lots) != 3 {
		t.Fatalf("switch-off lots = %+v", off.Lots)
	}
	for _, lot := range off.Lots {
		if lot.TypeID != 29661 || lot.Quantity != 5 || lot.Converted || lot.Category != "" {
			t.Fatalf("switch-off lot = %+v", lot)
		}
		if lot.Kind == Hangar {
			if lot.OwnerID == 0 || len(lot.SourceLots) != 1 || lot.SourceLots[0].Quantity != 5 ||
				len(lot.SourceJobs) != 0 {
				t.Fatalf("switch-off physical provenance = %+v", lot)
			}
		} else if lot.Kind == Production {
			if lot.OwnerID != 0 || len(lot.SourceJobs) != 1 || lot.SourceJobs[0].JobID != 3 ||
				lot.SourceJobs[0].Quantity != 5 || len(lot.SourceLots) != 0 {
				t.Fatalf("switch-off incoming provenance = %+v", lot)
			}
		} else {
			t.Fatalf("invalid kind = %+v", lot)
		}
	}
}

func TestNetSupplyNormalProductSupplyCoversDemandBeforeUnrefinedRecommendation(t *testing.T) {
	raw := neoUnrefinedRecipe(.55)
	recipe := NetRecipe{
		Recipe: Recipe{
			ProductID: 16667, Output: 200,
			// Deliberately unrelated normal-route inputs: an unrefined
			// recommendation must expand Entry.RawInputs instead.
			Inputs: []Ingredient{{999, 1}},
		},
		Unrefined: &raw,
	}
	// Normal product supply always covers normal product demand, even when
	// the suggested route is unrefined.
	for _, tc := range []struct {
		name    string
		supply  []SupplyLot
		build   bool
		wantRem int64
	}{
		{"hangar stock", []SupplyLot{{TypeID: 16667, LocationID: 10, Kind: Hangar, Quantity: 99}}, false, 401},
		{"incoming production", []SupplyLot{{TypeID: 16667, LocationID: 10, Kind: Production, Quantity: 99}}, true, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, _, _, err := NetSupply([]Ingredient{{16667, 500}}, []NetRecipe{recipe}, tc.supply, 10, tc.build)
			if err != nil {
				t.Fatal(err)
			}
			row := netRow(t, rows, 16667)
			if row.Final != 500 || row.Remaining != tc.wantRem {
				t.Fatalf("remaining = %+v", row)
			}
			if tc.supply[0].Kind == Hangar && row.Stock != 99 || tc.supply[0].Kind == Production && row.InProduction != 99 {
				t.Fatalf("supply accounting = %+v", row)
			}
			// 73 * .55 = 40.15 per run: 401 residual needs 10 runs, not
			// ceil(401 / floor(40.15)) = 11.
			if row.Runs != 10 || row.Produced != 401 || row.Unrefined == nil ||
				row.Unrefined.Runs != 10 || row.Unrefined.Output != 401 {
				t.Fatalf("unrefined recommendation = %+v unrefined=%+v", row, row.Unrefined)
			}
			if row.Unrefined.ScrapYield != .55 ||
				!reflect.DeepEqual(row.Unrefined.Pair, raw.Entry.Pair) {
				t.Fatalf("unrefined batch metadata = %+v", row.Unrefined)
			}
			for _, want := range []struct {
				typ int64
				qty int64
			}{
				{16646, 1000}, {16644, 1000}, {4247, 50},
			} {
				child := netRow(t, rows, want.typ)
				if child.Intermediate != want.qty || child.Remaining != want.qty ||
					child.Runs != 0 || child.Produced != 0 {
					t.Fatalf("raw input %d = %+v, want demand %d", want.typ, child, want.qty)
				}
			}
			for _, row := range rows {
				if row.TypeID == 999 {
					t.Fatalf("normal-route input expanded for unrefined route: %+v", rows)
				}
			}
		})
	}

	// Fully covered demand recommends no unrefined runs and no raw inputs.
	rows, _, _, err := NetSupply([]Ingredient{{16667, 200}}, []NetRecipe{recipe},
		[]SupplyLot{{TypeID: 16667, LocationID: 10, Kind: Hangar, Quantity: 200}}, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("fully covered rows = %+v", rows)
	}
	row := rows[0]
	if row.Remaining != 0 || row.Runs != 0 || row.Produced != 0 || row.Unrefined != nil ||
		row.Stock != 200 {
		t.Fatalf("fully covered row = %+v", row)
	}
}

func TestNetSupplyConvertedStockAndIncomingCoverNormalAndByproductDemand(t *testing.T) {
	raw := neoUnrefinedRecipe(.55)
	recipe := NetRecipe{
		Recipe: Recipe{
			ProductID: 16667, Output: 200, Inputs: append([]Ingredient(nil), raw.Entry.RawInputs...),
		},
		Unrefined: &raw,
	}
	stock := []StockLot{
		{LotID: 7, OwnerKind: "character", OwnerID: 1, SiteID: 20, HangarID: 1, TypeID: 29661, Quantity: 5},
	}
	incoming := []ProductionLot{
		{JobID: 3, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 1}},
	}
	settings := ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: true}
	converted, err := ConvertSupply(stock, incoming, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	// 5 physical raw units yield 200 product + 475 byproduct; 1 incoming raw
	// unit yields 40 product + 95 byproduct. Physical and incoming remain
	// distinct even at the same destination site.
	if got, want := len(converted.Lots), 4; got != want {
		t.Fatalf("supply lots = %d, want %d: %+v", got, want, converted.Lots)
	}
	rows, reservations, remaining, err := NetSupply(
		[]Ingredient{{16667, 240}, {16646, 500}}, []NetRecipe{recipe}, converted.Lots, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	product := netRow(t, rows, 16667)
	if product.Final != 240 || product.Stock != 200 || product.InProduction != 40 ||
		product.Remaining != 0 || product.Runs != 0 || product.Produced != 0 || product.Unrefined != nil {
		t.Fatalf("product demand = %+v", product)
	}
	byproduct := netRow(t, rows, 16646)
	if byproduct.Final != 500 || byproduct.Stock != 475 || byproduct.InProduction != 25 ||
		byproduct.Remaining != 0 || byproduct.Runs != 0 || byproduct.Produced != 0 {
		t.Fatalf("byproduct demand = %+v", byproduct)
	}
	// The physical lot at site 20 is remote and needs shipping; the incoming
	// local lot does not.
	if len(reservations) != 4 {
		t.Fatalf("reservations = %+v", reservations)
	}
	for _, reservation := range reservations {
		lot := converted.Lots[reservation.LotIndex]
		wantShipping := lot.LocationID == 20 && lot.Kind == Hangar
		if reservation.NeedsShipping != wantShipping {
			t.Fatalf("reservation %+v for lot %+v", reservation, lot)
		}
	}
	// Only 70 incoming Mercury from the single incoming job remains in the
	// incoming pool, with its conversion provenance intact.
	remainingIncoming := false
	for _, lot := range remaining {
		if lot.TypeID == 16646 && lot.Kind == Production && lot.Quantity > 0 {
			if lot.Quantity != 70 || !lot.Converted || len(lot.SourceJobs) != 1 ||
				lot.SourceJobs[0].JobID != 3 || lot.SourceJobs[0].Quantity != 1 {
				t.Fatalf("remaining incoming lot = %+v", lot)
			}
			remainingIncoming = true
		}
		if lot.Kind == Hangar && lot.Quantity > 0 {
			t.Fatalf("physical supply remained unexpectedly: %+v", lot)
		}
	}
	if !remainingIncoming {
		t.Fatalf("remaining incoming lot missing: %+v", remaining)
	}
}

func TestNetSupplyUnrefinedSwitchOffLeavesRawAlone(t *testing.T) {
	recipe := NetRecipe{Recipe: Recipe{ProductID: 16667, Output: 200}}
	stock := []StockLot{
		{LotID: 7, OwnerKind: "character", OwnerID: 1, SiteID: 20, HangarID: 1, TypeID: 29661, Quantity: 5},
	}
	incoming := []ProductionLot{
		{JobID: 3, Lot: Lot{TypeID: 29661, LocationID: 10, Kind: Production, Quantity: 1}},
	}
	settings := ReprocessingSettings{ScrapYield: .55, UnrefinedReactions: false}
	converted, err := ConvertSupply(stock, incoming, scrapNeoCatalog(1), settings)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, remaining, err := NetSupply(
		[]Ingredient{{16667, 240}, {16646, 500}}, []NetRecipe{recipe}, converted.Lots, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if product := netRow(t, rows, 16667); product.Remaining != 240 || product.Stock != 0 || product.InProduction != 0 {
		t.Fatalf("product with conversion off = %+v", product)
	}
	if byproduct := netRow(t, rows, 16646); byproduct.Remaining != 500 || byproduct.Stock != 0 || byproduct.InProduction != 0 {
		t.Fatalf("byproduct with conversion off = %+v", byproduct)
	}
	var rawPhysical, rawIncoming int64
	for _, lot := range remaining {
		if lot.TypeID != 29661 || lot.Converted {
			t.Fatalf("switch-off changed raw supply: %+v", remaining)
		}
		if lot.Kind == Hangar {
			rawPhysical += lot.Quantity
			if lot.OwnerID != 1 || len(lot.SourceLots) != 1 || lot.SourceLots[0].LotID != 7 {
				t.Fatalf("raw physical provenance = %+v", lot)
			}
		} else if lot.Kind == Production {
			rawIncoming += lot.Quantity
			if len(lot.SourceJobs) != 1 || lot.SourceJobs[0].JobID != 3 {
				t.Fatalf("raw incoming provenance = %+v", lot)
			}
		}
	}
	if rawPhysical != 5 || rawIncoming != 1 {
		t.Fatalf("switch-off raw supply = %+v", remaining)
	}
}
