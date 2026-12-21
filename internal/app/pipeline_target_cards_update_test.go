package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"evesynapse/internal/app/pipelines"
	"evesynapse/internal/pipeline"
)

func seedTargetCardUpdateSDE(t *testing.T, app *Application) {
	t.Helper()
	_, err := app.pool.Exec(context.Background(), `
		INSERT INTO sde_groups(group_id,name,category_id) VALUES (1304,'Decryptors',1) ON CONFLICT DO NOTHING;
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (34201,'Accelerant Decryptor',1304,1) ON CONFLICT DO NOTHING;
		INSERT INTO sde_attribute_types(attribute_id,name,default_value) VALUES
		 (1112,'inventionProbabilityMultiplier',0),(1113,'inventionMEModifier',0),
		 (1114,'inventionTEModifier',0),(1124,'inventionRunsModifier',0)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES
		 (34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,1)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		 VALUES (691,11401,1,0.3)`)
	if err != nil {
		t.Fatalf("seed target card update SDE: %v", err)
	}
}

type targetCardUpdateProgress struct {
	JobID, StepKey, LineKey, Signature, Status, Note string
}

func targetCardUpdateProgressRows(t *testing.T, app *Application, userID int64) []targetCardUpdateProgress {
	t.Helper()
	rows, err := app.pool.Query(context.Background(), `SELECT p.job_id::text,p.step_key,p.line_key,p.definition_signature,p.status,p.note
		FROM pipeline_line_progress p JOIN pipeline_jobs j ON j.id=p.job_id
		WHERE j.user_id=$1 ORDER BY p.job_id,p.step_key,p.line_key,p.definition_signature`, userID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []targetCardUpdateProgress
	for rows.Next() {
		var row targetCardUpdateProgress
		if err := rows.Scan(&row.JobID, &row.StepKey, &row.LineKey, &row.Signature, &row.Status, &row.Note); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func targetCardUpdateLayoutStep(t *testing.T, store pipeline.Store, userID, jobID, targetID int64) (pipeline.Layout, pipeline.Step) {
	t.Helper()
	ctx := context.Background()
	tx, err := store.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := store.BuildJobLayout(ctx, tx, userID, jobID)
	if err != nil {
		t.Fatalf("build layout: %v", err)
	}
	for _, step := range layout.Steps {
		if step.Root && step.TargetID == targetID {
			return layout, step
		}
	}
	t.Fatalf("root step for target %d missing: %+v", targetID, layout.Steps)
	return pipeline.Layout{}, pipeline.Step{}
}

func targetCardUpdateRootRuns(layout pipeline.Layout, step pipeline.Step) []int64 {
	var runs []int64
	for _, line := range layout.Lines {
		if line.StepKey == step.Key && line.LineKey != "step" {
			runs = append(runs, line.Runs)
		}
	}
	return runs
}

func TestTargetCardsUpdateFormInventedEfficiencySiteDecryptorAndRemainder(t *testing.T) {
	app, transport, ownerID, _ := step4SitesSetup(t)
	seedTargetCardUpdateSDE(t, app)
	ctx := context.Background()
	siteA := step4SitesRaitaru(t, app, ownerID, "Alpha Raitaru", 37154)
	siteB := step4SitesRaitaru(t, app, ownerID, "Beta Raitaru", 43855)
	store := pipeline.Store{Pool: app.pool, ResolveSite: pipelines.ResolveSite}

	jobID, err := store.CreateValidated(ctx, ownerID, 1, pipeline.Definition{
		Name: "Update invented", Note: "Keep this job note", Mode: "build_new",
		Targets: []pipeline.Target{{
			ProductID: 11400, RecipeKind: "blueprint", RecipeID: 11401,
			RunsPerLine: 5, Lines: 3, RemainderRuns: 2,
		}},
	})
	if err != nil {
		t.Fatalf("create invented job: %v", err)
	}
	revision, jobs, err := store.List(ctx, ownerID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("list created job: %+v %v", jobs, err)
	}
	targetID := jobs[0].Targets[0].ID

	otherJobID, err := store.CreateValidated(ctx, ownerID, revision, pipeline.Definition{
		Name: "Other job", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 587, RecipeKind: "blueprint", RecipeID: 691, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatalf("create other job: %v", err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note,started_at,updated_at)
		VALUES($1,$2,'step','sig-current','started','manual target progress',now(),now()),
		      ($3,'intermediate:93001:blueprint:93101','step','sig-other','finished','other job progress',now(),now())`,
		jobID, fmt.Sprintf("target:%d", targetID), otherJobID); err != nil {
		t.Fatalf("seed manual progress: %v", err)
	}
	beforeProgress := targetCardUpdateProgressRows(t, app, ownerID)
	beforeRevision, beforeJobs, err := store.List(ctx, ownerID)
	if err != nil || len(beforeJobs) != 2 || beforeJobs[0].ID != jobID || beforeJobs[1].ID != otherJobID {
		t.Fatalf("queue before edit = rev %d jobs %+v err %v", beforeRevision, beforeJobs, err)
	}
	otherBefore := beforeJobs[1]
	layout, step := targetCardUpdateLayoutStep(t, store, ownerID, jobID, targetID)
	if step.ME != 2 || step.TE != 4 || step.DecryptorID != 0 || !reflect.DeepEqual(targetCardUpdateRootRuns(layout, step), []int64{5, 5, 2}) {
		t.Fatalf("initial invented target step = %+v runs=%v", step, targetCardUpdateRootRuns(layout, step))
	}
	if step.Site.ID != siteA && step.Site.ID != siteB {
		t.Fatalf("initial target site = %+v", step.Site)
	}

	cookie := sessionCookie(t, app, ownerID, 0, "")
	update := url.Values{
		"action": {"update"}, "revision": {fmt.Sprint(beforeRevision)}, "job_id": {fmt.Sprint(jobID)},
		"view": {"plan"}, "name": {"Update invented"}, "mode": {"build_new"},
		"target_id": {fmt.Sprint(targetID)}, "product_id": {"11400"}, "recipe_kind": {"blueprint"}, "recipe_id": {"11401"},
		"runs": {"5"}, "lines": {"3"}, "target_me": {"5"}, "target_te": {"6"},
		"target_facility": {fmt.Sprint(siteB)}, "target_decryptor": {"34201"},
		"target_origin": {""}, "target_science_mode": {""},
	}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", update); code != http.StatusSeeOther {
		t.Fatalf("card update %d %s", code, body)
	}
	afterRevision, afterJobs, err := store.List(ctx, ownerID)
	if err != nil || afterRevision != beforeRevision+1 || len(afterJobs) != 2 ||
		afterJobs[0].ID != jobID || afterJobs[1].ID != otherJobID {
		t.Fatalf("queue after edit = rev %d jobs %+v err %v", afterRevision, afterJobs, err)
	}
	edited := afterJobs[0]
	if edited.Note != "Keep this job note" || edited.Name != "Update invented" {
		t.Fatalf("unrelated job fields changed: %+v", edited)
	}
	if !reflect.DeepEqual(afterJobs[1].Definition, otherBefore.Definition) {
		t.Fatalf("other job target changed: %+v -> %+v", otherBefore.Definition, afterJobs[1].Definition)
	}
	saved := edited.Targets[0]
	if saved.ID != targetID || saved.RunsPerLine != 5 || saved.Lines != 3 || saved.RemainderRuns != 2 ||
		saved.MaterialEfficiency == nil || *saved.MaterialEfficiency != 5 ||
		saved.TimeEfficiency == nil || *saved.TimeEfficiency != 6 ||
		saved.FacilityID == nil || *saved.FacilityID != siteB ||
		saved.DecryptorOverride == nil || *saved.DecryptorOverride != 34201 {
		t.Fatalf("saved explicit edited target = %+v", saved)
	}
	layout, step = targetCardUpdateLayoutStep(t, store, ownerID, jobID, targetID)
	if step.ME != 5 || step.MESource != "target" || step.TE != 6 || step.TESource != "target" ||
		step.DecryptorID != 34201 || step.Site.ID != siteB ||
		!reflect.DeepEqual(targetCardUpdateRootRuns(layout, step), []int64{5, 5, 2}) {
		t.Fatalf("edited invented step = %+v runs=%v", step, targetCardUpdateRootRuns(layout, step))
	}
	if after := targetCardUpdateProgressRows(t, app, ownerID); !reflect.DeepEqual(after, beforeProgress) {
		t.Fatalf("manual progress changed:\n got=%+v\nwant=%+v", after, beforeProgress)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("update form made %d ESI calls", calls)
	}

	// Blank clears copied-default/inherited overrides, while explicit "0"
	// records Automatic and No decryptor without losing the shorter final line.
	blank := url.Values{
		"action": {"update"}, "revision": {fmt.Sprint(afterRevision)}, "job_id": {fmt.Sprint(jobID)},
		"view": {"plan"}, "name": {"Update invented"}, "mode": {"build_new"},
		"target_id": {fmt.Sprint(targetID)}, "product_id": {"11400"}, "recipe_kind": {"blueprint"}, "recipe_id": {"11401"},
		"runs": {"5"}, "lines": {"3"}, "target_me": {""}, "target_te": {""},
		"target_facility": {""}, "target_decryptor": {""}, "target_origin": {""}, "target_science_mode": {""},
	}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", blank); code != http.StatusSeeOther {
		t.Fatalf("card blank update %d %s", code, body)
	}
	nextRevision, nextJobs, err := store.List(ctx, ownerID)
	if err != nil || nextRevision != afterRevision+1 || len(nextJobs) != 2 {
		t.Fatalf("queue after blank edit = rev %d jobs %+v err %v", nextRevision, nextJobs, err)
	}
	cleared := nextJobs[0].Targets[0]
	if cleared.RunsPerLine != 5 || cleared.Lines != 3 || cleared.RemainderRuns != 2 ||
		cleared.MaterialEfficiency != nil || cleared.TimeEfficiency != nil ||
		cleared.FacilityID != nil || cleared.DecryptorOverride != nil {
		t.Fatalf("blank edit did not preserve copied defaults/remainder: %+v", cleared)
	}

	explicitZero := url.Values{
		"action": {"update"}, "revision": {fmt.Sprint(nextRevision)}, "job_id": {fmt.Sprint(jobID)},
		"view": {"plan"}, "name": {"Update invented"}, "mode": {"build_new"},
		"target_id": {fmt.Sprint(targetID)}, "product_id": {"11400"}, "recipe_kind": {"blueprint"}, "recipe_id": {"11401"},
		"runs": {"5"}, "lines": {"3"}, "target_me": {"0"}, "target_te": {"0"},
		"target_facility": {"0"}, "target_decryptor": {"0"}, "target_origin": {""}, "target_science_mode": {""},
	}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", explicitZero); code != http.StatusSeeOther {
		t.Fatalf("card explicit zero update %d %s", code, body)
	}
	finalRevision, finalJobs, err := store.List(ctx, ownerID)
	if err != nil || finalRevision != nextRevision+1 || len(finalJobs) != 2 {
		t.Fatalf("queue after explicit zero edit = rev %d jobs %+v err %v", finalRevision, finalJobs, err)
	}
	explicit := finalJobs[0].Targets[0]
	if explicit.RunsPerLine != 5 || explicit.Lines != 3 || explicit.RemainderRuns != 2 ||
		explicit.MaterialEfficiency == nil || *explicit.MaterialEfficiency != 0 ||
		explicit.TimeEfficiency == nil || *explicit.TimeEfficiency != 0 ||
		explicit.FacilityID == nil || *explicit.FacilityID != 0 ||
		explicit.DecryptorOverride == nil || *explicit.DecryptorOverride != 0 {
		t.Fatalf("explicit automatic/no-decryptor edit = %+v", explicit)
	}
	layout, step = targetCardUpdateLayoutStep(t, store, ownerID, jobID, targetID)
	if step.ME != 0 || step.TE != 0 || step.DecryptorID != 0 || step.DecryptorSource != "target" ||
		!reflect.DeepEqual(targetCardUpdateRootRuns(layout, step), []int64{5, 5, 2}) {
		t.Fatalf("explicit zero invented step = %+v runs=%v", step, targetCardUpdateRootRuns(layout, step))
	}
	if after := targetCardUpdateProgressRows(t, app, ownerID); !reflect.DeepEqual(after, beforeProgress) {
		t.Fatalf("manual progress changed after later edits:\n got=%+v\nwant=%+v", after, beforeProgress)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("later card updates made %d ESI calls", calls)
	}
}
