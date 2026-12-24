package app

// Step 11 pipeline queue performance benchmarks.
//
// Run only against the disposable embedded PostgreSQL started by the fixture
// in pipeline_queue_perf_fixture_test.go, with PGTEST_DSN unset:
//
//	env -u PGTEST_DSN go test ./internal/app -run '^$' \
//	  -bench '^BenchmarkPipelineQueuePerf$' -benchmem -benchtime=1s -count=1
//
// The workload is 20 jobs x 5 target rows (100 targets, 20 capital hulls;
// 641 blueprint nodes per capital tree), 100,000 selected asset rows and 1,000
// unfinished ESI industry jobs, with real saved Raitaru/Sotiyo/Azbel sites.
// Every request uses the real authenticated pipelines handler and traces every
// SQL statement through the application pgx pool and database/sql handle.
// ESI traffic is impossible: the fixture's transport fails and counts calls.
//
// Sub-benchmarks:
//   - Calculate/Plan: handler calculation only (template render replaced with
//     a header write), warm; standard ns/op is the warm calculation time.
//   - Calculate/LastPlan: same calculation on the final queued job of the
//     20-job fixture (selected through the real store list), optionally
//     selectable with -bench '^BenchmarkPipelineQueuePerf$/Calculate/LastPlan$'.
//   - Render/Plan: same real pipeline route with the real template render;
//     reports calc_ms/op and render_ms/op separately, bytes and query counts
//     split between calculation and render.
//   - FullHTTP/{Plan,Breakdown,Purchase,Preparation}: the whole application
//     router (middleware, session, auth, gzip, bot guard) and real render.
//   - Scaling/{Jobs1,Jobs5,Jobs20,Shallow20}: query-count scaling. Jobs1/5/20
//     have 1/5/20 jobs each with 5 targets (including one capital target per
//     job) and all carry the same 100k assets + 1k ESI jobs; Shallow20 has 20
//     jobs x 5 shallow targets (no capital, ~5x fewer product nodes) and the
//     same supply. If per-node SQL existed, Full/Jobs20 and Shallow20 would
//     differ by orders of magnitude in queries/op; batched SQL should keep
//     them in the same range, and jobs=1/5/20 should scale with job count, not
//     with 641 capital nodes per job.
//
// The benchmark's response bytes are the uncompressed HTML body written to
// httptest.ResponseRecorder (no Accept-Encoding: gzip header), so they are
// comparable across runs. To profile the benchmark loop, use -benchtime=20s
// or more so seeding is a small fraction of the CPU profile, for example:
//
//	env -u PGTEST_DSN go test ./internal/app -run '^$' \
//	  -bench '^BenchmarkPipelineQueuePerf/Calculate/Plan$' -benchtime=20s \
//	  -outputdir /tmp -cpuprofile pipeline_calc_cpu.out -memprofile pipeline_calc_mem.out
//
// and inspect with `go tool pprof -top -nodecount=40 /tmp/pipeline_calc_cpu.out`.
// Use -outputdir so profiling does not leave an app.test binary in the repo.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"evesynapse/internal/app/module"
	apppipelines "evesynapse/internal/app/pipelines"
	"evesynapse/internal/pipeline"
)

// perfPipelineDeps wraps the real Application's module.Deps, overriding Render
// so the benchmark can measure calculation independently from template render
// while keeping the real handler, session, auth, DB and supply path.
type perfPipelineDeps struct {
	module.Deps
	app       *Application
	tracer    *perfQueryTracer
	renderApp bool

	renderNanos   atomic.Int64
	renderQueries atomic.Int64
	renderCalls   atomic.Int64
}

func (d *perfPipelineDeps) PipelineQueueSupply(ctx context.Context, userID int64) ([]pipeline.SupplyLot, []string, error) {
	return d.app.PipelineQueueSupply(ctx, userID)
}

func (d *perfPipelineDeps) Render(ctx context.Context, w http.ResponseWriter, status int, page string, data any) {
	if !d.renderApp {
		w.WriteHeader(status)
		return
	}
	before := d.tracer.Count()
	start := time.Now()
	d.app.Render(ctx, w, status, page, data)
	d.renderNanos.Add(time.Since(start).Nanoseconds())
	d.renderQueries.Add(d.tracer.Count() - before)
	d.renderCalls.Add(1)
}

