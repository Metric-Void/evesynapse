package pipeline

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func newPlanEditTestStore(t *testing.T) (*Store, *pgxpool.Pool, int64) {
	t.Helper()
	ctx := context.Background()
	conn, pool, err := store.Open(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		pool.Close()
	})
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91001,'Target Blueprint',1,0),(92001,'Target Product',1,0),
		 (91002,'T2 Intermediate Blueprint',1,0),(92002,'T2 Intermediate',1,0),
		 (91003,'Invented Target Blueprint',1,0),(92003,'Invented Target',1,0),
		 (94001,'Raw Material',1,0),(91101,'T1 Origin Blueprint',1,0),(91102,'T2 Origin Blueprint',1,0),
		 (34201,'Decryptor',1,1304)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91001,92001,1,600,false),(91002,92002,1,600,false),(91003,92003,1,600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,92002,1),(91002,94001,3),(91003,94001,1)`,
		`INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91101,91002,10,0.34),(91102,91003,10,0.5)`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		 (34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,2)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatalf("seed plan edit SDE: %v", err)
		}
	}
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return &Store{
		Pool: pool,
		ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
			return Site{ID: 1, Material: 0.99, Time: 1, Cost: 1}, nil
		},
	}, pool, userID
}

func planEditRevision(t *testing.T, s *Store, userID int64) int64 {
	t.Helper()
	rev, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatalf("list queue: %v", err)
	}
	return rev
}

func planEditLayout(t *testing.T, s *Store, userID, jobID int64) Layout {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatalf("build layout: %v", err)
	}
	return layout
}

func planEditStep(t *testing.T, layout Layout, productID int64, root bool) Step {
	t.Helper()
	for _, step := range layout.Steps {
		if step.ProductID == productID && step.Root == root {
			return step
		}
	}
	t.Fatalf("missing step product=%d root=%v in %+v", productID, root, layout.Steps)
	return Step{}
}

func planEditStepRuns(t *testing.T, layout Layout, stepKey string) []int64 {
	t.Helper()
	var runs []int64
	for _, line := range layout.Lines {
		if line.StepKey == stepKey {
			runs = append(runs, line.Runs)
		}
	}
	return runs
}

func planEditAggregateSignature(t *testing.T, layout Layout, stepKey string) string {
	t.Helper()
	for _, line := range StepProgressLines(layout.Lines) {
		if line.StepKey == stepKey {
			return line.Signature
		}
	}
	t.Fatalf("missing aggregate step %s", stepKey)
	return ""
}

type planEditOverrideRow struct {
	ME, TE, MaxRuns             *int64
	Facility, Decryptor, Origin *int64
	Science                     string
}

func planEditReadOverride(t *testing.T, pool *pgxpool.Pool, jobID, productID int64) (planEditOverrideRow, bool) {
	t.Helper()
	var row planEditOverrideRow
	err := pool.QueryRow(context.Background(), `SELECT material_efficiency,time_efficiency,max_runs_per_line,
		facility_id,decryptor_type_id,origin_id,science_mode
		FROM pipeline_overrides WHERE job_id=$1 AND target_id=0 AND product_type_id=$2`,
		jobID, productID).Scan(&row.ME, &row.TE, &row.MaxRuns, &row.Facility, &row.Decryptor, &row.Origin, &row.Science)
	if errors.Is(err, pgx.ErrNoRows) {
		return planEditOverrideRow{}, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return row, true
}

type planEditTargetRow struct {
	Runs, Lines, Remainder int64
	ME, TE                 *int32
	Facility, Decryptor    *int64
	Origin                 *int64
	Science                string
}

func planEditReadTarget(t *testing.T, pool *pgxpool.Pool, jobID, targetID int64) planEditTargetRow {
	t.Helper()
	var row planEditTargetRow
	if err := pool.QueryRow(context.Background(), `SELECT runs_per_line,line_count,remainder_runs,
		material_efficiency_override,time_efficiency_override,facility_override,decryptor_override,origin_override,science_mode
		FROM pipeline_targets WHERE id=$1 AND job_id=$2`, targetID, jobID).Scan(
		&row.Runs, &row.Lines, &row.Remainder, &row.ME, &row.TE, &row.Facility, &row.Decryptor, &row.Origin, &row.Science); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestEditPlanStepIntermediateDefaultsSplitAndOverrides(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newPlanEditTestStore(t)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{
		Name: "T2s", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 20, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev := planEditRevision(t, s, owner)
	if err := s.SaveIntermediateChoices(ctx, owner, rev, jobID, []IntermediateChoice{{
		ProductID: 92002,
		Route:     &Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002},
	}}); err != nil {
		t.Fatal(err)
	}
	rev++
	var storedDefaults string
	if err := pool.QueryRow(ctx, `SELECT copied_defaults::text FROM pipeline_jobs WHERE id=$1`, jobID).Scan(&storedDefaults); err != nil {
		t.Fatal(err)
	}
	layout := planEditLayout(t, s, owner, jobID)
	step := planEditStep(t, layout, 92002, false)
	if step.ME != 2 || step.TE != 4 || step.MaxRunsPerLine != 10 || step.CapSource != "invention" ||
		step.DecryptorID != 0 || step.Runs != 20 {
		t.Fatalf("invented intermediate step = %+v", step)
	}
	if runs := planEditStepRuns(t, layout, step.Key); !reflect.DeepEqual(runs, []int64{10, 10}) {
		t.Fatalf("default invented split = %v, want [10 10]", runs)
	}
	var lineQuantities []int64
	for _, edge := range layout.Edges {
		if edge.ConsumerKey == step.Key && edge.ProductID == 94001 {
			lineQuantities = edge.LineQuantities
		}
	}
	// 3 base * 10 runs * 98% ME * 0.99 facility = 29.106 -> 30 each.
	if !reflect.DeepEqual(lineQuantities, []int64{30, 30}) {
		t.Fatalf("default line quantities = %v, want [30 30]", lineQuantities)
	}
	if _, ok := planEditReadOverride(t, pool, jobID, 92002); ok {
		t.Fatal("default calculation wrote a stored override")
	}
	var afterDefaults string
	if err := pool.QueryRow(ctx, `SELECT copied_defaults::text FROM pipeline_jobs WHERE id=$1`, jobID).Scan(&afterDefaults); err != nil ||
		afterDefaults != storedDefaults {
		t.Fatalf("stored copied defaults changed: %q -> %q %v", storedDefaults, afterDefaults, err)
	}

	aggregate := planEditAggregateSignature(t, layout, step.Key)
	if err := s.SetStepState(ctx, owner, rev, jobID, step.Key, aggregate, "start"); err != nil {
		t.Fatal(err)
	}
	rev++

	// Saving the unchanged inherited values creates no override row.
	me2, te4 := int32(2), int32(4)
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		ProductID: 92002, TargetID: 0, RunsPerLine: 10, ME: &me2, TE: &te4,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	if _, ok := planEditReadOverride(t, pool, jobID, 92002); ok {
		t.Fatal("no-op popup save created an override row")
	}

	// A split-only popup save posts the inherited effective ME/TE (2/4). It
	// must not pin them as explicit overrides and must keep the progress
	// signature stable.
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		ProductID: 92002, TargetID: 0, RunsPerLine: 5, ME: &me2, TE: &te4,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	override, ok := planEditReadOverride(t, pool, jobID, 92002)
	if !ok || override.MaxRuns == nil || *override.MaxRuns != 5 || override.ME != nil || override.TE != nil {
		t.Fatalf("split-only intermediate override = %+v ok=%v", override, ok)
	}
	layout = planEditLayout(t, s, owner, jobID)
	step = planEditStep(t, layout, 92002, false)
	if runs := planEditStepRuns(t, layout, step.Key); !reflect.DeepEqual(runs, []int64{5, 5, 5, 5}) {
		t.Fatalf("edited intermediate split = %v", runs)
	}
	if step.ME != 2 || step.TE != 4 {
		t.Fatalf("split-only edit changed effective efficiency: %+v", step)
	}
	if got := planEditAggregateSignature(t, layout, step.Key); got != aggregate {
		t.Fatalf("split-only edit changed progress signature: %q -> %q", aggregate, got)
	}

	// Explicit manual ME/TE overrides work for invented intermediates.
	me5, te6 := int32(5), int32(6)
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		ProductID: 92002, TargetID: 0, RunsPerLine: 5, ME: &me5, TE: &te6,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	override, _ = planEditReadOverride(t, pool, jobID, 92002)
	if override.ME == nil || *override.ME != 5 || override.TE == nil || *override.TE != 6 ||
		override.MaxRuns == nil || *override.MaxRuns != 5 {
		t.Fatalf("manual override row = %+v", override)
	}
	layout = planEditLayout(t, s, owner, jobID)
	step = planEditStep(t, layout, 92002, false)
	if step.ME != 5 || step.MESource != "override" || step.TE != 6 || step.TESource != "override" {
		t.Fatalf("manual override not effective: %+v", step)
	}

	// Preserve unrelated site, decryptor, origin and science mode across edits
	// and resets.
	facility := siteTestFacility(t, pool, owner, "Owned Raitaru", "manufacturing")
	decryptor, origin := int64(34201), int64(91101)
	maxFive := int64(5)
	if err := s.SetOverride(ctx, owner, rev, jobID, Override{
		ProductID: 92002, MaterialEfficiency: &me5, TimeEfficiency: &te6, MaxRunsPerLine: &maxFive,
		FacilityID: &facility, DecryptorTypeID: &decryptor, OriginID: &origin, ScienceMode: "invent",
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	me7, te8 := int32(7), int32(8)
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		ProductID: 92002, TargetID: 0, RunsPerLine: 6, ME: &me7, TE: &te8,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	override, _ = planEditReadOverride(t, pool, jobID, 92002)
	if override.MaxRuns == nil || *override.MaxRuns != 6 || override.ME == nil || *override.ME != 7 ||
		override.TE == nil || *override.TE != 8 || override.Facility == nil || *override.Facility != facility ||
		override.Decryptor == nil || *override.Decryptor != decryptor || override.Origin == nil ||
		*override.Origin != origin || override.Science != "invent" {
		t.Fatalf("unrelated fields not preserved: %+v", override)
	}
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{ProductID: 92002, TargetID: 0, Reset: true}); err != nil {
		t.Fatal(err)
	}
	rev++
	override, ok = planEditReadOverride(t, pool, jobID, 92002)
	if !ok || override.ME != nil || override.TE != nil || override.MaxRuns != nil ||
		override.Facility == nil || *override.Facility != facility || override.Decryptor == nil ||
		*override.Decryptor != decryptor || override.Origin == nil || *override.Origin != origin ||
		override.Science != "invent" {
		t.Fatalf("reset did not clear only popup fields: %+v ok=%v", override, ok)
	}
	layout = planEditLayout(t, s, owner, jobID)
	step = planEditStep(t, layout, 92002, false)
	// Origin runs 10 + decryptor run delta 2, ME 2+2, TE 4+10.
	if step.MaxRunsPerLine != 12 || step.ME != 4 || step.TE != 14 {
		t.Fatalf("reset did not restore invented defaults with preserved decryptor: %+v", step)
	}
}

func TestEditPlanStepTargetKeepsTotalOutputAndEfficiency(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newPlanEditTestStore(t)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{
		Name: "Target split", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 20, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, owner)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("list targets: %+v %v", jobs, err)
	}
	targetID := jobs[0].Targets[0].ID
	rev := planEditRevision(t, s, owner)
	layout := planEditLayout(t, s, owner, jobID)
	step := planEditStep(t, layout, 92001, true)
	aggregate := planEditAggregateSignature(t, layout, step.Key)
	if err := s.SetStepState(ctx, owner, rev, jobID, step.Key, aggregate, "start"); err != nil {
		t.Fatal(err)
	}
	rev++

	// Split-only edit with the inherited effective ME/TE (0/0) keeps the
	// total 20 and preserves the manual progress signature.
	me0, te0 := int32(0), int32(0)
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		TargetID: targetID, ProductID: 92001, RunsPerLine: 7, ME: &me0, TE: &te0,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	row := planEditReadTarget(t, pool, jobID, targetID)
	if row.Runs != 7 || row.Lines != 3 || row.Remainder != 6 || row.ME != nil || row.TE != nil {
		t.Fatalf("split-only target row = %+v", row)
	}
	layout = planEditLayout(t, s, owner, jobID)
	step = planEditStep(t, layout, 92001, true)
	if runs := planEditStepRuns(t, layout, step.Key); !reflect.DeepEqual(runs, []int64{7, 7, 6}) {
		t.Fatalf("target remainder split = %v, want [7 7 6]", runs)
	}
	if step.Runs != 20 || step.Output != 20 {
		t.Fatalf("target total output changed: %+v", step)
	}
	if got := planEditAggregateSignature(t, layout, step.Key); got != aggregate {
		t.Fatalf("target split-only edit changed progress signature: %q -> %q", aggregate, got)
	}

	// Unrelated card update / note save retains the remainder when runs and
	// lines are unchanged.
	definition := jobs[0].Definition
	definition.Targets[0].RunsPerLine, definition.Targets[0].Lines, definition.Targets[0].RemainderRuns = 7, 3, 0
	if err := s.Update(ctx, owner, rev, jobID, definition); err != nil {
		t.Fatal(err)
	}
	rev++
	row = planEditReadTarget(t, pool, jobID, targetID)
	if row.Runs != 7 || row.Lines != 3 || row.Remainder != 6 {
		t.Fatalf("unchanged card update lost remainder: %+v", row)
	}
	if err := s.SetJobNote(ctx, owner, rev, jobID, "note"); err != nil {
		t.Fatal(err)
	}
	rev++
	row = planEditReadTarget(t, pool, jobID, targetID)
	if row.Runs != 7 || row.Lines != 3 || row.Remainder != 6 {
		t.Fatalf("note save lost remainder: %+v", row)
	}

	// Manual target ME/TE overrides are absolute and work on invented targets.
	me5, te6 := int32(5), int32(6)
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		TargetID: targetID, ProductID: 92001, RunsPerLine: 7, ME: &me5, TE: &te6,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	row = planEditReadTarget(t, pool, jobID, targetID)
	if row.ME == nil || *row.ME != 5 || row.TE == nil || *row.TE != 6 || row.Runs != 7 || row.Lines != 3 || row.Remainder != 6 {
		t.Fatalf("manual target override row = %+v", row)
	}
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{TargetID: targetID, ProductID: 92001, Reset: true}); err != nil {
		t.Fatal(err)
	}
	rev++
	row = planEditReadTarget(t, pool, jobID, targetID)
	if row.ME != nil || row.TE != nil || row.Runs != 7 || row.Lines != 3 || row.Remainder != 6 {
		t.Fatalf("target reset row = %+v", row)
	}

	inventedJob, err := s.CreateValidated(ctx, owner, rev, Definition{
		Name: "Invented target", Mode: "build_new",
		Targets: []Target{{ProductID: 92003, RecipeKind: "blueprint", RecipeID: 91003, RunsPerLine: 20, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev = planEditRevision(t, s, owner)
	_, jobs, err = s.List(ctx, owner)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("list invented target job: %+v %v", jobs, err)
	}
	var inventedTargetID int64
	for _, job := range jobs {
		if job.ID == inventedJob {
			inventedTargetID = job.Targets[0].ID
		}
	}
	layout = planEditLayout(t, s, owner, inventedJob)
	step = planEditStep(t, layout, 92003, true)
	if step.ME != 2 || step.TE != 4 {
		t.Fatalf("invented target defaults = %+v", step)
	}
	if err := s.EditPlanStep(ctx, owner, rev, inventedJob, PlanStepEdit{
		TargetID: inventedTargetID, ProductID: 92003, RunsPerLine: 10, ME: &me5, TE: &te6,
	}); err != nil {
		t.Fatal(err)
	}
	rev++
	layout = planEditLayout(t, s, owner, inventedJob)
	step = planEditStep(t, layout, 92003, true)
	if step.ME != 5 || step.MESource != "target" || step.TE != 6 || step.TESource != "target" ||
		step.Runs != 20 || !reflect.DeepEqual(planEditStepRuns(t, layout, step.Key), []int64{10, 10}) {
		t.Fatalf("invented target manual override = %+v runs=%v", step, planEditStepRuns(t, layout, step.Key))
	}
}

func TestEditPlanStepRejectsUnauthorizedStaleAndInvalid(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newPlanEditTestStore(t)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{
		Name: "Owned", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 20, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	targetID := jobs[0].Targets[0].ID
	rev := planEditRevision(t, s, owner)
	var other int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	otherRev := planEditRevision(t, s, other)
	me := int32(5)

	if err := s.EditPlanStep(ctx, owner, rev-1, jobID, PlanStepEdit{
		ProductID: 92001, TargetID: targetID, RunsPerLine: 10, ME: &me,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision error = %v", err)
	}
	if err := s.EditPlanStep(ctx, other, otherRev, jobID, PlanStepEdit{
		ProductID: 92001, TargetID: targetID, RunsPerLine: 10,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign user error = %v", err)
	}
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		ProductID: 92002, TargetID: targetID, RunsPerLine: 10,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched target product error = %v", err)
	}
	if err := s.EditPlanStep(ctx, owner, rev, jobID, PlanStepEdit{
		ProductID: 92001, TargetID: 0, RunsPerLine: 10,
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("root-only intermediate edit error = %v", err)
	}
	for _, edit := range []PlanStepEdit{
		{ProductID: 92001, TargetID: targetID, RunsPerLine: 0},
		{ProductID: 92001, TargetID: targetID, RunsPerLine: 10, ME: ptrInt32(11)},
		{ProductID: 92001, TargetID: targetID, RunsPerLine: 10, TE: ptrInt32(21)},
	} {
		if err := s.EditPlanStep(ctx, owner, rev, jobID, edit); err == nil {
			t.Fatalf("invalid edit accepted: %+v", edit)
		}
	}
	if got := planEditRevision(t, s, owner); got != rev {
		t.Fatalf("rejected edits changed revision: %d -> %d", rev, got)
	}
	if row := planEditReadTarget(t, pool, jobID, targetID); row.Runs != 20 || row.Lines != 1 || row.Remainder != 0 || row.ME != nil || row.TE != nil {
		t.Fatalf("rejected edits changed target: %+v", row)
	}
}

func ptrInt32(value int32) *int32 { return &value }
