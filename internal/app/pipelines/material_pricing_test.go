package pipelines

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func materialPricingTestDefaultSettings(rule pipeline.MaterialRule) pipeline.MaterialSettings {
	return pipeline.MaterialSettings{
		Default:    rule,
		Overrides:  map[int64]pipeline.MaterialRule{},
		Compressed: map[int64]int64{},
	}
}

func TestMaterialPricingUnitAppliesPercentAndCourier(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	buyTime := now.Add(-3 * time.Hour)
	sellTime := now.Add(-time.Hour)
	pricing := &materialPricing{
		settings: materialPricingTestDefaultSettings(
			pipeline.MaterialRule{Source: "buy", Percent: 105, Courier: true}),
		buy:     map[int64]scienceQuote{300: {price: 100, updated: buyTime}},
		sell:    map[int64]scienceQuote{300: {price: 150, updated: sellTime}},
		volumes: map[int64]float64{300: 2},
		rates:   map[int64]courierRate{123: {isk: 500, m3: 100, percent: 2}},
	}
	b := pricing.unit(300, 123)
	if b.Issue != "" || b.Unit != 118 || b.Total != 118 || b.Quantity != 1 {
		t.Fatalf("buy/courier unit = %+v, want 118", b)
	}
	if b.Source != "Jita IV-4 best buy × 105% + courier" {
		t.Fatalf("source = %q", b.Source)
	}
	// The courier sell quote is newer than the buy base; report the oldest
	// input rather than overstating freshness.
	if !b.Updated.Equal(buyTime) {
		t.Fatalf("updated = %s, want oldest buy time %s", b.Updated, buyTime)
	}

	off := *pricing
	off.settings.Default.Courier = false
	if b := off.unit(300, 123); b.Issue != "" || b.Unit != 105 ||
		b.Source != "Jita IV-4 best buy × 105%" {
		t.Fatalf("courier-off unit = %+v, want 105", b)
	}

	// Only nonzero courier terms require their inputs: a zero ISK term does
	// not require a volume, and a zero percentage does not require sell data.
	noIsk := &materialPricing{
		settings: materialPricingTestDefaultSettings(
			pipeline.MaterialRule{Source: "buy", Percent: 100, Courier: true}),
		buy:   map[int64]scienceQuote{300: {price: 100}},
		sell:  map[int64]scienceQuote{300: {price: 150}},
		rates: map[int64]courierRate{123: {percent: 2}},
	}
	if b := noIsk.unit(300, 123); b.Issue != "" || b.Unit != 103 {
		t.Fatalf("courier percent without volume = %+v, want 103", b)
	}
	zeroRates := &materialPricing{
		settings: materialPricingTestDefaultSettings(
			pipeline.MaterialRule{Source: "sell", Percent: 100, Courier: true}),
		sell:  map[int64]scienceQuote{300: {price: 100}},
		rates: map[int64]courierRate{123: {}},
	}
	if b := zeroRates.unit(300, 123); b.Issue != "" || b.Unit != 100 {
		t.Fatalf("zero courier rates = %+v, want 100", b)
	}
	zeroPercent := &materialPricing{
		settings: materialPricingTestDefaultSettings(
			pipeline.MaterialRule{Source: "sell", Percent: 0}),
		sell: map[int64]scienceQuote{},
	}
	if b := zeroPercent.unit(300, 123); b.Issue != "" || b.Unit != 0 || b.Total != 0 {
		t.Fatalf("zero percentage without quote = %+v, want known zero", b)
	}
}

