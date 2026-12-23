package pipelines

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/app/module"
	"evesynapse/internal/pgtest"
	"evesynapse/internal/pipeline"
)

type finishTestDeps struct {
	module.Deps
	lots     []pipeline.SupplyLot
	notes    []string
	complete bool
}

func (d *finishTestDeps) PipelineQueueSupply(context.Context, int64) ([]pipeline.SupplyLot, []string, error) {
	return append([]pipeline.SupplyLot(nil), d.lots...), append([]string(nil), d.notes...), nil
}

func (d *finishTestDeps) PipelineQueueSupplyState(context.Context, int64) ([]pipeline.SupplyLot, []string, bool, error) {
	return append([]pipeline.SupplyLot(nil), d.lots...), append([]string(nil), d.notes...), d.complete, nil
}

func seedFinishStockSDE(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (91101,'Finish Root Blueprint',0,1),(92101,'Finish Root Product',0,1),
		 (93101,'Finish Component',334,1),(94101,'Finish Component Blueprint',0,1),
		 (95101,'Finish Raw Material',0,1);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91101,92101,1,60,false),(94101,93101,1,60,false);
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91101,93101,1),(94101,95101,1)`)
	if err != nil {
		t.Fatalf("seed finish SDE: %v", err)
	}
}

func newFinishStockStore(pool *pgxpool.Pool) pipeline.Store {
	const siteID = int64(777)
	return pipeline.Store{Pool: pool, ResolveSite: func(context.Context, pgx.Tx, int64, pipeline.Route, int64, int64) (pipeline.Site, error) {
		return pipeline.Site{ID: siteID, Material: 1, Time: 1, Cost: 1}, nil
	}}
}

func finishTestJob(t *testing.T, s pipeline.Store, userID int64, component bool, modes ...string) (int64, int64) {
	t.Helper()
	ctx := context.Background()
	mode := pipeline.ProjectionModeStockTarget
	if len(modes) > 0 && modes[0] != "" {
		mode = modes[0]
	}
	revision, _, err := s.List(ctx, userID)
	if err != nil {
		t.Fatalf("read finish job queue: %v", err)
	}
	jobID, err := s.CreateValidated(ctx, userID, revision, pipeline.Definition{
		Name: "Finish job", Mode: mode,
		Targets: []pipeline.Target{{
			ProductID: 92101, RecipeKind: "blueprint", RecipeID: 91101, RunsPerLine: 2, Lines: 1,
		}},
	})
	if err != nil {
		t.Fatalf("create finish job: %v", err)
	}
	revision, _, err = s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	if component {
		if err := s.SetIntermediateRoute(ctx, userID, revision, jobID, 93101,
			&pipeline.Route{ProductID: 93101, Kind: "blueprint", RecipeID: 94101}); err != nil {
			t.Fatalf("make finish component: %v", err)
		}
		if revision, _, err = s.List(ctx, userID); err != nil {
			t.Fatal(err)
		}
	}
	return jobID, revision
}

func pipelineQueueRevision(t *testing.T, s pipeline.Store, userID int64) int64 {
	t.Helper()
	revision, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return revision
}

func finishStepMarks(t *testing.T, s pipeline.Store, userID, jobID int64) []pipeline.Progress {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	all, err := pipeline.ReadProgress(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	return all[jobID]
}

func TestFinishStockGroupFinishesCoveredStepsOnly(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, true, pipeline.ProjectionModeStockTarget)

	// No stock: neither the final step nor its component is eligible.
	deps := &finishTestDeps{complete: true}
	p := page{Deps: deps, store: s}
	notice, err := p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "No steps changed") || !strings.Contains(notice, "skipped 1 step") {
		t.Fatalf("no-stock notice = %q", notice)
	}
	if !strings.Contains(notice, "Final products") {
		t.Fatalf("notice missing group label: %q", notice)
	}
	if marks := finishStepMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("skipped finish wrote marks: %+v", marks)
	}
	if got := pipelineQueueRevision(t, s, userID); got != revision {
		t.Fatalf("skipped finish changed revision: %d -> %d", revision, got)
	}

	// Enough hangar stock for the final root covers it; the descendant made
	// unnecessary by on-hand stock is also covered in stock-only analysis.
	deps.lots = []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}
	notice, err = p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "Finished 1 step") || !strings.Contains(notice, "Final products") {
		t.Fatalf("covered finish notice = %q", notice)
	}
	marks := finishStepMarks(t, s, userID, jobID)
	var finalMark pipeline.Progress
	for _, mark := range marks {
		if strings.HasPrefix(mark.StepKey, "target:") {
			finalMark = mark
		}
		if mark.LineKey != "step" {
			t.Fatalf("finish wrote non-aggregate row: %+v", mark)
		}
	}
	if finalMark.Status != "finished" || finalMark.FinishedAt == nil {
		t.Fatalf("final mark = %+v", finalMark)
	}
	nextRevision := pipelineQueueRevision(t, s, userID)
	if nextRevision != revision+1 {
		t.Fatalf("revision after finish = %d, want %d", nextRevision, revision+1)
	}

	// Repeating against the new revision is an idempotent no-op.
	notice, err = p.finishStock(ctx, userID, nextRevision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "No steps changed") || !strings.Contains(notice, "1 step already finished") {
		t.Fatalf("repeat notice = %q", notice)
	}
	if got := pipelineQueueRevision(t, s, userID); got != nextRevision {
		t.Fatalf("idempotent repeat changed revision: %d -> %d", nextRevision, got)
	}

	// The old revision is stale and must conflict without another write.
	if _, err := p.finishStock(ctx, userID, revision, jobID, "final"); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale finish error = %v, want ErrConflict", err)
	}
}

func TestFinishStockGroupRecognisesLegacyQuantityFinishedMarks(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, false, pipeline.ProjectionModeStockTarget)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatal(err)
	}
	steps := pipeline.StepProgressLines(layout.Lines)
	if len(steps) != 1 {
		t.Fatalf("steps = %+v, want one root", steps)
	}
	step := steps[0]
	startedAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	finishedAt := startedAt.Add(time.Hour)
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
		VALUES($1,$2,'step',$3,'finished','',$4,$5,$5)`,
		jobID, step.StepKey, step.Signature+";runs_total=2", startedAt, finishedAt); err != nil {
		t.Fatalf("seed legacy finish mark: %v", err)
	}
	deps := &finishTestDeps{complete: true, lots: []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}}
	p := page{Deps: deps, store: s}
	notice, err := p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "No steps changed") || !strings.Contains(notice, "1 step already finished") {
		t.Fatalf("legacy already-finished notice = %q", notice)
	}
	if got := pipelineQueueRevision(t, s, userID); got != revision {
		t.Fatalf("legacy already-finished finish changed revision: %d -> %d", revision, got)
	}
	marks := finishStepMarks(t, s, userID, jobID)
	if len(marks) != 1 || marks[0].Signature != step.Signature+";runs_total=2" ||
		marks[0].StartedAt == nil || !marks[0].StartedAt.Equal(startedAt) ||
		marks[0].FinishedAt == nil || !marks[0].FinishedAt.Equal(finishedAt) {
		t.Fatalf("legacy finish mark changed: %+v", marks)
	}

	// Reset creates a current shadow; group finish then records the current
	// signature without reviving the old quantity timestamps.
	if err := s.SetStepState(ctx, userID, revision, jobID, step.StepKey, step.Signature, "reset"); err != nil {
		t.Fatal(err)
	}
	revision = pipelineQueueRevision(t, s, userID)
	time.Sleep(2 * time.Millisecond)
	notice, err = p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "Finished 1 step") {
		t.Fatalf("post-reset legacy finish notice = %q", notice)
	}
	marks = finishStepMarks(t, s, userID, jobID)
	var canonical pipeline.Progress
	foundCanonical := false
	var legacy pipeline.Progress
	foundLegacy := false
	for _, mark := range marks {
		if mark.Signature == step.Signature {
			canonical, foundCanonical = mark, true
		} else if mark.Signature == step.Signature+";runs_total=2" {
			legacy, foundLegacy = mark, true
		}
	}
	if !foundCanonical || canonical.Status != "finished" || canonical.StartedAt != nil ||
		canonical.FinishedAt == nil || !canonical.FinishedAt.After(finishedAt) {
		t.Fatalf("post-reset canonical mark = %+v found=%v marks=%+v", canonical, foundCanonical, marks)
	}
	if !foundLegacy || legacy.Status != "finished" || legacy.StartedAt == nil || !legacy.StartedAt.Equal(startedAt) ||
		legacy.FinishedAt == nil || !legacy.FinishedAt.Equal(finishedAt) {
		t.Fatalf("legacy history changed after group finish: %+v found=%v", legacy, foundLegacy)
	}
}

