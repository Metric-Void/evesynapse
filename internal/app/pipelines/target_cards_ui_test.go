package pipelines

import (
	stdhtml "html"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestTargetCardRemainderTotalsAndSplitText(t *testing.T) {
	row := targetFormRow{Runs: "6", Lines: "4"}
	if got := row.TotalRuns(); got != 24 {
		t.Fatalf("TotalRuns = %d, want 24", got)
	}
	if got := row.TotalRunsWithRemainder(2); got != 20 {
		t.Fatalf("TotalRunsWithRemainder(2) = %d, want 20", got)
	}
	if got := row.RunsSplit(2); got != "3 × 6 + 2" {
		t.Fatalf("RunsSplit(2) = %q, want %q", got, "3 × 6 + 2")
	}
	if got := row.RunsSplit(0); got != "4 × 6" {
		t.Fatalf("RunsSplit(0) = %q, want %q", got, "4 × 6")
	}
	single := targetFormRow{Runs: "6", Lines: "1"}
	if got := single.TotalRunsWithRemainder(2); got != 2 {
		t.Fatalf("single-line remainder total = %d, want 2", got)
	}
	if got := single.RunsSplit(2); got != "2" {
		t.Fatalf("single-line remainder split = %q, want %q", got, "2")
	}
	for _, bad := range []int64{-1, 6, 9} {
		if got := row.TotalRunsWithRemainder(bad); got != 24 {
			t.Fatalf("invalid remainder %d total = %d, want even split 24", bad, got)
		}
		if got := row.RunsSplit(bad); got != "4 × 6" {
			t.Fatalf("invalid remainder %d split = %q, want even split", bad, got)
		}
	}
	if got := (targetFormRow{Runs: "0", Lines: "4"}).TotalRuns(); got != 0 {
		t.Fatalf("invalid runs total = %d, want 0", got)
	}
}

func TestProfitSummaryRendersPartialFiguresWithMissingAndMethod(t *testing.T) {
	v := &view{
		View: "plan", Revision: 3, Name: "Fleet hulls", Mode: "build_new",
		Selected: pipeline.Job{
			ID: 1, Name: "Fleet hulls", Mode: "build_new",
			Targets: []pipeline.Target{{
				ID: 1, ProductID: 587, RecipeKind: "blueprint", RecipeID: 691,
				RunsPerLine: 6, Lines: 4, RemainderRuns: 2,
			}},
		},
		TargetRows: []targetFormRow{{
			ID: "1", ProductID: "587", ProductName: "Rifter", Kind: "blueprint", RecipeID: "691",
			Runs: "6", Lines: "4",
		}},
		Profit: profitView{
			Cost: "41.18 ISK", Value: "100.00 ISK", Profit: "—", Rate: "—",
			Missing: "Some facilities lack stored fee data.",
		},
	}
	rendered := stdhtml.UnescapeString(renderPlanTooltipTemplate(t, v))
	for _, want := range []string{
		`data-pipeline-profit`, `aria-label="Job financial summary"`,
		"41.18 ISK", "100.00 ISK", "—",
		`data-pipeline-profit-missing`, "Some facilities lack stored fee data.",
		`class="pipeline-profit-help"`, "How this is calculated",
		"stored Jita IV-4 best sells value inputs and final outputs",
		"expected invention materials",
		"manufacturing or reaction installation fees",
		"profit is value minus cost and rate is profit divided by cost",
		"Before market taxes, freight, PI customs and BPC costs.",
		`data-pipeline-card-remainder="2"`,
		`data-pipeline-card-total`, ">20<",
		"Split 3 × 6 + 2 · 20 total",
		"Changing runs or lines evens this split.",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered job header/cards missing %q", want)
		}
	}
	// A new target row (no saved target match, so the template's remainder
	// variable stays its initial zero) must still render without a type error.
	v.TargetRows = append(v.TargetRows, targetFormRow{
		ProductID: "92001", ProductName: "New product", Kind: "blueprint", RecipeID: "91001",
		Runs: "1", Lines: "1",
	})
	rendered = stdhtml.UnescapeString(renderPlanTooltipTemplate(t, v))
	if !strings.Contains(rendered, `data-pipeline-card-product="92001"`) || !strings.Contains(rendered, ">1<") {
		t.Fatal("a new target card did not render with an initial zero remainder")
	}

	// A partial summary keeps unknown formatted fields as an em dash next
	// to the values that are known, rather than hiding the whole block.
	missingBare := profitView{Cost: "10.00 ISK"}
	v.Profit = missingBare
	rendered = stdhtml.UnescapeString(renderPlanTooltipTemplate(t, v))
	costAt := strings.Index(rendered, `pipeline-profit-cost"><dt>Cost</dt><dd>10.00 ISK</dd>`)
	if costAt < 0 {
		t.Fatal("known cost is not rendered")
	}
	for _, label := range []string{"pipeline-profit-value", "pipeline-profit-profit", "pipeline-profit-rate"} {
		at := strings.Index(rendered, label)
		if at < 0 || !strings.Contains(rendered[at:at+120], "<dd>—</dd>") && !strings.Contains(rendered[at:at+180], "<dd>—") {
			t.Fatalf("unknown %s figure is not an em dash: %s", label, rendered[at:at+120])
		}
	}
}
