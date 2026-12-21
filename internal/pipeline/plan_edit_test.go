package pipeline

import (
	"math"
	"reflect"
	"testing"
)

func TestInventedIntermediateDefaultsLicensedRunsAndMaterialRounding(t *testing.T) {
	route := Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002}
	detail := resolvedRecipe{
		Recipe:      Recipe{ProductID: 92002, Output: 1, Inputs: []Ingredient{{94001, 3}}},
		BaseSeconds: 600,
	}
	origins := map[int64][]InventionOrigin{
		91002: {{BlueprintID: 91101, ProductBlueprintID: 91002, Runs: 10, Probability: .34}},
	}
	delta := func(id int64) (int64, int64, int64, error) {
		if id == 34201 {
			return 2, 4, 2, nil
		}
		return 0, 0, 0, nil
	}
	site := func(Route, int64, int64) (Site, error) {
		return Site{ID: 1, Material: 0.99, Time: 1, Cost: 1}, nil
	}
	selection := intermediateSelection{route: route, source: "default"}

	cfg, err := intermediatePlanConfig(92002, selection, detail, nil, nil, origins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DecryptorID != 0 || cfg.DecryptorSource != "none" ||
		cfg.ME != 2 || cfg.MESource != "invention" ||
		cfg.TE != 4 || cfg.TESource != "invention" ||
		cfg.MaxRunsPerLine != 10 || cfg.CapSource != "invention" ||
		cfg.OriginID != 91101 || cfg.OriginSource != "automatic" {
		t.Fatalf("invented intermediate defaults = %+v", cfg)
	}

	rootCfg := planConfig{
		Route:           Route{ProductID: 92001, Kind: "blueprint", RecipeID: 91001},
		Recipe:          Recipe{ProductID: 92001, Output: 1, Inputs: []Ingredient{{92002, 1}}},
		BaseSeconds:     600,
		MaxRunsPerLine:  20,
		Site:            Site{ID: 1, Material: 1, Time: 1, Cost: 1},
		Source:          "target",
		MESource:        "target",
		TESource:        "target",
		CapSource:       "target",
		DecryptorSource: "none",
		OriginSource:    "none",
	}
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 20, Lines: 1, Config: rootCfg}},
		ResolveIntermediate: func(productID, targetID int64) (planConfig, bool, error) {
			if productID == 92002 {
				return cfg, true, nil
			}
			return planConfig{}, false, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var step Step
	for _, candidate := range layout.Steps {
		if !candidate.Root && candidate.ProductID == 92002 {
			step = candidate
		}
	}
	if step.Key == "" || step.Runs != 20 || step.ME != 2 || step.TE != 4 || step.MaxRunsPerLine != 10 {
		t.Fatalf("invented intermediate step = %+v", step)
	}
	var runs []int64
	for _, line := range layout.Lines {
		if line.StepKey == step.Key {
			runs = append(runs, line.Runs)
		}
	}
	if !reflect.DeepEqual(runs, []int64{10, 10}) {
		t.Fatalf("invented copy split runs = %v, want [10 10]", runs)
	}
	var lineQuantities []int64
	var quantity int64
	for _, edge := range layout.Edges {
		if edge.ConsumerKey == step.Key && edge.ProductID == 94001 {
			lineQuantities = edge.LineQuantities
			quantity = edge.Quantity
		}
	}
	// 3 base * 10 runs * 98% ME * 0.99 facility = 29.106, rounded up per
	// line to 30 + 30. One uncapped 20-run line would round 58.212 to 59.
	if !reflect.DeepEqual(lineQuantities, []int64{30, 30}) || quantity != 60 {
		t.Fatalf("line material quantities = %v total=%d, want [30 30] and 60", lineQuantities, quantity)
	}

	// Explicit settings remain authoritative over invented defaults.
	copiedCap := int64(7)
	defaults := map[string]BlueprintDefault{
		defaultKey("blueprint", 91002): {
			RecipeKind: "blueprint", RecipeID: 91002, MakeProduct: true,
			MaterialEfficiency: 7, TimeEfficiency: 12, MaxRunsPerLine: copiedCap,
		},
	}
	copiedCfg, err := intermediatePlanConfig(92002, selection, detail, defaults, nil, origins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if copiedCfg.MaxRunsPerLine != 7 || copiedCfg.CapSource != "copied" {
		t.Fatalf("copied cap not respected: %+v", copiedCfg)
	}
	maxOverride := int64(4)
	overrideCfg, err := intermediatePlanConfig(92002, selection, detail, defaults,
		map[overrideKey]Override{{TargetID: 0, ProductID: 92002}: {TargetID: 0, ProductID: 92002, MaxRunsPerLine: &maxOverride}},
		origins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if overrideCfg.MaxRunsPerLine != 4 || overrideCfg.CapSource != "override" {
		t.Fatalf("override cap not respected: %+v", overrideCfg)
	}

	// A selected decryptor extends the licensed copy runs, and an explicit
	// manual ME/TE override is absolute rather than additive.
	decryptor := int64(34201)
	me, te := int32(5), int32(6)
	manualCfg, err := intermediatePlanConfig(92002, selection, detail, nil,
		map[overrideKey]Override{{TargetID: 0, ProductID: 92002}: {
			TargetID: 0, ProductID: 92002, DecryptorTypeID: &decryptor, MaterialEfficiency: &me, TimeEfficiency: &te,
		}}, origins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if manualCfg.MaxRunsPerLine != 12 || manualCfg.CapSource != "invention" ||
		manualCfg.DecryptorID != decryptor || manualCfg.ME != 5 || manualCfg.MESource != "override" ||
		manualCfg.TE != 6 || manualCfg.TESource != "override" {
		t.Fatalf("decryptor/manual override config = %+v", manualCfg)
	}

	// Marking the blueprint as an existing copy disables invented defaults.
	selectionExisting := intermediateSelection{route: route, source: "default"}
	existingOrigins := map[int64][]InventionOrigin{
		91002: {{BlueprintID: 91101, ProductBlueprintID: 91002, Runs: 10, Probability: .34}},
	}
	existingCfg, err := intermediatePlanConfig(92002, selectionExisting, detail, nil,
		map[overrideKey]Override{{TargetID: 0, ProductID: 92002}: {TargetID: 0, ProductID: 92002, ScienceMode: "existing"}},
		existingOrigins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if existingCfg.MaxRunsPerLine != math.MaxInt64 || existingCfg.CapSource != "fallback" ||
		existingCfg.ME != 0 || existingCfg.MESource != "fallback" {
		t.Fatalf("existing copy disabled invented defaults unexpectedly: %+v", existingCfg)
	}
}

func TestTargetRemainderSplitPreservesCommitment(t *testing.T) {
	total, err := targetTotalRuns(7, 3, 6)
	if err != nil || total != 20 {
		t.Fatalf("targetTotalRuns(7,3,6) = %d,%v want 20", total, err)
	}
	lines, remainder, err := splitTargetTotalRuns(20, 7)
	if err != nil || lines != 3 || remainder != 6 {
		t.Fatalf("splitTargetTotalRuns(20,7) = %d,%d,%v want 3,6", lines, remainder, err)
	}
	lines, remainder, err = splitTargetTotalRuns(20, 10)
	if err != nil || lines != 2 || remainder != 0 {
		t.Fatalf("splitTargetTotalRuns(20,10) = %d,%d,%v want 2,0", lines, remainder, err)
	}
	lines, remainder, err = splitTargetTotalRuns(5, 7)
	if err != nil || lines != 1 || remainder != 5 {
		t.Fatalf("splitTargetTotalRuns(5,7) = %d,%d,%v want 1,5", lines, remainder, err)
	}
	if _, _, err := splitTargetTotalRuns(20, 0); err == nil {
		t.Fatal("zero runs per line accepted")
	}

	rootCfg := planConfig{
		Route:           Route{ProductID: 92001, Kind: "blueprint", RecipeID: 91001},
		Recipe:          Recipe{ProductID: 92001, Output: 1},
		BaseSeconds:     600,
		MaxRunsPerLine:  7,
		Site:            Site{ID: 1, Material: 1, Time: 1, Cost: 1},
		Source:          "target",
		MESource:        "target",
		TESource:        "target",
		CapSource:       "explicit",
		DecryptorSource: "none",
		OriginSource:    "none",
	}
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 7, Lines: 3, RemainderRuns: 6, Config: rootCfg}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var runs []int64
	for _, line := range layout.Lines {
		runs = append(runs, line.Runs)
	}
	if !reflect.DeepEqual(runs, []int64{7, 7, 6}) {
		t.Fatalf("remainder target split = %v, want [7 7 6]", runs)
	}
	if len(layout.Steps) != 1 || layout.Steps[0].Runs != 20 || layout.Steps[0].Output != 20 {
		t.Fatalf("remainder target total commitment = %+v, want 20", layout.Steps)
	}
}
