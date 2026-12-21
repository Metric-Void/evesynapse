package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func seedPipelinePublishedOriginsSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_groups(group_id,name,category_id) VALUES(25,'Frigate',6)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (92001,'Published Root Product',25,1),(91001,'Published Root Blueprint',1,1),
		 (93001,'Component Product',25,1),(91002,'Component Blueprint',1,1),
		 (92002,'Unsupported Root Product',25,1),(91003,'Unsupported Root Blueprint',1,1),
		 (94001,'Raw Material',25,1),
		 (91111,'Published Origin Blueprint',1,1),(91112,'Unpublished Origin Blueprint',1,0),
		 (34201,'Decryptor I',1304,1),(34202,'Unpublished Decryptor',1304,0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,copying_time_seconds,is_reaction) VALUES
		 (91001,92001,1,600,0,false),(91002,93001,1,120,0,false),(91003,92002,1,60,0,false),
		 (91111,92011,1,60,120,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,93001,1),(91002,94001,1),(91003,94001,1)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91111,91001,1,0.5),(91112,91001,1,0.5),
		 (91111,91002,1,0.5),(91112,91002,1,0.5),
		 (91112,91003,1,0.5)`,
		`INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		 (1112,'inventionProbabilityMultiplier',1),(1113,'inventionMEModifier',0),
		 (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		 (34201,1112,1.2),(34201,1113,2),(34201,1114,4),(34201,1124,1)
		 ON CONFLICT DO NOTHING`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPipelinePublishedOriginsWritesAndStaleReads(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelinePublishedOriginsSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	s := pipeline.Store{Pool: app.pool}
	publishedOrigin, unpublishedOrigin := int64(91111), int64(91112)
	decryptor, unpublishedDecryptor := int64(34201), int64(34202)

	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	origins, err := pipeline.InventionOrigins(ctx, tx, 91001)
	if err != nil || len(origins) != 1 || origins[0].BlueprintID != 91111 {
		t.Fatalf("published invention origins = %+v, %v", origins, err)
	}
	if origins, err := pipeline.InventionOrigins(ctx, tx, 91003); err != nil || len(origins) != 0 {
		t.Fatalf("unsupported invention origins = %+v, %v", origins, err)
	}
	tx.Rollback(ctx) //nolint:errcheck

	// Search inventability and origin options use published origins only.
	type match struct {
		ProductID, RecipeID int64
		Kind                string
		Inventable          bool
	}
	search := func(term string) []match {
		t.Helper()
		code, body := getPage(t, app, cookie, "/industry/pipelines/search?q="+term)
		if code != http.StatusOK {
			t.Fatalf("search %q: %d %s", term, code, body)
		}
		var matches []match
		if err := json.Unmarshal([]byte(body), &matches); err != nil {
			t.Fatalf("search %q JSON: %v %s", term, err, body)
		}
		return matches
	}
	if matches := search("Published"); len(matches) != 1 || matches[0].RecipeID != 91001 || !matches[0].Inventable {
		t.Fatalf("published search = %+v", matches)
	}
	if matches := search("Unsupported"); len(matches) != 1 || matches[0].RecipeID != 91003 || matches[0].Inventable {
		t.Fatalf("unsupported search = %+v", matches)
	}
	// Inline defaults search JSON offers published invention origins only.
	publishedSearch := getBlueprintDefaultsSearch(t, app, cookie, "Published Root")
	if publishedSearch.Query != "Published Root" || len(publishedSearch.Matches) != 1 {
		t.Fatalf("blueprint published search = %+v", publishedSearch)
	}
	publishedMatch := publishedSearch.Matches[0]
	if publishedMatch.RecipeID != 91001 || !publishedMatch.Inventable || len(publishedMatch.Origins) != 1 ||
		publishedMatch.Origins[0].ID != 91111 || publishedMatch.Origins[0].Name != "Published Origin Blueprint" {
		t.Fatalf("blueprint published match = %+v", publishedMatch)
	}
	unsupportedSearch := getBlueprintDefaultsSearch(t, app, cookie, "Unsupported Root")
	if unsupportedSearch.Query != "Unsupported Root" || len(unsupportedSearch.Matches) != 1 {
		t.Fatalf("blueprint unsupported search = %+v", unsupportedSearch)
	}
	unsupportedMatch := unsupportedSearch.Matches[0]
	if unsupportedMatch.RecipeID != 91003 || unsupportedMatch.Inventable || len(unsupportedMatch.Origins) != 0 {
		t.Fatalf("blueprint unsupported match = %+v", unsupportedMatch)
	}
	if code, _ := getPage(t, app, cookie, "/industry/pipelines/search?q=92001"); code != http.StatusOK {
		t.Fatalf("numeric product search status %d", code)
	}

	// New target, default and override selections reject unpublished origins
	// and decryptors on recipes without published invention support.
	if err := s.SaveBlueprintDefault(ctx, user.ID, pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 1, OriginID: &unpublishedOrigin,
	}); err == nil {
		t.Fatal("unpublished origin default accepted")
	}
	if err := s.SaveBlueprintDefault(ctx, user.ID, pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 91003, MakeProduct: true, MaxRunsPerLine: 1, DecryptorTypeID: &decryptor,
	}); err == nil {
		t.Fatal("decryptor default accepted for unsupported recipe")
	}
	if err := s.SaveBlueprintDefault(ctx, user.ID, pipeline.BlueprintDefault{
		RecipeKind: "blueprint", RecipeID: 91001, MakeProduct: true, MaxRunsPerLine: 1,
		OriginID: &publishedOrigin, DecryptorTypeID: &decryptor,
	}); err != nil {
		t.Fatalf("published origin/default rejected: %v", err)
	}
	// The inline defaults page offers only published origin and decryptor
	// choices even when an existing saved row has published selections.
	code, body := getPage(t, app, cookie, "/industry/blueprints/")
	if code != http.StatusOK {
		t.Fatalf("blueprint defaults page %d %s", code, body)
	}
	defaultRow := blueprintDefaultsRowHTML(t, body, "blueprint:91001")
	if !strings.Contains(defaultRow, "Published Origin Blueprint") ||
		strings.Contains(defaultRow, "Unpublished Origin Blueprint") ||
		strings.Contains(defaultRow, "Unpublished Decryptor") ||
		blueprintDefaultsRowSelectedOption(t, defaultRow, "origin") != "91111" ||
		blueprintDefaultsRowSelectedOption(t, defaultRow, "decryptor") != "34201" {
		t.Fatalf("blueprint origin options row = %s", defaultRow)
	}
	targetFor := func(recipeID int64) pipeline.Target {
		return pipeline.Target{ProductID: map[int64]int64{91001: 92001, 91003: 92002}[recipeID],
			RecipeKind: "blueprint", RecipeID: recipeID, RunsPerLine: 1, Lines: 1}
	}
	newJob := func(target pipeline.Target) (int64, error) {
		t.Helper()
		rev, _, err := s.List(ctx, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		return s.CreateValidated(ctx, user.ID, rev, pipeline.Definition{Name: "Origins", Mode: "build_new",
			Targets: []pipeline.Target{target}})
	}
	bad := targetFor(91001)
	bad.OriginID = &unpublishedOrigin
	if _, err := newJob(bad); err == nil {
		t.Fatal("unpublished target origin accepted")
	}
	bad = targetFor(91003)
	bad.DecryptorOverride = &decryptor
	if _, err := newJob(bad); err == nil {
		t.Fatal("decryptor target accepted for unsupported recipe")
	}
	bad = targetFor(91001)
	bad.DecryptorOverride = &unpublishedDecryptor
	if _, err := newJob(bad); err == nil {
		t.Fatal("unpublished decryptor target accepted")
	}
	good := targetFor(91001)
	good.OriginID = &publishedOrigin
	good.DecryptorOverride = &decryptor
	good.ScienceMode = "existing"
	if _, err := newJob(good); err != nil {
		t.Fatalf("published target selections rejected: %v", err)
	}

	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,max_runs_per_line)
		VALUES($1,'blueprint',91002,true,1)`, user.ID); err != nil {
		t.Fatal(err)
	}
	overrideJob, err := s.CreateValidated(ctx, user.ID, step4StoreRevision(t, s, user.ID), pipeline.Definition{
		Name: "Override origins", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1, ScienceMode: "existing"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	overrideRev := step4StoreRevision(t, s, user.ID)
	if err := s.SetOverride(ctx, user.ID, overrideRev, overrideJob, pipeline.Override{
		ProductID: 93001, OriginID: &unpublishedOrigin, ScienceMode: "existing",
	}); err == nil {
		t.Fatal("unpublished override origin accepted")
	}
	if err := s.SetOverride(ctx, user.ID, overrideRev, overrideJob, pipeline.Override{
		ProductID: 93001, DecryptorTypeID: &unpublishedDecryptor, ScienceMode: "existing",
	}); err == nil {
		t.Fatal("unpublished override decryptor accepted")
	}
	if err := s.SetOverride(ctx, user.ID, overrideRev, overrideJob, pipeline.Override{
		ProductID: 93001, OriginID: &publishedOrigin, DecryptorTypeID: &decryptor, ScienceMode: "existing",
	}); err != nil {
		t.Fatalf("published override selections rejected: %v", err)
	}

	// Stale stored records remain readable and reapply never silently replaces
	// an unpublished origin or decryptor.
	if _, err := app.pool.Exec(ctx, `UPDATE sde_types SET published=0 WHERE type_id IN (91111,34201)`); err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	var staleTarget *pipeline.Target
	for i := range jobs {
		if jobs[i].Name == "Origins" {
			target := jobs[i].Targets[0]
			staleTarget = &target
		}
	}
	if staleTarget == nil || staleTarget.OriginID == nil || *staleTarget.OriginID != 91111 ||
		staleTarget.DecryptorOverride == nil || *staleTarget.DecryptorOverride != 34201 ||
		staleTarget.ScienceMode != "existing" {
		t.Fatalf("stale target not preserved: %+v", staleTarget)
	}
	defaults, err := s.ListBlueprintDefaults(ctx, user.ID)
	if err != nil || len(defaults) != 2 {
		t.Fatalf("stale defaults list: %+v %v", defaults, err)
	}
	for _, d := range defaults {
		if d.RecipeID == 91001 && (d.OriginID == nil || *d.OriginID != 91111 ||
			d.DecryptorTypeID == nil || *d.DecryptorTypeID != 34201) {
			t.Fatalf("stale default not preserved: %+v", d)
		}
	}
	tx, err = app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	staleOverrides, err := pipeline.ReadOverrides(ctx, tx, user.ID, overrideJob)
	if err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	tx.Rollback(ctx) //nolint:errcheck
	if len(staleOverrides) != 1 || staleOverrides[0].OriginID == nil || *staleOverrides[0].OriginID != 91111 ||
		staleOverrides[0].DecryptorTypeID == nil || *staleOverrides[0].DecryptorTypeID != 34201 ||
		staleOverrides[0].ScienceMode != "existing" {
		t.Fatalf("stale override not preserved: %+v", staleOverrides)
	}
	preview := func() pipeline.DefaultsPreview {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		p, err := pipeline.PreviewDefaults(ctx, tx, user.ID, overrideJob)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := preview()
	if err := s.ReapplyDefaults(ctx, user.ID, step4StoreRevision(t, s, user.ID), overrideJob, first.Token, false); err != nil {
		t.Fatalf("reapply with stale records: %v", err)
	}
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Name == "Origins" && (job.Targets[0].OriginID == nil || *job.Targets[0].OriginID != 91111 ||
			job.Targets[0].DecryptorOverride == nil || *job.Targets[0].DecryptorOverride != 34201) {
			t.Fatalf("reapply replaced stale target record: %+v", job.Targets[0])
		}
		if job.ID == overrideJob && (job.Targets[0].ScienceMode != "existing" ||
			!strings.Contains(string(job.Defaults), `"origin_id": 91111`) ||
			!strings.Contains(string(job.Defaults), `"decryptor_type_id": 34201`)) {
			t.Fatalf("reapply replaced stale copied defaults: %+v", job)
		}
	}
	staleOverrides = func() []pipeline.Override {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		out, err := pipeline.ReadOverrides(ctx, tx, user.ID, overrideJob)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}()
	if len(staleOverrides) != 1 || staleOverrides[0].OriginID == nil || *staleOverrides[0].OriginID != 91111 {
		t.Fatalf("reapply replaced stale override: %+v", staleOverrides)
	}
}

func TestPipelineFindRecipesNumericProductIDPriority(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(92001,'Zeta Exact Product',25,1),(91001,'Zeta Exact Blueprint',1,1),
		(92002,'AA 92001 Name Match Product',25,1),(91002,'AA Name Match Blueprint',1,1),
		(92003,'Planetary Exact Product',25,1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES
		(91001,92001,1,false),(91002,92002,1,false)`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES(94003,'Planetary Schematic',3600)`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity) VALUES(94003,92003,false,1)`); err != nil {
		t.Fatal(err)
	}
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	type match struct {
		ProductID, RecipeID int64
		Kind                string
		Inventable          bool
	}
	search := func(term string) []match {
		t.Helper()
		code, body := getPage(t, app, cookie, "/industry/pipelines/search?q="+term)
		if code != http.StatusOK {
			t.Fatalf("search %q: %d %s", term, code, body)
		}
		var matches []match
		if err := json.Unmarshal([]byte(body), &matches); err != nil {
			t.Fatalf("search %q JSON: %v %s", term, err, body)
		}
		return matches
	}
	matches := search("92001")
	exactIndex, nameIndex := -1, -1
	for i, m := range matches {
		if m.ProductID == 92001 && m.RecipeID == 91001 && m.Kind == "blueprint" {
			exactIndex = i
		}
		if m.ProductID == 92002 && m.RecipeID == 91002 {
			nameIndex = i
		}
	}
	if exactIndex != 0 || nameIndex < 0 || nameIndex <= exactIndex {
		t.Fatalf("numeric search ordering exact=%d name=%d matches=%+v", exactIndex, nameIndex, matches)
	}
	planetary := search("92003")
	if len(planetary) != 1 || planetary[0].ProductID != 92003 || planetary[0].Kind != "planetary" ||
		planetary[0].RecipeID != 94003 {
		t.Fatalf("numeric planetary search = %+v", planetary)
	}
	byName := search("Zeta")
	if len(byName) != 1 || byName[0].ProductID != 92001 || byName[0].RecipeID != 91001 {
		t.Fatalf("name search = %+v", byName)
	}
}
