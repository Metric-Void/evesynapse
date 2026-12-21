package app

// Step 4 site integration QA through the real router and embedded PostgreSQL.
// Facilities use the Step 2 exact-fit fixture; Plan rows reuse step3Lines and
// Breakdown assertions read one rendered Sources step-detail card at a time,
// while rejecting the removed bottom step tree.

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"evesynapse/internal/app/industryfac"
)

func step4SitesSetup(t *testing.T) (*Application, *countingTransport, int64, int64) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedFacilitySelectionSDE(t, app)
	ctx := context.Background()
	_, err := app.pool.Exec(ctx, `
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(691,'Rifter Blueprint',0,1),(11401,'Jaguar Blueprint',0,1),(34,'Tritanium',0,1),(35,'Pyerite',0,1) ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		(691,587,1,5000,false),(11401,11400,1,10000,false) ON CONFLICT (blueprint_type_id) DO UPDATE SET product_type_id=EXCLUDED.product_type_id,
		product_quantity=EXCLUDED.product_quantity,manufacturing_time_seconds=EXCLUDED.manufacturing_time_seconds,is_reaction=EXCLUDED.is_reaction;
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		(691,34,1000),(11401,587,1),(11401,35,1000) ON CONFLICT (blueprint_type_id,material_type_id) DO UPDATE SET quantity=EXCLUDED.quantity`)
	if err != nil {
		t.Fatalf("seed Step 4 SDE: %v", err)
	}
	owner, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return app, transport, owner.ID, other.ID
}

func step4SitesSeedSharedChild(t *testing.T, app *Application) {
	t.Helper()
	_, err := app.pool.Exec(context.Background(), `
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		(93001,'Alpha Test Hull',25,1),(93101,'Blueprint Alpha',0,1),(93002,'Beta Test Hull',25,1),
		(93102,'Blueprint Beta',0,1),(93010,'Shared Test Module',25,1),(93103,'Blueprint Shared',0,1),(93020,'Shared Test Raw',0,1) ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		(93101,93001,1,10000,false),(93102,93002,1,10000,false),(93103,93010,10,5000,false) ON CONFLICT (blueprint_type_id) DO UPDATE SET
		product_type_id=EXCLUDED.product_type_id,product_quantity=EXCLUDED.product_quantity,manufacturing_time_seconds=EXCLUDED.manufacturing_time_seconds,is_reaction=EXCLUDED.is_reaction;
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		(93101,93010,4),(93102,93010,5),(93103,93020,1000) ON CONFLICT (blueprint_type_id,material_type_id) DO UPDATE SET quantity=EXCLUDED.quantity`)
	if err != nil {
		t.Fatalf("seed shared child SDE: %v", err)
	}
}

func step4SitesRaitaru(t *testing.T, app *Application, userID int64, name string, rigID int64) int64 {
	t.Helper()
	return insertSelectionFacility(t, app, userID, name, selectionJita, industryfac.RaitaruTypeID,
		"manufacturing", false, true, []industryfac.FittedRig{{Slot: 0, TypeID: rigID}}, []int64{35878}, true)
}

func step4SitesSotiyo(t *testing.T, app *Application, userID int64, name string) int64 {
	t.Helper()
	return insertSelectionFacility(t, app, userID, name, selectionNullsec, industryfac.SotiyoTypeID,
		"manufacturing", false, true, []industryfac.FittedRig{}, []int64{35878}, true)
}

func step4SitesSaveDefault(t *testing.T, app *Application, cookie *http.Cookie, recipeID, facility int64) {
	t.Helper()
	form := url.Values{"action": {"save"}, "kind": {"blueprint"}, "recipe_id": {fmt.Sprint(recipeID)},
		"make": {"make"}, "me": {"0"}, "te": {"0"}, "max_runs": {"100"}, "decryptor": {""}, "origin": {""}, "facility": {""}}
	if facility > 0 {
		form.Set("facility", fmt.Sprint(facility))
	}
	if code, body := postForm(t, app, cookie, "/industry/blueprints/", form); code != http.StatusSeeOther {
		t.Fatalf("save default %d: status %d body %s", recipeID, code, body)
	}
}

type step4SitesTarget struct{ ID, ProductID, RecipeID, Facility int64 }