func (d *perfPipelineDeps) reset() {
	d.renderNanos.Store(0)
	d.renderQueries.Store(0)
	d.renderCalls.Store(0)
}

func perfNewModuleHandler(f *perfUserFixture, render bool) (http.Handler, *perfPipelineDeps) {
	deps := &perfPipelineDeps{Deps: f.app, app: f.app, tracer: f.tracer, renderApp: render}
	r := chi.NewRouter()
	// The real handler's session middleware is enough for the pipelines
	// module's authenticated GET route; the module itself supplies auth via
	// d.RequireAuth(). Keeping this router small makes Calculate/Plan a clean
	// handler+DB calculation measurement rather than a middleware benchmark.
	r.Use(f.app.sessions.LoadAndSave)
	apppipelines.Module.Routes(r, deps)
	return r, deps
}

func perfRequest(handler http.Handler, cookie *http.Cookie, path string) (int, int64) {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec.Code, int64(rec.Body.Len())
}

func perfWarmup(tb testing.TB, handler http.Handler, cookie *http.Cookie, path string, runs int) {
	tb.Helper()
	for i := 0; i < runs; i++ {
		code, _ := perfRequest(handler, cookie, path)
		if code != http.StatusOK {
			tb.Fatalf("warmup GET %s = %d, want 200", path, code)
		}
	}
}

func perfPipelinePath(f *perfUserFixture, view string) string {
	return perfPipelineJobPath(f.jobID, view)
}

func perfPipelineJobPath(jobID int64, view string) string {
	return fmt.Sprintf("/industry/pipelines/?job=%d&view=%s", jobID, view)
}

// perfBenchCalculate measures the warm calculation path: real session, real
// authenticated pipelines handler, real page.loadPlans/ProjectQueue supply and
// SQL, with template execution replaced by a status header.
func perfBenchCalculate(b *testing.B, f *perfUserFixture, view string) {
	b.Helper()
	perfBenchCalculateJob(b, f, f.jobID, view)
}

func perfBenchCalculateJob(b *testing.B, f *perfUserFixture, jobID int64, view string) {
	b.Helper()
	handler, _ := perfNewModuleHandler(f, false)
	path := perfPipelineJobPath(jobID, view)
	perfWarmup(b, handler, f.cookie, path, 2)
	f.tracer.Reset()
	b.ReportAllocs()
	b.ResetTimer()
	var totalNanos int64
	for i := 0; i < b.N; i++ {
		start := time.Now()
		code, _ := perfRequest(handler, f.cookie, path)
		totalNanos += time.Since(start).Nanoseconds()
		if code != http.StatusOK {
			b.Fatalf("GET %s = %d, want 200", path, code)
		}
	}
	b.StopTimer()
	n := float64(b.N)
	b.ReportMetric(float64(totalNanos)/n/1e6, "calc_ms/op")
	b.ReportMetric(float64(f.tracer.Count())/n, "queries/op")
	if calls := f.transport.calls.Load(); calls != 0 {
		b.Fatalf("Calculate/%s job=%d made %d ESI calls", view, jobID, calls)
	}
}

// perfBenchModuleRender measures the same pipeline handler with real template
// render and splits the measured request time and SQL count into calculation
// and render.
func perfBenchModuleRender(b *testing.B, f *perfUserFixture, view string) {
	b.Helper()
	handler, deps := perfNewModuleHandler(f, true)
	path := perfPipelinePath(f, view)
	perfWarmup(b, handler, f.cookie, path, 2)
	f.tracer.Reset()
	deps.reset()
	b.ReportAllocs()
	b.ResetTimer()
	var totalNanos, totalBytes int64
	for i := 0; i < b.N; i++ {
		start := time.Now()
		code, bodyBytes := perfRequest(handler, f.cookie, path)
		totalNanos += time.Since(start).Nanoseconds()
		totalBytes += bodyBytes
		if code != http.StatusOK {
			b.Fatalf("GET %s = %d, want 200", path, code)
		}
	}
	b.StopTimer()
	n := float64(b.N)
	queries := f.tracer.Count()
	renderQueries := deps.renderQueries.Load()
	renderNanos := deps.renderNanos.Load()
	b.ReportMetric(float64(totalNanos-renderNanos)/n/1e6, "calc_ms/op")
	b.ReportMetric(float64(renderNanos)/n/1e6, "render_ms/op")
	b.ReportMetric(float64(totalBytes)/n, "resp_bytes/op")
	b.ReportMetric(float64(queries)/n, "queries/op")
	b.ReportMetric(float64(queries-renderQueries)/n, "calc_queries/op")
	b.ReportMetric(float64(renderQueries)/n, "render_queries/op")
	if calls := deps.renderCalls.Load(); calls != int64(b.N) {
		b.Fatalf("render calls = %d, want %d", calls, b.N)
	}
	if calls := f.transport.calls.Load(); calls != 0 {
		b.Fatalf("Render/%s made %d ESI calls", view, calls)
	}
}

