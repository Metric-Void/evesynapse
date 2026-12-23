package pipelines

import (
	"context"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/app/industryfac"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
)

func targetCardTestSites() []siteOption {
	return []siteOption{
		{ID: 1, Name: "Alpha Raitaru", HullID: industryfac.RaitaruTypeID, Material: 0.99, Time: 0.85},
		{ID: 2, Name: "Beta Raitaru", HullID: industryfac.RaitaruTypeID, Material: 0.9702, Time: 0.85},
	}
}

func TestBuildTargetCardViewResolvedEffectiveAndPreservedOverrides(t *testing.T) {
	facilities := map[int64]db.UserIndustryFacility{
		1: {ID: 1, Name: "Alpha Raitaru", HullTypeID: industryfac.RaitaruTypeID},
		2: {ID: 2, Name: "Beta Raitaru", HullTypeID: industryfac.RaitaruTypeID},
	}
	decryptors := map[int64]pipeline.Decryptor{
		34201: {TypeID: 34201, Name: "Accelerant Decryptor", Probability: 1.2, MaterialDelta: 2, TimeDelta: 10, RunsDelta: 1},
	}
	sites := targetCardTestSites()

	copied := targetFormRow{ID: "7", ProductID: "11400", Kind: "blueprint", RecipeID: "11401", Inventable: true}
	step := &pipeline.Step{
		Key: "target:7", TargetID: 7, ProductID: 11400, RecipeID: 11401, Root: true, Kind: "blueprint",
		ME: 4, TE: 14, DecryptorID: 34201,
		Site: pipeline.Site{ID: 2, Name: "Beta Raitaru", Source: "blueprint", Material: 0.9702, Time: 0.85},
	}
	card := buildTargetCardView(copied, step, sites, facilities, decryptors)
	if card.ME != "4" || card.TE != "14" || card.SiteName != "Beta Raitaru" || card.HullID != industryfac.RaitaruTypeID ||
		card.SiteTooltip != "Beta Raitaru · TE 15% · ME 2.98%" ||
		card.DecryptorID != 34201 || card.DecryptorName != "Accelerant Decryptor" ||
		card.DecryptorTooltip != "Accelerant Decryptor · runs +1 · TE +10% · ME +2%" || len(card.Sites) != 2 ||
		card.Sites[0].ID != 1 || card.Sites[0].Name != "Alpha Raitaru" || card.Sites[0].HullID != industryfac.RaitaruTypeID ||
		card.Sites[0].StructureTooltip() != "Alpha Raitaru · TE 15% · ME 1%" ||
		card.Sites[1].HullID != industryfac.RaitaruTypeID ||
		card.Sites[1].StructureTooltip() != "Beta Raitaru · TE 15% · ME 2.98%" {
		t.Fatalf("copied-default card = %+v", card)
	}
	if copied.FacilityID != "" || copied.Decryptor != "" {
		t.Fatalf("copied-default raw states changed: %+v", copied)
	}

	// Automatic site is preserved raw as "0" while Card names the resolved site.
	automatic := copied
	automatic.FacilityID = "0"
	automatic.Decryptor = "0"
	step.Site = pipeline.Site{ID: 1, Name: "Alpha Raitaru", Source: "automatic", Material: 0.99, Time: 0.85}
	step.DecryptorID = 0
	card = buildTargetCardView(automatic, step, sites, facilities, decryptors)
	if card.SiteName != "Alpha Raitaru" || card.HullID != industryfac.RaitaruTypeID ||
		card.SiteTooltip != "Alpha Raitaru · TE 15% · ME 1%" ||
		card.DecryptorID != 0 || card.DecryptorName != "No decryptor" || card.DecryptorTooltip != "No decryptor" {
		t.Fatalf("automatic/no-decryptor card = %+v", card)
	}

	// Explicit existing but unavailable (review) override keeps its resolved name
	// and raw explicit state, and its hull when the saved facility still exists.
	unavailable := copied
	unavailable.FacilityID = "99"
	unavailable.Decryptor = "34201"
	step.Site = pipeline.Site{ID: 99, Name: "Legacy Raitaru", Source: "explicit", Review: true}
	step.DecryptorID = 34201
	card = buildTargetCardView(unavailable, step, sites, facilities, decryptors)
	if card.SiteName != "Legacy Raitaru" || card.SiteTooltip != "Legacy Raitaru" || card.HullID != 0 || card.DecryptorID != 34201 ||
		card.DecryptorName != "Accelerant Decryptor" || unavailable.FacilityID != "99" || unavailable.Decryptor != "34201" {
		t.Fatalf("unavailable explicit override card = %+v row=%+v", card, unavailable)
	}

	// When the layout itself cannot resolve an explicit decryptor, the card is
	// still present and names only what the batched data can resolve.
	unavailable.Decryptor = "99999"
	unavailable.FacilityID = "1"
	card = buildTargetCardView(unavailable, nil, sites, facilities, decryptors)
	if card.SiteName != "Alpha Raitaru" || card.SiteTooltip != "Alpha Raitaru" || card.HullID != industryfac.RaitaruTypeID ||
		card.DecryptorID != 0 || card.DecryptorName != "" || card.DecryptorTooltip != "" || len(card.Sites) != 2 {
		t.Fatalf("unavailable layout fallback card = %+v", card)
	}
	if unavailable.Decryptor != "99999" || unavailable.FacilityID != "1" {
		t.Fatalf("fallback dropped explicit override: %+v", unavailable)
	}

	// Reaction rows have no blueprint ME/TE or decryptor placeholder, but the
	// structure hover still shows the reaction site's own time/material bonuses.
	reaction := targetFormRow{ID: "8", ProductID: "900003", Kind: "reaction", RecipeID: "46176"}
	reactionStep := &pipeline.Step{Key: "target:8", TargetID: 8, ProductID: 900003, RecipeID: 46176, Root: true,
		Kind: "reaction", Site: pipeline.Site{ID: 1, Name: "Alpha Raitaru", Source: "explicit", Material: 0.98, Time: 0.75}}
	card = buildTargetCardView(reaction, reactionStep, nil, facilities, decryptors)
	if card.ME != "" || card.TE != "" || card.DecryptorID != 0 || card.DecryptorName != "" || card.DecryptorTooltip != "" ||
		card.SiteName != "Alpha Raitaru" || card.SiteTooltip != "Alpha Raitaru · TE 25% · ME 2%" ||
		card.HullID != industryfac.RaitaruTypeID {
		t.Fatalf("reaction card = %+v", card)
	}
}

func seedTargetCardTestSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO sde_groups(group_id,name,category_id) VALUES (1304,'Decryptors',1) ON CONFLICT DO NOTHING;
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (34,'Tritanium',18,1),(691,'Rifter Blueprint',105,1),(587,'Rifter',25,1),
		 (11401,'Jaguar Blueprint',105,1),(11400,'Jaguar',324,1),
		 (34201,'Accelerant Decryptor',1304,1)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,copying_time_seconds,is_reaction) VALUES
		 (691,587,1,6000,4800,false),(11401,11400,1,12000,9600,false)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (691,34,10),(11401,34,20)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (691,11401,1,0.3)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		 (1112,'inventionProbabilityMultiplier',0),(1113,'inventionMEModifier',0),
		 (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		 (34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,1)
		 ON CONFLICT DO NOTHING;`)
	if err != nil {
		t.Fatalf("seed target card SDE: %v", err)
	}
}

func targetCardRowsForTest(job pipeline.Job) []targetFormRow {
	var rows []targetFormRow
	for _, target := range job.Targets {
		row := targetFormRow{
			ID: strconv.FormatInt(target.ID, 10), ProductID: strconv.FormatInt(target.ProductID, 10),
			Kind: target.RecipeKind, RecipeID: strconv.FormatInt(target.RecipeID, 10),
			Runs: strconv.FormatInt(target.RunsPerLine, 10), Lines: strconv.FormatInt(target.Lines, 10),
		}
		if target.MaterialEfficiency != nil {
			row.MaterialEfficiency = strconv.FormatInt(int64(*target.MaterialEfficiency), 10)
		}
		if target.TimeEfficiency != nil {
			row.TimeEfficiency = strconv.FormatInt(int64(*target.TimeEfficiency), 10)
		}
		if target.FacilityID != nil {
			row.FacilityID = strconv.FormatInt(*target.FacilityID, 10)
		}
		if target.DecryptorOverride != nil {
			row.Decryptor = strconv.FormatInt(*target.DecryptorOverride, 10)
		}
		if target.OriginID != nil {
			row.OriginID = strconv.FormatInt(*target.OriginID, 10)
		}
		row.ScienceMode = target.ScienceMode
		rows = append(rows, row)
	}
	return rows
}

func TestTargetCardsUseSelectedGrossLayoutAndPlanSiteFiltering(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	seedTargetCardTestSDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)

	basicRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	advancedRig := []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}
	alpha := insertPipelineTestFacility(t, pool, owner, "Alpha Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", true, true, basicRig, []int64{35878}, true)
	beta := insertPipelineTestFacility(t, pool, owner, "Beta Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, advancedRig, []int64{35878}, true)
	legacy := insertPipelineTestFacility(t, pool, owner, "Legacy Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, nil, false)
	insertPipelineTestFacility(t, pool, owner, "Reaction Tatara", pipelineTestNullsec,
		35836, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)
	insertPipelineTestFacility(t, pool, other, "Foreign Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)

	store := pipeline.Store{Pool: pool, ResolveSite: ResolveSite}
	decryptor := int64(34201)
	if err := store.SaveBlueprintDefault(ctx, owner, pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 11401, MaterialEfficiency: 7, TimeEfficiency: 9,
		MaxRunsPerLine: 100, DecryptorTypeID: &decryptor, FacilityID: &alpha,
	}); err != nil {
		t.Fatalf("save copied defaults: %v", err)
	}
	zero := int64(0)
	explicitDecryptor := int64(34201)
	jobID, err := store.CreateValidated(ctx, owner, 1, pipeline.Definition{
		Name: "Target cards", Mode: "build_new",
		Targets: []pipeline.Target{
			{ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401, RunsPerLine: 5, Lines: 3, RemainderRuns: 2},
			{ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401, RunsPerLine: 1, Lines: 1, FacilityID: &zero, DecryptorOverride: &zero},
			{ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401, RunsPerLine: 1, Lines: 1, FacilityID: &legacy, DecryptorOverride: &explicitDecryptor},
		},
	})
	if err != nil {
		t.Fatalf("create card job: %v", err)
	}
	revision, jobs, err := store.List(ctx, owner)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list card job: %+v %v", jobs, err)
	}
	job := jobs[0]
	rows := targetCardRowsForTest(job)
	v := view{
		Revision: revision, Jobs: jobs, Selected: job, View: "plan", Mode: job.Mode,
		TargetRows: rows, PlanGroup: "grouped", PlanSort: "actionable",
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	ctx = industryfac.WithSelectionSession(ctx, industryfac.NewSelectionSession(tx))
	ctx = pipeline.WithRouteProductPrefetcher(ctx, prefetchPipelineRouteProducts)
	v.Facilities, err = db.New(tx).ListUserIndustryFacilities(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	v.Decryptors, err = pipeline.Decryptors(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	p := page{Deps: planPageTestDeps{userID: owner}, store: store}
	if err := p.loadPlans(ctx, tx, &v); err != nil {
		t.Fatalf("load plans: %v", err)
	}
	if len(v.TargetRows) != 3 {
		t.Fatalf("target rows = %+v", v.TargetRows)
	}
	copied := v.TargetRows[0]
	if copied.Card.ME != "4" || copied.Card.TE != "14" || copied.Card.SiteName != "Alpha Raitaru" ||
		copied.Card.SiteTooltip != "Alpha Raitaru · TE 15% · ME 1%" ||
		copied.Card.HullID != industryfac.RaitaruTypeID || copied.Card.DecryptorID != 34201 ||
		copied.Card.DecryptorName != "Accelerant Decryptor" ||
		copied.Card.DecryptorTooltip != "Accelerant Decryptor · runs +1 · TE +10% · ME +2%" {
		t.Fatalf("copied-default card = %+v", copied.Card)
	}
	if len(copied.Card.Sites) != 2 || copied.Card.Sites[0].ID != alpha || copied.Card.Sites[0].Name != "Alpha Raitaru" ||
		copied.Card.Sites[0].HullID != industryfac.RaitaruTypeID ||
		copied.Card.Sites[0].StructureTooltip() != "Alpha Raitaru · TE 15% · ME 1%" ||
		copied.Card.Sites[1].ID != beta || copied.Card.Sites[1].Name != "Beta Raitaru" ||
		copied.Card.Sites[1].HullID != industryfac.RaitaruTypeID ||
		copied.Card.Sites[1].StructureTooltip() != "Beta Raitaru · TE 15% · ME 2.98%" {
		t.Fatalf("copied-default sites = %+v, want eligible alpha and beta only with own hulls and tooltips", copied.Card.Sites)
	}
	if copied.FacilityID != "" || copied.Decryptor != "" || copied.Runs != "5" || copied.Lines != "3" {
		t.Fatalf("copied-default raw row changed: %+v", copied)
	}

	automatic := v.TargetRows[1]
	if automatic.FacilityID != "0" || automatic.Decryptor != "0" {
		t.Fatalf("automatic/no-decryptor raw states = %+v", automatic)
	}
	if automatic.Card.ME != "2" || automatic.Card.TE != "4" || automatic.Card.SiteName != "Beta Raitaru" ||
		automatic.Card.SiteTooltip != "Beta Raitaru · TE 15% · ME 2.98%" ||
		automatic.Card.HullID != industryfac.RaitaruTypeID || automatic.Card.DecryptorID != 0 ||
		automatic.Card.DecryptorName != "No decryptor" || automatic.Card.DecryptorTooltip != "No decryptor" {
		t.Fatalf("automatic/no-decryptor card = %+v", automatic.Card)
	}

	explicit := v.TargetRows[2]
	if explicit.FacilityID != strconv.FormatInt(legacy, 10) || explicit.Decryptor != "34201" {
		t.Fatalf("explicit unavailable row lost raw override: %+v", explicit)
	}
	if explicit.Card.SiteName != "Legacy Raitaru" || explicit.Card.HullID != industryfac.RaitaruTypeID ||
		explicit.Card.DecryptorID != 34201 || explicit.Card.DecryptorName != "Accelerant Decryptor" {
		t.Fatalf("explicit unavailable card = %+v", explicit.Card)
	}
	for _, option := range explicit.Card.Sites {
		if option.ID == legacy || option.Name == "Foreign Raitaru" || option.Name == "Reaction Tatara" {
			t.Fatalf("ineligible site leaked into card choices: %+v", explicit.Card.Sites)
		}
	}

	// An unavailable saved explicit decryptor makes the gross layout fail; the
	// card model is still present, preserves the raw override, and still lists
	// eligible site choices for the product.
	if _, err := pool.Exec(ctx, `UPDATE pipeline_targets SET decryptor_override=99999
		WHERE job_id=$1 AND id=$2`, jobID, job.Targets[2].ID); err != nil {
		t.Fatal(err)
	}
	revision, jobs, err = store.List(ctx, owner)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("relist card job: %+v %v", jobs, err)
	}
	v2 := view{
		Revision: revision, Jobs: jobs, Selected: jobs[0], View: "plan", Mode: jobs[0].Mode,
		TargetRows: targetCardRowsForTest(jobs[0]), PlanGroup: "grouped", PlanSort: "actionable",
	}
	tx2, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback(ctx) //nolint:errcheck
	ctx2 := industryfac.WithSelectionSession(ctx, industryfac.NewSelectionSession(tx2))
	ctx2 = pipeline.WithRouteProductPrefetcher(ctx2, prefetchPipelineRouteProducts)
	v2.Facilities, err = db.New(tx2).ListUserIndustryFacilities(ctx2, owner)
	if err != nil {
		t.Fatal(err)
	}
	v2.Decryptors, err = pipeline.Decryptors(ctx2, tx2)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.loadPlans(ctx2, tx2, &v2); err != nil {
		t.Fatalf("load plans with unavailable decryptor: %v", err)
	}
	if len(v2.TargetRows) != 3 || v2.TargetRows[2].Decryptor != "99999" {
		t.Fatalf("unavailable decryptor row = %+v", v2.TargetRows)
	}
	if card := v2.TargetRows[2].Card; card.SiteName != "Legacy Raitaru" || card.HullID != industryfac.RaitaruTypeID ||
		card.DecryptorID != 0 || card.DecryptorName != "" || len(card.Sites) != 2 ||
		card.Sites[0].HullID != industryfac.RaitaruTypeID || card.Sites[1].HullID != industryfac.RaitaruTypeID {
		t.Fatalf("unavailable decryptor card = %+v", card)
	}
	for _, row := range v2.TargetRows {
		if row.Card.ME != "" || row.Card.TE != "" {
			t.Fatalf("unavailable gross layout invented efficiency placeholders: %+v", row.Card)
		}
	}
}
