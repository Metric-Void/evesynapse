package pipelines

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pipeline"
)

func savedPlanHTTPJob(t *testing.T, store pipeline.Store, userID int64, name string) int64 {
	t.Helper()
	ctx := context.Background()
	rev, _, err := store.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.CreateValidated(ctx, userID, rev, pipeline.Definition{
		Name: name, Mode: pipeline.ProjectionModeStockTarget,
		Targets: []pipeline.Target{{
			ProductID: 92101, RecipeKind: "blueprint", RecipeID: 91101, RunsPerLine: 2, Lines: 1,
		}},
	})
	if err != nil {
		t.Fatalf("create HTTP job %q: %v", name, err)
	}
	return id
}

func savedPlanHTTPPage(pool *pgxpool.Pool, userID int64, store pipeline.Store) (page, *defaultsPageTestDeps) {
	deps := &defaultsPageTestDeps{userID: userID, pool: pool, queries: db.New(pool)}
	return page{Deps: deps, store: store}, deps
}

func savedPlanPost(t *testing.T, p page, values url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, pagePath, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	p.save(rec, req)
	return rec
}

func savedPlanGet(t *testing.T, p page, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	p.show(rec, req)
	return rec
}

func savedPlanListIDs(t *testing.T, store pipeline.Store, userID int64) (int64, []pipeline.Job) {
	t.Helper()
	rev, jobs, err := store.List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return rev, jobs
}

func savedPlanIDs(jobs []pipeline.Job) []int64 {
	ids := make([]int64, len(jobs))
	for i := range jobs {
		ids[i] = jobs[i].ID
	}
	return ids
}

func savedPlanFlags(jobs []pipeline.Job) []bool {
	flags := make([]bool, len(jobs))
	for i := range jobs {
		flags[i] = jobs[i].Saved
	}
	return flags
}

func TestSavedPlanHTTPMoveReorderEnqueueAndSelection(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	userID := createPipelinesTestUser(t, pool)
	p, deps := savedPlanHTTPPage(pool, userID, store)

	jobA := savedPlanHTTPJob(t, store, userID, "Zulu")
	jobB := savedPlanHTTPJob(t, store, userID, "Alpha")
	jobC := savedPlanHTTPJob(t, store, userID, "Middle")
	rev, _ := savedPlanListIDs(t, store, userID)

	// Move the middle job to Plans. The redirect keeps that job selected.
	rec := savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"save_plan"},
		"job_id":   {strconv.FormatInt(jobB, 10)},
		"view":     {"plan"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save_plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation := pagePath + "?job=" + strconv.FormatInt(jobB, 10) + "&view=plan"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("save_plan redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs := savedPlanListIDs(t, store, userID)
	if !equalIDs(savedPlanIDs(jobs), []int64{jobA, jobC, jobB}) ||
		!equalIDs([]int64{0, 0, 1}, boolInts(savedPlanFlags(jobs))) {
		t.Fatalf("after HTTP save_plan = ids %v flags %v", savedPlanIDs(jobs), savedPlanFlags(jobs))
	}
	if jobs[2].Name != "Alpha" || len(jobs[2].Targets) != 1 || jobs[2].Targets[0].ProductID != 92101 {
		t.Fatalf("moved plan lost definition: %+v", jobs[2])
	}

	// Following the redirect target selects the moved saved plan even while
	// the production queue still has jobs ahead of it.
	deps.rendered = false
	rec = savedPlanGet(t, p, pagePath+"?job="+strconv.FormatInt(jobB, 10))
	if rec.Code != http.StatusOK || !deps.rendered {
		t.Fatalf("GET moved saved plan = status %d rendered %v body=%s", rec.Code, deps.rendered, rec.Body.String())
	}
	selectedView, ok := deps.data.(*view)
	if !ok || selectedView.Selected.ID != jobB || !selectedView.Selected.Saved {
		t.Fatalf("moved plan selection = %+v", selectedView)
	}

	// Reorder the remaining queued jobs through the same job/revision form
	// convention as the queue rows.
	rec = savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"top"},
		"job_id":   {strconv.FormatInt(jobC, 10)},
		"view":     {"plan"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reorder status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation = pagePath + "?job=" + strconv.FormatInt(jobC, 10) + "&view=plan"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("reorder redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(savedPlanIDs(jobs), []int64{jobC, jobA, jobB}) ||
		!equalIDs([]int64{0, 0, 1}, boolInts(savedPlanFlags(jobs))) {
		t.Fatalf("after HTTP reorder = ids %v flags %v", savedPlanIDs(jobs), savedPlanFlags(jobs))
	}

	// Adding the plan back appends it to the production queue and selects it.
	rec = savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"enqueue"},
		"job_id":   {strconv.FormatInt(jobB, 10)},
		"view":     {"plan"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("enqueue status = %d body=%s", rec.Code, rec.Body.String())
	}
	wantLocation = pagePath + "?job=" + strconv.FormatInt(jobB, 10) + "&view=plan"
	if got := rec.Header().Get("Location"); got != wantLocation {
		t.Fatalf("enqueue redirect = %q, want %q", got, wantLocation)
	}
	rev, jobs = savedPlanListIDs(t, store, userID)
	if !equalIDs(savedPlanIDs(jobs), []int64{jobC, jobA, jobB}) ||
		!equalIDs([]int64{0, 0, 0}, boolInts(savedPlanFlags(jobs))) {
		t.Fatalf("after HTTP enqueue = ids %v flags %v", savedPlanIDs(jobs), savedPlanFlags(jobs))
	}
	if rev != 7 { // three creates at revisions 1-4, then move, reorder, enqueue
		t.Fatalf("revision after actions = %d, want 7", rev)
	}

	// Page view keeps the default selection on the first queued job and
	// exposes Saved on every row, even when the production queue is empty.
	rec = savedPlanGet(t, p, pagePath)
	if rec.Code != http.StatusOK || !deps.rendered || deps.status != http.StatusOK {
		t.Fatalf("GET pipelines = status %d rendered %v deps %d body=%s", rec.Code, deps.rendered, deps.status, rec.Body.String())
	}
	v, ok := deps.data.(*view)
	if !ok || v == nil {
		t.Fatalf("render data = %T", deps.data)
	}
	if v.Selected.ID != jobC || len(v.Jobs) != 3 {
		t.Fatalf("default view selection = %d jobs=%v", v.Selected.ID, savedPlanIDs(v.Jobs))
	}

	deps.rendered = false
	rec = savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"save_plan"},
		"job_id":   {strconv.FormatInt(jobC, 10)},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("second save_plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	rev, _ = savedPlanListIDs(t, store, userID)
	rec = savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"save_plan"},
		"job_id":   {strconv.FormatInt(jobA, 10)},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("third save_plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	rev, _ = savedPlanListIDs(t, store, userID)
	rec = savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"save_plan"},
		"job_id":   {strconv.FormatInt(jobB, 10)},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("fourth save_plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = savedPlanGet(t, p, pagePath)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET pipelines with saved-only queue = %d body=%s", rec.Code, rec.Body.String())
	}
	v, _ = deps.data.(*view)
	if len(v.Jobs) != 3 || v.Selected.ID != v.Jobs[0].ID {
		t.Fatalf("saved-only view = selected %d jobs %v", v.Selected.ID, savedPlanIDs(v.Jobs))
	}
	if !equalIDs(savedPlanIDs(v.Jobs), []int64{jobB, jobC, jobA}) ||
		!equalIDs([]int64{1, 1, 1}, boolInts(savedPlanFlags(v.Jobs))) {
		t.Fatalf("saved-only view rows = ids %v flags %v", savedPlanIDs(v.Jobs), savedPlanFlags(v.Jobs))
	}
	if !v.Selected.Saved {
		t.Fatalf("saved-only default selection not marked saved: %+v", v.Selected)
	}
}

