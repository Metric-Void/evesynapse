package pipelines

import (
	"fmt"
	stdhtml "html"
	"html/template"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func renderPlanTooltipTemplate(t *testing.T, v *view) string {
	t.Helper()
	raw, err := os.ReadFile("../templates/pipelines.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := template.Must(template.New("pipelines").Funcs(template.FuncMap{
		"battleNum":   func(v int64) string { return strconv.FormatInt(v, 10) },
		"geo":         func(prefix string, v int) string { return prefix },
		"sectiontabs": func(any) template.HTML { return "" },
	}).Parse(string(raw)))
	var out strings.Builder
	if err := tmpl.ExecuteTemplate(&out, "content", v); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func planPlainText(s string) string {
	for {
		before, after, ok := strings.Cut(s, "<")
		_, rest, ok2 := strings.Cut(after, ">")
		if !ok || !ok2 {
			break
		}
		s = before + " " + rest
	}
	return strings.Join(strings.Fields(stdhtml.UnescapeString(s)), " ")
}

// planHiddenTooltip returns the hidden content span carrying id. It walks
// balanced spans because ingredient rows contain their own spans.
func planHiddenTooltip(t *testing.T, fragment, id string) string {
	t.Helper()
	marker := fmt.Sprintf(`id="%s"`, id)
	if count := strings.Count(fragment, marker); count != 1 {
		t.Fatalf("hidden tooltip %q matched %d times, want 1", id, count)
	}
	index := strings.Index(fragment, marker)
	start := strings.LastIndex(fragment[:index], "<span")
	if start < 0 {
		t.Fatalf("hidden tooltip %q has no span start", id)
	}
	openEnd := strings.Index(fragment[start:], ">")
	if openEnd < 0 {
		t.Fatalf("hidden tooltip %q has an unterminated opening span", id)
	}
	opening := fragment[start : start+openEnd+1]
	if !strings.Contains(opening, `class="pipeline-plan-tip-content"`) || !strings.Contains(opening, " hidden") {
		t.Fatalf("tooltip %q is not hidden content: %s", id, opening)
	}
	depth, cursor := 0, start
	for {
		nextOpen := strings.Index(fragment[cursor:], "<span")
		nextClose := strings.Index(fragment[cursor:], "</span>")
		if nextClose < 0 {
			t.Fatalf("hidden tooltip %q has an unterminated span", id)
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

func TestPlanProductTooltipCarriesInputsAndBlockers(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	end := time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 1}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{{
			GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93001", LineKey: "step", Signature: "sig", ProductID: 93001, Runs: 10, Output: 200, Seconds: 1000},
			DisplayName: "Module", DisplayProductID: 93002, Name: "Module", Kind: "blueprint", Split: "10", Status: "not_started", State: "blocked",
			Shortened: true, ResidualRuns: 4, ResidualOutput: 80, ResidualSplit: "4",
			NeededAt: "Site A", Efficiency: &efficiencyView{ME: 2, TE: 4},
			Inputs: []inputView{{
				Name: "Tritanium", ProductID: 34, Quantity: 100,
				LiveQuantity: 40, LiveKnown: true, ProducerKey: "intermediate:93001", ProducerIndex: 0,
				Blocker: "buy 40", DestinationName: "Site A",
			}},
			Blockers: []string{"Tritanium: buy 40"},
			Jobs:     []jobEvidenceView{{JobID: 8, InstallerID: 4, Status: "ready", EndDate: end}},
		}}}},
	}
	html := renderPlanTooltipTemplate(t, v)

	for _, want := range []string{
		`class="pipeline-plan-product"`,
		`data-pipeline-plan-tip-trigger`,
		`aria-describedby="pipeline-plan-tip-intermediate:93001"`,
		`id="pipeline-plan-tip-intermediate:93001"`,
		`class="pipeline-plan-tip-content"`,
		`images.evetech.net/types/93002/icon?size=32`,
		`images.evetech.net/types/34/icon?size=32`,
		`<span>Tritanium</span>`,
		`<span class="pipeline-step-qty">100</span>`,
		`left 40`,
		`href="#pipeline-plan-key-intermediate%3a93001">made in this plan</a>`,
		`Needed at Site A`,
		`Effective ME 2% · TE 4%`,
		`pipeline-line-blockers`,
		`Tritanium: buy 40`,
		`pipeline-plan-status-facts`,
		`Blocked`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("plan tooltip template missing %q", want)
		}
	}
	productCell := html[strings.Index(html, `<td><span class="pipeline-anchor" id="pipeline-plan-key-intermediate:93001">`):]
	if end := strings.Index(productCell, "</td>"); end >= 0 {
		productCell = productCell[:end]
	}
	if got := strings.Count(productCell, "Needed at Site A"); got != 1 {
		t.Fatalf("shared destination must appear once in the product tooltip, got %d: %s", got, productCell)
	}
	if strings.Contains(productCell, "needed at Site A") {
		t.Fatalf("ingredient rows must not repeat the destination: %s", productCell)
	}

	// Ingredients and ingredient blockers are no longer rendered inline
	// above the hidden tooltip span, and selected jobs stay out of the Plan.
	hiddenAt := strings.Index(html, `class="pipeline-plan-tip-content"`)
	inline := html[:hiddenAt]
	for _, gone := range []string{"pipeline-line-inputs", "pipeline-line-blockers", "Tritanium: buy 40"} {
		if strings.Contains(inline, gone) {
			t.Fatalf("plan row still renders %q inline before the tooltip", gone)
		}
	}
	for _, gone := range []string{"ESI job #8", "installer 4", "pipeline-line-jobs"} {
		if strings.Contains(html, gone) {
			t.Fatalf("plan still renders removed job detail %q", gone)
		}
	}
	// The hidden tooltip content is a sibling of the trigger inside the
	// product cell, so it swaps with the Plan panel.
	triggerAt := strings.Index(html, `data-pipeline-plan-tip-trigger`)
	if triggerAt < 0 || triggerAt > hiddenAt {
		t.Fatal("tooltip trigger must precede its hidden content")
	}
}

