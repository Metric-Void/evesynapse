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
// The Admin System tab (/admin/system/): Beszel-parity host and process
// monitoring alongside EveSynapse's app-specific memory makeup, DB pool,
// and Go runtime diagnostics. Every CPU and memory figure comes from one
// synchronized sample so numbers on the page always agree.
// ---------------------------------------------------------------------------

type systemFactRow struct {
	Label  string
	Value  string
	Detail string
}

type adminSystemView struct {
	Range     string
	Word      string
	Links     []analyticsRangeLink
	BeszelURL string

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

	HostMemRows []systemFactRow
	AppMemRows  []systemFactRow
	RuntimeRows []systemFactRow

	Memory *memoryView
	Cost   string
}

func humanRate(bps float64) string {
	if bps < 1000 {
		return fmt.Sprintf("%.0f B/s", bps)
	}
	return humanBytes(int64(bps+0.5)) + "/s"
}

func (app *Application) handleAdminSystem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := app.page(ctx)
	data.AdminSystem = app.buildAdminSystem(ctx, r.URL.Query().Get("range"))
	data.SectionTabs = adminTabs("system")
	data.SectionSubTabs = adminRangeTabs("/admin/system/", data.AdminSystem.Links)
	app.render(ctx, w, http.StatusOK, "admin_system.html", data)
}

