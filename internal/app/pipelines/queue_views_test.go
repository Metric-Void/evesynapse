package pipelines

import (
	"context"
	"database/sql"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
)

func TestArrangeLineGroupsMergedGroupedAndSort(t *testing.T) {
	groups := []lineGroup{
		{Key: "gas", Label: "Gas", Lines: []lineView{{Name: "Gas", State: "blocked", StockCovered: true, FinishEligible: true}}},
		{Key: "final", Label: "Final products", Lines: []lineView{
			{Name: "Final A", State: "finished", Status: "finished"},
			{Name: "Final B", State: "actionable"},
			{Name: "Final C", State: "running", Status: "started"},
		}},
	}
	grouped := arrangeLineGroups(groups, "grouped", "actionable")
	if len(grouped) != 2 || grouped[0].Key != "gas" || grouped[1].Key != "final" {
		t.Fatalf("grouped keys = %+v", grouped)
	}
	if grouped[0].Coordinate() != "gas" || grouped[0].Finishable != 1 {
		t.Fatalf("gas group = %+v", grouped[0])
	}
	if grouped[1].Lines[0].Name != "Final B" || grouped[1].Lines[1].Name != "Final C" || grouped[1].Lines[2].Name != "Final A" {
		t.Fatalf("actionable sort = %+v", grouped[1].Lines)
	}
	if grouped[1].Summary == "" || !strings.Contains(grouped[1].Summary, "1 actionable") {
		t.Fatalf("group summary = %q", grouped[1].Summary)
	}
	merged := arrangeLineGroups(groups, "merged", "finished")
	if len(merged) != 1 || merged[0].Key != "all" || merged[0].Label != "All steps" || len(merged[0].Lines) != 4 {
		t.Fatalf("merged group = %+v", merged)
	}
	if merged[0].Lines[0].Name != "Final A" {
		t.Fatalf("finished sort first = %+v", merged[0].Lines[0])
	}
	if merged[0].Coordinate() != "all" || merged[0].Finishable != 1 {
		t.Fatalf("merged group metadata = %+v", merged[0])
	}
	if got := (lineGroup{Label: "Legacy"}).Coordinate(); got != "Legacy" {
		t.Fatalf("legacy coordinate = %q", got)
	}
}

func TestArrangeLineGroupsFinishableUsesFinishEligibleNotStockCovered(t *testing.T) {
	groups := []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{
		{Name: "Physical stock only", Status: "not_started", StockCovered: true},
		{Name: "Zero live demand covered downstream", Status: "not_started", FinishEligible: true},
		{Name: "Already finished", Status: "finished", FinishEligible: true},
		{Name: "Incoming production allocated", Status: "not_started", FinishReason: "100 short before production"},
	}}}
	grouped := arrangeLineGroups(groups, "grouped", "")
	if grouped[0].Finishable != 1 {
		t.Fatalf("finishable = %d, want only unfinished FinishEligible step", grouped[0].Finishable)
	}
}

func projectionQuantities(runs, output int64) pipeline.StepSupplyQuantities {
	return pipeline.StepSupplyQuantities{Runs: runs, Output: output, Requested: output, Remaining: output}
}

