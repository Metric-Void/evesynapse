package pipeline

import (
	"reflect"
	"strings"
	"testing"
)

func engineNeoUnrefinedRecipe(yield float64) UnrefinedRecipe {
	return UnrefinedRecipe{
		ScrapYield: yield,
		Entry: ReactionCatalogEntry{
			Pair: ReactionPair{
				ProductID: 16667, NormalFormula: 46176, NormalOutput: 200,
				RawFormula: 46199, RawProductID: 29661, RawOutput: 1, RawPortionSize: 1,
			},
			NormalInputs: []Ingredient{{16640, 100}, {16644, 100}, {4247, 5}},
			RawInputs:    []Ingredient{{16646, 100}, {16644, 100}, {4247, 5}},
			RawOutputs:   []Ingredient{{16646, 173}, {16667, 73}},
		},
	}
}

func engineUnrefinedConfig(recipe UnrefinedRecipe, baseSeconds int64, site Site) planConfig {
	inputs := append([]Ingredient(nil), recipe.Entry.RawInputs...)
	cfg := testPlanConfig(recipe.Entry.Pair.ProductID, recipe.Entry.Pair.NormalFormula,
		recipe.Entry.Pair.NormalOutput, inputs, 0, 0, 1, baseSeconds, site)
	cfg.Route.Kind = "reaction"
	copy := recipe
	cfg.Unrefined = &copy
	cfg.CapSource = "explicit"
	return cfg
}

func findPlanStep(t *testing.T, layout Layout, productID int64, root bool) Step {
	t.Helper()
	for _, step := range layout.Steps {
		if step.ProductID == productID && step.Root == root {
			return step
		}
	}
	t.Fatalf("missing step product=%d root=%v in %+v", productID, root, layout.Steps)
	return Step{}
}

func findPlanRow(t *testing.T, layout Layout, typeID int64) Requirement {
	t.Helper()
	for _, row := range layout.Rows {
		if row.TypeID == typeID {
			return row
		}
	}
	t.Fatalf("missing row %d in %+v", typeID, layout.Rows)
	return Requirement{}
}

func TestPlanEngineUnrefinedSharedIntermediateBoundaries(t *testing.T) {
	for _, tc := range []struct {
		demand, runs, output int64
	}{
		{40, 1, 40},
		{41, 2, 80},
		{200, 5, 200},
		{201, 6, 240},
	} {
		recipe := engineNeoUnrefinedRecipe(.55)
		root := testPlanConfig(90001, 90002, 1, []Ingredient{{16667, tc.demand}}, 0, 0, 1, 60, testPlanSite(0, 1, 1))
		child := engineUnrefinedConfig(recipe, 3600, testPlanSite(5, .9, .8))
		child.MaxRunsPerLine = 100
		child.CapSource = "copied"
		layout, err := expandPlanGraph(planGraphInput{
			Roots:               []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: root}},
			ResolveIntermediate: mapIntermediate(map[int64]planConfig{16667: child}, nil),
		})
		if err != nil {
			t.Fatalf("demand %d: %v", tc.demand, err)
		}
		step := findPlanStep(t, layout, 16667, false)
		if step.Unrefined == nil || step.RecipeID != 46199 || step.Kind != "reaction" ||
			step.Runs != tc.runs || step.Output != tc.output || step.Need != tc.demand ||
			step.Surplus != tc.output-tc.demand || step.Unrefined.Runs != tc.runs ||
			step.Unrefined.Output != tc.output ||
			step.Unrefined.Pair.ProductID != 16667 || step.Unrefined.Pair.NormalFormula != 46176 ||
			step.Unrefined.Pair.RawFormula != 46199 {
			t.Fatalf("demand %d step = %+v unrefined=%+v", tc.demand, step, step.Unrefined)
		}
		row := findPlanRow(t, layout, 16667)
		if row.Intermediate != tc.demand || row.Runs != tc.runs || row.Produced != tc.output {
			t.Fatalf("demand %d row = %+v", tc.demand, row)
		}
		// Recovered Mercury is a separate planned byproduct, never netted
		// against the full raw formula Mercury input.
		// The reaction site's 0.9 material factor applies to the actual raw
		// formula inputs.
		mercury := findPlanRow(t, layout, 16646)
		if mercury.Intermediate != tc.runs*90 {
			t.Fatalf("demand %d mercury input = %+v, want %d", tc.demand, mercury, tc.runs*90)
		}
		if len(step.Unrefined.Byproducts) != 1 || step.Unrefined.Byproducts[0].TypeID != 16646 ||
			step.Unrefined.Byproducts[0].Quantity == 0 {
			t.Fatalf("demand %d byproducts = %+v", tc.demand, step.Unrefined.Byproducts)
		}
		var lineRuns, lineOutputs int64
		for _, line := range layout.Lines {
			if line.StepKey == step.Key {
				lineRuns += line.Runs
				lineOutputs += line.Output
			}
		}
		if lineRuns != tc.runs || lineOutputs != tc.output {
			t.Fatalf("demand %d line sums runs=%d output=%d", tc.demand, lineRuns, lineOutputs)
		}
		if len(layout.IntermediateRoutes) != 1 ||
			layout.IntermediateRoutes[0] != (Route{ProductID: 16667, Kind: "reaction", RecipeID: 46176}) {
			t.Fatalf("demand %d intermediate routes = %+v", tc.demand, layout.IntermediateRoutes)
		}
		for _, route := range layout.Routes {
			if route.RecipeID == 46199 {
				t.Fatalf("demand %d exposed raw formula as logical route: %+v", tc.demand, layout.Routes)
			}
		}
	}
}

