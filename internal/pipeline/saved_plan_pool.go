package pipeline

import (
	"context"
	"slices"
)

// SavedPlanPool holds immutable sidebar progress lines. When viewing saved
// plans it also holds sparse reservation deltas, never whole asset inventories.
type SavedPlanPool struct {
	userID int64
	lots   []reservedLot
	used   map[projectionPoolKey]int64
	usage  []QueuePoolUsage
	lines  [][]GrossLine
}

type reservedLot struct {
	index    int
	quantity int64
	jobs     []int64
}

func reservedLots(a *queueSupplyAllocator) []reservedLot {
	lots := make([]reservedLot, 0, len(a.overlay))
	for i, remaining := range a.overlay {
		state := &a.lots[i]
		lots = append(lots, reservedLot{i, state.initial - remaining, slices.Clone(state.usedByJobs)})
	}
	return lots
}

// The key covers the ordered list of authorized lots. Replay consumption
// through the allocator to update all type, location and hangar balances.
func (p *SavedPlanPool) restore(a *queueSupplyAllocator) bool {
	if p.lots == nil {
		return false
	}
	for _, item := range p.lots {
		if item.index >= len(a.lots) || item.quantity > a.lots[item.index].initial {
			return false
		}
	}
	for _, item := range p.lots {
		a.consume(item.index, item.quantity)
		a.lots[item.index].usedByJobs = slices.Clone(item.jobs)
	}
	return true
}

type savedPoolContext struct {
	hit *SavedPlanPool
	put func(*SavedPlanPool)
}
type savedPoolKey struct{}

// WithSavedPlanPool enables reuse only for a read-only pipeline page.
// The caller keys entries by account, jobs, revision, settings, SDE and
// complete converted supply. Mutations never opt into this cache.
func WithSavedPlanPool(ctx context.Context, hit *SavedPlanPool, put func(*SavedPlanPool)) context.Context {
	return context.WithValue(ctx, savedPoolKey{}, savedPoolContext{hit, put})
}

func copyProgressLines(lines [][]GrossLine) [][]GrossLine {
	out := make([][]GrossLine, len(lines))
	for i := range lines {
		out[i] = slices.Clone(lines[i])
	}
	return out
}
