package pipelines

import (
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func planToneView(step pipeline.Step, status string) lineView {
	return lineView{
		GrossLine: pipeline.GrossLine{
			StepKey: step.Key, LineKey: "step", Signature: "sig", ProductID: step.ProductID,
			TargetID: step.TargetID, Runs: 2, Output: 20, Seconds: 100,
		},
		Status: status, Split: "1",
	}
}

func planToneProjection(mode string, steps []pipeline.Step,
	projections map[string]pipeline.StepProjection, balances []pipeline.QueuePoolBalance) *pipeline.JobProjection {
	grossLines := make([]pipeline.GrossLine, 0, len(steps))
	liveLines := make([]pipeline.GrossLine, 0, len(steps))
	for _, step := range steps {
		line := pipeline.GrossLine{
			StepKey: step.Key, LineKey: "step", Signature: "sig", ProductID: step.ProductID,
			TargetID: step.TargetID, Runs: step.Runs, Output: step.Output, Seconds: 100,
		}
		grossLines = append(grossLines, line)
		liveLines = append(liveLines, line)
	}
	return &pipeline.JobProjection{
		Mode:  mode,
		Gross: pipeline.Layout{Steps: steps, Lines: grossLines},
		Live:  pipeline.Layout{Steps: steps, Lines: liveLines},
		Steps: projections, PoolBalances: balances,
	}
}

func applyPlanToneCase(t *testing.T, mode string, step pipeline.Step, sp pipeline.StepProjection,
	balances []pipeline.QueuePoolBalance, status string) lineView {
	t.Helper()
	lines := []lineView{planToneView(step, status)}
	projection := planToneProjection(mode, []pipeline.Step{step},
		map[string]pipeline.StepProjection{step.Key: sp}, balances)
	applyQueuePlanData(lines, projection, map[int64]string{step.ProductID: "Product"}, map[int64]string{777: "Home"})
	return lines[0]
}

func TestPlanToneIntermediateCoveredByPhysicalStockOnlyPass(t *testing.T) {
	// Fluxed Condensates: gross 1467, physical stock 264, incoming 8030, but a
	// stocked parent leaves no physical stock-only child demand.
	step := pipeline.Step{Key: "intermediate:17769", ProductID: 17769, Kind: "reaction", Runs: 8, Output: 1500, Need: 1467}
	sp := pipeline.StepProjection{
		StepKey: "intermediate:17769", ProductID: 17769,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 1467, Runs: 8, Output: 1500},
		Live: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 1467, AllocatedHangar: 264, AllocatedIncoming: 8030, Remaining: 0,
		},
		StockOnly:        pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 0, Remaining: 0, Runs: 0},
		StockOnlyCovered: true,
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 17769, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 264},
		{TypeID: 17769, LocationID: 777, Kind: pipeline.Production, InitialQuantity: 8030},
	}
	for _, tc := range []struct {
		status, wantTone string
		wantParts        []string
	}{
		{status: "not_started", wantTone: "fits", wantParts: []string{"Stock fits", "effective 0 of 1467 needed after stocked parents"}},
		{status: "finished", wantTone: "finished-fits", wantParts: []string{"Finished", "stock fits", "effective 0 of 1467 needed after stocked parents"}},
	} {
		t.Run(tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, sp, balances, tc.status)
			if line.Need != 1467 {
				t.Fatalf("gross Need = %d, want 1467", line.Need)
			}
			if line.Stock.OnHand != 264 || line.Stock.Incoming != 8030 {
				t.Fatalf("stock = %+v", line.Stock)
			}
			if line.PlanTone != tc.wantTone {
				t.Fatalf("PlanTone = %q, want %q (text %q)", line.PlanTone, tc.wantTone, line.PlanToneText)
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(line.PlanToneText, part) {
					t.Fatalf("PlanToneText %q missing %q", line.PlanToneText, part)
				}
			}
		})
	}

	// Large gross need but only 4 physical units are actually demand and all
	// are allocated by the stock-only pass.
	step2 := pipeline.Step{Key: "intermediate:93002", ProductID: 93002, Kind: "blueprint", Runs: 100, Output: 100, Need: 219073}
	sp2 := pipeline.StepProjection{
		StepKey: step2.Key, ProductID: 93002,
		Gross: pipeline.StepSupplyQuantities{StepKey: step2.Key, Requested: 219073, Runs: 100, Output: 100},
		Live: pipeline.StepSupplyQuantities{
			StepKey: step2.Key, Requested: 219073, AllocatedHangar: 4, Remaining: 219069, Runs: 0,
		},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step2.Key, Requested: 4, AllocatedHangar: 4, Allocated: 4, Remaining: 0, Runs: 0,
		},
		StockOnlyCovered: true,
	}
	balances2 := []pipeline.QueuePoolBalance{
		{TypeID: 93002, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 4},
		{TypeID: 93002, LocationID: 777, Kind: pipeline.Production, InitialQuantity: 5000},
	}
	line2 := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step2, sp2, balances2, "not_started")
	if line2.Need != 219073 || line2.PlanTone != "fits" {
		t.Fatalf("covered large-need line = need:%d tone:%q text:%q", line2.Need, line2.PlanTone, line2.PlanToneText)
	}
	if !strings.Contains(line2.PlanToneText, "effective 4 of 219073 needed after stocked parents") {
		t.Fatalf("large-need hover text = %q", line2.PlanToneText)
	}
}

