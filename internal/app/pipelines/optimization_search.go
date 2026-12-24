package pipelines

import (
	"context"
	"maps"
	"slices"
	"time"

	"evesynapse/internal/pipeline"
)

type planCandidate struct {
	cost   float64
	active map[int64]bool
	issue  string
}

type planSearchResult struct {
	cost    float64
	changes map[int64]bool
	exact   bool
	issue   string
}

// A single consumer per input rules out shared production batches and
// shared compressed-gas rounding. In this case an upstream Make decision
// always sees the same required quantity for each of its ingredients.
func independentBranches(full pipeline.Layout) bool {
	seen := make(map[int64]bool)
	for _, edge := range full.Edges {
		if edge.Science {
			continue
		}
		if seen[edge.ProductID] {
			return false
		}
		seen[edge.ProductID] = true
	}
	return true
}

// Consumers precede their ingredients. A DFS postorder in reverse also
// handles shared inputs: every consumer precedes a shared batch.
func decisionOrder(layout pipeline.Layout, choices map[int64]bool) []int64 {
	products := make(map[string]int64)
	for _, step := range layout.Steps {
		if !step.Root {
			products[step.Key] = step.ProductID
		}
	}
	children := make(map[int64][]int64)
	for _, edge := range layout.Edges {
		if !edge.Science {
			id := products[edge.ConsumerKey]
			children[id] = append(children[id], edge.ProductID)
		}
	}
	var order []int64
	seen := make(map[int64]bool)
	var visit func(int64)
	visit = func(id int64) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, child := range children[id] {
			visit(child)
		}
		if _, ok := choices[id]; ok {
			order = append(order, id)
		}
	}
	visit(0)
	for _, id := range slices.Sorted(maps.Keys(choices)) {
		visit(id)
	}
	slices.Reverse(order)
	return order
}

// Search scores whole plans, not sums of independently rounded subtrees.
// Only ever retain changes still reachable in the winning layout. In
// particular, buying a parent must not rewrite its hidden descendants.
func searchPlans(ctx context.Context, current map[int64]bool, order []int64, tree bool, baseline planCandidate,
	evaluate func(map[int64]bool) planCandidate, budget time.Duration) planSearchResult {
	best := planSearchResult{cost: baseline.cost, changes: map[int64]bool{}}
	deadline := time.Now().Add(budget)
	remaining := 8192
	try := func(state map[int64]bool) (planCandidate, bool) {
		if remaining == 0 || ctx.Err() != nil || time.Now().After(deadline) {
			return planCandidate{}, false
		}
		remaining--
		c := evaluate(state)
		if c.issue != "" {
			if best.issue == "" {
				best.issue = c.issue
			}
			return c, true
		}
		if c.cost <= best.cost && c.cost < baseline.cost {
			changes := make(map[int64]bool)
			for id, made := range state {
				if c.active[id] && made != current[id] {
					changes[id] = made
				}
			}
			if c.cost < best.cost || len(changes) < len(best.changes) {
				best.cost, best.changes = c.cost, changes
			}
		}
		return c, true
	}
	state := maps.Clone(current)
	// On large graphs start with a usable answer before attempting proof.
	// Starting from both extremes lets us discover joint savings even when
	// no single toggle improves the current plan.
	if tree || len(order) > 8 {
		for _, made := range []bool{true, false} {
			for id := range state {
				state[id] = made
			}
			c, ok := try(state)
			if !ok {
				return best
			}
			for i := range order {
				idx := i
				if made {
					idx = len(order) - 1 - i
				}
				id := order[idx]
				if c.active != nil && !c.active[id] {
					continue
				}
				state[id] = !state[id]
				next, ok := try(state)
				if !ok {
					return best
				}
				if next.issue == "" && (c.issue != "" || next.cost < c.cost || (next.cost == c.cost && state[id] == current[id])) {
					c = next
				} else {
					state[id] = !state[id]
				}
			}
			// For a tree every child was optimized at its exact requested
			// quantity before its parent. No exhaustive pass is necessary.
			if tree && made && best.issue == "" {
				best.exact = true
				return best
			}
		}
		// Revisit the incumbent after demand has changed above each batch.
		for pass := 0; pass < 3; pass++ {
			before := best.cost
			for _, id := range order {
				state = maps.Clone(current)
				maps.Copy(state, best.changes)
				state[id] = !state[id]
				if _, ok := try(state); !ok {
					return best
				}
			}
			if before == best.cost {
				break
			}
		}
	}
	// Enumerate reachable assignments only. A bought parent can hide an
	// entire subtree; if a later decision reveals it, it becomes eligible
	// on that branch. An invalid layout has no known reachability, so do
	// not prune it. Never label an incomplete or unpriced search optimal.
	state = maps.Clone(current)
	fixed := make(map[int64]bool)
	var walk func(planCandidate) bool
	walk = func(c planCandidate) bool {
		for _, id := range order {
			if fixed[id] || (c.active != nil && !c.active[id]) {
				continue
			}
			fixed[id] = true
			if !walk(c) {
				return false
			}
			state[id] = !state[id]
			next, ok := try(state)
			if !ok || !walk(next) {
				return false
			}
			state[id] = !state[id]
			delete(fixed, id)
			return true
		}
		return true
	}
	best.exact = walk(baseline) && best.issue == ""
	return best
}