func TestPlanProductWithoutInputsHasNoTooltipTrigger(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{{
			GrossLine:   pipeline.GrossLine{StepKey: "root:93001", LineKey: "step", Signature: "sig", ProductID: 93001, Runs: 1, Output: 1, Seconds: 100},
			DisplayName: "Module", DisplayProductID: 93002, Name: "Module", Kind: "blueprint", Split: "1", Status: "not_started", State: "actionable",
		}}}},
	}
	html := renderPlanTooltipTemplate(t, v)
	if strings.Contains(html, `class="pipeline-plan-product"`) {
		t.Fatal("a product with no inputs or blockers should not open an empty product tooltip")
	}
	if !strings.Contains(html, `class="pipeline-status is-not_started pipeline-plan-status"`) {
		t.Fatal("the manual status label remains a focusable status tooltip even without product inputs")
	}
	if !strings.Contains(html, "pipeline-line-name") {
		t.Fatal("plain product name missing")
	}
}

func TestPlanStockCellAndTooltipStayIndependentFromIngredients(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 1}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{{
			GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93001", LineKey: "step", Signature: "sig", ProductID: 93001, Runs: 10, Output: 200, Seconds: 1000},
			DisplayName: "Module", DisplayProductID: 93002, Name: "Module", Kind: "blueprint", Split: "10", Status: "not_started", State: "blocked",
			Inputs: []inputView{{
				Name: "Tritanium", ProductID: 34, Quantity: 100,
				LiveQuantity: 40, LiveKnown: true, ProducerKey: "intermediate:93001", ProducerIndex: 0,
				Blocker: "buy 40", DestinationName: "Site A",
			}},
			Blockers: []string{"Tritanium: buy 40"},
			Stock: stockView{
				Known: true, OnHand: 70, Incoming: 25,
				OnHandLocations:   []stockLocationView{{Location: "Home Raitaru", Quantity: 50}, {Location: "Station X", Quantity: 20}},
				IncomingLocations: []stockLocationView{{Location: "Station Y", Quantity: 25}},
			},
		}}}},
	}
	html := renderPlanTooltipTemplate(t, v)

	for _, want := range []string{
		`<th>Stock</th>`,
		`class="pipeline-plan-stock"`,
		`aria-describedby="pipeline-plan-stock-tip-intermediate:93001"`,
		`id="pipeline-plan-stock-tip-intermediate:93001"`,
		`>(70/25)</button>`,
		`Selected on-hand`,
		`Selected incoming (unfinished ESI output)`,
		`Home Raitaru`, `Station X`, `Station Y`,
		`Tritanium`, `buy 40`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("plan stock template missing %q", want)
		}
	}
	if strings.Contains(html, "<th>Gross output</th>") {
		t.Fatal("Plan table still renders a Gross output column")
	}

	ingredientAt := strings.Index(html, `id="pipeline-plan-tip-intermediate:93001"`)
	stockAt := strings.Index(html, `id="pipeline-plan-stock-tip-intermediate:93001"`)
	if ingredientAt < 0 || stockAt < 0 || ingredientAt > stockAt {
		t.Fatal("ingredient and stock hidden tooltip sources missing or out of order")
	}
	ingredientCell := html[ingredientAt:]
	if end := strings.Index(ingredientCell, "</td>"); end >= 0 {
		ingredientCell = ingredientCell[:end]
	}
	if strings.Contains(ingredientCell, "Selected on-hand") || strings.Contains(ingredientCell, "Home Raitaru") {
		t.Fatalf("ingredient tooltip leaked stock breakdown: %s", ingredientCell)
	}
	stockCell := html[stockAt:]
	if end := strings.Index(stockCell, "</td>"); end >= 0 {
		stockCell = stockCell[:end]
	}
	if strings.Contains(stockCell, "Tritanium") || strings.Contains(stockCell, "buy 40") {
		t.Fatalf("stock tooltip leaked ingredient details: %s", stockCell)
	}
}

