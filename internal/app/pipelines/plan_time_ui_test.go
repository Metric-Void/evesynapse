package pipelines

import (
	"strings"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestPlanProductionTimeTooltipsShowPilotPreviewsAndMissingData(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 4}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{
			{
				GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93001", LineKey: "step", Signature: "sig", ProductID: 93001, Runs: 4, Output: 4, Seconds: 3600},
				DisplayName: "Module", DisplayProductID: 93002, Name: "Module", Kind: "blueprint", Split: "4", Status: "not_started", State: "actionable",
				ResidualRuns: 4, ResidualSeconds: 3600,
				PilotPreview: pilotPreview{
					Note: "Two linked pilots qualify.",
					Pilots: []pilotPreviewRow{
						{Name: "Bo", Duration: "48 m", Slots: "0 slots free"},
						{Name: "Ada", Duration: "1 h", Slots: "2 slots free", Chance: "99%"},
					},
				},
			},
			{
				GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93002", LineKey: "step", Signature: "sig", ProductID: 93002, Runs: 1, Output: 1, Seconds: 60},
				DisplayName: "Missing skills", DisplayProductID: 93003, Name: "Missing skills", Kind: "blueprint", Split: "1", Status: "not_started", State: "blocked",
				ResidualRuns: 1, ResidualSeconds: 60,
				PilotPreview: pilotPreview{Note: "No linked pilot has the required skills."},
			},
			{
				GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93003", LineKey: "step", Signature: "sig", ProductID: 93003, Runs: 1, Output: 1, Seconds: 120},
				DisplayName: "Unavailable preview", DisplayProductID: 93004, Name: "Unavailable preview", Kind: "blueprint", Split: "1", Status: "not_started", State: "actionable",
				ResidualRuns: 1, ResidualSeconds: 120,
			},
			{
				GrossLine:   pipeline.GrossLine{StepKey: "intermediate:93004", LineKey: "step", Signature: "sig", ProductID: 93004, Runs: 0, Output: 0, Seconds: 0},
				DisplayName: "Finished line", DisplayProductID: 93005, Name: "Finished line", Kind: "blueprint", Split: "0", Status: "finished", State: "finished",
			},
		}}},
	}
	html := renderPlanTooltipTemplate(t, v)

	for _, want := range []string{
		`<td class="pipeline-line-time" data-sort="3600">`,
		`class="pipeline-plan-time" data-pipeline-plan-tip-trigger aria-describedby="pipeline-plan-time-tip-intermediate:93001"`,
		`<span data-pipeline-seconds="3600">3600 s</span>`,
		`id="pipeline-plan-time-tip-intermediate:93001" hidden`,
		`<strong class="pipeline-plan-tip-title">Time for Module</strong>`,
		`aria-label="Qualified pilots for Module"`,
		`<li class="pipeline-time-pilot-row"><strong class="pipeline-time-pilot">Bo</strong><span class="pipeline-time-facts"><span class="pipeline-time-fact">48 m</span><span class="pipeline-time-fact">0 slots free</span></span></li>`,
		`<li class="pipeline-time-pilot-row"><strong class="pipeline-time-pilot">Ada</strong><span class="pipeline-time-facts"><span class="pipeline-time-fact">1 h</span><span class="pipeline-time-fact">2 slots free</span></span></li>`,
		`class="pipeline-time-note visually-hidden">Two linked pilots qualify.</p>`,
		`id="pipeline-plan-time-tip-intermediate:93002" hidden`,
		`class="pipeline-time-note">No linked pilot has the required skills.</p>`,
		`id="pipeline-plan-time-tip-intermediate:93003" hidden`,
		`class="pipeline-time-note">Pilot time data unavailable: no eligible linked pilot or stored skills and slots to preview.</p>`,
		`<span class="muted" title="No remaining live runs">-</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Plan production Time template missing %q", want)
		}
	}
	if got := strings.Count(html, `class="pipeline-plan-time"`); got != 3 {
		t.Fatalf("production Time triggers = %d, want 3 (one per row with remaining runs)", got)
	}
	// The visible seconds stay inside the trigger and the hidden preview is
	// its sibling, so the shared tooltip swaps with the Plan panel.
	timeCell := html[strings.Index(html, `id="pipeline-plan-time-tip-intermediate:93001"`):]
	if !strings.Contains(timeCell, `class="pipeline-plan-tip-content"`) {
		t.Fatal("production Time hidden preview is not shared tooltip content")
	}
	if strings.Contains(html, `pipeline-time-label">Chance`) {
		t.Fatal("production Time must not show an invention chance even when a row carries one")
	}
	if strings.Contains(html, "pipeline-time-lead") || strings.Contains(html, "remaining slots by activity") {
		t.Fatal("production Time must not repeat the old all-activity explanation")
	}
}

