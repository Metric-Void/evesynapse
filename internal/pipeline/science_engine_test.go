package pipeline

import (
	"reflect"
	"testing"
)

func TestResolvePlanOriginUniqueMultipleExplicitAndMissing(t *testing.T) {
	origins := map[int64][]InventionOrigin{
		91001: {
			{BlueprintID: 91111, ProductBlueprintID: 91001, Runs: 1, Probability: .5},
			{BlueprintID: 91112, ProductBlueprintID: 91001, Runs: 1, Probability: .5},
		},
		91002: {{BlueprintID: 91113, ProductBlueprintID: 91002, Runs: 1, Probability: .5}},
	}
	tests := []struct {
		name         string
		recipeID     int64
		kind         string
		originID     int64
		originSource string
		wantID       int64
		wantSource   string
	}{
		{"unique auto", 91002, "blueprint", 0, "none", 91113, "automatic"},
		{"multiple unresolved", 91001, "blueprint", 0, "none", 0, "unresolved"},
		{"no origins", 91003, "blueprint", 0, "none", 0, "none"},
		{"explicit respected", 91001, "blueprint", 91112, "target", 91112, "target"},
		{"copied respected", 91002, "blueprint", 91113, "copied", 91113, "copied"},
		{"missing explicit not switched", 91002, "blueprint", 91199, "target", 91199, "target"},
		{"missing override not switched", 91001, "blueprint", 91199, "override", 91199, "override"},
		{"non blueprint untouched", 91002, "reaction", 0, "none", 0, "none"},
	}
	for _, tc := range tests {
		gotID, gotSource := resolvePlanOrigin(tc.recipeID, tc.kind, tc.originID, tc.originSource, origins)
		if gotID != tc.wantID || gotSource != tc.wantSource {
			t.Errorf("%s: got (%d,%q), want (%d,%q)", tc.name, gotID, gotSource, tc.wantID, tc.wantSource)
		}
	}
}

