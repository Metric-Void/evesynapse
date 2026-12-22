package app

// Step 4 HTTP acceptance through the real router and a disposable PostgreSQL
// database: canonical blueprint defaults, copied settings, direct reapply,
// job notes, and Breakdown Make/Buy. No browser, local stack or ESI traffic.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func step4HTTPSeedJaguar(t *testing.T, app *Application) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,published) VALUES (11400,'Jaguar',1),(11401,'Jaguar Blueprint',1)`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction)
		 VALUES(11401,11400,1,3600,false)`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES(11401,587,1)`,
	} {
		if _, err := app.pool.Exec(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
}

func step4HTTPGet(t *testing.T, app *Application, cookie *http.Cookie, path string) string {
	t.Helper()
	code, body := getPage(t, app, cookie, path)
	if code != http.StatusOK {
		t.Fatalf("GET %s: status %d body %s", path, code, body)
	}
	return body
}

func step4HTTPWantText(t *testing.T, label, body string, wants ...string) {
	t.Helper()
	text := step3Text(body)
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("%s: missing %q in %q", label, want, text)
		}
	}
}

func step4HTTPRejectText(t *testing.T, label, body string, unwanted ...string) {
	t.Helper()
	text := step3Text(body)
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Fatalf("%s: unexpected %q in %q", label, bad, text)
		}
	}
}

func step4HTTPSaveDefault(t *testing.T, app *Application, cookie *http.Cookie, recipeID int64, makeChoice string, me, te, maxRuns int) {
	t.Helper()
	form := url.Values{
		"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {fmt.Sprint(recipeID)},
		"make": {makeChoice}, "me": {fmt.Sprint(me)}, "te": {fmt.Sprint(te)},
		"max_runs": {fmt.Sprint(maxRuns)}, "facility": {""}, "decryptor": {""}, "origin": {""},
	}
	code, body := postForm(t, app, cookie, "/industry/blueprints/", form)
	if code != http.StatusSeeOther {
		t.Fatalf("save default %d: status %d body %s", recipeID, code, body)
	}
}

func step4HTTPTarget(productID, recipeID, runs, lines int64, me *int32) pipeline.Target {
	return pipeline.Target{ProductID: productID, RecipeKind: "blueprint", RecipeID: recipeID,
		RunsPerLine: runs, Lines: lines, MaterialEfficiency: me}
}

func step4HTTPDefaultFor(t *testing.T, job pipeline.Job, recipeID int64) pipeline.BlueprintDefault {
	t.Helper()
	var snapshot struct {
		Blueprints []pipeline.BlueprintDefault `json:"blueprints"`
	}
	if err := json.Unmarshal(job.Defaults, &snapshot); err != nil {
		t.Fatalf("decode copied defaults: %v", err)
	}
	for _, d := range snapshot.Blueprints {
		if d.RecipeID == recipeID {
			return d
		}
	}
	t.Fatalf("recipe %d missing from copied defaults %s", recipeID, job.Defaults)
	return pipeline.BlueprintDefault{}
}

func step4HTTPSaveNote(t *testing.T, app *Application, cookie *http.Cookie, revision, jobID int64, note string) {
	t.Helper()
	form := url.Values{
		"action": {"job_note"}, "revision": {fmt.Sprint(revision)}, "job_id": {fmt.Sprint(jobID)},
		"view": {"plan"}, "job_note": {note},
	}
	code, body := postForm(t, app, cookie, "/industry/pipelines/", form)
	if code != http.StatusSeeOther {
		t.Fatalf("save job note: status %d body %s", code, body)
	}
}

func step4HTTPSourceForm(t *testing.T, body string, productID int64) url.Values {
	t.Helper()
	_, rest, ok := strings.Cut(body, fmt.Sprintf(`id="pipeline-source-%d"`, productID))
	if !ok {
		t.Fatalf("Breakdown source row %d missing", productID)
	}
	row, _, ok := strings.Cut(rest, "</tr>")
	if !ok {
		t.Fatal("unterminated source row")
	}
	form := url.Values{}
	for _, key := range []string{"revision", "job_id", "view", "product_id", "recipe"} {
		value := step3Hidden(row, key)
		if value == "" {
			t.Fatalf("source form %d missing %s", productID, key)
		}
		form.Set(key, value)
	}
	return form
}