func TestPlanInventionTimeTooltipsAndSharedSite(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "T2 wing", Mode: "build_new"}}
	explanation := "Time factor 0.85 from the selected rig; invention never changes success chance."
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		InventionOps: []inventionOpView{
			{
				Key: "invention:v1;product=11400;recipe=11401;origin=691;decryptor=0;mode=invent", Name: "Jaguar",
				Status: "not_started", Attempts: "4 attempts", Copies: "1 copy", RunsPerCopy: "1 run",
				Duration: "4 h inventing", Detail: "Invent · Inputs: 8 Datacore", TypeID: 11400,
				SiteName: "Alpha Rits", SiteExplanation: explanation,
				PilotPreview: pilotPreview{
					Note: "One linked pilot qualifies.",
					Pilots: []pilotPreviewRow{{
						Name: "Ada", Duration: "3 h 24 m", Slots: "1 slot free", Chance: "36%",
					}},
				},
			},
			{
				Key: "invention:v1;product=29984;recipe=29985;origin=30752;decryptor=0;mode=invent", Name: "Tengu",
				Status: "not_started", Attempts: "2 attempts", Copies: "1 copy", RunsPerCopy: "20 runs",
				Duration: "2 h", Detail: "Invent · Relic", TypeID: 29984,
				SiteName: "Alpha Rits", SiteExplanation: explanation,
				PilotPreview: pilotPreview{
					Note:   "Chance is not available for this pilot.",
					Pilots: []pilotPreviewRow{{Name: "Bo", Duration: "1 h 48 m", Slots: "3 slots free", Chance: "Unavailable"}},
				},
			},
		},
	}
	html := renderPlanTooltipTemplate(t, v)

	for _, want := range []string{
		`class="pipeline-group-site pipeline-group-site-tip" data-pipeline-plan-tip-trigger aria-describedby="pipeline-invention-site-tip" aria-label="Show why this invention site was chosen">Invention site: Alpha Rits</button>`,
		`id="pipeline-invention-site-tip" hidden`,
		`<strong class="pipeline-plan-tip-title">Why this invention site</strong>`,
		`class="pipeline-plan-tip-detail">` + explanation + `</span>`,
		`class="pipeline-plan-time" data-pipeline-plan-tip-trigger aria-describedby="pipeline-invention-time-tip-invention:v1;product=11400;recipe=11401;origin=691;decryptor=0;mode=invent"`,
		`>4 h inventing</button>`,
		`id="pipeline-invention-time-tip-invention:v1;product=11400;recipe=11401;origin=691;decryptor=0;mode=invent" hidden`,
		`<li class="pipeline-time-pilot-row"><strong class="pipeline-time-pilot">Ada</strong><span class="pipeline-time-facts"><span class="pipeline-time-fact">3 h 24 m</span><span class="pipeline-time-fact">1 slot free</span><span class="pipeline-time-fact"><span class="pipeline-time-label">Chance</span> 36%</span></span></li>`,
		`class="pipeline-time-note">One linked pilot qualifies.</p>`,
		`id="pipeline-invention-time-tip-invention:v1;product=29984;recipe=29985;origin=30752;decryptor=0;mode=invent" hidden`,
		`<li class="pipeline-time-pilot-row"><strong class="pipeline-time-pilot">Bo</strong><span class="pipeline-time-facts"><span class="pipeline-time-fact">1 h 48 m</span><span class="pipeline-time-fact">3 slots free</span></span></li>`,
		`class="pipeline-time-note">Chance is not available for this pilot.</p>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Plan invention Time/site template missing %q", want)
		}
	}
	if got := strings.Count(html, "Alpha Rits"); got != 1 {
		t.Fatalf("shared invention site appears %d times, want once in the group header", got)
	}
	if got := strings.Count(html, `pipeline-time-label">Chance`); got != 1 {
		t.Fatalf("invention chance labels = %d, want only the row with a numeric chance", got)
	}
	if got := strings.Count(html, `class="pipeline-plan-time"`); got != 2 {
		t.Fatalf("invention Time triggers = %d, want 2", got)
	}

	// Different operation sites cannot share one truthful site name.
	v.InventionOps[1].SiteName = "Beta Rits"
	mixed := renderPlanTooltipTemplate(t, v)
	if !strings.Contains(mixed, `<span class="pipeline-group-site">Sites vary</span>`) {
		t.Fatal("mixed invention sites should show the group summary instead of one site")
	}
	if strings.Contains(mixed, "Alpha Rits") || strings.Contains(mixed, "Beta Rits") || strings.Contains(mixed, `id="pipeline-invention-site-tip"`) {
		t.Fatal("mixed invention sites must not claim or explain a single shared site")
	}
}

