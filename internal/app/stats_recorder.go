package app

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// The Admin analytics recorder. Everything the Analytics section
// charts is collected here, in memory, and written by the worker:
// request and event counters tick on atomically cheap map bumps
// (a short lock, no I/O, no formatting), the worker flushes them
// once a cycle into per-minute aggregate rows, and an hourly
// housekeeping pass inside the same flush snapshots the data
// inventory and rolls minute rows older than a week into hourly
// rows kept for 90 days. Nothing is written per request, and the
// Admin page reads only the stored aggregates.
//
// Two of the Activity counts tick here because no table owns
// them: sign-ins (a session's creation time is not stored) and
// contract searches. The rest are counted from their tables at
// render.
// ---------------------------------------------------------------------------

// Event kinds for stats_events_minute.
const (
	statsEventSignIn         = "signin"
	statsEventContractSearch = "contract_search"
)

// Backlog kinds for stats_backlogs: the worker's own queue
// depths, recorded once per finished cycle by the flush. The
// killmail and record depths are counted at flush time from the
// tables that own them; the history depth is counted by the
// market history pass itself (it already enumerates the due
// pairs each cycle) and noted here.
const (
	statsBacklogKillsToMerge = "kills_to_merge"
	statsBacklogHistoryDue   = "history_due"
	statsBacklogRecords      = "records_unresolved"
)

// statsDurationEdgesMs are the response-time histogram edges in
// milliseconds: bucket i counts durations over edge i-1 and at or
// under edge i; the final bucket counts everything above the last
// edge. The Analytics page estimates medians and p95s from these.
var statsDurationEdgesMs = []int64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

func statsDurationBucket(d time.Duration) int16 {
	ms := d.Milliseconds()
	for i, edge := range statsDurationEdgesMs {
		if ms <= edge {
			return int16(i)
		}
	}
	return int16(len(statsDurationEdgesMs))
}

// statsPercentileMs estimates the p-th percentile (0..100) of a
// histogram in the shared bucket layout: the upper edge of the
// bucket where the cumulative count crosses p. ok is false when
// the histogram is empty.
func statsPercentileMs(hits []int64, p float64) (float64, bool) {
	var total int64
	for _, h := range hits {
		total += h
	}
	if total == 0 {
		return 0, false
	}
	target := float64(total) * p / 100
	var cum int64
	for i, h := range hits {
		cum += h
		if float64(cum) >= target {
			if i < len(statsDurationEdgesMs) {
				return float64(statsDurationEdgesMs[i]), true
			}
			return float64(statsDurationEdgesMs[len(statsDurationEdgesMs)-1]) * 2, true
		}
	}
	return 0, false
}

type statsReqKey struct {
	minute int64 // unix minutes
	group  string
	class  int16
}

type statsDurKey struct {
	minute int64
	group  string
	bucket int16
}

type statsEventKey struct {
	minute int64
	kind   string
}

type statsUsageKey struct {
	minute   int64
	group    string
	audience string // "signed", "public", "bot", or "signin"
}

type statsUsageCount struct {
	requests int64
	errors   int64
}

const (
	usageAudienceSigned = "signed"
	usageAudiencePublic = "public"
	usageAudienceBot    = "bot"
	usageAudienceSignIn = "signin"
)

// statsRecorder is the in-memory side of the analytics pipeline.
type statsRecorder struct {
	mu     sync.Mutex
	reqs   map[statsReqKey]int64
	durs   map[statsDurKey]int64
	events map[statsEventKey]int64
	usage  map[statsUsageKey]statsUsageCount
	// backlogs holds the latest measured depth per backlog kind
	// for the kinds a worker pass counts (the market history
	// pass); the flush writes the latest value each cycle.
	backlogs map[string]int64
	// lastHousekeep is the hour the inventory snapshot and the
	// rollup last ran for; zero until the first flush.
	lastHousekeep time.Time
}

