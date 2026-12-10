package app

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"runtime"
	"runtime/debug"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// The Admin Overview tab (/admin/): a strict executive summary of every
// admin category (Usage, System, ESI & Worker, Accounts & Access), where
// each card shows glanceable health and links straight to its dedicated
// category page for full charts and tables.
// ---------------------------------------------------------------------------

type overviewMetric struct {
	Label string
	Value string
	Sub   string
}

type overviewNoticeRow struct {
	Title    string
	Severity string
	Label    string
	State    string
	Live     bool
	When     string
}

type overviewHealthRow struct {
	Label  string
	Value  string
	Status string // "OK", "Watch", "Alert"
	Class  string // "an-ok", "an-warn-t", "an-bad-t"
	Href   string
}

type adminOverviewView struct {
	Range string
	Word  string
	Links []analyticsRangeLink
	Live  adminLive

	KPIs []analyticsKPI

	// Usage card -> /admin/usage/
	UsageMetrics []overviewMetric
	TopFeatures  []analyticsBar
	UsageNote    string

	// System card -> /admin/system/
	SystemMetrics []overviewMetric
	Memory        *memoryView
	SystemNote    string

	// ESI & Worker card -> /admin/esi/ and /admin/sync/
	ESIMetrics   []overviewMetric
	PhaseBar     template.HTML
	PhaseSegs    []analyticsPhaseSeg
	CycleSummary string
	ESINote      string

	// Accounts & Access card -> /admin/accounts/
	AccountMetrics []overviewMetric
	GrowthChart    template.HTML
	GrowthNote     string
	AnonMarketOff  bool

	// Notices card -> /admin/notices/ (capped at 3 recent entries to match card height)
	NoticeLiveCount int
	NoticeLiveMax   int
	RecentNotices   []overviewNoticeRow

	// Health & Shield card (read-only triage checklist linking to each category)
	HealthChecks []overviewHealthRow

	Cost string
}

