package app

// Tests for the Admin analytics recorder and page: the flush
// aggregates what the middleware and ticks counted, the hourly
// housekeeping rolls old minute rows up and prunes, and the
// page renders from stored rows with an honest empty state.

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
)

func TestStatsRecorderFlushAggregates(t *testing.T) {
	app, _, q := NewCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	rec := app.recorder()

	rec.countRequest("/market/", http.StatusOK, 30*time.Millisecond)
	rec.countRequest("/market/", http.StatusOK, 42*time.Millisecond)
	rec.countRequest("/market/", http.StatusOK, 12*time.Millisecond)
	rec.countRequest("/market/", http.StatusNotFound, 3*time.Millisecond)
	rec.countRequest("", http.StatusTeapot, time.Millisecond) // unmatched route group
	rec.tick(statsEventSignIn)
	rec.tick(statsEventSignIn)

	now := time.Now().UTC()
	app.flushStats(ctx, workerTiming{
		At: now, Took: 90 * time.Second, Fetches: 10, Budget: 100,
		Deferred: 2, Characters: 3,
		Phases: []phaseTiming{{Name: "characters", Took: time.Second}},
	})

	from := now.Add(-time.Hour)
	to := now.Add(time.Hour)
	traffic, err := q.StatsTrafficMinutes(ctx, db.StatsTrafficMinutesParams{FromTs: from, ToTs: to, StepSeconds: 3600})
	if err != nil {
		t.Fatalf("traffic read: %v", err)
	}
	var total int64
	byClass := map[int16]int64{}
	for _, r := range traffic {
		total += r.Requests
		byClass[r.StatusClass] += r.Requests
	}
	if total != 5 || byClass[2] != 3 || byClass[4] != 2 {
		t.Errorf("traffic after flush: total %d, by class %v; want 5 total, 3 x 2xx, 2 x 4xx (418 counts as 4xx)", total, byClass)
	}

	events, err := q.StatsEventsWindowMinutes(ctx, db.StatsEventsWindowMinutesParams{FromTs: from, ToTs: to})
	if err != nil {
		t.Fatalf("events read: %v", err)
	}
	if len(events) != 1 || events[0].Kind != statsEventSignIn || events[0].Count != 2 {
		t.Errorf("events after flush: %v; want one signin row of 2", events)
	}

	sum, err := q.StatsCycleSummary(ctx, db.StatsCycleSummaryParams{FromTs: from, ToTs: to})
	if err != nil {
		t.Fatalf("cycle summary: %v", err)
	}
	if sum.Cycles != 1 || sum.AvgMs != 90000 || sum.Fetches != 10 {
		t.Errorf("cycle summary: %+v; want 1 cycle, avg 90000 ms, 10 fetches", sum)
	}
	phases, err := q.StatsCyclePhasesWindow(ctx, db.StatsCyclePhasesWindowParams{FromTs: from, ToTs: to})
	if err != nil {
		t.Fatalf("cycle phases: %v", err)
	}
	if len(phases) != 1 || phases[0].Phase != "characters" || phases[0].TookSumMs != 1000 {
		t.Errorf("cycle phases: %v; want the characters phase at 1000 ms", phases)
	}

	// A second flush with nothing counted writes no new traffic:
	// the counters were drained, not copied.
	app.flushStats(ctx, workerTiming{At: now.Add(time.Minute), Took: time.Second})
	traffic, err = q.StatsTrafficMinutes(ctx, db.StatsTrafficMinutesParams{FromTs: from, ToTs: to, StepSeconds: 3600})
	if err != nil {
		t.Fatalf("traffic re-read: %v", err)
	}
	total = 0
	for _, r := range traffic {
		total += r.Requests
	}
	if total != 5 {
		t.Errorf("traffic after empty flush: total %d; want still 5", total)
	}
}

