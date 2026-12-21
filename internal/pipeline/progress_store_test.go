package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"evesynapse/internal/pgtest"
	"evesynapse/internal/store"
)

func newProgressTestStore(t *testing.T) (*Store, *pgxpool.Pool, int64) {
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
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (91001,'Root blueprint',1),(92001,'Root product',1),(93001,'Root material',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91001,92001,2,60,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91001,93001,4)`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	var userID int64
	if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("create test user: %v", err)
	}
	return &Store{Pool: pool}, pool, userID
}

func progressTestLayout(t *testing.T, s *Store, userID, jobID int64) Layout {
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

func progressTestMarks(t *testing.T, s *Store, userID, jobID int64) []Progress {
	t.Helper()
	ctx := context.Background()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	all, err := ReadProgress(ctx, tx, userID)
	if err != nil {
		t.Fatalf("read progress: %v", err)
	}
	return all[jobID]
}

func progressTestQueueRevision(t *testing.T, s *Store, userID int64) int64 {
	t.Helper()
	revision, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatalf("list queue: %v", err)
	}
	return revision
}

func progressTestFind(marks []Progress, stepKey, lineKey, signature string) (Progress, bool) {
	for _, mark := range marks {
		if mark.StepKey == stepKey && mark.LineKey == lineKey && mark.Signature == signature {
			return mark, true
		}
	}
	return Progress{}, false
}

func TestSetStepStateAggregateRowAndLegacyHistory(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newProgressTestStore(t)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{
		Name: "Aggregate progress", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 2}},
	})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	rev := progressTestQueueRevision(t, s, owner)
	layout := progressTestLayout(t, s, owner, jobID)
	if len(layout.Lines) != 2 {
		t.Fatalf("layout lines = %+v, want two split slot lines", layout.Lines)
	}
	slotLine := layout.Lines[0]
	steps := StepProgressLines(layout.Lines)
	if len(steps) != 1 {
		t.Fatalf("aggregate steps = %+v, want one", steps)
	}
	stepLine := steps[0]
	if stepLine.StepKey != slotLine.StepKey || stepLine.LineKey != "step" ||
		stepLine.Runs != 4 || stepLine.Output != 8 {
		t.Fatalf("aggregate step = %+v, slot = %+v", stepLine, slotLine)
	}
	if stepLine.Signature == slotLine.Signature {
		t.Fatal("aggregate signature did not replace per-slot split signature")
	}

	// A legacy per-slot mark stays addressable through SetLineState and is
	// never moved or merged into the aggregate step row.
	if err := s.SetLineState(ctx, owner, rev, jobID, slotLine.StepKey, slotLine.LineKey, slotLine.Signature, "start", ""); err != nil {
		t.Fatalf("legacy slot start: %v", err)
	}
	rev++
	if err := s.SetStepState(ctx, owner, rev, jobID, stepLine.StepKey, stepLine.Signature, "start"); err != nil {
		t.Fatalf("step start: %v", err)
	}
	rev++

	marks := progressTestMarks(t, s, owner, jobID)
	if len(marks) != 2 {
		t.Fatalf("progress rows = %+v, want legacy slot row plus one step row", marks)
	}
	legacy, ok := progressTestFind(marks, slotLine.StepKey, slotLine.LineKey, slotLine.Signature)
	if !ok || legacy.Status != "started" || legacy.StartedAt == nil || legacy.FinishedAt != nil {
		t.Fatalf("legacy slot mark changed: %+v", legacy)
	}
	step, ok := progressTestFind(marks, stepLine.StepKey, "step", stepLine.Signature)
	if !ok || step.Status != "started" || step.StartedAt == nil || step.FinishedAt != nil {
		t.Fatalf("aggregate step mark = %+v, ok=%v", step, ok)
	}
	var stepRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1 AND step_key=$2 AND line_key='step'`,
		jobID, stepLine.StepKey).Scan(&stepRows); err != nil {
		t.Fatal(err)
	}
	if stepRows != 1 {
		t.Fatalf("step rows = %d, want exactly one", stepRows)
	}
	stepStartedAt := *step.StartedAt

	// Re-splitting the target at the same total runs keeps the aggregate
	// signature, so the same manual step mark remains valid.
	_, jobs, err := s.List(ctx, owner)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list before re-split: %+v %v", jobs, err)
	}
	edited := jobs[0].Definition
	edited.Targets[0].RunsPerLine = 1
	edited.Targets[0].Lines = 4
	if err := s.UpdateValidated(ctx, owner, rev, jobID, edited); err != nil {
		t.Fatalf("re-split target: %v", err)
	}
	rev++
	resplitLayout := progressTestLayout(t, s, owner, jobID)
	if len(resplitLayout.Lines) != 4 {
		t.Fatalf("re-split lines = %+v, want four", resplitLayout.Lines)
	}
	resplitSteps := StepProgressLines(resplitLayout.Lines)
	if len(resplitSteps) != 1 || resplitSteps[0].Signature != stepLine.Signature || resplitSteps[0].Runs != 4 {
		t.Fatalf("aggregate after re-split = %+v, want signature %q", resplitSteps, stepLine.Signature)
	}
	if err := s.SetStepState(ctx, owner, rev, jobID, resplitSteps[0].StepKey, resplitSteps[0].Signature, "finish"); err != nil {
		t.Fatalf("step finish after re-split: %v", err)
	}
	rev++

	marks = progressTestMarks(t, s, owner, jobID)
	step, ok = progressTestFind(marks, stepLine.StepKey, "step", stepLine.Signature)
	if !ok || step.Status != "finished" || step.StartedAt == nil || !step.StartedAt.Equal(stepStartedAt) ||
		step.FinishedAt == nil || step.FinishedAt.Before(stepStartedAt) {
		t.Fatalf("aggregate finish = %+v, ok=%v", step, ok)
	}
	if legacy, ok = progressTestFind(marks, slotLine.StepKey, slotLine.LineKey, slotLine.Signature); !ok || legacy.Status != "started" {
		t.Fatalf("legacy slot mark moved or changed: %+v", legacy)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1 AND step_key=$2 AND line_key='step'`,
		jobID, stepLine.StepKey).Scan(&stepRows); err != nil {
		t.Fatal(err)
	}
	if stepRows != 1 {
		t.Fatalf("step rows after re-split = %d, want one", stepRows)
	}

	// Changing only the total runs keeps the aggregate signature, mark and
	// timestamps; no new quantity-specific row is created.
	finishedStep, ok := progressTestFind(marks, stepLine.StepKey, "step", stepLine.Signature)
	if !ok || finishedStep.FinishedAt == nil {
		t.Fatalf("finished step before quantity edit = %+v ok=%v", finishedStep, ok)
	}
	finishedAt := *finishedStep.FinishedAt
	_, jobs, err = s.List(ctx, owner)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list before total change: %+v %v", jobs, err)
	}
	edited = jobs[0].Definition
	edited.Targets[0].RunsPerLine = 2
	edited.Targets[0].Lines = 3
	if err := s.UpdateValidated(ctx, owner, rev, jobID, edited); err != nil {
		t.Fatalf("change total runs: %v", err)
	}
	rev++
	changedLayout := progressTestLayout(t, s, owner, jobID)
	changedStep := StepProgressLines(changedLayout.Lines)[0]
	if changedStep.Runs != 6 || changedStep.Output != 12 || changedStep.Signature != stepLine.Signature {
		t.Fatalf("changed aggregate = %+v, old signature %q", changedStep, stepLine.Signature)
	}
	marks = progressTestMarks(t, s, owner, jobID)
	if len(marks) != 2 {
		t.Fatalf("quantity edit changed progress rows: %+v", marks)
	}
	kept, ok := progressTestFind(marks, stepLine.StepKey, "step", stepLine.Signature)
	if !ok || kept.Status != "finished" || kept.StartedAt == nil || !kept.StartedAt.Equal(stepStartedAt) ||
		kept.FinishedAt == nil || !kept.FinishedAt.Equal(finishedAt) {
		t.Fatalf("quantity edit lost step mark/timestamps: %+v ok=%v", kept, ok)
	}
	if err := s.SetStepState(ctx, owner, rev-1, jobID, changedStep.StepKey, changedStep.Signature, "start"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision action: %v", err)
	}
	otherID := func() int64 {
		var id int64
		if err := pool.QueryRow(ctx, `INSERT INTO users (created_at) VALUES (now()) RETURNING id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}()
	otherRev := progressTestQueueRevision(t, s, otherID)
	if err := s.SetStepState(ctx, otherID, otherRev, jobID, changedStep.StepKey, changedStep.Signature, "start"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign aggregate action: %v", err)
	}
	if marks := progressTestMarks(t, s, otherID, jobID); len(marks) != 0 {
		t.Fatalf("foreign progress leaked: %+v", marks)
	}
	if err := s.SetStepState(ctx, owner, rev, jobID, changedStep.StepKey, changedStep.Signature, "start"); err != nil {
		t.Fatalf("changed aggregate start: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	if len(marks) != 2 {
		t.Fatalf("progress rows after quantity start = %+v, want legacy slot and same step row", marks)
	}
	restarted, ok := progressTestFind(marks, stepLine.StepKey, "step", stepLine.Signature)
	if !ok || restarted.Status != "started" || restarted.StartedAt == nil || !restarted.StartedAt.Equal(stepStartedAt) ||
		restarted.FinishedAt != nil {
		t.Fatalf("restarted quantity step mark = %+v ok=%v", restarted, ok)
	}
	if legacy, ok = progressTestFind(marks, slotLine.StepKey, slotLine.LineKey, slotLine.Signature); !ok || legacy.Status != "started" {
		t.Fatalf("legacy slot row was not preserved: %+v", legacy)
	}
	if err := s.SetStepState(ctx, owner, rev, jobID, changedStep.StepKey, changedStep.Signature, "finish"); err != nil {
		t.Fatalf("changed aggregate finish: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	finishedStep, ok = progressTestFind(marks, stepLine.StepKey, "step", stepLine.Signature)
	if !ok || finishedStep.Status != "finished" || finishedStep.StartedAt == nil ||
		!finishedStep.StartedAt.Equal(stepStartedAt) || finishedStep.FinishedAt == nil {
		t.Fatalf("finished quantity step mark = %+v ok=%v", finishedStep, ok)
	}

	// Reset clears the current step row; the legacy slot row stays read-only.
	if err := s.SetStepState(ctx, owner, rev, jobID, changedStep.StepKey, changedStep.Signature, "reset"); err != nil {
		t.Fatalf("reset current aggregate: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	if _, ok := progressTestFind(marks, changedStep.StepKey, "step", changedStep.Signature); ok {
		t.Fatalf("reset left an empty current aggregate row: %+v", marks)
	}
	if len(marks) != 1 {
		t.Fatalf("reset marks = %+v, want only legacy slot history", marks)
	}
	if legacy, ok = progressTestFind(marks, slotLine.StepKey, slotLine.LineKey, slotLine.Signature); !ok || legacy.Status != "started" {
		t.Fatalf("reset removed legacy slot row: %+v", marks)
	}
	if after := progressTestQueueRevision(t, s, owner); after != rev {
		t.Fatalf("queue revision after reset = %d, want %d", after, rev)
	}
}

func TestSetStepStateRejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	var s Store
	if err := s.SetStepState(ctx, 1, 1, 0, "target:1", "sig", "start"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing job: %v", err)
	}
	if err := s.SetStepState(ctx, 1, 1, 1, "", "sig", "start"); err == nil {
		t.Fatal("empty step key accepted")
	}
	if err := s.SetStepState(ctx, 1, 1, 1, "target:1", "", "start"); err == nil {
		t.Fatal("empty signature accepted")
	}
	if err := s.SetStepState(ctx, 1, 1, 1, strings.Repeat("s", 513), "sig", "start"); err == nil {
		t.Fatal("oversized step key accepted")
	}
	if err := s.SetStepState(ctx, 1, 1, 1, "target:1", strings.Repeat("s", 513), "start"); err == nil {
		t.Fatal("oversized signature accepted")
	}
	for _, action := range []string{"note", "invalid", ""} {
		if err := s.SetStepState(ctx, 1, 1, 1, "target:1", "sig", action); err == nil {
			t.Fatalf("action %q accepted for aggregate step", action)
		}
	}
}