func TestTargetPlanConfigScienceModesAndAutomaticOrigin(t *testing.T) {
	route := Route{ProductID: 92001, Kind: "blueprint", RecipeID: 91001}
	detail := resolvedRecipe{Recipe: Recipe{ProductID: 92001, Output: 1, Inputs: []Ingredient{{93001, 1}}}, BaseSeconds: 600}
	defaults := map[string]BlueprintDefault{
		defaultKey("blueprint", 91001): {RecipeKind: "blueprint", RecipeID: 91001, MaterialEfficiency: 7, TimeEfficiency: 12, MaxRunsPerLine: 5},
	}
	delta := func(id int64) (int64, int64, int64, error) { return 2, 4, 0, nil }
	site := func(Route, int64, int64) (Site, error) { return testPlanSite(0, 1, 1), nil }
	uniqueOrigins := map[int64][]InventionOrigin{
		91001: {{BlueprintID: 91111, ProductBlueprintID: 91001, Runs: 1, Probability: .5}},
	}
	multipleOrigins := map[int64][]InventionOrigin{
		91001: {
			{BlueprintID: 91111, ProductBlueprintID: 91001, Runs: 1, Probability: .5},
			{BlueprintID: 91112, ProductBlueprintID: 91001, Runs: 1, Probability: .5},
		},
	}
	makeTarget := func(mode string) jobTarget {
		return jobTarget{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 3, ScienceMode: mode}
	}

	// Automatic mode with one stored origin resolves it and applies the Step 4
	// invented efficiency calculation.
	cfg, err := targetPlanConfig(makeTarget(""), route, detail, defaults, uniqueOrigins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ScienceMode != "" || cfg.OriginID != 91111 || cfg.OriginSource != "automatic" ||
		cfg.ME != 2 || cfg.MESource != "invention" || cfg.TE != 4 || cfg.TESource != "invention" {
		t.Fatalf("automatic unique origin config = %+v", cfg)
	}

	// Automatic mode with multiple origins remains unresolved; math falls back
	// to copied defaults instead of silently switching to an arbitrary origin.
	cfg, err = targetPlanConfig(makeTarget(""), route, detail, defaults, multipleOrigins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OriginID != 0 || cfg.OriginSource != "unresolved" || cfg.ME != 7 || cfg.MESource != "copied" ||
		cfg.TE != 12 || cfg.TESource != "copied" {
		t.Fatalf("multiple automatic origins config = %+v", cfg)
	}

	// Existing mode ignores invention settings for math and uses copied ME/TE.
	existing := makeTarget("existing")
	decryptor := int64(34201)
	origin := int64(91111)
	existing.DecryptorOverride = &decryptor
	existing.OriginID = &origin
	cfg, err = targetPlanConfig(existing, route, detail, defaults, multipleOrigins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ScienceMode != "existing" || cfg.OriginID != 91111 || cfg.OriginSource != "target" ||
		cfg.ME != 7 || cfg.MESource != "copied" || cfg.TE != 12 || cfg.TESource != "copied" ||
		cfg.DecryptorID != decryptor {
		t.Fatalf("existing mode config = %+v", cfg)
	}

	// Existing mode still ignores invention math even when the origin was
	// automatically resolved from a unique stored origin.
	existingAuto, err := targetPlanConfig(makeTarget("existing"), route, detail, defaults, uniqueOrigins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if existingAuto.ScienceMode != "existing" || existingAuto.OriginID != 91111 ||
		existingAuto.OriginSource != "automatic" || existingAuto.ME != 7 ||
		existingAuto.MESource != "copied" || existingAuto.TE != 12 || existingAuto.TESource != "copied" {
		t.Fatalf("existing mode with automatic origin = %+v", existingAuto)
	}

	// Manual overrides stay absolute in invented modes (no bonus stacking).
	me, te := int32(5), int32(9)
	invent := makeTarget("invent")
	invent.MaterialEfficiency = &me
	invent.TimeEfficiency = &te
	invent.OriginID = &origin
	cfg, err = targetPlanConfig(invent, route, detail, defaults, multipleOrigins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ME != 5 || cfg.MESource != "target" || cfg.TE != 9 || cfg.TESource != "target" {
		t.Fatalf("absolute overrides stacked with invention: %+v", cfg)
	}

	// Explicit origin missing from SDE is never silently switched to another.
	missing := int64(91199)
	missingTarget := makeTarget("invent")
	missingTarget.OriginID = &missing
	cfg, err = targetPlanConfig(missingTarget, route, detail, defaults, uniqueOrigins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OriginID != 91199 || cfg.OriginSource != "target" {
		t.Fatalf("missing explicit origin switched: %+v", cfg)
	}
}

func TestIntermediateScienceModeJobWideOverridePrecedenceAndLegacyBranchIgnored(t *testing.T) {
	route := Route{ProductID: 93001, Kind: "blueprint", RecipeID: 91002}
	detail := resolvedRecipe{Recipe: Recipe{ProductID: 93001, Output: 1, Inputs: []Ingredient{{94001, 10}}}, BaseSeconds: 120}
	defaults := map[string]BlueprintDefault{
		defaultKey("blueprint", 91002): {RecipeKind: "blueprint", RecipeID: 91002, MakeProduct: true, MaterialEfficiency: 7, TimeEfficiency: 12, MaxRunsPerLine: 1},
	}
	origins := map[int64][]InventionOrigin{
		91002: {
			{BlueprintID: 91111, ProductBlueprintID: 91002, Runs: 1, Probability: .5},
			{BlueprintID: 91112, ProductBlueprintID: 91002, Runs: 1, Probability: .5},
		},
	}
	origin := int64(91112)
	globalOverride := Override{TargetID: 0, ProductID: 93001, ScienceMode: "invent"}
	legacyBranch := Override{TargetID: 5, ProductID: 93001, ScienceMode: "existing", OriginID: &origin}
	delta := func(id int64) (int64, int64, int64, error) { return 2, 4, 0, nil }
	site := func(Route, int64, int64) (Site, error) { return testPlanSite(0, 1, 1), nil }
	selection := intermediateSelection{route: route, source: "default"}

	// A job-wide override applies to every root; a legacy branch row must not
	// take precedence over it.
	overrides := map[overrideKey]Override{
		{TargetID: 0, ProductID: 93001}: globalOverride,
		{TargetID: 5, ProductID: 93001}: legacyBranch,
	}
	global, err := intermediatePlanConfig(93001, selection, detail, defaults, overrides, origins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if global.ScienceMode != "invent" || global.OriginID != 0 || global.OriginSource != "unresolved" ||
		global.ME != 7 || global.MESource != "copied" || global.TE != 12 || global.TESource != "copied" {
		t.Fatalf("job-wide override precedence config = %+v", global)
	}

	// A legacy branch row without a job-wide override is ignored entirely.
	legacyOnly := map[overrideKey]Override{
		{TargetID: 5, ProductID: 93001}: legacyBranch,
	}
	ignored, err := intermediatePlanConfig(93001, selection, detail, defaults, legacyOnly, origins, delta, site)
	if err != nil {
		t.Fatal(err)
	}
	if ignored.ScienceMode != "" || ignored.OriginID != 0 || ignored.OriginSource != "unresolved" ||
		ignored.ME != 7 || ignored.MESource != "copied" || ignored.TE != 12 || ignored.TESource != "copied" {
		t.Fatalf("legacy branch override not ignored: %+v", ignored)
	}
}

func TestPlanEngineScienceModeGroupingAndLegacySignature(t *testing.T) {
	root := func(id int64, mode string) planRoot {
		cfg := testPlanConfig(int64(100+id), 1000+id, 1, []Ingredient{{200, 4}}, 0, 0, 1, 10, testPlanSite(0, 1, 1))
		cfg.ScienceMode = mode
		return planRoot{TargetID: id, RunsPerLine: 1, Lines: 1, Config: cfg}
	}
	makeResolver := func(modes map[int64]string) planIntermediateFunc {
		return func(productID, targetID int64) (planConfig, bool, error) {
			if productID != 200 {
				return planConfig{}, false, nil
			}
			cfg := testPlanConfig(200, 2001, 10, []Ingredient{{300, 7}}, 0, 0, 100, 50, testPlanSite(0, 1, 1))
			cfg.ScienceMode = modes[targetID]
			return cfg, true, nil
		}
	}

	// Same mode branches aggregate and carry ScienceMode onto the Step.
	shared, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{root(1, "existing"), root(2, "existing")},
		ResolveIntermediate: makeResolver(map[int64]string{1: "existing", 2: "existing"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var sharedChild []Step
	for _, step := range shared.Steps {
		if step.Root && step.ScienceMode != "existing" {
			t.Fatalf("root science mode not carried: %+v", step)
		}
		if step.ProductID == 200 {
			sharedChild = append(sharedChild, step)
		}
	}
	if len(sharedChild) != 1 || sharedChild[0].ScienceMode != "existing" ||
		!reflect.DeepEqual(sharedChild[0].TargetIDs, []int64{1, 2}) {
		t.Fatalf("shared science mode child = %+v", sharedChild)
	}

	// Incompatible modes must not pool into one intermediate step.
	split, err := expandPlanGraph(planGraphInput{
		Roots:               []planRoot{root(1, "existing"), root(2, "invent")},
		ResolveIntermediate: makeResolver(map[int64]string{1: "existing", 2: "invent"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	var splitChildren []Step
	modes := map[int64]string{}
	for _, step := range split.Steps {
		if step.ProductID == 200 && !step.Root {
			splitChildren = append(splitChildren, step)
			modes[step.TargetID] = step.ScienceMode
		}
	}
	if len(splitChildren) != 2 || modes[1] != "existing" || modes[2] != "invent" ||
		splitChildren[0].Key == splitChildren[1].Key {
		t.Fatalf("science mode split children = %+v", splitChildren)
	}

	// Legacy unchanged work: mode is not part of line signatures, so switching
	// existing mode with identical math keeps the signature/key.
	legacy := testPlanConfig(1, 11, 1, []Ingredient{{2, 1}}, 7, 12, 1, 10, testPlanSite(0, 1, 1))
	existingCfg := legacy
	existingCfg.ScienceMode = "existing"
	a, err := expandPlanGraph(planGraphInput{Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: legacy}}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := expandPlanGraph(planGraphInput{Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: existingCfg}}})
	if err != nil {
		t.Fatal(err)
	}
	if a.Lines[0].StepKey != b.Lines[0].StepKey || a.Lines[0].Signature != b.Lines[0].Signature {
		t.Fatalf("science mode changed legacy root identity: %+v vs %+v", a.Lines[0], b.Lines[0])
	}
	if b.Steps[0].ScienceMode != "existing" || a.Steps[0].ScienceMode != "" {
		t.Fatalf("science mode not carried on root: %+v / %+v", a.Steps[0], b.Steps[0])
	}

	// Automatically resolved origin is carried on the Step but omitted from the
	// signature so it does not invalidate legacy marks when math is unchanged.
	autoCfg := legacy
	autoCfg.OriginID = 91111
	autoCfg.OriginSource = "automatic"
	c, err := expandPlanGraph(planGraphInput{Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: autoCfg}}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Lines[0].Signature != a.Lines[0].Signature {
		t.Fatalf("automatic origin changed legacy signature: %q vs %q", c.Lines[0].Signature, a.Lines[0].Signature)
	}
}
