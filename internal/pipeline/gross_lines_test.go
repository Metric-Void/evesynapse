package pipeline

import "testing"

func TestGrossLinesRespectsExplicitRootAndIntermediateSplits(t *testing.T) {
	configs := []ConfiguredRecipe{
		{Recipe: Recipe{ProductID: 1, Output: 1, Inputs: []Ingredient{{2, 1}}}, FactorNumerator: 9, FactorDenominator: 10, MaxRunsPerLine: 2},
		{Recipe: Recipe{ProductID: 2, Output: 1, Inputs: []Ingredient{{3, 5}}}, FactorNumerator: 9, FactorDenominator: 10, MaxRunsPerLine: 1},
	}
	rows, err := GrossLines([]RootBatch{{ProductID: 1, RunsPerLine: 2, Lines: 1}, {ProductID: 2, RunsPerLine: 1, Lines: 1}}, configs)
	if err != nil || len(rows) != 3 {
		t.Fatalf("gross %+v: %v", rows, err)
	}
	// Component 2: one explicit final run plus two intermediate runs in
	// separate one-run lines. Each line needs ceil(5 × .9) = 5.
	if rows[1].Final != 1 || rows[1].Intermediate != 2 || rows[1].Runs != 3 || rows[2].Intermediate != 15 {
		t.Fatalf("split gross %+v", rows)
	}
	configs[1].MaxRunsPerLine = 2
	rows, err = GrossLines([]RootBatch{{ProductID: 1, RunsPerLine: 2, Lines: 1}, {ProductID: 2, RunsPerLine: 1, Lines: 1}}, configs)
	if err != nil || rows[2].Intermediate != 14 { // 5 for final + 9 for intermediate.
		t.Fatalf("batched gross %+v: %v", rows, err)
	}
}

func TestGrossLinesRejectsCyclesAndUnknownTargets(t *testing.T) {
	config := ConfiguredRecipe{Recipe: Recipe{ProductID: 1, Output: 1, Inputs: []Ingredient{{1, 1}}},
		FactorNumerator: 1, FactorDenominator: 1, MaxRunsPerLine: 1}
	if _, err := GrossLines([]RootBatch{{1, 1, 1}}, []ConfiguredRecipe{config}); err == nil {
		t.Fatal("cycle accepted")
	}
	if _, err := GrossLines([]RootBatch{{2, 1, 1}}, nil); err == nil {
		t.Fatal("missing target recipe accepted")
	}
}

func TestGrossLinesPreservesRootParallelRounding(t *testing.T) {
	configs := []ConfiguredRecipe{{Recipe: Recipe{ProductID: 1, Output: 1, Inputs: []Ingredient{{2, 5}}},
		FactorNumerator: 9, FactorDenominator: 10, MaxRunsPerLine: 100}}
	twoLines, err := GrossLines([]RootBatch{{1, 1, 2}}, configs)
	if err != nil || twoLines[1].Intermediate != 10 {
		t.Fatalf("two lines: %+v %v", twoLines, err)
	}
	oneLine, err := GrossLines([]RootBatch{{1, 2, 1}}, configs)
	if err != nil || oneLine[1].Intermediate != 9 {
		t.Fatalf("one line: %+v %v", oneLine, err)
	}
}
