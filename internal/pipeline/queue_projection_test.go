package pipeline

import (
	"reflect"
	"testing"
	"time"
)

func testProjectionPolicy(t *testing.T, mode string, lots []SupplyLot, siteLocations map[int64]int64, record bool) (*planSupplyPolicy, *queueSupplyAllocator) {
	t.Helper()
	allocator, err := newQueueSupplyAllocator(lots)
	if err != nil {
		t.Fatal(err)
	}
	return &planSupplyPolicy{
		allocator: allocator, jobID: 1, targetMode: mode,
		siteLocations: siteLocations, recordReservations: record,
	}, allocator
}

func testExpandWithPolicy(t *testing.T, roots []planRoot, resolver planIntermediateFunc, policy *planSupplyPolicy) Layout {
	t.Helper()
	layout, err := expandPlanGraphWithSupply(planGraphInput{Roots: roots, ResolveIntermediate: resolver}, policy)
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func testStepByKey(layout Layout, key string) Step {
	for _, step := range layout.Steps {
		if step.Key == key {
			return step
		}
	}
	return Step{}
}

func testStepLines(layout Layout, key string) []GrossLine {
	var out []GrossLine
	for _, line := range layout.Lines {
		if line.StepKey == key {
			out = append(out, line)
		}
	}
	return out
}

func TestQueueProjectionLiveShortensRootWithExactCapAndRemainder(t *testing.T) {
	root := testPlanConfig(100, 900, 1, []Ingredient{{200, 1}}, 0, 0, 40, 60, testPlanSite(42, 1, 1))
	siteLocations := map[int64]int64{42: 1000}
	roots := []planRoot{{TargetID: 7, RunsPerLine: 40, Lines: 30, Config: root}}
	gross := testExpandWithPolicy(t, roots, nil, &planSupplyPolicy{
		jobID: 1, targetMode: ProjectionModeStockTarget, siteLocations: siteLocations,
	})
	if len(gross.Lines) != 30 || len(gross.Steps) != 1 || gross.Steps[0].Runs != 1200 {
		t.Fatalf("gross root = lines %d steps %+v", len(gross.Lines), gross.Steps)
	}
	// 1200 requested - 200 local hangar - 700 local incoming = 300,
	// remainder split at the 40-run cap: 7*40 + 20 (8 lines, not 30).
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 100, LocationID: 1000, Kind: Hangar, Quantity: 200, OwnerKind: "character", OwnerID: 9},
		{TypeID: 100, LocationID: 1000, Kind: Production, Quantity: 700, SourceJobs: []ProductionConversionSource{{JobID: 55, Quantity: 700}}},
	}, siteLocations, true)
	live := testExpandWithPolicy(t, roots, nil, policy)
	lines := testStepLines(live, "target:7")
	if len(lines) != 8 {
		t.Fatalf("live lines = %+v, want 8", lines)
	}
	wantRuns := []int64{40, 40, 40, 40, 40, 40, 40, 20}
	var gotRuns []int64
	for _, line := range lines {
		gotRuns = append(gotRuns, line.Runs)
	}
	if !reflect.DeepEqual(gotRuns, wantRuns) {
		t.Fatalf("live line runs = %v, want %v", gotRuns, wantRuns)
	}
	step := testStepByKey(live, "target:7")
	if step.Runs != 300 || step.Output != 300 || step.Need != 300 || step.Surplus != 0 || len(live.Steps) != 1 {
		t.Fatalf("live root step = %+v steps=%d", step, len(live.Steps))
	}
	stat := policy.stats["target:7"]
	if stat == nil || stat.Requested != 1200 || stat.AllocatedHangar != 200 ||
		stat.AllocatedIncoming != 700 || stat.Remaining != 300 ||
		stat.Runs != 300 || stat.Output != 300 || stat.BatchExcess != 0 ||
		stat.Lines != 8 || !reflect.DeepEqual(stat.LineRuns, wantRuns) ||
		stat.LeftInPool != 0 || len(stat.Consumers) != 1 {
		t.Fatalf("live root stat = %+v", stat)
	}
	if stat.Consumers[0].Requested != 1200 || stat.Consumers[0].AllocatedHangar != 200 ||
		stat.Consumers[0].AllocatedIncoming != 700 || stat.Consumers[0].Remaining != 300 ||
		stat.Consumers[0].DestinationSiteID != 42 || stat.Consumers[0].DestinationLocationID != 1000 {
		t.Fatalf("live root consumer = %+v", stat.Consumers[0])
	}
	if len(policy.reservations) != 2 {
		t.Fatalf("reservations = %+v", policy.reservations)
	}
	h, w := policy.reservations[0], policy.reservations[1]
	if h.SourceKind != Hangar || h.Quantity != 200 || h.SourceID == 0 ||
		h.SourceLocationID != 1000 || h.DestinationLocationID != 1000 || h.NeedsShipping ||
		h.StepKey != "target:7" || h.ConsumerKey != "target:7" ||
		!reflect.DeepEqual(h.TargetIDs, []int64{7}) || h.TypeID != 100 || h.JobID != 1 {
		t.Fatalf("hangar reservation = %+v", h)
	}
	if w.SourceKind != Production || w.Quantity != 700 || w.SourceID != 55 ||
		w.ETA.IsZero() == false && w.SourceKind != Production ||
		!reflect.DeepEqual(w.SourceJobs, []ProductionConversionSource{{JobID: 55, Quantity: 700}}) ||
		w.NeedsShipping || w.StepKey != "target:7" {
		t.Fatalf("incoming reservation = %+v", w)
	}
	// Material demand follows shortened live lines (300 runs x 1 raw), not
	// the 1200-run gross workload.
	var rawRow *Requirement
	for i := range live.Rows {
		if live.Rows[i].TypeID == 200 {
			rawRow = &live.Rows[i]
		}
	}
	if rawRow == nil || rawRow.Intermediate != 300 || rawRow.Runs != 0 {
		t.Fatalf("live raw row = %+v", rawRow)
	}
}