func step4SitesTargetForm(revision, jobID int64, action, name string, targets ...step4SitesTarget) url.Values {
	form := url.Values{"action": {action}, "revision": {fmt.Sprint(revision)}, "name": {name}, "mode": {"build_new"}}
	if jobID > 0 {
		form.Set("job_id", fmt.Sprint(jobID))
	}
	for _, target := range targets {
		if jobID > 0 {
			value := ""
			if target.ID > 0 {
				value = fmt.Sprint(target.ID)
			}
			form.Add("target_id", value)
		}
		facility := ""
		if target.Facility > 0 {
			facility = fmt.Sprint(target.Facility)
		}
		fields := []string{"product_id", fmt.Sprint(target.ProductID), "recipe_kind", "blueprint",
			"recipe_id", fmt.Sprint(target.RecipeID), "runs", "1", "lines", "1", "target_me", "",
			"target_te", "", "target_decryptor", "", "target_origin", "", "target_facility", facility}
		for i := 0; i < len(fields); i += 2 {
			form.Add(fields[i], fields[i+1])
		}
	}
	return form
}

func step4SitesRevision(t *testing.T, app *Application, userID int64) int64 {
	t.Helper()
	revision, _ := step3State(t, app, userID)
	return revision
}

func step4SitesPostJob(t *testing.T, app *Application, cookie *http.Cookie, userID, jobID int64, action, name string, targets ...step4SitesTarget) {
	t.Helper()
	form := step4SitesTargetForm(step4SitesRevision(t, app, userID), jobID, action, name, targets...)
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", form); code != http.StatusSeeOther {
		t.Fatalf("%s %q: status %d body %s", action, name, code, body)
	}
}

func step4SitesCreateJob(t *testing.T, app *Application, cookie *http.Cookie, userID int64, name string, targets ...step4SitesTarget) int64 {
	t.Helper()
	step4SitesPostJob(t, app, cookie, userID, 0, "create", name, targets...)
	_, jobs := step3State(t, app, userID)
	for _, job := range jobs {
		if job.Name == name {
			return job.ID
		}
	}
	t.Fatalf("created job %q missing", name)
	return 0
}

func step4SitesTargetIDs(t *testing.T, app *Application, userID, jobID int64) []int64 {
	t.Helper()
	_, jobs := step3State(t, app, userID)
	job := step3Job(t, jobs, jobID)
	ids := make([]int64, len(job.Targets))
	for i := range job.Targets {
		ids[i] = job.Targets[i].ID
	}
	return ids
}

func step4SitesOverride(t *testing.T, app *Application, cookie *http.Cookie, userID, jobID, productID int64, me, te, maxRuns, facility string) {
	t.Helper()
	form := url.Values{"action": {"override"}, "revision": {fmt.Sprint(step4SitesRevision(t, app, userID))},
		"job_id": {fmt.Sprint(jobID)}, "product_id": {fmt.Sprint(productID)},
		"me": {me}, "te": {te}, "max_runs": {maxRuns}, "facility": {facility}, "decryptor": {""}, "origin": {""}}
	if code, body := postForm(t, app, cookie, "/industry/pipelines/", form); code != http.StatusSeeOther {
		t.Fatalf("override %d: status %d body %s", productID, code, body)
	}
}

func step4SitesPlanLines(t *testing.T, app *Application, cookie *http.Cookie, jobID int64) []step3Line {
	t.Helper()
	code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	if code != http.StatusOK {
		t.Fatalf("GET plan %d: status %d body %s", jobID, code, body)
	}
	return step3Lines(t, body)
}

func step4SitesRootSeconds(t *testing.T, lines []step3Line, targetID int64) int64 {
	t.Helper()
	for _, line := range lines {
		if line.TargetID == targetID {
			return line.Seconds
		}
	}
	t.Fatalf("target %d missing from plan %+v", targetID, lines)
	return 0
}

func step4SitesMadeSeconds(lines []step3Line) string {
	var out []int64
	for _, line := range lines {
		if line.TargetID == 0 {
			out = append(out, line.Seconds)
		}
	}
	return fmt.Sprint(out)
}

