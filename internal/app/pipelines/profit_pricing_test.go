package pipelines

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

func profitPricingTestEngineWithQuotes(sell map[int64]scienceQuote) *materialPricing {
	return &materialPricing{
		settings: pipeline.MaterialSettings{
			Default:    pipeline.MaterialRule{Source: "sell", Percent: 100},
			Overrides:  map[int64]pipeline.MaterialRule{},
			Compressed: map[int64]int64{},
		},
		buy:         map[int64]scienceQuote{},
		sell:        sell,
		rates:       map[int64]courierRate{},
		inventionID: 123,
	}
}

func TestProfitMaterialCostAggregatesByTypeAndSiteBeforePricing(t *testing.T) {
	const normalGas, compressedGas = int64(30377), int64(62406)
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", ProductID: 100, Root: true, Site: pipeline.Site{ID: 11},
		}},
		Edges: []pipeline.Edge{
			// Two lines of 3 + 2 normal gas at one destination aggregate
			// before compressed gas rounding: 5 normal -> 6 compressed, not
			// 4 + 3 = 7 compressed when rounded separately.
			{ConsumerKey: "target:1", ProductID: normalGas, Quantity: 3, DestinationID: 11},
			{ConsumerKey: "target:1", ProductID: normalGas, Quantity: 2, DestinationID: 11},
			{ConsumerKey: "target:1", ProductID: normalGas, Quantity: 5, DestinationID: 22},
			// Missing DestinationID falls back to the consuming step's site.
			{ConsumerKey: "target:1", ProductID: 301, Quantity: 2},
			{ConsumerKey: "target:1", ProductID: 301, Quantity: 1, DestinationID: 22},
			// Internal production, zero demand and covered science edges are
			// not priced as external batch demand.
			{ConsumerKey: "target:1", ProducerKey: "intermediate:200", ProductID: 200, Quantity: 5, DestinationID: 11},
			{ConsumerKey: "target:1", ProductID: 302, Quantity: 0, DestinationID: 11},
			{ConsumerKey: "target:1", ProductID: 400, Quantity: 4, DestinationID: 11, Science: true},
		},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900, OriginID: 691,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 400, PerAttempt: 1, Quantity: 4, Expected: 1.5},
				{TypeID: 691, PerAttempt: 1, Quantity: 4, Expected: 1},
				{TypeID: 401, PerAttempt: 1, Quantity: 1, Expected: 0},
			},
		}},
	}
	pricing := &materialPricing{
		settings: pipeline.MaterialSettings{
			Default: pipeline.MaterialRule{Source: "sell", Percent: 100},
			Overrides: map[int64]pipeline.MaterialRule{
				301: {Source: "sell", Percent: 100, Courier: true},
			},
			Compressed: map[int64]int64{normalGas: compressedGas},
		},
		buy: map[int64]scienceQuote{},
		sell: map[int64]scienceQuote{
			compressedGas: {price: 10},
			301:           {price: 10},
			400:           {price: 20},
		},
		volumes: map[int64]float64{301: 2},
		rates: map[int64]courierRate{
			11: {isk: 500, m3: 100},
			22: {isk: 0, m3: 0},
		},
		inventionID: 55,
	}
	data := profitData{
		names:     map[int64]string{100: "Final", 200: "Component", 301: "Ice", 400: "Datacore", 691: "Source Blueprint"},
		invention: &profitInvention{ID: 55},
		pricing:   pricing,
	}
	issues := &profitIssues{}
	cost, complete := profitMaterialCost(layout, data, issues)
	if !complete || issues.summary() != "" {
		t.Fatalf("material cost unexpectedly incomplete: cost=%v issue=%q", cost, issues.summary())
	}
	// Gas: 6 compressed at 10 at site 11 + 6 at site 22 = 120.
	// Ice: 2 * (10 + 2 * 500/100) at fallback site 11 = 40, 1 * 10 at site 22 = 10.
	// Science: expected 1.5 * 20 at invention site 55 = 30. Total 200.
	if cost != 200 {
		t.Fatalf("material cost = %v, want 200", cost)
	}
}

