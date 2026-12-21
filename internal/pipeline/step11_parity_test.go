package pipeline

import (
	"testing"

	"evesynapse/internal/buildplan"
)

type step11PlannerSource map[int64]*buildplan.Blueprint

func (s step11PlannerSource) BlueprintForProduct(productTypeID int64) (*buildplan.Blueprint, bool) {
	bp, ok := s[productTypeID]
	return bp, ok
}

// TestStep11BuildPlannerFormulaParity pins the pipeline's material and time
// arithmetic to the original Build Planner engine over the same inputs,
// including the one-per-run floor and ME/TE boundaries. Existing reaction
// parity with reactionplan lives in materials_parity_test.go.
func TestStep11BuildPlannerFormulaParity(t *testing.T) {
	for _, base := range []int64{1, 2, 5, 10, 100, 1000} {
		for _, runs := range []int64{1, 2, 3, 5, 10} {
			for _, me := range []int64{0, 5, 10} {
				want := buildplan.MaterialForRuns(base, runs, int(me))
				got, err := MaterialForLine(base, runs, 100-me, 100)
				if err != nil || got != want {
					t.Fatalf("material parity base=%d runs=%d me=%d: got %d err=%v want %d",
						base, runs, me, got, err, want)
				}
			}
			for _, te := range []int64{0, 10, 20} {
				want := buildplan.JobSeconds(3600, runs, int(te))
				got, err := timeQuantity(3600, runs, te, 1)
				if err != nil || got != want {
					t.Fatalf("time parity runs=%d te=%d: got %d err=%v want %d",
						runs, te, got, err, want)
				}
			}
		}
	}
}

// TestStep11BuildPlannerGrossParity expands the same linear fixture through
// both the old Build Planner tree engine and the pipeline gross expansion.
// Totals and whole-run child production must agree.
func TestStep11BuildPlannerGrossParity(t *testing.T) {
	src := step11PlannerSource{
		1001: {BlueprintTypeID: 2001, ProductTypeID: 1001, ProductQuantity: 1, TimeSeconds: 600,
			Materials: []buildplan.Material{{TypeID: 1002, Quantity: 2}, {TypeID: 34, Quantity: 10}}},
		1002: {BlueprintTypeID: 2002, ProductTypeID: 1002, ProductQuantity: 1, TimeSeconds: 300,
			Materials: []buildplan.Material{{TypeID: 34, Quantity: 5}}},
	}
	old, err := buildplan.Build(src, 1001, buildplan.Input{Runs: 1})
	if err != nil {
		t.Fatalf("buildplan.Build: %v", err)
	}
	rows, err := Gross([]Ingredient{{TypeID: 1001, Quantity: 1}}, []Recipe{
		{ProductID: 1001, Output: 1, Inputs: []Ingredient{{TypeID: 1002, Quantity: 2}, {TypeID: 34, Quantity: 10}}},
		{ProductID: 1002, Output: 1, Inputs: []Ingredient{{TypeID: 34, Quantity: 5}}},
	})
	if err != nil {
		t.Fatalf("Gross: %v", err)
	}
	byType := map[int64]Requirement{}
	for _, row := range rows {
		byType[row.TypeID] = row
	}
	if byType[1001].Final != 1 || byType[1001].Runs != 1 || byType[1001].Produced != 1 {
		t.Fatalf("pipeline root row = %+v", byType[1001])
	}
	if byType[1002].Intermediate != 2 || byType[1002].Runs != 2 || byType[1002].Produced != 2 {
		t.Fatalf("pipeline child row = %+v", byType[1002])
	}
	if byType[34].Intermediate != 20 {
		t.Fatalf("pipeline raw row = %+v", byType[34])
	}
	var oldRaw, oldChildRuns int64
	buildplan.Walk(old.Root, func(n *buildplan.Node) {
		if n.TypeID == 1002 && n.Blueprint != nil {
			oldChildRuns += n.Runs
		}
		if n.TypeID == 34 && n.Blueprint == nil {
			oldRaw += n.RequiredQty
		}
	})
	if oldRaw != byType[34].Intermediate || oldChildRuns != byType[1002].Runs {
		t.Fatalf("old planner raw=%d childRuns=%d, pipeline raw=%d childRuns=%d",
			oldRaw, oldChildRuns, byType[34].Intermediate, byType[1002].Runs)
	}
	if old.TotalSeconds != 600+2*300 {
		t.Fatalf("old planner total seconds = %d", old.TotalSeconds)
	}
	// The same per-node time formula the pipeline uses for this fixture.
	rootSeconds, err := timeQuantity(600, 1, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	childSeconds, err := timeQuantity(300, byType[1002].Runs, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rootSeconds+childSeconds != old.TotalSeconds {
		t.Fatalf("pipeline time total=%d, old planner=%d", rootSeconds+childSeconds, old.TotalSeconds)
	}
}
