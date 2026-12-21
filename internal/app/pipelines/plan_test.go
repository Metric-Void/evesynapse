package pipelines

import (
	"html/template"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func grossLine(step, line, signature string, productID, seconds int64) pipeline.GrossLine {
	return pipeline.GrossLine{
		StepKey: step, LineKey: line, Signature: signature,
		ProductID: productID, Runs: 1, Output: 1, Seconds: seconds,
	}
}

func progressMark(step, line, signature, status, note string) pipeline.Progress {
	return pipeline.Progress{StepKey: step, LineKey: line, Signature: signature, Status: status, Note: note}
}

func TestSummarizeWeightsByWorkSeconds(t *testing.T) {
	startedAt := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	finishedAt := time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC)
	lines := []pipeline.GrossLine{
		grossLine("target:1", "slot:0", "sig-a", 92001, 12000),
		grossLine("target:1", "slot:1", "sig-a", 92001, 6000),
		grossLine("target:2", "slot:0", "sig-b", 92002, 12000),
	}
	marks := []pipeline.Progress{
		{StepKey: "target:1", LineKey: "slot:0", Signature: "sig-a", Status: "finished", Note: "delivered", StartedAt: &startedAt, FinishedAt: &finishedAt},
		{StepKey: "target:2", LineKey: "slot:0", Signature: "sig-b", Status: "started", Note: "in oven"},
	}
	summary, views, obsolete := summarize(lines, marks, true)
	// 12,000 of 30,000 seconds = 40%, not 1 of 3 lines = 33%.
	if summary.Total != 3 || summary.Finished != 1 || summary.Started != 1 || summary.Percent != 40 || summary.Unavailable {
		t.Fatalf("summary = %+v", summary)
	}
	if len(views) != 3 || len(obsolete) != 0 {
		t.Fatalf("views=%d obsolete=%+v", len(views), obsolete)
	}
	if views[0].Status != "finished" || views[0].Note != "delivered" || views[0].StartedAt == nil || views[0].FinishedAt == nil {
		t.Fatalf("finished view = %+v", views[0])
	}
	if views[1].Status != "not_started" || views[1].Note != "" || views[1].StartedAt != nil {
		t.Fatalf("unmarked view = %+v", views[1])
	}
	if views[2].Status != "started" || views[2].Note != "in oven" {
		t.Fatalf("started view = %+v", views[2])
	}
}

func TestSummarizeFallsBackToCountsOnlyWhenAllDurationsZero(t *testing.T) {
	lines := []pipeline.GrossLine{
		grossLine("target:1", "slot:0", "sig", 1, 0),
		grossLine("target:1", "slot:1", "sig", 1, 0),
		grossLine("target:1", "slot:2", "sig", 1, 0),
	}
	marks := []pipeline.Progress{
		progressMark("target:1", "slot:0", "sig", "finished", ""),
		progressMark("target:1", "slot:1", "sig", "finished", ""),
		progressMark("target:1", "slot:2", "sig", "started", ""),
	}
	summary, _, _ := summarize(lines, marks, false)
	if summary.Total != 3 || summary.Finished != 2 || summary.Started != 1 || summary.Percent != 67 {
		t.Fatalf("zero-duration summary = %+v", summary)
	}

	// One nonzero duration means seconds win; a finished zero-second line
	// does not receive a count-based share of other work.
	lines[2].Seconds = 10000
	summary, _, _ = summarize(lines, marks, false)
	if summary.Percent != 0 {
		t.Fatalf("mixed-duration summary = %+v, want 0 percent", summary)
	}
}

func TestSummarizeUsesCountsWhenNoLines(t *testing.T) {
	summary, views, obsolete := summarize(nil, []pipeline.Progress{
		progressMark("target:1", "slot:0", "sig", "finished", "old"),
	}, true)
	if summary.Total != 0 || summary.Finished != 0 || summary.Percent != 0 || summary.Unavailable {
		t.Fatalf("empty summary = %+v", summary)
	}
	if views != nil || len(obsolete) != 1 || obsolete[0].Note != "old" {
		t.Fatalf("empty views=%+v obsolete=%+v", views, obsolete)
	}
}