// perfBenchFullHTTP measures the complete authenticated application router and
// real HTML render, matching a signed-in browser GET.
func perfBenchFullHTTP(b *testing.B, f *perfUserFixture, view string) {
	b.Helper()
	path := perfPipelinePath(f, view)
	perfWarmup(b, f.handler, f.cookie, path, 2)
	f.tracer.Reset()
	b.ReportAllocs()
	b.ResetTimer()
	var totalBytes int64
	for i := 0; i < b.N; i++ {
		code, bodyBytes := perfRequest(f.handler, f.cookie, path)
		totalBytes += bodyBytes
		if code != http.StatusOK {
			b.Fatalf("GET %s = %d, want 200", path, code)
		}
	}
	b.StopTimer()
	n := float64(b.N)
	b.ReportMetric(float64(totalBytes)/n, "resp_bytes/op")
	b.ReportMetric(float64(f.tracer.Count())/n, "queries/op")
	if calls := f.transport.calls.Load(); calls != 0 {
		b.Fatalf("FullHTTP/%s made %d ESI calls", view, calls)
	}
}

// perfBenchQueueSupply measures the selected-supply half of the page's
// calculation: loading the 100k asset snapshot once (selected stock, reused
// for job site resolution), loading 1k ESI jobs, reprocessing/conversion and
// building the allocator input lots. It is not part of the HTTP route by
// itself; it gives the phase breakdown behind Calculate/Plan.
func perfBenchQueueSupply(b *testing.B, f *perfUserFixture) {
	b.Helper()
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		lots, _, err := f.app.PipelineQueueSupply(ctx, f.userID)
		if err != nil || len(lots) == 0 {
			b.Fatalf("warmup PipelineQueueSupply: lots=%d err=%v", len(lots), err)
		}
	}
	f.tracer.Reset()
	b.ReportAllocs()
	b.ResetTimer()
	var lotsCount int
	for i := 0; i < b.N; i++ {
		lots, _, err := f.app.PipelineQueueSupply(ctx, f.userID)
		if err != nil {
			b.Fatalf("PipelineQueueSupply: %v", err)
		}
		lotsCount = len(lots)
	}
	b.StopTimer()
	b.ReportMetric(float64(lotsCount), "lots")
	b.ReportMetric(float64(f.tracer.Count())/float64(b.N), "queries/op")
	if calls := f.transport.calls.Load(); calls != 0 {
		b.Fatalf("QueueSupply made %d ESI calls", calls)
	}
}

// perfVerifyFixture proves the seeded workload is the requested shape and the
// real handler renders it before any benchmark loop starts.
func perfVerifyFixture(tb testing.TB, f *perfUserFixture, full bool) {
	tb.Helper()
	if f.jobs <= 0 || f.targets <= 0 {
		tb.Fatalf("fixture %s has jobs=%d targets=%d", f.name, f.jobs, f.targets)
	}
	code, bodyBytes := perfRequest(f.handler, f.cookie, perfPipelinePath(f, "plan"))
	if code != http.StatusOK || bodyBytes == 0 {
		tb.Fatalf("fixture %s plan GET = %d, %d bytes; want 200 with HTML", f.name, code, bodyBytes)
	}
	if full {
		code, bodyBytes = perfRequest(f.handler, f.cookie, perfPipelinePath(f, "breakdown"))
		if code != http.StatusOK || bodyBytes == 0 {
			tb.Fatalf("fixture %s breakdown GET = %d, %d bytes; want 200 with HTML", f.name, code, bodyBytes)
		}
	}
}