func step4HTTPReapplyForm(t *testing.T, body string) url.Values {
	t.Helper()
	_, rest, ok := strings.Cut(body, `class="pipeline-reapply"`)
	if !ok {
		t.Fatal("direct reapply form missing")
	}
	formPart, _, ok := strings.Cut(rest, "</form>")
	if !ok {
		t.Fatal("unterminated reapply form")
	}
	if !strings.Contains(formPart, "data-pipeline-reapply=") || !strings.Contains(formPart, `name="clear_overrides"`) {
		t.Fatalf("reapply form missing confirmation or explicit clear control: %s", formPart)
	}
	form := url.Values{}
	for _, key := range []string{"revision", "job_id", "view", "action", "token"} {
		value := step3Hidden(formPart, key)
		if value == "" {
			t.Fatalf("reapply form missing %s", key)
		}
		form.Set(key, value)
	}
	if form.Get("action") != "reapply" {
		t.Fatalf("reapply form action = %q", form.Get("action"))
	}
	return form
}

func step4HTTPCloneValues(values url.Values) url.Values {
	out := url.Values{}
	for key, list := range values {
		out[key] = append([]string(nil), list...)
	}
	return out
}

func step4HTTPPostReapply(t *testing.T, app *Application, cookie *http.Cookie, form url.Values) (int, string, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Header().Get("Location"), rec.Body.String()
}

