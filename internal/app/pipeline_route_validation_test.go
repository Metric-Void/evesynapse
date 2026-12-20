package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func seedPipelineRouteValidationSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (92003,'Schematic Output A',1),(92004,'Schematic Output B',1),(93003,'Schematic Input',1)`,
		`INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES(94001,'Shared PI schematic',1800)`,
		`INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity)
		 VALUES(94001,93003,TRUE,6),(94001,92003,FALSE,1),(94001,92004,FALSE,1)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPipelineLayoutRejectsMultipleOutputsOfOneSchematic(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineRouteValidationSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := pipeline.Store{Pool: app.pool}
	conflicting := pipeline.Definition{Name: "PI pair", Mode: "build_new", Targets: []pipeline.Target{
		{ProductID: 92003, RecipeKind: "planetary", RecipeID: 94001, RunsPerLine: 1, Lines: 1},
		{ProductID: 92004, RecipeKind: "planetary", RecipeID: 94001, RunsPerLine: 1, Lines: 1},
	}}
	if _, err := store.CreateValidated(ctx, user.ID, 1, conflicting); err == nil ||
		!strings.Contains(err.Error(), "multiple selected outputs of schematic") {
		t.Fatalf("validated create accepted two outputs of one schematic: %v", err)
	}
	if rev, jobs, err := store.List(ctx, user.ID); err != nil || rev != 1 || len(jobs) != 0 {
		t.Fatalf("failed create left state: rev=%d jobs=%+v err=%v", rev, jobs, err)
	}

	// BuildJobLayout must enforce the same guard on its detailed resolver,
	// even when a job was stored without the create-time layout check.
	jobID, err := store.Create(ctx, user.ID, 1, conflicting)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pipeline.BuildJobLayout(ctx, tx, user.ID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err == nil || !strings.Contains(err.Error(), "multiple selected outputs of schematic") {
		t.Fatalf("BuildJobLayout accepted two outputs of one schematic: %v", err)
	}

	// Duplicate identical target routes remain a valid repeated commitment;
	// only distinct output products of the same schematic are rejected.
	duplicate := pipeline.Definition{Name: "PI duplicate target", Mode: "build_new", Targets: []pipeline.Target{
		{ProductID: 92003, RecipeKind: "planetary", RecipeID: 94001, RunsPerLine: 1, Lines: 1},
		{ProductID: 92003, RecipeKind: "planetary", RecipeID: 94001, RunsPerLine: 1, Lines: 1},
	}}
	duplicateID, err := store.CreateValidated(ctx, user.ID, 2, duplicate)
	if err != nil {
		t.Fatalf("duplicate identical target route rejected: %v", err)
	}
	tx, err = app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := pipeline.BuildJobLayout(ctx, tx, user.ID, duplicateID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("duplicate identical layout: %v", err)
	}
	if len(layout.Lines) != 2 || layout.Lines[0].TargetID == 0 ||
		layout.Lines[1].TargetID == 0 || layout.Lines[0].TargetID == layout.Lines[1].TargetID ||
		layout.Lines[0].ProductID != 92003 || layout.Lines[1].ProductID != 92003 {
		t.Fatalf("duplicate identical lines = %+v", layout.Lines)
	}
	var input int64
	for _, row := range layout.Rows {
		if row.TypeID == 93003 {
			input = row.Intermediate
		}
	}
	if input != 12 {
		t.Fatalf("duplicate identical schematic input = %d, rows=%+v", input, layout.Rows)
	}
}

func TestPipelineRouteResolutionRequiresPublishedProducts(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91001,'Published blueprint',1,1),(92001,'Hidden product',0,25),
		 (91002,'Published blueprint two',1,1),(92002,'Visible product',1,25),
		 (93001,'Raw input',1,25),
		 (94001,'Hidden output schematic',1,1),(92003,'Hidden schematic output',0,25),
		 (93002,'Schematic input',1,25)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91001,92001,1,10,false),(91002,92002,1,10,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91001,93001,1),(91002,93001,1)`,
		`INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES(94001,'Hidden PI',60)`,
		`INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity)
		 VALUES(94001,93002,TRUE,1),(94001,92003,FALSE,1)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	hiddenBP := pipeline.Route{ProductID: 92001, Kind: "blueprint", RecipeID: 91001}
	if _, err := pipeline.ResolveRoutes(ctx, tx, []pipeline.Route{hiddenBP}); err == nil {
		t.Fatal("unpublished blueprint product accepted")
	}
	visibleBP := pipeline.Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002}
	if _, err := pipeline.ResolveRoutes(ctx, tx, []pipeline.Route{visibleBP}); err != nil {
		t.Fatalf("published blueprint product rejected: %v", err)
	}
	hiddenPI := pipeline.Route{ProductID: 92003, Kind: "planetary", RecipeID: 94001}
	if _, err := pipeline.ResolveRoutes(ctx, tx, []pipeline.Route{hiddenPI}); err == nil {
		t.Fatal("unpublished planetary product accepted")
	}
}

func seedPipelineIntermediateChoiceSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (91001,'Final Blueprint',1),(91002,'Component Blueprint',1),
		 (92001,'Final Product',1),(92002,'Component Product',1),(93001,'Raw Input',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91001,92001,1,100,FALSE),(91002,92002,2,50,FALSE)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91001,92002,3),(91002,93001,5)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPipelineIntermediateRouteMapsSerializationToConflict(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineIntermediateChoiceSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := pipeline.Store{Pool: app.pool}
	jobID, err := store.Create(ctx, user.ID, 1, pipeline.Definition{Name: "Route conflict", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}

	// Hold the queue lock and advance the queue revision in a separate
	// transaction. The repeatable-read SetIntermediateRoute transaction blocks
	// with its older snapshot, then reaches a serialization failure when it
	// updates the concurrently changed queue row.
	blocker, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(ctx) //nolint:errcheck
	if _, err := blocker.Exec(ctx, `SELECT id FROM users WHERE id=$1 FOR UPDATE`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(ctx, `UPDATE pipeline_queues SET revision=revision+1 WHERE user_id=$1`, user.ID); err != nil {
		t.Fatal(err)
	}
	route := &pipeline.Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002}
	result := make(chan error, 1)
	go func() {
		result <- store.SetIntermediateRoute(ctx, user.ID, 2, jobID, 92002, route)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting int
		if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname=current_database() AND pid<>pg_backend_pid() AND wait_event_type='Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("SetIntermediateRoute did not block on the queue lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, pipeline.ErrConflict) {
			t.Fatalf("SetIntermediateRoute serialization failure = %v, want ErrConflict", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SetIntermediateRoute did not finish")
	}
}
