package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/industryrules"
	"evesynapse/internal/pipeline"
)

func TestPipelineStoreQueueOwnershipAndRevision(t *testing.T) {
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
	if rev, jobs, err := s.List(ctx, owner.ID); err != nil || rev != 1 || len(jobs) != 0 {
		t.Fatalf("empty queue: %d %v %v", rev, jobs, err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults
		(user_id,recipe_kind,recipe_id,material_efficiency,max_runs_per_line)
		VALUES ($1,'blueprint',2,10,20),($1,'blueprint',999,5,15)`, owner.ID); err != nil {
		t.Fatal(err)
	}
	d := pipeline.Definition{Name: "First", Mode: "build_new", MaxDepth: 4, Targets: []pipeline.Target{
		{ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 3, Lines: 4},
		{ProductID: 5, RecipeKind: "planetary", RecipeID: 6, RunsPerLine: 1, Lines: 1},
	}}
	first, err := s.Create(ctx, owner.ID, 1, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE pipeline_blueprint_defaults SET material_efficiency=1 WHERE user_id=$1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, jobs, err := s.List(ctx, owner.ID); err != nil || len(jobs) != 1 ||
		!strings.Contains(string(jobs[0].Defaults), `"material_efficiency": 10`) || !strings.Contains(string(jobs[0].Defaults), `"recipe_id": 999`) {
		t.Fatalf("copied blueprint defaults changed: %+v %v", jobs, err)
	}
	if _, err := s.Create(ctx, owner.ID, 1, d); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale create: %v", err)
	}
	second, err := s.Create(ctx, owner.ID, 2, d)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := s.Create(ctx, other.ID, 1, d)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Reorder(ctx, owner.ID, 3, []int64{first, foreign}); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("foreign ID: %v", err)
	}
	if err := s.Reorder(ctx, owner.ID, 3, []int64{first, first}); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("duplicate ID: %v", err)
	}
	if err := s.Reorder(ctx, owner.ID, 3, []int64{second, first}); err != nil {
		t.Fatal(err)
	}
	if rev, jobs, err := s.List(ctx, owner.ID); err != nil || rev != 4 || len(jobs) != 2 || jobs[0].ID != second || len(jobs[1].Targets) != 2 {
		t.Fatalf("queue read: %d %+v %v", rev, jobs, err)
	}
	var firstPosition, secondPosition, count int64
	if err := app.pool.QueryRow(ctx, `SELECT
		(SELECT position FROM pipeline_jobs WHERE id=$1),
		(SELECT position FROM pipeline_jobs WHERE id=$2),
		(SELECT count(*) FROM pipeline_targets WHERE job_id=$1)`, first, second).Scan(&firstPosition, &secondPosition, &count); err != nil {
		t.Fatal(err)
	}
	if firstPosition != 1 || secondPosition != 0 || count != 2 {
		t.Fatalf("positions %d %d, targets %d", firstPosition, secondPosition, count)
	}
	if err := s.Reorder(ctx, owner.ID, 3, []int64{first, second}); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale reorder: %v", err)
	}
	if err := s.Delete(ctx, owner.ID, 4, foreign); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign deletion: %v", err)
	}
	d.Name = "Updated"
	d.Targets = d.Targets[:1]
	if err := s.Update(ctx, owner.ID, 4, foreign, d); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign edit: %v", err)
	}
	if err := s.Update(ctx, owner.ID, 4, first, d); err != nil {
		t.Fatal(err)
	}
	if rev, jobs, err := s.List(ctx, owner.ID); err != nil || rev != 5 || jobs[1].Name != "Updated" || jobs[1].Revision != 2 || len(jobs[1].Targets) != 1 ||
		!strings.Contains(string(jobs[1].Defaults), `"material_efficiency": 10`) {
		t.Fatalf("updated job: %d %+v %v", rev, jobs, err)
	}
	if err := s.Delete(ctx, owner.ID, 5, first); err != nil {
		t.Fatal(err)
	}
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_targets WHERE job_id=$1`, first).Scan(&count); err != nil || count != 0 {
		t.Fatalf("target cascade: %d %v", count, err)
	}
}

func TestPipelineRigCatalogUsesDogmaAndSecurityDefaults(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, query := range []string{
		`INSERT INTO sde_industry_filters(filter_id,name) VALUES(5,'frigates')`,
		`INSERT INTO sde_industry_filter_members(filter_id,member_kind,member_id) VALUES(5,'group',25)`,
		`INSERT INTO sde_industry_modifiers(type_id,activity,dimension,attribute_id,filter_id) VALUES(37154,'manufacturing','material',2544,5)`,
		`INSERT INTO sde_type_effects(type_id,effect_id) VALUES(37154,6812)`,
		`INSERT INTO sde_effect_modifiers(effect_id,domain,func,modified_attr,modifying_attr,operation) VALUES(6812,'structureID','ItemModifier',2544,2594,6)`,
		`INSERT INTO sde_attribute_types(attribute_id,default_value) VALUES(2355,1),(2356,1),(2357,1)`,
		`INSERT INTO sde_type_attributes(type_id,attribute_id,value) VALUES(37154,2594,-2),(37154,2356,1.9)`,
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	mods, err := industryfac.RigCatalog(ctx, tx, []int64{37154}, "low")
	if err != nil {
		t.Fatal(err)
	}
	factors, err := industryrules.RigFactors(industryrules.Product{TypeID: 587, GroupID: 25, CategoryID: 6}, "manufacturing", mods)
	if err != nil || math.Abs(factors.Material-0.962) > 1e-9 {
		t.Fatalf("low-sec factors %+v: %v", factors, err)
	}
	mods, err = industryfac.RigCatalog(ctx, tx, []int64{37154}, "high")
	if err != nil || len(mods) != 1 || mods[0].SecurityMult != 1 {
		t.Fatalf("default high-sec multiplier %+v: %v", mods, err)
	}
	if _, err := industryfac.RigCatalog(ctx, tx, []int64{99999}, "high"); err == nil {
		t.Fatal("unknown rig accepted")
	}
}

func TestPipelineQueueMergePreservesOrderAndInvalidatesRevisions(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	kept, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	source, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_blueprint_defaults(user_id,recipe_kind,recipe_id,material_efficiency)
		VALUES ($1,'blueprint',2,10),($2,'blueprint',2,1),($2,'reaction',3,4)`, kept.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	d := pipeline.Definition{Name: "Job", Mode: "build_new", Targets: []pipeline.Target{{ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 1, Lines: 1}}}
	a, err := s.Create(ctx, kept.ID, 1, d)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Create(ctx, source.ID, 1, d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.mergeAccounts(ctx, source.ID, kept.ID); err != nil {
		t.Fatal(err)
	}
	var ownerA, ownerB, positionA, positionB, revisionA, revisionB int64
	err = app.pool.QueryRow(ctx, `SELECT
		(SELECT user_id FROM pipeline_jobs WHERE id=$1), (SELECT user_id FROM pipeline_jobs WHERE id=$2),
		(SELECT position FROM pipeline_jobs WHERE id=$1), (SELECT position FROM pipeline_jobs WHERE id=$2),
		(SELECT revision FROM pipeline_queues WHERE user_id=$3), (SELECT revision FROM pipeline_queues WHERE user_id=$4)`,
		a, b, kept.ID, source.ID).Scan(&ownerA, &ownerB, &positionA, &positionB, &revisionA, &revisionB)
	if err != nil || ownerA != kept.ID || ownerB != kept.ID || positionA != 0 || positionB != 1 || revisionA != 3 || revisionB != 3 {
		t.Fatalf("merge owner %d/%d position %d/%d revision %d/%d: %v", ownerA, ownerB, positionA, positionB, revisionA, revisionB, err)
	}
	if err := s.Reorder(ctx, kept.ID, 2, []int64{b, a}); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("merge did not invalidate queue revision: %v", err)
	}
	var me, defaults int
	if err := app.pool.QueryRow(ctx, `SELECT
		(SELECT material_efficiency FROM pipeline_blueprint_defaults WHERE user_id=$1 AND recipe_kind='blueprint' AND recipe_id=2),
		(SELECT count(*) FROM pipeline_blueprint_defaults WHERE user_id=$1)`, kept.ID).Scan(&me, &defaults); err != nil || me != 10 || defaults != 2 {
		t.Fatalf("merged defaults me=%d count=%d: %v", me, defaults, err)
	}
}

func TestPipelineConcurrentCreatesUseOneRevision(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	d := pipeline.Definition{Name: "Concurrent", Mode: "build_new", Targets: []pipeline.Target{{ProductID: 1, RecipeKind: "blueprint", RecipeID: 2, RunsPerLine: 1, Lines: 1}}}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-start
			_, err := s.Create(ctx, owner.ID, 1, d)
			results <- err
		}()
	}
	close(start)
	success, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			success++
		} else if errors.Is(err, pipeline.ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	rev, jobs, err := s.List(ctx, owner.ID)
	if err != nil || success != 1 || conflicts != 1 || rev != 2 || len(jobs) != 1 {
		t.Fatalf("success %d conflict %d revision %d jobs %d: %v", success, conflicts, rev, len(jobs), err)
	}
}

func TestPipelineResolveSelectedSDERoutes(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, statement := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES(91001,'Blueprint',1),(91002,'Formula',1),(91003,'Hidden formula',0),
		 (91004,'Missing reaction formula',1),(92001,'Product one',1),(92002,'Product two',1),(92003,'Product three',1),
		 (92004,'Reaction product',1),(92005,'Planetary product',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction,manufacturing_time_seconds)
		 VALUES(91001,92001,2,false,600),(91002,92002,3,true,3600),(91003,92003,1,true,60),(91004,92004,1,true,0)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(91001,93001,4),(91002,93002,5),(91003,93003,1),(91004,93003,1)`,
		`INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES(94001,'Example schematic',1800)`,
		`INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity)
		 VALUES(94001,93003,true,6),(94001,92003,false,1),(95001,93003,true,1),(95001,92005,false,1)`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	observed, err := pipeline.ProductionRecipes(ctx, tx, []int64{91001, 91002, 91003, 99999})
	if err != nil || len(observed) != 3 || observed[91001].PerRun != 2 ||
		observed[91001].Reaction || !observed[91002].Reaction || observed[91003].ProductID != 92003 {
		t.Fatalf("observed production recipes %+v: %v", observed, err)
	}
	if _, err := pipeline.ProductionRecipes(ctx, tx, []int64{0}); err == nil {
		t.Fatal("invalid observed blueprint accepted")
	}
	routes := []pipeline.Route{{ProductID: 92001, Kind: "blueprint", RecipeID: 91001},
		{ProductID: 92002, Kind: "reaction", RecipeID: 91002}, {ProductID: 92003, Kind: "planetary", RecipeID: 94001}}
	discovered, err := pipeline.DiscoverRoutes(ctx, tx, []int64{92001, 92002, 92003})
	if err != nil || len(discovered) != 3 {
		t.Fatalf("discovered routes %+v: %v", discovered, err)
	}
	recipes, err := pipeline.ResolveRoutes(ctx, tx, routes)
	if err != nil || len(recipes) != 3 || recipes[0].Output != 2 || recipes[1].Inputs[0].Quantity != 5 || recipes[2].Inputs[0].Quantity != 6 {
		t.Fatalf("recipes %+v: %v", recipes, err)
	}
	one, err := pipeline.ResolveRoutes(ctx, tx, routes[:1])
	if err != nil {
		t.Fatal(err)
	}
	gross, err := pipeline.Gross([]pipeline.Ingredient{{TypeID: 92001, Quantity: 3}}, one)
	if err != nil || len(gross) != 2 || gross[0].Runs != 2 || gross[1].Intermediate != 8 {
		t.Fatalf("resolved gross graph %+v: %v", gross, err)
	}
	for _, invalid := range [][]pipeline.Route{
		{{ProductID: 92001, Kind: "reaction", RecipeID: 91001}},
		{{ProductID: 92003, Kind: "reaction", RecipeID: 91003}},
		{{ProductID: 92001, Kind: "blueprint", RecipeID: 91001}, {ProductID: 92001, Kind: "blueprint", RecipeID: 91001}},
	} {
		if _, err := pipeline.ResolveRoutes(ctx, tx, invalid); err == nil {
			t.Fatalf("accepted invalid route %+v", invalid)
		}
	}
	for _, tc := range []struct {
		name  string
		route pipeline.Route
		want  string
	}{
		{"missing reaction duration", pipeline.Route{ProductID: 92004, Kind: "reaction", RecipeID: 91004}, "no stored duration"},
		{"missing schematic cycle time", pipeline.Route{ProductID: 92005, Kind: "planetary", RecipeID: 95001}, "no stored cycle time"},
	} {
		if _, err := pipeline.ResolveRoutes(ctx, tx, []pipeline.Route{tc.route}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

func TestPipelineEditorValidatesAndScopesQueue(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published) VALUES(91001,'Blueprint',1),(92001,'Example product',1),
		(91002,'Component blueprint',1),(93001,'Example component',1),(94001,'Raw material',1);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES(91001,92001,2,false),(91002,93001,1,false);
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES(91001,93001,4),(91002,94001,3)`); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	code, body := getPage(t, app, cookie, "/industry/pipelines/")
	if code != http.StatusOK || !strings.Contains(body, "New job") {
		t.Fatalf("empty editor %d %s", code, body)
	}
	code, body = getPage(t, app, cookie, "/industry/pipelines/?find=Example")
	if code != http.StatusOK || !strings.Contains(body, "Example product") || !strings.Contains(body, `data-product="92001"`) {
		t.Fatalf("recipe search %d %s", code, body)
	}
	code, body = getPage(t, app, cookie, "/industry/pipelines/search?q=Example")
	if code != http.StatusOK || !strings.Contains(body, `"ProductID":92001`) || !strings.Contains(body, `"RecipeID":91001`) {
		t.Fatalf("live recipe search %d %s", code, body)
	}
	form := url.Values{"action": {"create"}, "revision": {"1"}, "name": {"Batch"}, "mode": {"build_new"},
		"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"}, "runs": {"2"}, "lines": {"3"}}
	code, body = postForm(t, app, cookie, "/industry/pipelines/", form)
	if code != http.StatusSeeOther {
		t.Fatalf("create %d %s", code, body)
	}
	var jobID int64
	if err := app.pool.QueryRow(ctx, `SELECT id FROM pipeline_jobs WHERE user_id=$1`, user.ID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	code, body = getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d", jobID))
	if code != http.StatusOK || !strings.Contains(body, "Example product") || !strings.Contains(body, "<h3>Plan</h3>") ||
		!strings.Contains(body, `<h2>Batch</h2>`) || strings.Contains(body, "<h2>New job</h2>") ||
		strings.Contains(body, "Maximum depth") || strings.Contains(body, "data-pipeline-make") {
		t.Fatalf("selected Plan %d %s", code, body)
	}
	for _, fragment := range []string{
		`data-pipeline-cards-panel`, `data-pipeline-cards-form`, `data-pipeline-card-product="92001"`,
		`data-pipeline-cards-save`, `name="target_id"`, `name="product_id"`, `name="recipe_kind"`, `name="recipe_id"`,
		`name="runs"`, `name="lines"`, `name="target_me"`, `name="target_te"`,
		`name="target_facility"`, `name="target_decryptor"`,
		`/types/92001/icon?size=32`,
	} {
		if !strings.Contains(body, fragment) {
			t.Fatalf("selected target cards missing %q", fragment)
		}
	}
	for _, field := range []string{`name="runs"`, `name="lines"`, `name="target_me"`, `name="target_te"`, `name="target_facility"`, `name="target_decryptor"`} {
		if count := strings.Count(body, field); count != 1 {
			t.Fatalf("selected job renders %s %d times, want one target card editor only", field, count)
		}
	}
	for _, old := range []string{`<h2>Final products</h2>`, `Save changes`, `<section class="l-panel pipeline-editor">`} {
		if strings.Contains(body, old) {
			t.Fatalf("selected job still renders old bottom editor %q", old)
		}
	}
	code, body = getPage(t, app, cookie, "/industry/pipelines/?new=1")
	if code != http.StatusOK || !strings.Contains(body, "<h2>New job</h2>") || !strings.Contains(body, "Create job") ||
		strings.Contains(body, `data-pipeline-cards-panel`) || !strings.Contains(body, `name="runs"`) {
		t.Fatalf("new job editor %d %s", code, body)
	}
	code, body = getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID))
	if code != http.StatusOK || !strings.Contains(body, "<h3>Breakdown</h3>") || !strings.Contains(body, "Example component") ||
		!strings.Contains(body, `data-pipeline-make`) || !strings.Contains(body, `type="hidden" name="recipe" value="blueprint:91002"`) {
		t.Fatalf("selected Breakdown %d %s", code, body)
	}
	if strings.Contains(body, "Edit job</a>") || strings.Contains(body, `<select name="recipe"`) {
		t.Fatal("single-recipe editor should not require an edit step or recipe dropdown")
	}
	form.Set("revision", "2")
	form.Set("recipe_kind", "reaction")
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", form); code != http.StatusBadRequest || !strings.Contains(body, `value="92001"`) {
		t.Fatalf("mismatched route status %d, draft lost: %s", code, body)
	}
	makeComponent := url.Values{"action": {"make"}, "revision": {"2"}, "job_id": {fmt.Sprint(jobID)},
		"product_id": {"93001"}, "recipe": {"blueprint:91002"}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", makeComponent); code != http.StatusSeeOther {
		t.Fatalf("make intermediate %d %s", code, body)
	}
	if code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID)); code != http.StatusOK || !strings.Contains(body, "Raw material") {
		t.Fatalf("expanded Breakdown %d %s", code, body)
	}
	for _, tc := range []struct {
		action, revision, want string
	}{
		{"buy", "3", `"revision":4`},
		{"make", "4", `"revision":5`},
	} {
		values := url.Values{"action": {tc.action}, "revision": {tc.revision}, "job_id": {fmt.Sprint(jobID)},
			"product_id": {"93001"}, "recipe": {"blueprint:91002"}}
		req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("consecutive %s: %d %s", tc.action, rec.Code, rec.Body.String())
		}
	}
	edit := url.Values{"action": {"update"}, "revision": {"1"}, "job_id": {fmt.Sprint(jobID)}, "name": {"Changed"}, "mode": {"stock_target"},
		"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"}, "runs": {"4"}, "lines": {"1"},
		"target_me": {"10"}, "target_te": {"20"}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", edit); code != http.StatusBadRequest || !strings.Contains(body, "queue changed") {
		t.Fatalf("stale edit %d %s", code, body)
	}
	edit.Set("revision", "5")
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", edit); code != http.StatusSeeOther {
		t.Fatalf("edit %d %s", code, body)
	}
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gross, _, err := pipeline.BuildJobGross(ctx, tx, user.ID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatal(err)
	}
	foundME := false
	for _, row := range gross {
		if row.TypeID == 93001 && row.Intermediate == 15 {
			foundME = true
		}
	}
	if !foundME {
		t.Fatalf("target ME did not change material calculation: %+v", gross)
	}
	if _, jobs, err := (pipeline.Store{Pool: app.pool}).List(ctx, user.ID); err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 ||
		jobs[0].Targets[0].MaterialEfficiency == nil || *jobs[0].Targets[0].MaterialEfficiency != 10 ||
		jobs[0].Targets[0].TimeEfficiency == nil || *jobs[0].Targets[0].TimeEfficiency != 20 {
		t.Fatalf("target ME/TE was not saved once: %+v %v", jobs, err)
	}
	otherCookie := sessionCookie(t, app, other.ID, 0, "")
	if code, _ := getPage(t, app, otherCookie, fmt.Sprintf("/industry/pipelines/?job=%d", jobID)); code != http.StatusNotFound {
		t.Fatalf("foreign read status %d", code)
	}
	foreignDelete := url.Values{"action": {"delete"}, "revision": {"1"}, "job_id": {fmt.Sprint(jobID)}}
	if code, _ := postForm(t, app, otherCookie, "/industry/pipelines/", foreignDelete); code != http.StatusBadRequest {
		t.Fatalf("foreign delete status %d", code)
	}
	ownDelete := url.Values{"action": {"delete"}, "revision": {"6"}, "job_id": {fmt.Sprint(jobID)}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", ownDelete); code != http.StatusSeeOther {
		t.Fatalf("delete %d %s", code, body)
	}
}

func TestPipelineSelectedTargetCardsRoundTripSavesMEAndTEOnce(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published) VALUES(91001,'Blueprint',1),(92001,'Card product',1),
		(91002,'Component blueprint',1),(93001,'Component',1),(94001,'Raw material',1);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES(91001,92001,2,false),(91002,93001,1,false);
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES(91001,93001,4),(91002,94001,3)`); err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	create := url.Values{
		"action": {"create"}, "revision": {"1"}, "name": {"Card round trip"}, "mode": {"build_new"},
		"product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
		"runs": {"2"}, "lines": {"3"}, "target_me": {"5"}, "target_te": {"7"},
		"target_facility": {""}, "target_decryptor": {""}, "target_origin": {""}, "target_science_mode": {""},
	}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", create); code != http.StatusSeeOther {
		t.Fatalf("create card job %d %s", code, body)
	}
	store := pipeline.Store{Pool: app.pool}
	revision, jobs, err := store.List(ctx, user.ID)
	if err != nil || len(jobs) != 1 || len(jobs[0].Targets) != 1 {
		t.Fatalf("created card job revision=%d jobs=%+v err=%v", revision, jobs, err)
	}
	job := jobs[0]
	target := job.Targets[0]
	if target.MaterialEfficiency == nil || *target.MaterialEfficiency != 5 ||
		target.TimeEfficiency == nil || *target.TimeEfficiency != 7 {
		t.Fatalf("created target ME/TE = %+v", target)
	}
	code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d", job.ID))
	if code != http.StatusOK || !strings.Contains(body, `data-pipeline-card-product="92001"`) ||
		step3Hidden(body, "target_id") != fmt.Sprint(target.ID) || step3Hidden(body, "job_id") != fmt.Sprint(job.ID) ||
		step3Hidden(body, "target_me") != "5" || step3Hidden(body, "target_te") != "7" ||
		step3Hidden(body, "runs") != "2" || step3Hidden(body, "lines") != "3" {
		t.Fatalf("selected target card controls %d %s", code, body)
	}
	for _, field := range []string{`name="runs"`, `name="lines"`, `name="target_me"`, `name="target_te"`, `name="target_facility"`, `name="target_decryptor"`} {
		if count := strings.Count(body, field); count != 1 {
			t.Fatalf("selected job renders %s %d times, want one target card editor only", field, count)
		}
	}
	update := url.Values{
		"action": {"update"}, "revision": {fmt.Sprint(revision)}, "job_id": {fmt.Sprint(job.ID)},
		"view": {"plan"}, "name": {job.Name}, "mode": {job.Mode},
		"target_id": {fmt.Sprint(target.ID)}, "product_id": {"92001"}, "recipe_kind": {"blueprint"}, "recipe_id": {"91001"},
		"runs": {"4"}, "lines": {"2"}, "target_me": {"8"}, "target_te": {"12"},
		"target_facility": {""}, "target_decryptor": {""}, "target_origin": {""}, "target_science_mode": {""},
	}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", update); code != http.StatusSeeOther {
		t.Fatalf("update target card %d %s", code, body)
	}
	nextRevision, jobsAfter, err := store.List(ctx, user.ID)
	if err != nil || nextRevision != revision+1 || len(jobsAfter) != 1 || len(jobsAfter[0].Targets) != 1 {
		t.Fatalf("updated card job revision=%d jobs=%+v err=%v", nextRevision, jobsAfter, err)
	}
	saved := jobsAfter[0].Targets[0]
	if saved.ID != target.ID || saved.ProductID != 92001 || saved.RunsPerLine != 4 || saved.Lines != 2 ||
		saved.MaterialEfficiency == nil || *saved.MaterialEfficiency != 8 ||
		saved.TimeEfficiency == nil || *saved.TimeEfficiency != 12 {
		t.Fatalf("saved target after one card update = %+v", saved)
	}
	var targetCount int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_targets WHERE job_id=$1`, job.ID).Scan(&targetCount); err != nil || targetCount != 1 {
		t.Fatalf("target count after one card update = %d err=%v", targetCount, err)
	}
	code, body = getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d", job.ID))
	if code != http.StatusOK || step3Hidden(body, "runs") != "4" || step3Hidden(body, "lines") != "2" ||
		step3Hidden(body, "target_me") != "8" || step3Hidden(body, "target_te") != "12" ||
		strings.Count(body, `data-pipeline-card-product=`) != 1 {
		t.Fatalf("updated target card controls %d %s", code, body)
	}
}

func TestPipelineBlueprintDefaultValidatesOwnershipAndSDE(t *testing.T) {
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
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,published,group_id)
		VALUES(91000,'Origin blueprint',1,1),(91001,'Blueprint',1,1),(91002,'Formula',1,1),(34201,'Decryptor',1,1304);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		VALUES(91001,92001,1,false),(91002,92002,1,true);
		INSERT INTO sde_invention(blueprint_type_id,product_type_id,runs,probability) VALUES(91000,91001,1,.4)`); err != nil {
		t.Fatal(err)
	}
	var facility int64
	if err := app.pool.QueryRow(ctx, `INSERT INTO user_industry_facilities(user_id,name,system_id,hull_type_id,activity)
		VALUES($1,'Foreign',1,35825,'manufacturing') RETURNING id`, other.ID).Scan(&facility); err != nil {
		t.Fatal(err)
	}
	s := pipeline.Store{Pool: app.pool}
	decryptor := int64(34201)
	d := pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91001, MakeProduct: true,
		MaterialEfficiency: 10, TimeEfficiency: 20, MaxRunsPerLine: 5, DecryptorTypeID: &decryptor}
	d.FacilityID = &facility
	if err := s.SaveBlueprintDefault(ctx, owner.ID, d); err == nil {
		t.Fatal("foreign facility accepted")
	}
	d.FacilityID = nil
	if err := s.SaveBlueprintDefault(ctx, owner.ID, d); err != nil {
		t.Fatal(err)
	}
	defaults, err := s.ListBlueprintDefaults(ctx, owner.ID)
	if err != nil || len(defaults) != 1 || defaults[0].DecryptorTypeID == nil || *defaults[0].DecryptorTypeID != decryptor {
		t.Fatalf("defaults %+v: %v", defaults, err)
	}
	if err := s.DeleteBlueprintDefault(ctx, other.ID, d.RecipeKind, d.RecipeID); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign delete: %v", err)
	}
	reaction := pipeline.BlueprintDefault{RecipeKind: "reaction", RecipeID: 91002, MaxRunsPerLine: 1, MaterialEfficiency: 1}
	if err := s.SaveBlueprintDefault(ctx, owner.ID, reaction); err == nil {
		t.Fatal("reaction ME accepted")
	}
	d.RecipeID = 91002
	if err := s.SaveBlueprintDefault(ctx, owner.ID, d); err == nil {
		t.Fatal("formula accepted as blueprint")
	}
	d.RecipeID = 91001
	invalid := int64(91001)
	d.DecryptorTypeID = &invalid
	if err := s.SaveBlueprintDefault(ctx, owner.ID, d); err == nil {
		t.Fatal("non-decryptor accepted")
	}
}

