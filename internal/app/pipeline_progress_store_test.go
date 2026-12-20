package app

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

func seedPipelinePlanSDE(t *testing.T, app *Application) {
	t.Helper()
	ctx := context.Background()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (91001,'Root blueprint',1),(92001,'Root product',1),(93001,'Root material',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91001,92001,2,60,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91001,93001,4)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
}

func pipelineQueueRevision(t *testing.T, s pipeline.Store, userID int64) int64 {
	t.Helper()
	revision, _, err := s.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return revision
}

func readPipelineProgress(t *testing.T, app *Application, userID int64) map[int64][]pipeline.Progress {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	progress, err := pipeline.ReadProgress(ctx, tx, userID)
	if err != nil {
		t.Fatal(err)
	}
	return progress
}

func buildPipelineLayout(t *testing.T, app *Application, userID, jobID int64) pipeline.Layout {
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

func findProgress(marks []pipeline.Progress, stepKey, lineKey, signature string) (pipeline.Progress, bool) {
	for _, mark := range marks {
		if mark.StepKey == stepKey && mark.LineKey == lineKey && mark.Signature == signature {
			return mark, true
		}
	}
	return pipeline.Progress{}, false
}

// stepProgressLinesForLayout checks the corrected per-step progress contract:
// one aggregate GrossLine per StepKey with LineKey "step", stable signature and
// quantities summed over every gross line that belongs to the step.
func stepProgressLinesForLayout(t *testing.T, layout pipeline.Layout) []pipeline.GrossLine {
	t.Helper()
	lines := pipeline.StepProgressLines(layout.Lines)
	type totals struct{ runs, output, seconds int64 }
	byStep := make(map[string]totals, len(layout.Steps))
	for _, line := range layout.Lines {
		sum := byStep[line.StepKey]
		sum.runs += line.Runs
		sum.output += line.Output
		sum.seconds += line.Seconds
		byStep[line.StepKey] = sum
	}
	if len(lines) != len(byStep) || len(layout.Steps) != len(byStep) {
		t.Fatalf("step progress lines=%d steps=%d gross step keys=%d: %+v", len(lines), len(layout.Steps), len(byStep), lines)
	}
	steps := make(map[string]pipeline.Step, len(layout.Steps))
	for _, step := range layout.Steps {
		steps[step.Key] = step
	}
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		if line.StepKey == "" || line.LineKey != "step" || line.Signature == "" {
			t.Fatalf("step progress line identity = %+v", line)
		}
		if seen[line.StepKey] {
			t.Fatalf("duplicate step progress line for %q: %+v", line.StepKey, lines)
		}
		seen[line.StepKey] = true
		sum, ok := byStep[line.StepKey]
		step, stepOK := steps[line.StepKey]
		if !ok || !stepOK {
			t.Fatalf("step progress line has unknown step %q: %+v", line.StepKey, line)
		}
		if line.Runs != sum.runs || line.Output != sum.output || line.Seconds != sum.seconds ||
			line.Runs != step.Runs || line.Output != step.Output || line.Seconds != step.Seconds {
			t.Fatalf("step progress line %q totals = %+v, gross=%+v step=%+v", line.StepKey, line, sum, step)
		}
		if line.ProductID != step.ProductID || line.TargetID != step.TargetID {
			t.Fatalf("step progress line %q identity = %+v, step=%+v", line.StepKey, line, step)
		}
	}
	return lines
}