func TestQueueProjectionBuildNewSkipsHangarButUsesIncomingAndChildrenUseHangar(t *testing.T) {
	root := testPlanConfig(100, 900, 1, []Ingredient{{200, 1}}, 0, 0, 40, 60, testPlanSite(42, 1, 1))
	rootSite := map[int64]int64{42: 1000}
	roots := []planRoot{{TargetID: 7, RunsPerLine: 40, Lines: 30, Config: root}}

	// Build new ignores the 200 final hangar units and uses all 1000 incoming
	// units, leaving 200 runs: 5*40.
	policy, allocator := testProjectionPolicy(t, ProjectionModeBuildNew, []SupplyLot{
		{TypeID: 100, LocationID: 1000, Kind: Hangar, Quantity: 200},
		{TypeID: 100, LocationID: 1000, Kind: Production, Quantity: 1000,
			SourceJobs: []ProductionConversionSource{{JobID: 77, Quantity: 1000}}},
	}, rootSite, true)
	live := testExpandWithPolicy(t, roots, nil, policy)
	if lines := testStepLines(live, "target:7"); len(lines) != 5 {
		t.Fatalf("build new live lines = %+v", lines)
	}
	step := testStepByKey(live, "target:7")
	if step.Runs != 200 || step.Output != 200 || step.Need != 200 || step.Surplus != 0 {
		t.Fatalf("build new step = %+v", step)
	}
	stat := policy.stats["target:7"]
	if stat == nil || stat.AllocatedHangar != 0 || stat.AllocatedIncoming != 1000 ||
		stat.Remaining != 200 || stat.Runs != 200 || stat.Lines != 5 {
		t.Fatalf("build new stat = %+v", stat)
	}
	if len(policy.reservations) != 1 || policy.reservations[0].SourceKind != Production {
		t.Fatalf("build new reservations = %+v", policy.reservations)
	}
	if allocator.remainingType(100) != 200 {
		t.Fatalf("build new must not consume final hangar stock: remaining=%d", allocator.remainingType(100))
	}
	if len(allocator.lots) != 2 || allocator.lots[0].remaining != 200 || allocator.lots[1].remaining != 0 {
		t.Fatalf("build new pool = %+v", allocator.lots)
	}

	// Build new root ingredient demand still consumes physical stock: one run
	// of 100 needs one 200, supplied from the remaining hangar 200.
	policy, _ = testProjectionPolicy(t, ProjectionModeBuildNew, []SupplyLot{
		{TypeID: 100, LocationID: 1000, Kind: Hangar, Quantity: 200},
		{TypeID: 200, LocationID: 1000, Kind: Hangar, Quantity: 1},
	}, rootSite, true)
	live = testExpandWithPolicy(t, roots, nil, policy)
	step = testStepByKey(live, "target:7")
	if step.Runs != 1200 || step.Need != 1200 {
		t.Fatalf("build new without incoming = %+v", step)
	}
	if len(policy.reservations) != 1 || policy.reservations[0].TypeID != 200 ||
		policy.reservations[0].Quantity != 1 || policy.reservations[0].SourceKind != Hangar {
		t.Fatalf("root ingredient did not use hangar stock: %+v", policy.reservations)
	}
}

