package app

// Step 7 integration acceptance through the real router, pipeline.Store and
// isolated embedded PostgreSQL. Public SDE and price rows live in
// testdata/pipeline_step7.sql: Tranquility release 20261217T111834Z, build
// 3857798, import 29, all 17 published unrefined reaction pairs including
// single-output Unrefined Fluxed Condensates (29659). Synthetic rows are
// marked in that file; the synthetic fee pair 94101..94105 stays local below.
// countingTransport fails outbound ESI.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/pipeline"
)

const step7FeeSDE = `
INSERT INTO sde_types(type_id,name,group_id,published) VALUES
 (94101,'Step7 fee normal formula',1888,1),(94102,'Step7 fee raw formula',1888,1),
 (94103,'Step7 fee product',428,1),(94104,'Step7 fee unrefined product',428,1),
 (94105,'Step7 fee input',427,1)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
 (94101,94103,100,600,true),(94102,94104,1,600,true)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
 (94101,94105,1),(94102,94105,1)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_reprocessing(type_id,material_type_id,quantity) VALUES
 (94104,94103,200)
 ON CONFLICT DO NOTHING;
INSERT INTO sde_type_physics(type_id,portion_size) VALUES
 (94104,1)
 ON CONFLICT DO NOTHING;
INSERT INTO market_item_prices(region_id,type_id,buy,sell,mark,raw_best_buy,raw_best_sell,h_sell,h_buy,h_mid,
 flow_alpha,sell_trust,buy_trust,sell_near_orders,buy_near_orders,daily_volume_14d,confidence,source,updated_at)
VALUES
 (10000002,94103,0,0,13,0,0,0,0,0,0,0,0,0,0,0,'test','test',now()),
 (10000002,94105,0,0,1000,0,0,0,0,0,0,0,0,0,0,0,'test','test',now())
 ON CONFLICT(region_id,type_id) DO UPDATE SET mark=EXCLUDED.mark,updated_at=now();
INSERT INTO guide_prices(type_id,adjusted_price,average_price) VALUES
 (94103,10,0)
 ON CONFLICT(type_id) DO UPDATE SET adjusted_price=EXCLUDED.adjusted_price;
INSERT INTO market_station_stats(location_id,region_id,type_id,best_buy,best_sell,updated_at) VALUES
 (60003760,10000002,94103,1,999999,now()),
 (60003760,10000002,94105,1,1,now())
 ON CONFLICT(location_id,type_id) DO UPDATE SET best_buy=EXCLUDED.best_buy,best_sell=EXCLUDED.best_sell,updated_at=now();
`

// seedStep7SDE installs the public Step 7 excerpt and price fixtures from
// testdata/pipeline_step7.sql for isolated HTTP and browser QA tests.
func seedStep7SDE(t *testing.T, app *Application) {
	t.Helper()
	raw, err := os.ReadFile("testdata/pipeline_step7.sql")
	if err != nil {
		t.Fatalf("read Step 7 SDE fixture: %v", err)
	}
	if _, err := app.pool.Exec(context.Background(), string(raw)); err != nil {
		t.Fatalf("seed Step 7 SDE fixture: %v", err)
	}
}

func step7NewApp(t *testing.T) (*Application, *countingTransport, int64, int64) {
	t.Helper()
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	seedStep7SDE(t, app)
	owner, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	other, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return app, transport, owner.ID, other.ID
}

func step7SettingsForm(ore, scrap, fee float64, switches map[string]bool) url.Values {
	pct := func(value float64) string {
		rounded := math.Round(value*100*1e6) / 1e6
		return strconv.FormatFloat(rounded, 'f', -1, 64)
	}
	form := url.Values{
		"ore_yield": {pct(ore)}, "scrap_yield": {pct(scrap)}, "fee": {pct(fee)},
	}
	for _, name := range []string{"ores", "gas", "ice", "unrefined", "moon"} {
		if switches[name] {
			form.Set(name, "1")
		}
	}
	return form
}

func step7SaveSettings(t *testing.T, app *Application, cookie *http.Cookie, ore, scrap, fee float64, switches map[string]bool) {
	t.Helper()
	code, body := postForm(t, app, cookie, "/industry/reprocessing/", step7SettingsForm(ore, scrap, fee, switches))
	if code != http.StatusSeeOther {
		t.Fatalf("save reprocessing settings: status %d body %s", code, body)
	}
}

func step7Pairs(t *testing.T, app *Application) []pipeline.ReactionPair {
	t.Helper()
	ctx := context.Background()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	pairs, err := pipeline.DiscoverReactionPairs(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) == 0 {
		t.Fatal("no reaction pairs discovered from fixture")
	}
	return pairs
}

func step7RouteForm(t *testing.T, app *Application, raw map[int64]bool) url.Values {
	t.Helper()
	form := url.Values{}
	for _, pair := range step7Pairs(t, app) {
		form.Add("product", fmt.Sprint(pair.ProductID))
		form.Add("normal", fmt.Sprint(pair.NormalFormula))
		form.Add("raw", fmt.Sprint(pair.RawFormula))
		choice := "normal"
		if raw[pair.ProductID] {
			choice = "raw"
		}
		form.Set(fmt.Sprintf("route_%d", pair.ProductID), choice)
	}
	return form
}

func step7CloneForm(form url.Values) url.Values {
	out := url.Values{}
	for key, values := range form {
		out[key] = append([]string(nil), values...)
	}
	return out
}

func step7ChoiceMap(choices []pipeline.ReactionChoice) map[int64]pipeline.ReactionChoice {
	out := make(map[int64]pipeline.ReactionChoice, len(choices))
	for _, choice := range choices {
		out[choice.ProductID] = choice
	}
	return out
}

type step7JobState struct {
	QueueRevision int64
	Job           pipeline.Job
	UpdatedAt     string
}

func step7CaptureJob(t *testing.T, app *Application, userID, jobID int64) step7JobState {
	t.Helper()
	revision, jobs := step3State(t, app, userID)
	var updatedAt string
	if err := app.pool.QueryRow(context.Background(),
		`SELECT updated_at::text FROM pipeline_jobs WHERE id=$1 AND user_id=$2`,
		jobID, userID).Scan(&updatedAt); err != nil {
		t.Fatalf("read job %d timestamp: %v", jobID, err)
	}
	return step7JobState{QueueRevision: revision, Job: step3Job(t, jobs, jobID), UpdatedAt: updatedAt}
}

func step7RequireJobUnchanged(t *testing.T, app *Application, userID int64, before step7JobState) {
	t.Helper()
	after := step7CaptureJob(t, app, userID, before.Job.ID)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("global settings changed job %d:\nbefore=%+v\nafter=%+v", before.Job.ID, before, after)
	}
}

func step7Layout(t *testing.T, app *Application, userID, jobID int64) pipeline.Layout {
	t.Helper()
	layout, err := step7BuildLayout(app, userID, jobID)
	if err != nil {
		t.Fatalf("Step 7 layout job %d: %v", jobID, err)
	}
	return layout
}

func step7LayoutError(t *testing.T, app *Application, userID, jobID int64) error {
	t.Helper()
	_, err := step7BuildLayout(app, userID, jobID)
	if err == nil {
		t.Fatalf("Step 7 layout job %d unexpectedly succeeded", jobID)
	}
	return err
}

func step7BuildLayout(app *Application, userID, jobID int64) (pipeline.Layout, error) {
	ctx := context.Background()
	tx, err := app.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return pipeline.Layout{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	return (pipeline.Store{Pool: app.pool}).BuildJobLayout(ctx, tx, userID, jobID)
}

func step7RequireStep(t *testing.T, layout pipeline.Layout, productID int64, root bool) pipeline.Step {
	t.Helper()
	var found []pipeline.Step
	for _, step := range layout.Steps {
		if step.ProductID == productID && step.Root == root {
			found = append(found, step)
		}
	}
	if len(found) != 1 {
		t.Fatalf("steps for product %d root=%v = %d, want 1: %+v", productID, root, len(found), layout.Steps)
	}
	return found[0]
}

func step7Requirement(layout pipeline.Layout, typeID int64) *pipeline.Requirement {
	for i := range layout.Rows {
		if layout.Rows[i].TypeID == typeID {
			return &layout.Rows[i]
		}
	}
	return nil
}

func step7InputEdges(t *testing.T, layout pipeline.Layout, consumerKey string) map[int64]int64 {
	t.Helper()
	out := map[int64]int64{}
	for _, edge := range layout.Edges {
		if edge.Science || edge.ConsumerKey != consumerKey {
			continue
		}
		if _, duplicate := out[edge.ProductID]; duplicate {
			t.Fatalf("duplicate edge for %d on %s: %+v", edge.ProductID, consumerKey, layout.Edges)
		}
		if edge.ProducerKey != "" {
			t.Fatalf("unexpected made input %d on %s: %+v", edge.ProductID, consumerKey, edge)
		}
		out[edge.ProductID] = edge.Quantity
	}
	return out
}

func step7WantInputs(t *testing.T, got map[int64]int64, want map[int64]int64) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("inputs = %v, want %v", got, want)
	}
}

func step7Edge(t *testing.T, layout pipeline.Layout, consumerKey string, productID int64) pipeline.Edge {
	t.Helper()
	var found []pipeline.Edge
	for _, edge := range layout.Edges {
		if edge.Science || edge.ConsumerKey != consumerKey || edge.ProductID != productID {
			continue
		}
		found = append(found, edge)
	}
	if len(found) != 1 {
		t.Fatalf("edges for %s consuming %d = %+v", consumerKey, productID, found)
	}
	return found[0]
}

func step7CheckNeoUnrefined(t *testing.T, batch *pipeline.UnrefinedBatch, wantYield float64, wantRuns, wantRaw, wantOutput int64, wantMercury int64) {
	t.Helper()
	if batch == nil {
		t.Fatal("Step.Unrefined is nil")
	}
	wantPair := pipeline.ReactionPair{
		ProductID: 16667, NormalFormula: 46176, NormalOutput: 200,
		RawFormula: 46199, RawProductID: 29661, RawOutput: 1, RawPortionSize: 1,
	}
	if batch.Pair != wantPair {
		t.Fatalf("unrefined pair = %+v, want %+v", batch.Pair, wantPair)
	}
	if batch.ScrapYield != wantYield || batch.Runs != wantRuns || batch.RawQuantity != wantRaw ||
		batch.Remainder != 0 || batch.Output != wantOutput {
		t.Fatalf("unrefined batch = %+v, want runs=%d raw=%d output=%d yield=%v", batch, wantRuns, wantRaw, wantOutput, wantYield)
	}
	wantByproducts := []pipeline.Ingredient{{TypeID: 16646, Quantity: wantMercury}}
	if !reflect.DeepEqual(batch.Byproducts, wantByproducts) {
		t.Fatalf("unrefined byproducts = %+v, want %+v", batch.Byproducts, wantByproducts)
	}
}

func step7CheckboxChecked(t *testing.T, body, name string) bool {
	t.Helper()
	for _, chunk := range strings.Split(body, "<input")[1:] {
		tag, _, ok := strings.Cut(chunk, ">")
		if ok && strings.Contains(tag, fmt.Sprintf(`name="%s"`, name)) {
			return strings.Contains(tag, "checked")
		}
	}
	t.Fatalf("checkbox %q missing", name)
	return false
}

func step7RadioTag(t *testing.T, body, name, value string) string {
	t.Helper()
	for _, chunk := range strings.Split(body, "<input")[1:] {
		tag, _, ok := strings.Cut(chunk, ">")
		if !ok {
			continue
		}
		if strings.Contains(tag, fmt.Sprintf(`name="%s"`, name)) && strings.Contains(tag, fmt.Sprintf(`value="%s"`, value)) {
			return tag
		}
	}
	t.Fatalf("radio %s=%s missing", name, value)
	return ""
}

func step7RadioProfit(t *testing.T, row, name, value string) string {
	t.Helper()
	tag := step7RadioTag(t, row, name, value)
	_, rest, ok := strings.Cut(tag, `aria-label="`)
	if !ok {
		t.Fatalf("radio %s=%s missing aria-label: %s", name, value, tag)
	}
	label, _, ok := strings.Cut(rest, `"`)
	if !ok {
		t.Fatalf("radio %s=%s has unterminated aria-label: %s", name, value, tag)
	}
	_, profit, ok := strings.Cut(label, "profit ")
	if !ok {
		t.Fatalf("radio %s=%s label missing profit figure: %s", name, value, label)
	}
	return strings.TrimSpace(profit)
}

