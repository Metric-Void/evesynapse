package pipelines

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func TestPercentTextTrimsFloatingNoise(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want string
	}{
		{.55, "55"},
		{.5, "50"},
		{.025, "2.5"},
		{.9, "90"},
		{0, "0"},
		{1, "100"},
	} {
		if got := percentText(tc.in); got != tc.want {
			t.Fatalf("percentText(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{"", "abc", "NaN", "Inf", "-Inf", "-1", "101"} {
		if _, err := percentage(bad); err == nil {
			t.Fatalf("percentage(%q) accepted", bad)
		}
	}
}

func TestQuoteEffectiveTimeFollowsRegionalUpdater(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	freshSweep := now.Add(-5 * time.Minute)
	staleSweep := now.Add(-2 * time.Hour)
	oldRow := now.Add(-4 * time.Hour)

	// An unchanged own row is verified by the region's sweep.
	if got := quoteEffectiveTime(oldRow, "region_microstructure", freshSweep); !got.Equal(freshSweep) {
		t.Fatalf("own row effective = %s, want sweep %s", got, freshSweep)
	}
	if !quoteFresh(freshSweep, freshSweep, now) {
		t.Fatal("current own row reported stale")
	}
	// A fallback row keeps its own stamp.
	if got := quoteEffectiveTime(oldRow, "contract_history", freshSweep); !got.Equal(oldRow) {
		t.Fatalf("fallback effective = %s, want row %s", got, oldRow)
	}
	if quoteFresh(oldRow, freshSweep, now) {
		t.Fatal("old fallback row reported fresh")
	}
	// A stalled sweep makes the region stale even if a row carries a newer stamp.
	if quoteFresh(now, staleSweep, now) {
		t.Fatal("quote under stale sweep reported fresh")
	}
	// Without a sweep row, the stored timestamp still applies (legacy fixtures).
	if !quoteFresh(now.Add(-time.Minute), time.Time{}, now) {
		t.Fatal("recent stored row without sweep reported stale")
	}
	if quoteFresh(oldRow, time.Time{}, now) {
		t.Fatal("old stored row without sweep reported fresh")
	}
}

func TestReactionComparisonUsesForgeMarkBothSidesAndAdjustedFee(t *testing.T) {
	now := time.Now().UTC()
	quotes := map[int64]forgeQuote{
		93001: {Name: "Input", Mark: 1000, HasMark: true, Fresh: true, Adjusted: 999, HasAdjusted: true, Effective: now},
		92001: {Name: "Output", Mark: 13, HasMark: true, Fresh: true, Adjusted: 10, HasAdjusted: true, Effective: now},
	}
	inputs := []pipeline.Ingredient{{TypeID: 93001, Quantity: 1}}
	outputs := []pipeline.Ingredient{{TypeID: 92001, Quantity: 100}}

	normal := buildReactionComparison(91001, inputs, outputs, quotes, 0)
	if normal.Profit != "30.00%" || normal.InputCost != "1,000.00 ISK" ||
		normal.OutputValue != "1,300.00 ISK" || normal.Fee != "0.00 ISK" ||
		normal.Net != "300.00 ISK" || normal.Reason != "" {
		t.Fatalf("normal comparison = %+v", normal)
	}
	if len(normal.Inputs) != 1 || normal.Inputs[0].Name != "Input" ||
		normal.Inputs[0].UnitPrice != "1,000.00 ISK" || normal.Inputs[0].Value != "1,000.00 ISK" ||
		normal.Outputs[0].Name != "Output" || normal.Outputs[0].Quantity != 100 {
		t.Fatalf("normal materials = %+v / %+v", normal.Inputs, normal.Outputs)
	}
	raw := buildReactionComparison(91002, inputs, outputs, quotes, .05)
	if raw.Profit != "25.00%" || raw.Fee != "50.00 ISK" || raw.Net != "250.00 ISK" ||
		raw.OutputValue != "1,300.00 ISK" || raw.InputCost != "1,000.00 ISK" {
		t.Fatalf("raw comparison = %+v", raw)
	}

	// Missing input quote: unavailable with a reason, not zero.
	missing := map[int64]forgeQuote{
		92001: quotes[92001], 93001: {Name: "Input"},
	}
	got := buildReactionComparison(91001, inputs, outputs, missing, 0)
	if got.Profit != reactionUnavailable || got.Net != reactionUnavailable ||
		!strings.Contains(got.Reason, "missing") || !strings.Contains(got.Reason, "Input") {
		t.Fatalf("missing input comparison = %+v", got)
	}
	// Stale quote has the same unavailable rule with a stale reason.
	stale := map[int64]forgeQuote{
		93001: quotes[93001], 92001: {Name: "Output", Mark: 13, HasMark: true, Adjusted: 10, HasAdjusted: true},
	}
	got = buildReactionComparison(91001, inputs, outputs, stale, 0)
	if got.Profit != reactionUnavailable || !strings.Contains(got.Reason, "stale") {
		t.Fatalf("stale output comparison = %+v", got)
	}
	// A fee needs adjusted prices for reprocessed outputs; zero fee does not.
	noAdjusted := map[int64]forgeQuote{
		93001: quotes[93001],
		92001: {Name: "Output", Mark: 13, HasMark: true, Fresh: true},
	}
	got = buildReactionComparison(91002, inputs, outputs, noAdjusted, .05)
	if got.Profit != reactionUnavailable || !strings.Contains(got.Reason, "adjusted") {
		t.Fatalf("missing adjusted comparison = %+v", got)
	}
	if zero := buildReactionComparison(91002, inputs, outputs, noAdjusted, 0); zero.Profit != "30.00%" {
		t.Fatalf("zero fee needed adjusted price: %+v", zero)
	}
}

func TestUnrefinedComparisonIngredientsUseBatchOutputs(t *testing.T) {
	pair := pipeline.ReactionPair{
		ProductID: 92001, NormalFormula: 91001, NormalOutput: 10,
		RawFormula: 91002, RawProductID: 92002, RawOutput: 1, RawPortionSize: 1,
	}
	entry := pipeline.ReactionCatalogEntry{
		Pair: pair, RawOutputs: []pipeline.Ingredient{
			{TypeID: 92001, Quantity: 10},
			{TypeID: 93002, Quantity: 4},
		},
	}
	outputs, err := unrefinedComparisonIngredients(entry, .5)
	if err != nil {
		t.Fatal(err)
	}
	if len(outputs) != 2 || outputs[0].TypeID != 92001 || outputs[0].Quantity != 5 ||
		outputs[1].TypeID != 93002 || outputs[1].Quantity != 2 {
		t.Fatalf("unrefined outputs = %+v", outputs)
	}
	// Zero yield keeps only the zero primary batch, never byproduct noise.
	outputs, err = unrefinedComparisonIngredients(entry, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(outputs) != 1 || outputs[0].TypeID != 92001 || outputs[0].Quantity != 0 {
		t.Fatalf("zero yield outputs = %+v", outputs)
	}
	// A single-output pair leaves no byproducts.
	entry.RawOutputs = []pipeline.Ingredient{{TypeID: 92001, Quantity: 10}}
	outputs, err = unrefinedComparisonIngredients(entry, .55)
	if err != nil {
		t.Fatal(err)
	}
	if len(outputs) != 1 || outputs[0].Quantity != 5 {
		t.Fatalf("single output = %+v", outputs)
	}
}

func TestPercentageParsesExactDecimalYields(t *testing.T) {
	entry := pipeline.ReactionCatalogEntry{
		Pair: pipeline.ReactionPair{
			ProductID: 1, NormalFormula: 10, NormalOutput: 1000000,
			RawFormula: 11, RawProductID: 2, RawOutput: 1, RawPortionSize: 1,
		},
		RawOutputs: []pipeline.Ingredient{{TypeID: 1, Quantity: 1_000_000}},
	}
	for _, tc := range []struct {
		raw  string
		want int64
	}{
		{"90.6", 906000},
		{"85.8", 858000},
		{"80.9", 809000},
		{"55", 550000},
	} {
		fraction, err := percentage(tc.raw)
		if err != nil {
			t.Fatalf("percentage(%q): %v", tc.raw, err)
		}
		batch, err := (pipeline.UnrefinedRecipe{Entry: entry, ScrapYield: fraction}).ForRuns(1)
		if err != nil {
			t.Fatalf("ForRuns at %s%%: %v", tc.raw, err)
		}
		if batch.Output != tc.want {
			t.Fatalf("ForRuns at %s%% output = %d, want %d (yield %v)", tc.raw, batch.Output, tc.want, fraction)
		}
	}
}

func TestOptionalSwitchAndScalarFieldsRejectMalformed(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want bool
		ok   bool
	}{
		{"1", true, true},
		{"0", false, false},
		{"yes", false, false},
		{"", false, false},
	} {
		on, err := optionalSwitch(url.Values{"ores": {tc.raw}}, "ores")
		if (err == nil) != tc.ok || on != tc.want {
			t.Fatalf("optionalSwitch(%q) = %v, %v; want %v, ok=%v", tc.raw, on, err, tc.want, tc.ok)
		}
	}
	if on, err := optionalSwitch(url.Values{}, "ores"); err != nil || on {
		t.Fatalf("absent switch = %v, %v; want false, nil", on, err)
	}
	if _, err := optionalSwitch(url.Values{"ores": {"1", "1"}}, "ores"); err == nil {
		t.Fatal("duplicate switch accepted")
	}
	if _, err := singleFormValue(url.Values{}, "ore_yield"); err == nil {
		t.Fatal("missing scalar field accepted")
	}
	if _, err := singleFormValue(url.Values{"ore_yield": {"1", "2"}}, "ore_yield"); err == nil {
		t.Fatal("duplicate scalar field accepted")
	}
	if v, err := singleFormValue(url.Values{"ore_yield": {"90.6"}}, "ore_yield"); err != nil || v != "90.6" {
		t.Fatalf("singleFormValue = %q, %v", v, err)
	}
}

func TestReactionRouteValueRequiresOneExplicitChoice(t *testing.T) {
	route := func(values url.Values) (string, bool) {
		return reactionRouteValue(&http.Request{PostForm: values}, "42", 42)
	}
	if raw, ok := route(url.Values{"route_42": {"raw"}}); !ok || raw != "raw" {
		t.Fatalf("single route = %q, %v", raw, ok)
	}
	for name, values := range map[string]url.Values{
		"missing":   {},
		"empty":     {"route_42": {""}},
		"unknown":   {"route_42": {"other"}},
		"duplicate": {"route_42": {"normal", "raw"}},
	} {
		if _, ok := route(values); ok {
			t.Fatalf("%s route was accepted: %v", name, values)
		}
	}
	if raw, ok := reactionRouteValue(&http.Request{PostForm: url.Values{"route_042": {"normal"}}}, "042", 42); !ok || raw != "normal" {
		t.Fatalf("formatted alias route = %q, %v", raw, ok)
	}
	if _, ok := reactionRouteValue(&http.Request{PostForm: url.Values{
		"route_042": {"normal"}, "route_42": {"raw"},
	}}, "042", 42); ok {
		t.Fatal("duplicate route spellings accepted")
	}
}
