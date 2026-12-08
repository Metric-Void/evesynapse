package app

// ---------------------------------------------------------------------------
// Memory: the Go memory limit the process runs under, and what the
// in-memory surfaces hold, for the admin analytics page. Sizes and
// counts are read from the resident snapshots under their own locks
// by the worker's stats flush; nothing here touches the database.
// ---------------------------------------------------------------------------

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/memsize"
)

// applyMemoryLimit sets the Go runtime's soft memory limit when
// GOMEMLIMIT is not set: a quarter of the host's RAM, at least
// 1 GiB. The limit never drops data; it only makes the garbage
// collector work harder near it, so the in-memory surfaces keep
// room to grow while idle garbage stops crowding the database's
// page cache.
func applyMemoryLimit() {
	if os.Getenv("GOMEMLIMIT") != "" {
		logging.Infof("memory: GOMEMLIMIT set, limit %s", humanBytes(debug.SetMemoryLimit(-1)))
		return
	}
	total := hostMemTotal()
	if total <= 0 {
		return
	}
	limit := total / 4
	if limit < 1<<30 {
		limit = 1 << 30
	}
	debug.SetMemoryLimit(limit)
	logging.Infof("memory: limit %s (a quarter of %s)", humanBytes(limit), humanBytes(total))
}

// hostMemTotal is the host's RAM from /proc/meminfo, 0 when unread.
func hostMemTotal() int64 {
	mem, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(mem), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "MemTotal:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb * 1024
		}
	}
	return 0
}

// memoryEvery is how often the worker re-measures the memory
// breakdown; the admin page only reads the stored result.
const memoryEvery = 5 * time.Minute

// memoryPart is one segment of the memory bar: an in-memory surface,
// the rest of the Go heap, or the room left under the limit.
type memoryPart struct {
	Key    string  // swatch and segment class: an-mem-<Key>
	Label  string  // "Hub order books"
	Size   string  // "412 MB"
	Detail string  // what it holds: "1,012,345 orders in 4 regions"
	Pct    float64 // share of the bar
	Share  string  // Pct as shown: "7%", "<1%"
	X      float64 // segment start, percent
}

// memoryView is the measured breakdown the admin page shows.
type memoryView struct {
	Parts      []memoryPart
	Heap       string // Go heap in use
	HeapAlloc  string // Go live allocated heap
	Stack      string // Go stack memory in use
	AppRSS     string // OS process resident set size (/proc/self/statm), sampled alongside MemStats
	Limit      string // the runtime's soft memory limit
	FromOS     string // what the runtime holds from the OS
	Collection string // garbage collections so far
	HeapBytes  int64
	RSSBytes   int64
	LimitBytes int64
	At         time.Time
	Age        string // how long ago At was, set per render
}

// memoryBreakdown is the last measured breakdown, nil until the
// first measure.
func (app *Application) memoryBreakdown() *memoryView { return app.memView.Load() }