func step7RouteRow(t *testing.T, body string, productID int64) string {
	t.Helper()
	marker := fmt.Sprintf(`name="product" value="%d"`, productID)
	index := strings.Index(body, marker)
	if index < 0 {
		t.Fatalf("reaction route row %d missing", productID)
	}
	start := strings.LastIndex(body[:index], "<tr")
	if start < 0 {
		t.Fatalf("reaction route row %d has no <tr> start", productID)
	}
	// Batch details contain nested tables with their own <tr>/</tr> pairs, so
	// match the outer row's depth rather than stopping at the first </tr>.
	depth, cursor := 0, start
	for {
		nextOpen := strings.Index(body[cursor:], "<tr")
		nextClose := strings.Index(body[cursor:], "</tr>")
		if nextClose < 0 {
			break
		}
		if nextOpen >= 0 && nextOpen < nextClose {
			depth++
			cursor += nextOpen + 3
			continue
		}
		depth--
		cursor += nextClose + len("</tr>")
		if depth == 0 {
			return body[start:cursor]
		}
	}
	t.Fatalf("unterminated reaction route row %d", productID)
	return ""
}

func step7EnclosingTR(body string, start int) (string, bool) {
	depth, cursor := 0, start
	for {
		nextOpen := strings.Index(body[cursor:], "<tr")
		nextClose := strings.Index(body[cursor:], "</tr>")
		if nextClose < 0 {
			return "", false
		}
		if nextOpen >= 0 && nextOpen < nextClose {
			depth++
			cursor += nextOpen + len("<tr")
			continue
		}
		depth--
		cursor += nextClose + len("</tr>")
		if depth == 0 {
			return body[start:cursor], true
		}
	}
}

func step7PlanLineRow(t *testing.T, body, stepKey string) string {
	t.Helper()
	marker := fmt.Sprintf(`name="step_key" value="%s"`, stepKey)
	if count := strings.Count(body, marker); count != 1 {
		t.Fatalf("plan line step key %q matched %d rows, want 1", stepKey, count)
	}
	index := strings.Index(body, marker)
	start := strings.LastIndex(body[:index], `<tr class="pipeline-line"`)
	if start < 0 {
		t.Fatalf("plan line %q has no row start", stepKey)
	}
	row, ok := step7EnclosingTR(body, start)
	if !ok {
		t.Fatalf("unterminated plan line row %q", stepKey)
	}
	return row
}

func step7RejectRemovedBreakdownStepTree(t *testing.T, label, body string) {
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

// step7BreakdownCards returns the retained Breakdown Sources step-detail cards
// in document order, respecting nested details such as override editors.
func step7BreakdownCards(t *testing.T, body string) []string {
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

func step7StepCard(t *testing.T, body, stepKey string) string {
	t.Helper()
	step7RejectRemovedBreakdownStepTree(t, "breakdown step "+stepKey, body)
	marker := fmt.Sprintf(`data-step-key="%s"`, stepKey)
	var found []string
	for _, card := range step7BreakdownCards(t, body) {
		if strings.Contains(card, marker) {
			found = append(found, card)
		}
	}
	if len(found) != 1 {
		t.Fatalf("breakdown step key %q matched %d cards, want 1", stepKey, len(found))
	}
	return found[0]
}

func step7SourceRow(t *testing.T, body string, typeID int64) string {
	t.Helper()
	marker := fmt.Sprintf(`id="pipeline-source-%d"`, typeID)
	if count := strings.Count(body, marker); count != 1 {
		t.Fatalf("sources row %d matched %d times, want 1", typeID, count)
	}
	index := strings.Index(body, marker)
	start := strings.LastIndex(body[:index], "<tr")
	if start < 0 {
		t.Fatalf("sources row %d has no row start", typeID)
	}
	row, ok := step7EnclosingTR(body, start)
	if !ok {
		t.Fatalf("unterminated sources row %d", typeID)
	}
	return row
}

func step7RowName(t *testing.T, row, label string) string {
	t.Helper()
	const open = `<span class="pipeline-line-name">`
	if count := strings.Count(row, open); count != 1 {
		t.Fatalf("%s: line name spans = %d, want 1", label, count)
	}
	_, after, _ := strings.Cut(row, open)
	raw, _, ok := strings.Cut(after, "</span>")
	if !ok {
		t.Fatalf("%s: unterminated line name", label)
	}
	return strings.Join(strings.Fields(step3Text(raw)), " ")
}

func step7PlanRowNamed(t *testing.T, body, stepKey, wantName string) string {
	t.Helper()
	row := step7PlanLineRow(t, body, stepKey)
	label := "plan row " + stepKey
	if got := step7RowName(t, row, label); got != wantName {
		t.Fatalf("%s name = %q, want %q", label, got, wantName)
	}
	return row
}

func step7BreakdownCardNamed(t *testing.T, body, stepKey, wantName string) string {
	t.Helper()
	card := step7StepCard(t, body, stepKey)
	label := "breakdown step " + stepKey
	if got := step7RowName(t, card, label); got != wantName {
		t.Fatalf("%s name = %q, want %q", label, got, wantName)
	}
	return card
}

func step7SourceName(t *testing.T, row, label string) string {
	t.Helper()
	_, after, ok := strings.Cut(row, "<td>")
	if !ok {
		t.Fatalf("%s: first cell missing", label)
	}
	cell, _, ok := strings.Cut(after, "</td>")
	if !ok {
		t.Fatalf("%s: unterminated first cell", label)
	}
	return strings.Join(strings.Fields(step3Text(cell)), " ")
}

func step7HasUnrefinedBadge(fragment string) bool {
	for _, chunk := range strings.Split(fragment, "pipeline-badge")[1:] {
		_, after, ok := strings.Cut(chunk, ">")
		if !ok {
			continue
		}
		inner, _, ok := strings.Cut(after, "</span>")
		if ok && strings.EqualFold(strings.TrimSpace(step3Text(inner)), "Unrefined") {
			return true
		}
	}
	return false
}

func step7RejectOldUnrefinedText(t *testing.T, fragment, label string) {
	t.Helper()
	if step7HasUnrefinedBadge(fragment) {
		t.Fatalf("%s kept standalone Unrefined badge: %s", label, fragment)
	}
	text := strings.ToLower(step3Text(fragment))
	for _, old := range []string{"formula #", "reaction #", "converted", "formula used", "instead of normal #"} {
		if strings.Contains(text, old) {
			t.Fatalf("%s kept old unrefined text %q: %q", label, old, text)
		}
	}
}

func step7RejectFormulaIDs(t *testing.T, fragment, label string, ids ...string) {
	t.Helper()
	text := step3Text(fragment)
	for _, id := range ids {
		if strings.Contains(text, id) {
			t.Fatalf("%s kept numeric formula ID %s: %q", label, id, text)
		}
	}
}

// step7HiddenPlanTooltip returns the hidden product tooltip span for a
// Plan row. The product cell renders it as a sibling of the trigger; the
// script clones it into the shared fixed panel, so conversion facts live
// only inside this hidden span and never inline in the row.
func step7HiddenPlanTooltip(t *testing.T, fragment, label, stepKey string) string {
	t.Helper()
	marker := fmt.Sprintf(`id="pipeline-plan-tip-%s"`, stepKey)
	if count := strings.Count(fragment, marker); count != 1 {
		t.Fatalf("%s: hidden product tooltip %q matched %d times, want 1", label, marker, count)
	}
	index := strings.Index(fragment, marker)
	start := strings.LastIndex(fragment[:index], "<span")
	if start < 0 {
		t.Fatalf("%s: hidden product tooltip has no span start", label)
	}
	openEnd := strings.Index(fragment[start:], ">")
	if openEnd < 0 {
		t.Fatalf("%s: unterminated hidden product tooltip span", label)
	}
	opening := fragment[start : start+openEnd+1]
	if !strings.Contains(opening, `class="pipeline-plan-tip-content"`) || !strings.Contains(opening, "hidden") {
		t.Fatalf("%s: product tooltip is not a hidden content span: %s", label, opening)
	}
	depth, cursor := 0, start
	for {
		nextOpen := strings.Index(fragment[cursor:], "<span")
		nextClose := strings.Index(fragment[cursor:], "</span>")
		if nextClose < 0 {
			t.Fatalf("%s: unterminated hidden product tooltip span", label)
		}
		if nextOpen >= 0 && nextOpen < nextClose {
			depth++
			cursor += nextOpen + len("<span")
			continue
		}
		depth--
		cursor += nextClose + len("</span>")
		if depth == 0 {
			return fragment[start:cursor]
		}
	}
}

func step7CheckUnrefinedPlanRow(t *testing.T, body, stepKey, wantName string, wants ...string) string {
	t.Helper()
	row := step7PlanRowNamed(t, body, stepKey, wantName)
	label := "plan row " + stepKey
	step7RejectOldUnrefinedText(t, row, label)
	for _, gone := range []string{`class="pipeline-conversion"`, `data-pipeline-disclosure="conversion:`, `class="pipeline-line-jobs"`, `class="pipeline-line-provenance"`, `class="pipeline-line-facts"`, `class="pipeline-line-target"`} {
		if strings.Contains(row, gone) {
			t.Fatalf("%s kept removed Plan markup %q: %s", label, gone, row)
		}
	}
	if !strings.Contains(row, `class="pipeline-plan-product"`) || !strings.Contains(row, `data-pipeline-plan-tip-trigger`) ||
		!strings.Contains(row, fmt.Sprintf(`aria-describedby="pipeline-plan-tip-%s"`, stepKey)) {
		t.Fatalf("%s has no product tooltip trigger for its conversion: %s", label, row)
	}
	tooltip := step7HiddenPlanTooltip(t, row, label, stepKey)
	if !strings.Contains(tooltip, `class="pipeline-conversion-facts"`) {
		t.Fatalf("%s conversion facts missing from hidden product tooltip: %s", label, tooltip)
	}
	for _, nested := range []string{"<details", "<summary", "data-pipeline-disclosure"} {
		if strings.Contains(tooltip, nested) {
			t.Fatalf("%s hidden tooltip contains nested disclosure %q: %s", label, nested, tooltip)
		}
	}
	outside := strings.Replace(row, tooltip, "", 1)
	for _, fact := range []string{"Unrefined input", "Projected output", "Raw left over", "Recoveries", "scrap efficiency"} {
		if strings.Contains(step3Text(outside), fact) || strings.Contains(outside, fact) {
			t.Fatalf("%s conversion fact %q leaked outside the hidden tooltip: %s", label, fact, outside)
		}
	}
	tooltipText := step3Text(tooltip)
	for _, want := range wants {
		if !strings.Contains(tooltipText, want) {
			t.Fatalf("%s hidden tooltip missing %q in %q", label, want, tooltipText)
		}
	}
	return row
}

func step7CheckUnrefinedBreakdownCard(t *testing.T, body, stepKey, wantName string, wants ...string) string {
	t.Helper()
	card := step7BreakdownCardNamed(t, body, stepKey, wantName)
	label := "breakdown step " + stepKey
	step7RejectOldUnrefinedText(t, card, label)
	cardText := step3Text(card)
	for _, want := range wants {
		if !strings.Contains(cardText, want) {
			t.Fatalf("%s missing %q in %q", label, want, cardText)
		}
	}
	return card
}

func step7PurchaseText(t *testing.T, body string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, `id="pipeline-purchase"`)
	if !ok {
		t.Fatal("Purchase section missing")
	}
	if end := strings.Index(rest, "</section>"); end >= 0 {
		rest = rest[:end]
	}
	// Item-name assertions are about bought leaves; the material tooltip
	// intentionally names consuming steps (including the unrefined route's
	// normal product) and is checked by the Step 10 view tests.
	for {
		start := strings.Index(rest, `<div class="pipeline-plan-tip-content pipeline-purchase-tip-content"`)
		if start < 0 {
			break
		}
		end := strings.Index(rest[start:], `data-pipeline-purchase-cell="gross"`)
		if end < 0 {
			break
		}
		rest = rest[:start] + " " + rest[start+end:]
	}
	for {
		start := strings.Index(rest, `<div class="pipeline-purchase-detail">`)
		if start < 0 {
			break
		}
		end := strings.Index(rest[start:], "</div>")
		if end < 0 {
			break
		}
		rest = rest[:start] + rest[start+end+len("</div>"):]
	}
	return step3Text(rest)
}

func step7SetProductRouteHTTP(t *testing.T, app *Application, cookie *http.Cookie, jobID, productID int64, action string) {
	t.Helper()
	path := fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID)
	body := step4HTTPGet(t, app, cookie, path)
	step7RejectRemovedBreakdownStepTree(t, "breakdown route page", body)
	form := step4HTTPSourceForm(t, body, productID)
	form.Set("action", action)
	code, response := postForm(t, app, cookie, path, form)
	if code != http.StatusSeeOther {
		t.Fatalf("%s product %d: status %d body %s", action, productID, code, response)
	}
}

