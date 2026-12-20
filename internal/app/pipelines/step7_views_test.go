package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
	"evesynapse/internal/reactionplan"
)

func unrefinedTestBatch() *pipeline.UnrefinedBatch {
	return &pipeline.UnrefinedBatch{
		Pair: pipeline.ReactionPair{
			ProductID: 16667, NormalFormula: 46176, NormalOutput: 200,
			RawFormula: 46199, RawProductID: 29661, RawOutput: 1, RawPortionSize: 1,
		},
		ScrapYield: 0.55, Runs: 5, RawQuantity: 5, Remainder: 0, Output: 200,
		Byproducts: []pipeline.Ingredient{{TypeID: 16675, Quantity: 475}},
	}
}

func TestConversionViewFromUnrefinedStepAndBatch(t *testing.T) {
	steps := []pipeline.Step{
		{
			Key: "intermediate:16667", ProductID: 16667, RecipeID: 46199, Kind: "reaction",
			Unrefined: unrefinedTestBatch(),
		},
		{Key: "intermediate:34", ProductID: 34, RecipeID: 35, Kind: "reaction"},
	}
	names := map[int64]string{
		16667: "Neo Mercurite", 29661: "Unrefined Neo Mercurite", 16675: "Mercury",
	}
	views := buildConversionViews(steps, names)
	if len(views) != 1 {
		t.Fatalf("conversion views = %+v", views)
	}
	view := views["intermediate:16667"]
	if view == nil {
		t.Fatal("missing unrefined conversion view")
	}
	if view.NormalFormula != 46176 || view.RawFormula != 46199 || view.RawProductID != 29661 ||
		view.RawQuantity != 5 || view.Remainder != 0 || view.Output != 200 ||
		view.RawName != "Unrefined Neo Mercurite" || view.ScrapPct != "55" {
		t.Fatalf("conversion view = %+v", view)
	}
	if len(view.Byproducts) != 1 || view.Byproducts[0].TypeID != 16675 ||
		view.Byproducts[0].Quantity != 475 || view.Byproducts[0].Name != "Mercury" {
		t.Fatalf("byproduct views = %+v", view.Byproducts)
	}

	// Both Breakdown step rows and Plan step rows use the same batch view.
	layout := pipeline.Layout{Steps: steps}
	stepViews, err := buildStepViews(context.Background(), nil, layout, nil, names, map[int64][]originOption{})
	if err != nil {
		t.Fatal(err)
	}
	if stepViews[0].Conversion == nil || stepViews[0].Conversion.RawFormula != 46199 ||
		stepViews[0].Conversion.Byproducts[0].Name != "Mercury" || stepViews[1].Conversion != nil {
		t.Fatalf("step conversion views = %+v / %+v", stepViews[0].Conversion, stepViews[1].Conversion)
	}
	// The Breakdown row shows the raw item it actually runs; the logical
	// product stays on the step for forms, pickers and quantities.
	if stepViews[0].DisplayName != "Unrefined Neo Mercurite" || stepViews[0].DisplayProductID != 29661 ||
		stepViews[0].Name != "Neo Mercurite" || stepViews[0].ProductID != 16667 ||
		stepViews[1].DisplayName != "Type #34" || stepViews[1].DisplayProductID != 34 {
		t.Fatalf("step row identity = %+v / %+v", stepViews[0], stepViews[1])
	}
	lines := []lineView{
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:16667", ProductID: 16667}},
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:34", ProductID: 34}},
	}
	applyLineNamesAndConversions(lines, steps, names)
	if lines[0].Name != "Neo Mercurite" || lines[0].Conversion == nil ||
		lines[0].Conversion.NormalFormula != 46176 || lines[1].Conversion != nil {
		t.Fatalf("plan line conversions = %+v / %+v", lines[0].Conversion, lines[1].Conversion)
	}
	if lines[0].DisplayName != "Unrefined Neo Mercurite" || lines[0].DisplayProductID != 29661 ||
		lines[0].ProductID != 16667 || lines[1].DisplayName != "Type #34" || lines[1].DisplayProductID != 34 {
		t.Fatalf("plan line identity = %+v / %+v", lines[0], lines[1])
	}
}