func TestApplyQueuePlanDataUsesActualQuantitiesReservationsAndBlockers(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	gross := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
				Runs: 10, Output: 200, Need: 200, MaxRunsPerLine: 10, Seconds: 1000,
				Site: pipeline.Site{ID: 777, Name: "Raitaru One"}},
			{Key: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint",
				Runs: 5, Output: 50, Need: 50, MaxRunsPerLine: 5, Seconds: 500,
				Site: pipeline.Site{ID: 777, Name: "Raitaru One"}},
			{Key: "intermediate:35", ProductID: 35, Kind: "blueprint", Runs: 2, Output: 10, Need: 10, Site: pipeline.Site{ID: 777, Name: "Raitaru One"}},
			{Key: "intermediate:37", ProductID: 37, Kind: "blueprint", Runs: 2, Output: 10, Need: 10, Site: pipeline.Site{ID: 777, Name: "Raitaru One"}},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 100, DestinationID: 777},
			{ConsumerKey: "target:1", ProducerKey: "intermediate:35", ProductID: 35, Quantity: 10, DestinationID: 777},
			{ConsumerKey: "target:1", ProducerKey: "intermediate:37", ProductID: 37, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:2", ProducerKey: "intermediate:37", ProductID: 37, Quantity: 5, DestinationID: 777},
		},
		Lines: []pipeline.GrossLine{
			{StepKey: "target:1", LineKey: "slot:0", Signature: "sig", ProductID: 587, TargetID: 1, Runs: 10, Output: 200, Seconds: 1000},
			{StepKey: "target:2", LineKey: "slot:0", Signature: "sig2", ProductID: 11400, TargetID: 2, Runs: 5, Output: 50, Seconds: 500},
		},
	}
	live := pipeline.Layout{
		Steps: []pipeline.Step{
			{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint",
				Runs: 4, Output: 80, Need: 80, MaxRunsPerLine: 10, Seconds: 400,
				Site: pipeline.Site{ID: 777, Name: "Raitaru One"}},
			{Key: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint",
				Runs: 2, Output: 20, Need: 20, MaxRunsPerLine: 5, Seconds: 200,
				Site: pipeline.Site{ID: 777, Name: "Raitaru One"}},
			{Key: "intermediate:35", ProductID: 35, Kind: "blueprint", Runs: 0, Output: 0, Need: 0},
			{Key: "intermediate:37", ProductID: 37, Kind: "blueprint", Runs: 2, Output: 10, Need: 10, Site: pipeline.Site{ID: 777, Name: "Raitaru One"}},
		},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 40, DestinationID: 777},
			{ConsumerKey: "target:1", ProducerKey: "intermediate:35", ProductID: 35, Quantity: 4, DestinationID: 777},
			{ConsumerKey: "target:1", ProducerKey: "intermediate:37", ProductID: 37, Quantity: 5, DestinationID: 777},
			{ConsumerKey: "target:2", ProducerKey: "intermediate:37", ProductID: 37, Quantity: 5, DestinationID: 777},
		},
		Lines: []pipeline.GrossLine{
			{StepKey: "target:1", LineKey: "slot:0", Signature: "sig", ProductID: 587, TargetID: 1, Runs: 4, Output: 80, Seconds: 400},
			{StepKey: "target:2", LineKey: "slot:0", Signature: "sig2", ProductID: 11400, TargetID: 2, Runs: 2, Output: 20, Seconds: 200},
		},
	}
	projection := &pipeline.JobProjection{
		JobID: 1,
		Gross: gross, Live: live,
		Steps: map[string]pipeline.StepProjection{
			"target:1": {
				StepKey: "target:1", ProductID: 587, SiteID: 777, LocationID: 777,
				Gross: projectionQuantities(10, 200), Live: pipeline.StepSupplyQuantities{
					Requested: 200, AllocatedHangar: 120, AllocatedIncoming: 0, Remaining: 80,
					Runs: 4, Output: 80, BatchExcess: 0, LeftInPool: 0,
				},
				StockOnly: pipeline.StepSupplyQuantities{Runs: 0}, StockOnlyCovered: true,
			},
			"target:2": {
				StepKey: "target:2", ProductID: 11400, SiteID: 777, LocationID: 777,
				Gross: projectionQuantities(5, 50), Live: projectionQuantities(2, 20),
				StockOnly: pipeline.StepSupplyQuantities{Runs: 2}, StockOnlyCovered: false,
				FinishReason:  "2 short before production",
				StartableRuns: 2, CanStartSplit: true, CanStartAll: true,
			},
			"intermediate:35": {
				StepKey: "intermediate:35", ProductID: 35, SiteID: 777, LocationID: 777,
				Gross: projectionQuantities(2, 10), Live: projectionQuantities(0, 0), StockOnly: projectionQuantities(0, 0), StockOnlyCovered: true,
				FinishEligible: true,
			},
			"intermediate:37": {
				StepKey: "intermediate:37", ProductID: 37, SiteID: 777, LocationID: 777,
				Gross: projectionQuantities(2, 10), Live: projectionQuantities(2, 10), StockOnly: projectionQuantities(2, 10),
			},
		},
		Reservations: []pipeline.QueueReservation{
			// Projected output allocation to the root step.
			{StepKey: "target:1", ConsumerKey: "target:1", TypeID: 587, Quantity: 120, SourceKind: pipeline.Hangar,
				SourceLocationID: 888, SourceSiteID: 888, DestinationSiteID: 777, DestinationLocationID: 888,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, PriorJobID: 3, HangarID: 5, DivisionID: 2},
			// Pooled converted bought input with two contributing jobs.
			{StepKey: "", ConsumerKey: "target:1", TypeID: 34, Quantity: 10, SourceKind: pipeline.Production,
				SourceLocationID: 999, DestinationSiteID: 777, DestinationLocationID: 777,
				Evidence: []pipeline.SupplyEvidence{
					{JobID: 10, InstallerID: 1, Status: "ready", EndDate: t1},
					{JobID: 30, InstallerID: 3, Status: "active", EndDate: t2},
				},
				ETA: t2, PriorJobID: 4},
			// Made input fully covered for target:1.
			{StepKey: "intermediate:35", ConsumerKey: "target:1", TypeID: 35, Quantity: 4, SourceKind: pipeline.Hangar,
				SourceLocationID: 777, SourceSiteID: 777, DestinationSiteID: 777, DestinationLocationID: 777, OwnerKind: "character", OwnerID: 1},
			// Mixed target/component: target:2 gets all of product 37 from stock; target:1 only gets part.
			{StepKey: "intermediate:37", ConsumerKey: "target:2", TypeID: 37, Quantity: 5, SourceKind: pipeline.Hangar,
				SourceLocationID: 777, SourceSiteID: 777, DestinationSiteID: 777, DestinationLocationID: 777, OwnerKind: "character", OwnerID: 1},
			{StepKey: "intermediate:37", ConsumerKey: "target:1", TypeID: 37, Quantity: 2, SourceKind: pipeline.Hangar,
				SourceLocationID: 777, SourceSiteID: 777, DestinationSiteID: 777, DestinationLocationID: 777, OwnerKind: "character", OwnerID: 1},
		},
	}
	names := map[int64]string{587: "Rifter", 11400: "Jaguar", 34: "Tritanium", 35: "Comp35", 37: "Comp37"}
	locations := map[int64]string{777: "Raitaru One", 888: "Station X", 999: "Station Y"}
	lines := []lineView{
		{GrossLine: pipeline.GrossLine{StepKey: "target:1", LineKey: "step", Signature: "sig", ProductID: 587, TargetID: 1, Runs: 10, Output: 200, Seconds: 1000},
			Status: "finished", Split: "10"}, // manual status must not suppress blockers
		{GrossLine: pipeline.GrossLine{StepKey: "target:2", LineKey: "step", Signature: "sig2", ProductID: 11400, TargetID: 2, Runs: 5, Output: 50, Seconds: 500},
			Status: "not_started", Split: "5"},
	}
	applyQueuePlanData(lines, projection, names, locations)
	line := lines[0]
	if line.ResidualRuns != 4 || line.ResidualOutput != 80 || line.ResidualSeconds != 400 || !line.Shortened || line.Covered {
		t.Fatalf("root live quantities = %+v", line)
	}
	if !line.StockCovered || line.FinishEligible || line.ResidualSplit != "4" || line.Requested != 200 || line.AllocatedHangar != 120 || line.Remaining != 80 {
		t.Fatalf("root eligibility/facts = %+v", line)
	}
	if line.State != "finished" {
		t.Fatalf("manual state overridden: %q", line.State)
	}
	if line.Need != 200 || line.PlanTone != "finished-short" || !strings.Contains(line.PlanToneText, "Finished") {
		t.Fatalf("root Plan needs/tone = need:%d tone:%q text:%q", line.Need, line.PlanTone, line.PlanToneText)
	}
	inputs := map[int64]inputView{}
	for _, input := range line.Inputs {
		inputs[input.ProductID] = input
	}
	if input := inputs[34]; input.LiveQuantity != 30 || input.Blocker != "buy 30" {
		t.Fatalf("bought input allocation blocker = %+v", input)
	}
	if input := inputs[35]; input.LiveQuantity != 0 || input.Blocker != "" {
		t.Fatalf("covered made input blocker = %+v", input)
	}
	if input := inputs[37]; input.LiveQuantity != 3 || input.Blocker != "waiting for Comp37 (2 left)" {
		t.Fatalf("made input blocker = %+v", input)
	}
	if len(line.Blockers) != 2 {
		t.Fatalf("blockers visible despite finished status = %+v", line.Blockers)
	}
	if len(line.Provenance) != 4 { // output stock + incoming input + stock inputs 35,37
		t.Fatalf("provenance rows = %+v", line.Provenance)
	}
	var pooled *provenanceView
	for i := range line.Provenance {
		if line.Provenance[i].TypeID == 34 {
			pooled = &line.Provenance[i]
		}
	}
	if pooled == nil || pooled.Quantity != 10 {
		t.Fatalf("pooled provenance quantity must count once: %+v", pooled)
	}
	if len(pooled.JobList) != 2 || pooled.JobList[0].JobID != 10 || pooled.JobList[1].JobID != 30 {
		t.Fatalf("pooled provenance jobs = %+v", pooled.JobList)
	}
	if !strings.Contains(pooled.Timing, "2026-12-21 10:00") {
		t.Fatalf("pooled provenance latest ETA = %q", pooled.Timing)
	}
	if len(line.Jobs) != 2 || line.Jobs[0].JobID != 10 || line.Jobs[1].JobID != 30 {
		t.Fatalf("line jobs = %+v", line.Jobs)
	}
	// The other consumer in the mixed target/component case is fully covered.
	other := lines[1]
	if other.State != "actionable" || other.Need != 50 || other.StartableRuns != 2 ||
		!other.CanStartSplit || !other.CanStartAll || other.PlanTone != "startable-all" {
		t.Fatalf("target 2 state/readiness = %+v", other)
	}
	for _, input := range other.Inputs {
		if input.ProductID == 37 && (input.LiveQuantity != 0 || input.Blocker != "") {
			t.Fatalf("target 2 allocation leaked/per-consumer blocker wrong: %+v", input)
		}
	}
}