func (app *Application) buildAdminOverview(ctx context.Context, rangeKey string, totals analyticsTotals, anonOff bool) *adminOverviewView {
	b := app.newAnalyticsBuild(ctx, rangeKey, totals)
	v := &adminOverviewView{
		Range:         b.rng.Key,
		Word:          b.rng.Word,
		AnonMarketOff: anonOff,
	}
	for _, r := range analyticsRanges {
		v.Links = append(v.Links, analyticsRangeLink{Key: r.Key, Label: r.Label, Active: r.Key == b.rng.Key})
	}

	// 1. Usage summary (human-only, bots excluded).
	var signedViews, publicViews, botViews, signInStarts, humanErrs int64
	b.queries++
	if b.rng.Hourly {
		if rows, err := app.queries.StatsUsageAudienceTotalsHours(ctx, db.StatsUsageAudienceTotalsHoursParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				switch r.Audience {
				case usageAudienceSigned:
					signedViews += r.Requests
					humanErrs += r.Errors
				case usageAudiencePublic:
					publicViews += r.Requests
					humanErrs += r.Errors
				case usageAudienceBot:
					botViews += r.Requests
				case usageAudienceSignIn:
					signInStarts += r.Requests
				}
			}
		}
	} else {
		if rows, err := app.queries.StatsUsageAudienceTotalsMinutes(ctx, db.StatsUsageAudienceTotalsMinutesParams{FromTs: b.from, ToTs: b.to}); err == nil {
			for _, r := range rows {
				switch r.Audience {
				case usageAudienceSigned:
					signedViews += r.Requests
					humanErrs += r.Errors
				case usageAudiencePublic:
					publicViews += r.Requests
					humanErrs += r.Errors
				case usageAudienceBot:
					botViews += r.Requests
				case usageAudienceSignIn:
					signInStarts += r.Requests
				}
			}
		}
	}
	humanTotal := signedViews + publicViews

	var active24h, active7d int64
	b.queries += 2
	if n, err := app.queries.StatsActiveAccountsWindow(ctx, b.now.Add(-24*time.Hour)); err == nil {
		active24h = n
	}
	if n, err := app.queries.StatsActiveAccountsWindow(ctx, b.now.Add(-7*24*time.Hour)); err == nil {
		active7d = n
	}

	v.UsageMetrics = []overviewMetric{
		{"Human views · " + b.rng.Word, esi.FormatInt(humanTotal), fmt.Sprintf("%s signed · %s public", esi.FormatInt(signedViews), esi.FormatInt(publicViews))},
		{"Sign-in starts", esi.FormatInt(signInStarts), "EVE SSO clicks from pages"},
		{"Real user errors", esi.FormatInt(humanErrs), pctText(humanErrs, humanTotal) + " of human views"},
		{"Bots excluded", esi.FormatInt(botViews), pctText(botViews, humanTotal+botViews) + " of raw page traffic"},
	}

	b.queries++
	type topPair struct {
		route string
		total int64
	}
	var tops []topPair
	if b.rng.Hourly {
		if rows, err := app.queries.StatsUsageTopRoutesHours(ctx, db.StatsUsageTopRoutesHoursParams{FromTs: b.from, ToTs: b.to, Audience: usageViewTogether, Lim: 4}); err == nil {
			for _, r := range rows {
				tops = append(tops, topPair{r.RouteGroup, r.TotalRequests})
			}
		}
	} else {
		if rows, err := app.queries.StatsUsageTopRoutesMinutes(ctx, db.StatsUsageTopRoutesMinutesParams{FromTs: b.from, ToTs: b.to, Audience: usageViewTogether, Lim: 4}); err == nil {
			for _, r := range rows {
				tops = append(tops, topPair{r.RouteGroup, r.TotalRequests})
			}
		}
	}
	if len(tops) > 0 {
		maxN := tops[0].total
		for _, r := range tops {
			v.TopFeatures = append(v.TopFeatures, analyticsBar{
				Name:  usageAreaLabel(r.route),
				Pct:   barPct(r.total, maxN),
				Value: esi.FormatInt(r.total),
				Bar:   barSVG(barPct(r.total, maxN)),
			})
		}
	} else {
		v.UsageNote = "No human page views recorded in this window yet."
	}

	// 2. System summary (Host CPU/RAM, App RSS/Heap, Disk, DB size).
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	liveRSS := sampleProcessRSS()
	limit := debug.SetMemoryLimit(-1)
	liveHeap := int64(ms.HeapInuse)

	if m := app.memoryBreakdown(); m != nil {
		view := *m
		view.Age = ageText(time.Now(), m.At)
		v.Memory = &view
	}

	b.queries++
	latest, hostErr := app.queries.StatsHostLatest(ctx)
	hasHost := hostErr == nil
	if hostErr != nil && !errors.Is(hostErr, pgx.ErrNoRows) {
		logging.Errorf("admin overview: host latest: %v", hostErr)
	}

	dbSize, _ := b.inventoryDB()

	cpuVal, cpuSub := "-", "no host samples yet"
	memVal, memSub := humanBytes(liveRSS), fmt.Sprintf("Go heap %s / %s", humanBytes(liveHeap), humanBytes(limit))
	if hasHost {
		rss := latest.AppRssBytes
		if liveRSS > 0 {
			rss = liveRSS
		}
		cpuVal = fmt.Sprintf("%.1f%%", latest.CpuPct)
		cpuSub = fmt.Sprintf("app %.1f%% · load %.2f · %d cores", latest.AppCpuPct, latest.Load1, runtime.NumCPU())
		memVal = pctText(latest.MemUsedBytes, latest.MemTotalBytes)
		memSub = fmt.Sprintf("%s / %s · app %s", humanBytes(latest.MemUsedBytes), humanBytes(latest.MemTotalBytes), humanBytes(rss))
		v.SystemMetrics = []overviewMetric{
			{"Host CPU", fmt.Sprintf("%.1f%%", latest.CpuPct), fmt.Sprintf("EveSynapse %.1f%% · load %.2f", latest.AppCpuPct, latest.Load1)},
			{"Host RAM", pctText(latest.MemUsedBytes, latest.MemTotalBytes), fmt.Sprintf("%s of %s", humanBytes(latest.MemUsedBytes), humanBytes(latest.MemTotalBytes))},
			{"App RSS", humanBytes(rss), fmt.Sprintf("Go heap %s of %s", humanBytes(liveHeap), humanBytes(limit))},
			{"Disk & DB", pctText(latest.DiskUsedBytes, latest.DiskTotalBytes), fmt.Sprintf("disk %s · DB %s", humanBytes(latest.DiskUsedBytes), humanBytes(dbSize))},
		}
	} else {
		v.SystemMetrics = []overviewMetric{
			{"App RSS", humanBytes(liveRSS), fmt.Sprintf("Go heap %s of %s", humanBytes(liveHeap), humanBytes(limit))},
			{"Database", humanBytes(dbSize), "stored table total"},
			{"Uptime", uptimeText(app.startedAt), fmt.Sprintf("%d goroutines", runtime.NumGoroutine())},
		}
		v.SystemNote = "Host CPU, RAM, disk, and network series appear once the worker logs its first minute sample."
	}

	// 3. ESI & Worker summary (5m ESI strip, cycle duration + phase bar, freshness count, swarm).
	b.queries++
	esi5m, _ := app.queries.StatsESITotalsWindow(ctx, db.StatsESITotalsWindowParams{FromTs: b.to.Add(-5 * time.Minute), ToTs: b.to})
	esiOK5m := max(int64(0), esi5m.Calls-esi5m.Errors)

	sum := b.cycleSummary()
	cycleVal, cycleSub := "-", "no cycles yet"
	if sum.count > 0 {
		cycleVal = msText(sum.avgMs)
		cycleSub = fmt.Sprintf("p95 %s · %s cycles", msText(sum.p95Ms), esi.FormatInt(sum.count))
	}
	tmpOps := &analyticsView{}
	b.cycleSection(tmpOps, sum)
	b.freshness(tmpOps)
	b.swarmPanel(tmpOps)
	tmpOps.finishBars()
	v.PhaseBar = tmpOps.PhaseBar
	v.PhaseSegs = tmpOps.PhaseSegs
	v.CycleSummary = tmpOps.CycleSummary

	var freshOK, freshWarn, freshBad int
	for _, f := range tmpOps.Fresh {
		switch f.Class {
		case "an-ok":
			freshOK++
		case "an-warn-t":
			freshWarn++
		default:
			freshBad++
		}
	}
	freshVal := fmt.Sprintf("%d / %d fresh", freshOK, len(tmpOps.Fresh))
	freshSub := "all feeds on schedule"
	if freshBad > 0 || freshWarn > 0 {
		freshSub = fmt.Sprintf("%d aging · %d stale or empty", freshWarn, freshBad)
	}

	v.ESIMetrics = []overviewMetric{
		{"ESI (last 5m)", esi.FormatInt(esiOK5m) + " OK", fmt.Sprintf("%s failed", esi.FormatInt(esi5m.Errors))},
		{"Worker cycle", cycleVal, cycleSub},
		{"Data freshness", freshVal, freshSub},
		{"Swarm peers", esi.FormatInt(int64(len(tmpOps.SwarmPeers))), "active shared-cache peers"},
	}

	// 4. Accounts & Access summary.
	anonText := "On"
	anonSub := "stored book open to public"
	if anonOff {
		anonText = "Off"
		anonSub = "signed-in visitors only"
	}
	v.AccountMetrics = []overviewMetric{
		{"Accounts", esi.FormatInt(totals.Accounts), fmt.Sprintf("%s active 24h · %s in 7d", esi.FormatInt(active24h), esi.FormatInt(active7d))},
		{"Characters", esi.FormatInt(totals.Characters), fmt.Sprintf("%s not syncing", esi.FormatInt(totals.Parked))},
		{"Anonymous market", anonText, anonSub},
	}
	tmpGrowth := &analyticsView{}
	b.growth(tmpGrowth)
	v.GrowthChart = tmpGrowth.GrowthChart
	v.GrowthNote = tmpGrowth.GrowthNote

	// 5. Notices summary (capped at 3 recent rows to keep card height balanced).
	v.NoticeLiveMax = noticeLiveMax
	b.queries++
	if nrows, err := app.queries.ListRecentGlobalNotices(ctx, 20); err == nil {
		nowUTC := b.now.UTC()
		for _, row := range nrows {
			label, _ := noticeSeverityLabel(row.Severity)
			state := "Live"
			live := false
			switch {
			case row.RetiredAt.Valid:
				state = "Retired"
			case !row.EndsAt.After(nowUTC):
				state = "Ended"
			case row.StartsAt.After(nowUTC):
				state = "Scheduled"
			default:
				live = true
				v.NoticeLiveCount++
			}
			if len(v.RecentNotices) < 3 {
				v.RecentNotices = append(v.RecentNotices, overviewNoticeRow{
					Title:    row.Title,
					Severity: row.Severity,
					Label:    label,
					State:    state,
					Live:     live,
					When:     row.CreatedAt.UTC().Format("Jan 2, 15:04") + " UTC",
				})
			}
		}
	}

	// 6. Health & Shield triage checklist (100% read-only).
	errStatus, errClass := "OK", "an-ok"
	if humanTotal > 0 {
		errRate := float64(humanErrs) * 100 / float64(humanTotal)
		if errRate >= 5 {
			errStatus, errClass = "Alert", "an-bad-t"
		} else if errRate >= 1 {
			errStatus, errClass = "Watch", "an-warn-t"
		}
	}
	heapStatus, heapClass := "OK", "an-ok"
	if limit > 0 {
		heapPct := float64(liveHeap) * 100 / float64(limit)
		if heapPct >= 85 {
			heapStatus, heapClass = "Alert", "an-bad-t"
		} else if heapPct >= 70 {
			heapStatus, heapClass = "Watch", "an-warn-t"
		}
	}
	diskVal, diskStatus, diskClass := "waiting for sample", "Watch", "an-warn-t"
	if hasHost && latest.DiskTotalBytes > 0 {
		freeDisk := max(int64(0), latest.DiskTotalBytes-latest.DiskUsedBytes)
		diskPctF := float64(latest.DiskUsedBytes) * 100 / float64(latest.DiskTotalBytes)
		diskVal = fmt.Sprintf("%s used (%s free)", pctText(latest.DiskUsedBytes, latest.DiskTotalBytes), humanBytes(freeDisk))
		diskStatus, diskClass = "OK", "an-ok"
		if diskPctF >= 90 {
			diskStatus, diskClass = "Alert", "an-bad-t"
		} else if diskPctF >= 80 {
			diskStatus, diskClass = "Watch", "an-warn-t"
		}
	}
	esiStatus, esiClass := "OK", "an-ok"
	if esi5m.Calls > 0 {
		failPct := float64(esi5m.Errors) * 100 / float64(esi5m.Calls)
		if failPct >= 10 {
			esiStatus, esiClass = "Alert", "an-bad-t"
		} else if failPct >= 3 {
			esiStatus, esiClass = "Watch", "an-warn-t"
		}
	}
	shieldName := "Built-in bot guard"
	if app.cfg.ranviaKey != "" {
		shieldName = "Ranvia active"
	}
	shieldVal := fmt.Sprintf("%s · %s blocked", shieldName, esi.FormatInt(botViews))
	verText := appVersion
	if verText == "" {
		verText = "dev"
	}
	dbVal, dbStatus, dbClass := "unavailable", "Watch", "an-warn-t"
	b.queries += 3
	if dbh := app.sampleDBHealth(ctx); dbh.OK {
		dbVal = fmt.Sprintf("%.1f%% cache hit · %d active · %d lock waits", dbh.CacheHitPct, dbh.ActiveQueries, dbh.WaitingLocks)
		dbStatus, dbClass = "OK", "an-ok"
		if dbh.WaitingLocks > 0 || dbh.IdleInTx >= 5 || dbh.CacheHitPct < 85 {
			dbStatus, dbClass = "Alert", "an-bad-t"
		} else if dbh.IdleInTx > 0 || dbh.CacheHitPct < 92 {
			dbStatus, dbClass = "Watch", "an-warn-t"
		}
	}
	v.HealthChecks = []overviewHealthRow{
		{"Real user error rate", fmt.Sprintf("%s (%s errors)", pctText(humanErrs, humanTotal), esi.FormatInt(humanErrs)), errStatus, errClass, "/admin/usage/?range=" + b.rng.Key},
		{"Go heap vs limit", fmt.Sprintf("%s of %s (%s)", humanBytes(liveHeap), humanBytes(limit), pctText(liveHeap, limit)), heapStatus, heapClass, "/admin/system/?range=" + b.rng.Key},
		{"Disk headroom", diskVal, diskStatus, diskClass, "/admin/system/?range=" + b.rng.Key},
		{"Postgres health", dbVal, dbStatus, dbClass, "/admin/system/?range=" + b.rng.Key},
		{"ESI failures (5m)", fmt.Sprintf("%s failed of %s (%s)", esi.FormatInt(esi5m.Errors), esi.FormatInt(esi5m.Calls), pctText(esi5m.Errors, esi5m.Calls)), esiStatus, esiClass, "/admin/esi/?range=" + b.rng.Key},
		{"Scraper shield & build", fmt.Sprintf("%s · %s", shieldVal, verText), "OK", "an-ok", "/admin/usage/?range=" + b.rng.Key},
	}

	// Top 6 executive KPIs (one per domain).
	v.KPIs = []analyticsKPI{
		{
			Label: "Human views · " + b.rng.Word,
			Value: esi.FormatInt(humanTotal),
			Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s signed · %s public", esi.FormatInt(signedViews), esi.FormatInt(publicViews)))),
		},
		{
			Label: "Active accounts",
			Value: esi.FormatInt(active24h) + " / 24h",
			Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s in 7d · %s total", esi.FormatInt(active7d), esi.FormatInt(totals.Accounts)))),
		},
		{
			Label: "Host CPU",
			Value: cpuVal,
			Sub:   template.HTML(template.HTMLEscapeString(cpuSub)),
		},
		{
			Label: "Host Memory",
			Value: memVal,
			Sub:   template.HTML(template.HTMLEscapeString(memSub)),
		},
		{
			Label: "Worker cycle",
			Value: cycleVal,
			Sub:   template.HTML(template.HTMLEscapeString(cycleSub)),
		},
		{
			Label: "ESI calls · 5m",
			Value: esi.FormatInt(esi5m.Calls),
			Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s OK · %s failed", esi.FormatInt(esiOK5m), esi.FormatInt(esi5m.Errors)))),
		},
	}

	v.Cost = fmt.Sprintf("Overview: %d queries, %d ms to build.", b.queries, time.Since(b.started).Milliseconds())
	return v
}
