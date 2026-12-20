package pipelines

import (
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
		`needed at Site A`,
		`pipeline-line-blockers`,
		`Tritanium: buy 40`,
		`pipeline-state is-blocked`,
		`Blocked`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("plan tooltip template missing %q", want)
		}
	}

	// Ingredients and ingredient blockers are no longer rendered inline
	// above the hidden tooltip span.
	hiddenAt := strings.Index(html, `class="pipeline-plan-tip-content"`)
	inline := html[:hiddenAt]
	for _, gone := range []string{"pipeline-line-inputs", "pipeline-line-blockers", "Tritanium: buy 40"} {
		if strings.Contains(inline, gone) {
			t.Fatalf("plan row still renders %q inline before the tooltip", gone)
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
	if strings.Contains(html, "data-pipeline-plan-tip-trigger") {
		t.Fatal("a product with no inputs or blockers should not open an empty tooltip")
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