func TestStatsRetentionRollupAndPrune(t *testing.T) {
	app, conn, q := NewCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.Add(-8 * 24 * time.Hour).Truncate(time.Minute)
	recent := now.Add(-time.Hour).Truncate(time.Minute)

	seed := func(minute time.Time, n int64) {
		t.Helper()
		if err := q.UpsertStatsRequest(ctx, db.UpsertStatsRequestParams{
			Minute: minute, RouteGroup: "/", StatusClass: 2, Requests: n,
		}); err != nil {
			t.Fatalf("seed request: %v", err)
		}
	}
	seed(old, 7)
	seed(recent, 3)
	if err := q.InsertStatsCycle(ctx, db.InsertStatsCycleParams{
		At: old, TookMs: 5000, Fetches: 1, Budget: 1, Characters: 1,
	}); err != nil {
		t.Fatalf("seed cycle: %v", err)
	}
	// An hourly row past the 90-day prune horizon.
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO stats_requests_hourly (hour, route_group, status_class, requests) VALUES ($1, '/', 2, 11)`,
		now.Add(-100*24*time.Hour).Truncate(time.Hour)); err != nil {
		t.Fatalf("seed hourly: %v", err)
	}

	housekeep := func() {
		t.Helper()
		app.stats = newStatsRecorder() // reset the hourly gate
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer tx.Rollback(ctx)
		if err := app.statsHousekeep(ctx, app.queries.WithTx(tx), app.recorder(), now); err != nil {
			t.Fatalf("housekeep: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}
	housekeep()

	// The 8-day-old minute rows rolled into the hourly table and
	// left the minute table; the recent row stayed put.
	hours, err := q.StatsTrafficHours(ctx, db.StatsTrafficHoursParams{
		FromTs: old.Add(-time.Hour), ToTs: old.Add(2 * time.Hour), StepSeconds: 3600,
	})
	if err != nil {
		t.Fatalf("hourly read: %v", err)
	}
	var rolled int64
	for _, r := range hours {
		rolled += r.Requests
	}
	if rolled != 7 {
		t.Errorf("hourly rows around the old minute: %d requests; want the rolled-up 7", rolled)
	}
	mins, err := q.StatsTrafficMinutes(ctx, db.StatsTrafficMinutesParams{
		FromTs: old.Add(-time.Hour), ToTs: now.Add(time.Hour), StepSeconds: 3600,
	})
	if err != nil {
		t.Fatalf("minute read: %v", err)
	}
	var left int64
	for _, r := range mins {
		left += r.Requests
	}
	if left != 3 {
		t.Errorf("minute rows after rollup: %d requests; want only the recent 3", left)
	}
	cycles, err := q.StatsCycleSummaryHours(ctx, db.StatsCycleSummaryHoursParams{
		FromTs: old.Add(-time.Hour), ToTs: old.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("cycle hours: %v", err)
	}
	if cycles.Cycles != 1 {
		t.Errorf("rolled cycles: %d; want 1", cycles.Cycles)
	}
	// The 100-day-old hourly row was pruned.
	var pruned int64
	if err := conn.QueryRowContext(ctx,
		`SELECT count(*) FROM stats_requests_hourly WHERE requests = 11`).Scan(&pruned); err != nil {
		t.Fatalf("prune check: %v", err)
	}
	if pruned != 0 {
		t.Errorf("hourly rows past 90 days still present: %d", pruned)
	}
}

func TestAdminAnalyticsRenders(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	grantTestAdmin(app, fixtureCharA)
	ctx := context.Background()
	admin, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create admin account: %v", err)
	}
	seedCharacter(t, q, admin.ID, fixtureCharA, "Admin Main")
	asAdmin := sessionCookie(t, app, admin.ID, fixtureCharA, "Admin Main")

	// A fresh instance has recorded nothing: the section says so
	// instead of charting zeros. The memory bar shows what the
	// worker last measured.
	app.refreshMemoryBreakdown(time.Now())
	code, body := getPage(t, app, asAdmin, "/admin/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/: status %d, want 200", code)
	}
	mustContain(t, "/admin/ (empty)", body,
		"Overview", "Usage", "System", "ESI &amp; Worker", "Accounts &amp; Access", "Held in memory", "an-mem-bar")

	// Seed the stored aggregates the section reads.
	now := time.Now().UTC()
	minute := now.Add(-30 * time.Minute).Truncate(time.Minute)
	if err := q.UpsertStatsRequest(ctx, db.UpsertStatsRequestParams{
		Minute: minute, RouteGroup: "/", StatusClass: 2, Requests: 120,
	}); err != nil {
		t.Fatalf("seed traffic: %v", err)
	}
	if err := q.UpsertStatsDuration(ctx, db.UpsertStatsDurationParams{
		Minute: minute, RouteGroup: "/", Bucket: 4, Hits: 120,
	}); err != nil {
		t.Fatalf("seed durations: %v", err)
	}
	if err := q.UpsertStatsRequest(ctx, db.UpsertStatsRequestParams{
		Minute: minute, RouteGroup: "unmatched", StatusClass: 4, Requests: 300,
	}); err != nil {
		t.Fatalf("seed unmatched traffic: %v", err)
	}
	if err := q.UpsertStatsDuration(ctx, db.UpsertStatsDurationParams{
		Minute: minute, RouteGroup: "unmatched", Bucket: 4, Hits: 300,
	}); err != nil {
		t.Fatalf("seed unmatched durations: %v", err)
	}
	if err := q.InsertStatsCycle(ctx, db.InsertStatsCycleParams{
		At: minute, TookMs: 45000, Fetches: 8, Budget: 100, Characters: 2,
	}); err != nil {
		t.Fatalf("seed cycle: %v", err)
	}
	if err := q.UpsertStatsHost(ctx, db.UpsertStatsHostParams{
		Minute: minute, Load1: 1.25, Load5: 1, Load15: 1,
		MemUsedBytes: 8 << 30, MemTotalBytes: 20 << 30, AppRssBytes: 400 << 20,
		Goroutines: 120, DiskUsedBytes: 100 << 30, DiskTotalBytes: 200 << 30,
	}); err != nil {
		t.Fatalf("seed host: %v", err)
	}
	hour := now.Truncate(time.Hour)
	if err := q.UpsertStatsInventory(ctx, db.UpsertStatsInventoryParams{
		Hour: hour, Name: "", RowsEst: 0, SizeBytes: 6 << 30,
	}); err != nil {
		t.Fatalf("seed inventory db: %v", err)
	}
	if err := q.UpsertStatsInventory(ctx, db.UpsertStatsInventoryParams{
		Hour: hour, Name: "market_orders", RowsEst: 1000, SizeBytes: 300 << 20,
	}); err != nil {
		t.Fatalf("seed inventory table: %v", err)
	}

	code, body = getPage(t, app, asAdmin, "/admin/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/ (seeded): status %d, want 200", code)
	}
	mustContain(t, "/admin/ (seeded)", body,
		"Overview", "Open Usage", "Open System", "Open ESI &amp; Worker", "Open Accounts")

	// Full HTTP traffic, growth, and activity live on /admin/usage/.
	code, body = getPage(t, app, asAdmin, "/admin/usage/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/usage/: status %d, want 200", code)
	}
	mustContain(t, "/admin/usage/", body,
		"All HTTP traffic by status", "Account growth", "Feature activity")

	// Host metrics, reconciled memory, and data inventory live on /admin/system/.
	code, body = getPage(t, app, asAdmin, "/admin/system/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/system/: status %d, want 200", code)
	}
	mustContain(t, "/admin/system/", body,
		"CPU: Host vs EveSynapse", "Memory: Host RAM vs EveSynapse", "Data inventory", "market_orders")

	// ESI traffic, worker cycles, data freshness, and swarm live on /admin/esi/.
	code, body = getPage(t, app, asAdmin, "/admin/esi/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/esi/: status %d, want 200", code)
	}
	mustContain(t, "/admin/esi/", body,
		"ESI &amp; Worker", "ESI right now", "Worker backlogs", "Worker cycles · 24h",
		"Data freshness", "Swarm", "ESI calls · 24h",
		"No ESI calls recorded in this window yet", "No backlog readings yet")

	// The 30-day range reads the hourly rollups; with none
	// seeded it answers with the honest notes, not an error.
	code, body = getPage(t, app, asAdmin, "/admin/usage/?range=30d")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/usage/?range=30d: status %d, want 200", code)
	}
	mustContain(t, "/admin/usage/?range=30d", body, "No HTTP traffic recorded in this window yet")
	code, body = getPage(t, app, asAdmin, "/admin/esi/?range=30d")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/esi/?range=30d: status %d, want 200", code)
	}
	mustContain(t, "/admin/esi/?range=30d", body, "ESI calls · 30 days")
}

// The Market history freshness tile reads the latest attempted_at
// over the history fetch states. The kinds are whatever
// module.MarketFetchKind builds, seeded here through that same
// constructor so the read is pinned to the written format.
func TestStatsMarketHistoryLatest(t *testing.T) {
	_, _, q := NewCorpTestApp(t, &countingTransport{})
	ctx := context.Background()

	if _, ok := latestOf(q.StatsMarketHistoryLatest(ctx)); ok {
		t.Fatal("market history latest with no fetch states: got a time, want none")
	}

	historyAt := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	seed := func(kind string, at time.Time) {
		t.Helper()
		if err := q.UpsertMarketFetchState(ctx, db.UpsertMarketFetchStateParams{
			Kind: kind, State: module.FetchStateOK, AttemptedAt: at,
		}); err != nil {
			t.Fatalf("seed fetch state %q: %v", kind, err)
		}
	}
	// A later attempt on an unrelated kind must not win the max.
	seed(regionSweepKind(10000043), historyAt.Add(2*time.Hour))
	seed(module.MarketFetchKind("history", module.MarketKey{RegionID: 10000043, TypeID: 34}), historyAt)

	at, ok := latestOf(q.StatsMarketHistoryLatest(ctx))
	if !ok {
		t.Fatal("market history latest: got no time, want the seeded history attempt")
	}
	if !at.Equal(historyAt) {
		t.Errorf("market history latest: got %v, want %v", at, historyAt)
	}
}

// The ESI Details tab end to end: the stats flush records the
// cycle's backlog depths from the tables that own them (and the
// depth the market history pass noted), and the tab renders the
// latest reading as a tile with its depth and its change since
// the previous cycle, next to the right-now ESI strip.
func TestESIDetailsBacklogTiles(t *testing.T) {
	app, conn, q := buildCorpTestApp(t, &countingTransport{})
	grantTestAdmin(app, fixtureCharA)
	ctx := context.Background()
	admin, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create admin account: %v", err)
	}
	seedCharacter(t, q, admin.ID, fixtureCharA, "Admin Main")
	asAdmin := sessionCookie(t, app, admin.ID, fixtureCharA, "Admin Main")
	now := time.Now().UTC()

	// Three of the character's killmails wait unmerged; a fourth
	// already has its kills row and does not count.
	for _, id := range []int64{900000001, 900000002, 900000003, 900000004} {
		if err := q.UpsertKillmailDetail(ctx, db.UpsertKillmailDetailParams{
			KillmailID: id, CharacterID: fixtureCharA, Hash: "h", Payload: "{}", FetchedAt: now,
		}); err != nil {
			t.Fatalf("seed killmail detail %d: %v", id, err)
		}
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO kills (killmail_id, killmail_time, system_id, source, ingested_at)
		 VALUES (900000004, $1, 30000142, 'test', $1)`, now); err != nil {
		t.Fatalf("seed merged kill: %v", err)
	}
	// Two pilot records and one corporation record wait
	// unresolved (a want with no record fetched yet is pending).
	for _, id := range []int64{910000001, 910000002} {
		if err := q.UpsertPilotWant(ctx, db.UpsertPilotWantParams{
			CharacterID: id, Priority: 1, NotedAt: sql.NullTime{Time: now, Valid: true},
		}); err != nil {
			t.Fatalf("seed pilot want %d: %v", id, err)
		}
	}
	if err := q.UpsertCorporationWant(ctx, db.UpsertCorporationWantParams{
		CorporationID: 920000001, Priority: 1, NotedAt: sql.NullTime{Time: now, Valid: true},
	}); err != nil {
		t.Fatalf("seed corporation want: %v", err)
	}
	// The strip: 1,000 calls and 5 errors two minutes ago,
	// 500 calls and 10 errors seven minutes ago.
	if err := q.UpsertStatsESI(ctx, db.UpsertStatsESIParams{
		Minute: now.Add(-2 * time.Minute).Truncate(time.Minute), Family: "characters", Calls: 1000, Errors: 5,
	}); err != nil {
		t.Fatalf("seed recent esi: %v", err)
	}
	if err := q.UpsertStatsESI(ctx, db.UpsertStatsESIParams{
		Minute: now.Add(-7 * time.Minute).Truncate(time.Minute), Family: "characters", Calls: 500, Errors: 10,
	}); err != nil {
		t.Fatalf("seed previous esi: %v", err)
	}

	app.recorder().noteBacklog(statsBacklogHistoryDue, 7)
	cycle := now.Add(-time.Minute)
	app.flushStats(ctx, workerTiming{At: cycle, Took: time.Second})

	// One more killmail lands before the next cycle ends.
	if err := q.UpsertKillmailDetail(ctx, db.UpsertKillmailDetailParams{
		KillmailID: 900000005, CharacterID: fixtureCharA, Hash: "h", Payload: "{}", FetchedAt: now,
	}); err != nil {
		t.Fatalf("seed late killmail detail: %v", err)
	}
	app.flushStats(ctx, workerTiming{At: cycle.Add(time.Minute), Took: time.Second})

	code, body := getPage(t, app, asAdmin, "/admin/esi/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/esi/: status %d, want 200", code)
	}
	// The plus signs reach the page as &#43; (html/template's
	// escaping of + in text); the suite asserts that form.
	mustContain(t, "/admin/esi/ (backlogs)", body,
		"Killmails waiting to merge", "4", "&#43;1 since the previous cycle",
		"Market history pairs due", "7",
		"Pilot and corporation records to resolve", "3",
		"995", "&#43;505", "-5")
}

