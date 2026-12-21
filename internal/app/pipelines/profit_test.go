package pipelines

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

func profitTestBaseData() profitData {
	return profitData{
		quotes: map[int64]float64{
			100: 50,
			300: 10,
		},
		adjusted: map[int64]float64{
			200: 4,
			300: 2,
		},
		facilities: map[int64]profitFacility{
			7: {
				ID: 7, Name: "Factory", SystemID: 30000142, SystemName: "Jita",
				Activity: "manufacturing", FacilityTaxPct: 1,
			},
		},
		costIndices: map[profitCostKey]float64{
			{systemID: 30000142, activity: "manufacturing"}: 0.05,
		},
		baseMaterials: map[int64][]pipeline.Ingredient{
			900: {{TypeID: 200, Quantity: 1}},
			901: {{TypeID: 300, Quantity: 1}},
		},
		names: map[int64]string{
			100: "Final Product", 200: "Made Component", 300: "Raw Material",
		},
	}
}

func profitTestLayout() pipeline.Layout {
	site := pipeline.Site{ID: 7, Name: "Factory", Material: 1, Time: 1, Cost: 0.97}
	return pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
				RecipeID: 900, Runs: 2, Output: 2, Site: site},
			{Key: "intermediate:200:blueprint:901", ProductID: 200, Kind: "blueprint",
				RecipeID: 901, Runs: 2, Output: 2, Site: site},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "intermediate:200:blueprint:901", ProductID: 200, Quantity: 2},
			{ConsumerKey: "intermediate:200:blueprint:901", ProducerKey: "", ProductID: 300, Quantity: 4},
		},
	}
}

func TestCalculateProfitMatchesMaterialsFeesAndValue(t *testing.T) {
	view := calculateProfit(profitTestLayout(), profitTestBaseData())
	if view.Missing != "" {
		t.Fatalf("profit unexpectedly unavailable: %+v", view)
	}
	// Value: 2 * 50 = 100. Materials: only the bought leaf 4 * 10 = 40; the
	// made component edge is not charged again.
	// Fees: root EIV 2 runs * 1 base material * adjusted 4 = 8; component
	// EIV 2 * 1 * 2 = 4. Site cost factor 0.97, system index 5%, facility tax
	// 1%, SCC 4%: rate 5%*0.97 + 1% + 4% = 9.85%; total fee 12 * 9.85% =
	// 1.182. Cost 41.182, profit 58.818, rate 142.82%.
	if view.Cost != "41.18 ISK" || view.Value != "100.00 ISK" ||
		view.Profit != "58.82 ISK" || view.Rate != "142.82%" ||
		view.Loss || view.Missing != "" {
		t.Fatalf("profit view = %+v", view)
	}
}

func TestCalculateProfitScienceUsesExpectedQuantityOnce(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 400, Quantity: 1},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 300, Quantity: 6, Science: true},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 301, Quantity: 3, Science: true},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 691, Quantity: 3, Science: true},
		},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			OriginID: 691, DecryptorID: 34201, Probability: 0.5, Attempts: 3,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 300, PerAttempt: 2, Quantity: 6, Expected: 3.5},
				{TypeID: 301, PerAttempt: 1, Quantity: 3, Expected: 1.75},
				// Source blueprint copy is non-market and must not be priced.
				{TypeID: 691, PerAttempt: 1, Quantity: 3, Expected: 1.5},
			},
		}},
	}
	data := profitData{
		quotes: map[int64]float64{
			100: 200, 400: 5, 300: 100, 301: 1000, 691: 999,
		},
		adjusted: map[int64]float64{400: 10},
		facilities: map[int64]profitFacility{
			7: {ID: 7, Name: "Factory", SystemID: 30000142, SystemName: "Jita", Activity: "manufacturing"},
		},
		costIndices: map[profitCostKey]float64{
			{systemID: 30000142, activity: "manufacturing"}: 0.05,
		},
		baseMaterials: map[int64][]pipeline.Ingredient{
			900: {{TypeID: 400, Quantity: 1}},
		},
		names: map[int64]string{100: "Final", 300: "Datacore", 301: "Decryptor", 400: "Raw", 691: "Source Blueprint"},
	}
	view := calculateProfit(layout, data)
	if view.Missing != "" {
		t.Fatalf("profit unexpectedly unavailable: %+v", view)
	}
	// Materials: 1 * 5 + expected 3.5 * 100 + 1.75 * 1000 = 2,105 (not the
	// suggested 6 * 100 + 3 * 1000 = 3,600, and not counted twice through the
	// science edges). Fee: EIV 1 run * 1 * adjusted 10 * (5% + 4%) = 0.9.
	// Value: 1 * 200 = 200. Loss is true.
	if view.Cost != "2,105.90 ISK" || view.Value != "200.00 ISK" ||
		view.Profit != "-1,905.90 ISK" || view.Rate != "-90.50%" ||
		!view.Loss || view.Missing != "" {
		t.Fatalf("science profit view = %+v", view)
	}
}