func TestRawRowIdentityFallsBackToTheLogicalProduct(t *testing.T) {
	name, id := rawRowIdentity(16667, "Neo Mercurite", nil)
	if name != "Neo Mercurite" || id != 16667 {
		t.Fatalf("plain step identity = %q %d", name, id)
	}
	name, id = rawRowIdentity(16667, "Neo Mercurite", &conversionView{RawProductID: 0})
	if name != "Neo Mercurite" || id != 16667 {
		t.Fatalf("identity without a raw product = %q %d", name, id)
	}
	name, id = rawRowIdentity(16667, "Neo Mercurite", &conversionView{RawProductID: 29661, RawName: "  "})
	if name != "Neo Mercurite" || id != 16667 {
		t.Fatalf("identity without a raw name = %q %d", name, id)
	}
	name, id = rawRowIdentity(16667, "Neo Mercurite", &conversionView{RawProductID: 29661, RawName: "Unrefined Neo Mercurite"})
	if name != "Unrefined Neo Mercurite" || id != 29661 {
		t.Fatalf("raw identity = %q %d", name, id)
	}
}

func TestConversionViewFormatsScrapPercentConsistently(t *testing.T) {
	for _, tc := range []struct {
		yield float64
		want  string
	}{
		{0.55, "55"},
		{0.5, "50"},
		{0, "0"},
		{1, "100"},
	} {
		if got := scrapPercentString(tc.yield); got != tc.want {
			t.Fatalf("scrapPercentString(%v) = %q, want %q", tc.yield, got, tc.want)
		}
	}
	batch := unrefinedTestBatch()
	batch.ScrapYield = 0
	view := conversionViewForStep(pipeline.Step{Key: "intermediate:16667", ProductID: 16667, RecipeID: 46199, Unrefined: batch}, nil)
	if view == nil || view.ScrapPct != "0" || view.RawName != "Type #29661" {
		t.Fatalf("zero scrap conversion view = %+v", view)
	}
}

func TestSitePickerRawRouteUsesRawEligibilityAndPostsLogicalNormal(t *testing.T) {
	normalID, rawID := int64(16667), int64(29661)
	steps := []pipeline.Step{{
		Key: "intermediate:16667", ProductID: normalID, RecipeID: 46199, Kind: "reaction",
		Unrefined: &pipeline.UnrefinedBatch{Pair: pipeline.ReactionPair{
			ProductID: normalID, NormalFormula: 46176, RawFormula: 46199, RawProductID: rawID,
		}},
		Site: pipeline.Site{Source: "automatic", Name: "Raw Eligible Tatara"},
	}}
	if got := sitePickerEligibilityProduct(normalID, steps); got != rawID {
		t.Fatalf("eligibility product = %d, want raw %d", got, rawID)
	}
	if got := sitePickerEligibilityProduct(normalID, []pipeline.Step{{ProductID: normalID, Kind: "reaction"}}); got != normalID {
		t.Fatalf("normal eligibility product = %d, want %d", got, normalID)
	}
	builder := newSitePickerBuilder(context.Background(), nil, 1, 1, 1, "plan",
		map[int64]string{normalID: "Neo Mercurite"}, steps, nil)
	builder.options[siteOptionKey{productID: rawID, activity: "reaction"}] = []siteOption{{ID: 7, Name: "Raw Eligible Tatara"}}
	builder.options[siteOptionKey{productID: normalID, activity: "reaction"}] = []siteOption{{ID: 8, Name: "Normal Only Tatara"}}
	picker, err := builder.pickerForProduct(normalID)
	if err != nil {
		t.Fatal(err)
	}
	if picker == nil || picker.ProductID != normalID || picker.Name != "Neo Mercurite" {
		t.Fatalf("raw route picker = %+v", picker)
	}
	if len(picker.Options) != 1 || picker.Options[0].ID != 7 || picker.Options[0].Name != "Raw Eligible Tatara" {
		t.Fatalf("raw route picker options = %+v, want raw product eligibility", picker.Options)
	}
	if picker.Selected != "0" || picker.Resolved != "Raw Eligible Tatara" {
		t.Fatalf("raw route picker selection = %+v", picker)
	}
}