// classifyUsageAudience separates signed-up humans, public humans, and
// bots/Ranvia blocks while excluding static, API, admin, and prefetch noise.
func TestUsageAudienceClassification(t *testing.T) {
	req := func(path, ua string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if ua != "" {
			r.Header.Set("User-Agent", ua)
		}
		return r
	}

	if aud, isErr := classifyUsageAudience(req("/market/", "Mozilla/5.0"), "/market/", http.StatusOK, &reqUsageTag{signedIn: true}); aud != usageAudienceSigned || isErr {
		t.Errorf("signed-in OK: got (%q, %v), want (signed, false)", aud, isErr)
	}
	if aud, isErr := classifyUsageAudience(req("/market/", "Mozilla/5.0"), "/market/", http.StatusInternalServerError, &reqUsageTag{signedIn: true}); aud != usageAudienceSigned || !isErr {
		t.Errorf("signed-in 500: got (%q, %v), want (signed, true)", aud, isErr)
	}
	if aud, isErr := classifyUsageAudience(req("/corporations/1/wallets/", "Mozilla/5.0"), "/corporations/{id}/wallets/", http.StatusForbidden, &reqUsageTag{signedIn: true}); aud != usageAudienceSigned || !isErr {
		t.Errorf("signed-in 403 on matched route: got (%q, %v), want (signed, true)", aud, isErr)
	}
	if aud, isErr := classifyUsageAudience(req("/market/", "Mozilla/5.0"), "/market/", http.StatusOK, &reqUsageTag{}); aud != usageAudiencePublic || isErr {
		t.Errorf("public OK: got (%q, %v), want (public, false)", aud, isErr)
	}
	if aud, isErr := classifyUsageAudience(req("/market/", "Mozilla/5.0"), "/market/", http.StatusForbidden, &reqUsageTag{}); aud != usageAudienceBot || isErr {
		t.Errorf("unauthenticated Ranvia 403: got (%q, %v), want (bot, false)", aud, isErr)
	}
	if aud, isErr := classifyUsageAudience(req("/market/", "Mozilla/5.0"), "/market/", http.StatusTooManyRequests, &reqUsageTag{}); aud != usageAudienceBot || isErr {
		t.Errorf("unauthenticated 429: got (%q, %v), want (bot, false)", aud, isErr)
	}
	if aud, isErr := classifyUsageAudience(req("/market/", "Googlebot/2.1"), "/market/", http.StatusOK, &reqUsageTag{}); aud != usageAudienceBot || isErr {
		t.Errorf("crawler UA: got (%q, %v), want (bot, false)", aud, isErr)
	}
	if aud, _ := classifyUsageAudience(req("/wp-login.php", "Mozilla/5.0"), "", http.StatusNotFound, &reqUsageTag{}); aud != usageAudienceBot {
		t.Errorf("unmatched probe: got %q, want bot", aud)
	}
	if aud, _ := classifyUsageAudience(req("/static/app.js", "Mozilla/5.0"), "/static/*", http.StatusOK, &reqUsageTag{}); aud != "" {
		t.Errorf("static noise: got %q, want empty", aud)
	}
	if aud, _ := classifyUsageAudience(req("/market/", "Mozilla/5.0"), "/market/", http.StatusOK, &reqUsageTag{prefetch: true}); aud != "" {
		t.Errorf("prefetch noise: got %q, want empty", aud)
	}
}

