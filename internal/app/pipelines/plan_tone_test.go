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
	// Fluxed Condensates: gross 1467, physical stock 264, incoming 8030, and a
	// stocked parent leaves no physical stock-only child demand. The live pass
	// has zero remaining runs, so both unfinished and finished rows are covered.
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
		{status: "not_started", wantTone: "fits", wantParts: []string{"Covered", "no remaining runs", "incoming output"}},
		{status: "finished", wantTone: "finished-fits", wantParts: []string{"Finished", "no remaining runs", "incoming output"}},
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
			if strings.Contains(line.PlanToneText, "effective") || strings.Contains(line.PlanToneText, "stocked parents") {
				t.Fatalf("stock-only demand leaked into live tooltip: %q", line.PlanToneText)
			}
		})
	}

	// Large gross need but only 4 physical units appear in the stock-only pass.
	// The live pass still requested the full need, so its tooltip never shows
	// the misleading stock-only quantity or a parent-reduction suffix.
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
	if !strings.Contains(line2.PlanToneText, "covered by selected stock") ||
		strings.Contains(line2.PlanToneText, "effective") || strings.Contains(line2.PlanToneText, "stocked parents") {
		t.Fatalf("large-need hover text = %q", line2.PlanToneText)
	}
}

func TestPlanToneMicroprocessorPositiveResidualStaysRedAndBlue(t *testing.T) {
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
		{status: "finished", wantTone: "finished-short", wantPart: "Finished · runs remaining"},
		{status: "started", wantTone: "started-short", wantPart: "Started · runs remaining"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, sp, balances, tc.status)
			if line.Need != 22552 || line.PlanTone != tc.wantTone {
				t.Fatalf("line = need:%d tone:%q text:%q", line.Need, line.PlanTone, line.PlanToneText)
			}
			if !strings.Contains(line.PlanToneText, tc.wantPart) {
				t.Fatalf("PlanToneText = %q missing %q", line.PlanToneText, tc.wantPart)
			}
			if strings.Contains(line.PlanToneText, "effective") {
				t.Fatalf("unexpected reduced-need note: %q", line.PlanToneText)
			}
		})
	}
}

func TestPlanToneDirectIncomingCoversFinishedAndUnfinishedRuns(t *testing.T) {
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
		FinishReason:     "100 short before production",
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 93010, LocationID: 777, Kind: pipeline.Production, InitialQuantity: 1000},
	}
	for _, tc := range []struct {
		status, wantTone, wantState string
		wantPart                    string
	}{
		{status: "finished", wantTone: "finished-fits", wantState: "finished", wantPart: "Finished · no remaining runs"},
		{status: "started", wantTone: "started-short", wantState: "running", wantPart: "Started · supply short"},
		{status: "not_started", wantTone: "fits", wantState: "covered", wantPart: "Covered · no remaining runs"},
	} {
		t.Run("incoming-"+tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spIncoming, balances, tc.status)
			if line.PlanTone != tc.wantTone || line.State != tc.wantState {
				t.Fatalf("incoming-covered tone/state = %q/%q, want %q/%q (text %q)",
					line.PlanTone, line.State, tc.wantTone, tc.wantState, line.PlanToneText)
			}
			if !strings.Contains(line.PlanToneText, tc.wantPart) ||
				!strings.Contains(line.PlanToneText, "covered by incoming output") {
				t.Fatalf("incoming-covered text = %q, want %q naming incoming output", line.PlanToneText, tc.wantPart)
			}
			if strings.Contains(line.PlanToneText, "stock fits") || strings.Contains(line.PlanToneText, "stock short") {
				t.Fatalf("incoming coverage mislabeled as physical stock: %q", line.PlanToneText)
			}
			// StockCovered and stock-only Finish stay independent of the tone.
			if line.StockCovered || line.FinishReason != "100 short before production" {
				t.Fatalf("incoming coverage changed stock-only Finish fields: covered=%v reason=%q",
					line.StockCovered, line.FinishReason)
			}
		})
	}
}