func TestPlanEngineUnrefinedPoolsSharedDemandBeforeRounding(t *testing.T) {
	recipe := engineNeoUnrefinedRecipe(.55)
	rootA := testPlanConfig(90001, 90002, 1, []Ingredient{{16667, 20}}, 0, 0, 1, 60, testPlanSite(0, 1, 1))
	rootB := testPlanConfig(90003, 90004, 1, []Ingredient{{16667, 21}}, 0, 0, 1, 60, testPlanSite(0, 1, 1))
	child := engineUnrefinedConfig(recipe, 3600, testPlanSite(5, 1, 1))
	child.MaxRunsPerLine = 100
	child.CapSource = "copied"
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{
			{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: rootA},
			{TargetID: 2, RunsPerLine: 1, Lines: 1, Config: rootB},
		},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{16667: child}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	step := findPlanStep(t, layout, 16667, false)
	// Combined 41 demand needs two raw runs (80 output), not 1 + 2 = 3
	// separate runs for the two parents.
	if step.Need != 41 || step.Runs != 2 || step.Output != 80 || step.Surplus != 39 ||
		!reflect.DeepEqual(step.TargetIDs, []int64{1, 2}) || step.TargetID != 0 ||
		step.Unrefined == nil || step.Unrefined.Runs != 2 || step.Unrefined.Output != 80 {
		t.Fatalf("pooled unrefined step = %+v", step)
	}
	var producerEdges int
	for _, edge := range layout.Edges {
		if edge.ProductID == 16667 {
			if edge.ProducerKey != step.Key {
				t.Fatalf("unrefined producer edge = %+v", edge)
			}
			producerEdges++
		}
	}
	if producerEdges != 2 {
		t.Fatalf("unrefined edges = %+v", layout.Edges)
	}
}