// TestPipelineQueuePerfDiagnostics is a gated, verbose one-shot report of
// phase timings and the SQL shape histogram. It is skipped unless
// PIPELINE_PERF_DIAGNOSTICS=1, so ordinary `go test ./...` does not start a
// database or spend time on benchmarks.
func TestPipelineQueuePerfDiagnostics(t *testing.T) {
	if os.Getenv("PIPELINE_PERF_DIAGNOSTICS") == "" {
		t.Skip("set PIPELINE_PERF_DIAGNOSTICS=1 to print pipeline queue perf diagnostics")
	}
	perfRequireSafeEnvironment(t)
	env := perfNewEnv(t)
	defer env.Close()
	full := env.users["full"]
	perfVerifyFixture(t, full, true)

	measure := func(label string, run func()) {
		full.tracer.Reset()
		start := time.Now()
		run()
		elapsed := time.Since(start)
		queries := full.tracer.Count()
		t.Logf("%-22s %8.1f ms  %5d queries", label, float64(elapsed.Microseconds())/1000, queries)
	}

	ctx := context.Background()
	measure("QueueSupply", func() {
		lots, _, err := full.app.PipelineQueueSupply(ctx, full.userID)
		if err != nil || len(lots) == 0 {
			t.Fatalf("QueueSupply: lots=%d err=%v", len(lots), err)
		}
	})
	calcHandler, _ := perfNewModuleHandler(full, false)
	perfWarmup(t, calcHandler, full.cookie, perfPipelinePath(full, "plan"), 1)
	measure("Calculate/Plan", func() {
		code, _ := perfRequest(calcHandler, full.cookie, perfPipelinePath(full, "plan"))
		if code != http.StatusOK {
			t.Fatalf("Calculate/Plan code=%d", code)
		}
	})
	full.tracer.Reset()
	renderHandler, deps := perfNewModuleHandler(full, true)
	perfWarmup(t, renderHandler, full.cookie, perfPipelinePath(full, "plan"), 1)
	full.tracer.Reset()
	deps.reset()
	start := time.Now()
	code, bytes := perfRequest(renderHandler, full.cookie, perfPipelinePath(full, "plan"))
	elapsed := time.Since(start)
	if code != http.StatusOK {
		t.Fatalf("Render/Plan code=%d", code)
	}
	t.Logf("%-22s %8.1f ms  %5d queries  %d bytes  (render %.1f ms, %d queries; calc %.1f ms, %d queries)",
		"Render/Plan", float64(elapsed.Microseconds())/1000, full.tracer.Count(), bytes,
		float64(deps.renderNanos.Load())/1e6, deps.renderQueries.Load(),
		float64(elapsed.Nanoseconds()-deps.renderNanos.Load())/1e6, full.tracer.Count()-deps.renderQueries.Load())

	_, histogram := full.tracer.Snapshot()
	type entry struct {
		sql   string
		count int64
	}
	entries := make([]entry, 0, len(histogram))
	for sql, count := range histogram {
		entries = append(entries, entry{sql: sql, count: count})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].count != entries[j].count {
			return entries[i].count > entries[j].count
		}
		return entries[i].sql < entries[j].sql
	})
	limit := 20
	if len(entries) < limit {
		limit = len(entries)
	}
	t.Logf("top SQL shapes in the Render/Plan request (%d distinct):", len(entries))
	for _, e := range entries[:limit] {
		t.Logf("%4d  %s", e.count, e.sql)
	}
	// The synthetic SDE has no import marker. Also measure warm page
	// reuse with a marker like a normal import, keeping the original
	// unversioned measurement above for comparison.
	if _, err := full.app.pool.Exec(ctx, `INSERT INTO sde_meta(key,value) VALUES('imported_at','perf-fixture')
		ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value`); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []struct {
		label   string
		handler http.Handler
	}{
		{"Warm/Calculate", calcHandler}, {"Warm/Render", renderHandler},
	} {
		perfWarmup(t, phase.handler, full.cookie, perfPipelinePath(full, "plan"), 1)
		measure(phase.label, func() {
			if code, _ := perfRequest(phase.handler, full.cookie, perfPipelinePath(full, "plan")); code != http.StatusOK {
				t.Fatalf("%s: %d", phase.label, code)
			}
		})
	}
	// A switch between two saved plans should not reserve all 18 other
	// jobs from scratch. Use the same destination for both measurements.
	store := pipeline.Store{Pool: full.app.pool}
	for _, id := range []int64{full.jobID, full.lastJobID} {
		rev, _, err := store.List(ctx, full.userID)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetJobQueued(ctx, full.userID, rev, id, false); err != nil {
			t.Fatal(err)
		}
	}
	renderSaved := func() {
		if code, _ := perfRequest(renderHandler, full.cookie, perfPipelinePath(full, "plan")); code != http.StatusOK {
			t.Fatalf("saved plan: %d", code)
		}
	}
	measure("Saved/First", renderSaved)
	perfWarmup(t, renderHandler, full.cookie, perfPipelineJobPath(full.lastJobID, "plan"), 1)
	measure("Saved/Switch", renderSaved)
}