func TestPlanToneMicroprocessorStockShortStaysRedAndBlue(t *testing.T) {
	step := pipeline.Step{Key: "intermediate:11539", ProductID: 11539, Kind: "blueprint", Runs: 200, Output: 22552, Need: 22552}
	sp := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 11539,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 22552, Runs: 200, Output: 22552},
		Live: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 22552, AllocatedHangar: 22550, Remaining: 2, Runs: 1, Output: 2,
		},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 22552, AllocatedHangar: 22550, Allocated: 22550, Remaining: 2, Runs: 2, Output: 2,
		},
		StockOnlyCovered: false,
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 11539, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 22550},
		{TypeID: 11539, LocationID: 777, Kind: pipeline.Production, InitialQuantity: 5000},
	}
	for _, tc := range []struct {
		status, wantTone, wantPart string
	}{
		{status: "finished", wantTone: "finished-short", wantPart: "Finished · stock short"},
		{status: "started", wantTone: "started-short", wantPart: "Started · stock short"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, sp, balances, tc.status)
			if line.Need != 22552 || line.PlanTone != tc.wantTone {
				t.Fatalf("line = need:%d tone:%q text:%q", line.Need, line.PlanTone, line.PlanToneText)
			}
			if !strings.Contains(line.PlanToneText, tc.wantPart) {
				t.Fatalf("PlanToneText = %q missing %q", line.PlanToneText, tc.wantPart)
			}
			if strings.Contains(line.PlanToneText, "stocked parents") {
				t.Fatalf("unexpected reduced-need note: %q", line.PlanToneText)
			}
		})
	}
}

func TestPlanToneNeverTreatsIncomingOrZeroLiveAsStock(t *testing.T) {
	step := pipeline.Step{Key: "intermediate:93010", ProductID: 93010, Kind: "blueprint", Runs: 10, Output: 100, Need: 100}
	// Incoming alone covers the live step; physical stock-only is short.
	spIncoming := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 93010,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 100, Runs: 10, Output: 100},
		Live: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 100, AllocatedIncoming: 100, Remaining: 0, Runs: 0,
		},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 100, AllocatedHangar: 0, Remaining: 100, Runs: 10, Output: 100,
		},
		StockOnlyCovered: false,
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 93010, LocationID: 777, Kind: pipeline.Production, InitialQuantity: 1000},
	}
	for _, tc := range []struct {
		status, wantTone string
	}{
		{status: "finished", wantTone: "finished-short"},
		{status: "started", wantTone: "started-short"},
		{status: "not_started", wantTone: "neutral"},
	} {
		t.Run("incoming-"+tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spIncoming, balances, tc.status)
			if line.PlanTone != tc.wantTone {
				t.Fatalf("incoming-covered PlanTone = %q, want %q (text %q)", line.PlanTone, tc.wantTone, line.PlanToneText)
			}
		})
	}

	// Zero live runs because an incoming parent covers the branch are still
	// not physical stock coverage.
	spIncomingParent := spIncoming
	spIncomingParent.Live = pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 0, Remaining: 0, Runs: 0}
	line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spIncomingParent, balances, "finished")
	if line.PlanTone != "finished-short" {
		t.Fatalf("zero live from incoming parent PlanTone = %q (%q)", line.PlanTone, line.PlanToneText)
	}
}

