package pipelines

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func createPlanForm(revision int64, name string) url.Values {
	return url.Values{
		"revision":    {strconv.FormatInt(revision, 10)},
		"action":      {"create_plan"},
		"job_id":      {""},
		"name":        {name},
		"mode":        {"stock_target"},
		"job_note":    {"Draft plan note"},
		"product_id":  {"92101"},
		"recipe_kind": {"blueprint"},
		"recipe_id":   {"91101"},
		"runs":        {"2"},
		"lines":       {"1"},
	}
}

func TestParseQueueRequestAcceptsCreatePlanOnlyWithoutJobID(t *testing.T) {
	revision, jobID, action, err := parseQueueRequest(formValues(
		"revision", "4", "action", "create_plan", "job_id", "",
	))
	if err != nil || revision != 4 || jobID != 0 || action != "create_plan" {
		t.Fatalf("parse create_plan = %d %d %q %v", revision, jobID, action, err)
	}
	for _, values := range []map[string][]string{
		formValues("revision", "4", "action", "create_plan", "job_id", "9"),
		formValues("revision", "4", "action", "create_plan", "job_id", "9", "job_id", ""),
		formValues("revision", "4", "action", "create_plan", "job_id", "x"),
		formValues("action", "create_plan", "job_id", ""),
	} {
		if _, _, _, err := parseQueueRequest(values); err == nil {
			t.Fatalf("parseQueueRequest(%v) accepted", values)
		}
	}
}

func TestCreatePlanHTTPCreatesSavedPlanWithoutTouchingQueue(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	userID := createPipelinesTestUser(t, pool)
	p, deps := savedPlanHTTPPage(pool, userID, store)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
		VALUES($1,'blueprint',91101,true,7,9,4)`, userID); err != nil {
		t.Fatal(err)
	}

	queuedA := savedPlanHTTPJob(t, store, userID, "Zulu")
	queuedB := savedPlanHTTPJob(t, store, userID, "Alpha")
	rev, _ := savedPlanListIDs(t, store, userID)
	positionsBefore := savedPlanPositions(t, pool, userID)

	form := createPlanForm(rev, "Stored Plan")
	form.Set("view", "plan")
	rec := savedPlanPost(t, p, form)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create_plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatalf("create_plan redirect %q: %v", location, err)
	}
	if parsed.Path != pagePath || len(parsed.Query()["job"]) != 1 || parsed.Query().Get("view") != "plan" {
		t.Fatalf("create_plan redirect = %q", location)
	}
	planID, err := strconv.ParseInt(parsed.Query().Get("job"), 10, 64)
	if err != nil || planID <= 0 || planID == queuedA || planID == queuedB {
		t.Fatalf("create_plan redirect job = %q, want new plan ID", parsed.Query().Get("job"))
	}

	nowRev, jobs := savedPlanListIDs(t, store, userID)
	if nowRev != rev+1 {
		t.Fatalf("revision after HTTP create_plan = %d, want %d", nowRev, rev+1)
	}
	if got, want := savedPlanIDs(jobs), []int64{queuedA, queuedB, planID}; !reflect.DeepEqual(got, want) {
		t.Fatalf("jobs after HTTP create_plan = %v, want %v", got, want)
	}
	if got, want := savedPlanFlags(jobs), []bool{false, false, true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("saved flags after HTTP create_plan = %v, want %v", got, want)
	}
	positionsAfter := savedPlanPositions(t, pool, userID)
	for _, id := range []int64{queuedA, queuedB} {
		if positionsAfter[id] != positionsBefore[id] {
			t.Fatalf("create_plan changed queued position of %d: %d -> %d", id, positionsBefore[id], positionsAfter[id])
		}
	}
	var queued bool
	if err := pool.QueryRow(ctx, `SELECT queued FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, planID, userID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if queued {
		t.Fatalf("HTTP create_plan inserted job %d queued", planID)
	}

	plan := jobs[2]
	if plan.Name != "Stored Plan" || plan.Note != "Draft plan note" || plan.Mode != "stock_target" || len(plan.Targets) != 1 {
		t.Fatalf("created plan definition = %+v", plan)
	}
	if target := plan.Targets[0]; target.ProductID != 92101 || target.RecipeID != 91101 || target.RunsPerLine != 2 || target.Lines != 1 {
		t.Fatalf("created plan target = %+v", target)
	}
	var defaults struct {
		Blueprints []struct {
			RecipeID       int64 `json:"recipe_id"`
			MaxRunsPerLine int64 `json:"max_runs_per_line"`
		} `json:"blueprints"`
	}
	if err := json.Unmarshal(plan.Defaults, &defaults); err != nil {
		t.Fatalf("created plan defaults %s: %v", plan.Defaults, err)
	}
	if len(defaults.Blueprints) != 1 || defaults.Blueprints[0].RecipeID != 91101 || defaults.Blueprints[0].MaxRunsPerLine != 4 {
		t.Fatalf("created plan copied defaults = %+v", defaults.Blueprints)
	}

	// Following the redirect selects the created saved plan.
	deps.rendered = false
	get := savedPlanGet(t, p, location)
	if get.Code != http.StatusOK || !deps.rendered {
		t.Fatalf("GET created plan = %d rendered %v body=%s", get.Code, deps.rendered, get.Body.String())
	}
	selected, ok := deps.data.(*view)
	if !ok || selected.Selected.ID != planID || !selected.Selected.Saved {
		t.Fatalf("created plan selection = %+v", selected)
	}

	// The Create job action still creates a queued job.
	rev = nowRev
	createForm := createPlanForm(rev, "Queued Job")
	createForm.Set("action", "create")
	rec = savedPlanPost(t, p, createForm)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	nowRev, jobs = savedPlanListIDs(t, store, userID)
	if nowRev != rev+1 || len(jobs) != 4 || jobs[2].Saved || jobs[2].Name != "Queued Job" || !jobs[3].Saved {
		t.Fatalf("Create job queue = rev %d ids %v flags %v", nowRev, savedPlanIDs(jobs), savedPlanFlags(jobs))
	}
}

