package pipelines

import (
	"context"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pipeline"
	"evesynapse/internal/reactionplan"
)

func TestBuildSitePickerAutomaticCopiedPinnedAndInvalid(t *testing.T) {
	one, two, invalid := int64(1), int64(2), int64(99)
	options := []siteOption{{ID: one, Name: "Alpha Raitaru"}, {ID: two, Name: "Beta Raitaru"}}
	baseStep := pipeline.Step{ProductID: 587, Kind: "blueprint", RecipeID: 691,
		Site: pipeline.Site{Name: "Auto Raitaru", Source: "automatic"}}
	base := sitePickerInput{
		productID: 587, revision: 9, jobID: 4, name: "Rifter", view: "plan",
		steps: []pipeline.Step{baseStep}, options: options,
	}

	picker := buildSitePicker(base)
	if picker.ProductID != 587 || picker.Revision != 9 || picker.JobID != 4 || picker.Name != "Rifter" || picker.View != "plan" ||
		picker.Selected != "0" || picker.Resolved != "Auto Raitaru" || picker.Review || len(picker.Options) != 2 {
		t.Fatalf("automatic picker = %+v", picker)
	}

	pinned := base
	pinned.steps = []pipeline.Step{{ProductID: 587, Kind: "blueprint", RecipeID: 691,
		Site: pipeline.Site{ID: one, Name: "Alpha Raitaru", Source: "explicit"}}}
	picker = buildSitePicker(pinned)
	if picker.Selected != "1" || picker.Resolved != "" || picker.Review ||
		len(picker.Options) != 2 || picker.Options[0].ID != one || picker.Options[0].Name != "Alpha Raitaru" {
		t.Fatalf("pinned picker = %+v", picker)
	}

	copied := base
	copied.steps = []pipeline.Step{{ProductID: 587, Kind: "blueprint", RecipeID: 691,
		Site: pipeline.Site{ID: two, Name: "Beta Raitaru", Source: "blueprint"}}}
	picker = buildSitePicker(copied)
	if picker.Selected != "2" || picker.Resolved != "" || picker.Review {
		t.Fatalf("copied picker = %+v", picker)
	}

	badCopied := base
	badCopied.steps = []pipeline.Step{{ProductID: 587, Kind: "blueprint", RecipeID: 691,
		Site: pipeline.Site{ID: invalid, Name: "Gone", Source: "blueprint", Review: true}}}
	picker = buildSitePicker(badCopied)
	if picker.Selected != "unavailable" || picker.Resolved != "" || !picker.Review {
		t.Fatalf("ineligible copied picker = %+v", picker)
	}

	badPin := base
	badPin.steps = []pipeline.Step{{ProductID: 587, Kind: "blueprint", RecipeID: 691,
		Site: pipeline.Site{ID: invalid, Name: "Gone", Source: "explicit", Review: true}}}
	picker = buildSitePicker(badPin)
	if picker.Selected != "unavailable" || picker.Resolved != "" || !picker.Review {
		t.Fatalf("ineligible pin picker = %+v", picker)
	}
}

func TestBuildSitePickerMixedAndRootTargets(t *testing.T) {
	one, two := int64(1), int64(2)
	options := []siteOption{{ID: one, Name: "Alpha Raitaru"}, {ID: two, Name: "Beta Raitaru"}}
	mixed := sitePickerInput{
		productID: 93010, revision: 3, jobID: 7, name: "Shared Module", view: "breakdown",
		steps: []pipeline.Step{
			{ProductID: 93010, Kind: "blueprint", RecipeID: 93103, TargetIDs: []int64{10},
				Site: pipeline.Site{ID: one, Name: "Alpha Raitaru", Source: "explicit"}},
			{ProductID: 93010, Kind: "blueprint", RecipeID: 93103, TargetIDs: []int64{20},
				Site: pipeline.Site{ID: two, Name: "Beta Raitaru", Source: "explicit"}},
		},
		options: options,
	}
	picker := buildSitePicker(mixed)
	if picker.Selected != "mixed" || picker.Resolved != "" || !picker.Review || len(picker.Options) != 2 {
		t.Fatalf("mixed picker = %+v", picker)
	}

	root := sitePickerInput{
		productID: 587, revision: 2, jobID: 8, name: "Rifter", view: "plan",
		steps: []pipeline.Step{{Root: true, TargetID: 11, ProductID: 587, Kind: "blueprint", RecipeID: 691,
			Site: pipeline.Site{ID: one, Name: "Alpha Raitaru", Source: "explicit"}}},
		options: options,
	}
	picker = buildSitePicker(root)
	if picker.Selected != "1" || picker.Review {
		t.Fatalf("root pinned picker = %+v", picker)
	}

	duplicate := root
	duplicate.steps = []pipeline.Step{
		{Root: true, TargetID: 11, ProductID: 587, Kind: "blueprint", RecipeID: 691,
			Site: pipeline.Site{ID: one, Name: "Alpha Raitaru", Source: "explicit"}},
		{Root: true, TargetID: 12, ProductID: 587, Kind: "blueprint", RecipeID: 691,
			Site: pipeline.Site{ID: two, Name: "Beta Raitaru", Source: "explicit"}},
	}
	picker = buildSitePicker(duplicate)
	if picker.Selected != "mixed" || !picker.Review {
		t.Fatalf("duplicate root mixed picker = %+v", picker)
	}
}