func TestPlanStockCellShowsKnownEmptyAsZeroOverZero(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 1}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{{
			GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93001", LineKey: "step", Signature: "sig", ProductID: 93001, Runs: 1, Output: 1, Seconds: 100},
			DisplayName: "Module", DisplayProductID: 93002, Name: "Module", Kind: "blueprint", Split: "1", Status: "not_started", State: "actionable",
			Stock: stockView{Known: true},
		}}}},
	}
	html := renderPlanTooltipTemplate(t, v)
	for _, want := range []string{`>(0/0)</button>`, `pipeline-plan-stock-tip-intermediate:93001`, `<li class="muted">None</li>`} {
		if !strings.Contains(html, want) {
			t.Fatalf("known empty stock template missing %q", want)
		}
	}
}

func TestPlanManyJobsAllocationsAndConversionStayCompact(t *testing.T) {
	end := time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)
	queueJobs := make([]pipeline.Job, 0, 11)
	progress := map[int64]progressSummary{}
	for i := 1; i <= 11; i++ {
		queueJobs = append(queueJobs, pipeline.Job{
			ID:         int64(i),
			Definition: pipeline.Definition{Name: fmt.Sprintf("Queue job %d", i), Mode: "build_new"},
		})
		progress[int64(i)] = progressSummary{Total: 1}
	}
	lineJobs := make([]jobEvidenceView, 0, 11)
	provenance := make([]provenanceView, 0, 11)
	for i := 0; i < 11; i++ {
		jobID := int64(880001 + i)
		installerID := int64(990001 + i)
		priorJobID := int64(770001 + i)
		lineJobs = append(lineJobs, jobEvidenceView{JobID: jobID, InstallerID: installerID, Status: "ready", EndDate: end})
		provenance = append(provenance, provenanceView{
			Kind: "Incoming", TypeName: "Allocated Material", Quantity: int64(10 + i), Incoming: true,
			Source: "Provenance Warehouse", Destination: "Provenance Annex", Consumer: "Consumed Here", Transfer: true,
			JobID: jobID, InstallerID: installerID, PriorJobID: priorJobID, Status: "ready", Timing: "2026-12-21 09:30 UTC",
			JobList: []jobEvidenceView{{JobID: jobID, InstallerID: installerID, Status: "ready", EndDate: end}},
		})
	}
	line := lineView{
		GrossLine: pipeline.GrossLine{
			StepKey: "intermediate:16667", LineKey: "step", Signature: "sig", ProductID: 16667, TargetID: 4242,
			Runs: 5, Output: 200, Seconds: 108000,
		},
		DisplayName: "Unrefined Neo Mercurite", DisplayProductID: 29661, Name: "Neo Mercurite", Kind: "reaction",
		Split: "5", Status: "not_started", State: "blocked",
		Shortened: true, StockCovered: true, Covered: true,
		NeededAt: "Site A",
		Note:     "Saved historical note",
		Conversion: &conversionView{
			NormalFormula: 46176, RawFormula: 46199, RawProductID: 29661,
			RawQuantity: 5, Remainder: 2, Output: 200,
			RawName: "Unrefined Neo Mercurite", ScrapPct: "55",
			Byproducts: []recoveryView{{TypeID: 16675, Quantity: 475, Name: "Mercury"}},
		},
		Inputs: []inputView{
			{Name: "Tritanium", ProductID: 34, Quantity: 100, LiveQuantity: 30, LiveKnown: true, Blocker: "buy 30", DestinationName: "Site A"},
			{Name: "Pyerite", ProductID: 35, Quantity: 50, LiveQuantity: 50, LiveKnown: true, ProducerKey: "intermediate:93002", ProducerIndex: 0, DestinationName: "Site A"},
			{Name: "Mexallon", ProductID: 36, Quantity: 20, LiveQuantity: 0, LiveKnown: true, DestinationName: "Site A"},
		},
		Blockers:    []string{"Tritanium: buy 30"},
		Provenance:  provenance,
		Jobs:        lineJobs,
		SupplyFacts: true, Requested: 200, AllocatedHangar: 120, AllocatedIncoming: 80,
		Remaining: 0, BatchExcess: 20, LeftInPool: 5,
		Stock: stockView{
			Known: true, OnHand: 70, Incoming: 25,
			OnHandLocations:   []stockLocationView{{Location: "Home Raitaru", Quantity: 50}, {Location: "Station X", Quantity: 20}},
			IncomingLocations: []stockLocationView{{Location: "Incoming Dock", Quantity: 25}},
		},
	}
	v := &view{
		View: "plan", Revision: 3, Selected: queueJobs[0], PlanGroup: "grouped", Progress: progress, Jobs: queueJobs,
		LineGroups: []lineGroup{{Key: "basic_reactions", Label: "Basic reactions", Lines: []lineView{line}}},
	}
	rendered := renderPlanTooltipTemplate(t, v)
	if got := strings.Count(rendered, `<li class="pipeline-job`); got != 11 {
		t.Fatalf("queue jobs rendered = %d, want 11", got)
	}

	planStart := strings.Index(rendered, `id="pipeline-plan"`)
	if planStart < 0 {
		t.Fatal("Plan panel missing")
	}
	planEnd := strings.Index(rendered[planStart:], "</section>")
	if planEnd < 0 {
		t.Fatal("Plan panel end missing")
	}
	plan := rendered[planStart : planStart+planEnd]

	for _, gone := range []string{
		"ESI job #", "job #", "installer", "Supply used", "pipeline-line-jobs",
		"pipeline-line-provenance", "pipeline-line-facts", "pipeline-line-target",
		"target 4242", "Requested 200", "allocated stock", "allocated incoming",
		"remaining 0", "batch excess", "left in pool", "Provenance Warehouse",
		"Provenance Annex", "Consumed Here", "Allocated Material",
		`class="pipeline-conversion"`, `data-pipeline-disclosure="conversion:`,
		"supply lines",
	} {
		if strings.Contains(plan, gone) {
			t.Fatalf("Plan still renders removed detail %q", gone)
		}
	}
	for i := 0; i < 11; i++ {
		for _, id := range []int64{int64(880001 + i), int64(990001 + i), int64(770001 + i), 4242} {
			if strings.Contains(plan, strconv.FormatInt(id, 10)) {
				t.Fatalf("Plan still dumps identifier %d", id)
			}
		}
	}

	rowStart := strings.Index(plan, `<tr class="pipeline-line"`)
	if rowStart < 0 {
		t.Fatal("Plan line row missing")
	}
	rowEnd := strings.Index(plan[rowStart:], "</tr>")
	if rowEnd < 0 {
		t.Fatal("unterminated Plan line row")
	}
	row := plan[rowStart : rowStart+rowEnd+len("</tr>")]
	cellStart := strings.Index(row, "<td")
	cellEnd := strings.Index(row[cellStart:], "</td>")
	if cellStart < 0 || cellEnd < 0 {
		t.Fatal("Plan product cell missing")
	}
	productCell := row[cellStart : cellStart+cellEnd]

	for _, want := range []string{
		`images.evetech.net/types/29661/icon?size=32`,
		`<span class="pipeline-line-name">Unrefined Neo Mercurite</span>`,
		`Saved note: Saved historical note`,
		`class="pipeline-plan-product"`, "data-pipeline-plan-tip-trigger",
		`aria-describedby="pipeline-plan-tip-intermediate:16667"`,
	} {
		if !strings.Contains(productCell, want) {
			t.Fatalf("Plan product cell missing %q: %s", want, productCell)
		}
	}
	if strings.Contains(productCell, "pipeline-badge") {
		t.Fatalf("Plan product cell should stay icon, name and note only: %s", productCell)
	}
	for _, gone := range []string{">Covered</span>", ">Shortened</span>", "Fits stock", "<details", "<summary", "pipeline-line-target"} {
		if strings.Contains(productCell, gone) {
			t.Fatalf("Plan product cell still renders %q: %s", gone, productCell)
		}
	}
	statusStart := strings.Index(row, `class="pipeline-status is-`)
	statusEnd := strings.Index(row[statusStart:], "</td>")
	if statusStart < 0 || statusEnd < 0 {
		t.Fatalf("Plan status cell missing: %s", row)
	}
	statusCell := row[statusStart : statusStart+statusEnd]
	if !strings.Contains(statusCell, `class="pipeline-status is-not_started pipeline-plan-status"`) ||
		!strings.Contains(statusCell, `data-pipeline-plan-tip-trigger`) ||
		!strings.Contains(statusCell, `aria-describedby="pipeline-plan-status-tip-intermediate:16667"`) {
		t.Fatalf("Plan status cell should be one compact focusable label with a tooltip: %s", statusCell)
	}
	if strings.Contains(statusCell, "pipeline-badge") || strings.Contains(statusCell, "pipeline-state") {
		t.Fatalf("Plan status cell should have no visible duplicate state chips: %s", statusCell)
	}
	for _, want := range []string{"Manual status", "Fits stock"} {
		if !strings.Contains(statusCell, want) {
			t.Fatalf("Plan status tooltip missing %q: %s", want, statusCell)
		}
	}

	tooltipID := "pipeline-plan-tip-intermediate:16667"
	tooltip := planHiddenTooltip(t, productCell, tooltipID)
	tooltipText := planPlainText(tooltip)
	for _, want := range []string{
		"Unrefined input 5 × Unrefined Neo Mercurite",
		"Projected output 200 Neo Mercurite at 55% scrap efficiency",
		"Raw left over 2 × Unrefined Neo Mercurite",
		"Recoveries 475 × Mercury",
		"Tritanium", "left 30", "Tritanium: buy 30", "Needed at Site A",
		"Pyerite", "50", "made in this plan",
		"Mexallon", "20",
	} {
		if !strings.Contains(tooltipText, want) {
			t.Fatalf("hidden Plan product tooltip missing %q in %q", want, tooltipText)
		}
	}
	for _, gone := range []string{"Provenance Warehouse", "Provenance Annex", "Consumed Here", "Allocated Material", "installer", "ESI job #"} {
		if strings.Contains(tooltip, gone) {
			t.Fatalf("hidden Plan product tooltip leaked removed supply detail %q: %s", gone, tooltip)
		}
	}
	withoutTooltip := strings.Replace(plan, tooltip, "", 1)
	for _, fact := range []string{"Unrefined input", "Projected output", "Raw left over", "Recoveries", "scrap efficiency"} {
		if strings.Contains(planPlainText(withoutTooltip), fact) {
			t.Fatalf("conversion fact %q appears outside the hidden tooltip", fact)
		}
	}
	if strings.Contains(planPlainText(withoutTooltip), "Mercury") {
		t.Fatalf("conversion recovery leaked outside the hidden tooltip: %q", planPlainText(withoutTooltip))
	}

	for _, want := range []string{
		`class="pipeline-plan-stock"`, `>(70/25)</button>`,
		`id="pipeline-plan-stock-tip-intermediate:16667"`,
		"Selected on-hand", "Selected incoming (unfinished ESI output)",
		"Home Raitaru", "Station X", "Incoming Dock",
		"Left to make and Stock apply selected hangar stock and incoming ESI output in queue order; they never change your manual marks.",
	} {
		if !strings.Contains(plan, want) {
			t.Fatalf("Plan missing preserved stock detail or caption %q", want)
		}
	}
}

