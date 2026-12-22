package pipeline

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func savedPlanJobIDs(jobs []Job) []int64 {
	ids := make([]int64, len(jobs))
	for i := range jobs {
		ids[i] = jobs[i].ID
	}
	return ids
}

func savedPlanRawPositions(t *testing.T, store *Store, userID int64) map[int64]int64 {
	t.Helper()
	rows, err := store.Pool.Query(context.Background(),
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

func createSavedPlanTestJob(t *testing.T, store *Store, userID int64, name string) int64 {
	t.Helper()
	ctx := context.Background()
	rev := planEditRevision(t, store, userID)
	id, err := store.CreateValidated(ctx, userID, rev, Definition{
		Name: name, Mode: "build_new",
		Targets: []Target{{
			ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1,
		}},
	})
	if err != nil {
		t.Fatalf("create job %q: %v", name, err)
	}
	return id
}

func TestSavedPlanListOrderMoveAndReorder(t *testing.T) {
	ctx := context.Background()
	store, _, owner := newPlanEditTestStore(t)
	jobA := createSavedPlanTestJob(t, store, owner, "Zulu")
	jobB := createSavedPlanTestJob(t, store, owner, "Alpha")
	jobC := createSavedPlanTestJob(t, store, owner, "Middle")
	initialPositions := savedPlanRawPositions(t, store, owner)
	rev := planEditRevision(t, store, owner)

	revBefore, jobs, err := store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if revBefore != rev || !slices.Equal(savedPlanJobIDs(jobs), []int64{jobA, jobB, jobC}) {
		t.Fatalf("initial queue = rev %d ids %v", revBefore, savedPlanJobIDs(jobs))
	}
	for _, job := range jobs {
		if job.Saved {
			t.Fatalf("initial job %d marked saved", job.ID)
		}
	}

	// Move the middle job out: queue keeps its order and the saved plan is
	// listed after it with its targets and stored position preserved.
	if err := store.SetJobQueued(ctx, owner, rev, jobB, false); err != nil {
		t.Fatalf("move middle job to plans: %v", err)
	}
	rev++
	nowRev, jobs, err := store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev || !slices.Equal(savedPlanJobIDs(jobs), []int64{jobA, jobC, jobB}) {
		t.Fatalf("after move out = rev %d ids %v", nowRev, savedPlanJobIDs(jobs))
	}
	if jobs[0].Saved || jobs[1].Saved || !jobs[2].Saved {
		t.Fatalf("saved flags after move out = %+v", []bool{jobs[0].Saved, jobs[1].Saved, jobs[2].Saved})
	}
	if len(jobs[2].Targets) != 1 || jobs[2].Targets[0].ProductID != 92001 ||
		jobs[2].Targets[0].RunsPerLine != 2 || jobs[2].Targets[0].Lines != 1 {
		t.Fatalf("moved job targets = %+v", jobs[2].Targets)
	}
	if got := savedPlanRawPositions(t, store, owner)[jobB]; got != initialPositions[jobB] {
		t.Fatalf("moving to plans changed position: %d -> %d", initialPositions[jobB], got)
	}

	// Saved plans remain fully editable through the normal queue-revision
	// write path and keep their saved state after reload.
	moved := jobs[2]
	movedTarget := moved.Targets[0]
	movedTarget.RunsPerLine = 3
	if err := store.UpdateValidated(ctx, owner, rev, jobB, Definition{
		Name: moved.Name, Note: "saved edit", Mode: moved.Mode, MaxDepth: moved.MaxDepth,
		Defaults: moved.Defaults, Targets: []Target{movedTarget},
	}); err != nil {
		t.Fatalf("edit saved plan: %v", err)
	}
	rev++
	nowRev, jobs, err = store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev || len(jobs) != 3 || !jobs[2].Saved || jobs[2].Name != "Alpha" ||
		jobs[2].Note != "saved edit" || len(jobs[2].Targets) != 1 || jobs[2].Targets[0].RunsPerLine != 3 {
		t.Fatalf("saved plan after edit = rev %d %+v", nowRev, jobs)
	}

	// Reorder only the remaining queued jobs.
	if err := store.Reorder(ctx, owner, rev, []int64{jobC, jobA}); err != nil {
		t.Fatalf("reorder remaining queue: %v", err)
	}
	rev++
	nowRev, jobs, err = store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev || !slices.Equal(savedPlanJobIDs(jobs), []int64{jobC, jobA, jobB}) {
		t.Fatalf("after reorder = rev %d ids %v", nowRev, savedPlanJobIDs(jobs))
	}
	if jobs[0].Saved || jobs[1].Saved || !jobs[2].Saved {
		t.Fatalf("saved flags after reorder = %+v", []bool{jobs[0].Saved, jobs[1].Saved, jobs[2].Saved})
	}

	// Moving back appends after the reordered queue.
	if err := store.SetJobQueued(ctx, owner, rev, jobB, true); err != nil {
		t.Fatalf("enqueue saved plan: %v", err)
	}
	rev++
	nowRev, jobs, err = store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev || !slices.Equal(savedPlanJobIDs(jobs), []int64{jobC, jobA, jobB}) {
		t.Fatalf("after enqueue = rev %d ids %v", nowRev, savedPlanJobIDs(jobs))
	}
	for _, job := range jobs {
		if job.Saved {
			t.Fatalf("re-enqueued job %d still marked saved", job.ID)
		}
	}
	positions := savedPlanRawPositions(t, store, owner)
	if positions[jobC] != 0 || positions[jobA] != 1 || positions[jobB] != 2 {
		t.Fatalf("positions after enqueue = %+v", positions)
	}

	// Saved plans are ordered by name, then ID, and an empty queue still
	// lists saved plans.
	if err := store.SetJobQueued(ctx, owner, rev, jobA, false); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := store.SetJobQueued(ctx, owner, rev, jobC, false); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := store.SetJobQueued(ctx, owner, rev, jobB, false); err != nil {
		t.Fatal(err)
	}
	rev++
	nowRev, jobs, err = store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev || !slices.Equal(savedPlanJobIDs(jobs), []int64{jobB, jobC, jobA}) {
		t.Fatalf("saved-only order = rev %d ids %v, want [%d %d %d]",
			nowRev, savedPlanJobIDs(jobs), jobB, jobC, jobA)
	}
	for _, job := range jobs {
		if !job.Saved {
			t.Fatalf("saved-only job %d not marked saved", job.ID)
		}
	}
	if err := store.SetJobQueued(ctx, owner, rev, jobB, true); err != nil {
		t.Fatalf("enqueue into empty queue: %v", err)
	}
	rev++
	nowRev, jobs, err = store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev || !slices.Equal(savedPlanJobIDs(jobs), []int64{jobB, jobC, jobA}) ||
		!slices.Equal([]bool{false, true, true}, savedPlanSavedFlags(jobs)) {
		t.Fatalf("empty-queue enqueue = rev %d ids %v flags %v", nowRev, savedPlanJobIDs(jobs), savedPlanSavedFlags(jobs))
	}
	if got := savedPlanRawPositions(t, store, owner)[jobB]; got != 0 {
		t.Fatalf("first queued job position = %d, want 0", got)
	}
	jobD := createSavedPlanTestJob(t, store, owner, "Delta")
	rev++
	nowRev, jobs, err = store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if nowRev != rev || !slices.Equal(savedPlanJobIDs(jobs), []int64{jobB, jobD, jobC, jobA}) ||
		!slices.Equal([]bool{false, false, true, true}, savedPlanSavedFlags(jobs)) {
		t.Fatalf("create after saved plans = rev %d ids %v flags %v",
			nowRev, savedPlanJobIDs(jobs), savedPlanSavedFlags(jobs))
	}
	if got := savedPlanRawPositions(t, store, owner)[jobD]; got != 1 {
		t.Fatalf("new queued job position = %d, want 1", got)
	}
}

func savedPlanSavedFlags(jobs []Job) []bool {
	out := make([]bool, len(jobs))
	for i, job := range jobs {
		out[i] = job.Saved
	}
	return out
}

func TestSavedPlanMoveAndReorderRejectStaleForeignAndSavedIDs(t *testing.T) {
	ctx := context.Background()
	store, pool, owner := newPlanEditTestStore(t)
	jobA := createSavedPlanTestJob(t, store, owner, "A")
	jobB := createSavedPlanTestJob(t, store, owner, "B")
	jobC := createSavedPlanTestJob(t, store, owner, "C")

	var otherUser int64
	if err := pool.QueryRow(ctx, `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&otherUser); err != nil {
		t.Fatal(err)
	}
	foreign := createSavedPlanTestJob(t, store, otherUser, "Foreign")
	rev := planEditRevision(t, store, owner)

	// Stale moves fail without changing state or advancing the revision.
	if err := store.SetJobQueued(ctx, owner, rev-1, jobA, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale move = %v, want ErrConflict", err)
	}
	if got := planEditRevision(t, store, owner); got != rev {
		t.Fatalf("stale move changed revision: %d -> %d", rev, got)
	}
	// Foreign and missing jobs are not available, and do not touch the
	// foreign job or the caller's revision.
	if err := store.SetJobQueued(ctx, owner, rev, foreign, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign move = %v, want ErrNotFound", err)
	}
	if err := store.SetJobQueued(ctx, owner, rev, 1<<60, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing move = %v, want ErrNotFound", err)
	}
	if got := planEditRevision(t, store, owner); got != rev {
		t.Fatalf("rejected move changed revision: %d -> %d", rev, got)
	}
	_, foreignJobs, err := store.List(ctx, otherUser)
	if err != nil || len(foreignJobs) != 1 || foreignJobs[0].Saved {
		t.Fatalf("foreign job changed: %+v %v", foreignJobs, err)
	}

	// Move B out, then verify no reorder request can include it or touch
	// anything else partially.
	if err := store.SetJobQueued(ctx, owner, rev, jobB, false); err != nil {
		t.Fatal(err)
	}
	rev++
	positions := savedPlanRawPositions(t, store, owner)

	reorderAttempts := []struct {
		name string
		rev  int64
		ids  []int64
		want error
	}{
		{"saved ID included", rev, []int64{jobA, jobB, jobC}, ErrConflict},
		{"foreign ID included", rev, []int64{jobA, jobC, foreign}, ErrConflict},
		{"missing queued ID", rev, []int64{jobA}, ErrConflict},
		{"empty set", rev, nil, ErrConflict},
		{"duplicate queued ID", rev, []int64{jobA, jobA}, ErrConflict},
		{"stale revision", rev - 1, []int64{jobC, jobA}, ErrConflict},
	}
	for _, tc := range reorderAttempts {
		if err := store.Reorder(ctx, owner, tc.rev, tc.ids); !errors.Is(err, tc.want) {
			t.Fatalf("%s: reorder = %v, want %v", tc.name, err, tc.want)
		}
		if got := planEditRevision(t, store, owner); got != rev {
			t.Fatalf("%s: rejected reorder changed revision: %d -> %d", tc.name, rev, got)
		}
		after := savedPlanRawPositions(t, store, owner)
		for id, position := range positions {
			if after[id] != position {
				t.Fatalf("%s: rejected reorder partially wrote positions: %v -> %v", tc.name, positions, after)
			}
		}
		_, jobs, err := store.List(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(savedPlanJobIDs(jobs), []int64{jobA, jobC, jobB}) {
			t.Fatalf("%s: rejected reorder changed order: %v", tc.name, savedPlanJobIDs(jobs))
		}
	}

	// A valid reorder advances the revision; stale stock and move actions
	// using the old revision are rejected.
	if err := store.Reorder(ctx, owner, rev, []int64{jobC, jobA}); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := store.SetJobQueued(ctx, owner, rev-1, jobB, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale enqueue = %v, want ErrConflict", err)
	}
	if err := store.SetProductSite(ctx, owner, rev-1, jobA, 92001, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale stock/site action = %v, want ErrConflict", err)
	}
	if err := store.SetJobNote(ctx, owner, rev-1, jobA, "stale note"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale note = %v, want ErrConflict", err)
	}
	if got := planEditRevision(t, store, owner); got != rev {
		t.Fatalf("stale actions changed revision: %d -> %d", rev, got)
	}
	_, jobs, err := store.List(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(savedPlanJobIDs(jobs), []int64{jobC, jobA, jobB}) || !jobs[2].Saved {
		t.Fatalf("after stale actions = %v saved=%v", savedPlanJobIDs(jobs), jobs[2].Saved)
	}
}
