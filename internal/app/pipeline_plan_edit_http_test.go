package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestPipelineEditPlanStepHTTP(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id) VALUES
		 (91001,'Target Blueprint',1,0),(92001,'Target Product',1,0),
		 (91002,'T2 Intermediate Blueprint',1,0),(92002,'T2 Intermediate',1,0),
		 (94001,'Raw Material',1,0),(91101,'T1 Origin Blueprint',1,0);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91001,92001,1,600,false),(91002,92002,1,600,false);
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,92002,1),(91002,94001,3);
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES
		 (91101,91002,10,0.34)`)
	if err != nil {
		t.Fatal(err)
	}
	store := pipeline.Store{Pool: app.pool}
	jobID, err := store.CreateValidated(ctx, user.ID, 1, pipeline.Definition{
		Name: "T2s", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 20, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err := store.List(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveIntermediateChoices(ctx, user.ID, rev, jobID, []pipeline.IntermediateChoice{{
		ProductID: 92002,
		Route:     &pipeline.Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002},
	}}); err != nil {
		t.Fatal(err)
	}
	rev++
	cookie := sessionCookie(t, app, user.ID, 0, "")
	form := url.Values{
		"action": {"edit_plan_step"}, "revision": {fmt.Sprintf("%d", rev)}, "job_id": {fmt.Sprintf("%d", jobID)},
		"product_id": {"92002"}, "target_id": {"0"}, "runs_per_line": {"5"}, "me": {"2"}, "te": {"4"},
	}
	req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("edit_plan_step status = %d body=%s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != fmt.Sprintf("/industry/pipelines/?job=%d&view=plan#pipeline-plan", jobID) {
		t.Fatalf("edit_plan_step redirect = %q", loc)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	layout, err := store.BuildJobLayout(ctx, tx, user.ID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	var step pipeline.Step
	for _, candidate := range layout.Steps {
		if !candidate.Root && candidate.ProductID == 92002 {
			step = candidate
		}
	}
	var runs []int64
	for _, line := range layout.Lines {
		if line.StepKey == step.Key {
			runs = append(runs, line.Runs)
		}
	}
	if step.MaxRunsPerLine != 5 || step.ME != 2 || step.TE != 4 || !reflect.DeepEqual(runs, []int64{5, 5, 5, 5}) {
		t.Fatalf("edited HTTP step = %+v runs=%v", step, runs)
	}
}
