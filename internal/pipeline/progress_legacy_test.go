package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func seedProgressIntermediateSDE(t *testing.T, s *Store) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (91003,'Intermediate blueprint',1),(93004,'Intermediate raw',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91003,93001,1,30,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91003,93004,1)`,
	} {
		if _, err := s.Pool.Exec(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
}

func progressStepByPrefix(t *testing.T, steps []GrossLine, prefix string) GrossLine {
	t.Helper()
	for _, step := range steps {
		if strings.HasPrefix(step.StepKey, prefix) {
			return step
		}
	}
	t.Fatalf("step with prefix %q missing: %+v", prefix, steps)
	return GrossLine{}
}

func TestLegacyQuantityStepMarksSurviveReadsActionsAndReset(t *testing.T) {
	ctx := context.Background()
	s, pool, owner := newProgressTestStore(t)
	seedProgressIntermediateSDE(t, s)
	jobID, err := s.CreateValidated(ctx, owner, 1, Definition{
		Name: "Legacy quantity progress", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1}},
	})
	if err != nil {
		t.Fatalf("create job: %v", err)
	}
	rev := progressTestQueueRevision(t, s, owner)
	if err := s.SetIntermediateRoute(ctx, owner, rev, jobID, 93001,
		&Route{ProductID: 93001, Kind: "blueprint", RecipeID: 91003}); err != nil {
		t.Fatalf("make intermediate: %v", err)
	}
	rev = progressTestQueueRevision(t, s, owner)
	layout := progressTestLayout(t, s, owner, jobID)
	steps := StepProgressLines(layout.Lines)
	if len(steps) != 2 {
		t.Fatalf("steps = %+v, want root and intermediate", steps)
	}
	root := progressStepByPrefix(t, steps, "target:")
	intermediate := progressStepByPrefix(t, steps, "intermediate:")
	for _, step := range steps {
		if strings.Contains(step.Signature, "runs_total") {
			t.Fatalf("current step signature contains old quantity: %+v", step)
		}
	}

	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t1.Add(time.Hour)
	t3 := t2.Add(time.Hour)
	insertLegacy := func(stepKey, lineKey, signature, status, note string, started, finished, updated *time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO pipeline_line_progress
			(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			jobID, stepKey, lineKey, signature, status, note, started, finished, updated); err != nil {
			t.Fatalf("insert legacy %s/%s: %v", stepKey, lineKey, err)
		}
	}
	insertLegacy(root.StepKey, "step", root.Signature+";runs_total=1", "finished", "", &t1, &t2, &t2)
	insertLegacy(intermediate.StepKey, "step", intermediate.Signature+";runs_total=3", "finished", "", &t0, &t1, &t1)
	insertLegacy(intermediate.StepKey, "step", intermediate.Signature+";runs_total=8", "started", "", &t3, nil, &t3)
	slotLine := layout.Lines[0]
	insertLegacy(root.StepKey, slotLine.LineKey, slotLine.Signature, "not_started", "old line note", nil, nil, &t0)

	before := progressTestMarks(t, s, owner, jobID)
	if len(before) != 4 {
		t.Fatalf("seeded legacy marks = %+v, want 4", before)
	}
	legacyRoot, ok := progressTestFind(before, root.StepKey, "step", root.Signature+";runs_total=1")
	if !ok || legacyRoot.Status != "finished" || legacyRoot.StartedAt == nil || !legacyRoot.StartedAt.Equal(t1) ||
		legacyRoot.FinishedAt == nil || !legacyRoot.FinishedAt.Equal(t2) || !legacyRoot.UpdatedAt.Equal(t2) {
		t.Fatalf("legacy root mark = %+v ok=%v", legacyRoot, ok)
	}
	if old, ok := progressTestFind(before, intermediate.StepKey, "step", intermediate.Signature+";runs_total=3"); !ok ||
		old.Status != "finished" || old.FinishedAt == nil || !old.FinishedAt.Equal(t1) {
		t.Fatalf("seeded older intermediate legacy row = %+v ok=%v", old, ok)
	}
	if newer, ok := progressTestFind(before, intermediate.StepKey, "step", intermediate.Signature+";runs_total=8"); !ok ||
		newer.Status != "started" || newer.StartedAt == nil || !newer.StartedAt.Equal(t3) {
		t.Fatalf("seeded newer intermediate legacy row = %+v ok=%v", newer, ok)
	}
	legacyNote, ok := progressTestFind(before, root.StepKey, slotLine.LineKey, slotLine.Signature)
	if !ok || legacyNote.Note != "old line note" || legacyNote.Status != "not_started" {
		t.Fatalf("legacy per-line note = %+v ok=%v", legacyNote, ok)
	}

	// Quantity increase and decrease for root and intermediate keep both
	// canonical step signatures and leave stored legacy history untouched.
	for _, quantity := range []int64{5, 1} {
		_, jobs, err := s.List(ctx, owner)
		if err != nil || len(jobs) != 1 {
			t.Fatalf("list before quantity %d: %+v %v", quantity, jobs, err)
		}
		edited := jobs[0].Definition
		edited.Targets[0].RunsPerLine = quantity
		if err := s.UpdateValidated(ctx, owner, rev, jobID, edited); err != nil {
			t.Fatalf("quantity edit %d: %v", quantity, err)
		}
		rev++
		changed := StepProgressLines(progressTestLayout(t, s, owner, jobID).Lines)
		changedRoot := progressStepByPrefix(t, changed, "target:")
		changedIntermediate := progressStepByPrefix(t, changed, "intermediate:")
		if changedRoot.Signature != root.Signature || changedIntermediate.Signature != intermediate.Signature {
			t.Fatalf("quantity %d changed step identities: root %q/%q intermediate %q/%q",
				quantity, changedRoot.Signature, root.Signature, changedIntermediate.Signature, intermediate.Signature)
		}
		after := progressTestMarks(t, s, owner, jobID)
		if len(after) != len(before) {
			t.Fatalf("quantity %d changed legacy rows: %+v", quantity, after)
		}
		if kept, ok := progressTestFind(after, root.StepKey, "step", root.Signature+";runs_total=1"); !ok ||
			!kept.UpdatedAt.Equal(legacyRoot.UpdatedAt) {
			t.Fatalf("quantity %d rewrote legacy root row: %+v", quantity, kept)
		}
	}

	// Finish on the legacy root mark writes the current signature and carries
	// its timestamps; the old quantity row remains unchanged history.
	if err := s.SetStepState(ctx, owner, rev, jobID, root.StepKey, root.Signature, "finish"); err != nil {
		t.Fatalf("finish root: %v", err)
	}
	rev++
	marks := progressTestMarks(t, s, owner, jobID)
	canonicalRoot, ok := progressTestFind(marks, root.StepKey, "step", root.Signature)
	if !ok || canonicalRoot.Status != "finished" || canonicalRoot.StartedAt == nil ||
		!canonicalRoot.StartedAt.Equal(t1) || canonicalRoot.FinishedAt == nil ||
		!canonicalRoot.FinishedAt.Equal(t2) {
		t.Fatalf("canonical root finish = %+v ok=%v", canonicalRoot, ok)
	}
	if old, ok := progressTestFind(marks, root.StepKey, "step", root.Signature+";runs_total=1"); !ok ||
		old.Status != "finished" || !old.UpdatedAt.Equal(t2) {
		t.Fatalf("legacy root history changed: %+v ok=%v", old, ok)
	}
	if count := len(marks); count != 5 {
		t.Fatalf("marks after root finish = %d, want 5: %+v", count, marks)
	}

	// The newer started legacy intermediate mark (runs_total=8) resolves over
	// the older finished one; Start persists its started_at under the current
	// signature without touching either old row.
	if err := s.SetStepState(ctx, owner, rev, jobID, intermediate.StepKey, intermediate.Signature, "start"); err != nil {
		t.Fatalf("start intermediate: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	canonicalIntermediate, ok := progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature)
	if !ok || canonicalIntermediate.Status != "started" || canonicalIntermediate.StartedAt == nil ||
		!canonicalIntermediate.StartedAt.Equal(t3) || canonicalIntermediate.FinishedAt != nil {
		t.Fatalf("canonical intermediate start = %+v ok=%v", canonicalIntermediate, ok)
	}
	if old, ok := progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature+";runs_total=3"); !ok ||
		old.Status != "finished" || old.FinishedAt == nil || !old.FinishedAt.Equal(t1) {
		t.Fatalf("older intermediate legacy row changed: %+v ok=%v", old, ok)
	}
	if newer, ok := progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature+";runs_total=8"); !ok ||
		newer.Status != "started" || newer.StartedAt == nil || !newer.StartedAt.Equal(t3) {
		t.Fatalf("newer intermediate legacy row changed: %+v ok=%v", newer, ok)
	}

	// Finish keeps t3 and does not duplicate rows.
	if err := s.SetStepState(ctx, owner, rev, jobID, intermediate.StepKey, intermediate.Signature, "finish"); err != nil {
		t.Fatalf("finish intermediate: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	if len(marks) != 6 {
		t.Fatalf("marks after intermediate finish = %d, want 6: %+v", len(marks), marks)
	}
	canonicalIntermediate, _ = progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature)
	if canonicalIntermediate.Status != "finished" || canonicalIntermediate.StartedAt == nil ||
		!canonicalIntermediate.StartedAt.Equal(t3) || canonicalIntermediate.FinishedAt == nil {
		t.Fatalf("canonical intermediate finish = %+v", canonicalIntermediate)
	}

	// Reset leaves a current-signature not_started shadow so legacy finished or
	// started quantities cannot resurface, while old history rows stay intact.
	if err := s.SetStepState(ctx, owner, rev, jobID, intermediate.StepKey, intermediate.Signature, "reset"); err != nil {
		t.Fatalf("reset intermediate: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	canonicalIntermediate, ok = progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature)
	if !ok || canonicalIntermediate.Status != "not_started" || canonicalIntermediate.Note != "" ||
		canonicalIntermediate.StartedAt != nil || canonicalIntermediate.FinishedAt != nil {
		t.Fatalf("reset shadow = %+v ok=%v", canonicalIntermediate, ok)
	}
	if old, ok := progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature+";runs_total=3"); !ok || old.Status != "finished" {
		t.Fatalf("reset changed older legacy row: %+v ok=%v", old, ok)
	}
	if newer, ok := progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature+";runs_total=8"); !ok || newer.Status != "started" {
		t.Fatalf("reset changed newer legacy row: %+v ok=%v", newer, ok)
	}

	// Starting again uses the shadow, not the old legacy started_at.
	time.Sleep(2 * time.Millisecond)
	if err := s.SetStepState(ctx, owner, rev, jobID, intermediate.StepKey, intermediate.Signature, "start"); err != nil {
		t.Fatalf("restart intermediate: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	canonicalIntermediate, _ = progressTestFind(marks, intermediate.StepKey, "step", intermediate.Signature)
	if canonicalIntermediate.Status != "started" || canonicalIntermediate.StartedAt == nil ||
		!canonicalIntermediate.StartedAt.After(t3) {
		t.Fatalf("restart resurrected legacy timestamp: %+v", canonicalIntermediate)
	}

	// A stale revision conflicts without writing.
	staleMarks := len(progressTestMarks(t, s, owner, jobID))
	if err := s.SetStepState(ctx, owner, rev-1, jobID, root.StepKey, root.Signature, "reset"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision action: %v", err)
	}
	if got := progressTestQueueRevision(t, s, owner); got != rev || len(progressTestMarks(t, s, owner, jobID)) != staleMarks {
		t.Fatalf("stale revision changed queue/marks: rev=%d want %d", got, rev)
	}

	// A legacy quantity-bearing signature posted for a current step is
	// accepted as that identity but always written under the current signature.
	if err := s.SetStepState(ctx, owner, rev, jobID, root.StepKey, root.Signature+";runs_total=1", "finish"); err != nil {
		t.Fatalf("legacy posted signature action: %v", err)
	}
	rev++
	marks = progressTestMarks(t, s, owner, jobID)
	if len(marks) != 6 {
		t.Fatalf("legacy posted action duplicated rows: %+v", marks)
	}
	if _, ok := progressTestFind(marks, root.StepKey, "step", root.Signature+";runs_total=1"); !ok {
		t.Fatalf("legacy posted action lost history: %+v", marks)
	}
	if canonicalRoot, ok = progressTestFind(marks, root.StepKey, "step", root.Signature); !ok || canonicalRoot.Status != "finished" {
		t.Fatalf("legacy posted action did not update canonical row: %+v ok=%v", canonicalRoot, ok)
	}
	if legacyNoteNow, ok := progressTestFind(marks, root.StepKey, slotLine.LineKey, slotLine.Signature); !ok ||
		legacyNoteNow.Note != "old line note" || legacyNoteNow.Status != "not_started" {
		t.Fatalf("old per-line note changed: %+v ok=%v", legacyNoteNow, ok)
	}
}