func TestFinishStockGroupRequiresCompleteSnapshotsAndRejectsIncomingOnly(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, true, pipeline.ProjectionModeStockTarget)

	// The parent itself is still awaiting incoming production.
	deps := &finishTestDeps{complete: true, lots: []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Production, Quantity: 2,
	}}}
	p := page{Deps: deps, store: s}
	notice, err := p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "skipped 1 step") {
		t.Fatalf("incoming-only final notice = %q", notice)
	}
	if marks := finishStepMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("incoming-only finish wrote marks: %+v", marks)
	}
	if got := pipelineQueueRevision(t, s, userID); got != revision {
		t.Fatalf("incoming-only finish changed revision: %d -> %d", revision, got)
	}

	// Partial hangar coverage skips the step instead of finishing every line.
	deps.lots = []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 1,
	}}
	notice, err = p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "skipped 1 step") {
		t.Fatalf("partial-stock notice = %q", notice)
	}
	if marks := finishStepMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("partial-stock finish wrote marks: %+v", marks)
	}

	// Incomplete/stale selected supply blocks the action with its reason.
	deps.complete = false
	deps.notes = []string{"character 1 asset snapshot is stale (older than 1 hour); last known stock counts shown"}
	deps.lots = []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}
	notice, err = p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "No steps finished") || !strings.Contains(notice, "stale") {
		t.Fatalf("incomplete notice = %q", notice)
	}
	if marks := finishStepMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("incomplete supply finish wrote marks: %+v", marks)
	}
	if got := pipelineQueueRevision(t, s, userID); got != revision {
		t.Fatalf("incomplete finish changed revision: %d -> %d", revision, got)
	}
}