func step4SitesBetween(s, start, end string) string {
	_, after, ok := strings.Cut(s, start)
	if !ok {
		return ""
	}
	value, _, _ := strings.Cut(after, end)
	return strings.TrimSpace(step3Text(value))
}

func step4SitesRejectStepTree(t *testing.T, label, body string) {
	t.Helper()
	for _, gone := range []string{
		`class="pipeline-steps"`, `id="pipeline-steps"`,
		`class="pipeline-branch"`, `class="pipeline-branch-card"`, `class="pipeline-branch-tree"`,
		`class="pipeline-tree-link"`, `data-step-link=`, `Jump to the steps below`,
		`class="pipeline-step"`,
	} {
		if strings.Contains(body, gone) {
			t.Fatalf("%s kept removed Breakdown step tree markup %q", label, gone)
		}
	}
}

// step4SitesCards returns the Breakdown Sources step-detail cards in document
// order. Each retained card is a details element nested directly inside the
// Sources table, and may itself contain a nested override details element.
func step4SitesCards(t *testing.T, body string) []string {
	t.Helper()
	_, panel, ok := strings.Cut(body, `id="pipeline-breakdown"`)
	if !ok {
		t.Fatal("breakdown panel missing")
	}
	if end := strings.Index(panel, "</section>"); end >= 0 {
		panel = panel[:end]
	}
	const marker = `<details class="pipeline-step-card"`
	var cards []string
	rest := panel
	for {
		start := strings.Index(rest, marker)
		if start < 0 {
			return cards
		}
		chunk := rest[start:]
		depth, cursor := 0, 0
		end := len(chunk)
		for {
			open := strings.Index(chunk[cursor:], "<details")
			close := strings.Index(chunk[cursor:], "</details>")
			if close < 0 {
				break
			}
			if open >= 0 && open < close {
				depth++
				cursor += open + len("<details")
				continue
			}
			depth--
			cursor += close + len("</details>")
			if depth == 0 {
				end = cursor
				break
			}
		}
		cards = append(cards, chunk[:end])
		rest = chunk[end:]
	}
}

func step4SitesCard(t *testing.T, app *Application, cookie *http.Cookie, jobID int64, name, badge string) string {
	t.Helper()
	code, body := getPage(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID))
	if code != http.StatusOK {
		t.Fatalf("GET breakdown %d: status %d body %s", jobID, code, body)
	}
	step4SitesRejectStepTree(t, fmt.Sprintf("job %d breakdown", jobID), body)
	for _, chunk := range step4SitesCards(t, body) {
		chunkName := step4SitesBetween(chunk, `<span class="pipeline-line-name">`, "</span>")
		chunkBadge := ""
		if _, b, ok := strings.Cut(chunk, `<span class="pipeline-badge`); ok {
			_, b, _ = strings.Cut(b, ">")
			chunkBadge, _, _ = strings.Cut(b, "</span>")
		}
		if chunkName == name && (badge == "" || strings.Contains(strings.TrimSpace(step3Text(chunkBadge)), badge)) {
			return chunk
		}
	}
	t.Fatalf("breakdown card %q/%q missing", name, badge)
	return ""
}

func step4SitesFact(chunk, name string) string {
	_, after, ok := strings.Cut(chunk, "<dt>"+name+"</dt><dd")
	if !ok {
		return ""
	}
	_, after, ok = strings.Cut(after, ">")
	if !ok {
		return ""
	}
	value, _, _ := strings.Cut(after, "</dd>")
	return strings.TrimSpace(step3Text(value))
}

func step4SitesWantFacts(t *testing.T, card string, pairs ...string) string {
	t.Helper()
	for i := 0; i+1 < len(pairs); i += 2 {
		if got := step4SitesFact(card, pairs[i]); got != pairs[i+1] {
			t.Fatalf("card %s = %q, want %q", pairs[i], got, pairs[i+1])
		}
	}
	return card
}

func step4SitesInputQty(t *testing.T, card, product string) string {
	t.Helper()
	_, list, ok := strings.Cut(card, `class="pipeline-step-inputs"`)
	if !ok {
		t.Fatalf("card has no inputs")
	}
	list, _, _ = strings.Cut(list, "</ul>")
	for _, item := range strings.Split(list, "<li")[1:] {
		if step4SitesBetween(item, "<span>", "</span>") == product {
			return step4SitesBetween(item, `class="pipeline-step-qty">`, "</span>")
		}
	}
	t.Fatalf("card input %q missing", product)
	return ""
}

