package pipelines

import (
	"context"
	"maps"
	"testing"
	"time"

	"evesynapse/internal/pipeline"
)

func TestSearchPlansSharedBatchAndHiddenChoices(t *testing.T) {
	// Buying A or B is cheaper in isolation. Together they use a single
	// production run of C, and only together is Make cheaper than Buy.
	current := map[int64]bool{1: false, 2: false, 3: false}
	evaluate := func(state map[int64]bool) planCandidate {
		c := planCandidate{active: map[int64]bool{1: true, 2: true}}
		for _, id := range []int64{1, 2} {
			if !state[id] {
				c.cost += 60
				continue
			}
			c.active[3] = true
			if !state[3] {
				c.cost += 80
			}
		}
		if c.active[3] && state[3] {
			c.cost += 100
		}
		return c
	}
	order := decisionOrder(pipeline.Layout{
		Steps: []pipeline.Step{{Key: "root", Root: true}, {Key: "a", ProductID: 1}, {Key: "b", ProductID: 2}},
		Edges: []pipeline.Edge{{ConsumerKey: "root", ProductID: 1}, {ConsumerKey: "root", ProductID: 2}, {ConsumerKey: "a", ProductID: 3}, {ConsumerKey: "b", ProductID: 3}},
	}, current)
	if len(order) != 3 || order[2] != 3 {
		t.Fatalf("order: %v", order)
	}
	got := searchPlans(t.Context(), current, order, false, evaluate(current), evaluate, time.Second)
	if !got.exact || got.cost != 100 || !maps.Equal(got.changes, map[int64]bool{1: true, 2: true, 3: true}) {
		t.Fatalf("got %+v", got)
	}
	if current[1] || current[2] || current[3] {
		t.Fatal("modified the stored choices")
	}
}

func TestSearchPlansNeverWritesHiddenOrUnpricedChoices(t *testing.T) {
	current := map[int64]bool{1: true, 2: true}
	eval := func(state map[int64]bool) planCandidate {
		c := planCandidate{cost: 10, active: map[int64]bool{1: true}}
		if state[1] {
			c.active[2] = true
			c.cost = 20
			if !state[2] {
				c.cost = 0
				c.issue = "missing quote"
			}
		}
		return c
	}
	order := []int64{2, 1}
	got := searchPlans(t.Context(), current, order, false, eval(current), eval, time.Second)
	if got.exact || got.issue == "" || got.cost != 10 || !maps.Equal(got.changes, map[int64]bool{1: false}) {
		t.Fatalf("got %+v", got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	got = searchPlans(ctx, current, order, false, eval(current), eval, time.Second)
	if got.exact || len(got.changes) != 0 || got.cost != 20 {
		t.Fatalf("cancelled search: %+v", got)
	}
}

func TestSearchPlansLargeGraphStartsWithJointAlternatives(t *testing.T) {
	current := map[int64]bool{}
	order := make([]int64, 20)
	for i := range order {
		order[i] = int64(i + 1)
		current[order[i]] = false
	}
	eval := func(state map[int64]bool) planCandidate {
		c := planCandidate{cost: 10, active: map[int64]bool{}}
		for id, made := range state {
			c.active[id] = true
			if !made {
				c.cost++
			}
		}
		return c
	}
	got := searchPlans(t.Context(), current, order, false, eval(current), eval, time.Second)
	if got.exact || got.cost != 10 || len(got.changes) != 20 {
		t.Fatalf("got %+v", got)
	}
	calls := 0
	got = searchPlans(t.Context(), current, order, true, eval(current), func(state map[int64]bool) planCandidate {
		calls++
		return eval(state)
	}, time.Second)
	if !got.exact || got.cost != 10 || calls != len(order)+1 {
		t.Fatalf("tree search: %+v (%d evaluations)", got, calls)
	}
}