func TestPlanConversionAloneOpensProductTooltip(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 1}},
		LineGroups: []lineGroup{{Key: "gas", Label: "Gas", Lines: []lineView{{
			GrossLine:   pipeline.GrossLine{StepKey: "intermediate:17769", LineKey: "step", Signature: "sig", ProductID: 17769, Runs: 5, Output: 200, Seconds: 108000},
			DisplayName: "Unrefined Fluxed Condensates", DisplayProductID: 29659, Name: "Fluxed Condensates", Kind: "reaction",
			Split: "5", Status: "not_started", State: "actionable",
			Conversion: &conversionView{
				NormalFormula: 46173, RawFormula: 46201, RawProductID: 29659,
				RawQuantity: 5, Output: 200, RawName: "Unrefined Fluxed Condensates", ScrapPct: "55",
			},
		}}}},
	}
	rendered := renderPlanTooltipTemplate(t, v)
	rowStart := strings.Index(rendered, `<tr class="pipeline-line"`)
	rowEnd := strings.Index(rendered[rowStart:], "</tr>")
	if rowStart < 0 || rowEnd < 0 {
		t.Fatal("conversion-only Plan row missing")
	}
	row := rendered[rowStart : rowStart+rowEnd+len("</tr>")]
	cellStart := strings.Index(row, "<td")
	cellEnd := strings.Index(row[cellStart:], "</td>")
	productCell := row[cellStart : cellStart+cellEnd]
	for _, want := range []string{
		`class="pipeline-plan-product"`, "data-pipeline-plan-tip-trigger",
		`aria-describedby="pipeline-plan-tip-intermediate:17769"`,
		`id="pipeline-plan-tip-intermediate:17769"`, `class="pipeline-conversion-facts"`,
	} {
		if !strings.Contains(productCell, want) {
			t.Fatalf("conversion-only Plan product cell missing %q: %s", want, productCell)
		}
	}
	if strings.Contains(productCell, "<details") || strings.Contains(productCell, "<summary") {
		t.Fatalf("conversion-only Plan product cell has a nested disclosure: %s", productCell)
	}
	tooltip := planHiddenTooltip(t, productCell, "pipeline-plan-tip-intermediate:17769")
	tooltipText := planPlainText(tooltip)
	for _, want := range []string{
		"Unrefined input 5 × Unrefined Fluxed Condensates",
		"Projected output 200 Fluxed Condensates at 55% scrap efficiency",
	} {
		if !strings.Contains(tooltipText, want) {
			t.Fatalf("conversion-only hidden tooltip missing %q in %q", want, tooltipText)
		}
	}
	if strings.Contains(tooltipText, "Recoveries") {
		t.Fatalf("single-output conversion tooltip invented recoveries: %q", tooltipText)
	}
}

