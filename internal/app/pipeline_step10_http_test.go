package app

// Step 10 HTTP acceptance through the real authenticated router and a
// disposable embedded PostgreSQL database. It seeds a real ESI-shaped asset
// and job snapshot, selects them through the Step 8 hangar forms, creates two
// ordered pipeline jobs, and drives the four views through the real forms:
//
//   - one intermediate source toggle (staged save_choices, then the no-JS
//     fallback form) must change Plan, Breakdown, Purchase, Preparation and the
//     later job's live allocations consistently;
//   - refresh and direct deep links keep the saved state;
//   - all reads and saves make zero outbound ESI requests.
//
// The fixture uses the exact Raitaru facility helpers from the Step 2/4 tests
// so the preparation view can resolve physical source and destination sites.
// Synthetic product/recipe IDs keep the numbers independently checkable.

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	apppipelines "evesynapse/internal/app/pipelines"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

const (
	step10StationA     = int64(60003760)
	step10StationB     = int64(60003761)
	step10StationAName = "Jita IV - Moon 4 - Caldari Navy Assembly Plant"
	step10StationBName = "Jita IV - Moon 5 - Caldari Navy Assembly Plant"
	step10FinalType    = int64(92001)
	step10PartType     = int64(92002)
	step10RawType      = int64(94001)
	step10FinalRecipe  = int64(91001)
	step10PartRecipe   = int64(91002)
)

func step10SeedSDE(t *testing.T, app *Application) {
	t.Helper()
	for _, query := range []string{
		`INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (91001,'Step10 Final Hull Blueprint',25,1),
		 (91002,'Step10 Intermediate Part Blueprint',25,1),
		 (92001,'Step10 Final Hull',25,1),
		 (92002,'Step10 Intermediate Part',25,1),
		 (94001,'Step10 Raw Metal',25,1)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (91001,92001,1,1000,false),
		 (91002,92002,100,500,false)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (91001,92002,100),(91002,94001,100)
		 ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_stations(station_id,name,system_id) VALUES
		 (60003760,'Jita IV - Moon 4 - Caldari Navy Assembly Plant',30000142),
		 (60003761,'Jita IV - Moon 5 - Caldari Navy Assembly Plant',30000142)
		 ON CONFLICT DO NOTHING`,
	} {
		if _, err := app.pool.Exec(context.Background(), query); err != nil {
			t.Fatalf("seed Step 10 SDE: %v", err)
		}
	}
}

func step10Setup(t *testing.T) (*Application, *countingTransport, *db.Queries, int64, db.Character) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedFacilitySelectionSDE(t, app)
	step10SeedSDE(t, app)
	owner, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ch := step8Character(t, app, q, owner.ID, fixtureCharA, "Step10 Pilot",
		"esi-assets.read_assets.v1 esi-industry.read_character_jobs.v1")
	return app, transport, q, owner.ID, ch
}

func step10SelectSupply(t *testing.T, app *Application, q *db.Queries, ownerID int64, ch db.Character) {
	t.Helper()
	at := time.Now().UTC()
	// Physical stock: intermediate part and raw metal at the production site,
	// plus raw metal at a remote station. The active ESI job supplies the
	// remaining incoming intermediate part.
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 1, TypeID: step10PartType, Quantity: 150, LocationID: step10StationA, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 2, TypeID: step10RawType, Quantity: 50, LocationID: step10StationA, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 3, TypeID: step10RawType, Quantity: 49, LocationID: step10StationB, LocationType: "station", LocationFlag: "Hangar"},
	}, at)
	job := pipelineTestJob(1101, ch.CharacterID, step10PartRecipe, step10PartType, 1, 1, "active", step10StationA)
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{job}, at)

	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)
	assetForm, _ := step8FormFor(t, app, cookie, "character", ch.CharacterID, "assets")
	step8Post(t, app, cookie, assetForm.values(
		fmt.Sprintf("%d:0", step10StationA),
		fmt.Sprintf("%d:0", step10StationB),
	), http.StatusSeeOther)
	jobForm, _ := step8FormFor(t, app, cookie, "character", ch.CharacterID, "jobs")
	step8Post(t, app, cookie, jobForm.values("job:1101"), http.StatusSeeOther)
	step8WantSummary(t, app, ownerID, 249, 100, true)
	step8WantJobs(t, app, ownerID, 1101)
}

func step10Facility(t *testing.T, app *Application, ownerID int64) int64 {
	t.Helper()
	facilityID := insertSelectionFacility(t, app, ownerID, "Step10 Factory", selectionJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true,
		[]industryfac.FittedRig{}, []int64{35878}, true)
	if _, err := app.pool.Exec(context.Background(),
		`UPDATE user_industry_facilities SET structure_id=$1 WHERE id=$2 AND user_id=$3`,
		step10StationA, facilityID, ownerID); err != nil {
		t.Fatalf("bind Step 10 facility location: %v", err)
	}
	return facilityID
}

func step10Store(app *Application) pipeline.Store {
	return pipeline.Store{Pool: app.pool, ResolveSite: apppipelines.ResolveSite}
}