// The Usage and System admin tabs render human-only usage analytics,
// Beszel-parity host metrics, reconciled CPU/memory tables, and the
// optional Beszel link when configured.
func TestAdminUsageAndSystemPages(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	grantTestAdmin(app, fixtureCharA)
	app.cfg.beszelURL = "https://beszel.example.com"
	ctx := context.Background()
	admin, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create admin account: %v", err)
	}
	seedCharacter(t, q, admin.ID, fixtureCharA, "Admin Main")
	asAdmin := sessionCookie(t, app, admin.ID, fixtureCharA, "Admin Main")

	min := time.Now().UTC().Add(-15 * time.Minute).Truncate(time.Minute)
	usageRows := []db.UpsertStatsUsageParams{
		{Minute: min, RouteGroup: "/market/", Audience: usageAudienceSigned, Requests: 80, Errors: 2},
		{Minute: min, RouteGroup: "/market/", Audience: usageAudiencePublic, Requests: 120, Errors: 1},
		{Minute: min, RouteGroup: "/market/", Audience: usageAudienceBot, Requests: 5000, Errors: 0},
		{Minute: min, RouteGroup: "/market/trends/", Audience: usageAudienceSignIn, Requests: 14, Errors: 0},
		{Minute: min, RouteGroup: "/planner/", Audience: usageAudienceSigned, Requests: 40, Errors: 0},
	}
	for _, r := range usageRows {
		if err := q.UpsertStatsUsage(ctx, r); err != nil {
			t.Fatalf("seed stats_usage_minute: %v", err)
		}
	}
	if err := q.UpsertStatsDuration(ctx, db.UpsertStatsDurationParams{
		Minute: min, RouteGroup: "/market/trends/", Bucket: 6, Hits: 25,
	}); err != nil {
		t.Fatalf("seed stats_duration_minute: %v", err)
	}
	if err := q.UpsertStatsHost(ctx, db.UpsertStatsHostParams{
		Minute: min, Load1: 0.72, Load5: 0.55, Load15: 0.41,
		MemUsedBytes: 4 << 30, MemTotalBytes: 16 << 30, AppRssBytes: 420 << 20,
		DiskUsedBytes: 25 << 30, DiskTotalBytes: 100 << 30, Goroutines: 95,
		CpuPct: 18.4, AppCpuPct: 6.2, MemCacheBytes: 3 << 30,
		SwapUsedBytes: 0, SwapTotalBytes: 2 << 30, HeapInuseBytes: 280 << 20,
		NetRxBps: 512000, NetTxBps: 256000, DiskReadBps: 1048576, DiskWriteBps: 524288,
	}); err != nil {
		t.Fatalf("seed stats_host_minute: %v", err)
	}

	code, body := getPage(t, app, asAdmin, "/admin/usage/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/usage/: status %d, want 200", code)
	}
	mustContain(t, "/admin/usage/", body,
		"Human page views · 24h", "240",
		"Bots &amp; blocked excluded", "5,000",
		"Peak hours (UTC / EVE time)", "Sign-in entry pages", "Market Trends",
		"Top pages and features", "Market Browser", "Build Planner",
		"Slowest pages", "Real user errors")

	for _, aud := range []string{"signed", "public"} {
		code, _ = getPage(t, app, asAdmin, "/admin/usage/?audience="+aud)
		if code != http.StatusOK {
			t.Fatalf("GET /admin/usage/?audience=%s: status %d, want 200", aud, code)
		}
	}

	code, body = getPage(t, app, asAdmin, "/admin/system/")
	if code != http.StatusOK {
		t.Fatalf("GET /admin/system/: status %d, want 200", code)
	}
	mustContain(t, "/admin/system/", body,
		"Host CPU", "18.4%", "Host Memory", "App Memory (RSS)",
		"Network throughput", "Disk I/O", "Memory reconciliation",
		"Host RAM", "EveSynapse process and Go runtime",
		"Runtime and database pool", "Open Beszel", "https://beszel.example.com")
}
