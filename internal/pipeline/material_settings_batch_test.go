package pipeline

import (
	"context"
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"
)

func matGasRulePtr(rule MaterialRule) *MaterialRule {
	return &rule
}

func TestSaveMaterialRulesAtomicMixedChanges(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := matGasOpen(t)
	matGasSeedCatalog(t, pool)
	load := func(userID int64) MaterialSettings {
		return matGasLoadSettings(t, s, pool, userID)
	}

	batch1 := map[int64]*MaterialRule{
		0:     matGasRulePtr(MaterialRule{Source: "estimated", Percent: 105, Courier: true}),
		30376: matGasRulePtr(MaterialRule{Source: "fixed", Fixed: 0, Percent: 100}),
		30377: matGasRulePtr(MaterialRule{Source: "buy", Percent: 110}),
	}
	if err := s.SaveMaterialRules(ctx, owner, 1, batch1); err != nil {
		t.Fatalf("first batch: %v", err)
	}
	got := load(owner)
	if got.Revision != 2 || got.Default != *batch1[0] ||
		!reflect.DeepEqual(got.Overrides, map[int64]MaterialRule{
			30376: *batch1[30376],
			30377: *batch1[30377],
		}) {
		t.Fatalf("after first batch = %+v", got)
	}
	if otherSettings := load(other); otherSettings.Revision != 1 || len(otherSettings.Overrides) != 0 {
		t.Fatalf("first batch leaked to other account: %+v", otherSettings)
	}

	batch2 := map[int64]*MaterialRule{
		0:     matGasRulePtr(MaterialRule{Source: "sell", Percent: 95}),
		30376: nil,
		30377: matGasRulePtr(MaterialRule{Source: "estimated", Percent: 120}),
		30378: matGasRulePtr(MaterialRule{Source: "fixed", Fixed: 0, Percent: 0}),
	}
	if err := s.SaveMaterialRules(ctx, owner, 2, batch2); err != nil {
		t.Fatalf("second batch: %v", err)
	}
	got = load(owner)
	if got.Revision != 3 || got.Default != *batch2[0] ||
		!reflect.DeepEqual(got.Overrides, map[int64]MaterialRule{
			30377: *batch2[30377],
			30378: *batch2[30378],
		}) {
		t.Fatalf("after second batch = %+v", got)
	}
	if _, exists := got.Overrides[30376]; exists {
		t.Fatal("removed override still present")
	}

	if err := s.SaveMaterialRules(ctx, owner, 3, map[int64]*MaterialRule{
		0:     nil,
		30378: nil,
	}); err != nil {
		t.Fatalf("reset batch: %v", err)
	}
	got = load(owner)
	if got.Revision != 4 || got.Default != (MaterialRule{Source: "sell", Percent: 100}) ||
		!reflect.DeepEqual(got.Overrides, map[int64]MaterialRule{
			30377: *batch2[30377],
		}) {
		t.Fatalf("after reset batch = %+v", got)
	}
	stable := got

	validDefault := MaterialRule{Source: "buy", Percent: 101}
	validOverride := MaterialRule{Source: "sell", Percent: 99}
	invalidBatches := []struct {
		name  string
		rules map[int64]*MaterialRule
	}{
		{"negative type key", map[int64]*MaterialRule{
			-1:    matGasRulePtr(validOverride),
			0:     matGasRulePtr(validDefault),
			30378: matGasRulePtr(validOverride),
		}},
		{"invalid source", map[int64]*MaterialRule{
			0:     matGasRulePtr(validDefault),
			30378: matGasRulePtr(MaterialRule{Source: "market", Percent: 100}),
		}},
		{"nan fixed", map[int64]*MaterialRule{
			0:     matGasRulePtr(validDefault),
			30378: matGasRulePtr(MaterialRule{Source: "fixed", Fixed: math.NaN(), Percent: 100}),
		}},
		{"inf percent", map[int64]*MaterialRule{
			0:     matGasRulePtr(MaterialRule{Source: "sell", Percent: math.Inf(1)}),
			30378: matGasRulePtr(validOverride),
		}},
		{"negative percent", map[int64]*MaterialRule{
			0:     matGasRulePtr(validDefault),
			30378: matGasRulePtr(MaterialRule{Source: "sell", Percent: -1}),
		}},
		{"unknown override type", map[int64]*MaterialRule{
			0:      matGasRulePtr(validDefault),
			30378:  matGasRulePtr(validOverride),
			999999: matGasRulePtr(validOverride),
		}},
		{"unpublished override type", map[int64]*MaterialRule{
			0:     matGasRulePtr(validDefault),
			30385: matGasRulePtr(validOverride),
		}},
	}
	for _, tc := range invalidBatches {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.SaveMaterialRules(ctx, owner, stable.Revision, tc.rules); err == nil {
				t.Fatal("invalid batch accepted")
			}
			if after := load(owner); !reflect.DeepEqual(after, stable) {
				t.Fatalf("invalid batch partially changed settings: %+v", after)
			}
		})
	}

	// Stale revisions, via batch or delegated single edits, never write.
	if err := s.SaveMaterialRules(ctx, owner, 3, map[int64]*MaterialRule{
		0:     matGasRulePtr(validDefault),
		30378: matGasRulePtr(validOverride),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale batch = %v, want ErrConflict", err)
	}
	if err := s.SaveMaterialRule(ctx, owner, 3, 30378, matGasRulePtr(validOverride)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale single = %v, want ErrConflict", err)
	}
	if after := load(owner); !reflect.DeepEqual(after, stable) {
		t.Fatalf("stale writes changed settings: %+v", after)
	}
	if err := s.SaveMaterialRules(ctx, 0, stable.Revision, batch1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("zero user batch = %v, want ErrNotFound", err)
	}
	if err := s.SaveMaterialRules(ctx, owner+1000000, stable.Revision, batch1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user batch = %v, want ErrNotFound", err)
	}
	if err := s.SaveMaterialRules(ctx, owner, 0, batch1); err == nil {
		t.Fatal("zero revision batch accepted")
	}

	// The same batch API remains isolated per account and increments once.
	otherBatch := map[int64]*MaterialRule{
		0:     matGasRulePtr(MaterialRule{Source: "sell", Percent: 70}),
		30376: matGasRulePtr(MaterialRule{Source: "buy", Percent: 90}),
	}
	if err := s.SaveMaterialRules(ctx, other, 1, otherBatch); err != nil {
		t.Fatalf("other account batch: %v", err)
	}
	if otherSettings := load(other); otherSettings.Revision != 2 ||
		otherSettings.Default != *otherBatch[0] ||
		!reflect.DeepEqual(otherSettings.Overrides, map[int64]MaterialRule{30376: *otherBatch[30376]}) {
		t.Fatalf("other account settings = %+v", otherSettings)
	}
	if after := load(owner); !reflect.DeepEqual(after, stable) {
		t.Fatalf("other account batch leaked to owner: %+v", after)
	}
}

