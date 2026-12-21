package app

// Step 11 targeted cross-view regression through the real authenticated
// router, embedded PostgreSQL and the existing disposable Step 8 supply/Step
// 10 fixture helpers. The pure-domain property suite
// (internal/pipeline/domain_properties_test.go) covers generated ordering,
// conservation, line sums, and mark purity; Step 10 HTTP covers the one
// intermediate toggle. This fixture instead checks one two-target job with a
// shared made component, differing target splits, partial physical stock and
// incoming production at two sites, integer multibuy, transfer versus demand,
// the rendered Plan Runs tooltip under .pipeline-line-runs, and that reading
// all four views neither creates nor mutates manual progress. No outbound ESI
// request is allowed.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/esi"
	"evesynapse/internal/pipeline"
)

const (
	step11AlphaType    = int64(93001)
	step11AlphaRecipe  = int64(93101)
	step11BetaType     = int64(93002)
	step11BetaRecipe   = int64(93102)
	step11SharedType   = int64(93010)
	step11SharedRecipe = int64(93103)
	step11RawType      = int64(93020)
	step11RawRecipe    = int64(93104)

	step11AlphaLines   = int64(2)
	step11AlphaRuns    = int64(1) // per line
	step11BetaLines    = int64(1)
	step11BetaRuns     = int64(5) // per line
	step11SharedOutput = int64(10)
	// Step10Factory is the Raitaru fixture (material factor 0.99); the shared
	// recipe's base 1000 raw becomes 990 raw per run.
	step11RawPerSharedRun = int64(990)

	step11SharedStock    = int64(6)
	step11SharedIncoming = int64(10)
	step11RawStockLocal  = int64(700)
	step11RawStockRemote = int64(300)
	step11RawIncoming    = int64(500)

	step11SharedJobID = int64(1201)
	step11RawJobID    = int64(1202)
)

func step11CeilDiv(n, d int64) int64 {
	if n <= 0 {
		return 0
	}
	return (n + d - 1) / d
}