func TestPipelineBlueprintSettingsPage(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seedFacilitySelectionSDE(t, app)
	if _, err := app.pool.Exec(ctx, `INSERT INTO sde_types(type_id,name,group_id,published)
		VALUES(91001,'Blueprint',0,1),(92001,'Example product',25,1);
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		VALUES(91001,92001,1,false)`); err != nil {
		t.Fatal(err)
	}
	facility := insertSelectionFacility(t, app, owner.ID, "Test facility", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, []industryfac.FittedRig{}, []int64{35878}, true)
	cookie := sessionCookie(t, app, owner.ID, 0, "")
	form := url.Values{"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {"91001"},
		"make": {"make"}, "me": {"10"}, "te": {"20"}, "max_runs": {"5"}, "facility": {fmt.Sprint(facility)}}
	if code, body := postForm(t, app, cookie, "/industry/blueprints/", form); code != http.StatusSeeOther {
		t.Fatalf("save defaults %d %s", code, body)
	}
	code, body := getPage(t, app, cookie, "/industry/blueprints/")
	if code != http.StatusOK {
		t.Fatalf("defaults page %d %s", code, body)
	}
	row := blueprintDefaultsRowHTML(t, body, "blueprint:91001")
	if !strings.Contains(row, "Test facility") ||
		!strings.Contains(row, fmt.Sprintf(`value="%d" selected`, facility)) ||
		blueprintDefaultsRowFieldValue(t, row, "settings_token") == "" {
		t.Fatalf("saved facility not selected in inline row: %s", row)
	}
	if code, body := postForm(t, app, cookie, "/industry/blueprints/", url.Values{
		"action": {"delete"}, "kind": {"blueprint"}, "recipe_id": {"91001"},
	}); code != http.StatusSeeOther {
		t.Fatalf("delete defaults %d %s", code, body)
	}
}

