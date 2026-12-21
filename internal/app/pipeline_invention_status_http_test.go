package app

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestPipelineInventionStatusHTTPPersistsAndRespectsOwnershipRevision(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id)
		VALUES(691,'Source blueprint',1,1),(11401,'Jaguar blueprint',1,1),(11535,'Jaguar',1,1),
		(34201,'Accelerant Decryptor',1,1304);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,max_production_limit,copying_time_seconds,invention_time_seconds,is_reaction)
		VALUES(11401,11535,1,60,100,0,0,false),(691,691,1,60,10,120,600,false);
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		VALUES(11401,34,100);
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability)
		VALUES(691,11401,1,0.3);
		INSERT INTO sde_invention_materials(blueprint_type_id,material_type_id,quantity)
		VALUES(691,20416,2);
		INSERT INTO sde_type_attributes(type_id,attribute_id,value)
		VALUES(34201,1112,1.2),(34201,1113,2),(34201,1114,10),(34201,1124,1)`)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	form := url.Values{"action": {"create"}, "revision": {"1"}, "name": {"Jaguar"}, "mode": {"build_new"},
		"product_id": {"11535"}, "recipe_kind": {"blueprint"}, "recipe_id": {"11401"},
		"runs": {"1"}, "lines": {"1"}, "target_me": {""}, "target_decryptor": {""}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", form); code != http.StatusSeeOther {
		t.Fatalf("create %d %s", code, body)
	}
	store := pipeline.Store{Pool: app.pool}
	rev, jobs, err := store.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 {
		t.Fatalf("list jobs = %+v, %v", jobs, err)
	}
	jobID := jobs[0].ID
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	layout, err := pipeline.BuildJobLayout(ctx, tx, user.ID, jobID)
	if err != nil {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	if len(layout.Science) != 1 {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("science = %+v", layout.Science)
	}
	operationKey := pipeline.InventionOperationKey(layout.Science[0])
	tx.Rollback(ctx) //nolint:errcheck

	statusPost := func(cookie *http.Cookie, revision, job int64, key, status string) (int, string) {
		t.Helper()
		return postForm(t, app, cookie, "/industry/pipelines/?job="+strconv.FormatInt(job, 10)+"&view=purchase", url.Values{
			"action": {"invention_status"}, "revision": {strconv.FormatInt(revision, 10)}, "job_id": {strconv.FormatInt(job, 10)},
			"operation_key": {key}, "status": {status},
		})
	}
	readStatus := func(userID int64) string {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		statuses, err := pipeline.ReadInventionStatuses(ctx, tx, userID, jobID)
		if err != nil {
			t.Fatal(err)
		}
		if status := statuses[operationKey]; status != "" {
			return status
		}
		return pipeline.InventionStatusNotStarted
	}
	for _, status := range []string{
		pipeline.InventionStatusStarted,
		pipeline.InventionStatusPaused,
		pipeline.InventionStatusStarted,
		pipeline.InventionStatusFinished,
	} {
		code, body := statusPost(cookie, rev, jobID, operationKey, status)
		if code != http.StatusSeeOther {
			t.Fatalf("POST %s = %d %s", status, code, body)
		}
		rev++
		if got := readStatus(user.ID); got != status {
			t.Fatalf("stored status after %s = %q", status, got)
		}
	}
	if code, body := getPage(t, app, cookie, "/industry/pipelines/?job="+strconv.FormatInt(jobID, 10)+"&view=purchase"); code != http.StatusOK {
		t.Fatalf("GET pipeline %d %s", code, body)
	}
	// Stale revision and invalid requests leave the stored state untouched.
	if code, _ := statusPost(cookie, rev-1, jobID, operationKey, pipeline.InventionStatusPaused); code != http.StatusBadRequest {
		t.Fatalf("stale revision POST = %d, want 400", code)
	}
	if code, _ := statusPost(cookie, rev, jobID, "invention:v1;unknown", pipeline.InventionStatusPaused); code != http.StatusBadRequest {
		t.Fatalf("unknown operation POST = %d, want 400", code)
	}
	if code, _ := statusPost(cookie, rev, jobID, operationKey, "running"); code != http.StatusBadRequest {
		t.Fatalf("invalid status POST = %d, want 400", code)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	otherCookie := sessionCookie(t, app, other.ID, 0, "")
	otherRev, _, err := store.List(ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := statusPost(otherCookie, otherRev, jobID, operationKey, pipeline.InventionStatusPaused); code != http.StatusBadRequest {
		t.Fatalf("foreign job POST = %d, want 400", code)
	}
	if got := readStatus(user.ID); got != pipeline.InventionStatusFinished {
		t.Fatalf("rejected requests changed status to %q", got)
	}
	// Reset clears the persisted row.
	if code, body := statusPost(cookie, rev, jobID, operationKey, pipeline.InventionStatusNotStarted); code != http.StatusSeeOther {
		t.Fatalf("reset POST = %d %s", code, body)
	}
	rev++
	if got := readStatus(user.ID); got != pipeline.InventionStatusNotStarted {
		t.Fatalf("status after reset = %q, want not_started", got)
	}
	// A merge moves the owning job and keeps its manual invention state.
	if code, body := statusPost(cookie, rev, jobID, operationKey, pipeline.InventionStatusPaused); code != http.StatusSeeOther {
		t.Fatalf("pause before merge = %d %s", code, body)
	}
	keep, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.mergeAccounts(ctx, user.ID, keep.ID); err != nil {
		t.Fatalf("merge accounts: %v", err)
	}
	if got := readStatus(keep.ID); got != pipeline.InventionStatusPaused {
		t.Fatalf("status on kept account after merge = %q, want paused", got)
	}
	if got := readStatus(user.ID); got != pipeline.InventionStatusNotStarted {
		t.Fatalf("source account still reads merged status %q", got)
	}
}