func TestPlanToneBuildNewRootStillComparesPhysicalProductDirectly(t *testing.T) {
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 92101, Root: true, Kind: "blueprint",
		Runs: 2, Output: 10, Need: 10,
	}
	// Stock-only skipped hangar for the Build new root, so it is not covered
	// even though the physical product is on hand.
	sp := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 92101, Root: true,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 10, Runs: 2, Output: 10},
		Live: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 10, AllocatedIncoming: 0, Remaining: 10, Runs: 2, Output: 10,
		},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 10, AllocatedHangar: 0, Remaining: 10, Runs: 2, Output: 10,
		},
		StockOnlyCovered: false,
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 10},
	}
	for _, tc := range []struct {
		status, wantTone, wantPart string
	}{
		{status: "not_started", wantTone: "fits", wantPart: "Stock fits"},
		{status: "finished", wantTone: "finished-fits", wantPart: "Finished · stock fits"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeBuildNew, step, sp, balances, tc.status)
			if line.PlanTone != tc.wantTone || !strings.Contains(line.PlanToneText, tc.wantPart) {
				t.Fatalf("Build new root tone = %q text:%q, want %q", line.PlanTone, line.PlanToneText, tc.wantTone)
			}
		})
	}
	shortBalances := []pipeline.QueuePoolBalance{
		{TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 9},
	}
	short := applyPlanToneCase(t, pipeline.ProjectionModeBuildNew, step, sp, shortBalances, "finished")
	if short.PlanTone != "finished-short" {
		t.Fatalf("Build new short root tone = %q (%q)", short.PlanTone, short.PlanToneText)
	}
}

func TestPlanToneStockTargetRootsAlignMultipleSameTypeDemands(t *testing.T) {
	stepA := pipeline.Step{Key: "target:1", TargetID: 1, ProductID: 93020, Root: true, Kind: "blueprint", Runs: 1, Output: 3, Need: 3}
	stepB := pipeline.Step{Key: "target:2", TargetID: 2, ProductID: 93020, Root: true, Kind: "blueprint", Runs: 1, Output: 3, Need: 3}
	steps := []pipeline.Step{stepA, stepB}
	projections := map[string]pipeline.StepProjection{
		stepA.Key: {
			StepKey: stepA.Key, ProductID: 93020, Root: true, TargetID: 1,
			Gross: pipeline.StepSupplyQuantities{StepKey: stepA.Key, Requested: 3, Runs: 1, Output: 3},
			Live: pipeline.StepSupplyQuantities{
				StepKey: stepA.Key, Requested: 3, AllocatedHangar: 3, Remaining: 0, Runs: 0,
			},
			StockOnly: pipeline.StepSupplyQuantities{
				StepKey: stepA.Key, Requested: 3, AllocatedHangar: 3, Allocated: 3, Remaining: 0, Runs: 0,
			},
			StockOnlyCovered: true,
		},
		stepB.Key: {
			StepKey: stepB.Key, ProductID: 93020, Root: true, TargetID: 2,
			Gross: pipeline.StepSupplyQuantities{StepKey: stepB.Key, Requested: 3, Runs: 1, Output: 3},
			Live: pipeline.StepSupplyQuantities{
				StepKey: stepB.Key, Requested: 3, AllocatedHangar: 1, Remaining: 2, Runs: 1, Output: 2,
			},
			StockOnly: pipeline.StepSupplyQuantities{
				StepKey: stepB.Key, Requested: 3, AllocatedHangar: 1, Allocated: 1, Remaining: 2, Runs: 1, Output: 2,
			},
			StockOnlyCovered: false,
		},
	}
	// Total physical stock fits each individual gross need (4 >= 3), but the
	// actual stock-target reservations leave only the first demand covered.
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 93020, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 4},
	}
	lines := []lineView{planToneView(stepA, "finished"), planToneView(stepB, "finished")}
	projection := planToneProjection(pipeline.ProjectionModeStockTarget, steps, projections, balances)
	applyQueuePlanData(lines, projection, map[int64]string{93020: "Product"}, map[int64]string{777: "Home"})
	if lines[0].Stock.OnHand != 4 || lines[1].Stock.OnHand != 4 {
		t.Fatalf("shared stock = %d/%d, want 4/4", lines[0].Stock.OnHand, lines[1].Stock.OnHand)
	}
	if lines[0].PlanTone != "finished-fits" || lines[1].PlanTone != "finished-short" {
		t.Fatalf("reservation-aligned tones = %q/%q text:%q/%q",
			lines[0].PlanTone, lines[1].PlanTone, lines[0].PlanToneText, lines[1].PlanToneText)
	}
}