func TestSitePickerBuilderNilForPlanetaryAndBuy(t *testing.T) {
	builder := newSitePickerBuilder(context.Background(), nil, 1, 1, 1, "plan", nil,
		[]pipeline.Step{
			{ProductID: 587, Kind: "blueprint", RecipeID: 691},
			{ProductID: 900, Kind: "planetary", RecipeID: 65},
		}, nil)
	if picker, err := builder.pickerForProduct(900); err != nil || picker != nil {
		t.Fatalf("planetary picker = %+v, %v", picker, err)
	}
	if picker, err := builder.pickerForProduct(12345); err != nil || picker != nil {
		t.Fatalf("buy picker = %+v, %v", picker, err)
	}
}

func TestLoadSitePickerOptionsIncludesManualOnlyAndExcludesIneligible(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)
	basicRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	alpha := insertPipelineTestFacility(t, pool, owner, "Alpha Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)
	beta := insertPipelineTestFacility(t, pool, owner, "Beta Manual Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, false, basicRig, []int64{35878}, true)
	insertPipelineTestFacility(t, pool, owner, "Legacy Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, nil, false)
	insertPipelineTestFacility(t, pool, owner, "Reaction Tatara", pipelineTestNullsec,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)
	insertPipelineTestFacility(t, pool, other, "Foreign Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)

	tx := resolveSiteTx(t, pool)
	options, err := loadSitePickerOptions(ctx, tx, owner, 587, "manufacturing")
	if err != nil {
		t.Fatal(err)
	}
	if len(options) != 2 || options[0].ID != alpha || options[0].Name != "Alpha Raitaru" ||
		options[1].ID != beta || options[1].Name != "Beta Manual Raitaru" {
		t.Fatalf("eligible site options = %+v, want alpha and manual-only beta", options)
	}
	for _, option := range options {
		if option.Name == "Legacy Raitaru" || option.Name == "Reaction Tatara" || option.Name == "Foreign Raitaru" {
			t.Fatalf("ineligible site leaked into options: %+v", options)
		}
	}
}

func TestParseSiteRequestValidatesFieldsAndRejectsTargetSpecific(t *testing.T) {
	for _, values := range []map[string][]string{
		{"product_id": {"93010"}, "facility": {"0"}},
		{"product_id": {"93010"}, "facility": {"42"}},
		{"product_id": {"93010"}, "facility": {"42"}, "target_id": {"0"}},
	} {
		productID, facilityID, err := parseSiteRequest(values)
		if err != nil || productID != 93010 || (facilityID != 0 && facilityID != 42) {
			t.Fatalf("parseSiteRequest(%v) = %d %d %v", values, productID, facilityID, err)
		}
	}
	for _, values := range []map[string][]string{
		{"product_id": {"93010"}, "facility": {"42"}, "target_id": {"12"}},
		{"product_id": {"93010"}, "facility": {"42"}, "target_id": {"12", "13"}},
		{"product_id": {"0"}, "facility": {"42"}},
		{"product_id": {""}, "facility": {"42"}},
		{"product_id": {"93010", "93011"}, "facility": {"42"}},
		{"product_id": {"93010"}},
		{"product_id": {"93010"}, "facility": {""}},
		{"product_id": {"93010"}, "facility": {"-1"}},
		{"product_id": {"93010"}, "facility": {"abc"}},
	} {
		if productID, facilityID, err := parseSiteRequest(values); err == nil {
			t.Fatalf("invalid site request accepted: %d %d from %v", productID, facilityID, values)
		}
	}
}