func newStatsRecorder() *statsRecorder {
	return &statsRecorder{
		reqs:     make(map[statsReqKey]int64),
		durs:     make(map[statsDurKey]int64),
		events:   make(map[statsEventKey]int64),
		usage:    make(map[statsUsageKey]statsUsageCount),
		backlogs: make(map[string]int64),
	}
}

// noteBacklog records the latest measured depth of one backlog.
func (r *statsRecorder) noteBacklog(kind string, depth int64) {
	r.mu.Lock()
	r.backlogs[kind] = depth
	r.mu.Unlock()
}

// backlogSnapshot copies the latest noted depths; kinds never
// noted are absent.
func (r *statsRecorder) backlogSnapshot() map[string]int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]int64, len(r.backlogs))
	for k, v := range r.backlogs {
		out[k] = v
	}
	return out
}

// recorder returns the application's shared recorder, created on
// first use so every Application construction (production and
// tests alike) has one.
func (app *Application) recorder() *statsRecorder {
	app.statsMu.Lock()
	defer app.statsMu.Unlock()
	if app.stats == nil {
		app.stats = newStatsRecorder()
	}
	return app.stats
}

// countRequest records one served request under its route group
// and status class, with its duration in the shared histogram.
func (r *statsRecorder) countRequest(group string, status int, d time.Duration) {
	if group == "" {
		group = "unmatched"
	}
	if status < 100 || status > 599 {
		status = 200
	}
	class := int16(status / 100)
	if class < 2 {
		class = 2
	}
	minute := time.Now().Unix() / 60
	r.mu.Lock()
	r.reqs[statsReqKey{minute, group, class}]++
	r.durs[statsDurKey{minute, group, statsDurationBucket(d)}]++
	r.mu.Unlock()
}

// tick records one site event (a sign-in, a contract search).
func (r *statsRecorder) tick(kind string) { r.tickN(kind, 1) }

// tickN adds n to one event counter (the swarm's bytes-served
// counter adds byte counts).
func (r *statsRecorder) tickN(kind string, n int64) {
	if n == 0 {
		return
	}
	minute := time.Now().Unix() / 60
	r.mu.Lock()
	r.events[statsEventKey{minute, kind}] += n
	r.mu.Unlock()
}

// NoteActivity is the module-facing event tick (module.Deps).
func (app *Application) NoteActivity(kind string) { app.recorder().tick(kind) }

// NoteActivityN is the module-facing counted tick (module.Deps).
func (app *Application) NoteActivityN(kind string, n int64) { app.recorder().tickN(kind, n) }

// drain swaps the accumulated counters out; the caller owns the
// returned maps.
func (r *statsRecorder) countUsage(group, audience string, isErr bool) {
	if audience == "" {
		return
	}
	if group == "" {
		group = "unmatched"
	}
	minute := time.Now().Unix() / 60
	r.mu.Lock()
	c := r.usage[statsUsageKey{minute, group, audience}]
	c.requests++
	if isErr {
		c.errors++
	}
	r.usage[statsUsageKey{minute, group, audience}] = c
	r.mu.Unlock()
}

// drain swaps the accumulated counters out; the caller owns the
// returned maps.
func (r *statsRecorder) drain() (map[statsReqKey]int64, map[statsDurKey]int64, map[statsEventKey]int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reqs, durs, events := r.reqs, r.durs, r.events
	r.reqs = make(map[statsReqKey]int64)
	r.durs = make(map[statsDurKey]int64)
	r.events = make(map[statsEventKey]int64)
	return reqs, durs, events
}

// drainUsage swaps the accumulated audience usage counters out.
func (r *statsRecorder) drainUsage() map[statsUsageKey]statsUsageCount {
	r.mu.Lock()
	defer r.mu.Unlock()
	u := r.usage
	r.usage = make(map[statsUsageKey]statsUsageCount)
	return u
}

// countRequestMiddleware counts every request the router serves.
// It runs after routing, so the route pattern (the route group)
// is known; the counting itself is two map bumps under a short
// lock, with no I/O and no allocation beyond the pattern string
// chi already built.
type reqUsageTagKey struct{}