func TestSummarizeSignatureChangeKeepsOldMarkForReview(t *testing.T) {
	lines := []pipeline.GrossLine{
		grossLine("target:1", "slot:0", "sig-new", 1, 6000),
		grossLine("target:2", "slot:0", "sig-unchanged", 2, 6000),
	}
	marks := []pipeline.Progress{
		progressMark("target:1", "slot:0", "sig-old", "finished", "old mark"),
		progressMark("target:2", "slot:0", "sig-unchanged", "finished", "kept"),
	}
	summary, views, obsolete := summarize(lines, marks, true)
	if summary.Finished != 1 || summary.Total != 2 || summary.Percent != 50 {
		t.Fatalf("summary = %+v", summary)
	}
	if views[0].Status != "not_started" || views[0].Note != "" {
		t.Fatalf("replacement line inherited old mark: %+v", views[0])
	}
	if views[1].Status != "finished" || views[1].Note != "kept" {
		t.Fatalf("unchanged line lost mark: %+v", views[1])
	}
	if len(obsolete) != 1 || obsolete[0].Signature != "sig-old" || obsolete[0].Status != "finished" || obsolete[0].Note != "old mark" {
		t.Fatalf("obsolete = %+v", obsolete)
	}

	// Obsolete marks are not carried on the unselected-job summary path.
	summary, views, obsolete = summarize(lines, marks, false)
	if summary.Finished != 1 || views != nil || obsolete != nil {
		t.Fatalf("unselected summary=%+v views=%+v obsolete=%+v", summary, views, obsolete)
	}
}

func TestSummarizeMatchesStableKeyNotPosition(t *testing.T) {
	lines := []pipeline.GrossLine{
		grossLine("target:1", "slot:0", "sig", 1, 6000),
		grossLine("target:1", "slot:1", "sig", 1, 6000),
	}
	marks := []pipeline.Progress{
		progressMark("target:1", "slot:1", "sig", "finished", ""),
		progressMark("target:1", "slot:0", "sig", "not_started", "note only"),
	}
	summary, views, obsolete := summarize(lines, marks, true)
	if summary.Finished != 1 || summary.Started != 0 || summary.Percent != 50 {
		t.Fatalf("summary = %+v", summary)
	}
	if views[0].Status != "not_started" || views[0].Note != "note only" || views[1].Status != "finished" {
		t.Fatalf("views = %+v", views)
	}
	if len(obsolete) != 0 {
		t.Fatalf("note-only mark treated as obsolete: %+v", obsolete)
	}
}

func TestSummarizeNormalizesUnknownStatus(t *testing.T) {
	lines := []pipeline.GrossLine{grossLine("target:1", "slot:0", "sig", 1, 6000)}
	marks := []pipeline.Progress{progressMark("target:1", "slot:0", "sig", "", "partial")}
	summary, views, obsolete := summarize(lines, marks, true)
	if summary.Finished != 0 || summary.Started != 0 || summary.Percent != 0 || len(obsolete) != 0 {
		t.Fatalf("summary=%+v obsolete=%+v", summary, obsolete)
	}
	if views[0].Status != "not_started" || views[0].Note != "partial" {
		t.Fatalf("view = %+v", views[0])
	}
}

func TestRoundedPercent(t *testing.T) {
	for _, tc := range []struct {
		part, whole float64
		want        int
	}{
		{0, 0, 0}, {0, 10, 0}, {1, 3, 33}, {2, 3, 67},
		{1, 8, 13}, {4, 8, 50}, {5, 8, 63}, {8, 8, 100}, {9, 8, 100},
		{12000, 30000, 40}, {12000, 36000, 33},
		// part*100 would overflow int64 here; the float64 path stays finite.
		{90000000000000000, 9000000000000000000, 1},
		{4500000000000000000, 9000000000000000000, 50},
		{float64(math.MaxInt64), 3 * float64(math.MaxInt64), 33},
	} {
		if got := roundedPercent(tc.part, tc.whole); got != tc.want {
			t.Fatalf("roundedPercent(%g,%g) = %d, want %d", tc.part, tc.whole, got, tc.want)
		}
	}
}