func TestQueueProjectionIntermediateCoverageSkipsChildExpansion(t *testing.T) {
	root := testPlanConfig(1, 11, 1, []Ingredient{{2, 1}}, 0, 0, 1, 50, testPlanSite(1, 1, 1))
	child := testPlanConfig(2, 22, 10, []Ingredient{{3, 7}}, 0, 0, 100, 40, testPlanSite(2, 1, 1))
	roots := []planRoot{{TargetID: 5, RunsPerLine: 4, Lines: 1, Config: root}}
	resolver := mapIntermediate(map[int64]planConfig{2: child}, nil)
	gross := testExpandWithPolicy(t, roots, resolver, &planSupplyPolicy{jobID: 1, targetMode: ProjectionModeStockTarget})
	var grossRaw *Requirement
	for i := range gross.Rows {
		if gross.Rows[i].TypeID == 3 {
			grossRaw = &gross.Rows[i]
		}
	}
	if grossRaw == nil || grossRaw.Intermediate != 7 {
		t.Fatalf("gross raw row = %+v rows=%+v", grossRaw, gross.Rows)
	}

	// Four units of child 2 at the consuming root site (location 10) satisfy
	// all demand. The child step schedules zero lines and raw 3 is not
	// requested at all.
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 2, LocationID: 10, Kind: Hangar, Quantity: 4},
	}, map[int64]int64{1: 10, 2: 20}, false)
	live := testExpandWithPolicy(t, roots, resolver, policy)
	var childKey string
	for _, step := range live.Steps {
		if step.ProductID == 2 {
			childKey = step.Key
		}
	}
	if childKey == "" {
		t.Fatalf("covered child step not visible: %+v", live.Steps)
	}
	childStep := testStepByKey(live, childKey)
	if childStep.Runs != 0 || childStep.Output != 0 || childStep.Need != 0 || len(testStepLines(live, childKey)) != 0 {
		t.Fatalf("covered child step = %+v lines=%+v", childStep, testStepLines(live, childKey))
	}
	for _, row := range live.Rows {
		if row.TypeID == 3 || row.TypeID == 2 && (row.Runs != 0 || row.Produced != 0) {
			t.Fatalf("covered child still expanded raw demand: %+v", live.Rows)
		}
	}
	stat := policy.stats[childKey]
	if stat == nil || stat.Requested != 4 || stat.AllocatedHangar != 4 || stat.Remaining != 0 ||
		stat.Runs != 0 || stat.Lines != 0 {
		t.Fatalf("covered child stat = %+v", stat)
	}

	// Two units leave two units uncovered: the child still makes one whole
	// batch of ten, and its raw material is expanded once.
	policy, _ = testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 2, LocationID: 10, Kind: Hangar, Quantity: 2},
	}, map[int64]int64{1: 10, 2: 20}, false)
	live = testExpandWithPolicy(t, roots, resolver, policy)
	childStep = testStepByKey(live, childKey)
	if childStep.Runs != 1 || childStep.Output != 10 || childStep.Need != 2 || childStep.Surplus != 8 ||
		len(testStepLines(live, childKey)) != 1 {
		t.Fatalf("partially covered child step = %+v lines=%+v", childStep, testStepLines(live, childKey))
	}
	stat = policy.stats[childKey]
	if stat == nil || stat.Requested != 4 || stat.AllocatedHangar != 2 || stat.Remaining != 2 ||
		stat.Runs != 1 || stat.Output != 10 || stat.BatchExcess != 8 {
		t.Fatalf("partial child stat = %+v", stat)
	}
	foundRaw := false
	for _, row := range live.Rows {
		if row.TypeID == 3 {
			foundRaw = true
			if row.Intermediate != 7 {
				t.Fatalf("partial child raw = %+v", row)
			}
		}
	}
	if !foundRaw {
		t.Fatalf("partial child raw demand missing: %+v", live.Rows)
	}
}