func TestCalculateProfitTimeWarningDoesNotHideCompleteCost(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			OriginID: 691, Probability: 0.5, Attempts: 2,
			Warning: "Invention time is unavailable.",
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 300, PerAttempt: 1, Quantity: 2, Expected: 1},
			},
		}},
	}
	data := profitData{
		quotes:   map[int64]float64{100: 100, 300: 10},
		adjusted: map[int64]float64{400: 10},
		facilities: map[int64]profitFacility{
			7: {ID: 7, Activity: "manufacturing"},
		},
		costIndices: map[profitCostKey]float64{{systemID: 0, activity: "manufacturing"}: 0.05},
		baseMaterials: map[int64][]pipeline.Ingredient{
			900: {{TypeID: 400, Quantity: 1}},
		},
	}
	// Override the facility system index key to the system ID used above.
	facility := data.facilities[7]
	facility.SystemID = 30000142
	data.facilities[7] = facility
	data.costIndices = map[profitCostKey]float64{{systemID: 30000142, activity: "manufacturing"}: 0.05}
	view := calculateProfit(layout, data)
	if view.Missing != "" {
		t.Fatalf("time-only science warning hid complete cost: %+v", view)
	}
	// Materials 1 * 10 = 10; fee EIV 1 * 10 * (5% + 4%) = 0.9.
	if view.Cost != "10.90 ISK" || view.Value != "100.00 ISK" || view.Profit != "89.10 ISK" {
		t.Fatalf("time-warning profit view = %+v", view)
	}
}

