package pipeline

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type stockTestRows struct {
	pgx.Rows
	rows [][]any
	next int
}

func newStockTestRows(rows [][]any) *stockTestRows {
	return &stockTestRows{rows: rows, next: -1}
}

func (r *stockTestRows) Close()     {}
func (r *stockTestRows) Err() error { return nil }
func (r *stockTestRows) Next() bool {
	r.next++
	return r.next < len(r.rows)
}
func (r *stockTestRows) Scan(dest ...any) error {
	if r.next < 0 || r.next >= len(r.rows) {
		return fmt.Errorf("scan without current row")
	}
	row := r.rows[r.next]
	if len(dest) != len(row) {
		return fmt.Errorf("scan columns %d != %d", len(dest), len(row))
	}
	for i, target := range dest {
		out, ok := target.(*int64)
		if !ok {
			return fmt.Errorf("unsupported scan destination %T", target)
		}
		value, ok := row[i].(int64)
		if !ok {
			small, smallOK := row[i].(int)
			if !smallOK {
				return fmt.Errorf("column %d is not int64", i)
			}
			value = int64(small)
		}
		*out = value
	}
	return nil
}

type stockTestData struct {
	groups [][]any
	types  [][]any
	repro  [][]any
}

type stockTestTx struct {
	pgx.Tx
	data    *stockTestData
	queries map[string]int
}

func (tx *stockTestTx) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(sql, "FROM sde_market_groups"):
		tx.queries["groups"]++
		return newStockTestRows(tx.data.groups), nil
	case strings.Contains(sql, "FROM sde_types t"):
		tx.queries["types"]++
		return newStockTestRows(tx.data.types), nil
	case strings.Contains(sql, "FROM sde_reprocessing"):
		tx.queries["repro"]++
		return newStockTestRows(tx.data.repro), nil
	default:
		return nil, fmt.Errorf("unexpected stock query: %s", sql)
	}
}

func stockTestCatalog() stockTestData {
	return stockTestData{
		groups: [][]any{
			{int64(1031), int64(0)}, {int64(54), int64(1031)},
			{int64(518), int64(54)}, {int64(1855), int64(1031)}, {int64(2395), int64(1031)},
			{int64(2397), int64(2395)}, {int64(2814), int64(1032)}, {int64(1032), int64(0)},
			{int64(500), int64(1034)}, {int64(1034), int64(0)},
		},
		types: [][]any{
			{1230, int64(1), int64(518), int64(100)},
			{16262, int64(1), int64(1855), int64(1)},
			{45494, int64(1), int64(2397), int64(100)},
			{62406, int64(1), int64(2814), int64(1)},
			{29659, int64(1), int64(500), int64(1)},
			{29661, int64(1), int64(500), int64(1)},
			{16667, int64(1), int64(500), int64(1)}, // normal product: no reprocessing rows
			{99999, int64(0), int64(518), int64(100)},
			{88888, int64(1), int64(500), int64(0)},
			{77777, int64(1), int64(518), int64(100)},
		},
		repro: [][]any{
			{1230, int64(34), int64(400)},
			{16262, int64(16274), int64(414)},
			{45494, int64(16640), int64(40)},
			{62406, int64(30377), int64(1)},
			{29659, int64(17769), int64(73)},
			{29661, int64(16646), int64(173)},
			{29661, int64(16667), int64(73)},
			{88888, int64(34), int64(400)},
			{77777, int64(34), int64(0)},
		},
	}
}