func TestPipelineTargetIDsPreserveOwnershipAndOrder(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	d := pipeline.Definition{Name: "First", Mode: "build_new", Targets: []pipeline.Target{
		{ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 3, Lines: 4},
		{ProductID: 5, RecipeKind: "planetary", RecipeID: 6, RunsPerLine: 1, Lines: 1},
	}}
	jobID, err := s.Create(ctx, owner.ID, 1, d)
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := s.List(ctx, owner.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 2 {
		t.Fatalf("created targets: %+v %v", jobs, err)
	}
	first, second := jobs[0].Targets[0].ID, jobs[0].Targets[1].ID
	if first == 0 || second == 0 || first == second {
		t.Fatalf("target IDs were not assigned: %+v", jobs[0].Targets)
	}
	// ListJobs and ReadProgress share the page handler's read snapshot.
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	revision, snapshotJobs, err := pipeline.ListJobs(ctx, tx, owner.ID)
	if err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	if _, err := pipeline.ReadProgress(ctx, tx, owner.ID); err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if revision != 2 || len(snapshotJobs) != 1 || snapshotJobs[0].Targets[0].ID != first ||
		snapshotJobs[0].Targets[1].ID != second {
		t.Fatalf("ListJobs snapshot did not keep target IDs: %d %+v", revision, snapshotJobs)
	}

	updated := pipeline.Definition{Name: "Edited", Mode: "stock_target", Targets: []pipeline.Target{
		{ID: second, ProductID: 5, RecipeKind: "planetary", RecipeID: 6, RunsPerLine: 2, Lines: 1},
		{ID: first, ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 5, Lines: 4},
		{ProductID: 7, RecipeKind: "blueprint", RecipeID: 8, RunsPerLine: 1, Lines: 1},
	}}
	if err := s.Update(ctx, owner.ID, 2, jobID, updated); err != nil {
		t.Fatal(err)
	}
	_, jobs, err = s.List(ctx, owner.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 3 {
		t.Fatalf("updated targets: %+v %v", jobs, err)
	}
	targets := jobs[0].Targets
	if targets[0].ID != second || targets[1].ID != first || targets[0].RunsPerLine != 2 || targets[1].RunsPerLine != 5 ||
		targets[2].ID == 0 || targets[2].ID == first || targets[2].ID == second || targets[2].ProductID != 7 {
		t.Fatalf("target IDs/order/fields not preserved: %+v", targets)
	}
	newID := targets[2].ID

	foreignJob, err := s.Create(ctx, other.ID, 1, d)
	if err != nil {
		t.Fatal(err)
	}
	_ = foreignJob
	_, foreignJobs, err := s.List(ctx, other.ID)
	if err != nil || len(foreignJobs) != 1 || len(foreignJobs[0].Targets) != 2 {
		t.Fatalf("foreign job: %+v %v", foreignJobs, err)
	}
	foreignID := foreignJobs[0].Targets[0].ID
	before := pipelineQueueRevision(t, s, owner.ID)
	foreign := pipeline.Definition{Name: "Stolen", Mode: "build_new", Targets: []pipeline.Target{
		{ID: foreignID, ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 1, Lines: 1},
	}}
	if err := s.Update(ctx, owner.ID, before, jobID, foreign); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("foreign target ID: %v", err)
	}
	duplicate := pipeline.Definition{Name: "Duplicate", Mode: "build_new", Targets: []pipeline.Target{
		{ID: first, ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 1, Lines: 1},
		{ID: first, ProductID: 5, RecipeKind: "planetary", RecipeID: 6, RunsPerLine: 1, Lines: 1},
	}}
	if err := s.Update(ctx, owner.ID, before, jobID, duplicate); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("duplicate target ID: %v", err)
	}
	if after := pipelineQueueRevision(t, s, owner.ID); after != before {
		t.Fatalf("rejected target edits changed revision: %d -> %d", before, after)
	}
	_, jobs, err = s.List(ctx, owner.ID)
	if err != nil || jobs[0].Name != "Edited" || len(jobs[0].Targets) != 3 ||
		jobs[0].Targets[2].ID != newID {
		t.Fatalf("rejected edits changed stored job: %+v %v", jobs, err)
	}

	// Callers that do not supply IDs still replace all targets with new rows.
	noIDs := pipeline.Definition{Name: "No IDs", Mode: "build_new", Targets: []pipeline.Target{
		{ProductID: 11, RecipeKind: "blueprint", RecipeID: 12, RunsPerLine: 1, Lines: 1},
	}}
	if err := s.Update(ctx, owner.ID, before, jobID, noIDs); err != nil {
		t.Fatal(err)
	}
	_, jobs, err = s.List(ctx, owner.ID)
	if err != nil || len(jobs[0].Targets) != 1 || jobs[0].Targets[0].ID == 0 ||
		jobs[0].Targets[0].ID == newID || jobs[0].Targets[0].ProductID != 11 {
		t.Fatalf("no-ID update was not replaced: %+v %v", jobs, err)
	}
	if _, err := s.Create(ctx, owner.ID, pipelineQueueRevision(t, s, owner.ID), pipeline.Definition{
		Name: "Too many lines", Mode: "build_new", Targets: []pipeline.Target{
			{ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 1, Lines: int64(pipeline.MaxGrossLines) + 1},
		},
	}); err == nil {
		t.Fatal("target lines beyond MaxGrossLines accepted")
	}
}