func TestPlanEngineUnrefinedSplitUsesCumulativeOutputs(t *testing.T) {
	// Five units per raw portion at 55% yield: one run gives 2, two give 5,
	// three give 8. Splitting 3 runs into 2+1 would floor 5 + 2 = 7 if each
	// split were converted separately; cumulative differences give 5 + 3 = 8.
	recipe := UnrefinedRecipe{
		ScrapYield: .55,
		Entry: ReactionCatalogEntry{
			Pair: ReactionPair{
				ProductID: 7001, NormalFormula: 7000, NormalOutput: 5,
				RawFormula: 7002, RawProductID: 7003, RawOutput: 1, RawPortionSize: 1,
			},
			NormalInputs: []Ingredient{{7201, 999}},
			RawInputs:    []Ingredient{{7101, 100}},
			RawOutputs:   []Ingredient{{7001, 5}, {7102, 3}},
		},
	}
	root := testPlanConfig(90001, 90002, 1, []Ingredient{{7001, 7}}, 0, 0, 1, 60, testPlanSite(0, 1, 1))
	child := engineUnrefinedConfig(recipe, 1000, testPlanSite(5, .9, .75))
	child.MaxRunsPerLine = 2
	child.CapSource = "copied"
	layout, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: root}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{7001: child}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	step := findPlanStep(t, layout, 7001, false)
	if step.Runs != 3 || step.Output != 8 || step.Need != 7 || step.Surplus != 1 ||
		step.RecipeID != 7002 || step.Unrefined == nil || step.Unrefined.Output != 8 ||
		step.Unrefined.Pair.NormalFormula != 7000 {
		t.Fatalf("cumulative step = %+v unrefined=%+v", step, step.Unrefined)
	}
	var stepLines []GrossLine
	for _, line := range layout.Lines {
		if line.StepKey == step.Key {
			stepLines = append(stepLines, line)
		}
	}
	if len(stepLines) != 2 || stepLines[0].Runs != 2 || stepLines[0].Output != 5 ||
		stepLines[1].Runs != 1 || stepLines[1].Output != 3 ||
		stepLines[0].Seconds != 1500 || stepLines[1].Seconds != 750 || step.Seconds != 2250 {
		t.Fatalf("cumulative lines = %+v", stepLines)
	}
	rawInput := findPlanRow(t, layout, 7101)
	if rawInput.Intermediate != 270 {
		t.Fatalf("raw formula split input = %+v, want 270", rawInput)
	}
	for _, row := range layout.Rows {
		if row.TypeID == 7201 || row.TypeID == 7102 {
			t.Fatalf("normal input/byproduct leaked into rows: %+v", layout.Rows)
		}
	}
	for _, edge := range layout.Edges {
		if edge.ProductID == 7201 || edge.ProductID == 7102 {
			t.Fatalf("normal input/byproduct leaked into edges: %+v", layout.Edges)
		}
	}
	if len(layout.IntermediateRoutes) != 1 ||
		layout.IntermediateRoutes[0] != (Route{ProductID: 7001, Kind: "reaction", RecipeID: 7000}) {
		t.Fatalf("logical normal intermediate route = %+v", layout.IntermediateRoutes)
	}
}