func TestQueueProjectionSatisfiesLocalConsumerInSameDemandGroupBeforeRemote(t *testing.T) {
	// Root B (site 2) is committed first and demands child 2; root A (site 1)
	// is committed second and also demands child 2. The only child stock is at
	// site 1, so local consumer A must take it before B can ship it remotely.
	rootB := testPlanConfig(101, 1011, 1, []Ingredient{{2, 5}}, 0, 0, 1, 10, testPlanSite(2, 1, 1))
	rootA := testPlanConfig(102, 1021, 1, []Ingredient{{2, 5}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	child := testPlanConfig(2, 22, 10, []Ingredient{{3, 1}}, 0, 0, 100, 20, testPlanSite(50, 1, 1))
	roots := []planRoot{
		{TargetID: 10, RunsPerLine: 1, Lines: 1, Config: rootB},
		{TargetID: 20, RunsPerLine: 1, Lines: 1, Config: rootA},
	}
	resolver := mapIntermediate(map[int64]planConfig{2: child}, nil)
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 2, LocationID: 100, Kind: Hangar, Quantity: 5},
	}, map[int64]int64{1: 100, 2: 200, 50: 500}, true)
	live := testExpandWithPolicy(t, roots, resolver, policy)
	var childKey string
	for _, step := range live.Steps {
		if step.ProductID == 2 {
			childKey = step.Key
		}
	}
	if childKey == "" {
		t.Fatalf("child step missing: %+v", live.Steps)
	}
	stat := policy.stats[childKey]
	if stat == nil || stat.AllocatedHangar != 5 || stat.Remaining != 5 || stat.Runs != 1 {
		t.Fatalf("child allocation = %+v", stat)
	}
	if len(stat.Consumers) != 2 {
		t.Fatalf("child consumers = %+v", stat.Consumers)
	}
	byConsumer := map[string]StepDemandQuantities{}
	for _, consumer := range stat.Consumers {
		byConsumer[consumer.ConsumerKey] = consumer
	}
	if byConsumer["target:20"].AllocatedHangar != 5 || byConsumer["target:20"].Remaining != 0 {
		t.Fatalf("local second target did not receive local stock first: %+v", stat.Consumers)
	}
	if byConsumer["target:10"].AllocatedHangar != 0 || byConsumer["target:10"].Remaining != 5 {
		t.Fatalf("remote first target consumed local stock: %+v", stat.Consumers)
	}
	if len(policy.reservations) != 1 {
		t.Fatalf("reservations = %+v", policy.reservations)
	}
	r := policy.reservations[0]
	if r.ConsumerKey != "target:20" || r.StepKey != childKey || r.NeedsShipping ||
		r.SourceLocationID != 100 || r.DestinationLocationID != 100 {
		t.Fatalf("local reservation = %+v", r)
	}
}

func TestQueueProjectionKeepsTargetAndComponentDemandsSeparate(t *testing.T) {
	target := testPlanConfig(200, 900, 1, []Ingredient{{300, 1}}, 0, 0, 10, 10, testPlanSite(1, 1, 1))
	// Product 200 is also a bought ingredient of root 400.
	other := testPlanConfig(400, 901, 1, []Ingredient{{200, 5}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	roots := []planRoot{
		{TargetID: 1, RunsPerLine: 5, Lines: 1, Config: target},
		{TargetID: 2, RunsPerLine: 1, Lines: 1, Config: other},
	}
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 200, LocationID: 10, Kind: Hangar, Quantity: 10},
	}, map[int64]int64{1: 10}, true)
	_ = testExpandWithPolicy(t, roots, nil, policy)
	stat := policy.stats["target:1"]
	if stat == nil || stat.Requested != 5 || stat.AllocatedHangar != 5 || stat.Remaining != 0 || stat.Runs != 0 {
		t.Fatalf("target portion = %+v", stat)
	}
	bought := policy.bought[200]
	if bought.Requested != 5 || bought.AllocatedHangar != 5 || bought.Remaining != 0 || len(bought.Consumers) != 1 {
		t.Fatalf("component purchase portion = %+v", bought)
	}
	if len(policy.reservations) != 2 {
		t.Fatalf("reservations = %+v", policy.reservations)
	}
	if policy.reservations[0].StepKey != "target:1" || policy.reservations[0].ConsumerKey != "target:1" ||
		policy.reservations[1].StepKey != "" || policy.reservations[1].ConsumerKey != "target:2" {
		t.Fatalf("target/component reservations not separate: %+v", policy.reservations)
	}
}