func TestApplyQueuePlanDataCoveredAndNeverInventsUnallocatedSupply(t *testing.T) {
	gross := pipeline.Layout{
		Steps: []pipeline.Step{{Key: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint", Runs: 2, Output: 2, Need: 2, Seconds: 200, Site: pipeline.Site{ID: 777}}},
		Edges: []pipeline.Edge{{ConsumerKey: "target:2", ProductID: 34, Quantity: 10}},
		Lines: []pipeline.GrossLine{{StepKey: "target:2", LineKey: "slot:0", ProductID: 11400, TargetID: 2, Runs: 2, Output: 2, Seconds: 200}},
	}
	stockOnly := pipeline.Layout{Steps: []pipeline.Step{{Key: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint"}}}
	live := pipeline.Layout{Steps: []pipeline.Step{{Key: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint"}}}
	projection := &pipeline.JobProjection{
		Gross: gross, Live: live,
		Steps: map[string]pipeline.StepProjection{
			"target:2": {
				StepKey: "target:2", ProductID: 11400, SiteID: 777, LocationID: 777,
				Gross: projectionQuantities(2, 2), Live: projectionQuantities(0, 0),
				StockOnly: projectionQuantities(0, 0), StockOnlyCovered: true, FinishEligible: true,
			},
		},
		Reservations: []pipeline.QueueReservation{{
			StepKey: "target:2", ConsumerKey: "target:2", TypeID: 11400, Quantity: 2, SourceKind: pipeline.Hangar,
			SourceLocationID: 777, SourceSiteID: 777, DestinationSiteID: 777, DestinationLocationID: 777,
			OwnerKind: "character", OwnerID: 1,
		}},
	}
	lines := []lineView{{GrossLine: pipeline.GrossLine{StepKey: "target:2", LineKey: "step", Signature: "sig", ProductID: 11400, TargetID: 2, Runs: 2, Output: 2, Seconds: 200}, Status: "not_started", Split: "2"}}
	applyQueuePlanData(lines, projection, map[int64]string{11400: "Jaguar"}, map[int64]string{777: "Home"})
	if !lines[0].Covered || lines[0].ResidualRuns != 0 || lines[0].ResidualSplit != "0" || lines[0].State != "covered" {
		t.Fatalf("covered line = %+v", lines[0])
	}
	if !lines[0].StockCovered || !lines[0].FinishEligible {
		t.Fatalf("covered line stock/finish eligibility = stocked:%v finish:%v", lines[0].StockCovered, lines[0].FinishEligible)
	}
	if len(lines[0].Provenance) != 1 || lines[0].Provenance[0].Quantity != 2 || lines[0].Provenance[0].Kind != "Stock" {
		t.Fatalf("covered provenance = %+v", lines[0].Provenance)
	}

	// Without any reservation, a StepProjection must not claim supply from a
	// raw pool even when the caller has selected lots.
	noReservation := &pipeline.JobProjection{
		Steps: projection.Steps,
	}
	lines2 := []lineView{{GrossLine: pipeline.GrossLine{StepKey: "target:2", LineKey: "step", Signature: "sig", ProductID: 11400, TargetID: 2, Runs: 2, Output: 2, Seconds: 200}, Status: "not_started", Split: "2"}}
	applyQueuePlanData(lines2, noReservation, map[int64]string{11400: "Jaguar"}, map[int64]string{777: "Home"})
	if len(lines2[0].Provenance) != 0 || len(lines2[0].Jobs) != 0 {
		t.Fatalf("unallocated supply shown as allocated: %+v / %+v", lines2[0].Provenance, lines2[0].Jobs)
	}
	// A nil projection leaves the gross row gross, never guessing coverage.
	lines3 := []lineView{{GrossLine: pipeline.GrossLine{StepKey: "target:2", LineKey: "step", Signature: "sig", ProductID: 11400, TargetID: 2, Runs: 2, Output: 2, Seconds: 200}, Status: "not_started", Split: "2"}}
	applyQueuePlanData(lines3, nil, map[int64]string{11400: "Jaguar"}, nil)
	if lines3[0].Covered || lines3[0].SupplyFacts || len(lines3[0].Provenance) != 0 {
		t.Fatalf("nil projection fabricated live data: %+v", lines3[0])
	}
	_ = stockOnly
}

func TestApplyQueuePlanDataRowTonesCoverEveryReadinessCase(t *testing.T) {
	type tc struct {
		name           string
		status         string
		onHand         int64
		incoming       int64
		need           int64
		grossRequested int64
		output         int64
		runs           int64
		startable      int64
		canSplit       bool
		canAll         bool
		liveRuns       int64
		covered        bool
		wantTone       string
		wantTextParts  []string
		wantState      string
		wantFits       bool
	}
	cases := []tc{
		{name: "finished covered stays grey with incoming", status: "finished", incoming: 1000, need: 100, covered: true, wantTone: "finished-fits", wantTextParts: []string{"Finished", "no remaining runs", "incoming output"}, wantState: "finished"},
		{name: "finished positive runs stays red with stock", status: "finished", onHand: 1000, need: 100, liveRuns: 2, wantTone: "finished-short", wantTextParts: []string{"Finished", "runs remaining"}, wantState: "finished"},
		{name: "unfinished covered by stock is green", status: "not_started", onHand: 100, need: 100, covered: true, wantTone: "fits", wantTextParts: []string{"Covered", "no remaining runs", "selected stock"}, wantState: "covered", wantFits: true},
		{name: "unfinished covered by incoming is green", status: "not_started", incoming: 1000, need: 100, covered: true, wantTone: "fits", wantTextParts: []string{"Covered", "no remaining runs", "incoming output"}, wantState: "covered"},
		{name: "started covered stays green manual running", status: "started", onHand: 100, need: 100, covered: true, wantTone: "fits", wantTextParts: []string{"Covered", "no remaining runs", "selected stock"}, wantState: "running", wantFits: true},
		{name: "started stock short with incoming coverage stays blue", status: "started", incoming: 1000, need: 100, covered: true, wantTone: "started-short", wantTextParts: []string{"Started", "supply short", "incoming output"}, wantState: "running"},
		{name: "started partly stocked with incoming coverage stays blue", status: "started", onHand: 40, incoming: 1000, need: 100, covered: true, wantTone: "started-short", wantTextParts: []string{"Started", "supply short", "selected stock and incoming output"}, wantState: "running"},
		{name: "started positive runs stays blue", status: "started", incoming: 1000, need: 100, liveRuns: 2, wantTone: "started-short", wantTextParts: []string{"Started", "runs remaining"}, wantState: "running"},
		{name: "not started positive can start all", status: "not_started", onHand: 0, incoming: 1000, need: 100, startable: 7, canAll: true, canSplit: true, liveRuns: 3, wantTone: "startable-all", wantTextParts: []string{"can start all"}, wantState: "actionable"},
		{name: "not started positive can start some", status: "not_started", onHand: 0, need: 100, startable: 2, canSplit: true, liveRuns: 3, wantTone: "startable-split", wantTextParts: []string{"at least one full split"}, wantState: "actionable"},
		{name: "not started positive cannot start", status: "not_started", onHand: 0, need: 100, startable: 39, liveRuns: 3, wantTone: "neutral", wantTextParts: []string{"no complete split"}, wantState: "blocked"},
		// Need is the normal-product gross need, never output, excess or runs.
		{name: "need ignores output and runs", status: "not_started", onHand: 100, need: 100, grossRequested: 100, output: 999, runs: 10, canAll: true, liveRuns: 1, wantTone: "startable-all", wantTextParts: []string{"can start all"}, wantState: "actionable", wantFits: true},
		{name: "need uses gross requested when set", status: "not_started", onHand: 50, need: 40, grossRequested: 50, output: 500, runs: 10, liveRuns: 1, wantTone: "neutral", wantTextParts: []string{"no complete split"}, wantState: "blocked", wantFits: true},
		{name: "need falls back to step need", status: "not_started", onHand: 100, need: 100, grossRequested: 0, output: 999, runs: 10, liveRuns: 1, wantTone: "neutral", wantTextParts: []string{"no complete split"}, wantState: "blocked", wantFits: true},
		{name: "zero need stays neutral even with stock", status: "not_started", onHand: 1000, need: 0, grossRequested: 0, output: 999, runs: 10, liveRuns: 1, wantTone: "neutral", wantTextParts: []string{"unknown"}, wantState: "blocked"},
	}
	for i, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			key := "target:" + strconv.Itoa(i+1)
			productID := int64(91000 + i)
			need := test.need
			requested := test.grossRequested
			if requested == 0 && test.grossRequested == 0 {
				requested = need
			}
			if test.name == "need falls back to step need" {
				requested = 0
			}
			liveRuns := test.liveRuns
			if test.covered {
				liveRuns = 0
			} else if liveRuns == 0 {
				liveRuns = 1
			}
			var allocatedHangar, allocatedIncoming int64
			if test.covered && need > 0 {
				allocatedHangar = min(need, test.onHand)
				allocatedIncoming = need - allocatedHangar
				if allocatedIncoming > test.incoming {
					allocatedIncoming = test.incoming
				}
			}
			gross := pipeline.Layout{
				Steps: []pipeline.Step{{
					Key: key, TargetID: int64(i + 1), ProductID: productID, Root: true, Kind: "blueprint",
					Runs: test.runs, Output: test.output, Need: need, Site: pipeline.Site{ID: 777},
				}},
				Lines: []pipeline.GrossLine{{StepKey: key, LineKey: "slot:0", ProductID: productID, TargetID: int64(i + 1), Runs: test.runs, Output: test.output, Seconds: 100}},
			}
			live := pipeline.Layout{Steps: []pipeline.Step{{Key: key, TargetID: int64(i + 1), ProductID: productID, Root: true, Kind: "blueprint", Runs: liveRuns, Output: liveRuns, Site: pipeline.Site{ID: 777}}}}
			sp := pipeline.StepProjection{
				StepKey: key, ProductID: productID, SiteID: 777, LocationID: 777,
				Gross:         pipeline.StepSupplyQuantities{Requested: requested, Runs: test.runs, Output: test.output},
				Live:          pipeline.StepSupplyQuantities{Requested: requested, AllocatedHangar: allocatedHangar, AllocatedIncoming: allocatedIncoming, Runs: liveRuns, Output: liveRuns},
				StartableRuns: test.startable, CanStartSplit: test.canSplit, CanStartAll: test.canAll,
			}
			projection := &pipeline.JobProjection{
				Gross: gross, Live: live,
				Steps: map[string]pipeline.StepProjection{key: sp},
				PoolBalances: []pipeline.QueuePoolBalance{
					{TypeID: productID, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: test.onHand},
					{TypeID: productID, LocationID: 888, Kind: pipeline.Production, InitialQuantity: test.incoming},
				},
			}
			lines := []lineView{{
				GrossLine: pipeline.GrossLine{StepKey: key, LineKey: "step", Signature: "sig", ProductID: productID, TargetID: int64(i + 1), Runs: test.runs, Output: test.output, Seconds: 100},
				Status:    test.status, Split: "10",
			}}
			applyQueuePlanData(lines, projection, map[int64]string{productID: "Product"}, map[int64]string{777: "Home", 888: "Station"})
			line := lines[0]
			if line.Need != need && test.name != "need uses gross requested when set" {
				t.Fatalf("Need = %d, want %d", line.Need, need)
			}
			if test.name == "need uses gross requested when set" && line.Need != requested {
				t.Fatalf("Need = %d, want gross requested %d", line.Need, requested)
			}
			if line.StartableRuns != test.startable || line.CanStartSplit != test.canSplit || line.CanStartAll != test.canAll {
				t.Fatalf("startability = runs:%d split:%v all:%v", line.StartableRuns, line.CanStartSplit, line.CanStartAll)
			}
			if line.PlanTone != test.wantTone {
				t.Fatalf("PlanTone = %q, want %q (text %q)", line.PlanTone, test.wantTone, line.PlanToneText)
			}
			for _, part := range test.wantTextParts {
				if !strings.Contains(line.PlanToneText, part) {
					t.Fatalf("PlanToneText %q missing %q", line.PlanToneText, part)
				}
			}
			if line.State != test.wantState {
				t.Fatalf("State = %q, want %q", line.State, test.wantState)
			}
			for status, variant := range line.ProgressVariants() {
				fresh := []lineView{{GrossLine: line.GrossLine, Status: status}}
				applyQueuePlanData(fresh, projection, nil, nil)
				if variant != (progressVariant{fresh[0].State, fresh[0].PlanTone, fresh[0].PlanToneText}) {
					t.Fatalf("client variant for %s diverges from fresh projection: %+v", status, variant)
				}
			}
			if test.wantFits && line.Stock.OnHand < line.Need {
				t.Fatalf("expected fitting stock: %+v", line.Stock)
			}
		})
	}

	// Unknown data is neutral: no projection at all, a missing step
	// projection, and missing stock data never invent a tone.
	unknownLine := func() lineView {
		return lineView{
			GrossLine: pipeline.GrossLine{StepKey: "target:9", LineKey: "step", Signature: "sig", ProductID: 92001, Runs: 1, Output: 10},
			Status:    "not_started",
		}
	}
	noProjection := []lineView{unknownLine()}
	applyQueuePlanData(noProjection, nil, nil, nil)
	if noProjection[0].Stock.Known || noProjection[0].SupplyFacts || noProjection[0].PlanTone != "" {
		t.Fatalf("nil projection tone data = %+v", noProjection[0])
	}
	missingStep := &pipeline.JobProjection{Gross: pipeline.Layout{Steps: []pipeline.Step{{Key: "target:9", ProductID: 92001, Need: 10}}}}
	missing := []lineView{unknownLine()}
	applyQueuePlanData(missing, missingStep, map[int64]string{92001: "Product"}, map[int64]string{777: "Home"})
	if missing[0].SupplyFacts || missing[0].PlanTone != "neutral" || !strings.Contains(missing[0].PlanToneText, "unknown") || missing[0].State != "" {
		t.Fatalf("missing step projection tone = %+v", missing[0])
	}
}

func TestApplyQueueStepDataAndPlanRowsMirrorProjection(t *testing.T) {
	step := stepView{Step: pipeline.Step{Key: "target:1", ProductID: 587}, Name: "Rifter",
		Inputs: []inputView{{Name: "Tritanium", ProductID: 34, Quantity: 100}}}
	lines := []lineView{{
		GrossLine:    pipeline.GrossLine{StepKey: "target:1", ProductID: 587, Runs: 10, Output: 200},
		ResidualRuns: 4, ResidualOutput: 80, ResidualSplit: "4", Shortened: true, State: "blocked",
		StockCovered: true, FinishEligible: true,
		Inputs:   []inputView{{ProductID: 34, Quantity: 100, LiveQuantity: 40, LiveKnown: true, Blocker: "buy 40", DestinationName: "Site A"}},
		Blockers: []string{"Tritanium: buy 40"}, Provenance: []provenanceView{{Kind: "Stock", TypeName: "Rifter", Quantity: 60}},
		Jobs: []jobEvidenceView{{JobID: 9, Status: "active"}},
	}}
	steps := []stepView{step}
	applyQueueStepData(steps, lines)
	if steps[0].LiveRuns != 4 || steps[0].LiveOutput != 80 || !steps[0].Shortened || steps[0].ResidualSplit != "4" ||
		!steps[0].StockCovered || !steps[0].FinishEligible ||
		steps[0].State != "blocked" || len(steps[0].Blockers) != 1 || len(steps[0].Provenance) != 1 || len(steps[0].Jobs) != 1 {
		t.Fatalf("step live data = %+v", steps[0])
	}
	if len(steps[0].Inputs) != 1 || !steps[0].Inputs[0].LiveKnown || steps[0].Inputs[0].LiveQuantity != 40 || steps[0].Inputs[0].Blocker != "buy 40" {
		t.Fatalf("step input live data = %+v", steps[0].Inputs)
	}

	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			"target:1": {StepKey: "target:1", ProductID: 587, Gross: projectionQuantities(10, 200), Live: projectionQuantities(4, 80), StockOnly: projectionQuantities(0, 0), StockOnlyCovered: true, FinishEligible: false},
		},
		Bought: []pipeline.BoughtQuantities{{TypeID: 34, Requested: 100, Remaining: 0}},
	}
	rows := []planRow{{TypeID: 587, Runs: 10, Produced: 200}, {TypeID: 34}}
	applyQueuePlanRows(rows, projection)
	if rows[0].LiveRuns != 4 || rows[0].LiveProduced != 80 || rows[0].Covered || !rows[0].StockCovered || !rows[0].LiveKnown {
		t.Fatalf("plan row live = %+v", rows[0])
	}
	if !rows[1].LiveKnown || !rows[1].Covered || rows[1].LiveRuns != 0 {
		t.Fatalf("bought row live = %+v", rows[1])
	}
}

func TestBuildPreparationViewGroupsTransfersAndShowsPooledJobs(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	steps := []stepView{
		{Step: pipeline.Step{Key: "target:1", ProductID: 587, Site: pipeline.Site{ID: 777, Name: "Factory"}}, Name: "Target One", DisplayName: "Target One"},
		{Step: pipeline.Step{Key: "target:2", ProductID: 11400, Site: pipeline.Site{ID: 0, Name: "Unbound Site"}}, Name: "Target Two", DisplayName: "Target Two", LiveOutput: 1, Shortened: true},
		{Step: pipeline.Step{Key: "intermediate:587", ProductID: 587, Site: pipeline.Site{ID: 777, Name: "Factory"}}, Name: "Rifter", DisplayName: "Rifter"},
	}
	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			"intermediate:587": {
				StepKey: "intermediate:587", ProductID: 587, SiteID: 777, LocationID: 777, Kind: "blueprint",
				Live: pipeline.StepSupplyQuantities{
					Requested: 7, AllocatedHangar: 7, Output: 7,
					Consumers: []pipeline.StepDemandQuantities{
						{ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 4, AllocatedHangar: 4},
						{ConsumerKey: "target:2", DestinationSiteID: 777, DestinationLocationID: 777, Requested: 3, AllocatedHangar: 3},
					},
				},
			},
			"target:2": {
				StepKey: "target:2", TargetID: 2, ProductID: 11400, Root: true, Kind: "blueprint",
				Live: pipeline.StepSupplyQuantities{
					Requested: 1, Remaining: 1, Runs: 1, Output: 1,
					Consumers: []pipeline.StepDemandQuantities{{ConsumerKey: "target:2", Requested: 1, Remaining: 1}},
				},
			},
		},
		Bought: []pipeline.BoughtQuantities{
			{TypeID: 34, Requested: 5, AllocatedIncoming: 5, Allocated: 5,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", DestinationSiteID: 777, DestinationLocationID: 777,
					Requested: 5, AllocatedIncoming: 5,
				}}},
			{TypeID: 35, Requested: 3, AllocatedIncoming: 3, Allocated: 3,
				Consumers: []pipeline.StepDemandQuantities{{
					ConsumerKey: "target:1", Requested: 3, AllocatedIncoming: 3,
				}}},
		},
		Reservations: []pipeline.QueueReservation{
			// Two divisions and two consumers share one physical route/type:
			// transfer quantity must sum to 7, retaining both consumers/details.
			{StepKey: "intermediate:587", ConsumerKey: "target:1", TypeID: 587, Quantity: 2, SourceKind: pipeline.Hangar,
				SourceSiteID: 888, SourceLocationID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 5, DivisionID: 2, Converted: true,
				Category: pipeline.ReprocessingScrap, SourceLots: []pipeline.StockConversionSource{{LotID: 1, Quantity: 4}}, PriorJobID: 4},
			{StepKey: "intermediate:587", ConsumerKey: "target:2", TypeID: 587, Quantity: 3, SourceKind: pipeline.Hangar,
				SourceSiteID: 888, SourceLocationID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 6, DivisionID: 3},
			{StepKey: "intermediate:587", ConsumerKey: "target:1", TypeID: 587, Quantity: 2, SourceKind: pipeline.Hangar,
				SourceSiteID: 888, SourceLocationID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 5, DivisionID: 2, Converted: true,
				Category: pipeline.ReprocessingScrap, SourceLots: []pipeline.StockConversionSource{{LotID: 1, Quantity: 4}}},
			// Pooled incoming lot with two jobs and latest ETA.
			{StepKey: "", ConsumerKey: "target:1", TypeID: 34, Quantity: 5, SourceKind: pipeline.Production,
				SourceLocationID: 999, DestinationSiteID: 777, DestinationLocationID: 777, NeedsShipping: true,
				Evidence: []pipeline.SupplyEvidence{
					{JobID: 55, InstallerID: 7, Status: "active", EndDate: t1},
					{JobID: 56, InstallerID: 8, Status: "ready", EndDate: t2},
				},
				ETA: t2},
			// Two unknown-destination reservations for the same type/consumer
			// are still pooled once, never shown as ready.
			{StepKey: "", ConsumerKey: "target:1", TypeID: 35, Quantity: 1, SourceKind: pipeline.Production, LocationUnknown: true,
				Evidence: []pipeline.SupplyEvidence{{JobID: 57, Status: "ready"}}},
			{StepKey: "", ConsumerKey: "target:1", TypeID: 35, Quantity: 2, SourceKind: pipeline.Production, LocationUnknown: true,
				Evidence: []pipeline.SupplyEvidence{{JobID: 58, Status: "ready"}}},
		},
		PoolBalances: []pipeline.QueuePoolBalance{{
			TypeID: 587, LocationID: 888, Kind: pipeline.Hangar,
			InitialQuantity: 10, PriorUsed: 3, UsedByJob: 7, RemainingQuantity: 0,
		}},
	}
	names := map[int64]string{587: "Rifter", 11400: "Jaguar", 34: "Tritanium", 35: "Pyerite"}
	locations := map[int64]string{888: "Station X", 999: "Station Y", 777: "Factory"}
	view := buildPreparationView(steps, projection, names, locations, map[int64]string{4: "Earlier Job"})
	items := map[int64]preparationItemView{}
	for _, item := range view.Items {
		items[item.TypeID] = item
	}

	// Grouped transfer: one physical route/type, both divisions, conversion
	// detail and an earlier job link by name (never a numeric job dump).
	rifter, ok := items[587]
	if !ok || len(rifter.Sites) != 1 {
		t.Fatalf("rifter preparation = %+v", items[587])
	}
	transferSite := rifter.Sites[0]
	if transferSite.Requested != 7 || transferSite.StockHere != 0 || transferSite.StockElsewhere != 7 ||
		len(transferSite.Transfers) != 1 || rifter.TransferQuantity != 7 {
		t.Fatalf("grouped transfer site = %+v item=%+v", transferSite, rifter)
	}
	tr := transferSite.Transfers[0]
	if tr.Quantity != 7 || tr.From != "Station X" || tr.To != "Factory" ||
		len(tr.Consumers) != 2 || tr.Consumers[0] != "Target One" || tr.Consumers[1] != "Target Two" {
		t.Fatalf("grouped transfer = %+v", tr)
	}
	for _, want := range []string{"division 2", "division 3", "processed stock", "scrap"} {
		if !strings.Contains(tr.Detail+" "+tr.Conversion, want) {
			t.Fatalf("transfer detail/conversion %q %q missing %q", tr.Detail, tr.Conversion, want)
		}
	}
	if strings.Contains(tr.Detail, "job #") || strings.Contains(tr.Detail, "installer") {
		t.Fatalf("transfer leaked job/installer id: %q", tr.Detail)
	}
	if len(transferSite.EarlierJobs) != 1 || transferSite.EarlierJobs[0].Name != "Earlier Job" ||
		transferSite.EarlierJobs[0].Href == "" || strings.Contains(transferSite.EarlierJobs[0].Name, "4") {
		t.Fatalf("earlier job link = %+v", transferSite.EarlierJobs)
	}

	// Pooled incoming lot: active+ready status, latest ETA and future shipment.
	tritanium, ok := items[34]
	if !ok || len(tritanium.Sites) != 1 {
		t.Fatalf("pooled incoming preparation = %+v", items[34])
	}
	inboundSite := tritanium.Sites[0]
	if len(inboundSite.Inbound) != 1 || len(inboundSite.Transfers) != 1 {
		t.Fatalf("pooled incoming site = %+v", inboundSite)
	}
	future := inboundSite.Inbound[0]
	if future.Quantity != 5 || future.Status != "active, ready" ||
		!strings.Contains(future.Timing, "2026-12-21 10:00") || future.Reason != "future shipment" {
		t.Fatalf("pooled future status/eta = %+v", future)
	}
	if len(inboundSite.Transfers) != 1 || inboundSite.Transfers[0].Quantity != 5 ||
		inboundSite.Transfers[0].Timing != "2026-12-21 10:00 UTC" ||
		inboundSite.Transfers[0].From != "Station Y" || inboundSite.Transfers[0].To != "Factory" {
		t.Fatalf("pooled future shipment = %+v", inboundSite.Transfers)
	}

	// Unknown destination: both reservations pool to 3 once, with no transfer
	// and an unresolved status rather than ready.
	pyerite, ok := items[35]
	if !ok || len(pyerite.Sites) != 1 {
		t.Fatalf("unknown destination preparation = %+v", items[35])
	}
	unknownSite := pyerite.Sites[0]
	if !unknownSite.Unknown || unknownSite.Requested != 3 || unknownSite.AllocatedIncoming != 3 ||
		len(unknownSite.Transfers) != 0 || len(unknownSite.Inbound) != 1 || unknownSite.Inbound[0].Quantity != 3 {
		t.Fatalf("unknown destination site = %+v", unknownSite)
	}
	if !strings.Contains(unknownSite.Status, "Location unknown") || strings.Contains(unknownSite.Status, "Ready") {
		t.Fatalf("unknown destination status = %q", unknownSite.Status)
	}

	// Unbound production site stays visible as location unknown.
	jaguar, ok := items[11400]
	if !ok || len(jaguar.Sites) != 1 || !jaguar.Sites[0].Unknown {
		t.Fatalf("unbound production preparation = %+v", items[11400])
	}
	if !strings.Contains(jaguar.Sites[0].Status, "Production location unknown for Unbound Site") {
		t.Fatalf("unbound production status = %q", jaguar.Sites[0].Status)
	}

	if view := buildPreparationView(steps, nil, names, locations); len(view.Items) != 0 {
		t.Fatalf("nil projection should not synthesize preparation: %+v", view)
	}
}

