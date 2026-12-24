package pipelines

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	"evesynapse/internal/pipeline"
)

func TestPipelineSwapCommitDoesNotRender(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, pagePath+"?job=1", nil)
	req.Header.Set("X-Swap-Commit", "1")
	rec := httptest.NewRecorder()
	(page{}).show(rec, req)
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("commit: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSavedPlanPoolSwitchAndInvalidation(t *testing.T) {
	ctx := t.Context()
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	store := newFinishStockStore(pool)
	user := createPipelinesTestUser(t, pool)
	p, _ := savedPlanHTTPPage(pool, user, store)
	p.reservations = module.NewViewCache[pipeline.SavedPlanPool](time.Minute, 4)
	for _, name := range []string{"queue", "saved a", "saved b"} {
		savedPlanHTTPJob(t, store, user, name)
	}
	revision, jobs := savedPlanListIDs(t, store, user)
	jobs[1].Saved, jobs[2].Saved = true, true
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err = tx.Exec(ctx, `INSERT INTO sde_meta(key,value) VALUES('imported_at','v1') ON CONFLICT(key) DO UPDATE SET value='v1'`); err != nil {
		t.Fatal(err)
	}
	v := view{Jobs: jobs, Revision: revision, Selected: jobs[1], supply: []pipeline.SupplyLot{
		{TypeID: 92101, Quantity: 3, Kind: pipeline.Hangar, LocationID: 60003760, OwnerKind: "character", OwnerID: 7, HangarID: 60003760, SiteID: 60003760},
	}}
	key, err := reservationKey(ctx, tx, user, &v)
	if err != nil || key == "" {
		t.Fatalf("key %q: %v", key, err)
	}
	for _, idx := range []int{1, 2, 1} {
		v.Selected = jobs[idx]
		got, err := p.projectPage(ctx, tx, user, &v)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := p.reservations.Get(key); !ok {
			t.Fatal("missing pool")
		}
		want, err := store.ProjectQueuePage(ctx, tx, user, jobs, v.supply, jobs[idx].ID)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("switch to %d: stale projection or %v", idx, err)
		}
		got.StepLines[0][0].Runs++
	}
	assertMiss := func() {
		t.Helper()
		next, err := reservationKey(ctx, tx, user, &v)
		if err != nil || key == next {
			t.Fatalf("expected invalidation: %v", err)
		}
	}
	v.Revision++
	if next, err := reservationKey(ctx, tx, user, &v); err != nil || next != key {
		t.Fatalf("progress-only queue revision discarded the reservation pool: %v", err)
	}
	v.Jobs[0].Revision++
	assertMiss()
	v.Jobs[0].Revision--
	// A definition change must miss even without a job revision bump.
	for _, stmt := range []string{
		`INSERT INTO pipeline_recipe_choices(job_id,product_type_id,recipe_kind,recipe_id) VALUES($1,93101,'blueprint',94101)`,
		`INSERT INTO pipeline_overrides(job_id,product_type_id,facility_id) VALUES($1,93101,0)`,
	} {
		savepoint, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := savepoint.Exec(ctx, stmt, jobs[0].ID); err != nil {
			t.Fatal(err)
		}
		assertMiss()
		if err := savepoint.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	}
	v.supply[0].Quantity++
	assertMiss()
	v.supply[0].Quantity--
	v.Selected = jobs[0]
	assertMiss()
	for i := range 2 {
		v.supply[0].Quantity += int64(i)
		got, err := p.projectPage(ctx, tx, user, &v)
		if err != nil {
			t.Fatal(err)
		}
		want, err := store.ProjectQueuePage(ctx, tx, user, jobs, v.supply, v.Selected.ID)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("queued projection mismatch: %v", err)
		}
	}
	v.Selected = jobs[1]
	v.supply[0].Quantity--
	if _, err = tx.Exec(ctx, `UPDATE sde_meta SET value='v2' WHERE key='imported_at'`); err != nil {
		t.Fatal(err)
	}
	assertMiss()
}
