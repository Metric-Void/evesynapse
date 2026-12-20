package pipeline

import (
	"context"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func TestLoadReprocessingCatalogEmbeddedPostgresFixtures(t *testing.T) {
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open isolated test database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	for _, statement := range []string{
		`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
		 (1031,0,'Raw Materials'),(54,1031,'Standard Ores'),(518,54,'Veldspar'),
		 (1032,0,'Gas Clouds Materials'),(2814,1032,'Compressed Gas'),
		 (1034,0,'Reaction Materials'),(500,1034,'Processed Moon Materials'),
		 (1855,1031,'Ice Ores'),(2395,1031,'Moon Ores'),(2397,2395,'Common Moon Asteroids')`,
		`INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES
		 (1230,'Veldspar',518,1),
		 (62406,'Compressed Fullerite-C320',2814,1),
		 (29661,'Unrefined Neo Mercurite',500,1),
		 (16262,'Clear Icicle',1855,1),
		 (45494,'Cobaltite',2397,1),
		 (99999,'Nonmarket Fixture',0,1)`,
		`ALTER TABLE sde_types ALTER COLUMN market_group_id DROP NOT NULL`,
		`INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES (99998,'Nullable Market Fixture',NULL,1)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES
		 (1230,100),(62406,1),(29661,1),(16262,1),(45494,100)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
		 (1230,34,400),
		 (62406,30377,1),
		 (29661,16646,173),(29661,16667,73),
		 (16262,16274,414),
		 (45494,16640,40)`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("seed isolated SDE fixture: %v", err)
		}
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	catalog, err := LoadReprocessingCatalog(ctx, tx, []int64{
		1230, 62406, 29661, 16262, 45494, 99999, 99998,
	})
	if err != nil {
		t.Fatalf("load catalog from real schema: %v", err)
	}
	for _, tc := range []struct {
		id       int64
		category ReprocessingCategory
		portion  int64
		outputs  []Ingredient
	}{
		{1230, ReprocessingOre, 100, []Ingredient{{34, 400}}},
		{62406, ReprocessingGas, 1, []Ingredient{{30377, 1}}},
		{29661, ReprocessingScrap, 1, []Ingredient{{16646, 173}, {16667, 73}}},
		{16262, ReprocessingIce, 1, []Ingredient{{16274, 414}}},
		{45494, ReprocessingMoon, 100, []Ingredient{{16640, 40}}},
	} {
		rule, ok := catalog[tc.id]
		if !ok || rule.Invalid != "" || rule.Category != tc.category ||
			rule.PortionSize != tc.portion || !reflect.DeepEqual(rule.Outputs, tc.outputs) {
			t.Fatalf("catalog[%d] = %+v, ok=%v", tc.id, rule, ok)
		}
	}
	if _, ok := catalog[99999]; ok {
		t.Fatal("nonmarket type with zero market group became eligible")
	}
	if _, ok := catalog[99998]; ok {
		t.Fatal("nonmarket type with NULL market group became eligible")
	}

	base := ReprocessingSettings{
		OreYield: .9, ScrapYield: .55,
		Ores: true, CompressedGas: true, Ice: true, UnrefinedReactions: true, MoonOres: true,
	}
	lots := []StockLot{
		{LotID: 1, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 1230, Quantity: 100},
		{LotID: 2, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 62406, Quantity: 100},
		{LotID: 3, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 29661, Quantity: 1},
		{LotID: 4, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 16262, Quantity: 1},
		{LotID: 5, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 45494, Quantity: 100},
		{LotID: 6, OwnerKind: "character", OwnerID: 1, SiteID: 10, HangarID: 1, TypeID: 99999, Quantity: 5},
	}
	switchCases := []struct {
		name       string
		disable    func(*ReprocessingSettings)
		rawType    int64
		rawQty     int64
		outputType int64
		outputQty  int64
	}{
		{"ore", func(s *ReprocessingSettings) { s.Ores = false }, 1230, 100, 34, 360},
		{"gas", func(s *ReprocessingSettings) { s.CompressedGas = false }, 62406, 100, 30377, 95},
		{"scrap", func(s *ReprocessingSettings) { s.UnrefinedReactions = false }, 29661, 1, 16667, 40},
		{"ice", func(s *ReprocessingSettings) { s.Ice = false }, 16262, 1, 16274, 372},
		{"moon", func(s *ReprocessingSettings) { s.MoonOres = false }, 45494, 100, 16640, 36},
	}
	all, err := ConvertStock(lots, catalog, base)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range switchCases {
		if testStockTotal(all.Holdings, tc.rawType, false) != 0 ||
			testStockTotal(all.Holdings, tc.outputType, true) != tc.outputQty {
			t.Fatalf("all-on %s holdings = %+v", tc.name, all.Holdings)
		}
	}
	if testStockTotal(all.Holdings, 16646, true) != 95 {
		t.Fatalf("Neo byproduct = %+v", all.Holdings)
	}
	if testStockTotal(all.Holdings, 99999, false) != 5 {
		t.Fatalf("nonmarket raw lot missing = %+v", all.Holdings)
	}
	for _, tc := range switchCases {
		settings := base
		tc.disable(&settings)
		got, err := ConvertStock(lots, catalog, settings)
		if err != nil {
			t.Fatal(err)
		}
		raw := testStockHolding(got.Holdings, tc.rawType, false)
		if len(raw) != 1 || raw[0].Quantity != tc.rawQty ||
			testStockTotal(got.Holdings, tc.outputType, true) != 0 {
			t.Fatalf("%s off retained raw=%+v holdings=%+v", tc.name, raw, got.Holdings)
		}
		if tc.name == "scrap" && testStockTotal(got.Holdings, 16646, true) != 0 {
			t.Fatalf("scrap off kept byproduct: %+v", got.Holdings)
		}
		for _, other := range switchCases {
			if other.name == tc.name {
				continue
			}
			if testStockTotal(got.Holdings, other.outputType, true) != other.outputQty {
				t.Fatalf("%s off changed %s output: %+v", tc.name, other.name, got.Holdings)
			}
		}
	}
}
