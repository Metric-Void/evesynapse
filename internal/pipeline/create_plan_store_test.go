package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func storedPlanPositions(t *testing.T, s *Store, userID int64) map[int64]int64 {
	t.Helper()
	rows, err := s.Pool.Query(context.Background(),
		`SELECT id, position FROM pipeline_jobs WHERE user_id=$1`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var id, position int64
		if err := rows.Scan(&id, &position); err != nil {
			t.Fatal(err)
		}
		out[id] = position
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func storedPlanQueued(t *testing.T, s *Store, userID, jobID int64) bool {
	t.Helper()
	var queued bool
	if err := s.Pool.QueryRow(context.Background(),
		`SELECT queued FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, jobID, userID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	return queued
}

func TestCreatePlanValidatedSavesDirectlyOutsideQueue(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newPlanEditTestStore(t)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
		VALUES($1,'blueprint',91001,true,7,9,5)`, owner); err != nil {
		t.Fatal(err)
	}
	queuedA := createSavedPlanTestJob(t, s, owner, "Zulu")
	queuedB := createSavedPlanTestJob(t, s, owner, "Alpha")
	rev := planEditRevision(t, s, owner)
	positionsBefore := storedPlanPositions(t, s, owner)
	if positionsBefore[queuedA] != 0 || positionsBefore[queuedB] != 1 {
		t.Fatalf("initial queue positions = %v", positionsBefore)
	}

	planID, err := s.CreatePlanValidated(ctx, owner, rev, Definition{
		Name: "Plan Zeta", Note: "saved plan note", Mode: "stock_target",
		Targets: []Target{{
			ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001,
			RunsPerLine: 2, Lines: 1,
		}},
	})
	if err != nil {
		t.Fatalf("create saved plan: %v", err)
	}

	nowRev, jobs, err := s.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev+1 {
		t.Fatalf("revision after create_plan = %d, want %d (one revision only)", nowRev, rev+1)
	}
	if got, want := savedPlanJobIDs(jobs), []int64{queuedA, queuedB, planID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("jobs after create_plan = %v, want %v", got, want)
	}
	if got, want := savedPlanSavedFlags(jobs), []bool{false, false, true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saved flags after create_plan = %v, want %v", got, want)
	}
	for _, job := range jobs[:2] {
		if job.Saved {
			t.Fatalf("existing queued job %d became saved", job.ID)
		}
	}
	positionsAfter := storedPlanPositions(t, s, owner)
	for _, id := range []int64{queuedA, queuedB} {
		if positionsAfter[id] != positionsBefore[id] {
			t.Fatalf("create_plan changed queued position of %d: %d -> %d", id, positionsBefore[id], positionsAfter[id])
		}
	}
	if storedPlanQueued(t, s, owner, planID) {
		t.Fatalf("plan %d was inserted queued", planID)
	}

	plan := jobs[2]
	if plan.Name != "Plan Zeta" || plan.Note != "saved plan note" || plan.Mode != "stock_target" || len(plan.Targets) != 1 {
		t.Fatalf("saved plan definition = %+v", plan)
	}
	if plan.Targets[0].ProductID != 92001 || plan.Targets[0].RecipeID != 91001 ||
		plan.Targets[0].RunsPerLine != 2 || plan.Targets[0].Lines != 1 {
		t.Fatalf("saved plan targets = %+v", plan.Targets)
	}
	var defaults struct {
		Blueprints []struct {
			RecipeID           int64 `json:"recipe_id"`
			MaterialEfficiency int32 `json:"material_efficiency"`
			TimeEfficiency     int32 `json:"time_efficiency"`
			MaxRunsPerLine     int64 `json:"max_runs_per_line"`
		} `json:"blueprints"`
	}
	if err := json.Unmarshal(plan.Defaults, &defaults); err != nil {
		t.Fatalf("saved plan defaults %s: %v", plan.Defaults, err)
	}
	if len(defaults.Blueprints) != 1 || defaults.Blueprints[0].RecipeID != 91001 ||
		defaults.Blueprints[0].MaterialEfficiency != 7 || defaults.Blueprints[0].TimeEfficiency != 9 ||
		defaults.Blueprints[0].MaxRunsPerLine != 5 {
		t.Fatalf("saved plan copied defaults = %+v", defaults.Blueprints)
	}

	// A later queued job still appends after the existing queue and does not
	// see a position reserved by the saved plan.
	queuedC := createSavedPlanTestJob(t, s, owner, "Third")
	nowRev, jobs, err = s.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev+2 || len(jobs) != 4 || !jobs[3].Saved || jobs[2].ID != queuedC {
		t.Fatalf("queue after saved plan = rev %d jobs %v", nowRev, savedPlanJobIDs(jobs))
	}
	if got := storedPlanPositions(t, s, owner)[queuedC]; got != 2 {
		t.Fatalf("next queued position = %d, want 2", got)
	}

	// The non-layout entry point stores a saved plan too.
	plainPlanID, err := s.CreatePlan(ctx, owner, nowRev, Definition{
		Name: "Plain saved plan", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatalf("create plain saved plan: %v", err)
	}
	nowRev, jobs, err = s.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev+3 || len(jobs) != 5 || jobs[3].ID != plainPlanID || jobs[4].ID != planID ||
		!jobs[3].Saved || !jobs[4].Saved {
		t.Fatalf("plain saved plan = rev %d ids %v flags %v", nowRev, savedPlanJobIDs(jobs), savedPlanSavedFlags(jobs))
	}
	if storedPlanQueued(t, s, owner, plainPlanID) {
		t.Fatalf("plain saved plan %d was inserted queued", plainPlanID)
	}
}

func TestCreatePlanValidatedFailuresLeaveQueueAndRevisionIntact(t *testing.T) {
	ctx := context.Background()
	s, _, owner := newPlanEditTestStore(t)
	queued := createSavedPlanTestJob(t, s, owner, "Existing")
	rev := planEditRevision(t, s, owner)
	positions := storedPlanPositions(t, s, owner)

	assertUnchanged := func(name string) {
		t.Helper()
		nowRev, jobs, err := s.List(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		if nowRev != rev {
			t.Fatalf("%s: revision = %d, want %d", name, nowRev, rev)
		}
		if got, want := savedPlanJobIDs(jobs), []int64{queued}; !reflect.DeepEqual(got, want) ||
			!reflect.DeepEqual(savedPlanSavedFlags(jobs), []bool{false}) {
			t.Fatalf("%s: jobs = %v flags %v", name, got, savedPlanSavedFlags(jobs))
		}
		if got := storedPlanPositions(t, s, owner); !reflect.DeepEqual(got, positions) {
			t.Fatalf("%s: positions = %v, want %v", name, got, positions)
		}
	}

	valid := Definition{
		Name: "Would be saved", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	}
	if _, err := s.CreatePlanValidated(ctx, owner, rev-1, valid); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale create_plan = %v, want ErrConflict", err)
	}
	assertUnchanged("stale")

	invalid := valid
	invalid.Name = ""
	if _, err := s.CreatePlanValidated(ctx, owner, rev, invalid); err == nil {
		t.Fatal("invalid definition accepted")
	}
	assertUnchanged("invalid definition")

	missingRecipe := Definition{
		Name: "Missing recipe", Mode: "build_new",
		Targets: []Target{{ProductID: 999999, RecipeKind: "blueprint", RecipeID: 999998, RunsPerLine: 1, Lines: 1}},
	}
	if _, err := s.CreatePlanValidated(ctx, owner, rev, missingRecipe); err == nil {
		t.Fatal("missing recipe saved plan was accepted")
	}
	assertUnchanged("missing recipe")
}