func TestQueueProjectionTargetModesBuildNewAndStockTarget(t *testing.T) {
	root := testPlanConfig(100, 900, 1, nil, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	roots := []planRoot{{TargetID: 5, RunsPerLine: 1, Lines: 2, Config: root}}
	site := map[int64]int64{1: 100}

	// One stocked and one active Jaguar-equivalent final product.
	for _, tc := range []struct {
		mode         string
		supply       []SupplyLot
		wantRuns     int64
		wantLines    int
		wantHangar   int64
		wantIncoming int64
	}{
		{
			mode: ProjectionModeBuildNew,
			supply: []SupplyLot{
				{TypeID: 100, LocationID: 100, Kind: Hangar, Quantity: 1},
				{TypeID: 100, LocationID: 100, Kind: Production, Quantity: 1,
					SourceJobs: []ProductionConversionSource{{JobID: 1, Quantity: 1}}},
			},
			wantRuns: 1, wantLines: 1, wantHangar: 0, wantIncoming: 1,
		},
		{
			mode: ProjectionModeStockTarget,
			supply: []SupplyLot{
				{TypeID: 100, LocationID: 100, Kind: Hangar, Quantity: 1},
				{TypeID: 100, LocationID: 100, Kind: Production, Quantity: 1,
					SourceJobs: []ProductionConversionSource{{JobID: 1, Quantity: 1}}},
			},
			wantRuns: 0, wantLines: 0, wantHangar: 1, wantIncoming: 1,
		},
		{
			mode: ProjectionModeBuildNew,
			supply: []SupplyLot{
				{TypeID: 100, LocationID: 100, Kind: Hangar, Quantity: 2},
			},
			wantRuns: 2, wantLines: 2, wantHangar: 0, wantIncoming: 0,
		},
		{
			mode: ProjectionModeStockTarget,
			supply: []SupplyLot{
				{TypeID: 100, LocationID: 100, Kind: Hangar, Quantity: 2},
			},
			wantRuns: 0, wantLines: 0, wantHangar: 2, wantIncoming: 0,
		},
	} {
		policy, _ := testProjectionPolicy(t, tc.mode, tc.supply, site, true)
		live := testExpandWithPolicy(t, roots, nil, policy)
		step := testStepByKey(live, "target:5")
		lines := testStepLines(live, "target:5")
		stat := policy.stats["target:5"]
		if step.Runs != tc.wantRuns || len(lines) != tc.wantLines || stat.Runs != tc.wantRuns ||
			stat.Lines != int64(tc.wantLines) || stat.AllocatedHangar != tc.wantHangar ||
			stat.AllocatedIncoming != tc.wantIncoming {
			t.Fatalf("%s mode supply=%+v: step=%+v lines=%d stat=%+v", tc.mode, tc.supply, step, len(lines), stat)
		}
		if tc.wantRuns == 0 && (step.Need != 0 || step.Output != 0 || step.Surplus != 0) {
			t.Fatalf("%s covered root = %+v", tc.mode, step)
		}
	}
}

func TestQueueProjectionUnrefinedRootPartialSupplyUsesWholeBatchBoundary(t *testing.T) {
	entry := rawTestEntry()
	raw := &UnrefinedRecipe{Entry: entry, ScrapYield: .55}
	cfg := testPlanConfig(92001, 91001, 200, []Ingredient{{94001, 100}, {94002, 5}}, 0, 0, 1, 3600, testPlanSite(3, 1, 1))
	cfg.Route.Kind = "reaction"
	cfg.Unrefined = raw
	roots := []planRoot{{TargetID: 9, RunsPerLine: 1, Lines: 1, Config: cfg}}
	site := map[int64]int64{3: 30}
	grossPolicy := &planSupplyPolicy{jobID: 1, targetMode: ProjectionModeStockTarget, siteLocations: site}
	_ = testExpandWithPolicy(t, roots, nil, grossPolicy)
	grossStat := grossPolicy.stats["target:9"]
	if grossStat == nil || grossStat.Runs != 5 || grossStat.Output != 200 || grossStat.Requested != 200 {
		t.Fatalf("gross unrefined = %+v", grossStat)
	}
	// 40 normal-product stock leaves 160 requested, still four whole raw runs
	// at 40 normal yield per run (160), with no surplus.
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 92001, LocationID: 30, Kind: Hangar, Quantity: 40},
	}, site, true)
	live := testExpandWithPolicy(t, roots, nil, policy)
	step := testStepByKey(live, "target:9")
	stat := policy.stats["target:9"]
	if step.Runs != 4 || step.Output != 160 || step.Need != 160 || step.Surplus != 0 ||
		step.Unrefined == nil || step.Unrefined.Runs != 4 || step.Unrefined.Output != 160 {
		t.Fatalf("live unrefined step = %+v", step)
	}
	if stat == nil || stat.Requested != 200 || stat.AllocatedHangar != 40 || stat.Remaining != 160 ||
		stat.Runs != 4 || stat.Output != 160 || stat.BatchExcess != 0 {
		t.Fatalf("live unrefined stat = %+v", stat)
	}
	if len(testStepLines(live, "target:9")) != 1 || testStepLines(live, "target:9")[0].Runs != 4 {
		t.Fatalf("live unrefined lines = %+v", live.Lines)
	}
	// 50 stock leaves 150 requested; the smallest covering batch is 4 runs
	// yielding 160, so batch excess 10 is kept separate from remaining 150.
	policy, _ = testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 92001, LocationID: 30, Kind: Hangar, Quantity: 50},
	}, site, true)
	live = testExpandWithPolicy(t, roots, nil, policy)
	step = testStepByKey(live, "target:9")
	stat = policy.stats["target:9"]
	if step.Runs != 4 || step.Output != 160 || step.Need != 150 || step.Surplus != 10 {
		t.Fatalf("unrefined batch boundary step = %+v", step)
	}
	if stat.Remaining != 150 || stat.Output != 160 || stat.BatchExcess != 10 {
		t.Fatalf("unrefined batch boundary stat = %+v", stat)
	}
}

