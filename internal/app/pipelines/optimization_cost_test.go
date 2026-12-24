package pipelines

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

func TestCalculateProfitCostMatchesDisplayedCostSide(t *testing.T) {
	layout := profitTestLayout()
	data := profitTestBaseData()
	view := calculateProfit(layout, data)
	cost, reason := calculateProfitCost(layout, data)
	if reason != "" || esi.FormatISK(cost)+" ISK" != view.Cost {
		t.Fatalf("gross cost = %v reason %q, displayed %q", cost, reason, view.Cost)
	}

	// A missing output sale quote leaves displayed Cost available; the cost
	// evaluator must also remain priced rather than reporting an output gap.
	data.quotes = map[int64]float64{300: 10}
	view = calculateProfit(layout, data)
	cost, reason = calculateProfitCost(layout, data)
	if view.Cost == profitMissing || view.Value != profitMissing ||
		reason != "" || esi.FormatISK(cost)+" ISK" != view.Cost {
		t.Fatalf("missing output quote: cost = %v reason %q, view %+v", cost, reason, view)
	}

	// A missing bought-material quote makes both displayed Cost and the
	// evaluator unavailable with the same concise reason.
	delete(data.quotes, 300)
	view = calculateProfit(layout, data)
	cost, reason = calculateProfitCost(layout, data)
	if view.Cost != profitMissing || cost != 0 || reason == "" {
		t.Fatalf("missing material quote: cost = %v reason %q, view %+v", cost, reason, view)
	}
	for _, part := range []string{"Jita IV-4 best sell quote", "Raw Material (#300)"} {
		if !strings.Contains(reason, part) {
			t.Fatalf("reason %q does not contain %q", reason, part)
		}
	}
}

func parseOptimizationTestCost(t *testing.T, text string) float64 {
	t.Helper()
	var value float64
	if _, err := fmt.Sscanf(strings.TrimSuffix(text, " ISK"), "%f", &value); err != nil {
		t.Fatalf("parse cost %q: %v", text, err)
	}
	return value
}