func TestPipelineStep4FacilityPrecedenceAndFactors(t *testing.T) {
	app, transport, ownerID, _ := step4SitesSetup(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	siteR := step4SitesRaitaru(t, app, ownerID, "Rifter Raitaru", 37154)
	_ = step4SitesRaitaru(t, app, ownerID, "Jaguar Raitaru", 43855)
	siteS := step4SitesSotiyo(t, app, ownerID, "Sotiyo Null")
	step4SitesSaveDefault(t, app, cookie, 691, 0)
	step4SitesSaveDefault(t, app, cookie, 11401, 0)
	const rigged, plain, sotiyo = "material 0.9702 · time 0.8500 · cost 0.9700",
		"material 0.9900 · time 0.8500 · cost 0.9700", "material 0.9900 · time 0.7000 · cost 0.9500"
	jaguar := func(facility int64) step4SitesTarget {
		return step4SitesTarget{ProductID: 11400, RecipeID: 11401, Facility: facility}
	}

	// Automatic: each product gets the Raitaru whose rig applies.
	auto := step4SitesCreateJob(t, app, cookie, ownerID, "Step4 auto", jaguar(0))
	autoRoot := step4SitesTargetIDs(t, app, ownerID, auto)[0]
	lines := step4SitesPlanLines(t, app, cookie, auto)
	if len(lines) != 2 || step4SitesRootSeconds(t, lines, autoRoot) != 8500 || step4SitesMadeSeconds(lines) != "[4250]" {
		t.Fatalf("auto plan = %+v", lines)
	}
	rootCard := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, auto, "Jaguar", ""),
		"Production site", "Jaguar Raitaru (automatic)", "Site factors", rigged)
	childCard := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, auto, "Rifter", ""),
		"Production site", "Rifter Raitaru (automatic)", "Site factors", rigged)
	if step4SitesInputQty(t, rootCard, "Pyerite") != "971" || step4SitesInputQty(t, childCard, "Tritanium") != "971" {
		t.Fatalf("auto quantities root=%q child=%q", step4SitesInputQty(t, rootCard, "Pyerite"), step4SitesInputQty(t, childCard, "Tritanium"))
	}

	// Copied blueprint default wins; Jaguar rig does not apply at Rifter Raitaru.
	step4SitesSaveDefault(t, app, cookie, 11401, siteR)
	job := step4SitesCreateJob(t, app, cookie, ownerID, "Step4 copied", jaguar(0))
	rootID := step4SitesTargetIDs(t, app, ownerID, job)[0]
	rootCard = step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Jaguar", ""),
		"Production site", "Rifter Raitaru (blueprint)", "Site factors", plain)
	if step4SitesInputQty(t, rootCard, "Pyerite") != "990" ||
		step4SitesRootSeconds(t, step4SitesPlanLines(t, app, cookie, job), rootID) != 8500 {
		t.Fatalf("copied root quota wrong")
	}

	// Explicit target_facility beats copied default: Sotiyo root is 990 at
	// 7000s while the automatic Rifter child stays 971 at 4250s.
	step4SitesPostJob(t, app, cookie, ownerID, job, "update", "Step4 copied",
		step4SitesTarget{ID: rootID, ProductID: 11400, RecipeID: 11401, Facility: siteS})
	lines = step4SitesPlanLines(t, app, cookie, job)
	if len(lines) != 2 || step4SitesRootSeconds(t, lines, rootID) != 7000 || step4SitesMadeSeconds(lines) != "[4250]" {
		t.Fatalf("explicit Sotiyo plan = %+v", lines)
	}
	rootCard = step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Jaguar", ""),
		"Production site", "Sotiyo Null (explicit)", "Site factors", sotiyo)
	childCard = step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Rifter", ""),
		"Production site", "Rifter Raitaru (automatic)", "Site factors", rigged)
	if step4SitesInputQty(t, rootCard, "Pyerite") != "990" || step4SitesInputQty(t, childCard, "Tritanium") != "971" {
		t.Fatalf("explicit quantities root=%q child=%q", step4SitesInputQty(t, rootCard, "Pyerite"), step4SitesInputQty(t, childCard, "Tritanium"))
	}

	// Blank inherits copied; clearing the copied facility restores automatic.
	step4SitesPostJob(t, app, cookie, ownerID, job, "update", "Step4 copied",
		step4SitesTarget{ID: rootID, ProductID: 11400, RecipeID: 11401})
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Jaguar", ""),
		"Production site", "Rifter Raitaru (blueprint)")
	step4SitesSaveDefault(t, app, cookie, 11401, 0)
	autoAgain := step4SitesCreateJob(t, app, cookie, ownerID, "Step4 auto again", jaguar(0))
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, autoAgain, "Jaguar", ""),
		"Production site", "Jaguar Raitaru (automatic)")
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("made %d ESI calls", calls)
	}
}