func TestLoadLayoutNamesIncludesUnrefinedTypesAndConversions(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(16667,'Neo Mercurite',428,1),(29661,'Unrefined Neo Mercurite',428,1),
		(16675,'Mercury',428,1)`); err != nil {
		t.Fatal(err)
	}
	layout := pipeline.Layout{Steps: []pipeline.Step{{
		Key: "intermediate:16667", ProductID: 16667, RecipeID: 46199, Kind: "reaction",
		Unrefined: unrefinedTestBatch(),
	}}}
	names, _, err := loadLayoutNames(ctx, resolveSiteTx(t, pool), layout)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{16667, 29661, 16675} {
		if strings.TrimSpace(names[id]) == "" {
			t.Fatalf("loadLayoutNames missing type %d: %+v", id, names)
		}
	}
	view := buildConversionViews(layout.Steps, names)["intermediate:16667"]
	if view == nil || view.RawName != "Unrefined Neo Mercurite" ||
		len(view.Byproducts) != 1 || view.Byproducts[0].Name != "Mercury" {
		t.Fatalf("conversion names = %+v", view)
	}
}

// The reapply preview keeps the copied blueprint defaults and nothing else:
// reaction routes and scrap efficiency are account settings every job reads
// directly, so they are never copied, named or listed as a change.
func TestPreviewKeepsBlueprintDefaultsAndDropsReactionSettings(t *testing.T) {
	preview := pipeline.DefaultsPreview{
		Token:  "token",
		Before: []pipeline.BlueprintDefault{{RecipeKind: "blueprint", RecipeID: 11401}},
		After:  []pipeline.BlueprintDefault{{RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true}},
	}
	view := previewDefaultsForView(preview)
	if view.Token != "token" || len(view.Before) != 1 || len(view.After) != 1 {
		t.Fatalf("preview view = %+v", view)
	}
	if !view.After[0].MakeProduct {
		t.Fatalf("blueprint default preview lost: %+v", view.After[0])
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"Reaction", "Scrap", "Route", "Yield"} {
		if strings.Contains(string(raw), unwanted) {
			t.Fatalf("preview view still exposes %q: %s", unwanted, raw)
		}
	}
}

func TestLoadPreviewNameDataCoversCopiedBlueprintDefaultsOnly(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published) VALUES
		(16667,'Neo Mercurite',1),(29661,'Unrefined Neo Mercurite',1),
		(46176,'Neo Mercurite Reaction Formula',1),(46199,'Unrefined Neo Mercurite Reaction Formula',1),
		(11401,'Jaguar Blueprint',1),(587,'Jaguar',1);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES
		(46176,16667,200,true),(46199,29661,1,true),(11401,587,1,false)`); err != nil {
		t.Fatal(err)
	}
	preview := pipeline.DefaultsPreview{
		Before: []pipeline.BlueprintDefault{{RecipeKind: "blueprint", RecipeID: 11401}},
		After:  []pipeline.BlueprintDefault{{RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true}},
	}
	data, err := loadPreviewNameData(ctx, resolveSiteTx(t, pool), preview, pipeline.Job{}, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if data.recipes[11401] != "Jaguar Blueprint" {
		t.Fatalf("blueprint default names = %+v", data.recipes)
	}
	// No reaction formula is looked up for the preview any more.
	for _, id := range []int64{46176, 46199} {
		if name, ok := data.recipes[id]; ok {
			t.Fatalf("reaction formula %d still named in the preview: %q", id, name)
		}
	}
	if _, ok := data.types[16667]; ok {
		t.Fatalf("reaction product still loaded for the preview: %+v", data.types)
	}
}

