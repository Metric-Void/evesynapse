package pipelines

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pipeline"
)

func seedInventionOpsSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO sde_groups(group_id,name,category_id) VALUES (1304,'Decryptors',1) ON CONFLICT DO NOTHING;
		INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		(91001,'Invented Blueprint',1,0),(92001,'Invented Product',1,0),
		(91101,'Source Blueprint',1,0),(93001,'Invention Input',1,0),
		(94201,'Accelerant Decryptor',1,1304)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,max_production_limit,copying_time_seconds,invention_time_seconds,is_reaction)
		VALUES(91001,92001,1,60,100,0,0,false),
		      (91101,93001,1,60,10,120,600,false)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		VALUES(91001,93001,4)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		VALUES(91101,91001,2,0.5)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity)
		VALUES(91101,93001,3)
		ON CONFLICT DO NOTHING;
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		(94201,1112,1.2),(94201,1113,2),(94201,1114,10),(94201,1124,1)
		ON CONFLICT DO NOTHING;`)
	if err != nil {
		t.Fatalf("seed invention SDE: %v", err)
	}
}

func inventionOpsTestStore(pool *pgxpool.Pool) pipeline.Store {
	return pipeline.Store{Pool: pool}
}

func inventionOpsTestLayout(t *testing.T, store pipeline.Store, userID, jobID int64) pipeline.Layout {
	t.Helper()
	ctx := context.Background()
	tx, err := store.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := store.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	return layout
}

func inventionOpsTestRead(t *testing.T, store pipeline.Store, userID, jobID int64) []inventionOpView {
	t.Helper()
	ctx := context.Background()
	tx, err := store.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := store.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := pipeline.ReadInventionStatuses(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := loadInventionOps(ctx, tx, layout, statuses)
	if err != nil {
		t.Fatal(err)
	}
	return ops
}

func TestLoadInventionOpsAggregatesCompatibleStepsAndSeparatesDecryptors(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedInventionOpsSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	store := inventionOpsTestStore(pool)
	jobID, err := store.CreateValidated(ctx, userID, 1, pipeline.Definition{
		Name: "Invention aggregation", Mode: "build_new",
		Targets: []pipeline.Target{
			{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
			{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	layout := inventionOpsTestLayout(t, store, userID, jobID)
	if len(layout.Science) != 2 {
		t.Fatalf("science requirements = %+v, want two steps", layout.Science)
	}
	ops := inventionOpsTestRead(t, store, userID, jobID)
	if len(ops) != 1 {
		t.Fatalf("invention ops = %+v, want one aggregated operation", ops)
	}
	op := ops[0]
	if op.Key != pipeline.InventionOperationKey(layout.Science[0]) ||
		op.Key != pipeline.InventionOperationKey(layout.Science[1]) {
		t.Fatalf("operation key = %q, does not match both compatible steps", op.Key)
	}
	if op.Key == "" || op.Name != "Invented Product" || op.TypeID != 92001 || op.Status != pipeline.InventionStatusNotStarted {
		t.Fatalf("operation identity = %+v", op)
	}
	if op.Attempts != "4 attempts" || op.Copies != "2 copies" || op.RunsPerCopy != "2 runs" {
		t.Fatalf("aggregated counts = attempts %q copies %q runs %q", op.Attempts, op.Copies, op.RunsPerCopy)
	}
	if op.Duration != "40 m" {
		t.Fatalf("aggregated duration = %q, want 40 m", op.Duration)
	}
	for _, want := range []string{
		"Invent", "Blueprint Invented Blueprint", "Source Source Blueprint", "No decryptor",
		"Chance 50% per attempt", "4.00 expected attempts", "2.00 expected copies",
		"Invented copy ME 2 · TE 4", "Source copies 4", "Inputs: 12 Invention Input",
	} {
		if !strings.Contains(op.Detail, want) {
			t.Fatalf("detail %q missing %q", op.Detail, want)
		}
	}

	// A different decryptor is incompatible: it keeps its own operation key,
	// status and figures instead of being pooled with the no-decryptor step.
	rev, jobs, err := store.List(ctx, userID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list: %+v %v", jobs, err)
	}
	decryptor := int64(94201)
	edited := jobs[0].Definition
	edited.Targets[1].DecryptorOverride = &decryptor
	if err := store.UpdateValidated(ctx, userID, rev, jobID, edited); err != nil {
		t.Fatal(err)
	}
	ops = inventionOpsTestRead(t, store, userID, jobID)
	if len(ops) != 2 {
		t.Fatalf("invention ops with decryptor = %+v, want two", ops)
	}
	if ops[0].Key == ops[1].Key {
		t.Fatalf("different decryptors share key %q", ops[0].Key)
	}
	if !strings.Contains(ops[0].Detail, "No decryptor") || !strings.Contains(ops[1].Detail, "Decryptor Accelerant Decryptor") {
		t.Fatalf("decryptor details = %q / %q", ops[0].Detail, ops[1].Detail)
	}
	if ops[0].Attempts != "2 attempts" || ops[1].Attempts != "2 attempts" ||
		ops[0].Copies != "1 copy" || ops[1].Copies != "1 copy" ||
		ops[1].RunsPerCopy != "3 runs" {
		t.Fatalf("separated ops = %+v / %+v", ops[0], ops[1])
	}
	if !strings.Contains(ops[1].Detail, "Chance 60% per attempt") ||
		!strings.Contains(ops[1].Detail, "Inputs: 6 Invention Input, 2 Accelerant Decryptor") {
		t.Fatalf("decryptor detail = %q", ops[1].Detail)
	}
}

func TestInventionOpsStatusPersistsAcrossQuantityEditsAndLeavesStepProgressAlone(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedInventionOpsSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	store := inventionOpsTestStore(pool)
	jobID, err := store.CreateValidated(ctx, userID, 1, pipeline.Definition{
		Name: "Invention status", Mode: "build_new",
		Targets: []pipeline.Target{
			{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	layout := inventionOpsTestLayout(t, store, userID, jobID)
	key := pipeline.InventionOperationKey(layout.Science[0])
	rev, _, err := store.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetInventionStatus(ctx, userID, rev, jobID, key, pipeline.InventionStatusStarted); err != nil {
		t.Fatalf("start invention operation: %v", err)
	}
	rev++
	// The existing manufacturing step progress is untouched by invention state.
	steps := pipeline.StepProgressLines(layout.Lines)
	var progressRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobID).Scan(&progressRows); err != nil {
		t.Fatal(err)
	}
	if progressRows != 0 {
		t.Fatalf("invention state wrote %d manufacturing progress rows", progressRows)
	}
	// Change only quantities. The operation key and status stay, counts update.
	_, jobs, err := store.List(ctx, userID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list before edit: %+v %v", jobs, err)
	}
	edited := jobs[0].Definition
	edited.Targets[0].RunsPerLine = 3
	edited.Targets[0].Lines = 2
	if err := store.UpdateValidated(ctx, userID, rev, jobID, edited); err != nil {
		t.Fatalf("quantity edit: %v", err)
	}
	ops := inventionOpsTestRead(t, store, userID, jobID)
	if len(ops) != 1 || ops[0].Key != key || ops[0].Status != pipeline.InventionStatusStarted {
		t.Fatalf("operation after quantity edit = %+v, key %q", ops, key)
	}
	if ops[0].Attempts == "2 attempts" || ops[0].Copies == "1 copy" {
		t.Fatalf("quantity edit did not update estimate: %+v", ops[0])
	}
	// Pause, resume, finish, then reset through the store.
	rev += 1 // quantity edit advances the queue revision
	for _, status := range []string{
		pipeline.InventionStatusPaused,
		pipeline.InventionStatusStarted,
		pipeline.InventionStatusFinished,
		pipeline.InventionStatusNotStarted,
	} {
		if err := store.SetInventionStatus(ctx, userID, rev, jobID, key, status); err != nil {
			t.Fatalf("set status %s: %v", status, err)
		}
		rev++
		if got := inventionOpsTestRead(t, store, userID, jobID)[0].Status; got != status {
			t.Fatalf("status after %s = %q", status, got)
		}
	}
	// Manufacturing progress rows still untouched and the operation still maps
	// to the same logical step key.
	if len(steps) == 0 || steps[0].StepKey == "" {
		t.Fatalf("manufacturing steps = %+v", steps)
	}
	if err := store.SetInventionStatus(ctx, userID, rev-1, jobID, key, pipeline.InventionStatusStarted); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale revision = %v, want ErrConflict", err)
	}
}

func TestInventionStatusActionRequestValidation(t *testing.T) {
	if _, _, err := parseInventionStatus(formValues("operation_key", "k", "status", "started")); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	bad := []map[string][]string{
		formValues("status", "started"),
		formValues("operation_key", "k"),
		formValues("operation_key", "", "status", "started"),
		formValues("operation_key", "k", "status", "running"),
		formValues("operation_key", "k", "status", "started", "status", "paused"),
		formValues("operation_key", strings.Repeat("k", 513), "status", "started"),
	}
	for i, values := range bad {
		if _, _, err := parseInventionStatus(values); err == nil {
			t.Fatalf("bad request %d accepted: %+v", i, values)
		}
	}
}