func TestCalculateProfitUsesSharedMaterialPricingEngine(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 300, Quantity: 5, DestinationID: 7},
		},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 400, PerAttempt: 1, Quantity: 2, Expected: 1.5},
			},
		}},
	}
	pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{
		300: {price: 10},
		400: {price: 20},
	})
	data := profitData{
		quotes:   map[int64]float64{100: 1000},
		adjusted: map[int64]float64{300: 0},
		facilities: map[int64]profitFacility{
			7: {ID: 7, Name: "Factory", SystemID: 30000142, Activity: "manufacturing"},
		},
		costIndices: map[profitCostKey]float64{
			{systemID: 30000142, activity: "manufacturing"}: 0.05,
		},
		baseMaterials: map[int64][]pipeline.Ingredient{900: {{TypeID: 300, Quantity: 1}}},
		names:         map[int64]string{100: "Final Product", 300: "Raw Material", 400: "Datacore"},
		pricing:       pricing,
	}
	view := calculateProfit(layout, data)
	if view.Missing != "" {
		t.Fatalf("profit unexpectedly unavailable: %+v", view)
	}
	// Materials: 5 * 10 + 1.5 * 20 = 80. Known zero adjusted price makes the
	// job fee zero, so cost is 80, value 1,000, profit 920 and rate 1,150%.
	if view.Cost != "80.00 ISK" || view.Value != "1,000.00 ISK" ||
		view.Profit != "920.00 ISK" || view.Rate != "1150.00%" || view.Loss {
		t.Fatalf("priced profit view = %+v", view)
	}
}

func TestCalculateProfitPricingMissingQuoteKeepsValueAndExplains(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 300, Quantity: 2, DestinationID: 7},
			{ConsumerKey: "target:1", ProductID: 301, Quantity: 1, DestinationID: 7},
		},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 400, PerAttempt: 1, Quantity: 1, Expected: 1},
			},
		}},
	}
	pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{})
	data := profitData{
		quotes:   map[int64]float64{100: 50},
		adjusted: map[int64]float64{300: 0},
		facilities: map[int64]profitFacility{
			7: {ID: 7, Name: "Factory", SystemID: 30000142, Activity: "manufacturing"},
		},
		costIndices: map[profitCostKey]float64{
			{systemID: 30000142, activity: "manufacturing"}: 0.05,
		},
		baseMaterials: map[int64][]pipeline.Ingredient{900: {{TypeID: 300, Quantity: 1}}},
		names:         map[int64]string{100: "Final", 300: "Raw", 301: "Other", 400: "Datacore"},
		pricing:       pricing,
	}
	view := calculateProfit(layout, data)
	if view.Cost != profitMissing || view.Value != "50.00 ISK" ||
		view.Profit != profitMissing || view.Rate != profitMissing || view.Loss {
		t.Fatalf("missing priced quote fields = %+v", view)
	}
	for _, part := range []string{"missing Jita IV-4 best sell quote", "Raw (#300)", "Other (#301)", "Datacore (#400)"} {
		if !strings.Contains(view.Missing, part) {
			t.Fatalf("missing reason %q does not contain %q", view.Missing, part)
		}
	}
}