func TestFinishStockGroupFinishesOnlyComponentMadeUnnecessaryByIncomingParent(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, true)
	// Like Caps, the parent is covered by a mix of stock and incoming jobs.
	// Unrelated production of the component is not allocated to this plan.
	p := page{store: s, Deps: &finishTestDeps{complete: true, lots: []pipeline.SupplyLot{
		{TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 1},
		{TypeID: 92101, LocationID: 777, Kind: pipeline.Production, Quantity: 1},
		{TypeID: 93101, LocationID: 777, Kind: pipeline.Production, Quantity: 5},
	}}}
	notice, err := p.finishStock(context.Background(), userID, revision, jobID, "all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "Finished 1 step") || !strings.Contains(notice, "skipped 1 step") {
		t.Fatalf("mixed supply notice = %q", notice)
	}
	marks := finishStepMarks(t, s, userID, jobID)
	if len(marks) != 1 || marks[0].StepKey != "intermediate:93101:blueprint:94101" || marks[0].Status != "finished" {
		t.Fatalf("expected only the component to finish, got %+v", marks)
	}
}

func TestFinishStockGroupScopesGroupAndHandlesInvalidRequests(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, true, pipeline.ProjectionModeStockTarget)

	// Component stock covers the component step, but the final root still
	// lacks its own output. Finishing the components group must not touch the
	// final step (and vice versa).
	deps := &finishTestDeps{complete: true, lots: []pipeline.SupplyLot{{
		TypeID: 93101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}}
	p := page{Deps: deps, store: s}
	notice, err := p.finishStock(ctx, userID, revision, jobID, string(pipeline.GroupComponents))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "Finished 1 step") || !strings.Contains(notice, "Components") {
		t.Fatalf("components notice = %q", notice)
	}
	marks := finishStepMarks(t, s, userID, jobID)
	finishedFinal := false
	finishedComponent := false
	for _, mark := range marks {
		if mark.LineKey != "step" || mark.Status != "finished" {
			t.Fatalf("unexpected mark: %+v", mark)
		}
		if strings.HasPrefix(mark.StepKey, "target:") {
			finishedFinal = true
		} else if strings.Contains(mark.StepKey, "93101") {
			finishedComponent = true
		}
	}
	if finishedFinal || !finishedComponent {
		t.Fatalf("group scope wrong: final=%v component=%v marks=%+v", finishedFinal, finishedComponent, marks)
	}
	// Final group is not covered by root output stock.
	revision = pipelineQueueRevision(t, s, userID)
	notice, err = p.finishStock(ctx, userID, revision, jobID, "final")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "skipped 1 step") {
		t.Fatalf("final group notice = %q", notice)
	}

	// A group with no matching steps is a no-op notice, not a write.
	deps.lots = nil
	notice, err = p.finishStock(ctx, userID, revision, jobID, "gas")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "No matching steps") {
		t.Fatalf("no-match notice = %q", notice)
	}
	if got := pipelineQueueRevision(t, s, userID); got != revision {
		t.Fatalf("no-match finish changed revision: %d -> %d", revision, got)
	}

	// Invalid group, missing job and stale revision are rejected as errors.
	if _, err := p.finishStock(ctx, userID, revision, jobID, "not-a-group"); err == nil {
		t.Fatal("invalid group accepted")
	}
	if _, err := p.finishStock(ctx, userID, revision, jobID+1000, "final"); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("missing job error = %v, want ErrNotFound", err)
	}
	if _, err := p.finishStock(ctx, userID, revision-1, jobID, "final"); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale revision error = %v, want ErrConflict", err)
	}
}