func TestMaterialPricingBatchExposesBaseAndCourierComponents(t *testing.T) {
	t.Run("buy 105% with courier included", func(t *testing.T) {
		pricing := &materialPricing{
			settings: materialPricingTestDefaultSettings(
				pipeline.MaterialRule{Source: "buy", Percent: 105, Courier: true}),
			buy:     map[int64]scienceQuote{300: {price: 100}},
			sell:    map[int64]scienceQuote{300: {price: 150}},
			volumes: map[int64]float64{300: 2},
			rates:   map[int64]courierRate{123: {isk: 500, m3: 100, percent: 2}},
		}
		b := pricing.batch(300, 123, 3)
		if b.Issue != "" || b.Quantity != 3 ||
			b.BaseUnit != 105 || b.CourierUnit != 13 || !b.CourierIncluded ||
			b.Unit != 118 || b.Total != 354 {
			t.Fatalf("buy 105%% courier batch = %+v", b)
		}
	})

	t.Run("fixed price", func(t *testing.T) {
		pricing := &materialPricing{
			settings: materialPricingTestDefaultSettings(
				pipeline.MaterialRule{Source: "fixed", Fixed: 200, Percent: 50}),
		}
		b := pricing.batch(300, 123, 2)
		if b.Issue != "" || b.BaseUnit != 100 || b.CourierUnit != 0 ||
			b.CourierIncluded || b.Unit != 100 || b.Total != 200 {
			t.Fatalf("fixed batch = %+v", b)
		}
	})

	t.Run("courier off", func(t *testing.T) {
		pricing := &materialPricing{
			settings: materialPricingTestDefaultSettings(
				pipeline.MaterialRule{Source: "buy", Percent: 105, Courier: false}),
			buy:     map[int64]scienceQuote{300: {price: 100}},
			sell:    map[int64]scienceQuote{300: {price: 150}},
			volumes: map[int64]float64{300: 2},
			rates:   map[int64]courierRate{123: {isk: 500, m3: 100, percent: 2}},
		}
		b := pricing.batch(300, 123, 2)
		if b.Issue != "" || b.BaseUnit != 105 || b.CourierUnit != 0 ||
			b.CourierIncluded || b.Unit != 105 || b.Total != 210 {
			t.Fatalf("courier off batch = %+v", b)
		}
	})

	t.Run("courier enabled with zero rates", func(t *testing.T) {
		pricing := &materialPricing{
			settings: materialPricingTestDefaultSettings(
				pipeline.MaterialRule{Source: "sell", Percent: 100, Courier: true}),
			sell:  map[int64]scienceQuote{300: {price: 100}},
			rates: map[int64]courierRate{123: {}},
		}
		b := pricing.batch(300, 123, 2)
		if b.Issue != "" || b.BaseUnit != 100 || b.CourierUnit != 0 ||
			!b.CourierIncluded || b.Unit != 100 || b.Total != 200 {
			t.Fatalf("zero courier rate batch = %+v", b)
		}
	})
}

func TestMaterialPricingFixedAndEstimatedSources(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	fixed := &materialPricing{
		settings: materialPricingTestDefaultSettings(
			pipeline.MaterialRule{Source: "fixed", Fixed: 50, Percent: 100}),
		buy: map[int64]scienceQuote{}, sell: map[int64]scienceQuote{},
	}
	if b := fixed.unit(300, 123); b.Issue != "" || b.Unit != 50 || b.Total != 50 || b.Source != "Fixed Price" {
		t.Fatalf("fixed price unit = %+v, want 50", b)
	}
	// Zero fixed is an explicit known zero price, not missing data.
	fixed.settings.Default.Fixed = 0
	if b := fixed.unit(300, 123); b.Issue != "" || b.Unit != 0 || b.Total != 0 {
		t.Fatalf("zero fixed price unit = %+v, want known zero", b)
	}

	effective := now.Add(-2 * time.Hour)
	sellTime := now.Add(-time.Hour)
	estimated := &materialPricing{
		settings: materialPricingTestDefaultSettings(
			pipeline.MaterialRule{Source: "estimated", Percent: 110}),
		sell: map[int64]scienceQuote{300: {price: 200, updated: sellTime}},
		estimated: map[int64]forgeQuote{
			300: {Mark: 77, HasMark: true, Fresh: true, Effective: effective},
		},
	}
	if b := estimated.unit(300, 123); b.Issue != "" || b.Unit != 84.7 ||
		b.Source != "The Forge Mark × 110%" || !b.Updated.Equal(effective) {
		t.Fatalf("estimated unit = %+v", b)
	}
	// Courier on an estimated base still uses Jita Sell and reports the
	// oldest timestamp among both quotes.
	estimated.settings.Default.Percent = 100
	estimated.settings.Default.Courier = true
	estimated.rates = map[int64]courierRate{123: {percent: 10}}
	b := estimated.unit(300, 123)
	if b.Issue != "" || b.Unit != 97 || b.Source != "The Forge Mark + courier" ||
		!b.Updated.Equal(effective) {
		t.Fatalf("estimated/courier unit = %+v, want 97 and oldest timestamp", b)
	}
}