func TestPlanEngineUnrefinedRootCommitmentAndSplits(t *testing.T) {
	site := testPlanSite(5, 1, .8)
	makeRoot := func(lines int64, capRuns int64, source string) planConfig {
		recipe := engineNeoUnrefinedRecipe(.55)
		cfg := engineUnrefinedConfig(recipe, 3600, site)
		if capRuns > 0 {
			cfg.MaxRunsPerLine = capRuns
		}
		cfg.CapSource = source
		return cfg
	}
	expand := func(cfg planConfig, lines int64) Layout {
		t.Helper()
		layout, err := expandPlanGraph(planGraphInput{
			Roots: []planRoot{{TargetID: 11, RunsPerLine: 1, Lines: lines, Config: cfg}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return layout
	}

	// One normal line/run = 200 logical yield, requiring five raw runs.
	one := expand(makeRoot(1, 1, "explicit"), 1)
	step := findPlanStep(t, one, 16667, true)
	if step.Unrefined == nil || step.RecipeID != 46199 || step.Kind != "reaction" ||
		step.Runs != 5 || step.Output != 200 || step.Need != 200 || step.Surplus != 0 ||
		step.Unrefined.Pair.NormalFormula != 46176 || step.Unrefined.Runs != 5 ||
		step.MaxRunsPerLine != 5 || step.Seconds != 14400 {
		t.Fatalf("one-line unrefined root = %+v unrefined=%+v", step, step.Unrefined)
	}
	if len(one.Lines) != 1 || one.Lines[0].Runs != 5 || one.Lines[0].Output != 200 ||
		one.Lines[0].Seconds != 14400 {
		t.Fatalf("one-line root lines = %+v", one.Lines)
	}
	row := findPlanRow(t, one, 16667)
	if row.Final != 200 || row.Runs != 5 || row.Produced != 200 {
		t.Fatalf("one-line root row = %+v", row)
	}
	mercury := findPlanRow(t, one, 16646)
	if mercury.Intermediate != 500 {
		t.Fatalf("one-line root mercury = %+v, want 500", mercury)
	}

	// Requested parallel count is a suggestion when no copied raw maximum is
	// set: 10 raw runs across two requested lines become 5+5.
	two := expand(makeRoot(2, 1, "explicit"), 2)
	step = findPlanStep(t, two, 16667, true)
	if step.Need != 400 || step.Runs != 10 || step.Output != 401 || step.Surplus != 1 ||
		step.MaxRunsPerLine != 5 {
		t.Fatalf("suggested two-line root = %+v", step)
	}
	var runs, outputs, slots []int64
	for _, line := range two.Lines {
		if line.TargetID == 11 {
			slots = append(slots, line.Slot)
			runs = append(runs, line.Runs)
			outputs = append(outputs, line.Output)
		}
	}
	if !reflect.DeepEqual(slots, []int64{0, 1}) ||
		!reflect.DeepEqual(runs, []int64{5, 5}) ||
		!reflect.DeepEqual(outputs, []int64{200, 201}) {
		t.Fatalf("suggested split slots=%v runs=%v outputs=%v", slots, runs, outputs)
	}

	// An effective copied raw max runs fills each line to the cap:
	// 10 raw runs at cap 4 become 4+4+2, with cumulative outputs 160, 161, 80.
	capped := expand(makeRoot(2, 4, "copied"), 2)
	step = findPlanStep(t, capped, 16667, true)
	if step.Need != 400 || step.Runs != 10 || step.Output != 401 || step.Surplus != 1 ||
		step.MaxRunsPerLine != 4 {
		t.Fatalf("capped root = %+v", step)
	}
	runs, outputs = nil, nil
	for _, line := range capped.Lines {
		if line.TargetID == 11 {
			runs = append(runs, line.Runs)
			outputs = append(outputs, line.Output)
		}
	}
	if !reflect.DeepEqual(runs, []int64{4, 4, 2}) ||
		!reflect.DeepEqual(outputs, []int64{160, 161, 80}) {
		t.Fatalf("capped split runs=%v outputs=%v", runs, outputs)
	}

	// Three requested lines at 200 each require 15 raw runs / 602 output;
	// ceil(15/3)=5 gives 5+5+5 with cumulative outputs 200, 201, 201.
	three := expand(makeRoot(3, 1, "explicit"), 3)
	step = findPlanStep(t, three, 16667, true)
	if step.Need != 600 || step.Runs != 15 || step.Output != 602 || step.Surplus != 2 ||
		step.MaxRunsPerLine != 5 {
		t.Fatalf("three-line root = %+v", step)
	}
	runs, outputs = nil, nil
	for _, line := range three.Lines {
		if line.TargetID == 11 {
			runs = append(runs, line.Runs)
			outputs = append(outputs, line.Output)
		}
	}
	if !reflect.DeepEqual(runs, []int64{5, 5, 5}) ||
		!reflect.DeepEqual(outputs, []int64{200, 201, 201}) {
		t.Fatalf("three-line split runs=%v outputs=%v", runs, outputs)
	}
}

func TestPlanEngineUnrefinedByproductsAreSeparateAndUnnetted(t *testing.T) {
	recipe := UnrefinedRecipe{
		ScrapYield: .55,
		Entry: ReactionCatalogEntry{
			Pair: ReactionPair{
				ProductID: 7011, NormalFormula: 7010, NormalOutput: 5,
				RawFormula: 7012, RawProductID: 7013, RawOutput: 1, RawPortionSize: 1,
			},
			RawInputs:  []Ingredient{{7021, 100}},
			RawOutputs: []Ingredient{{7011, 5}, {7021, 7}, {7022, 3}},
		},
	}
	cfg := engineUnrefinedConfig(recipe, 60, testPlanSite(0, 1, 1))
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: cfg}},
	})
	if err != nil {
		t.Fatal(err)
	}
	step := findPlanStep(t, layout, 7011, true)
	// The logical target commitment is the normal yield (5), so the raw batch
	// must cover 5: two raw runs yield floor(10 * .55) = 5.
	if step.Unrefined == nil || step.Runs != 2 || step.Output != 5 || step.Need != 5 ||
		step.Surplus != 0 || step.Unrefined.Output != 5 {
		t.Fatalf("unrefined byproduct root = %+v unrefined=%+v", step, step.Unrefined)
	}
	rawInput := findPlanRow(t, layout, 7021)
	if rawInput.Intermediate != 200 {
		t.Fatalf("recovered input was netted: %+v", rawInput)
	}
	for _, row := range layout.Rows {
		if row.TypeID == 7022 {
			t.Fatalf("byproduct row should not be created: %+v", layout.Rows)
		}
	}
	for _, edge := range layout.Edges {
		if edge.ProductID == 7022 {
			t.Fatalf("byproduct edge should not be created: %+v", layout.Edges)
		}
	}
	if len(step.Unrefined.Byproducts) != 2 {
		t.Fatalf("planned byproducts = %+v", step.Unrefined.Byproducts)
	}
	if progress := StepProgressLines(layout.Lines); len(progress) != 1 ||
		progress[0].StepKey != step.Key {
		t.Fatalf("byproducts created extra progress steps: %+v", progress)
	}
}