func TestPlanToneSyntheticMissingStockOnlyFieldsAndReadiness(t *testing.T) {
	// Synthetic fixtures with no stock-only pass keep the direct physical
	// comparison and never fabricate a reduced-need explanation.
	step := pipeline.Step{Key: "intermediate:93030", ProductID: 93030, Kind: "blueprint", Runs: 1, Output: 100, Need: 100}
	spMissing := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 93030,
		Gross: pipeline.StepSupplyQuantities{Requested: 100, Runs: 1, Output: 100},
		Live:  pipeline.StepSupplyQuantities{Requested: 100, Runs: 1, Output: 100},
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 93030, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 100},
	}
	line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spMissing, balances, "not_started")
	if line.PlanTone != "fits" || !strings.Contains(line.PlanToneText, "Stock fits") {
		t.Fatalf("missing stock-only fixture = %q %q", line.PlanTone, line.PlanToneText)
	}
	if strings.Contains(line.PlanToneText, "stocked parents") {
		t.Fatalf("missing stock-only fixture fabricated reduced note: %q", line.PlanToneText)
	}

	// Missing stock-only fields never make a short intermediate appear covered.
	shortBalances := []pipeline.QueuePoolBalance{
		{TypeID: 93030, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 50},
	}
	short := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spMissing, shortBalances, "finished")
	if short.PlanTone != "finished-short" {
		t.Fatalf("missing stock-only short fixture = %q %q", short.PlanTone, short.PlanToneText)
	}

	// Readiness remains independent: short physical stock still uses the
	// projection's startability flags for not-started rows.
	spShort := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 93030,
		Gross: pipeline.StepSupplyQuantities{Requested: 100, Runs: 1, Output: 100},
		Live:  pipeline.StepSupplyQuantities{Requested: 100, Runs: 2, Output: 100},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 100, AllocatedHangar: 0, Remaining: 100, Runs: 1, Output: 100,
		},
		StockOnlyCovered: false,
		CanStartSplit:    true,
	}
	shortSplit := spShort
	shortSplit.CanStartAll = true
	for _, tc := range []struct {
		name, wantTone string
		sp             pipeline.StepProjection
		status         string
	}{
		{name: "can start all", wantTone: "startable-all", sp: shortSplit, status: "not_started"},
		{name: "can start split", wantTone: "startable-split", sp: spShort, status: "not_started"},
		{name: "started short", wantTone: "started-short", sp: spShort, status: "started"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zero := []pipeline.QueuePoolBalance{
				{TypeID: 93030, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 0},
			}
			got := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, tc.sp, zero, tc.status)
			if got.PlanTone != tc.wantTone {
				t.Fatalf("PlanTone = %q, want %q (%q)", got.PlanTone, tc.wantTone, got.PlanToneText)
			}
		})
	}

	// Stocked parents can reduce need even when physical stock is still short.
	spPartial := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 93030,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 100, Runs: 10, Output: 100},
		Live:  pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 100, Remaining: 98, Runs: 10, Output: 100},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 4, AllocatedHangar: 2, Allocated: 2, Remaining: 2, Runs: 1, Output: 4,
		},
		StockOnlyCovered: false,
	}
	partialBalances := []pipeline.QueuePoolBalance{
		{TypeID: 93030, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 2},
	}
	partial := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spPartial, partialBalances, "finished")
	if partial.Need != 100 || partial.PlanTone != "finished-short" ||
		!strings.Contains(partial.PlanToneText, "effective 4 of 100 needed after stocked parents") {
		t.Fatalf("partial reduced short tone = need:%d tone:%q text:%q",
			partial.Need, partial.PlanTone, partial.PlanToneText)
	}
}
