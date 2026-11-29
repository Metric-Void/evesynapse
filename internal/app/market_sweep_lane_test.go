package app

// Region sweep tests on the lane's read: parallel regions, and a
// read whose pages came from two of ESI's cache windows. The
// distilled stats themselves are covered by the region-stats and
// scanner suites, which drive the same store.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// pagedBookTransport serves whole-region books like ESI (paged,
// X-Pages header) while recording every (region, page) request,
// failing individual pages on demand, and tracking the peak
// number of requests in flight so the concurrency test can
// prove regions really do advance in parallel.
type pagedBookTransport struct {
	mu          sync.Mutex
	books       map[int64][][]esi.MarketOrder
	failPages   map[[2]int64]int    // (region, page) -> status answered instead of the book
	modified    map[[2]int64]string // (region, page) -> Last-Modified answered, when set
	delay       time.Duration       // artificial latency per request
	remaining   int                 // market-order tokens stated as left, when set
	requests    [][2]int64
	inFlight    atomic.Int64
	maxInFlight atomic.Int64
}

func (s *pagedBookTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	cur := s.inFlight.Add(1)
	defer s.inFlight.Add(-1)
	for {
		max := s.maxInFlight.Load()
		if cur <= max || s.maxInFlight.CompareAndSwap(max, cur) {
			break
		}
	}
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	header := http.Header{"Content-Type": []string{"application/json"}}
	var regionID int64
	if _, err := fmt.Sscanf(req.URL.Path, "/markets/%d/orders/", &regionID); err != nil {
		return &http.Response{
			StatusCode: http.StatusNotFound, Header: header,
			Body: io.NopCloser(strings.NewReader(`{"error":"unexpected path"}`)),
		}, nil
	}
	page := int64(1)
	fmt.Sscanf(req.URL.Query().Get("page"), "%d", &page)
	s.mu.Lock()
	s.requests = append(s.requests, [2]int64{regionID, page})
	status := s.failPages[[2]int64{regionID, page}]
	modified := s.modified[[2]int64{regionID, page}]
	pages := s.books[regionID]
	s.mu.Unlock()
	if status > 0 {
		// Retry-After: 0 keeps the client's read retries from
		// sleeping on an injected 500: the failure stands either way.
		failed := header.Clone()
		failed.Set("Retry-After", "0")
		return &http.Response{
			StatusCode: status, Header: failed,
			Body: io.NopCloser(strings.NewReader(`{"error":"injected failure"}`)),
		}, nil
	}
	header.Set("X-Pages", fmt.Sprintf("%d", len(pages)))
	if s.remaining > 0 {
		header.Set("X-Ratelimit-Group", "market-order")
		header.Set("X-Ratelimit-Limit", "12000/15m")
		header.Set("X-Ratelimit-Remaining", fmt.Sprintf("%d", s.remaining))
	}
	if modified != "" {
		header.Set("Last-Modified", modified)
	}
	orders := []esi.MarketOrder{}
	if page >= 1 && page <= int64(len(pages)) {
		orders = pages[page-1]
	}
	raw, _ := json.Marshal(orders)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}, nil
}

// pagesFor returns the pages requested for one region, in page
// order: a sweep reads a window of pages at once, so the order
// they were asked in is not fixed.
func (s *pagedBookTransport) pagesFor(regionID int64) []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int64
	for _, r := range s.requests {
		if r[0] == regionID {
			out = append(out, r[1])
		}
	}
	slices.Sort(out)
	return out
}

// drainRequests forgets every recorded request, so a test can
// assert exactly what the next pass fetched.
func (s *pagedBookTransport) drainRequests() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = nil
}

func TestSweepConcurrentRegionsBothComplete(t *testing.T) {
	transport := &pagedBookTransport{books: map[int64][][]esi.MarketOrder{}, delay: 30 * time.Millisecond}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	// Only The Forge and Domain are due; every other swept
	// region (the global market included) is fresh.
	for _, region := range sweptRegions {
		if region.ID != 10000002 && region.ID != 10000043 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 1}},
		{{OrderID: 2, TypeID: 34, IsBuyOrder: false, Price: 6.0, VolumeRemain: 1}},
		{{OrderID: 3, TypeID: 34, IsBuyOrder: true, Price: 4.0, VolumeRemain: 1}},
	}
	transport.books[10000043] = [][]esi.MarketOrder{
		{{OrderID: 4, TypeID: 35, IsBuyOrder: false, Price: 100.0, VolumeRemain: 2}},
		{{OrderID: 5, TypeID: 35, IsBuyOrder: false, Price: 110.0, VolumeRemain: 2}},
		{{OrderID: 6, TypeID: 35, IsBuyOrder: true, Price: 90.0, VolumeRemain: 2}},
	}

	stored, limited := app.sweepRegionStats(ctx, &fetchBudget{left: 1000})
	if limited {
		t.Fatal("concurrent sweep reported the error limit on a healthy stub")
	}
	if stored != 6 {
		t.Fatalf("concurrent sweep read %d pages, want 6 (3 per region)", stored)
	}
	if peak := transport.maxInFlight.Load(); peak < 2 {
		t.Fatalf("peak in-flight requests %d, want >= 2 (regions advance in parallel)", peak)
	}
	for regionID, wantType := range map[int64]int64{10000002: 34, 10000043: 35} {
		rows, err := q.ListMarketRegionStatsByRegion(ctx, regionID)
		if err != nil || len(rows) != 1 || rows[0].TypeID != wantType {
			t.Fatalf("region %d stats after concurrent sweep: %+v err=%v, want one row for type %d", regionID, rows, err, wantType)
		}
	}
}

