package pipeline

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func grossCacheSetSDEStamp(t *testing.T, pool *pgxpool.Pool, value string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO sde_meta(key,value) VALUES('imported_at',$1)
		 ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`, value); err != nil {
		t.Fatalf("set SDE imported_at: %v", err)
	}
}

func grossCacheCountingStore(pool *pgxpool.Pool, calls *atomic.Int64) Store {
	return Store{Pool: pool, ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		calls.Add(1)
		id := explicitID
		if id == 0 {
			id = copiedID
		}
		return Site{ID: id, Name: "Test Site", Source: "explicit", Material: 1, Time: 1, Cost: 1}, nil
	}}
}

func grossCacheReadTx(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.BeginTx(context.Background(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin repeatable-read tx: %v", err)
	}
	return tx
}

func grossCacheStepLines(t *testing.T, layout Layout) []GrossLine {
	t.Helper()
	lines := StepProgressLines(layout.Lines)
	if len(lines) == 0 {
		t.Fatalf("layout has no progress steps: %+v", layout.Lines)
	}
	return lines
}

func grossCacheCreateSimpleJob(t *testing.T, s Store, pool *pgxpool.Pool, userID int64) (int64, int64) {
	t.Helper()
	facility := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	jobID := projectionCreateJob(t, s, userID, ProjectionModeStockTarget, []Target{{
		ProductID: 100, RecipeKind: "blueprint", RecipeID: 900,
		RunsPerLine: 2, Lines: 1, FacilityID: &facility,
	}})
	return jobID, facility
}

func TestGrossLayoutCacheHitSkipsResolverAndReturnsIndependentCopies(t *testing.T) {
	cache := &GrossLayoutCache{}
	ctx := WithGrossLayoutCache(t.Context(), cache)
	base, pool := newProjectionFixture(t)
	userID := projectionUser(t, base, pool)
	jobID, _ := grossCacheCreateSimpleJob(t, base, pool, userID)
	grossCacheSetSDEStamp(t, pool, "v1")

	var calls atomic.Int64
	s := grossCacheCountingStore(pool, &calls)

	tx := grossCacheReadTx(t, pool)
	first, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("first layout: %v", err)
	}
	firstCalls := calls.Load()
	if firstCalls == 0 {
		t.Fatal("first layout did not resolve any site")
	}
	if entries, bytes := cache.stats(); entries != 1 || bytes <= 0 {
		t.Fatalf("cache stats after first layout = %d entries, %d bytes", entries, bytes)
	}

	tx = grossCacheReadTx(t, pool)
	second, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("second layout: %v", err)
	}
	if calls.Load() != firstCalls {
		t.Fatalf("cache hit rebuilt/resolved: calls %d -> %d", firstCalls, calls.Load())
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("cached layout differs\nfirst=%+v\nsecond=%+v", first, second)
	}

	// Mutating the returned copy must not corrupt the cached snapshot.
	if len(second.Steps) == 0 || len(second.Lines) == 0 || len(second.Edges) == 0 {
		t.Fatalf("expected steps, lines and edges in layout: %+v", second)
	}
	second.Steps[0].TargetIDs = append(second.Steps[0].TargetIDs, 999)
	second.Lines[0].Runs = 999
	second.Edges[0].LineQuantities = append(second.Edges[0].LineQuantities, 999)

	tx = grossCacheReadTx(t, pool)
	third, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("third layout: %v", err)
	}
	if calls.Load() != firstCalls {
		t.Fatalf("third layout did not hit cache: calls=%d want %d", calls.Load(), firstCalls)
	}
	if !reflect.DeepEqual(first, third) {
		t.Fatalf("cached layout mutated through returned copy\nfirst=%+v\nthird=%+v", first, third)
	}
}

func TestGrossLayoutCacheInvalidatesOnInputChanges(t *testing.T) {
	ctx := WithGrossLayoutCache(t.Context(), &GrossLayoutCache{})
	base, pool := newProjectionFixture(t)
	userID := projectionUser(t, base, pool)
	jobID, facilityID := grossCacheCreateSimpleJob(t, base, pool, userID)
	grossCacheSetSDEStamp(t, pool, "v1")

	var calls atomic.Int64
	s := grossCacheCountingStore(pool, &calls)
	build := func() Layout {
		t.Helper()
		tx := grossCacheReadTx(t, pool)
		layout, err := s.BuildJobLayout(ctx, tx, userID, jobID)
		tx.Rollback(ctx) //nolint:errcheck
		if err != nil {
			t.Fatalf("build layout: %v", err)
		}
		return layout
	}
	warm := build()
	warmCalls := calls.Load()

	// Progress is deliberately not an input: writing it must not evict or
	// change the gross layout cache.
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_line_progress
		(job_id,step_key,line_key,definition_signature,status,note)
		VALUES($1,'target:1','step','sig','started','')`, jobID); err != nil {
		t.Fatal(err)
	}
	got := build()
	if calls.Load() != warmCalls || !reflect.DeepEqual(warm, got) {
		t.Fatalf("progress changed cached layout: calls %d -> %d", warmCalls, calls.Load())
	}

	// A definition change misses and reflects the new target split.
	if _, err := pool.Exec(ctx, `UPDATE pipeline_targets SET line_count=2 WHERE job_id=$1`, jobID); err != nil {
		t.Fatal(err)
	}
	changed := build()
	if calls.Load() == warmCalls {
		t.Fatal("target change reused stale cached layout")
	}
	changedCalls := calls.Load()
	if len(changed.Lines) != 2 || len(warm.Lines) != 1 {
		t.Fatalf("target change lines: old=%d new=%d", len(warm.Lines), len(changed.Lines))
	}

	// Facility edits invalidate.
	if _, err := pool.Exec(ctx, `UPDATE user_industry_facilities SET structure_id=2000 WHERE id=$1`, facilityID); err != nil {
		t.Fatal(err)
	}
	build()
	if calls.Load() == changedCalls {
		t.Fatal("facility change reused stale cached layout")
	}
	facilityCalls := calls.Load()

	// Account layout settings invalidate.
	if _, err := pool.Exec(ctx, `INSERT INTO pipeline_reprocessing_settings(user_id,scrap_yield)
		VALUES($1,0.4) ON CONFLICT(user_id) DO UPDATE SET scrap_yield=0.4`, userID); err != nil {
		t.Fatal(err)
	}
	build()
	if calls.Load() == facilityCalls {
		t.Fatal("reprocessing settings change reused stale cached layout")
	}
	settingsCalls := calls.Load()

	// SDE import stamp invalidates.
	grossCacheSetSDEStamp(t, pool, "v2")
	build()
	if calls.Load() == settingsCalls {
		t.Fatal("SDE change reused stale cached layout")
	}
	sdeCalls := calls.Load()

	// Another account can never read the cached layout for a foreign job.
	other := projectionUser(t, base, pool)
	tx := grossCacheReadTx(t, pool)
	if _, err := s.BuildJobLayout(ctx, tx, other, jobID); !errors.Is(err, ErrNotFound) {
		tx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("foreign job layout error = %v, want ErrNotFound", err)
	}
	tx.Rollback(ctx) //nolint:errcheck
	if calls.Load() != sdeCalls {
		t.Fatalf("foreign lookup resolved a site: calls %d -> %d", sdeCalls, calls.Load())
	}
}