func TestCreatePlanHTTPFailuresKeepQueueRevisionAndDraft(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	userID := createPipelinesTestUser(t, pool)
	p, deps := savedPlanHTTPPage(pool, userID, store)

	queuedA := savedPlanHTTPJob(t, store, userID, "Zulu")
	queuedB := savedPlanHTTPJob(t, store, userID, "Alpha")
	rev, _ := savedPlanListIDs(t, store, userID)
	positions := savedPlanPositions(t, pool, userID)

	checkQueue := func(name string) {
		t.Helper()
		nowRev, jobs := savedPlanListIDs(t, store, userID)
		if nowRev != rev {
			t.Fatalf("%s: revision = %d, want %d", name, nowRev, rev)
		}
		if got, want := savedPlanIDs(jobs), []int64{queuedA, queuedB}; !reflect.DeepEqual(got, want) ||
			!reflect.DeepEqual(savedPlanFlags(jobs), []bool{false, false}) {
			t.Fatalf("%s: jobs = %v flags %v", name, got, savedPlanFlags(jobs))
		}
		nowPositions := savedPlanPositions(t, pool, userID)
		for id, position := range positions {
			if nowPositions[id] != position {
				t.Fatalf("%s: positions changed %v -> %v", name, positions, nowPositions)
			}
		}
	}

	stale := createPlanForm(rev-1, "Draft plan")
	rec := savedPlanPost(t, p, stale)
	draft, ok := deps.data.(*view)
	if rec.Code != http.StatusBadRequest || !ok || draft == nil || !strings.Contains(draft.Notice, "The queue changed") {
		notice := ""
		if draft != nil {
			notice = draft.Notice
		}
		t.Fatalf("stale create_plan = %d notice=%q body=%s", rec.Code, notice, rec.Body.String())
	}
	checkQueue("stale")
	if draft.Name != "Draft plan" || draft.Mode != "stock_target" || draft.JobNote != "Draft plan note" {
		t.Fatalf("stale create_plan draft = %+v", draft)
	}
	if len(draft.TargetRows) == 0 || draft.TargetRows[0].ProductID != "92101" ||
		draft.TargetRows[0].Kind != "blueprint" || draft.TargetRows[0].RecipeID != "91101" ||
		draft.TargetRows[0].Runs != "2" || draft.TargetRows[0].Lines != "1" {
		t.Fatalf("stale create_plan draft targets = %+v", draft.TargetRows)
	}

	missing := createPlanForm(rev, "Missing recipe")
	missing.Set("product_id", "999999")
	missing.Set("recipe_id", "999998")
	deps.rendered = false
	rec = savedPlanPost(t, p, missing)
	if rec.Code != http.StatusBadRequest || !deps.rendered {
		t.Fatalf("missing recipe create_plan = %d rendered %v body=%s", rec.Code, deps.rendered, rec.Body.String())
	}
	checkQueue("missing recipe")
	draft, _ = deps.data.(*view)
	if draft == nil || draft.Name != "Missing recipe" || len(draft.TargetRows) == 0 || draft.TargetRows[0].ProductID != "999999" {
		t.Fatalf("missing recipe draft = %+v", draft)
	}

	targetID := createPlanForm(rev, "Existing target")
	targetID.Set("target_id", "42")
	deps.rendered = false
	rec = savedPlanPost(t, p, targetID)
	if rec.Code != http.StatusBadRequest || !deps.rendered {
		t.Fatalf("target ID create_plan = %d rendered %v body=%s", rec.Code, deps.rendered, rec.Body.String())
	}
	checkQueue("target ID")

	withJob := createPlanForm(rev, "Carry ID")
	withJob.Set("job_id", strconv.FormatInt(queuedA, 10))
	rec = savedPlanPost(t, p, withJob)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create_plan with job_id = %d body=%s", rec.Code, rec.Body.String())
	}
	checkQueue("job_id")
}

func TestCreatePlanFormButtonsSubmitExpectedActions(t *testing.T) {
	// The new-job editor keeps Create job and adds Create plan as submit
	// actions without changing the existing update button for saved jobs.
	rendered := renderPlanTooltipTemplate(t, &view{
		View: "plan", Revision: 1, Name: "", Mode: "build_new", JobNote: "Draft",
	})
	for _, want := range []string{
		`name="action" value="create"`, `Create job`,
		`name="action" value="create_plan"`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("new job form missing %q", want)
		}
	}
	update := renderPlanTooltipTemplate(t, &view{
		View: "plan", Revision: 1, Selected: pipeline.Job{ID: 9, Definition: pipeline.Definition{Name: "Job", Mode: "build_new"}},
		Name: "Job", Mode: "build_new",
	})
	if !strings.Contains(update, `name="action" value="update"`) || strings.Contains(update, `name="action" value="create_plan"`) {
		t.Fatal("existing job form should keep update action and not offer create_plan")
	}
}