func TestStep9TemplateRendersGroupActionsAndPreparation(t *testing.T) {
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	end := time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped", PlanSort: "actionable",
		Progress:    map[int64]progressSummary{5: {Total: 1}},
		SupplyNotes: []string{"character 1 asset snapshot is stale"},
		LineGroups: []lineGroup{{Key: string(pipeline.GroupComponents), Label: "Components", Finishable: 1, Summary: "1 actionable · 1 blocked", Lines: []lineView{{
			GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93001", LineKey: "step", Signature: "sig", ProductID: 93001, TargetID: 99, Runs: 10, Output: 200, Seconds: 1000},
			DisplayName: "Module", Name: "Module", Kind: "blueprint", Split: "10", Status: "not_started", State: "actionable",
			ResidualRuns: 4, ResidualOutput: 80, ResidualSplit: "4", Shortened: true, StockCovered: true, FinishEligible: true, Covered: true,
			Inputs:      []inputView{{Name: "Tritanium", ProductID: 34, Quantity: 100, LiveQuantity: 40, LiveKnown: true, ProducerKey: "intermediate:93001", Blocker: "buy 40"}},
			Blockers:    []string{"Tritanium: buy 40"},
			Provenance:  []provenanceView{{Kind: "Incoming", TypeName: "Module", Quantity: 3, Incoming: true, JobID: 8, InstallerID: 4, Status: "ready", Timing: "2026-12-21 09:30 UTC"}},
			Jobs:        []jobEvidenceView{{JobID: 8, InstallerID: 4, Status: "ready", EndDate: end}},
			SupplyFacts: true, Requested: 200, AllocatedHangar: 120, AllocatedIncoming: 80, Remaining: 0,
			Need: 200, StartableRuns: 3, CanStartSplit: true, CanStartAll: false,
			PlanTone: "startable-split", PlanToneText: "Stock short · at least one full split can start",
			Note: "Saved historical note",
		}}}},
	}
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	html := out.String()
	for _, want := range []string{
		"Grouped", "Merged", "Actionable", "Blocked", "Finish stock-covered steps (1)", "Group actions",
		`name="action" value="finish_covered"`, `name="group" value="components"`,
		"Fits stock", "Finish steps with nothing left to make and no incoming units assigned to them", "Eligible: nothing left to make or receive.", "Saved note: Saved historical note",
		"pipeline-plan-product", "pipeline-plan-tip-content",
		"pipeline-line-blockers", "Tritanium: buy 40",
		"character 1 asset snapshot is stale",
		"pipeline-plan-key-intermediate:93001",
		"<th>Runs</th>", "200 needed", "3 startable", `class="pipeline-line-run-sub"`,
		`data-pipeline-tone="startable-split"`,
		"Stock short · at least one full split can start",
		"pipeline-tone-help", "Row colors", "pipeline-tone-legend",
		"Grey: finished, no remaining runs", "Red: finished, runs remaining",
		"Green: covered, no remaining runs", "Blue: started, runs remaining or stock short with incoming coverage",
		"Orange: at least one full split", "Neutral: unknown or no complete split",
		"Row colors follow the Runs column: remaining live runs after selected stock, incoming output and covered parents in queue order. Grey finished and green covered rows have no runs left, but that does not mean the products are physically on hand. Finished rows with runs remaining are red. Started rows with runs remaining, or with current supply short and covered by incoming output, are blue; started rows already covered by stock are green. Other unfinished rows use physical hangar startability. Each step's shared ingredients are counted independently for startability.",
		`aria-current="true"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("plan template missing %q", want)
		}
	}
	for _, gone := range []string{
		"ESI job #8", "installer 4", "Supply used", "pipeline-line-jobs", "pipeline-line-provenance",
		"pipeline-line-facts", "pipeline-line-target", "target 99",
		"Requested 200", "allocated stock 120", "allocated incoming 80", "remaining 0",
	} {
		if strings.Contains(html, gone) {
			t.Fatalf("plan template still renders removed row detail %q", gone)
		}
	}
	// The product cell stays icon, name and note; one terse indicator sits in Status.
	productCell := html[strings.Index(html, `<td><span class="pipeline-anchor" id="pipeline-plan-key-intermediate:93001">`):]
	if end := strings.Index(productCell, "</td>"); end >= 0 {
		productCell = productCell[:end]
	}
	if strings.Contains(productCell, "pipeline-badge") {
		t.Fatalf("plan product cell should have no badge: %s", productCell)
	}
	statusAt := strings.Index(html, `class="pipeline-status is-`)
	statusCell := html[statusAt:]
	if end := strings.Index(statusCell, "</td>"); end >= 0 {
		statusCell = statusCell[:end]
	}
	if !strings.Contains(statusCell, `class="pipeline-status is-not_started pipeline-plan-status"`) ||
		!strings.Contains(statusCell, `data-pipeline-plan-tip-trigger`) ||
		!strings.Contains(statusCell, `aria-describedby="pipeline-plan-status-tip-intermediate:93001"`) {
		t.Fatalf("plan status cell should be a focusable status tooltip trigger: %s", statusCell)
	}
	if strings.Contains(statusCell, "pipeline-badge") || strings.Contains(statusCell, "pipeline-state") {
		t.Fatalf("plan status cell should not carry visible duplicate state badges: %s", statusCell)
	}
	for _, want := range []string{"Manual status", "State", "Fits stock", "Finish</dt><dd>Eligible: nothing left to make or receive.</dd>", "pipeline-plan-status-facts"} {
		if !strings.Contains(statusCell, want) {
			t.Fatalf("plan status tooltip missing %q: %s", want, statusCell)
		}
	}
	// Preparation view renders one consolidated table: grouped transfer and
	// conversion details, the combined elsewhere/inbound tooltip, pooled
	// future ETA and unresolved locations, with no earlier-jobs column.
	v.View = "preparation"
	prepItems := []preparationItemView{{
		TypeID: 93001, Name: "Module", Requested: 15, AllocatedHangar: 9, AllocatedIncoming: 5,
		TransferQuantity: 9, HasTransfer: true, HasUnknown: true,
		Sites: []preparationSiteView{
			{
				SiteName: "Factory", Consumer: "Module, Component", Requested: 9, AllocatedHangar: 9,
				StockElsewhere: 9, StockElsewhereAt: []stockLocationView{{Location: "Station X", Quantity: 9}},
				Conversion: "processed stock · scrap",
				Transfers: []preparationTransferView{{
					TypeID: 93001, Name: "Module", Quantity: 9, From: "Station X", To: "Factory",
					Status: "pending", Timing: "available now", Conversion: "processed stock · scrap",
					Detail: "pilot · division 2", Consumers: []string{"Module", "Component"},
				}},
				EarlierJobs: []preparationJobView{{ID: 4, Name: "Earlier Job", Href: "/industry/pipelines/?job=4&view=preparation"}},
				Conditions:  []string{"Transfer 9"}, Status: "Transfer 9",
			},
			{
				SiteName: "Station Y", Consumer: "Module", Requested: 5, AllocatedIncoming: 5,
				Inbound: []preparationInboundView{{
					Quantity: 5, Source: "Factory", Reason: "future shipment", Status: "active, ready", Timing: "2026-12-21 10:00 UTC",
				}},
				Conditions: []string{"Future shipment 5"}, Status: "Future shipment 5",
			},
			{
				SiteName: "location unknown (Unbound Site)", Unknown: true, Requested: 1,
				Conditions: []string{"Location unknown", "Production location unknown for Unbound Site"},
				Status:     "Location unknown · Production location unknown for Unbound Site",
			},
		},
	}}
	v.Preparation = preparationView{Items: prepItems, Rows: preparationRowViews(prepItems)}
	out.Reset()
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	prep := out.String()
	if strings.Contains(html, "Preparation is still in progress") {
		t.Fatal("stale Preparation caption remains")
	}
	for _, want := range []string{
		`id="pipeline-preparation"`, `class="mk-table pipeline-preparation-table"`,
		`data-pipeline-prep-sort="site"`, `data-pipeline-plan-tip-trigger`,
		"Stock elsewhere / inbound",
		`data-pipeline-filter="preparation"`, "Module", "Factory", "Station X", "Station Y",
		"Transfer 9", "processed stock", "scrap",
		"location unknown", "Unbound Site", "active, ready", "2026-12-21 10:00 UTC",
		"from Factory", "0 / 5", "Inbound · 5",
	} {
		if !strings.Contains(prep, want) {
			t.Fatalf("preparation template missing %q", want)
		}
	}
	for _, gone := range []string{"#55", "#56", "installer 7", "installer 8", "job #4", "pilot 1", `<h4 class="pipeline-sub-head">Transfers</h4>`, `<h4 class="pipeline-sub-head">Future deliveries</h4>`, "Earlier jobs", "Earlier Job", `href="/industry/pipelines/?job=4&amp;view=preparation"`, "pipeline-prep-item"} {
		if strings.Contains(prep, gone) {
			t.Fatalf("preparation template still renders legacy detail %q", gone)
		}
	}
}