func TestSetStepStateUsesCachedGrossLayout(t *testing.T) {
	ctx := WithGrossLayoutCache(t.Context(), &GrossLayoutCache{})
	base, pool := newProjectionFixture(t)
	userID := projectionUser(t, base, pool)
	jobID, _ := grossCacheCreateSimpleJob(t, base, pool, userID)
	grossCacheSetSDEStamp(t, pool, "v1")

	// Warm with a differently-wrapped resolver, as the GET page does through
	// memoizedStore, then validate through the direct POST store.
	var warmCalls atomic.Int64
	warm := Store{Pool: pool, ResolveSite: func(ctx context.Context, tx pgx.Tx, userID int64, route Route, explicitID, copiedID int64) (Site, error) {
		warmCalls.Add(1)
		id := explicitID
		if id == 0 {
			id = copiedID
		}
		return Site{ID: id, Name: "Test Site", Source: "explicit", Material: 1, Time: 1, Cost: 1}, nil
	}}
	tx := grossCacheReadTx(t, pool)
	layout, err := warm.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("warm layout: %v", err)
	}
	if warmCalls.Load() == 0 {
		t.Fatal("warm layout did not resolve any site")
	}
	step := grossCacheStepLines(t, layout)[0]

	var calls atomic.Int64
	s := grossCacheCountingStore(pool, &calls)
	rev := projectionRevision(t, s, userID)

	if err := s.SetStepState(ctx, userID, rev, jobID, step.StepKey, step.Signature, "start"); err != nil {
		t.Fatalf("start step: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("start step rebuilt gross layout: resolver calls = %d", calls.Load())
	}
	rev = projectionRevision(t, s, userID)
	if err := s.SetStepState(ctx, userID, rev, jobID, step.StepKey, step.Signature, "finish"); err != nil {
		t.Fatalf("finish step: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("finish step rebuilt gross layout: resolver calls = %d", calls.Load())
	}
	rev = projectionRevision(t, s, userID)
	if err := s.SetStepState(ctx, userID, rev, jobID, step.StepKey, step.Signature+"x", "start"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale signature error = %v, want ErrConflict", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("stale signature rebuilt gross layout: resolver calls = %d", calls.Load())
	}
}

func TestProjectQueuePageReusesCachedGrossLayout(t *testing.T) {
	ctx := WithGrossLayoutCache(t.Context(), &GrossLayoutCache{})
	base, pool := newProjectionFixture(t)
	userID := projectionUser(t, base, pool)
	manufacturing := projectionFacility(t, pool, userID, "Factory", projectionLocation(1000), "manufacturing")
	reaction := projectionFacility(t, pool, userID, "Reactor", projectionLocation(3000), "reaction")
	for _, target := range []Target{
		{ProductID: 100, RecipeKind: "blueprint", RecipeID: 900, RunsPerLine: 2, Lines: 1, FacilityID: &manufacturing},
		{ProductID: 1, RecipeKind: "blueprint", RecipeID: 11, RunsPerLine: 3, Lines: 1, FacilityID: &manufacturing},
		{ProductID: 95000, RecipeKind: "reaction", RecipeID: 91100, RunsPerLine: 1, Lines: 1, FacilityID: &reaction},
	} {
		projectionCreateJob(t, base, userID, ProjectionModeStockTarget, []Target{target})
	}
	grossCacheSetSDEStamp(t, pool, "v1")
	_, jobs, err := base.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	s := grossCacheCountingStore(pool, &calls)
	supply := []SupplyLot{projectionTestSupplyHangar(100, 1000, 1)}

	project := func(selected int64) QueuePageProjection {
		t.Helper()
		tx := grossCacheReadTx(t, pool)
		page, err := s.ProjectQueuePage(ctx, tx, userID, jobs, supply, selected)
		tx.Rollback(ctx) //nolint:errcheck
		if err != nil {
			t.Fatalf("project page selected=%d: %v", selected, err)
		}
		return page
	}

	first := project(0)
	if len(first.StepLines) != len(jobs) {
		t.Fatalf("step lines = %d, want %d", len(first.StepLines), len(jobs))
	}
	if calls.Load() == 0 {
		t.Fatal("first projection did not resolve any sites")
	}
	warmCalls := calls.Load()

	second := project(0)
	if calls.Load() != warmCalls {
		t.Fatalf("second gross-only projection rebuilt: calls %d -> %d", warmCalls, calls.Load())
	}
	if !reflect.DeepEqual(first.StepLines, second.StepLines) {
		t.Fatal("cached page step lines differ")
	}
	// The returned progress lines must be independent of the cache.
	second.StepLines[0][0].Runs++
	third := project(0)
	if !reflect.DeepEqual(first.StepLines, third.StepLines) {
		t.Fatal("mutating page step lines corrupted the cache")
	}

	// A selected queued job still produces the full projection from the same
	// cached gross layout while its live passes use fresh supply.
	selected := project(jobs[1].ID)
	if selected.Selected == nil {
		t.Fatal("selected projection missing")
	}
	tx := grossCacheReadTx(t, pool)
	full, err := s.ProjectQueue(ctx, tx, userID, jobs, supply)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("full projection: %v", err)
	}
	if !reflect.DeepEqual(*selected.Selected, full[1]) {
		t.Fatalf("selected projection differs from full projection\nselected=%+v\nfull=%+v", *selected.Selected, full[1])
	}

	// Definition changes invalidate the page cache as well.
	beforeChangeCalls := calls.Load()
	if _, err := pool.Exec(ctx, `UPDATE pipeline_targets SET line_count=2 WHERE job_id=$1`, jobs[0].ID); err != nil {
		t.Fatal(err)
	}
	_, jobs, err = base.List(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	changed := project(0)
	if calls.Load() == beforeChangeCalls {
		t.Fatal("page projection reused stale gross layout after target change")
	}
	if len(changed.StepLines[0]) == 0 || reflect.DeepEqual(changed.StepLines[0], first.StepLines[0]) {
		t.Fatal("page projection did not reflect changed target")
	}
}

func TestGrossLayoutCacheRollbackSafety(t *testing.T) {
	ctx := WithGrossLayoutCache(t.Context(), &GrossLayoutCache{})
	base, pool := newProjectionFixture(t)
	userID := projectionUser(t, base, pool)
	jobID, _ := grossCacheCreateSimpleJob(t, base, pool, userID)
	grossCacheSetSDEStamp(t, pool, "v1")

	var calls atomic.Int64
	s := grossCacheCountingStore(pool, &calls)
	tx := grossCacheReadTx(t, pool)
	original, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("warm layout: %v", err)
	}
	if len(original.Lines) != 1 {
		t.Fatalf("original lines = %d, want 1", len(original.Lines))
	}
	warmCalls := calls.Load()

	// Stage a definition change and populate the cache from inside the
	// transaction, then roll it back.
	writeTx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeTx.Exec(ctx, `UPDATE pipeline_targets SET line_count=2 WHERE job_id=$1`, jobID); err != nil {
		writeTx.Rollback(ctx) //nolint:errcheck
		t.Fatal(err)
	}
	staged, err := s.BuildJobLayout(ctx, writeTx, userID, jobID)
	if err != nil {
		writeTx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("staged layout: %v", err)
	}
	if len(staged.Lines) != 2 {
		writeTx.Rollback(ctx) //nolint:errcheck
		t.Fatalf("staged lines = %d, want 2", len(staged.Lines))
	}
	if calls.Load() == warmCalls {
		writeTx.Rollback(ctx) //nolint:errcheck
		t.Fatal("staged change reused pre-change cached layout")
	}
	if err := writeTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	tx = grossCacheReadTx(t, pool)
	after, err := s.BuildJobLayout(ctx, tx, userID, jobID)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatalf("layout after rollback: %v", err)
	}
	if len(after.Lines) != 1 || !reflect.DeepEqual(original, after) {
		t.Fatalf("rolled-back transaction leaked cached layout\noriginal=%+v\nafter=%+v", original, after)
	}
}

