package app

import (
	"context"
	"errors"
	"testing"

	"evesynapse/internal/pipeline"
)

func seedPipelineStep6SDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_groups(group_id,name,category_id) VALUES(25,'Frigate',6)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (92001,'T2 Product',25,1),(91001,'T2 Blueprint',1,1),
		 (93001,'Component',25,1),(91002,'Component Blueprint',1,1),
		 (92003,'Plain Product',25,1),(91003,'Plain Blueprint',1,1),
		 (92005,'Unique Copy Product',25,1),(91005,'Unique Copy Blueprint',1,1),
		 (92006,'Relic Product',25,1),(91006,'Relic Blueprint',1,1),
		 (92007,'Uncopyable Product',25,1),(91007,'Uncopyable Blueprint',1,1),
		 (92009,'Ambiguous Copy Product',25,1),(91009,'Ambiguous Copy Blueprint',1,1),
		 (91111,'Copyable Source Blueprint',1,1),(91112,'Ancient Relic',997,1),
		 (91113,'Activity Copy Source Blueprint',1,1),(91114,'Uncopyable Source Blueprint',1,1),
		 (91115,'Unpublished Copy Source Blueprint',1,0),(91116,'Second Copyable Source Blueprint',1,1),
		 (92011,'Source Product',1,1),(92013,'Source Product Two',1,1),(92014,'Source Product Three',1,1),(92015,'Source Product Four',1,1),(92016,'Source Product Five',1,1),
		 (94001,'Raw Material',25,1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,copying_time_seconds,is_reaction) VALUES
		 (91001,92001,1,600,0,false),(91002,93001,1,120,0,false),
		 (91003,92003,1,60,0,false),(91005,92005,1,60,0,false),
		 (91006,92006,1,60,0,false),(91007,92007,1,60,0,false),(91009,92009,1,60,0,false),
		 (91111,92011,1,60,120,false),(91113,92013,1,60,0,false),
		 (91114,92014,1,60,0,false),(91115,92015,1,60,120,false),(91116,92016,1,60,90,false)`,
		`INSERT INTO sde_blueprint_activities(blueprint_type_id,activity,time) VALUES
		 (91113,'copying',45),(91112,'copying',99)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,93001,2),(91002,94001,10),(91003,94001,1),(91005,94001,1),(91006,94001,1),(91007,94001,1),(91009,94001,1)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91111,91001,1,0.5),(91112,91001,1,0.5),(91116,91001,1,0.5),
		 (91111,91002,1,0.5),(91112,91002,1,0.5),
		 (91113,91005,1,0.5),(91115,91005,1,0.5),
		 (91111,91009,1,0.5),(91112,91009,1,0.5),
		 (91112,91006,1,0.5),(91115,91006,1,0.5),
		 (91114,91007,1,0.5)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
}