func TestCalculateProfitMissingKeepsKnownSideAndExplains(t *testing.T) {
	baseLayout := func() pipeline.Layout {
		return pipeline.Layout{
			Steps: []pipeline.Step{{
				Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
				RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
			}},
			Edges: []pipeline.Edge{
				{ConsumerKey: "target:1", ProducerKey: "", ProductID: 300, Quantity: 1},
			},
		}
	}
	baseData := func() profitData {
		return profitData{
			quotes:   map[int64]float64{100: 50, 300: 10},
			adjusted: map[int64]float64{300: 2},
			facilities: map[int64]profitFacility{
				7: {ID: 7, Name: "Factory", SystemID: 30000142, SystemName: "Jita", Activity: "manufacturing"},
			},
			costIndices: map[profitCostKey]float64{
				{systemID: 30000142, activity: "manufacturing"}: 0.05,
			},
			baseMaterials: map[int64][]pipeline.Ingredient{
				900: {{TypeID: 300, Quantity: 1}},
			},
			names: map[int64]string{100: "Final", 300: "Raw"},
		}
	}
	assertView := func(t *testing.T, view profitView, wantCost, wantValue, wantProfit, wantRate string, wantLoss bool, want ...string) {
		t.Helper()
		if view.Cost != wantCost || view.Value != wantValue ||
			view.Profit != wantProfit || view.Rate != wantRate || view.Loss != wantLoss {
			t.Fatalf("profit fields = %+v, want Cost=%q Value=%q Profit=%q Rate=%q Loss=%v",
				view, wantCost, wantValue, wantProfit, wantRate, wantLoss)
		}
		for _, part := range want {
			if !strings.Contains(view.Missing, part) {
				t.Fatalf("missing reason %q does not contain %q", view.Missing, part)
			}
		}
	}

	t.Run("missing material quote keeps value", func(t *testing.T) {
		data := baseData()
		delete(data.quotes, 300)
		assertView(t, calculateProfit(baseLayout(), data),
			profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"Jita IV-4 best sell quote", "Raw (#300)")
	})
	t.Run("missing output quote keeps cost", func(t *testing.T) {
		data := baseData()
		delete(data.quotes, 100)
		assertView(t, calculateProfit(baseLayout(), data),
			"10.18 ISK", profitMissing, profitMissing, profitMissing, false,
			"output", "Final (#100)")
	})
	t.Run("missing adjusted price keeps value", func(t *testing.T) {
		data := baseData()
		delete(data.adjusted, 300)
		assertView(t, calculateProfit(baseLayout(), data),
			profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"missing adjusted price", "Raw (#300)")
	})
	t.Run("missing saved facility keeps value", func(t *testing.T) {
		data := baseData()
		delete(data.facilities, 7)
		assertView(t, calculateProfit(baseLayout(), data),
			profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"saved facility #7")
	})
	t.Run("no saved facility keeps value", func(t *testing.T) {
		layout := baseLayout()
		layout.Steps[0].Site.ID = 0
		assertView(t, calculateProfit(layout, baseData()),
			profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"no saved facility")
	})
	t.Run("missing cost index keeps value", func(t *testing.T) {
		data := baseData()
		data.costIndices = map[profitCostKey]float64{}
		assertView(t, calculateProfit(baseLayout(), data),
			profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"manufacturing cost index", "Jita")
	})
	t.Run("cost index override avoids stored index", func(t *testing.T) {
		data := baseData()
		data.costIndices = map[profitCostKey]float64{}
		override := 3.1 // percent
		facility := data.facilities[7]
		facility.SciOverridePct = &override
		data.facilities[7] = facility
		view := calculateProfit(baseLayout(), data)
		if view.Missing != "" {
			t.Fatalf("cost index override was ignored: %+v", view)
		}
		// Materials 10; fee EIV 2 * (3.1% + 4%) = 0.142; cost 10.142.
		if view.Cost != "10.14 ISK" || view.Value != "50.00 ISK" || view.Profit != "39.86 ISK" {
			t.Fatalf("override profit view = %+v", view)
		}
	})
	t.Run("missing invention material quote keeps value", func(t *testing.T) {
		layout := baseLayout()
		layout.Edges = []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 300, Quantity: 2, Science: true},
		}
		layout.Science = []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			OriginID: 691, Probability: 0.5, Attempts: 2,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 300, PerAttempt: 1, Quantity: 2, Expected: 1},
			},
		}}
		data := baseData()
		delete(data.quotes, 300)
		assertView(t, calculateProfit(layout, data),
			profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"invention material", "Raw (#300)")
	})
	t.Run("cost-affecting science warning keeps value", func(t *testing.T) {
		layout := baseLayout()
		layout.Edges = nil
		layout.Science = []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "invent", ProductID: 100, RecipeID: 900,
			OriginID: 691, Warning: "Invention materials are unavailable.",
		}}
		assertView(t, calculateProfit(layout, baseData()),
			profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"Invention materials are unavailable.")
	})
	t.Run("facility review keeps value with concise reason", func(t *testing.T) {
		layout := baseLayout()
		layout.Steps[0].Site.Review = true
		layout.Steps[0].Site.Explanation = "requested facility is unavailable; " + strings.Repeat("long facility review detail ", 30)
		view := calculateProfit(layout, baseData())
		assertView(t, view, profitMissing, "50.00 ISK", profitMissing, profitMissing, false,
			"requires review", "requested facility is unavailable")
		if len(view.Missing) > profitMaxIssueRunes {
			t.Fatalf("facility review reason is not concise: %d chars", len(view.Missing))
		}
	})
}

func TestCalculateProfitAcceptsKnownZeroAdjustedPrice(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 300, Quantity: 1},
		},
	}
	data := profitData{
		quotes:   map[int64]float64{100: 50, 300: 10},
		adjusted: map[int64]float64{300: 0},
		facilities: map[int64]profitFacility{
			7: {ID: 7, Name: "Factory", SystemID: 30000142, SystemName: "Jita", Activity: "manufacturing"},
		},
		costIndices: map[profitCostKey]float64{
			{systemID: 30000142, activity: "manufacturing"}: 0.05,
		},
		baseMaterials: map[int64][]pipeline.Ingredient{900: {{TypeID: 300, Quantity: 1}}},
		names:         map[int64]string{100: "Final", 300: "Raw"},
	}
	view := calculateProfit(layout, data)
	// A known zero adjusted price contributes zero EIV/fee, not a blocker.
	// Materials 10, value 50, profit 40, rate 400%.
	if view.Cost != "10.00 ISK" || view.Value != "50.00 ISK" ||
		view.Profit != "40.00 ISK" || view.Rate != "400.00%" ||
		view.Loss || view.Missing != "" {
		t.Fatalf("zero adjusted price view = %+v", view)
	}
}

