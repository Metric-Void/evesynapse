package app

// Permanent isolated regression coverage for retiring a populated, finished
// pipeline plan through the real authenticated HTTP delete form. A plan that
// has targets, job-notes, a make/buy choice, job-wide and legacy target-scoped
// overrides, current finished progress, historical progress rows and manual
// invention operations must be removed from every job-scoped table. Another
// job in the same queue, another account's job and all account-level pipeline
// settings must remain unchanged. The create/delete cycle is repeated on the
// same disposable database to guard against leaked or resurrected state.

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

var planDeleteDependentTables = []string{
	"pipeline_targets",
	"pipeline_line_progress",
	"pipeline_recipe_choices",
	"pipeline_overrides",
	"pipeline_invention_ops",
}

func planDeleteCount(t *testing.T, app *Application, query string, args ...any) int {
	t.Helper()
	var n int
	if err := app.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func planDeleteFingerprint(t *testing.T, app *Application, query string, args ...any) string {
	t.Helper()
	rows, err := app.pool.Query(context.Background(), query, args...)
	if err != nil {
		t.Fatalf("fingerprint query %q: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			t.Fatalf("fingerprint row %q: %v", query, err)
		}
		parts := make([]string, len(values))
		for i, value := range values {
			parts[i] = fmt.Sprint(value)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("fingerprint rows %q: %v", query, err)
	}
	return strings.Join(out, "\n")
}

// planDeleteJobFKCounts discovers every foreign key that references
// pipeline_jobs from the live PostgreSQL schema and counts rows still pointing
// at jobID. New job-scoped tables are therefore checked without editing this
// list; expectedTables proves this fixture populated the known current ones.
func planDeleteJobFKCounts(t *testing.T, app *Application, jobID int64) map[string]int {
	t.Helper()
	ctx := context.Background()
	rows, err := app.pool.Query(ctx, `SELECT n.nspname, c.relname, a.attname
		FROM pg_constraint con
		JOIN pg_class c ON c.oid=con.conrelid
		JOIN pg_namespace n ON n.oid=c.relnamespace
		JOIN LATERAL unnest(con.conkey) WITH ORDINALITY AS k(attnum,ordinality) ON true
		JOIN pg_attribute a ON a.attrelid=con.conrelid AND a.attnum=k.attnum
		WHERE con.contype='f' AND con.confrelid='pipeline_jobs'::regclass
		ORDER BY 1,2,3`)
	if err != nil {
		t.Fatalf("discover pipeline_jobs foreign keys: %v", err)
	}
	type reference struct{ schema, table, column string }
	var references []reference
	for rows.Next() {
		var ref reference
		if err := rows.Scan(&ref.schema, &ref.table, &ref.column); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		references = append(references, ref)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int, len(references))
	for _, ref := range references {
		query := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s=$1",
			pgx.Identifier{ref.schema, ref.table}.Sanitize(),
			pgx.Identifier{ref.column}.Sanitize())
		counts[ref.schema+"."+ref.table+"."+ref.column] = planDeleteCount(t, app, query, jobID)
	}
	return counts
}

func planDeleteAssertDependentRows(t *testing.T, app *Application, jobID int64, populated bool) {
	t.Helper()
	counts := planDeleteJobFKCounts(t, app, jobID)
	if populated {
		for _, table := range planDeleteDependentTables {
			key := "public." + table + ".job_id"
			if counts[key] == 0 {
				t.Fatalf("fixture job %d did not populate %s; foreign-key counts = %v", jobID, table, counts)
			}
		}
		return
	}
	for key, n := range counts {
		if n != 0 {
			t.Fatalf("deleted job %d still has %d dependent rows in %s", jobID, n, key)
		}
	}
}

func planDeleteSettingsSnapshot(t *testing.T, app *Application, userID int64) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	for _, item := range []struct{ key, query string }{
		{"pipeline_blueprint_defaults", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_blueprint_defaults WHERE user_id=$1 ORDER BY recipe_kind,recipe_id) t`},
		{"pipeline_blueprint_default_rules", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_blueprint_default_rules WHERE user_id=$1 ORDER BY scope) t`},
		{"pipeline_reprocessing_settings", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_reprocessing_settings WHERE user_id=$1 ORDER BY user_id) t`},
		{"pipeline_reaction_routes", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_reaction_routes WHERE user_id=$1 ORDER BY product_type_id) t`},
		{"pipeline_hangar_sources", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_hangar_sources WHERE user_id=$1 ORDER BY owner_kind,owner_id,location_id,division) t`},
		{"pipeline_asset_branches", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_asset_branches WHERE user_id=$1 ORDER BY owner_kind,owner_id,location_id,branch_id) t`},
		{"pipeline_job_sources", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_job_sources WHERE user_id=$1 ORDER BY owner_kind,owner_id,installer_id) t`},
		{"pipeline_job_rules", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_job_rules WHERE user_id=$1 ORDER BY owner_kind,owner_id,installer_id,facility_id,output_id) t`},
		{"pipeline_job_inclusions", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_job_inclusions WHERE user_id=$1 ORDER BY owner_kind,owner_id,job_id) t`},
		{"pipeline_job_exclusions", `SELECT row_to_json(t)::text FROM (SELECT * FROM pipeline_job_exclusions WHERE user_id=$1 ORDER BY owner_kind,owner_id,job_id) t`},
		{"user_industry_facilities", `SELECT row_to_json(t)::text FROM (SELECT * FROM user_industry_facilities WHERE user_id=$1 ORDER BY id) t`},
	} {
		snapshot[item.key] = planDeleteFingerprint(t, app, item.query, userID)
	}
	snapshot["users"] = planDeleteFingerprint(t, app, `SELECT home_layout,viz_prefs FROM users WHERE id=$1`, userID)
	return snapshot
}

func planDeleteSeedSettings(t *testing.T, app *Application, userID, ownerID, sourceJobID int64) {
	t.Helper()
	ctx := context.Background()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO pipeline_blueprint_defaults
			(user_id,recipe_kind,recipe_id,make_product,material_efficiency,time_efficiency,max_runs_per_line)
			VALUES($1,'blueprint',91002,true,5,4,2)`, []any{userID}},
		{`INSERT INTO pipeline_blueprint_default_rules
			(user_id,scope,make_product,material_efficiency,time_efficiency,max_runs_per_line)
			VALUES($1,'components',true,3,2,1)`, []any{userID}},
		{`INSERT INTO pipeline_reprocessing_settings
			(user_id,ore_yield,scrap_yield,fee_fraction,ores,compressed_gas,ice,unrefined_reactions,moon_ores)
			VALUES($1,0.75,0.25,0.02,true,false,true,false,true)`, []any{userID}},
		{`INSERT INTO pipeline_reaction_routes
			(user_id,product_type_id,normal_formula_id,raw_formula_id,use_raw)
			VALUES($1,92003,91003,91002,true)`, []any{userID}},
		{`INSERT INTO pipeline_hangar_sources(user_id,owner_kind,owner_id,location_id,division)
			VALUES($1,'character',$2,60003760,0)`, []any{userID, ownerID}},
		{`INSERT INTO pipeline_asset_branches(user_id,owner_kind,owner_id,location_id,branch_id,included)
			VALUES($1,'character',$2,60003760,44,true)`, []any{userID, ownerID}},
		{`INSERT INTO pipeline_job_sources(user_id,owner_kind,owner_id,installer_id)
			VALUES($1,'character',$2,$2)`, []any{userID, ownerID}},
		{`INSERT INTO pipeline_job_rules(user_id,owner_kind,owner_id,installer_id,facility_id,output_id,included)
			VALUES($1,'character',$2,$2,0,0,true)`, []any{userID, ownerID}},
		{`INSERT INTO pipeline_job_inclusions(user_id,owner_kind,owner_id,job_id)
			VALUES($1,'character',$2,$3)`, []any{userID, ownerID, sourceJobID}},
		{`INSERT INTO pipeline_job_exclusions(user_id,owner_kind,owner_id,job_id)
			VALUES($1,'character',$2,$3)`, []any{userID, ownerID, sourceJobID + 1}},
	} {
		if _, err := app.pool.Exec(ctx, statement.query, statement.args...); err != nil {
			t.Fatalf("seed pipeline settings %d: %v\n%s", userID, err, statement.query)
		}
	}
}

