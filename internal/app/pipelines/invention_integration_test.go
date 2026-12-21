package pipelines

import (
	"context"
	"math"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pipeline"
)

func TestScalePlanInventionSeconds(t *testing.T) {
	cases := []struct {
		name    string
		seconds int64
		factor  float64
		want    int64
	}{
		{"no change", 3600, 1, 3600},
		{"half", 3600, 0.5, 1800},
		{"hull and rig factor", 63900, 0.85, 54315},
		{"round up hundredth", 100, 0.85, 85},
		{"invalid factor stays neutral", 3600, 0, 3600},
		{"non-finite factor stays neutral", 3600, math.NaN(), 3600},
		{"zero stays zero", 0, 0.5, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scalePlanInventionSeconds(tc.seconds, tc.factor); got != tc.want {
				t.Fatalf("scaled seconds = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestNormalizePlanInventionFacilityUsesNeutralUnavailable(t *testing.T) {
	got := normalizePlanInventionFacility(industryfac.InventionFacility{ID: 0, Time: 0, Cost: 0})
	if got.ID != 0 || got.Time != 1 || got.Cost != 1 {
		t.Fatalf("unavailable facility = %+v, want ID 0 and neutral factors", got)
	}
	got = normalizePlanInventionFacility(industryfac.InventionFacility{ID: 4, Name: "Hub", Time: math.NaN(), Cost: -2, FeeRate: 0.1, FeeKnown: true})
	if got.Time != 1 || got.Cost != 1 || got.ID != 4 || got.Name != "Hub" {
		t.Fatalf("invalid factors facility = %+v", got)
	}
}

func TestApplyLinePilotPreviewsKeysByStep(t *testing.T) {
	preview := pilotPreview{
		Note:   "One pilot qualifies.",
		Pilots: []pilotPreviewRow{{Name: "Ada", Duration: "1 h", Slots: "2 manufacturing"}},
	}
	lines := []lineView{
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:93001"}},
		{GrossLine: pipeline.GrossLine{StepKey: "target:7"}},
	}
	applyLinePilotPreviews(lines, map[string]pilotPreview{"intermediate:93001": preview})
	if len(lines[0].PilotPreview.Pilots) != 1 || lines[0].PilotPreview.Pilots[0].Name != "Ada" {
		t.Fatalf("first line preview = %+v", lines[0].PilotPreview)
	}
	if len(lines[1].PilotPreview.Pilots) != 0 || lines[1].PilotPreview.Note != "" {
		t.Fatalf("unrelated step preview = %+v", lines[1].PilotPreview)
	}
}

func profitInventionTestLayout() pipeline.Layout {
	site := pipeline.Site{ID: 7, Name: "Factory", Material: 1, Time: 1, Cost: 0.97}
	return pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 100, Root: true, Kind: "blueprint",
			RecipeID: 900, Runs: 1, Output: 1, Site: site,
		}},
		Science: []pipeline.ScienceRequirement{{
			StepKey: "target:1", Mode: "copy", ProductID: 100, RecipeID: 900,
			OriginID: 691, DecryptorID: 34201, Probability: 0.5,
			Attempts: 5, ExpectedAttempts: 2, ExpectedSuccesses: 1,
			InventionSeconds: 3600, CopySeconds: 120, RunsPerCopy: 2,
			Materials: []pipeline.ScienceMaterial{
				{TypeID: 300, PerAttempt: 1, Quantity: 5, Expected: 2},
			},
		}},
	}
}

func profitInventionTestData() profitData {
	return profitData{
		quotes:   map[int64]float64{100: 5000, 300: 10},
		adjusted: map[int64]float64{200: 100},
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
			// Product blueprint base materials at ME0: EIV 10 * 100 = 1000.
			900: {{TypeID: 200, Quantity: 10}},
		},
		names: map[int64]string{100: "Final Product", 200: "Base Material", 300: "Datacore"},
		invention: &profitInvention{
			ID: 55, Name: "Science Hub", FeeKnown: true,
			// SCI 5% x structure cost 0.97 + facility tax 1% + SCC 4%.
			FeeRate: 0.0985,
		},
	}
}

func TestCalculateProfitIncludesInventionInstallFeeFromProductBaseMaterials(t *testing.T) {
	layout := profitInventionTestLayout()
	data := profitInventionTestData()
	view := calculateProfit(layout, data)
	if view.Missing != "" {
		t.Fatalf("profit unexpectedly unavailable: %+v", view)
	}
	// Materials: expected 2 * 10 = 20.
	// Manufacturing fee: EIV 10 * 100 = 1000 * 9.85% = 98.50.
	// Invention base job cost: 2% of the product blueprint's ME0 EIV = 20.
	// Invention fee uses expected attempts (2), not whole attempts (5):
	// 20 * 9.85% * 2 = 3.94. Total fee 102.44.
	// Value 5000; cost 122.44; profit 4877.56.
	if view.Cost != "122.44 ISK" || view.Value != "5,000.00 ISK" ||
		view.Profit != "4,877.56 ISK" {
		t.Fatalf("invention fee profit view = %+v", view)
	}
}