// reqUsageTag is attached to each request by countRequests and
// stamped by trackActivity once the session and prefetch state are
// known, so usage classification runs without extra middleware or
// session reads.
type reqUsageTag struct {
	signedIn bool
	prefetch bool
}

func noteRequestUsageMeta(ctx context.Context, signedIn, prefetch bool) {
	if tag, ok := ctx.Value(reqUsageTagKey{}).(*reqUsageTag); ok && tag != nil {
		tag.signedIn = signedIn
		tag.prefetch = prefetch
	}
}

// isUsageNoisePath filters out static assets, background polling,
// live streams, autocomplete JSON, health checks, and admin pages so
// Usage reports how players actually use the site. A live stream
// (/intel/kills/stream, /market/stream, /market/stream/heat,
// /contracts/search/stream) or live poll (.../live) is opened by a
// page that was already counted as a view, and a stream's duration is
// how long the page stayed open, so neither belongs in page views or
// response times.
func isUsageNoisePath(group, rawPath string) bool {
	p := group
	if p == "" {
		p = rawPath
	}
	switch {
	case strings.HasPrefix(p, "/static/"),
		strings.HasPrefix(p, "/api/"),
		strings.HasSuffix(p, "/stream"),
		strings.Contains(p, "/stream/"),
		strings.HasSuffix(p, "/live"),
		strings.HasPrefix(p, "/admin/"),
		strings.HasPrefix(p, "/.well-known/"),
		strings.HasPrefix(p, "/auth/"),
		strings.HasPrefix(p, "/sitemap"),
		strings.HasSuffix(p, "/card.png"),
		strings.HasSuffix(p, ".json"),
		strings.Contains(p, "-fragment"),
		strings.Contains(p, "/suggest"):
		return true
	}
	switch p {
	case "/admin", "/favicon.ico", "/sw.js", "/robots.txt", "/healthz", "/status", "/status.json",
		"/status/freshness", "/notifications/badge", "/sync/page-status",
		"/home/widgets", "/home/widget/{key}":
		return true
	}
	return false
}

// isBotUserAgent catches automated clients, crawlers, monitors, and
// empty User-Agents so public usage reflects real browsers.
func isBotUserAgent(ua string) bool {
	u := strings.ToLower(strings.TrimSpace(ua))
	if u == "" {
		return true
	}
	for _, needle := range []string{
		"bot", "crawler", "spider", "scraper", "slurp", "headless", "phantomjs", "webindexer",
		"curl/", "wget/", "python-requests", "python-urllib", "go-http-client",
		"libwww-perl", "httpclient", "axios/", "node-fetch", "undici",
		"bingpreview", "facebookexternalhit", "twitterbot", "discordbot",
		"whatsapp", "telegrambot", "slackbot", "applebot", "semrush",
		"ahrefs", "mj12bot", "dotbot", "petalbot", "bytespider", "gptbot",
		"claudebot", "anthropic-ai", "ccbot", "yandex", "baiduspider",
		"duckduckbot", "uptime", "monitoring", "probe", "check",
	} {
		if strings.Contains(u, needle) {
			return true
		}
	}
	return false
}

// normalizeFeaturePath maps a referring URL path (e.g. from ?next= or
// Referer when starting EVE SSO login) to its feature section.
func normalizeFeaturePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		raw = u.Path
	} else if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		raw = raw[:idx]
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "/auth/") || strings.HasPrefix(raw, "/admin/") || strings.HasPrefix(raw, "/static/") {
		return ""
	}
	parts := strings.Split(strings.Trim(raw, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return "/"
	}
	if len(parts) >= 2 && (parts[0] == "market" || parts[0] == "intel" || parts[0] == "fittings" || parts[0] == "industry" || parts[0] == "contracts" || parts[0] == "corporations") {
		if parts[1] != "" && strings.Trim(parts[1], "0123456789") != "" {
			return "/" + parts[0] + "/" + parts[1] + "/"
		}
	}
	return "/" + parts[0] + "/"
}