func planDeleteCreatePlan(t *testing.T, app *Application, userID int64, name string) int64 {
	t.Helper()
	ctx := context.Background()
	s := pipeline.Store{Pool: app.pool}
	rev := pipelineQueueRevision(t, s, userID)
	me, te := int32(10), int32(8)
	noDecryptor := int64(0)
	origin := int64(91111)
	id, err := s.CreateValidated(ctx, userID, rev, pipeline.Definition{
		Name: name, Mode: "build_new",
		Targets: []pipeline.Target{
			{ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 4, Lines: 2, RemainderRuns: 2,
				MaterialEfficiency: &me, TimeEfficiency: &te, DecryptorOverride: &noDecryptor, OriginID: &origin, ScienceMode: "invent"},
			{ProductID: 92003, RecipeKind: "blueprint", RecipeID: 91003, RunsPerLine: 2, Lines: 1},
		},
	})
	if err != nil {
		t.Fatalf("create plan %q: %v", name, err)
	}
	return id
}

func planDeletePopulateFinishedPlan(t *testing.T, app *Application, userID, jobID int64, note string) {
	t.Helper()
	ctx := context.Background()
	s := pipeline.Store{Pool: app.pool}

	rev := pipelineQueueRevision(t, s, userID)
	if err := s.SetJobNote(ctx, userID, rev, jobID, note); err != nil {
		t.Fatalf("set job note for %d: %v", jobID, err)
	}
	_, jobs, err := s.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	job := step3Job(t, jobs, jobID)
	if len(job.Targets) != 2 {
		t.Fatalf("job %d targets = %+v, want two", jobID, job.Targets)
	}
	targetID := job.Targets[0].ID

	rev = pipelineQueueRevision(t, s, userID)
	if err := s.SetIntermediateRoute(ctx, userID, rev, jobID, 93001,
		&pipeline.Route{ProductID: 93001, Kind: "blueprint", RecipeID: 91002}); err != nil {
		t.Fatalf("make intermediate for %d: %v", jobID, err)
	}
	overrideME, overrideTE := int32(6), int32(4)
	maxRuns := int64(2)
	rev = pipelineQueueRevision(t, s, userID)
	if err := s.SetOverride(ctx, userID, rev, jobID, pipeline.Override{
		ProductID: 93001, MaterialEfficiency: &overrideME, TimeEfficiency: &overrideTE, MaxRunsPerLine: &maxRuns,
	}); err != nil {
		t.Fatalf("set override for %d: %v", jobID, err)
	}
	// Legacy target-scoped rows are inert for rendering but still belong to
	// this job and must be removed with it.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_overrides
		(job_id,target_id,product_type_id,material_efficiency) VALUES($1,$2,93001,3)`,
		jobID, targetID); err != nil {
		t.Fatalf("seed target-scoped override for %d: %v", jobID, err)
	}

	layout := step5Layout(t, app, userID, jobID)
	stepLines := pipeline.StepProgressLines(layout.Lines)
	if len(stepLines) == 0 {
		t.Fatalf("job %d layout has no steps", jobID)
	}
	for _, line := range stepLines {
		rev = pipelineQueueRevision(t, s, userID)
		if err := s.SetStepState(ctx, userID, rev, jobID, line.StepKey, line.Signature, "start"); err != nil {
			t.Fatalf("start step %s for %d: %v", line.StepKey, jobID, err)
		}
		rev = pipelineQueueRevision(t, s, userID)
		if err := s.SetStepState(ctx, userID, rev, jobID, line.StepKey, line.Signature, "finish"); err != nil {
			t.Fatalf("finish step %s for %d: %v", line.StepKey, jobID, err)
		}
	}
	first := stepLines[0]
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
		VALUES($1,$2,'step',$3,'finished','historical finished mark',now()-interval '2 days',now()-interval '1 day',now()-interval '1 day')`,
		jobID, first.StepKey, first.Signature+";runs_total=1"); err != nil {
		t.Fatalf("seed historical signature for %d: %v", jobID, err)
	}
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
		VALUES($1,$2,'slot:legacy',$3,'not_started','historical line note',NULL,NULL,now()-interval '1 day')`,
		jobID, first.StepKey, "legacy-"+first.Signature); err != nil {
		t.Fatalf("seed legacy line note for %d: %v", jobID, err)
	}

	if len(layout.Science) == 0 {
		t.Fatalf("job %d fixture has no invention operations: %+v", jobID, layout.Science)
	}
	inventionRows := 0
	for _, req := range layout.Science {
		if !pipeline.InventionOperationEligible(req) {
			continue
		}
		key := pipeline.InventionOperationKey(req)
		if key == "" {
			t.Fatalf("job %d has empty invention operation key", jobID)
		}
		for _, status := range []string{
			pipeline.InventionStatusStarted,
			pipeline.InventionStatusPaused,
			pipeline.InventionStatusFinished,
		} {
			rev = pipelineQueueRevision(t, s, userID)
			if err := s.SetInventionStatus(ctx, userID, rev, jobID, key, status); err != nil {
				t.Fatalf("set invention %s for %d: %v", status, jobID, err)
			}
		}
		inventionRows++
	}
	if inventionRows == 0 {
		t.Fatalf("job %d fixture has no eligible invention operations: %+v", jobID, layout.Science)
	}

	marks := readPipelineProgress(t, app, userID)[jobID]
	for _, line := range stepLines {
		mark, ok := findProgress(marks, line.StepKey, "step", line.Signature)
		if !ok || mark.Status != "finished" {
			t.Fatalf("job %d current step %s is not finished: %+v (ok=%v)", jobID, line.StepKey, mark, ok)
		}
	}
}

func planDeleteAttr(tag, name string) string {
	pattern := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `="([^"]*)"`)
	match := pattern.FindStringSubmatch(tag)
	if len(match) < 2 {
		return ""
	}
	return html.UnescapeString(match[1])
}