func TestQueueProjectionRootPartialOutputNeverRoundsUncoveredFractionToZero(t *testing.T) {
	root := testPlanConfig(100, 900, 3, []Ingredient{{200, 2}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	roots := []planRoot{{TargetID: 5, RunsPerLine: 1, Lines: 1, Config: root}}
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 100, LocationID: 100, Kind: Hangar, Quantity: 1},
	}, map[int64]int64{1: 100}, true)
	live := testExpandWithPolicy(t, roots, nil, policy)
	step := testStepByKey(live, "target:5")
	if step.Runs != 1 || step.Output != 3 || step.Need != 2 || step.Surplus != 1 ||
		len(testStepLines(live, "target:5")) != 1 {
		t.Fatalf("partial output step = %+v", step)
	}
	stat := policy.stats["target:5"]
	if stat == nil || stat.Requested != 3 || stat.AllocatedHangar != 1 || stat.Remaining != 2 ||
		stat.Runs != 1 || stat.Output != 3 || stat.BatchExcess != 1 || stat.LeftInPool != 0 {
		t.Fatalf("partial output stat = %+v", stat)
	}
	// Raw demand follows one whole 3-output run, never zero for the uncovered 2.
	foundRaw := false
	for _, row := range live.Rows {
		if row.TypeID == 200 {
			foundRaw = true
			if row.Intermediate != 2 || row.Runs != 0 {
				t.Fatalf("partial output raw row = %+v", row)
			}
		}
	}
	if !foundRaw {
		t.Fatalf("partial output raw row missing: %+v", live.Rows)
	}
}

func TestQueueProjectionBranchStepKeysStayStableWhenASupplyCoveredRootIsHidden(t *testing.T) {
	rootA := testPlanConfig(101, 1011, 1, []Ingredient{{200, 4}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	rootB := testPlanConfig(102, 1021, 1, []Ingredient{{200, 5}}, 0, 0, 1, 10, testPlanSite(2, 1, 1))
	childA := testPlanConfig(200, 2001, 10, []Ingredient{{300, 7}}, 0, 0, 100, 50, testPlanSite(10, 1, 1))
	childB := testPlanConfig(200, 2001, 10, []Ingredient{{300, 7}}, 0, 0, 100, 50, testPlanSite(20, 1, 1))
	resolver := func(productID, targetID int64) (planConfig, bool, error) {
		if productID != 200 {
			return planConfig{}, false, nil
		}
		if targetID == 2 {
			return childB, true, nil
		}
		return childA, true, nil
	}
	roots := []planRoot{
		{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: rootA},
		{TargetID: 2, RunsPerLine: 1, Lines: 1, Config: rootB},
	}
	site := map[int64]int64{1: 10, 2: 20, 10: 100, 20: 200}
	gross := testExpandWithPolicy(t, roots, resolver, &planSupplyPolicy{jobID: 1, targetMode: ProjectionModeStockTarget, siteLocations: site})
	grossKeyByTarget := map[int64]string{}
	for _, step := range gross.Steps {
		if step.ProductID == 200 && len(step.TargetIDs) == 1 {
			grossKeyByTarget[step.TargetIDs[0]] = step.Key
		}
	}
	if grossKeyByTarget[1] == "" || grossKeyByTarget[2] == "" || grossKeyByTarget[1] == grossKeyByTarget[2] {
		t.Fatalf("gross branch keys = %+v steps=%+v", grossKeyByTarget, gross.Steps)
	}
	// Root A is fully covered by hangar stock and emits no child demand; the
	// surviving branch B must still use its gross logical step key.
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 101, LocationID: 100, Kind: Hangar, Quantity: 1},
	}, site, false)
	live := testExpandWithPolicy(t, roots, resolver, policy)
	for _, step := range live.Steps {
		if step.ProductID == 200 {
			if step.Key != grossKeyByTarget[2] || !reflect.DeepEqual(step.TargetIDs, []int64{2}) {
				t.Fatalf("live branch key = %+v, want %q", step, grossKeyByTarget[2])
			}
		}
	}
}

