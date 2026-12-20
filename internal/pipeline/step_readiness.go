package pipeline

import "fmt"

// stepLineRequirements computes one physical line's actual immediate
// ingredient demand for the given recipe runs. It uses the same per-line
// material calculation as plan expansion, including effective ME, facility
// factors, the one-per-run floor, reaction raw inputs and PI's neutral site.
// Invention/copy consumables are not direct manufacturing ingredients and are
// therefore never included here.
func stepLineRequirements(cfg planConfig, runs int64) (map[int64]int64, error) {
	if runs <= 0 {
		return map[int64]int64{}, nil
	}
	out := make(map[int64]int64, len(cfg.Recipe.Inputs))
	for _, ingredient := range cfg.Recipe.Inputs {
		qty, err := lineMaterial(cfg, ingredient.Quantity, runs)
		if err != nil {
			return nil, fmt.Errorf("material line overflow for %d", ingredient.TypeID)
		}
		total, err := checkedAdd(out[ingredient.TypeID], qty)
		if err != nil {
			return nil, fmt.Errorf("material demand overflow for %d", ingredient.TypeID)
		}
		out[ingredient.TypeID] = total
	}
	return out, nil
}

func stepRequirementsForLines(cfg planConfig, lineRuns []int64) (map[int64]int64, error) {
	totals := make(map[int64]int64, len(cfg.Recipe.Inputs))
	for _, runs := range lineRuns {
		if runs <= 0 {
			continue
		}
		req, err := stepLineRequirements(cfg, runs)
		if err != nil {
			return nil, err
		}
		for typeID, qty := range req {
			total, err := checkedAdd(totals[typeID], qty)
			if err != nil {
				return nil, fmt.Errorf("material demand overflow for %d", typeID)
			}
			totals[typeID] = total
		}
	}
	return totals, nil
}

func stepRequirementsFit(req map[int64]int64, available map[int64]int64) bool {
	for typeID, qty := range req {
		if qty > available[typeID] {
			return false
		}
	}
	return true
}

// stepSplitRunsFit reports whether a total run count split under lineCap fits
// the available physical supply. Full lines are checked arithmetically against
// the cached per-full-line requirement, then the partial remainder line uses
// the exact per-line calculation, so work stays logarithmic in run count.
func stepSplitRunsFit(cfg planConfig, runs, lineCap int64, fullLineReq map[int64]int64, available map[int64]int64) (bool, error) {
	if runs <= 0 {
		return true, nil
	}
	if lineCap <= 0 || runs <= lineCap {
		req, err := stepLineRequirements(cfg, runs)
		if err != nil {
			return false, err
		}
		return stepRequirementsFit(req, available), nil
	}
	fullLines := runs / lineCap
	tail := runs % lineCap
	var tailReq map[int64]int64
	if tail > 0 {
		var err error
		tailReq, err = stepLineRequirements(cfg, tail)
		if err != nil {
			return false, err
		}
	}
	checkType := func(typeID, perLine int64) (bool, error) {
		total, ok := checkedMul(perLine, fullLines)
		if !ok {
			return false, fmt.Errorf("material demand overflow for %d", typeID)
		}
		if tailReq != nil {
			var err error
			total, err = checkedAdd(total, tailReq[typeID])
			if err != nil {
				return false, fmt.Errorf("material demand overflow for %d", typeID)
			}
		}
		return total <= available[typeID], nil
	}
	for typeID, perLine := range fullLineReq {
		ok, err := checkType(typeID, perLine)
		if err != nil || !ok {
			return ok, err
		}
	}
	// All recipe inputs yield a positive quantity for a positive line, so the
	// full-line and tail-line key sets match. Keep the explicit tail pass for
	// safety against unusual inputs.
	for typeID := range tailReq {
		if _, ok := fullLineReq[typeID]; ok {
			continue
		}
		ok, err := checkType(typeID, 0)
		if err != nil || !ok {
			return ok, err
		}
	}
	return true, nil
}

// liveStepStartability computes the physical hangar readiness for one live
// residual step suggestion without mutating any allocation state. available is
// the pre-job hangar quantity by type (any site, after enabled conversions and
// earlier jobs, with incoming and planned production excluded). Each step is
// evaluated independently with that same full pre-job quantity.
func liveStepStartability(cfg planConfig, liveRuns int64, liveLineRuns []int64, available map[int64]int64) (int64, bool, bool, error) {
	if liveRuns <= 0 {
		return 0, false, false, nil
	}
	if len(liveLineRuns) == 0 {
		liveLineRuns = []int64{liveRuns}
	}
	allReq, err := stepRequirementsForLines(cfg, liveLineRuns)
	if err != nil {
		return 0, false, false, err
	}
	canStartAll := stepRequirementsFit(allReq, available)

	canStartSplit := false
	seenRuns := make(map[int64]bool, len(liveLineRuns))
	for _, runs := range liveLineRuns {
		if runs <= 0 || seenRuns[runs] {
			continue
		}
		seenRuns[runs] = true
		req, err := stepLineRequirements(cfg, runs)
		if err != nil {
			return 0, false, false, err
		}
		if stepRequirementsFit(req, available) {
			canStartSplit = true
			break
		}
	}
	if canStartAll {
		return liveRuns, canStartSplit, true, nil
	}

	var lineCap int64
	for _, runs := range liveLineRuns {
		if runs > lineCap {
			lineCap = runs
		}
	}
	if lineCap <= 0 {
		lineCap = liveRuns
	}
	var fullLineReq map[int64]int64
	if liveRuns > lineCap {
		fullLineReq, err = stepLineRequirements(cfg, lineCap)
		if err != nil {
			return 0, false, false, err
		}
	}
	lo, hi := int64(0), liveRuns-1
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		fits, err := stepSplitRunsFit(cfg, mid, lineCap, fullLineReq, available)
		if err != nil {
			return 0, false, false, err
		}
		if fits {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo, canStartSplit, canStartAll, nil
}
