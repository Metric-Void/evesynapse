package pipelines

import (
	"math"
	"testing"

	"evesynapse/internal/pipeline"
)

func TestParseEditPlanStepFormContract(t *testing.T) {
	edit, err := parseEditPlanStepForm(map[string][]string{
		"product_id": {"92002"}, "target_id": {"0"}, "runs_per_line": {"10"}, "me": {"2"}, "te": {"4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if edit.ProductID != 92002 || edit.TargetID != 0 || edit.RunsPerLine != 10 ||
		edit.ME == nil || *edit.ME != 2 || edit.TE == nil || *edit.TE != 4 || edit.Reset {
		t.Fatalf("intermediate form edit = %+v", edit)
	}
	edit, err = parseEditPlanStepForm(map[string][]string{
		"product_id": {"92001"}, "target_id": {"7"}, "runs_per_line": {"5"}, "me": {""}, "te": {""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if edit.TargetID != 7 || edit.RunsPerLine != 5 || edit.ME != nil || edit.TE != nil {
		t.Fatalf("target form edit = %+v", edit)
	}
	edit, err = parseEditPlanStepForm(map[string][]string{
		"product_id": {"92002"}, "target_id": {"0"}, "reset": {"1"},
		"runs_per_line": {""}, "me": {"99"}, "te": {"99"},
	})
	if err != nil || !edit.Reset || edit.ProductID != 92002 || edit.TargetID != 0 {
		t.Fatalf("reset form edit = %+v %v", edit, err)
	}
	for _, invalid := range []map[string][]string{
		{"target_id": {"0"}, "runs_per_line": {"10"}},
		{"product_id": {"0"}, "target_id": {"0"}, "runs_per_line": {"10"}},
		{"product_id": {"92002"}, "target_id": {"-1"}, "runs_per_line": {"10"}},
		{"product_id": {"92002"}, "target_id": {"0"}, "runs_per_line": {"0"}},
		{"product_id": {"92002"}, "target_id": {"0"}, "runs_per_line": {"abc"}},
		{"product_id": {"92002"}, "target_id": {"0"}, "runs_per_line": {"10"}, "me": {"11"}},
		{"product_id": {"92002"}, "target_id": {"0"}, "runs_per_line": {"10"}, "te": {"21"}},
		{"product_id": {"92002"}, "target_id": {"0"}, "runs_per_line": {"10"}, "reset": {"yes"}},
		{"product_id": {"92002", "92003"}, "target_id": {"0"}, "runs_per_line": {"10"}},
	} {
		if _, err := parseEditPlanStepForm(invalid); err == nil {
			t.Fatalf("invalid form accepted: %v", invalid)
		}
	}
}

func TestApplyLineRunEditsPublishesEffectiveValues(t *testing.T) {
	five := int64(4)
	me, te := int32(5), int32(6)
	steps := []pipeline.Step{
		{Key: "target:7", TargetID: 7, ProductID: 92001, Kind: "blueprint", ME: 2, TE: 4, MaxRunsPerLine: 20, Root: true, Runs: 20},
		{Key: "intermediate:92002", ProductID: 92002, Kind: "blueprint", ME: 2, TE: 4, MaxRunsPerLine: 10, Runs: 20},
		{Key: "intermediate:92003", ProductID: 92003, Kind: "blueprint", ME: 2, TE: 4, MaxRunsPerLine: 4, Runs: 4},
		{Key: "intermediate:92004", ProductID: 92004, Kind: "reaction", MaxRunsPerLine: 5, Runs: 5},
	}
	lines := []lineView{
		{GrossLine: pipeline.GrossLine{StepKey: "target:7", ProductID: 92001, TargetID: 7}},
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:92002", ProductID: 92002}},
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:92003", ProductID: 92003}},
		{GrossLine: pipeline.GrossLine{StepKey: "intermediate:92004", ProductID: 92004}},
	}
	targets := []pipeline.Target{{
		ID: 7, ProductID: 92001, RecipeKind: "blueprint", RecipeID: 91001, RunsPerLine: 20, Lines: 1,
	}}
	overrides := []pipeline.Override{{
		TargetID: 0, ProductID: 92002, MaterialEfficiency: &me, TimeEfficiency: &te, MaxRunsPerLine: &five,
	}}
	applyLineRunEdits(lines, steps, targets, overrides)
	if lines[0].RunEdit == nil {
		t.Fatal("target run edit missing")
	}
	if got := *lines[0].RunEdit; got.ProductID != 92001 || got.TargetID != 7 || got.RunsPerLine != 20 ||
		got.ME != 2 || got.TE != 4 || !got.CanEfficiency || got.CanReset {
		t.Fatalf("target run edit = %+v", got)
	}
	if got := *lines[1].RunEdit; got.ProductID != 92002 || got.TargetID != 0 || got.RunsPerLine != 10 ||
		got.ME != 2 || got.TE != 4 || !got.CanEfficiency || !got.CanReset {
		t.Fatalf("intermediate run edit = %+v", got)
	}
	if got := *lines[2].RunEdit; got.TargetID != 0 || got.RunsPerLine != 4 || got.CanReset {
		t.Fatalf("configured intermediate run edit = %+v", got)
	}
	if got := *lines[3].RunEdit; got.ProductID != 92004 || got.RunsPerLine != 5 ||
		got.ME != 0 || got.TE != 0 || got.CanEfficiency || got.TargetID != 0 {
		t.Fatalf("reaction run edit = %+v", got)
	}

	// The fallback unlimited cap is shown as the effective single-line runs
	// rather than math.MaxInt64.
	fallback := []lineView{{GrossLine: pipeline.GrossLine{StepKey: "intermediate:92005", ProductID: 92005}}}
	fallbackSteps := []pipeline.Step{{Key: "intermediate:92005", ProductID: 92005, Kind: "blueprint", MaxRunsPerLine: math.MaxInt64, Runs: 20}}
	applyLineRunEdits(fallback, fallbackSteps, nil, nil)
	if fallback[0].RunEdit == nil || fallback[0].RunEdit.RunsPerLine != 20 {
		t.Fatalf("fallback run edit = %+v", fallback[0].RunEdit)
	}
}
