package app

// Step 3 acceptance tests through the real router and an isolated PostgreSQL
// database. They use stored SDE fixtures and manual progress only; the
// counting transport fails any outbound ESI request.

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func seedPipelineStep3SDE(t *testing.T, app *Application) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (587,'Rifter',1),(691,'Rifter Blueprint',1),
		 (34,'Tritanium',1),(35,'Pyerite',1),(36,'Mexallon',1),(37,'Isogen',1),(92001,'Test Reaction Product',1),(91002,'Test Reaction Formula',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(691,587,1,6000,false),(91002,92001,1,3600,true)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity)
		 VALUES(691,34,32000),(691,35,6000),(691,36,2500),(691,37,500),(91002,34,100)`,
	} {
		if _, err := app.pool.Exec(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
}

func step3Setup(t *testing.T) (*Application, *countingTransport, int64, int64) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedPipelineStep3SDE(t, app)
	first, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	second, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return app, transport, first.ID, second.ID
}

func step3Hidden(row, name string) string {
	_, after, _ := strings.Cut(row, `name="`+name+`"`)
	_, value, _ := strings.Cut(after, `value="`)
	value, _, _ = strings.Cut(value, `"`)
	return html.UnescapeString(value)
}

func step3Text(s string) string {
	for {
		before, after, ok := strings.Cut(s, "<")
		_, rest, ok2 := strings.Cut(after, ">")
		if !ok || !ok2 {
			break
		}
		s = before + " " + rest
	}
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}

func step3IntAfter(s, marker string) int64 {
	_, after, _ := strings.Cut(s, marker)
	n, _ := strconv.ParseInt(after[:len(after)-len(strings.TrimLeft(after, "0123456789"))], 10, 64)
	return n
}

type step3Line struct {
	Status   string
	TargetID int64
	Seconds  int64
	Values   url.Values
}

func step3Lines(t *testing.T, body string) []step3Line {
	t.Helper()
	var out []step3Line
	for {
		_, rest, ok := strings.Cut(body, `<tr class="pipeline-line"`)
		if !ok {
			return out
		}
		row, _, ok := strings.Cut(rest, "</tr>")
		if !ok {
			t.Fatal("unterminated pipeline line row")
		}
		body = rest[len(row)+5:]
		line := step3Line{Seconds: step3IntAfter(row, `data-pipeline-seconds="`), Values: url.Values{}}
		if k := strings.Index(row, "pipeline-status is-"); k >= 0 {
			raw, _, _ := strings.Cut(row[k+len("pipeline-status is-"):], `"`)
			if fields := strings.Fields(raw); len(fields) > 0 {
				line.Status = fields[0]
			}
		}
		lineForm := row
		if k := strings.Index(row, `class="pipeline-line-form"`); k >= 0 {
			lineForm = row[k:]
			if start := strings.Index(lineForm, ">"); start >= 0 {
				lineForm = lineForm[start+1:]
			}
			if end := strings.Index(lineForm, "</form>"); end >= 0 {
				lineForm = lineForm[:end]
			}
		}
		for _, key := range []string{"revision", "job_id", "action", "step_key", "line_key", "signature"} {
			line.Values.Set(key, step3Hidden(lineForm, key))
		}
		if stepKey := line.Values.Get("step_key"); strings.HasPrefix(stepKey, "target:") {
			line.TargetID, _ = strconv.ParseInt(strings.TrimPrefix(stepKey, "target:"), 10, 64)
		}
		if line.Values.Get("action") != "line" || line.Values.Get("revision") == "" || line.Values.Get("job_id") == "" ||
			line.Values.Get("step_key") == "" || line.Values.Get("line_key") != "step" || line.Values.Get("signature") == "" {
			t.Fatalf("rendered step form = %v", line.Values)
		}
		out = append(out, line)
	}
}

func step3LinesForTarget(t *testing.T, body string, targetID int64) []step3Line {
	t.Helper()
	lines := slices.DeleteFunc(step3Lines(t, body), func(l step3Line) bool { return l.TargetID != targetID })
	if len(lines) == 0 {
		t.Fatalf("no rendered plan lines for target %d", targetID)
	}
	return lines
}