func TestLoadReprocessingCatalogBatchedAndClassified(t *testing.T) {
	data := stockTestCatalog()
	tx := &stockTestTx{data: &data, queries: make(map[string]int)}
	catalog, err := LoadReprocessingCatalog(context.Background(), tx, []int64{
		29659, 1230, 29661, 1230, 16262, 45494, 62406, 16667, 99999, 88888, 77777,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tx.queries["groups"] != 1 || tx.queries["types"] != 1 || tx.queries["repro"] != 1 {
		t.Fatalf("loader did not batch: %+v", tx.queries)
	}
	wantCategories := map[int64]ReprocessingCategory{
		1230: ReprocessingOre, 16262: ReprocessingIce, 45494: ReprocessingMoon,
		62406: ReprocessingGas, 29661: ReprocessingScrap, 29659: ReprocessingScrap,
	}
	for id, category := range wantCategories {
		rule, ok := catalog[id]
		if !ok || rule.Category != category || rule.Invalid != "" {
			t.Fatalf("catalog[%d] = %+v, ok=%v", id, rule, ok)
		}
	}
	if rule := catalog[1230]; rule.PortionSize != 100 || !reflect.DeepEqual(rule.Outputs, []Ingredient{{34, 400}}) {
		t.Fatalf("Veldspar rule = %+v", rule)
	}
	if rule := catalog[29661]; rule.PortionSize != 1 ||
		!reflect.DeepEqual(rule.Outputs, []Ingredient{{16646, 173}, {16667, 73}}) {
		t.Fatalf("Unrefined Neo rule = %+v", rule)
	}
	if rule := catalog[29659]; !reflect.DeepEqual(rule.Outputs, []Ingredient{{17769, 73}}) {
		t.Fatalf("single-output rule = %+v", rule)
	}
	if _, ok := catalog[16667]; ok {
		t.Fatal("normal product without reprocessing rows became eligible")
	}
	if _, ok := catalog[99999]; ok {
		t.Fatal("unpublished type became eligible")
	}
	if rule := catalog[88888]; !strings.Contains(rule.Invalid, "portion") {
		t.Fatalf("missing portion invalid = %+v", rule)
	}
	if rule := catalog[77777]; !strings.Contains(rule.Invalid, "invalid reprocessing output") {
		t.Fatalf("zero output invalid = %+v", rule)
	}

	emptyTx := &stockTestTx{data: &data, queries: make(map[string]int)}
	empty, err := LoadReprocessingCatalog(context.Background(), emptyTx, nil)
	if err != nil || len(empty) != 0 || len(emptyTx.queries) != 0 {
		t.Fatalf("empty load = %+v, %v, queries=%+v", empty, err, emptyTx.queries)
	}
	if _, err := LoadReprocessingCatalog(context.Background(), emptyTx, []int64{0}); err == nil {
		t.Fatal("invalid type ID accepted")
	}
}

func TestClassifyStockMarketGroupUsesVisitedSetWithoutDepthCap(t *testing.T) {
	parents := make(map[int64]int64)
	// A 64-level chain reaches the standard-ore family beyond any fixed cap.
	parents[1000] = reprocessingGroupOres
	for id := int64(1001); id <= 1064; id++ {
		parents[id] = id - 1
	}
	if got := classifyStockMarketGroup(1064, parents); got != ReprocessingOre {
		t.Fatalf("deep ancestry = %q, want %q", got, ReprocessingOre)
	}
	parents[2001] = 2002
	parents[2002] = 2001
	if got := classifyStockMarketGroup(2001, parents); got != "" {
		t.Fatalf("cyclic ancestry = %q, want no category", got)
	}
}

func stockVeldsparRule() ReprocessingRule {
	return ReprocessingRule{
		TypeID: 1230, Category: ReprocessingOre, PortionSize: 100,
		Outputs: []Ingredient{{34, 400}},
	}
}

func testStockTotal(holdings []StockHolding, typeID int64, converted bool) int64 {
	var total int64
	for _, holding := range holdings {
		if holding.TypeID == typeID && holding.Converted == converted {
			total += holding.Quantity
		}
	}
	return total
}

func testStockHolding(holdings []StockHolding, typeID int64, converted bool) []StockHolding {
	var out []StockHolding
	for _, holding := range holdings {
		if holding.TypeID == typeID && holding.Converted == converted {
			out = append(out, holding)
		}
	}
	return out
}

func TestConvertStockVeldsparRemainderAndSites(t *testing.T) {
	catalog := ReprocessingCatalog{1230: stockVeldsparRule()}
	settings := ReprocessingSettings{OreYield: .9, Ores: true}
	lot := StockLot{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 2, TypeID: 1230, Quantity: 250}
	result, err := ConvertStock([]StockLot{lot}, catalog, settings)
	if err != nil {
		t.Fatal(err)
	}
	if got := testStockTotal(result.Holdings, 34, true); got != 720 {
		t.Fatalf("Tritanium = %d, want 720", got)
	}
	raw := testStockHolding(result.Holdings, 1230, false)
	if len(raw) != 1 || raw[0].Quantity != 50 || raw[0].SiteID != 10 || raw[0].HangarID != 2 ||
		!reflect.DeepEqual(raw[0].SourceLots, []StockConversionSource{{LotID: 1, Quantity: 50}}) {
		t.Fatalf("raw remainder = %+v", raw)
	}
	converted := testStockHolding(result.Holdings, 34, true)
	if len(converted) != 1 || converted[0].Category != ReprocessingOre ||
		converted[0].SiteID != 10 || converted[0].HangarID != 2 ||
		!reflect.DeepEqual(converted[0].SourceLots, []StockConversionSource{{LotID: 1, Quantity: 200}}) {
		t.Fatalf("converted trace = %+v", converted)
	}
	if len(result.Records) != 1 {
		t.Fatalf("records = %+v", result.Records)
	}
	record := result.Records[0]
	if !record.Converted || record.Portions != 2 || record.Remainder != 50 ||
		record.YieldNumerator != 9 || record.YieldDenominator != 10 ||
		!reflect.DeepEqual(record.Outputs, []Ingredient{{34, 720}}) {
		t.Fatalf("record = %+v", record)
	}

	// Two sites holding 50 each never combine into one complete portion.
	siteA := lot
	siteA.LotID = 2
	siteA.SiteID = 10
	siteA.Quantity = 50
	siteB := lot
	siteB.LotID = 3
	siteB.SiteID = 11
	siteB.Quantity = 50
	result, err = ConvertStock([]StockLot{siteA, siteB}, catalog, settings)
	if err != nil {
		t.Fatal(err)
	}
	if testStockTotal(result.Holdings, 34, true) != 0 || testStockTotal(result.Holdings, 1230, false) != 100 {
		t.Fatalf("split-site holdings = %+v", result.Holdings)
	}
	for _, record := range result.Records {
		if record.Converted || record.Reason != "no complete portions" || record.Portions != 0 || record.Remainder != 50 {
			t.Fatalf("split-site record = %+v", record)
		}
	}
}

func TestConvertStockTracesMultipleLotsAndGroupsByLocation(t *testing.T) {
	catalog := ReprocessingCatalog{1230: stockVeldsparRule()}
	settings := ReprocessingSettings{OreYield: .9, Ores: true}
	lots := []StockLot{
		{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 2, TypeID: 1230, Quantity: 150},
		{LotID: 2, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 2, TypeID: 1230, Quantity: 100},
	}
	result, err := ConvertStock(lots, catalog, settings)
	if err != nil {
		t.Fatal(err)
	}
	tritanium := testStockHolding(result.Holdings, 34, true)
	if len(tritanium) != 1 || tritanium[0].Quantity != 720 ||
		!reflect.DeepEqual(tritanium[0].SourceLots, []StockConversionSource{
			{LotID: 1, Quantity: 150}, {LotID: 2, Quantity: 50},
		}) {
		t.Fatalf("multi-lot converted trace = %+v", tritanium)
	}
	raw := testStockHolding(result.Holdings, 1230, false)
	if len(raw) != 1 || raw[0].Quantity != 50 ||
		!reflect.DeepEqual(raw[0].SourceLots, []StockConversionSource{{LotID: 2, Quantity: 50}}) {
		t.Fatalf("multi-lot raw trace = %+v", raw)
	}

	// Same owner/site/type but different selected hangars or divisions must
	// not combine their partial portions.
	for _, tc := range []struct {
		name string
		a, b StockLot
	}{
		{"hangar", StockLot{LotID: 3, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 2, TypeID: 1230, Quantity: 50},
			StockLot{LotID: 4, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 3, TypeID: 1230, Quantity: 50}},
		{"division", StockLot{LotID: 5, OwnerKind: "corporation", OwnerID: 9, SiteID: 10, DivisionID: 1, TypeID: 1230, Quantity: 50},
			StockLot{LotID: 6, OwnerKind: "corporation", OwnerID: 9, SiteID: 10, DivisionID: 2, TypeID: 1230, Quantity: 50}},
	} {
		got, err := ConvertStock([]StockLot{tc.a, tc.b}, catalog, settings)
		if err != nil {
			t.Fatal(err)
		}
		if testStockTotal(got.Holdings, 34, true) != 0 || testStockTotal(got.Holdings, 1230, false) != 100 {
			t.Fatalf("%s split combined: %+v", tc.name, got.Holdings)
		}
	}
}

func TestConvertStockIndependentCategorySwitches(t *testing.T) {
	catalog := ReprocessingCatalog{
		1230:  stockVeldsparRule(),
		16262: {TypeID: 16262, Category: ReprocessingIce, PortionSize: 1, Outputs: []Ingredient{{16274, 414}}},
		45494: {TypeID: 45494, Category: ReprocessingMoon, PortionSize: 100, Outputs: []Ingredient{{16640, 40}}},
		29661: {TypeID: 29661, Category: ReprocessingScrap, PortionSize: 1, Outputs: []Ingredient{{16646, 173}, {16667, 73}}},
		62406: {TypeID: 62406, Category: ReprocessingGas, PortionSize: 1, Outputs: []Ingredient{{30377, 1}}},
	}
	base := ReprocessingSettings{
		OreYield: .9, ScrapYield: .55,
		Ores: true, Ice: true, MoonOres: true, UnrefinedReactions: true, CompressedGas: true,
	}
	allLots := []StockLot{
		{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 1230, Quantity: 100},
		{LotID: 2, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 16262, Quantity: 1},
		{LotID: 3, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 45494, Quantity: 100},
		{LotID: 4, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 29661, Quantity: 1},
		{LotID: 5, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 62406, Quantity: 100},
	}
	type categoryCase struct {
		name       string
		disable    func(*ReprocessingSettings)
		rawLotID   int64
		rawType    int64
		rawQty     int64
		outputType int64
		outputQty  int64
	}
	cases := []categoryCase{
		{"ore", func(s *ReprocessingSettings) { s.Ores = false }, 1, 1230, 100, 34, 360},
		{"ice", func(s *ReprocessingSettings) { s.Ice = false }, 2, 16262, 1, 16274, 372},
		{"moon", func(s *ReprocessingSettings) { s.MoonOres = false }, 3, 45494, 100, 16640, 36},
		{"scrap", func(s *ReprocessingSettings) { s.UnrefinedReactions = false }, 4, 29661, 1, 16667, 40},
		{"gas", func(s *ReprocessingSettings) { s.CompressedGas = false }, 5, 62406, 100, 30377, 95},
	}
	// All switches on: each family uses its own rate; gas is always 95%.
	result, err := ConvertStock(allLots, catalog, base)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if got := testStockTotal(result.Holdings, tc.rawType, false); got != 0 {
			t.Fatalf("%s left raw %d with switch on", tc.name, got)
		}
		if got := testStockTotal(result.Holdings, tc.outputType, true); got != tc.outputQty {
			t.Fatalf("%s output = %d, want %d", tc.name, got, tc.outputQty)
		}
	}
	if got := testStockTotal(result.Holdings, 16646, true); got != 95 {
		t.Fatalf("scrap byproduct = %d, want 95", got)
	}

	for _, tc := range cases {
		settings := base
		tc.disable(&settings)
		got, err := ConvertStock(allLots, catalog, settings)
		if err != nil {
			t.Fatal(err)
		}
		if raw := testStockHolding(got.Holdings, tc.rawType, false); len(raw) != 1 ||
			raw[0].Quantity != tc.rawQty ||
			!reflect.DeepEqual(raw[0].SourceLots, []StockConversionSource{{LotID: tc.rawLotID, Quantity: tc.rawQty}}) {
			t.Fatalf("%s disabled raw = %+v", tc.name, raw)
		}
		if testStockTotal(got.Holdings, tc.outputType, true) != 0 {
			t.Fatalf("%s converted while disabled", tc.name)
		}
		for _, other := range cases {
			if other.name == tc.name {
				continue
			}
			if testStockTotal(got.Holdings, other.outputType, true) != other.outputQty {
				t.Fatalf("%s disable changed %s output: %+v", tc.name, other.name, got.Holdings)
			}
		}
		foundDisabled := false
		for _, record := range got.Records {
			if record.InputTypeID == tc.rawType && !record.Converted && record.Reason == "switch disabled" {
				foundDisabled = true
			}
		}
		if !foundDisabled {
			t.Fatalf("%s disabled record missing: %+v", tc.name, got.Records)
		}
	}
}

func TestConvertStockOnePassRetainsInvalidAndZeroYields(t *testing.T) {
	// Input type 100 converts to 101; 101 is also eligible, but the converted
	// output must not be converted again in the same pass.
	catalog := ReprocessingCatalog{
		100: {TypeID: 100, Category: ReprocessingOre, PortionSize: 1, Outputs: []Ingredient{{101, 2}}},
		101: {TypeID: 101, Category: ReprocessingOre, PortionSize: 1, Outputs: []Ingredient{{102, 2}}},
	}
	settings := ReprocessingSettings{OreYield: .5, Ores: true}
	lots := []StockLot{
		{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 100, Quantity: 2},
		{LotID: 2, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 101, Quantity: 2},
	}
	result, err := ConvertStock(lots, catalog, settings)
	if err != nil {
		t.Fatal(err)
	}
	if got := testStockTotal(result.Holdings, 101, true); got != 2 {
		t.Fatalf("converted output 101 = %d, want 2 (not re-converted)", got)
	}
	if got := testStockTotal(result.Holdings, 102, true); got != 2 {
		t.Fatalf("own input 101 output 102 = %d, want 2", got)
	}

	// Invalid rule, invalid/zero yield and a positive yield that rounds every
	// output to zero must retain the raw stock rather than destroy it.
	veldspar := StockLot{LotID: 7, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 1230, Quantity: 100}
	invalidRule := ReprocessingCatalog{1230: {
		TypeID: 1230, Category: ReprocessingOre, PortionSize: 0, Outputs: []Ingredient{{34, 400}},
	}}
	got, err := ConvertStock([]StockLot{veldspar}, invalidRule, ReprocessingSettings{OreYield: .9, Ores: true})
	if err != nil {
		t.Fatal(err)
	}
	if testStockTotal(got.Holdings, 1230, false) != 100 || testStockTotal(got.Holdings, 34, true) != 0 ||
		len(got.Records) != 1 || !strings.Contains(got.Records[0].Reason, "invalid conversion data") {
		t.Fatalf("invalid rule result = %+v", got)
	}

	for _, yield := range []float64{0, math.NaN(), -.1, 1.1} {
		got, err := ConvertStock([]StockLot{veldspar}, ReprocessingCatalog{1230: stockVeldsparRule()},
			ReprocessingSettings{OreYield: yield, Ores: true})
		if err != nil {
			t.Fatal(err)
		}
		if testStockTotal(got.Holdings, 1230, false) != 100 || testStockTotal(got.Holdings, 34, true) != 0 {
			t.Fatalf("yield %v result = %+v", yield, got)
		}
		if len(got.Records) != 1 || got.Records[0].Converted {
			t.Fatalf("yield %v record = %+v", yield, got.Records)
		}
		if yield == 0 && got.Records[0].Reason != "zero yield" {
			t.Fatalf("zero yield reason = %q", got.Records[0].Reason)
		}
		if yield != 0 && got.Records[0].Reason != "invalid yield" {
			t.Fatalf("invalid yield %v reason = %q", yield, got.Records[0].Reason)
		}
	}

	roundsToZero := ReprocessingCatalog{1230: {
		TypeID: 1230, Category: ReprocessingOre, PortionSize: 1, Outputs: []Ingredient{{34, 1}},
	}}
	got, err = ConvertStock([]StockLot{{LotID: 8, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 1230, Quantity: 1}},
		roundsToZero, ReprocessingSettings{OreYield: .5, Ores: true})
	if err != nil {
		t.Fatal(err)
	}
	if testStockTotal(got.Holdings, 1230, false) != 1 || testStockTotal(got.Holdings, 34, true) != 0 ||
		len(got.Records) != 1 || got.Records[0].Converted || got.Records[0].Reason != "no yielded output" {
		t.Fatalf("rounded-to-zero result = %+v", got)
	}

	// Basic input validation.
	if _, err := ConvertStock([]StockLot{{LotID: 1, OwnerID: 1, SiteID: 1, TypeID: 1230, Quantity: -1}},
		ReprocessingCatalog{}, ReprocessingSettings{}); err == nil {
		t.Fatal("negative stock quantity accepted")
	}
}
