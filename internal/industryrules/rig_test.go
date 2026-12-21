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

func TestActivityFactorsResolveFilterlessInventionModifiers(t *testing.T) {
	mods := []Modifier{
		{RigID: 43881, Activity: "invention", Dimension: "time", Percent: -24, SecurityMult: 2.1},
		{RigID: 43879, Activity: "invention", Dimension: "cost", Percent: -10, SecurityMult: 2.1},
		{RigID: 43892, Activity: "copying", Dimension: "time", Percent: -24, SecurityMult: 2.1},
	}
	got, err := ActivityFactors("invention", mods)
	if err != nil || math.Abs(got.Time-0.496) > 1e-9 || math.Abs(got.Cost-0.79) > 1e-9 || got.Material != 1 {
		t.Fatalf("activity factors %+v: %v", got, err)
	}
	filtered := append([]Modifier(nil), mods...)
	filtered = append(filtered, Modifier{RigID: 900001, Activity: "invention", Dimension: "time",
		Filter: &Filter{Groups: map[int64]bool{25: true}}, Percent: -10, SecurityMult: 1})
	if _, err := ActivityFactors("invention", filtered); err == nil {
		t.Fatal("product-filtered invention modifier accepted without a product")
	}
	overlap := []Modifier{
		{RigID: 1, Activity: "invention", Dimension: "time", Percent: -10, SecurityMult: 1},
		{RigID: 2, Activity: "invention", Dimension: "time", Percent: -20, SecurityMult: 1},
	}
	if _, err := ActivityFactors("invention", overlap); err == nil {
		t.Fatal("overlapping invention modifiers silently applied")
	}
}
