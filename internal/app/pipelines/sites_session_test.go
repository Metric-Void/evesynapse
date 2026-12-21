package pipelines

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"evesynapse/internal/app/industryfac"
	"evesynapse/internal/pipeline"
	"evesynapse/internal/reactionplan"
)

type queryCountingTx struct {
	pgx.Tx
	queries int
}

func (c *queryCountingTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.queries++
	return c.Tx.Query(ctx, sql, args...)
}

func (c *queryCountingTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.queries++
	return c.Tx.QueryRow(ctx, sql, args...)
}

// TestResolveSiteSharedSessionMatchesFreshAndBatchesQueries checks that the
// request/transaction-local SelectionSession returns exactly the same sites
// and explanations as resolving every call with a fresh cache, while collapsing
// repeated saved-facility, product, service and rig queries.
func TestResolveSiteSharedSessionMatchesFreshAndBatchesQueries(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	ctx := context.Background()
	owner := createPipelinesTestUser(t, pool)
	other := createPipelinesTestUser(t, pool)
	noSites := createPipelinesTestUser(t, pool)

	basicRig := []industryfac.FittedRig{{Slot: 0, TypeID: 37154}}
	advancedRig := []industryfac.FittedRig{{Slot: 0, TypeID: 43855}}
	alpha := insertPipelineTestFacility(t, pool, owner, "Alpha Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)
	beta := insertPipelineTestFacility(t, pool, owner, "Beta Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, advancedRig, []int64{35878}, true)
	insertPipelineTestFacility(t, pool, owner, "Gamma Default", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", true, true, basicRig, []int64{35878}, true)
	legacy := insertPipelineTestFacility(t, pool, owner, "Legacy Tier", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, nil, nil, false)
	disabled := insertPipelineTestFacility(t, pool, owner, "Delta Disabled", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, false, basicRig, []int64{35878}, true)
	tatara := insertPipelineTestFacility(t, pool, owner, "Nullsec Tatara", pipelineTestNullsec,
		reactionplan.TataraTypeID, "reaction", false, true, []industryfac.FittedRig{}, []int64{45537}, true)
	foreign := insertPipelineTestFacility(t, pool, other, "Foreign Raitaru", pipelineTestJita,
		industryfac.RaitaruTypeID, "manufacturing", false, true, basicRig, []int64{35878}, true)

	rifter := pipeline.Route{ProductID: 587, Kind: "blueprint", RecipeID: 691}
	jaguar := pipeline.Route{ProductID: 11400, Kind: "blueprint", RecipeID: 11401}
	archon := pipeline.Route{ProductID: 23757, Kind: "blueprint", RecipeID: 23758}
	reaction := pipeline.Route{ProductID: 900003, Kind: "reaction", RecipeID: 46176}
	unknown := pipeline.Route{ProductID: 999999, Kind: "blueprint", RecipeID: 91001}
	planetary := pipeline.Route{ProductID: 587, Kind: "planetary", RecipeID: 65}

	calls := []struct {
		name     string
		user     int64
		route    pipeline.Route
		exp, cop int64
	}{
		{"explicit alpha", owner, rifter, alpha, 0},
		{"blueprint beta", owner, rifter, 0, beta},
		{"automatic rifter", owner, rifter, 0, 0},
		{"automatic jaguar", owner, jaguar, 0, 0},
		{"explicit reaction", owner, reaction, tatara, 0},
		{"automatic reaction", owner, reaction, 0, 0},
		{"pinned disabled", owner, rifter, disabled, 0},
		{"pinned legacy", owner, rifter, legacy, 0},
		{"pinned foreign", owner, rifter, foreign, 0},
		{"automatic assign required", owner, archon, 0, 0},
		{"pinned unknown product", owner, unknown, alpha, 0},
		{"automatic unknown product", owner, unknown, 0, 0},
		{"planetary", owner, planetary, 0, 0},
		{"other account", other, rifter, 0, 0},
		{"no sites account", noSites, rifter, 0, 0},
	}

	// Shared request-style session, matching page.render wiring plus the
	// request-local product prefetch hook used before site resolution.
	shared := &queryCountingTx{Tx: resolveSiteTx(t, pool)}
	sharedSession := industryfac.NewSelectionSession(shared)
	sharedCtx := industryfac.WithSelectionSession(ctx, sharedSession)
	if err := sharedSession.PrefetchProducts(sharedCtx, []int64{587, 11400, 23757, 900003, 999999}); err != nil {
		t.Fatal(err)
	}
	if shared.queries != 1 {
		t.Fatalf("prefetch queries = %d, want 1 batch", shared.queries)
	}
	sharedSites := make([]pipeline.Site, len(calls))
	for i, call := range calls {
		site, err := ResolveSite(sharedCtx, shared, call.user, call.route, call.exp, call.cop)
		if err != nil {
			t.Fatalf("shared %s: %v", call.name, err)
		}
		sharedSites[i] = site
	}
	t.Logf("shared session %d-call sequence: %d queries (including 1 prefetch batch)", len(calls), shared.queries)

	// Fresh call-local session for every call; each call must be equivalent.
	fresh := &queryCountingTx{Tx: resolveSiteTx(t, pool)}
	freshSites := make([]pipeline.Site, len(calls))
	freshTotal := 0
	for i, call := range calls {
		start := fresh.queries
		site, err := ResolveSite(ctx, fresh, call.user, call.route, call.exp, call.cop)
		if err != nil {
			t.Fatalf("fresh %s: %v", call.name, err)
		}
		freshSites[i] = site
		freshTotal += fresh.queries - start
	}
	for i, call := range calls {
		if !reflect.DeepEqual(sharedSites[i], freshSites[i]) {
			t.Fatalf("%s differs:\nshared=%+v\nfresh =%+v", call.name, sharedSites[i], freshSites[i])
		}
	}
	if shared.queries >= freshTotal {
		t.Fatalf("shared session queries = %d, fresh total = %d; want shared < fresh", shared.queries, freshTotal)
	}
	// Baseline before request-local caching was 69 queries for one automatic
	// resolution; keep a generous ceiling while preventing N+1 regressions.
	if shared.queries > 70 {
		t.Fatalf("shared session queries = %d for %d calls, want <= 70", shared.queries, len(calls))
	}

	single := &queryCountingTx{Tx: resolveSiteTx(t, pool)}
	if _, err := ResolveSite(ctx, single, owner, rifter, 0, 0); err != nil {
		t.Fatal(err)
	}
	t.Logf("single automatic resolution: %d queries", single.queries)
	if single.queries > 30 {
		t.Fatalf("single automatic resolution queries = %d, want <= 30 (baseline 69)", single.queries)
	}

	// Site picker shares the request session after the preceding resolutions.
	beforePicker := shared.queries
	sharedOptions, err := loadSitePickerOptions(sharedCtx, shared, owner, 587, "manufacturing")
	if err != nil {
		t.Fatal(err)
	}
	sharedPickerQueries := shared.queries - beforePicker

	pickerTx := &queryCountingTx{Tx: resolveSiteTx(t, pool)}
	freshOptions, err := loadSitePickerOptions(ctx, pickerTx, owner, 587, "manufacturing")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sharedOptions, freshOptions) {
		t.Fatalf("picker options differ:\nshared=%+v\nfresh =%+v", sharedOptions, freshOptions)
	}
	if sharedPickerQueries >= pickerTx.queries {
		t.Fatalf("shared picker queries = %d, fresh = %d; want shared < fresh", sharedPickerQueries, pickerTx.queries)
	}
	t.Logf("picker options: shared after warm session %d queries, fresh %d queries (baseline 67)", sharedPickerQueries, pickerTx.queries)
	if pickerTx.queries > 35 {
		t.Fatalf("fresh picker queries = %d, want <= 35 (baseline 67)", pickerTx.queries)
	}
}

func TestSelectionSessionPrefetchProductsBatchesAndIsIdempotent(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedPipelineFacilitySDE(t, pool)
	ctx := context.Background()
	products := []int64{587, 11400, 23757, 900003, 35825, 35826, 35827, 35835, 35836, 37154}
	for _, count := range []int{1, 4, len(products)} {
		tx := &queryCountingTx{Tx: resolveSiteTx(t, pool)}
		session := industryfac.NewSelectionSession(tx)
		if err := session.PrefetchProducts(ctx, products[:count]); err != nil {
			t.Fatal(err)
		}
		if tx.queries != 1 {
			t.Fatalf("PrefetchProducts(%d products) queries = %d, want 1", count, tx.queries)
		}
		t.Logf("PrefetchProducts(%d products): %d query", count, tx.queries)
		before := tx.queries
		if err := session.PrefetchProducts(ctx, products[:count]); err != nil {
			t.Fatal(err)
		}
		if tx.queries != before {
			t.Fatalf("repeated PrefetchProducts(%d products) used %d extra queries", count, tx.queries-before)
		}
	}

	// A missing published classification is cached as ErrNoRows by the batch
	// and is reused, not queried again per resolution.
	missingTx := &queryCountingTx{Tx: resolveSiteTx(t, pool)}
	missingSession := industryfac.NewSelectionSession(missingTx)
	if err := missingSession.PrefetchProducts(ctx, []int64{999999}); err != nil {
		t.Fatal(err)
	}
	if missingTx.queries != 1 {
		t.Fatalf("missing product prefetch queries = %d, want 1", missingTx.queries)
	}
	owner := createPipelinesTestUser(t, pool)
	missingCtx := industryfac.WithSelectionSession(ctx, missingSession)
	unknown := pipeline.Route{ProductID: 999999, Kind: "blueprint", RecipeID: 91001}
	site, err := ResolveSite(missingCtx, missingTx, owner, unknown, 42, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !site.Review || !strings.Contains(strings.ToLower(site.Explanation), "classification unavailable") {
		t.Fatalf("prefetched missing product site = %+v", site)
	}
	// The only extra query is the account's saved-site discovery, not another
	// product classification lookup.
	if missingTx.queries > 2 {
		t.Fatalf("missing product resolution queries = %d, want product lookup batched", missingTx.queries)
	}
}

func TestSelectionSessionIsScopedToTransactionEvenThroughWrapper(t *testing.T) {
	pool := openPipelinesTestDB(t)
	txA := resolveSiteTx(t, pool)
	wrappedA := &queryCountingTx{Tx: txA}
	session := industryfac.NewSelectionSession(wrappedA)
	ctx := industryfac.WithSelectionSession(context.Background(), session)

	if got := industryfac.SessionFor(ctx, wrappedA); got != session {
		t.Fatal("same wrapped transaction did not reuse its session")
	}
	// A different transaction, or a different wrapper around any transaction,
	// must never receive the original session.
	txB := resolveSiteTx(t, pool)
	wrappedB := &queryCountingTx{Tx: txB}
	if got := industryfac.SessionFor(ctx, txB); got == session {
		t.Fatal("later raw transaction reused an earlier session")
	}
	if got := industryfac.SessionFor(ctx, wrappedB); got == session {
		t.Fatal("later wrapped transaction reused an earlier session")
	}
	if got := industryfac.SessionFor(ctx, txA); got == session {
		t.Fatal("different transaction wrapper reused the session")
	}
	if got := industryfac.SessionFor(context.Background(), wrappedA); got == session {
		t.Fatal("context without a session reused a detached session")
	}
}

func TestRouteProductPrefetchHookSeesDiscoveredTargetsAndIntermediates(t *testing.T) {
	pool := openPipelinesTestDB(t)
	seedFinishStockSDE(t, pool)
	ctx := context.Background()
	userID := createPipelinesTestUser(t, pool)
	store := pipeline.Store{Pool: pool, ResolveSite: func(context.Context, pgx.Tx, int64, pipeline.Route, int64, int64) (pipeline.Site, error) {
		return pipeline.Site{ID: 777, Material: 1, Time: 1, Cost: 1}, nil
	}}
	jobID, _ := finishTestJob(t, store, userID, true, pipeline.ProjectionModeBuildNew)

	var seenUser int64
	var seen []pipeline.Route
	ctx = pipeline.WithRouteProductPrefetcher(ctx, func(_ context.Context, _ pgx.Tx, uid int64, routes []pipeline.Route) error {
		seenUser = uid
		seen = append(seen, routes...)
		return nil
	})
	if _, err := store.BuildJobLayout(ctx, resolveSiteTx(t, pool), userID, jobID); err != nil {
		t.Fatal(err)
	}
	if seenUser != userID || len(seen) != 2 ||
		seen[0].ProductID != 92101 || seen[0].Kind != "blueprint" ||
		seen[1].ProductID != 93101 || seen[1].Kind != "blueprint" {
		t.Fatalf("prefetch routes = %+v for user %d, want target 92101 and intermediate 93101", seen, seenUser)
	}
}