func TestPipelineStep4FacilityReviewAndOwnership(t *testing.T) {
	app, transport, ownerID, otherID := step4SitesSetup(t)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	step4SitesSaveDefault(t, app, cookie, 691, 0)
	step4SitesSaveDefault(t, app, cookie, 11401, 0)
	_ = step4SitesSotiyo(t, app, ownerID, "Sotiyo Null")
	_ = step4SitesRaitaru(t, app, ownerID, "Rifter Raitaru", 37154)
	legacy := insertSelectionFacility(t, app, ownerID, "Legacy Raitaru", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, []int64{35878}, true)
	removed := step4SitesRaitaru(t, app, ownerID, "Removed Raitaru", 37154)
	transferred := step4SitesRaitaru(t, app, ownerID, "Transferred Raitaru", 37154)
	otherSite := step4SitesRaitaru(t, app, otherID, "Other Raitaru", 37154)
	const (
		neutral = "material 1.0000 · time 1.0000 · cost 1.0000"
		valid   = "material 0.9900 · time 0.8500 · cost 0.9700"
	)
	checkReview := func(jobID, targetID int64, site, reason string) string {
		t.Helper()
		if got := step4SitesRootSeconds(t, step4SitesPlanLines(t, app, cookie, jobID), targetID); got != 10000 {
			t.Fatalf("review root seconds = %d, want 10000", got)
		}
		rootCard := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, jobID, "Jaguar", ""),
			"Production site", site, "Site factors", neutral)
		childCard := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, jobID, "Rifter", ""),
			"Production site", "Rifter Raitaru (automatic)")
		explanation := step4SitesFact(rootCard, "Why this site")
		if !strings.Contains(explanation, "requires review") || !strings.Contains(explanation, reason) ||
			step4SitesInputQty(t, rootCard, "Pyerite") != "1,000" || step4SitesInputQty(t, childCard, "Tritanium") != "971" {
			t.Fatalf("review facts root=%+v explanation=%q", rootCard, explanation)
		}
		return explanation
	}
	makeJob := func(name string, facility int64) (int64, int64) {
		t.Helper()
		job := step4SitesCreateJob(t, app, cookie, ownerID, name, step4SitesTarget{ProductID: 11400, RecipeID: 11401, Facility: facility})
		return job, step4SitesTargetIDs(t, app, ownerID, job)[0]
	}
	precheck := func(jobID int64, site string) {
		t.Helper()
		card := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, jobID, "Jaguar", ""),
			"Production site", site+" (explicit)", "Site factors", valid)
		if step4SitesInputQty(t, card, "Pyerite") != "990" || step4SitesRootSeconds(
			t, step4SitesPlanLines(t, app, cookie, jobID), step4SitesTargetIDs(t, app, ownerID, jobID)[0]) != 8500 {
			t.Fatalf("valid explicit site before isolation change failed for %s", site)
		}
	}

	legacyJob, legacyRoot := makeJob("Step4 legacy", legacy)
	checkReview(legacyJob, legacyRoot, "Legacy Raitaru (explicit)", "legacy")

	removedJob, removedRoot := makeJob("Step4 removed", removed)
	precheck(removedJob, "Removed Raitaru")
	if tag, err := app.pool.Exec(context.Background(), `DELETE FROM user_industry_facilities WHERE id=$1 AND user_id=$2`, removed, ownerID); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("delete facility: %v %v", tag, err)
	}
	if explanation := checkReview(removedJob, removedRoot, "Not assigned (explicit)", "removed"); strings.Contains(explanation, "Removed Raitaru") {
		t.Fatalf("deleted site name leaked: %q", explanation)
	}

	foreignJob, foreignRoot := makeJob("Step4 foreign", transferred)
	precheck(foreignJob, "Transferred Raitaru")
	if tag, err := app.pool.Exec(context.Background(), `UPDATE user_industry_facilities SET user_id=$2 WHERE id=$1 AND user_id=$3`, transferred, otherID, ownerID); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("transfer facility: %v %v", tag, err)
	}
	if explanation := checkReview(foreignJob, foreignRoot, "Not assigned (explicit)", "removed"); strings.Contains(explanation, "Transferred Raitaru") {
		t.Fatalf("foreign site name leaked: %q", explanation)
	}

	// Foreign and missing explicit sites are refused on save.
	for _, tc := range []struct {
		name, action string
		jobID        int64
		target       step4SitesTarget
	}{
		{"foreign create", "create", 0, step4SitesTarget{ProductID: 11400, RecipeID: 11401, Facility: otherSite}},
		{"missing create", "create", 0, step4SitesTarget{ProductID: 11400, RecipeID: 11401, Facility: 999999}},
		{"foreign update", "update", legacyJob, step4SitesTarget{ID: legacyRoot, ProductID: 11400, RecipeID: 11401, Facility: otherSite}},
	} {
		before := step4SitesRevision(t, app, ownerID)
		form := step4SitesTargetForm(before, tc.jobID, tc.action, "Step4 rejected", tc.target)
		if code, body := postForm(t, app, cookie, "/industry/pipelines/", form); code != http.StatusBadRequest {
			t.Fatalf("%s: status %d body %s", tc.name, code, body)
		}
		if after := step4SitesRevision(t, app, ownerID); after != before {
			t.Fatalf("%s: revision changed %d -> %d", tc.name, before, after)
		}
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("made %d ESI calls", calls)
	}
}

