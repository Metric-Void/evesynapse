package pipeline

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestLayoutRifterME10MatchesGrossQuantitiesAndSeconds(t *testing.T) {
	// Rifter 587 / blueprint 691 at ME 10: 28,800 / 5,400 / 2,250 / 450.
	rifter := testPlanConfig(587, 691, 1,
		[]Ingredient{{34, 32000}, {35, 6000}, {36, 2500}, {37, 500}},
		10, 0, 1, 6000, testPlanSite(0, 1, 1))
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: rifter}},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantRows := []Requirement{
		{TypeID: 34, Intermediate: 28800},
		{TypeID: 35, Intermediate: 5400},
		{TypeID: 36, Intermediate: 2250},
		{TypeID: 37, Intermediate: 450},
		{TypeID: 587, Final: 1, Runs: 1, Produced: 1},
	}
	if !reflect.DeepEqual(layout.Rows, wantRows) {
		t.Fatalf("Rifter rows = %+v, want %+v", layout.Rows, wantRows)
	}
	if len(layout.Lines) != 1 || len(layout.Steps) != 1 {
		t.Fatalf("Rifter lines=%+v steps=%+v", layout.Lines, layout.Steps)
	}
	line := layout.Lines[0]
	if line.ProductID != 587 || line.TargetID != 42 || line.Slot != 0 || line.Runs != 1 ||
		line.Output != 1 || line.Seconds != 6000 || line.StepKey != "target:42" ||
		line.LineKey != "slot:0" || line.Signature == "" || line.StepKey != layout.Steps[0].Key {
		t.Fatalf("Rifter line = %+v step=%+v", line, layout.Steps[0])
	}
	if layout.Steps[0].CapSource != "explicit" || layout.Steps[0].MaxRunsPerLine != 1 {
		t.Fatalf("root cap label = %+v", layout.Steps[0])
	}

	rifter.TE = 20
	teLayout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: rifter}},
	})
	if err != nil || len(teLayout.Lines) != 1 || teLayout.Lines[0].Seconds != 4800 {
		t.Fatalf("Rifter TE layout = %+v, err %v", teLayout.Lines, err)
	}
	if teLayout.Lines[0].Signature == line.Signature {
		t.Fatal("TE setting change did not change the definition signature")
	}
	rifter2 := rifter
	rifter2.TE = 0
	rifter2.BaseSeconds = 9000
	baseLayout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: rifter2}},
	})
	if err != nil || len(baseLayout.Lines) != 1 || baseLayout.Lines[0].Seconds != 9000 ||
		baseLayout.Lines[0].Signature != line.Signature {
		t.Fatalf("base-duration-only change = %+v err %v", baseLayout.Lines, err)
	}
}

