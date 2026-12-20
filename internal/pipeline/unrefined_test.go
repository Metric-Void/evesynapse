package pipeline

import (
	"math"
	"math/big"
	"reflect"
	"strings"
	"testing"
)

func neoUnrefinedRecipe(yield float64) UnrefinedRecipe {
	return UnrefinedRecipe{
		ScrapYield: yield,
		Entry: ReactionCatalogEntry{
			Pair: ReactionPair{
				ProductID: 16667, NormalFormula: 46176, NormalOutput: 200,
				RawFormula: 46199, RawProductID: 29661, RawOutput: 1, RawPortionSize: 1,
			},
			NormalInputs: []Ingredient{{16646, 100}, {16644, 100}, {4247, 5}},
			RawInputs:    []Ingredient{{16646, 100}, {16644, 100}, {4247, 5}},
			RawOutputs:   []Ingredient{{16646, 173}, {16667, 73}},
		},
	}
}

func TestUnrefinedNeoBoundariesAndBatches(t *testing.T) {
	recipe := neoUnrefinedRecipe(.55)
	for _, tc := range []struct {
		runs, output, byproduct int64
	}{
		{1, 40, 95},
		{2, 80, 190},
		{5, 200, 475},
	} {
		batch, err := recipe.ForRuns(tc.runs)
		if err != nil {
			t.Fatalf("ForRuns(%d): %v", tc.runs, err)
		}
		if batch.Pair != recipe.Entry.Pair || batch.ScrapYield != .55 ||
			batch.Runs != tc.runs || batch.RawQuantity != tc.runs || batch.Remainder != 0 ||
			batch.Output != tc.output ||
			!reflect.DeepEqual(batch.Byproducts, []Ingredient{{16646, tc.byproduct}}) {
			t.Fatalf("ForRuns(%d) = %+v", tc.runs, batch)
		}
	}

	empty, err := recipe.ForRuns(0)
	if err != nil {
		t.Fatalf("zero runs: %v", err)
	}
	if empty.Runs != 0 || empty.RawQuantity != 0 || empty.Remainder != 0 || empty.Output != 0 ||
		!reflect.DeepEqual(empty.Byproducts, []Ingredient{{16646, 0}}) {
		t.Fatalf("zero-run batch = %+v", empty)
	}

	for _, tc := range []struct {
		demand, runs, output int64
	}{
		{40, 1, 40},
		{41, 2, 80},
		{200, 5, 200},
		{201, 6, 240},
	} {
		batch, err := recipe.ForDemand(tc.demand)
		if err != nil {
			t.Fatalf("ForDemand(%d): %v", tc.demand, err)
		}
		if batch.Runs != tc.runs || batch.Output != tc.output || batch.Output < tc.demand {
			t.Fatalf("ForDemand(%d) = %+v, want runs %d output %d", tc.demand, batch, tc.runs, tc.output)
		}
		if tc.runs > 1 {
			previous, err := recipe.ForRuns(tc.runs - 1)
			if err != nil {
				t.Fatal(err)
			}
			if previous.Output >= tc.demand {
				t.Fatalf("%d runs already cover demand %d: %+v", tc.runs-1, tc.demand, previous)
			}
		}
	}
	zero, err := recipe.ForDemand(0)
	if err != nil || zero.Runs != 0 || zero.Output != 0 {
		t.Fatalf("zero demand = %+v, %v", zero, err)
	}
	if _, err := recipe.ForDemand(-1); err == nil {
		t.Fatal("negative demand accepted")
	}
	if _, err := recipe.ForRuns(-1); err == nil {
		t.Fatal("negative runs accepted")
	}
}

func TestUnrefinedSingleOutputAndValidation(t *testing.T) {
	single := UnrefinedRecipe{
		ScrapYield: .55,
		Entry: ReactionCatalogEntry{
			Pair: ReactionPair{
				ProductID: 17769, NormalFormula: 46173, NormalOutput: 200,
				RawFormula: 46201, RawProductID: 29659, RawOutput: 1, RawPortionSize: 1,
			},
			RawOutputs: []Ingredient{{17769, 73}},
		},
	}
	batch, err := single.ForDemand(40)
	if err != nil || batch.Runs != 1 || batch.Output != 40 || len(batch.Byproducts) != 0 {
		t.Fatalf("single output demand = %+v, %v", batch, err)
	}
	batch, err = single.ForRuns(2)
	if err != nil || batch.Output != 80 || len(batch.Byproducts) != 0 {
		t.Fatalf("single output runs = %+v, %v", batch, err)
	}

	missing := single
	missing.Entry.RawOutputs = []Ingredient{{16646, 173}}
	if _, err := missing.ForRuns(1); err == nil || !strings.Contains(err.Error(), "missing its normal product") {
		t.Fatalf("missing primary output error = %v", err)
	}
	duplicate := neoUnrefinedRecipe(.55)
	duplicate.Entry.RawOutputs = []Ingredient{{16646, 173}, {16667, 73}, {16667, 1}}
	if _, err := duplicate.ForRuns(1); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate output error = %v", err)
	}
	invalidPair := neoUnrefinedRecipe(.55)
	invalidPair.Entry.Pair.RawPortionSize = 0
	if _, err := invalidPair.ForRuns(1); err == nil {
		t.Fatal("invalid pair accepted")
	}
	for _, yield := range []float64{math.NaN(), math.Inf(1), -.1, 1.1} {
		invalidYield := neoUnrefinedRecipe(yield)
		if _, err := invalidYield.ForRuns(1); err == nil {
			t.Fatalf("invalid yield %v accepted", yield)
		}
		if _, err := invalidYield.ForDemand(40); err == nil {
			t.Fatalf("invalid yield %v demand accepted", yield)
		}
	}
}