func TestPipelineStep4SharedChildProductOverrides(t *testing.T) {
	app, transport, ownerID, _ := step4SitesSetup(t)
	step4SitesSeedSharedChild(t, app)
	cookie := sessionCookie(t, app, ownerID, 0, "")
	step4SitesRaitaru(t, app, ownerID, "Rifter Raitaru", 37154)
	siteS := step4SitesSotiyo(t, app, ownerID, "Split Sotiyo")
	step4SitesSaveDefault(t, app, cookie, 93103, 0)
	job := step4SitesCreateJob(t, app, cookie, ownerID, "Step4 shared child",
		step4SitesTarget{ProductID: 93001, RecipeID: 93101}, step4SitesTarget{ProductID: 93002, RecipeID: 93102})
	targets := step4SitesTargetIDs(t, app, ownerID, job)
	if len(targets) != 2 {
		t.Fatalf("targets = %v", targets)
	}
	rootA, rootB := targets[0], targets[1]

	// 4 + 5 demanded at yield 10: one shared run, 10 made, surplus 1.
	lines := step4SitesPlanLines(t, app, cookie, job)
	if len(lines) != 3 || step4SitesRootSeconds(t, lines, rootA) != 8500 ||
		step4SitesRootSeconds(t, lines, rootB) != 8500 || step4SitesMadeSeconds(lines) != "[4250]" {
		t.Fatalf("shared plan = %+v", lines)
	}
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Alpha Test Hull", "Target"),
		"Needed", "1", "Batch excess", "0")
	step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Beta Test Hull", "Target"),
		"Needed", "1", "Batch excess", "0")
	if step4SitesInputQty(t, step4SitesCard(t, app, cookie, job, "Alpha Test Hull", "Target"), "Shared Test Module") != "4" ||
		step4SitesInputQty(t, step4SitesCard(t, app, cookie, job, "Beta Test Hull", "Target"), "Shared Test Module") != "5" {
		t.Fatalf("root child demands not 4 and 5")
	}
	shared := step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Shared Test Module", "Shared batch"),
		"Needed", "9", "Batch excess", "1", "Production site", "Rifter Raitaru (automatic)",
		"Site factors", "material 0.9702 · time 0.8500 · cost 0.9700")
	if !strings.Contains(step3Text(shared), "1 run · 10 made · 4250 s") || step4SitesInputQty(t, shared, "Shared Test Raw") != "971" {
		t.Fatalf("shared step = %s", step3Text(shared))
	}

	// A job-wide site override applies to the shared child across both targets
	// and does not split it into branch-specific runs.
	step4SitesOverride(t, app, cookie, ownerID, job, 93010, "", "", "", fmt.Sprint(siteS))
	lines = step4SitesPlanLines(t, app, cookie, job)
	if len(lines) != 3 || step4SitesMadeSeconds(lines) != "[3500]" {
		t.Fatalf("shared site override plan = %+v", lines)
	}
	shared = step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Shared Test Module", "Shared batch"),
		"Needed", "9", "Batch excess", "1", "Production site", "Split Sotiyo (explicit)",
		"Site factors", "material 0.9900 · time 0.7000 · cost 0.9500")
	if !strings.Contains(step3Text(shared), "1 run · 10 made · 3500 s") || step4SitesInputQty(t, shared, "Shared Test Raw") != "990" {
		t.Fatalf("shared site step = %s", step3Text(shared))
	}
	breakdown := step3JobView(t, app, cookie, job, "breakdown")
	step4SitesRejectStepTree(t, "shared breakdown", breakdown)
	sharedCards := 0
	for _, card := range step4SitesCards(t, breakdown) {
		if step4SitesBetween(card, `<span class="pipeline-line-name">`, "</span>") == "Shared Test Module" {
			sharedCards++
		}
	}
	if sharedCards != 1 {
		t.Fatalf("shared intermediate rendered %d Breakdown cards, want one canonical card", sharedCards)
	}
	if strings.Contains(breakdown, "Inside target") {
		t.Fatal("shared intermediate rendered branch-scoped Inside target step")
	}

	// Optional overrides set ME/TE/cap job-wide: ME 5 gives 941 at SiteS, TE 10 gives 3150s.
	step4SitesOverride(t, app, cookie, ownerID, job, 93010, "5", "10", "1", fmt.Sprint(siteS))
	lines = step4SitesPlanLines(t, app, cookie, job)
	if len(lines) != 3 || step4SitesMadeSeconds(lines) != "[3150]" {
		t.Fatalf("override ME/TE plan = %+v", lines)
	}
	shared = step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Shared Test Module", "Shared batch"),
		"Material efficiency", "5 (override)", "Time efficiency", "10 (override)",
		"Maximum runs per line", "1 (override)", "Production site", "Split Sotiyo (explicit)",
		"Site factors", "material 0.9900 · time 0.7000 · cost 0.9500")
	if !strings.Contains(step3Text(shared), "1 run · 10 made · 3150 s") || step4SitesInputQty(t, shared, "Shared Test Raw") != "941" {
		t.Fatalf("override shared = %s", step3Text(shared))
	}

	// All-blank fields clear the override and restore the shared automatic site.
	step4SitesOverride(t, app, cookie, ownerID, job, 93010, "", "", "", "")
	lines = step4SitesPlanLines(t, app, cookie, job)
	if len(lines) != 3 || step4SitesMadeSeconds(lines) != "[4250]" {
		t.Fatalf("cleared override plan = %+v", lines)
	}
	shared = step4SitesWantFacts(t, step4SitesCard(t, app, cookie, job, "Shared Test Module", "Shared batch"),
		"Needed", "9", "Batch excess", "1", "Production site", "Rifter Raitaru (automatic)",
		"Site factors", "material 0.9702 · time 0.8500 · cost 0.9700",
		"Material efficiency", "0 (copied)", "Time efficiency", "0 (copied)", "Maximum runs per line", "100 (copied)")
	if !strings.Contains(step3Text(shared), "1 run · 10 made · 4250 s") || step4SitesInputQty(t, shared, "Shared Test Raw") != "971" {
		t.Fatalf("cleared shared step = %s", step3Text(shared))
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("made %d ESI calls", calls)
	}
}