func TestLoadOptimizationCostPreloadsAlternativeAndNeedsNoDBToEvaluate(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	for _, query := range []string{
		`INSERT INTO user_industry_facilities(id,user_id,name,system_id,hull_type_id,activity,facility_tax_pct)
			VALUES(777,` + fmt.Sprint(userID) + `,'Test Factory',30000142,35825,'manufacturing',1)`,
		`INSERT INTO industry_cost_indices(solar_system_id,activity,cost_index,fetched_at)
			VALUES(30000142,'manufacturing',0.05,now())`,
		`INSERT INTO market_station_stats(location_id,region_id,type_id,best_sell,best_buy,updated_at) VALUES
			(60003760,10000002,92101,100,90,now()),
			(60003760,10000002,93101,20,18,now()),
			(60003760,10000002,95101,10,9,now())`,
		`INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES
			(93101,4,0),(95101,2,0)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed optimization fixture: %v\n%s", err, query)
		}
	}
	site := pipeline.Site{ID: 777, Name: "Test Factory", Cost: 1}
	expanded := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", ProductID: 92101, Root: true, Kind: "blueprint",
				RecipeID: 91101, Runs: 2, Output: 2, Site: site},
			{Key: "intermediate:93101:blueprint:94101", ProductID: 93101, Kind: "blueprint",
				RecipeID: 94101, Runs: 2, Output: 2, Site: site},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "intermediate:93101:blueprint:94101", ProductID: 93101, Quantity: 2},
			{ConsumerKey: "intermediate:93101:blueprint:94101", ProductID: 95101, Quantity: 4, DestinationID: 777},
		},
	}
	// Candidate not supplied in layouts: buying the makeable component.
	buyCandidate := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", ProductID: 92101, Root: true, Kind: "blueprint",
				RecipeID: 91101, Runs: 2, Output: 2, Site: site},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 93101, Quantity: 2, DestinationID: 777},
		},
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	evaluate, names, err := loadOptimizationCost(ctx, tx, userID, pipeline.Store{Pool: pool}, []pipeline.Layout{expanded})
	if err != nil {
		t.Fatalf("load optimization cost: %v", err)
	}
	// The evaluator must be purely in-memory: roll back its loading snapshot
	// before evaluating supplied and alternative candidate layouts.
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	cost, reason := evaluate(expanded)
	if reason != "" || math.Abs(cost-41.2) > 1e-9 {
		t.Fatalf("expanded cost = %v reason %q, want 41.2", cost, reason)
	}
	cost, reason = evaluate(buyCandidate)
	if reason != "" || math.Abs(cost-40.8) > 1e-9 {
		t.Fatalf("buy-alternative cost = %v reason %q, want 40.8", cost, reason)
	}
	if names[92101] != "Finish Root Product" || names[93101] != "Finish Component" || names[95101] != "Finish Raw Material" {
		t.Fatalf("names = %+v", names)
	}
}

func TestLoadOptimizationCostMatchesDisplayedPricingScienceGasAndCourier(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	for _, query := range []string{
		`INSERT INTO sde_market_groups(market_group_id,parent_group_id,name) VALUES
			(1032,0,'Gas Clouds Materials'),(2814,1032,'Compressed Gas')`,
		`INSERT INTO sde_types(type_id,name,market_group_id,published) VALUES
			(30377,'Fullerite-C320',0,1),(62406,'Compressed Fullerite-C320',2814,1)`,
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
			(20172,'Datacore A',0,1)`,
		`INSERT INTO sde_compressible_types(type_id,compressed_type_id) VALUES (30377,62406)`,
		`INSERT INTO sde_type_physics(type_id,volume,portion_size) VALUES
			(20172,0.1,0),(95101,2,0),(30377,0,0),(62406,1,1)
			ON CONFLICT (type_id) DO UPDATE SET volume=EXCLUDED.volume,portion_size=EXCLUDED.portion_size`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (62406,30377,1)`,
		`INSERT INTO market_station_stats(location_id,region_id,type_id,best_sell,best_buy,updated_at) VALUES
			(60003760,10000002,92101,100,90,now()),
			(60003760,10000002,95101,10,9,now()),
			(60003760,10000002,20172,100,90,now()),
			(60003760,10000002,30377,50,45,now()),
			(60003760,10000002,62406,60,55,now())`,
		`INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES (93101,4,0)`,
		`INSERT INTO user_industry_facilities
			(id,user_id,name,system_id,hull_type_id,activity,facility_tax_pct,
			 courier_isk,courier_m3,courier_jita_sell_pct)
			VALUES(777,` + fmt.Sprint(userID) + `,'Test Factory',30000142,35825,'manufacturing',1,500,100,0)`,
		`INSERT INTO industry_cost_indices(solar_system_id,activity,cost_index,fetched_at)
			VALUES(30000142,'manufacturing',0.05,now())`,
		`INSERT INTO pipeline_material_settings
			(user_id,revision,default_source,default_fixed,default_percent,default_courier)
			VALUES(` + fmt.Sprint(userID) + `,1,'sell',0,100,true)`,
		`INSERT INTO pipeline_material_overrides(user_id,type_id,source,fixed,percent,courier)
			VALUES(` + fmt.Sprint(userID) + `,20172,'sell',0,100,false)`,
		`INSERT INTO pipeline_gas_choices(user_id,gas_type_id,compressed_type_id)
			VALUES(` + fmt.Sprint(userID) + `,30377,62406)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed optimization pricing fixture: %v\n%s", err, query)
		}
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", ProductID: 92101, Root: true, Kind: "blueprint",
			RecipeID: 91101, Runs: 1, Output: 1,
			Site: pipeline.Site{ID: 777, Name: "Test Factory", Cost: 1},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 95101, Quantity: 2, DestinationID: 777},
			{ConsumerKey: "target:1", ProductID: 30377, Quantity: 3, DestinationID: 777},
		},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 92101, RecipeID: 91101,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 20172, PerAttempt: 1, Quantity: 2, Expected: 1.5},
			},
		}},
	}
	store := pipeline.Store{Pool: pool}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	evaluate, names, err := loadOptimizationCost(ctx, tx, userID, store, []pipeline.Layout{layout})
	if err != nil {
		t.Fatalf("load optimization cost: %v", err)
	}
	cost, reason := evaluate(layout)
	// Raw: 2 * (10 + 2 * 500/100) = 40. Gas: 3 normal -> 4 compressed;
	// 4 * (60 + 1 * 500/100) = 260. Science datacore: 1.5 * 100 = 150.
	// Root job fee: EIV 1 * 4 adjusted * 10% = 0.4. Total 450.4.
	if reason != "" || math.Abs(cost-450.4) > 1e-9 {
		t.Fatalf("evaluated cost = %v reason %q, want 450.4", cost, reason)
	}

	facility, err := industryfac.SelectInventionFacility(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	invention := newProfitInvention(facility)
	pricing, err := loadMaterialPricing(ctx, tx, store, userID, invention.ID)
	if err != nil {
		t.Fatal(err)
	}
	science, err := loadPricedScienceView(ctx, tx, layout, layout, planInventionTimeFactor(facility.Time), pricing)
	if err != nil {
		t.Fatal(err)
	}
	view, err := loadProfitViewWithInvention(ctx, tx, userID, layout, invention, science.pricing)
	if err != nil {
		t.Fatal(err)
	}
	if view.Cost != "450.40 ISK" || view.Cost == profitMissing {
		t.Fatalf("displayed cost = %+v, want 450.40 ISK", view)
	}
	if esi.FormatISK(cost)+" ISK" != view.Cost {
		t.Fatalf("evaluated cost %v does not match displayed %q", cost, view.Cost)
	}
	if names[20172] != "Datacore A" || names[62406] != "Compressed Fullerite-C320" {
		t.Fatalf("names = %+v", names)
	}
}
