package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func TestPipelineProgressJSON(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	seedPipelineBatchSDE(t, app)
	owner, err := q.CreateUser(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, owner.ID, 0, "")
	jobID := step3Create(t, app, cookie, owner.ID, 1, "Progress", pipeline.Target{
		ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1,
	})
	path := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID)
	body := step4HTTPGet(t, app, cookie, path)
	form := pipelineBatchFindStep(t, pipelineBatchStepRows(t, body), "Synthetic Parent").Form
	form.Set("progress_response", "1")
	rev, err := strconv.Atoi(form.Get("revision"))
	if err != nil {
		t.Fatal(err)
	}
	var started time.Time
	for _, tc := range []struct{ action, status string }{
		{"start", "started"}, {"finish", "finished"}, {"reset", "not_started"},
	} {
		form.Set("line_action", tc.action)
		rec := pipelineChoiceBatchPost(t, app, cookie, form, true)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" ||
			!strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: %d, %v", tc.action, rec.Code, rec.Header())
		}
		var result struct {
			JobID    string `json:"job_id"`
			StepKey  string `json:"step_key"`
			Revision int    `json:"revision,string"`
			Status   string
			Started  *time.Time `json:"started_at"`
			Finished *time.Time `json:"finished_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		rev++
		if result.JobID != fmt.Sprint(jobID) || result.StepKey != form.Get("step_key") ||
			result.Revision != rev || result.Status != tc.status ||
			(result.Started != nil) != (tc.action != "reset") || (result.Finished != nil) != (tc.action == "finish") {
			t.Fatalf("%s: %s", tc.action, rec.Body)
		}
		if tc.action == "start" {
			started = *result.Started
			if stale := pipelineChoiceBatchPost(t, app, cookie, form, true); stale.Code != http.StatusBadRequest {
				t.Fatalf("stale update accepted: %d", stale.Code)
			}
		} else if tc.action == "finish" && !result.Started.Equal(started) {
			t.Fatal("finish lost original start timestamp")
		}
		form.Set("revision", strconv.Itoa(rev))
	}
	form.Set("signature", "forged")
	if rec := pipelineChoiceBatchPost(t, app, cookie, form, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid signature accepted: %d", rec.Code)
	}
}

func TestPipelineHTTPQuantityEditsPreserveLegacyStepProgress(t *testing.T) {
	ctx := context.Background()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPipelineBatchSDE(t, app)
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, owner.ID, 0, "")
	step4HTTPSaveDefault(t, app, cookie, 91002, "make", 0, 0, 80)
	jobID := step3Create(t, app, cookie, owner.ID, 1, "Quantity progress", pipeline.Target{
		ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1,
	})
	planPath := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID)
	initial := step4HTTPGet(t, app, cookie, planPath)
	layout := step5Layout(t, app, owner.ID, jobID)
	stepLines := pipeline.StepProgressLines(layout.Lines)
	if len(stepLines) != 2 {
		t.Fatalf("step lines = %+v, want root and intermediate", stepLines)
	}
	rootLine := stepLines[0]
	alloyLine := stepLines[1]
	for _, line := range stepLines {
		if strings.Contains(line.Signature, "runs_total") {
			t.Fatalf("current step signature contains quantity: %+v", line)
		}
	}
	initialRows := pipelineBatchStepRows(t, initial)
	if len(initialRows) != 2 {
		t.Fatalf("initial rows = %+v, want 2", initialRows)
	}
	rootRow := pipelineBatchFindStep(t, initialRows, "Synthetic Parent")
	alloyRow := pipelineBatchFindStep(t, initialRows, "Fernite Alloy")
	if rootRow.Form.Get("signature") != rootLine.Signature || alloyRow.Form.Get("signature") != alloyLine.Signature {
		t.Fatalf("rendered signatures = root %q alloy %q, want %q / %q",
			rootRow.Form.Get("signature"), alloyRow.Form.Get("signature"), rootLine.Signature, alloyLine.Signature)
	}

	// Simulate a signed-in job whose earlier quantities wrote runs_total
	// signatures: root finished at 1, intermediate finished at 1 then started
	// at 2. Newer legacy rows resolve by recency.
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t1.Add(time.Hour)
	t3 := t2.Add(time.Hour)
	seedLegacy := func(stepKey, signature, status string, started, finished, updated *time.Time) {
		t.Helper()
		if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_line_progress
			(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
			VALUES($1,$2,'step',$3,$4,'',$5,$6,$7)`,
			jobID, stepKey, signature, status, started, finished, updated); err != nil {
			t.Fatalf("seed legacy %s: %v", signature, err)
		}
	}
	seedLegacy(rootLine.StepKey, rootLine.Signature+";runs_total=1", "finished", &t1, &t2, &t2)
	seedLegacy(alloyLine.StepKey, alloyLine.Signature+";runs_total=1", "finished", &t0, &t1, &t1)
	seedLegacy(alloyLine.StepKey, alloyLine.Signature+";runs_total=2", "started", &t3, nil, &t3)

	marks := readPipelineProgress(t, app, owner.ID)[jobID]
	if len(marks) != 3 {
		t.Fatalf("seeded marks = %+v, want 3", marks)
	}
	page := step4HTTPGet(t, app, cookie, planPath)
	rows := pipelineBatchStepRows(t, page)
	rootRow = pipelineBatchFindStep(t, rows, "Synthetic Parent")
	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	if rootRow.Status != "finished" || alloyRow.Status != "started" ||
		rootRow.Form.Get("signature") != rootLine.Signature || alloyRow.Form.Get("signature") != alloyLine.Signature {
		t.Fatalf("legacy quantity read rows = root %+v alloy %+v", rootRow, alloyRow)
	}
	pipelineBatchProgress(t, page, 1, 2, 67, 1)
	if strings.Contains(page, "Marks needing review") {
		t.Fatal("legacy quantity marks were sent to review")
	}
	if got := len(readPipelineProgress(t, app, owner.ID)[jobID]); got != 3 {
		t.Fatalf("read rewrote legacy marks: %d rows", got)
	}

	// Increase then decrease the quantity. Both root and intermediate keep
	// their signature and status; count-first split text stays correct.
	for _, tc := range []struct {
		quantity   int64
		rootSplit  string
		alloySplit string
	}{
		{330, "330", "4*80+10"},
		{1, "1", "1"},
	} {
		revision, jobs := step3State(t, app, owner.ID)
		job := step3Job(t, jobs, jobID)
		targets := append([]pipeline.Target(nil), job.Targets...)
		targets[0].RunsPerLine = tc.quantity
		step3Send(t, app, cookie, step3Form(revision, jobID, "update", job.Name, targets, true), http.StatusSeeOther)
		page = step4HTTPGet(t, app, cookie, planPath)
		rows = pipelineBatchStepRows(t, page)
		rootRow = pipelineBatchFindStep(t, rows, "Synthetic Parent")
		alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
		if rootRow.Status != "finished" || alloyRow.Status != "started" ||
			rootRow.Form.Get("signature") != rootLine.Signature || alloyRow.Form.Get("signature") != alloyLine.Signature ||
			rootRow.Split != tc.rootSplit || alloyRow.Split != tc.alloySplit {
			t.Fatalf("quantity %d rows = root %+v alloy %+v", tc.quantity, rootRow, alloyRow)
		}
		pipelineBatchProgress(t, page, 1, 2, 67, 1)
		if strings.Contains(page, "Marks needing review") {
			t.Fatalf("quantity %d sent legacy marks to review", tc.quantity)
		}
		marks = readPipelineProgress(t, app, owner.ID)[jobID]
		if len(marks) != 3 {
			t.Fatalf("quantity %d changed stored legacy rows: %+v", tc.quantity, marks)
		}
		rootLegacy, ok := findProgress(marks, rootLine.StepKey, "step", rootLine.Signature+";runs_total=1")
		if !ok || rootLegacy.StartedAt == nil || !rootLegacy.StartedAt.Equal(t1) ||
			rootLegacy.FinishedAt == nil || !rootLegacy.FinishedAt.Equal(t2) ||
			!rootLegacy.UpdatedAt.Equal(t2) {
			t.Fatalf("quantity %d rewrote legacy root mark: %+v ok=%v", tc.quantity, rootLegacy, ok)
		}
	}

	// Finish root through HTTP: canonical signature written, timestamps kept,
	// old quantity row remains history and nothing needs review.
	rootForm := maps.Clone(rootRow.Form)
	rootForm.Set("line_action", "finish")
	step3Send(t, app, cookie, rootForm, http.StatusSeeOther)
	page = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchStepRows(t, page)
	rootRow = pipelineBatchFindStep(t, rows, "Synthetic Parent")
	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	if rootRow.Status != "finished" || alloyRow.Status != "started" {
		t.Fatalf("after HTTP root finish rows = %+v / %+v", rootRow, alloyRow)
	}
	if strings.Contains(page, "Marks needing review") {
		t.Fatal("HTTP root finish sent legacy rows to review")
	}
	marks = readPipelineProgress(t, app, owner.ID)[jobID]
	if len(marks) != 4 {
		t.Fatalf("marks after HTTP root finish = %d, want 4: %+v", len(marks), marks)
	}
	rootCanonical, ok := findProgress(marks, rootLine.StepKey, "step", rootLine.Signature)
	if !ok || rootCanonical.Status != "finished" || rootCanonical.StartedAt == nil ||
		!rootCanonical.StartedAt.Equal(t1) || rootCanonical.FinishedAt == nil ||
		!rootCanonical.FinishedAt.Equal(t2) {
		t.Fatalf("HTTP canonical root mark = %+v ok=%v", rootCanonical, ok)
	}
	if old, ok := findProgress(marks, rootLine.StepKey, "step", rootLine.Signature+";runs_total=1"); !ok ||
		old.Status != "finished" || old.StartedAt == nil || !old.StartedAt.Equal(t1) {
		t.Fatalf("HTTP root finish changed legacy history: %+v ok=%v", old, ok)
	}

	// Start intermediate through HTTP: the newer legacy started_at is kept.
	alloyForm := maps.Clone(alloyRow.Form)
	alloyForm.Set("line_action", "start")
	step3Send(t, app, cookie, alloyForm, http.StatusSeeOther)
	page = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchStepRows(t, page)
	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	if alloyRow.Status != "started" {
		t.Fatalf("after HTTP alloy start = %+v", alloyRow)
	}
	if strings.Contains(page, "Marks needing review") {
		t.Fatal("HTTP alloy start sent legacy rows to review")
	}
	marks = readPipelineProgress(t, app, owner.ID)[jobID]
	if len(marks) != 5 {
		t.Fatalf("marks after HTTP alloy start = %d, want 5: %+v", len(marks), marks)
	}
	alloyCanonical, ok := findProgress(marks, alloyLine.StepKey, "step", alloyLine.Signature)
	if !ok || alloyCanonical.Status != "started" || alloyCanonical.StartedAt == nil ||
		!alloyCanonical.StartedAt.Equal(t3) {
		t.Fatalf("HTTP canonical alloy start = %+v ok=%v", alloyCanonical, ok)
	}
	if old, ok := findProgress(marks, alloyLine.StepKey, "step", alloyLine.Signature+";runs_total=2"); !ok ||
		old.Status != "started" || old.StartedAt == nil || !old.StartedAt.Equal(t3) {
		t.Fatalf("HTTP alloy start rewrote legacy row: %+v ok=%v", old, ok)
	}

	// Reset intermediate through HTTP: status clears, old quantities stay
	// hidden as shadowed history, and no review appears.
	staleRevision, _ := step3State(t, app, owner.ID)
	alloyForm = maps.Clone(alloyRow.Form)
	alloyForm.Set("line_action", "reset")
	step3Send(t, app, cookie, alloyForm, http.StatusSeeOther)
	page = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchStepRows(t, page)
	rootRow = pipelineBatchFindStep(t, rows, "Synthetic Parent")
	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	if rootRow.Status != "finished" || alloyRow.Status != "not_started" {
		t.Fatalf("after HTTP alloy reset rows = %+v / %+v", rootRow, alloyRow)
	}
	pipelineBatchProgress(t, page, 1, 2, 67, 0)
	if strings.Contains(page, "Marks needing review") {
		t.Fatal("HTTP alloy reset resurrected legacy rows for review")
	}
	marks = readPipelineProgress(t, app, owner.ID)[jobID]
	alloyCanonical, ok = findProgress(marks, alloyLine.StepKey, "step", alloyLine.Signature)
	if !ok || alloyCanonical.Status != "not_started" || alloyCanonical.Note != "" {
		t.Fatalf("HTTP alloy reset shadow = %+v ok=%v", alloyCanonical, ok)
	}
	for _, sig := range []string{alloyLine.Signature + ";runs_total=1", alloyLine.Signature + ";runs_total=2"} {
		if old, ok := findProgress(marks, alloyLine.StepKey, "step", sig); !ok {
			t.Fatalf("HTTP alloy reset removed legacy row %q: %+v", sig, marks)
		} else if sig == alloyLine.Signature+";runs_total=1" && (old.Status != "finished" || old.FinishedAt == nil || !old.FinishedAt.Equal(t1)) {
			t.Fatalf("HTTP alloy reset changed legacy finished row: %+v", old)
		}
	}

	// A stale revision POST is rejected without changing marks or revision.
	beforeCount := len(readPipelineProgress(t, app, owner.ID)[jobID])
	staleForm := maps.Clone(alloyRow.Form)
	staleForm.Set("line_action", "start")
	staleForm.Set("revision", fmt.Sprint(staleRevision))
	step3Send(t, app, cookie, staleForm, http.StatusBadRequest)
	if got := len(readPipelineProgress(t, app, owner.ID)[jobID]); got != beforeCount {
		t.Fatalf("stale HTTP action changed marks: %d -> %d", beforeCount, got)
	}
	revision, _ := step3State(t, app, owner.ID)
	if revision != staleRevision+1 {
		t.Fatalf("stale HTTP action changed revision: %d, want %d", revision, staleRevision+1)
	}

	// Start after reset uses the current signature and a fresh timestamp, not
	// either old quantity row.
	alloyForm = maps.Clone(alloyRow.Form)
	alloyForm.Set("line_action", "start")
	alloyForm.Set("revision", fmt.Sprint(revision))
	step3Send(t, app, cookie, alloyForm, http.StatusSeeOther)
	page = step4HTTPGet(t, app, cookie, planPath)
	rows = pipelineBatchStepRows(t, page)
	alloyRow = pipelineBatchFindStep(t, rows, "Fernite Alloy")
	if alloyRow.Status != "started" {
		t.Fatalf("after HTTP alloy restart = %+v", alloyRow)
	}
	marks = readPipelineProgress(t, app, owner.ID)[jobID]
	alloyCanonical, ok = findProgress(marks, alloyLine.StepKey, "step", alloyLine.Signature)
	if !ok || alloyCanonical.StartedAt == nil || !alloyCanonical.StartedAt.After(t3) {
		t.Fatalf("HTTP alloy restart resurrected legacy timestamp: %+v ok=%v", alloyCanonical, ok)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("quantity progress HTTP flow made %d outbound ESI calls", calls)
	}
}
