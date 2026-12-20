package app

// Quick site integration tests through the real router and embedded PostgreSQL.
// They exercise the Plan and Breakdown Sources site dropdowns, the
// product-scoped action=site POST, and rejection rules using the Step 4 exact
// facility fixture. No outbound ESI calls are allowed.

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

type quickSiteOption struct {
	Value, Label string
	Selected     bool
}

type quickSiteForm struct {
	Values   url.Values
	Options  []quickSiteOption
	Selected string
}

func quickSiteAttr(tag, name string) (string, bool) {
	pattern := regexp.MustCompile(`(?i)(?:^|\s)` + regexp.QuoteMeta(name) + `\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	match := pattern.FindStringSubmatch(tag)
	if match == nil {
		return "", false
	}
	value := match[1]
	if value == "" {
		value = match[2]
	}
	if value == "" {
		value = match[3]
	}
	return html.UnescapeString(value), true
}

func quickSiteHasAttr(tag, name string) bool {
	pattern := regexp.MustCompile(`(?i)(?:^|\s)` + regexp.QuoteMeta(name) + `(?:\s*=|[\s>])`)
	return pattern.MatchString(tag)
}

func quickSiteTagText(raw string) string {
	return strings.TrimSpace(step3Text(raw))
}

func quickSiteForms(t *testing.T, body string) []quickSiteForm {
	t.Helper()
	var out []quickSiteForm
	position := 0
	for {
		index := strings.Index(body[position:], "<form")
		if index < 0 {
			break
		}
		start := position + index
		end := strings.Index(body[start:], "</form>")
		if end < 0 {
			t.Fatal("unterminated form in page")
		}
		chunk := body[start : start+end]
		position = start + end
		form := quickSiteForm{Values: url.Values{}}
		isSite := false
		for _, tag := range regexp.MustCompile(`<input\b[^>]*>|<button\b[^>]*>|<select\b[^>]*>`).FindAllString(chunk, -1) {
			name, _ := quickSiteAttr(tag, "name")
			value, _ := quickSiteAttr(tag, "value")
			if name == "action" && value == "site" {
				isSite = true
			}
			if strings.HasPrefix(tag, "<input") {
				if name != "" && value != "" {
					form.Values.Add(name, value)
				}
			}
		}
		if !isSite {
			continue
		}
		for _, selectTag := range regexp.MustCompile(`<select\b[^>]*>`).FindAllString(chunk, -1) {
			if name, _ := quickSiteAttr(selectTag, "name"); name != "facility" {
				continue
			}
			selectStart := strings.Index(chunk, selectTag)
			selectRest := chunk[selectStart+len(selectTag):]
			selectEnd := strings.Index(selectRest, "</select>")
			if selectEnd < 0 {
				t.Fatal("unterminated facility select")
			}
			for _, optionTag := range regexp.MustCompile(`(?s)<option\b[^>]*>(.*?)</option>`).FindAllStringSubmatch(selectRest[:selectEnd], -1) {
				full := optionTag[0]
				openEnd := strings.Index(full, ">")
				option := quickSiteOption{
					Label:    quickSiteTagText(optionTag[1]),
					Selected: quickSiteHasAttr(full[:openEnd+1], "selected"),
				}
				if value, ok := quickSiteAttr(full[:openEnd+1], "value"); ok {
					option.Value = value
				} else {
					option.Value = option.Label
				}
				if option.Selected {
					if form.Selected != "" {
						t.Fatalf("facility select has multiple selected options: %q and %q", form.Selected, option.Value)
					}
					form.Selected = option.Value
				}
				form.Options = append(form.Options, option)
			}
		}
		out = append(out, form)
	}
	return out
}

func quickSiteFormsFor(t *testing.T, body string, productID int64) []quickSiteForm {
	t.Helper()
	want := strconv.FormatInt(productID, 10)
	var out []quickSiteForm
	for _, form := range quickSiteForms(t, body) {
		if form.Values.Get("product_id") == want {
			out = append(out, form)
		}
	}
	return out
}

func quickSiteFormFor(t *testing.T, body string, productID int64) quickSiteForm {
	t.Helper()
	forms := quickSiteFormsFor(t, body, productID)
	if len(forms) == 0 {
		t.Fatalf("site dropdown for product %d missing", productID)
	}
	first := forms[0]
	for _, form := range forms[1:] {
		if form.Selected != first.Selected {
			t.Fatalf("product %d site dropdowns disagree: %q vs %q", productID, first.Selected, form.Selected)
		}
		if len(form.Options) != len(first.Options) {
			t.Fatalf("product %d site dropdown option counts differ", productID)
		}
	}
	return first
}

func quickSiteOptionFor(t *testing.T, form quickSiteForm, value string) quickSiteOption {
	t.Helper()
	for _, option := range form.Options {
		if option.Value == value {
			return option
		}
	}
	t.Fatalf("site option %q missing from %+v", value, form.Options)
	return quickSiteOption{}
}

func quickSiteAssertOptions(t *testing.T, label string, form quickSiteForm, siteIDs []int64, siteNames []string, unwanted ...string) {
	t.Helper()
	auto := quickSiteOptionFor(t, form, "0")
	if !strings.Contains(strings.ToLower(auto.Label), "automatic") {
		t.Fatalf("%s: Automatic option label = %q", label, auto.Label)
	}
	for i := range siteIDs {
		option := quickSiteOptionFor(t, form, strconv.FormatInt(siteIDs[i], 10))
		if option.Label != siteNames[i] {
			t.Fatalf("%s: site %d label = %q, want %q", label, siteIDs[i], option.Label, siteNames[i])
		}
	}
	for _, bad := range unwanted {
		for _, option := range form.Options {
			if option.Value == bad || strings.Contains(option.Label, bad) {
				t.Fatalf("%s: unwanted site option %+v in %+v", label, option, form.Options)
			}
		}
	}
}

func quickSiteAssertSelected(t *testing.T, label, body string, productID int64, want string) {
	t.Helper()
	if form := quickSiteFormFor(t, body, productID); form.Selected != want {
		t.Fatalf("%s: product %d selected site = %q, want %q; options=%+v", label, productID, form.Selected, want, form.Options)
	}
}

func quickSitePost(t *testing.T, app *Application, cookie *http.Cookie, revision, jobID, productID int64, facility, view string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{
		"action": {"site"}, "revision": {fmt.Sprint(revision)}, "job_id": {fmt.Sprint(jobID)},
		"product_id": {fmt.Sprint(productID)}, "facility": {facility},
	}
	if view != "" {
		form.Set("view", view)
	}
	req := httptest.NewRequest(http.MethodPost, "/industry/pipelines/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec
}

func quickSiteSend(t *testing.T, app *Application, cookie *http.Cookie, revision, jobID, productID int64, facility, view string) {
	t.Helper()
	rec := quickSitePost(t, app, cookie, revision, jobID, productID, facility, view)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("action=site product %d facility %q view %q: status %d body %s", productID, facility, view, rec.Code, rec.Body.String())
	}
	if location := rec.Header().Get("Location"); !strings.Contains(location, fmt.Sprintf("job=%d", jobID)) ||
		(view != "" && !strings.Contains(location, "view="+view)) {
		t.Fatalf("action=site redirect = %q, want job %d view %q", location, jobID, view)
	}
}

func quickSiteRevision(t *testing.T, app *Application, userID int64) int64 {
	t.Helper()
	return step4SitesRevision(t, app, userID)
}

func quickSiteSeedPI(t *testing.T, app *Application) int64 {
	t.Helper()
	ctx := context.Background()
	_, err := app.pool.Exec(ctx, `
		INSERT INTO sde_types(type_id,name,published) VALUES (93040,'Quick Site PI Product',1),(93041,'Quick Site PI Input',1) ON CONFLICT DO NOTHING;
		INSERT INTO sde_schematics(schematic_id,name,cycle_time) VALUES (94001,'Quick Site PI Schematic',1800) ON CONFLICT DO NOTHING;
		INSERT INTO sde_schematic_types(schematic_id,type_id,is_input,quantity) VALUES
		(94001,93040,false,1),(94001,93041,true,1) ON CONFLICT DO NOTHING`)
	if err != nil {
		t.Fatalf("seed quick site PI: %v", err)
	}
	var seeded int
	if err := app.pool.QueryRow(ctx, `SELECT count(*) FROM sde_schematic_types st
		JOIN sde_types p ON p.type_id=st.type_id AND p.published=1
		JOIN sde_schematics s ON s.schematic_id=st.schematic_id
		WHERE st.schematic_id=94001 AND st.type_id=93040 AND NOT st.is_input AND st.quantity > 0 AND s.cycle_time > 0`).Scan(&seeded); err != nil || seeded != 1 {
		t.Fatalf("quick site PI seed rows = %d err=%v", seeded, err)
	}
	return 93040
}

func TestPipelineQuickSitePlanAndBreakdown(t *testing.T) {
	app, transport, ownerID, otherID := step4SitesSetup(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	siteR := step4SitesRaitaru(t, app, ownerID, "Rifter Raitaru", 37154)
	step4SitesRaitaru(t, app, ownerID, "Jaguar Raitaru", 43855)
	siteS := step4SitesSotiyo(t, app, ownerID, "Sotiyo Null")
	step4SitesRaitaru(t, app, otherID, "Other Raitaru", 37154)
	insertSelectionFacility(t, app, ownerID, "Reaction Tatara", selectionNullsec,
		35836, "reaction", false, true, nil, nil, false)
	step4SitesSaveDefault(t, app, cookie, 691, siteS)
	step4SitesSaveDefault(t, app, cookie, 11401, siteR)
	const (
		rigged = "material 0.9702 · time 0.8500 · cost 0.9700"
		plain  = "material 0.9900 · time 0.8500 · cost 0.9700"
		sotiyo = "material 0.9900 · time 0.7000 · cost 0.9500"
	)
	job := step4SitesCreateJob(t, app, cookie, ownerID, "Quick site main",
		step4SitesTarget{ProductID: 11400, RecipeID: 11401})

	// Copied blueprint defaults are inherited before any explicit site choice:
	// the Jaguar root uses Rifter Raitaru (plain factors) and the Rifter child
	// uses Sotiyo Null from its copied default.
	breakdown := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Jaguar", ""),
		"Production site", "Rifter Raitaru (blueprint)", "Site factors", plain)
	_ = breakdown
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Rifter", ""),
		"Production site", "Sotiyo Null (blueprint)", "Site factors", sotiyo)
	// Both tabs render site dropdowns for every made product, with Automatic
	// and the account's eligible manufacturing sites.
	for _, productID := range []int64{11400, 587} {
		form := quickSiteFormFor(t, step3JobView(t, app, cookie, job, "plan"), productID)
		quickSiteAssertOptions(t, "plan", form, []int64{siteR, siteS}, []string{"Rifter Raitaru", "Sotiyo Null"}, "Other Raitaru", "Reaction Tatara")
		form = quickSiteFormFor(t, step3JobView(t, app, cookie, job, "breakdown"), productID)
		quickSiteAssertOptions(t, "breakdown", form, []int64{siteR, siteS}, []string{"Rifter Raitaru", "Sotiyo Null"}, "Other Raitaru", "Reaction Tatara")
	}

	// Explicit Automatic (0) bypasses the copied Sotiyo default for the Rifter
	// child and persists on both tabs.
	rev := quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, job, 587, "0", "breakdown")
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Rifter", ""),
		"Production site", "Rifter Raitaru (automatic)", "Site factors", rigged)
	for _, view := range []string{"plan", "breakdown"} {
		body := step3JobView(t, app, cookie, job, view)
		quickSiteAssertSelected(t, view, body, 587, "0")
	}
	lines := step4SitesPlanLines(t, app, cookie, job)
	if got := step4SitesMadeSeconds(lines); got != "[4250]" {
		t.Fatalf("automatic child plan seconds = %s, want [4250]", got)
	}

	// Pinning Sotiyo persists as an explicit site with its factors on both tabs.
	rev = quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, job, 587, fmt.Sprint(siteS), "plan")
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Rifter", ""),
		"Production site", "Sotiyo Null (explicit)", "Site factors", sotiyo)
	for _, view := range []string{"plan", "breakdown"} {
		body := step3JobView(t, app, cookie, job, view)
		quickSiteAssertSelected(t, view, body, 587, fmt.Sprint(siteS))
	}
	lines = step4SitesPlanLines(t, app, cookie, job)
	if got := step4SitesMadeSeconds(lines); got != "[3500]" {
		t.Fatalf("pinned child plan seconds = %s, want [3500]", got)
	}

	// The root quick site follows the same explicit Automatic then positive pin
	// rules and leaves the child's pinned site untouched.
	rev = quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, job, 11400, "0", "plan")
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Jaguar", ""),
		"Production site", "Jaguar Raitaru (automatic)", "Site factors", rigged)
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Rifter", ""),
		"Production site", "Sotiyo Null (explicit)", "Site factors", sotiyo)
	for _, view := range []string{"plan", "breakdown"} {
		body := step3JobView(t, app, cookie, job, view)
		quickSiteAssertSelected(t, view, body, 11400, "0")
		quickSiteAssertSelected(t, view, body, 587, fmt.Sprint(siteS))
	}
	rev = quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, job, 11400, fmt.Sprint(siteS), "breakdown")
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Jaguar", ""),
		"Production site", "Sotiyo Null (explicit)", "Site factors", sotiyo)
	rootID := step4SitesTargetIDs(t, app, ownerID, job)[0]
	lines = step4SitesPlanLines(t, app, cookie, job)
	if got := step4SitesRootSeconds(t, lines, rootID); got != 7000 || step4SitesMadeSeconds(lines) != "[3500]" {
		t.Fatalf("root pin plan = %+v, want root 7000 and child [3500]", lines)
	}
	for _, view := range []string{"plan", "breakdown"} {
		body := step3JobView(t, app, cookie, job, view)
		quickSiteAssertSelected(t, view, body, 11400, fmt.Sprint(siteS))
		quickSiteAssertSelected(t, view, body, 587, fmt.Sprint(siteS))
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("quick site pages made %d ESI calls", calls)
	}
}

func TestPipelineQuickSiteSharedIntermediateAndDuplicateRoots(t *testing.T) {
	app, transport, ownerID, _ := step4SitesSetup(t)
	step4SitesSeedSharedChild(t, app)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	siteR := step4SitesRaitaru(t, app, ownerID, "Rifter Raitaru", 37154)
	siteS := step4SitesSotiyo(t, app, ownerID, "Split Sotiyo")
	step4SitesSaveDefault(t, app, cookie, 93103, 0)
	const (
		rigged = "material 0.9702 · time 0.8500 · cost 0.9700"
		sotiyo = "material 0.9900 · time 0.7000 · cost 0.9500"
	)
	job := step4SitesCreateJob(t, app, cookie, ownerID, "Quick site shared",
		step4SitesTarget{ProductID: 93001, RecipeID: 93101}, step4SitesTarget{ProductID: 93002, RecipeID: 93102})
	targets := step4SitesTargetIDs(t, app, ownerID, job)
	if len(targets) != 2 {
		t.Fatalf("targets = %v", targets)
	}
	rootA, rootB := targets[0], targets[1]

	// The shared intermediate stays one job-wide batch and the site dropdown is
	// present for all three made products on both tabs.
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Shared Test Module", "Shared batch"),
		"Needed", "9", "Batch excess", "1", "Production site", "Rifter Raitaru (automatic)",
		"Site factors", rigged)
	for _, view := range []string{"plan", "breakdown"} {
		body := step3JobView(t, app, cookie, job, view)
		for _, productID := range []int64{93001, 93002, 93010} {
			form := quickSiteFormFor(t, body, productID)
			quickSiteAssertOptions(t, view, form, []int64{siteR, siteS}, []string{"Rifter Raitaru", "Split Sotiyo"})
		}
	}

	// Product-scoped ME/TE override applies across the whole job.
	rev := quickSiteRevision(t, app, ownerID)
	overrideForm := url.Values{
		"action": {"override"}, "revision": {fmt.Sprint(rev)}, "job_id": {fmt.Sprint(job)},
		"product_id": {"93010"}, "me": {"5"}, "te": {"10"}, "max_runs": {"1"},
		"facility": {""}, "decryptor": {""}, "origin": {""}, "science_mode": {""},
		"view": {"breakdown"},
	}
	step3Send(t, app, cookie, overrideForm, http.StatusSeeOther)

	// Setting the shared intermediate's site preserves its ME/TE/cap override
	// and keeps the single shared batch across both targets.
	rev = quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, job, 93010, fmt.Sprint(siteS), "breakdown")
	shared := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Shared Test Module", "Shared batch"),
		"Needed", "9", "Batch excess", "1", "Production site", "Split Sotiyo (explicit)",
		"Site factors", sotiyo, "Material efficiency", "5 (override)",
		"Time efficiency", "10 (override)", "Maximum runs per line", "1 (override)")
	if !strings.Contains(step3Text(shared), "1 run · 10 made · 3150 s") || step4SitesInputQty(t, shared, "Shared Test Raw") != "941" {
		t.Fatalf("shared pinned override step = %s", step3Text(shared))
	}
	// No branch-scoped override or Inside target step remains.
	for _, view := range []string{"plan", "breakdown"} {
		body := step3JobView(t, app, cookie, job, view)
		if strings.Contains(body, "Inside target") || strings.Contains(body, "Whole job") || strings.Contains(body, "branch target") {
			t.Fatalf("%s leaked branch override control", view)
		}
		quickSiteAssertSelected(t, view, body, 93010, fmt.Sprint(siteS))
	}
	lines := step4SitesPlanLines(t, app, cookie, job)
	if len(lines) != 3 || step4SitesRootSeconds(t, lines, rootA) != 8500 ||
		step4SitesRootSeconds(t, lines, rootB) != 8500 || step4SitesMadeSeconds(lines) != "[3150]" {
		t.Fatalf("shared pinned override plan = %+v", lines)
	}

	// Explicit Automatic keeps ME/TE/cap and bypasses the copied default, if any.
	rev = quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, job, 93010, "0", "plan")
	shared = step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Shared Test Module", "Shared batch"),
		"Production site", "Rifter Raitaru (automatic)", "Site factors", rigged,
		"Material efficiency", "5 (override)", "Time efficiency", "10 (override)",
		"Maximum runs per line", "1 (override)")
	if step4SitesInputQty(t, shared, "Shared Test Raw") != "922" ||
		!strings.Contains(step3Text(shared), "1 run · 10 made · 3825 s") {
		t.Fatalf("shared automatic override step = %s", step3Text(shared))
	}
	lines = step4SitesPlanLines(t, app, cookie, job)
	if len(lines) != 3 || step4SitesMadeSeconds(lines) != "[3825]" {
		t.Fatalf("shared automatic override plan = %+v", lines)
	}

	// Duplicate roots of the same product all receive one product-scoped site.
	dup := step4SitesCreateJob(t, app, cookie, ownerID, "Quick site duplicate roots",
		step4SitesTarget{ProductID: 93001, RecipeID: 93101},
		step4SitesTarget{ProductID: 93001, RecipeID: 93101})
	dupTargets := step4SitesTargetIDs(t, app, ownerID, dup)
	if len(dupTargets) != 2 {
		t.Fatalf("duplicate targets = %v", dupTargets)
	}
	rev = quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, dup, 93001, fmt.Sprint(siteS), "plan")
	breakdown := step3JobView(t, app, cookie, dup, "breakdown")
	if got := strings.Count(step3Text(breakdown), "Split Sotiyo (explicit)"); got != 2 {
		t.Fatalf("duplicate root breakdown explicit site count = %d, want 2", got)
	}
	if got := strings.Count(step3Text(breakdown), "material 0.9900 · time 0.7000 · cost 0.9500"); got != 2 {
		t.Fatalf("duplicate root breakdown site factor count = %d, want 2", got)
	}
	plan := step3JobView(t, app, cookie, dup, "plan")
	if forms := quickSiteFormsFor(t, plan, 93001); len(forms) != 2 {
		t.Fatalf("duplicate root plan site pickers = %d, want 2", len(forms))
	}
	for _, view := range []string{"plan", "breakdown"} {
		quickSiteAssertSelected(t, view, step3JobView(t, app, cookie, dup, view), 93001, fmt.Sprint(siteS))
	}
	dupLines := step4SitesPlanLines(t, app, cookie, dup)
	if len(dupLines) != 3 {
		t.Fatalf("duplicate root plan = %+v", dupLines)
	}
	for _, targetID := range dupTargets {
		if got := step4SitesRootSeconds(t, dupLines, targetID); got != 7000 {
			t.Fatalf("duplicate root %d seconds = %d, want 7000", targetID, got)
		}
	}
	if got := step4SitesMadeSeconds(dupLines); got != "[4250]" {
		t.Fatalf("duplicate root shared child seconds = %s, want [4250]", got)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("quick site shared pages made %d ESI calls", calls)
	}
}

func TestPipelineQuickSiteRejections(t *testing.T) {
	app, transport, ownerID, otherID := step4SitesSetup(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	otherCookie := sessionCookie(t, app, otherID, 0, "")
	siteR := step4SitesRaitaru(t, app, ownerID, "Rifter Raitaru", 37154)
	siteS := step4SitesSotiyo(t, app, ownerID, "Sotiyo Null")
	otherSite := step4SitesRaitaru(t, app, otherID, "Other Raitaru", 37154)
	reactionSite := insertSelectionFacility(t, app, ownerID, "Reaction Tatara", selectionNullsec,
		35836, "reaction", false, true, nil, nil, false)
	legacySite := insertSelectionFacility(t, app, ownerID, "Legacy Raitaru", selectionJita,
		35825, "manufacturing", false, true, nil, []int64{35878}, true)
	piProduct := quickSiteSeedPI(t, app)

	// A job with a bought intermediate lets us verify Buy rejection too.
	buyJob := step4SitesCreateJob(t, app, cookie, ownerID, "Quick site buy",
		step4SitesTarget{ProductID: 11400, RecipeID: 11401})
	buyBreakdown := step3JobView(t, app, cookie, buyJob, "breakdown")
	if !strings.Contains(buyBreakdown, "Rifter") || len(quickSiteFormsFor(t, buyBreakdown, 587)) != 0 {
		t.Fatal("bought Rifter unexpectedly has a site dropdown")
	}
	step4SitesSaveDefault(t, app, cookie, 691, 0)
	job := step4SitesCreateJob(t, app, cookie, ownerID, "Quick site reject",
		step4SitesTarget{ProductID: 11400, RecipeID: 11401})
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Rifter", ""),
		"Production site", "Rifter Raitaru (automatic)")

	piRev := quickSiteRevision(t, app, ownerID)
	piJob := step3Create(t, app, cookie, ownerID, piRev, "Quick site PI",
		pipeline.Target{ProductID: piProduct, RecipeKind: "planetary", RecipeID: 94001, RunsPerLine: 1, Lines: 1})

	type rejection struct {
		name     string
		cookie   *http.Cookie
		jobID    int64
		product  int64
		facility string
		stale    bool
	}
	// Seed a valid pin first so stale/state checks compare against a real saved
	// override rather than default automatic selection.
	rev := quickSiteRevision(t, app, ownerID)
	quickSiteSend(t, app, cookie, rev, job, 587, fmt.Sprint(siteS), "breakdown")
	rev = quickSiteRevision(t, app, ownerID)
	otherRev := quickSiteRevision(t, app, otherID)

	for _, tc := range []rejection{
		{name: "stale revision", cookie: cookie, jobID: job, product: 587, facility: fmt.Sprint(siteR), stale: true},
		{name: "foreign job", cookie: otherCookie, jobID: job, product: 587, facility: fmt.Sprint(siteR)},
		{name: "foreign site", cookie: cookie, jobID: job, product: 587, facility: fmt.Sprint(otherSite)},
		{name: "missing site", cookie: cookie, jobID: job, product: 587, facility: "999999"},
		{name: "negative site", cookie: cookie, jobID: job, product: 587, facility: "-1"},
		{name: "malformed site", cookie: cookie, jobID: job, product: 587, facility: "site-a"},
		{name: "blank site", cookie: cookie, jobID: job, product: 587, facility: ""},
		{name: "reaction site", cookie: cookie, jobID: job, product: 587, facility: fmt.Sprint(reactionSite)},
		{name: "review site", cookie: cookie, jobID: job, product: 587, facility: fmt.Sprint(legacySite)},
		{name: "planetary product", cookie: cookie, jobID: piJob, product: piProduct, facility: fmt.Sprint(siteR)},
		{name: "bought product", cookie: cookie, jobID: buyJob, product: 587, facility: fmt.Sprint(siteR)},
		{name: "unknown product", cookie: cookie, jobID: job, product: 999999, facility: fmt.Sprint(siteR)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			revision := quickSiteRevision(t, app, ownerID)
			if tc.cookie == otherCookie {
				revision = quickSiteRevision(t, app, otherID)
			}
			if tc.name == "stale revision" {
				revision = rev - 1
			}
			rec := quickSitePost(t, app, tc.cookie, revision, tc.jobID, tc.product, tc.facility, "breakdown")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400; body %s", rec.Code, rec.Body.String())
			}
			if tc.cookie == cookie {
				if after := quickSiteRevision(t, app, ownerID); after != rev {
					t.Fatalf("rejected %s changed revision %d -> %d", tc.name, rev, after)
				}
				if tc.jobID == job {
					quickSiteAssertSelected(t, "after "+tc.name, step3JobView(t, app, cookie, job, "breakdown"), 587, fmt.Sprint(siteS))
				}
			} else if after := quickSiteRevision(t, app, otherID); after != otherRev {
				t.Fatalf("foreign rejection changed foreign revision %d -> %d", otherRev, after)
			}
		})
	}
	// The rejected choices changed neither the owner's revision nor the saved pin.
	if after := quickSiteRevision(t, app, ownerID); after != rev {
		t.Fatalf("rejections changed revision %d -> %d", rev, after)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("quick site rejection pages made %d ESI calls", calls)
	}
}