func TestSummarizeHandlesDurationsExceedingInt64Sum(t *testing.T) {
	huge := int64(math.MaxInt64)
	lines := []pipeline.GrossLine{
		grossLine("target:1", "slot:0", "sig", 1, huge),
		grossLine("target:1", "slot:1", "sig", 1, huge),
		grossLine("target:1", "slot:2", "sig", 1, huge),
	}
	marks := []pipeline.Progress{progressMark("target:1", "slot:0", "sig", "finished", "")}
	summary, _, _ := summarize(lines, marks, false)
	// Summing three MaxInt64 durations overflows int64, but the ratio remains 1/3.
	if summary.Finished != 1 || summary.Total != 3 || summary.Percent != 33 {
		t.Fatalf("huge-duration summary = %+v", summary)
	}
}

func TestLineViewNumberIsOneBased(t *testing.T) {
	for slot, want := range map[int64]int64{0: 1, 1: 2, 7: 8} {
		view := lineView{GrossLine: pipeline.GrossLine{Slot: slot}}
		if got := view.Number(); got != want {
			t.Fatalf("Slot %d Number() = %d, want %d", slot, got, want)
		}
	}
}

func TestSignatureProductIDParsing(t *testing.T) {
	for _, tc := range []struct {
		signature string
		want      int64
	}{
		{"gross:v1;root;product=587;recipe=blueprint:691", 587},
		{"gross:v1;intermediate;product=93001;recipe=blueprint:91002", 93001},
		{"legacy product=42;line=1", 42},
		{"product=0", 0},
		{"product=abc", 0},
		{"sig-old", 0},
		{"", 0},
	} {
		if got := signatureProductID(tc.signature); got != tc.want {
			t.Fatalf("signatureProductID(%q) = %d, want %d", tc.signature, got, tc.want)
		}
	}
	if id := stepProductID("intermediate:93001:blueprint:91002"); id != 93001 {
		t.Fatalf("intermediate product ID = %d", id)
	}
	if id := stepProductID("target:12"); id != 0 {
		t.Fatalf("target step produced product ID %d", id)
	}
}