func TestPipelineProgressActionsIsolationEditAndMerge(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelinePlanSDE(t, app)
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	definition := pipeline.Definition{Name: "Progress", Mode: "build_new", Targets: []pipeline.Target{
		{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 2},
	}}
	jobID, err := s.CreateValidated(ctx, owner.ID, 1, definition)
	if err != nil {
		t.Fatal(err)
	}
	layout := buildPipelineLayout(t, app, owner.ID, jobID)
	if len(layout.Lines) != 2 {
		t.Fatalf("gross layout lines = %d, want 2: %+v", len(layout.Lines), layout.Lines)
	}
	stepLines := stepProgressLinesForLayout(t, layout)
	if len(stepLines) != 1 {
		t.Fatalf("step progress lines = %d, want 1: %+v", len(stepLines), stepLines)
	}
	step := stepLines[0]
	legacyLine := layout.Lines[0]
	rev := pipelineQueueRevision(t, s, owner.ID)
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey, step.Signature, "start"); err != nil {
		t.Fatal(err)
	}
	rev++
	mark, ok := findProgress(readPipelineProgress(t, app, owner.ID)[jobID], step.StepKey, "step", step.Signature)
	if !ok || mark.Status != "started" || mark.StartedAt == nil || mark.FinishedAt != nil || mark.Note != "" {
		t.Fatalf("start state: %+v", mark)
	}
	startedAt := *mark.StartedAt
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey, step.Signature, "finish"); err != nil {
		t.Fatal(err)
	}
	rev++
	mark, _ = findProgress(readPipelineProgress(t, app, owner.ID)[jobID], step.StepKey, "step", step.Signature)
	if mark.Status != "finished" || mark.StartedAt == nil || !mark.StartedAt.Equal(startedAt) ||
		mark.FinishedAt == nil || mark.Note != "" {
		t.Fatalf("finish state did not preserve start: %+v", mark)
	}
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey, step.Signature, "start"); err != nil {
		t.Fatal(err)
	}
	rev++
	mark, _ = findProgress(readPipelineProgress(t, app, owner.ID)[jobID], step.StepKey, "step", step.Signature)
	if mark.Status != "started" || mark.StartedAt == nil || !mark.StartedAt.Equal(startedAt) ||
		mark.FinishedAt != nil || mark.Note != "" {
		t.Fatalf("restart state: %+v", mark)
	}
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey, step.Signature, "reset"); err != nil {
		t.Fatal(err)
	}
	rev++
	if _, ok := findProgress(readPipelineProgress(t, app, owner.ID)[jobID], step.StepKey, "step", step.Signature); ok {
		t.Fatalf("reset left an empty step mark: %+v", readPipelineProgress(t, app, owner.ID)[jobID])
	}

	// Historical per-line notes stay readable for review and are not replaced
	// by step marks. SetLineState is kept only for these history fixtures.
	legacyNote := "Historical line note"
	if err := s.SetLineState(ctx, owner.ID, rev, jobID, legacyLine.StepKey, legacyLine.LineKey, legacyLine.Signature, "note", legacyNote); err != nil {
		t.Fatal(err)
	}
	rev++
	mark, ok = findProgress(readPipelineProgress(t, app, owner.ID)[jobID], legacyLine.StepKey, legacyLine.LineKey, legacyLine.Signature)
	if !ok || mark.Status != "not_started" || mark.Note != legacyNote || mark.StartedAt != nil || mark.FinishedAt != nil {
		t.Fatalf("legacy history note: %+v", mark)
	}
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey, step.Signature, "start"); err != nil {
		t.Fatal(err)
	}
	rev++
	marks := readPipelineProgress(t, app, owner.ID)[jobID]
	if len(marks) != 2 {
		t.Fatalf("history note and step mark = %+v, want 2 rows", marks)
	}
	if mark, ok := findProgress(marks, step.StepKey, "step", step.Signature); !ok || mark.Status != "started" {
		t.Fatalf("step mark = %+v", mark)
	}
	if mark, ok := findProgress(marks, legacyLine.StepKey, legacyLine.LineKey, legacyLine.Signature); !ok || mark.Note != legacyNote {
		t.Fatalf("history note was overwritten: %+v", mark)
	}

	// Foreign ownership, stale revisions and non-current steps do not write.
	otherRev := pipelineQueueRevision(t, s, other.ID)
	if err := s.SetStepState(ctx, other.ID, otherRev, jobID, step.StepKey, step.Signature, "start"); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign job state: %v", err)
	}
	if marks := readPipelineProgress(t, app, other.ID); len(marks) != 0 {
		t.Fatalf("foreign progress leaked: %+v", marks)
	}
	if err := s.SetStepState(ctx, owner.ID, rev-1, jobID, step.StepKey, step.Signature, "start"); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey, "obsolete", "start"); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("obsolete signature: %v", err)
	}
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey+":missing", step.Signature, "start"); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("missing step: %v", err)
	}
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, step.StepKey, step.Signature, "invalid"); err == nil {
		t.Fatal("invalid action accepted")
	}
	if err := s.SetStepState(ctx, owner.ID, rev, math.MaxInt64, step.StepKey, step.Signature, "start"); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("missing job state: %v", err)
	}
	if after := pipelineQueueRevision(t, s, owner.ID); after != rev {
		t.Fatalf("rejected actions changed revision: %d -> %d", rev, after)
	}

	// A re-split that keeps the total run count keeps the aggregate step
	// signature and its mark, while the gross layout expands to the new split.
	_, jobs, err := s.List(ctx, owner.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("load job before split edit: %+v %v", jobs, err)
	}
	splitEdit := jobs[0].Definition
	splitEdit.Name = "Progress split edited"
	splitEdit.Targets[0].RunsPerLine = 1
	splitEdit.Targets[0].Lines = 4
	if err := s.UpdateValidated(ctx, owner.ID, rev, jobID, splitEdit); err != nil {
		t.Fatal(err)
	}
	rev++
	splitLayout := buildPipelineLayout(t, app, owner.ID, jobID)
	splitStepLines := stepProgressLinesForLayout(t, splitLayout)
	if len(splitLayout.Lines) != 4 || len(splitStepLines) != 1 {
		t.Fatalf("split edit layout lines=%d step lines=%+v, want 4 lines and 1 step", len(splitLayout.Lines), splitStepLines)
	}
	if splitStepLines[0].StepKey != step.StepKey || splitStepLines[0].Signature != step.Signature {
		t.Fatalf("re-split changed step identity: %+v, want key %q signature %q", splitStepLines[0], step.StepKey, step.Signature)
	}
	if splitStepLines[0].Runs != step.Runs || splitStepLines[0].Output != step.Output || splitStepLines[0].Seconds != step.Seconds {
		t.Fatalf("re-split changed step totals: old=%+v new=%+v", step, splitStepLines[0])
	}
	if mark, ok := findProgress(readPipelineProgress(t, app, owner.ID)[jobID], step.StepKey, "step", step.Signature); !ok || mark.Status != "started" {
		t.Fatalf("re-split lost the step mark: %+v", mark)
	}

	// A real definition change retains the old step signature for review and
	// lets the replacement step record its own state without overwriting it.
	_, jobs, err = s.List(ctx, owner.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("load job before definition edit: %+v %v", jobs, err)
	}
	edited := jobs[0].Definition
	edited.Name = "Progress definition edited"
	me := int32(10)
	edited.Targets[0].MaterialEfficiency = &me
	if err := s.UpdateValidated(ctx, owner.ID, rev, jobID, edited); err != nil {
		t.Fatal(err)
	}
	rev++
	oldMarks := readPipelineProgress(t, app, owner.ID)[jobID]
	if len(oldMarks) != 2 {
		t.Fatalf("old progress marks were not retained: %+v", oldMarks)
	}
	newLayout := buildPipelineLayout(t, app, owner.ID, jobID)
	newStepLines := stepProgressLinesForLayout(t, newLayout)
	if len(newStepLines) != 1 || newStepLines[0].Signature == step.Signature {
		t.Fatalf("edited layout did not change step signature: %+v (old %q)", newStepLines, step.Signature)
	}
	newStep := newStepLines[0]
	if err := s.SetStepState(ctx, owner.ID, rev, jobID, newStep.StepKey, newStep.Signature, "start"); err != nil {
		t.Fatal(err)
	}
	rev++
	marks = readPipelineProgress(t, app, owner.ID)[jobID]
	if len(marks) != 3 {
		t.Fatalf("edited progress rows = %d, want 3: %+v", len(marks), marks)
	}
	if old, ok := findProgress(marks, step.StepKey, "step", step.Signature); !ok || old.Status != "started" {
		t.Fatalf("obsolete step signature was overwritten: %+v", marks)
	}
	if newMark, ok := findProgress(marks, newStep.StepKey, "step", newStep.Signature); !ok || newMark.Status != "started" {
		t.Fatalf("new step signature mark: %+v", newMark)
	}
	if legacy, ok := findProgress(marks, legacyLine.StepKey, legacyLine.LineKey, legacyLine.Signature); !ok || legacy.Note != legacyNote {
		t.Fatalf("historical note lost after definition edit: %+v", marks)
	}

	// Merging accounts moves jobs and their progress under the kept owner.
	sourceJob, err := s.CreateValidated(ctx, other.ID, pipelineQueueRevision(t, s, other.ID), definition)
	if err != nil {
		t.Fatal(err)
	}
	otherRev = pipelineQueueRevision(t, s, other.ID)
	sourceLayout := buildPipelineLayout(t, app, other.ID, sourceJob)
	sourceStep := stepProgressLinesForLayout(t, sourceLayout)[0]
	if err := s.SetStepState(ctx, other.ID, otherRev, sourceJob, sourceStep.StepKey, sourceStep.Signature, "start"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.mergeAccounts(ctx, other.ID, owner.ID); err != nil {
		t.Fatal(err)
	}
	merged := readPipelineProgress(t, app, owner.ID)
	if len(merged[sourceJob]) != 1 || merged[sourceJob][0].Signature != sourceStep.Signature ||
		merged[sourceJob][0].Status != "started" {
		t.Fatalf("merged progress missing: %+v", merged)
	}
	if sourceMarks := readPipelineProgress(t, app, other.ID); len(sourceMarks) != 0 {
		t.Fatalf("source account still reads merged progress: %+v", sourceMarks)
	}
	mergedJobsRev := pipelineQueueRevision(t, s, owner.ID)
	sourceRev := pipelineQueueRevision(t, s, other.ID)
	if err := s.SetStepState(ctx, other.ID, sourceRev, sourceJob, sourceStep.StepKey, sourceStep.Signature, "finish"); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("source account mutated merged progress: %v", err)
	}
	if err := s.SetStepState(ctx, owner.ID, mergedJobsRev, sourceJob, sourceStep.StepKey, sourceStep.Signature, "finish"); err != nil {
		t.Fatal(err)
	}
	mark, ok = findProgress(readPipelineProgress(t, app, owner.ID)[sourceJob], sourceStep.StepKey, "step", sourceStep.Signature)
	if !ok || mark.Status != "finished" || mark.StartedAt == nil || mark.FinishedAt == nil ||
		mark.FinishedAt.Before(*mark.StartedAt) {
		t.Fatalf("merged step after finish: %+v", mark)
	}
}