func TestQueueProjectionReservationOrderIsDeterministicAcrossInputOrder(t *testing.T) {
	root := testPlanConfig(100, 900, 1, nil, 0, 0, 10, 10, testPlanSite(1, 1, 1))
	roots := []planRoot{{TargetID: 3, RunsPerLine: 10, Lines: 1, Config: root}}
	t1 := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	lots := []SupplyLot{
		{TypeID: 100, LocationID: 100, Kind: Hangar, Quantity: 2},
		{TypeID: 100, LocationID: 100, Kind: Production, Quantity: 2,
			SourceJobs: []ProductionConversionSource{{JobID: 20, Quantity: 2}}, ETA: t1},
		{TypeID: 100, LocationID: 100, Kind: Production, Quantity: 1,
			SourceJobs: []ProductionConversionSource{{JobID: 10, Quantity: 1}}, ETA: t1},
	}
	run := func(input []SupplyLot) ([]QueueReservation, StepSupplyQuantities) {
		policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, input, map[int64]int64{1: 100}, true)
		live := testExpandWithPolicy(t, roots, nil, policy)
		step := testStepByKey(live, "target:3")
		if step.Need != 5 {
			t.Fatalf("step = %+v", step)
		}
		return policy.reservations, quantitiesFromStat("target:3", policy.stats["target:3"])
	}
	res1, stat1 := run(lots)
	reordered := []SupplyLot{lots[2], lots[0], lots[1]}
	res2, stat2 := run(reordered)
	if !reflect.DeepEqual(res1, res2) || !reflect.DeepEqual(stat1, stat2) {
		t.Fatalf("order changed reservations:\n%+v\n%+v", res1, res2)
	}
	if len(res1) != 3 || res1[0].SourceKind != Hangar || res1[0].Quantity != 2 ||
		res1[1].SourceID != 10 || res1[2].SourceID != 20 {
		t.Fatalf("canonical reservation order = %+v", res1)
	}
}

func TestQueueProjectionIncomingPriorityUsesETAThenStableJobID(t *testing.T) {
	root := testPlanConfig(100, 900, 1, nil, 0, 0, 10, 10, testPlanSite(1, 1, 1))
	roots := []planRoot{{TargetID: 3, RunsPerLine: 10, Lines: 1, Config: root}}
	t1 := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, []SupplyLot{
		{TypeID: 100, LocationID: 100, Kind: Production, Quantity: 3,
			SourceJobs: []ProductionConversionSource{{JobID: 90, Quantity: 3}}, ETA: t2},
		{TypeID: 100, LocationID: 100, Kind: Production, Quantity: 2,
			SourceJobs: []ProductionConversionSource{{JobID: 20, Quantity: 2}}, ETA: t1},
		{TypeID: 100, LocationID: 100, Kind: Production, Quantity: 1,
			SourceJobs: []ProductionConversionSource{{JobID: 10, Quantity: 1}}, ETA: t1},
	}, map[int64]int64{1: 100}, true)
	live := testExpandWithPolicy(t, roots, nil, policy)
	step := testStepByKey(live, "target:3")
	if step.Need != 4 || step.Runs != 4 {
		t.Fatalf("incoming priority step = %+v", step)
	}
	if len(policy.reservations) != 3 {
		t.Fatalf("reservations = %+v", policy.reservations)
	}
	gotIDs := []int64{
		policy.reservations[0].SourceID,
		policy.reservations[1].SourceID,
		policy.reservations[2].SourceID,
	}
	// Same ETA ordered by stable job ID (10 then 20), then later ETA (90).
	if !reflect.DeepEqual(gotIDs, []int64{10, 20, 90}) {
		t.Fatalf("incoming reservation order = %v, want [10 20 90]", gotIDs)
	}
}