func step3WantStatus(t *testing.T, body string, targetID int64, want string) {
	t.Helper()
	if got := step3LinesForTarget(t, body, targetID)[0].Status; got != want {
		t.Fatalf("target %d status = %q, want %q", targetID, got, want)
	}
}

func step3Progress(t *testing.T, body string, finished, total, percent, running int) {
	t.Helper()
	unit := "steps"
	if total == 1 {
		unit = "step"
	}
	want := fmt.Sprintf("%d / %d %s · %d%% of work", finished, total, unit, percent)
	if running > 0 {
		want += fmt.Sprintf(" · %d running", running)
	}
	if !strings.Contains(body, want) {
		t.Fatalf("progress %q missing", want)
	}
}

func step3WantOrder(t *testing.T, body string, want ...int64) {
	t.Helper()
	_, queue, ok := strings.Cut(body, `class="pipeline-jobs"`)
	if !ok {
		t.Fatal("queue list missing")
	}
	queue, _, _ = strings.Cut(queue, "</ol>")
	var got []int64
	for _, part := range strings.Split(queue, `href="/industry/pipelines/?job=`)[1:] {
		id, _, _ := strings.Cut(part, `"`)
		n, _ := strconv.ParseInt(id, 10, 64)
		got = append(got, n)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("queue order = %v, want %v", got, want)
	}
}

func step3JobPage(t *testing.T, app *Application, cookie *http.Cookie, jobID int64) string {
	t.Helper()
	return step3JobView(t, app, cookie, jobID, "")
}

func step3JobView(t *testing.T, app *Application, cookie *http.Cookie, jobID int64, view string) string {
	t.Helper()
	path := fmt.Sprintf("/industry/pipelines/?job=%d", jobID)
	if view != "" {
		path += "&view=" + url.QueryEscape(view)
	}
	code, body := getPage(t, app, cookie, path)
	if code != http.StatusOK {
		t.Fatalf("GET job %d view %q: status %d body %s", jobID, view, code, body)
	}
	return body
}

func step3State(t *testing.T, app *Application, userID int64) (int64, []pipeline.Job) {
	t.Helper()
	revision, jobs, err := (pipeline.Store{Pool: app.pool}).List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return revision, jobs
}

func step3Job(t *testing.T, jobs []pipeline.Job, id int64) pipeline.Job {
	t.Helper()
	i := slices.IndexFunc(jobs, func(j pipeline.Job) bool { return j.ID == id })
	if i < 0 {
		t.Fatalf("job %d missing from queue %+v", id, jobs)
	}
	return jobs[i]
}

func step3Form(revision, jobID int64, action, name string, targets []pipeline.Target, ids bool) url.Values {
	form := url.Values{"action": {action}, "revision": {fmt.Sprint(revision)}, "name": {name}, "mode": {"build_new"}}
	if jobID > 0 {
		form.Set("job_id", fmt.Sprint(jobID))
	}
	for _, target := range targets {
		if ids {
			form.Add("target_id", fmt.Sprint(target.ID))
		}
		me := ""
		if target.MaterialEfficiency != nil {
			me = fmt.Sprint(*target.MaterialEfficiency)
		}
		fields := []string{"product_id", fmt.Sprint(target.ProductID), "recipe_kind", target.RecipeKind,
			"recipe_id", fmt.Sprint(target.RecipeID), "runs", fmt.Sprint(target.RunsPerLine),
			"lines", fmt.Sprint(target.Lines), "target_me", me, "target_te", "", "target_facility", "", "target_origin", ""}
		for i := 0; i < len(fields); i += 2 {
			form.Add(fields[i], fields[i+1])
		}
	}
	return form
}

func step3Rifter(runs, lines int64) pipeline.Target {
	me := int32(10)
	return pipeline.Target{ProductID: 587, RecipeKind: "blueprint", RecipeID: 691, RunsPerLine: runs, Lines: lines, MaterialEfficiency: &me}
}

func step3Create(t *testing.T, app *Application, cookie *http.Cookie, userID, revision int64, name string, targets ...pipeline.Target) int64 {
	t.Helper()
	step3Send(t, app, cookie, step3Form(revision, 0, "create", name, targets, false), http.StatusSeeOther)
	_, jobs := step3State(t, app, userID)
	for _, job := range jobs {
		if job.Name == name {
			return job.ID
		}
	}
	t.Fatalf("created job %q missing", name)
	return 0
}