// heldRegionTransport answers like pagedBookTransport but holds every
// request for one region until release is closed.
type heldRegionTransport struct {
	*pagedBookTransport
	held    int64
	release chan struct{}
}

func (h *heldRegionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var regionID int64
	fmt.Sscanf(req.URL.Path, "/markets/%d/orders/", &regionID)
	if regionID == h.held {
		select {
		case <-h.release:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	return h.pagedBookTransport.RoundTrip(req)
}

// TestMarketLaneHubSweepNeverWaitsForOuterRegion pins the lane's two
// readers: with a hub and an outer region both due, one lane step
// stores the hub while the outer region's read is still held, and the
// outer region stores once its read is released. Afterwards each
// keeps its own gate: six minutes on, the hub is due and the outer
// region is not; sixteen minutes on, both are.
func TestMarketLaneHubSweepNeverWaitsForOuterRegion(t *testing.T) {
	inner := &pagedBookTransport{books: map[int64][][]esi.MarketOrder{}}
	transport := &heldRegionTransport{pagedBookTransport: inner, held: 10000060, release: make(chan struct{})}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_regions (region_id, name) VALUES (10000060, 'Delve') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("seed region: %v", err)
	}
	for _, region := range sweptRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	inner.books[10000002] = [][]esi.MarketOrder{{{OrderID: 1, TypeID: 34, Price: 5, VolumeRemain: 10}}}
	inner.books[10000060] = [][]esi.MarketOrder{{{OrderID: 2, TypeID: 34, Price: 7, VolumeRemain: 10}}}

	stored := func(regionID int64) bool {
		var n int
		if err := app.db.QueryRowContext(ctx, `SELECT count(*) FROM market_region_stats WHERE region_id = $1 AND type_id = 34`, regionID).Scan(&n); err != nil {
			t.Fatalf("read stats: %v", err)
		}
		return n > 0
	}

	app.runMarketLaneStep(ctx)
	if !stored(10000002) {
		t.Fatal("The Forge was not stored while the Delve read was held")
	}
	if stored(10000060) {
		t.Fatal("Delve was stored before its read was released")
	}
	close(transport.release)
	deadline := time.Now().Add(10 * time.Second)
	for app.outerSweepBusy.Load() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !stored(10000060) {
		t.Fatal("Delve was not stored after its read was released")
	}

	now := time.Now()
	if !app.regionSweepDue(ctx, 10000002, now.Add(6*time.Minute)) {
		t.Error("The Forge is not due six minutes after its sweep")
	}
	if app.regionSweepDue(ctx, 10000060, now.Add(6*time.Minute)) {
		t.Error("Delve is due six minutes after its sweep; its gate is fifteen")
	}
	if !app.regionSweepDue(ctx, 10000060, now.Add(16*time.Minute)) {
		t.Error("Delve is not due sixteen minutes after its sweep")
	}
}

func TestOuterRegionStartsMidWindowOncePerWindow(t *testing.T) {
	const delve = 10000060
	at := func(clock string) time.Time {
		t.Helper()
		v, err := time.Parse(time.DateTime, "2026-11-29 "+clock)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	app := &Application{hubWindows: map[int64]esiWindow{
		delve: {lastModified: at("06:00:00"), expires: at("06:05:00")},
	}}
	state := &db.MarketFetchState{State: fetchStateOK, AttemptedAt: at("06:00:03")}

	if !app.sweepDueFrom(delve, state, at("06:17:00")) {
		t.Fatal("Delve is not due two minutes into a window with three left")
	}
	// Page 1 of a read in that window came back, and the read did
	// not store: the window is read, so it waits for the next one.
	app.hubWindows[delve] = esiWindow{lastModified: at("06:15:00"), expires: at("06:20:00")}
	if app.sweepDueFrom(delve, state, at("06:18:00")) {
		t.Error("Delve is due again in the window it already read")
	}
	if !app.sweepDueFrom(delve, state, at("06:20:30")) {
		t.Error("Delve is not due in the next window")
	}
	if app.sweepDueFrom(delve, state, at("06:24:30")) {
		t.Error("Delve is due with thirty seconds of the window left")
	}
}

func TestSweepWaitsWhenBudgetCannotCoverTheBook(t *testing.T) {
	transport := &pagedBookTransport{books: map[int64][][]esi.MarketOrder{}, remaining: 1100}
	app, _, q := buildCorpTestApp(t, transport)
	for _, region := range sweptRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{{OrderID: 1, TypeID: 34, Price: 5.0, VolumeRemain: 1}},
		{{OrderID: 2, TypeID: 34, Price: 6.0, VolumeRemain: 1}},
		{{OrderID: 3, TypeID: 34, Price: 7.0, VolumeRemain: 1}},
	}

	app.sweepRegionStats(context.Background(), &fetchBudget{left: 1000})
	if got := transport.pagesFor(10000002); !slices.Equal(got, []int64{1}) {
		t.Fatalf("pages read with too little budget: %v, want only page 1", got)
	}
	if !app.sweepBackedOff(10000002, time.Now()) {
		t.Fatal("a region short of budget must wait before asking again")
	}
}

func TestSweepResumesHeldPagesFromTheSameWindow(t *testing.T) {
	const stamp = "Tue, 10 Nov 2026 01:25:13 GMT"
	transport := &pagedBookTransport{books: map[int64][][]esi.MarketOrder{}, modified: map[[2]int64]string{}}
	app, _, q := buildCorpTestApp(t, transport)
	for _, region := range sweptRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	held := []esi.MarketOrder{{OrderID: 2, TypeID: 35, Price: 6.0, VolumeRemain: 1}}
	transport.books[10000002] = [][]esi.MarketOrder{
		{{OrderID: 1, TypeID: 34, Price: 5.0, VolumeRemain: 1}},
		held,
		{{OrderID: 3, TypeID: 36, Price: 7.0, VolumeRemain: 1}},
	}
	for page := int64(1); page <= 3; page++ {
		transport.modified[[2]int64{10000002, page}] = stamp
	}
	modified, _ := http.ParseTime(stamp)
	win := esiWindow{lastModified: modified, expires: modified.Add(5 * time.Minute)}
	app.keepSweepPartial(10000002, win, 3, [][]esi.MarketOrder{nil, held, nil})

	app.sweepRegionStats(context.Background(), &fetchBudget{left: 1000})
	if got := transport.pagesFor(10000002); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("pages read on resume: %v, want 1 and 3", got)
	}
	if rows, err := q.ListMarketRegionStatsByRegion(context.Background(), 10000002); err != nil || len(rows) != 3 {
		t.Fatalf("resumed read stored %d items (err %v), want 3", len(rows), err)
	}
}