// refreshMemoryBreakdown measures what each in-memory surface holds
// (memsize's sampled estimate, each under its own read lock) against
// the Go heap and its limit, at most once per memoryEvery. The
// stats flush calls it; no page measures on load.
func (app *Application) refreshMemoryBreakdown(now time.Time) {
	if v := app.memView.Load(); v != nil && now.Sub(v.At) < memoryEvery {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	limit := debug.SetMemoryLimit(-1)
	n := func(v int) string { return esi.FormatInt(int64(v)) }
	type surface struct {
		key, label, detail string
		bytes              int64
	}
	var parts []surface

	app.hubBooksMu.RLock()
	orders, regions := 0, len(app.hubBooks)
	for _, b := range app.hubBooks {
		if b != nil {
			orders += b.orders
		}
	}
	hub := memsize.Of(app.hubBooks)
	app.hubBooksMu.RUnlock()
	parts = append(parts, surface{"hub", "Hub order books", fmt.Sprintf("%s orders in %s regions", n(orders), n(regions)), hub})

	app.statPackIdx.mu.RLock()
	if s := app.statPackIdx.snap; s != nil {
		parts = append(parts, surface{"stats", "Market stat pack",
			fmt.Sprintf("%s region rows, %s fallback rows, %s estimates",
				n(len(s.regionStats)), n(len(s.fallbacks)), n(len(s.estimates))),
			memsize.Of(s)})
	}
	app.statPackIdx.mu.RUnlock()

	if app.esi != nil {
		chars, corps, alliances := app.esi.NameCacheCounts()
		parts = append(parts, surface{"names", "Name cache",
			fmt.Sprintf("%s characters, %s corporations, %s alliances", n(chars), n(corps), n(alliances)), app.esi.NameCacheBytes()})
	}

	app.searchIdx.mu.RLock()
	if s := app.searchIdx.snap; s != nil {
		parts = append(parts, surface{"search", "Search index",
			fmt.Sprintf("%s items, %s systems, %s pilots, %s corporations, %s alliances",
				n(len(s.types)), n(len(s.systems)), n(len(s.pilots)), n(len(s.corps)), n(len(s.alliances))),
			memsize.Of(s)})
	}
	app.searchIdx.mu.RUnlock()

	app.entityDir.mu.RLock()
	if s := app.entityDir.snap; s != nil {
		parts = append(parts, surface{"entities", "Entity directory", fmt.Sprintf("%s entries", n(len(s.entities))), memsize.Of(s)})
	}
	app.entityDir.mu.RUnlock()

	app.sdeTopology.mu.RLock()
	if s := app.sdeTopology.snap; s != nil {
		parts = append(parts, surface{"topology", "Universe topology",
			fmt.Sprintf("%s systems, %s types", n(len(s.systems)), n(len(s.types))), memsize.Of(s)})
	}
	app.sdeTopology.mu.RUnlock()

	app.fleetOverview.mu.RLock()
	rollups := len(app.fleetOverview.rollups)
	fleet := memsize.Of(app.fleetOverview.rollups)
	app.fleetOverview.mu.RUnlock()
	app.recentKills.mu.RLock()
	recent := len(app.recentKills.kills)
	fleet += memsize.Of(app.recentKills.kills)
	app.recentKills.mu.RUnlock()
	parts = append(parts, surface{"fleet", "Fleet overview and recent kills",
		fmt.Sprintf("%s fleet rollups, %s recent kills", n(rollups), n(recent)), fleet})

	if m := app.histMem; m != nil {
		// Counted, not walked: the history can run to millions of
		// days, and a day is a fixed-size value.
		m.mu.RLock()
		pairs, days, capDays := len(m.series), 0, 0
		for _, d := range m.series {
			days += len(d)
			capDays += cap(d)
		}
		unwritten := len(m.unwritten)
		m.mu.RUnlock()
		size := int64(capDays)*int64(unsafe.Sizeof(histDay{})) + int64(pairs)*(int64(unsafe.Sizeof(marketKey{}))+24+16)
		parts = append(parts, surface{"history", "Market history",
			fmt.Sprintf("%s days for %s item and region pairs, %s not yet written", n(days), n(pairs), n(unwritten)), size})
	}

	if s := app.priceStore; s != nil {
		s.mu.RLock()
		parts = append(parts, surface{"prices", "Item prices", fmt.Sprintf("%s prices", n(len(s.prices))), memsize.Of(s.prices)})
		s.mu.RUnlock()
	}
	if s := app.anchorStore; s != nil {
		s.mu.RLock()
		parts = append(parts, surface{"anchors", "History anchors", fmt.Sprintf("%s anchors", n(len(s.anchors))), memsize.Of(s.anchors) + memsize.Of(s.dirty)})
		s.mu.RUnlock()
	}
	if s := app.blueprintStore; s != nil {
		s.mu.RLock()
		parts = append(parts, surface{"blueprints", "Blueprint prices",
			fmt.Sprintf("%s prices, %s formula inputs", n(len(s.byKey)), n(len(s.formula))),
			memsize.Of(s.byKey) + memsize.Of(s.byType) + memsize.Of(s.formula)})
		s.mu.RUnlock()
	}

	if st := app.cardsState(); st != nil {
		cards, cardBytes := st.cards.stats()
		pics, picBytes := st.pictures.stats()
		parts = append(parts, surface{"cards", "Share cards", fmt.Sprintf("%s cards, %s pictures", n(cards), n(pics)), cardBytes + picBytes})
	}

	app.books.mu.Lock()
	books := len(app.books.m)
	bookBytes := memsize.Of(app.books.m)
	app.books.mu.Unlock()
	if books > 0 {
		parts = append(parts, surface{"books", "Item order books", fmt.Sprintf("%s item books", n(books)), bookBytes})
	}

	heap := int64(ms.HeapInuse)
	var held int64
	for _, p := range parts {
		held += p.bytes
	}
	if other := heap - held; other > 0 {
		parts = append(parts, surface{"other", "Rest of the Go heap", "working memory, caches and garbage not yet collected", other})
	}
	total := max(limit, heap, held)
	if room := total - max(heap, held); room > 0 {
		parts = append(parts, surface{"free", "Room under the limit", "the collector works harder as the heap nears the limit", room})
	}

	rss := sampleProcessRSS()
	rssText := ""
	if rss > 0 {
		rssText = humanBytes(rss)
	}
	v := &memoryView{
		Heap: humanBytes(heap), HeapAlloc: humanBytes(int64(ms.HeapAlloc)),
		Stack: humanBytes(int64(ms.StackInuse)), AppRSS: rssText,
		Limit: humanBytes(limit), FromOS: humanBytes(int64(ms.Sys)),
		Collection: esi.FormatInt(int64(ms.NumGC)),
		HeapBytes:  heap, RSSBytes: rss, LimitBytes: limit, At: now,
	}
	x := 0.0
	for _, p := range parts {
		if p.bytes <= 0 {
			continue
		}
		pct := float64(p.bytes) * 100 / float64(total)
		share := fmt.Sprintf("%.0f%%", pct)
		if pct < 1 {
			share = "<1%"
		}
		v.Parts = append(v.Parts, memoryPart{Key: p.key, Label: p.label, Size: humanBytes(p.bytes), Detail: p.detail, Pct: pct, Share: share, X: x})
		x += pct
	}
	app.memView.Store(v)
}

// Automatic heap profile dump: watches Go heap in-use bytes via
// runtime/metrics (no stop-the-world pause) and writes a pprof heap
// profile to disk if heap use crosses the configured soft memory limit.
const (
	heapWatchTick    = 5 * time.Second
	heapDumpCooldown = 15 * time.Minute
	heapDumpKeep     = 5
)

type heapWatchdog struct {
	dir       string
	cooldown  time.Duration
	keep      int
	lastDump  time.Time
	readInuse func() int64
	readLimit func() int64
	writeProf func(io.Writer) error
}

func newHeapWatchdog(dir string) *heapWatchdog {
	return &heapWatchdog{
		dir:       dir,
		cooldown:  heapDumpCooldown,
		keep:      heapDumpKeep,
		readInuse: readHeapInuseBytes,
		readLimit: func() int64 { return debug.SetMemoryLimit(-1) },
		writeProf: pprof.WriteHeapProfile,
	}
}

// readHeapInuseBytes returns Go's current HeapInuse (live objects plus
// unused span bytes) via runtime/metrics without a stop-the-world pause.
func readHeapInuseBytes() int64 {
	samples := []metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/unused:bytes"},
	}
	metrics.Read(samples)
	var total uint64
	for _, s := range samples {
		if s.Value.Kind() == metrics.KindUint64 {
			total += s.Value.Uint64()
		}
	}
	if total > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(total)
}

