package pipeline

import (
	"strings"
	"testing"

	"evesynapse/internal/reactionplan"
)

func TestValidateRecipeDurationPolicy(t *testing.T) {
	// Old blueprint fixtures with no stored time keep their existing behavior.
	if err := validateRecipeDuration("blueprint", 0, 587, 691); err != nil {
		t.Fatalf("zero blueprint duration should stay allowed: %v", err)
	}
	if err := validateRecipeDuration("reaction", 0, 92001, 91002); err == nil ||
		!strings.Contains(err.Error(), "duration") || !strings.Contains(err.Error(), "92001") {
		t.Fatalf("zero reaction duration diagnostic = %v", err)
	}
	if err := validateRecipeDuration("planetary", 0, 92003, 94001); err == nil ||
		!strings.Contains(err.Error(), "cycle time") || !strings.Contains(err.Error(), "92003") {
		t.Fatalf("zero planetary cycle diagnostic = %v", err)
	}
	for _, kind := range []string{"blueprint", "reaction", "planetary"} {
		if err := validateRecipeDuration(kind, 60, 1, 2); err != nil {
			t.Fatalf("%s positive duration rejected: %v", kind, err)
		}
		if err := validateRecipeDuration(kind, -1, 1, 2); err == nil {
			t.Fatalf("%s negative duration accepted", kind)
		}
	}
}

func TestPlanEngineRequiresReactionAndPICycleDurations(t *testing.T) {
	for _, tc := range []struct {
		kind, wantErr string
	}{
		{"reaction", "duration"},
		{"planetary", "cycle time"},
	} {
		cfg := testPlanConfig(20, 201, 1, []Ingredient{{30, 1}}, 0, 0, 1, 0, testPlanSite(0, 1, 1))
		cfg.Route.Kind = tc.kind
		if _, err := expandPlanGraph(planGraphInput{
			Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: cfg}},
		}); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s zero base error = %v, want %q", tc.kind, err, tc.wantErr)
		}
	}
	// Blueprint zero base duration remains allowed for old partial fixtures.
	cfg := testPlanConfig(1, 11, 1, []Ingredient{{2, 1}}, 0, 0, 1, 0, testPlanSite(0, 1, 1))
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 1, Lines: 1, Config: cfg}},
	})
	if err != nil || len(layout.Lines) != 1 || layout.Lines[0].Seconds != 0 {
		t.Fatalf("zero blueprint base = %+v, %v", layout.Lines, err)
	}
}

func TestPlanEnginePlanetaryUsesBaseCycleSecondsWithoutSitesOrEfficiencies(t *testing.T) {
	site := Site{
		ID: 7, Name: "Should Not Apply", Source: "explicit", Explanation: "Some reason",
		Material: 0.5, Time: 0.5, Cost: 0.5, Review: true,
	}
	cfg := testPlanConfig(11, 101, 1, []Ingredient{{21, 40}}, 10, 20, 1, 1800, site)
	cfg.Route.Kind = "planetary"
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 3, Lines: 1, Config: cfg}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(layout.Steps) != 1 || len(layout.Lines) != 1 {
		t.Fatalf("planetary layout = %+v", layout)
	}
	step, line := layout.Steps[0], layout.Lines[0]
	if step.ME != 0 || step.TE != 0 || step.Site.ID != 0 || step.Site.Name != "" ||
		step.Site.Material != 1 || step.Site.Time != 1 || step.Site.Cost != 1 || step.Site.Review {
		t.Fatalf("planetary step used site/efficiencies: %+v", step)
	}
	if line.Seconds != 5400 || step.Seconds != 5400 {
		t.Fatalf("planetary base cycle seconds = line %d step %d, want 5400", line.Seconds, step.Seconds)
	}
	if step.Output != 3 || step.Runs != 3 {
		t.Fatalf("planetary output/runs = %+v", step)
	}
	for _, row := range layout.Rows {
		if row.TypeID == 21 && row.Intermediate != 120 {
			t.Fatalf("planetary input quantity = %+v, want 120", row)
		}
	}
}

func TestPlanEngineReactionUsesFacilityFactorsWithoutResearchEfficiencies(t *testing.T) {
	// A reaction formula ignores blueprint ME/TE but keeps the reaction
	// facility's validated material/time factors.
	site := Site{ID: 5, Name: "Tatara", Source: "explicit", Material: 0.9, Time: 0.8, Cost: 1}
	cfg := testPlanConfig(20, 201, 1, []Ingredient{{30, 1000}}, 10, 20, 1, 3600, site)
	cfg.Route.Kind = "reaction"
	layout, err := expandPlanGraph(planGraphInput{
		Roots: []planRoot{{TargetID: 1, RunsPerLine: 2, Lines: 1, Config: cfg}},
	})
	if err != nil {
		t.Fatal(err)
	}
	step, line := layout.Steps[0], layout.Lines[0]
	if step.ME != 0 || step.TE != 0 {
		t.Fatalf("reaction research efficiencies applied: %+v", step)
	}
	wantSeconds := reactionplan.Seconds(3600, 2, 0.8)
	if line.Seconds != wantSeconds || step.Seconds != wantSeconds {
		t.Fatalf("reaction seconds = line %d step %d, want %d", line.Seconds, step.Seconds, wantSeconds)
	}
	wantInput := reactionplan.Quantity(1000, 2, 0.9)
	found := false
	for _, row := range layout.Rows {
		if row.TypeID == 30 {
			found = true
			if row.Intermediate != wantInput {
				t.Fatalf("reaction input = %d, want %d", row.Intermediate, wantInput)
			}
		}
	}
	if !found {
		t.Fatalf("reaction input row missing: %+v", layout.Rows)
	}
}