func step6Revision(t *testing.T, s pipeline.Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func step6ReadOverrides(t *testing.T, app *Application, userID, jobID int64) []pipeline.Override {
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

func step6Layout(t *testing.T, app *Application, userID, jobID int64) pipeline.Layout {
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

func TestPipelineStep6TargetScienceModes(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep6SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	ptr64 := func(v int64) *int64 { return &v }
	definition := func(name string, target pipeline.Target) pipeline.Definition {
		return pipeline.Definition{Name: name, Mode: "build_new", Targets: []pipeline.Target{target}}
	}
	root := func(mode string) pipeline.Target {
		return pipeline.Target{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1, ScienceMode: mode}
	}
	create := func(userID int64, name string, target pipeline.Target) (int64, error) {
		t.Helper()
		return s.CreateValidated(ctx, userID, step6Revision(t, s, userID), definition(name, target))
	}

	// Automatic, existing, invent and copy are persisted for inventable blueprints.
	existing := root("existing")
	existing.OriginID = ptr64(91111)
	existing.DecryptorOverride = ptr64(0)
	existingID, err := create(user.ID, "Existing BPC", existing)
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || jobs[0].Targets[0].ScienceMode != "existing" ||
		jobs[0].Targets[0].OriginID == nil || *jobs[0].Targets[0].OriginID != 91111 ||
		jobs[0].Targets[0].DecryptorOverride == nil || *jobs[0].Targets[0].DecryptorOverride != 0 {
		t.Fatalf("existing science target: %+v %v", jobs, err)
	}
	invent := root("invent")
	invent.OriginID = ptr64(91112)
	if _, err := create(user.ID, "Relic invention", invent); err != nil {
		t.Fatal(err)
	}
	copyMode := root("copy")
	copyMode.OriginID = ptr64(91111)
	if _, err := create(user.ID, "Copied source", copyMode); err != nil {
		t.Fatal(err)
	}
	uniqueCopy := pipeline.Target{ProductID: 92005, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1, ScienceMode: "copy"}
	if _, err := create(user.ID, "Unique copy source", uniqueCopy); err != nil {
		t.Fatal(err)
	}
	ambiguousExplicit := pipeline.Target{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91009, RunsPerLine: 1, Lines: 1,
		ScienceMode: "copy", OriginID: ptr64(91111)}
	if _, err := create(user.ID, "Multiple published explicit origin", ambiguousExplicit); err != nil {
		t.Fatalf("explicit origin with multiple published origins: %v", err)
	}
	// A copied origin inherited from the job's copied defaults selects a copyable source.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,max_runs_per_line,origin_id)
		VALUES($1,'blueprint',91001,false,1,91111)`, other.ID); err != nil {
		t.Fatal(err)
	}
	inheritedCopy := root("copy")
	if _, err := create(other.ID, "Inherited origin", inheritedCopy); err != nil {
		t.Fatalf("inherited copy origin: %v", err)
	}

	// Invalid and unsupported science modes are rejected.
	for _, tc := range []struct {
		name   string
		target pipeline.Target
	}{
		{"invalid mode", root("bogus")},
		{"copy without selected or unique origin", root("copy")},
		{"copy multiple published even with one copyable", pipeline.Target{ProductID: 92009, RecipeKind: "blueprint", RecipeID: 91009, RunsPerLine: 1, Lines: 1, ScienceMode: "copy"}},
		{"copy selected relic", func() pipeline.Target {
			target := root("copy")
			target.OriginID = ptr64(91112)
			return target
		}()},
		{"copy unpublished selected source", func() pipeline.Target {
			target := pipeline.Target{ProductID: 92005, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1, ScienceMode: "copy"}
			target.OriginID = ptr64(91115)
			return target
		}()},
		{"copy unique relic", pipeline.Target{ProductID: 92006, RecipeKind: "blueprint", RecipeID: 91006, RunsPerLine: 1, Lines: 1, ScienceMode: "copy"}},
		{"copy uncopyable source", pipeline.Target{ProductID: 92007, RecipeKind: "blueprint", RecipeID: 91007, RunsPerLine: 1, Lines: 1, ScienceMode: "copy"}},
		{"non-inventable blueprint", pipeline.Target{ProductID: 92003, RecipeKind: "blueprint", RecipeID: 91003, RunsPerLine: 1, Lines: 1, ScienceMode: "existing"}},
		{"reaction kind", pipeline.Target{ProductID: 92001, RecipeKind: "reaction", RecipeID: 91001, RunsPerLine: 1, Lines: 1, ScienceMode: "existing"}},
		{"inherited relic origin", func() pipeline.Target {
			target := pipeline.Target{ProductID: 92005, RecipeKind: "blueprint", RecipeID: 91005, RunsPerLine: 1, Lines: 1, ScienceMode: "invent"}
			return target
		}()},
	} {
		if tc.name == "inherited relic origin" {
			if _, err := app.pool.Exec(ctx, `UPDATE pipeline_blueprint_defaults SET origin_id=91112 WHERE user_id=$1 AND recipe_kind='blueprint' AND recipe_id=91001`, other.ID); err != nil {
				t.Fatal(err)
			}
			bad := root("copy")
			if _, err := create(other.ID, "Inherited relic", bad); err == nil {
				t.Fatalf("invalid target accepted: %s", tc.name)
			}
			continue
		}
		if _, err := create(user.ID, "Invalid "+tc.name, tc.target); err == nil {
			t.Fatalf("invalid target accepted: %s", tc.name)
		}
	}

	// Update validates and rolls back invalid science-mode changes, preserving
	// origin/decryptor settings when existing mode is chosen.
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 5 {
		t.Fatalf("jobs before update: %+v %v", jobs, err)
	}
	var existingJob pipeline.Job
	for _, job := range jobs {
		if job.ID == existingID {
			existingJob = job
		}
	}
	rev := step6Revision(t, s, user.ID)
	cloneDefinition := func(d pipeline.Definition) pipeline.Definition {
		d.Targets = append([]pipeline.Target(nil), d.Targets...)
		return d
	}
	updated := cloneDefinition(existingJob.Definition)
	updated.Targets[0].ScienceMode = "copy"
	if err := s.UpdateValidated(ctx, user.ID, rev, existingID, updated); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.ID == existingID {
			if job.Targets[0].ScienceMode != "copy" || job.Targets[0].OriginID == nil ||
				*job.Targets[0].OriginID != 91111 || job.Targets[0].DecryptorOverride == nil ||
				*job.Targets[0].DecryptorOverride != 0 {
				t.Fatalf("updated target science settings: %+v", job.Targets[0])
			}
		}
	}
	invalidUpdate := cloneDefinition(updated)
	invalidUpdate.Targets[0].ScienceMode = "copy"
	invalidUpdate.Targets[0].OriginID = ptr64(91112)
	if err := s.UpdateValidated(ctx, user.ID, rev, existingID, invalidUpdate); err == nil {
		t.Fatal("invalid copy origin update accepted")
	}
	if after := step6Revision(t, s, user.ID); after != rev {
		t.Fatalf("failed science update changed revision: %d -> %d", rev, after)
	}
	invalidRecipe := cloneDefinition(updated)
	invalidRecipe.Targets[0].ProductID = 92003
	invalidRecipe.Targets[0].RecipeID = 91003
	invalidRecipe.Targets[0].ScienceMode = "existing"
	if err := s.UpdateValidated(ctx, user.ID, rev, existingID, invalidRecipe); err == nil {
		t.Fatal("non-inventable science update accepted")
	}
	if err := s.UpdateValidated(ctx, other.ID, step6Revision(t, s, other.ID), existingID, updated); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign science update: %v", err)
	}
}

func TestPipelineStep6OverrideScienceModesAndReset(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep6SDE(t, app)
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
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line,origin_id)
		VALUES($1,'blueprint',91002,true,0,0,1,91111)`, user.ID); err != nil {
		t.Fatal(err)
	}
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Override science", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	rev := step6Revision(t, s, user.ID)
	origin := int64(91111)
	relic := int64(91112)
	zero := int64(0)
	me := int32(5)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, ScienceMode: "existing", OriginID: &origin, DecryptorTypeID: &zero, MaterialEfficiency: &me,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides := step6ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].ScienceMode != "existing" || overrides[0].OriginID == nil ||
		*overrides[0].OriginID != 91111 || overrides[0].DecryptorTypeID == nil ||
		*overrides[0].DecryptorTypeID != 0 || overrides[0].MaterialEfficiency == nil ||
		*overrides[0].MaterialEfficiency != 5 {
		t.Fatalf("existing override preserved settings: %+v", overrides)
	}
	// Copy inherits the copied default source when origin is blank.
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, ScienceMode: "copy",
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides = step6ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].ScienceMode != "copy" || overrides[0].OriginID != nil {
		t.Fatalf("inherited copy override: %+v", overrides)
	}
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, ScienceMode: "copy", OriginID: &relic,
	}); err == nil {
		t.Fatal("copy override selected relic accepted")
	}
	if got := step6ReadOverrides(t, app, user.ID, jobID); len(got) != 1 || got[0].ScienceMode != "copy" || got[0].OriginID != nil {
		t.Fatalf("failed copy override changed row: %+v", got)
	}
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, ScienceMode: "copy", OriginID: &origin,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93001, ScienceMode: "bogus"}); err == nil {
		t.Fatal("invalid override science mode accepted")
	}
	if err := s.SetOverride(ctx, other.ID, step6Revision(t, s, other.ID), jobID, pipeline.Override{ProductID: 93001, ScienceMode: "existing"}); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign science override: %v", err)
	}
	if err := s.SetOverride(ctx, user.ID, rev-1, jobID, pipeline.Override{ProductID: 93001, ScienceMode: "existing"}); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale science override: %v", err)
	}
	// Blank fields reset science mode and remove an all-blank row.
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93001, MaterialEfficiency: &me}); err != nil {
		t.Fatal(err)
	}
	rev++
	overrides = step6ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].ScienceMode != "" || overrides[0].OriginID != nil ||
		overrides[0].DecryptorTypeID != nil || overrides[0].MaterialEfficiency == nil ||
		*overrides[0].MaterialEfficiency != 5 {
		t.Fatalf("blank fields did not reset science mode: %+v", overrides)
	}
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{ProductID: 93001}); err != nil {
		t.Fatal(err)
	}
	rev++
	if got := step6ReadOverrides(t, app, user.ID, jobID); len(got) != 0 {
		t.Fatalf("all-blank science override kept row: %+v", got)
	}

	// Multiple published origins require an explicit origin even when only one
	// published origin is copyable.
	ambiguousUser, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,max_runs_per_line)
		VALUES($1,'blueprint',91002,true,1)`, ambiguousUser.ID); err != nil {
		t.Fatal(err)
	}
	ambiguousJob, err := s.CreateValidated(ctx, ambiguousUser.ID, 1, pipeline.Definition{Name: "Ambiguous override", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	ambiguousRev := step6Revision(t, s, ambiguousUser.ID)
	if err := s.SetOverride(ctx, ambiguousUser.ID, ambiguousRev, ambiguousJob, pipeline.Override{
		ProductID: 93001, ScienceMode: "copy",
	}); err == nil {
		t.Fatal("copy override without explicit origin accepted for multiple published origins")
	}
	if err := s.SetOverride(ctx, ambiguousUser.ID, ambiguousRev, ambiguousJob, pipeline.Override{
		ProductID: 93001, ScienceMode: "copy", OriginID: &origin,
	}); err != nil {
		t.Fatalf("explicit origin override: %v", err)
	}
}

func TestPipelineStep6StaleScienceDataReadableOnReapply(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep6SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,max_runs_per_line)
		VALUES($1,'blueprint',91002,true,1)`, user.ID); err != nil {
		t.Fatal(err)
	}
	origin := int64(91111)
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Stale science", Note: "Keep stale note", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1,
			ScienceMode: "copy", OriginID: &origin}}})
	if err != nil {
		t.Fatal(err)
	}
	rev := step6Revision(t, s, user.ID)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, ScienceMode: "copy", OriginID: &origin,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	if _, err := app.pool.Exec(ctx, `UPDATE sde_types SET published=0 WHERE type_id=91111;
		UPDATE sde_blueprints SET copying_time_seconds=0 WHERE blueprint_type_id=91111;
		DELETE FROM sde_blueprint_activities WHERE blueprint_type_id=91111`); err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := pipeline.PreviewDefaults(ctx, tx, user.ID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReapplyDefaults(ctx, user.ID, rev, jobID, preview.Token, false); err != nil {
		t.Fatalf("stale reapply: %v", err)
	}
	rev++
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("stale reload: %+v %v", jobs, err)
	}
	target := jobs[0].Targets[0]
	if target.ScienceMode != "copy" || target.OriginID == nil || *target.OriginID != 91111 ||
		jobs[0].Note != "Keep stale note" {
		t.Fatalf("stale reapply switched or lost target settings: %+v", jobs[0])
	}
	overrides := step6ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].ScienceMode != "copy" || overrides[0].OriginID == nil ||
		*overrides[0].OriginID != 91111 {
		t.Fatalf("stale reapply switched or lost override: %+v", overrides)
	}
	layout := step6Layout(t, app, user.ID, jobID)
	if len(layout.Steps) == 0 {
		t.Fatalf("stale layout unreadable: %+v", layout)
	}
	rootStep := layout.Steps[0]
	if rootStep.ScienceMode != "copy" || rootStep.OriginID != 91111 {
		t.Fatalf("stale layout silently switched origin: %+v", rootStep)
	}
	_ = rev
}