func TestProgressLabelIsReadableAndOneBased(t *testing.T) {
	names := map[int64]string{587: "Rifter"}
	for _, tc := range []struct {
		name string
		mark pipeline.Progress
		want string
	}{
		{
			"root mark with SDE name",
			pipeline.Progress{StepKey: "target:42", LineKey: "slot:0", Signature: "gross:v1;root;product=587;recipe=blueprint:691"},
			"Rifter line 1 of target 42",
		},
		{
			"unknown product falls back to Type #id",
			pipeline.Progress{StepKey: "target:7", LineKey: "slot:2", Signature: "gross:v1;root;product=999;recipe=blueprint:691"},
			"Type #999 line 3 of target 7",
		},
		{
			"intermediate mark has no target",
			pipeline.Progress{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:4", Signature: "gross:v1;intermediate;product=587;recipe=blueprint:691"},
			"Rifter line 5",
		},
		{
			"legacy signature falls back to intermediate step product",
			pipeline.Progress{StepKey: "intermediate:587:blueprint:691", LineKey: "slot:0", Signature: "legacy"},
			"Rifter line 1",
		},
		{
			"legacy root mark keeps target and line",
			pipeline.Progress{StepKey: "target:12", LineKey: "slot:1", Signature: "sig-old"},
			"line 2 of target 12",
		},
		{
			"legacy mark without keys is generic",
			pipeline.Progress{StepKey: "step", LineKey: "line", Signature: "sig-old"},
			"Saved line",
		},
		{
			"legacy line prefix",
			pipeline.Progress{StepKey: "target:3", LineKey: "line:9", Signature: "product=587"},
			"Rifter line 10 of target 3",
		},
	} {
		if got := progressLabel(tc.mark, names); got != tc.want {
			t.Fatalf("%s: progressLabel = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestObsoleteViewKeepsCurrentFields(t *testing.T) {
	mark := pipeline.Progress{StepKey: "target:1", LineKey: "slot:0", Signature: "product=587", Status: "finished", Note: "n"}
	view := obsoleteView{Progress: mark, Label: progressLabel(mark, nil)}
	if view.Label != "Type #587 line 1 of target 1" || view.StepKey != mark.StepKey || view.LineKey != mark.LineKey ||
		view.Signature != mark.Signature || view.Status != mark.Status || view.Note != mark.Note {
		t.Fatalf("obsolete view = %+v", view)
	}
}

func TestPreviewDefaultsForViewExposesPlainIDs(t *testing.T) {
	facility, decryptor, origin := int64(42), int64(34201), int64(30752)
	preview := pipeline.DefaultsPreview{
		Token: "token-1",
		Before: []pipeline.BlueprintDefault{{
			RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true,
			MaterialEfficiency: 2, TimeEfficiency: 4, MaxRunsPerLine: 5,
		}},
		After: []pipeline.BlueprintDefault{{
			RecipeKind: "blueprint", RecipeID: 11401, MakeProduct: true,
			MaterialEfficiency: 4, TimeEfficiency: 10, MaxRunsPerLine: 3,
			FacilityID: &facility, DecryptorTypeID: &decryptor, OriginID: &origin,
		}},
	}
	view := previewDefaultsForView(preview)
	if view.Token != "token-1" || len(view.Before) != 1 || len(view.After) != 1 {
		t.Fatalf("preview view = %+v", view)
	}
	if view.Before[0].FacilityID != 0 || view.Before[0].DecryptorTypeID != 0 || view.Before[0].OriginID != 0 {
		t.Fatalf("nil IDs did not become zero: %+v", view.Before[0])
	}
	if view.After[0].FacilityID != 42 || view.After[0].DecryptorTypeID != 34201 || view.After[0].OriginID != 30752 {
		t.Fatalf("non-nil IDs not exposed as plain int64: %+v", view.After[0])
	}
	// The outer plain fields shadow the embedded pointer fields for templates.
	const snippet = `{{range .Before}}[{{if .FacilityID}}{{.FacilityID}}{{else}}none{{end}}:{{if .DecryptorTypeID}}{{.DecryptorTypeID}}{{else}}none{{end}}:{{if .OriginID}}{{.OriginID}}{{else}}none{{end}}]{{end}}|{{range .After}}[{{.FacilityID}}:{{.DecryptorTypeID}}:{{.OriginID}}]{{end}}`
	tmpl := template.Must(template.New("preview").Parse(snippet))
	var out strings.Builder
	if err := tmpl.Execute(&out, view); err != nil {
		t.Fatal(err)
	}
	if out.String() != "[none:none:none]|[42:34201:30752]" {
		t.Fatalf("rendered preview shadow fields = %q", out.String())
	}
}

func TestGroupLinesSameProductFinalAndIntermediate(t *testing.T) {
	groupIDs := map[int64]int64{587: 334}
	steps := []pipeline.Step{
		{Key: "target:1", ProductID: 587, Kind: "blueprint", Root: true},
		{Key: "intermediate:587:blueprint:691", ProductID: 587, Kind: "blueprint", Root: false},
	}
	finalLine := lineView{GrossLine: pipeline.GrossLine{StepKey: "target:1", LineKey: "step", Signature: "sig-final", ProductID: 587, TargetID: 1, Runs: 50, Output: 50, Seconds: 500}, Name: "Rifter", Status: "finished", Note: "done"}
	intermediate := lineView{GrossLine: pipeline.GrossLine{StepKey: "intermediate:587:blueprint:691", LineKey: "step", Signature: "sig-same", ProductID: 587, Runs: 50, Output: 50, Seconds: 500}, Name: "Rifter", Status: "started"}
	lines := []lineView{finalLine, intermediate}
	groups := groupLines(lines, steps, groupIDs)
	if len(groups) != 2 || groups[0].Label != "Components" || groups[1].Label != "Final products" {
		t.Fatalf("same-product groups = %+v", groups)
	}
	if len(groups[0].Lines) != 1 || groups[0].Lines[0].LineKey != "step" ||
		groups[0].Lines[0].Signature != "sig-same" || groups[0].Lines[0].Status != "started" {
		t.Fatalf("intermediate group lines = %+v", groups[0].Lines)
	}
	if len(groups[1].Lines) != 1 || groups[1].Lines[0].Signature != "sig-final" ||
		groups[1].Lines[0].Status != "finished" || groups[1].Lines[0].Note != "done" {
		t.Fatalf("final group lines = %+v", groups[1].Lines)
	}
	// Grouping is display-only and leaves the engine-ordered lines untouched.
	if len(lines) != 2 || lines[0].StepKey != "target:1" || lines[1].LineKey != "step" ||
		lines[0].Status != finalLine.Status || lines[1].Status != intermediate.Status || lines[1].Signature != intermediate.Signature {
		t.Fatalf("source lines mutated: %+v", lines)
	}
}

func TestGroupLinesFixedOrderStableWithinGroupAndOmitEmpty(t *testing.T) {
	groupIDs := map[int64]int64{100: 0, 101: 974, 102: 428, 103: 429, 104: 334, 105: 0}
	steps := []pipeline.Step{
		{Key: "planetary", ProductID: 100, Kind: "planetary"},
		{Key: "fuel", ProductID: 4312, Kind: "blueprint"},
		{Key: "gas", ProductID: 101, Kind: "blueprint"},
		{Key: "basic", ProductID: 102, Kind: "reaction"},
		{Key: "advanced", ProductID: 103, Kind: "reaction"},
		{Key: "components", ProductID: 104, Kind: "blueprint"},
		{Key: "manufacturing", ProductID: 105, Kind: "blueprint"},
		{Key: "final", ProductID: 4312, Kind: "blueprint", Root: true},
	}
	makeLine := func(step, signature string) lineView {
		return lineView{GrossLine: pipeline.GrossLine{StepKey: step, LineKey: "step", Signature: signature}}
	}
	// Deliberately mixed input order; two manufacturing steps check stable
	// order within the group.
	lines := []lineView{
		makeLine("manufacturing", "sig-m1"),
		makeLine("final", "sig-final"),
		makeLine("planetary", "sig-planetary"),
		makeLine("components", "sig-components"),
		makeLine("basic", "sig-basic"),
		makeLine("fuel", "sig-fuel"),
		makeLine("advanced", "sig-advanced"),
		makeLine("gas", "sig-gas"),
		makeLine("manufacturing", "sig-m2"),
	}
	groups := groupLines(lines, steps, groupIDs)
	wantLabels := []string{"Planetary", "Fuel blocks", "Gas", "Basic reactions", "Advanced reactions", "Components", "Other manufacturing", "Final products"}
	if len(groups) != len(wantLabels) {
		t.Fatalf("group count = %d, want %d: %+v", len(groups), len(wantLabels), groups)
	}
	for i, label := range wantLabels {
		if groups[i].Label != label || len(groups[i].Lines) == 0 {
			t.Fatalf("group %d = %+v, want %q", i, groups[i], label)
		}
	}
	manufacturing := groups[6].Lines
	if len(manufacturing) != 2 || manufacturing[0].Signature != "sig-m1" || manufacturing[1].Signature != "sig-m2" {
		t.Fatalf("manufacturing order = %+v", manufacturing)
	}
	final := groups[7].Lines
	if len(final) != 1 || final[0].Signature != "sig-final" {
		t.Fatalf("final products = %+v", final)
	}
	partial := groupLines([]lineView{makeLine("manufacturing", "sig-m1"), makeLine("final", "sig-final")}, steps, groupIDs)
	if len(partial) != 2 || partial[0].Label != "Other manufacturing" || partial[1].Label != "Final products" {
		t.Fatalf("omitted empty groups = %+v", partial)
	}
	if groups := groupLines(nil, steps, groupIDs); groups != nil {
		t.Fatalf("empty lines produced groups: %+v", groups)
	}
}

func TestSummarizeRecognisesLegacyQuantityMarksAndResolvesMultipleRuns(t *testing.T) {
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	t3 := t2.Add(time.Hour)
	rootSig := "gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=10;te=20;factor=90/100;decryptor=34201"
	childSig := "gross:v1;intermediate;product=93001;recipe=blueprint:91002;per_run=1;me=10;te=20;factor=90/100;decryptor=none"
	lines := []pipeline.GrossLine{
		{StepKey: "target:1", LineKey: "step", Signature: rootSig, ProductID: 587, TargetID: 1, Runs: 5, Output: 5, Seconds: 6000},
		{StepKey: "intermediate:93001:blueprint:91002", LineKey: "step", Signature: childSig, ProductID: 93001, Runs: 8, Output: 8, Seconds: 6000},
	}
	marks := []pipeline.Progress{
		{StepKey: "target:1", LineKey: "step", Signature: rootSig + ";runs_total=2", Status: "finished", StartedAt: &t1, FinishedAt: &t2, UpdatedAt: t2},
		{StepKey: "intermediate:93001:blueprint:91002", LineKey: "step", Signature: childSig + ";runs_total=3", Status: "finished", StartedAt: &t1, FinishedAt: &t2, UpdatedAt: t1},
		{StepKey: "intermediate:93001:blueprint:91002", LineKey: "step", Signature: childSig + ";runs_total=8", Status: "started", StartedAt: &t3, UpdatedAt: t3},
	}
	summary, views, obsolete := summarize(lines, marks, true)
	if summary.Total != 2 || summary.Finished != 1 || summary.Started != 1 || summary.Percent != 50 {
		t.Fatalf("legacy quantity summary = %+v", summary)
	}
	if len(obsolete) != 0 {
		t.Fatalf("legacy quantity marks went to review: %+v", obsolete)
	}
	if views[0].Status != "finished" || views[0].Signature != rootSig || views[0].StartedAt == nil ||
		!views[0].StartedAt.Equal(t1) || views[0].FinishedAt == nil || !views[0].FinishedAt.Equal(t2) {
		t.Fatalf("root view = %+v", views[0])
	}
	if views[1].Status != "started" || views[1].Signature != childSig || views[1].StartedAt == nil ||
		!views[1].StartedAt.Equal(t3) {
		t.Fatalf("intermediate view did not resolve to newest legacy run signature: %+v", views[1])
	}

	// An exact current mark wins over legacy quantity rows and consumes them,
	// while a reset shadow hides legacy finished history without review.
	exact := pipeline.Progress{StepKey: "target:1", LineKey: "step", Signature: rootSig, Status: "finished", UpdatedAt: t1}
	legacy := pipeline.Progress{StepKey: "target:1", LineKey: "step", Signature: rootSig + ";runs_total=2", Status: "started", StartedAt: &t3, UpdatedAt: t3}
	summary, views, obsolete = summarize(lines[:1], []pipeline.Progress{exact, legacy}, true)
	if summary.Finished != 1 || summary.Started != 0 || views[0].Status != "finished" || len(obsolete) != 0 {
		t.Fatalf("exact mark did not win or legacy was reviewed: summary=%+v views=%+v obsolete=%+v", summary, views, obsolete)
	}
	shadow := pipeline.Progress{StepKey: "target:1", LineKey: "step", Signature: rootSig, Status: "not_started", UpdatedAt: t1}
	summary, views, obsolete = summarize(lines[:1], []pipeline.Progress{shadow, legacy}, true)
	if summary.Finished != 0 || summary.Started != 0 || views[0].Status != "not_started" || len(obsolete) != 0 {
		t.Fatalf("reset shadow failed to hide legacy: summary=%+v views=%+v obsolete=%+v", summary, views, obsolete)
	}

	// A meaningful definition change still goes to review even when only the
	// quantity token is stripped.
	changed := "gross:v1;root;product=587;recipe=blueprint:691;per_run=1;me=11;te=20;factor=90/100;decryptor=34201"
	_, views, obsolete = summarize([]pipeline.GrossLine{
		{StepKey: "target:1", LineKey: "step", Signature: changed, ProductID: 587, TargetID: 1, Runs: 5, Output: 5, Seconds: 6000},
	}, []pipeline.Progress{{StepKey: "target:1", LineKey: "step", Signature: rootSig + ";runs_total=2", Status: "finished", UpdatedAt: t2}}, true)
	if views[0].Status != "not_started" || len(obsolete) != 1 {
		t.Fatalf("definition change matched legacy quantity: views=%+v obsolete=%+v", views, obsolete)
	}

	// Count fallback still counts a legacy quantity mark when all durations are zero.
	zeroLines := []pipeline.GrossLine{{StepKey: "target:1", LineKey: "step", Signature: rootSig, ProductID: 587, TargetID: 1, Runs: 5, Output: 5, Seconds: 0}}
	summary, _, obsolete = summarize(zeroLines, marks[:1], false)
	if summary.Finished != 1 || summary.Total != 1 || summary.Percent != 100 || len(obsolete) != 0 {
		t.Fatalf("zero-duration legacy count summary = %+v obsolete=%+v", summary, obsolete)
	}
}

func TestSummarizeUsesStepRowsAndKeepsSlotMarksHistorical(t *testing.T) {
	stepLines := []pipeline.GrossLine{{
		StepKey: "target:1", LineKey: "step", Signature: "step-sig", ProductID: 587,
		Runs: 50, Output: 50, Seconds: 30000,
	}}
	marks := []pipeline.Progress{
		{StepKey: "target:1", LineKey: "step", Signature: "step-sig", Status: "finished", Note: "step note"},
		{StepKey: "target:1", LineKey: "slot:0", Signature: "step-sig", Status: "finished", Note: "old slot"},
		{StepKey: "target:1", LineKey: "slot:1", Signature: "step-sig", Status: "started", Note: "old slot two"},
	}
	summary, views, obsolete := summarize(stepLines, marks, true)
	if summary.Total != 1 || summary.Finished != 1 || summary.Started != 0 || summary.Percent != 100 {
		t.Fatalf("step summary = %+v", summary)
	}
	if len(views) != 1 || views[0].LineKey != "step" || views[0].Status != "finished" || views[0].Note != "step note" {
		t.Fatalf("step views = %+v", views)
	}
	if len(obsolete) != 2 || obsolete[0].LineKey != "slot:0" || obsolete[1].LineKey != "slot:1" ||
		obsolete[0].Note != "old slot" || obsolete[1].Note != "old slot two" {
		t.Fatalf("historical slot marks = %+v", obsolete)
	}
	// A slot mark alone never transfers to the step identity.
	summary, views, obsolete = summarize(stepLines, marks[1:2], true)
	if summary.Finished != 0 || views[0].Status != "not_started" || views[0].Note != "" ||
		len(obsolete) != 1 || obsolete[0].LineKey != "slot:0" {
		t.Fatalf("transferred slot mark: summary=%+v views=%+v obsolete=%+v", summary, views, obsolete)
	}
}

func TestApplySuggestedSplitsExamples(t *testing.T) {
	physical := func(stepKey string, runs ...int64) []pipeline.GrossLine {
		out := make([]pipeline.GrossLine, 0, len(runs))
		for i, value := range runs {
			out = append(out, pipeline.GrossLine{StepKey: stepKey, LineKey: "slot:" + strconv.Itoa(i), ProductID: 1, Runs: value, Output: value, Seconds: value})
		}
		return out
	}
	// Root Jaguar: 5 lines * 10 runs -> split "5*10".
	layout := pipeline.Layout{
		Steps: []pipeline.Step{{Key: "target:1", ProductID: 11400, Root: true, MaxRunsPerLine: 999}},
		Lines: physical("target:1", 10, 10, 10, 10, 10),
	}
	aggregate := []pipeline.GrossLine{{StepKey: "target:1", LineKey: "step", ProductID: 11400, Runs: 50, Output: 50, Seconds: 500}}
	views := []lineView{{GrossLine: aggregate[0]}}
	applySuggestedSplits(views, layout)
	if views[0].Split != "5*10" {
		t.Fatalf("Jaguar split = %q, want 5*10", views[0].Split)
	}
	// Intermediate Fernite Alloy cap 80: 320 -> "4*80"; 330 -> "4*80+10".
	for _, tc := range []struct {
		physicalRuns []int64
		total        int64
		want         string
	}{
		{[]int64{80, 80, 80, 80}, 320, "4*80"},
		{[]int64{80, 80, 80, 80, 10}, 330, "4*80+10"},
		{[]int64{10}, 10, "10"},
	} {
		layout := pipeline.Layout{
			Steps: []pipeline.Step{{Key: "intermediate:1", ProductID: 1, Root: false, MaxRunsPerLine: 80}},
			Lines: physical("intermediate:1", tc.physicalRuns...),
		}
		aggregate := []pipeline.GrossLine{{StepKey: "intermediate:1", LineKey: "step", ProductID: 1, Runs: tc.total, Output: tc.total, Seconds: tc.total}}
		views := []lineView{{GrossLine: aggregate[0]}}
		applySuggestedSplits(views, layout)
		if views[0].Split != tc.want {
			t.Fatalf("split for %v = %q, want %q", tc.physicalRuns, views[0].Split, tc.want)
		}
		if strings.Contains(views[0].Split, "1*") || strings.Contains(views[0].Split, "0*") || strings.Contains(views[0].Split, " ") {
			t.Fatalf("invalid split text %q", views[0].Split)
		}
	}
}

func TestLineGroupProgressUsesGrossSecondsThenCountFallback(t *testing.T) {
	lines := []lineView{
		{GrossLine: pipeline.GrossLine{Seconds: 600}, Status: "finished"},
		{GrossLine: pipeline.GrossLine{Seconds: 200}, Status: "started"},
		{GrossLine: pipeline.GrossLine{Seconds: 200}, Status: "not_started"},
	}
	progress := lineGroup{Lines: lines}.Progress()
	// 600 finished gross seconds of 1000 total is 60%; running steps do not
	// count toward finished work, and counts do not replace the weights.
	if progress.Total != 3 || progress.Finished != 1 || progress.Started != 1 || progress.Percent != 60 {
		t.Fatalf("time-weighted group progress = %+v", progress)
	}
	// A merged group follows its combined lines with the same weights.
	merged := arrangeLineGroups([]lineGroup{
		{Key: "first", Lines: lines[:1]},
		{Key: "second", Lines: lines[1:]},
	}, "merged", "")
	if len(merged) != 1 || merged[0].Progress() != progress {
		t.Fatalf("merged group progress = %+v, want %+v", merged, progress)
	}
	noDuration := lineGroup{Lines: []lineView{
		{Status: "finished"},
		{Status: "not_started"},
		{Status: "not_started"},
	}}
	if got := noDuration.Progress(); got.Percent != 33 || got.Finished != 1 || got.Total != 3 {
		t.Fatalf("count fallback group progress = %+v", got)
	}
}
