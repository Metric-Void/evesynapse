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
		"final outputs at stored Jita IV-4 best sell",
		"inputs at each material's configured price source",
		"final outputs use stored Jita IV-4 best sell market prices",
		"Jita Sell, Jita Buy, Estimated Price (The Forge Mark) or Fixed Price",
		"destination structure courier when enabled",
		"compressed gas rounds once per plan and destination",
		"expected invention materials",
		"manufacturing, reaction or invention installation fees when available",
		"profit is value minus cost and rate is profit divided by cost",
		"Before market taxes, freight, PI customs and BPC costs; copying fees and invention installation fees that are unavailable or lack a saved invention site are excluded.",
		`data-pipeline-card-remainder="2"`,
		`data-pipeline-card-total`, "(x20)",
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
	if !strings.Contains(rendered, `data-pipeline-card-product="92001"`) || !strings.Contains(rendered, "(x1)") {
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

func TestTargetCardsRenderCompactControlsScienceAndNewJobFallback(t *testing.T) {
	selected := &view{
		View: "plan", Revision: 4, Name: "Fleet hulls", Mode: "build_new",
		ReapplyToken: "defaults-token",
		Selected: pipeline.Job{
			ID: 1, Name: "Fleet hulls", Mode: "build_new",
			Targets: []pipeline.Target{
				{ID: 1, ProductID: 587, RecipeKind: "blueprint", RecipeID: 691, RunsPerLine: 6, Lines: 4, RemainderRuns: 2},
				{ID: 2, ProductID: 11400, RecipeKind: "reaction", RecipeID: 11401, RunsPerLine: 1, Lines: 1},
			},
		},
		TargetRows: []targetFormRow{
			{
				ID: "1", ProductID: "587", ProductName: "Rifter", Kind: "blueprint", RecipeID: "691",
				Runs: "6", Lines: "4", MaterialEfficiency: "8", FacilityID: "0", Decryptor: "", Inventable: true,
				Origins: []originOption{{ID: 30752, Name: "Intact Relic", CanCopy: true}, {ID: 30754, Name: "Wrecked Relic", CanCopy: false}},
				Card: targetCardView{
					ME: "4", TE: "14", SiteName: "Beta Raitaru", HullID: 35825,
					SiteTooltip:   "Beta Raitaru · TE 15% · ME 2.98%",
					DecryptorName: "Accelerant Decryptor", DecryptorID: 34201,
					DecryptorTooltip: "Accelerant Decryptor · runs +1 · TE +10% · ME +2%",
					Sites: []siteOption{
						{ID: 1, Name: "Alpha Raitaru", HullID: 35825, Material: 0.99, Time: 0.85},
						{ID: 2, Name: "Beta Raitaru", HullID: 43855, Material: 0.9702, Time: 0.85},
					},
				},
			},
			{
				ID: "2", ProductID: "11400", ProductName: "Jaguar", Kind: "reaction", RecipeID: "11401",
				Runs: "1", Lines: "1", Card: targetCardView{Sites: []siteOption{{ID: 1, Name: "Alpha Raitaru"}}},
			},
		},
		Decryptors: []pipeline.Decryptor{{TypeID: 34201, Name: "Accelerant Decryptor", MaterialDelta: 2, TimeDelta: 10, RunsDelta: 1}},
	}
	rendered := stdhtml.UnescapeString(renderPlanTooltipTemplate(t, selected))
	for _, want := range []string{
		`id="pipeline-target-1"`, `data-pipeline-card-id="1"`,
		`name="target_facility"`, `name="target_decryptor"`, `name="target_me"`, `name="target_te"`,
		`name="target_origin"`, `name="target_science_mode"`,
		`type="hidden" name="product_id" value="587"`, `type="hidden" name="recipe_kind" value="blueprint"`, `type="hidden" name="recipe_id" value="691"`,
		`placeholder="4"`, `placeholder="14"`, `value="8"`, `max="10"`, `max="20"`,
		`pipeline-card-field-compact`, `(x20)`, `data-pipeline-card-total`,
		`<option value="0" selected data-tooltip="Automatic">Automatic</option>`,
		`data-tooltip="Alpha Raitaru · TE 15% · ME 1%"`, `>Alpha Raitaru</option>`,
		`data-tooltip="Beta Raitaru · TE 15% · ME 2.98%"`, `>Beta Raitaru</option>`,
		`https://images.evetech.net/types/35825/icon?size=32`, `https://images.evetech.net/types/34201/icon?size=32`,
		`title="Beta Raitaru · TE 15% · ME 2.98%"`,
		`title="Accelerant Decryptor · runs +1 · TE +10% · ME +2%"`,
		`data-resolved-tooltip="Beta Raitaru · TE 15% · ME 2.98%"`,
		`data-resolved-tooltip="Accelerant Decryptor · runs +1 · TE +10% · ME +2%"`,
		`data-tooltip="Accelerant Decryptor · runs +1 · TE +10% · ME +2%"`,
		`data-pipeline-card-menu="site"`, `data-pipeline-card-menu="decryptor"`,
		`data-pipeline-card-remove`, `data-pipeline-job-settings`, `name="name"`, `name="mode"`,
		`Reapply defaults`, `data-pipeline-reapply=`, `data-pipeline-reapply-clear=`,
		`name="action" value="reapply"`, `name="token" value="defaults-token"`,
		`name="clear_overrides" value="1"`, `Clear overrides & choices`,
		`data-hull-id="35825"`, `data-hull-id="43855"`, `data-copied-icon="35825"`,
		`data-initial-value="0"`, `data-resolved-name="Beta Raitaru"`, `data-resolved-name="Accelerant Decryptor"`,
		`form="pipeline-delete-form"`, `id="pipeline-delete-form"`, `data-delete-job`,
		`data-target-origin`, `data-target-science`, `data-pipeline-card-science`,
		`data-can-copy="true"`, `data-can-copy="false"`, `>Intact Relic</option>`, `>Wrecked Relic</option>`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("selected card page missing %q", want)
		}
	}
	for _, unwanted := range []string{
		`pipeline-card-advanced`, `data-pipeline-card-move`, `>Advanced</summary>`,
		`name="product_id" min=`, `name="recipe_id" min=`,
		`class="pipeline-card-menus"`, `preview=1`, `pipeline-reapply-preview`,
		`Reapply copied defaults`, `pipeline-preview-table`,
		`name="action" value="create_plan"`, `>Create plan</button>`,
		`data-tooltip-suffix`,
	} {
		if strings.Contains(rendered, unwanted) {
			t.Fatalf("selected card page still renders %q", unwanted)
		}
	}
	if strings.Contains(rendered, `<section class="l-panel pipeline-editor">`) {
		t.Fatal("selected job still renders the duplicate bottom Final products editor")
	}
	// The reaction row hides efficiency and invention controls visually, but
	// still posts aligned values for every target field array.
	reactionAt := strings.Index(rendered, `id="pipeline-target-2"`)
	if reactionAt < 0 {
		t.Fatal("reaction card missing")
	}
	reaction := rendered[reactionAt:]
	if !strings.Contains(reaction, `data-target-efficiency hidden`) &&
		!strings.Contains(reaction, `data-target-efficiency="" hidden`) {
		t.Fatalf("reaction efficiency controls are not hidden: %s", reaction[:400])
	}
	if !strings.Contains(reaction, `data-pipeline-card-menu="decryptor" data-target-decryptor title="Copied default" hidden`) {
		t.Fatal("non-inventable reaction does not hide its decryptor control")
	}
	if !strings.Contains(reaction, `data-pipeline-card-science hidden`) {
		t.Fatal("non-inventable reaction does not hide its science row")
	}
	// A new job still gets the legacy search and manual-entry editor.
	newJob := &view{View: "plan", Revision: 1, Name: "", Mode: "build_new", Search: "Rifter"}
	newRendered := stdhtml.UnescapeString(renderPlanTooltipTemplate(t, newJob))
	for _, want := range []string{`<section class="l-panel pipeline-editor">`, "<h2>New job</h2>",
		`class="pipeline-search"`, `id="pipeline-find"`, `data-pipeline-targets`, `data-pipeline-add`,
		`Enter a target manually`, `value="create"`, `>Create job</button>`,
		`name="action" value="create_plan"`, `>Create plan</button>`} {
		if !strings.Contains(newRendered, want) {
			t.Fatalf("new job page missing %q", want)
		}
	}
	if createPos, planPos := strings.Index(newRendered, `>Create job</button>`), strings.Index(newRendered, `>Create plan</button>`); createPos < 0 || planPos <= createPos {
		t.Fatal("Create job must remain the first submit button so Enter creates a job")
	}
	if strings.Contains(newRendered, `data-pipeline-cards-panel`) {
		t.Fatal("new job page renders target cards before the job exists")
	}
}