func (app *Application) buildAdminSystem(ctx context.Context, rangeKey string) *adminSystemView {
	b := app.newAnalyticsBuild(ctx, rangeKey, analyticsTotals{})
	v := &adminSystemView{
		Range:     b.rng.Key,
		Word:      b.rng.Word,
		BeszelURL: app.cfg.beszelURL,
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
		peakLoad := latest.Load1
		peakMem := latest.MemUsedBytes
		peakRSS := latest.AppRssBytes
		var maxNet, maxDisk float64
		cpus := make([]float64, len(pts))
		loads := make([]float64, len(pts))
		mems := make([]float64, len(pts))
		rsses := make([]float64, len(pts))
		nets := make([]float64, len(pts))
		disks := make([]float64, len(pts))
		for i, p := range pts {
			cpus[i] = p.cpu
			if p.cpuMax > peakCPU {
				peakCPU = p.cpuMax
			}
			if p.cpu > peakCPU {
				peakCPU = p.cpu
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
			if int64(p.appRSS) > peakRSS {
				peakRSS = int64(p.appRSS)
			}
			nets[i] = p.netRx + p.netTx
			if nets[i] > maxNet {
				maxNet = nets[i]
			}
			disks[i] = p.diskRd + p.diskWr
			if disks[i] > maxDisk {
				maxDisk = disks[i]
			}
		}
		if liveRSS > peakRSS {
			peakRSS = liveRSS
		}
		if latest.NetRxBps+latest.NetTxBps > maxNet {
			maxNet = latest.NetRxBps + latest.NetTxBps
		}
		if latest.DiskReadBps+latest.DiskWriteBps > maxDisk {
			maxDisk = latest.DiskReadBps + latest.DiskWriteBps
		}

		// Top Beszel-parity KPIs.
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
				Sub:   template.HTML(template.HTMLEscapeString(fmt.Sprintf("%s of %s (peak %s)", humanBytes(latest.MemUsedBytes), humanBytes(latest.MemTotalBytes), humanBytes(peakMem)))),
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
			cpuRef := 80.0
			v.CPUChart = areaChartSVG(cpus, 100, "an-line-a", 560, 140, &cpuRef, "80%", "100%", fmt.Sprintf("%d cores", runtime.NumCPU()))
			v.CPUNote = fmt.Sprintf("Host CPU usage. Now %.1f%% (EveSynapse %.1f%%) · peak %.1f%% in %s.", latest.CpuPct, latest.AppCpuPct, peakCPU, b.rng.Word)

			capLoad := float64(runtime.NumCPU())
			loadMax := capLoad
			if peakLoad*1.1 > loadMax {
				loadMax = peakLoad * 1.1
			}
			v.LoadChart = areaChartSVG(loads, loadMax, "an-line-b", 560, 140, &capLoad, fmt.Sprintf("%d cores", runtime.NumCPU()), fmt.Sprintf("%.1f", loadMax), "load average 1m")
			v.LoadNote = fmt.Sprintf("Load average. Now %.2f / %.2f / %.2f · peak %.2f in %s.", latest.Load1, latest.Load5, latest.Load15, peakLoad, b.rng.Word)

			if latest.MemTotalBytes > 0 {
				v.MemChart = areaChartSVG(mems, float64(latest.MemTotalBytes), "an-line-a", 560, 140, nil, "", humanBytes(latest.MemTotalBytes), "host RAM")
				v.MemNote = fmt.Sprintf("Host RAM used (excluding reclaimable cache). Now %s of %s · peak %s.",
					humanBytes(latest.MemUsedBytes), humanBytes(latest.MemTotalBytes), humanBytes(peakMem))
			}

			appCap := float64(max(limit, peakRSS)) * 1.05
			if appCap > 0 {
				refLim := float64(limit)
				v.AppMemChart = areaChartSVG(rsses, appCap, "an-line-b", 560, 140, &refLim, "GOMEMLIMIT", humanBytes(int64(appCap)), "app RSS")
				v.AppMemNote = fmt.Sprintf("EveSynapse process RSS. Now %s · peak %s · Go heap %s of %s limit.",
					humanBytes(rssShown), humanBytes(peakRSS), humanBytes(liveHeap), humanBytes(limit))
			}

			netCap := max(maxNet*1.15, 1024)
			v.NetChart = areaChartSVG(nets, netCap, "an-line-a", 560, 130, nil, "", humanRate(netCap), "RX + TX")
			v.NetNote = fmt.Sprintf("Network throughput (excluding loopback). Now RX %s · TX %s.", humanRate(latest.NetRxBps), humanRate(latest.NetTxBps))

			diskCap := max(maxDisk*1.15, 1024)
			v.DiskIOChart = areaChartSVG(disks, diskCap, "an-line-b", 560, 130, nil, "", humanRate(diskCap), "read + write")
			v.DiskIONote = fmt.Sprintf("Disk I/O throughput. Now read %s · write %s.", humanRate(latest.DiskReadBps), humanRate(latest.DiskWriteBps))
		}

		avail := max(int64(0), latest.MemTotalBytes-latest.MemUsedBytes)
		v.HostMemRows = []systemFactRow{
			{"Used (active)", humanBytes(latest.MemUsedBytes), memPct + " of total (MemTotal - MemAvailable)"},
			{"Page cache & buffers", humanBytes(latest.MemCacheBytes), "reclaimable OS cache (Postgres pages, filesystem)"},
			{"Available", humanBytes(avail), pctText(avail, latest.MemTotalBytes) + " immediately free or reclaimable"},
			{"Total RAM", humanBytes(latest.MemTotalBytes), "from /proc/meminfo"},
		}
		if latest.SwapTotalBytes > 0 {
			v.HostMemRows = append(v.HostMemRows, systemFactRow{
				"Swap", humanBytes(latest.SwapUsedBytes) + " / " + humanBytes(latest.SwapTotalBytes),
				pctText(latest.SwapUsedBytes, latest.SwapTotalBytes) + " used",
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

	v.AppMemRows = []systemFactRow{
		{"Process RSS (OS)", humanBytes(liveRSS), "resident pages in /proc/self/statm right now"},
		{"Go Heap in use", humanBytes(liveHeap), "spans in use by Go allocator (HeapInuse)"},
		{"Go Live objects", humanBytes(liveAlloc), "reachable heap allocations (HeapAlloc)"},
		{"Go Stacks", humanBytes(liveStack), "goroutine stack spans (StackInuse)"},
		{"Go Sys (reserved)", humanBytes(liveSys), "virtual address space obtained from OS (runtime.Sys)"},
		{"GOMEMLIMIT", humanBytes(limit), "soft GC ceiling (" + esi.FormatInt(int64(ms.NumGC)) + " GC cycles)"},
	}

	v.RuntimeRows = []systemFactRow{
		{"Goroutines", esi.FormatInt(int64(runtime.NumGoroutine())), fmt.Sprintf("%d logical CPUs", runtime.NumCPU())},
		{"Uptime", uptimeText(app.startedAt), "started " + app.startedAt.UTC().Format("Jan 2, 15:04") + " UTC"},
		{"Go version", runtime.Version(), runtime.GOOS + "/" + runtime.GOARCH},
	}
	if app.pool != nil {
		st := app.pool.Stat()
		v.RuntimeRows = append(v.RuntimeRows, systemFactRow{
			"Postgres pool",
			fmt.Sprintf("%d active / %d idle (max %d)", st.AcquiredConns(), st.IdleConns(), st.MaxConns()),
			fmt.Sprintf("%s total acquires", esi.FormatInt(st.AcquireCount())),
		})
	}

	v.Cost = fmt.Sprintf("System tab: %d queries, %d ms to build.", b.queries, time.Since(b.started).Milliseconds())
	return v
}