// classifyUsageAudience returns ("signed"|"public"|"bot", isRealError)
// or ("", false) when the request is non-page noise or a prefetch.
func classifyUsageAudience(r *http.Request, group string, status int, tag *reqUsageTag) (string, bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "", false
	}
	if tag != nil && tag.prefetch {
		return "", false
	}
	if isUsageNoisePath(group, r.URL.Path) {
		return "", false
	}
	if group == "" {
		return usageAudienceBot, false
	}
	if tag != nil && tag.signedIn {
		return usageAudienceSigned, status >= 400
	}
	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		return usageAudienceBot, false
	}
	if isBotUserAgent(r.UserAgent()) {
		return usageAudienceBot, false
	}
	return usageAudiencePublic, status >= 400
}

func (app *Application) countRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		tag := &reqUsageTag{}
		r = r.WithContext(context.WithValue(r.Context(), reqUsageTagKey{}, tag))
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		group := ""
		if rc := chi.RouteContext(r.Context()); rc != nil {
			group = rc.RoutePattern()
		}
		status := ww.Status()
		if status == 0 {
			status = http.StatusOK
		}
		rec := app.recorder()
		rec.countRequest(group, status, time.Since(start))
		if (group == "/auth/login" || r.URL.Path == "/auth/login") && status >= 200 && status < 400 && !isBotUserAgent(r.UserAgent()) {
			src := normalizeFeaturePath(r.URL.Query().Get("next"))
			if src == "" {
				src = normalizeFeaturePath(r.Referer())
			}
			if src == "" {
				src = "/"
			}
			rec.countUsage(src, usageAudienceSignIn, false)
		}
		if aud, isErr := classifyUsageAudience(r, group, status, tag); aud != "" {
			rec.countUsage(group, aud, isErr)
		}
	})
}

// ---------------------------------------------------------------------------
// Host sampling: /proc and the Go runtime, read once per flush by
// the worker, never at render. Any source that is unavailable
// (non-Linux development) leaves its fields zero and hasHost
// false, and the page says so instead of inventing numbers.
// ---------------------------------------------------------------------------

type statsHostSample struct {
	load1, load5, load15 float64
	cpuPct, appCPUPct    float64
	memUsed, memTotal    int64
	memCache             int64
	swapUsed, swapTotal  int64
	appRSS, heapInuse    int64
	goroutines           int
	diskUsed, diskTotal  int64
	netRxBps, netTxBps   float64
	diskReadBps          float64
	diskWriteBps         float64
}

type hostDeltaPrev struct {
	mu            sync.Mutex
	have          bool
	at            time.Time
	cpuTotal      uint64
	cpuIdle       uint64
	appCPUTicks   uint64
	netRx, netTx  uint64
	diskRdSectors uint64
	diskWrSectors uint64
}

var hostPrev hostDeltaPrev

// sampleProcessRSS reads this process's resident set size in bytes
// from /proc/self/statm (0 when unavailable). Shared by sampleHost
// and refreshMemoryBreakdown so both report the same figure.
func sampleProcessRSS() int64 {
	statm, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(statm))
	if len(f) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize())
}

func readProcCPUTimes() (total, idle uint64, ok bool) {
	raw, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			return 0, 0, false
		}
		var vals [10]uint64
		for i := 1; i < len(fields) && i <= len(vals); i++ {
			v, _ := strconv.ParseUint(fields[i], 10, 64)
			vals[i-1] = v
			total += v
		}
		idle = vals[3] + vals[4]
		return total, idle, true
	}
	return 0, 0, false
}

func readSelfCPUTicks() (uint64, bool) {
	raw, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0, false
	}
	s := string(raw)
	closeIdx := strings.LastIndexByte(s, ')')
	if closeIdx < 0 || closeIdx+2 >= len(s) {
		return 0, false
	}
	fields := strings.Fields(s[closeIdx+2:])
	if len(fields) <= 12 {
		return 0, false
	}
	utime, _ := strconv.ParseUint(fields[11], 10, 64)
	stime, _ := strconv.ParseUint(fields[12], 10, 64)
	return utime + stime, true
}

