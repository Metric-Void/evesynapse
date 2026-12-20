package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func seedPipelineChoiceBatchSDE(t *testing.T, app *Application) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES
		 (91001,'Final Blueprint',1),(91002,'Component B Blueprint',1),(91003,'Component C Blueprint',1),
		 (92001,'Final Product',1),(92002,'Component B',1),(92003,'Component C',1),(94001,'Raw Material',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(91001,92001,1,600,false),(91002,92002,2,120,false),(91003,92003,1,60,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91001,92002,3),(91001,92003,2),(91002,92003,1),(91003,92002,1)`,
	} {
		if _, err := app.pool.Exec(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
}

func pipelineChoiceBatchState(t *testing.T, app *Application, store pipeline.Store, userID, jobID int64) (int64, int64, map[int64]bool) {
	t.Helper()
	ctx := context.Background()
	rev, jobs, err := store.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	var jobRevision int64
	for _, job := range jobs {
		if job.ID == jobID {
			jobRevision = job.Revision
		}
	}
	rows, err := app.pool.Query(ctx, `SELECT product_type_id,make_product FROM pipeline_recipe_choices WHERE job_id=$1`, jobID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	choices := map[int64]bool{}
	for rows.Next() {
		var productID int64
		var makeProduct bool
		if err := rows.Scan(&productID, &makeProduct); err != nil {
			t.Fatal(err)
		}
		choices[productID] = makeProduct
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return rev, jobRevision, choices
}

func pipelineChoiceBatchLayout(t *testing.T, app *Application, userID, jobID int64) pipeline.Layout {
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

func pipelineChoiceBatchRow(t *testing.T, layout pipeline.Layout, typeID int64) pipeline.Requirement {
	t.Helper()
	for _, row := range layout.Rows {
		if row.TypeID == typeID {
			return row
		}
	}
	t.Fatalf("row %d missing from %+v", typeID, layout.Rows)
	return pipeline.Requirement{}
}

func TestPipelineSaveIntermediateChoicesAtomicBatch(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedPipelineChoiceBatchSDE(t, app)
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := pipeline.Store{Pool: app.pool}
	jobID, err := store.CreateValidated(ctx, owner.ID, 1, pipeline.Definition{
		Name: "Batch choices", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, jobRev, choices := pipelineChoiceBatchState(t, app, store, owner.ID, jobID)
	if rev != 2 || jobRev != 1 || len(choices) != 0 {
		t.Fatalf("initial state rev=%d job=%d choices=%v", rev, jobRev, choices)
	}

	makeB := pipeline.IntermediateChoice{ProductID: 92002,
		Route: &pipeline.Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002}}
	buyC := pipeline.IntermediateChoice{ProductID: 92003}
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev, jobID,
		[]pipeline.IntermediateChoice{makeB, buyC}); err != nil {
		t.Fatal(err)
	}
	rev, jobRev, choices = pipelineChoiceBatchState(t, app, store, owner.ID, jobID)
	if rev != 3 || jobRev != 2 || len(choices) != 2 || !choices[92002] || choices[92003] {
		t.Fatalf("after batch make/buy rev=%d job=%d choices=%v", rev, jobRev, choices)
	}
	layout := pipelineChoiceBatchLayout(t, app, owner.ID, jobID)
	b := pipelineChoiceBatchRow(t, layout, 92002)
	c := pipelineChoiceBatchRow(t, layout, 92003)
	if b.Runs != 2 || b.Produced != 4 || c.Intermediate != 4 || c.Runs != 0 {
		t.Fatalf("batch result rows B=%+v C=%+v", b, c)
	}

	// The second batch purchases the currently made component and makes the
	// other one in a single transaction and revision.
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev, jobID, []pipeline.IntermediateChoice{
		{ProductID: 92002},
		{ProductID: 92003, Route: &pipeline.Route{ProductID: 92003, Kind: "blueprint", RecipeID: 91003}},
	}); err != nil {
		t.Fatal(err)
	}
	rev, jobRev, choices = pipelineChoiceBatchState(t, app, store, owner.ID, jobID)
	if rev != 4 || jobRev != 3 || len(choices) != 2 || choices[92002] || !choices[92003] {
		t.Fatalf("second batch rev=%d job=%d choices=%v", rev, jobRev, choices)
	}

	// Stale, foreign, duplicate, unavailable and non-intermediate inputs must
	// all leave the saved choices and revisions untouched.
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev-1, jobID,
		[]pipeline.IntermediateChoice{makeB}); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale batch = %v, want conflict", err)
	}
	if err := store.SaveIntermediateChoices(ctx, other.ID, 1, jobID,
		[]pipeline.IntermediateChoice{makeB}); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign batch = %v, want not found", err)
	}
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev, jobID,
		[]pipeline.IntermediateChoice{makeB, makeB}); err == nil {
		t.Fatal("duplicate product batch accepted")
	}
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev, jobID, []pipeline.IntermediateChoice{
		makeB,
		{ProductID: 92003, Route: &pipeline.Route{ProductID: 92003, Kind: "blueprint", RecipeID: 91003}},
	}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cyclic batch = %v, want cycle error", err)
	}
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev, jobID, []pipeline.IntermediateChoice{
		makeB,
		{ProductID: 92003, Route: &pipeline.Route{ProductID: 92003, Kind: "blueprint", RecipeID: 91002}},
	}); err == nil {
		t.Fatal("unavailable recipe accepted")
	}
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev, jobID, []pipeline.IntermediateChoice{
		makeB, {ProductID: 99999},
	}); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("unknown product batch = %v, want not found", err)
	}
	if err := store.SaveIntermediateChoices(ctx, owner.ID, rev, jobID, []pipeline.IntermediateChoice{
		{ProductID: 92001, Route: &pipeline.Route{ProductID: 92001, Kind: "blueprint", RecipeID: 91001}},
	}); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("non-intermediate product batch = %v, want not found", err)
	}
	afterRev, afterJobRev, afterChoices := pipelineChoiceBatchState(t, app, store, owner.ID, jobID)
	if afterRev != rev || afterJobRev != jobRev || len(afterChoices) != 2 ||
		afterChoices[92002] || !afterChoices[92003] {
		t.Fatalf("failed batches changed state: rev=%d job=%d choices=%v", afterRev, afterJobRev, afterChoices)
	}
}

func pipelineChoiceBatchPost(t *testing.T, app *Application, cookie *http.Cookie, values url.Values, acceptJSON bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if acceptJSON {
		req.Header.Set("Accept", "application/json")
	}
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec
}

func TestPipelineSaveChoicesHTTPBatch(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	seedPipelineChoiceBatchSDE(t, app)
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := pipeline.Store{Pool: app.pool}
	jobID, err := store.CreateValidated(ctx, owner.ID, 1, pipeline.Definition{
		Name: "HTTP batch choices", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, owner.ID, 0, "")
	otherCookie := sessionCookie(t, app, other.ID, 0, "")

	values := url.Values{
		"action": {"save_choices"}, "revision": {"2"}, "job_id": {fmt.Sprint(jobID)},
		"view":   {"breakdown"},
		"choice": {"92002:make:blueprint:91002", "92003:buy"},
	}
	rec := pipelineChoiceBatchPost(t, app, cookie, values, true)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("json batch save: %d %s", rec.Code, rec.Body.String())
	}
	var saved struct {
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || saved.Revision != 3 {
		t.Fatalf("json batch response %q: %+v %v", rec.Body.String(), saved, err)
	}
	rev, jobRev, choices := pipelineChoiceBatchState(t, app, store, owner.ID, jobID)
	if rev != 3 || jobRev != 2 || len(choices) != 2 || !choices[92002] || choices[92003] {
		t.Fatalf("json batch state rev=%d job=%d choices=%v", rev, jobRev, choices)
	}

	// No-JS fallback redirects to the job view and applies the batch without
	// requiring an Accept header.
	values.Set("revision", "3")
	values.Set("choice", "")
	values["choice"] = []string{"92002:buy", "92003:make:blueprint:91003"}
	rec = pipelineChoiceBatchPost(t, app, cookie, values, false)
	if rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID) {
		t.Fatalf("no-js batch save: %d location=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	rev, jobRev, choices = pipelineChoiceBatchState(t, app, store, owner.ID, jobID)
	if rev != 4 || jobRev != 3 || len(choices) != 2 || choices[92002] || !choices[92003] {
		t.Fatalf("no-js batch state rev=%d job=%d choices=%v", rev, jobRev, choices)
	}

	// Stale, duplicate, malformed, foreign and cyclic batches are rejected
	// with no partial writes.
	stale := url.Values{
		"action": {"save_choices"}, "revision": {"3"}, "job_id": {fmt.Sprint(jobID)},
		"choice": {"92002:make:blueprint:91002"},
	}
	if rec := pipelineChoiceBatchPost(t, app, cookie, stale, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("stale batch status %d body=%s", rec.Code, rec.Body.String())
	}
	duplicate := url.Values{
		"action": {"save_choices"}, "revision": {"4"}, "job_id": {fmt.Sprint(jobID)},
		"choice": {"92002:buy", "92002:make:blueprint:91002"},
	}
	if rec := pipelineChoiceBatchPost(t, app, cookie, duplicate, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate batch status %d body=%s", rec.Code, rec.Body.String())
	}
	malformed := url.Values{
		"action": {"save_choices"}, "revision": {"4"}, "job_id": {fmt.Sprint(jobID)},
		"choice": {"92002:make:blueprint:0"},
	}
	if rec := pipelineChoiceBatchPost(t, app, cookie, malformed, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed batch status %d body=%s", rec.Code, rec.Body.String())
	}
	foreign := url.Values{
		"action": {"save_choices"}, "revision": {"1"}, "job_id": {fmt.Sprint(jobID)},
		"choice": {"92002:make:blueprint:91002"},
	}
	if rec := pipelineChoiceBatchPost(t, app, otherCookie, foreign, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("foreign batch status %d body=%s", rec.Code, rec.Body.String())
	}
	cyclic := url.Values{
		"action": {"save_choices"}, "revision": {"4"}, "job_id": {fmt.Sprint(jobID)},
		"choice": {"92002:make:blueprint:91002", "92003:make:blueprint:91003"},
	}
	if rec := pipelineChoiceBatchPost(t, app, cookie, cyclic, true); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "cycle") {
		t.Fatalf("cyclic batch status %d body=%s", rec.Code, rec.Body.String())
	}
	afterRev, afterJobRev, afterChoices := pipelineChoiceBatchState(t, app, store, owner.ID, jobID)
	if afterRev != rev || afterJobRev != jobRev || len(afterChoices) != 2 ||
		afterChoices[92002] || !afterChoices[92003] {
		t.Fatalf("failed HTTP batches changed state: rev=%d job=%d choices=%v", afterRev, afterJobRev, afterChoices)
	}

	// Existing single actions remain available alongside the batch action.
	single := url.Values{
		"action": {"buy"}, "revision": {"4"}, "job_id": {fmt.Sprint(jobID)},
		"product_id": {"92003"},
	}
	rec = pipelineChoiceBatchPost(t, app, cookie, single, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revision":5`) {
		t.Fatalf("single action after batch: %d %s", rec.Code, rec.Body.String())
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("batch choice HTTP made %d outbound ESI calls", calls)
	}
}
