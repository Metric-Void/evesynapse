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