func TestPlanStatusTooltipHoldsSecondaryFactsAndTimestamps(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	line := func(key, name, status string, finished bool, covered, stockCovered, shortened bool, state string) lineView {
		view := lineView{
			GrossLine:   pipeline.GrossLine{StepKey: key, LineKey: "step", Signature: "sig-" + key, ProductID: 93001, Runs: 1, Output: 1, Seconds: 100},
			DisplayName: name, DisplayProductID: 93002, Name: name, Kind: "blueprint", Split: "1",
			Status: status, State: state, Covered: covered, StockCovered: stockCovered, Shortened: shortened,
			PlanToneText: "Started · stock short",
		}
		if status == "started" || status == "finished" {
			started := time.Date(2026, 12, 20, 21, 24, 0, 0, time.UTC)
			view.StartedAt = &started
			if finished {
				finishedAt := time.Date(2026, 12, 20, 22, 0, 0, 0, time.UTC)
				view.FinishedAt = &finishedAt
			}
		}
		return view
	}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 1}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{
			line("intermediate:1", "Incoming row", "not_started", false, true, false, false, "covered"),
			line("intermediate:2", "Stock row", "not_started", false, false, true, false, "covered"),
			line("intermediate:3", "Short row", "not_started", false, false, false, true, "blocked"),
			line("intermediate:4", "Finished row", "finished", true, true, false, false, "finished"),
			line("intermediate:5", "Started row", "started", false, true, false, false, "running"),
		}}},
	}
	rendered := renderPlanTooltipTemplate(t, v)
	rows := make([][2]string, 0, 5)
	rest := rendered
	for {
		start := strings.Index(rest, `<tr class="pipeline-line"`)
		if start < 0 {
			break
		}
		end := strings.Index(rest[start:], "</tr>")
		if end < 0 {
			t.Fatal("unterminated Plan row")
		}
		row := rest[start : start+end+len("</tr>")]
		rest = rest[start+end+len("</tr>"):]
		cellStart := strings.Index(row, "<td")
		cellEnd := strings.Index(row[cellStart:], "</td>")
		if cellStart < 0 || cellEnd < 0 {
			t.Fatal("missing product cell")
		}
		product := row[cellStart : cellStart+cellEnd]
		statusStart := strings.Index(row, `class="pipeline-status`)
		if statusStart < 0 {
			t.Fatal("missing status cell")
		}
		statusEnd := strings.Index(row[statusStart:], "</td>")
		if statusEnd < 0 {
			t.Fatal("unterminated status cell")
		}
		rows = append(rows, [2]string{product, row[statusStart : statusStart+statusEnd]})
	}
	if len(rows) != 5 {
		t.Fatalf("Plan rows = %d, want 5", len(rows))
	}
	for _, state := range []string{"covered", "blocked", "finished", "running"} {
		if !strings.Contains(rendered, `data-pipeline-line-state="`+state+`"`) {
			t.Fatalf("status sorting attribute for state %q missing", state)
		}
	}
	for i, cells := range rows {
		if strings.Contains(cells[0], "pipeline-badge") {
			t.Fatalf("row %d product cell still carries a badge: %s", i, cells[0])
		}
		statusCell := cells[1]
		hiddenAt := strings.Index(statusCell, `<span class="pipeline-plan-tip-content"`)
		if hiddenAt < 0 {
			t.Fatalf("row %d status cell missing its hidden tooltip: %s", i, statusCell)
		}
		visible := statusCell[:hiddenAt]
		for _, gone := range []string{"pipeline-badge", "pipeline-state", "Running", "Covered", "Fits stock", "Shortened"} {
			if strings.Contains(visible, gone) {
				t.Fatalf("row %d status cell shows duplicate/secondary fact %q: %s", i, gone, visible)
			}
		}
		if !strings.Contains(visible, "pipeline-plan-status") || !strings.Contains(visible, "data-pipeline-plan-tip-trigger") {
			t.Fatalf("row %d status label is not a focusable tooltip trigger: %s", i, visible)
		}
	}
	// State, finish/supply detail and timestamps live in the shared tooltip.
	if !strings.Contains(rows[0][1], `<dt>State</dt><dd>Covered</dd>`) {
		t.Fatalf("covered state missing from tooltip: %s", rows[0][1])
	}
	if !strings.Contains(rows[1][1], "Fits stock: hangar stock alone covers this step") || strings.Contains(rows[1][1], "Shortened:") {
		t.Fatalf("fits-stock tooltip wrong: %s", rows[1][1])
	}
	if !strings.Contains(rows[2][1], "Shortened: supply shortens this step") {
		t.Fatalf("shortened tooltip wrong: %s", rows[2][1])
	}
	if !strings.Contains(rows[3][1], "Covered: selected stock or incoming supply covers this step") ||
		!strings.Contains(rows[3][1], `data-local-time="2026-12-20T21:24:00Z"`) ||
		!strings.Contains(rows[3][1], `datetime="2026-12-20T22:00:00Z"`) ||
		!strings.Contains(rows[3][1], `data-local-time="2026-12-20T22:00:00Z"`) {
		t.Fatalf("finished tooltip timestamps/facts wrong: %s", rows[3][1])
	}
	// A started blue row with incoming-covered output has no green Covered badge.
	if strings.Contains(rows[4][1], "pipeline-badge is-covered") ||
		!strings.Contains(rows[4][1], `<dt>State</dt><dd>Running</dd>`) ||
		!strings.Contains(rows[4][1], "Covered: selected stock or incoming supply covers this step") ||
		!strings.Contains(rows[4][1], `data-local-time="2026-12-20T21:24:00Z"`) {
		t.Fatalf("started covered row tooltip wrong: %s", rows[4][1])
	}
}