func step10CreateJobs(t *testing.T, app *Application, ownerID int64) (int64, int64) {
	t.Helper()
	ctx := context.Background()
	store := step10Store(app)
	rev, _, err := store.List(ctx, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	job1, err := store.CreateValidated(ctx, ownerID, rev, pipeline.Definition{
		Name: "Step10 first", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: step10FinalType, RecipeKind: "blueprint", RecipeID: step10FinalRecipe, RunsPerLine: 3, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, _, err = store.List(ctx, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	job2, err := store.CreateValidated(ctx, ownerID, rev, pipeline.Definition{
		Name: "Step10 later", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: step10FinalType, RecipeKind: "blueprint", RecipeID: step10FinalRecipe, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rev, jobs, err := store.List(ctx, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	var job2Revision int64
	for _, job := range jobs {
		if job.ID == job2 {
			job2Revision = job.Revision
		}
	}
	if job2Revision == 0 {
		t.Fatalf("created second job %d missing revision in %+v", job2, jobs)
	}
	// The later job always makes its intermediate part, so the earlier job's
	// source toggle changes the later job's live raw-material allocation.
	if err := store.SaveIntermediateChoices(ctx, ownerID, rev, job2, []pipeline.IntermediateChoice{{
		ProductID: step10PartType,
		Route:     &pipeline.Route{ProductID: step10PartType, Kind: "blueprint", RecipeID: step10PartRecipe},
	}}); err != nil {
		t.Fatalf("save later job intermediate choice: %v", err)
	}
	return job1, job2
}

func step10ProjectQueue(t *testing.T, app *Application, userID int64) ([]pipeline.Job, []pipeline.JobProjection) {
	t.Helper()
	ctx := context.Background()
	lots, notes, err := app.PipelineQueueSupply(ctx, userID)
	if err != nil {
		t.Fatalf("PipelineQueueSupply: %v", err)
	}
	if len(notes) != 0 {
		t.Fatalf("fresh selected supply produced notes: %v", notes)
	}
	_, jobs := step3State(t, app, userID)
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	projections, err := step10Store(app).ProjectQueue(ctx, tx, userID, jobs, lots)
	if err != nil {
		t.Fatalf("ProjectQueue: %v", err)
	}
	if len(projections) != len(jobs) || len(jobs) != 2 {
		t.Fatalf("projections=%d jobs=%d, want two ordered jobs", len(projections), len(jobs))
	}
	return jobs, projections
}

func step10Projection(t *testing.T, app *Application, userID, jobID int64) (pipeline.JobProjection, []pipeline.Job) {
	t.Helper()
	jobs, projections := step10ProjectQueue(t, app, userID)
	for i := range projections {
		if projections[i].JobID == jobID {
			return projections[i], jobs
		}
	}
	t.Fatalf("projection for job %d missing", jobID)
	return pipeline.JobProjection{}, nil
}

func step10Step(t *testing.T, p pipeline.JobProjection, productID int64) pipeline.StepProjection {
	t.Helper()
	for _, key := range p.StepOrder {
		if sp, ok := p.Steps[key]; ok && sp.ProductID == productID {
			return sp
		}
	}
	t.Fatalf("step for product %d missing from job %d: %+v", productID, p.JobID, p.StepOrder)
	return pipeline.StepProjection{}
}

func step10NoStep(t *testing.T, p pipeline.JobProjection, productID int64) {
	t.Helper()
	for _, sp := range p.Steps {
		if sp.ProductID == productID {
			t.Fatalf("job %d unexpectedly has step for product %d: %+v", p.JobID, productID, sp)
		}
	}
}

func step10Bought(t *testing.T, p pipeline.JobProjection, typeID int64) pipeline.BoughtQuantities {
	t.Helper()
	for _, item := range p.Bought {
		if item.TypeID == typeID {
			return item
		}
	}
	t.Fatalf("bought row %d missing from job %d: %+v", typeID, p.JobID, p.Bought)
	return pipeline.BoughtQuantities{}
}

func step10NoBought(t *testing.T, p pipeline.JobProjection, typeID int64) {
	t.Helper()
	for _, item := range p.Bought {
		if item.TypeID == typeID {
			t.Fatalf("job %d unexpectedly buys type %d: %+v", p.JobID, typeID, item)
		}
	}
}

func step10Reservations(p pipeline.JobProjection, typeID int64, kind pipeline.SupplyKind) []pipeline.QueueReservation {
	var out []pipeline.QueueReservation
	for _, r := range p.Reservations {
		if r.TypeID == typeID && r.SourceKind == kind {
			out = append(out, r)
		}
	}
	return out
}

func step10AssertStep(t *testing.T, label string, got pipeline.StepProjection, want pipeline.StepSupplyQuantities) {
	t.Helper()
	g := got.Live
	if g.Requested != want.Requested || g.AllocatedHangar != want.AllocatedHangar ||
		g.AllocatedIncoming != want.AllocatedIncoming || g.Remaining != want.Remaining ||
		g.Runs != want.Runs || g.Output != want.Output || g.BatchExcess != want.BatchExcess {
		t.Fatalf("%s live = %+v, want %+v", label, g, want)
	}
}

func step10AssertBought(t *testing.T, label string, got pipeline.BoughtQuantities, want pipeline.BoughtQuantities) {
	t.Helper()
	if got.Requested != want.Requested || got.AllocatedHangar != want.AllocatedHangar ||
		got.AllocatedIncoming != want.AllocatedIncoming || got.Remaining != want.Remaining {
		t.Fatalf("%s bought = %+v, want %+v", label, got, want)
	}
}

// --- rendered page parsing -------------------------------------------------

func step10Panel(t *testing.T, body, view string) string {
	t.Helper()
	marker := fmt.Sprintf(`id="pipeline-%s"`, view)
	_, rest, ok := strings.Cut(body, marker)
	if !ok {
		t.Fatalf("%s panel %s missing", view, marker)
	}
	if end := strings.Index(rest, "</section>"); end >= 0 {
		return rest[:end]
	}
	return rest
}

func step10WantActiveView(t *testing.T, body, view string) {
	t.Helper()
	if !strings.Contains(body, fmt.Sprintf(`id="pipeline-%s"`, view)) {
		t.Fatalf("view %s panel missing", view)
	}
	for _, other := range []string{"plan", "breakdown", "purchase", "preparation"} {
		if other != view && strings.Contains(body, fmt.Sprintf(`id="pipeline-%s"`, other)) {
			t.Fatalf("view %s rendered while %s should be active", other, view)
		}
	}
	var wantHeading string
	switch view {
	case "breakdown":
		wantHeading = "<h3>Breakdown</h3>"
	case "purchase":
		wantHeading = "<h3>Purchase</h3>"
	case "preparation":
		wantHeading = "<h3>Preparation</h3>"
	default:
		wantHeading = "<h3>Plan</h3>"
	}
	if !strings.Contains(body, wantHeading) {
		t.Fatalf("%s heading %q missing", view, wantHeading)
	}
}

func step10RejectRemovedBreakdownStepTree(t *testing.T, body string) {
	t.Helper()
	for _, gone := range []string{
		`class="pipeline-steps"`, `id="pipeline-steps"`,
		`class="pipeline-branch"`, `class="pipeline-branch-card"`, `class="pipeline-branch-tree"`,
		`class="pipeline-tree-link"`, `data-step-link=`, `Jump to the steps below`,
		`class="pipeline-step"`,
	} {
		if strings.Contains(body, gone) {
			t.Fatalf("Breakdown kept removed step tree markup %q", gone)
		}
	}
}

func step10Page(t *testing.T, app *Application, cookie *http.Cookie, jobID int64, view string) string {
	t.Helper()
	body := step3JobView(t, app, cookie, jobID, view)
	step10WantActiveView(t, body, view)
	if view == "breakdown" {
		step10RejectRemovedBreakdownStepTree(t, body)
	}
	return body
}

func step10Cells(rowHTML string) []string {
	var out []string
	for {
		_, after, ok := strings.Cut(rowHTML, "<td")
		if !ok {
			return out
		}
		_, cell, ok := strings.Cut(after, ">")
		if !ok {
			return out
		}
		content, rest, ok := strings.Cut(cell, "</td>")
		if !ok {
			return out
		}
		out = append(out, strings.TrimSpace(step3Text(content)))
		rowHTML = rest
	}
}

type step10Table struct {
	Headers []string
	Rows    [][]string
}

func step10HeaderCells(fragment string) []string {
	_, head, ok := strings.Cut(fragment, "<thead")
	if !ok {
		return nil
	}
	head, _, ok = strings.Cut(head, "</thead>")
	if !ok {
		return nil
	}
	var out []string
	for {
		_, after, ok := strings.Cut(head, "<th")
		if !ok {
			return out
		}
		_, value, ok := strings.Cut(after, ">")
		if !ok {
			return out
		}
		content, rest, ok := strings.Cut(value, "</th>")
		if !ok {
			return out
		}
		out = append(out, strings.TrimSpace(step3Text(content)))
		head = rest
	}
}

func step10ParseTable(fragment string) step10Table {
	table := step10Table{Headers: step10HeaderCells(fragment)}
	_, body, ok := strings.Cut(fragment, "<tbody")
	if !ok {
		return table
	}
	if _, rest, ok := strings.Cut(body, ">"); ok {
		body = rest
	}
	for {
		_, after, ok := strings.Cut(body, "<tr")
		if !ok {
			return table
		}
		_, content, ok := strings.Cut(after, ">")
		if !ok {
			return table
		}
		row, rest, ok := strings.Cut(content, "</tr>")
		if !ok {
			return table
		}
		body = rest
		cells := step10Cells(row)
		if len(cells) > 0 {
			table.Rows = append(table.Rows, cells)
		}
	}
}

func step10TableWithClass(t *testing.T, fragment, class string) step10Table {
	t.Helper()
	marker := fmt.Sprintf(`class="%s"`, class)
	index := strings.Index(fragment, marker)
	if index < 0 {
		return step10Table{}
	}
	start := strings.LastIndex(fragment[:index], "<table")
	if start < 0 {
		t.Fatalf("table class %s missing opening tag", class)
	}
	end := strings.Index(fragment[start:], "</table>")
	if end < 0 {
		t.Fatalf("table class %s unterminated", class)
	}
	return step10ParseTable(fragment[start : start+end])
}

func step10NormalizeHeader(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	return strings.Join(strings.Fields(text), " ")
}

func step10RowText(row []string) string { return strings.Join(row, " | ") }

func step10IntText(t *testing.T, raw string) int64 {
	t.Helper()
	clean := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	n, err := strconv.ParseInt(clean, 10, 64)
	if err != nil {
		t.Fatalf("quantity %q is not an integer: %v", raw, err)
	}
	return n
}

type step10PlanRow struct {
	Name  string
	State string
	Stock string
	Text  string
}

func step10PlanRows(t *testing.T, body string) map[string]step10PlanRow {
	t.Helper()
	panel := step10Panel(t, body, "plan")
	rows := map[string]step10PlanRow{}
	rest := panel
	for {
		_, after, ok := strings.Cut(rest, `<tr class="pipeline-line"`)
		if !ok {
			return rows
		}
		row, tail, ok := strings.Cut(after, "</tr>")
		if !ok {
			t.Fatalf("unterminated Plan line row")
		}
		rest = tail
		name := ""
		if _, span, ok := strings.Cut(row, `<span class="pipeline-line-name">`); ok {
			raw, _, _ := strings.Cut(span, "</span>")
			name = strings.TrimSpace(step3Text(raw))
		}
		state := ""
		if _, attr, ok := strings.Cut(row, `data-pipeline-line-state="`); ok {
			state, _, _ = strings.Cut(attr, `"`)
		}
		stock := ""
		if _, cell, ok := strings.Cut(row, `class="pipeline-line-stock"`); ok {
			if end := strings.Index(cell, "</td>"); end >= 0 {
				cell = cell[:end]
			}
			if match := regexp.MustCompile(`\(([0-9,]+)/([0-9,]+)\)`).FindStringSubmatch(step3Text(cell)); len(match) == 3 {
				stock = match[0]
			}
		}
		if name == "" || state == "" || stock == "" {
			t.Fatalf("Plan row missing name/state/stock: name=%q state=%q stock=%q row=%s", name, state, stock, row)
		}
		rows[name] = step10PlanRow{Name: name, State: state, Stock: stock, Text: step3Text(row)}
	}
}

func step10PlanRowNamed(t *testing.T, body, name string) step10PlanRow {
	t.Helper()
	rows := step10PlanRows(t, body)
	row, ok := rows[name]
	if !ok {
		t.Fatalf("Plan row %q missing; rows=%v", name, rows)
	}
	return row
}

func step10BreakdownSources(t *testing.T, body string) (step10Table, map[int64]string) {
	t.Helper()
	panel := step10Panel(t, body, "breakdown")
	table := step10TableWithClass(t, panel, "mk-table pipeline-plan-table")
	if len(table.Headers) == 0 {
		t.Fatalf("Breakdown Sources table missing in %s", panel)
	}
	ret := map[int64]string{}
	// The source rows carry stable type anchors; keep their raw HTML for form
	// and badge assertions while mapping visible cells to table headers.
	rest := panel
	for {
		_, after, ok := strings.Cut(rest, `<tr id="pipeline-source-`)
		if !ok {
			break
		}
		idText, tail, ok := strings.Cut(after, `"`)
		if !ok {
			t.Fatal("unterminated Breakdown source row id")
		}
		row, next, ok := strings.Cut(tail, "</tr>")
		if !ok {
			t.Fatal("unterminated Breakdown source row")
		}
		rest = next
		id, err := strconv.ParseInt(idText, 10, 64)
		if err != nil {
			t.Fatalf("Breakdown source id %q: %v", idText, err)
		}
		ret[id] = row
	}
	return table, ret
}

func step10SourceCells(t *testing.T, table step10Table, rawRow string) map[string]string {
	t.Helper()
	cells := step10Cells(rawRow)
	if len(cells) != len(table.Headers) {
		t.Fatalf("Breakdown source cells=%d headers=%d: row=%s", len(cells), len(table.Headers), rawRow)
	}
	out := map[string]string{}
	for i, header := range table.Headers {
		out[step10NormalizeHeader(header)] = cells[i]
	}
	return out
}

func step10SourceCell(t *testing.T, cells map[string]string, candidates ...string) string {
	t.Helper()
	for _, candidate := range candidates {
		if value, ok := cells[strings.ToLower(candidate)]; ok {
			return value
		}
	}
	t.Fatalf("Breakdown source value %v missing from %v", candidates, cells)
	return ""
}

func step10SourceMade(t *testing.T, rawRow string) bool {
	t.Helper()
	for _, attrs := range step8InputTags(rawRow) {
		if _, ok := attrs["data-pipeline-make"]; ok {
			_, checked := attrs["checked"]
			return checked
		}
	}
	t.Fatalf("Breakdown source row has no Make/Buy checkbox: %s", rawRow)
	return false
}

func step10StepCards(t *testing.T, body string) []string {
	t.Helper()
	panel := step10Panel(t, body, "breakdown")
	var out []string
	const marker = `<details class="pipeline-step-card"`
	offset := 0
	for {
		relative := strings.Index(panel[offset:], marker)
		if relative < 0 {
			return out
		}
		start := offset + relative
		depth := 0
		cursor := start
		end := len(panel)
		for {
			open := strings.Index(panel[cursor:], "<details")
			close := strings.Index(panel[cursor:], "</details>")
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
		out = append(out, panel[start:end])
		// Continue inside the card so nested child step cards are parsed
		// too, matching a browser's querySelectorAll on the real DOM tree.
		offset = start + len(marker)
	}
}

func step10CardNamed(t *testing.T, body, name string) string {
	t.Helper()
	for _, card := range step10StepCards(t, body) {
		if _, after, ok := strings.Cut(card, `<span class="pipeline-line-name">`); ok {
			raw, _, _ := strings.Cut(after, "</span>")
			if strings.TrimSpace(step3Text(raw)) == name {
				return card
			}
		}
	}
	t.Fatalf("Breakdown step card %q missing", name)
	return ""
}

func step10WantContains(t *testing.T, label, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("%s missing %q in %q", label, want, text)
		}
	}
}

func step10WantNotContains(t *testing.T, label, text string, unwanted ...string) {
	t.Helper()
	for _, bad := range unwanted {
		if strings.Contains(text, bad) {
			t.Fatalf("%s unexpectedly contains %q in %q", label, bad, text)
		}
	}
}

type step10PurchaseItem struct {
	TypeID  int64
	Name    string
	Values  map[string]string
	RowHTML string
}

var step10PurchaseCellAttrs = []string{
	"item", "gross", "onhand", "net",
	"unit", "total", "remaining", "share", "volume",
}

var step10PurchaseIncomingSpanRe = regexp.MustCompile(`(?s)<span[^>]*class="[^"]*pipeline-purchase-incoming[^"]*"[^>]*>(.*?)</span>`)

func step10PurchaseCellTag(row, attr string) string {
	marker := `data-pipeline-purchase-cell="` + attr + `"`
	index := strings.Index(row, marker)
	if index < 0 {
		return ""
	}
	start := strings.LastIndex(row[:index], "<td")
	if start < 0 {
		return ""
	}
	end := strings.Index(row[start:], "</td>")
	if end < 0 {
		return ""
	}
	return row[start : start+end+len("</td>")]
}

func step10PurchaseCellSort(cell string) string {
	tag, _, _ := strings.Cut(cell, ">")
	_, after, ok := strings.Cut(tag, `data-sort="`)
	if !ok {
		return ""
	}
	value, _, _ := strings.Cut(after, `"`)
	return html.UnescapeString(value)
}

func step10PurchaseIncomingSpan(cell string) (string, string, bool) {
	match := step10PurchaseIncomingSpanRe.FindStringSubmatch(cell)
	if len(match) != 2 {
		return "", "", false
	}
	return strings.TrimSpace(step3Text(match[1])), match[0], true
}

func step10PurchaseLineName(fragment string) string {
	marker := `<span class="pipeline-line-name"`
	index := strings.Index(fragment, marker)
	if index < 0 {
		return ""
	}
	_, after, ok := strings.Cut(fragment[index:], ">")
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(after, "</span>")
	if !ok {
		return ""
	}
	return strings.TrimSpace(step3Text(name))
}

func step10PurchaseCell(block, attr string) (string, bool) {
	marker := `data-pipeline-purchase-cell="` + attr + `"`
	index := strings.Index(block, marker)
	if index < 0 {
		return "", false
	}
	_, content, ok := strings.Cut(block[index+len(marker):], ">")
	if !ok {
		return "", false
	}
	for _, closeTag := range []string{"</td>", "</span>", "</th>"} {
		if end := strings.Index(content, closeTag); end >= 0 {
			return strings.TrimSpace(step3Text(content[:end])), true
		}
	}
	return "", false
}

// step10PurchaseTableItems reads the semantic Purchase table keyed by the
// data-pipeline-purchase-type row attribute and data-pipeline-purchase-cell
// cells. Values are keyed by cell attribute so assertions do not depend on
// column order or header wording.
func step10PurchaseTableItems(t *testing.T, panel string) []step10PurchaseItem {
	t.Helper()
	const marker = `data-pipeline-purchase-type="`
	var items []step10PurchaseItem
	rest := panel
	for {
		index := strings.Index(rest, marker)
		if index < 0 {
			return items
		}
		after := rest[index+len(marker):]
		idText, _, ok := strings.Cut(after, `"`)
		if !ok {
			t.Fatalf("Purchase row type attribute malformed: %s", after[:min(len(after), 120)])
		}
		typeID, err := strconv.ParseInt(idText, 10, 64)
		if err != nil {
			t.Fatalf("Purchase row type %q: %v", idText, err)
		}
		block := after
		if next := strings.Index(after, marker); next >= 0 {
			block = after[:next]
			rest = after[next:]
		} else {
			rest = ""
		}
		values := map[string]string{}
		for _, attr := range step10PurchaseCellAttrs {
			if value, found := step10PurchaseCell(block, attr); found {
				values[attr] = value
			}
		}
		name := step10PurchaseLineName(block)
		if name == "" {
			name = values["item"]
		}
		if name == "" || values["gross"] == "" || values["net"] == "" {
			t.Fatalf("Purchase row %d parsed name=%q cells=%v", typeID, name, values)
		}
		items = append(items, step10PurchaseItem{TypeID: typeID, Name: name, Values: values, RowHTML: block})
	}
}

func step10PurchaseItems(t *testing.T, body string) []step10PurchaseItem {
	t.Helper()
	panel := step10Panel(t, body, "purchase")
	if !strings.Contains(panel, `data-pipeline-purchase-type="`) {
		t.Fatalf("Purchase table rows missing")
	}
	return step10PurchaseTableItems(t, panel)
}

func step10PurchaseItemFor(t *testing.T, body string, typeID int64) (step10PurchaseItem, bool) {
	t.Helper()
	for _, item := range step10PurchaseItems(t, body) {
		if item.TypeID == typeID {
			return item, true
		}
	}
	return step10PurchaseItem{}, false
}

func step10PurchaseValue(t *testing.T, item step10PurchaseItem, field string) string {
	t.Helper()
	value, ok := item.Values[strings.ToLower(field)]
	if !ok {
		t.Fatalf("Purchase item %d value %q missing from %v", item.TypeID, field, item.Values)
	}
	clean := strings.ReplaceAll(strings.TrimSpace(value), ",", "")
	return clean
}

func step10WantPurchaseLayout(t *testing.T, label, body string) {
	t.Helper()
	panel := step10Panel(t, body, "purchase")
	wantHeaders := []string{
		"Item", "Gross no-stock", "On hand", "Net / buy", "Unit cost",
		"Total cost (gross)", "Remaining spend", "Cost share", "Volume",
	}
	if got := step10HeaderCells(panel); strings.Join(got, "|") != strings.Join(wantHeaders, "|") {
		t.Fatalf("%s: Purchase headers = %v, want %v", label, got, wantHeaders)
	}
	for _, removed := range []string{
		`data-pipeline-purchase-cell="incoming"`, `data-pipeline-purchase-cell="age"`,
		`data-pipeline-purchase-sort="incoming"`, `data-pipeline-purchase-sort="age"`,
	} {
		if strings.Contains(panel, removed) {
			t.Fatalf("%s: Purchase still renders removed column attribute %s", label, removed)
		}
	}
}

func step10PurchaseTips(t *testing.T, item step10PurchaseItem) (string, string) {
	t.Helper()
	row := item.RowHTML
	nameStart := strings.Index(row, `<div class="pipeline-plan-tip-content pipeline-purchase-tip-content"`)
	costStart := strings.Index(row, `<div class="pipeline-plan-tip-content pipeline-purchase-cost-tip"`)
	if nameStart < 0 || costStart <= nameStart {
		t.Fatalf("Purchase row %d tooltips missing", item.TypeID)
	}
	grossAt := strings.Index(row[costStart:], `data-pipeline-purchase-cell="gross"`)
	if grossAt < 0 {
		t.Fatalf("Purchase row %d gross cell missing after tooltips", item.TypeID)
	}
	costEnd := strings.LastIndex(row[costStart:costStart+grossAt], "<td")
	if costEnd < 0 {
		t.Fatalf("Purchase row %d gross cell start missing", item.TypeID)
	}
	nameTip := row[nameStart:costStart]
	costTip := row[costStart : costStart+costEnd]
	return html.UnescapeString(nameTip), html.UnescapeString(costTip)
}

func step10WantPurchaseUnitTooltip(t *testing.T, label string, item step10PurchaseItem) {
	t.Helper()
	unitCell := step10PurchaseCellTag(item.RowHTML, "unit")
	if unitCell == "" {
		t.Fatalf("%s: Purchase row %d unit cell markup missing", label, item.TypeID)
	}
	wantID := fmt.Sprintf("pipeline-purchase-cost-tip-%d", item.TypeID)
	if !strings.Contains(unitCell, `data-pipeline-plan-tip-trigger`) ||
		!strings.Contains(unitCell, `aria-describedby="`+wantID+`"`) {
		t.Fatalf("%s: Purchase row %d Unit Cost trigger does not reference %s: %s", label, item.TypeID, wantID, unitCell)
	}
	_, costTip := step10PurchaseTips(t, item)
	openEnd := strings.Index(costTip, ">")
	if openEnd < 0 || !strings.Contains(costTip[:openEnd], `id="`+wantID+`"`) ||
		!strings.Contains(costTip[:openEnd], "hidden") {
		t.Fatalf("%s: Purchase row %d Unit Cost tooltip %s is missing or not hidden: %s", label, item.TypeID, wantID, costTip)
	}
}

func step10WantPurchase(t *testing.T, label, body string, typeID int64, gross, onHand, incoming, net int64) {
	t.Helper()
	step10WantPurchaseLayout(t, label, body)
	item, ok := step10PurchaseItemFor(t, body, typeID)
	if !ok {
		t.Fatalf("%s: Purchase row for %d missing; rows=%+v", label, typeID, step10PurchaseItems(t, body))
	}
	for _, check := range []struct {
		field string
		want  int64
	}{
		{"gross", gross},
		{"net", net},
	} {
		raw := step10PurchaseValue(t, item, check.field)
		if got := step10IntText(t, raw); got != check.want {
			t.Fatalf("%s: Purchase %d %s = %d, want %d (values=%v)", label, typeID, check.field, got, check.want, item.Values)
		}
	}
	onhandCell := step10PurchaseCellTag(item.RowHTML, "onhand")
	if onhandCell == "" {
		t.Fatalf("%s: Purchase %d onhand cell markup missing", label, typeID)
	}
	if sortRaw := strings.TrimSpace(step10PurchaseCellSort(onhandCell)); sortRaw != "" {
		if got := step10IntText(t, sortRaw); got != onHand {
			t.Fatalf("%s: Purchase %d raw onhand data-sort = %d, want %d (incoming %d must not leak into onhand sort)", label, typeID, got, onHand, incoming)
		}
	} else if onHand > 0 {
		t.Fatalf("%s: Purchase %d onhand cell missing raw data-sort for %d", label, typeID, onHand)
	}
	incomingText, incomingMarkup, hasIncoming := step10PurchaseIncomingSpan(onhandCell)
	if incoming > 0 {
		if !hasIncoming {
			t.Fatalf("%s: Purchase %d missing positive incoming span for %d in %s", label, typeID, incoming, onhandCell)
		}
		if got := step10IntText(t, strings.TrimPrefix(incomingText, "+")); got != incoming {
			t.Fatalf("%s: Purchase %d incoming span = %q, want %d", label, typeID, incomingText, incoming)
		}
	} else if hasIncoming {
		t.Fatalf("%s: Purchase %d unexpectedly renders incoming span %q with incoming 0", label, typeID, incomingText)
	}
	onhandText := onhandCell
	if hasIncoming {
		onhandText = strings.Replace(onhandText, incomingMarkup, " ", 1)
	}
	onhandText = strings.TrimSpace(step3Text(onhandText))
	if onhandText == "—" || onhandText == "-" {
		if onHand != 0 {
			t.Fatalf("%s: Purchase %d onhand rendered as %q, want %d", label, typeID, onhandText, onHand)
		}
	} else if got := step10IntText(t, onhandText); got != onHand {
		t.Fatalf("%s: Purchase %d onhand = %d, want %d (cell=%s)", label, typeID, got, onHand, onhandCell)
	}
}

func step10PurchaseItemAbsent(t *testing.T, label, body string, typeID int64) {
	t.Helper()
	if item, ok := step10PurchaseItemFor(t, body, typeID); ok {
		t.Fatalf("%s: unexpected Purchase row for %d: %+v", label, typeID, item)
	}
}

func step10MultibuyText(t *testing.T, body string) string {
	t.Helper()
	panel := step10Panel(t, body, "purchase")
	_, rest, ok := strings.Cut(panel, `id="pipeline-purchase-multibuy"`)
	if !ok {
		t.Fatalf("Purchase multibuy pre missing")
	}
	_, content, ok := strings.Cut(rest, ">")
	if !ok {
		t.Fatalf("Purchase multibuy pre malformed")
	}
	text, _, ok := strings.Cut(content, "</pre>")
	if !ok {
		t.Fatalf("Purchase multibuy pre unterminated")
	}
	return html.UnescapeString(text)
}

func step10MultibuyLines(t *testing.T, body string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(step10MultibuyText(t, body), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, strings.TrimSpace(line))
		}
	}
	return out
}

type step10PrepSiteRow struct {
	Item   string
	Values map[string]string
	Raw    string
}

// Preparation is one consolidated table; every row carries its item and
// consuming site, and a multi-source destination contributes one row per
// source route. Parse those flat rows and keep the visible item name as the
// "Item" value.
func step10PrepSiteRows(t *testing.T, body string) []step10PrepSiteRow {
	t.Helper()
	panel := step10Panel(t, body, "preparation")
	table := step10TableWithClass(t, panel, "mk-table pipeline-preparation-table")
	if len(table.Headers) == 0 {
		return nil
	}
	index := strings.Index(panel, `class="mk-table pipeline-preparation-table"`)
	if index < 0 {
		return nil
	}
	start := strings.LastIndex(panel[:index], "<table")
	if start < 0 {
		t.Fatal("Preparation table opening tag missing")
	}
	end := strings.Index(panel[start:], "</table>")
	if end < 0 {
		t.Fatal("unterminated Preparation table")
	}
	fragment := panel[start : start+end]
	_, tbody, ok := strings.Cut(fragment, "<tbody")
	if !ok {
		return nil
	}
	if _, rest, ok := strings.Cut(tbody, ">"); ok {
		tbody = rest
	}
	var out []step10PrepSiteRow
	for {
		_, afterRow, ok := strings.Cut(tbody, "<tr")
		if !ok {
			break
		}
		rawRow, next, ok := strings.Cut(afterRow, "</tr>")
		if !ok {
			t.Fatal("unterminated Preparation site row")
		}
		tbody = next
		if _, content, ok := strings.Cut(rawRow, ">"); ok {
			rawRow = content
		}
		cells := step10Cells(rawRow)
		if len(cells) != len(table.Headers) {
			t.Fatalf("Preparation row cells=%d headers=%d: %s", len(cells), len(table.Headers), step10RowText(cells))
		}
		values := map[string]string{"raw": rawRow}
		for i, header := range table.Headers {
			values[step10NormalizeHeader(header)] = cells[i]
		}
		item := values["item"]
		if item == "" {
			t.Fatalf("Preparation item name missing: %s", rawRow)
		}
		out = append(out, step10PrepSiteRow{Item: item, Values: values, Raw: rawRow})
	}
	return out
}

func step10PrepSiteValue(t *testing.T, row step10PrepSiteRow, header string) string {
	t.Helper()
	value, ok := row.Values[strings.ToLower(header)]
	if !ok {
		t.Fatalf("Preparation value %q missing from %v", header, row.Values)
	}
	return value
}

func step10PrepTransferRows(t *testing.T, body string) []step10PrepSiteRow {
	t.Helper()
	var out []step10PrepSiteRow
	for _, row := range step10PrepSiteRows(t, body) {
		status := step10PrepSiteValue(t, row, "Status")
		if strings.Contains(status, "Transfer ") || strings.Contains(status, "Future shipment ") {
			out = append(out, row)
		}
	}
	return out
}

func step10CheckTransfer(t *testing.T, row step10PrepSiteRow, quantity int64) {
	t.Helper()
	if got := step10PrepSiteValue(t, row, "Stock elsewhere / inbound"); !strings.Contains(got, step10StationBName) {
		t.Fatalf("Preparation tooltip = %q, want stock at %q", got, step10StationBName)
	}
	if got := step10PrepSiteValue(t, row, "Consuming site"); got != step10StationAName {
		t.Fatalf("Preparation destination = %q, want only %q", got, step10StationAName)
	}
	if got := step10PrepSiteValue(t, row, "Status"); !strings.Contains(got, fmt.Sprintf("Transfer %d", quantity)) {
		t.Fatalf("Preparation status = %q, want transfer quantity %d", got, quantity)
	}
}

func step10PrepFutureRows(t *testing.T, body string) []step10PrepSiteRow {
	t.Helper()
	var out []step10PrepSiteRow
	for _, row := range step10PrepSiteRows(t, body) {
		text := strings.ToLower(step10PrepSiteValue(t, row, "Stock elsewhere / inbound"))
		if strings.Contains(text, "future delivery") || strings.Contains(text, "future shipment") {
			out = append(out, row)
		}
	}
	return out
}

func step10PrepHasUnresolved(t *testing.T, body string) bool {
	t.Helper()
	panel := step10Panel(t, body, "preparation")
	return strings.Contains(strings.ToLower(step3Text(panel)), "location unknown")
}

func step10PostForm(t *testing.T, app *Application, cookie *http.Cookie, path string, values url.Values, accept string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec
}

func step10SourceForm(t *testing.T, body string, typeID int64) url.Values {
	t.Helper()
	form := step4HTTPSourceForm(t, body, typeID)
	return form
}

// --- projection and view checks -------------------------------------------

func step10CheckBuyState(t *testing.T, app *Application, cookie *http.Cookie, userID, job1, job2 int64) {
	t.Helper()
	_, jobs, err := (pipeline.Store{Pool: app.pool}).List(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 2 || jobs[0].ID != job1 || jobs[1].ID != job2 {
		t.Fatalf("queue order = %+v, want [%d,%d]", jobs, job1, job2)
	}

	// Domain projections: Job 1 buys the remaining 47 intermediate parts; the
	// later job keeps all 99 raw metal on hand and only ships 49 from B to A.
	p1, _ := step10Projection(t, app, userID, job1)
	step10NoStep(t, p1, step10PartType)
	step10AssertStep(t, "buy job1 root", step10Step(t, p1, step10FinalType), pipeline.StepSupplyQuantities{
		Requested: 3, Remaining: 3, Runs: 3, Output: 3, Lines: 1, LineRuns: []int64{3},
	})
	step10AssertBought(t, "buy job1 intermediate", step10Bought(t, p1, step10PartType), pipeline.BoughtQuantities{
		Requested: 297, AllocatedHangar: 150, AllocatedIncoming: 100, Remaining: 47,
	})
	step10NoBought(t, p1, step10RawType)
	hangarPart := step10Reservations(p1, step10PartType, pipeline.Hangar)
	if len(hangarPart) != 1 || hangarPart[0].Quantity != 150 || hangarPart[0].SourceLocationID != step10StationA ||
		hangarPart[0].DestinationLocationID != step10StationA || hangarPart[0].NeedsShipping {
		t.Fatalf("buy job1 part hangar reservation = %+v", hangarPart)
	}
	prodPart := step10Reservations(p1, step10PartType, pipeline.Production)
	if len(prodPart) != 1 || prodPart[0].Quantity != 100 || len(prodPart[0].SourceJobs) != 1 ||
		prodPart[0].SourceJobs[0].JobID != 1101 || prodPart[0].NeedsShipping {
		t.Fatalf("buy job1 part production reservation = %+v", prodPart)
	}

	p2, _ := step10Projection(t, app, userID, job2)
	step10AssertStep(t, "buy job2 root", step10Step(t, p2, step10FinalType), pipeline.StepSupplyQuantities{
		Requested: 1, Remaining: 1, Runs: 1, Output: 1, Lines: 1, LineRuns: []int64{1},
	})
	step10AssertStep(t, "buy job2 intermediate", step10Step(t, p2, step10PartType), pipeline.StepSupplyQuantities{
		Requested: 99, Remaining: 99, Runs: 1, Output: 100, BatchExcess: 1, Lines: 1, LineRuns: []int64{1},
	})
	step10AssertBought(t, "buy job2 raw metal", step10Bought(t, p2, step10RawType), pipeline.BoughtQuantities{
		Requested: 99, AllocatedHangar: 99, Remaining: 0,
	})
	rawHangar := step10Reservations(p2, step10RawType, pipeline.Hangar)
	if len(rawHangar) != 2 {
		t.Fatalf("buy job2 raw hangar reservations = %+v, want local 50 + remote 49", rawHangar)
	}
	var local, remote *pipeline.QueueReservation
	for i := range rawHangar {
		r := &rawHangar[i]
		switch r.SourceLocationID {
		case step10StationA:
			local = r
		case step10StationB:
			remote = r
		}
	}
	if local == nil || local.Quantity != 50 || local.NeedsShipping ||
		remote == nil || remote.Quantity != 49 || !remote.NeedsShipping ||
		remote.DestinationLocationID != step10StationA || remote.PriorJobID != 0 {
		t.Fatalf("buy job2 raw reservations local=%+v remote=%+v", local, remote)
	}

	// Plan: job 1 has only the final target; job 2 has its actionable
	// intermediate with all 99 raw metal left at 0.
	plan1 := step10Page(t, app, cookie, job1, "plan")
	rows1 := step10PlanRows(t, plan1)
	if len(rows1) != 1 {
		t.Fatalf("buy Plan job1 rows = %v, want only final product", rows1)
	}
	root1 := step10PlanRowNamed(t, plan1, "Step10 Final Hull")
	step10WantContains(t, "buy Plan job1 root", root1.Text,
		"left 47", "buy 47", "(0/0)", "3 needed 1 startable")
	if root1.State != "blocked" {
		t.Fatalf("buy Plan job1 root state = %q, want blocked", root1.State)
	}
	plan2 := step10Page(t, app, cookie, job2, "plan")
	rows2 := step10PlanRows(t, plan2)
	if len(rows2) != 2 {
		t.Fatalf("buy Plan job2 rows = %v, want final + intermediate", rows2)
	}
	root2 := step10PlanRowNamed(t, plan2, "Step10 Final Hull")
	step10WantContains(t, "buy Plan job2 root", root2.Text,
		"waiting for Step10 Intermediate Part (1 left)", "(0/0)", "1 needed 0 startable")
	part2 := step10PlanRowNamed(t, plan2, "Step10 Intermediate Part")
	step10WantContains(t, "buy Plan job2 intermediate", part2.Text,
		"Step10 Raw Metal 99 left 0", "(0/0)", "99 needed 1 startable")
	step10WantNotContains(t, "buy Plan job2 intermediate", part2.Text, "buy 99")
	if part2.State != "actionable" {
		t.Fatalf("buy Plan job2 intermediate state = %q, want actionable", part2.State)
	}

	// Breakdown: job 1 has a Buy source row for the part and no raw-metal row;
	// its final card shows the residual 47 to buy. Job 2's part card shows the
	// raw metal fully covered (99 left 0) with no buy blocker.
	breakdown1 := step10Page(t, app, cookie, job1, "breakdown")
	sourceTable1, sourceRows1 := step10BreakdownSources(t, breakdown1)
	partRow1, ok := sourceRows1[step10PartType]
	if !ok {
		t.Fatalf("buy Breakdown job1 has no source row for intermediate part: %v", sourceRows1)
	}
	if step10SourceMade(t, partRow1) {
		t.Fatal("buy Breakdown job1 intermediate checkbox is checked")
	}
	partCells1 := step10SourceCells(t, sourceTable1, partRow1)
	if got := step10SourceCell(t, partCells1, "Used by targets", "Intermediate"); got != "297" {
		t.Fatalf("buy Breakdown job1 intermediate demand = %q, want 297", got)
	}
	if got := step10SourceCell(t, partCells1, "Source"); !strings.Contains(got, "Buy") {
		t.Fatalf("buy Breakdown job1 intermediate source = %q, want Buy", got)
	}
	if _, exists := sourceRows1[step10RawType]; exists {
		t.Fatalf("buy Breakdown job1 unexpectedly lists raw metal: %s", sourceRows1[step10RawType])
	}
	rootCard1 := step3Text(step10CardNamed(t, breakdown1, "Step10 Final Hull"))
	step10WantContains(t, "buy Breakdown job1 root card", rootCard1,
		"Step10 Intermediate Part 297 left 47", "buy 47")
	if len(step10StepCards(t, breakdown1)) != 1 {
		t.Fatalf("buy Breakdown job1 step cards = %d, want only final", len(step10StepCards(t, breakdown1)))
	}

	breakdown2 := step10Page(t, app, cookie, job2, "breakdown")
	sourceTable2, sourceRows2 := step10BreakdownSources(t, breakdown2)
	rawRow2, ok := sourceRows2[step10RawType]
	if !ok {
		t.Fatalf("buy Breakdown job2 raw-metal source row missing: %v", sourceRows2)
	}
	rawCells2 := step10SourceCells(t, sourceTable2, rawRow2)
	if got := step10SourceCell(t, rawCells2, "Used by targets", "Intermediate"); got != "99" {
		t.Fatalf("buy Breakdown job2 raw demand = %q, want 99", got)
	}
	rawRowText2 := step3Text(rawRow2)
	step10WantContains(t, "buy Breakdown job2 raw row", rawRowText2, "Covered", "Fits stock")
	partCard2 := step3Text(step10CardNamed(t, breakdown2, "Step10 Intermediate Part"))
	step10WantContains(t, "buy Breakdown job2 part card", partCard2,
		"Step10 Raw Metal 99 left 0", "Requested 99", "Allocated stock 0 · incoming 0")
	step10WantNotContains(t, "buy Breakdown job2 part card", partCard2, "buy 99")

	// Purchase: job 1 buys 47 parts and copies exactly that net amount as
	// multibuy. Job 2 includes its covered raw-metal gross row with net 0 and
	// an empty multibuy list.
	purchase1 := step10Page(t, app, cookie, job1, "purchase")
	step10WantPurchase(t, "buy Purchase job1", purchase1, step10PartType, 297, 150, 100, 47)
	step10PurchaseItemAbsent(t, "buy Purchase job1", purchase1, step10RawType)
	if lines := step10MultibuyLines(t, purchase1); len(lines) != 1 || lines[0] != "Step10 Intermediate Part\t47" {
		t.Fatalf("buy Purchase job1 multibuy = %v, want only the net 47 part leaf", lines)
	}
	purchase2 := step10Page(t, app, cookie, job2, "purchase")
	step10WantPurchase(t, "buy Purchase job2", purchase2, step10RawType, 99, 99, 0, 0)
	step10PurchaseItemAbsent(t, "buy Purchase job2", purchase2, step10PartType)
	if lines := step10MultibuyLines(t, purchase2); len(lines) != 0 {
		t.Fatalf("buy Purchase job2 multibuy = %v, want empty for covered net-0 row", lines)
	}

	// Preparation: job 1 only waits for the 100 incoming part; job 2 ships
	// exactly 49 raw metal once from the remote station to the factory.
	prep1 := step10Page(t, app, cookie, job1, "preparation")
	if transfers := step10PrepTransferRows(t, prep1); len(transfers) != 0 {
		t.Fatalf("buy Preparation job1 transfers = %v, want none", transfers)
	}
	future1 := step10PrepFutureRows(t, prep1)
	if len(future1) != 1 {
		t.Fatalf("buy Preparation job1 future = %v, want one incoming part", future1)
	}
	f1 := future1[0]
	if !strings.Contains(f1.Item, "Step10 Intermediate Part") {
		t.Fatalf("buy Preparation job1 future item = %q", f1.Item)
	}
	inbound1 := step10PrepSiteValue(t, f1, "Stock elsewhere / inbound")
	for _, want := range []string{"100", "future delivery", "active", "2026-12-21 12:00"} {
		if !strings.Contains(inbound1, want) {
			t.Fatalf("buy Preparation job1 future = %q missing %q", inbound1, want)
		}
	}
	step10WantNotContains(t, "buy Preparation job1", step3Text(prep1), "Step10 Raw Metal", "#1101", "installer")
	if step10PrepHasUnresolved(t, prep1) {
		t.Fatalf("buy Preparation job1 unresolved rows present: %s", step3Text(prep1))
	}

	prep2 := step10Page(t, app, cookie, job2, "preparation")
	transfers2 := step10PrepTransferRows(t, prep2)
	if len(transfers2) != 1 {
		t.Fatalf("buy Preparation job2 transfers = %v, want exactly one remote shipment", transfers2)
	}
	t2 := transfers2[0]
	if !strings.Contains(t2.Item, "Step10 Raw Metal") {
		t.Fatalf("buy Preparation job2 transfer item = %q", t2.Item)
	}
	step10CheckTransfer(t, t2, 49)
	if future := step10PrepFutureRows(t, prep2); len(future) != 0 {
		t.Fatalf("buy Preparation job2 future = %v, want none", future)
	}
	if step10PrepHasUnresolved(t, prep2) {
		t.Fatalf("buy Preparation job2 unresolved rows present: %s", step3Text(prep2))
	}
}

func step10CheckMakeState(t *testing.T, app *Application, cookie *http.Cookie, userID, job1, job2 int64) {
	t.Helper()
	p1, _ := step10Projection(t, app, userID, job1)
	step10AssertStep(t, "make job1 intermediate", step10Step(t, p1, step10PartType), pipeline.StepSupplyQuantities{
		Requested: 297, AllocatedHangar: 150, AllocatedIncoming: 100, Remaining: 47,
		Runs: 1, Output: 100, BatchExcess: 53, Lines: 1, LineRuns: []int64{1},
	})
	step10AssertBought(t, "make job1 raw", step10Bought(t, p1, step10RawType), pipeline.BoughtQuantities{
		Requested: 99, AllocatedHangar: 99, Remaining: 0,
	})
	step10NoBought(t, p1, step10PartType)
	raw1 := step10Reservations(p1, step10RawType, pipeline.Hangar)
	if len(raw1) != 2 {
		t.Fatalf("make job1 raw reservations = %+v, want local 50 + remote 49", raw1)
	}
	for _, r := range raw1 {
		switch r.SourceLocationID {
		case step10StationA:
			if r.Quantity != 50 || r.NeedsShipping || r.ConsumerKey == "" {
				t.Fatalf("make job1 local raw reservation = %+v", r)
			}
		case step10StationB:
			if r.Quantity != 49 || !r.NeedsShipping || r.DestinationLocationID != step10StationA {
				t.Fatalf("make job1 remote raw reservation = %+v", r)
			}
		default:
			t.Fatalf("make job1 unexpected raw source %+v", r)
		}
	}

	// Job 2 now finds the raw-metal pools empty, so its 99 is bought instead
	// of shipped.
	p2, _ := step10Projection(t, app, userID, job2)
	step10AssertStep(t, "make job2 intermediate", step10Step(t, p2, step10PartType), pipeline.StepSupplyQuantities{
		Requested: 99, Remaining: 99, Runs: 1, Output: 100, BatchExcess: 1, Lines: 1, LineRuns: []int64{1},
	})
	step10AssertBought(t, "make job2 raw", step10Bought(t, p2, step10RawType), pipeline.BoughtQuantities{
		Requested: 99, Remaining: 99,
	})
	if len(step10Reservations(p2, step10RawType, pipeline.Hangar)) != 0 ||
		len(step10Reservations(p2, step10RawType, pipeline.Production)) != 0 {
		t.Fatalf("make job2 raw reservations unexpectedly allocated: %+v", p2.Reservations)
	}

	plan1 := step10Page(t, app, cookie, job1, "plan")
	rows1 := step10PlanRows(t, plan1)
	if len(rows1) != 2 {
		t.Fatalf("make Plan job1 rows = %v, want final + intermediate", rows1)
	}
	root1 := step10PlanRowNamed(t, plan1, "Step10 Final Hull")
	step10WantContains(t, "make Plan job1 root", root1.Text,
		"Step10 Intermediate Part 297 left 47", "waiting for Step10 Intermediate Part (1 left)",
		"(0/0)", "3 needed 1 startable")
	if root1.State != "blocked" {
		t.Fatalf("make Plan job1 root state = %q, want blocked", root1.State)
	}
	part1 := step10PlanRowNamed(t, plan1, "Step10 Intermediate Part")
	step10WantContains(t, "make Plan job1 intermediate", part1.Text,
		"297 needed 1 startable", "Step10 Raw Metal 297 left 0", "(150/100)")
	step10WantNotContains(t, "make Plan job1 intermediate", part1.Text, "buy 99")
	if part1.State != "actionable" {
		t.Fatalf("make Plan job1 intermediate state = %q, want actionable", part1.State)
	}
	plan2 := step10Page(t, app, cookie, job2, "plan")
	rows2 := step10PlanRows(t, plan2)
	if len(rows2) != 2 {
		t.Fatalf("make Plan job2 rows = %v, want final + intermediate", rows2)
	}
	root2 := step10PlanRowNamed(t, plan2, "Step10 Final Hull")
	step10WantContains(t, "make Plan job2 root", root2.Text,
		"waiting for Step10 Intermediate Part (1 left)", "(0/0)", "1 needed 0 startable")
	part2 := step10PlanRowNamed(t, plan2, "Step10 Intermediate Part")
	step10WantContains(t, "make Plan job2 intermediate", part2.Text,
		"Step10 Raw Metal 99 left 99", "buy 99", "(0/0)", "99 needed 0 startable")
	if part2.State != "blocked" {
		t.Fatalf("make Plan job2 intermediate state = %q, want blocked", part2.State)
	}

	// Breakdown: job 1 makes the part and covers all its 99 raw metal from
	// hangars (50 local + 49 remote). Job 2's raw metal is now bought.
	breakdown1 := step10Page(t, app, cookie, job1, "breakdown")
	sourceTable1, sourceRows1 := step10BreakdownSources(t, breakdown1)
	partRow1, ok := sourceRows1[step10PartType]
	if !ok {
		t.Fatalf("make Breakdown job1 intermediate source row missing: %v", sourceRows1)
	}
	if !step10SourceMade(t, partRow1) {
		t.Fatal("make Breakdown job1 intermediate checkbox is unchecked")
	}
	partCells1 := step10SourceCells(t, sourceTable1, partRow1)
	if got := step10SourceCell(t, partCells1, "Used by targets", "Intermediate"); got != "297" {
		t.Fatalf("make Breakdown job1 intermediate demand = %q, want 297", got)
	}
	if got := step10SourceCell(t, partCells1, "Gross runs"); got != "3" {
		t.Fatalf("make Breakdown job1 intermediate gross runs = %q, want 3", got)
	}
	if got := step10SourceCell(t, partCells1, "Gross output"); got != "300" {
		t.Fatalf("make Breakdown job1 intermediate gross output = %q, want 300", got)
	}
	leftPart1 := step10SourceCell(t, partCells1, "Left to make")
	step10WantContains(t, "make Breakdown job1 intermediate left", leftPart1, "1", "100")
	if got := step10SourceCell(t, partCells1, "Source"); !strings.Contains(got, "Make") {
		t.Fatalf("make Breakdown job1 intermediate source = %q, want Make", got)
	}
	rawRow1, ok := sourceRows1[step10RawType]
	if !ok {
		t.Fatalf("make Breakdown job1 raw source row missing: %v", sourceRows1)
	}
	rawCells1 := step10SourceCells(t, sourceTable1, rawRow1)
	if got := step10SourceCell(t, rawCells1, "Used by targets", "Intermediate"); got != "297" {
		t.Fatalf("make Breakdown job1 raw demand = %q, want 297", got)
	}
	rawText1 := step3Text(rawRow1)
	step10WantContains(t, "make Breakdown job1 raw row", rawText1, "Covered", "Fits stock")
	if len(step10StepCards(t, breakdown1)) != 2 {
		t.Fatalf("make Breakdown job1 step cards = %d, want final + intermediate", len(step10StepCards(t, breakdown1)))
	}
	rootCard1 := step3Text(step10CardNamed(t, breakdown1, "Step10 Final Hull"))
	step10WantContains(t, "make Breakdown job1 root card", rootCard1,
		"Step10 Intermediate Part 297 left 47", "waiting for Step10 Intermediate Part (1 left)")
	partCard1 := step3Text(step10CardNamed(t, breakdown1, "Step10 Intermediate Part"))
	step10WantContains(t, "make Breakdown job1 part card", partCard1,
		"Requested 297", "Allocated stock 150 · incoming 100 (remaining 47 · batch excess 53)",
		"Left to make 1 run · 100 left", "Step10 Raw Metal 297 left 0")

	breakdown2 := step10Page(t, app, cookie, job2, "breakdown")
	sourceTable2, sourceRows2 := step10BreakdownSources(t, breakdown2)
	rawRow2, ok := sourceRows2[step10RawType]
	if !ok {
		t.Fatalf("make Breakdown job2 raw source row missing: %v", sourceRows2)
	}
	rawCells2 := step10SourceCells(t, sourceTable2, rawRow2)
	if got := step10SourceCell(t, rawCells2, "Used by targets", "Intermediate"); got != "99" {
		t.Fatalf("make Breakdown job2 raw demand = %q, want 99", got)
	}
	rawText2 := step3Text(rawRow2)
	step10WantNotContains(t, "make Breakdown job2 raw row", rawText2, "Covered", "Fits stock")
	partCard2 := step3Text(step10CardNamed(t, breakdown2, "Step10 Intermediate Part"))
	step10WantContains(t, "make Breakdown job2 part card", partCard2,
		"Requested 99", "Allocated stock 0 · incoming 0", "Step10 Raw Metal 99 left 99", "buy 99")

	// Purchase: job 1 has only the covered raw-metal gross row with net 0,
	// and job 2 buys the 99 raw metal that job 1 consumed. Only the positive
	// net leaf enters copied multibuy.
	purchase1 := step10Page(t, app, cookie, job1, "purchase")
	step10WantPurchase(t, "make Purchase job1", purchase1, step10RawType, 297, 99, 0, 0)
	step10PurchaseItemAbsent(t, "make Purchase job1", purchase1, step10PartType)
	if lines := step10MultibuyLines(t, purchase1); len(lines) != 0 {
		t.Fatalf("make Purchase job1 multibuy = %v, want empty", lines)
	}
	purchase2 := step10Page(t, app, cookie, job2, "purchase")
	step10WantPurchase(t, "make Purchase job2", purchase2, step10RawType, 99, 0, 0, 99)
	step10PurchaseItemAbsent(t, "make Purchase job2", purchase2, step10PartType)
	if lines := step10MultibuyLines(t, purchase2); len(lines) != 1 || lines[0] != "Step10 Raw Metal\t99" {
		t.Fatalf("make Purchase job2 multibuy = %v, want only the net 99 raw leaf", lines)
	}

	// Preparation: job 1 ships exactly 49 raw metal from the remote station
	// and waits for the 100 incoming part; job 2 needs nothing shipped.
	prep1 := step10Page(t, app, cookie, job1, "preparation")
	transfers1 := step10PrepTransferRows(t, prep1)
	if len(transfers1) != 1 {
		t.Fatalf("make Preparation job1 transfers = %v, want one remote shipment", transfers1)
	}
	t1 := transfers1[0]
	if !strings.Contains(t1.Item, "Step10 Raw Metal") {
		t.Fatalf("make Preparation job1 transfer item = %q", t1.Item)
	}
	step10CheckTransfer(t, t1, 49)
	future1 := step10PrepFutureRows(t, prep1)
	if len(future1) != 1 {
		t.Fatalf("make Preparation job1 future = %v", future1)
	}
	inbound1 := step10PrepSiteValue(t, future1[0], "Stock elsewhere / inbound")
	if !strings.Contains(future1[0].Item, "Step10 Intermediate Part") || !strings.Contains(inbound1, "100") ||
		!strings.Contains(inbound1, "future delivery") || !strings.Contains(inbound1, "active") {
		t.Fatalf("make Preparation job1 future = %+v / %q", future1[0], inbound1)
	}
	prep2 := step10Page(t, app, cookie, job2, "preparation")
	if transfers := step10PrepTransferRows(t, prep2); len(transfers) != 0 {
		t.Fatalf("make Preparation job2 transfers = %v, want none", transfers)
	}
	if future := step10PrepFutureRows(t, prep2); len(future) != 0 {
		t.Fatalf("make Preparation job2 future = %v, want none", future)
	}
	if step10PrepHasUnresolved(t, prep2) {
		t.Fatalf("make Preparation job2 unresolved rows present: %s", step3Text(prep2))
	}
	if rows := step10PrepSiteRows(t, prep2); len(rows) == 0 {
		t.Fatalf("make Preparation job2 site rows missing: %s", step3Text(prep2))
	}
}

func TestPipelineStep10FourViewsSourceToggleAndLaterJobHTTP(t *testing.T) {
	app, transport, q, ownerID, ch := step10Setup(t)
	step10Facility(t, app, ownerID)
	step10SelectSupply(t, app, q, ownerID, ch)
	job1, job2 := step10CreateJobs(t, app, ownerID)
	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)

	// Initial state: the earlier job defaults to Buy and the later job makes
	// its intermediate. Verify that state first so both sides of the toggle
	// are independently checked.
	step10CheckBuyState(t, app, cookie, ownerID, job1, job2)

	// Stage the Make choice through the rendered Breakdown form and POST the
	// batch save exactly as the page script does (Accept: application/json).
	breakdown := step10Page(t, app, cookie, job1, "breakdown")
	makeForm := step10SourceForm(t, breakdown, step10PartType)
	if makeForm.Get("job_id") != fmt.Sprint(job1) || makeForm.Get("revision") == "" ||
		makeForm.Get("view") != "breakdown" || makeForm.Get("recipe") != "blueprint:91002" {
		t.Fatalf("staged source form = %v", makeForm)
	}
	revBefore, _ := step3State(t, app, ownerID)
	choiceForm := url.Values{
		"action":   {"save_choices"},
		"revision": {makeForm.Get("revision")},
		"job_id":   {fmt.Sprint(job1)},
		"view":     {"breakdown"},
		"choice":   {"92002:make:blueprint:91002"},
	}
	rec := step10PostForm(t, app, cookie, "/industry/pipelines/", choiceForm, "application/json")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("staged save_choices status=%d content-type=%q body=%s",
			rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	var saved struct {
		Revision int64 `json:"revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil || saved.Revision != revBefore+1 {
		t.Fatalf("staged save_choices response=%q parsed=%+v want revision %d", rec.Body.String(), saved, revBefore+1)
	}
	revAfter, _, choices := pipelineChoiceBatchState(t, app, step10Store(app), ownerID, job1)
	if revAfter != revBefore+1 || len(choices) != 1 || !choices[step10PartType] {
		t.Fatalf("after staged Make revision=%d choices=%v, want rev %d and make=true", revAfter, choices, revBefore+1)
	}
	if _, _, job2Choices := pipelineChoiceBatchState(t, app, step10Store(app), ownerID, job2); len(job2Choices) != 1 || !job2Choices[step10PartType] {
		t.Fatalf("staged Make changed later job choices: %v", job2Choices)
	}

	// Refresh/deep links: every view is addressable directly, the default URL
	// is Plan, and repeating a GET changes neither the queue nor the state.
	step10CheckMakeState(t, app, cookie, ownerID, job1, job2)
	firstBreakdown := step10Page(t, app, cookie, job1, "breakdown")
	secondBreakdown := step10Page(t, app, cookie, job1, "breakdown")
	if firstBreakdown != secondBreakdown {
		t.Fatal("same Breakdown deep link did not render identically on refresh")
	}
	if revRefresh, _, choicesRefresh := pipelineChoiceBatchState(t, app, step10Store(app), ownerID, job1); revRefresh != revAfter ||
		len(choicesRefresh) != 1 || !choicesRefresh[step10PartType] {
		t.Fatalf("refresh changed state rev=%d choices=%v", revRefresh, choicesRefresh)
	}
	defaultPlan := step3JobPage(t, app, cookie, job1)
	step10WantActiveView(t, defaultPlan, "plan")
	step10WantContains(t, "default job deep link", defaultPlan, "Step10 first", "Step10 later")
	for _, view := range []string{"plan", "breakdown", "purchase", "preparation"} {
		body := step10Page(t, app, cookie, job1, view)
		if view == "breakdown" && body != firstBreakdown {
			t.Fatalf("fresh deep link to %s differed from refresh", view)
		}
		step10WantContains(t, "job1 deep link "+view, body, "Step10 first", "Step10 later")
	}
	for _, view := range []string{"plan", "breakdown", "purchase", "preparation"} {
		step10WantContains(t, "job2 deep link "+view, step10Page(t, app, cookie, job2, view), "Step10 later")
	}

	// No-JS submission: the Breakdown source form's plain Buy button posts a
	// normal redirect back to the same job and view, and switches the single
	// intermediate back to Buy. This also checks the same state for the no-JS
	// path after the staged batch save.
	breakdown = step10Page(t, app, cookie, job1, "breakdown")
	buyForm := step10SourceForm(t, breakdown, step10PartType)
	buyForm.Set("action", "buy")
	rec = step10PostForm(t, app, cookie,
		fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", job1), buyForm, "")
	wantLocation := fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", job1)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != wantLocation {
		t.Fatalf("no-JS Buy: status=%d location=%q want=%q body=%s",
			rec.Code, rec.Header().Get("Location"), wantLocation, rec.Body.String())
	}
	revFinal, _, finalChoices := pipelineChoiceBatchState(t, app, step10Store(app), ownerID, job1)
	if revFinal != revAfter+1 || len(finalChoices) != 1 || finalChoices[step10PartType] {
		t.Fatalf("after no-JS Buy revision=%d choices=%v, want rev %d and make=false", revFinal, finalChoices, revAfter+1)
	}
	step10CheckBuyState(t, app, cookie, ownerID, job1, job2)

	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("Step 10 four-view HTTP flow made %d outbound ESI requests", calls)
	}
}