// planDeleteFormFromPage extracts the rendered external delete form and its
// hidden fields, so the regression test submits exactly what a browser would.
func planDeleteFormFromPage(t *testing.T, body string) (string, url.Values) {
	t.Helper()
	idx := strings.Index(body, `id="pipeline-delete-form"`)
	if idx < 0 {
		t.Fatal("rendered plan page is missing the delete form")
	}
	start := strings.LastIndex(body[:idx], "<form")
	if start < 0 {
		t.Fatal("delete form id is not inside a form element")
	}
	openEnd := strings.Index(body[start:], ">")
	if openEnd < 0 {
		t.Fatal("delete form opening tag is unterminated")
	}
	openTag := body[start : start+openEnd+1]
	closeOffset := strings.Index(body[start:], "</form>")
	if closeOffset < 0 {
		t.Fatal("delete form closing tag is missing")
	}
	formHTML := body[start : start+closeOffset]
	action := planDeleteAttr(openTag, "action")
	if action == "" {
		action = "/industry/pipelines/"
	}
	values := url.Values{}
	inputPattern := regexp.MustCompile(`(?s)<input\b[^>]*>`)
	for _, tag := range inputPattern.FindAllString(formHTML, -1) {
		name := planDeleteAttr(tag, "name")
		if name == "" {
			continue
		}
		values.Add(name, planDeleteAttr(tag, "value"))
	}
	return action, values
}