func TestPipelineDiscoverReactionPairsFromSDE(t *testing.T) {
	app, _, _ := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (91001,'Normal formula',1),(91002,'Raw formula',1),(91003,'Hidden formula',0)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		 VALUES (91001,92001,10,true),(91002,92002,100,true),(91003,92003,100,true)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (92002,92001,15),(92002,93001,5),(92003,92001,15)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES (91001,94001,3),(91002,94002,4)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (92002,100),(92003,100)`,
	} {
		if _, err := tx.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	pairs, err := pipeline.DiscoverReactionPairs(ctx, tx)
	if err != nil || len(pairs) != 1 || pairs[0].ProductID != 92001 || pairs[0].RawFormula != 91002 || pairs[0].RawPortionSize != 100 {
		t.Fatalf("pairs %+v: %v", pairs, err)
	}
	entries, err := pipeline.ReactionCatalog(ctx, tx)
	if err != nil || len(entries) != 1 || len(entries[0].RawOutputs) != 2 || entries[0].NormalInputs[0].Quantity != 3 {
		t.Fatalf("catalog %+v: %v", entries, err)
	}
}

func TestPipelineReprocessingAndRouteSettings(t *testing.T) {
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
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (91001,'Normal formula',1),(91002,'Raw formula',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES (91001,92001,10,true),(91002,92002,100,true)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (92002,92001,15)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (92002,100)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	s := pipeline.Store{Pool: app.pool}
	if err := s.SaveReprocessingSettings(ctx, owner.ID, pipeline.ReprocessingSettings{
		OreYield: .7, ScrapYield: .5, FeeFraction: .02, Ores: true, UnrefinedReactions: true,
	}); err != nil {
		t.Fatal(err)
	}
	settings, err := s.ReprocessingSettings(ctx, owner.ID)
	if err != nil || settings.OreYield != .7 || !settings.Ores || !settings.UnrefinedReactions || settings.Ice {
		t.Fatalf("settings %+v: %v", settings, err)
	}
	if err := s.SaveReprocessingSettings(ctx, owner.ID, pipeline.ReprocessingSettings{OreYield: math.NaN()}); err == nil {
		t.Fatal("NaN yield accepted")
	}
	if err := s.SaveReactionChoice(ctx, owner.ID, 92001, 91001, 91002, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveReactionChoice(ctx, owner.ID, 92001, 91001, 99999, true); err == nil {
		t.Fatal("invalid reaction pair accepted")
	}
	var count int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_reaction_routes WHERE user_id=$1`, other.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("other account route count %d: %v", count, err)
	}
}