func TestPlanRowsKeepsLogicalNormalRouteForRawStep(t *testing.T) {
	pool := openPipelinesTestDB(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published) VALUES
		(16667,'Neo Mercurite',1),(46176,'Neo Formula',1),
		(29661,'Unrefined Neo Mercurite',1),(46199,'Unrefined Formula',1);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES
		(46176,16667,200,true),(46199,29661,1,true)`); err != nil {
		t.Fatal(err)
	}
	steps := []pipeline.Step{{
		Key: "intermediate:16667", ProductID: 16667, RecipeID: 46199, Kind: "reaction",
		Unrefined: unrefinedTestBatch(),
	}}
	gross := []pipeline.Requirement{{TypeID: 16667, Intermediate: 200, Runs: 1, Produced: 200}}
	names := map[int64]string{16667: "Neo Mercurite"}
	for _, rawRoute := range []pipeline.Route{
		{ProductID: 16667, Kind: "reaction", RecipeID: 46199},
		{ProductID: 29661, Kind: "reaction", RecipeID: 46199},
		{ProductID: 16667, Kind: "reaction", RecipeID: 46176},
	} {
		rows, err := planRows(ctx, resolveSiteTx(t, pool), gross, nil, []pipeline.Route{rawRoute}, steps, nil, names)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || !rows[0].Made || len(rows[0].Options) != 1 {
			t.Fatalf("plan rows for route %+v = %+v", rawRoute, rows)
		}
		if got := rows[0].Options[0]; !got.Selected || got.ProductID != 16667 || got.Kind != "reaction" || got.RecipeID != 46176 {
			t.Fatalf("Sources option for route %+v = %+v, want selected normal formula 46176", rawRoute, got)
		}
	}
}

func TestSitePickerRawRoutePostAndOptionsUseActualRawProduct(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	if _, err := pool.Exec(ctx, `INSERT INTO sde_groups(group_id,name,category_id) VALUES
		(9999,'Unsupported Normal Product Group',4);
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(29662,'Raw Eligible Product',428,1),(16668,'Normal Ineligible Product',9999,1)`); err != nil {
		t.Fatal(err)
	}
	facilityID := insertPipelineTestFacility(t, pool, owner, "Raw Reaction Tatara", pipelineTestNullsec,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)
	tx := resolveSiteTx(t, pool)
	normalOptions, err := loadSitePickerOptions(ctx, tx, owner, 16668, "reaction")
	if err != nil {
		t.Fatal(err)
	}
	if len(normalOptions) != 0 {
		t.Fatalf("normal product unexpectedly eligible: %+v", normalOptions)
	}
	rawOptions, err := loadSitePickerOptions(ctx, tx, owner, 29662, "reaction")
	if err != nil {
		t.Fatal(err)
	}
	if len(rawOptions) != 1 || rawOptions[0].ID != facilityID || rawOptions[0].Name != "Raw Reaction Tatara" {
		t.Fatalf("raw product options = %+v, want facility %d", rawOptions, facilityID)
	}
	steps := []pipeline.Step{{
		Key: "intermediate:16668", ProductID: 16668, RecipeID: 46199, Kind: "reaction",
		Unrefined: &pipeline.UnrefinedBatch{Pair: pipeline.ReactionPair{
			ProductID: 16668, NormalFormula: 46176, RawFormula: 46199, RawProductID: 29662,
		}},
		Site: pipeline.Site{Source: "automatic"},
	}}
	builder := newSitePickerBuilder(ctx, tx, owner, 1, 1, "plan",
		map[int64]string{16668: "Normal Product"}, steps,
		[]db.UserIndustryFacility{{Activity: "reaction"}})
	picker, err := builder.pickerForProduct(16668)
	if err != nil {
		t.Fatal(err)
	}
	if picker == nil || picker.ProductID != 16668 || picker.Name != "Normal Product" {
		t.Fatalf("picker posts logical normal product: %+v", picker)
	}
	if len(picker.Options) != 1 || picker.Options[0].ID != facilityID || picker.Options[0].Name != "Raw Reaction Tatara" {
		t.Fatalf("picker options = %+v, want raw-eligible facility %d", picker.Options, facilityID)
	}
}

func TestStep7ZeroAndStaleDiagnostics(t *testing.T) {
	for _, err := range []error{
		errors.New("selected unrefined reaction route for product 16667 has invalid or zero scrap yield"),
		errors.New("zero yield cannot satisfy unrefined demand"),
	} {
		got := planErrorDiagnostic(err)
		for _, want := range []string{"scrap", "Reprocessing Settings"} {
			if !strings.Contains(got, want) {
				t.Fatalf("zero yield diagnostic = %q, missing %q", got, want)
			}
		}
		if strings.Contains(err.Error(), "product 16667") && !strings.Contains(got, "Type #16667") {
			t.Fatalf("zero yield diagnostic = %q, missing Type #16667", got)
		}
		if diag, ok := planFailureDiagnostic(err); !ok || !strings.Contains(diag, "scrap") {
			t.Fatalf("zero yield POST diagnostic = %q ok=%v", diag, ok)
		}
	}
	for _, err := range []error{
		errors.New("selected unrefined reaction route for product 16667 is stale: reaction pair unavailable"),
		errors.New("selected unrefined reaction formula for product 16667 is stale"),
	} {
		got := planErrorDiagnostic(err)
		for _, want := range []string{"stale", "Type #16667", "Unrefined Reactions"} {
			if !strings.Contains(got, want) {
				t.Fatalf("stale diagnostic = %q, missing %q", got, want)
			}
		}
		// Reaction routes are account settings, so reapplying defaults never
		// fixes a stale route.
		if strings.Contains(got, "Reapply defaults") || strings.Contains(got, "reapply defaults") {
			t.Fatalf("stale diagnostic still points at reapply: %q", got)
		}
		if diag, ok := planFailureDiagnostic(err); !ok || !strings.Contains(diag, "stale") {
			t.Fatalf("stale POST diagnostic = %q ok=%v", diag, ok)
		}
	}
	ambiguous := planErrorDiagnostic(errors.New("selected unrefined reaction route for product 16667 is ambiguous: multiple reaction pairs"))
	if !strings.Contains(ambiguous, "ambiguous") || !strings.Contains(ambiguous, "Type #16667") ||
		strings.Contains(ambiguous, "reapply defaults") {
		t.Fatalf("ambiguous diagnostic = %q", ambiguous)
	}
}