func TestRequestedPlanGroupAndSort(t *testing.T) {
	request := func(target string) *http.Request { return httptest.NewRequest(http.MethodGet, target, nil) }
	if got := requestedPlanGroup(request("/industry/pipelines/?job=1")); got != "grouped" {
		t.Fatalf("default group = %q", got)
	}
	if got := requestedPlanGroup(request("/industry/pipelines/?job=1&group=merged")); got != "merged" {
		t.Fatalf("merged group = %q", got)
	}
	if got := requestedPlanGroup(request("/industry/pipelines/?job=1&group=bogus")); got != "grouped" {
		t.Fatalf("invalid group = %q", got)
	}
	for _, sortMode := range []string{"actionable", "blocked", "running", "finished"} {
		if got := requestedPlanSort(request("/industry/pipelines/?job=1&sort=" + sortMode)); got != sortMode {
			t.Fatalf("sort %q = %q", sortMode, got)
		}
	}
	if got := requestedPlanSort(request("/industry/pipelines/?job=1&sort=bogus")); got != "" {
		t.Fatalf("invalid sort = %q", got)
	}
}

func stockTestLine(stepKey string, productID, displayID int64, name, displayName string) lineView {
	return lineView{
		GrossLine: pipeline.GrossLine{
			StepKey: stepKey, LineKey: "step", Signature: "sig", ProductID: productID,
			Runs: 1, Output: 10, Seconds: 100,
		},
		Name: name, DisplayName: displayName, DisplayProductID: displayID,
		Kind: "blueprint", Split: "1", Status: "not_started",
	}
}