func TestUnrefinedZeroYieldCannotSatisfyDemand(t *testing.T) {
	recipe := neoUnrefinedRecipe(0)
	if _, err := recipe.ForDemand(1); err == nil || !strings.Contains(err.Error(), "zero yield") {
		t.Fatalf("zero yield demand error = %v", err)
	}
	if _, err := recipe.ForDemand(40); err == nil || !strings.Contains(err.Error(), "zero yield") {
		t.Fatalf("zero yield demand error = %v", err)
	}
	batch, err := recipe.ForRuns(1)
	if err != nil || batch.Runs != 1 || batch.RawQuantity != 1 || batch.Output != 0 ||
		!reflect.DeepEqual(batch.Byproducts, []Ingredient{{16646, 0}}) {
		t.Fatalf("zero yield actual batch = %+v, %v", batch, err)
	}
	if zero, err := recipe.ForDemand(0); err != nil || zero.Runs != 0 {
		t.Fatalf("zero yield zero demand = %+v, %v", zero, err)
	}
}

func TestUnrefinedCompletePortionsAndRemainder(t *testing.T) {
	recipe := neoUnrefinedRecipe(.55)
	recipe.Entry.Pair.RawPortionSize = 2
	batch, err := recipe.ForRuns(5)
	if err != nil {
		t.Fatal(err)
	}
	// Five raw intermediates at portion size two give two complete portions
	// and one raw remainder; complete portions are multiplied before floor.
	if batch.RawQuantity != 5 || batch.Remainder != 1 || batch.Output != 80 ||
		!reflect.DeepEqual(batch.Byproducts, []Ingredient{{16646, 190}}) {
		t.Fatalf("portion batch = %+v", batch)
	}
	for _, tc := range []struct {
		demand, runs, output int64
	}{
		{40, 2, 40},
		{41, 4, 80},
	} {
		got, err := recipe.ForDemand(tc.demand)
		if err != nil {
			t.Fatal(err)
		}
		if got.Runs != tc.runs || got.Output != tc.output {
			t.Fatalf("ForDemand(%d) = %+v, want runs %d output %d", tc.demand, got, tc.runs, tc.output)
		}
	}
}

func TestUnrefinedNoInputNettingAndCheckedOverflow(t *testing.T) {
	recipe := neoUnrefinedRecipe(.55)
	inputs := append([]Ingredient(nil), recipe.Entry.RawInputs...)
	batch, err := recipe.ForRuns(5)
	if err != nil {
		t.Fatal(err)
	}
	// Recovered Mercury is a planned byproduct, not a reduction of the
	// formula's unnetted Mercury input.
	if !reflect.DeepEqual(recipe.Entry.RawInputs, inputs) {
		t.Fatalf("raw inputs changed: %+v", recipe.Entry.RawInputs)
	}
	if len(batch.Byproducts) != 1 || batch.Byproducts[0] != (Ingredient{16646, 475}) {
		t.Fatalf("Mercury byproduct = %+v", batch.Byproducts)
	}

	overflow := neoUnrefinedRecipe(.55)
	overflow.Entry.Pair.RawOutput = 2
	if _, err := overflow.ForRuns(math.MaxInt64/2 + 1); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("raw quantity overflow error = %v", err)
	}
	if _, err := overflow.ForDemand(math.MaxInt64); err == nil || !strings.Contains(err.Error(), "overflow") {
		t.Fatalf("demand run overflow error = %v", err)
	}
}

func TestYieldFractionExactDecimal(t *testing.T) {
	for _, tc := range []struct {
		yield    float64
		num, den int64
	}{
		{.55, 11, 20},
		{.9, 9, 10},
		{.95, 19, 20},
		{0, 0, 1},
		{1, 1, 1},
	} {
		num, den, err := yieldFraction(tc.yield)
		if err != nil || num != tc.num || den != tc.den {
			t.Fatalf("yieldFraction(%v) = %d/%d, %v; want %d/%d", tc.yield, num, den, err, tc.num, tc.den)
		}
	}
}

func TestConvertLargeDecimalDenominatorUsesCheckedBigFallback(t *testing.T) {
	yield := 0.1234567890123457
	num, den, err := yieldFraction(yield)
	if err != nil {
		t.Fatal(err)
	}
	gross := int64(math.MaxInt64)
	remainder := gross % den
	if remainder == 0 || num <= math.MaxInt64/remainder {
		t.Fatalf("fixture must exercise large remainder product: yield=%d/%d remainder=%d", num, den, remainder)
	}
	outputs, rest, err := Convert(Conversion{
		InputType: 1, PortionSize: 1, Outputs: []Ingredient{{2, 1}},
	}, gross, num, den)
	if err != nil {
		t.Fatalf("Convert refused valid large-denominator yield: %v", err)
	}
	expected := new(big.Int).Mul(big.NewInt(gross), big.NewInt(num))
	expected.Quo(expected, big.NewInt(den))
	if !expected.IsInt64() || rest != 0 || len(outputs) != 1 || outputs[0].Quantity != expected.Int64() {
		t.Fatalf("Convert = %+v remainder %d, want %s", outputs, rest, expected)
	}
}