func BenchmarkPipelineQueuePerf(b *testing.B) {
	// The benchmark harness is the disposable server's owner; keep its setup
	// out of the top-level timer and let each sub-benchmark time its own loop.
	b.StopTimer()
	if os.Getenv("PGTEST_DSN") != "" {
		b.Fatal("pipeline queue perf benchmarks need a disposable embedded PostgreSQL; unset PGTEST_DSN")
	}
	env := perfNewEnv(b)
	b.Cleanup(env.Close)

	full := env.users["full"]
	if full.jobs != 20 || full.targets != 100 || full.capital != 20 {
		b.Fatalf("full fixture = %d jobs / %d targets / %d capital targets, want 20 / 100 / 20",
			full.jobs, full.targets, full.capital)
	}
	for _, name := range []string{"full", "jobs1", "jobs5", "shallow20"} {
		perfVerifyFixture(b, env.users[name], name == "full")
	}

	b.Run("Phases/QueueSupply", func(b *testing.B) { perfBenchQueueSupply(b, full) })
	b.Run("Calculate/Plan", func(b *testing.B) { perfBenchCalculate(b, full, "plan") })
	if full.lastJobID == 0 || full.lastJobID == full.jobID {
		b.Fatalf("full fixture last job = %d, first job = %d; want distinct jobs", full.lastJobID, full.jobID)
	}
	b.Run("Calculate/LastPlan", func(b *testing.B) { perfBenchCalculateJob(b, full, full.lastJobID, "plan") })
	b.Run("Render/Plan", func(b *testing.B) { perfBenchModuleRender(b, full, "plan") })
	b.Run("FullHTTP/Plan", func(b *testing.B) { perfBenchFullHTTP(b, full, "plan") })
	b.Run("FullHTTP/Breakdown", func(b *testing.B) { perfBenchFullHTTP(b, full, "breakdown") })
	b.Run("FullHTTP/Purchase", func(b *testing.B) { perfBenchFullHTTP(b, full, "purchase") })
	b.Run("FullHTTP/Preparation", func(b *testing.B) { perfBenchFullHTTP(b, full, "preparation") })

	// Query-count scaling for no per-node SQL:
	// - Jobs1 / Jobs5 / Jobs20 each hold 5 targets per job, one capital hull
	//   per job (so each job has 641 blueprint nodes / 649 product nodes), and
	//   the same 100k assets + 1k ESI jobs.
	// - Shallow20 holds the same 20 jobs and 100 target rows but no capital
	//   trees, so its per-job product-node count is roughly 25 instead of 650.
	b.Run("Scaling/Jobs1", func(b *testing.B) { perfBenchCalculate(b, env.users["jobs1"], "plan") })
	b.Run("Scaling/Jobs5", func(b *testing.B) { perfBenchCalculate(b, env.users["jobs5"], "plan") })
	b.Run("Scaling/Jobs20", func(b *testing.B) { perfBenchCalculate(b, full, "plan") })
	b.Run("Scaling/Shallow20", func(b *testing.B) { perfBenchCalculate(b, env.users["shallow20"], "plan") })

	if calls := env.transport.calls.Load(); calls != 0 {
		b.Fatalf("benchmarks made %d outbound ESI calls", calls)
	}
}