func TestPipelineReprocessingSettingsPage(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	form := url.Values{"ore_yield": {"70"}, "scrap_yield": {"55"}, "fee": {"2.5"}, "ores": {"1"}, "gas": {"1"}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/reprocessing/", form); code != http.StatusSeeOther {
		t.Fatalf("save settings %d %s", code, body)
	}
	code, body := getPage(t, app, cookie, "/industry/pipelines/reprocessing/")
	if code != http.StatusOK || !strings.Contains(body, `value="70"`) || !strings.Contains(body, `name="ores" value="1" checked`) {
		t.Fatalf("saved settings page %d %s", code, body)
	}
	form.Set("fee", "NaN")
	if code, body := postForm(t, app, cookie, "/industry/pipelines/reprocessing/", form); code != http.StatusBadRequest || !strings.Contains(body, "Enter percentages") {
		t.Fatalf("invalid setting %d %s", code, body)
	}
}

func TestPipelineUnrefinedReactionPage(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (91001,'Normal formula',1),(91002,'Raw formula',1),
		 (92001,'Normal product',1),(92002,'Raw product',1),(93001,'Input',1),(93002,'Byproduct',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction) VALUES (91001,92001,10,true),(91002,92002,1,true)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (92002,92001,10),(92002,93002,4)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (92002,1)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES (91001,93001,2),(91002,93001,4)`,
		`INSERT INTO market_item_prices(region_id,type_id,buy,sell,mark,raw_best_buy,raw_best_sell,h_sell,h_buy,h_mid,
		 flow_alpha,sell_trust,buy_trust,sell_near_orders,buy_near_orders,daily_volume_14d,confidence,source,updated_at)
		 SELECT 10000002,id,0,0,10,0,0,0,0,0,0,0,0,0,0,0,'test','test',now() FROM unnest(ARRAY[92001,93001,93002]::bigint[]) id`,
		`INSERT INTO market_station_stats(location_id,region_id,type_id,best_buy,updated_at)
		 VALUES (60003760,10000002,92001,999,now()),(60003760,10000002,93001,1,now()),(60003760,10000002,93002,1,now())`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	code, body := getPage(t, app, cookie, "/industry/pipelines/reactions/")
	if code != http.StatusOK || !strings.Contains(body, "Normal product") || !strings.Contains(body, "Raw product") ||
		!strings.Contains(body, "400.00%") || !strings.Contains(body, "75.00%") {
		t.Fatalf("reaction comparison %d %s", code, body)
	}
	form := url.Values{"product": {"92001"}, "normal": {"91001"}, "raw": {"91002"}, "route_92001": {"raw"}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/reactions/", form); code != http.StatusSeeOther {
		t.Fatalf("save route %d %s", code, body)
	}
	var selected bool
	if err := app.pool.QueryRow(ctx, `SELECT use_raw FROM pipeline_reaction_routes WHERE user_id=$1 AND product_type_id=92001`, user.ID).Scan(&selected); err != nil || !selected {
		t.Fatalf("saved route %v: %v", selected, err)
	}
	form.Set("raw", "99999")
	if code, _ := postForm(t, app, cookie, "/industry/pipelines/reactions/", form); code != http.StatusBadRequest {
		t.Fatalf("stale reaction pair status %d", code)
	}
	if err := app.pool.QueryRow(ctx, `SELECT use_raw FROM pipeline_reaction_routes WHERE user_id=$1 AND product_type_id=92001`, user.ID).Scan(&selected); err != nil || !selected {
		t.Fatalf("invalid save changed route %v: %v", selected, err)
	}
}

func TestPipelineReactionChoicesAreAtomic(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (91001,'Normal A',1),(91002,'Raw A',1),(91003,'Normal B',1),(91004,'Raw B',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		 VALUES (91001,92001,1,true),(91002,92002,1,true),(91003,92003,1,true),(91004,92004,1,true)`,
		`INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES (92002,92001,1),(92004,92003,1)`,
		`INSERT INTO sde_type_physics(type_id,portion_size) VALUES (92002,1),(92004,1)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	store := pipeline.Store{Pool: app.pool}
	good := []pipeline.ReactionChoice{
		{ProductID: 92001, NormalFormula: 91001, RawFormula: 91002, UseRaw: true},
		{ProductID: 92003, NormalFormula: 91003, RawFormula: 91004, UseRaw: false},
	}
	if err := store.SaveReactionChoices(ctx, user.ID, good); err != nil {
		t.Fatal(err)
	}
	bad := append([]pipeline.ReactionChoice(nil), good...)
	bad[0].UseRaw = false
	bad[1].RawFormula = 99999
	if err := store.SaveReactionChoices(ctx, user.ID, bad); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("invalid batch: %v", err)
	}
	got, err := store.ReactionChoices(ctx, user.ID)
	if err != nil || len(got) != 2 || !got[0].UseRaw || got[1].UseRaw {
		t.Fatalf("failed batch changed saved choices: %+v %v", got, err)
	}
}

func TestPipelineIntermediateChoicesExpandOnlySelectedRecipes(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (91001,'Final BP',1),(91002,'Component BP',1),(91003,'Cyclic BP',1),
		 (92001,'Final',1),(92002,'Component',1),(92003,'Raw',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		 VALUES (91001,92001,1,false),(91002,92002,2,false),(91003,92003,1,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES (91001,92002,3),(91002,92003,5),(91003,92001,1)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	store := pipeline.Store{Pool: app.pool}
	id, err := store.Create(ctx, user.ID, 1, pipeline.Definition{Name: "Build", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	routeB := &pipeline.Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002}
	if err := store.SetIntermediateRoute(ctx, other.ID, 1, id, 92002, routeB); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("foreign selection: %v", err)
	}
	if err := store.SetIntermediateRoute(ctx, user.ID, 2, id, 92003, nil); !errors.Is(err, pipeline.ErrNotFound) {
		t.Fatalf("unrelated selection: %v", err)
	}
	if err := store.SetIntermediateRoute(ctx, user.ID, 2, id, 92002, routeB); err != nil {
		t.Fatal(err)
	}
	gross := func() []pipeline.Requirement {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows, _, err := pipeline.BuildJobGross(ctx, tx, user.ID, id)
		_ = tx.Rollback(ctx)
		if err != nil {
			t.Fatalf("BuildJobGross: %v", err)
		}
		return rows
	}
	find := func(rows []pipeline.Requirement, typeID int64) pipeline.Requirement {
		t.Helper()
		for _, row := range rows {
			if row.TypeID == typeID {
				return row
			}
		}
		t.Fatalf("row %d missing from %+v", typeID, rows)
		return pipeline.Requirement{}
	}
	rows := gross()
	if len(rows) != 3 || find(rows, 92002).Runs != 3 || find(rows, 92003).Intermediate != 15 {
		t.Fatalf("expanded graph %+v", rows)
	}

	// Make C is valid: its input A is bought as an ingredient, independent of
	// the final A target, so the root harvest does not close a cycle.
	routeC := &pipeline.Route{ProductID: 92003, Kind: "blueprint", RecipeID: 91003}
	if err := store.SetIntermediateRoute(ctx, user.ID, 3, id, 92003, routeC); err != nil {
		t.Fatalf("make C with bought A ingredient: %v", err)
	}
	rev, jobs, err := store.List(ctx, user.ID)
	if err != nil || rev != 4 || len(jobs) != 1 || jobs[0].Revision != 3 {
		t.Fatalf("revision after make C: queue=%d jobs=%+v err=%v", rev, jobs, err)
	}
	rows = gross()
	a := find(rows, 92001)
	if a.Final != 2 || a.Intermediate != 15 || find(rows, 92003).Runs != 15 {
		t.Fatalf("final A and bought ingredient A demands are not independent: %+v", rows)
	}

	// Explicitly making the root product A as an ingredient is a true cycle.
	err = store.SetIntermediateRoute(ctx, user.ID, 4, id, 92001, &pipeline.Route{ProductID: 92001, Kind: "blueprint", RecipeID: 91001})
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cyclic ingredient make: %v", err)
	}
	if rev, jobs, err = store.List(ctx, user.ID); err != nil || rev != 4 || len(jobs) != 1 || jobs[0].Revision != 3 {
		t.Fatalf("failed cycle changed revisions: queue=%d jobs=%+v err=%v", rev, jobs, err)
	}
	var aChoices int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_recipe_choices WHERE job_id=$1 AND product_type_id=92001`, id).Scan(&aChoices); err != nil || aChoices != 0 {
		t.Fatalf("failed cycle wrote A choice rows=%d err=%v", aChoices, err)
	}
	rows = gross()
	if a := find(rows, 92001); a.Final != 2 || a.Intermediate != 15 {
		t.Fatalf("failed cycle changed bought A demand: %+v", rows)
	}

	if err := store.SetIntermediateRoute(ctx, user.ID, 3, id, 92002, nil); !errors.Is(err, pipeline.ErrConflict) {
		t.Fatalf("stale selection: %v", err)
	}
	if err := store.SetIntermediateRoute(ctx, user.ID, 4, id, 92002, nil); err != nil {
		t.Fatal(err)
	}
	rev, jobs, err = store.List(ctx, user.ID)
	if err != nil || rev != 5 || len(jobs) != 1 || jobs[0].Revision != 4 {
		t.Fatalf("revision after buying B: queue=%d jobs=%+v err=%v", rev, jobs, err)
	}
	rows = gross()
	if len(rows) != 2 || find(rows, 92002).Runs != 0 || find(rows, 92002).Intermediate != 6 || find(rows, 92001).Intermediate != 0 {
		t.Fatalf("bought graph %+v", rows)
	}
}