func boolInts(values []bool) []int64 {
	out := make([]int64, len(values))
	for i, value := range values {
		if value {
			out[i] = 1
		}
	}
	return out
}

func TestSavedPlanHTTPRejectsStaleForeignAndSavedReorder(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	userID := createPipelinesTestUser(t, pool)
	p, _ := savedPlanHTTPPage(pool, userID, store)

	jobA := savedPlanHTTPJob(t, store, userID, "A")
	jobB := savedPlanHTTPJob(t, store, userID, "B")
	jobC := savedPlanHTTPJob(t, store, userID, "C")
	var otherUser int64
	if err := pool.QueryRow(context.Background(), `INSERT INTO users DEFAULT VALUES RETURNING id`).Scan(&otherUser); err != nil {
		t.Fatal(err)
	}
	foreign := savedPlanHTTPJob(t, store, otherUser, "Foreign")

	rev, _ := savedPlanListIDs(t, store, userID)
	rec := savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"save_plan"},
		"job_id":   {strconv.FormatInt(jobB, 10)},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("move B to plans = %d body=%s", rec.Code, rec.Body.String())
	}
	rev, _ = savedPlanListIDs(t, store, userID)
	positions := savedPlanPositions(t, pool, userID)

	assertUnchanged := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body=%s", name, rec.Code, rec.Body.String())
		}
		nowRev, jobs := savedPlanListIDs(t, store, userID)
		if nowRev != rev {
			t.Fatalf("%s: revision = %d, want %d", name, nowRev, rev)
		}
		if !equalIDs(savedPlanIDs(jobs), []int64{jobA, jobC, jobB}) ||
			!equalIDs([]int64{0, 0, 1}, boolInts(savedPlanFlags(jobs))) {
			t.Fatalf("%s: order/flags changed = %v %v", name, savedPlanIDs(jobs), savedPlanFlags(jobs))
		}
		nowPositions := savedPlanPositions(t, pool, userID)
		for id, position := range positions {
			if nowPositions[id] != position {
				t.Fatalf("%s: positions changed %v -> %v", name, positions, nowPositions)
			}
		}
	}

	assertUnchanged("saved ID reorder", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"up"},
		"job_id":   {strconv.FormatInt(jobB, 10)},
	}))
	assertUnchanged("stale reorder", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev-1, 10)},
		"action":   {"down"},
		"job_id":   {strconv.FormatInt(jobA, 10)},
	}))
	assertUnchanged("foreign reorder", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"top"},
		"job_id":   {strconv.FormatInt(foreign, 10)},
	}))
	assertUnchanged("stale save_plan", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev-1, 10)},
		"action":   {"save_plan"},
		"job_id":   {strconv.FormatInt(jobA, 10)},
	}))
	assertUnchanged("stale enqueue", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev-1, 10)},
		"action":   {"enqueue"},
		"job_id":   {strconv.FormatInt(jobB, 10)},
	}))
	assertUnchanged("foreign enqueue", savedPlanPost(t, p, url.Values{
		"revision": {strconv.FormatInt(rev, 10)},
		"action":   {"enqueue"},
		"job_id":   {strconv.FormatInt(foreign, 10)},
	}))

	_, foreignJobs := savedPlanListIDs(t, store, otherUser)
	if len(foreignJobs) != 1 || foreignJobs[0].ID != foreign || foreignJobs[0].Saved {
		t.Fatalf("foreign job changed: %+v", foreignJobs)
	}
}

func savedPlanPositions(t *testing.T, pool *pgxpool.Pool, userID int64) map[int64]int64 {
	t.Helper()
	rows, err := pool.Query(context.Background(),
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