func TestMaterialPricingMissingAndInvalidIssues(t *testing.T) {
	validSettings := func(rule pipeline.MaterialRule) pipeline.MaterialSettings {
		return materialPricingTestDefaultSettings(rule)
	}
	cases := []struct {
		name     string
		pricing  *materialPricing
		typeID   int64
		siteID   int64
		quantity int64
		batch    bool
		want     string
	}{
		{
			name: "missing sell quote",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "sell", Percent: 100}),
				sell:     map[int64]scienceQuote{},
			},
			typeID: 300, siteID: 123, want: "missing Jita IV-4 best sell quote",
		},
		{
			name: "zero sell quote",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "sell", Percent: 100}),
				sell:     map[int64]scienceQuote{300: {price: 0}},
			},
			typeID: 300, siteID: 123, want: "missing Jita IV-4 best sell quote",
		},
		{
			name: "missing buy quote",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "buy", Percent: 100}),
				buy:      map[int64]scienceQuote{},
			},
			typeID: 300, siteID: 123, want: "missing Jita IV-4 best buy quote",
		},
		{
			name: "missing forge mark",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "estimated", Percent: 100}),
			},
			typeID: 300, siteID: 123, want: "missing The Forge Mark quote",
		},
		{
			name: "stale forge mark",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "estimated", Percent: 100}),
				estimated: map[int64]forgeQuote{
					300: {Mark: 10, HasMark: true, Fresh: false},
				},
			},
			typeID: 300, siteID: 123, want: "stale The Forge Mark quote",
		},
		{
			name: "missing destination rates",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "fixed", Fixed: 10, Percent: 100, Courier: true}),
			},
			typeID: 300, siteID: 123, want: "missing or invalid destination courier rates",
		},
		{
			name: "missing courier volume",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "fixed", Fixed: 10, Percent: 100, Courier: true}),
				rates:    map[int64]courierRate{123: {isk: 500, m3: 100}},
			},
			typeID: 300, siteID: 123, want: "missing material volume for courier",
		},
		{
			name: "missing courier sell quote",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "fixed", Fixed: 10, Percent: 100, Courier: true}),
				rates:    map[int64]courierRate{123: {percent: 2}},
			},
			typeID: 300, siteID: 123, want: "missing Jita IV-4 best sell quote for courier",
		},
		{
			name: "unknown source",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "other", Percent: 100}),
			},
			typeID: 300, siteID: 123, want: "unknown material price source",
		},
		{
			name: "negative percentage",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "fixed", Fixed: 10, Percent: -1}),
			},
			typeID: 300, siteID: 123, want: "invalid material percentage",
		},
		{
			name: "negative fixed price",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "fixed", Fixed: -1, Percent: 100}),
			},
			typeID: 300, siteID: 123, want: "invalid fixed price",
		},
		{
			name: "negative batch quantity",
			pricing: &materialPricing{
				settings: validSettings(pipeline.MaterialRule{Source: "fixed", Fixed: 10, Percent: 100}),
			},
			typeID: 300, siteID: 123, quantity: -1, batch: true, want: "negative material quantity",
		},
		{
			name: "unavailable gas mapping",
			pricing: &materialPricing{
				settings: pipeline.MaterialSettings{
					Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
					Compressed: map[int64]int64{300: -62406},
				},
			},
			typeID: 300, siteID: 123, quantity: 1, batch: true, want: "gas mapping unavailable; review Gas settings",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b materialBatch
			if tc.batch {
				b = tc.pricing.batch(tc.typeID, tc.siteID, tc.quantity)
			} else {
				b = tc.pricing.unit(tc.typeID, tc.siteID)
			}
			if !strings.Contains(b.Issue, tc.want) {
				t.Fatalf("issue = %q, want %q", b.Issue, tc.want)
			}
		})
	}
}

