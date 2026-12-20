package pipeline

import (
	"strconv"
	"strings"
)

// SuggestedSplit formats a CEVE REMAINDER batch split of runs under a
// per-batch cap as count-first notation. Full batches come first, followed by
// any remainder: 50 runs at cap 10 is "5*10", 320 runs at cap 80 is "4*80",
// and 330 runs at cap 80 is "4*80+10". A single batch omits its count ("10"),
// zero runs are "0", and a non-positive cap (or a cap at least as large as
// runs) formats the runs as one chunk.
func SuggestedSplit(runs, cap int64) string {
	if runs <= 0 {
		return "0"
	}
	if cap <= 0 || runs <= cap {
		return strconv.FormatInt(runs, 10)
	}
	full := runs / cap
	remainder := runs % cap
	parts := make([]string, 0, 2)
	if full > 0 {
		if full == 1 {
			parts = append(parts, strconv.FormatInt(cap, 10))
		} else {
			parts = append(parts, strconv.FormatInt(full, 10)+"*"+strconv.FormatInt(cap, 10))
		}
	}
	if remainder > 0 {
		parts = append(parts, strconv.FormatInt(remainder, 10))
	}
	return strings.Join(parts, "+")
}

// SuggestedSplit formats this requirement's remaining recipe runs under cap.
// Runs is the whole recipe-run count for Remaining after hangar and production
// quantities are aggregated, so the suggestion never depends on the partition,
// order or location of the production supply.
func (r NetRequirement) SuggestedSplit(cap int64) string {
	return SuggestedSplit(r.Runs, cap)
}
