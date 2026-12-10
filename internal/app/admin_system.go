package app

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"runtime"
	"runtime/debug"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// The Admin System tab (/admin/system/): host and process
// monitoring alongside EveSynapse's app-specific memory makeup, DB
// inventory, DB pool, and Go runtime diagnostics. Host and app resource
// series are plotted together on the same charts so EveSynapse's share
// of CPU and memory reads directly against the host.
// ---------------------------------------------------------------------------

type systemFactRow struct {
	Label  string
	Value  string
	Detail string
	Swatch string // optional color swatch class matching the segmented bar
}

type dbBloatRow struct {
	Table      string
	LiveRows   string
	DeadRows   string
	DeadPct    string
	LastVacuum string
}

type dbHealthSnapshot struct {
	OK            bool
	CacheHitPct   float64
	ActiveQueries int64
	IdleInTx      int64
	WaitingLocks  int64
	Deadlocks     int64
	TempBytes     int64
	TopBloat      []dbBloatRow
}

func (app *Application) sampleDBHealth(ctx context.Context) dbHealthSnapshot {
	var out dbHealthSnapshot
	if app.pool == nil {
		return out
	}
	var blksHit, blksRead int64
	err := app.pool.QueryRow(ctx, `
		SELECT COALESCE(blks_hit, 0), COALESCE(blks_read, 0), COALESCE(deadlocks, 0), COALESCE(temp_bytes, 0)
		FROM pg_stat_database
		WHERE datname = current_database()`).Scan(&blksHit, &blksRead, &out.Deadlocks, &out.TempBytes)
	if err != nil {
		return out
	}
	if blksHit+blksRead > 0 {
		out.CacheHitPct = float64(blksHit) * 100 / float64(blksHit+blksRead)
	} else {
		out.CacheHitPct = 100
	}
	_ = app.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE state = 'active' AND pid <> pg_backend_pid()),
			COUNT(*) FILTER (WHERE state = 'idle in transaction'),
			COUNT(*) FILTER (WHERE wait_event_type = 'Lock')
		FROM pg_stat_activity
		WHERE datname = current_database()`).Scan(&out.ActiveQueries, &out.IdleInTx, &out.WaitingLocks)

	// Live rows come from pg_class.reltuples, the planner's count as of
	// the last vacuum or analyze. n_live_tup is a running counter that
	// starts over whenever the server loses its statistics (an unclean
	// restart), and then read 213k rows for a 23.8M-row table, a dead
	// share of 60% where the real one was near 1%; it stands in only
	// for a table never vacuumed or analyzed (reltuples -1).
	rows, qerr := app.pool.Query(ctx, `
		SELECT s.relname,
			COALESCE(NULLIF(GREATEST(c.reltuples, 0), 0)::bigint, s.n_live_tup, 0),
			COALESCE(s.n_dead_tup, 0), GREATEST(s.last_vacuum, s.last_autovacuum)
		FROM pg_stat_user_tables s
		JOIN pg_class c ON c.oid = s.relid
		WHERE s.n_dead_tup > 0
		ORDER BY s.n_dead_tup DESC
		LIMIT 8`)
	if qerr == nil {
		defer rows.Close()
		now := time.Now()
		for rows.Next() {
			var name string
			var live, dead int64
			var lastVac *time.Time
			if rows.Scan(&name, &live, &dead, &lastVac) != nil {
				continue
			}
			vacText := "never"
			if lastVac != nil && !lastVac.IsZero() {
				vacText = ageText(now, *lastVac)
			}
			out.TopBloat = append(out.TopBloat, dbBloatRow{
				Table:      name,
				LiveRows:   esi.FormatInt(live),
				DeadRows:   esi.FormatInt(dead),
				DeadPct:    pctText(dead, live+dead),
				LastVacuum: vacText,
			})
		}
	}
	out.OK = true
	return out
}

type adminSystemView struct {
	Range string
	Word  string
	Links []analyticsRangeLink
	Live  adminLive

	KPIs []analyticsKPI

	CPUChart     template.HTML
	CPUNote      string
	LoadChart    template.HTML
	LoadNote     string
	MemChart     template.HTML
	MemNote      string
	AppMemChart  template.HTML
	AppMemNote   string
	NetChart     template.HTML
	NetNote      string
	DiskIOChart  template.HTML
	DiskIONote   string
	HostEmptyMsg string

	HostMemBar  []adminSegPart
	HostMemRows []systemFactRow
	AppMemBar   []adminSegPart
	AppMemRows  []systemFactRow
	RuntimeRows []systemFactRow

	InvBars []analyticsBar
	InvNote string

	DBHealthRows []systemFactRow
	DBBloatRows  []dbBloatRow

	Memory *memoryView
	Cost   string
}

func humanRate(bps float64) string {
	if bps < 1000 {
		return fmt.Sprintf("%.0f B/s", bps)
	}
	return humanBytes(int64(bps+0.5)) + "/s"
}

// adminTimeTicks labels a chart's left, middle and right time ticks. The
// first carries its date, a later one its date when the day changes (an
// hourly range dates every one), and the last says UTC, the zone every
// admin time is in.
func adminTimeTicks(left, mid, right time.Time, hourly bool) [3]string {
	ts := [3]time.Time{left.UTC(), mid.UTC(), right.UTC()}
	var out [3]string
	for i, t := range ts {
		if hourly || i == 0 || t.YearDay() != ts[i-1].YearDay() || t.Year() != ts[i-1].Year() {
			out[i] = t.Format("Jan 2 15:04")
		} else {
			out[i] = t.Format("15:04")
		}
	}
	out[2] += " UTC"
	return out
}

func adminTipDate(ts time.Time) string {
	return ts.UTC().Format("Jan 2, 15:04 UTC")
}

func (app *Application) handleAdminSystem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rev, done := app.adminLivePoll(w, r)
	if done {
		return
	}
	data := app.page(ctx)
	data.AdminSystem = app.buildAdminSystem(ctx, r.URL.Query().Get("range"))
	data.AdminSystem.Live = newAdminLive("/admin/system/", data.AdminSystem.Range, rev)
	if isAdminLivePoll(r) {
		w.Header().Set("Cache-Control", "no-store")
		app.renderFragment(w, "admin_system.html", "admin-system-live", data)
		return
	}
	data.SectionTabs = adminTabs("system")
	data.SectionSubTabs = adminRangeTabs("/admin/system/", data.AdminSystem.Links)
	app.render(ctx, w, http.StatusOK, "admin_system.html", data)
}

func (app *Application) buildAdminSystem(ctx context.Context, rangeKey string) *adminSystemView {
	b := app.newAnalyticsBuild(ctx, rangeKey, analyticsTotals{})
	v := &adminSystemView{
		Range: b.rng.Key,
		Word:  b.rng.Word,
	}
	for _, r := range analyticsRanges {
		v.Links = append(v.Links, analyticsRangeLink{Key: r.Key, Label: r.Label, Active: r.Key == b.rng.Key})
	}

	// Capture live Go runtime & OS RSS snapshot once so every process
	// memory figure on the page agrees.
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	liveRSS := sampleProcessRSS()
	limit := debug.SetMemoryLimit(-1)
	liveHeap := int64(ms.HeapInuse)
	liveAlloc := int64(ms.HeapAlloc)
	liveStack := int64(ms.StackInuse)
	liveSys := int64(ms.Sys)

	if m := app.memoryBreakdown(); m != nil {
		view := *m
		view.Age = ageText(time.Now(), m.At)
		v.Memory = &view
	}

	b.queries++
	latest, err := app.queries.StatsHostLatest(ctx)
	hasLatest := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("admin system: host latest: %v", err)
	}

	type hpt struct {
		ts                time.Time
		load, loadMax     float64
		cpu, cpuMax       float64
		appCPU            float64
		mem, memMax       int64
		memTotal          int64
		appRSS, heapInuse float64
		netRx, netTx      float64
		diskRd, diskWr    float64
	}
	var pts []hpt
	if hasLatest {
		b.queries++
		if b.rng.Hourly {
			if rs, serr := app.queries.StatsHostSeriesHours(ctx, db.StatsHostSeriesHoursParams{FromTs: b.from, ToTs: b.to}); serr == nil {
				for _, r := range rs {
					pts = append(pts, hpt{
						ts:   r.Bucket,
						load: r.Load1, loadMax: r.Load1Max,
						cpu: r.CpuPct, cpuMax: r.CpuPctMax, appCPU: r.AppCpuPct,
						mem: int64(r.MemUsedBytes), memMax: r.MemUsedMax, memTotal: r.MemTotalBytes,
						appRSS: r.AppRssBytes, heapInuse: r.HeapInuseBytes,
						netRx: r.NetRxBps, netTx: r.NetTxBps,
						diskRd: r.DiskReadBps, diskWr: r.DiskWriteBps,
					})
				}
			}
		} else {
			if rs, serr := app.queries.StatsHostSeries(ctx, db.StatsHostSeriesParams{FromTs: b.from, ToTs: b.to, StepSeconds: float64(b.rng.Step)}); serr == nil {
				for _, r := range rs {
					pts = append(pts, hpt{
						ts:   r.Bucket,
						load: r.Load1, loadMax: r.Load1Max,
						cpu: r.CpuPct, cpuMax: r.CpuPctMax, appCPU: r.AppCpuPct,
						mem: int64(r.MemUsedBytes), memMax: r.MemUsedMax, memTotal: r.MemTotalBytes,
						appRSS: r.AppRssBytes, heapInuse: r.HeapInuseBytes,
						netRx: r.NetRxBps, netTx: r.NetTxBps,
						diskRd: r.DiskReadBps, diskWr: r.DiskWriteBps,
					})
				}
			}
		}
	}

	if hasLatest {
		peakCPU := latest.CpuPct
		peakAppCPU := latest.AppCpuPct
		peakLoad := latest.Load1
		peakMem := latest.MemUsedBytes
		peakRSS := latest.AppRssBytes
		var maxNet, maxDisk float64

		cpus := make([]float64, len(pts))
		appCPUs := make([]float64, len(pts))
		loads := make([]float64, len(pts))
		mems := make([]float64, len(pts))
		rsses := make([]float64, len(pts))
		heaps := make([]float64, len(pts))
		netRxs := make([]float64, len(pts))
		netTxs := make([]float64, len(pts))
		diskRds := make([]float64, len(pts))
		diskWrs := make([]float64, len(pts))
		buckets := make([]string, len(pts))
		dates := make([]string, len(pts))

		for i, p := range pts {
			buckets[i] = p.ts.UTC().Format(time.RFC3339)
			dates[i] = adminTipDate(p.ts)
			cpus[i] = p.cpu
			appCPUs[i] = p.appCPU
			if p.cpuMax > peakCPU {
				peakCPU = p.cpuMax
			}
			if p.cpu > peakCPU {
				peakCPU = p.cpu
			}
			if p.appCPU > peakAppCPU {
				peakAppCPU = p.appCPU
			}
			loads[i] = p.load
			if p.loadMax > peakLoad {
				peakLoad = p.loadMax
			}
			if p.load > peakLoad {
				peakLoad = p.load
			}
			mems[i] = float64(p.mem)
			if p.memMax > peakMem {
				peakMem = p.memMax
			}
			rsses[i] = p.appRSS
			heaps[i] = p.heapInuse
			if int64(p.appRSS) > peakRSS {
				peakRSS = int64(p.appRSS)
			}
			netRxs[i] = p.netRx
			netTxs[i] = p.netTx
			if p.netRx > maxNet {
				maxNet = p.netRx
			}
			if p.netTx > maxNet {
				maxNet = p.netTx
			}
			diskRds[i] = p.diskRd
			diskWrs[i] = p.diskWr
			if p.diskRd > maxDisk {
				maxDisk = p.diskRd
			}
			if p.diskWr > maxDisk {
				maxDisk = p.diskWr
			}
		}
		if liveRSS > peakRSS {
			peakRSS = liveRSS
		}
		if latest.NetRxBps > maxNet {
			maxNet = latest.NetRxBps
		}
		if latest.NetTxBps > maxNet {
			maxNet = latest.NetTxBps
		}
		if latest.DiskReadBps > maxDisk {
			maxDisk = latest.DiskReadBps
		}
		if latest.DiskWriteBps > maxDisk {
			maxDisk = latest.DiskWriteBps
		}

		// Top host KPIs.
		memPct := pctText(latest.MemUsedBytes, latest.MemTotalBytes)
		diskPct := pctText(latest.DiskUsedBytes, latest.DiskTotalBytes)
		rssShown := latest.AppRssBytes
		if liveRSS > 0 {
			rssShown = liveRSS
		}
		v.KPIs = append(v.KPIs,
			analyticsKPI{
				Label: "Host CPU",
				Value: fmt.Sprintf("%.1f%%", latest.CpuPct),
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("app %.1f%% · peak %.1f%% · %d cores", latest.AppCpuPct, peakCPU, runtime.NumCPU()))),
			},
			analyticsKPI{
				Label: "Host Memory",
				Value: memPct,
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s of %s · app %s", humanBytes(latest.MemUsedBytes), humanBytes(latest.MemTotalBytes), humanBytes(rssShown)))),
			},
			analyticsKPI{
				Label: "App Memory (RSS)",
				Value: humanBytes(rssShown),
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("Go heap %s of %s limit", humanBytes(liveHeap), humanBytes(limit)))),
			},
			analyticsKPI{
				Label: "Disk",
				Value: diskPct,
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s of %s · R %s / W %s", humanBytes(latest.DiskUsedBytes), humanBytes(latest.DiskTotalBytes), humanRate(latest.DiskReadBps), humanRate(latest.DiskWriteBps)))),
			},
			analyticsKPI{
				Label: "Network",
				Value: humanRate(latest.NetRxBps + latest.NetTxBps),
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("RX %s · TX %s", humanRate(latest.NetRxBps), humanRate(latest.NetTxBps)))),
			},
			analyticsKPI{
				Label: "Load & Uptime",
				Value: fmt.Sprintf("%.2f", latest.Load1),
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("5m %.2f · 15m %.2f · up %s", latest.Load5, latest.Load15, uptimeText(app.startedAt)))),
			},
		)

		if len(pts) > 0 {
			xTicks := adminTimeTicks(pts[0].ts, pts[len(pts)/2].ts, pts[len(pts)-1].ts, b.rng.Hourly)
			pctFmt := func(v float64) string { return fmt.Sprintf("%.1f%%", v) }
			byteFmt := func(v float64) string { return humanBytes(int64(v + 0.5)) }
			loadFmt := func(v float64) string { return fmt.Sprintf("%.2f", v) }

			// 1. CPU: Host CPU % vs EveSynapse App CPU % on the same chart.
			cpuRef := 80.0
			v.CPUChart = multiAreaChartSVG(
				[]adminChartSeries{
					{Label: "Host CPU", LineClass: "an-line-a", SwatchClass: "an-sw-a", Values: cpus, Format: pctFmt, Fill: true},
					{Label: "EveSynapse CPU", LineClass: "an-line-b", SwatchClass: "an-sw-b", Values: appCPUs, Format: pctFmt, Fill: true},
				},
				100, 560, 155, &cpuRef, "80%",
				func(v float64) string { return fmt.Sprintf("%.0f%%", v) },
				buckets, dates, xTicks, fmt.Sprintf("%d logical cores", runtime.NumCPU()),
			)
			v.CPUNote = fmt.Sprintf("Now: host %.1f%%, EveSynapse %.1f%% · peak host %.1f%%, app %.1f%% in %s.",
				latest.CpuPct, latest.AppCpuPct, peakCPU, peakAppCPU, b.rng.Word)

			// 2. Load average against core count.
			capLoad := float64(runtime.NumCPU())
			loadMax := capLoad * 1.15
			if peakLoad*1.15 > loadMax {
				loadMax = peakLoad * 1.15
			}
			v.LoadChart = multiAreaChartSVG(
				[]adminChartSeries{
					{Label: "Load 1m", LineClass: "an-line-b", SwatchClass: "an-sw-b", Values: loads, Format: loadFmt, Fill: true},
				},
				loadMax, 560, 155, &capLoad, fmt.Sprintf("%d cores", runtime.NumCPU()),
				loadFmt, buckets, dates, xTicks, "1-minute run queue",
			)
			v.LoadNote = fmt.Sprintf("Now %.2f / %.2f / %.2f (1m / 5m / 15m) · peak %.2f in %s.", latest.Load1, latest.Load5, latest.Load15, peakLoad, b.rng.Word)

			// 3. Host RAM vs EveSynapse Process RSS on the same chart.
			if latest.MemTotalBytes > 0 {
				v.MemChart = multiAreaChartSVG(
					[]adminChartSeries{
						{Label: "Host RAM used", LineClass: "an-line-a", SwatchClass: "an-sw-a", Values: mems, Format: byteFmt, Fill: true},
						{Label: "EveSynapse RSS", LineClass: "an-line-b", SwatchClass: "an-sw-b", Values: rsses, Format: byteFmt, Fill: true},
					},
					float64(latest.MemTotalBytes), 560, 155, nil, "",
					byteFmt, buckets, dates, xTicks, "of "+humanBytes(latest.MemTotalBytes)+" host RAM",
				)
				v.MemNote = fmt.Sprintf("Host RAM used (excluding reclaimable cache) %s of %s (peak %s) · EveSynapse RSS %s (%s of host).",
					humanBytes(latest.MemUsedBytes), humanBytes(latest.MemTotalBytes), humanBytes(peakMem),
					humanBytes(rssShown), pctText(rssShown, latest.MemTotalBytes))
			}

			// 4. EveSynapse Process RSS vs Go Heap in use against GOMEMLIMIT.
			appCap := float64(max(limit, peakRSS)) * 1.15
			if appCap > 0 {
				refLim := float64(limit)
				v.AppMemChart = multiAreaChartSVG(
					[]adminChartSeries{
						{Label: "Process RSS", LineClass: "an-line-a", SwatchClass: "an-sw-a", Values: rsses, Format: byteFmt, Fill: true},
						{Label: "Go Heap in use", LineClass: "an-line-c", SwatchClass: "an-sw-c", Values: heaps, Format: byteFmt, Fill: true},
					},
					appCap, 560, 155, &refLim, "GOMEMLIMIT "+humanBytes(limit),
					byteFmt, buckets, dates, xTicks, "process vs Go heap",
				)
				v.AppMemNote = fmt.Sprintf("Process RSS %s (peak %s) · Go heap in use %s of %s soft limit.",
					humanBytes(rssShown), humanBytes(peakRSS), humanBytes(liveHeap), humanBytes(limit))
			}

			// 5. Network throughput: RX vs TX.
			netCap := max(maxNet*1.18, 1024)
			v.NetChart = multiAreaChartSVG(
				[]adminChartSeries{
					{Label: "RX (in)", LineClass: "an-line-a", SwatchClass: "an-sw-a", Values: netRxs, Format: humanRate, Fill: true},
					{Label: "TX (out)", LineClass: "an-line-c", SwatchClass: "an-sw-c", Values: netTxs, Format: humanRate, Fill: true},
				},
				netCap, 560, 145, nil, "",
				humanRate, buckets, dates, xTicks, "non-loopback interfaces",
			)
			v.NetNote = fmt.Sprintf("Now RX %s · TX %s.", humanRate(latest.NetRxBps), humanRate(latest.NetTxBps))

			// 6. Disk I/O: Read vs Write.
			diskCap := max(maxDisk*1.18, 1024)
			v.DiskIOChart = multiAreaChartSVG(
				[]adminChartSeries{
					{Label: "Read", LineClass: "an-line-a", SwatchClass: "an-sw-a", Values: diskRds, Format: humanRate, Fill: true},
					{Label: "Write", LineClass: "an-line-b", SwatchClass: "an-sw-b", Values: diskWrs, Format: humanRate, Fill: true},
				},
				diskCap, 560, 145, nil, "",
				humanRate, buckets, dates, xTicks, "whole block devices",
			)
			v.DiskIONote = fmt.Sprintf("Now read %s · write %s.", humanRate(latest.DiskReadBps), humanRate(latest.DiskWriteBps))
		}

		// Color-coded Host RAM bar + matching keyed table.
		used := max(int64(0), latest.MemUsedBytes)
		cache := max(int64(0), latest.MemCacheBytes)
		free := max(int64(0), latest.MemTotalBytes-used-cache)
		avail := max(int64(0), latest.MemTotalBytes-used)
		v.HostMemBar = buildSegParts(latest.MemTotalBytes, []struct {
			label, detail, swatch string
			n                     int64
		}{
			{"Active used", "MemTotal - MemAvailable", "an-sw-a", used},
			{"Page cache & buffers", "Reclaimable OS and Postgres cache", "an-sw-cache", cache},
			{"Free", "Unallocated RAM", "an-sw-free", free},
		})
		v.HostMemRows = []systemFactRow{
			{"Used (active)", humanBytes(used), memPct + " of total (MemTotal - MemAvailable)", "an-sw-a"},
			{"Page cache & buffers", humanBytes(cache), "reclaimable OS cache (Postgres pages, filesystem)", "an-sw-cache"},
			{"Free (unallocated)", humanBytes(free), pctText(free, latest.MemTotalBytes) + " completely unallocated", "an-sw-free"},
			{"Available", humanBytes(avail), pctText(avail, latest.MemTotalBytes) + " immediately free or reclaimable", ""},
			{"Total RAM", humanBytes(latest.MemTotalBytes), "from /proc/meminfo", ""},
		}
		if latest.SwapTotalBytes > 0 {
			v.HostMemRows = append(v.HostMemRows, systemFactRow{
				"Swap", humanBytes(latest.SwapUsedBytes) + " / " + humanBytes(latest.SwapTotalBytes),
				pctText(latest.SwapUsedBytes, latest.SwapTotalBytes) + " used", "an-sw-b",
			})
		}
	} else {
		v.HostEmptyMsg = "No host samples yet. The worker records /proc CPU, memory, disk, and network telemetry once a minute."
		v.KPIs = append(v.KPIs,
			analyticsKPI{
				Label: "App Memory (RSS)",
				Value: humanBytes(liveRSS),
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("Go heap %s of %s limit", humanBytes(liveHeap), humanBytes(limit)))),
			},
			analyticsKPI{
				Label: "Uptime",
				Value: uptimeText(app.startedAt),
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%d goroutines · %d cores", runtime.NumGoroutine(), runtime.NumCPU()))),
			},
		)
	}

	// Color-coded App Process & Go Runtime bar + matching keyed table.
	heapSlack := max(int64(0), liveHeap-liveAlloc)
	nonGoRSS := max(int64(0), liveRSS-liveHeap-liveStack)
	appBarTotal := max(liveRSS, liveHeap+liveStack)
	v.AppMemBar = buildSegParts(appBarTotal, []struct {
		label, detail, swatch string
		n                     int64
	}{
		{"Go live objects", "Reachable heap allocations (HeapAlloc)", "an-sw-c", liveAlloc},
		{"Go heap span slack", "Held in Go heap spans awaiting reuse or GC", "an-sw-a", heapSlack},
		{"Go stacks", "Goroutine stack spans (StackInuse)", "an-sw-b", liveStack},
		{"Runtime / OS overhead", "Executable text, C/runtime metadata, and OS mappings in RSS", "an-sw-cache", nonGoRSS},
	})
	v.AppMemRows = []systemFactRow{
		{"Go live objects", humanBytes(liveAlloc), "reachable heap allocations (HeapAlloc)", "an-sw-c"},
		{"Go heap span slack", humanBytes(heapSlack), "unused space inside Go HeapInuse spans", "an-sw-a"},
		{"Go stacks", humanBytes(liveStack), "goroutine stack spans (StackInuse)", "an-sw-b"},
		{"Runtime / OS overhead", humanBytes(nonGoRSS), "binary text, runtime tables, and non-heap resident pages", "an-sw-cache"},
		{"Process RSS (OS total)", humanBytes(liveRSS), "resident pages in /proc/self/statm right now", ""},
		{"Go Heap in use", humanBytes(liveHeap), "spans in use by Go allocator (HeapInuse)", ""},
		{"Go Sys (reserved)", humanBytes(liveSys), "virtual address space obtained from OS (runtime.Sys)", ""},
		{"GOMEMLIMIT", humanBytes(limit), "soft GC ceiling (" + esi.FormatInt(int64(ms.NumGC)) + " GC cycles)", ""},
	}

	v.RuntimeRows = []systemFactRow{
		{"Goroutines", esi.FormatInt(int64(runtime.NumGoroutine())), fmt.Sprintf("%d logical CPUs", runtime.NumCPU()), ""},
		{"Uptime", uptimeText(app.startedAt), "started " + app.startedAt.UTC().Format("Jan 2, 15:04") + " UTC", ""},
		{"Go version", runtime.Version(), runtime.GOOS + "/" + runtime.GOARCH, ""},
	}
	if app.pool != nil {
		st := app.pool.Stat()
		v.RuntimeRows = append(v.RuntimeRows, systemFactRow{
			"Postgres pool",
			fmt.Sprintf("%d active / %d idle (max %d)", st.AcquiredConns(), st.IdleConns(), st.MaxConns()),
			fmt.Sprintf("%s total acquires", esi.FormatInt(st.AcquireCount())),
			"",
		})
	}

	// Data inventory (Postgres tables & sizes) lives on System alongside disk & DB pool.
	invTmp := &analyticsView{}
	b.inventory(invTmp)
	invTmp.finishBars()
	v.InvBars = invTmp.InvBars
	v.InvNote = invTmp.InvNote

	// Read-only Postgres catalog health (cache hit, active/waiting queries, dead tuples).
	b.queries += 3
	if dbh := app.sampleDBHealth(ctx); dbh.OK {
		v.DBHealthRows = []systemFactRow{
			{"Buffer cache hit ratio", fmt.Sprintf("%.1f%%", dbh.CacheHitPct), "shared buffer hits vs disk reads (pg_stat_database)", ""},
			{"Active queries", esi.FormatInt(dbh.ActiveQueries), fmt.Sprintf("%s idle in transaction · %s waiting on locks", esi.FormatInt(dbh.IdleInTx), esi.FormatInt(dbh.WaitingLocks)), ""},
			{"Deadlocks (since stats reset)", esi.FormatInt(dbh.Deadlocks), "from pg_stat_database", ""},
			{"Temp disk spill", humanBytes(dbh.TempBytes), "sort/hash temp files written since stats reset", ""},
		}
		v.DBBloatRows = dbh.TopBloat
	}

	v.Cost = fmt.Sprintf("System tab: %d queries, %d ms to build.", b.queries, time.Since(b.started).Milliseconds())
	return v
}