func TestMaterialPricingBatchCompressedGasQuantityTable(t *testing.T) {
	const normalID, compressedID = int64(30377), int64(62406)
	pricing := &materialPricing{
		settings: pipeline.MaterialSettings{
			Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
			Compressed: map[int64]int64{normalID: compressedID},
		},
		sell: map[int64]scienceQuote{compressedID: {price: 10}},
	}
	for _, tc := range []struct{ normal, compressed int64 }{
		{0, 0}, {1, 2}, {10, 11}, {95, 100}, {96, 102},
	} {
		b := pricing.batch(normalID, 123, tc.normal)
		if b.Issue != "" || b.TypeID != compressedID || b.Quantity != tc.compressed ||
			b.Unit != 10 || b.Total != 10*float64(tc.compressed) {
			t.Fatalf("%d normal gas = %+v, want %d compressed", tc.normal, b, tc.compressed)
		}
	}
	if b := pricing.batch(normalID, 123, math.MaxInt64); !strings.Contains(b.Issue, "overflow") {
		t.Fatalf("overflow gas batch = %+v, want overflow issue", b)
	}
	uncompressed := &materialPricing{
		settings: materialPricingTestDefaultSettings(pipeline.MaterialRule{Source: "sell", Percent: 100}),
		sell:     map[int64]scienceQuote{normalID: {price: 5}},
	}
	if b := uncompressed.batch(normalID, 123, 4); b.Issue != "" || b.TypeID != normalID ||
		b.Quantity != 4 || b.Total != 20 {
		t.Fatalf("uncompressed gas batch = %+v", b)
	}
}

func TestMaterialPricingQuoteNeedsOnlySelectedSources(t *testing.T) {
	pricing := &materialPricing{
		settings: pipeline.MaterialSettings{
			Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
			Overrides: map[int64]pipeline.MaterialRule{
				401: {Source: "buy", Percent: 100},
				402: {Source: "estimated", Percent: 100},
				403: {Source: "fixed", Fixed: 0, Percent: 100},
				404: {Source: "buy", Percent: 100, Courier: true},
				405: {Source: "estimated", Percent: 0},
				406: {Source: "fixed", Fixed: 5, Percent: 100, Courier: true},
			},
		},
	}
	sell, buy, estimated := pricing.quoteNeeds(map[int64]bool{
		300: true, 401: true, 402: true, 403: true, 404: true, 405: true, 406: true, 407: true,
	})
	if !equalInt64s(sell, []int64{300, 404, 406, 407}) ||
		!equalInt64s(buy, []int64{401, 404}) ||
		!equalInt64s(estimated, []int64{402}) {
		t.Fatalf("quote needs = sell %v buy %v estimated %v", sell, buy, estimated)
	}
}