func TestPlanCoveredTimeDashShowsPilotPreviewExceptPlanetary(t *testing.T) {
	job := pipeline.Job{ID: 5, Definition: pipeline.Definition{Name: "Queue job", Mode: "build_new"}}
	v := &view{
		View: "plan", Revision: 3, Selected: job, PlanGroup: "grouped",
		Progress: map[int64]progressSummary{5: {Total: 4}},
		LineGroups: []lineGroup{{Key: "components", Label: "Components", Lines: []lineView{
			{
				GrossLine:   pipeline.GrossLine{StepKey: "intermediate:94001", LineKey: "step", Signature: "sig", ProductID: 94001, Runs: 2, Output: 2, Seconds: 3600},
				DisplayName: "Covered Module", DisplayProductID: 94002, Name: "Covered Module", Kind: "blueprint",
				Split: "2", Status: "finished", State: "covered", Covered: true,
				PilotPreview: pilotPreview{
					Note: "Gross duration 1 h for covered work.",
					Pilots: []pilotPreviewRow{{
						Name: "Ada", Duration: "55 m", Slots: "2 slots free",
					}},
				},
			},
			{
				GrossLine:   pipeline.GrossLine{StepKey: "target:94002", LineKey: "step", Signature: "sig", ProductID: 94003, Runs: 1, Output: 1, Seconds: 600},
				DisplayName: "Covered Note Only", DisplayProductID: 94004, Name: "Covered Note Only", Kind: "blueprint",
				Split: "1", Status: "finished", State: "covered", Covered: true,
				PilotPreview: pilotPreview{Note: "No linked pilot qualifies for this covered blueprint."},
			},
			{
				GrossLine:   pipeline.GrossLine{StepKey: "intermediate:94003", LineKey: "step", Signature: "sig", ProductID: 94005, Runs: 1, Output: 1, Seconds: 600},
				DisplayName: "Planetary Covered", DisplayProductID: 94006, Name: "Planetary Covered", Kind: "planetary",
				Split: "1", Status: "finished", State: "covered", Covered: true,
				PilotPreview: pilotPreview{
					Note:   "Planetary note must stay out of the Plan.",
					Pilots: []pilotPreviewRow{{Name: "PiPilot", Duration: "10 m", Slots: "1 science"}},
				},
			},
			{
				GrossLine:   pipeline.GrossLine{StepKey: "intermediate:94004", LineKey: "step", Signature: "sig", ProductID: 94007, Runs: 1, Output: 1, Seconds: 600},
				DisplayName: "Covered No Preview", DisplayProductID: 94008, Name: "Covered No Preview", Kind: "blueprint",
				Split: "1", Status: "finished", State: "covered", Covered: true,
			},
		}}},
	}
	html := renderPlanTooltipTemplate(t, v)

	for _, want := range []string{
		`<td class="pipeline-line-time" data-sort="-"><button type="button" class="pipeline-plan-time" data-pipeline-plan-tip-trigger aria-describedby="pipeline-plan-time-tip-intermediate:94001" aria-label="No remaining live runs for Covered Module · show pilot time preview"><span class="muted">-</span></button>`,
		`id="pipeline-plan-time-tip-intermediate:94001" hidden`,
		`<strong class="pipeline-plan-tip-title">Time for Covered Module</strong>`,
		`No remaining live runs · pilot preview shows gross operation time`,
		`<li class="pipeline-time-pilot-row"><strong class="pipeline-time-pilot">Ada</strong><span class="pipeline-time-facts"><span class="pipeline-time-fact">55 m</span><span class="pipeline-time-fact">2 slots free</span></span></li>`,
		`class="pipeline-time-note visually-hidden">Gross duration 1 h for covered work.</p>`,
		`aria-describedby="pipeline-plan-time-tip-target:94002"`,
		`id="pipeline-plan-time-tip-target:94002" hidden`,
		`class="pipeline-time-note">No linked pilot qualifies for this covered blueprint.</p>`,
		`<span class="muted" title="No remaining live runs">-</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Plan covered Time template missing %q", want)
		}
	}
	if got := strings.Count(html, `class="pipeline-plan-time"`); got != 2 {
		t.Fatalf("covered Time triggers = %d, want 2 (pilot preview and note-only non-planetary rows)", got)
	}
	if strings.Contains(html, `data-pipeline-seconds`) {
		t.Fatal("covered Time dash rows must not advertise an active duration")
	}
	if strings.Contains(html, "PiPilot") || strings.Contains(html, "Planetary note must stay out") ||
		strings.Contains(html, `pipeline-plan-time-tip-intermediate:94003`) ||
		strings.Contains(html, `pipeline-plan-time-tip-intermediate:94004`) {
		t.Fatal("planetary or preview-less covered rows must not open pilot UI")
	}
}