func step11SeedRawJobSDE(t *testing.T, app *Application) {
	t.Helper()
	if _, err := app.pool.Exec(context.Background(), `
		INSERT INTO sde_types(type_id,name,group_id,published) VALUES
		 (93021,'Shared Test Raw Feed',0,1),(93104,'Shared Test Raw Blueprint',0,1)
		 ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprints(blueprint_type_id,product_type_id,product_quantity,manufacturing_time_seconds,is_reaction) VALUES
		 (93104,93020,500,1000,false) ON CONFLICT DO NOTHING;
		INSERT INTO sde_blueprint_materials(blueprint_type_id,material_type_id,quantity) VALUES
		 (93104,93021,1) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("seed Step 11 raw job SDE: %v", err)
	}
}

func step11Projection(t *testing.T, app *Application, userID, jobID int64) (pipeline.JobProjection, []pipeline.Job) {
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
	for i := range projections {
		if projections[i].JobID == jobID {
			return projections[i], jobs
		}
	}
	t.Fatalf("projection for job %d missing from %+v", jobID, projections)
	return pipeline.JobProjection{}, nil
}

// --- rendered Plan Runs tooltip assertions --------------------------------

func step11PlanRowByKey(t *testing.T, body, stepKey string) string {
	t.Helper()
	anchor := `id="pipeline-plan-key-` + stepKey + `"`
	index := strings.Index(body, anchor)
	if index < 0 {
		t.Fatalf("Plan row for %q missing", stepKey)
	}
	start := strings.LastIndex(body[:index], `<tr class="pipeline-line"`)
	if start < 0 {
		t.Fatalf("Plan row start for %q missing", stepKey)
	}
	end := strings.Index(body[start:], "</tr>")
	if end < 0 {
		t.Fatalf("Plan row end for %q missing", stepKey)
	}
	return body[start : start+end+len("</tr>")]
}

func step11RunsCell(t *testing.T, row string) string {
	t.Helper()
	marker := `<td class="pipeline-line-runs"`
	index := strings.Index(row, marker)
	if index < 0 {
		t.Fatalf("Runs cell missing in %s", row)
	}
	end := strings.Index(row[index:], "</td>")
	if end < 0 {
		t.Fatalf("Runs cell unterminated in %s", row)
	}
	return row[index : index+end+len("</td>")]
}

func step11SpanAt(t *testing.T, source string, start int) string {
	t.Helper()
	depth := 0
	cursor := start
	for {
		open := strings.Index(source[cursor:], "<span")
		closeTag := strings.Index(source[cursor:], "</span>")
		if closeTag < 0 {
			t.Fatalf("unterminated span at %d", start)
		}
		if open >= 0 && open < closeTag {
			depth++
			cursor += open + len("<span")
			continue
		}
		depth--
		cursor += closeTag + len("</span>")
		if depth == 0 {
			return source[start:cursor]
		}
	}
}

func step11HiddenRunsTooltip(t *testing.T, cell, stepKey string) string {
	t.Helper()
	id := `id="pipeline-plan-runs-tip-` + stepKey + `"`
	index := strings.Index(cell, id)
	if index < 0 {
		t.Fatalf("Runs tooltip %q missing from Runs cell %s", id, cell)
	}
	start := strings.LastIndex(cell[:index], "<span")
	if start < 0 {
		t.Fatalf("Runs tooltip %q has no opening span", id)
	}
	return step11SpanAt(t, cell, start)
}

func step11AssertRunsShell(t *testing.T, label, body, stepKey, title, wantSort, wantMain string,
	wantNeed, wantStartable int64) (string, string) {
	t.Helper()
	row := step11PlanRowByKey(t, body, stepKey)
	cell := step11RunsCell(t, row)
	tdTag, _, ok := strings.Cut(cell, ">")
	if !ok || !strings.Contains(tdTag, fmt.Sprintf(`data-sort="%s"`, wantSort)) {
		t.Fatalf("%s: Runs td data-sort missing %q: %s", label, wantSort, tdTag)
	}
	tipID := "pipeline-plan-runs-tip-" + stepKey
	trigger := `<button type="button" class="pipeline-plan-runs" data-pipeline-plan-tip-trigger aria-describedby="` + tipID + `">`
	if strings.Count(cell, "data-pipeline-plan-tip-trigger") != 1 || !strings.Contains(cell, trigger) {
		t.Fatalf("%s: Runs cell needs exactly one accessible trigger %q: %s", label, trigger, cell)
	}
	tipMarker := `<span class="pipeline-plan-tip-content" id="` + tipID + `" hidden>`
	tipAt := strings.Index(cell, tipMarker)
	if tipAt < 0 {
		t.Fatalf("%s: hidden Runs tooltip %q missing under .pipeline-line-runs: %s", label, tipMarker, cell)
	}
	if triggerAt := strings.Index(cell, trigger); triggerAt >= tipAt {
		t.Fatalf("%s: Runs trigger must precede the hidden tooltip: %s", label, cell)
	}
	if !strings.Contains(cell, `<span class="pipeline-plan-runs-main">`+wantMain+`</span>`) {
		t.Fatalf("%s: Runs main split %q missing: %s", label, wantMain, cell)
	}
	visible := pipelineBatchVisibleText(cell)
	if !strings.Contains(visible, fmt.Sprintf("%d needed %d startable", wantNeed, wantStartable)) {
		t.Fatalf("%s: visible Runs subtext = %q, want %d needed %d startable", label, visible, wantNeed, wantStartable)
	}
	for _, hidden := range []string{title, "Downstream consumers", "Gross needed downstream", "Final target demand"} {
		if hidden != "" && strings.Contains(visible, hidden) {
			t.Fatalf("%s: hidden tooltip text %q leaked into visible Runs cell %q", label, hidden, visible)
		}
	}
	tooltip := step11HiddenRunsTooltip(t, cell, stepKey)
	if !strings.HasPrefix(tooltip, tipMarker) || !strings.HasSuffix(tooltip, "</span>") {
		t.Fatalf("%s: Runs tooltip markup malformed: %s", label, tooltip)
	}
	if !strings.Contains(tooltip, `<strong class="pipeline-plan-tip-title">`+title+`</strong>`) {
		t.Fatalf("%s: Runs tooltip title %q missing: %s", label, title, tooltip)
	}
	return cell, tooltip
}

func step11AssertFinalTooltip(t *testing.T, label, tooltip string, need int64) {
	t.Helper()
	lead := fmt.Sprintf(`<span class="pipeline-plan-runs-lead">Final target demand · %d needed</span>`, need)
	if !strings.Contains(tooltip, lead) {
		t.Fatalf("%s: final Runs tooltip lead %q missing: %s", label, lead, tooltip)
	}
	for _, unwanted := range []string{"pipeline-plan-runs-consumers", "Gross needed downstream", "Downstream consumers"} {
		if strings.Contains(tooltip, unwanted) {
			t.Fatalf("%s: final Runs tooltip unexpectedly contains %q: %s", label, unwanted, tooltip)
		}
	}
}

func step11ParseConsumerQuantities(t *testing.T, tooltip string) []struct {
	name string
	qty  int64
} {
	t.Helper()
	itemPattern := regexp.MustCompile(`(?s)<li><span class="pipeline-plan-runs-consumer-name">(.*?)</span> <span class="pipeline-step-qty">([0-9,]+)</span>`)
	var out []struct {
		name string
		qty  int64
	}
	for _, match := range itemPattern.FindAllStringSubmatch(tooltip, -1) {
		out = append(out, struct {
			name string
			qty  int64
		}{name: strings.TrimSpace(step3Text(match[1])), qty: step10IntText(t, match[2])})
	}
	return out
}

func step11PrepItemBlock(t *testing.T, body, name string) string {
	t.Helper()
	panel := step10Panel(t, body, "preparation")
	rest := panel
	for {
		_, after, ok := strings.Cut(rest, `<details class="pipeline-prep-item"`)
		if !ok {
			t.Fatalf("Preparation item %q missing", name)
		}
		end := strings.Index(after, "</details>")
		if end < 0 {
			t.Fatal("unterminated Preparation item")
		}
		block := `<details class="pipeline-prep-item"` + after[:end+len("</details>")]
		rest = after[end+len("</details>"):]
		if _, summary, ok := strings.Cut(block, "<summary>"); ok {
			itemName := ""
			if _, span, ok := strings.Cut(summary, `<span class="pipeline-line-name">`); ok {
				raw, _, _ := strings.Cut(span, "</span>")
				itemName = strings.TrimSpace(step3Text(raw))
			}
			if itemName == name {
				return block
			}
		}
	}
}

func step11PrepSummary(t *testing.T, block string) string {
	t.Helper()
	_, after, ok := strings.Cut(block, "<summary>")
	if !ok {
		t.Fatalf("Preparation item summary missing: %s", block)
	}
	summary, _, ok := strings.Cut(after, "</summary>")
	if !ok {
		t.Fatalf("Preparation item summary unterminated: %s", block)
	}
	return step3Text(summary)
}

func step11PrepRowsForItem(t *testing.T, body, item string) []step10PrepSiteRow {
	t.Helper()
	var out []step10PrepSiteRow
	for _, row := range step10PrepSiteRows(t, body) {
		if row.Item == item {
			out = append(out, row)
		}
	}
	if len(out) == 0 {
		t.Fatalf("Preparation site rows for %q missing", item)
	}
	return out
}

func step11PurchaseConsumerRows(t *testing.T, body string, typeID int64) step10Table {
	t.Helper()
	panel := step10Panel(t, body, "purchase")
	marker := fmt.Sprintf(`data-pipeline-disclosure="purchase:%d"`, typeID)
	index := strings.Index(panel, marker)
	if index < 0 {
		t.Fatalf("Purchase item %d disclosure missing", typeID)
	}
	start := strings.LastIndex(panel[:index], "<details")
	if start < 0 {
		t.Fatalf("Purchase item %d details start missing", typeID)
	}
	end := strings.Index(panel[start:], "</details>")
	if end < 0 {
		t.Fatalf("Purchase item %d details unterminated", typeID)
	}
	block := panel[start : start+end]
	tableMarker := `class="mk-table pipeline-purchase-consumers"`
	tableIndex := strings.Index(block, tableMarker)
	if tableIndex < 0 {
		t.Fatalf("Purchase item %d consumer table missing", typeID)
	}
	tableStart := strings.LastIndex(block[:tableIndex], "<table")
	if tableStart < 0 {
		t.Fatalf("Purchase item %d consumer table start missing", typeID)
	}
	tableEnd := strings.Index(block[tableStart:], "</table>")
	if tableEnd < 0 {
		t.Fatalf("Purchase item %d consumer table unterminated", typeID)
	}
	return step10ParseTable(block[tableStart : tableStart+tableEnd])
}

// --- test -----------------------------------------------------------------

func TestPipelineStep11CrossViewSharedConsumersTooltipAndProgress(t *testing.T) {
	app, transport, q, ownerID, ch := step10Setup(t)
	step4SitesSeedSharedChild(t, app)
	step11SeedRawJobSDE(t, app)
	step10Facility(t, app, ownerID)
	cookie := sessionCookie(t, app, ownerID, ch.CharacterID, ch.Name)
	// Copy Make for the shared component so both roots expand one shared step.
	step4SitesSaveDefault(t, app, cookie, step11SharedRecipe, 0)

	// Select physical stock at both sites plus active incoming output for the
	// shared component and its raw material through the real Hangars forms.
	at := time.Now().UTC()
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapAssets, []esi.Asset{
		{ItemID: 11, TypeID: step11SharedType, Quantity: step11SharedStock, LocationID: step10StationB, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 12, TypeID: step11RawType, Quantity: step11RawStockLocal, LocationID: step10StationA, LocationType: "station", LocationFlag: "Hangar"},
		{ItemID: 13, TypeID: step11RawType, Quantity: step11RawStockRemote, LocationID: step10StationB, LocationType: "station", LocationFlag: "Hangar"},
	}, at)
	step8FreshSnapshot(t, q, ch.CharacterID, esi.SnapIndustryJobs, esi.IndustryJobs{
		pipelineTestJob(step11SharedJobID, ch.CharacterID, step11SharedRecipe, step11SharedType, 1, 1, "active", step10StationA),
		pipelineTestJob(step11RawJobID, ch.CharacterID, step11RawRecipe, step11RawType, 1, 1, "active", step10StationA),
	}, at)
	assetForm, _ := step8FormFor(t, app, cookie, "character", ch.CharacterID, "assets")
	step8Post(t, app, cookie, assetForm.values(
		fmt.Sprintf("%d:0", step10StationA),
		fmt.Sprintf("%d:0", step10StationB),
	), http.StatusSeeOther)
	jobForm, _ := step8FormFor(t, app, cookie, "character", ch.CharacterID, "jobs")
	step8Post(t, app, cookie, jobForm.values(
		fmt.Sprintf("job:%d", step11SharedJobID),
		fmt.Sprintf("job:%d", step11RawJobID),
	), http.StatusSeeOther)
	stockTotal := step11SharedStock + step11RawStockLocal + step11RawStockRemote
	incomingTotal := step11SharedIncoming + step11RawIncoming
	step8WantSummary(t, app, ownerID, stockTotal, incomingTotal, true)
	step8WantJobs(t, app, ownerID, step11SharedJobID, step11RawJobID)

	// Independent expected quantities for this fixture.
	alphaRootRuns := step11AlphaRuns * step11AlphaLines
	betaRootRuns := step11BetaRuns * step11BetaLines
	alphaShared := alphaRootRuns * 4
	betaShared := betaRootRuns * 5
	sharedNeed := alphaShared + betaShared
	sharedGrossRuns := step11CeilDiv(sharedNeed, step11SharedOutput)
	sharedGrossOutput := sharedGrossRuns * step11SharedOutput
	sharedLiveRuns := step11CeilDiv(sharedNeed-step11SharedStock-step11SharedIncoming, step11SharedOutput)
	sharedLiveOutput := sharedLiveRuns * step11SharedOutput
	sharedLiveRemaining := sharedNeed - step11SharedStock - step11SharedIncoming
	sharedLiveExcess := sharedLiveOutput - sharedLiveRemaining
	rawGross := sharedGrossRuns * step11RawPerSharedRun
	rawLive := sharedLiveRuns * step11RawPerSharedRun
	rawHangar := step11RawStockLocal + step11RawStockRemote
	rawRemaining := rawLive - rawHangar - step11RawIncoming

	revBeforeCreate, _ := step3State(t, app, ownerID)
	jobID := step3Create(t, app, cookie, ownerID, revBeforeCreate, "Step11 shared cross-view",
		pipeline.Target{ProductID: step11AlphaType, RecipeKind: "blueprint", RecipeID: step11AlphaRecipe, RunsPerLine: step11AlphaRuns, Lines: step11AlphaLines},
		pipeline.Target{ProductID: step11BetaType, RecipeKind: "blueprint", RecipeID: step11BetaRecipe, RunsPerLine: step11BetaRuns, Lines: step11BetaLines},
	)

	// Domain projection: differing root splits feed one shared gross batch,
	// while partial stock/incoming leaves a smaller live batch and a positive
	// integer raw purchase.
	projection, _ := step11Projection(t, app, ownerID, jobID)
	alphaStep := step10Step(t, projection, step11AlphaType)
	betaStep := step10Step(t, projection, step11BetaType)
	sharedStep := step10Step(t, projection, step11SharedType)
	if !alphaStep.Root || !betaStep.Root || sharedStep.Root {
		t.Fatalf("root flags = alpha:%v beta:%v shared:%v, want roots and made shared", alphaStep.Root, betaStep.Root, sharedStep.Root)
	}
	step10AssertStep(t, "shared live", sharedStep, pipeline.StepSupplyQuantities{
		Requested: sharedNeed, AllocatedHangar: step11SharedStock, AllocatedIncoming: step11SharedIncoming,
		Remaining: sharedLiveRemaining, Runs: sharedLiveRuns, Output: sharedLiveOutput,
		BatchExcess: sharedLiveExcess, Lines: 1, LineRuns: []int64{sharedLiveRuns},
	})
	if sharedStep.Gross.Requested != sharedNeed || sharedStep.Gross.Runs != sharedGrossRuns ||
		sharedStep.Gross.Output != sharedGrossOutput || sharedStep.Gross.BatchExcess != sharedGrossOutput-sharedNeed {
		t.Fatalf("shared gross = %+v, want need=%d runs=%d output=%d excess=%d",
			sharedStep.Gross, sharedNeed, sharedGrossRuns, sharedGrossOutput, sharedGrossOutput-sharedNeed)
	}
	if sharedStep.StartableRuns != 1 {
		// 1,000 physical raw units support exactly one 990-raw run.
		t.Fatalf("shared startable runs = %d, want 1", sharedStep.StartableRuns)
	}
	step10AssertStep(t, "alpha root", alphaStep, pipeline.StepSupplyQuantities{
		Requested: alphaRootRuns, Remaining: alphaRootRuns, Runs: alphaRootRuns, Output: alphaRootRuns,
		Lines: alphaStep.Live.Lines, LineRuns: alphaStep.Live.LineRuns,
	})
	if alphaStep.Live.Lines != step11AlphaLines || !reflect.DeepEqual(alphaStep.Live.LineRuns, []int64{step11AlphaRuns, step11AlphaRuns}) {
		t.Fatalf("alpha root lines = %+v lineRuns=%v, want %d lines of %d", alphaStep.Live.Lines, alphaStep.Live.LineRuns, step11AlphaLines, step11AlphaRuns)
	}
	step10AssertStep(t, "beta root", betaStep, pipeline.StepSupplyQuantities{
		Requested: betaRootRuns, Remaining: betaRootRuns, Runs: betaRootRuns, Output: betaRootRuns,
		Lines: betaStep.Live.Lines, LineRuns: betaStep.Live.LineRuns,
	})
	if betaStep.Live.Lines != step11BetaLines || !reflect.DeepEqual(betaStep.Live.LineRuns, []int64{step11BetaRuns}) {
		t.Fatalf("beta root lines = %+v lineRuns=%v, want %d lines of %d", betaStep.Live.Lines, betaStep.Live.LineRuns, step11BetaLines, step11BetaRuns)
	}
	step10AssertBought(t, "raw purchase", step10Bought(t, projection, step11RawType), pipeline.BoughtQuantities{
		Requested: rawLive, AllocatedHangar: rawHangar, AllocatedIncoming: step11RawIncoming, Remaining: rawRemaining,
	})
	step10NoBought(t, projection, step11SharedType)
	if rawRemaining != 480 {
		t.Fatalf("fixture raw remaining = %d, want positive whole 480", rawRemaining)
	}
	rawHangarReservations := step10Reservations(projection, step11RawType, pipeline.Hangar)
	if len(rawHangarReservations) != 2 {
		t.Fatalf("raw hangar reservations = %+v, want local + remote", rawHangarReservations)
	}
	var rawLocal, rawRemote *pipeline.QueueReservation
	for i := range rawHangarReservations {
		r := &rawHangarReservations[i]
		switch r.SourceLocationID {
		case step10StationA:
			rawLocal = r
		case step10StationB:
			rawRemote = r
		}
	}
	if rawLocal == nil || rawLocal.Quantity != step11RawStockLocal || rawLocal.NeedsShipping ||
		rawRemote == nil || rawRemote.Quantity != step11RawStockRemote || !rawRemote.NeedsShipping ||
		rawRemote.DestinationLocationID != step10StationA {
		t.Fatalf("raw reservations local=%+v remote=%+v", rawLocal, rawRemote)
	}
	rawProductionReservations := step10Reservations(projection, step11RawType, pipeline.Production)
	if len(rawProductionReservations) != 1 || rawProductionReservations[0].Quantity != step11RawIncoming ||
		rawProductionReservations[0].NeedsShipping || len(rawProductionReservations[0].SourceJobs) != 1 ||
		rawProductionReservations[0].SourceJobs[0].JobID != step11RawJobID {
		t.Fatalf("raw incoming reservations = %+v", rawProductionReservations)
	}
	sharedHangarReservations := step10Reservations(projection, step11SharedType, pipeline.Hangar)
	if len(sharedHangarReservations) != 1 || sharedHangarReservations[0].Quantity != step11SharedStock ||
		!sharedHangarReservations[0].NeedsShipping || sharedHangarReservations[0].SourceLocationID != step10StationB ||
		sharedHangarReservations[0].DestinationLocationID != step10StationA {
		t.Fatalf("shared stock reservations = %+v, want one remote 6-unit transfer", sharedHangarReservations)
	}

	// Reading a view must not create progress marks. Then start the shared
	// step manually and check later reads preserve that mark exactly.
	if marks := readPipelineProgress(t, app, ownerID)[jobID]; len(marks) != 0 {
		t.Fatalf("fresh job unexpectedly has progress marks: %+v", marks)
	}
	initialPlan := step10Page(t, app, cookie, jobID, "plan")
	if marks := readPipelineProgress(t, app, ownerID)[jobID]; len(marks) != 0 {
		t.Fatalf("first Plan GET created progress marks: %+v", marks)
	}
	var sharedLine *step3Line
	for _, line := range step3Lines(t, initialPlan) {
		if line.Values.Get("step_key") == sharedStep.StepKey {
			copyLine := line
			sharedLine = &copyLine
			break
		}
	}
	if sharedLine == nil {
		t.Fatalf("shared Plan line %q missing", sharedStep.StepKey)
	}
	sharedSignature := sharedLine.Values.Get("signature")
	if sharedSignature == "" {
		t.Fatal("shared Plan line signature missing")
	}
	startForm := maps.Clone(sharedLine.Values)
	startForm.Set("line_action", "start")
	step3Send(t, app, cookie, startForm, http.StatusSeeOther)

	progressBefore := readPipelineProgress(t, app, ownerID)
	marksBefore := progressBefore[jobID]
	if len(marksBefore) != 1 {
		t.Fatalf("progress marks after manual start = %+v, want one", marksBefore)
	}
	startedMark, ok := findProgress(marksBefore, sharedStep.StepKey, "step", sharedSignature)
	if !ok || startedMark.Status != "started" || startedMark.StartedAt == nil {
		t.Fatalf("manual start mark = %+v ok=%v", startedMark, ok)
	}
	revBeforeReads, jobsBeforeReads := step3State(t, app, ownerID)
	choiceRevBefore, jobRevBefore, choicesBefore := pipelineChoiceBatchState(t, app, step10Store(app), ownerID, jobID)

	// Render all four views from the same state and repeat Plan for determinism.
	plan := step10Page(t, app, cookie, jobID, "plan")
	breakdown := step10Page(t, app, cookie, jobID, "breakdown")
	purchase := step10Page(t, app, cookie, jobID, "purchase")
	preparation := step10Page(t, app, cookie, jobID, "preparation")
	planAgain := step10Page(t, app, cookie, jobID, "plan")
	if planAgain != plan {
		t.Fatal("repeated Plan GET differed without any state change")
	}

	if progressAfter := readPipelineProgress(t, app, ownerID); !reflect.DeepEqual(progressBefore, progressAfter) {
		t.Fatalf("four-view reads mutated progress:\nbefore=%+v\nafter=%+v", progressBefore, progressAfter)
	}
	if revAfter, jobsAfter := step3State(t, app, ownerID); revAfter != revBeforeReads || !reflect.DeepEqual(jobsBeforeReads, jobsAfter) {
		t.Fatalf("four-view reads changed queue revision/jobs: rev %d->%d jobs=%+v", revBeforeReads, revAfter, jobsAfter)
	}
	if choiceRevAfter, jobRevAfter, choicesAfter := pipelineChoiceBatchState(t, app, step10Store(app), ownerID, jobID); choiceRevAfter != choiceRevBefore ||
		jobRevAfter != jobRevBefore || !reflect.DeepEqual(choicesBefore, choicesAfter) {
		t.Fatalf("four-view reads changed choices: rev %d->%d jobRev %d->%d choices %v->%v",
			choiceRevBefore, choiceRevAfter, jobRevBefore, jobRevAfter, choicesBefore, choicesAfter)
	}

	// Plan: the manually started shared line keeps its mark and exposes the
	// gross downstream consumer breakdown under the Runs cell.
	var displayedShared *step3Line
	for _, line := range step3Lines(t, plan) {
		if line.Values.Get("step_key") == sharedStep.StepKey {
			copyLine := line
			displayedShared = &copyLine
			break
		}
	}
	if displayedShared == nil || displayedShared.Status != "started" || displayedShared.Values.Get("signature") != sharedSignature {
		t.Fatalf("shared Plan line after views = %+v, want started with signature %q", displayedShared, sharedSignature)
	}
	planRows := step10PlanRows(t, plan)
	if len(planRows) != 3 {
		t.Fatalf("Plan rows = %d (%v), want alpha, beta and shared", len(planRows), planRows)
	}
	if row := step10PlanRowNamed(t, plan, "Shared Test Module"); row.Stock != fmt.Sprintf("(%d/%d)", step11SharedStock, step11SharedIncoming) {
		t.Fatalf("shared Plan stock = %q, want (%d/%d)", row.Stock, step11SharedStock, step11SharedIncoming)
	}
	if row := step10PlanRowNamed(t, plan, "Alpha Test Hull"); row.Stock != "(0/0)" {
		t.Fatalf("alpha Plan stock = %q, want (0/0)", row.Stock)
	}
	if row := step10PlanRowNamed(t, plan, "Beta Test Hull"); row.Stock != "(0/0)" {
		t.Fatalf("beta Plan stock = %q, want (0/0)", row.Stock)
	}

	_, alphaTooltip := step11AssertRunsShell(t, "alpha Plan runs", plan, alphaStep.StepKey, "Alpha Test Hull",
		"2*1", "2*1", alphaRootRuns, alphaStep.StartableRuns)
	step11AssertFinalTooltip(t, "alpha Plan runs", alphaTooltip, alphaRootRuns)
	if !strings.Contains(alphaTooltip, `<small class="pipeline-plan-runs-lines pipeline-plan-runs-own">own live split · 2 lines × 1 run per line</small>`) {
		t.Fatalf("alpha final Runs tooltip own live split missing: %s", alphaTooltip)
	}
	_, betaTooltip := step11AssertRunsShell(t, "beta Plan runs", plan, betaStep.StepKey, "Beta Test Hull",
		"5", "5", betaRootRuns, betaStep.StartableRuns)
	step11AssertFinalTooltip(t, "beta Plan runs", betaTooltip, betaRootRuns)
	if !strings.Contains(betaTooltip, `<small class="pipeline-plan-runs-lines pipeline-plan-runs-own">own live split · 1 line × 5 runs per line</small>`) {
		t.Fatalf("beta final Runs tooltip own live split missing: %s", betaTooltip)
	}

	_, sharedTooltip := step11AssertRunsShell(t, "shared Plan runs", plan, sharedStep.StepKey, "Shared Test Module",
		"2", "2", sharedNeed, sharedStep.StartableRuns)
	sharedLead := fmt.Sprintf(`<span class="pipeline-plan-runs-lead">Gross needed downstream · %d</span>`, sharedNeed)
	if !strings.Contains(sharedTooltip, sharedLead) {
		t.Fatalf("shared Runs tooltip lead %q missing: %s", sharedLead, sharedTooltip)
	}
	consumerItems := fmt.Sprintf(`<li><span class="pipeline-plan-runs-consumer-name">Alpha Test Hull</span> <span class="pipeline-step-qty">%d</span> <small class="pipeline-plan-runs-lines">material per line 2 × %d</small> <small class="pipeline-plan-runs-lines pipeline-plan-runs-consumer-runs">gross runs per line 2*1</small></li>`, alphaShared, alphaShared/2) +
		fmt.Sprintf(`<li><span class="pipeline-plan-runs-consumer-name">Beta Test Hull</span> <span class="pipeline-step-qty">%d</span> <small class="pipeline-plan-runs-lines pipeline-plan-runs-consumer-runs">gross runs per line 5</small></li>`, betaShared)
	consumerList := `<ul class="pipeline-step-inputs pipeline-plan-tip-inputs pipeline-plan-runs-consumers" aria-label="Downstream consumers">` + consumerItems + `</ul>`
	if !strings.Contains(sharedTooltip, consumerList) {
		t.Fatalf("shared Runs tooltip consumers missing:\nwant %s\nin   %s", consumerList, sharedTooltip)
	}
	consumers := step11ParseConsumerQuantities(t, sharedTooltip)
	if len(consumers) != 2 || consumers[0].name != "Alpha Test Hull" || consumers[0].qty != alphaShared ||
		consumers[1].name != "Beta Test Hull" || consumers[1].qty != betaShared {
		t.Fatalf("shared Runs tooltip consumers = %+v, want Alpha %d then Beta %d", consumers, alphaShared, betaShared)
	}
	var consumerTotal int64
	for _, consumer := range consumers {
		consumerTotal += consumer.qty
	}
	if consumerTotal != sharedNeed {
		t.Fatalf("shared Runs tooltip consumer total = %d, want %d", consumerTotal, sharedNeed)
	}
	if strings.Contains(sharedTooltip, "Final target demand") {
		t.Fatalf("intermediate Runs tooltip treated as final target: %s", sharedTooltip)
	}

	// Breakdown: shared sources row, step cards and inputs repeat the same gross
	// demand and live split without counting target consumers twice.
	sourceTable, sourceRows := step10BreakdownSources(t, breakdown)
	sharedSource, ok := sourceRows[step11SharedType]
	if !ok {
		t.Fatalf("Breakdown shared source row missing: %v", sourceRows)
	}
	if !step10SourceMade(t, sharedSource) {
		t.Fatal("Breakdown shared source checkbox is unchecked")
	}
	sharedCells := step10SourceCells(t, sourceTable, sharedSource)
	if got := step10IntText(t, step10SourceCell(t, sharedCells, "Used by targets", "Intermediate")); got != sharedNeed {
		t.Fatalf("Breakdown shared demand = %d, want %d", got, sharedNeed)
	}
	if got := step10IntText(t, step10SourceCell(t, sharedCells, "Gross runs")); got != sharedGrossRuns {
		t.Fatalf("Breakdown shared gross runs = %d, want %d", got, sharedGrossRuns)
	}
	if got := step10IntText(t, step10SourceCell(t, sharedCells, "Gross output")); got != sharedGrossOutput {
		t.Fatalf("Breakdown shared gross output = %d, want %d", got, sharedGrossOutput)
	}
	step10WantContains(t, "Breakdown shared left", step10SourceCell(t, sharedCells, "Left to make"),
		fmt.Sprint(sharedLiveRuns), fmt.Sprint(sharedLiveOutput))
	if got := step10SourceCell(t, sharedCells, "Source"); !strings.Contains(got, "Make") {
		t.Fatalf("Breakdown shared source = %q, want Make", got)
	}
	rawSource, ok := sourceRows[step11RawType]
	if !ok {
		t.Fatalf("Breakdown raw source row missing: %v", sourceRows)
	}
	if step10SourceMade(t, rawSource) {
		t.Fatal("Breakdown raw source checkbox is checked")
	}
	rawCells := step10SourceCells(t, sourceTable, rawSource)
	if got := step10IntText(t, step10SourceCell(t, rawCells, "Used by targets", "Intermediate")); got != rawGross {
		t.Fatalf("Breakdown raw gross demand = %d, want %d", got, rawGross)
	}
	if got := step10SourceCell(t, rawCells, "Source"); !strings.Contains(got, "Buy") {
		t.Fatalf("Breakdown raw source = %q, want Buy", got)
	}

	alphaCard := step10CardNamed(t, breakdown, "Alpha Test Hull")
	betaCard := step10CardNamed(t, breakdown, "Beta Test Hull")
	sharedCard := step10CardNamed(t, breakdown, "Shared Test Module")
	for _, check := range []struct {
		label, card, fact, want string
	}{
		{"alpha card", alphaCard, "Needed", fmt.Sprint(alphaRootRuns)},
		{"alpha card", alphaCard, "Gross", fmt.Sprint(alphaRootRuns)},
		{"alpha card", alphaCard, "Gross output", fmt.Sprint(alphaRootRuns)},
		{"beta card", betaCard, "Needed", fmt.Sprint(betaRootRuns)},
		{"beta card", betaCard, "Gross", fmt.Sprint(betaRootRuns)},
		{"beta card", betaCard, "Gross output", fmt.Sprint(betaRootRuns)},
		{"shared card", sharedCard, "Needed", fmt.Sprint(sharedNeed)},
		{"shared card", sharedCard, "Gross", fmt.Sprint(sharedNeed)},
		{"shared card", sharedCard, "Hangar", fmt.Sprint(step11SharedStock)},
		{"shared card", sharedCard, "Incoming", fmt.Sprint(step11SharedIncoming)},
		{"shared card", sharedCard, "Residual", fmt.Sprint(sharedLiveRemaining)},
		{"shared card", sharedCard, "Batch excess", fmt.Sprint(sharedLiveExcess)},
		{"shared card", sharedCard, "Gross output", fmt.Sprint(sharedGrossOutput)},
		{"shared card", sharedCard, "Requested", fmt.Sprint(sharedNeed)},
	} {
		if got := step4SitesFact(check.card, check.fact); got != check.want {
			t.Fatalf("Breakdown %s %s = %q, want %q", check.label, check.fact, got, check.want)
		}
	}
	if got := step4SitesInputQty(t, alphaCard, "Shared Test Module"); got != fmt.Sprint(alphaShared) {
		t.Fatalf("alpha card shared input = %q, want %d", got, alphaShared)
	}
	if got := step4SitesInputQty(t, betaCard, "Shared Test Module"); got != fmt.Sprint(betaShared) {
		t.Fatalf("beta card shared input = %q, want %d", got, betaShared)
	}
	if got := step10IntText(t, step4SitesInputQty(t, sharedCard, "Shared Test Raw")); got != rawGross {
		t.Fatalf("shared card raw input = %d, want %d", got, rawGross)
	}
	step10WantContains(t, "Breakdown shared card", step3Text(sharedCard),
		"Allocated stock 6 · incoming 10 (remaining 17 · batch excess 3)",
		"Left to make 2 runs · 20 left",
		"Shared Test Raw 3,960 left 480")

	// Purchase: one integer market row, exact multibuy leaf and a consumer
	// drill-down that agrees with Preparation and the raw allocation.
	purchaseItems := step10PurchaseItems(t, purchase)
	if len(purchaseItems) != 1 || purchaseItems[0].TypeID != step11RawType {
		t.Fatalf("Purchase items = %+v, want only raw type %d", purchaseItems, step11RawType)
	}
	step10WantPurchase(t, "Step11 Purchase raw", purchase, step11RawType, rawGross, rawHangar, step11RawIncoming, rawRemaining)
	step10PurchaseItemAbsent(t, "Step11 Purchase", purchase, step11SharedType)
	step10PurchaseItemAbsent(t, "Step11 Purchase", purchase, step11AlphaType)
	step10PurchaseItemAbsent(t, "Step11 Purchase", purchase, step11BetaType)
	multibuy := step10MultibuyLines(t, purchase)
	wantMultibuy := fmt.Sprintf("Shared Test Raw\t%d", rawRemaining)
	if len(multibuy) != 1 || multibuy[0] != wantMultibuy {
		t.Fatalf("Purchase multibuy = %v, want only %q", multibuy, wantMultibuy)
	}
	if strings.Contains(step10MultibuyText(t, purchase), ",") || strings.Contains(step10MultibuyText(t, purchase), ".") {
		t.Fatalf("Purchase multibuy is not a plain integer leaf: %q", step10MultibuyText(t, purchase))
	}
	consumerTable := step11PurchaseConsumerRows(t, purchase, step11RawType)
	if len(consumerTable.Rows) != 1 || len(consumerTable.Headers) != 8 {
		t.Fatalf("Purchase consumer table headers=%v rows=%v", consumerTable.Headers, consumerTable.Rows)
	}
	consumerCells := map[string]string{}
	for i, header := range consumerTable.Headers {
		consumerCells[step10NormalizeHeader(header)] = consumerTable.Rows[0][i]
	}
	if got := step10NormalizeHeader(consumerCells["consumer"]); got != "shared test module" {
		t.Fatalf("Purchase consumer name = %q, want Shared Test Module", consumerCells["consumer"])
	}
	for _, check := range []struct {
		field string
		want  int64
	}{
		{"gross", rawGross},
		{"live", rawLive},
		{"on hand", rawHangar},
		{"incoming", step11RawIncoming},
		{"net", rawRemaining},
	} {
		if got := step10IntText(t, consumerCells[check.field]); got != check.want {
			t.Fatalf("Purchase consumer %s = %d, want %d (row=%v)", check.field, got, check.want, consumerTable.Rows[0])
		}
	}
	if got := consumerCells["type"]; !strings.Contains(got, "Market") {
		t.Fatalf("Purchase consumer type = %q, want Market", got)
	}

	// Preparation: one flat table shows the item at its consuming site. The
	// site demand is conserved into local stock, remote stock / incoming and
	// remaining buy/make; transfers are the remote stock quantity only, not a
	// second copy of demand, and never replace future delivery evidence.
	if step10PrepHasUnresolved(t, preparation) {
		t.Fatalf("Preparation unexpectedly has unresolved rows: %s", step3Text(preparation))
	}
	if strings.Contains(preparation, "pipeline-prep-item") || strings.Contains(preparation, "Earlier jobs") {
		t.Fatal("Preparation still renders per-item panels or an earlier-jobs column")
	}
	rawRows := step11PrepRowsForItem(t, preparation, "Shared Test Raw")
	if len(rawRows) != 1 {
		t.Fatalf("raw Preparation site rows = %+v, want one", rawRows)
	}
	rawRow := rawRows[0]
	if got := step10IntText(t, step10PrepSiteValue(t, rawRow, "Needed")); got != rawLive {
		t.Fatalf("raw Preparation needed = %d, want %d", got, rawLive)
	}
	if got := step10IntText(t, step10PrepSiteValue(t, rawRow, "Stock here")); got != step11RawStockLocal {
		t.Fatalf("raw Preparation stock here = %d, want %d", got, step11RawStockLocal)
	}
	rawElsewhereInbound := step10PrepSiteValue(t, rawRow, "Stock elsewhere / inbound")
	for _, want := range []string{
		fmt.Sprintf("%d / %d", step11RawStockRemote, step11RawIncoming),
		fmt.Sprintf("Stock elsewhere · %d", step11RawStockRemote),
		step10StationBName, fmt.Sprint(step11RawStockRemote),
		fmt.Sprintf("Inbound · %d", step11RawIncoming),
		"future delivery", "active", "2026-12-21 12:00",
	} {
		if !strings.Contains(rawElsewhereInbound, want) {
			t.Fatalf("raw Preparation elsewhere/inbound = %q missing %q", rawElsewhereInbound, want)
		}
	}
	if got := step10PrepSiteValue(t, rawRow, "To buy"); got != fmt.Sprint(rawRemaining) {
		t.Fatalf("raw Preparation to buy = %q, want %d", got, rawRemaining)
	}
	if got := step10PrepSiteValue(t, rawRow, "To make"); got != "—" {
		t.Fatalf("raw Preparation to make = %q, want no make need", got)
	}
	rawTransfer := step10PrepSiteValue(t, rawRow, "Transfers")
	for _, want := range []string{fmt.Sprint(step11RawStockRemote), step10StationBName, step10StationAName, "Shared Test Module", "pending", "available now"} {
		if !strings.Contains(rawTransfer, want) {
			t.Fatalf("raw Preparation transfer = %q missing %q", rawTransfer, want)
		}
	}
	for _, unwanted := range []string{"1,980", fmt.Sprint(rawRemaining), fmt.Sprint(step11RawIncoming)} {
		if strings.Contains(rawTransfer, unwanted) {
			t.Fatalf("raw Preparation transfer %q repeated demand/inbound %q", rawTransfer, unwanted)
		}
	}
	rawStatus := step10PrepSiteValue(t, rawRow, "Status")
	for _, want := range []string{
		fmt.Sprintf("Shortage: buy %d", rawRemaining),
		fmt.Sprintf("Future delivery %d", step11RawIncoming),
		fmt.Sprintf("Transfer %d", step11RawStockRemote),
	} {
		if !strings.Contains(rawStatus, want) {
			t.Fatalf("raw Preparation status = %q missing %q", rawStatus, want)
		}
	}
	step10WantContains(t, "raw Preparation markup", rawRow.Raw,
		fmt.Sprintf(`<span class="pipeline-step-qty">%d</span>`, step11RawIncoming),
		fmt.Sprintf(`<span class="pipeline-step-qty">%d</span>`, step11RawStockRemote),
		`data-pipeline-plan-tip-trigger`, `data-pipeline-prep-cell="transfers"`)

	sharedRows := step11PrepRowsForItem(t, preparation, "Shared Test Module")
	if len(sharedRows) != 1 {
		t.Fatalf("shared Preparation site rows = %+v, want one", sharedRows)
	}
	sharedRow := sharedRows[0]
	if got := step10IntText(t, step10PrepSiteValue(t, sharedRow, "Needed")); got != sharedNeed {
		t.Fatalf("shared Preparation needed = %d, want %d", got, sharedNeed)
	}
	if got := step10PrepSiteValue(t, sharedRow, "To make"); got != fmt.Sprint(sharedLiveRemaining) {
		t.Fatalf("shared Preparation to make = %q, want %d", got, sharedLiveRemaining)
	}
	sharedElsewhereInbound := step10PrepSiteValue(t, sharedRow, "Stock elsewhere / inbound")
	for _, want := range []string{
		fmt.Sprintf("%d / %d", step11SharedStock, step11SharedIncoming),
		fmt.Sprintf("Stock elsewhere · %d", step11SharedStock),
		fmt.Sprint(step11SharedStock), step10StationBName,
		fmt.Sprintf("Inbound · %d", step11SharedIncoming),
		"future delivery", "active", "2026-12-21 12:00",
	} {
		if !strings.Contains(sharedElsewhereInbound, want) {
			t.Fatalf("shared Preparation elsewhere/inbound = %q missing %q", sharedElsewhereInbound, want)
		}
	}
	sharedTransfer := step10PrepSiteValue(t, sharedRow, "Transfers")
	for _, want := range []string{fmt.Sprint(step11SharedStock), step10StationBName, step10StationAName} {
		if !strings.Contains(sharedTransfer, want) {
			t.Fatalf("shared Preparation transfer = %q missing %q", sharedTransfer, want)
		}
	}
	for _, unwanted := range []string{"33", fmt.Sprint(sharedLiveRemaining), fmt.Sprint(step11SharedIncoming)} {
		if strings.Contains(sharedTransfer, unwanted) {
			t.Fatalf("shared Preparation transfer %q repeated demand/inbound %q", sharedTransfer, unwanted)
		}
	}
	sharedStatus := step10PrepSiteValue(t, sharedRow, "Status")
	for _, want := range []string{
		fmt.Sprintf("Shortage: make %d", sharedLiveRemaining),
		fmt.Sprintf("Future delivery %d", step11SharedIncoming),
		fmt.Sprintf("Transfer %d", step11SharedStock),
	} {
		if !strings.Contains(sharedStatus, want) {
			t.Fatalf("shared Preparation status = %q missing %q", sharedStatus, want)
		}
	}
	step10WantContains(t, "shared Preparation markup", sharedRow.Raw,
		fmt.Sprintf(`<span class="pipeline-step-qty">%d</span>`, step11SharedIncoming),
		fmt.Sprintf(`<span class="pipeline-step-qty">%d</span>`, step11SharedStock),
		`data-pipeline-plan-tip-trigger`, `data-pipeline-prep-cell="transfers"`)

	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("Step 11 cross-view test made %d outbound ESI calls", calls)
	}
}