// check inspects heap use at now and writes a heap profile when heap
// in-use bytes reach or exceed the finite memory limit and the cooldown
// has elapsed. Returns the written path when a profile was written.
func (w *heapWatchdog) check(now time.Time) (string, error) {
	if w.dir == "" {
		return "", nil
	}
	limit := w.readLimit()
	if limit <= 0 || limit == math.MaxInt64 {
		return "", nil
	}
	inuse := w.readInuse()
	if inuse < limit {
		return "", nil
	}
	if !w.lastDump.IsZero() && now.Sub(w.lastDump) < w.cooldown {
		return "", nil
	}
	path, err := w.dump(now)
	if err != nil {
		return "", err
	}
	w.lastDump = now
	logging.Warnf("memory: heap in use %s crossed limit %s; wrote heap profile to %s (%d goroutines)",
		humanBytes(inuse), humanBytes(limit), path, runtime.NumGoroutine())
	return path, nil
}

func (w *heapWatchdog) dump(now time.Time) (string, error) {
	if err := os.MkdirAll(w.dir, 0o750); err != nil {
		return "", fmt.Errorf("create heap profile dir: %w", err)
	}
	tmp, err := os.CreateTemp(w.dir, "heap-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp heap profile: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := w.writeProf(tmp); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write heap profile: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close heap profile: %w", err)
	}
	name := fmt.Sprintf("heap-%s.pprof", now.UTC().Format("20060102-150405"))
	finalPath := filepath.Join(w.dir, name)
	if err := os.Rename(tmpName, finalPath); err != nil {
		return "", fmt.Errorf("rename heap profile: %w", err)
	}
	cleanup = false
	pruneHeapProfiles(w.dir, w.keep)
	return finalPath, nil
}

// pruneHeapProfiles removes the oldest heap-*.pprof files in dir beyond
// keep so automatic dumps stay bounded on disk.
func pruneHeapProfiles(dir string, keep int) {
	if keep <= 0 {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, "heap-") && strings.HasSuffix(n, ".pprof") {
			names = append(names, n)
		}
	}
	if len(names) <= keep {
		return
	}
	sort.Strings(names)
	for _, n := range names[:len(names)-keep] {
		_ = os.Remove(filepath.Join(dir, n))
	}
}

// runHeapWatchdog polls heap use on heapWatchTick until ctx ends.
func (app *Application) runHeapWatchdog(ctx context.Context) {
	dir := app.cfg.heapProfileDir
	if dir == "" {
		dir = heapProfileDir()
	}
	w := newHeapWatchdog(dir)
	tick := time.NewTicker(heapWatchTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			if _, err := w.check(now); err != nil {
				logging.Warnf("memory: automatic heap profile failed: %v", err)
			}
		}
	}
}