func TestPipelineEmptyUnstartedProgressRowsAreNotKeptForReview(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelinePlanSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	jobID, err := s.CreateValidated(ctx, user.ID, 1, pipeline.Definition{Name: "Empty rows", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	layout := buildPipelineLayout(t, app, user.ID, jobID)
	step := stepProgressLinesForLayout(t, layout)[0]
	legacyLine := layout.Lines[0]
	rev := pipelineQueueRevision(t, s, user.ID)
	countRows := func() int {
		t.Helper()
		var count int
		if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	markForStep := func() (pipeline.Progress, bool) {
		t.Helper()
		return findProgress(readPipelineProgress(t, app, user.ID)[jobID], step.StepKey, "step", step.Signature)
	}
	markForLegacy := func() (pipeline.Progress, bool) {
		t.Helper()
		return findProgress(readPipelineProgress(t, app, user.ID)[jobID], legacyLine.StepKey, legacyLine.LineKey, legacyLine.Signature)
	}

	if err := s.SetStepState(ctx, user.ID, rev, jobID, step.StepKey, step.Signature, "start"); err != nil {
		t.Fatal(err)
	}
	rev++
	if err := s.SetStepState(ctx, user.ID, rev, jobID, step.StepKey, step.Signature, "reset"); err != nil {
		t.Fatal(err)
	}
	rev++
	if _, ok := markForStep(); ok || countRows() != 0 {
		t.Fatalf("reset with no note left a row: marks %+v rows %d", readPipelineProgress(t, app, user.ID)[jobID], countRows())
	}
	// Legacy note history fixture: clearing the last note still removes the row.
	if err := s.SetLineState(ctx, user.ID, rev, jobID, legacyLine.StepKey, legacyLine.LineKey, legacyLine.Signature, "note", "Temporary"); err != nil {
		t.Fatal(err)
	}
	rev++
	if mark, ok := markForLegacy(); !ok || mark.Status != "not_started" || mark.Note != "Temporary" {
		t.Fatalf("temporary note row: %+v", mark)
	}
	if err := s.SetLineState(ctx, user.ID, rev, jobID, legacyLine.StepKey, legacyLine.LineKey, legacyLine.Signature, "note", ""); err != nil {
		t.Fatal(err)
	}
	rev++
	if _, ok := markForLegacy(); ok || countRows() != 0 {
		t.Fatalf("clearing the last note left a row: marks %+v rows %d", readPipelineProgress(t, app, user.ID)[jobID], countRows())
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("load job for edit: %+v %v", jobs, err)
	}
	edited := jobs[0].Definition
	me := int32(10)
	edited.Targets[0].MaterialEfficiency = &me
	if err := s.UpdateValidated(ctx, user.ID, rev, jobID, edited); err != nil {
		t.Fatal(err)
	}
	newStep := stepProgressLinesForLayout(t, buildPipelineLayout(t, app, user.ID, jobID))[0]
	if newStep.Signature == step.Signature {
		t.Fatal("definition edit did not change step signature")
	}
	if marks := readPipelineProgress(t, app, user.ID)[jobID]; len(marks) != 0 {
		t.Fatalf("empty state became an obsolete mark after edit: %+v", marks)
	}
}

func TestPipelineValidatedWritesRollbackInvalidLayout(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelinePlanSDE(t, app)
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	bad := pipeline.Definition{Name: "Bad", Mode: "build_new", Targets: []pipeline.Target{
		{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 99999, RunsPerLine: 1, Lines: 1},
	}}
	if _, err := s.CreateValidated(ctx, user.ID, 1, bad); err == nil {
		t.Fatal("validated create accepted missing recipe")
	}
	if revision, jobs, err := s.List(ctx, user.ID); err != nil || revision != 1 || len(jobs) != 0 {
		t.Fatalf("failed validated create wrote data: %d %+v %v", revision, jobs, err)
	}
	jobID, err := s.Create(ctx, user.ID, 1, bad)
	if err != nil {
		t.Fatalf("unchecked Create no longer works for low-level callers: %v", err)
	}
	_, jobs, err := s.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("load unchecked job: %+v %v", jobs, err)
	}
	targetID := jobs[0].Targets[0].ID
	good := pipeline.Definition{Name: "Good", Mode: "build_new", Targets: []pipeline.Target{
		{ID: targetID, ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1},
	}}
	if err := s.UpdateValidated(ctx, user.ID, 2, jobID, good); err != nil {
		t.Fatal(err)
	}
	if revision, jobs, err := s.List(ctx, user.ID); err != nil || revision != 3 || len(jobs) != 1 ||
		jobs[0].Name != "Good" || jobs[0].Revision != 2 || jobs[0].Targets[0].ID != targetID ||
		jobs[0].Targets[0].RecipeID != 91001 {
		t.Fatalf("validated update: %d %+v %v", revision, jobs, err)
	}
	invalid := pipeline.Definition{Name: "Changed", Mode: "build_new", Targets: []pipeline.Target{
		{ID: targetID, ProductID: 92001, RecipeKind: "blueprint", RecipeID: 99999, RunsPerLine: 5, Lines: 1},
	}}
	if err := s.UpdateValidated(ctx, user.ID, 3, jobID, invalid); err == nil {
		t.Fatal("validated update accepted missing recipe")
	}
	if revision, jobs, err := s.List(ctx, user.ID); err != nil || revision != 3 || jobs[0].Name != "Good" ||
		jobs[0].Revision != 2 || jobs[0].Targets[0].RecipeID != 91001 || jobs[0].Targets[0].RunsPerLine != 2 {
		t.Fatalf("failed validated update was not rolled back: %d %+v %v", revision, jobs, err)
	}
	overflow := pipeline.Definition{Name: "Overflow", Mode: "build_new", Targets: []pipeline.Target{
		{ID: targetID, ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: math.MaxInt64, Lines: 1},
	}}
	if err := s.UpdateValidated(ctx, user.ID, 3, jobID, overflow); err == nil {
		t.Fatal("validated update accepted quantity overflow")
	}
	if revision, jobs, err := s.List(ctx, user.ID); err != nil || revision != 3 || jobs[0].Name != "Good" ||
		jobs[0].Revision != 2 || jobs[0].Targets[0].RunsPerLine != 2 {
		t.Fatalf("overflow update was not rolled back: %d %+v %v", revision, jobs, err)
	}
	tooMany := pipeline.Definition{Name: "Too many", Mode: "build_new", Targets: []pipeline.Target{
		{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: int64(pipeline.MaxGrossLines) + 1},
	}}
	if _, err := s.CreateValidated(ctx, user.ID, 3, tooMany); err == nil {
		t.Fatal("validated create accepted too many lines")
	}
	if revision, jobs, err := s.List(ctx, user.ID); err != nil || revision != 3 || len(jobs) != 1 {
		t.Fatalf("line-limit create changed queue: %d %+v %v", revision, jobs, err)
	}
}