func TestProfitMaterialCostPricedReportsIssuesAndOverflows(t *testing.T) {
	baseLayout := func(edges []pipeline.Edge, science []pipeline.ScienceRequirement) pipeline.Layout {
		return pipeline.Layout{
			Steps: []pipeline.Step{{Key: "target:1", ProductID: 100, Root: true, Site: pipeline.Site{ID: 11}}},
			Edges: edges, Science: science,
		}
	}
	baseData := func(pricing *materialPricing) profitData {
		return profitData{
			names:     map[int64]string{300: "Gas", 400: "Datacore", 401: "Second Datacore"},
			invention: &profitInvention{ID: 55},
			pricing:   pricing,
		}
	}
	run := func(t *testing.T, layout pipeline.Layout, data profitData) (float64, bool, string) {
		t.Helper()
		issues := &profitIssues{}
		cost, ok := profitMaterialCost(layout, data, issues)
		return cost, ok, issues.summary()
	}

	t.Run("missing material quote", func(t *testing.T) {
		pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{})
		cost, ok, issue := run(t, baseLayout([]pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 300, Quantity: 2, DestinationID: 11},
		}, nil), baseData(pricing))
		if ok || cost != 0 || !strings.Contains(issue, "missing Jita IV-4 best sell quote for material Gas (#300)") {
			t.Fatalf("missing material quote = cost %v ok %v issue %q", cost, ok, issue)
		}
	})

	t.Run("missing science unit quote", func(t *testing.T) {
		pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{})
		cost, ok, issue := run(t, baseLayout(nil, []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			Materials: []pipeline.ScienceMaterial{{TypeID: 400, Expected: 2}},
		}}), baseData(pricing))
		if ok || cost != 0 || !strings.Contains(issue, "missing Jita IV-4 best sell quote for invention material Datacore (#400)") {
			t.Fatalf("missing unit quote = cost %v ok %v issue %q", cost, ok, issue)
		}
	})

	t.Run("aggregate quantity overflow", func(t *testing.T) {
		pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{300: {price: 10}})
		cost, ok, issue := run(t, baseLayout([]pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 300, Quantity: math.MaxInt64, DestinationID: 11},
			{ConsumerKey: "target:1", ProductID: 300, Quantity: 1, DestinationID: 11},
		}, nil), baseData(pricing))
		if ok || cost != 0 || !strings.Contains(issue, "material quantity overflow for Gas (#300)") {
			t.Fatalf("quantity overflow = cost %v ok %v issue %q", cost, ok, issue)
		}
	})

	t.Run("cost sum overflow", func(t *testing.T) {
		pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{300: {price: math.MaxFloat64}})
		_, ok, issue := run(t, baseLayout([]pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 300, Quantity: 1, DestinationID: 11},
			{ConsumerKey: "target:1", ProductID: 300, Quantity: 1, DestinationID: 12},
		}, nil), baseData(pricing))
		if ok || !strings.Contains(issue, "material cost overflow") {
			t.Fatalf("cost overflow = ok %v issue %q", ok, issue)
		}
	})

	t.Run("science line overflow", func(t *testing.T) {
		pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{400: {price: 2}})
		_, ok, issue := run(t, baseLayout(nil, []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			Materials: []pipeline.ScienceMaterial{{TypeID: 400, Expected: math.MaxFloat64}},
		}}), baseData(pricing))
		if ok || !strings.Contains(issue, "material cost overflow") {
			t.Fatalf("science overflow = ok %v issue %q", ok, issue)
		}
	})
}

func TestProfitSciencePricingSiteUsesInventionDestination(t *testing.T) {
	pricing := &materialPricing{inventionID: 123}
	if got := profitSciencePricingSite(profitData{}, pricing); got != 123 {
		t.Fatalf("science pricing site = %d, want 123", got)
	}
	if got := profitSciencePricingSite(profitData{invention: &profitInvention{ID: 55}}, pricing); got != 55 {
		t.Fatalf("selected invention site = %d, want 55", got)
	}
}

func TestLoadProfitDataWithPricingSkipsMaterialSellReads(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO market_station_stats
		(location_id,region_id,type_id,best_sell,best_buy,updated_at) VALUES
		(60003760,10000002,92101,100,90,now()),
		(60003760,10000002,95101,10,9,now())`); err != nil {
		t.Fatalf("seed profit quotes: %v", err)
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", ProductID: 92101, Root: true, Output: 1,
		}},
		Edges: []pipeline.Edge{{
			ConsumerKey: "target:1", ProductID: 95101, Quantity: 2, DestinationID: 777,
		}},
	}
	pricing := profitPricingTestEngineWithQuotes(map[int64]scienceQuote{})
	data, err := loadProfitDataWithInvention(ctx, tx, 0, layout, nil, pricing)
	if err != nil {
		t.Fatalf("load priced profit data: %v", err)
	}
	if data.quotes[92101] != 100 {
		t.Fatalf("output quote = %v, want 100", data.quotes[92101])
	}
	if _, ok := data.quotes[95101]; ok {
		t.Fatalf("pricing material still read a sell quote: %+v", data.quotes)
	}

	legacy, err := loadProfitDataWithInvention(ctx, tx, 0, layout, nil, nil)
	if err != nil {
		t.Fatalf("load legacy profit data: %v", err)
	}
	if legacy.quotes[92101] != 100 || legacy.quotes[95101] != 10 {
		t.Fatalf("legacy quotes = %+v, want output and material", legacy.quotes)
	}
}
