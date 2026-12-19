package pipeline

import "fmt"

// SplitRuns partitions actionable whole runs into lines no larger than max.
// It does not imply any line has started or finished.
func SplitRuns(runs, max int64) ([]int64, error) {
	if runs < 0 || max <= 0 {
		return nil, fmt.Errorf("invalid run count or line limit")
	}
	count := runs / max
	if runs%max != 0 {
		count++
	}
	// A line is an individually addressable user-facing item. Avoid an
	// unbounded allocation from malformed input.
	if count > 100000 {
		return nil, fmt.Errorf("too many pipeline lines")
	}
	lines := make([]int64, 0, count)
	for runs > 0 {
		n := min(runs, max)
		lines = append(lines, n)
		runs -= n
	}
	return lines, nil
}
