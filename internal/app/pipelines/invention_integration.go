package pipelines

import (
	"math"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pipeline"
)

// normalizePlanInventionFacility keeps an unavailable invention facility
// neutral: no speed or cost change until an eligible site is selected.
func normalizePlanInventionFacility(f industryfac.InventionFacility) industryfac.InventionFacility {
	if !planInventionFinite(f.Time) || f.Time <= 0 {
		f.Time = 1
	}
	if !planInventionFinite(f.Cost) || f.Cost <= 0 {
		f.Cost = 1
	}
	return f
}

func planInventionFinite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func planInventionTimeFactor(factor float64) float64 {
	if !planInventionFinite(factor) || factor <= 0 {
		return 1
	}
	return factor
}

// scalePlanInventionSeconds applies a facility time multiplier once to an
// invention duration. It mirrors EVE's hundredth-of-a-second rounding before
// rounding up to whole seconds, and leaves copying durations alone.
func scalePlanInventionSeconds(seconds int64, factor float64) int64 {
	if seconds <= 0 {
		return seconds
	}
	factor = planInventionTimeFactor(factor)
	if factor == 1 {
		return seconds
	}
	scaled := math.Round(float64(seconds)*factor*100) / 100
	if scaled <= 0 {
		return 0
	}
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(math.Ceil(scaled))
}

// layoutHasInvention reports whether a gross layout contains an invention
// requirement. Existing blueprint copies skip invention and need no site.
func layoutHasInvention(science []pipeline.ScienceRequirement) bool {
	for _, req := range science {
		if pipeline.InventionOperationEligible(req) {
			return true
		}
	}
	return false
}

func applyLinePilotPreviews(lines []lineView, previews map[string]pilotPreview) {
	if len(previews) == 0 {
		return
	}
	for i := range lines {
		if preview, ok := previews[lines[i].StepKey]; ok {
			lines[i].PilotPreview = preview
		}
	}
}

// newProfitInvention carries the selected invention site's fee inputs into
// profit valuation without exposing industryfac types to the profit model.
func newProfitInvention(f industryfac.InventionFacility) *profitInvention {
	f = normalizePlanInventionFacility(f)
	return &profitInvention{
		ID:       f.ID,
		Name:     f.Name,
		FeeRate:  f.FeeRate,
		FeeKnown: f.FeeKnown && f.ID > 0,
	}
}