func TestPipelineStep4HTTPBlueprintsDefaultsAndBreakdown(t *testing.T) {
	app, transport, ownerID, _ := step3Setup(t)
	step4HTTPSeedJaguar(t, app)
	cookie := sessionCookie(t, app, ownerID, 0, "")

	// Inline defaults page and JSON search replace the removed single edit
	// forms; the legacy save/delete POST endpoints and alias still work.
	searchJSON := getBlueprintDefaultsSearch(t, app, cookie, "Rifter")
	if searchJSON.NewToken == "" || len(searchJSON.Matches) == 0 {
		t.Fatalf("blueprint search = %+v", searchJSON)
	}
	var rifterMatch *blueprintDefaultsSearchMatch
	for i := range searchJSON.Matches {
		if searchJSON.Matches[i].RecipeID == 691 && searchJSON.Matches[i].Kind == "blueprint" {
			rifterMatch = &searchJSON.Matches[i]
		}
	}
	if rifterMatch == nil || rifterMatch.ProductID != 587 || rifterMatch.ProductName != "Rifter" ||
		rifterMatch.RecipeName != "Rifter Blueprint" || rifterMatch.Saved || rifterMatch.Token != searchJSON.NewToken {
		t.Fatalf("blueprint search Rifter = %+v", searchJSON)
	}
	defaultsPage := step4HTTPGet(t, app, cookie, "/industry/blueprints/")
	step4HTTPWantText(t, "blueprint defaults page", defaultsPage,
		"Blueprint and formula defaults", "No defaults yet", "All blueprints and formulas")
	if !strings.Contains(defaultsPage, `name="action" value="batch"`) || !strings.Contains(defaultsPage, `name="find"`) {
		t.Fatal("blueprint defaults page missing inline batch/search controls")
	}
	step4HTTPSaveDefault(t, app, cookie, 691, "buy", 10, 0, 5)
	defaultsPage = step4HTTPGet(t, app, cookie, "/industry/blueprints/")
	row := blueprintDefaultsRowHTML(t, defaultsPage, "blueprint:691")
	if blueprintDefaultsRowSelectedOption(t, row, "make") != "buy" ||
		blueprintDefaultsRowFieldValue(t, row, "me") != "10" ||
		blueprintDefaultsRowFieldValue(t, row, "te") != "0" ||
		blueprintDefaultsRowFieldValue(t, row, "max_runs") != "5" ||
		blueprintDefaultsRowFieldValue(t, row, "settings_token") == "" {
		t.Fatalf("blueprint saved row = %s", row)
	}
	step4HTTPSaveDefault(t, app, cookie, 691, "make", 8, 4, 3)
	defaultsPage = step4HTTPGet(t, app, cookie, "/industry/blueprints/")
	row = blueprintDefaultsRowHTML(t, defaultsPage, "blueprint:691")
	if blueprintDefaultsRowSelectedOption(t, row, "make") != "make" ||
		blueprintDefaultsRowFieldValue(t, row, "me") != "8" ||
		blueprintDefaultsRowFieldValue(t, row, "te") != "4" ||
		blueprintDefaultsRowFieldValue(t, row, "max_runs") != "3" {
		t.Fatalf("blueprint edited row = %s", row)
	}
	alias := step4HTTPGet(t, app, cookie, "/industry/pipelines/blueprints/")
	if !strings.Contains(alias, `data-bp-key="blueprint:691"`) ||
		!strings.Contains(alias, "Rifter Blueprint") {
		t.Fatalf("blueprint alias missing inline row: %s", alias)
	}
	aliasForm := url.Values{
		"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {"691"},
		"make": {"make"}, "me": {"8"}, "te": {"4"}, "max_runs": {"3"},
		"facility": {""}, "decryptor": {""}, "origin": {""},
	}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/blueprints/", aliasForm); code != http.StatusSeeOther {
		t.Fatalf("alias save: status %d body %s", code, body)
	}
	if code, body := postForm(t, app, cookie, "/industry/blueprints/", url.Values{
		"action": {"delete"}, "kind": {"blueprint"}, "recipe_id": {"691"},
	}); code != http.StatusSeeOther {
		t.Fatalf("delete defaults: status %d body %s", code, body)
	}
	step4HTTPWantText(t, "blueprint removed", step4HTTPGet(t, app, cookie, "/industry/blueprints/"), "No defaults yet")
	removedSearch := getBlueprintDefaultsSearch(t, app, cookie, "Rifter")
	for _, match := range removedSearch.Matches {
		if match.RecipeID == 691 && match.Kind == "blueprint" &&
			(match.Saved || match.Token != removedSearch.NewToken) {
			t.Fatalf("removed Rifter search match = %+v", match)
		}
	}

	// New jobs copy defaults including search MaxRuns; changed settings leave old jobs.
	step4HTTPSaveDefault(t, app, cookie, 691, "buy", 10, 0, 5)
	code, body := getPage(t, app, cookie, "/industry/pipelines/search?q=Rifter")
	var matches []struct {
		ProductID, RecipeID int64
		Kind                string
		MaxRuns             int64
	}
	if code != http.StatusOK || json.Unmarshal([]byte(body), &matches) != nil || !slices.ContainsFunc(matches, func(m struct {
		ProductID, RecipeID int64
		Kind                string
		MaxRuns             int64
	}) bool {
		return m.ProductID == 587 && m.RecipeID == 691 && m.Kind == "blueprint" && m.MaxRuns == 5
	}) {
		t.Fatalf("recipe search MaxRuns: status %d body %s", code, body)
	}
	search := step4HTTPGet(t, app, cookie, "/industry/pipelines/?new=1&find=Rifter")
	if !strings.Contains(search, `data-product="587"`) || !strings.Contains(search, `data-max-runs="5"`) {
		t.Fatalf("new-job search missing MaxRuns control: %s", search)
	}
	jobOld := step3Create(t, app, cookie, ownerID, 1, "Old defaults", step4HTTPTarget(587, 691, 1, 1, nil))
	_, jobs := step3State(t, app, ownerID)
	oldJob := step3Job(t, jobs, jobOld)
	if d := step4HTTPDefaultFor(t, oldJob, 691); d.MakeProduct || d.MaterialEfficiency != 10 || d.TimeEfficiency != 0 || d.MaxRunsPerLine != 5 {
		t.Fatalf("copied defaults = %+v", d)
	}
	step4HTTPWantText(t, "old Breakdown", step3JobView(t, app, cookie, jobOld, "breakdown"), "Tritanium", "28800", "Maximum runs per line", "5")

	step4HTTPSaveDefault(t, app, cookie, 691, "make", 0, 0, 2)
	code, body = getPage(t, app, cookie, "/industry/pipelines/search?q=Rifter")
	if code != http.StatusOK || json.Unmarshal([]byte(body), &matches) != nil || !slices.ContainsFunc(matches, func(m struct {
		ProductID, RecipeID int64
		Kind                string
		MaxRuns             int64
	}) bool {
		return m.ProductID == 587 && m.RecipeID == 691 && m.MaxRuns == 2
	}) {
		t.Fatalf("updated search MaxRuns: status %d body %s", code, body)
	}
	_, jobs = step3State(t, app, ownerID)
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, jobOld), 691); d.MakeProduct || d.MaterialEfficiency != 10 || d.MaxRunsPerLine != 5 {
		t.Fatalf("old job changed with settings: %+v", d)
	}
	step4HTTPWantText(t, "old Breakdown after settings", step3JobView(t, app, cookie, jobOld, "breakdown"), "Tritanium", "28800")
	rev, _ := step3State(t, app, ownerID)
	jobNew := step3Create(t, app, cookie, ownerID, rev, "New defaults", step4HTTPTarget(587, 691, 1, 1, nil))
	_, jobs = step3State(t, app, ownerID)
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, jobNew), 691); !d.MakeProduct || d.MaterialEfficiency != 0 || d.MaxRunsPerLine != 2 {
		t.Fatalf("new job defaults = %+v", d)
	}
	step4HTTPWantText(t, "new Breakdown", step3JobView(t, app, cookie, jobNew, "breakdown"), "Tritanium", "32000", "Maximum runs per line", "2")
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("blueprint pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep4HTTPReapplyAndJobNote(t *testing.T) {
	app, transport, ownerID, otherID := step3Setup(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	step4HTTPSaveDefault(t, app, cookie, 691, "make", 10, 0, 5)
	zero := int32(0)
	jobA := step3Create(t, app, cookie, ownerID, 1, "Reapply A", step4HTTPTarget(587, 691, 1, 1, &zero))
	rev, _ := step3State(t, app, ownerID)
	jobB := step3Create(t, app, cookie, ownerID, rev, "Reapply B", step4HTTPTarget(587, 691, 1, 1, nil))

	// One escaped note per job, isolated and preserved by an unrelated edit.
	noteA := `<script>alert(1)</script> & "A"`
	rev, _ = step3State(t, app, ownerID)
	step4HTTPSaveNote(t, app, cookie, rev, jobA, noteA)
	pageA := step3JobPage(t, app, cookie, jobA)
	if strings.Contains(pageA, noteA) || strings.Contains(pageA, `<script>alert(1)</script>`) ||
		!strings.Contains(pageA, "&lt;script&gt;alert(1)&lt;/script&gt;") || !strings.Contains(pageA, "&amp;") {
		t.Fatal("job note was not HTML-escaped")
	}
	rev, _ = step3State(t, app, ownerID)
	step4HTTPSaveNote(t, app, cookie, rev, jobB, "B note only")
	pageA = step3JobPage(t, app, cookie, jobA)
	pageB := step3JobPage(t, app, cookie, jobB)
	if strings.Contains(pageA, "B note only") || !strings.Contains(pageB, "B note only") || strings.Contains(pageB, "&lt;script&gt;alert") {
		t.Fatal("job notes leaked between jobs")
	}
	rev, _ = step3State(t, app, ownerID)
	foreignNote := url.Values{"action": {"job_note"}, "revision": {fmt.Sprint(rev)}, "job_id": {fmt.Sprint(jobA)},
		"view": {"plan"}, "job_note": {"hijack"}}
	if code, _ := postForm(t, app, sessionCookie(t, app, otherID, 0, ""), "/industry/pipelines/", foreignNote); code != http.StatusBadRequest {
		t.Fatalf("foreign job note status = %d, want 400", code)
	}
	_, jobs := step3State(t, app, ownerID)
	jobAData := step3Job(t, jobs, jobA)
	step3Send(t, app, cookie, step3Form(rev, jobA, "update", "Renamed A", jobAData.Targets, true), http.StatusSeeOther)
	_, jobs = step3State(t, app, ownerID)
	if got := step3Job(t, jobs, jobA); got.Note != noteA {
		t.Fatalf("unrelated edit changed job note: %q", got.Note)
	}
	pageA = step3JobPage(t, app, cookie, jobA)
	if !strings.Contains(pageA, "&lt;script&gt;alert(1)&lt;/script&gt;") || strings.Contains(pageA, noteA) {
		t.Fatal("unrelated edit lost escaped job note")
	}
	if target := step3Job(t, jobs, jobA).Targets[0]; target.MaterialEfficiency == nil || *target.MaterialEfficiency != 0 {
		t.Fatalf("target override before reapply = %+v", target)
	}
	step4HTTPWantText(t, "override Breakdown", step3JobView(t, app, cookie, jobA, "breakdown"), "Tritanium", "32000")

	// The direct form embeds a current defaults token without mutating the
	// job; the old preview query renders no changelist. Changing defaults
	// makes that token stale and rejects the old form without writes.
	step4HTTPSaveDefault(t, app, cookie, 691, "make", 5, 5, 3)
	pageForReapply := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobA))
	step4HTTPWantText(t, "direct reapply form", pageForReapply, "Reapply defaults")
	step4HTTPRejectText(t, "no preview changelist", pageForReapply,
		"Reapply copied defaults", "pipeline-reapply-preview", "preview=1")
	oldPreviewPage := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown&preview=1", jobA))
	step4HTTPRejectText(t, "preview query ignored", oldPreviewPage,
		"Reapply copied defaults", "pipeline-reapply-preview")
	oldForm := step4HTTPReapplyForm(t, pageForReapply)
	_, jobs = step3State(t, app, ownerID)
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, jobA), 691); d.MaterialEfficiency != 10 || d.TimeEfficiency != 0 || d.MaxRunsPerLine != 5 {
		t.Fatalf("GET reapply page mutated copied defaults: %+v", d)
	}
	step4HTTPSaveDefault(t, app, cookie, 691, "make", 4, 0, 2)
	if code, _ := postForm(t, app, cookie, "/industry/pipelines/", oldForm); code != http.StatusBadRequest {
		t.Fatalf("stale defaults token reapply status = %d, want 400", code)
	}
	_, jobs = step3State(t, app, ownerID)
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, jobA), 691); d.MaterialEfficiency != 10 || d.MaxRunsPerLine != 5 {
		t.Fatalf("stale defaults token changed job: %+v", d)
	}

	// Fresh page token applies directly, preserves target override, splits,
	// note, and leaves job B alone. The redirect keeps job A and its view.
	pageForReapply = step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobA))
	fresh := step4HTTPReapplyForm(t, pageForReapply)
	code, location, body := step4HTTPPostReapply(t, app, cookie, fresh)
	if code != http.StatusSeeOther || location != fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobA) {
		t.Fatalf("fresh direct reapply status=%d location=%q body=%s", code, location, body)
	}
	_, jobs = step3State(t, app, ownerID)
	reapplied := step3Job(t, jobs, jobA)
	if d := step4HTTPDefaultFor(t, reapplied, 691); d.MaterialEfficiency != 4 || d.TimeEfficiency != 0 || d.MaxRunsPerLine != 2 {
		t.Fatalf("reapplied defaults = %+v", d)
	}
	if target := reapplied.Targets[0]; target.MaterialEfficiency == nil || *target.MaterialEfficiency != 0 || reapplied.Note != noteA {
		t.Fatalf("reapply lost override/note: %+v", reapplied)
	}
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, jobB), 691); d.MaterialEfficiency != 10 || d.MaxRunsPerLine != 5 {
		t.Fatalf("reapply changed unrelated job: %+v", d)
	}
	step4HTTPWantText(t, "preserved override Breakdown", step3JobView(t, app, cookie, jobA, "breakdown"), "Tritanium", "32000")

	// Missing token, stale revision and foreign owners are rejected without writes.
	withoutToken := step4HTTPCloneValues(fresh)
	withoutToken.Del("token")
	if code, _ := postForm(t, app, cookie, "/industry/pipelines/", withoutToken); code != http.StatusBadRequest {
		t.Fatalf("missing token reapply status = %d, want 400", code)
	}
	rev, _ = step3State(t, app, ownerID)
	staleRevision := step4HTTPCloneValues(fresh)
	staleRevision.Set("revision", fmt.Sprint(rev-1))
	if code, _ := postForm(t, app, cookie, "/industry/pipelines/", staleRevision); code != http.StatusBadRequest {
		t.Fatalf("stale revision reapply status = %d, want 400", code)
	}
	foreignForm := step4HTTPReapplyForm(t, pageForReapply)
	if code, _ := postForm(t, app, sessionCookie(t, app, otherID, 0, ""), "/industry/pipelines/", foreignForm); code != http.StatusBadRequest {
		t.Fatalf("foreign reapply status = %d, want 400", code)
	}
	_, jobs = step3State(t, app, ownerID)
	if target := step3Job(t, jobs, jobA).Targets[0]; target.MaterialEfficiency == nil || *target.MaterialEfficiency != 0 {
		t.Fatalf("rejected reapply changed override: %+v", target)
	}

	// Explicit clear resets the override to the reapplied copied default.
	pageForClear := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobA))
	clearForm := step4HTTPReapplyForm(t, pageForClear)
	clearForm.Set("clear_overrides", "1")
	code, location, body = step4HTTPPostReapply(t, app, cookie, clearForm)
	if code != http.StatusSeeOther || location != fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobA) {
		t.Fatalf("clear direct reapply status=%d location=%q body=%s", code, location, body)
	}
	_, jobs = step3State(t, app, ownerID)
	cleared := step3Job(t, jobs, jobA)
	if target := cleared.Targets[0]; target.MaterialEfficiency != nil || cleared.Note != noteA {
		t.Fatalf("clear reapply lost state or kept override: %+v", cleared)
	}
	step4HTTPWantText(t, "cleared override Breakdown", step3JobView(t, app, cookie, jobA, "breakdown"), "Tritanium", "30720")
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("reapply pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep4HTTPBreakdownMakeBuy(t *testing.T) {
	app, transport, ownerID, _ := step3Setup(t)
	step4HTTPSeedJaguar(t, app)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	step4HTTPSaveDefault(t, app, cookie, 691, "buy", 10, 0, 5)
	step4HTTPSaveDefault(t, app, cookie, 11401, "make", 10, 0, 5)
	jobID := step3Create(t, app, cookie, ownerID, 1, "Rifter and Jaguar",
		step4HTTPTarget(587, 691, 1, 1, nil), step4HTTPTarget(11400, 11401, 1, 1, nil))
	_, jobs := step3State(t, app, ownerID)
	ids := []int64{step3Job(t, jobs, jobID).Targets[0].ID, step3Job(t, jobs, jobID).Targets[1].ID}

	plan := step3JobPage(t, app, cookie, jobID)
	if strings.Contains(plan, "data-pipeline-make") || strings.Contains(plan, `name="depth"`) {
		t.Fatal("Plan view must not render Breakdown Sources/Make-Buy or a depth field")
	}
	if len(step3LinesForTarget(t, plan, ids[0])) != 1 || len(step3LinesForTarget(t, plan, ids[1])) != 1 {
		t.Fatal("root Rifter and Jaguar lines missing from Plan")
	}
	breakdown := step3JobView(t, app, cookie, jobID, "breakdown")
	step4HTTPWantText(t, "initial Breakdown", breakdown, "Rifter", "Jaguar", "Tritanium", "28800")
	step4HTTPRejectText(t, "initial Breakdown", breakdown, "57,600")
	if strings.Contains(breakdown, `name="depth"`) || strings.Contains(breakdown, "Maximum depth") {
		t.Fatal("Breakdown exposes a depth control")
	}

	// Make the Rifter ingredient through the Breakdown form: both root and
	// Jaguar's hull use Tritanium (28,800 + 28,800).
	makeForm := step4HTTPSourceForm(t, breakdown, 587)
	if makeForm.Get("recipe") != "blueprint:691" {
		t.Fatalf("source recipe = %q", makeForm.Get("recipe"))
	}
	makeForm.Set("action", "make")
	if code, body := postForm(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID), makeForm); code != http.StatusSeeOther {
		t.Fatalf("make ingredient: status %d body %s", code, body)
	}
	breakdown = step3JobView(t, app, cookie, jobID, "breakdown")
	step4HTTPWantText(t, "made ingredient Breakdown", breakdown, "Tritanium", "57,600")
	plan = step3JobPage(t, app, cookie, jobID)
	if strings.Contains(plan, "data-pipeline-make") {
		t.Fatal("Make/Buy controls leaked onto Plan after Make")
	}
	if len(step3LinesForTarget(t, plan, ids[0])) != 1 || len(step3LinesForTarget(t, plan, ids[1])) != 1 {
		t.Fatal("root target lines changed after making Rifter ingredient")
	}

	// Buy the ingredient again: the Rifter root target still requires 28,800.
	buyForm := step4HTTPSourceForm(t, breakdown, 587)
	buyForm.Set("action", "buy")
	if code, body := postForm(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID), buyForm); code != http.StatusSeeOther {
		t.Fatalf("buy ingredient: status %d body %s", code, body)
	}
	breakdown = step3JobView(t, app, cookie, jobID, "breakdown")
	step4HTTPWantText(t, "bought ingredient Breakdown", breakdown, "Tritanium", "28800")
	step4HTTPRejectText(t, "bought ingredient Breakdown", breakdown, "57,600")
	plan = step3JobPage(t, app, cookie, jobID)
	if len(step3LinesForTarget(t, plan, ids[0])) != 1 {
		t.Fatal("bought ingredient removed the root Rifter target")
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("Breakdown pages made %d outbound ESI calls", calls)
	}
}