func TestHubBooksRestoreOnlyWhileStoredRowsMatch(t *testing.T) {
	transport := &pagedBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	app.cfg.hubBookDir = t.TempDir()
	const regionID = 10000002
	markRegionFresh(t, q, regionID)
	book := newHubBook([][]esi.MarketOrder{{{OrderID: 1, TypeID: 34, Price: 5.0, VolumeRemain: 1}}})
	book.day = time.Now().UTC().Format("2006-01-02")

	app.holdHubBook(regionID, book)
	app.saveHubBooks(ctx)
	app.hubBooks = nil
	app.restoreHubBooks(ctx)
	got := app.heldHubBook(regionID)
	if got == nil || !sameTypeBook(got.types[34], book.types[34]) {
		t.Fatalf("restored book = %+v, want the saved book", got)
	}

	app.saveHubBooks(ctx)
	app.hubBooks = nil
	app.recordMarketFetchAt(ctx, regionSweepKind(regionID), fetchStateOK, "", time.Now().UTC().Add(time.Minute))
	app.restoreHubBooks(ctx)
	if app.heldHubBook(regionID) != nil {
		t.Fatal("a book older than the stored rows was restored")
	}
}

func TestSweepMixedWindowStoresNothing(t *testing.T) {
	transport := &pagedBookTransport{books: map[int64][][]esi.MarketOrder{}, modified: map[[2]int64]string{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, region := range sweptRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 1}},
		{{OrderID: 2, TypeID: 34, IsBuyOrder: false, Price: 6.0, VolumeRemain: 1}},
	}
	// Page 2 answers from the window after page 1's.
	transport.modified[[2]int64{10000002, 1}] = "Tue, 10 Nov 2026 01:25:13 GMT"
	transport.modified[[2]int64{10000002, 2}] = "Tue, 10 Nov 2026 01:30:13 GMT"

	app.sweepRegionStats(ctx, &fetchBudget{left: 1000})
	if rows, err := q.ListMarketRegionStatsByRegion(ctx, 10000002); err != nil || len(rows) != 0 {
		t.Fatalf("a read from two windows stored %d rows (err %v), want none", len(rows), err)
	}
	if app.sweepBackedOff(10000002, time.Now()) {
		t.Fatal("a mixed read entered the failure backoff; it waits for the next rollover instead")
	}
}
