package pipeline

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func testPlanSite(id int64, material, time float64) Site {
	return Site{ID: id, Name: "Site", Source: "automatic", Material: material, Time: time, Cost: 1}
}

func testPlanConfig(productID, recipeID, output int64, inputs []Ingredient, me, te, cap, base int64, site Site) planConfig {
	return planConfig{
		Route:           Route{ProductID: productID, Kind: "blueprint", RecipeID: recipeID},
		Recipe:          Recipe{ProductID: productID, Output: output, Inputs: inputs},
		BaseSeconds:     base,
		ME:              me,
		TE:              te,
		MaxRunsPerLine:  cap,
		Site:            site,
		Source:          "target",
		MESource:        "target",
		TESource:        "target",
		CapSource:       "target",
		DecryptorSource: "none",
		OriginSource:    "none",
	}
}

func mapIntermediate(configs map[int64]planConfig, sources map[int64]string) planIntermediateFunc {
	return func(productID, targetID int64) (planConfig, bool, error) {
		cfg, ok := configs[productID]
		if !ok {
			return planConfig{}, false, nil
		}
		if source := sources[productID]; source != "" {
			cfg.Source = source
		}
		return cfg, true, nil
	}
}

func TestPlanEngineAggregatesSharedDemandBeforeCeiling(t *testing.T) {
	rootA := testPlanConfig(100, 1001, 1, []Ingredient{{200, 4}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	rootB := testPlanConfig(101, 1011, 1, []Ingredient{{200, 5}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	child := testPlanConfig(200, 2001, 10, []Ingredient{{300, 7}}, 0, 0, 100, 50, testPlanSite(0, 1, 1))
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{
			{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: rootA},
			{TargetID: 2, RunsPerLine: 1, Lines: 1, Config: rootB},
		},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{200: child}, map[int64]string{200: "default"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var made Step
	for _, step := range layout.Steps {
		if step.ProductID == 200 {
			made = step
		}
	}
	if made.Key == "" || !reflect.DeepEqual(made.TargetIDs, []int64{1, 2}) || made.TargetID != 0 ||
		made.Need != 9 || made.Runs != 1 || made.Output != 10 || made.Surplus != 1 ||
		made.Root || made.Source != "default" {
		t.Fatalf("shared child step = %+v", made)
	}
	var childLines []GrossLine
	for _, line := range layout.Lines {
		if line.ProductID == 200 {
			childLines = append(childLines, line)
		}
	}
	if len(childLines) != 1 || childLines[0].StepKey != made.Key || childLines[0].Runs != 1 || childLines[0].Output != 10 {
		t.Fatalf("shared child lines = %+v", childLines)
	}
	if len(layout.Edges) != 3 {
		t.Fatalf("edges = %+v", layout.Edges)
	}
	var producerEdges int
	for _, edge := range layout.Edges {
		if edge.ProductID == 200 {
			if edge.ProducerKey != made.Key || edge.Quantity == 0 {
				t.Fatalf("child consumption edge = %+v", edge)
			}
			producerEdges++
		}
		if edge.ProductID == 300 && edge.ProducerKey != "" {
			t.Fatalf("raw material should be bought: %+v", edge)
		}
	}
	if producerEdges != 2 {
		t.Fatalf("child edges = %+v", layout.Edges)
	}
	var childRow, rawRow Requirement
	for _, row := range layout.Rows {
		if row.TypeID == 200 {
			childRow = row
		}
		if row.TypeID == 300 {
			rawRow = row
		}
	}
	if childRow.Intermediate != 9 || childRow.Runs != 1 || childRow.Produced != 10 {
		t.Fatalf("child row = %+v", childRow)
	}
	// One child line of one run needs 7 raw units.
	if rawRow.Intermediate != 7 {
		t.Fatalf("raw row = %+v", rawRow)
	}
}

func TestPlanEngineSplitsIncompatibleBranchSites(t *testing.T) {
	rootA := testPlanConfig(100, 1001, 1, []Ingredient{{200, 4}}, 0, 0, 1, 10, testPlanSite(1, 1, 1))
	rootB := testPlanConfig(101, 1011, 1, []Ingredient{{200, 5}}, 0, 0, 1, 10, testPlanSite(2, 1, 1))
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
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{
			{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: rootA},
			{TargetID: 2, RunsPerLine: 1, Lines: 1, Config: rootB},
		},
		ResolveIntermediate: resolver,
	})
	if err != nil {
		t.Fatal(err)
	}
	var made []Step
	for _, step := range layout.Steps {
		if step.ProductID == 200 {
			made = append(made, step)
		}
	}
	if len(made) != 2 {
		t.Fatalf("branch site split steps = %+v", layout.Steps)
	}
	sites := map[int64]int64{}
	for _, step := range made {
		sites[step.TargetID] = step.Site.ID
		if !reflect.DeepEqual(step.TargetIDs, []int64{step.TargetID}) || step.TargetID == 0 {
			t.Fatalf("branch step targets = %+v", step)
		}
	}
	if sites[1] != 10 || sites[2] != 20 {
		t.Fatalf("branch step sites = %+v", sites)
	}
	if made[0].Key == made[1].Key {
		t.Fatalf("incompatible branch steps share key: %+v", made)
	}
	// Each branch has a single run/output 10 and surplus 10-demand.
	if made[0].Surplus+made[1].Surplus != 11 {
		t.Fatalf("split surplus = %+v", made)
	}
}

func TestPlanEngineRifterJaguarRootOverlapIsIndependent(t *testing.T) {
	rifter := testPlanConfig(587, 691, 1, []Ingredient{{34, 32000}}, 0, 0, 1, 6000, testPlanSite(0, 1, 1))
	jaguar := testPlanConfig(11400, 11401, 1, []Ingredient{{587, 1}}, 0, 0, 1, 8000, testPlanSite(0, 1, 1))
	roots := []planRoot{
		{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: rifter},
		{TargetID: 2, RunsPerLine: 1, Lines: 1, Config: jaguar},
	}
	// No independent Make choice/default for Rifter: the root target route
	// must not implicitly make the consumed Rifter ingredient.
	layout, err := expandPlanGraph(planGraphInput{
		Roots:               roots,
		ResolveIntermediate: mapIntermediate(nil, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(layout.Steps) != 2 || len(layout.IntermediateRoutes) != 0 {
		t.Fatalf("buy-only root overlap steps=%+v routes=%+v", layout.Steps, layout.IntermediateRoutes)
	}
	var rifterRow Requirement
	for _, row := range layout.Rows {
		if row.TypeID == 587 {
			rifterRow = row
		}
	}
	if rifterRow.Final != 1 || rifterRow.Intermediate != 1 || rifterRow.Runs != 1 || rifterRow.Produced != 1 {
		t.Fatalf("root overlap buy row = %+v", rifterRow)
	}
	bought := false
	for _, edge := range layout.Edges {
		if edge.ProductID == 587 {
			if edge.ProducerKey != "" {
				t.Fatalf("root overlap ingredient was implicitly made: %+v", edge)
			}
			bought = true
		}
	}
	if !bought {
		t.Fatal("missing Jaguar -> Rifter consumption edge")
	}

	// An independent explicit/default Make choice makes a separate
	// intermediate step without merging the root target.
	madeRifter := rifter
	madeRifter.ME = 10
	madeRifter.Source = "default"
	madeRifter.MESource = "copied"
	layout, err = expandPlanGraph(planGraphInput{
		Roots:               roots,
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{587: madeRifter}, map[int64]string{587: "default"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var rootStep, madeStep Step
	for _, step := range layout.Steps {
		if step.ProductID == 587 {
			if step.Root {
				rootStep = step
			} else {
				madeStep = step
			}
		}
	}
	if rootStep.Key == "" || madeStep.Key == "" || rootStep.Key == madeStep.Key || madeStep.ME != 10 || rootStep.ME != 0 {
		t.Fatalf("root and ingredient Rifter steps = %+v / %+v", rootStep, madeStep)
	}
	if !reflect.DeepEqual(madeStep.TargetIDs, []int64{2}) || madeStep.TargetID != 2 {
		t.Fatalf("made Rifter targets = %+v", madeStep)
	}
	if len(layout.IntermediateRoutes) != 1 || layout.IntermediateRoutes[0] != (Route{ProductID: 587, Kind: "blueprint", RecipeID: 691}) {
		t.Fatalf("intermediate routes = %+v", layout.IntermediateRoutes)
	}
	if len(layout.Edges) != 3 {
		t.Fatalf("made-root edges = %+v", layout.Edges)
	}
	var tritanium int64
	for _, row := range layout.Rows {
		if row.TypeID == 34 {
			tritanium = row.Intermediate
		}
	}
	// Root target at ME 0 (32000) plus separate made ingredient at ME 10 (28800).
	if tritanium != 60800 {
		t.Fatalf("Rifter+Jaguar tritanium = %d, rows=%+v", tritanium, layout.Rows)
	}
}

func TestPlanEngineMaterialTimePrecisionAndRounding(t *testing.T) {
	if got, err := materialQuantity(1000, 1, 0, 0.9702); err != nil || got != 971 {
		t.Fatalf("0.9702 material = %d, %v", got, err)
	}
	if got, err := materialQuantity(1000, 1, 5, 0.99); err != nil || got != 941 {
		t.Fatalf("ME5 0.99 material = %d, %v", got, err)
	}
	if got, err := materialQuantity(5, 2, 10, 1); err != nil || got != 9 {
		t.Fatalf("5x2 ME10 = %d, %v", got, err)
	}
	// round2 happens before ceil: 970.001 rounds to 970.00, not 971.
	if got, err := materialQuantity(1000, 1, 0, 0.970001); err != nil || got != 970 {
		t.Fatalf("round2-before-ceil = %d, %v", got, err)
	}
	if got, err := timeQuantity(5000, 2, 0, 0.85); err != nil || got != 8500 {
		t.Fatalf("time 5000x2x0.85 = %d, %v", got, err)
	}
	if got, err := timeQuantity(5000, 1, 10, 0.7); err != nil || got != 3150 {
		t.Fatalf("time 5000 TE10 x0.7 = %d, %v", got, err)
	}
	if _, err := expandPlanGraph(planGraphInput{Roots: []planRoot{{TargetID: 1, RunsPerLine: 2, Lines: 1,
		Config: testPlanConfig(1, 11, 1, []Ingredient{{2, math.MaxInt64}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))}}}); err == nil {
		t.Fatal("material demand overflow accepted")
	}
}

func TestPlanEngineUnrelatedDownstreamChoiceKeepsParentIdentity(t *testing.T) {
	root := testPlanConfig(100, 1001, 1, []Ingredient{{20, 1}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	parent := testPlanConfig(20, 2001, 1, []Ingredient{{30, 1}}, 10, 0, 5, 20, testPlanSite(0, 1, 1))
	grandchild := testPlanConfig(30, 3001, 1, []Ingredient{{40, 1}}, 0, 0, 5, 20, testPlanSite(0, 1, 1))
	run := func(makeGrandchild bool) Layout {
		t.Helper()
		configs := map[int64]planConfig{20: parent}
		if makeGrandchild {
			configs[30] = grandchild
		}
		layout, err := expandPlanGraph(planGraphInput{
			Roots:               []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: root}},
			ResolveIntermediate: mapIntermediate(configs, nil),
		})
		if err != nil {
			t.Fatal(err)
		}
		return layout
	}
	buyGrandchild := run(false)
	makeGrandchild := run(true)
	parentLine := func(layout Layout) GrossLine {
		for _, line := range layout.Lines {
			if line.ProductID == 20 {
				return line
			}
		}
		t.Fatal("parent line missing")
		return GrossLine{}
	}
	a, b := parentLine(buyGrandchild), parentLine(makeGrandchild)
	if a.StepKey != "intermediate:20:blueprint:2001" || b.StepKey != a.StepKey {
		t.Fatalf("downstream choice changed parent key: %q -> %q", a.StepKey, b.StepKey)
	}
	if a.Signature != b.Signature {
		t.Fatalf("downstream choice changed parent signature: %q -> %q", a.Signature, b.Signature)
	}
	// The grouping profile still distinguishes the two layouts for edges.
	if len(buyGrandchild.Edges) != 2 || len(makeGrandchild.Edges) != 3 {
		t.Fatalf("edges did not reflect downstream choice: buy=%+v make=%+v", buyGrandchild.Edges, makeGrandchild.Edges)
	}
	if buyGrandchild.Edges[1].ProducerKey != "" || makeGrandchild.Edges[1].ProducerKey != "intermediate:30:blueprint:3001" {
		t.Fatalf("grandchild producer edge buy=%+v make=%+v", buyGrandchild.Edges, makeGrandchild.Edges)
	}
}

func TestEffectiveEfficiencyInventionModifiers(t *testing.T) {
	id := int64(34201)
	delta := func(decryptorID int64) (int64, int64, int64, error) {
		if decryptorID != id {
			t.Fatalf("unexpected decryptor %d", decryptorID)
		}
		return 2, 4, 0, nil
	}
	defaults := BlueprintDefault{MaterialEfficiency: 7, TimeEfficiency: 12}
	// Positive decryptor, explicit origin or copied-origin selections activate
	// invention ME 2 / TE 4 and apply decryptor modifiers.
	active := inventionAssumptionsActive("blueprint", "", &id, 0, false, BlueprintDefault{})
	if !active {
		t.Fatal("positive decryptor did not activate invention")
	}
	me, meSource, err := effectiveMaterialEfficiency("blueprint", nil, "override", true, id, false, BlueprintDefault{}, delta)
	if err != nil || me != 4 || meSource != "invention" {
		t.Fatalf("invented ME = %d %q %v", me, meSource, err)
	}
	te, teSource, err := effectiveTimeEfficiency("blueprint", nil, "override", true, id, false, BlueprintDefault{}, delta)
	if err != nil || te != 8 || teSource != "invention" {
		t.Fatalf("invented TE = %d %q %v", te, teSource, err)
	}
	// Origin-only with no decryptor (nil or explicit zero) still applies ME2/TE4.
	for _, decryptor := range []*int64{nil, new(int64)} {
		if !inventionAssumptionsActive("blueprint", "", decryptor, 91111, true, defaults) {
			t.Fatalf("origin without decryptor did not activate invention: %v", decryptor)
		}
		me, _, err = effectiveMaterialEfficiency("blueprint", nil, "override", true, 0, true, defaults, delta)
		if err != nil || me != 2 {
			t.Fatalf("origin-only ME = %d %v", me, err)
		}
		te, _, err = effectiveTimeEfficiency("blueprint", nil, "override", true, 0, true, defaults, delta)
		if err != nil || te != 4 {
			t.Fatalf("origin-only TE = %d %v", te, err)
		}
	}
	// Explicit zero without origin and without a copied decryptor keeps copied
	// ME/TE instead of activating invention assumptions.
	zero := int64(0)
	if inventionAssumptionsActive("blueprint", "", &zero, 0, true, defaults) {
		t.Fatal("explicit zero without origin/copied decryptor activated invention")
	}
	me, meSource, err = effectiveMaterialEfficiency("blueprint", nil, "override", false, 0, true, defaults, delta)
	if err != nil || me != 7 || meSource != "copied" {
		t.Fatalf("copied ME with explicit zero = %d %q %v", me, meSource, err)
	}
	te, teSource, err = effectiveTimeEfficiency("blueprint", nil, "override", false, 0, true, defaults, delta)
	if err != nil || te != 12 || teSource != "copied" {
		t.Fatalf("copied TE with explicit zero = %d %q %v", te, teSource, err)
	}
	if !inventionAssumptionsActive("blueprint", "", &zero, 0, true, BlueprintDefault{DecryptorTypeID: new(int64)}) {
		t.Fatal("explicit zero with copied decryptor should keep invention context")
	}
	if !inventionAssumptionsActive("blueprint", "", nil, 91111, false, BlueprintDefault{}) {
		t.Fatal("origin-only nil decryptor should activate invention")
	}
	explicitTE := int32(15)
	te, source, err := effectiveTimeEfficiency("blueprint", &explicitTE, "target", true, id, false, BlueprintDefault{}, delta)
	if err != nil || te != 15 || source != "target" {
		t.Fatalf("explicit TE overridden: %d %q %v", te, source, err)
	}
}

func TestTargetPlanConfigOriginAndExplicitZeroRules(t *testing.T) {
	route := Route{ProductID: 92001, Kind: "blueprint", RecipeID: 91001}
	detail := resolvedRecipe{Recipe: Recipe{ProductID: 92001, Output: 1, Inputs: []Ingredient{{93001, 1}}}, BaseSeconds: 600}
	defaults := map[string]BlueprintDefault{
		defaultKey("blueprint", 91001): {RecipeKind: "blueprint", RecipeID: 91001, MaterialEfficiency: 7, TimeEfficiency: 12, MaxRunsPerLine: 5},
	}
	delta := func(id int64) (int64, int64, int64, error) { return 2, 4, 0, nil }
	site := func(Route, int64, int64) (Site, error) { return testPlanSite(0, 1, 1), nil }
	origin := int64(91111)
	cfg, err := targetPlanConfig(jobTarget{
		ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 3,
		OriginID: &origin,
	}, route, detail, defaults, nil, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ME != 2 || cfg.MESource != "invention" || cfg.TE != 4 || cfg.TESource != "invention" ||
		cfg.OriginID != 91111 || cfg.OriginSource != "target" || cfg.MaxRunsPerLine != 2 {
		t.Fatalf("origin-only target config = %+v", cfg)
	}
	zero := int64(0)
	cfg, err = targetPlanConfig(jobTarget{
		ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 3,
		DecryptorOverride: &zero,
	}, route, detail, defaults, nil, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ME != 7 || cfg.MESource != "copied" || cfg.TE != 12 || cfg.TESource != "copied" ||
		cfg.DecryptorID != 0 || cfg.DecryptorSource != "target" {
		t.Fatalf("explicit zero without origin/copied decryptor = %+v", cfg)
	}
	// Explicit target runs remain unchanged by invention assumptions (copy run
	// deltas are Step 6).
	if cfg.MaxRunsPerLine != 2 {
		t.Fatalf("explicit target runs changed: %+v", cfg)
	}
}

func TestPlanEngineCapSurplusAndCyclePath(t *testing.T) {
	root := testPlanConfig(1, 11, 1, []Ingredient{{2, 41}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	child := testPlanConfig(2, 22, 10, []Ingredient{{3, 1}}, 0, 0, 2, 10, testPlanSite(0, 1, 1))
	layout, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: root}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: child}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	var made Step
	for _, step := range layout.Steps {
		if step.ProductID == 2 {
			made = step
		}
	}
	if made.Need != 41 || made.Runs != 5 || made.Output != 50 || made.Surplus != 9 || made.MaxRunsPerLine != 2 {
		t.Fatalf("cap step = %+v", made)
	}
	var slots []int64
	var runs []int64
	for _, line := range layout.Lines {
		if line.StepKey == made.Key {
			slots = append(slots, line.Slot)
			runs = append(runs, line.Runs)
		}
	}
	if !reflect.DeepEqual(slots, []int64{0, 1, 2}) || !reflect.DeepEqual(runs, []int64{2, 2, 1}) {
		t.Fatalf("cap split slots=%v runs=%v", slots, runs)
	}

	// Root A -> make B -> Buy A is valid: the root recipe must not be treated
	// as a made ingredient recipe.
	cycleA := testPlanConfig(100, 1001, 1, []Ingredient{{200, 1}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	cycleB := testPlanConfig(200, 2001, 1, []Ingredient{{300, 1}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	cycleC := testPlanConfig(300, 3001, 1, []Ingredient{{100, 1}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	stopLayout, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: cycleA}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{200: cycleB, 300: cycleC}, nil),
	})
	if err != nil {
		t.Fatalf("root -> make B -> Buy A should stop at Buy A: %v", err)
	}
	boughtA := false
	for _, edge := range stopLayout.Edges {
		if edge.ProductID == 100 {
			if edge.ProducerKey != "" {
				t.Fatalf("buy of root product A was made implicitly: %+v", edge)
			}
			boughtA = true
		}
	}
	if !boughtA {
		t.Fatalf("missing buy edge for root product A: %+v", stopLayout.Edges)
	}

	// Explicitly making the root product A as an ingredient participates in
	// cycle detection and reports the offending path.
	_, err = expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: cycleA}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{
			100: cycleA, 200: cycleB, 300: cycleC,
		}, nil),
	})
	if err == nil || !strings.Contains(err.Error(), "recipe cycle") ||
		!strings.Contains(err.Error(), "100") || !strings.Contains(err.Error(), "200") ||
		!strings.Contains(err.Error(), "300") {
		t.Fatalf("cycle error = %v", err)
	}
}

func TestPlanEngineRecordsConsumerInputPerLineQuantities(t *testing.T) {
	// Two root lines each round 5 x 0.9 up to 5, so the consumer input is
	// 5 + 5, not 2 x 5 rounded once. The recorded arithmetic must match.
	twoLinesRoot := testPlanConfig(100, 1001, 1, []Ingredient{{200, 5}}, 10, 0, 1, 10, testPlanSite(0, 1, 1))
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 2, Config: twoLinesRoot}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var twoLinesEdge pipelineEdgeView
	for _, edge := range layout.Edges {
		if edge.ConsumerKey == "target:1" && edge.ProductID == 200 {
			twoLinesEdge = pipelineEdgeView{quantity: edge.Quantity, lines: edge.LineQuantities}
		}
	}
	if twoLinesEdge.quantity != 10 || !reflect.DeepEqual(twoLinesEdge.lines, []int64{5, 5}) {
		t.Fatalf("two-line root edge = %+v, want 10 from [5 5]", twoLinesEdge)
	}

	oneLineRoot := testPlanConfig(100, 1001, 1, []Ingredient{{200, 5}}, 10, 0, 2, 10, testPlanSite(0, 1, 1))
	layout, err = expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 2, Lines: 1, Config: oneLineRoot}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var rawEdge pipelineEdgeView
	for _, edge := range layout.Edges {
		if edge.ConsumerKey == "target:1" && edge.ProductID == 200 {
			rawEdge = pipelineEdgeView{quantity: edge.Quantity, lines: edge.LineQuantities}
		}
	}
	if rawEdge.quantity != 9 || !reflect.DeepEqual(rawEdge.lines, []int64{9}) {
		t.Fatalf("one-line root edge = %+v, want 9 from [9]", rawEdge)
	}

	// Intermediate consumers record the same actual per-line rounding.
	root := testPlanConfig(100, 1001, 1, []Ingredient{{200, 5}}, 10, 0, 1, 10, testPlanSite(0, 1, 1))
	child := testPlanConfig(200, 2001, 10, []Ingredient{{300, 5}}, 10, 0, 1, 50, testPlanSite(0, 1, 1))
	layout, err = expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 3, Config: root}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{200: child}, map[int64]string{200: "default"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var childKey string
	for _, step := range layout.Steps {
		if step.ProductID == 200 && !step.Root {
			childKey = step.Key
		}
	}
	if childKey == "" {
		t.Fatal("made child step missing")
	}
	var childRawEdge pipelineEdgeView
	for _, edge := range layout.Edges {
		if edge.ConsumerKey == childKey && edge.ProductID == 300 {
			childRawEdge = pipelineEdgeView{quantity: edge.Quantity, lines: edge.LineQuantities}
		}
	}
	if childRawEdge.quantity != 10 || !reflect.DeepEqual(childRawEdge.lines, []int64{5, 5}) {
		t.Fatalf("intermediate raw edge = %+v, want 10 from [5 5]", childRawEdge)
	}
}

type pipelineEdgeView struct {
	quantity int64
	lines    []int64
}