func TestLayoutDuplicateRootTargetsRemainIndependent(t *testing.T) {
	product := testPlanConfig(100, 900, 1, []Ingredient{{200, 10}}, 0, 0, 1, 100, testPlanSite(0, 1, 1))
	ten := product
	ten.ME = 10
	roots := []planRoot{
		{TargetID: 7, RunsPerLine: 1, Lines: 1, Config: ten},
		{TargetID: 9, RunsPerLine: 1, Lines: 2, Config: product},
	}
	layout, err := expandPlanGraph(planGraphInput{Roots: roots})
	if err != nil {
		t.Fatal(err)
	}
	wantRows := []Requirement{
		{TypeID: 100, Final: 3, Runs: 3, Produced: 3},
		{TypeID: 200, Intermediate: 29}, // ceil(10*.9) + 2*10, never pooled
	}
	if !reflect.DeepEqual(layout.Rows, wantRows) {
		t.Fatalf("duplicate roots rows = %+v, want %+v", layout.Rows, wantRows)
	}
	if len(layout.Lines) != 3 {
		t.Fatalf("duplicate roots lines = %+v", layout.Lines)
	}
	if layout.Lines[0].TargetID != 7 || layout.Lines[0].Slot != 0 || layout.Lines[0].Seconds != 100 ||
		layout.Lines[1].TargetID != 9 || layout.Lines[1].Slot != 0 || layout.Lines[1].Seconds != 100 ||
		layout.Lines[2].TargetID != 9 || layout.Lines[2].Slot != 1 || layout.Lines[2].Seconds != 100 {
		t.Fatalf("duplicate root line layout = %+v", layout.Lines)
	}
	if layout.Lines[0].StepKey == layout.Lines[1].StepKey || layout.Lines[0].Signature == layout.Lines[1].Signature {
		t.Fatalf("different ME roots shared identity: %+v", layout.Lines)
	}

	reordered, err := expandPlanGraph(planGraphInput{Roots: []planRoot{roots[1], roots[0]}})
	if err != nil {
		t.Fatal(err)
	}
	type lineID struct{ targetID, slot int64 }
	byKey := map[lineID]GrossLine{}
	for _, line := range reordered.Lines {
		byKey[lineID{line.TargetID, line.Slot}] = line
	}
	for _, line := range layout.Lines {
		got := byKey[lineID{line.TargetID, line.Slot}]
		if got.StepKey != line.StepKey || got.Signature != line.Signature || got.LineKey != line.LineKey ||
			got.Seconds != line.Seconds || got.Runs != line.Runs || got.Output != line.Output {
			t.Fatalf("target %d line %d identity changed on reorder: %+v vs %+v", line.TargetID, line.Slot, got, line)
		}
	}
}