func TestPlanStatusTooltipSeparatesStockCoverageFromFinishEligibility(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	base := func(key, name string) lineView {
		return lineView{
			GrossLine:   pipeline.GrossLine{StepKey: key, LineKey: "step", Signature: "sig-" + key, ProductID: 93001, Runs: 1, Output: 1, Seconds: 100},
			DisplayName: name, DisplayProductID: 93002, Name: name, Kind: "blueprint", Split: "1",
			Status: "not_started", PlanToneText: "Covered · no remaining runs",
		}
	}
	incoming := base("intermediate:1", "Incoming")
	incoming.State = "covered"
	incoming.Covered = true
	incoming.FinishReason = "2 covered by incoming production"
	downstream := base("intermediate:2", "Downstream covered")
	downstream.State = "covered"
	downstream.Covered = true
	downstream.StockCovered = false
	downstream.FinishEligible = true
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 2}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{incoming, downstream}}},
	}
	rendered := renderPlanTooltipTemplate(t, v)
	rows := strings.Split(rendered, `<tr class="pipeline-line"`)[1:]
	if len(rows) != 2 {
		t.Fatalf("Plan rows = %d, want 2", len(rows))
	}
	if !strings.Contains(rows[0], "<dt>Finish</dt><dd>Needs: 2 covered by incoming production</dd>") ||
		strings.Contains(rows[0], "Eligible:") {
		t.Fatalf("incoming row tooltip wrong: %s", rows[0])
	}
	if !strings.Contains(rows[1], "<dt>Finish</dt><dd>Eligible: nothing left to make or receive.</dd>") ||
		strings.Contains(rows[1], "Fits stock:") || strings.Contains(rows[1], "Needs:") {
		t.Fatalf("downstream-covered finish row tooltip wrong: %s", rows[1])
	}
}