func TestPipelineStep6ReapplyClearsScienceModeAndKeepsNotes(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineStep6SDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line,origin_id)
		VALUES($1,'blueprint',91002,true,0,0,1,NULL)`, user.ID); err != nil {
		t.Fatal(err)
	}
	origin := int64(91111)
	zero := int64(0)
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Reapply science", Note: "Keep job note", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 2,
			ScienceMode: "existing", OriginID: &origin, DecryptorOverride: &zero}}})
	if err != nil {
		t.Fatal(err)
	}
	rev := step6Revision(t, s, user.ID)
	if err := s.SetOverride(ctx, user.ID, rev, jobID, pipeline.Override{
		ProductID: 93001, ScienceMode: "existing", OriginID: &origin,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetIntermediateRoute(ctx, user.ID, rev, jobID, 93001,
		&pipeline.Route{ProductID: 93001, Kind: "blueprint", RecipeID: 91002}); err != nil {
		t.Fatal(err)
	}
	rev++
	line := step6Layout(t, app, user.ID, jobID).Lines[0]
	if err := s.SetLineState(ctx, user.ID, rev, jobID, line.StepKey, line.LineKey, line.Signature, "note", "Keep line note"); err != nil {
		t.Fatal(err)
	}
	rev++
	preview := func() pipeline.DefaultsPreview {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		p, err := pipeline.PreviewDefaults(ctx, tx, user.ID, jobID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := preview()
	if _, err := app.pool.Exec(ctx, `UPDATE pipeline_blueprint_defaults SET material_efficiency=5
		WHERE user_id=$1 AND recipe_kind='blueprint' AND recipe_id=91002`, user.ID); err != nil {
		t.Fatal(err)
	}
	second := preview()
	if second.Token == first.Token {
		t.Fatal("reapply preview token did not change")
	}
	if err := s.ReapplyDefaults(ctx, user.ID, rev, jobID, second.Token, false); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload after default reapply: %+v %v", jobs, err)
	}
	target := jobs[0].Targets[0]
	if target.ScienceMode != "existing" || target.OriginID == nil || *target.OriginID != 91111 ||
		target.DecryptorOverride == nil || *target.DecryptorOverride != 0 ||
		jobs[0].Note != "Keep job note" || target.RunsPerLine != 2 || target.Lines != 2 {
		t.Fatalf("default reapply lost science/notes/splits: %+v", jobs[0])
	}
	overrides := step6ReadOverrides(t, app, user.ID, jobID)
	if len(overrides) != 1 || overrides[0].ScienceMode != "existing" {
		t.Fatalf("default reapply lost science override: %+v", overrides)
	}
	var choices int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1`, jobID).Scan(&choices); err != nil || choices != 1 {
		t.Fatalf("default reapply lost choice: %d %v", choices, err)
	}
	// Explicit clear resets target science modes and intermediate overrides but
	// preserves manual progress and job notes.
	third := preview()
	if err := s.ReapplyDefaults(ctx, user.ID, rev, jobID, third.Token, true); err != nil {
		t.Fatal(err)
	}
	rev++
	_, jobs, err = s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("reload after clear reapply: %+v %v", jobs, err)
	}
	target = jobs[0].Targets[0]
	if target.ScienceMode != "" || target.OriginID != nil || target.DecryptorOverride != nil ||
		jobs[0].Note != "Keep job note" || target.RunsPerLine != 2 || target.Lines != 2 {
		t.Fatalf("clear reapply science/notes/splits: %+v", jobs[0])
	}
	if got := step6ReadOverrides(t, app, user.ID, jobID); len(got) != 0 {
		t.Fatalf("clear reapply left science override: %+v", got)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1`, jobID).Scan(&choices); err != nil || choices != 0 {
		t.Fatalf("clear reapply left choices: %d %v", choices, err)
	}
	var note string
	if err := app.pool.QueryRow(ctx, `SELECT note FROM pipeline_line_progress WHERE job_id=$1 AND step_key=$2 AND line_key=$3 AND definition_signature=$4`,
		jobID, line.StepKey, line.LineKey, line.Signature).Scan(&note); err != nil || note != "Keep line note" {
		t.Fatalf("clear reapply lost progress note %q: %v", note, err)
	}
	_ = rev
}