func TestPipelineIntermediateDefaultsCopiedAndOverridden(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (91001,'Final BP',1),(91002,'Component BP',1),
		 (92001,'Final',1),(92002,'Component',1),(92003,'Raw',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,is_reaction)
		 VALUES (91001,92001,1,false),(91002,92002,2,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES (91001,92002,3),(91002,92003,5)`,
	} {
		if _, err := app.pool.Exec(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	store := pipeline.Store{Pool: app.pool}
	defaults := pipeline.BlueprintDefault{RecipeKind: "blueprint", RecipeID: 91002, MakeProduct: true, MaterialEfficiency: 10, MaxRunsPerLine: 1}
	if err := store.SaveBlueprintDefault(ctx, user.ID, defaults); err != nil {
		t.Fatal(err)
	}
	id, err := store.Create(ctx, user.ID, 1, pipeline.Definition{Name: "Build", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 2, Lines: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	defaults.MakeProduct = false
	if err := store.SaveBlueprintDefault(ctx, user.ID, defaults); err != nil {
		t.Fatal(err)
	}
	check := func(want int) {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		gross, _, err := pipeline.BuildJobGross(ctx, tx, user.ID, id)
		_ = tx.Rollback(ctx)
		if err != nil || len(gross) != want {
			t.Fatalf("copied/default choices gross=%+v err=%v", gross, err)
		}
		if want == 3 && gross[2].Intermediate != 15 {
			t.Fatalf("copied ME/line split not applied per line: %+v", gross)
		}
	}
	check(3) // Later defaults do not change the existing job.
	if err := store.SetIntermediateRoute(ctx, user.ID, 2, id, 92002, nil); err != nil {
		t.Fatal(err)
	}
	check(2) // Explicit Buy overrides the copied Make default.
	if err := store.SetIntermediateRoute(ctx, user.ID, 3, id, 92002, &pipeline.Route{ProductID: 92002, Kind: "blueprint", RecipeID: 91002}); err != nil {
		t.Fatal(err)
	}
	check(3)
}