func step7SaveReactionDefault(t *testing.T, app *Application, cookie *http.Cookie, recipeID int64, makeChoice string, maxRuns int) {
	t.Helper()
	form := url.Values{
		"action": {"save"}, "kind": {"reaction"}, "recipe_id": {fmt.Sprint(recipeID)},
		"make": {makeChoice}, "me": {"0"}, "te": {"0"}, "max_runs": {fmt.Sprint(maxRuns)},
		"facility": {""}, "decryptor": {""}, "origin": {""},
	}
	code, body := postForm(t, app, cookie, "/industry/blueprints/", form)
	if code != http.StatusSeeOther {
		t.Fatalf("save reaction default %d: status %d body %s", recipeID, code, body)
	}
}

func step7SetupRouted(t *testing.T) (*Application, *countingTransport, int64, int64, *http.Cookie) {
	t.Helper()
	app, transport, owner, other := step7NewApp(t)
	cookie := sessionCookie(t, app, owner, 0, "")
	step7SaveSettings(t, app, cookie, 0.5, 0.55, 0.05, nil)
	code, body := postForm(t, app, cookie, "/industry/unrefined-reactions/",
		step7RouteForm(t, app, map[int64]bool{16667: true, 17769: true}))
	if code != http.StatusSeeOther {
		t.Fatalf("save raw reaction routes: status %d body %s", code, body)
	}
	return app, transport, owner, other, cookie
}