func equalInt64s(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestLoadPricedScienceViewUsesEstimatedCourierAndInventionSite(t *testing.T) {
	pool := openPipelinesTestDB(t)
	tx := scienceTestTx(t, pool)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	oldQuote := now.Add(-2 * time.Hour)
	sweep := now.Add(-10 * time.Minute)
	rowUpdated := now.Add(-30 * time.Minute)

	var userID int64
	if err := tx.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
			(1032,0,'Gas Clouds Materials'),(2814,1032,'Compressed Gas')`, nil},
		{`INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES
			(30377,'Fullerite-C320',0,1),(62406,'Compressed Fullerite-C320',2814,1)
			ON CONFLICT DO NOTHING`, nil},
		{`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
			(11400,'Jaguar',0,1),(691,'Rifter Blueprint',0,1),
			(20172,'Datacore A',0,1),(93001,'Component',0,1)
			ON CONFLICT DO NOTHING`, nil},
		{`INSERT INTO sde_compressible_types(type_id,compressed_type_id) VALUES (30377,62406)`, nil},
		{`INSERT INTO sde_type_physics(type_id,volume,portion_size) VALUES
			(20172,0.1,0),(93001,1,0),(30377,0,0),(62406,0,1)
			ON CONFLICT (type_id) DO UPDATE SET volume=EXCLUDED.volume,portion_size=EXCLUDED.portion_size`, nil},
		{`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (62406,30377,1)`, nil},
		{`INSERT INTO market_station_stats
			(location_id,region_id,type_id,best_sell,best_buy,updated_at) VALUES
			(60003760,10000002,20172,1000,900,$1),
			(60003760,10000002,93001,10,9,$1),
			(60003760,10000002,30377,100,90,$1)`, []any{oldQuote}},
		{`INSERT INTO market_item_prices
			(region_id,type_id,buy,sell,mark,raw_best_buy,raw_best_sell,
			 h_sell,h_buy,h_mid,flow_alpha,sell_trust,buy_trust,
			 sell_near_orders,buy_near_orders,daily_volume_14d,confidence,source,updated_at)
			VALUES
			(10000002,20172,700,800,777,700,800,0,0,0,0.5,0.9,0.9,1,1,0,'high','region_microstructure',$1),
			(10000002,62406,40,60,50,40,60,0,0,0,0.5,0.9,0.9,1,1,0,'high','region_microstructure',$1)`,
			[]any{rowUpdated}},
		{`INSERT INTO market_region_sweeps(region_id,swept_at) VALUES(10000002,$1)
			ON CONFLICT (region_id) DO UPDATE SET swept_at=EXCLUDED.swept_at`, []any{sweep}},
		{`INSERT INTO user_industry_facilities
			(id,user_id,name,system_id,hull_type_id,activity,
			 courier_isk,courier_m3,courier_jita_sell_pct)
			VALUES(7001,$1,'Invention Hub',30000142,35825,'manufacturing',500,100,2)`,
			[]any{userID}},
		{`INSERT INTO pipeline_material_settings
			(user_id,revision,default_source,default_fixed,default_percent,default_courier)
			VALUES($1,1,'sell',0,100,false)`, []any{userID}},
		{`INSERT INTO pipeline_material_overrides(user_id,type_id,source,fixed,percent,courier) VALUES
			($1,20172,'estimated',0,100,true),
			($1,62406,'estimated',0,100,false)`, []any{userID}},
		{`INSERT INTO pipeline_gas_choices(user_id,gas_type_id,compressed_type_id)
			VALUES($1,30377,62406)`, []any{userID}},
	} {
		if _, err := tx.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("seed material pricing fixture: %v\n%s", err, statement.sql)
		}
	}

	pricing, err := loadMaterialPricing(ctx, tx, pipeline.Store{Pool: pool}, userID, 7001)
	if err != nil {
		t.Fatalf("load material pricing: %v", err)
	}
	if pricing.settings.Default.Source != "sell" || len(pricing.settings.Overrides) != 2 ||
		pricing.settings.Compressed[30377] != 62406 || pricing.inventionID != 7001 {
		t.Fatalf("loaded pricing settings = %+v", pricing)
	}
	rate := pricing.rates[7001]
	if rate.isk != 500 || rate.m3 != 100 || rate.percent != 2 {
		t.Fatalf("loaded courier rate = %+v", rate)
	}

	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", ProductID: 11400, Root: true,
			Site: pipeline.Site{ID: 888, Name: "Manufacturing Site"},
		}},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 11400, RecipeID: 11401,
			OriginID: 691, Attempts: 2,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 20172, PerAttempt: 2, Quantity: 4, Expected: 2},
			},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 30377, Quantity: 5, DestinationID: 888},
			{ConsumerKey: "target:1", ProductID: 93001, Quantity: 2, DestinationID: 888},
		},
	}
	view, err := loadPricedScienceView(ctx, tx, layout, layout, 1, pricing)
	if err != nil {
		t.Fatalf("load priced science view: %v", err)
	}
	if view.Incomplete || view.unresolved || len(view.T2) != 1 {
		t.Fatalf("priced science view = %+v", view)
	}
	if pricing.sell[20172].price != 1000 || pricing.estimated[20172].Mark != 777 ||
		!pricing.estimated[20172].Fresh || pricing.estimated[62406].Mark != 50 ||
		!pricing.estimated[62406].Fresh {
		t.Fatalf("loaded quotes: sell=%+v estimated=%+v", pricing.sell, pricing.estimated)
	}
	// Estimated 777 + courier: 0.1 m3 * 500/100 = 0.5, plus Jita Sell
	// 1000 * 2% = 20. The sell quote is older, so it controls Updated.
	unit := pricing.unit(20172, pricing.inventionID)
	if unit.Issue != "" || unit.Unit != 797.5 || unit.Source != "The Forge Mark + courier" ||
		!unit.Updated.Equal(oldQuote) {
		t.Fatalf("science material unit = %+v", unit)
	}
	row := view.T2[0]
	if len(row.Inputs) != 1 || row.Inputs[0].UnitPrice != "797.50 ISK" ||
		row.Inputs[0].TotalPrice != "3,190.00 ISK" ||
		row.ExpectedCost != "1,595.00 ISK" {
		t.Fatalf("science row prices = %+v costs %q/%q/%q", row.Inputs, row.ExpectedCost, row.AttemptCost, row.SuggestedCost)
	}
	// The compressed estimate was included in the batched Forge quote read.
	gas := pricing.batch(30377, 888, 5)
	if gas.Issue != "" || gas.TypeID != 62406 || gas.Quantity != 6 ||
		gas.Unit != 50 || gas.Total != 300 || !gas.Updated.Equal(sweep) {
		t.Fatalf("compressed estimated gas batch = %+v", gas)
	}
}
