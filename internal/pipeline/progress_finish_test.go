package pipeline

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func createProgressFinishJob(t *testing.T, s *Store, userID int64) int64 {
	t.Helper()
	jobID, err := s.Create(context.Background(), userID, 1, Definition{
		Name: "Finish test", Mode: "build_new",
		Targets: []Target{
			{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1},
			{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1},
		},
	})
	if err != nil {
		t.Fatalf("create finish test job: %v", err)
	}
	return jobID
}

func TestFinishStockStepsIsTransactionalIdempotentAndAggregateOnly(t *testing.T) {
	s, _, userID := newProgressTestStore(t)
	ctx := context.Background()
	jobID := createProgressFinishJob(t, s, userID)
	layout := progressTestLayout(t, s, userID, jobID)
	lines := StepProgressLines(layout.Lines)
	if len(lines) != 2 {
		t.Fatalf("step progress lines = %+v", lines)
	}
	first, second := lines[0], lines[1]

	// Start the first step so finishing preserves its original started_at.
	revision := progressTestQueueRevision(t, s, userID)
	if err := s.SetStepState(ctx, userID, revision, jobID, first.StepKey, first.Signature, "start"); err != nil {
		t.Fatalf("start first step: %v", err)
	}
	revision = progressTestQueueRevision(t, s, userID)
	marks := progressTestMarks(t, s, userID, jobID)
	started, ok := progressTestFind(marks, first.StepKey, "step", first.Signature)
	if !ok || started.StartedAt == nil || started.Status != "started" {
		t.Fatalf("started mark = %+v ok=%v", started, ok)
	}

	var decided int
	result, err := s.FinishStockSteps(ctx, userID, revision, jobID, func(ctx context.Context, tx pgx.Tx, jobs []Job) ([]StepFinishCandidate, error) {
		decided++
		if len(jobs) != 1 || jobs[0].ID != jobID {
			t.Fatalf("decide jobs = %+v", jobs)
		}
		return []StepFinishCandidate{
			{StepKey: first.StepKey, Signature: first.Signature},
			{StepKey: second.StepKey, Signature: second.Signature},
			// Duplicate candidate is ignored.
			{StepKey: second.StepKey, Signature: second.Signature},
		}, nil
	})
	if err != nil {
		t.Fatalf("finish stock steps: %v", err)
	}
	if decided != 1 || !result.Changed || result.Finished != 2 || result.AlreadyFinished != 0 {
		t.Fatalf("first finish result = %+v decided=%d", result, decided)
	}
	revisionAfterFirst := progressTestQueueRevision(t, s, userID)
	if revisionAfterFirst != revision+1 {
		t.Fatalf("revision after finish = %d, want %d", revisionAfterFirst, revision+1)
	}
	marks = progressTestMarks(t, s, userID, jobID)
	for _, line := range lines {
		mark, ok := progressTestFind(marks, line.StepKey, "step", line.Signature)
		if !ok || mark.Status != "finished" || mark.FinishedAt == nil {
			t.Fatalf("finished mark for %s = %+v ok=%v", line.StepKey, mark, ok)
		}
		if mark.StepKey == first.StepKey && (mark.StartedAt == nil || !mark.StartedAt.Equal(*started.StartedAt)) {
			t.Fatalf("finished step lost started_at: %+v", mark)
		}
	}
	// No per-slot progress rows may be created by bulk finish.
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var nonAggregate int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1 AND line_key<>'step'`, jobID).Scan(&nonAggregate); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	tx.Rollback(ctx) //nolint:errcheck
	if nonAggregate != 0 {
		t.Fatalf("bulk finish wrote %d non-aggregate rows", nonAggregate)
	}

	// Repeating against the current revision is an idempotent no-op that does
	// not advance the queue revision.
	result, err = s.FinishStockSteps(ctx, userID, revisionAfterFirst, jobID, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
		return []StepFinishCandidate{
			{StepKey: first.StepKey, Signature: first.Signature},
			{StepKey: second.StepKey, Signature: second.Signature},
		}, nil
	})
	if err != nil {
		t.Fatalf("repeat finish stock steps: %v", err)
	}
	if result.Changed || result.Finished != 0 || result.AlreadyFinished != 2 {
		t.Fatalf("repeat result = %+v", result)
	}
	if got := progressTestQueueRevision(t, s, userID); got != revisionAfterFirst {
		t.Fatalf("idempotent repeat changed revision: %d -> %d", revisionAfterFirst, got)
	}
}

func TestFinishStockStepsRecognisesLegacyQuantityMarks(t *testing.T) {
	s, _, userID := newProgressTestStore(t)
	ctx := context.Background()
	jobID := createProgressFinishJob(t, s, userID)
	layout := progressTestLayout(t, s, userID, jobID)
	steps := StepProgressLines(layout.Lines)
	if len(steps) != 2 {
		t.Fatalf("step progress lines = %+v", steps)
	}
	first, second := steps[0], steps[1]
	startedAt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	finishedAt := startedAt.Add(time.Hour)
	secondStarted := finishedAt.Add(time.Hour)
	for _, mark := range []struct {
		step     GrossLine
		status   string
		started  *time.Time
		finished *time.Time
		updated  time.Time
	}{
		{first, "finished", &startedAt, &finishedAt, finishedAt},
		{second, "started", &secondStarted, nil, secondStarted},
	} {
		if _, err := s.Pool.Exec(ctx, `INSERT INTO pipeline_line_progress
			(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
			VALUES($1,$2,'step',$3,$4,'',$5,$6,$7)`,
			jobID, mark.step.StepKey, mark.step.Signature+";runs_total=99",
			mark.status, mark.started, mark.finished, mark.updated); err != nil {
			t.Fatalf("seed legacy mark for %s: %v", mark.step.StepKey, err)
		}
	}
	revision := progressTestQueueRevision(t, s, userID)
	candidates := []StepFinishCandidate{
		{StepKey: first.StepKey, Signature: first.Signature},
		{StepKey: second.StepKey, Signature: second.Signature + ";runs_total=8"},
	}
	decide := func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
		return candidates, nil
	}

	// The legacy finished step is already finished; the legacy started step
	// is finished under the current signature, keeping its started timestamp.
	result, err := s.FinishStockSteps(ctx, userID, revision, jobID, decide)
	if err != nil {
		t.Fatalf("finish legacy steps: %v", err)
	}
	if !result.Changed || result.Finished != 1 || result.AlreadyFinished != 1 {
		t.Fatalf("legacy finish result = %+v", result)
	}
	revision = progressTestQueueRevision(t, s, userID)
	marks := progressTestMarks(t, s, userID, jobID)
	if len(marks) != 3 {
		t.Fatalf("marks after legacy finish = %+v, want two legacy plus one canonical", marks)
	}
	oldFirst, ok := progressTestFind(marks, first.StepKey, "step", first.Signature+";runs_total=99")
	if !ok || oldFirst.Status != "finished" || oldFirst.FinishedAt == nil || !oldFirst.FinishedAt.Equal(finishedAt) {
		t.Fatalf("legacy finished row changed: %+v ok=%v", oldFirst, ok)
	}
	if _, ok := progressTestFind(marks, first.StepKey, "step", first.Signature); ok {
		t.Fatalf("already finished legacy step got a duplicate canonical row: %+v", marks)
	}
	canonicalSecond, ok := progressTestFind(marks, second.StepKey, "step", second.Signature)
	if !ok || canonicalSecond.Status != "finished" || canonicalSecond.StartedAt == nil ||
		!canonicalSecond.StartedAt.Equal(secondStarted) || canonicalSecond.FinishedAt == nil {
		t.Fatalf("legacy started bulk finish = %+v ok=%v", canonicalSecond, ok)
	}
	if oldSecond, ok := progressTestFind(marks, second.StepKey, "step", second.Signature+";runs_total=99"); !ok ||
		oldSecond.Status != "started" {
		t.Fatalf("legacy started row changed: %+v ok=%v", oldSecond, ok)
	}

	// Repeating is idempotent, keeps the revision and writes nothing.
	result, err = s.FinishStockSteps(ctx, userID, revision, jobID, decide)
	if err != nil {
		t.Fatalf("repeat legacy finish: %v", err)
	}
	if result.Changed || result.Finished != 0 || result.AlreadyFinished != 2 {
		t.Fatalf("repeat legacy result = %+v", result)
	}
	if got := progressTestQueueRevision(t, s, userID); got != revision {
		t.Fatalf("repeat changed revision: %d -> %d", revision, got)
	}
	if _, err := s.FinishStockSteps(ctx, userID, revision-1, jobID, decide); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale legacy finish error = %v", err)
	}

	// Reset a legacy-recognised step to a canonical shadow; bulk finish must
	// not revive the old quantity mark's timestamps.
	if err := s.SetStepState(ctx, userID, revision, jobID, first.StepKey, first.Signature, "reset"); err != nil {
		t.Fatalf("reset legacy step: %v", err)
	}
	revision = progressTestQueueRevision(t, s, userID)
	time.Sleep(2 * time.Millisecond)
	result, err = s.FinishStockSteps(ctx, userID, revision, jobID, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
		return []StepFinishCandidate{{StepKey: first.StepKey, Signature: first.Signature}}, nil
	})
	if err != nil {
		t.Fatalf("finish reset legacy step: %v", err)
	}
	if !result.Changed || result.Finished != 1 || result.AlreadyFinished != 0 {
		t.Fatalf("reset legacy finish result = %+v", result)
	}
	revision = progressTestQueueRevision(t, s, userID)
	marks = progressTestMarks(t, s, userID, jobID)
	canonicalFirst, ok := progressTestFind(marks, first.StepKey, "step", first.Signature)
	if !ok || canonicalFirst.Status != "finished" || canonicalFirst.StartedAt != nil ||
		canonicalFirst.FinishedAt == nil || !canonicalFirst.FinishedAt.After(finishedAt) {
		t.Fatalf("reset legacy bulk finish = %+v ok=%v", canonicalFirst, ok)
	}
	if oldFirst, ok = progressTestFind(marks, first.StepKey, "step", first.Signature+";runs_total=99"); !ok ||
		oldFirst.Status != "finished" || oldFirst.FinishedAt == nil || !oldFirst.FinishedAt.Equal(finishedAt) {
		t.Fatalf("bulk finish rewrote legacy history: %+v ok=%v", oldFirst, ok)
	}
}

func TestFinishStockStepsRejectsStaleRevisionAndOwnershipWithoutWrites(t *testing.T) {
	s, _, userID := newProgressTestStore(t)
	ctx := context.Background()
	jobID := createProgressFinishJob(t, s, userID)
	otherID, err := s.Create(ctx, userID, progressTestQueueRevision(t, s, userID), Definition{
		Name: "Other", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	layout := progressTestLayout(t, s, userID, jobID)
	line := StepProgressLines(layout.Lines)[0]
	revision := progressTestQueueRevision(t, s, userID)

	// A reorder advances the queue revision; a stale finish must conflict.
	if err := s.Reorder(ctx, userID, revision, []int64{otherID, jobID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishStockSteps(ctx, userID, revision, jobID, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
		return []StepFinishCandidate{{StepKey: line.StepKey, Signature: line.Signature}}, nil
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale finish error = %v, want ErrConflict", err)
	}
	if marks := progressTestMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("stale finish wrote marks: %+v", marks)
	}
	current := progressTestQueueRevision(t, s, userID)

	// A foreign/missing job ID is not found and changes nothing.
	if _, err := s.FinishStockSteps(ctx, userID, current, jobID+1000, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
		return []StepFinishCandidate{{StepKey: line.StepKey, Signature: line.Signature}}, nil
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing job error = %v, want ErrNotFound", err)
	}

	// A callback error rolls back without changing progress or revision.
	sentinel := fmt.Errorf("decision failed")
	if _, err := s.FinishStockSteps(ctx, userID, current, jobID, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
		return []StepFinishCandidate{{StepKey: line.StepKey, Signature: line.Signature}}, sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("callback error = %v, want sentinel", err)
	}
	if marks := progressTestMarks(t, s, userID, jobID); len(marks) != 0 {
		t.Fatalf("failed callback wrote marks: %+v", marks)
	}
	if got := progressTestQueueRevision(t, s, userID); got != current {
		t.Fatalf("failed callback changed revision: %d -> %d", current, got)
	}

	// Invalid candidate identities are rejected before writing anything.
	if _, err := s.FinishStockSteps(ctx, userID, current, jobID, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
		return []StepFinishCandidate{{StepKey: line.StepKey, Signature: ""}}, nil
	}); err == nil {
		t.Fatal("empty signature accepted")
	}
	if got := progressTestQueueRevision(t, s, userID); got != current {
		t.Fatalf("invalid candidate changed revision: %d -> %d", current, got)
	}
}

func TestFinishStockStepsRacingReorderAndRepeatAreSerialized(t *testing.T) {
	s, _, userID := newProgressTestStore(t)
	ctx := context.Background()
	jobID := createProgressFinishJob(t, s, userID)
	otherID, err := s.Create(ctx, userID, progressTestQueueRevision(t, s, userID), Definition{
		Name: "Other", Mode: "build_new",
		Targets: []Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	layout := progressTestLayout(t, s, userID, jobID)
	line := StepProgressLines(layout.Lines)[0]
	revision := progressTestQueueRevision(t, s, userID)

	var wg sync.WaitGroup
	finishErr := make(chan error, 1)
	reorderErr := make(chan error, 1)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := s.FinishStockSteps(ctx, userID, revision, jobID, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
			return []StepFinishCandidate{{StepKey: line.StepKey, Signature: line.Signature}}, nil
		})
		finishErr <- err
	}()
	go func() {
		defer wg.Done()
		reorderErr <- s.Reorder(ctx, userID, revision, []int64{otherID, jobID})
	}()
	wg.Wait()
	close(finishErr)
	close(reorderErr)
	fErr, rErr := <-finishErr, <-reorderErr
	if (fErr == nil) == (rErr == nil) {
		t.Fatalf("race expected exactly one success: finish=%v reorder=%v", fErr, rErr)
	}
	if fErr != nil && !errors.Is(fErr, ErrConflict) {
		t.Fatalf("finish race error = %v, want ErrConflict", fErr)
	}
	if rErr != nil && !errors.Is(rErr, ErrConflict) {
		t.Fatalf("reorder race error = %v, want ErrConflict", rErr)
	}
	// Exactly one queue revision advanced regardless of which operation won.
	if got := progressTestQueueRevision(t, s, userID); got != revision+1 {
		t.Fatalf("race revision = %d, want %d", got, revision+1)
	}

	// Two simultaneous repeats of the same finish at the same revision are
	// serialized: one changes progress and the other conflicts.
	current := progressTestQueueRevision(t, s, userID)
	// Use the second job's line so a fresh finish is required.
	otherLayout := progressTestLayout(t, s, userID, otherID)
	otherLine := StepProgressLines(otherLayout.Lines)[0]
	var secondWG sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		secondWG.Add(1)
		go func() {
			defer secondWG.Done()
			_, err := s.FinishStockSteps(ctx, userID, current, otherID, func(context.Context, pgx.Tx, []Job) ([]StepFinishCandidate, error) {
				return []StepFinishCandidate{{StepKey: otherLine.StepKey, Signature: otherLine.Signature}}, nil
			})
			results <- err
		}()
	}
	secondWG.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("simultaneous repeat error = %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("simultaneous repeats successes=%d conflicts=%d", successes, conflicts)
	}
}
