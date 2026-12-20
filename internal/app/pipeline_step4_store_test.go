package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

func seedPipelineStep4SDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_groups(group_id,name,category_id) VALUES(25,'Frigate',6)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (91001,'Final blueprint',1,1),(92001,'Final product',25,1),
		 (91002,'Component blueprint',1,1),(93001,'Component',25,1),
		 (94001,'Raw material',25,1),
		 (91003,'Unused blueprint',1,1),(92003,'Unused product',25,1),
		 (91111,'Invention source',1,1),(34201,'Decryptor',1304,1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91001,92001,1,600,false),(91002,93001,1,120,false),(91003,92003,1,60,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91001,93001,2),(91002,94001,10),(91003,94001,1)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		 VALUES(91111,91001,1,0.5),(91111,91002,1,0.5),(91111,91003,1,0.5)`,
		`INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91111,94001,1)`,
		`INSERT INTO sde_attribute_types(attribute_id,name,default_value)
		 VALUES(1112,'inventionProbabilityMultiplier',1),(1113,'inventionMEModifier',0),
		       (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value)
		 VALUES(34201,1112,0.5),(34201,1113,2),(34201,1114,4),(34201,1124,1)
		 ON CONFLICT DO NOTHING`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
}

func step4StoreRevision(t *testing.T, s pipeline.Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func step4Layout(t *testing.T, app *Application, userID, jobID int64) pipeline.Layout {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := pipeline.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func step4ReadOverrides(t *testing.T, app *Application, userID, jobID int64) []pipeline.Override {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	overrides, err := pipeline.ReadOverrides(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	return overrides
}

func step4InsertFacility(t *testing.T, app *Application, userID int64, name, activity string) int64 {
	t.Helper()
	var id int64
	if err := app.pool.QueryRow(context.Background(), `INSERT INTO user_industry_facilities
		(user_id,name,system_id,hull_type_id,activity) VALUES($1,$2,1,35825,$3) RETURNING id`,
		userID, name, activity).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func step4DecodeDefaults(t *testing.T, raw []byte) []pipeline.BlueprintDefault {
	t.Helper()
	var snapshot struct {
		Blueprints []pipeline.BlueprintDefault `json:"blueprints"`
	}
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &snapshot); err != nil {
			t.Fatalf("decode defaults %s: %v", raw, err)
		}
	}
	return snapshot.Blueprints
}

func TestPipelineStep4NoteAndTargets(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep4SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	facility := step4InsertFacility(t, app, user.ID, "Owned Raitaru", "manufacturing")
	foreignFacility := step4InsertFacility(t, app, other.ID, "Foreign Raitaru", "manufacturing")
	reactionFacility := step4InsertFacility(t, app, user.ID, "Owned Tatara", "reaction")
	me, te := int32(10), int32(5)
	decryptor, origin := int64(34201), int64(91111)
	definition := pipeline.Definition{Name: "Step4", Note: "Keep this job note", Mode: "build_new",
		Targets: []pipeline.Target{{
			ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1,
			MaterialEfficiency: &me, TimeEfficiency: &te, FacilityID: &facility,
			DecryptorOverride: &decryptor, OriginID: &origin,
		}}}
	jobID, err := s.Create(ctx, user.ID, 1, definition)
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || jobs[0].Note != definition.Note || len(jobs[0].Targets) != 1 {
		t.Fatalf("created job: %+v %v", jobs, err)
	}
	target := jobs[0].Targets[0]
	if target.MaterialEfficiency == nil || *target.MaterialEfficiency != me ||
		target.TimeEfficiency == nil || *target.TimeEfficiency != te ||
		target.FacilityID == nil || *target.FacilityID != facility ||
		target.DecryptorOverride == nil || *target.DecryptorOverride != decryptor ||
		target.OriginID == nil || *target.OriginID != origin {
		t.Fatalf("target overrides not persisted: %+v", target)
	}
	rev := step4StoreRevision(t, s, user.ID)
	te = 15
	definition.Note = "Updated note"
	definition.Targets[0].TimeEfficiency = &te
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || jobs[0].Note != "Updated note" || jobs[0].Targets[0].TimeEfficiency == nil ||
		*jobs[0].Targets[0].TimeEfficiency != 15 {
		t.Fatalf("updated note/target: %+v %v", jobs, err)
	}
	if err := s.SetJobNote(ctx, user.ID, rev, jobID, "Set note directly"); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || jobs[0].Note != "Set note directly" || jobs[0].Revision != 3 {
		t.Fatalf("SetJobNote: %+v %v", jobs, err)
	}
	if err := s.SetJobNote(ctx, user.ID, rev-1, jobID, "stale"); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale note update: %v", err)
	}
	otherRev := step4StoreRevision(t, s, other.ID)
	if err := s.SetJobNote(ctx, other.ID, otherRev, jobID, "foreign"); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign note update: %v", err)
	}
	if err := s.SetJobNote(ctx, user.ID, rev, jobID, strings.Repeat("n", 4001)); err == nil {
		t.Fatal("oversized job note accepted")
	}
	for _, tc := range []struct {
		name   string
		target pipeline.Target
	}{
		{"time efficiency", pipeline.Target{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1, TimeEfficiency: func() *int32 { v := int32(21); return &v }()}},
		{"foreign facility", pipeline.Target{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1, FacilityID: &foreignFacility}},
		{"facility activity", pipeline.Target{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1, FacilityID: &reactionFacility}},
		{"invalid origin", pipeline.Target{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1, OriginID: func() *int64 { v := int64(99999); return &v }()}},
		{"reaction ME", pipeline.Target{ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001, RunsPerLine: 1, Lines: 1, MaterialEfficiency: &me}},
	} {
		d := pipeline.Definition{Name: "Invalid " + tc.name, Mode: "build_new", Targets: []pipeline.Target{tc.target}}
		if _, err := s.Create(ctx, user.ID, step4StoreRevision(t, s, user.ID), d); err == nil {
			t.Fatalf("invalid target accepted: %s", tc.name)
		}
	}

	// A job note change never touches per-line historical notes.
	progressJob, err := s.CreateValidated(ctx, user.ID, rev, pipeline.Definition{Name: "Line note", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	rev++
	line := step4Layout(t, app, user.ID, progressJob).Lines[0]
	if err := s.SetLineState(ctx, user.ID, rev, progressJob, line.StepKey, line.LineKey, line.Signature, "note", "Historical line note"); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetJobNote(ctx, user.ID, rev, progressJob, "Job note beside line notes"); err != nil {
		t.Fatal(err)
	}
	rev++
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	marks, err := pipeline.ReadProgress(ctx, tx, user.ID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil || len(marks[progressJob]) != 1 || marks[progressJob][0].Note != "Historical line note" {
		t.Fatalf("historical line note lost: %+v %v", marks, err)
	}
}

func TestPipelineStep4OverridesAndChoiceReset(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep4SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
		VALUES($1,'blueprint',91002,true,0,0,1)`, user.ID); err != nil {
		t.Fatal(err)
	}
	facility := step4InsertFacility(t, app, user.ID, "Owned Raitaru", "manufacturing")
	foreignFacility := step4InsertFacility(t, app, other.ID, "Foreign Raitaru", "manufacturing")
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Overrides", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("load target: %+v %v", jobs, err)
	}
	targetID := jobs[0].Targets[0].ID
	if got := step4ReadOverrides(t, app, user.ID, jobID); len(got) != 0 {
		t.Fatalf("initial overrides: %+v", got)
	}
	rev := step4StoreRevision(t, s, user.ID)
	me, te := int32(10), int32(5)
	maxRuns := int64(2)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, MaterialEfficiency: &me, TimeEfficiency: &te, MaxRunsPerLine: &maxRuns, FacilityID: &facility,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides := step4ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].ProductID != 93001 || overrides[0].TargetID != 0 ||
		overrides[0].MaterialEfficiency == nil || *overrides[0].MaterialEfficiency != 10 ||
		overrides[0].TimeEfficiency == nil || *overrides[0].TimeEfficiency != 5 ||
		overrides[0].MaxRunsPerLine == nil || *overrides[0].MaxRunsPerLine != 2 ||
		overrides[0].FacilityID == nil || *overrides[0].FacilityID != facility ||
		overrides[0].DecryptorTypeID != nil || overrides[0].OriginID != nil {
		t.Fatalf("stored override: %+v", overrides)
	}
	layout := step4Layout(t, app, user.ID, jobID)
	foundRaw := false
	for _, row := range layout.Rows {
		if row.TypeID == 94001 {
			foundRaw = true
			var manufacturing, science int64
			for _, edge := range layout.Edges {
				if edge.ProductID != 94001 {
					continue
				}
				if edge.Science {
					science += edge.Quantity
				} else {
					manufacturing += edge.Quantity
				}
			}
			if manufacturing != 18 {
				t.Fatalf("override ME not applied by layout edges: %+v", layout.Edges)
			}
			if science != 6 {
				t.Fatalf("science quantities for 94001 = %d, want 6: %+v", science, layout.Edges)
			}
			if row.Intermediate != manufacturing+science || row.Intermediate != 24 {
				t.Fatalf("gross raw material row = %+v, want manufacturing %d + science %d", row, manufacturing, science)
			}
		}
	}
	if !foundRaw {
		t.Fatalf("layout missing raw material row: %+v", layout.Rows)
	}
	// Blank fields reset, and an all-blank override removes the row.
	onlyMax := int64(3)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93001, MaxRunsPerLine: &onlyMax}); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides = step4ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].MaterialEfficiency != nil || overrides[0].TimeEfficiency != nil ||
		overrides[0].FacilityID != nil || overrides[0].MaxRunsPerLine == nil || *overrides[0].MaxRunsPerLine != 3 {
		t.Fatalf("blank fields did not reset: %+v", overrides)
	}
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93001}); err != nil {
		t.Fatal(err)
	}
	rev++
	if got := step4ReadOverrides(t, app, user.ID, jobID); len(got) != 0 {
		t.Fatalf("all-blank override kept a row: %+v", got)
	}
	// Target-specific branch overrides are rejected; overrides are job-wide.
	branchME := int32(5)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		TargetID: targetID, ProductID: 93001, MaterialEfficiency: &branchME,
	}); err == nil {
		t.Fatal("target branch override accepted")
	}
	if got := step4ReadOverrides(t, app, user.ID, jobID); len(got) != 0 {
		t.Fatalf("rejected branch override stored a row: %+v", got)
	}
	// Foreign target branch, stale revision, foreign job and bad values fail.
	foreignJob, err := s.Create(ctx, other.ID, 1, pipeline.Definition{Name: "Foreign", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	_ = foreignJob
	_, foreignJobs, err := s.List(ctx, other.ID)
	if err != nil || len(foreignJobs) != 1 {
		t.Fatalf("foreign job: %+v %v", foreignJobs, err)
	}
	foreignTargetID := foreignJobs[0].Targets[0].ID
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		TargetID: foreignTargetID, ProductID: 93001, MaterialEfficiency: &branchME,
	}); err == nil {
		t.Fatal("foreign target branch override accepted")
	}
	if err := s.SetOverride(ctx, user.ID, rev-1, jobID, pipeline.Override{ProductID: 93001, MaterialEfficiency: &branchME}); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale override revision: %v", err)
	}
	otherRev := step4StoreRevision(t, s, other.ID)
	if err := s.SetOverride(ctx, other.ID, otherRev, jobID, pipeline.Override{ProductID: 93001, MaterialEfficiency: &branchME}); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign override job: %v", err)
	}
	badME, badTE, zeroMax, badOrigin := int32(11), int32(21), int64(0), int64(0)
	badDecryptor, badOriginID := int64(99999), int64(99999)
	for _, tc := range []struct {
		name string
		o    pipeline.Override
	}{
		{"ME range", pipeline.Override{ProductID: 93001, MaterialEfficiency: &badME}},
		{"TE range", pipeline.Override{ProductID: 93001, TimeEfficiency: &badTE}},
		{"zero max runs", pipeline.Override{ProductID: 93001, MaxRunsPerLine: &zeroMax}},
		{"foreign facility", pipeline.Override{ProductID: 93001, FacilityID: &foreignFacility}},
		{"zero origin", pipeline.Override{ProductID: 93001, OriginID: &badOrigin}},
		{"unknown origin", pipeline.Override{ProductID: 93001, OriginID: &badOriginID}},
		{"unknown decryptor", pipeline.Override{ProductID: 93001, DecryptorTypeID: &badDecryptor}},
	} {
		if err := s.SetOverride(ctx, user.ID, rev, jobID, tc.o); err == nil {
			t.Fatalf("invalid override accepted: %s", tc.name)
		}
	}
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 94001, MaterialEfficiency: &branchME}); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("non-intermediate override: %v", err)
	}
	if after := step4StoreRevision(t, s, user.ID); after != rev {
		t.Fatalf("rejected overrides changed revision: %d -> %d", rev, after)
	}
	// Valid invention overrides are accepted for an inventable blueprint.
	decryptor := int64(0)
	origin := int64(91111)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, DecryptorTypeID: &decryptor, OriginID: &origin,
	}); err != nil {
		t.Fatal(err)
	}
	rev++

	// ResetChoice round trip and a product that is both root and intermediate.
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93001, nil); err != nil {
		t.Fatal(err)
	}
	rev++
	var choices int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=93001`, jobID).Scan(&choices); err != nil || choices != 1 {
		t.Fatalf("explicit choice count %d: %v", choices, err)
	}
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93001}); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("load job for root+intermediate: %+v %v", jobs, err)
	}
	definition := jobs[0].Definition
	definition.Targets = append(definition.Targets, pipeline.Target{
		ProductID: 93001, RecipeKind: "blueprint", RecipeID: 91002, RunsPerLine: 1, Lines: 1,
	})
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=93001`, jobID).Scan(&choices); err != nil || choices != 1 {
		t.Fatalf("Update deleted choice for root+intermediate product: %d %v", choices, err)
	}
	if err := s.ResetChoice(ctx, user.ID, rev, jobID, 93001); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=93001`, jobID).Scan(&choices); err != nil || choices != 0 {
		t.Fatalf("ResetChoice left choice: %d %v", choices, err)
	}
	if err := s.ResetChoice(ctx, user.ID, rev-1, jobID, 93001); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale ResetChoice: %v", err)
	}
	if err := s.ResetChoice(ctx, user.ID, rev, jobID, 94001); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("non-intermediate ResetChoice: %v", err)
	}
	if err := s.ResetChoice(ctx, other.ID, step4StoreRevision(t, s, other.ID), jobID, 93001); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign ResetChoice: %v", err)
	}
}

func TestPipelineStep4DefaultsPreviewAndReapply(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep4SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	facility := step4InsertFacility(t, app, user.ID, "Owned Raitaru", "manufacturing")
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line,origin_id)
		VALUES($1,'blueprint',91002,true,10,5,2,NULL),($1,'blueprint',91003,false,0,0,1,91111)`, user.ID); err != nil {
		t.Fatal(err)
	}
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Reapply", Note: "Keep job note", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	rev := step4StoreRevision(t, s, user.ID)
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("created job: %+v %v", jobs, err)
	}
	beforeCopied := step4DecodeDefaults(t, jobs[0].Defaults)
	originFound := false
	for _, d := range beforeCopied {
		if d.RecipeID == 91003 && d.OriginID != nil && *d.OriginID == 91111 {
			originFound = true
		}
	}
	if len(beforeCopied) != 2 || !originFound {
		t.Fatalf("copied defaults missing origin: %+v", beforeCopied)
	}
	targetID := jobs[0].Targets[0].ID
	me, te := int32(10), int32(15)
	definition := jobs[0].Definition
	definition.Targets[0].RunsPerLine = 2
	definition.Targets[0].Lines = 3
	definition.Targets[0].MaterialEfficiency = &me
	definition.Targets[0].TimeEfficiency = &te
	definition.Targets[0].FacilityID = &facility
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	if _, err := app.pool.Exec(ctx, `UPDATE pipeline_targets SET decryptor_override=0,origin_override=91111 WHERE id=$1`, targetID); err != nil {
		t.Fatal(err)
	}
	overrideME, overrideTE := int32(5), int32(5)
	overrideMax := int64(3)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, MaterialEfficiency: &overrideME, TimeEfficiency: &overrideTE, MaxRunsPerLine: &overrideMax,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93001,
		&pipeline.Route{ProductID: 93001, Kind: "blueprint", RecipeID: 91002}); err != nil {
		t.Fatal(err)
	}
	rev++
	line := step4Layout(t, app, user.ID, jobID).Lines[0]
	if err := s.SetLineState(ctx, user.ID, rev, jobID, line.StepKey, line.LineKey, line.Signature, "note", "Keep line note"); err != nil {
		t.Fatal(err)
	}
	rev++

	preview := func(expectedUser int64) pipeline.DefaultsPreview {
		t.Helper()
		tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		p, err := pipeline.PreviewDefaults(ctx, tx, expectedUser, jobID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := preview(user.ID)
	if first.Token == "" || len(first.Before) != 2 || len(first.After) != 2 {
		t.Fatalf("first preview: %+v", first)
	}
	if _, err := pipeline.PreviewDefaults(ctx, step4StoreTx(t, app), other.ID, jobID); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign preview: %v", err)
	}
	// Change current defaults; preview token and After must change.
	if _, err := app.pool.Exec(ctx, `UPDATE pipeline_blueprint_defaults SET material_efficiency=5,time_efficiency=10,max_runs_per_line=4
		WHERE user_id=$1 AND recipe_kind='blueprint' AND recipe_id=91002`, user.ID); err != nil {
		t.Fatal(err)
	}
	second := preview(user.ID)
	if second.Token == first.Token || len(second.After) != 2 {
		t.Fatalf("second preview did not change: %+v", second)
	}
	if err := s.ReapplyDefaults(ctx, user.ID, rev, jobID, first.Token, false); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale reapply token: %v", err)
	}
	if afterRev := step4StoreRevision(t, s, user.ID); afterRev != rev {
		t.Fatalf("stale reapply changed revision: %d -> %d", rev, afterRev)
	}
	if err := s.ReapplyDefaults(ctx, other.ID, step4StoreRevision(t, s, other.ID), jobID, second.Token, false); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign reapply: %v", err)
	}
	if err := s.ReapplyDefaults(ctx, user.ID, rev-1, jobID, second.Token, false); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale reapply revision: %v", err)
	}
	if err := s.ReapplyDefaults(ctx, user.ID, rev, jobID, second.Token, false); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload after reapply: %+v %v", jobs, err)
	}
	reapplied := step4DecodeDefaults(t, jobs[0].Defaults)
	foundUpdated := false
	for _, d := range reapplied {
		if d.RecipeID == 91002 && d.MaterialEfficiency == 5 && d.TimeEfficiency == 10 && d.MaxRunsPerLine == 4 {
			foundUpdated = true
		}
	}
	if len(reapplied) != 2 || !foundUpdated {
		t.Fatalf("reapplied defaults: %+v", reapplied)
	}
	if jobs[0].Note != "Keep job note" || jobs[0].Targets[0].RunsPerLine != 2 || jobs[0].Targets[0].Lines != 3 ||
		jobs[0].Targets[0].MaterialEfficiency == nil || *jobs[0].Targets[0].MaterialEfficiency != 10 ||
		jobs[0].Targets[0].TimeEfficiency == nil || *jobs[0].Targets[0].TimeEfficiency != 15 ||
		jobs[0].Targets[0].FacilityID == nil || *jobs[0].Targets[0].FacilityID != facility {
		t.Fatalf("reapply lost note/splits/target overrides: %+v", jobs[0])
	}
	if got := step4ReadOverrides(t, app, user.ID, jobID); len(got) != 1 || got[0].MaterialEfficiency == nil || *got[0].MaterialEfficiency != 5 {
		t.Fatalf("reapply lost intermediate override: %+v", got)
	}
	var choices int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=93001`, jobID).Scan(&choices); err != nil || choices != 1 {
		t.Fatalf("reapply lost choice: %d %v", choices, err)
	}

	// Explicit clear removes overrides/choices but keeps splits, notes and progress.
	if _, err := app.pool.Exec(ctx, `UPDATE pipeline_blueprint_defaults SET material_efficiency=0,max_runs_per_line=1
		WHERE user_id=$1 AND recipe_kind='blueprint' AND recipe_id=91002`, user.ID); err != nil {
		t.Fatal(err)
	}
	third := preview(user.ID)
	if third.Token == second.Token {
		t.Fatal("third preview did not change token")
	}
	if err := s.ReapplyDefaults(ctx, user.ID, rev, jobID, third.Token, true); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || jobs[0].Note != "Keep job note" ||
		jobs[0].Targets[0].RunsPerLine != 2 || jobs[0].Targets[0].Lines != 3 {
		t.Fatalf("clear reapply lost splits/note: %+v %v", jobs, err)
	}
	target := jobs[0].Targets[0]
	if target.MaterialEfficiency != nil || target.TimeEfficiency != nil || target.FacilityID != nil ||
		target.DecryptorOverride != nil || target.OriginID != nil {
		t.Fatalf("clear reapply kept target overrides: %+v", target)
	}
	if got := step4ReadOverrides(t, app, user.ID, jobID); len(got) != 0 {
		t.Fatalf("clear reapply kept intermediate override: %+v", got)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1`, jobID).Scan(&choices); err != nil || choices != 0 {
		t.Fatalf("clear reapply kept choices: %d %v", choices, err)
	}
	var progressNote string
	if err := app.pool.QueryRow(ctx, `SELECT note FROM pipeline_line_progress WHERE job_id=$1 AND step_key=$2 AND line_key=$3 AND definition_signature=$4`,
		jobID, line.StepKey, line.LineKey, line.Signature).Scan(&progressNote); err != nil || progressNote != "Keep line note" {
		t.Fatalf("clear reapply lost progress note %q: %v", progressNote, err)
	}
	if err := s.ReapplyDefaults(ctx, user.ID, rev-1, jobID, third.Token, false); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale clear revision: %v", err)
	}
	_ = rev
}