func TestLayoutSeparatesIntermediateMadeLinesFromRoots(t *testing.T) {
	rootRecipe := testPlanConfig(1, 11, 1, []Ingredient{{2, 5}}, 0, 0, 1, 50, testPlanSite(0, 1, 1))
	intermediate := testPlanConfig(2, 22, 2, []Ingredient{{3, 10}}, 10, 0, 2, 40, testPlanSite(0, 1, 1))
	roots := []planRoot{
		{TargetID: 5, RunsPerLine: 1, Lines: 1, Config: rootRecipe},
		{TargetID: 6, RunsPerLine: 1, Lines: 1, Config: intermediate},
	}
	layout, err := expandPlanGraph(planGraphInput{
		Roots:               roots,
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: intermediate}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	wantRows := []Requirement{
		{TypeID: 1, Final: 1, Runs: 1, Produced: 1},
		{TypeID: 2, Final: 2, Intermediate: 5, Runs: 4, Produced: 8},
		{TypeID: 3, Intermediate: 36},
	}
	if !reflect.DeepEqual(layout.Rows, wantRows) {
		t.Fatalf("separate made rows = %+v, want %+v", layout.Rows, wantRows)
	}
	var rootLines, madeLines []GrossLine
	for _, line := range layout.Lines {
		if line.ProductID == 1 || line.TargetID != 0 {
			rootLines = append(rootLines, line)
		} else {
			madeLines = append(madeLines, line)
		}
	}
	if len(rootLines) != 2 || len(madeLines) != 2 {
		t.Fatalf("root/made line split = %+v", layout.Lines)
	}
	// Single unambiguous intermediate keeps the previous Step 3 logical key.
	if madeLines[0].StepKey != "intermediate:2:blueprint:22" || madeLines[0].TargetID != 0 ||
		madeLines[0].Slot != 0 || madeLines[0].Runs != 2 || madeLines[0].Output != 4 ||
		madeLines[0].Seconds != 80 || madeLines[0].LineKey != "slot:0" {
		t.Fatalf("first made line = %+v", madeLines[0])
	}
	if madeLines[1].Slot != 1 || madeLines[1].Runs != 1 || madeLines[1].Output != 2 ||
		madeLines[1].Seconds != 40 || madeLines[1].Signature == madeLines[0].Signature {
		t.Fatalf("tail made line = %+v", madeLines[1])
	}
}

func TestLayoutNeutralSignaturesAndKeysPreserveStep3Marks(t *testing.T) {
	rootCfg := testPlanConfig(587, 691, 1, []Ingredient{{34, 32000}, {2, 4}}, 10, 0, 1, 6000, testPlanSite(0, 1, 1))
	childCfg := testPlanConfig(2, 22, 2, []Ingredient{{3, 10}}, 10, 0, 2, 40, testPlanSite(0, 1, 1))
	layout, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: rootCfg}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: childCfg}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	const wantRoot = "gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=10;te=0;factor=90/100;decryptor=none;runs_per_line=1;lines=1"
	const wantChild = "gross:v1;intermediate;product=2;recipe=blueprint:22;per_run=2;me=10;te=0;factor=90/100;decryptor=none;max_runs=2;runs=2"
	var gotRoot, gotChild string
	for _, line := range layout.Lines {
		if line.ProductID == 587 {
			gotRoot = line.Signature
		}
		if line.ProductID == 2 {
			gotChild = line.Signature
			if line.StepKey != "intermediate:2:blueprint:22" {
				t.Fatalf("neutral child key = %q", line.StepKey)
			}
		}
	}
	if gotRoot != wantRoot || gotChild != wantChild {
		t.Fatalf("neutral signatures root=%q child=%q", gotRoot, gotChild)
	}

	// Neutral ID=0 layouts ignore explanation/source/cost/name changes.
	renamed := testPlanSite(0, 1, 1)
	renamed.Name = "Unassigned station"
	renamed.Source = "automatic"
	renamed.Explanation = "some explanation"
	renamed.Cost = 1.5
	renamed.Review = true
	rootRenamed := rootCfg
	rootRenamed.Site = renamed
	childRenamed := childCfg
	childRenamed.Site = renamed
	layoutRenamed, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: rootRenamed}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: childRenamed}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range layoutRenamed.Lines {
		if line.ProductID == 587 && line.Signature != wantRoot {
			t.Fatalf("neutral root signature changed: %q", line.Signature)
		}
		if line.ProductID == 2 && (line.Signature != wantChild || line.StepKey != "intermediate:2:blueprint:22") {
			t.Fatalf("neutral child identity changed: %+v", line)
		}
	}

	// A real site rename keeps the same identity/signature; a different
	// production site or origin does change identity.
	siteA := testPlanSite(7, 0.99, 0.85)
	siteA.Name = "Alpha Raitaru"
	siteB := siteA
	siteB.Name = "Renamed Raitaru"
	siteB.Cost = 1.25
	rootA := rootCfg
	rootA.Site = siteA
	childA := childCfg
	childA.Site = siteA
	base, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: rootA}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: childA}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	rootB := rootA
	rootB.Site = siteB
	childB := childA
	childB.Site = siteB
	renamedSite, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: rootB}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: childB}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range base.Lines {
		if base.Lines[i].Signature != renamedSite.Lines[i].Signature || base.Lines[i].StepKey != renamedSite.Lines[i].StepKey {
			t.Fatalf("site rename invalidated mark: %+v vs %+v", base.Lines[i], renamedSite.Lines[i])
		}
	}

	originRoot := rootA
	originRoot.OriginID = 91111
	withOrigin, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 42, RunsPerLine: 1, Lines: 1, Config: originRoot}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: childA}, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	if withOrigin.Lines[0].Signature == base.Lines[0].Signature ||
		!strings.Contains(withOrigin.Lines[0].Signature, ";origin=91111") {
		t.Fatalf("nonzero origin missing from signature: %q", withOrigin.Lines[0].Signature)
	}
}

