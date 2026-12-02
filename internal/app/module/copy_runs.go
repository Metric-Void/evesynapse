package module

import (
	"fmt"
	"time"
)

// CopyRun is one stored copy median of a blueprint type: the
// median ask of its single-copy contracts at one run count.
type CopyRun struct {
	Runs  int64
	Price float64
	AsOf  time.Time
}

// CopyRunsEstimate prices a copy whose run count has no stored
// median from the type's nearest run counts (tier
// AppraisalTierCopyRunsEstimate): linear between the nearest
// lower and higher run counts, else the nearest one scaled by
// runs/nearestRuns. Scaling up from a lower run count stops at
// twice its runs (short copies carry a premium, so a long
// stretch would overprice); scaling down is always allowed.
// AsOf is the older stamp used. lo and hi are the run counts the
// figure stands on (0 when that side is absent). Unknown runs
// (0 or less) never price.
func CopyRunsEstimate(medians []CopyRun, runs int64) (price float64, asOf time.Time, lo, hi int64, ok bool) {
	if runs <= 0 {
		return 0, time.Time{}, 0, 0, false
	}
	var lower, higher *CopyRun
	for i := range medians {
		m := &medians[i]
		if m.Runs <= 0 || m.Price <= 0 {
			continue
		}
		if m.Runs < runs && (lower == nil || m.Runs > lower.Runs) {
			lower = m
		}
		if m.Runs > runs && (higher == nil || m.Runs < higher.Runs) {
			higher = m
		}
	}
	switch {
	case lower != nil && higher != nil:
		price = lower.Price + (higher.Price-lower.Price)*float64(runs-lower.Runs)/float64(higher.Runs-lower.Runs)
		asOf = lower.AsOf
		if higher.AsOf.Before(asOf) {
			asOf = higher.AsOf
		}
		return price, asOf, lower.Runs, higher.Runs, true
	case lower != nil:
		if runs > 2*lower.Runs {
			return 0, time.Time{}, 0, 0, false
		}
		return lower.Price * float64(runs) / float64(lower.Runs), lower.AsOf, lower.Runs, 0, true
	case higher != nil:
		return higher.Price * float64(runs) / float64(higher.Runs), higher.AsOf, 0, higher.Runs, true
	}
	return 0, time.Time{}, 0, 0, false
}

// CopyRunsEstimateNote says which run counts a copy runs
// estimate stands on, e.g. "Estimated from 1-run and 4-run copies".
func CopyRunsEstimateNote(lo, hi int64) string {
	switch {
	case lo > 0 && hi > 0:
		return fmt.Sprintf("Estimated from %d-run and %d-run copies", lo, hi)
	case lo > 0:
		return fmt.Sprintf("Estimated from %d-run copies", lo)
	case hi > 0:
		return fmt.Sprintf("Estimated from %d-run copies", hi)
	}
	return ""
}
