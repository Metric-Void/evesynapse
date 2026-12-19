package industryrules

import (
	"math"
	"testing"
)

func TestRigFactorsUseProductFiltersAndSecurity(t *testing.T) {
	rifter := Product{TypeID: 587, GroupID: 25, CategoryID: 6}
	jaguar := Product{TypeID: 11400, GroupID: 324, CategoryID: 6}
	mods := []Modifier{
		{RigID: 37154, Activity: "manufacturing", Dimension: "material", Filter: &Filter{Groups: map[int64]bool{25: true}}, Percent: -2, SecurityMult: 1.9},
		{RigID: 43855, Activity: "manufacturing", Dimension: "material", Filter: &Filter{Groups: map[int64]bool{324: true}}, Percent: -2.4, SecurityMult: 1.9},
	}
	a, err := RigFactors(rifter, "manufacturing", mods)
	if err != nil || math.Abs(a.Material-0.962) > 1e-9 {
		t.Fatalf("rifter %+v %v", a, err)
	}
	b, err := RigFactors(jaguar, "manufacturing", mods)
	if err != nil || math.Abs(b.Material-0.9544) > 1e-9 {
		t.Fatalf("jaguar %+v %v", b, err)
	}
}

func TestRigFactorsEmptyFiltersAndOverlap(t *testing.T) {
	product := Product{1, 2, 3}
	empty := Modifier{RigID: 1, Activity: "manufacturing", Dimension: "time", Filter: &Filter{}, Percent: -20, SecurityMult: 1}
	got, err := RigFactors(product, "manufacturing", []Modifier{empty})
	if err != nil || got.Time != 1 {
		t.Fatalf("empty filter %+v %v", got, err)
	}
	empty.Filter = nil
	if _, err := RigFactors(product, "manufacturing", []Modifier{empty, empty}); err == nil {
		t.Fatal("overlap silently applied")
	}
}
