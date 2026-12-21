package pipelines

import (
	"html/template"
	"os"
	"strconv"
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func renderInventionOpsForTest(t *testing.T, v *view) string {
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

func inventionOpsTestScience() scienceView {
	copyReq := scienceRow{
		ScienceRequirement: pipeline.ScienceRequirement{
			StepKey: "target:7", Mode: "copy",
			ProductID: 11400, RecipeID: 11401, OriginID: 691, DecryptorID: 34201,
			CanCopy: true, Probability: .36, BaseProbability: .30, ProbabilityMultiplier: 1.2,
			ExpectedAttempts: 2.78, ExpectedSuccesses: 1, RunsPerCopy: 2, RequiredCopies: 1,
			SpareRuns: 1, Attempts: 3, SourceRuns: 2, CopySeconds: 120, InventionSeconds: 3600,
			ME: 4, TE: 14, EffectiveME: 4, EffectiveTE: 14,
			Materials: []pipeline.ScienceMaterial{{TypeID: 20172, PerAttempt: 2, Quantity: 6, Expected: 1.67}},
		},
		Name: "Jaguar", OriginName: "Rifter Blueprint", DecryptorName: "Accelerant Decryptor",
		ProbabilityPercent: "36%", BaseProbabilityPercent: "30%",
		MaterialDelta: 2, TimeDelta: 10, RunsDelta: 1, BaseRuns: 1,
		ExpectedCost: "702,777.78 ISK", AttemptCost: "253,000.00 ISK",
		SuggestedCost: "759,000.00 ISK", PerSuccessCost: "702,777.78 ISK",
		Inputs: []purchaseRow{{
			TypeID: 20172, Name: "Datacore A", PerAttempt: 2, Quantity: 6, Expected: 1.67,
			UnitPrice: "1,000.00 ISK", TotalPrice: "6,000.00 ISK",
		}},
	}
	existingReq := scienceRow{
		ScienceRequirement: pipeline.ScienceRequirement{
			StepKey: "target:8", Mode: "existing", ProductID: 11401,
			RequiredCopies: 2, RunsPerCopy: 5, ME: 2, TE: 4, EffectiveME: 2, EffectiveTE: 4,
			Warning: "Selected decryptor is unavailable.",
		},
		Name: "Jaguar Blueprint Copy",
	}
	t3Req := scienceRow{
		ScienceRequirement: pipeline.ScienceRequirement{
			StepKey: "target:9", Mode: "invent", ProductID: 29984, Relic: true,
			Warning: "Invention probability is unavailable.",
		},
		Name: "Tengu",
	}
	return scienceView{T2: []scienceRow{copyReq, existingReq}, T3: []scienceRow{t3Req}}
}

func TestPlanInventionOpsGroupManualProgressAndCopiesOnly(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "T2 wing", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 9, Selected: job, PlanGroup: "grouped", PlanSort: "actionable",
		Progress: map[int64]progressSummary{5: {Total: 2, Started: 1}},
		Science:  inventionOpsTestScience(),
		InventionOps: []inventionOpView{
			{Key: "invention:v1;product=11400;recipe=11401;origin=691;decryptor=34201;mode=copy", Name: "Jaguar", Status: "not_started", Attempts: "3 attempts", Copies: "1 copy", RunsPerCopy: "2 runs", Duration: "1 h inventing + 2 m copying", Detail: "Copy source then invent · Inputs: 6 Datacore A", TypeID: 11400},
			{Key: "invention:v1;product=29984;recipe=29985;origin=30752;decryptor=0;mode=invent", Name: "Tengu", Status: "started", Attempts: "4 attempts", Copies: "1 copy", RunsPerCopy: "20 runs", Duration: "2 h", Detail: "Invent · Relic Intact Hull Section", TypeID: 29984},
			{Key: "invention:v1;product=29990;recipe=29991;origin=30753;decryptor=0;mode=invent", Name: "Loki", Status: "paused", Attempts: "2 attempts", Copies: "1 copy", RunsPerCopy: "10 runs", Duration: "1 h 30 m", Detail: "Invent · Defensive Subsystem", TypeID: 29990},
			{Key: "invention:v1;product=29988;recipe=29989;origin=30754;decryptor=0;mode=invent", Name: "Proteus", Status: "finished", Attempts: "1 attempt", Copies: "1 copy", RunsPerCopy: "1 run", Duration: "45 m", Detail: "Invent · Offensive Subsystem", TypeID: 29988},
		},
	}
	html := renderInventionOpsForTest(t, v)

	for _, want := range []string{
		`class="mk-table pipeline-lines pipeline-invention-ops"`,
		`data-pipeline-group data-pipeline-group-key="invention" id="pipeline-group-invention"`,
		`data-pipeline-group-toggle aria-expanded="true" aria-controls="pipeline-group-invention"`,
		`<span class="pipeline-group-name">Invention</span>`,
		`4 operations · copies on hand`,
		`Jaguar`, `Copy source then invent · Inputs: 6 Datacore A`, `1 h inventing &#43; 2 m copying`,
		`https://images.evetech.net/types/11400/icon?size=32`,
		`name="action" value="invention_status"`,
		`name="operation_key" value="invention:v1;product=11400;recipe=11401;origin=691;decryptor=34201;mode=copy"`,
		`name="revision" value="9"`, `name="job_id" value="5"`, `name="view" value="plan"`,
		`action="/industry/pipelines/?job=5&amp;view=plan"`,
		`name="group_mode" value="grouped"`, `name="plan_sort" value="actionable"`,
		// Operation facts live in the shared product tooltip, not the visible cell.
		`<button type="button" class="pipeline-plan-product" data-pipeline-plan-tip-trigger aria-describedby="pipeline-invention-tip-invention:v1;product=11400;recipe=11401;origin=691;decryptor=34201;mode=copy">`,
		`<span class="pipeline-plan-tip-content" id="pipeline-invention-tip-invention:v1;product=11400;recipe=11401;origin=691;decryptor=34201;mode=copy" hidden>`,
		`<strong class="pipeline-plan-tip-title">Jaguar</strong>`,
		`<span class="pipeline-plan-tip-detail">Copy source then invent · Inputs: 6 Datacore A</span>`,
		// Copy-only/blocked science rows stay visible without an extra group.
		`class="pipeline-line pipeline-invention-copy"`,
		`Jaguar Blueprint Copy`, `Nothing is invented`, `Selected decryptor is unavailable.`,
		`2 copies`, `5 runs`, `Copies on hand`,
		`data-science-edit data-step-key="target:8" data-product="11401" data-recipe="0">Change this</a>`,
		`<p class="pipeline-jump"><a href="/industry/pipelines/?job=5&amp;view=breakdown#pipeline-science">Science estimates and copy details in Breakdown</a></p>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Plan invention template missing %q", want)
		}
	}

	// The Plan has one ordinary group: no extra Science heading, collapsible
	// estimates, or repeated T2/T3 science row sets.
	for _, gone := range []string{
		`<section class="pipeline-science"`,
		`<h4 class="pipeline-sub-head">Science</h4>`,
		`Invention estimates`,
		`data-pipeline-disclosure="science:t2`,
		`data-pipeline-disclosure="science:t3"`,
		`Archaeology (T3)`,
		`pipeline-science-row`,
		`pipeline-science-inputs`,
		`Copy, then invent`,
		`759,000.00 ISK`,
		`An estimate: nothing here is started, finished or reset.`,
	} {
		if strings.Contains(html, gone) {
			t.Fatalf("Plan should not repeat science estimates %q", gone)
		}
	}
	if got := strings.Count(html, `class="pipeline-line pipeline-invention-copy"`); got != 1 {
		t.Fatalf("copy-only rows = %d, want 1", got)
	}
	if got := strings.Count(html, `data-pipeline-form-key="invention:`); got != 4 {
		t.Fatalf("operation forms = %d, want 4", got)
	}
	if got := strings.Count(html, `class="pipeline-plan-product" data-pipeline-plan-tip-trigger`); got != 4 {
		t.Fatalf("operation product tooltip triggers = %d, want 4", got)
	}
	if got := strings.Count(html, `class="pipeline-plan-tip-content" id="pipeline-invention-tip-`); got != 4 {
		t.Fatalf("operation tooltip contents = %d, want 4", got)
	}
	if got := strings.Count(html, `<tr class="pipeline-line`); got != 5 {
		t.Fatalf("Plan invention group rows = %d, want 4 operations + 1 copy row", got)
	}
	for _, name := range []string{"Jaguar", "Tengu", "Loki", "Proteus", "Jaguar Blueprint Copy"} {
		if got := strings.Count(html, `<span class="pipeline-line-name">`+name+`</span>`); got != 1 {
			t.Fatalf("row %q appears %d times, want once", name, got)
		}
	}

	copyRow := html[strings.Index(html, `class="pipeline-line pipeline-invention-copy"`):]
	if end := strings.Index(copyRow, `</tr>`); end >= 0 {
		copyRow = copyRow[:end]
	}
	if strings.Contains(copyRow, `invention_status`) || strings.Contains(copyRow, `name="status"`) {
		t.Fatalf("copy-only row must not carry manual operation controls: %s", copyRow)
	}

	rowFor := func(name string) string {
		t.Helper()
		marker := `<span class="pipeline-line-name">` + name + `</span>`
		at := strings.Index(html, marker)
		if at < 0 {
			t.Fatalf("operation row %q not rendered", name)
		}
		start := strings.LastIndex(html[:at], `<tr class="pipeline-line"`)
		end := strings.Index(html[at:], `</tr>`)
		if start < 0 || end < 0 {
			t.Fatalf("operation row %q bounds missing", name)
		}
		return html[start : at+end+len(`</tr>`)]
	}

	cases := []struct {
		name      string
		want      []string
		notWant   []string
		statusCnt int
	}{
		{
			name:      "Jaguar",
			want:      []string{`value="started" aria-label="Start Jaguar"`, `value="finished" aria-label="Finish Jaguar"`},
			notWant:   []string{`value="paused"`, `value="started" aria-label="Resume`, `Reset Jaguar`},
			statusCnt: 2,
		},
		{
			name:      "Tengu",
			want:      []string{`value="paused" aria-label="Pause Tengu"`, `value="finished" aria-label="Finish Tengu"`, `value="not_started" aria-label="Reset Tengu"`},
			notWant:   []string{`Start Tengu`, `Resume Tengu`},
			statusCnt: 3,
		},
		{
			name:      "Loki",
			want:      []string{`value="started" aria-label="Resume Loki"`, `value="finished" aria-label="Finish Loki"`, `value="not_started" aria-label="Reset Loki"`},
			notWant:   []string{`Start Loki`, `Pause Loki`},
			statusCnt: 3,
		},
		{
			name:      "Proteus",
			want:      []string{`value="not_started" aria-label="Reset Proteus"`},
			notWant:   []string{`Start Proteus`, `Pause Proteus`, `Resume Proteus`, `Finish Proteus`},
			statusCnt: 1,
		},
	}
	for _, tc := range cases {
		row := rowFor(tc.name)
		productCell := row[strings.Index(row, `<td>`):strings.Index(row, `</td>`)]
		visibleCell := productCell
		if i := strings.Index(visibleCell, `class="pipeline-plan-tip-content"`); i >= 0 {
			visibleCell = visibleCell[:i]
		}
		if !strings.Contains(visibleCell, `class="pipeline-plan-product"`) ||
			!strings.Contains(visibleCell, `<span class="pipeline-line-name">`+tc.name+`</span>`) {
			t.Fatalf("%s visible product cell should show icon/name trigger only: %s", tc.name, productCell)
		}
		if strings.Contains(visibleCell, `pipeline-plan-tip-detail`) ||
			strings.Contains(visibleCell, `inventing`) ||
			strings.Contains(visibleCell, `<small>`) {
			t.Fatalf("%s detail leaked into visible product cell: %s", tc.name, productCell)
		}
		for _, want := range tc.want {
			if !strings.Contains(row, want) {
				t.Fatalf("%s row missing %q: %s", tc.name, want, row)
			}
		}
		for _, notWant := range tc.notWant {
			if strings.Contains(row, notWant) {
				t.Fatalf("%s row should not contain %q: %s", tc.name, notWant, row)
			}
		}
		if count := strings.Count(row, `name="status"`); count != tc.statusCnt {
			t.Fatalf("%s row has %d status buttons, want %d: %s", tc.name, count, tc.statusCnt, row)
		}
	}
}

func TestPlanInventionGroupRendersForCopiesWithoutOperations(t *testing.T) {
	job := pipeline.Job{ID: 6, Definition: pipeline.Definition{Name: "Copies", Mode: "build_new"}}
	html := renderInventionOpsForTest(t, &view{
		View: "plan", Revision: 2, Selected: job, PlanGroup: "grouped",
		Science: inventionOpsTestScience(),
	})
	if strings.Contains(html, `name="action" value="invention_status"`) {
		t.Fatal("no manual operation form should render without invention operations")
	}
	for _, want := range []string{
		`id="pipeline-group-invention"`,
		`<span class="pipeline-group-count">copies on hand</span>`,
		`class="pipeline-line pipeline-invention-copy"`,
		`Jaguar Blueprint Copy`,
		`<a href="/industry/pipelines/?job=6&amp;view=breakdown#pipeline-science">Science estimates and copy details in Breakdown</a>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("copy-only Plan missing %q", want)
		}
	}
}