func TestLayoutTimeReactionPlanetaryAndRounding(t *testing.T) {
	reaction := testPlanConfig(10, 100, 1, []Ingredient{{20, 1}}, 0, 0, 1, 3600, testPlanSite(0, 1, 1))
	reaction.Route.Kind = "reaction"
	planetary := testPlanConfig(11, 101, 1, []Ingredient{{21, 1}}, 0, 0, 1, 1800, testPlanSite(0, 1, 1))
	planetary.Route.Kind = "planetary"
	layout, err := expandPlanGraph(planGraphInput{Roots: []planRoot{
		{TargetID: 1, RunsPerLine: 2, Lines: 1, Config: reaction},
		{TargetID: 2, RunsPerLine: 3, Lines: 1, Config: planetary},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(layout.Lines) != 2 || layout.Lines[0].Seconds != 7200 || layout.Lines[1].Seconds != 5400 {
		t.Fatalf("route lines = %+v", layout.Lines)
	}
	if got, err := timeQuantity(1001, 1, 20, 1); err != nil || got != 801 {
		t.Fatalf("TE rounding = %d, %v", got, err)
	}
}

func TestLayoutBoundsLinesAndRejectsOverflow(t *testing.T) {
	if MaxGrossLines != 2000 {
		t.Fatalf("MaxGrossLines = %d", MaxGrossLines)
	}
	cfg := testPlanConfig(1, 2, 1, []Ingredient{{3, 1}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	if _, err := expandPlanGraph(planGraphInput{Roots: []planRoot{
		{TargetID: 1, RunsPerLine: 1, Lines: MaxGrossLines + 1, Config: cfg},
	}}); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("oversized root error = %v", err)
	}
	root := testPlanConfig(1, 2, 1, []Ingredient{{2, 3000}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	inter := testPlanConfig(2, 3, 1, []Ingredient{{3, 1}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	if _, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: root}},
		ResolveIntermediate: mapIntermediate(map[int64]planConfig{2: inter}, nil),
	}); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("oversized intermediate error = %v", err)
	}
	if _, err := expandPlanGraph(planGraphInput{Roots: []planRoot{
		{TargetID: 1, RunsPerLine: math.MaxInt64, Lines: 2, Config: cfg},
	}}); err == nil {
		t.Fatal("root run multiplication overflow accepted")
	}
	overflowOutput := testPlanConfig(1, 2, 2, []Ingredient{{3, 1}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
	if _, err := expandPlanGraph(planGraphInput{Roots: []planRoot{
		{TargetID: 1, RunsPerLine: math.MaxInt64/2 + 1, Lines: 1, Config: overflowOutput},
	}}); err == nil {
		t.Fatal("root output overflow accepted")
	}
	slow := testPlanConfig(1, 2, 1, []Ingredient{{3, 1}}, 0, 0, 1, math.MaxInt64, testPlanSite(0, 1, 1))
	if _, err := expandPlanGraph(planGraphInput{Roots: []planRoot{
		{TargetID: 1, RunsPerLine: 2, Lines: 1, Config: slow},
	}}); err == nil || !strings.Contains(err.Error(), "line time overflow") {
		t.Fatalf("line time overflow error = %v", err)
	}
}

func TestGrossLinesCompatibilityWrapperValidatesUnusedConfigs(t *testing.T) {
	empty, err := GrossLines(nil, []ConfiguredRecipe{{
		Recipe:          Recipe{ProductID: 1, Output: 1, Inputs: []Ingredient{{2, 1}}},
		FactorNumerator: 1, FactorDenominator: 1, MaxRunsPerLine: 1,
	}})
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty GrossLines = %+v, %v", empty, err)
	}
	// Unused cyclic configurations are still rejected by the legacy helper.
	if _, err := GrossLines(nil, []ConfiguredRecipe{{
		Recipe:          Recipe{ProductID: 1, Output: 1, Inputs: []Ingredient{{1, 1}}},
		FactorNumerator: 1, FactorDenominator: 1, MaxRunsPerLine: 1,
	}}); err == nil {
		t.Fatal("unused cycle accepted")
	}
}
