package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	apppipelines "evesynapse/internal/app/pipelines"
	"evesynapse/internal/pipeline"
)

type optimizePreviewResponse struct {
	Current   string `json:"current"`
	Optimized string `json:"optimized"`
	Savings   string `json:"savings"`
	Exact     bool   `json:"exact"`
	Changes   []struct {
		Name string `json:"name"`
		From string `json:"from"`
		To   string `json:"to"`
	} `json:"changes"`
	Token   string `json:"token"`
	Warning string `json:"warning"`
}

func seedPipelineOptimizeSDE(t *testing.T, app *Application) {
	t.Helper()
	materialCostSeedSDE(t, app)
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (94201,'Epic Cost Alloy Blueprint',25,1),(95201,'Epic Cost Ore',25,1)
		 ON CONFLICT (type_id) DO NOTHING`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES (94201,93201,1,600,false)
		 ON CONFLICT (blueprint_type_id) DO NOTHING`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES (94201,95201,2)
		 ON CONFLICT (blueprint_type_id,material_type_id) DO NOTHING`,
		`INSERT INTO sde_type_physics(type_id,portion_size,volume) VALUES (95201,1,0.5)
		 ON CONFLICT (type_id) DO UPDATE SET portion_size=EXCLUDED.portion_size,volume=EXCLUDED.volume`,
		`INSERT INTO market_station_stats(location_id,region_id,type_id,best_buy,best_sell,updated_at)
		 VALUES (60003760,10000002,95201,5,10,now())
		 ON CONFLICT (location_id,type_id) DO UPDATE SET
		 best_buy=EXCLUDED.best_buy,best_sell=EXCLUDED.best_sell,updated_at=EXCLUDED.updated_at`,
		`INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES (95201,0,0)
		 ON CONFLICT (type_id) DO UPDATE SET adjusted_price=EXCLUDED.adjusted_price`,
	} {
		if _, err := app.pool.Exec(context.Background(), query); err != nil {
			t.Fatalf("seed optimization SDE/prices: %v\n%s", err, query)
		}
	}
}

func TestPipelineOptimizePreviewApplyHTTPRegression(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	seedFacilitySelectionSDE(t, app)
	step10SeedSDE(t, app)
	seedPipelineOptimizeSDE(t, app)

	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID
	facilityID := materialCostFacility(t, app, ownerID, "Optimize Site", step10StationA, 0, 1, 0)
	store := pipeline.Store{Pool: app.pool, ResolveSite: apppipelines.ResolveSite}
	queueRevision, _, err := store.List(ctx, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := store.CreateValidated(ctx, ownerID, queueRevision, pipeline.Definition{
		Name: "Optimize regression", Mode: "build_new",
		Targets: []pipeline.Target{{
			ProductID: materialCostProductID, RecipeKind: "blueprint", RecipeID: materialCostBlueprintID,
			RunsPerLine: 1, Lines: 1, FacilityID: &facilityID,
		}},
	})
	if err != nil {
		t.Fatalf("create optimize job: %v", err)
	}
	rev, jobRev, choices := pipelineChoiceBatchState(t, app, store, ownerID, jobID)
	if len(choices) != 0 {
		t.Fatalf("initial choices = %+v, want none", choices)
	}
	settingsBefore := materialCostLoadSettings(t, app, ownerID)
	ownerCookie := sessionCookie(t, app, ownerID, 0, "")
	otherCookie := sessionCookie(t, app, other.ID, 0, "")
	const optimizePath = "/industry/pipelines/optimize"
	previewForm := url.Values{
		"job": {fmt.Sprint(jobID)}, "revision": {fmt.Sprint(rev)}, "action": {"preview"},
	}
	applyForm := url.Values{
		"job": {fmt.Sprint(jobID)}, "revision": {fmt.Sprint(rev)},
		"action": {"apply"}, "token": {""},
	}

	// Preview finds Buy -> Make for the alloy: buying 3 alloy at 130 is 390,
	// while making 3 from 6 ore at 10 is 60; gas is 500 both ways. Fees are
	// zero because adjusted prices are zero. 890 -> 560, saving 330.
	code, body := postForm(t, app, ownerCookie, optimizePath, previewForm)
	if code != http.StatusOK {
		t.Fatalf("preview status = %d body=%s", code, body)
	}
	var preview optimizePreviewResponse
	if err := json.Unmarshal([]byte(body), &preview); err != nil {
		t.Fatalf("decode preview %q: %v", body, err)
	}
	if preview.Current != "890.00 ISK" || preview.Optimized != "560.00 ISK" ||
		preview.Savings != "330.00 ISK" || !preview.Exact || preview.Token == "" ||
		len(preview.Changes) != 1 {
		t.Fatalf("preview = %+v", preview)
	}
	change := preview.Changes[0]
	if change.From != "Buy" || change.To != "Make" || !strings.Contains(change.Name, "93201") {
		t.Fatalf("preview change = %+v", change)
	}

	// Preview is read-only: no saved Make/Buy choice, job or queue revision
	// change, and no material settings change.
	checkUnchanged := func(label string) {
		t.Helper()
		gotRev, gotJobRev, gotChoices := pipelineChoiceBatchState(t, app, store, ownerID, jobID)
		if gotRev != rev || gotJobRev != jobRev || len(gotChoices) != 0 {
			t.Fatalf("%s wrote state: rev %d->%d job %d->%d choices=%+v",
				label, rev, gotRev, jobRev, gotJobRev, gotChoices)
		}
		if got := materialCostLoadSettings(t, app, ownerID); got.Revision != settingsBefore.Revision {
			t.Fatalf("%s changed material settings revision %d->%d", label, settingsBefore.Revision, got.Revision)
		}
	}
	checkUnchanged("preview")

	// Stale revision is rejected as optimistic conflict without writes.
	stalePreview := url.Values{
		"job": {fmt.Sprint(jobID)}, "revision": {fmt.Sprint(rev - 1)}, "action": {"preview"},
	}
	if code, _ := postForm(t, app, ownerCookie, optimizePath, stalePreview); code != http.StatusConflict {
		t.Fatalf("stale preview status = %d, want 409", code)
	}
	checkUnchanged("stale preview")

	// Foreign account cannot preview the owned job or redeem its token.
	if code, _ := postForm(t, app, otherCookie, optimizePath, previewForm); code != http.StatusNotFound {
		t.Fatalf("foreign preview status = %d, want 404", code)
	}
	foreignApply := url.Values{
		"job": {fmt.Sprint(jobID)}, "revision": {fmt.Sprint(rev)},
		"action": {"apply"}, "token": {preview.Token},
	}
	if code, _ := postForm(t, app, otherCookie, optimizePath, foreignApply); code != http.StatusConflict {
		t.Fatalf("foreign apply status = %d, want 409", code)
	}
	checkUnchanged("foreign requests")

	applyForm.Set("token", preview.Token)
	// A market refresh does not change queue revision. Re-price inside
	// the write transaction and roll back if the preview is out of date.
	setOrePrice := func(price int) {
		t.Helper()
		if _, err := app.pool.Exec(ctx, `UPDATE market_station_stats SET best_sell=$1 WHERE location_id=60003760 AND type_id=95201`, price); err != nil {
			t.Fatal(err)
		}
	}
	setOrePrice(1000)
	if code, _ := postForm(t, app, ownerCookie, optimizePath, applyForm); code != http.StatusConflict {
		t.Fatalf("changed-price apply status = %d, want 409", code)
	}
	checkUnchanged("stale cost")
	setOrePrice(10)
	code, body = postForm(t, app, ownerCookie, optimizePath, applyForm)
	if code != http.StatusOK {
		t.Fatalf("apply status = %d body=%s", code, body)
	}
	var applied struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal([]byte(body), &applied); err != nil || !applied.OK {
		t.Fatalf("apply response = %q err=%v", body, err)
	}
	appliedRev, appliedJobRev, appliedChoices := pipelineChoiceBatchState(t, app, store, ownerID, jobID)
	if appliedRev <= rev || appliedJobRev <= jobRev || !appliedChoices[materialCostPartID] {
		t.Fatalf("stored choices after apply: rev %d->%d job %d->%d choices=%+v",
			rev, appliedRev, jobRev, appliedJobRev, appliedChoices)
	}
	layout := pipelineChoiceBatchLayout(t, app, ownerID, jobID)
	made := false
	for _, step := range layout.Steps {
		if step.ProductID == materialCostPartID && !step.Root {
			made = true
		}
	}
	if !made {
		t.Fatalf("applied layout did not make alloy: steps=%+v", layout.Steps)
	}
	for _, edge := range layout.Edges {
		if edge.ProductID == materialCostPartID && edge.ProducerKey == "" {
			t.Fatalf("applied layout still buys alloy: %+v", edge)
		}
	}
	if got := materialCostLoadSettings(t, app, ownerID); got.Revision != settingsBefore.Revision {
		t.Fatalf("apply changed material settings revision %d->%d", settingsBefore.Revision, got.Revision)
	}

	// The old token/revision is stale after apply and cannot be replayed.
	if code, _ := postForm(t, app, ownerCookie, optimizePath, applyForm); code != http.StatusConflict {
		t.Fatalf("replayed apply status = %d, want 409", code)
	}
	replayNewRevision := url.Values{
		"job": {fmt.Sprint(jobID)}, "revision": {fmt.Sprint(appliedRev)},
		"action": {"apply"}, "token": {preview.Token},
	}
	if code, _ := postForm(t, app, ownerCookie, optimizePath, replayNewRevision); code != http.StatusConflict {
		t.Fatalf("old token on new revision status = %d, want 409", code)
	}

	// A fresh preview at the new revision finds no further Make/Buy changes.
	freshPreview := url.Values{
		"job": {fmt.Sprint(jobID)}, "revision": {fmt.Sprint(appliedRev)}, "action": {"preview"},
	}
	code, body = postForm(t, app, ownerCookie, optimizePath, freshPreview)
	if code != http.StatusOK {
		t.Fatalf("fresh preview status = %d body=%s", code, body)
	}
	var after optimizePreviewResponse
	if err := json.Unmarshal([]byte(body), &after); err != nil {
		t.Fatalf("decode fresh preview %q: %v", body, err)
	}
	if after.Current != "560.00 ISK" || len(after.Changes) != 0 || after.Token != "" {
		t.Fatalf("fresh preview after apply = %+v", after)
	}
}