func TestPlanToneIncomingParentSuppressingChildDemandIsCovered(t *testing.T) {
	step := pipeline.Step{Key: "intermediate:93011", ProductID: 93011, Kind: "blueprint", Runs: 10, Output: 100, Need: 100}
	// The parent is covered by incoming work, so the child keeps its gross
	// demand but has no live demand and zero remaining runs.
	sp := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 93011,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 100, Runs: 10, Output: 100},
		Live:  pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 0, Remaining: 0, Runs: 0},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 20, Remaining: 100, Runs: 10, Output: 100,
		},
		StockOnlyCovered: false,
		FinishReason:     "100 short before production",
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 93011, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 0},
	}
	for _, tc := range []struct {
		status, wantTone, wantState, wantPart string
	}{
		{status: "not_started", wantTone: "fits", wantState: "covered", wantPart: "Covered · no remaining runs · parent covers demand"},
		{status: "started", wantTone: "fits", wantState: "running", wantPart: "Covered · no remaining runs · parent covers demand"},
		{status: "finished", wantTone: "finished-fits", wantState: "finished", wantPart: "Finished · no remaining runs · parent covers demand"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, sp, balances, tc.status)
			if line.PlanTone != tc.wantTone || line.State != tc.wantState {
				t.Fatalf("parent-covered child tone/state = %q/%q, want %q/%q (text %q)",
					line.PlanTone, line.State, tc.wantTone, tc.wantState, line.PlanToneText)
			}
			if !strings.Contains(line.PlanToneText, tc.wantPart) {
				t.Fatalf("parent-covered child text = %q, want %q", line.PlanToneText, tc.wantPart)
			}
			if strings.Contains(line.PlanToneText, "effective") || strings.Contains(line.PlanToneText, "stocked parents") {
				t.Fatalf("fully covered parent repeated stock-only reduction: %q", line.PlanToneText)
			}
			if strings.Contains(line.PlanToneText, "stock fits") || strings.Contains(line.PlanToneText, "stock short") {
				t.Fatalf("parent coverage mislabeled as physical stock: %q", line.PlanToneText)
			}
			if line.StockCovered || line.FinishReason != "100 short before production" {
				t.Fatalf("parent coverage changed stock-only Finish fields: covered=%v reason=%q",
					line.StockCovered, line.FinishReason)
			}
		})
	}
}

func TestPlanToneBuildNewRootUsesLiveRunsNotPhysicalProduct(t *testing.T) {
	step := pipeline.Step{
		Key: "target:1", TargetID: 1, ProductID: 92101, Root: true, Kind: "blueprint",
		Runs: 2, Output: 10, Need: 10,
	}
	// Stock-only skipped hangar for the Build new root, and live still has two
	// runs remaining. The previous physical-on-hand preference is superseded
	// by the unified live Runs rule, so on-hand product must not make it green.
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
		{status: "not_started", wantTone: "neutral", wantPart: "Runs remaining · no complete split"},
		{status: "started", wantTone: "started-short", wantPart: "Started · runs remaining"},
		{status: "finished", wantTone: "finished-short", wantPart: "Finished · runs remaining"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			line := applyPlanToneCase(t, pipeline.ProjectionModeBuildNew, step, sp, balances, tc.status)
			if line.PlanTone != tc.wantTone || !strings.Contains(line.PlanToneText, tc.wantPart) {
				t.Fatalf("Build new root tone = %q text:%q, want %q %q",
					line.PlanTone, line.PlanToneText, tc.wantTone, tc.wantPart)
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

	// Zero live runs from incoming work is authoritative coverage even for a
	// Build new root whose physical product is absent.
	incoming := sp
	incoming.Live = pipeline.StepSupplyQuantities{
		StepKey: step.Key, Requested: 10, AllocatedIncoming: 10, Remaining: 0, Runs: 0,
	}
	empty := []pipeline.QueuePoolBalance{
		{TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 0},
	}
	covered := applyPlanToneCase(t, pipeline.ProjectionModeBuildNew, step, incoming, empty, "not_started")
	if covered.PlanTone != "fits" || !strings.Contains(covered.PlanToneText, "incoming output") {
		t.Fatalf("Build new incoming-covered root tone = %q (%q)", covered.PlanTone, covered.PlanToneText)
	}
	finishedCovered := applyPlanToneCase(t, pipeline.ProjectionModeBuildNew, step, incoming, empty, "finished")
	if finishedCovered.PlanTone != "finished-fits" {
		t.Fatalf("Build new finished incoming-covered root tone = %q (%q)",
			finishedCovered.PlanTone, finishedCovered.PlanToneText)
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
	// Synthetic fixtures with no stock-only pass still follow live remaining
	// runs, never physical stock, and never fabricate a reduced-need note.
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
	if line.PlanTone != "neutral" || !strings.Contains(line.PlanToneText, "Runs remaining") {
		t.Fatalf("missing stock-only positive residual = %q %q", line.PlanTone, line.PlanToneText)
	}
	if strings.Contains(line.PlanToneText, "effective") {
		t.Fatalf("missing stock-only fixture fabricated reduced note: %q", line.PlanToneText)
	}

	// Missing stock-only fields never make a finished step appear covered.
	shortBalances := []pipeline.QueuePoolBalance{
		{TypeID: 93030, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 50},
	}
	short := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spMissing, shortBalances, "finished")
	if short.PlanTone != "finished-short" {
		t.Fatalf("missing stock-only short fixture = %q %q", short.PlanTone, short.PlanToneText)
	}

	// With no stock-only pass, zero live runs is still authoritative coverage
	// (green/grey), independent of the missing physical stock fixture.
	coveredMissing := spMissing
	coveredMissing.Live = pipeline.StepSupplyQuantities{
		StepKey: step.Key, Requested: 100, AllocatedIncoming: 100, Remaining: 0, Runs: 0,
	}
	covered := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, coveredMissing, shortBalances, "not_started")
	if covered.PlanTone != "fits" || !strings.Contains(covered.PlanToneText, "incoming output") {
		t.Fatalf("missing stock-only covered fixture = %q %q", covered.PlanTone, covered.PlanToneText)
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

	// Covered parents can reduce live need even when physical stock is still
	// short. The note must use live requested demand, never stock-only demand.
	spPartial := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 93030,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 100, Runs: 10, Output: 100},
		Live:  pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 4, Remaining: 2, Runs: 10, Output: 100},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 70, AllocatedHangar: 2, Allocated: 2, Remaining: 2, Runs: 1, Output: 4,
		},
		StockOnlyCovered: false,
	}
	partialBalances := []pipeline.QueuePoolBalance{
		{TypeID: 93030, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 2},
	}
	partial := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, spPartial, partialBalances, "finished")
	if partial.Need != 100 || partial.PlanTone != "finished-short" ||
		!strings.Contains(partial.PlanToneText, "Finished · runs remaining") ||
		!strings.Contains(partial.PlanToneText, "effective 4 of 100 needed after covered parents") ||
		strings.Contains(partial.PlanToneText, "70") || strings.Contains(partial.PlanToneText, "stocked parents") {
		t.Fatalf("partial reduced short tone = need:%d tone:%q text:%q",
			partial.Need, partial.PlanTone, partial.PlanToneText)
	}
}