func TestPlanProductTooltipEfficiencyOnlyBlueprintAndSharedNeededAt(t *testing.T) {
	steps := []pipeline.Step{
		{Key: "intermediate:1", ProductID: 93001, Kind: "blueprint", ME: 2, TE: 4},
		{Key: "intermediate:2", ProductID: 93002, Kind: "reaction"},
	}
	lines := []lineView{
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:1", LineKey: "step", Signature: "sig1", ProductID: 93001, Runs: 1, Output: 1},
			DisplayName: "Invented Module", DisplayProductID: 93001, Name: "Invented Module", Kind: "blueprint", Split: "1", Status: "not_started", State: "actionable"},
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:2", LineKey: "step", Signature: "sig2", ProductID: 93002, Runs: 1, Output: 1},
			DisplayName: "Reaction Product", DisplayProductID: 93002, Name: "Reaction Product", Kind: "reaction", Split: "1", Status: "not_started", State: "actionable"},
	}
	applyLineNamesAndConversions(lines, steps, map[int64]string{93001: "Invented Module", 93002: "Reaction Product"})
	if lines[0].Efficiency == nil || lines[0].Efficiency.ME != 2 || lines[0].Efficiency.TE != 4 {
		t.Fatalf("blueprint efficiency = %+v, want ME 2 TE 4", lines[0].Efficiency)
	}
	if lines[1].Efficiency != nil {
		t.Fatalf("reaction step must not carry manufacturing efficiency: %+v", lines[1].Efficiency)
	}
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress:   map[int64]progressSummary{5: {Total: 2}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: lines}},
	}
	html := renderPlanTooltipTemplate(t, v)
	for _, want := range []string{
		`aria-describedby="pipeline-plan-tip-intermediate:1"`,
		`Effective ME 2% · TE 4%`,
		`<strong class="pipeline-plan-tip-title">Invented Module</strong>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("efficiency-only blueprint tooltip missing %q", want)
		}
	}
	if strings.Contains(html, `aria-describedby="pipeline-plan-tip-intermediate:2"`) ||
		strings.Count(html, "Effective ME") != 1 {
		t.Fatalf("reaction step should not show manufacturing efficiency: %s", html)
	}

	// Two ingredients of one blueprint share a single destination mention.
	gross := pipeline.Layout{
		Steps: []pipeline.Step{{
			Key: "target:1", TargetID: 1, ProductID: 93001, Kind: "blueprint", Root: true, TargetIDs: []int64{1},
			Site: pipeline.Site{ID: 42, Name: "Home Raitaru"},
		}},
		Edges: []pipeline.Edge{
			{ConsumerKey: "target:1", ProductID: 34, Quantity: 10},
			{ConsumerKey: "target:1", ProductID: 35, Quantity: 20},
		},
	}
	projection := &pipeline.JobProjection{
		Gross: gross,
		Steps: map[string]pipeline.StepProjection{
			"target:1": {
				StepKey: "target:1", ProductID: 93001, SiteID: 42, LocationID: 42,
				Gross: pipeline.StepSupplyQuantities{StepKey: "target:1", Requested: 1, Runs: 1, Output: 1},
				Live:  pipeline.StepSupplyQuantities{StepKey: "target:1", Requested: 1, Runs: 1, Output: 1},
			},
		},
	}
	got := []lineView{{GrossLine: pipeline.GrossLine{StepKey: "target:1", LineKey: "step", Signature: "sig", ProductID: 93001, TargetID: 1, Runs: 1, Output: 1}}}
	names := map[int64]string{93001: "Invented Hull", 34: "Tritanium", 35: "Pyerite"}
	applyLineNamesAndConversions(got, gross.Steps, names)
	applyQueuePlanData(got, projection, names, map[int64]string{42: "Home Raitaru"})
	if len(got[0].Inputs) != 2 || got[0].NeededAt != "Home Raitaru" {
		t.Fatalf("shared destination = %q inputs=%d, want Home Raitaru with two inputs", got[0].NeededAt, len(got[0].Inputs))
	}
	if got[0].Efficiency == nil || got[0].Efficiency.ME != 0 || got[0].Efficiency.TE != 0 {
		t.Fatalf("zero-but-applicable blueprint efficiency = %+v", got[0].Efficiency)
	}
}