func TestSaveMaterialRulesRejectsEmptyBatchWithoutBump(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, other := matGasOpen(t)
	before := matGasLoadSettings(t, s, pool, owner)
	if before.Revision != 1 {
		t.Fatalf("initial revision = %d, want 1", before.Revision)
	}
	for _, rules := range []map[int64]*MaterialRule{
		nil,
		{},
	} {
		if err := s.SaveMaterialRules(ctx, owner, before.Revision, rules); err == nil {
			t.Fatal("empty batch accepted")
		}
		after := matGasLoadSettings(t, s, pool, owner)
		if !reflect.DeepEqual(after, before) {
			t.Fatalf("empty batch changed settings: %+v", after)
		}
		var rows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_material_settings WHERE user_id=$1`, owner).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows != 0 {
			t.Fatalf("empty batch created %d settings row(s)", rows)
		}
	}
	// A real edit still works and bumps exactly once; an empty stale batch is
	// still rejected before locking or revision comparison.
	if err := s.SaveMaterialRules(ctx, owner, before.Revision, map[int64]*MaterialRule{
		0: matGasRulePtr(MaterialRule{Source: "buy", Percent: 105}),
	}); err != nil {
		t.Fatal(err)
	}
	after := matGasLoadSettings(t, s, pool, owner)
	if after.Revision != 2 || after.Default != (MaterialRule{Source: "buy", Percent: 105}) {
		t.Fatalf("saved settings = %+v", after)
	}
	if err := s.SaveMaterialRules(ctx, owner, 1, map[int64]*MaterialRule{}); err == nil {
		t.Fatal("stale empty batch accepted")
	}
	if current := matGasLoadSettings(t, s, pool, owner); !reflect.DeepEqual(current, after) {
		t.Fatalf("stale empty batch changed settings: %+v", current)
	}
	if otherSettings := matGasLoadSettings(t, s, pool, other); otherSettings.Revision != 1 {
		t.Fatalf("empty batch touched other account: %+v", otherSettings)
	}
}

func TestSaveMaterialRulesConcurrentStaleRevision(t *testing.T) {
	ctx := context.Background()
	s, pool, owner, _ := matGasOpen(t)
	matGasSeedCatalog(t, pool)
	type edit struct {
		defaultRule MaterialRule
		override    MaterialRule
	}
	edits := []edit{
		{
			defaultRule: MaterialRule{Source: "buy", Percent: 100},
			override:    MaterialRule{Source: "sell", Percent: 50},
		},
		{
			defaultRule: MaterialRule{Source: "estimated", Percent: 90},
			override:    MaterialRule{Source: "fixed", Fixed: 5, Percent: 100},
		},
	}
	start := make(chan struct{})
	resultCh := make(chan struct {
		index int
		err   error
	}, len(edits))
	var wg sync.WaitGroup
	for i := range edits {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			err := s.SaveMaterialRules(ctx, owner, 1, map[int64]*MaterialRule{
				0:     matGasRulePtr(edits[index].defaultRule),
				30377: matGasRulePtr(edits[index].override),
			})
			resultCh <- struct {
				index int
				err   error
			}{index: index, err: err}
		}(i)
	}
	close(start)
	wg.Wait()
	close(resultCh)

	successes, conflicts, winner := 0, 0, -1
	for result := range resultCh {
		switch {
		case result.err == nil:
			successes++
			winner = result.index
		case errors.Is(result.err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("concurrent batch error = %v", result.err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent results successes=%d conflicts=%d, want 1 and 1", successes, conflicts)
	}
	got := matGasLoadSettings(t, s, pool, owner)
	if got.Revision != 2 || got.Default != edits[winner].defaultRule ||
		!reflect.DeepEqual(got.Overrides, map[int64]MaterialRule{30377: edits[winner].override}) {
		t.Fatalf("concurrent winner settings = %+v, want edit %d", got, winner)
	}
}