func TestPipelineStep7ReprocessingSettingsHTTP(t *testing.T) {
	app, transport, ownerID, otherID := step7NewApp(t)
	owner := sessionCookie(t, app, ownerID, 0, "")
	other := sessionCookie(t, app, otherID, 0, "")
	canonical, alias := "/industry/reprocessing/", "/industry/pipelines/reprocessing/"

	for _, path := range []string{canonical, alias} {
		if code, body, _ := doReq(t, app, http.MethodGet, path, nil); code != http.StatusSeeOther ||
			strings.Contains(body, "Ore reprocessing efficiency") {
			t.Fatalf("signed-out GET %s: status %d", path, code)
		}
	}
	if code, _, _ := doReq(t, app, http.MethodPost, canonical, step7SettingsForm(.7, .55, .02, nil)); code != http.StatusSeeOther {
		t.Fatalf("signed-out POST status = %d", code)
	}

	code, body := getPage(t, app, owner, canonical)
	if code != http.StatusOK {
		t.Fatalf("canonical reprocessing GET: %d %s", code, body)
	}
	for _, name := range []string{"ore_yield", "scrap_yield", "fee", "ores", "gas", "ice", "unrefined", "moon"} {
		if !strings.Contains(body, fmt.Sprintf(`name="%s"`, name)) {
			t.Fatalf("canonical reprocessing page missing form field %q", name)
		}
	}
	for _, label := range []string{"Ores as minerals", "Compressed gas as decompressed gas", "Ice as products", "Unrefined reactions as products", "Moon ores as products"} {
		if !strings.Contains(step3Text(body), label) {
			t.Fatalf("reprocessing page missing switch label %q", label)
		}
	}
	code, aliasBody := getPage(t, app, owner, alias)
	if code != http.StatusOK || !strings.Contains(aliasBody, `name="unrefined"`) {
		t.Fatalf("old reprocessing alias GET: %d", code)
	}

	allOn := map[string]bool{"ores": true, "gas": true, "ice": true, "unrefined": true, "moon": true}
	code, body = postForm(t, app, owner, canonical, step7SettingsForm(.9, .55, .05, allOn))
	if code != http.StatusSeeOther {
		t.Fatalf("save all reprocessing settings: %d %s", code, body)
	}
	code, body = getPage(t, app, owner, canonical)
	if code != http.StatusOK {
		t.Fatalf("reload reprocessing: %d", code)
	}
	for _, want := range []string{`value="90"`, `value="55"`, `value="5"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("saved reprocessing page missing %s", want)
		}
	}
	for _, name := range []string{"ores", "gas", "ice", "unrefined", "moon"} {
		if !step7CheckboxChecked(t, body, name) {
			t.Fatalf("switch %s was not checked", name)
		}
	}

	// The old alias saves too; unchecked switches are independent and off.
	onlyGasMoon := map[string]bool{"gas": true, "moon": true}
	code, body = postForm(t, app, owner, alias, step7SettingsForm(.7, .6, .025, onlyGasMoon))
	if code != http.StatusSeeOther {
		t.Fatalf("alias save reprocessing: %d %s", code, body)
	}
	settings, err := (pipeline.Store{Pool: app.pool}).ReprocessingSettings(context.Background(), ownerID)
	if err != nil {
		t.Fatal(err)
	}
	if settings.OreYield != .7 || settings.ScrapYield != .6 || settings.FeeFraction != .025 ||
		settings.Ores || !settings.CompressedGas || settings.Ice || settings.UnrefinedReactions || !settings.MoonOres {
		t.Fatalf("stored settings = %+v", settings)
	}
	code, body = getPage(t, app, owner, canonical)
	if code != http.StatusOK || !step7CheckboxChecked(t, body, "gas") || !step7CheckboxChecked(t, body, "moon") {
		t.Fatalf("reload independent switches: %d", code)
	}
	for _, name := range []string{"ores", "ice", "unrefined"} {
		if step7CheckboxChecked(t, body, name) {
			t.Fatalf("switch %s unexpectedly checked", name)
		}
	}

	// Invalid percentages are rejected without changing stored settings.
	badForm := step7SettingsForm(.1, .2, .03, allOn)
	badForm.Set("fee", "NaN")
	if code, body := postForm(t, app, owner, canonical, badForm); code != http.StatusBadRequest ||
		!strings.Contains(body, "Enter percentages") {
		t.Fatalf("invalid fee: %d %s", code, body)
	}
	badForm = step7SettingsForm(.1, .2, .03, allOn)
	badForm.Set("ore_yield", "101")
	if code, _ := postForm(t, app, owner, alias, badForm); code != http.StatusBadRequest {
		t.Fatalf("alias invalid ore yield: %d", code)
	}
	settings, err = (pipeline.Store{Pool: app.pool}).ReprocessingSettings(context.Background(), ownerID)
	if err != nil || settings.OreYield != .7 || settings.ScrapYield != .6 || settings.FeeFraction != .025 {
		t.Fatalf("invalid save changed settings: %+v %v", settings, err)
	}

	// Other accounts keep their own defaults and saves.
	code, body = getPage(t, app, other, canonical)
	if code != http.StatusOK || !strings.Contains(body, `value="50"`) || step7CheckboxChecked(t, body, "ores") {
		t.Fatalf("other default settings page: %d", code)
	}
	code, body = postForm(t, app, other, canonical, step7SettingsForm(.25, .25, .01, map[string]bool{"ice": true}))
	if code != http.StatusSeeOther {
		t.Fatalf("other save settings: %d %s", code, body)
	}
	settings, err = (pipeline.Store{Pool: app.pool}).ReprocessingSettings(context.Background(), ownerID)
	if err != nil || settings.OreYield != .7 || !settings.MoonOres || settings.Ice {
		t.Fatalf("other save changed owner settings: %+v %v", settings, err)
	}
	otherSettings, err := (pipeline.Store{Pool: app.pool}).ReprocessingSettings(context.Background(), otherID)
	if err != nil || otherSettings.OreYield != .25 || !otherSettings.Ice || otherSettings.Ores {
		t.Fatalf("other settings = %+v %v", otherSettings, err)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("reprocessing pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep7UnrefinedReactionPageAndRouteChoices(t *testing.T) {
	app, transport, ownerID, otherID := step7NewApp(t)
	owner := sessionCookie(t, app, ownerID, 0, "")
	other := sessionCookie(t, app, otherID, 0, "")
	store := pipeline.Store{Pool: app.pool}
	ctx := context.Background()
	canonical, alias := "/industry/unrefined-reactions/", "/industry/pipelines/reactions/"

	for _, path := range []string{canonical, alias} {
		if code, body, _ := doReq(t, app, http.MethodGet, path, nil); code != http.StatusSeeOther ||
			strings.Contains(body, "Neo Mercurite") {
			t.Fatalf("signed-out GET %s: status %d", path, code)
		}
	}
	if code, _, _ := doReq(t, app, http.MethodPost, canonical, step7RouteForm(t, app, map[int64]bool{16667: true})); code != http.StatusSeeOther {
		t.Fatalf("signed-out route POST status = %d", code)
	}
	if saved, err := store.ReactionChoices(ctx, ownerID); err != nil || len(saved) != 0 {
		t.Fatalf("signed-out route POST stored choices: %+v %v", saved, err)
	}

	step7SaveSettings(t, app, owner, 0.5, 0.55, 0.05, nil)
	// A stale stored preference remains readable but flagged; both radios stay selectable.
	if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_reaction_routes(user_id,product_type_id,normal_formula_id,raw_formula_id,use_raw)
		VALUES($1,16667,46176,99999,true) ON CONFLICT(user_id,product_type_id) DO UPDATE SET
		normal_formula_id=EXCLUDED.normal_formula_id,raw_formula_id=EXCLUDED.raw_formula_id,use_raw=EXCLUDED.use_raw`, ownerID); err != nil {
		t.Fatal(err)
	}
	// A missing input estimate and a missing adjusted fee price make only the affected side unavailable.
	if _, err := app.pool.Exec(ctx, `UPDATE market_item_prices SET mark=0 WHERE region_id=10000002 AND type_id=16649`); err != nil {
		t.Fatal(err)
	}
	if _, err := app.pool.Exec(ctx, `UPDATE guide_prices SET adjusted_price=0 WHERE type_id=16665`); err != nil {
		t.Fatal(err)
	}

	code, body := getPage(t, app, owner, canonical)
	if code != http.StatusOK {
		t.Fatalf("canonical unrefined page: %d %s", code, body)
	}
	if got := strings.Count(body, `name="product"`); got != 17 {
		t.Fatalf("reaction rows = %d, want 17", got)
	}
	text := step3Text(body)
	for _, want := range []string{
		"Neo Mercurite", "Unrefined Neo Mercurite",
		"Fluxed Condensates", "Unrefined Fluxed Condensates",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("unrefined page missing %q", want)
		}
	}
	code, aliasBody := getPage(t, app, owner, alias)
	if code != http.StatusOK || strings.Count(aliasBody, `name="product"`) != 17 {
		t.Fatalf("old unrefined alias GET: %d rows=%d", code, strings.Count(aliasBody, `name="product"`))
	}

	neoRow := step7RouteRow(t, body, 16667)
	neoRowText := step3Text(neoRow)
	for _, want := range []string{
		"Neo Mercurite", "Unrefined Neo Mercurite",
		"Formula #46176 · one run", "Formula #46199 · one run",
	} {
		if !strings.Contains(neoRowText, want) {
			t.Fatalf("chooser row missing unaffected detail %q: %q", want, neoRowText)
		}
	}
	if !strings.Contains(neoRow, "Saved route changed: choose again.") {
		t.Fatalf("stale saved route not flagged in row: %s", neoRow)
	}
	for _, side := range []string{"normal", "raw"} {
		tag := step7RadioTag(t, neoRow, "route_16667", side)
		if strings.Contains(tag, "disabled") {
			t.Fatalf("stale Neo radio %s = %s", side, tag)
		}
		if strings.Contains(tag, "checked") {
			t.Fatalf("stale saved route silently reselected %s: %s", side, neoRow)
		}
	}
	// Rendering the stale preference must not rewrite the stored intent either.
	staleStored, err := store.ReactionChoices(ctx, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	if stale := step7ChoiceMap(staleStored)[16667]; stale.NormalFormula != 46176 || stale.RawFormula != 99999 || !stale.UseRaw {
		t.Fatalf("stale page rewrote stored route: %+v", stale)
	}

	unavailableNormalRow := step7RouteRow(t, body, 16662)
	if !strings.Contains(step3Text(unavailableNormalRow), "Unavailable") {
		t.Fatalf("missing input estimate not shown unavailable: %s", unavailableNormalRow)
	}
	for _, side := range []string{"normal", "raw"} {
		if tag := step7RadioTag(t, unavailableNormalRow, "route_16662", side); strings.Contains(tag, "disabled") {
			t.Fatalf("unavailable normal row radio disabled: %s", tag)
		}
	}
	unavailableRawRow := step7RouteRow(t, body, 16665)
	if !strings.Contains(step3Text(unavailableRawRow), "Unavailable") {
		t.Fatalf("missing adjusted price not shown unavailable: %s", unavailableRawRow)
	}
	for _, side := range []string{"normal", "raw"} {
		if tag := step7RadioTag(t, unavailableRawRow, "route_16665", side); strings.Contains(tag, "disabled") {
			t.Fatalf("unavailable raw row radio disabled: %s", tag)
		}
	}

	// Save the complete catalog atomically, including choices whose profit is unavailable.
	form := step7RouteForm(t, app, map[int64]bool{16667: true, 17769: true, 16665: true})
	code, body = postForm(t, app, owner, canonical, form)
	if code != http.StatusSeeOther {
		t.Fatalf("save complete reaction choices: %d %s", code, body)
	}
	saved, err := store.ReactionChoices(ctx, ownerID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved) != 17 {
		t.Fatalf("saved reaction choices = %d, want 17", len(saved))
	}
	byProduct := step7ChoiceMap(saved)
	if choice := byProduct[16667]; !choice.UseRaw || choice.NormalFormula != 46176 || choice.RawFormula != 46199 {
		t.Fatalf("saved Neo choice = %+v", choice)
	}
	if choice := byProduct[17769]; !choice.UseRaw || choice.NormalFormula != 46173 || choice.RawFormula != 46201 {
		t.Fatalf("saved Fluxed choice = %+v", choice)
	}
	if choice := byProduct[16665]; !choice.UseRaw || choice.NormalFormula != 46174 || choice.RawFormula != 46191 {
		t.Fatalf("saved unavailable raw choice = %+v", choice)
	}
	for _, pair := range step7Pairs(t, app) {
		choice, ok := byProduct[pair.ProductID]
		if !ok {
			t.Fatalf("missing saved choice for %d", pair.ProductID)
		}
		wantRaw := pair.ProductID == 16667 || pair.ProductID == 17769 || pair.ProductID == 16665
		if choice.NormalFormula != pair.NormalFormula || choice.RawFormula != pair.RawFormula || choice.UseRaw != wantRaw {
			t.Fatalf("saved choice for %d = %+v, want raw=%v", pair.ProductID, choice, wantRaw)
		}
	}

	code, body = getPage(t, app, owner, canonical)
	if code != http.StatusOK {
		t.Fatalf("reload saved reaction choices: %d", code)
	}
	if strings.Contains(body, "Saved route changed: choose again.") {
		t.Fatal("stale flag remained after saving current choices")
	}
	neoRow = step7RouteRow(t, body, 16667)
	if !strings.Contains(step7RadioTag(t, neoRow, "route_16667", "raw"), "checked") {
		t.Fatalf("Neo raw choice not checked after reload: %s", neoRow)
	}
	unavailableRawRow = step7RouteRow(t, body, 16665)
	if !strings.Contains(step3Text(unavailableRawRow), "Unavailable") ||
		!strings.Contains(step7RadioTag(t, unavailableRawRow, "route_16665", "raw"), "checked") {
		t.Fatalf("unavailable raw choice did not stay selectable/saved: %s", unavailableRawRow)
	}
	unavailableNormalRow = step7RouteRow(t, body, 16662)
	if !strings.Contains(step7RadioTag(t, unavailableNormalRow, "route_16662", "normal"), "checked") {
		t.Fatalf("unavailable normal choice not saved: %s", unavailableNormalRow)
	}

	// A tampered or incomplete catalog is rejected atomically without partial writes.
	pairs := step7Pairs(t, app)
	last := pairs[len(pairs)-1]
	bad := step7CloneForm(form)
	for index, product := range bad["product"] {
		if product == fmt.Sprint(last.ProductID) {
			bad["raw"][index] = "99999"
		}
	}
	if code, _ := postForm(t, app, owner, canonical, bad); code != http.StatusBadRequest {
		t.Fatalf("tampered reaction choice status = %d, want 400", code)
	}
	afterBad, err := store.ReactionChoices(ctx, ownerID)
	if err != nil || !reflect.DeepEqual(saved, afterBad) {
		t.Fatalf("tampered batch changed routes: %+v %v", afterBad, err)
	}
	incomplete := step7CloneForm(form)
	index := -1
	for i, product := range form["product"] {
		if product == fmt.Sprint(last.ProductID) {
			index = i
			break
		}
	}
	if index < 0 {
		t.Fatalf("form missing last product %d", last.ProductID)
	}
	for _, key := range []string{"product", "normal", "raw"} {
		incomplete[key] = append(incomplete[key][:index], incomplete[key][index+1:]...)
	}
	incomplete.Del(fmt.Sprintf("route_%d", last.ProductID))
	if code, _ := postForm(t, app, owner, canonical, incomplete); code != http.StatusBadRequest {
		t.Fatalf("incomplete reaction choice status = %d, want 400", code)
	}
	afterIncomplete, err := store.ReactionChoices(ctx, ownerID)
	if err != nil || !reflect.DeepEqual(saved, afterIncomplete) {
		t.Fatalf("incomplete batch changed routes: %+v %v", afterIncomplete, err)
	}

	// Account isolation: other users see defaults and cannot change the owner's routes.
	if otherSaved, err := store.ReactionChoices(ctx, otherID); err != nil || len(otherSaved) != 0 {
		t.Fatalf("foreign account has routes: %+v %v", otherSaved, err)
	}
	code, otherBody := getPage(t, app, other, canonical)
	if code != http.StatusOK || strings.Contains(otherBody, "Saved route changed: choose again.") {
		t.Fatalf("other account route page: %d", code)
	}
	otherNeo := step7RouteRow(t, otherBody, 16667)
	if !strings.Contains(step7RadioTag(t, otherNeo, "route_16667", "normal"), "checked") ||
		strings.Contains(step7RadioTag(t, otherNeo, "route_16667", "raw"), "checked") {
		t.Fatalf("other account inherited owner's Neo choice: %s", otherNeo)
	}
	code, body = postForm(t, app, other, canonical, step7RouteForm(t, app, map[int64]bool{17769: true}))
	if code != http.StatusSeeOther {
		t.Fatalf("other account save routes: %d %s", code, body)
	}
	ownerStill, err := store.ReactionChoices(ctx, ownerID)
	if err != nil || !reflect.DeepEqual(saved, ownerStill) {
		t.Fatalf("other account save changed owner routes: %+v %v", ownerStill, err)
	}
	otherSaved, err := store.ReactionChoices(ctx, otherID)
	if err != nil || len(otherSaved) != 17 {
		t.Fatalf("other account routes = %d %+v %v", len(otherSaved), otherSaved, err)
	}
	if choice := step7ChoiceMap(otherSaved)[16667]; choice.UseRaw {
		t.Fatalf("other account unexpectedly raw for Neo: %+v", choice)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("reaction route pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep7UnrefinedReactionValuationHTTP(t *testing.T) {
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	if _, err := app.pool.Exec(context.Background(), step7FeeSDE); err != nil {
		t.Fatalf("seed Step 7 fee fixture: %v", err)
	}
	user, err := q.CreateUser(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cookie := sessionCookie(t, app, user.ID, 0, "")
	ctx := context.Background()
	step7SaveSettings(t, app, cookie, 0.5, 0.5, 0.05, nil)

	canonical := "/industry/unrefined-reactions/"
	code, body := getPage(t, app, cookie, canonical)
	if code != http.StatusOK {
		t.Fatalf("fee fixture reaction page: %d %s", code, body)
	}
	row := step7RouteRow(t, body, 94103)
	if got := step7RadioProfit(t, row, "route_94103", "normal"); got != "30.00%" {
		t.Fatalf("normal radio profit = %q, want 30.00%%", got)
	}
	if got := step7RadioProfit(t, row, "route_94103", "raw"); got != "25.00%" {
		t.Fatalf("raw radio profit = %q, want 25.00%%", got)
	}
	rowText := step3Text(row)
	for _, want := range []string{"50.00 ISK", "250.00 ISK"} {
		if !strings.Contains(rowText, want) {
			t.Fatalf("fee row missing %q in %q", want, rowText)
		}
	}
	for _, side := range []string{"normal", "raw"} {
		if tag := step7RadioTag(t, row, "route_94103", side); strings.Contains(tag, "disabled") {
			t.Fatalf("fee row radio %s disabled: %s", side, tag)
		}
	}

	// Changing Jita sell/buy quotes alone must not move the Mark-based result.
	if _, err := app.pool.Exec(ctx, `UPDATE market_station_stats SET best_sell=1234567,best_buy=2
		WHERE location_id=60003760 AND type_id IN (94103,94105)`); err != nil {
		t.Fatal(err)
	}
	code, afterSell := getPage(t, app, cookie, canonical)
	if code != http.StatusOK {
		t.Fatalf("reaction page after Jita sell change: %d", code)
	}
	rowAfterSell := step7RouteRow(t, afterSell, 94103)
	if rowAfterSell != row {
		t.Fatalf("Jita sell/buy change altered Mark comparison:\nbefore=%s\nafter=%s", row, rowAfterSell)
	}

	// Missing required Mark input -> unavailable, but both choices remain selectable.
	if _, err := app.pool.Exec(ctx, `UPDATE market_item_prices SET mark=0 WHERE region_id=10000002 AND type_id=94105`); err != nil {
		t.Fatal(err)
	}
	code, missingInput := getPage(t, app, cookie, canonical)
	if code != http.StatusOK {
		t.Fatalf("reaction page missing input: %d", code)
	}
	missingInputRow := step7RouteRow(t, missingInput, 94103)
	for _, side := range []string{"normal", "raw"} {
		if got := step7RadioProfit(t, missingInputRow, "route_94103", side); got != "Unavailable" {
			t.Fatalf("missing input %s radio profit = %q, want Unavailable", side, got)
		}
		if tag := step7RadioTag(t, missingInputRow, "route_94103", side); strings.Contains(tag, "disabled") {
			t.Fatalf("missing input radio %s disabled: %s", side, tag)
		}
	}
	if _, err := app.pool.Exec(ctx, `UPDATE market_item_prices SET mark=1000 WHERE region_id=10000002 AND type_id=94105`); err != nil {
		t.Fatal(err)
	}

	// Fee needs adjusted prices; missing adjusted makes only the raw side unavailable.
	if _, err := app.pool.Exec(ctx, `UPDATE guide_prices SET adjusted_price=0 WHERE type_id=94103`); err != nil {
		t.Fatal(err)
	}
	code, missingAdjusted := getPage(t, app, cookie, canonical)
	if code != http.StatusOK {
		t.Fatalf("reaction page missing adjusted: %d", code)
	}
	missingAdjustedRow := step7RouteRow(t, missingAdjusted, 94103)
	if got := step7RadioProfit(t, missingAdjustedRow, "route_94103", "normal"); got != "30.00%" {
		t.Fatalf("missing adjusted normal radio profit = %q, want 30.00%%", got)
	}
	if got := step7RadioProfit(t, missingAdjustedRow, "route_94103", "raw"); got != "Unavailable" {
		t.Fatalf("missing adjusted raw radio profit = %q, want Unavailable", got)
	}
	for _, side := range []string{"normal", "raw"} {
		if tag := step7RadioTag(t, missingAdjustedRow, "route_94103", side); strings.Contains(tag, "disabled") {
			t.Fatalf("missing adjusted radio %s disabled: %s", side, tag)
		}
	}
	if code, body := postForm(t, app, cookie, canonical, step7RouteForm(t, app, map[int64]bool{94103: true})); code != http.StatusSeeOther {
		t.Fatalf("save route with unavailable profit: %d %s", code, body)
	}
	saved, err := (pipeline.Store{Pool: app.pool}).ReactionChoices(ctx, user.ID)
	if err != nil || len(saved) != 1 || !saved[0].UseRaw || saved[0].ProductID != 94103 {
		t.Fatalf("saved route despite unavailable profit = %+v %v", saved, err)
	}

	// Fractional scrap efficiency is rounded after multiplying the whole
	// portion: 200 * 90.6% = 181, not a per-unit rounded value.
	if _, err := app.pool.Exec(ctx, `UPDATE guide_prices SET adjusted_price=10 WHERE type_id=94103`); err != nil {
		t.Fatal(err)
	}
	step7SaveSettings(t, app, cookie, 0.5, 0.906, 0.05, nil)
	code, highYield := getPage(t, app, cookie, canonical)
	if code != http.StatusOK {
		t.Fatalf("reaction page 90.6%% yield: %d", code)
	}
	code, settingsPage := getPage(t, app, cookie, "/industry/reprocessing/")
	if code != http.StatusOK || !strings.Contains(settingsPage, `value="90.6"`) {
		t.Fatalf("90.6%% scrap yield did not round-trip in reprocessing settings: %d", code)
	}
	highYieldRow := step7RouteRow(t, highYield, 94103)
	if got := step7RadioProfit(t, highYieldRow, "route_94103", "normal"); got != "30.00%" {
		t.Fatalf("90.6%% normal radio profit = %q, want 30.00%%", got)
	}
	if got := step7RadioProfit(t, highYieldRow, "route_94103", "raw"); got != "126.25%" {
		t.Fatalf("90.6%% raw radio profit = %q, want 126.25%%", got)
	}
	highYieldText := step3Text(highYieldRow)
	for _, want := range []string{"90.50 ISK", "1,262.50 ISK"} {
		if !strings.Contains(highYieldText, want) {
			t.Fatalf("90.6%% yield row missing %q in %q", want, highYieldText)
		}
	}

	// Zero fee needs no adjusted quotes at all.
	if _, err := app.pool.Exec(ctx, `UPDATE guide_prices SET adjusted_price=0 WHERE type_id=94103`); err != nil {
		t.Fatal(err)
	}
	step7SaveSettings(t, app, cookie, 0.5, 0.5, 0, nil)
	code, zeroFee := getPage(t, app, cookie, canonical)
	if code != http.StatusOK {
		t.Fatalf("reaction page zero fee: %d", code)
	}
	zeroFeeRow := step7RouteRow(t, zeroFee, 94103)
	for _, side := range []string{"normal", "raw"} {
		if got := step7RadioProfit(t, zeroFeeRow, "route_94103", side); got != "30.00%" {
			t.Fatalf("zero fee %s radio profit = %q, want 30.00%%", side, got)
		}
	}
	zeroFeeText := step3Text(zeroFeeRow)
	if strings.Contains(zeroFeeText, "Unavailable") || strings.Contains(zeroFeeText, "25.00%") {
		t.Fatalf("zero fee row = %q", zeroFeeText)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("reaction valuation pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep7RootUnrefinedRouteAndProgress(t *testing.T) {
	app, transport, ownerID, otherID, cookie := step7SetupRouted(t)
	otherCookie := sessionCookie(t, app, otherID, 0, "")
	jobID := step6CreateJob(t, app, cookie, ownerID, 1, "Step7 root Neo", pipeline.Target{
		ProductID: 16667, RecipeKind: "reaction", RecipeID: 46176, RunsPerLine: 1, Lines: 1,
	})
	_, jobs := step3State(t, app, ownerID)
	targetID := step3Job(t, jobs, jobID).Targets[0].ID
	layout := step7Layout(t, app, ownerID, jobID)
	if len(layout.Steps) != 1 || len(layout.Lines) != 1 {
		t.Fatalf("root layout steps=%d lines=%d, want 1/1: %+v %+v", len(layout.Steps), len(layout.Lines), layout.Steps, layout.Lines)
	}
	step := step7RequireStep(t, layout, 16667, true)
	if step.RecipeID != 46199 || step.TargetID != targetID || step.Kind != "reaction" ||
		step.Runs != 5 || step.Need != 200 || step.Output != 200 || step.Surplus != 0 || step.Seconds != 108000 {
		t.Fatalf("root unrefined step = %+v", step)
	}
	step7CheckNeoUnrefined(t, step.Unrefined, 0.55, 5, 5, 200, 475)
	line := layout.Lines[0]
	if line.ProductID != 16667 || line.TargetID != targetID || line.Runs != 5 || line.Output != 200 || line.Seconds != 108000 {
		t.Fatalf("root unrefined line = %+v", line)
	}
	if row := step7Requirement(layout, 16667); row == nil ||
		row.Final != 200 || row.Intermediate != 0 || row.Runs != 5 || row.Produced != 200 {
		t.Fatalf("root requirement = %+v", row)
	}
	step7WantInputs(t, step7InputEdges(t, layout, step.Key), map[int64]int64{
		16646: 500, 16644: 500, 4247: 25,
	})
	for _, lost := range []int64{16651, 29661} {
		if row := step7Requirement(layout, lost); row != nil {
			t.Fatalf("normal-only/recovered type %d leaked into requirements: %+v", lost, row)
		}
	}
	if row := step7Requirement(layout, 16646); row == nil || row.Intermediate != 500 || row.Runs != 0 || row.Produced != 0 {
		t.Fatalf("Mercury requirement was netted or produced: %+v", row)
	}

	plan := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	lines := step3Lines(t, plan)
	if len(lines) != 1 {
		t.Fatalf("Plan rendered %d lines, want one unrefined step", len(lines))
	}
	planRow := step7CheckUnrefinedPlanRow(t, plan, step.Key, "Unrefined Neo Mercurite",
		"Unrefined input 5 × Unrefined Neo Mercurite",
		"Projected output 200 Neo Mercurite at 55% scrap efficiency",
		"Recoveries 475 × Mercury",
	)
	step7RejectFormulaIDs(t, planRow, "root Plan row", "46176", "46199")
	breakdown := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID))
	breakdownCard := step7CheckUnrefinedBreakdownCard(t, breakdown, step.Key, "Unrefined Neo Mercurite",
		"5 runs · 200 Neo Mercurite made", "Recipe reaction", "Unrefined route",
		"Unrefined input 5 × Unrefined Neo Mercurite",
		"Projected output 200 Neo Mercurite at 55% scrap efficiency",
		"Recoveries 475 × Mercury",
	)
	step7RejectFormulaIDs(t, breakdownCard, "root Breakdown card", "46176", "46199")
	purchase := step7PurchaseText(t, step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", jobID)))
	for _, want := range []string{"Mercury 500", "Platinum 500", "Helium Fuel Block 25"} {
		if !strings.Contains(purchase, want) {
			t.Fatalf("Purchase missing raw formula input %q in %q", want, purchase)
		}
	}
	for _, unwanted := range []string{"Neodymium", "Neo Mercurite"} {
		if strings.Contains(purchase, unwanted) {
			t.Fatalf("Purchase unexpectedly contains %q in %q", unwanted, purchase)
		}
	}

	// One manual mark owns the single logical step; the conversion is not a second step.
	form := maps.Clone(lines[0].Values)
	form.Set("line_action", "finish")
	step3Send(t, app, cookie, form, http.StatusSeeOther)
	plan = step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	if got := step3Lines(t, plan)[0].Status; got != "finished" {
		t.Fatalf("unrefined step status = %q", got)
	}
	step3Progress(t, plan, 1, 1, 100, 0)

	path := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID)
	if code, body, _ := doReq(t, app, http.MethodGet, path, nil); code != http.StatusSeeOther ||
		strings.Contains(body, "Step7 root Neo") {
		t.Fatalf("signed-out root plan: status %d", code)
	}
	if code, body := getPage(t, app, otherCookie, path); code != http.StatusNotFound ||
		strings.Contains(body, "Step7 root Neo") {
		t.Fatalf("foreign root plan: status %d", code)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("root unrefined pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep7LegacyUnrefinedMarksOnNormalRouteHTTP(t *testing.T) {
	app, transport, ownerID, _, cookie := step7SetupRouted(t)
	jobID := step6CreateJob(t, app, cookie, ownerID, 1, "Step7 T2s legacy unrefined marks", pipeline.Target{
		ProductID: 17769, RecipeKind: "reaction", RecipeID: 46173, RunsPerLine: 1, Lines: 1,
	})
	rawLayout := step7Layout(t, app, ownerID, jobID)
	rawStep := step7RequireStep(t, rawLayout, 17769, true)
	if rawStep.RecipeID != 46201 || rawStep.Unrefined == nil || rawStep.Unrefined.ScrapYield != 0.55 {
		t.Fatalf("raw layout step = %+v unrefined=%+v", rawStep, rawStep.Unrefined)
	}
	rawLines := pipeline.StepProgressLines(rawLayout.Lines)
	if len(rawLines) != 1 || rawLines[0].StepKey != rawStep.Key || rawLines[0].LineKey != "step" ||
		!strings.Contains(rawLines[0].Signature, ";route=unrefined:reaction:46201;yield=0.55") ||
		strings.Contains(rawLines[0].Signature, "runs_total") {
		t.Fatalf("raw step line = %+v", rawLines)
	}
	rawLine := rawLines[0]

	type legacyRow struct {
		signature                  string
		started, finished, updated time.Time
	}
	t0 := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	legacyRows := []legacyRow{
		{signature: rawLine.Signature + ";runs_total=1448", started: t0, finished: t0.Add(30 * time.Minute), updated: t0.Add(30 * time.Minute)},
		{signature: rawLine.Signature + ";runs_total=1626", started: t1, finished: t1.Add(30 * time.Minute), updated: t1.Add(30 * time.Minute)},
	}
	ctx := context.Background()
	for _, legacy := range legacyRows {
		if _, err := app.pool.Exec(ctx, `INSERT INTO pipeline_line_progress
			(job_id,step_key,line_key,definition_signature,status,note,started_at,finished_at,updated_at)
			VALUES($1,$2,'step',$3,'finished','legacy unrefined mark',$4,$5,$6)`,
			jobID, rawLine.StepKey, legacy.signature, legacy.started, legacy.finished, legacy.updated); err != nil {
			t.Fatalf("seed legacy unrefined mark %q: %v", legacy.signature, err)
		}
	}
	wantNoReview := func(label, body string) {
		t.Helper()
		for _, absent := range []string{"Marks needing review", "Progress marks needing review", `class="pipeline-review"`} {
			if strings.Contains(body, absent) {
				t.Fatalf("%s: obsolete mark review is permanently absent; found %q", label, absent)
			}
		}
	}
	wantLegacyPreserved := func(label string) {
		t.Helper()
		marks := readPipelineProgress(t, app, ownerID)[jobID]
		if len(marks) != 2 {
			t.Fatalf("%s: progress rows = %d, want 2: %+v", label, len(marks), marks)
		}
		for _, legacy := range legacyRows {
			mark, ok := findProgress(marks, rawLine.StepKey, "step", legacy.signature)
			if !ok || mark.Status != "finished" || mark.Note != "legacy unrefined mark" ||
				mark.StartedAt == nil || !mark.StartedAt.Equal(legacy.started) ||
				mark.FinishedAt == nil || !mark.FinishedAt.Equal(legacy.finished) ||
				!mark.UpdatedAt.Equal(legacy.updated) {
				t.Fatalf("%s: legacy mark %q changed: %+v ok=%v", label, legacy.signature, mark, ok)
			}
		}
	}

	stable := step7CaptureJob(t, app, ownerID, jobID)
	code, body := postForm(t, app, cookie, "/industry/unrefined-reactions/", step7RouteForm(t, app, nil))
	if code != http.StatusSeeOther {
		t.Fatalf("switch to normal route: status %d body %s", code, body)
	}
	step7RequireJobUnchanged(t, app, ownerID, stable)
	normalLayout := step7Layout(t, app, ownerID, jobID)
	normalStep := step7RequireStep(t, normalLayout, 17769, true)
	if normalStep.RecipeID != 46173 || normalStep.Unrefined != nil {
		t.Fatalf("normal layout step = %+v unrefined=%+v", normalStep, normalStep.Unrefined)
	}
	normalLines := pipeline.StepProgressLines(normalLayout.Lines)
	if len(normalLines) != 1 || normalLines[0].StepKey != rawLine.StepKey || normalLines[0].Signature == rawLine.Signature {
		t.Fatalf("normal step line = %+v, raw = %+v", normalLines, rawLine)
	}
	normalLine := normalLines[0]
	for _, legacy := range legacyRows {
		if pipeline.StepSignatureMatches(normalLine.Signature, legacy.signature) {
			t.Fatalf("normal definition matched legacy unrefined mark %q", legacy.signature)
		}
	}
	planPath := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID)
	plan := step4HTTPGet(t, app, cookie, planPath)
	lines := step3Lines(t, plan)
	if len(lines) != 1 || lines[0].Status != "not_started" ||
		lines[0].Values.Get("step_key") != normalLine.StepKey ||
		lines[0].Values.Get("signature") != normalLine.Signature {
		t.Fatalf("normal Plan lines = %+v", lines)
	}
	step3Progress(t, plan, 0, 1, 0, 0)
	wantNoReview("normal route Plan", plan)
	step7RequireJobUnchanged(t, app, ownerID, stable)
	wantLegacyPreserved("normal route Plan")
	if marks := readPipelineProgress(t, app, ownerID)[jobID]; len(marks) != 2 {
		t.Fatalf("normal route wrote progress: %+v", marks)
	}

	// Reverting the same route and 55% yield restores the matching unrefined
	// definition without rewriting or duplicating the legacy rows.
	code, body = postForm(t, app, cookie, "/industry/unrefined-reactions/", step7RouteForm(t, app, map[int64]bool{17769: true}))
	if code != http.StatusSeeOther {
		t.Fatalf("restore raw route: status %d body %s", code, body)
	}
	step7RequireJobUnchanged(t, app, ownerID, stable)
	restoredLayout := step7Layout(t, app, ownerID, jobID)
	restoredStep := step7RequireStep(t, restoredLayout, 17769, true)
	if restoredStep.RecipeID != 46201 || restoredStep.Unrefined == nil || restoredStep.Unrefined.ScrapYield != 0.55 {
		t.Fatalf("restored raw step = %+v unrefined=%+v", restoredStep, restoredStep.Unrefined)
	}
	restoredLines := pipeline.StepProgressLines(restoredLayout.Lines)
	if len(restoredLines) != 1 || restoredLines[0].Signature != rawLine.Signature {
		t.Fatalf("restored raw line = %+v, want %+v", restoredLines, rawLine)
	}
	restoredPlan := step4HTTPGet(t, app, cookie, planPath)
	restoredPlanLines := step3Lines(t, restoredPlan)
	if len(restoredPlanLines) != 1 || restoredPlanLines[0].Status != "finished" {
		t.Fatalf("restored raw Plan lines = %+v", restoredPlanLines)
	}
	step3Progress(t, restoredPlan, 1, 1, 100, 0)
	wantNoReview("restored raw Plan", restoredPlan)
	wantLegacyPreserved("restored raw Plan")
	step7RequireJobUnchanged(t, app, ownerID, stable)

	code, body = postForm(t, app, cookie, "/industry/unrefined-reactions/", step7RouteForm(t, app, nil))
	if code != http.StatusSeeOther {
		t.Fatalf("switch to normal route again: status %d body %s", code, body)
	}
	step7RequireJobUnchanged(t, app, ownerID, stable)
	normalAgain := step3Lines(t, step4HTTPGet(t, app, cookie, planPath))
	if len(normalAgain) != 1 || normalAgain[0].Status != "not_started" ||
		normalAgain[0].Values.Get("signature") != normalLine.Signature {
		t.Fatalf("normal Plan lines after restore = %+v", normalAgain)
	}
	wantNoReview("normal route Plan after restore", step4HTTPGet(t, app, cookie, planPath))
	wantLegacyPreserved("normal route Plan after restore")
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("legacy unrefined pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep7IntermediateMakeBuyPurchaseAndBoundaries(t *testing.T) {
	app, transport, ownerID, otherID, cookie := step7SetupRouted(t)
	otherCookie := sessionCookie(t, app, otherID, 0, "")
	parentID := step6CreateJob(t, app, cookie, ownerID, 1, "Step7 parent 200", pipeline.Target{
		ProductID: 93001, RecipeKind: "blueprint", RecipeID: 93002, RunsPerLine: 1, Lines: 1,
	})
	_, jobs := step3State(t, app, ownerID)
	parentTargetID := step3Job(t, jobs, parentID).Targets[0].ID

	// Before Make, Neo is bought at its normal product.
	before := step7Layout(t, app, ownerID, parentID)
	if len(before.Steps) != 1 || before.Steps[0].ProductID != 93001 {
		t.Fatalf("buy fallback layout = %+v", before.Steps)
	}
	fallbackEdge := step7Edge(t, before, before.Steps[0].Key, 16667)
	if fallbackEdge.ProducerKey != "" || fallbackEdge.Quantity != 200 {
		t.Fatalf("buy fallback edge = %+v", fallbackEdge)
	}
	buyPurchase := step7PurchaseText(t, step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", parentID)))
	if !strings.Contains(buyPurchase, "Neo Mercurite 200") {
		t.Fatalf("buy fallback Purchase = %q", buyPurchase)
	}

	step7SetProductRouteHTTP(t, app, cookie, parentID, 16667, "make")
	layout := step7Layout(t, app, ownerID, parentID)
	if len(layout.Steps) != 2 || len(layout.Lines) != 2 {
		t.Fatalf("parent make layout steps=%d lines=%d, want 2/2: %+v", len(layout.Steps), len(layout.Lines), layout.Steps)
	}
	parentStep := step7RequireStep(t, layout, 93001, true)
	neoStep := step7RequireStep(t, layout, 16667, false)
	if neoStep.RecipeID != 46199 || neoStep.Kind != "reaction" || neoStep.Runs != 5 ||
		neoStep.Need != 200 || neoStep.Output != 200 || neoStep.Surplus != 0 || neoStep.Seconds != 108000 ||
		!reflect.DeepEqual(neoStep.TargetIDs, []int64{parentTargetID}) {
		t.Fatalf("intermediate unrefined step = %+v", neoStep)
	}
	step7CheckNeoUnrefined(t, neoStep.Unrefined, 0.55, 5, 5, 200, 475)
	parentEdge := step7Edge(t, layout, parentStep.Key, 16667)
	if parentEdge.ProducerKey != neoStep.Key || parentEdge.Quantity != 200 {
		t.Fatalf("parent Neo edge = %+v, producer want %s", parentEdge, neoStep.Key)
	}
	step7WantInputs(t, step7InputEdges(t, layout, neoStep.Key), map[int64]int64{
		16646: 500, 16644: 500, 4247: 25,
	})
	if row := step7Requirement(layout, 16667); row == nil ||
		row.Intermediate != 200 || row.Final != 0 || row.Runs != 5 || row.Produced != 200 {
		t.Fatalf("Neo requirement = %+v", row)
	}
	if row := step7Requirement(layout, 16646); row == nil ||
		row.Intermediate != 500 || row.Final != 0 || row.Runs != 0 || row.Produced != 0 {
		t.Fatalf("Mercury requirement = %+v", row)
	}
	if row := step7Requirement(layout, 16651); row != nil {
		t.Fatalf("normal formula input leaked into raw plan: %+v", row)
	}

	makePurchase := step7PurchaseText(t, step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", parentID)))
	for _, want := range []string{"Mercury 500", "Platinum 500", "Helium Fuel Block 25"} {
		if !strings.Contains(makePurchase, want) {
			t.Fatalf("made Purchase missing %q in %q", want, makePurchase)
		}
	}
	for _, unwanted := range []string{"Neo Mercurite", "Neodymium"} {
		if strings.Contains(makePurchase, unwanted) {
			t.Fatalf("made Purchase unexpectedly contains %q", unwanted)
		}
	}
	breakdown := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", parentID))
	breakdownCard := step7CheckUnrefinedBreakdownCard(t, breakdown, neoStep.Key, "Unrefined Neo Mercurite",
		"5 runs · 200 Neo Mercurite made", "Recipe reaction", "Unrefined route",
		"Unrefined input 5 × Unrefined Neo Mercurite",
		"Projected output 200 Neo Mercurite at 55% scrap efficiency",
		"Recoveries 475 × Mercury",
	)
	step7RejectFormulaIDs(t, breakdownCard, "intermediate Breakdown card", "46176", "46199")
	step7BreakdownCardNamed(t, breakdown, parentStep.Key, "Step7 Parent 200")
	sourceRow := step7SourceRow(t, breakdown, 16667)
	if got := step7SourceName(t, sourceRow, "Breakdown Sources 16667"); got != "Neo Mercurite" {
		t.Fatalf("Breakdown Sources renamed logical product to %q: %s", got, sourceRow)
	}
	if !strings.Contains(sourceRow, `name="recipe" value="reaction:46176"`) {
		t.Fatalf("parent Breakdown Sources did not keep the logical normal formula: %s", sourceRow)
	}

	plan := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", parentID))
	if got := len(step3Lines(t, plan)); got != 2 {
		t.Fatalf("parent Plan lines = %d, want 2", got)
	}
	planRow := step7CheckUnrefinedPlanRow(t, plan, neoStep.Key, "Unrefined Neo Mercurite",
		"Unrefined input 5 × Unrefined Neo Mercurite",
		"Projected output 200 Neo Mercurite at 55% scrap efficiency",
		"Recoveries 475 × Mercury",
	)
	step7RejectFormulaIDs(t, planRow, "intermediate Plan row", "46176", "46199")
	step7PlanRowNamed(t, plan, parentStep.Key, "Step7 Parent 200")
	line := step5FindLine(t, plan, 16667)
	form := maps.Clone(line.Values)
	form.Set("line_action", "finish")
	step3Send(t, app, cookie, form, http.StatusSeeOther)
	plan = step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", parentID))
	if got := step5FindLine(t, plan, 16667).Status; got != "finished" {
		t.Fatalf("unrefined intermediate status = %q", got)
	}
	rootLine := step3LinesForTarget(t, plan, parentTargetID)
	if len(rootLine) != 1 || rootLine[0].Status != "not_started" {
		t.Fatalf("finished unrefined step changed parent mark: %+v", rootLine)
	}
	if !strings.Contains(step3Text(plan), "1 / 2 steps") {
		t.Fatalf("progress missing 1 / 2 steps: %q", step3Text(plan))
	}

	// Buy the intermediate: the unrefined subtree disappears and Purchase shows Neo.
	step7SetProductRouteHTTP(t, app, cookie, parentID, 16667, "buy")
	bought := step7Layout(t, app, ownerID, parentID)
	if len(bought.Steps) != 1 || bought.Steps[0].ProductID != 93001 {
		t.Fatalf("buy layout = %+v", bought.Steps)
	}
	edge := step7Edge(t, bought, bought.Steps[0].Key, 16667)
	if edge.ProducerKey != "" || edge.Quantity != 200 {
		t.Fatalf("buy Neo edge = %+v", edge)
	}
	buyPurchase = step7PurchaseText(t, step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", parentID)))
	if !strings.Contains(buyPurchase, "Neo Mercurite 200") {
		t.Fatalf("bought Purchase = %q", buyPurchase)
	}
	if strings.Contains(buyPurchase, "Mercury") {
		t.Fatalf("bought Purchase kept raw formula inputs: %q", buyPurchase)
	}
	plan = step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", parentID))
	if strings.Contains(plan, "Unrefined route") || len(step3Lines(t, plan)) != 1 {
		t.Fatal("bought intermediate still rendered an unrefined step")
	}
	step7PlanRowNamed(t, plan, parentStep.Key, "Step7 Parent 200")

	// Make again for the 200 -> 5 boundary; a second parent needing 201 -> 6.
	step7SetProductRouteHTTP(t, app, cookie, parentID, 16667, "make")
	if madeAgain := step7Layout(t, app, ownerID, parentID); len(madeAgain.Steps) != 2 {
		t.Fatalf("restored Make layout = %+v", madeAgain.Steps)
	}

	rev, _ := step3State(t, app, ownerID)
	parent201ID := step6CreateJob(t, app, cookie, ownerID, rev, "Step7 parent 201", pipeline.Target{
		ProductID: 93003, RecipeKind: "blueprint", RecipeID: 93004, RunsPerLine: 1, Lines: 1,
	})
	step7SetProductRouteHTTP(t, app, cookie, parent201ID, 16667, "make")
	boundary := step7Layout(t, app, ownerID, parent201ID)
	if len(boundary.Steps) != 2 {
		t.Fatalf("201 boundary steps = %+v", boundary.Steps)
	}
	parent201Step := step7RequireStep(t, boundary, 93003, true)
	neo201 := step7RequireStep(t, boundary, 16667, false)
	if neo201.RecipeID != 46199 || neo201.Runs != 6 || neo201.Need != 201 ||
		neo201.Output != 240 || neo201.Surplus != 39 || neo201.Seconds != 129600 {
		t.Fatalf("201-demand unrefined step = %+v", neo201)
	}
	step7CheckNeoUnrefined(t, neo201.Unrefined, 0.55, 6, 6, 240, 570)
	step7WantInputs(t, step7InputEdges(t, boundary, neo201.Key), map[int64]int64{
		16646: 600, 16644: 600, 4247: 30,
	})
	if row := step7Requirement(boundary, 16646); row == nil ||
		row.Intermediate != 600 || row.Final != 0 || row.Runs != 0 || row.Produced != 0 {
		t.Fatalf("201 Mercury requirement netted by recovered 570: %+v", row)
	}
	if row := step7Requirement(boundary, 16667); row == nil ||
		row.Intermediate != 201 || row.Runs != 6 || row.Produced != 240 {
		t.Fatalf("201 Neo requirement = %+v", row)
	}
	purchase201 := step7PurchaseText(t, step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", parent201ID)))
	if !strings.Contains(purchase201, "Mercury 600") {
		t.Fatalf("201 Purchase missing full unnetted Mercury 600: %q", purchase201)
	}
	plan201 := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", parent201ID))
	plan201Row := step7CheckUnrefinedPlanRow(t, plan201, neo201.Key, "Unrefined Neo Mercurite",
		"Unrefined input 6 × Unrefined Neo Mercurite",
		"Projected output 240 Neo Mercurite at 55% scrap efficiency",
		"Recoveries 570 × Mercury",
	)
	step7RejectFormulaIDs(t, plan201Row, "201 Plan row", "46176", "46199")
	step7PlanRowNamed(t, plan201, parent201Step.Key, "Step7 Parent 201")
	breakdown201 := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", parent201ID))
	breakdown201Card := step7CheckUnrefinedBreakdownCard(t, breakdown201, neo201.Key, "Unrefined Neo Mercurite",
		"6 runs · 240 Neo Mercurite made", "Recipe reaction", "Unrefined route",
		"Batch excess 39", "570 × Mercury",
		"Projected output 240 Neo Mercurite at 55% scrap efficiency",
	)
	step7RejectFormulaIDs(t, breakdown201Card, "201 Breakdown card", "46176", "46199")
	step7BreakdownCardNamed(t, breakdown201, parent201Step.Key, "Step7 Parent 201")

	path := fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", parent201ID)
	if code, body, _ := doReq(t, app, http.MethodGet, path, nil); code != http.StatusSeeOther ||
		strings.Contains(body, "Step7 parent 201") {
		t.Fatalf("signed-out parent plan: status %d", code)
	}
	if code, body := getPage(t, app, otherCookie, path); code != http.StatusNotFound ||
		strings.Contains(body, "Step7 parent 201") {
		t.Fatalf("foreign parent plan: status %d", code)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("intermediate unrefined pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep7SingleOutputAndZeroYieldHTTP(t *testing.T) {
	app, transport, ownerID, _, cookie := step7SetupRouted(t)
	jobID := step6CreateJob(t, app, cookie, ownerID, 1, "Step7 Fluxed root", pipeline.Target{
		ProductID: 17769, RecipeKind: "reaction", RecipeID: 46173, RunsPerLine: 1, Lines: 1,
	})
	layout := step7Layout(t, app, ownerID, jobID)
	if len(layout.Steps) != 1 {
		t.Fatalf("single-output layout steps = %+v", layout.Steps)
	}
	step := step7RequireStep(t, layout, 17769, true)
	if step.RecipeID != 46201 || step.Kind != "reaction" || step.Runs != 5 || step.Need != 200 ||
		step.Output != 200 || step.Surplus != 0 || step.Seconds != 108000 || step.Unrefined == nil {
		t.Fatalf("single-output step = %+v", step)
	}
	wantPair := pipeline.ReactionPair{
		ProductID: 17769, NormalFormula: 46173, NormalOutput: 200,
		RawFormula: 46201, RawProductID: 29659, RawOutput: 1, RawPortionSize: 1,
	}
	batch := step.Unrefined
	if batch.Pair != wantPair || batch.ScrapYield != 0.55 || batch.Runs != 5 || batch.RawQuantity != 5 ||
		batch.Remainder != 0 || batch.Output != 200 || len(batch.Byproducts) != 0 {
		t.Fatalf("single-output batch = %+v, want pair %+v and no byproducts", batch, wantPair)
	}
	step7WantInputs(t, step7InputEdges(t, layout, step.Key), map[int64]int64{
		4312: 25, 16642: 500, 16644: 500,
	})
	for _, lost := range []int64{16651, 16653, 29659} {
		if row := step7Requirement(layout, lost); row != nil {
			t.Fatalf("normal-only/raw type %d leaked into single-output plan: %+v", lost, row)
		}
	}
	plan := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	planRow := step7CheckUnrefinedPlanRow(t, plan, step.Key, "Unrefined Fluxed Condensates",
		"Unrefined input 5 × Unrefined Fluxed Condensates",
		"Projected output 200 Fluxed Condensates at 55% scrap efficiency",
	)
	step7RejectFormulaIDs(t, planRow, "single-output Plan row", "46173", "46201")
	if strings.Contains(step3Text(planRow), "Recoveries") {
		t.Fatalf("single-output Plan row unexpectedly shows recoveries: %q", step3Text(planRow))
	}
	breakdown := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=breakdown", jobID))
	breakdownCard := step7CheckUnrefinedBreakdownCard(t, breakdown, step.Key, "Unrefined Fluxed Condensates",
		"5 runs · 200 Fluxed Condensates made", "Recipe reaction", "Unrefined route",
		"Unrefined input 5 × Unrefined Fluxed Condensates",
		"Projected output 200 Fluxed Condensates at 55% scrap efficiency",
	)
	step7RejectFormulaIDs(t, breakdownCard, "single-output Breakdown card", "46173", "46201")
	if strings.Contains(step3Text(breakdownCard), "Recoveries") {
		t.Fatalf("single-output Breakdown card unexpectedly shows recoveries: %q", step3Text(breakdownCard))
	}

	// Scrap yield is live for existing jobs: global zero fails this job
	// clearly instead of running zero/free, without mutating the job.
	beforeZero := step7CaptureJob(t, app, ownerID, jobID)
	step7SaveSettings(t, app, cookie, 0.5, 0, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, beforeZero)
	layoutErr := step7LayoutError(t, app, ownerID, jobID)
	if !strings.Contains(strings.ToLower(layoutErr.Error()), "yield") {
		t.Fatalf("zero scrap yield error = %v", layoutErr)
	}
	zeroPlan := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	zeroText := step3Text(zeroPlan)
	if !strings.Contains(strings.ToLower(zeroText), "scrap") ||
		!strings.Contains(zeroText, "Reprocessing Settings") ||
		strings.Contains(zeroPlan, `class="pipeline-line"`) {
		t.Fatalf("existing job zero yield Plan did not explain failure: %q", zeroText)
	}
	step7RequireJobUnchanged(t, app, ownerID, beforeZero)

	// Validated HTTP create rejects the live zero yield and leaves the queue untouched.
	rev, beforeJobs := step3State(t, app, ownerID)
	zeroForm := step6Form(rev, 0, "create", "Step7 zero yield", []pipeline.Target{{
		ProductID: 17769, RecipeKind: "reaction", RecipeID: 46173, RunsPerLine: 1, Lines: 1,
	}})
	code, rejected := postForm(t, app, cookie, "/industry/pipelines/", zeroForm)
	if code != http.StatusBadRequest ||
		!strings.Contains(strings.ToLower(step3Text(rejected)), "scrap") ||
		!strings.Contains(step3Text(rejected), "Reprocessing Settings") {
		t.Fatalf("zero scrap HTTP create: status %d body %s", code, rejected)
	}
	if _, afterJobs := step3State(t, app, ownerID); len(afterJobs) != len(beforeJobs) {
		t.Fatalf("rejected zero yield job changed queue: before=%d after=%d", len(beforeJobs), len(afterJobs))
	}
	// An unvalidated legacy/stored row also reads the live zero yield and renders
	// the same actionable diagnostic rather than a zero-run plan.
	zeroJobID, err := (pipeline.Store{Pool: app.pool}).Create(context.Background(), ownerID, rev, pipeline.Definition{
		Name: "Step7 zero stored", Mode: "build_new",
		Targets: []pipeline.Target{{ProductID: 17769, RecipeKind: "reaction", RecipeID: 46173, RunsPerLine: 1, Lines: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	layoutErr = step7LayoutError(t, app, ownerID, zeroJobID)
	if !strings.Contains(strings.ToLower(layoutErr.Error()), "yield") {
		t.Fatalf("zero scrap yield error = %v", layoutErr)
	}
	zeroPage := step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", zeroJobID))
	zeroText = step3Text(zeroPage)
	if !strings.Contains(strings.ToLower(zeroText), "scrap") ||
		!strings.Contains(zeroText, "Reprocessing Settings") ||
		strings.Contains(zeroPage, `class="pipeline-line"`) {
		t.Fatalf("zero yield Plan did not explain failure: %q", zeroText)
	}

	// Restoring a positive yield immediately restores existing and stored jobs.
	beforeRestore := step7CaptureJob(t, app, ownerID, jobID)
	step7SaveSettings(t, app, cookie, 0.5, 0.55, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, beforeRestore)
	restored := step7Layout(t, app, ownerID, jobID)
	restoredStep := step7RequireStep(t, restored, 17769, true)
	if restoredStep.RecipeID != 46201 || restoredStep.Unrefined == nil ||
		restoredStep.Unrefined.ScrapYield != 0.55 || restoredStep.Runs != 5 || restoredStep.Output != 200 {
		t.Fatalf("existing job after positive yield restore = %+v unrefined=%+v", restoredStep, restoredStep.Unrefined)
	}
	step3Lines(t, step4HTTPGet(t, app, cookie, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID)))
	restoredZero := step7Layout(t, app, ownerID, zeroJobID)
	if step := step7RequireStep(t, restoredZero, 17769, true); step.Unrefined == nil ||
		step.Unrefined.ScrapYield != 0.55 || step.Runs != 5 || step.Output != 200 {
		t.Fatalf("stored job after positive yield restore = %+v unrefined=%+v", step, step.Unrefined)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("single-output pages made %d outbound ESI calls", calls)
	}
}

func TestPipelineStep7LiveSettingsAndCopiedBlueprintDefaultsHTTP(t *testing.T) {
	app, transport, ownerID, _ := step7NewApp(t)
	owner := sessionCookie(t, app, ownerID, 0, "")
	ctx := context.Background()

	// Global reaction preference starts normal and scrap yield 45%.
	step7SaveSettings(t, app, owner, 0.5, 0.45, 0.05, map[string]bool{
		"ores": true, "gas": true, "ice": true, "unrefined": true, "moon": true,
	})
	code, body := postForm(t, app, owner, "/industry/unrefined-reactions/", step7RouteForm(t, app, nil))
	if code != http.StatusSeeOther {
		t.Fatalf("initial normal route save: %d %s", code, body)
	}
	step7SaveReactionDefault(t, app, owner, 46176, "make", 5)
	jobID := step6CreateJob(t, app, owner, ownerID, 1, "Step7 live", pipeline.Target{
		ProductID: 93001, RecipeKind: "blueprint", RecipeID: 93002, RunsPerLine: 1, Lines: 1,
	})
	// Explicit normal-product Make choice for the intermediate Neo Mercurite.
	step7SetProductRouteHTTP(t, app, owner, jobID, 16667, "make")

	_, jobs := step3State(t, app, ownerID)
	job := step3Job(t, jobs, jobID)
	if d := step4HTTPDefaultFor(t, job, 46176); !d.MakeProduct || d.MaxRunsPerLine != 5 {
		t.Fatalf("copied reaction default = %+v", d)
	}
	initial := step7Layout(t, app, ownerID, jobID)
	if len(initial.Steps) != 2 {
		t.Fatalf("initial layout steps = %+v", initial.Steps)
	}
	parentStep := step7RequireStep(t, initial, 93001, true)
	initialStep := step7RequireStep(t, initial, 16667, false)
	if initialStep.RecipeID != 46176 || initialStep.Kind != "reaction" || initialStep.Unrefined != nil ||
		initialStep.Runs != 1 || initialStep.Need != 200 || initialStep.Output != 200 || initialStep.MaxRunsPerLine != 5 {
		t.Fatalf("explicit normal Make step before global edits = %+v", initialStep)
	}

	rewriteSnapshot := func(mutate func(map[string]json.RawMessage)) {
		t.Helper()
		_, currentJobs := step3State(t, app, ownerID)
		current := step3Job(t, currentJobs, jobID)
		doc := map[string]json.RawMessage{}
		if len(current.Defaults) > 0 {
			if err := json.Unmarshal(current.Defaults, &doc); err != nil {
				t.Fatalf("decode copied defaults: %v", err)
			}
			if doc == nil {
				doc = map[string]json.RawMessage{}
			}
		}
		mutate(doc)
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatalf("encode copied defaults: %v", err)
		}
		if _, err := app.pool.Exec(ctx, `UPDATE pipeline_jobs SET copied_defaults=$1::jsonb
			WHERE id=$2 AND user_id=$3`, string(raw), jobID, ownerID); err != nil {
			t.Fatalf("rewrite copied defaults: %v", err)
		}
	}

	// Legacy jobs without reaction fields still read the live global settings.
	rewriteSnapshot(func(doc map[string]json.RawMessage) {
		delete(doc, "reaction_routes")
		delete(doc, "scrap_yield")
	})
	legacyMissing := step7Layout(t, app, ownerID, jobID)
	if step := step7RequireStep(t, legacyMissing, 16667, false); step.RecipeID != 46176 ||
		step.Unrefined != nil || step.Runs != 1 || step.Output != 200 || step.MaxRunsPerLine != 5 {
		t.Fatalf("legacy job without reaction snapshot ignored global settings: %+v", step)
	}
	// A legacy snapshot holding stale raw/55% values is ignored as well.
	rewriteSnapshot(func(doc map[string]json.RawMessage) {
		doc["reaction_routes"] = json.RawMessage(`[{"product_id":16667,"normal_formula_id":46176,"raw_formula_id":46199,"use_raw":true}]`)
		doc["scrap_yield"] = json.RawMessage(`0.55`)
	})
	legacyStale := step7Layout(t, app, ownerID, jobID)
	if step := step7RequireStep(t, legacyStale, 16667, false); step.RecipeID != 46176 ||
		step.Unrefined != nil || step.Runs != 1 || step.Output != 200 || step.MaxRunsPerLine != 5 {
		t.Fatalf("legacy job stale reaction snapshot overrode global settings: %+v", step)
	}

	stable := step7CaptureJob(t, app, ownerID, jobID)

	// Blueprint defaults are still copied: global default edits leave the job's
	// copied make/buy and run cap unchanged.
	step7SaveReactionDefault(t, app, owner, 46176, "buy", 7)
	step7RequireJobUnchanged(t, app, ownerID, stable)
	_, jobs = step3State(t, app, ownerID)
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, jobID), 46176); !d.MakeProduct || d.MaxRunsPerLine != 5 {
		t.Fatalf("global default edit changed existing copied default: %+v", d)
	}
	if step := step7RequireStep(t, step7Layout(t, app, ownerID, jobID), 16667, false); step.MaxRunsPerLine != 5 {
		t.Fatalf("global default edit changed existing step cap: %+v", step)
	}

	// Global raw route and 55% scrap take effect immediately, without preview or
	// reapply and without mutating the job.
	code, body = postForm(t, app, owner, "/industry/unrefined-reactions/", step7RouteForm(t, app, map[int64]bool{16667: true}))
	if code != http.StatusSeeOther {
		t.Fatalf("raw route save: %d %s", code, body)
	}
	step7SaveSettings(t, app, owner, 0.5, 0.55, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, stable)
	raw := step7Layout(t, app, ownerID, jobID)
	rawStep := step7RequireStep(t, raw, 16667, false)
	if rawStep.RecipeID != 46199 || rawStep.Kind != "reaction" || rawStep.Runs != 5 || rawStep.Need != 200 ||
		rawStep.Output != 200 || rawStep.Surplus != 0 || rawStep.MaxRunsPerLine != 5 || rawStep.Unrefined == nil {
		t.Fatalf("existing intermediate after live raw/55 change = %+v unrefined=%+v", rawStep, rawStep.Unrefined)
	}
	step7CheckNeoUnrefined(t, rawStep.Unrefined, 0.55, 5, 5, 200, 475)
	rawPlan := step4HTTPGet(t, app, owner, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	rawPlanRow := step7CheckUnrefinedPlanRow(t, rawPlan, rawStep.Key, "Unrefined Neo Mercurite",
		"Unrefined input 5 × Unrefined Neo Mercurite",
		"Projected output 200 Neo Mercurite at 55% scrap efficiency",
		"Recoveries 475 × Mercury",
	)
	step7RejectFormulaIDs(t, rawPlanRow, "live raw Plan row", "46176", "46199")
	step7PlanRowNamed(t, rawPlan, parentStep.Key, "Step7 Parent 200")
	rawPurchase := step7PurchaseText(t, step4HTTPGet(t, app, owner, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", jobID)))
	for _, want := range []string{"Mercury 500", "Platinum 500", "Helium Fuel Block 25"} {
		if !strings.Contains(rawPurchase, want) {
			t.Fatalf("live raw/55 Purchase missing %q in %q", want, rawPurchase)
		}
	}
	for _, unwanted := range []string{"Neodymium", "Neo Mercurite"} {
		if strings.Contains(rawPurchase, unwanted) {
			t.Fatalf("live raw/55 Purchase unexpectedly contains %q in %q", unwanted, rawPurchase)
		}
	}
	step7RequireJobUnchanged(t, app, ownerID, stable)

	// Scrap yield changes take effect in both directions without reapply.
	step7SaveSettings(t, app, owner, 0.5, 0.45, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, stable)
	lowerYield := step7Layout(t, app, ownerID, jobID)
	lowerStep := step7RequireStep(t, lowerYield, 16667, false)
	if lowerStep.RecipeID != 46199 || lowerStep.Runs != 7 || lowerStep.Need != 200 ||
		lowerStep.Output != 229 || lowerStep.Surplus != 29 || lowerStep.MaxRunsPerLine != 5 || lowerStep.Unrefined == nil {
		t.Fatalf("existing intermediate after live 45%% yield = %+v unrefined=%+v", lowerStep, lowerStep.Unrefined)
	}
	step7CheckNeoUnrefined(t, lowerStep.Unrefined, 0.45, 7, 7, 229, 544)
	lowerPlan := step4HTTPGet(t, app, owner, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	lowerPlanRow := step7CheckUnrefinedPlanRow(t, lowerPlan, lowerStep.Key, "Unrefined Neo Mercurite",
		"Projected output 229 Neo Mercurite at 45% scrap efficiency", "Recoveries 544 × Mercury",
	)
	step7RejectFormulaIDs(t, lowerPlanRow, "live 45% Plan row", "46176", "46199")
	step7PlanRowNamed(t, lowerPlan, parentStep.Key, "Step7 Parent 200")
	step7SaveSettings(t, app, owner, 0.5, 0.55, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, stable)
	backTo55 := step7Layout(t, app, ownerID, jobID)
	backStep := step7RequireStep(t, backTo55, 16667, false)
	if backStep.RecipeID != 46199 || backStep.Runs != 5 || backStep.Output != 200 || backStep.Unrefined == nil {
		t.Fatalf("existing intermediate after live 55%% yield restore = %+v unrefined=%+v", backStep, backStep.Unrefined)
	}
	step7CheckNeoUnrefined(t, backStep.Unrefined, 0.55, 5, 5, 200, 475)

	// Route changes take effect in both directions too.
	code, body = postForm(t, app, owner, "/industry/unrefined-reactions/", step7RouteForm(t, app, nil))
	if code != http.StatusSeeOther {
		t.Fatalf("normal route restore: %d %s", code, body)
	}
	step7RequireJobUnchanged(t, app, ownerID, stable)
	normalAgain := step7Layout(t, app, ownerID, jobID)
	normalStep := step7RequireStep(t, normalAgain, 16667, false)
	if normalStep.RecipeID != 46176 || normalStep.Unrefined != nil || normalStep.Runs != 1 ||
		normalStep.Need != 200 || normalStep.Output != 200 || normalStep.MaxRunsPerLine != 5 {
		t.Fatalf("existing intermediate after live normal route restore = %+v", normalStep)
	}
	normalPlan := step4HTTPGet(t, app, owner, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	normalPlanText := step3Text(normalPlan)
	if strings.Contains(normalPlanText, "Unrefined route") || strings.Contains(normalPlanText, "Formula used") {
		t.Fatalf("live normal Plan unexpected: %q", normalPlanText)
	}
	normalRow := step7PlanRowNamed(t, normalPlan, normalStep.Key, "Neo Mercurite")
	step7RejectOldUnrefinedText(t, normalRow, "live normal plan row")
	if strings.Contains(normalRow, `pipeline-conversion`) {
		t.Fatalf("live normal plan row kept unrefined conversion details: %s", normalRow)
	}
	step7PlanRowNamed(t, normalPlan, parentStep.Key, "Step7 Parent 200")

	// Zero scrap yield is actionable for the existing intermediate job, and
	// restoring a positive yield recovers it.
	code, body = postForm(t, app, owner, "/industry/unrefined-reactions/", step7RouteForm(t, app, map[int64]bool{16667: true}))
	if code != http.StatusSeeOther {
		t.Fatalf("raw route restore: %d %s", code, body)
	}
	step7SaveSettings(t, app, owner, 0.5, 0, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, stable)
	layoutErr := step7LayoutError(t, app, ownerID, jobID)
	if !strings.Contains(strings.ToLower(layoutErr.Error()), "yield") {
		t.Fatalf("intermediate zero scrap yield error = %v", layoutErr)
	}
	zeroPage := step4HTTPGet(t, app, owner, fmt.Sprintf("/industry/pipelines/?job=%d&view=plan", jobID))
	zeroText := step3Text(zeroPage)
	if !strings.Contains(strings.ToLower(zeroText), "scrap") ||
		!strings.Contains(zeroText, "Reprocessing Settings") ||
		strings.Contains(zeroPage, `class="pipeline-line"`) {
		t.Fatalf("intermediate zero yield Plan did not explain failure: %q", zeroText)
	}
	step7RequireJobUnchanged(t, app, ownerID, stable)
	step7SaveSettings(t, app, owner, 0.5, 0.55, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, stable)
	recovered := step7Layout(t, app, ownerID, jobID)
	if step := step7RequireStep(t, recovered, 16667, false); step.RecipeID != 46199 || step.Unrefined == nil ||
		step.Unrefined.ScrapYield != 0.55 || step.Runs != 5 || step.Output != 200 {
		t.Fatalf("intermediate after yield recovery = %+v unrefined=%+v", step, step.Unrefined)
	}

	// Buy stops the intermediate. Changing global route and scrap yield in both
	// directions must not resurrect it or mutate the job.
	step7SetProductRouteHTTP(t, app, owner, jobID, 16667, "buy")
	boughtState := step7CaptureJob(t, app, ownerID, jobID)
	bought := step7Layout(t, app, ownerID, jobID)
	if len(bought.Steps) != 1 || bought.Steps[0].ProductID != 93001 {
		t.Fatalf("bought layout = %+v", bought.Steps)
	}
	if edge := step7Edge(t, bought, bought.Steps[0].Key, 16667); edge.ProducerKey != "" || edge.Quantity != 200 {
		t.Fatalf("bought Neo edge = %+v", edge)
	}
	boughtPurchase := step7PurchaseText(t, step4HTTPGet(t, app, owner, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", jobID)))
	if !strings.Contains(boughtPurchase, "Neo Mercurite 200") || strings.Contains(boughtPurchase, "Mercury") {
		t.Fatalf("bought Purchase = %q", boughtPurchase)
	}
	code, body = postForm(t, app, owner, "/industry/unrefined-reactions/", step7RouteForm(t, app, nil))
	if code != http.StatusSeeOther {
		t.Fatalf("normal route while bought: %d %s", code, body)
	}
	step7SaveSettings(t, app, owner, 0.5, 0.45, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, boughtState)
	code, body = postForm(t, app, owner, "/industry/unrefined-reactions/", step7RouteForm(t, app, map[int64]bool{16667: true}))
	if code != http.StatusSeeOther {
		t.Fatalf("raw route while bought: %d %s", code, body)
	}
	step7SaveSettings(t, app, owner, 0.5, 0.55, 0.05, nil)
	step7RequireJobUnchanged(t, app, ownerID, boughtState)
	boughtAfter := step7Layout(t, app, ownerID, jobID)
	if len(boughtAfter.Steps) != 1 || boughtAfter.Steps[0].ProductID != 93001 {
		t.Fatalf("global settings resurrected bought intermediate: %+v", boughtAfter.Steps)
	}
	boughtAfterPurchase := step7PurchaseText(t, step4HTTPGet(t, app, owner, fmt.Sprintf("/industry/pipelines/?job=%d&view=purchase", jobID)))
	if !strings.Contains(boughtAfterPurchase, "Neo Mercurite 200") || strings.Contains(boughtAfterPurchase, "Mercury") {
		t.Fatalf("bought Purchase changed with global settings = %q", boughtAfterPurchase)
	}

	// Existing job still holds its copied blueprint default (make, max 5); a
	// new job copies the current global blueprint default (buy, max 7).
	_, jobs = step3State(t, app, ownerID)
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, jobID), 46176); !d.MakeProduct || d.MaxRunsPerLine != 5 {
		t.Fatalf("existing copied blueprint default changed with live settings: %+v", d)
	}
	rev, _ := step3State(t, app, ownerID)
	newJobID := step6CreateJob(t, app, owner, ownerID, rev, "Step7 copied new", pipeline.Target{
		ProductID: 93001, RecipeKind: "blueprint", RecipeID: 93002, RunsPerLine: 1, Lines: 1,
	})
	_, jobs = step3State(t, app, ownerID)
	if d := step4HTTPDefaultFor(t, step3Job(t, jobs, newJobID), 46176); d.MakeProduct || d.MaxRunsPerLine != 7 {
		t.Fatalf("new job copied blueprint default = %+v", d)
	}
	newLayout := step7Layout(t, app, ownerID, newJobID)
	if len(newLayout.Steps) != 1 || newLayout.Steps[0].ProductID != 93001 {
		t.Fatalf("new job with copied Buy blueprint default made Neo: %+v", newLayout.Steps)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("live settings pages made %d outbound ESI calls", calls)
	}
}