func TestPipelinePlanDeleteRetiresAllDependentStateAndPreservesOthers(t *testing.T) {
	ctx := context.Background()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPipelineStep4SDE(t, app)
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ownerChar := seedCharacter(t, q, owner.ID, fixtureCharA, "Plan Delete Owner")
	otherChar := seedCharacter(t, q, other.ID, fixtureCharB, "Plan Delete Other")
	ownerCookie := sessionCookie(t, app, owner.ID, 0, "")
	otherCookie := sessionCookie(t, app, other.ID, 0, "")

	if _, err := app.pool.Exec(ctx, `UPDATE users SET home_layout='saved-layout' WHERE id=$1`, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE users SET home_layout='other-layout' WHERE id=$1`, other.ID); err != nil {
		t.Fatal(err)
	}
	step4InsertFacility(t, app, owner.ID, "Owner kept facility", "manufacturing")
	step4InsertFacility(t, app, other.ID, "Other kept facility", "manufacturing")
	planDeleteSeedSettings(t, app, owner.ID, ownerChar.CharacterID, 700001)
	planDeleteSeedSettings(t, app, other.ID, otherChar.CharacterID, 700002)

	s := pipeline.Store{Pool: app.pool}

	// A second owner job and another account's job stay in place through the
	// retirements below, including all their dependent state.
	survivorJobID := planDeleteCreatePlan(t, app, owner.ID, "Keep owner plan")
	planDeletePopulateFinishedPlan(t, app, owner.ID, survivorJobID, "Keep owner note")
	otherJobID := planDeleteCreatePlan(t, app, other.ID, "Keep other account plan")
	planDeletePopulateFinishedPlan(t, app, other.ID, otherJobID, "Keep other account note")

	_, ownerJobsBaseline, err := s.List(ctx, owner.ID)
	if err != nil || len(ownerJobsBaseline) != 1 || ownerJobsBaseline[0].ID != survivorJobID {
		t.Fatalf("owner baseline jobs = %+v, %v", ownerJobsBaseline, err)
	}
	survivorBaseline := step3Job(t, ownerJobsBaseline, survivorJobID)
	_, otherJobsBaseline, err := s.List(ctx, other.ID)
	if err != nil || len(otherJobsBaseline) != 1 || otherJobsBaseline[0].ID != otherJobID {
		t.Fatalf("other account baseline jobs = %+v, %v", otherJobsBaseline, err)
	}
	otherJobBaseline := step3Job(t, otherJobsBaseline, otherJobID)
	survivorRowsBaseline := planDeleteJobFKCounts(t, app, survivorJobID)
	otherRowsBaseline := planDeleteJobFKCounts(t, app, otherJobID)
	planDeleteAssertDependentRows(t, app, survivorJobID, true)
	planDeleteAssertDependentRows(t, app, otherJobID, true)
	otherSettingsBaseline := planDeleteSettingsSnapshot(t, app, other.ID)
	otherRevisionBaseline := pipelineQueueRevision(t, s, other.ID)
	ownerCharEscaped := ownerChar.CharacterID

	var retiredJobIDs []int64
	for cycle := 1; cycle <= 2; cycle++ {
		name := fmt.Sprintf("Retired finished plan %d", cycle)
		note := fmt.Sprintf("Retire note %d", cycle)
		retiredJobID := planDeleteCreatePlan(t, app, owner.ID, name)
		if len(retiredJobIDs) > 0 && retiredJobIDs[len(retiredJobIDs)-1] == retiredJobID {
			t.Fatalf("recreated plan reused retired job ID %d", retiredJobID)
		}
		planDeletePopulateFinishedPlan(t, app, owner.ID, retiredJobID, note)
		planDeleteAssertDependentRows(t, app, retiredJobID, true)
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, retiredJobID, owner.ID); got != 1 {
			t.Fatalf("cycle %d retired plan row count = %d", cycle, got)
		}

		// Source rules use an ESI industry job ID in a column also named
		// job_id. Even when that numeric ID equals the retired plan ID,
		// deleting the plan must not delete account-level source rules.
		if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_inclusions
			(user_id,owner_kind,owner_id,job_id) VALUES($1,'character',$2,$3)`,
			owner.ID, ownerCharEscaped, retiredJobID); err != nil {
			t.Fatalf("seed inclusion for cycle %d: %v", cycle, err)
		}
		if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_job_exclusions
			(user_id,owner_kind,owner_id,job_id) VALUES($1,'character',$2,$3)`,
			owner.ID, ownerCharEscaped, retiredJobID); err != nil {
			t.Fatalf("seed exclusion for cycle %d: %v", cycle, err)
		}

		ownerSettingsBefore := planDeleteSettingsSnapshot(t, app, owner.ID)
		ownerRevisionBefore := pipelineQueueRevision(t, s, owner.ID)
		survivorBefore := step3Job(t, func() []pipeline.Job {
			_, jobs, err := s.List(ctx, owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			return jobs
		}(), survivorJobID)
		if !reflect.DeepEqual(survivorBefore, survivorBaseline) {
			t.Fatalf("cycle %d survivor changed before delete: %+v vs %+v", cycle, survivorBefore, survivorBaseline)
		}

		// Read the real plan page and submit its rendered delete form exactly
		// as the browser does, with no hand-written action field.
		code, page := getPage(t, app, ownerCookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", retiredJobID))
		if code != http.StatusOK {
			t.Fatalf("cycle %d plan page status %d body %s", cycle, code, page)
		}
		action, form := planDeleteFormFromPage(t, page)
		if form.Get("action") != "delete" {
			t.Fatalf("cycle %d rendered delete form fields = %v, missing action=delete", cycle, form)
		}
		if form.Get("job_id") != fmt.Sprint(retiredJobID) || form.Get("revision") != fmt.Sprint(ownerRevisionBefore) {
			t.Fatalf("cycle %d rendered delete form job/revision = %q/%q, want %d/%d",
				cycle, form.Get("job_id"), form.Get("revision"), retiredJobID, ownerRevisionBefore)
		}
		postCode, postBody := postForm(t, app, ownerCookie, action, form)
		if postCode != http.StatusSeeOther {
			t.Fatalf("cycle %d delete post status %d body %s", cycle, postCode, postBody)
		}

		// The job row and every row whose FK points at pipeline_jobs are gone.
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_jobs WHERE id=$1 AND user_id=$2`, retiredJobID, owner.ID); got != 0 {
			t.Fatalf("cycle %d deleted job %d still exists: %d rows", cycle, retiredJobID, got)
		}
		planDeleteAssertDependentRows(t, app, retiredJobID, false)
		for _, table := range planDeleteDependentTables {
			if got := planDeleteCount(t, app, `SELECT count(*) FROM `+table+` WHERE job_id=$1`, retiredJobID); got != 0 {
				t.Fatalf("cycle %d deleted job %d left %d rows in %s", cycle, retiredJobID, got, table)
			}
		}
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_jobs WHERE user_id=$1`, owner.ID); got != 1 {
			t.Fatalf("cycle %d owner job count after delete = %d, want 1 (survivor)", cycle, got)
		}
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_jobs WHERE user_id=$1`, other.ID); got != 1 {
			t.Fatalf("cycle %d other account job count after delete = %d, want 1", cycle, got)
		}
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_queues WHERE user_id=$1`, owner.ID); got != 1 {
			t.Fatalf("cycle %d owner pipeline queue row missing count = %d", cycle, got)
		}
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_queues WHERE user_id=$1`, other.ID); got != 1 {
			t.Fatalf("cycle %d other pipeline queue row missing count = %d", cycle, got)
		}

		// A second cycle proves deleted state does not accumulate or revive.
		retiredJobIDs = append(retiredJobIDs, retiredJobID)
		if cycle == 2 {
			for _, id := range retiredJobIDs {
				planDeleteAssertDependentRows(t, app, id, false)
				if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_jobs WHERE id=$1`, id); got != 0 {
					t.Fatalf("retired job %d reappeared", id)
				}
			}
		}

		// The queue revision advances once for the deletion and the queue row
		// remains usable for subsequent edits and creates.
		if got := pipelineQueueRevision(t, s, owner.ID); got != ownerRevisionBefore+1 {
			t.Fatalf("cycle %d owner queue revision = %d, want %d", cycle, got, ownerRevisionBefore+1)
		}
		if got := pipelineQueueRevision(t, s, other.ID); got != otherRevisionBaseline {
			t.Fatalf("cycle %d other account queue revision = %d, want %d", cycle, got, otherRevisionBaseline)
		}

		_, ownerJobsAfter, err := s.List(ctx, owner.ID)
		if err != nil || len(ownerJobsAfter) != 1 || ownerJobsAfter[0].ID != survivorJobID {
			t.Fatalf("cycle %d owner jobs after delete = %+v, %v", cycle, ownerJobsAfter, err)
		}
		if !reflect.DeepEqual(ownerJobsAfter[0], survivorBaseline) {
			t.Fatalf("cycle %d survivor job changed: %+v vs %+v", cycle, ownerJobsAfter[0], survivorBaseline)
		}
		if got := planDeleteJobFKCounts(t, app, survivorJobID); !reflect.DeepEqual(got, survivorRowsBaseline) {
			t.Fatalf("cycle %d survivor dependent rows changed: %+v vs %+v", cycle, got, survivorRowsBaseline)
		}
		_, otherJobsAfter, err := s.List(ctx, other.ID)
		if err != nil || len(otherJobsAfter) != 1 || otherJobsAfter[0].ID != otherJobID {
			t.Fatalf("cycle %d other jobs after delete = %+v, %v", cycle, otherJobsAfter, err)
		}
		if !reflect.DeepEqual(otherJobsAfter[0], otherJobBaseline) {
			t.Fatalf("cycle %d other account job changed: %+v vs %+v", cycle, otherJobsAfter[0], otherJobBaseline)
		}
		if got := planDeleteJobFKCounts(t, app, otherJobID); !reflect.DeepEqual(got, otherRowsBaseline) {
			t.Fatalf("cycle %d other account dependent rows changed: %+v vs %+v", cycle, got, otherRowsBaseline)
		}

		// All account-level pipeline settings, including source rules whose
		// job_id happens to equal the retired plan ID, are byte-for-byte kept.
		ownerSettingsAfter := planDeleteSettingsSnapshot(t, app, owner.ID)
		if !reflect.DeepEqual(ownerSettingsAfter, ownerSettingsBefore) {
			t.Fatalf("cycle %d owner settings changed by delete:\nbefore=%v\nafter=%v", cycle, ownerSettingsBefore, ownerSettingsAfter)
		}
		if !reflect.DeepEqual(planDeleteSettingsSnapshot(t, app, other.ID), otherSettingsBaseline) {
			t.Fatalf("cycle %d other account settings changed by delete", cycle)
		}
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_job_inclusions WHERE user_id=$1 AND job_id=$2`,
			owner.ID, retiredJobID); got != 1 {
			t.Fatalf("cycle %d delete removed source inclusion row for job_id %d", cycle, retiredJobID)
		}
		if got := planDeleteCount(t, app, `SELECT count(*) FROM pipeline_job_exclusions WHERE user_id=$1 AND job_id=$2`,
			owner.ID, retiredJobID); got != 1 {
			t.Fatalf("cycle %d delete removed source exclusion row for job_id %d", cycle, retiredJobID)
		}
		if got := planDeleteFingerprint(t, app, `SELECT home_layout FROM users WHERE id=$1`, owner.ID); got != "saved-layout" {
			t.Fatalf("cycle %d owner user setting changed to %q", cycle, got)
		}
		if got := planDeleteFingerprint(t, app, `SELECT home_layout FROM users WHERE id=$1`, other.ID); got != "other-layout" {
			t.Fatalf("cycle %d other user setting changed to %q", cycle, got)
		}

		// The deleted plan is no longer readable or listed in the queue.
		if code, body := getPage(t, app, ownerCookie, fmt.Sprintf("/industry/pipelines/?job=%d", retiredJobID)); code != http.StatusNotFound {
			t.Fatalf("cycle %d deleted plan page status %d body %s", cycle, code, body)
		}
		if code, body := getPage(t, app, ownerCookie, "/industry/pipelines/"); code != http.StatusOK ||
			strings.Contains(body, name) || strings.Contains(body, note) {
			t.Fatalf("cycle %d queue page status %d still leaks deleted plan", cycle, code)
		}
		if code, body := getPage(t, app, otherCookie, fmt.Sprintf("/industry/pipelines/?job=%d", otherJobID)); code != http.StatusOK {
			t.Fatalf("cycle %d other account plan page status %d body %s", cycle, code, body)
		}
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("plan delete flow made %d outbound ESI calls", calls)
	}
}