func TestPipelineStep4UpdatePrunesBranchOverrides(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep4SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(91004,'Second final blueprint',1,1),(92004,'Second final product',25,1),
		(91005,'Alternate final blueprint',1,1)
		ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		(91004,92004,1,300,false),(91005,92001,1,400,false)
		ON CONFLICT (blueprint_type_id) DO NOTHING`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		(91004,93001,1),(91005,93001,1)
		ON CONFLICT (blueprint_type_id,material_type_id) DO NOTHING`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,max_runs_per_line)
		VALUES($1,'blueprint',91002,true,1)`, user.ID); err != nil {
		t.Fatal(err)
	}
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Prune", Mode: "build_new",
		Targets: []pipeline.Target{
			{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
			{ProductID: 92004, RecipeKind: "blueprint", RecipeID: 91004, RunsPerLine: 1, Lines: 1},
		}})
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 2 {
		t.Fatalf("load targets: %+v %v", jobs, err)
	}
	firstID, secondID := jobs[0].Targets[0].ID, jobs[0].Targets[1].ID
	globalME := int32(2)
	rev := step4StoreRevision(t, s, user.ID)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93001, MaterialEfficiency: &globalME}); err != nil {
		t.Fatal(err)
	}
	rev++
	// Legacy target-specific rows remain stored but are inert.
	legacyME, legacyTE, legacyMax := int32(5), int32(6), int64(3)
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,material_efficiency,time_efficiency,max_runs_per_line)
		VALUES($1,$2,93001,$3,NULL,NULL),($1,$4,93001,NULL,$5,$6)`,
		jobID, firstID, legacyME, secondID, legacyTE, legacyMax); err != nil {
		t.Fatal(err)
	}
	if got := step4ReadOverrides(t, app, user.ID, jobID); len(got) != 1 || got[0].TargetID != 0 ||
		got[0].MaterialEfficiency == nil || *got[0].MaterialEfficiency != 2 {
		t.Fatalf("legacy branch overrides not inert: %+v", got)
	}
	for _, step := range step4Layout(t, app, user.ID, jobID).Steps {
		if !step.Root && step.ProductID == 93001 && step.ME != 2 {
			t.Fatalf("legacy branch override affected layout: %+v", step)
		}
	}

	// Reorder, rename and run/split edits keep the job-wide override and legacy rows.
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("load job: %+v %v", jobs, err)
	}
	definition := jobs[0].Definition
	definition.Name = "Renamed and reordered"
	definition.Targets[0], definition.Targets[1] = definition.Targets[1], definition.Targets[0]
	for i := range definition.Targets {
		if definition.Targets[i].ID == firstID {
			definition.Targets[i].RunsPerLine = 2
			definition.Targets[i].Lines = 2
		} else {
			definition.Targets[i].RunsPerLine = 3
			definition.Targets[i].Lines = 1
		}
	}
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides := step4ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].TargetID != 0 ||
		overrides[0].MaterialEfficiency == nil || *overrides[0].MaterialEfficiency != 2 {
		t.Fatalf("reorder/rename/run edit changed job-wide override: %+v", overrides)
	}
	var legacyCount int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_overrides WHERE job_id=$1 AND target_id > 0`, jobID).Scan(&legacyCount); err != nil || legacyCount != 2 {
		t.Fatalf("reorder/rename/run edit pruned legacy rows: %d %v", legacyCount, err)
	}

	// Removing a target prunes only its legacy row.
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload job: %+v %v", jobs, err)
	}
	definition = jobs[0].Definition
	definition.Targets = []pipeline.Target{definition.Targets[1]}
	if definition.Targets[0].ID != firstID {
		t.Fatalf("unexpected target order: %+v", definition.Targets)
	}
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides = step4ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].TargetID != 0 {
		t.Fatalf("removed target changed job-wide override: %+v", overrides)
	}
	for _, targetID := range []int64{secondID, firstID} {
		if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_overrides WHERE job_id=$1 AND target_id=$2`,
			jobID, targetID).Scan(&legacyCount); err != nil {
			t.Fatal(err)
		}
		if want := map[int64]int{secondID: 0, firstID: 1}[targetID]; legacyCount != want {
			t.Fatalf("target %d legacy rows = %d, want %d", targetID, legacyCount, want)
		}
	}

	// Changing the recipe of a kept target prunes its legacy row while
	// keeping the job-wide override.
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload before recipe change: %+v %v", jobs, err)
	}
	definition = jobs[0].Definition
	definition.Targets[0].RecipeID = 91005
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides = step4ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].TargetID != 0 || overrides[0].MaterialEfficiency == nil || *overrides[0].MaterialEfficiency != 2 {
		t.Fatalf("recipe identity change changed job-wide override: %+v", overrides)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_overrides WHERE job_id=$1 AND target_id=$2`,
		jobID, firstID).Scan(&legacyCount); err != nil || legacyCount != 0 {
		t.Fatalf("recipe identity change did not prune legacy row: %d %v", legacyCount, err)
	}
	// Changing the product identity also prunes a fresh legacy row.
	legacyME = 4
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,material_efficiency) VALUES($1,$2,93001,$3)`,
		jobID, firstID, legacyME); err != nil {
		t.Fatal(err)
	}
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload before product change: %+v %v", jobs, err)
	}
	definition = jobs[0].Definition
	definition.Targets[0].ProductID = 92003
	definition.Targets[0].RecipeID = 91003
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides = step4ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].TargetID != 0 {
		t.Fatalf("product identity change changed job-wide override: %+v", overrides)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_overrides WHERE job_id=$1 AND target_id=$2`,
		jobID, firstID).Scan(&legacyCount); err != nil || legacyCount != 0 {
		t.Fatalf("product identity change did not prune legacy row: %d %v", legacyCount, err)
	}
	_ = rev
}

func TestPipelineStep4HiddenChoicesSurviveUpdates(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep4SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(92005,'Top product',25,1),(91006,'Top blueprint',1,1),
		(93005,'Mid product',25,1),(91007,'Mid blueprint',1,1),
		(93006,'Child product',25,1),(91008,'Child blueprint',1,1),
		(94005,'Hidden raw',25,1)
		ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		(91006,92005,1,600,false),(91007,93005,1,600,false),(91008,93006,1,600,false)
		ON CONFLICT (blueprint_type_id) DO NOTHING`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		(91006,93005,1),(91007,93006,1),(91008,94005,2)
		ON CONFLICT (blueprint_type_id,material_type_id) DO NOTHING`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Hidden", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92005, RecipeKind: "blueprint", RecipeID: 91006, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("load target: %+v %v", jobs, err)
	}
	rev := step4StoreRevision(t, s, user.ID)
	midRoute := &pipeline.Route{ProductID: 93005, Kind: "blueprint", RecipeID: 91007}
	childRoute := &pipeline.Route{ProductID: 93006, Kind: "blueprint", RecipeID: 91008}
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93005, midRoute); err != nil {
		t.Fatal(err)
	}
	rev++
	midME := int32(3)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93005, MaterialEfficiency: &midME}); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93006, childRoute); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93006, nil); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93005, nil); err != nil {
		t.Fatal(err)
	}
	rev++

	// Update rename/run edit must not delete hidden descendant settings.
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload hidden job: %+v %v", jobs, err)
	}
	definition := jobs[0].Definition
	definition.Name = "Hidden renamed"
	definition.Targets[0].RunsPerLine = 2
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	var childCount int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices
		WHERE job_id=$1 AND product_type_id=93006 AND make_product=false`, jobID).Scan(&childCount); err != nil || childCount != 1 {
		t.Fatalf("hidden child choice lost: %d %v", childCount, err)
	}
	if overrides := step4ReadOverrides(t, app, user.ID, jobID); len(overrides) != 1 || overrides[0].TargetID != 0 ||
		overrides[0].MaterialEfficiency == nil || *overrides[0].MaterialEfficiency != 3 {
		t.Fatalf("hidden job-wide override lost: %+v", overrides)
	}
	// Toggling the unchanged ancestor back to Make keeps the child's Buy setting.
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93005, midRoute); err != nil {
		t.Fatal(err)
	}
	rev++
	layout := step4Layout(t, app, user.ID, jobID)
	for _, step := range layout.Steps {
		if !step.Root && step.ProductID == 93006 {
			t.Fatalf("hidden child Buy choice applied: %+v", layout.Steps)
		}
	}

	// A stale global choice for a product that becomes root-only does not
	// interfere with the root recipe, and hidden choices remain stored.
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93005, nil); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload before root-only: %+v %v", jobs, err)
	}
	definition = jobs[0].Definition
	definition.Targets[0].ProductID = 93005
	definition.Targets[0].RecipeID = 91007
	if err := s.Update(ctx, user.ID, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	if overrides := step4ReadOverrides(t, app, user.ID, jobID); len(overrides) != 1 || overrides[0].TargetID != 0 ||
		overrides[0].MaterialEfficiency == nil || *overrides[0].MaterialEfficiency != 3 {
		t.Fatalf("root-only identity change lost job-wide override: %+v", overrides)
	}
	var choices int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices
		WHERE job_id=$1 AND product_type_id IN (93005,93006)`, jobID).Scan(&choices); err != nil || choices != 2 {
		t.Fatalf("hidden choices not preserved: %d %v", choices, err)
	}
	layout = step4Layout(t, app, user.ID, jobID)
	rootFound := false
	for _, step := range layout.Steps {
		if step.Root && step.ProductID == 93005 {
			rootFound = true
		}
		if !step.Root && step.ProductID == 93005 {
			t.Fatalf("stale global choice created intermediate demand for root product: %+v", layout.Steps)
		}
	}
	if !rootFound {
		t.Fatalf("root-only demand missing from layout: %+v", layout.Steps)
	}
	_ = rev
}

func step4StoreTx(t *testing.T, app *Application) pgx.Tx {
	t.Helper()
	tx, err := app.pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}