func readProcNetDev() (rx, tx uint64, ok bool) {
	raw, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		iface, rest, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		iface = strings.TrimSpace(iface)
		if iface == "" || iface == "lo" {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 10 {
			continue
		}
		r, _ := strconv.ParseUint(fields[0], 10, 64)
		t, _ := strconv.ParseUint(fields[8], 10, 64)
		rx += r
		tx += t
		ok = true
	}
	return rx, tx, ok
}

func isWholeBlockDevice(name string) bool {
	if name == "" || strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "dm-") || strings.HasPrefix(name, "sr") {
		return false
	}
	if strings.HasPrefix(name, "nvme") {
		return !strings.Contains(name, "p")
	}
	last := name[len(name)-1]
	return last < '0' || last > '9'
}

func readProcDiskStats() (rdSectors, wrSectors uint64, ok bool) {
	raw, err := os.ReadFile("/proc/diskstats")
	if err != nil {
		return 0, 0, false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 10 {
			continue
		}
		if !isWholeBlockDevice(fields[2]) {
			continue
		}
		r, _ := strconv.ParseUint(fields[5], 10, 64)
		w, _ := strconv.ParseUint(fields[9], 10, 64)
		rdSectors += r
		wrSectors += w
		ok = true
	}
	return rdSectors, wrSectors, ok
}

func sampleHost() (statsHostSample, bool) {
	var s statsHostSample
	load, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return s, false
	}
	fields := strings.Fields(string(load))
	if len(fields) < 3 {
		return s, false
	}
	for i, dst := range []*float64{&s.load1, &s.load5, &s.load15} {
		v, err := strconv.ParseFloat(fields[i], 64)
		if err != nil {
			return s, false
		}
		*dst = v
	}
	if mem, err := os.ReadFile("/proc/meminfo"); err == nil {
		var total, available, buffers, cached, sreclaim, swapTotal, swapFree int64
		for _, line := range strings.Split(string(mem), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			switch f[0] {
			case "MemTotal:":
				total = kb * 1024
			case "MemAvailable:":
				available = kb * 1024
			case "Buffers:":
				buffers = kb * 1024
			case "Cached:":
				cached = kb * 1024
			case "SReclaimable:":
				sreclaim = kb * 1024
			case "SwapTotal:":
				swapTotal = kb * 1024
			case "SwapFree:":
				swapFree = kb * 1024
			}
		}
		s.memTotal, s.memUsed = total, max(0, total-available)
		s.memCache = buffers + cached + sreclaim
		s.swapTotal, s.swapUsed = swapTotal, max(0, swapTotal-swapFree)
	}
	s.appRSS = sampleProcessRSS()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	s.heapInuse = int64(ms.HeapInuse)
	s.goroutines = runtime.NumGoroutine()
	s.diskUsed, s.diskTotal = diskUsage(".")

	now := time.Now()
	cpuTotal, cpuIdle, hasCPU := readProcCPUTimes()
	appTicks, hasAppCPU := readSelfCPUTicks()
	netRx, netTx, hasNet := readProcNetDev()
	rdSec, wrSec, hasDisk := readProcDiskStats()

	hostPrev.mu.Lock()
	if hostPrev.have {
		dt := now.Sub(hostPrev.at).Seconds()
		if dt > 0.5 {
			if hasCPU && cpuTotal > hostPrev.cpuTotal {
				dTot := float64(cpuTotal - hostPrev.cpuTotal)
				dIdle := float64(0)
				if cpuIdle >= hostPrev.cpuIdle {
					dIdle = float64(cpuIdle - hostPrev.cpuIdle)
				}
				pct := (dTot - dIdle) / dTot * 100
				if pct < 0 {
					pct = 0
				} else if pct > 100 {
					pct = 100
				}
				s.cpuPct = pct
			}
			if hasAppCPU && appTicks >= hostPrev.appCPUTicks {
				cores := float64(max(1, runtime.NumCPU()))
				pct := float64(appTicks-hostPrev.appCPUTicks) / (dt * 100.0 * cores) * 100.0
				if pct > 100 {
					pct = 100
				}
				s.appCPUPct = pct
			}
			if hasNet && netRx >= hostPrev.netRx && netTx >= hostPrev.netTx {
				s.netRxBps = float64(netRx-hostPrev.netRx) / dt
				s.netTxBps = float64(netTx-hostPrev.netTx) / dt
			}
			if hasDisk && rdSec >= hostPrev.diskRdSectors && wrSec >= hostPrev.diskWrSectors {
				s.diskReadBps = float64(rdSec-hostPrev.diskRdSectors) * 512 / dt
				s.diskWriteBps = float64(wrSec-hostPrev.diskWrSectors) * 512 / dt
			}
		}
	}
	hostPrev.have = true
	hostPrev.at = now
	if hasCPU {
		hostPrev.cpuTotal, hostPrev.cpuIdle = cpuTotal, cpuIdle
	}
	if hasAppCPU {
		hostPrev.appCPUTicks = appTicks
	}
	if hasNet {
		hostPrev.netRx, hostPrev.netTx = netRx, netTx
	}
	if hasDisk {
		hostPrev.diskRdSectors, hostPrev.diskWrSectors = rdSec, wrSec
	}
	hostPrev.mu.Unlock()
	return s, true
}