func TestFinishStockGroupBuildNewRootIgnoresHangarStock(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, false, pipeline.ProjectionModeBuildNew)
	deps := &finishTestDeps{complete: true, lots: []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}}
	p := page{Deps: deps, store: s}
	notice, err := p.finishStock(ctx, userID, revision, jobID, string(pipeline.GroupFinal))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "skipped 1 step") {
		t.Fatalf("build new root hangar stock must not finish: %q", notice)
	}
	if marks := finishStepMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("build new root hangar stock wrote marks: %+v", marks)
	}
	if got := pipelineQueueRevision(t, s, userID); got != revision {
		t.Fatalf("skipped build new finish changed revision: %d -> %d", revision, got)
	}
	// A Build new root awaiting its own production must stay open.
	deps.lots = []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Production, Quantity: 2,
	}}
	notice, err = p.finishStock(ctx, userID, revision, jobID, string(pipeline.GroupFinal))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "skipped 1 step") {
		t.Fatalf("build new root incoming stock must not finish: %q", notice)
	}
	if marks := finishStepMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("build new root incoming stock wrote marks: %+v", marks)
	}
	deps.lots = []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}

	// Reaching a stock target uses the same hangar stock for its root.
	stockJobID, stockRevision := finishTestJob(t, s, userID, false, pipeline.ProjectionModeStockTarget)
	notice, err = p.finishStock(ctx, userID, stockRevision, stockJobID, string(pipeline.GroupFinal))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "Finished 1 step") {
		t.Fatalf("stock target root hangar stock notice = %q", notice)
	}
}

func TestFinishStockGroupMergedAllCoversWholeJob(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, true, pipeline.ProjectionModeStockTarget)
	deps := &finishTestDeps{complete: true, lots: []pipeline.SupplyLot{{
		TypeID: 92101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}}
	p := page{Deps: deps, store: s}
	notice, err := p.finishStock(ctx, userID, revision, jobID, "all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "Finished 2 steps") || !strings.Contains(notice, "All steps") {
		t.Fatalf("merged all notice = %q", notice)
	}
	marks := finishStepMarks(t, s, userID, jobID)
	if len(marks) != 2 {
		t.Fatalf("merged all marks = %+v", marks)
	}
	for _, mark := range marks {
		if mark.LineKey != "step" || mark.Status != "finished" || mark.FinishedAt == nil {
			t.Fatalf("merged all mark = %+v", mark)
		}
	}
	nextRevision := pipelineQueueRevision(t, s, userID)
	notice, err = p.finishStock(ctx, userID, nextRevision, jobID, "All steps")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notice, "2 steps already finished") {
		t.Fatalf("merged all repeat notice = %q", notice)
	}
}

func TestFinishStockGroupUsesOneConnectionWhileProjecting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(pgtest.FreshDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	seedFinishStockSDE(t, pool)
	userID := createPipelinesTestUser(t, pool)
	s := newFinishStockStore(pool)
	jobID, revision := finishTestJob(t, s, userID, true, pipeline.ProjectionModeStockTarget)
	deps := &finishTestDeps{complete: true, lots: []pipeline.SupplyLot{{
		TypeID: 93101, LocationID: 777, Kind: pipeline.Hangar, Quantity: 2,
	}}}
	p := page{Deps: deps, store: s}
	notice, err := p.finishStock(ctx, userID, revision, jobID, string(pipeline.GroupComponents))
	if err != nil {
		t.Fatalf("single-connection finish: %v", err)
	}
	if !strings.Contains(notice, "Finished 1 step") {
		t.Fatalf("single-connection notice = %q", notice)
	}
}
