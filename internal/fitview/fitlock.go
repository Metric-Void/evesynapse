package fitview

import (
	"encoding/json"

	"evesynapse/internal/fit"
)

// FitLockData is the lock time modeler's data: the fit's scan
// resolution, signature and lock range, and typical targets by
// signature. The browser works out each lock time from the game's
// formula, 40000 / (scan resolution * asinh(signature)^2) seconds,
// so a custom signature or a picked ship needs no round trip.
type FitLockData struct {
	ScanRes float64         `json:"scanRes"`
	Sig     float64         `json:"sig"`
	Range   float64         `json:"range"`
	Targets []FitLockTarget `json:"targets"`
}

// FitLockTarget is one typical target: a hull class and the median
// signature of its published ships, rounded.
type FitLockTarget struct {
	Label string  `json:"label"`
	Sig   float64 `json:"sig"`
}

// fitLockTargets are the modeler's presets, smallest first. Frigate,
// cruiser and battleship match the damage chart's targets.
var fitLockTargets = []FitLockTarget{
	{"Capsule", 25}, {"Frigate", 35}, {"Destroyer", 65}, {"Cruiser", 130},
	{"Battlecruiser", 270}, {"Battleship", 400}, {"Capital", 11000},
}

// FitLock returns the lock time modeler's data as JSON; "" for a fit
// that cannot lock (no scan resolution or lock range).
func FitLock(res *fit.Result) string {
	if res == nil || res.ScanResolution <= 0 || res.MaxTargetRange <= 0 {
		return ""
	}
	b, err := json.Marshal(FitLockData{ScanRes: res.ScanResolution, Sig: res.SignatureRadius, Range: res.MaxTargetRange, Targets: fitLockTargets})
	if err != nil {
		return ""
	}
	return string(b)
}