// ---------------------------------------------------------------------------
// The flush. Called by refreshCycle once per finished cycle with
// that cycle's timing, so per-minute rows land about once a
// minute and the cycle row rides the same transaction.
// ---------------------------------------------------------------------------

func (app *Application) flushStats(ctx context.Context, t workerTiming) {
	rec := app.recorder()
	reqs, durs, events := rec.drain()
	usage := rec.drainUsage()
	families := app.esi.TakeFamilyCounts()
	routeCounts := app.esi.TakeRouteCounts()
	now := time.Now().UTC()
	minute := now.Truncate(time.Minute)
	host, hasHost := sampleHost()

	// The cycle's backlog depths: the kinds a pass counts ride
	// the recorder; the rest are counted here, once a cycle, from
	// the tables that own them. A failed count skips its kind
	// for this cycle rather than failing the whole flush.
	depths := rec.backlogSnapshot()
	if n, err := app.queries.CountKillmailsToMerge(ctx); err == nil {
		depths[statsBacklogKillsToMerge] = n
	} else {
		logging.Errorf("stats: backlog kills to merge: %v", err)
	}
	pilots, perr := app.queries.CountPendingPilotRecords(ctx)
	corps, cerr := app.queries.CountPendingCorporationRecords(ctx)
	if perr == nil && cerr == nil {
		depths[statsBacklogRecords] = pilots + corps
	} else {
		logging.Errorf("stats: backlog records: %v / %v", perr, cerr)
	}

	tx, err := app.pool.Begin(ctx)
	if err != nil {
		logging.Errorf("stats: begin flush: %v", err)
		return
	}
	defer tx.Rollback(ctx)
	q := app.queries.WithTx(tx)

	for k, n := range reqs {
		if err := q.UpsertStatsRequest(ctx, db.UpsertStatsRequestParams{
			Minute: time.Unix(k.minute*60, 0).UTC(), RouteGroup: k.group,
			StatusClass: k.class, Requests: n,
		}); err != nil {
			logging.Errorf("stats: flush requests: %v", err)
			return
		}
	}
	for k, n := range durs {
		if err := q.UpsertStatsDuration(ctx, db.UpsertStatsDurationParams{
			Minute: time.Unix(k.minute*60, 0).UTC(), RouteGroup: k.group,
			Bucket: k.bucket, Hits: n,
		}); err != nil {
			logging.Errorf("stats: flush durations: %v", err)
			return
		}
	}
	for k, n := range events {
		if err := q.UpsertStatsEvent(ctx, db.UpsertStatsEventParams{
			Minute: time.Unix(k.minute*60, 0).UTC(), Kind: k.kind, Count: n,
		}); err != nil {
			logging.Errorf("stats: flush events: %v", err)
			return
		}
	}
	for fam, fc := range families {
		if err := q.UpsertStatsESI(ctx, db.UpsertStatsESIParams{
			Minute: minute, Family: fam, Calls: fc.Calls, Errors: fc.Errors,
		}); err != nil {
			logging.Errorf("stats: flush esi: %v", err)
			return
		}
	}
	// The same calls per route and answer (schema 210), in one write.
	if len(routeCounts) > 0 {
		p := db.UpsertStatsESIRoutesParams{Minute: minute}
		for rs, n := range routeCounts {
			p.Routes = append(p.Routes, rs.Route)
			p.Statuses = append(p.Statuses, int32(rs.Status))
			p.Calls = append(p.Calls, n)
		}
		if err := q.UpsertStatsESIRoutes(ctx, p); err != nil {
			logging.Errorf("stats: flush esi routes: %v", err)
			return
		}
	}
	for k, c := range usage {
		if err := q.UpsertStatsUsage(ctx, db.UpsertStatsUsageParams{
			Minute: time.Unix(k.minute*60, 0).UTC(), RouteGroup: k.group, Audience: k.audience,
			Requests: c.requests, Errors: c.errors,
		}); err != nil {
			logging.Errorf("stats: flush usage: %v", err)
			return
		}
	}
	if hasHost {
		if err := q.UpsertStatsHost(ctx, db.UpsertStatsHostParams{
			Minute: minute, Load1: host.load1, Load5: host.load5, Load15: host.load15,
			MemUsedBytes: host.memUsed, MemTotalBytes: host.memTotal,
			AppRssBytes: host.appRSS, Goroutines: int64(host.goroutines),
			DiskUsedBytes: host.diskUsed, DiskTotalBytes: host.diskTotal,
			CpuPct: host.cpuPct, AppCpuPct: host.appCPUPct,
			MemCacheBytes: host.memCache, SwapUsedBytes: host.swapUsed,
			SwapTotalBytes: host.swapTotal, HeapInuseBytes: host.heapInuse,
			NetRxBps: host.netRxBps, NetTxBps: host.netTxBps,
			DiskReadBps: host.diskReadBps, DiskWriteBps: host.diskWriteBps,
		}); err != nil {
			logging.Errorf("stats: flush host: %v", err)
			return
		}
	}

	// The finished cycle itself.
	esiState := ""
	switch {
	case app.esi.HardLimitActive(now):
		esiState = "limited"
	case app.esi.ErrorBudgetLow():
		esiState = "low"
	}
	if err := q.InsertStatsCycle(ctx, db.InsertStatsCycleParams{
		At: t.At, TookMs: t.Took.Milliseconds(), Fetches: int64(t.Fetches),
		Budget: int64(t.Budget), Deferred: int64(t.Deferred),
		Characters: int64(t.Characters), EsiState: esiState,
	}); err != nil {
		logging.Errorf("stats: flush cycle: %v", err)
		return
	}
	for _, p := range t.Phases {
		if err := q.InsertStatsCyclePhase(ctx, db.InsertStatsCyclePhaseParams{
			CycleAt: t.At, Phase: p.Name, TookMs: p.Took.Milliseconds(),
		}); err != nil {
			logging.Errorf("stats: flush cycle phase: %v", err)
			return
		}
	}
	for kind, depth := range depths {
		if err := q.InsertStatsBacklog(ctx, db.InsertStatsBacklogParams{
			CycleAt: t.At, Backlog: kind, Depth: depth,
		}); err != nil {
			logging.Errorf("stats: flush backlog: %v", err)
			return
		}
	}

	app.refreshMemoryBreakdown(now)
	if err := app.statsHousekeep(ctx, q, rec, now); err != nil {
		logging.Errorf("stats: housekeeping: %v", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logging.Errorf("stats: commit flush: %v", err)
		return
	}
	// Open admin Overview and System pages fetch their render again.
	app.LiveFeed(adminLiveFeed).Publish("sample", []byte(fmt.Sprintf(`{"at":%q}`, minute.UTC().Format(time.RFC3339))))
}

// statsHousekeep runs once an hour inside a flush transaction:
// snapshot the data inventory, roll minute rows older than the
// 7-day raw window into the hourly tables (deleting them in the
// same transaction, so a crash cannot count them twice), and
// prune hourly rows past 90 days.
func (app *Application) statsHousekeep(ctx context.Context, q *db.Queries, rec *statsRecorder, now time.Time) error {
	hour := now.Truncate(time.Hour)
	rec.mu.Lock()
	due := rec.lastHousekeep.Before(hour)
	if due {
		rec.lastHousekeep = hour
	}
	rec.mu.Unlock()
	if !due {
		return nil
	}

	// Inventory: the largest tables from the catalog, plus the
	// database itself under an empty name. Raw SQL: sqlc's schema
	// input has no pg_catalog.
	rows, err := app.pool.Query(ctx, `
		SELECT c.relname, c.reltuples::bigint, pg_total_relation_size(c.oid)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r'
		ORDER BY 3 DESC LIMIT 40`)
	if err != nil {
		return fmt.Errorf("inventory tables: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var est, size int64
		if err := rows.Scan(&name, &est, &size); err != nil {
			return fmt.Errorf("inventory scan: %w", err)
		}
		if err := q.UpsertStatsInventory(ctx, db.UpsertStatsInventoryParams{
			Hour: hour, Name: name, RowsEst: est, SizeBytes: size,
		}); err != nil {
			return fmt.Errorf("inventory upsert: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("inventory rows: %w", err)
	}
	rows.Close()
	var dbSize int64
	if err := app.pool.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&dbSize); err != nil {
		return fmt.Errorf("database size: %w", err)
	}
	if err := q.UpsertStatsInventory(ctx, db.UpsertStatsInventoryParams{
		Hour: hour, Name: "", RowsEst: 0, SizeBytes: dbSize,
	}); err != nil {
		return fmt.Errorf("inventory database: %w", err)
	}

	rollCutoff := now.Add(-7 * 24 * time.Hour).Truncate(time.Hour)
	roll := []func(context.Context, time.Time) error{
		q.RollupStatsRequests, q.RollupStatsUsage, q.RollupStatsDurations, q.RollupStatsESI, q.RollupStatsESIRoutes,
		q.RollupStatsEvents, q.RollupStatsHost, q.RollupStatsCycles, q.RollupStatsCyclePhases,
		q.RollupStatsBacklogs,
	}
	for _, fn := range roll {
		if err := fn(ctx, rollCutoff); err != nil {
			return fmt.Errorf("rollup: %w", err)
		}
	}
	del := []func(context.Context, time.Time) error{
		q.DeleteStatsRequestsRolled, q.DeleteStatsUsageRolled, q.DeleteStatsDurationsRolled, q.DeleteStatsESIRolled, q.DeleteStatsESIRoutesRolled,
		q.DeleteStatsEventsRolled, q.DeleteStatsHostRolled, q.DeleteStatsCyclesRolled,
		q.DeleteStatsCyclePhasesRolled, q.DeleteStatsBacklogsRolled,
	}
	for _, fn := range del {
		if err := fn(ctx, rollCutoff); err != nil {
			return fmt.Errorf("rollup delete: %w", err)
		}
	}
	pruneCutoff := now.Add(-90 * 24 * time.Hour).Truncate(time.Hour)
	prune := []func(context.Context, time.Time) error{
		q.PruneStatsRequestsHourly, q.PruneStatsUsageHourly, q.PruneStatsDurationsHourly, q.PruneStatsESIHourly, q.PruneStatsESIRoutesHourly,
		q.PruneStatsEventsHourly, q.PruneStatsHostHourly, q.PruneStatsCyclesHourly,
		q.PruneStatsCyclePhasesHourly, q.PruneStatsInventory, q.PruneStatsBacklogsHourly,
	}
	for _, fn := range prune {
		if err := fn(ctx, pruneCutoff); err != nil {
			return fmt.Errorf("prune: %w", err)
		}
	}
	return nil
}