func step3Send(t *testing.T, app *Application, cookie *http.Cookie, form url.Values, want int) {
	t.Helper()
	code, body := postForm(t, app, cookie, "/industry/pipelines/", form)
	if code != want {
		t.Fatalf("POST: status %d, want %d, body %s", code, want, body)
	}
}

func step3Act(t *testing.T, app *Application, cookie *http.Cookie, body string, jobID, targetID int64, index int, action string) string {
	t.Helper()
	lines := step3LinesForTarget(t, body, targetID)
	if index < 0 || index >= len(lines) {
		t.Fatalf("target %d has %d lines, index %d", targetID, len(lines), index)
	}
	form := maps.Clone(lines[index].Values)
	form.Set("line_action", action)
	step3Send(t, app, cookie, form, http.StatusSeeOther)
	return step3JobPage(t, app, cookie, jobID)
}

func step3Count(t *testing.T, app *Application, query string, args ...any) int {
	t.Helper()
	var count int
	if err := app.pool.QueryRow(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestPipelineStep3HTTPPlanManualAndQueue(t *testing.T) {
	app, transport, userID, _ := step3Setup(t)
	sessionOne := sessionCookie(t, app, userID, 0, "")
	sessionTwo := sessionCookie(t, app, userID, 0, "")
	if sessionOne.Value == sessionTwo.Value {
		t.Fatal("second session reused the first session cookie")
	}

	type match struct {
		ProductID, RecipeID int64
		Kind                string
	}
	for _, tc := range []struct {
		query, kind, shown string
		product, recipe    int64
	}{
		{"Rifter Blueprint", "blueprint", "Rifter", 587, 691},
		{"Test Reaction Formula", "reaction", "Test Reaction Product", 92001, 91002},
	} {
		code, body := getPage(t, app, sessionOne, "/industry/pipelines/search?q="+url.QueryEscape(tc.query))
		var matches []match
		if code != http.StatusOK || json.Unmarshal([]byte(body), &matches) != nil || !slices.ContainsFunc(matches, func(m match) bool {
			return m.ProductID == tc.product && m.Kind == tc.kind && m.RecipeID == tc.recipe
		}) {
			t.Fatalf("search %q: status %d body %s", tc.query, code, body)
		}
	}

	jobOne := step3Create(t, app, sessionOne, userID, 1, "Rifter solo", step3Rifter(1, 1))
	pageOne := step3JobPage(t, app, sessionOne, jobOne)
	if !strings.Contains(pageOne, "<h3>Plan</h3>") || strings.Contains(pageOne, "Gross plan preview") {
		t.Fatal("job page is not the real Plan")
	}
	pageText := step3Text(step3JobView(t, app, sessionOne, jobOne, "breakdown"))
	for _, material := range []struct{ name, qty string }{
		{"Tritanium", "28800"}, {"Pyerite", "5400"}, {"Mexallon", "2250"}, {"Isogen", "450"},
	} {
		if !strings.Contains(pageText, material.name) || !strings.Contains(pageText, material.qty) {
			t.Fatalf("material %s %s missing from Breakdown", material.name, material.qty)
		}
	}
	if strings.Contains(pageOne, "data-pipeline-make") || strings.Contains(pageOne, "data-pipeline-source") {
		t.Fatal("Plan view still renders Breakdown Sources Make/Buy controls")
	}
	planText := step3Text(pageOne)
	for _, material := range []struct{ name, qty string }{
		{"Tritanium", "28800"}, {"Pyerite", "5400"}, {"Mexallon", "2250"}, {"Isogen", "450"},
	} {
		if !strings.Contains(planText, material.name) || !strings.Contains(planText, material.qty) {
			t.Fatalf("Plan input %s %s missing", material.name, material.qty)
		}
	}
	rev, jobs := step3State(t, app, userID)
	oneTarget := step3Job(t, jobs, jobOne).Targets[0]
	if lines := step3LinesForTarget(t, pageOne, oneTarget.ID); oneTarget.ID == 0 || len(lines) != 1 || lines[0].Seconds != 6000 || lines[0].Status != "not_started" {
		t.Fatalf("one-Rifter plan line = %+v", lines)
	}

	jobTwo := step3Create(t, app, sessionOne, userID, rev, "Rifter split", step3Rifter(2, 1), step3Rifter(1, 3))
	_, jobs = step3State(t, app, userID)
	twoJob := step3Job(t, jobs, jobTwo)
	targetSplit, targetParallel := twoJob.Targets[0].ID, twoJob.Targets[1].ID
	if len(twoJob.Targets) != 2 || targetSplit == 0 || targetParallel == 0 || targetSplit == targetParallel ||
		twoJob.Targets[0].RunsPerLine != 2 || twoJob.Targets[0].Lines != 1 || twoJob.Targets[1].RunsPerLine != 1 || twoJob.Targets[1].Lines != 3 {
		t.Fatalf("duplicate targets/splits = %+v", twoJob.Targets)
	}

	pageTwo := step3JobPage(t, app, sessionTwo, jobTwo)
	step3WantOrder(t, pageTwo, jobOne, jobTwo)
	if lines := step3LinesForTarget(t, pageTwo, targetSplit); len(lines) != 1 || lines[0].Seconds != 12000 {
		t.Fatalf("split target lines = %+v", lines)
	}
	parallel := step3LinesForTarget(t, pageTwo, targetParallel)
	if len(parallel) != 1 {
		t.Fatalf("parallel target steps = %d, want 1", len(parallel))
	}
	if parallel[0].Seconds != 6000 || parallel[0].Status != "not_started" {
		t.Fatalf("parallel target step = %+v, want longest live line 6000 seconds", parallel[0])
	}

	// Manual actions POST the keys rendered in each line form.
	pageTwo = step3Act(t, app, sessionTwo, pageTwo, jobTwo, targetSplit, 0, "start")
	step3WantStatus(t, pageTwo, targetSplit, "started")
	note := `<script>alert(1)</script> & "ship"`
	rev, _ = step3State(t, app, userID)
	step3Send(t, app, sessionOne, url.Values{"action": {"job_note"}, "revision": {fmt.Sprint(rev)}, "job_id": {fmt.Sprint(jobTwo)},
		"view": {"plan"}, "job_note": {note}}, http.StatusSeeOther)
	pageTwo = step3JobPage(t, app, sessionOne, jobTwo)
	if strings.Contains(pageTwo, note) || strings.Contains(pageTwo, `<script>alert(1)</script>`) ||
		!strings.Contains(pageTwo, "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(pageTwo, "&amp;") {
		t.Fatal("job note was not HTML-escaped on reload")
	}
	step3WantStatus(t, pageTwo, targetSplit, "started")

	// 12,000 finished seconds of 30,000 total is 40%, counted over two steps.
	for _, step := range []struct {
		cookie        *http.Cookie
		target        int64
		action, want  string
		done, running int
		percent       int
	}{
		{sessionTwo, targetSplit, "finish", "finished", 1, 0, 40},
		{sessionOne, targetParallel, "start", "started", 1, 1, 40},
		{sessionTwo, targetParallel, "reset", "not_started", 1, 0, 40},
		{sessionOne, targetParallel, "finish", "finished", 2, 0, 100},
	} {
		pageTwo = step3Act(t, app, step.cookie, pageTwo, jobTwo, step.target, 0, step.action)
		step3WantStatus(t, pageTwo, step.target, step.want)
		step3Progress(t, pageTwo, step.done, 2, step.percent, step.running)
	}
	if !strings.Contains(pageTwo, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("manual actions lost the job note")
	}
	splitLine := step3LinesForTarget(t, pageTwo, targetSplit)[0]
	legacyNote := `<b>legacy</b> & "kept"`
	if _, err := app.pool.Exec(context.Background(), `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note) VALUES($1,$2,$3,$4,'not_started',$5)
		ON CONFLICT(job_id,step_key,line_key,definition_signature) DO UPDATE SET note=EXCLUDED.note`,
		jobTwo, splitLine.Values.Get("step_key"), splitLine.Values.Get("line_key"), splitLine.Values.Get("signature"), legacyNote); err != nil {
		t.Fatal(err)
	}
	pageTwo = step3JobPage(t, app, sessionTwo, jobTwo)
	if !strings.Contains(pageTwo, "Saved note: &lt;b&gt;legacy&lt;/b&gt; &amp;") || strings.Contains(pageTwo, legacyNote) {
		t.Fatal("legacy line note was not displayed read-only and escaped")
	}
	if strings.Contains(pageTwo, `name="note"`) || strings.Contains(pageTwo, `value="note"`) {
		t.Fatal("legacy line notes still expose editable line note controls")
	}

	// Top and bottom reorder with current queue revisions.
	rev, _ = step3State(t, app, userID)
	step3Send(t, app, sessionOne, url.Values{"action": {"bottom"}, "revision": {fmt.Sprint(rev)}, "job_id": {fmt.Sprint(jobOne)}}, http.StatusSeeOther)
	pageTwo = step3JobPage(t, app, sessionTwo, jobTwo)
	step3WantOrder(t, pageTwo, jobTwo, jobOne)
	rev, _ = step3State(t, app, userID)
	step3Send(t, app, sessionTwo, url.Values{"action": {"top"}, "revision": {fmt.Sprint(rev)}, "job_id": {fmt.Sprint(jobOne)}}, http.StatusSeeOther)
	pageTwo = step3JobPage(t, app, sessionOne, jobTwo)
	step3WantOrder(t, pageTwo, jobOne, jobTwo)
	step3Progress(t, pageTwo, 2, 2, 100, 0)

	// A stale reorder fails without losing an update from the other session.
	rev, jobs = step3State(t, app, userID)
	staleRev := rev
	jobOneData := step3Job(t, jobs, jobOne)
	step3Send(t, app, sessionOne, step3Form(rev, jobOne, "update", "Rifter solo updated", jobOneData.Targets, true), http.StatusSeeOther)
	staleOrder := url.Values{"action": {"bottom"}, "revision": {fmt.Sprint(staleRev)}, "job_id": {fmt.Sprint(jobOne)}}
	step3Send(t, app, sessionTwo, staleOrder, http.StatusBadRequest)
	orderPage := step3JobPage(t, app, sessionOne, jobOne)
	step3WantOrder(t, orderPage, jobOne, jobTwo)
	if !strings.Contains(orderPage, "Rifter solo updated") {
		t.Fatal("stale reorder lost the newer update")
	}

	// Editing the definition retains the unchanged step mark and sends the old
	// step mark to review; the replacement step records its own state.
	oldParallel := step3LinesForTarget(t, step3JobPage(t, app, sessionOne, jobTwo), targetParallel)[0]
	rev, jobs = step3State(t, app, userID)
	jobTwoData := step3Job(t, jobs, jobTwo)
	edited := slices.Clone(jobTwoData.Targets)
	me := int32(5)
	edited[1].Lines = 2
	edited[1].MaterialEfficiency = &me
	step3Send(t, app, sessionOne, step3Form(rev, jobTwo, "update", jobTwoData.Name, edited, true), http.StatusSeeOther)
	_, jobs = step3State(t, app, userID)
	afterEdit := step3Job(t, jobs, jobTwo)
	if len(afterEdit.Targets) != 2 || afterEdit.Targets[0].ID != targetSplit || afterEdit.Targets[1].ID != targetParallel || afterEdit.Targets[1].Lines != 2 {
		t.Fatalf("edit changed target identities: %+v", afterEdit.Targets)
	}
	pageTwo = step3JobPage(t, app, sessionTwo, jobTwo)
	if got := step3LinesForTarget(t, pageTwo, targetSplit); len(got) != 1 || got[0].Status != "finished" {
		t.Fatalf("unchanged step mark was not retained: %+v", got)
	}
	replacement := step3LinesForTarget(t, pageTwo, targetParallel)
	if len(replacement) != 1 || replacement[0].Status != "not_started" || replacement[0].Values.Get("signature") == oldParallel.Values.Get("signature") {
		t.Fatalf("replacement step credited or reused old signature: %+v", replacement)
	}
	step3Progress(t, pageTwo, 1, 2, 50, 0)
	i := strings.Index(pageTwo, "Marks needing review")
	if i < 0 {
		t.Fatal("obsolete mark review section missing")
	}
	end := strings.Index(pageTwo[i:], "</div>")
	review := step3Text(pageTwo[i : i+end])
	if !strings.Contains(review, "Finished") || !strings.Contains(review, "Rifter") || !strings.Contains(review, fmt.Sprintf("target %d", targetParallel)) {
		t.Fatalf("obsolete mark review = %q", review)
	}
	// Delete cascades targets and marks.
	rev, _ = step3State(t, app, userID)
	step3Send(t, app, sessionOne, url.Values{"action": {"delete"}, "revision": {fmt.Sprint(rev)}, "job_id": {fmt.Sprint(jobTwo)}}, http.StatusSeeOther)
	_, jobs = step3State(t, app, userID)
	if len(jobs) != 1 || jobs[0].ID != jobOne {
		t.Fatalf("queue after delete = %+v", jobs)
	}
	if step3Count(t, app, `SELECT count(*) FROM pipeline_targets WHERE job_id=$1`, jobTwo) != 0 ||
		step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobTwo) != 0 {
		t.Fatal("delete did not cascade targets and marks")
	}
	queuePage := step3JobPage(t, app, sessionTwo, jobOne)
	if strings.Contains(queuePage, "Rifter split") || strings.Contains(queuePage, fmt.Sprintf("?job=%d", jobTwo)) {
		t.Fatal("deleted job still appears in the queue")
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("pipeline pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep3HTTPGuards(t *testing.T) {
	app, transport, ownerID, otherID := step3Setup(t)
	ownerCookie := sessionCookie(t, app, ownerID, 0, "")
	otherCookie := sessionCookie(t, app, otherID, 0, "")
	const secret = "Owner secret Rifter job"
	jobOne := step3Create(t, app, ownerCookie, ownerID, 1, secret, step3Rifter(1, 1))
	rev, _ := step3State(t, app, ownerID)
	jobTwo := step3Create(t, app, ownerCookie, ownerID, rev, "Second owner job", step3Rifter(2, 1))
	_, jobs := step3State(t, app, ownerID)
	jobOneData, jobTwoData := step3Job(t, jobs, jobOne), step3Job(t, jobs, jobTwo)

	// Signed-out visitors see no private data and can mutate nothing.
	for _, path := range []string{"/industry/pipelines/", fmt.Sprintf("/industry/pipelines/?job=%d", jobOne), "/industry/pipelines/search?q=Rifter"} {
		code, body, _ := doReq(t, app, http.MethodGet, path, nil)
		if code != http.StatusSeeOther || strings.Contains(body, secret) || strings.Contains(body, "28800") || strings.Contains(body, `"ProductID":587`) {
			t.Fatalf("signed-out GET %s: status %d", path, code)
		}
	}
	rev, _ = step3State(t, app, ownerID)
	if code, _, _ := doReq(t, app, http.MethodPost, "/industry/pipelines/", step3Form(rev, jobOne, "delete", "", nil, false)); code != http.StatusSeeOther {
		t.Fatalf("signed-out delete status = %d", code)
	}
	if _, jobs = step3State(t, app, ownerID); len(jobs) != 2 {
		t.Fatalf("signed-out delete changed queue: %+v", jobs)
	}

	// Foreign accounts cannot read or mutate another owner's jobs.
	if code, body := getPage(t, app, otherCookie, fmt.Sprintf("/industry/pipelines/?job=%d", jobOne)); code != http.StatusNotFound || strings.Contains(body, secret) {
		t.Fatalf("foreign read: status %d", code)
	}
	for _, form := range map[string]url.Values{
		"delete": step3Form(1, jobOne, "delete", "", nil, false),
		"update": step3Form(1, jobOne, "update", "Stolen", jobOneData.Targets, true),
		"line": {"action": {"line"}, "revision": {"1"}, "job_id": {fmt.Sprint(jobOne)},
			"step_key": {"step"}, "line_key": {"step"}, "signature": {"sig"}, "line_action": {"start"}},
		"note": {"action": {"job_note"}, "revision": {"1"}, "job_id": {fmt.Sprint(jobOne)}, "job_note": {"hijack"}},
	} {
		step3Send(t, app, otherCookie, form, http.StatusBadRequest)
	}
	if _, jobs = step3State(t, app, ownerID); step3Job(t, jobs, jobOne).Name != secret || len(step3Job(t, jobs, jobOne).Targets) != 1 || step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobOne) != 0 {
		t.Fatal("foreign writes changed the owner's job")
	}

	// Invalid and forged IDs fail without writing.
	for _, path := range []string{
		"/industry/pipelines/?job=abc", "/industry/pipelines/?job=0", "/industry/pipelines/?job=999999",
		fmt.Sprintf("/industry/pipelines/?job=%d&job=%d", jobOne, jobOne),
	} {
		if code, body := getPage(t, app, ownerCookie, path); code != http.StatusNotFound || strings.Contains(body, secret) {
			t.Fatalf("invalid read %s: status %d", path, code)
		}
	}
	rev, _ = step3State(t, app, ownerID)
	step3Send(t, app, ownerCookie, step3Form(rev, jobOne, "create", "Forged", []pipeline.Target{step3Rifter(1, 1)}, false), http.StatusBadRequest)
	for _, forgedID := range []int64{jobTwoData.Targets[0].ID, 999999} {
		targets := slices.Clone(jobOneData.Targets)
		targets[0].ID = forgedID
		step3Send(t, app, ownerCookie, step3Form(rev, jobOne, "update", "Forged edit", targets, true), http.StatusBadRequest)
	}
	_, jobs = step3State(t, app, ownerID)
	if len(jobs) != 2 || step3Job(t, jobs, jobOne).Name != secret || step3Job(t, jobs, jobOne).Targets[0].ID != jobOneData.Targets[0].ID {
		t.Fatal("forged request changed jobs or added a job")
	}
	pageOne := step3JobPage(t, app, ownerCookie, jobOne)
	rendered := step3LinesForTarget(t, pageOne, jobOneData.Targets[0].ID)[0]
	for _, mutate := range map[string]func(url.Values){
		"stale signature": func(form url.Values) { form.Set("signature", "forged") },
		"stale step":      func(form url.Values) { form.Set("step_key", "forged") },
	} {
		form := maps.Clone(rendered.Values)
		form.Set("line_action", "start")
		mutate(form)
		step3Send(t, app, ownerCookie, form, http.StatusBadRequest)
	}
	if marks := step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobOne); marks != 0 {
		t.Fatalf("forged line actions created %d progress rows", marks)
	}
	// Cross-site submissions are refused by the CSRF guard without changes.
	lineForm := maps.Clone(rendered.Values)
	lineForm.Set("line_action", "start")
	lineForm.Set("revision", fmt.Sprint(rev))
	for _, headers := range []map[string]string{{"Sec-Fetch-Site": "cross-site"}, {"Origin": "https://evil.example"}} {
		req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(lineForm.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		req.AddCookie(ownerCookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CSRF status = %d, want 403", rec.Code)
		}
	}
	if after, jobs := step3State(t, app, ownerID); after != rev || len(jobs) != 2 || step3Count(t, app, `SELECT count(*) FROM pipeline_line_progress WHERE job_id=$1`, jobOne) != 0 {
		t.Fatal("CSRF requests changed queue progress")
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("guard tests made %d outbound ESI calls", calls)
	}
}

func TestPipelinePlanLineRedirectKeepsQueryBeforeFragment(t *testing.T) {
	app, transport, userID, _ := step3Setup(t)
	cookie := sessionCookie(t, app, userID, 0, "")
	jobID := step3Create(t, app, cookie, userID, 1, "Redirect state", step3Rifter(1, 1))
	for _, action := range []string{"start", "finish", "reset"} {
		page := step3JobPage(t, app, cookie, jobID)
		line := step3Lines(t, page)[0]
		form := maps.Clone(line.Values)
		form.Set("line_action", action)
		form.Set("view", "plan")
		form.Set("group_mode", "merged")
		form.Set("plan_sort", "actionable")
		req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("%s: status %d, want 303, body %s", action, rec.Code, rec.Body.String())
		}
		want := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan&group=merged&sort=actionable#pipeline-plan", jobID)
		if got := rec.Header().Get("Location"); got != want {
			t.Fatalf("%s redirect = %q, want %q", action, got, want)
		}
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("redirect checks made %d outbound ESI calls", calls)
	}
}
