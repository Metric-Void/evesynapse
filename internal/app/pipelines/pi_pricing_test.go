package pipelines

import (
	"math"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestPlanetaryZeroCourierIsNotAnUnknownDestination(t *testing.T) {
	p := &materialPricing{settings: materialPricingTestDefaultSettings(
		pipeline.MaterialRule{Source: "fixed", Fixed: 12, Percent: 100, Courier: true},
	)}
	pi := pipeline.Step{Kind: "planetary"}
	for _, id := range []int64{2287, 2306, 2308} {
		b := p.unit(id, materialPricingDestination(0, pi, false))
		if b.Issue != "" || b.Unit != 12 || b.CourierUnit != 0 {
			t.Fatalf("PI %d: %+v", id, b)
		}
	}
	for _, site := range []int64{materialPricingDestination(0, pi, true), materialPricingDestination(0, pipeline.Step{Kind: "blueprint"}, false), 888} {
		if b := p.unit(2287, site); b.Issue == "" {
			t.Fatalf("unknown destination %d treated as PI", site)
		}
	}
	p.piFees.CustomsPct = 10
	if b := p.unit(2287, planetaryPricingSiteID); b.Issue == "" {
		t.Fatal("missing taxable value silently ignored")
	}
}

func TestPlanetaryExportOnlyAtBoundary(t *testing.T) {
	p := &materialPricing{
		piFees:   pipeline.PIFees{CustomsPct: 10},
		settings: materialPricingTestDefaultSettings(pipeline.MaterialRule{Source: "fixed", Fixed: 1, Percent: 100}),
		names:    map[int64]string{2287: "Complex Organisms", 2395: "Proteins"},
	}
	layout := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "protein", Kind: "planetary", ProductID: 2395, Output: 20},
			{Key: "fertilizer", Kind: "planetary", ProductID: 3693, Root: true, Output: 5},
			{Key: "factory", Kind: "blueprint"},
		},
		Edges: []pipeline.Edge{
			{ProductID: 2287, Quantity: 10, ConsumerKey: "protein"},
			{ProductID: 2395, Quantity: 6, ProducerKey: "protein", ConsumerKey: "fertilizer"},
			{ProductID: 2395, Quantity: 3, ProducerKey: "protein", ConsumerKey: "factory"},
		},
	}
	names := map[int64]string{2395: "Proteins", 3693: "Fertilizer"}
	issues := &profitIssues{}
	cost, ok := profitMaterialCost(layout, profitData{pricing: p, names: names}, issues)
	// Tax is independent of the courier switch. The six internally used
	// units and eleven units of unused production never cross the POCO.
	if !ok || cost != 10*(1+5*0.05)+3*400*0.10+5*7200*0.10 {
		t.Fatalf("cost %v: %s", cost, issues.summary())
	}
}

func TestPlanetaryOptimizerMatchesDisplayedGrossCost(t *testing.T) {
	ctx := t.Context()
	pool := openPipelinesTestDB(t)
	user := createPipelinesTestUser(t, pool)
	store := pipeline.Store{Pool: pool}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, q := range []string{
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES (2287,'Complex Organisms',0,1),(2395,'Proteins',0,1),(3693,'Fertilizer',0,1)`,
		`INSERT INTO sde_type_physics(type_id,volume,portion_size) VALUES(2287,0.005,1),(2395,0.19,1)`,
		`INSERT INTO market_station_stats(location_id,region_id,type_id,best_sell,best_buy,updated_at) VALUES
			(60003760,10000002,2287,1,0.5,now()),(60003760,10000002,2395,12,10,now()),(60003760,10000002,3693,1000,900,now())`,
	} {
		if _, err = tx.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO pipeline_material_settings(user_id,revision,default_source,default_fixed,default_percent,default_courier)
		VALUES($1,1,'sell',0,100,true)`, user); err != nil {
		t.Fatal(err)
	}
	buy := pipeline.Layout{
		Steps: []pipeline.Step{{Key: "root", Root: true, ProductID: 3693, Kind: "planetary", Runs: 1, Output: 1}},
		Edges: []pipeline.Edge{{ConsumerKey: "root", ProductID: 2395, Quantity: 1}},
	}
	makePI := pipeline.Layout{
		Steps: []pipeline.Step{buy.Steps[0], {Key: "protein", ProductID: 2395, Kind: "planetary", Runs: 1, Output: 1}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "root", ProducerKey: "protein", ProductID: 2395, Quantity: 1},
			{ConsumerKey: "protein", ProductID: 2287, Quantity: 10},
		},
	}
	check := func(buyCost, makeCost float64, display string) {
		t.Helper()
		eval, _, err := loadOptimizationCost(ctx, tx, user, store, []pipeline.Layout{buy, makePI})
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			layout pipeline.Layout
			want   float64
		}{{buy, buyCost}, {makePI, makeCost}} {
			got, issue := eval(tc.layout)
			if issue != "" || math.Abs(got-tc.want) > 1e-7 {
				t.Fatalf("cost %v, want %v: %s", got, tc.want, issue)
			}
		}
		pricing, err := loadMaterialPricing(ctx, tx, store, user, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = loadPricedScienceView(ctx, tx, makePI, makePI, 1, pricing); err != nil {
			t.Fatal(err)
		}
		view, err := loadProfitViewWithInvention(ctx, tx, user, makePI, nil, pricing)
		if err != nil || view.Cost != display {
			t.Fatalf("displayed %+v, want %s: %v", view, display, err)
		}
	}
	check(12, 10, "10.00 ISK")
	if err = pipeline.SavePIFees(ctx, tx, user, pipeline.PIFees{CustomsPct: 10, CourierISK: 100, CourierM3: 2, CourierPct: 2}); err != nil {
		t.Fatal(err)
	}
	// Export: 720. Buy: 12 + 20 import + 9.50 volume + 0.24 collateral.
	// Make: 10 × (1 + 0.25 import + 0.25 volume + 0.02 collateral).
	check(761.74, 735.2, "735.20 ISK")
}