func TestCalculateProfitUnknownInventionSiteKeepsGrossEstimateWithAssumption(t *testing.T) {
	layout := profitInventionTestLayout()
	for _, tc := range []struct {
		name      string
		invention *profitInvention
		want      string
	}{
		{"no site", &profitInvention{}, "no invention site selected"},
		{"fee unknown", &profitInvention{ID: 55, Name: "Science Hub", FeeKnown: false}, "Science Hub"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := profitInventionTestData()
			data.invention = tc.invention
			view := calculateProfit(layout, data)
			if view.Missing == "" || !strings.Contains(view.Missing, tc.want) ||
				!strings.Contains(view.Missing, "excluded from gross cost") {
				t.Fatalf("assumption note = %q", view.Missing)
			}
			if view.Cost != "118.50 ISK" || view.Value != "5,000.00 ISK" ||
				view.Profit != "4,881.50 ISK" || view.Rate == profitMissing {
				t.Fatalf("unknown site dropped useful gross estimate: %+v", view)
			}
		})
	}
}

func TestCalculateProfitInventionFeeNeedsKnownAdjustedPrice(t *testing.T) {
	layout := profitInventionTestLayout()
	data := profitInventionTestData()
	delete(data.adjusted, 200)
	view := calculateProfit(layout, data)
	if view.Cost != profitMissing || view.Profit != profitMissing ||
		view.Value != "5,000.00 ISK" || !strings.Contains(view.Missing, "invention fee material") {
		t.Fatalf("missing invention adjusted price view = %+v", view)
	}
}

func TestCalculateProfitWithoutScienceLeavesNoInventionAssumption(t *testing.T) {
	layout := profitInventionTestLayout()
	layout.Science = nil
	data := profitInventionTestData()
	// Even when an invention context exists, a job without invention
	// requirements must not gain a blanket fee assumption.
	view := calculateProfit(layout, data)
	if view.Missing != "" || view.Cost != "98.50 ISK" || view.Profit != "4,901.50 ISK" {
		t.Fatalf("job without invention gained invention assumption: %+v", view)
	}
}

func TestLoadInventionOpsAppliesSiteFactorToInventingButNotCopying(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedInventionOpsSDE(t, pool)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	req := pipeline.ScienceRequirement{
		StepKey: "target:7", Mode: "copy", ProductID: 92001, RecipeID: 91001,
		OriginID: 91101, DecryptorID: 0, CanCopy: true,
		Probability: 0.5, BaseProbability: 0.5, ExpectedAttempts: 2, ExpectedSuccesses: 1,
		RunsPerCopy: 2, RequiredCopies: 1, Attempts: 2, SourceRuns: 4,
		InventionSeconds: 3600, CopySeconds: 120, ME: 2, TE: 4,
		Materials: []pipeline.ScienceMaterial{{TypeID: 93001, PerAttempt: 3, Quantity: 6, Expected: 6}},
	}
	layout := pipeline.Layout{Science: []pipeline.ScienceRequirement{req}}
	key := pipeline.InventionOperationKey(req)
	preview := pilotPreview{Note: "One pilot qualifies.", Pilots: []pilotPreviewRow{{Name: "Ada", Duration: "30 m", Slots: "1 science", Chance: "50%"}}}
	facility := industryfac.InventionFacility{
		ID: 5, Name: "Science Hub", Time: 0.5, Cost: 0.97,
		FeeRate: 0.0985, FeeKnown: true, Explanation: "Selected for the science service.",
	}
	ops, err := loadInventionOpsWithInvention(ctx, tx, layout, nil, facility, map[string]pilotPreview{key: preview})
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 1 {
		t.Fatalf("invention ops = %+v, want one", ops)
	}
	op := ops[0]
	if op.Duration != "30 m inventing + 2 m copying" {
		t.Fatalf("duration = %q, want scaled invention and unscaled copying", op.Duration)
	}
	if op.SiteName != "Science Hub" || op.SiteExplanation != "Selected for the science service." {
		t.Fatalf("site fields = %q / %q", op.SiteName, op.SiteExplanation)
	}
	if len(op.PilotPreview.Pilots) != 1 || op.PilotPreview.Pilots[0].Name != "Ada" || op.PilotPreview.Note != "One pilot qualifies." {
		t.Fatalf("pilot preview = %+v", op.PilotPreview)
	}
	if !strings.Contains(op.Detail, "Chance 50% per attempt") || !strings.Contains(op.Detail, "2.00 expected attempts") {
		t.Fatalf("site factor changed chance or attempts: %q", op.Detail)
	}

	view, err := loadScienceViewForQueueWithInventionFactor(ctx, tx, layout, layout, facility.Time)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.T2) != 1 {
		t.Fatalf("science rows = %+v", view.T2)
	}
	row := view.T2[0]
	if row.InventionSeconds != 1800 || row.CopySeconds != 120 {
		t.Fatalf("science durations = invention %d copying %d, want 1800 / 120", row.InventionSeconds, row.CopySeconds)
	}
	if row.Probability != 0.5 || row.ExpectedAttempts != 2 || row.Attempts != 2 || row.ExpectedSuccesses != 1 {
		t.Fatalf("science success or attempts changed: %+v", row.ScienceRequirement)
	}
}