func TestCalculateProfitZeroCostLeavesRateUnavailable(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
	}
	data := profitData{
		quotes:   map[int64]float64{100: 50},
		adjusted: map[int64]float64{300: 0},
		facilities: map[int64]profitFacility{
			7: {ID: 7, Name: "Factory", SystemID: 30000142, SystemName: "Jita", Activity: "manufacturing"},
		},
		costIndices: map[profitCostKey]float64{
			{systemID: 30000142, activity: "manufacturing"}: 0.05,
		},
		baseMaterials: map[int64][]pipeline.Ingredient{900: {{TypeID: 300, Quantity: 1}}},
		names:         map[int64]string{100: "Final", 300: "Raw"},
	}
	view := calculateProfit(layout, data)
	if view.Cost != "0.00 ISK" || view.Value != "50.00 ISK" || view.Profit != "50.00 ISK" ||
		view.Rate != profitMissing || view.Loss || !strings.Contains(view.Missing, "zero") ||
		!strings.Contains(view.Missing, "rate") {
		t.Fatalf("zero cost view = %+v", view)
	}
}

func TestCalculateProfitDistinguishesAdjustedPriceStates(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 300, Quantity: 1},
		},
	}
	newData := func() profitData {
		return profitData{
			quotes:   map[int64]float64{100: 50, 300: 10},
			adjusted: map[int64]float64{},
			facilities: map[int64]profitFacility{
				7: {ID: 7, Name: "Factory", SystemID: 30000142, SystemName: "Jita", Activity: "manufacturing"},
			},
			costIndices: map[profitCostKey]float64{
				{systemID: 30000142, activity: "manufacturing"}: 0.05,
			},
			baseMaterials: map[int64][]pipeline.Ingredient{900: {{TypeID: 300, Quantity: 1}}},
			names:         map[int64]string{100: "Final", 300: "Raw"},
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*profitData)
		want   string
	}{
		{"missing row", func(d *profitData) {}, "missing adjusted price"},
		{"null", func(d *profitData) { d.adjustedIssues = map[int64]string{300: "null adjusted price"} }, "null adjusted price"},
		{"non-finite", func(d *profitData) { d.adjusted[300] = math.NaN() }, "non-finite adjusted price"},
		{"negative", func(d *profitData) { d.adjusted[300] = -1 }, "negative adjusted price"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := newData()
			tc.mutate(&data)
			view := calculateProfit(layout, data)
			if view.Cost != profitMissing || view.Value != "50.00 ISK" ||
				view.Profit != profitMissing || view.Rate != profitMissing || view.Loss {
				t.Fatalf("adjusted-state fields = %+v", view)
			}
			if !strings.Contains(view.Missing, tc.want) || !strings.Contains(view.Missing, "Raw (#300)") {
				t.Fatalf("adjusted-state reason %q does not contain %q and type", view.Missing, tc.want)
			}
		})
	}
}

func TestCalculateProfitMissingReasonsStayConcise(t *testing.T) {
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: pipeline.Site{ID: 7, Cost: 1},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 300, Quantity: 1},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 301, Quantity: 1},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 302, Quantity: 1},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 303, Quantity: 1},
			{ConsumerKey: "target:1", ProducerKey: "", ProductID: 304, Quantity: 1},
		},
	}
	data := profitData{
		quotes:        map[int64]float64{100: 50},
		adjusted:      map[int64]float64{300: 0},
		facilities:    map[int64]profitFacility{7: {ID: 7, Name: "Factory", SystemID: 30000142, Activity: "manufacturing"}},
		costIndices:   map[profitCostKey]float64{{systemID: 30000142, activity: "manufacturing"}: 0.05},
		baseMaterials: map[int64][]pipeline.Ingredient{900: {{TypeID: 300, Quantity: 1}}},
		names:         map[int64]string{100: "Final"},
	}
	view := calculateProfit(layout, data)
	if view.Value != "50.00 ISK" || view.Cost != profitMissing {
		t.Fatalf("concise summary fields = %+v", view)
	}
	if !strings.Contains(view.Missing, "and 2 more pricing gaps") {
		t.Fatalf("summary did not cap reasons: %q", view.Missing)
	}
	if strings.Contains(view.Missing, "Type #304") || len(view.Missing) > profitMaxIssueRunes {
		t.Fatalf("summary is not concise: %q", view.Missing)
	}
}

