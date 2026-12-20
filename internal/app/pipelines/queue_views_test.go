package pipelines

import (
	"context"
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
		{Key: "gas", Label: "Gas", Lines: []lineView{{Name: "Gas", State: "blocked", StockCovered: true}}},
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
				FinishReason: "2 short before production",
			},
			"intermediate:35": {
				StepKey: "intermediate:35", ProductID: 35, SiteID: 777, LocationID: 777,
				Gross: projectionQuantities(2, 10), Live: projectionQuantities(0, 0), StockOnly: projectionQuantities(0, 0), StockOnlyCovered: true,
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
	if !line.StockCovered || line.ResidualSplit != "4" || line.Requested != 200 || line.AllocatedHangar != 120 || line.Remaining != 80 {
		t.Fatalf("root eligibility/facts = %+v", line)
	}
	if line.State != "finished" {
		t.Fatalf("manual state overridden: %q", line.State)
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
	if other.State != "actionable" {
		t.Fatalf("target 2 state = %q", other.State)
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
				StockOnly: projectionQuantities(0, 0), StockOnlyCovered: true,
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

func TestApplyQueueStepDataAndPlanRowsMirrorProjection(t *testing.T) {
	step := stepView{Step: pipeline.Step{Key: "target:1", ProductID: 587}, Name: "Rifter",
		Inputs: []inputView{{Name: "Tritanium", ProductID: 34, Quantity: 100}}}
	lines := []lineView{{
		GrossLine:    pipeline.GrossLine{StepKey: "target:1", ProductID: 587, Runs: 10, Output: 200},
		ResidualRuns: 4, ResidualOutput: 80, ResidualSplit: "4", Shortened: true, State: "blocked",
		Inputs:   []inputView{{ProductID: 34, Quantity: 100, LiveQuantity: 40, LiveKnown: true, Blocker: "buy 40", DestinationName: "Site A"}},
		Blockers: []string{"Tritanium: buy 40"}, Provenance: []provenanceView{{Kind: "Stock", TypeName: "Rifter", Quantity: 60}},
		Jobs: []jobEvidenceView{{JobID: 9, Status: "active"}},
	}}
	steps := []stepView{step}
	applyQueueStepData(steps, lines)
	if steps[0].LiveRuns != 4 || steps[0].LiveOutput != 80 || !steps[0].Shortened || steps[0].ResidualSplit != "4" ||
		steps[0].State != "blocked" || len(steps[0].Blockers) != 1 || len(steps[0].Provenance) != 1 || len(steps[0].Jobs) != 1 {
		t.Fatalf("step live data = %+v", steps[0])
	}
	if len(steps[0].Inputs) != 1 || !steps[0].Inputs[0].LiveKnown || steps[0].Inputs[0].LiveQuantity != 40 || steps[0].Inputs[0].Blocker != "buy 40" {
		t.Fatalf("step input live data = %+v", steps[0].Inputs)
	}

	projection := &pipeline.JobProjection{
		Steps: map[string]pipeline.StepProjection{
			"target:1": {StepKey: "target:1", ProductID: 587, Gross: projectionQuantities(10, 200), Live: projectionQuantities(4, 80), StockOnly: projectionQuantities(0, 0), StockOnlyCovered: true},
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
	}
	projection := &pipeline.JobProjection{
		Reservations: []pipeline.QueueReservation{
			// Two divisions and two consumers share one physical route/type:
			// transfer quantity must sum to 9, retaining both consumers/details.
			{StepKey: "intermediate:587", ConsumerKey: "target:1", TypeID: 587, Quantity: 2, SourceKind: pipeline.Hangar,
				SourceSiteID: 888, SourceLocationID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 5, DivisionID: 2, Converted: true, PriorJobID: 4},
			{StepKey: "intermediate:587", ConsumerKey: "target:2", TypeID: 587, Quantity: 3, SourceKind: pipeline.Hangar,
				SourceSiteID: 888, SourceLocationID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 6, DivisionID: 3},
			{StepKey: "intermediate:587", ConsumerKey: "target:1", TypeID: 587, Quantity: 2, SourceKind: pipeline.Hangar,
				SourceSiteID: 888, SourceLocationID: 888, DestinationSiteID: 777, DestinationLocationID: 777,
				NeedsShipping: true, OwnerKind: "character", OwnerID: 1, HangarID: 5, DivisionID: 2, Converted: true},
			// Pooled converted incoming lot with two jobs and latest ETA.
			{StepKey: "", ConsumerKey: "target:1", TypeID: 34, Quantity: 5, SourceKind: pipeline.Production,
				SourceLocationID: 999, DestinationSiteID: 777, DestinationLocationID: 777, NeedsShipping: true,
				Evidence: []pipeline.SupplyEvidence{
					{JobID: 55, InstallerID: 7, Status: "active", EndDate: t1},
					{JobID: 56, InstallerID: 8, Status: "ready", EndDate: t2},
				},
				ETA: t2},
			// Unknown destination location becomes an unresolved row once.
			{StepKey: "", ConsumerKey: "target:1", TypeID: 35, Quantity: 1, SourceKind: pipeline.Production, LocationUnknown: true,
				Evidence: []pipeline.SupplyEvidence{{JobID: 57, Status: "ready"}}},
			{StepKey: "", ConsumerKey: "target:1", TypeID: 35, Quantity: 2, SourceKind: pipeline.Production, LocationUnknown: true,
				Evidence: []pipeline.SupplyEvidence{{JobID: 58, Status: "ready"}}},
		},
	}
	names := map[int64]string{587: "Rifter", 11400: "Jaguar", 34: "Tritanium", 35: "Pyerite"}
	locations := map[int64]string{888: "Station X", 999: "Station Y", 777: "Factory"}
	view := buildPreparationView(steps, projection, names, locations)
	if len(view.Transfers) != 1 {
		t.Fatalf("transfers = %+v", view.Transfers)
	}
	tr := view.Transfers[0]
	if tr.Quantity != 7 || tr.From != "Station X" || tr.To != "Factory" || tr.Consumer != "Target One, Target Two" {
		t.Fatalf("grouped transfer = %+v", tr)
	}
	for _, want := range []string{"division 2", "division 3", "processed", "after earlier job #4", "pilot 1"} {
		if !strings.Contains(tr.Detail, want) {
			t.Fatalf("transfer detail %q missing %q", tr.Detail, want)
		}
	}
	if len(view.Future) != 1 {
		t.Fatalf("future = %+v", view.Future)
	}
	future := view.Future[0]
	if future.Quantity != 5 || future.JobID != 55 || len(future.Jobs) != 2 || future.Jobs[0].JobID != 55 || future.Jobs[1].JobID != 56 {
		t.Fatalf("pooled future = %+v", future)
	}
	if future.Status != "active, ready" || !strings.Contains(future.Timing, "2026-12-21 10:00") || !strings.Contains(future.Reason, "future shipment") {
		t.Fatalf("pooled future status/eta = %+v", future)
	}
	// Two unknown-location reservations for the same type/consumer sum once.
	var unknownQty int64
	for _, row := range view.Unresolved {
		if row.TypeID == 35 {
			unknownQty += row.Quantity
		}
	}
	if unknownQty != 3 {
		t.Fatalf("unresolved pooled quantity = %d rows=%+v", unknownQty, view.Unresolved)
	}
	hasUnbound := false
	for _, row := range view.Unresolved {
		if strings.Contains(row.Reason, "Unbound Site") {
			hasUnbound = true
		}
	}
	if !hasUnbound {
		t.Fatalf("unbound site unresolved missing: %+v", view.Unresolved)
	}
	if view := buildPreparationView(steps, nil, names, locations); len(view.Transfers)+len(view.Future)+len(view.Unresolved) != 0 {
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
			GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93001", LineKey: "step", Signature: "sig", ProductID: 93001, Runs: 10, Output: 200, Seconds: 1000},
			DisplayName: "Module", Name: "Module", Kind: "blueprint", Split: "10", Status: "not_started", State: "actionable",
			ResidualRuns: 4, ResidualOutput: 80, ResidualSplit: "4", Shortened: true, StockCovered: true,
			Inputs:     []inputView{{Name: "Tritanium", ProductID: 34, Quantity: 100, LiveQuantity: 40, LiveKnown: true, ProducerKey: "intermediate:93001", Blocker: "buy 40"}},
			Blockers:   []string{"Tritanium: buy 40"},
			Provenance: []provenanceView{{Kind: "Incoming", TypeName: "Module", Quantity: 3, Incoming: true, JobID: 8, InstallerID: 4, Status: "ready", Timing: "2026-12-21 09:30 UTC"}},
			Jobs:       []jobEvidenceView{{JobID: 8, InstallerID: 4, Status: "ready", EndDate: end}},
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
		"Shortened", "Fits stock", "pipeline-line-blockers", "Tritanium: buy 40",
		"ESI job #8", "Supply used", "character 1 asset snapshot is stale",
		"pipeline-plan-key-intermediate:93001",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("plan template missing %q", want)
		}
	}
	// Preparation view renders grouped transfer details, all pooled jobs and
	// unresolved locations.
	v.View = "preparation"
	v.Preparation = preparationView{
		Transfers: []preparationRow{{TypeID: 93001, Quantity: 9, Name: "Module", From: "Station X", To: "Factory", Consumer: "Module, Component", Detail: "pilot 1 · division 2", Status: "pending", Transfer: true}},
		Future: []preparationRow{{TypeID: 93001, Quantity: 5, Name: "Module", To: "Station Y", JobID: 55, Status: "active, ready", Timing: "2026-12-21 10:00 UTC",
			Jobs: []jobEvidenceView{{JobID: 55, InstallerID: 7, Status: "active"}, {JobID: 56, InstallerID: 8, Status: "ready"}}}},
		Unresolved: []preparationRow{{TypeID: 93001, Quantity: 1, Name: "Module", Reason: "location unknown for Unbound Site", Unknown: true}},
	}
	out.Reset()
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	prep := out.String()
	if strings.Contains(html, "Preparation is still in progress") {
		t.Fatal("stale Preparation caption remains")
	}
	for _, want := range []string{"id=\"pipeline-preparation\"", "Transfers", "Future deliveries", "Unresolved", "Station X", "Station Y", "pilot 1 · division 2", "location unknown for Unbound Site", "#55", "#56"} {
		if !strings.Contains(prep, want) {
			t.Fatalf("preparation template missing %q", want)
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

func TestQueueLocationNamesUsesRenderTransactionOnly(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_stations(station_id,name,system_id) VALUES(60001,'Jita IV',30000142);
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
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	names := (page{}).queueLocationNames(ctx, tx, projection, []db.UserIndustryFacility{{ID: 42, Name: "Saved Facility"}})
	if names[60001] != "Jita IV" || names[50001] != "Home Raitaru" || names[42] != "Saved Facility" {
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
