package industryrules

import (
	"fmt"
	"math"
)

type FacilityCandidate struct {
	ID        int64
	Factors   Factors
	Supported bool // caller has established activity/product/service support
}

func validFactor(n float64) bool {
	return n > 0 && !math.IsNaN(n) && !math.IsInf(n, 0)
}

// Compose applies separate hull and resolved rig factors exactly once.
func Compose(hull, rig Factors) (Factors, error) {
	if !validFactor(hull.Material) || !validFactor(hull.Time) || !validFactor(hull.Cost) ||
		!validFactor(rig.Material) || !validFactor(rig.Time) || !validFactor(rig.Cost) {
		return Factors{}, fmt.Errorf("incomplete facility factors")
	}
	out := Factors{Material: hull.Material * rig.Material, Time: hull.Time * rig.Time, Cost: hull.Cost * rig.Cost}
	if !validFactor(out.Material) || !validFactor(out.Time) || !validFactor(out.Cost) {
		return Factors{}, fmt.Errorf("invalid composed facility factors")
	}
	return out, nil
}

// AutoFacility chooses the supported candidate with the best material factor,
// then time, then stable ID. It does not prove service or fitting validity.
func AutoFacility(candidates []FacilityCandidate) (FacilityCandidate, bool, error) {
	var best FacilityCandidate
	found := false
	for _, candidate := range candidates {
		if !candidate.Supported {
			continue
		}
		if candidate.ID <= 0 || !validFactor(candidate.Factors.Material) || !validFactor(candidate.Factors.Time) || !validFactor(candidate.Factors.Cost) {
			return FacilityCandidate{}, false, fmt.Errorf("invalid supported facility")
		}
		if !found || candidate.Factors.Material < best.Factors.Material ||
			(candidate.Factors.Material == best.Factors.Material && candidate.Factors.Time < best.Factors.Time) ||
			(candidate.Factors.Material == best.Factors.Material && candidate.Factors.Time == best.Factors.Time && candidate.ID < best.ID) {
			best, found = candidate, true
		}
	}
	return best, found, nil
}
