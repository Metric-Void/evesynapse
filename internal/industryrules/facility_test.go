package industryrules

import (
	"math"
	"testing"
)

func TestFacilityFactorsAndAutoSelection(t *testing.T) {
	hull := Factors{Material: .99, Time: .85, Cost: .97}
	rig := Factors{Material: .962, Time: 1, Cost: 1}
	factors, err := Compose(hull, rig)
	if err != nil || math.Abs(factors.Material-.95238) > 1e-9 || factors.Time != .85 || factors.Cost != .97 {
		t.Fatalf("composed %+v: %v", factors, err)
	}
	chosen, ok, err := AutoFacility([]FacilityCandidate{
		{ID: 1, Factors: Factors{Material: .9, Time: .5, Cost: 1}, Supported: false},
		{ID: 3, Factors: Factors{Material: .95, Time: .8, Cost: 1}, Supported: true},
		{ID: 2, Factors: Factors{Material: .95, Time: .7, Cost: 1}, Supported: true},
	})
	if err != nil || !ok || chosen.ID != 2 {
		t.Fatalf("auto choice %+v %v %v", chosen, ok, err)
	}
	if _, err := Compose(Factors{}, rig); err == nil {
		t.Fatal("unknown hull factors treated as neutral")
	}
}