func TestPlanTonePositiveResidualAndStockCoveredStayIndependent(t *testing.T) {
	step := pipeline.Step{Key: "intermediate:93040", ProductID: 93040, Kind: "blueprint", Runs: 4, Output: 100, Need: 100}
	// Positive live runs cannot look covered, while StockCovered and the
	// stock-only Finish reason remain their own independent stock-pass facts.
	sp := pipeline.StepProjection{
		StepKey: step.Key, ProductID: 93040,
		Gross: pipeline.StepSupplyQuantities{StepKey: step.Key, Requested: 100, Runs: 4, Output: 100},
		Live: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 100, AllocatedHangar: 100, Remaining: 0, Runs: 2, Output: 50,
		},
		StockOnly: pipeline.StepSupplyQuantities{
			StepKey: step.Key, Requested: 100, AllocatedHangar: 100, Remaining: 0, Runs: 0,
		},
		StockOnlyCovered: true,
		CanStartSplit:    true,
	}
	balances := []pipeline.QueuePoolBalance{
		{TypeID: 93040, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 100},
	}
	line := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, sp, balances, "not_started")
	if line.PlanTone != "startable-split" || !strings.Contains(line.PlanToneText, "Runs remaining") {
		t.Fatalf("positive residual tone = %q (%q)", line.PlanTone, line.PlanToneText)
	}
	if !line.StockCovered || line.Covered {
		t.Fatalf("stock-only Finish and live coverage not independent: stocked=%v covered=%v",
			line.StockCovered, line.Covered)
	}
	finished := applyPlanToneCase(t, pipeline.ProjectionModeStockTarget, step, sp, balances, "finished")
	if finished.PlanTone != "finished-short" || !strings.Contains(finished.PlanToneText, "Finished · runs remaining") {
		t.Fatalf("positive residual finished tone = %q (%q)", finished.PlanTone, finished.PlanToneText)
	}
	if !finished.StockCovered {
		t.Fatalf("positive residual lost independent StockCovered: %+v", finished)
	}
}
