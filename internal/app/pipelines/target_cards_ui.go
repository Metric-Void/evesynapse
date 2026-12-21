package pipelines

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

func targetCardRuns(r targetFormRow) (runs, lines int64, ok bool) {
	runs, err := strconv.ParseInt(strings.TrimSpace(r.Runs), 10, 64)
	if err != nil || runs <= 0 {
		return 0, 0, false
	}
	lines, err = strconv.ParseInt(strings.TrimSpace(r.Lines), 10, 64)
	if err != nil || lines <= 0 {
		return 0, 0, false
	}
	return runs, lines, true
}

// targetCardInt64 reads a template-provided remainder. Templates keep an
// unassigned zero as an int while a matched target's RemainderRuns is an
// int64, so both must be accepted at run time.
func targetCardInt64(value any) int64 {
	switch n := value.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case int32:
		return int64(n)
	case uint:
		if uint64(n) <= math.MaxInt64 {
			return int64(n)
		}
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n)
		}
	default:
		return 0
	}
	return 0
}

// TotalRuns is the quick total shown on a target product card without a
// remainder: runs per line times lines. It is 0 when either figure is not
// a positive whole number or their product does not fit int64.
func (r targetFormRow) TotalRuns() int64 {
	return r.TotalRunsWithRemainder(0)
}

// TotalRunsWithRemainder is the committed run total for a target whose
// final line may be shorter. RemainderRuns is that final line's runs when
// it is shorter than RunsPerLine; zero means every line is full.
func (r targetFormRow) TotalRunsWithRemainder(remainderValue any) int64 {
	remainder := targetCardInt64(remainderValue)
	runs, lines, ok := targetCardRuns(r)
	if !ok {
		return 0
	}
	full := lines
	if remainder > 0 && remainder < runs {
		full = lines - 1
	} else {
		remainder = 0
	}
	var base int64
	if full > 0 {
		if runs > math.MaxInt64/full {
			return 0
		}
		base = runs * full
	}
	if remainder > 0 {
		if base > math.MaxInt64-remainder {
			return 0
		}
		base += remainder
	}
	if base <= 0 {
		return 0
	}
	return base
}

// RunsSplit writes the actual line split count-first, e.g. "3 × 6 + 2" for
// three full lines of six plus a final line of two. Without a shorter final
// line it is the plain "lines × runs".
func (r targetFormRow) RunsSplit(remainderValue any) string {
	remainder := targetCardInt64(remainderValue)
	runs, lines, ok := targetCardRuns(r)
	if !ok {
		return ""
	}
	if remainder > 0 && remainder < runs {
		full := lines - 1
		if full <= 0 {
			return fmt.Sprintf("%d", remainder)
		}
		return fmt.Sprintf("%d × %d + %d", full, runs, remainder)
	}
	return fmt.Sprintf("%d × %d", lines, runs)
}