func TestApplyQueuePlanDataStockUsesAvailablePoolBalancesByLocation(t *testing.T) {
	gross := pipeline.Layout{
		Steps: []pipeline.Step{{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint", Runs: 1, Output: 10, Site: pipeline.Site{ID: 777}}},
		Lines: []pipeline.GrossLine{{StepKey: "target:1", LineKey: "slot:0", ProductID: 587, TargetID: 1, Runs: 1, Output: 10, Seconds: 100}},
	}
	unknownLoc := int64(8_000_000_000_000_000_007)
	projection := &pipeline.JobProjection{
		JobID: 1, Mode: pipeline.ProjectionModeBuildNew,
		Gross: gross,
		Steps: map[string]pipeline.StepProjection{
			"target:1": {StepKey: "target:1", ProductID: 587, SiteID: 777, LocationID: 777,
				// Build new needs none of the hangar stock for its root; the
				// available quantity must still show it.
				Live: pipeline.StepSupplyQuantities{Requested: 10, Remaining: 10, Runs: 1, Output: 10}},
			// A later line with no step projection still shows its own stock.
		},
		PoolBalances: []pipeline.QueuePoolBalance{
			// Initial 100 - PriorUsed 30 = 70 available, even though this job
			// uses 20 and 50 remains. RemainingQuantity must not be used.
			{TypeID: 587, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 100, PriorUsed: 30, UsedByJob: 20, RemainingQuantity: 50},
			{TypeID: 587, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 25, PriorUsed: 0, UsedByJob: 5, RemainingQuantity: 20},
			{TypeID: 587, LocationID: 999, Kind: pipeline.Production, InitialQuantity: 40, PriorUsed: 15, UsedByJob: 10, RemainingQuantity: 15},
			{TypeID: 587, LocationID: unknownLoc, Kind: pipeline.Production, InitialQuantity: 12, PriorUsed: 2, UsedByJob: 0, RemainingQuantity: 10},
			// Another product at the same locations must not leak into 587.
			{TypeID: 11400, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 500},
			// A product this job does not need at all still reports all
			// selected supply in a Build new job.
			{TypeID: 11400, LocationID: 888, Kind: pipeline.Hangar, InitialQuantity: 33, UsedByJob: 0, RemainingQuantity: 33},
		},
	}
	locations := map[int64]string{777: "Home Raitaru", 888: "Station X", 999: "Station Y"}
	lines := []lineView{
		stockTestLine("target:1", 587, 587, "Rifter", "Rifter"),
		stockTestLine("unrelated:2", 11400, 11400, "Jaguar", "Jaguar"),
	}
	applyQueuePlanData(lines, projection, map[int64]string{587: "Rifter", 11400: "Jaguar"}, locations)

	stock := lines[0].Stock
	if !stock.Known || stock.OnHand != 95 || stock.Incoming != 35 {
		t.Fatalf("available stock = %+v, want on-hand 95 incoming 35", stock)
	}
	if len(stock.OnHandLocations) != 2 || stock.OnHandLocations[0] != (stockLocationView{"Home Raitaru", 70}) ||
		stock.OnHandLocations[1] != (stockLocationView{"Station X", 25}) {
		t.Fatalf("on-hand locations = %+v", stock.OnHandLocations)
	}
	if len(stock.IncomingLocations) != 2 || stock.IncomingLocations[0] != (stockLocationView{"Station Y", 25}) ||
		stock.IncomingLocations[1] != (stockLocationView{"location unknown", 10}) {
		t.Fatalf("incoming locations = %+v", stock.IncomingLocations)
	}

	// Even a product absent from Steps and unused by this job shows every
	// available quantity from the pool balances.
	other := lines[1].Stock
	if !other.Known || other.OnHand != 533 || other.Incoming != 0 {
		t.Fatalf("unused product stock = %+v", other)
	}

	// Known empty is a real answer: (Known true, totals zero, no locations).
	emptyProjection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{}, PoolBalances: []pipeline.QueuePoolBalance{
			{TypeID: 11400, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 1},
		},
	}
	empty := []lineView{stockTestLine("target:3", 587, 587, "Rifter", "Rifter")}
	applyQueuePlanData(empty, emptyProjection, map[int64]string{587: "Rifter"}, locations)
	if !empty[0].Stock.Known || empty[0].Stock.OnHand != 0 || empty[0].Stock.Incoming != 0 ||
		len(empty[0].Stock.OnHandLocations) != 0 || len(empty[0].Stock.IncomingLocations) != 0 {
		t.Fatalf("known empty stock = %+v", empty[0].Stock)
	}

	// Without a projection stock is unknown rather than a fabricated 0/0.
	unknown := []lineView{stockTestLine("target:3", 587, 587, "Rifter", "Rifter")}
	applyQueuePlanData(unknown, nil, map[int64]string{587: "Rifter"}, locations)
	if unknown[0].Stock.Known {
		t.Fatalf("nil projection fabricated stock: %+v", unknown[0].Stock)
	}
}

func TestApplyQueuePlanDataStockUsesLogicalProductForUnrefinedRoute(t *testing.T) {
	gross := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "intermediate:16667", ProductID: 16667, RecipeID: 46199, Kind: "reaction",
			Unrefined: &pipeline.UnrefinedBatch{Pair: pipeline.ReactionPair{
				ProductID: 16667, NormalFormula: 46176, RawFormula: 46199, RawProductID: 29661,
			}},
		}},
		Lines: []pipeline.GrossLine{{StepKey: "intermediate:16667", LineKey: "slot:0", ProductID: 16667, Runs: 5, Output: 200, Seconds: 100}},
	}
	projection := &pipeline.JobProjection{
		Gross: gross,
		Steps: map[string]pipeline.StepProjection{
			"intermediate:16667": {StepKey: "intermediate:16667", ProductID: 16667, SiteID: 777, LocationID: 777},
		},
		PoolBalances: []pipeline.QueuePoolBalance{
			// Converted normal product pool (what the queue actually allocates).
			{TypeID: 16667, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 200, UsedByJob: 100, RemainingQuantity: 100},
			// Raw item pool must not be mistaken for the logical product row.
			{TypeID: 29661, LocationID: 777, Kind: pipeline.Hangar, InitialQuantity: 5},
		},
	}
	names := map[int64]string{16667: "Neo Mercurite", 29661: "Unrefined Neo Mercurite"}
	lines := []lineView{stockTestLine("intermediate:16667", 16667, 29661, "Neo Mercurite", "Unrefined Neo Mercurite")}
	steps := gross.Steps
	applyLineNamesAndConversions(lines, steps, names)
	applyQueuePlanData(lines, projection, names, map[int64]string{777: "Home Raitaru"})
	if lines[0].DisplayName != "Unrefined Neo Mercurite" || lines[0].DisplayProductID != 29661 || lines[0].ProductID != 16667 {
		t.Fatalf("unrefined display identity = %+v", lines[0])
	}
	if !lines[0].Stock.Known || lines[0].Stock.OnHand != 200 || lines[0].Stock.Incoming != 0 {
		t.Fatalf("unrefined route stock = %+v, want logical product 200 on hand", lines[0].Stock)
	}
	if len(lines[0].Stock.OnHandLocations) != 1 || lines[0].Stock.OnHandLocations[0] != (stockLocationView{"Home Raitaru", 200}) {
		t.Fatalf("unrefined route stock locations = %+v", lines[0].Stock.OnHandLocations)
	}
}