func TestGrossLayoutCacheBoundedAndConcurrent(t *testing.T) {
	c := &GrossLayoutCache{maxEntries: 2, maxBytes: 1 << 20}
	snapshot := func() *grossLayoutSnapshot {
		return &grossLayoutSnapshot{layout: Layout{Lines: make([]GrossLine, 4)}}
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				var key grossLayoutCacheKey
				key[0] = byte((g + i) % 5)
				c.put(key, snapshot())
				c.get(key)
			}
		}(g)
	}
	wg.Wait()
	entries, bytes := c.stats()
	if entries > 2 {
		t.Fatalf("cache entries = %d, want <= 2", entries)
	}
	if bytes <= 0 || bytes > c.maxBytes {
		t.Fatalf("cache bytes = %d, want 0 < bytes <= %d", bytes, c.maxBytes)
	}
	// A single oversized snapshot is rejected rather than evicting everything.
	huge := &grossLayoutSnapshot{layout: Layout{Lines: make([]GrossLine, int(grossLayoutCacheMaxEntryBytes/80)+2)}}
	c.put(grossLayoutCacheKey{0: 99}, huge)
	entriesAfter, _ := c.stats()
	if entriesAfter != entries {
		t.Fatalf("oversized entry changed cache entries: %d -> %d", entries, entriesAfter)
	}
	for _, el := range c.entries {
		el.Value.(*grossLayoutCacheEntry).expires = time.Now().Add(-time.Second)
	}
	c.put(grossLayoutCacheKey{99}, snapshot())
	if n, _ := c.stats(); n != 1 {
		t.Fatalf("expired layouts retained: %d entries", n)
	}
	c.clear()
	if entries, bytes := c.stats(); entries != 0 || bytes != 0 {
		t.Fatalf("clear stats = %d entries, %d bytes", entries, bytes)
	}
}