func TestLoadProfitViewStoredMarketFeesAndStockNotFree(t *testing.T) {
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
			(60003760,10000002,95101,10,9,now())`,
		`INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES
			(93101,4,0),(95101,2,0)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed profit fixture: %v\n%s", err, query)
		}
	}

	s := newFinishStockStore(pool)
	jobID, _ := finishTestJob(t, s, userID, true, pipeline.ProjectionModeStockTarget)
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	var selected pipeline.Job
	for _, job := range jobs {
		if job.ID == jobID {
			selected = job
		}
	}
	if selected.ID == 0 {
		t.Fatalf("selected job %d missing from queue", jobID)
	}
	deps := planPageTestDeps{userID: userID}
	p := page{Deps: deps, store: s}
	load := func(supply []pipeline.SupplyLot) view {
		t.Helper()
		tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		v := view{
			View: "purchase", Jobs: jobs, Selected: selected, Mode: selected.Mode,
			PlanGroup: "grouped", supply: supply,
		}
		if err := p.loadPlans(ctx, tx, &v); err != nil {
			t.Fatalf("loadPlans: %v", err)
		}
		return v
	}

	// Root output 2 * 100 = 200; bought leaf 2 * 10 = 20. Fees: root EIV
	// 2 runs * 1 base * adjusted 4 = 8; component EIV 2 * 1 * 2 = 4; rate
	// 5% + 1% facility + 4% SCC = 10%; fees 1.2. Cost 21.2, profit 178.8,
	// rate 178.8 / 21.2 = 843.40%.
	wantProfit := profitView{
		Cost: "21.20 ISK", Value: "200.00 ISK", Profit: "178.80 ISK", Rate: "843.40%",
	}
	withoutSupply := load(nil)
	if withoutSupply.Profit != wantProfit {
		t.Fatalf("gross profit = %+v, want %+v", withoutSupply.Profit, wantProfit)
	}

	// Stock covers the whole bought leaf (2 units): Purchase nets it to zero,
	// but the headline still values the entire job at gross cost.
	withSupply := load([]pipeline.SupplyLot{{
		TypeID: 95101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 10,
	}})
	if withSupply.Profit != wantProfit {
		t.Fatalf("stock-covered profit = %+v, want gross %+v", withSupply.Profit, wantProfit)
	}
	var covered bool
	for _, row := range withSupply.Science.Purchase.Rows {
		if row.TypeID == 95101 {
			covered = row.GrossNoStock == 2 && row.Net == 0 && row.Covered
		}
	}
	if !covered {
		t.Fatalf("stock supply did not cover the purchase row: %+v", withSupply.Science.Purchase.Rows)
	}

	// A stored zero adjusted price is a known contribution, not missing data.
	// Zeroing the component's base material removes its 0.4 fee: cost
	// 20.8, profit 179.2, rate 861.54%.
	if _, err := pool.Exec(ctx, `UPDATE guide_prices SET adjusted_price=0 WHERE type_id=95101`); err != nil {
		t.Fatal(err)
	}
	zeroAdjusted := load(nil)
	wantZeroAdjusted := profitView{
		Cost: "20.80 ISK", Value: "200.00 ISK", Profit: "179.20 ISK", Rate: "861.54%",
	}
	if zeroAdjusted.Profit != wantZeroAdjusted {
		t.Fatalf("zero adjusted profit = %+v, want %+v", zeroAdjusted.Profit, wantZeroAdjusted)
	}
	if _, err := pool.Exec(ctx, `UPDATE guide_prices SET adjusted_price=2 WHERE type_id=95101`); err != nil {
		t.Fatal(err)
	}

	// A missing stored sell quote keeps the known output value and explains
	// the missing cost side instead of treating that material as free.
	if _, err := pool.Exec(ctx, `UPDATE market_station_stats SET best_sell=0
		WHERE location_id=60003760 AND region_id=10000002 AND type_id=95101`); err != nil {
		t.Fatal(err)
	}
	missing := load(nil)
	if missing.Profit.Cost != profitMissing || missing.Profit.Value != "200.00 ISK" ||
		missing.Profit.Profit != profitMissing || missing.Profit.Rate != profitMissing ||
		missing.Profit.Loss || !strings.Contains(missing.Profit.Missing, "Jita IV-4 best sell quote") ||
		!strings.Contains(missing.Profit.Missing, "95101") {
		t.Fatalf("missing price profit = %+v", missing.Profit)
	}
}