func TestPlanEngineUnrefinedSignaturesAndValidation(t *testing.T) {
	recipe := engineNeoUnrefinedRecipe(.55)
	unrefinedCfg := engineUnrefinedConfig(recipe, 3600, testPlanSite(0, 1, 1))
	normalCfg := testPlanConfig(16667, 46176, 200, recipe.Entry.RawInputs, 0, 0, 1, 3600, testPlanSite(0, 1, 1))
	normalCfg.Route.Kind = "reaction"
	expand := func(cfg planConfig) Layout {
		t.Helper()
		layout, err := expandPlanGraph(planGraphInput{
			Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: cfg}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return layout
	}
	normal := expand(normalCfg)
	unrefined := expand(unrefinedCfg)
	normalSig := normal.Lines[0].Signature
	unrefinedSig := unrefined.Lines[0].Signature
	if strings.Contains(normalSig, "unrefined") || strings.Contains(normalSig, "yield=") {
		t.Fatalf("normal legacy signature changed: %q", normalSig)
	}
	if !strings.Contains(unrefinedSig, "route=unrefined:reaction:46199") ||
		!strings.Contains(unrefinedSig, "yield=0.55") ||
		unrefinedSig == normalSig {
		t.Fatalf("unrefined signature = %q (normal %q)", unrefinedSig, normalSig)
	}
	progress := StepProgressLines(unrefined.Lines)
	if len(progress) != 1 || !strings.Contains(progress[0].Signature, "route=unrefined:reaction:46199") ||
		!strings.Contains(progress[0].Signature, "yield=0.55") ||
		!strings.Contains(progress[0].Signature, "runs_total=5") {
		t.Fatalf("unrefined progress signature = %+v", progress)
	}
	changedYield := engineUnrefinedConfig(engineNeoUnrefinedRecipe(.5), 3600, testPlanSite(0, 1, 1))
	if expand(changedYield).Lines[0].Signature == unrefinedSig {
		t.Fatal("scrap yield change kept the progress signature")
	}
	changedFormula := engineNeoUnrefinedRecipe(.55)
	changedFormula.Entry.Pair.RawFormula = 46200
	if expand(engineUnrefinedConfig(changedFormula, 3600, testPlanSite(0, 1, 1))).Lines[0].Signature == unrefinedSig {
		t.Fatal("raw formula change kept the progress signature")
	}

	zero := engineNeoUnrefinedRecipe(0)
	if _, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: engineUnrefinedConfig(zero, 3600, testPlanSite(0, 1, 1))}},
	}); err == nil || !strings.Contains(err.Error(), "zero yield") {
		t.Fatalf("zero yield error = %v", err)
	}
	badOutput := engineUnrefinedConfig(recipe, 3600, testPlanSite(0, 1, 1))
	badOutput.Unrefined.Entry.Pair.NormalOutput = 100
	if _, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: badOutput}},
	}); err == nil {
		t.Fatal("normal batch mismatch accepted")
	}
	badInputs := engineUnrefinedConfig(recipe, 3600, testPlanSite(0, 1, 1))
	badInputs.Recipe.Inputs = append([]Ingredient(nil), recipe.Entry.NormalInputs...)
	if _, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: badInputs}},
	}); err == nil {
		t.Fatal("normal formula inputs accepted for unrefined recipe")
	}
	badDuration := engineUnrefinedConfig(recipe, 0, testPlanSite(0, 1, 1))
	if _, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: badDuration}},
	}); err == nil || !strings.Contains(err.Error(), "46199") {
		t.Fatalf("missing raw formula duration error = %v", err)
	}
}