func TestQueueProjectionFinishEligibilityUsesLiveCoverageAndStockSeparately(t *testing.T) {
	// Root 1 requires child 2, child 2 requires grandchild 3, and 3 requires
	// bought raw material 4. Two root runs give every make step a demand of 2.
	root := testPlanConfig(1, 11, 1, []Ingredient{{2, 1}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	child := testPlanConfig(2, 22, 1, []Ingredient{{3, 1}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	grandchild := testPlanConfig(3, 33, 1, []Ingredient{{4, 1}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	roots := []planRoot{{TargetID: 5, RunsPerLine: 2, Lines: 1, Config: root}}
	resolver := mapIntermediate(map[int64]planConfig{2: child, 3: grandchild}, nil)
	site := map[int64]int64{1: 10}
	gross := testExpandWithPolicy(t, roots, resolver, &planSupplyPolicy{
		jobID: 1, targetMode: ProjectionModeStockTarget, siteLocations: site,
	})
	keyForProduct := func(layout Layout, productID int64) string {
		for _, step := range layout.Steps {
			if step.ProductID == productID {
				return step.Key
			}
		}
		t.Fatalf("step for product %d missing in %+v", productID, layout.Steps)
		return ""
	}
	keys := map[int64]string{}
	for _, productID := range []int64{1, 2, 3} {
		keys[productID] = keyForProduct(gross, productID)
	}
	hangarOnly := func(lots []SupplyLot) []SupplyLot {
		var out []SupplyLot
		for _, lot := range lots {
			if lot.Kind == Hangar {
				out = append(out, lot)
			}
		}
		return out
	}
	expand := func(lots []SupplyLot) (*planSupplyPolicy, Layout) {
		policy, _ := testProjectionPolicy(t, ProjectionModeStockTarget, lots, site, false)
		return policy, testExpandWithPolicy(t, roots, resolver, policy)
	}
	hangar := func(typeID, quantity int64) SupplyLot {
		return SupplyLot{TypeID: typeID, LocationID: 10, Kind: Hangar, Quantity: quantity,
			OwnerKind: "character", OwnerID: 9}
	}
	incoming := func(typeID, quantity int64) SupplyLot {
		return SupplyLot{TypeID: typeID, LocationID: 10, Kind: Production, Quantity: quantity,
			SourceJobs: []ProductionConversionSource{{JobID: 70 + typeID, Quantity: quantity}}}
	}

	cases := []struct {
		name        string
		lots        []SupplyLot
		wantFinish  map[int64]bool
		wantReasons map[int64]string
		wantStock   map[int64]bool
	}{
		{
			name:        "hangar covers parent and hides descendants",
			lots:        []SupplyLot{hangar(1, 2)},
			wantFinish:  map[int64]bool{1: true, 2: true, 3: true},
			wantReasons: map[int64]string{},
			wantStock:   map[int64]bool{1: true, 2: true, 3: true},
		},
		{
			name:        "incoming covers parent; hidden descendants finish live only",
			lots:        []SupplyLot{incoming(1, 2)},
			wantFinish:  map[int64]bool{1: false, 2: true, 3: true},
			wantReasons: map[int64]string{1: "2 covered by incoming production"},
			wantStock:   map[int64]bool{1: false, 2: false, 3: false},
		},
		{
			name:        "mixed hangar and partial incoming covers parent live only",
			lots:        []SupplyLot{hangar(1, 1), incoming(1, 1)},
			wantFinish:  map[int64]bool{1: false, 2: true, 3: true},
			wantReasons: map[int64]string{1: "1 covered by incoming production"},
			wantStock:   map[int64]bool{1: false, 2: false, 3: false},
		},
		{
			name:        "partial incoming leaves live shortfall lower than stock shortfall",
			lots:        []SupplyLot{incoming(1, 1)},
			wantFinish:  map[int64]bool{1: false, 2: false, 3: false},
			wantReasons: map[int64]string{1: "1 short before production", 2: "1 short before production", 3: "1 short before production"},
			wantStock:   map[int64]bool{1: false, 2: false, 3: false},
		},
		{
			name:        "producing parent with incoming-covered child hides grandchild live only",
			lots:        []SupplyLot{incoming(2, 2)},
			wantFinish:  map[int64]bool{1: false, 2: false, 3: true},
			wantReasons: map[int64]string{1: "2 short before production", 2: "2 covered by incoming production"},
			wantStock:   map[int64]bool{1: false, 2: false, 3: false},
		},
		{
			name:        "partial incoming child with hangar hides grandchild live only",
			lots:        []SupplyLot{hangar(2, 1), incoming(2, 1)},
			wantFinish:  map[int64]bool{1: false, 2: false, 3: true},
			wantReasons: map[int64]string{1: "2 short before production", 2: "1 covered by incoming production"},
			wantStock:   map[int64]bool{1: false, 2: false, 3: false},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			livePolicy, _ := expand(tc.lots)
			stockPolicy, _ := expand(hangarOnly(tc.lots))
			stockCovered := stockOnlyCoverage(gross, stockPolicy.stats)
			for _, productID := range []int64{1, 2, 3} {
				key := keys[productID]
				live := quantitiesFromStat(key, livePolicy.stats[key])
				eligible, reason := finishEligibility(live)
				if eligible != tc.wantFinish[productID] {
					t.Fatalf("product %d finish eligible=%v want %v reason=%q live=%+v stockOnly=%+v",
						productID, eligible, tc.wantFinish[productID], reason,
						live, stockPolicy.stats[key])
				}
				if reason != tc.wantReasons[productID] {
					t.Fatalf("product %d finish reason=%q want %q", productID, reason, tc.wantReasons[productID])
				}
				if stockCovered[key] != tc.wantStock[productID] {
					t.Fatalf("product %d stock-only covered=%v want %v stockOnly=%+v",
						productID, stockCovered[key], tc.wantStock[productID], stockPolicy.stats[key])
				}
			}
		})
	}
}