func TestQueueLocationNamesUsesRenderTransactionOnly(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_stations(station_id,name,system_id) VALUES(60001,'Jita IV',30000142),(60002,'Jita IV',30000142);
		INSERT INTO structure_names(structure_id,name) VALUES(50001,'Home Raitaru')`); err != nil {
		t.Fatal(err)
	}
	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			"target:1": {StepKey: "target:1", SiteID: 50001, LocationID: 50001},
		},
		Reservations: []pipeline.QueueReservation{
			{SourceLocationID: 60001, SourceSiteID: 60001, DestinationLocationID: 50001, DestinationSiteID: 50001},
		},
		// An unallocated pool at a station no step or reservation touches
		// still needs its stored name for the Plan stock tooltip.
		PoolBalances: []pipeline.QueuePoolBalance{
			{TypeID: 34, LocationID: 60002, Kind: pipeline.Hangar, InitialQuantity: 10},
		},
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	names := (page{}).queueLocationNames(ctx, tx, projection, []db.UserIndustryFacility{{
		ID: 42, Name: "Saved Facility", StructureID: sql.NullInt64{Int64: 60003, Valid: true},
	}})
	if names[60001] != "Jita IV" || names[50001] != "Home Raitaru" || names[42] != "Saved Facility" ||
		names[60002] != "Jita IV" || names[60003] != "Saved Facility" {
		t.Fatalf("resolved location names = %+v", names)
	}
	if _, exists := names[999999]; exists {
		t.Fatalf("unknown location fabricated a name: %+v", names)
	}
	if got := locationLabel(60003761, names); got != "Location #60003761" {
		t.Fatalf("known unmapped physical location fallback = %q", got)
	}
	if got := locationLabel(0, names); got != "location unknown" {
		t.Fatalf("zero location label = %q", got)
	}
	if got := locationLabel(8_000_000_000_000_000_001, names); got != "location unknown" {
		t.Fatalf("synthetic unresolved location label = %q", got)
	}
}

func TestQueueProjectionFeedsPlanViewQuantitiesAndIncomingEvidence(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	_, _ = finishTestJob(t, s, userID, true)
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	end := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	supply := []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Production, Quantity: 1,
		Evidence:   []pipeline.SupplyEvidence{{JobID: 55, InstallerID: 7, Status: "ready", EndDate: end}},
		SourceJobs: []pipeline.ProductionConversionSource{{JobID: 55, Quantity: 1}}, ETA: end,
	}}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	projections, err := s.ProjectQueue(ctx, tx, userID, jobs, supply)
	if err != nil {
		t.Fatal(err)
	}
	if len(projections) != 1 {
		t.Fatalf("projection count = %d", len(projections))
	}
	projection := &projections[0]
	lines := pipeline.StepProgressLines(projection.Gross.Lines)
	var rootKey string
	for _, line := range lines {
		if strings.HasPrefix(line.StepKey, "target:") {
			rootKey = line.StepKey
		}
	}
	if rootKey == "" {
		t.Fatal("no root step in projection")
	}
	views := make([]lineView, 0, len(lines))
	for _, line := range lines {
		views = append(views, lineView{GrossLine: line, Status: "not_started", Split: "2"})
	}
	names, _, err := loadLayoutNames(ctx, tx, projection.Gross)
	if err != nil {
		t.Fatal(err)
	}
	applyQueuePlanData(views, projection, names, map[int64]string{777: "Factory"})
	var root *lineView
	for i := range views {
		if views[i].StepKey == rootKey {
			root = &views[i]
		}
	}
	if root == nil {
		t.Fatal("root row missing")
	}
	if root.ResidualRuns != 1 || root.ResidualOutput != 1 || !root.Shortened || root.Covered {
		t.Fatalf("root live quantities = %+v", root)
	}
	if !root.SupplyFacts || root.Requested != 2 || root.AllocatedIncoming != 1 || root.Remaining != 1 {
		t.Fatalf("root supply facts = %+v", root)
	}
	if len(root.Provenance) != 1 || root.Provenance[0].Kind != "Incoming" || root.Provenance[0].JobID != 55 ||
		root.Provenance[0].Quantity != 1 || root.Provenance[0].Status != "ready" {
		t.Fatalf("root provenance = %+v", root.Provenance)
	}
	if len(root.Jobs) != 1 || root.Jobs[0].JobID != 55 || !root.Jobs[0].EndDate.Equal(end) {
		t.Fatalf("root jobs = %+v", root.Jobs)
	}
}

func TestApplyQueuePlanDataTimeUsesLongestLiveLineNotSum(t *testing.T) {
	liveLines := []pipeline.GrossLine{
		{StepKey: "target:1", LineKey: "slot:0", ProductID: 587, TargetID: 1, Runs: 10, Output: 10, Seconds: 1000},
		{StepKey: "target:1", LineKey: "slot:1", ProductID: 587, TargetID: 1, Runs: 10, Output: 10, Seconds: 900},
		{StepKey: "target:1", LineKey: "slot:2", ProductID: 587, TargetID: 1, Runs: 10, Output: 10, Seconds: 800},
		{StepKey: "target:1", LineKey: "slot:3", ProductID: 587, TargetID: 1, Runs: 10, Output: 10, Seconds: 700},
		{StepKey: "target:1", LineKey: "slot:4", ProductID: 587, TargetID: 1, Runs: 10, Output: 10, Seconds: 600},
	}
	live := pipeline.Layout{
		Steps: []pipeline.Step{{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint", Runs: 50, Output: 50, Seconds: 4000}},
		Lines: liveLines,
	}
	gross := pipeline.Layout{
		Steps: []pipeline.Step{{Key: "target:1", TargetID: 1, ProductID: 587, Root: true, Kind: "blueprint", Runs: 50, Output: 50, Seconds: 4000}},
	}
	newProjection := func(runs, output int64) *pipeline.JobProjection {
		return &pipeline.JobProjection{
			Gross: gross, Live: live,
			Steps: map[string]pipeline.StepProjection{
				"target:1": {
					StepKey: "target:1", ProductID: 587,
					Gross: projectionQuantities(50, 50), Live: projectionQuantities(runs, output),
				},
			},
		}
	}
	newLines := func() []lineView {
		return []lineView{{
			GrossLine: pipeline.GrossLine{StepKey: "target:1", LineKey: "step", Signature: "sig", ProductID: 587, TargetID: 1, Runs: 50, Output: 50, Seconds: 4000},
			Status:    "not_started", Split: "5*10",
		}}
	}
	// 5 lines * 10 runs: the Plan Time cell shows the longest single live
	// line (10 runs), never the 50-run gross or summed across parallel lines.
	lines := newLines()
	applyQueuePlanData(lines, newProjection(50, 50), map[int64]string{587: "Rifter"}, map[int64]string{})
	if lines[0].ResidualRuns != 50 || lines[0].ResidualSeconds != 1000 {
		t.Fatalf("longest live line seconds = %+v, want 1000", lines[0])
	}
	// Zero remaining runs has no remaining live line time.
	lines = newLines()
	applyQueuePlanData(lines, newProjection(0, 0), map[int64]string{587: "Rifter"}, map[int64]string{})
	if lines[0].ResidualRuns != 0 || lines[0].ResidualSeconds != 0 {
		t.Fatalf("covered line live seconds = %+v, want 0", lines[0])
	}
}
