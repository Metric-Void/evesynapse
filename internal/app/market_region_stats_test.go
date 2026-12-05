package app

// Region stats platform tests: the whole-region sweep
// (aggregation from paged fixtures, cadence gate, writes of only
// the changed items, vanished-type cleanup, daily upsert), and the
// item page regions ribbon proven to render from stored rows
// with zero outbound calls.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/markethistory"
)

// regionBookTransport serves a mutable whole-region book the way
// ESI does: /markets/<region>/orders/ paged, X-Pages on every
// response. books maps region ID to its pages; tests rewrite the
// book between sweeps to watch rows appear and vanish.
type regionBookTransport struct {
	calls    atomic.Int64
	books    map[int64][][]esi.MarketOrder
	failWith int          // when >0, every page answers with this status
	failOnce atomic.Int64 // when >0, that page answers 404 once
}

func (s *regionBookTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.calls.Add(1)
	header := http.Header{"Content-Type": []string{"application/json"}}
	if s.failWith > 0 {
		return &http.Response{
			StatusCode: s.failWith,
			Header:     header,
			Body:       io.NopCloser(strings.NewReader(`{"error":"error limited"}`)),
		}, nil
	}
	var regionID int64
	if _, err := fmt.Sscanf(req.URL.Path, "/markets/%d/orders/", &regionID); err != nil {
		return &http.Response{
			StatusCode: http.StatusNotFound, Header: header,
			Body: io.NopCloser(strings.NewReader(`{"error":"unexpected path"}`)),
		}, nil
	}
	pages := s.books[regionID]
	page := 1
	fmt.Sscanf(req.URL.Query().Get("page"), "%d", &page)
	if p := s.failOnce.Load(); p > 0 && int64(page) == p && s.failOnce.CompareAndSwap(p, 0) {
		return &http.Response{
			StatusCode: http.StatusNotFound, Header: header,
			Body: io.NopCloser(strings.NewReader(`{"error":"page gone"}`)),
		}, nil
	}
	header.Set("X-Pages", fmt.Sprintf("%d", len(pages)))
	orders := []esi.MarketOrder{}
	if page >= 1 && page <= len(pages) {
		orders = pages[page-1]
	}
	raw, _ := json.Marshal(orders)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(string(raw))),
	}, nil
}

// markRegionFresh settles a region's sweep record to just now,
// so the sweep picker skips it -- tests use it to aim the sweep
// at one region at a time (and to prove a fresh region is never
// re-fetched).
func markRegionFresh(t *testing.T, q *db.Queries, regionID int64) {
	t.Helper()
	if err := q.UpsertMarketFetchState(context.Background(), db.UpsertMarketFetchStateParams{
		Kind: regionSweepKind(regionID), State: fetchStateOK,
		AttemptedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("mark region %d fresh: %v", regionID, err)
	}
}

// sweepUntilIdle runs one sweep pass with every region's failure
// backoff cleared (the backoff hold itself is pinned by its own
// tests): a pass reads each due region's whole book and stores it.
func sweepUntilIdle(t *testing.T, app *Application) {
	t.Helper()
	app.sweepPaceMu.Lock()
	for _, pace := range app.sweepPace {
		pace.nextAttempt = time.Time{}
	}
	app.sweepPaceMu.Unlock()
	if _, limited := app.sweepRegionStats(context.Background(), &fetchBudget{left: 1000}); limited {
		t.Fatal("sweep hit the error limit on a healthy stub")
	}
}

func TestRegionSweepStoresStatsAndCleansVanished(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()

	// Only The Forge is due; the other hubs are freshly swept.
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{
			{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 100},
			{OrderID: 2, TypeID: 34, IsBuyOrder: false, Price: 6.0, VolumeRemain: 200},
			{OrderID: 3, TypeID: 34, IsBuyOrder: true, Price: 4.0, VolumeRemain: 50},
			{OrderID: 4, TypeID: 34, IsBuyOrder: true, Price: 3.0, VolumeRemain: 60},
		},
		{
			{OrderID: 5, TypeID: 34, IsBuyOrder: false, Price: 7.0, VolumeRemain: 300},
			{OrderID: 6, TypeID: 35, IsBuyOrder: false, Price: 100.0, VolumeRemain: 10},
			{OrderID: 7, TypeID: 35, IsBuyOrder: true, Price: 90.0, VolumeRemain: 5},
			{OrderID: 9, TypeID: 36, IsBuyOrder: false, Price: 40.0, VolumeRemain: 3},
		},
	}

	sweepUntilIdle(t, app)
	stamp36 := func() time.Time {
		t.Helper()
		var at time.Time
		if err := conn.QueryRow(`SELECT updated_at FROM market_region_stats WHERE region_id = 10000002 AND type_id = 36`).Scan(&at); err != nil {
			t.Fatalf("read type 36 stats: %v", err)
		}
		return at
	}
	first36 := stamp36()

	rows, err := q.ListMarketRegionStatsByType(ctx, 34)
	if err != nil || len(rows) != 1 {
		t.Fatalf("stats for type 34: rows=%d err=%v, want 1", len(rows), err)
	}
	row := rows[0]
	if row.RegionID != 10000002 {
		t.Fatalf("type 34 stats in region %d, want The Forge", row.RegionID)
	}
	// Sells [5,6,7]: best 5, median 6, 9-in-10 band 7.
	if row.BestSell != 5.0 || row.TypicalSell != 6.0 || row.SellBand != 7.0 {
		t.Fatalf("type 34 sells: best %v typical %v band %v, want 5/6/7", row.BestSell, row.TypicalSell, row.SellBand)
	}
	if row.SellOrders != 3 || row.SellVolume != 600 {
		t.Fatalf("type 34 sell depth: %d orders / %d volume, want 3/600", row.SellOrders, row.SellVolume)
	}
	// Buys [4,3]: best 4, median 3.5, 9-in-10 band 3.
	if row.BestBuy != 4.0 || row.TypicalBuy != 3.5 || row.BuyBand != 3.0 {
		t.Fatalf("type 34 buys: best %v typical %v band %v, want 4/3.5/3", row.BestBuy, row.TypicalBuy, row.BuyBand)
	}
	if row.BuyOrders != 2 || row.BuyVolume != 110 {
		t.Fatalf("type 34 buy depth: %d orders / %d volume, want 2/110", row.BuyOrders, row.BuyVolume)
	}
	if row.UpdatedAt.IsZero() {
		t.Fatal("type 34 stats carry no updated_at")
	}

	// Daily snapshot written for today.
	daily, err := q.ListMarketRegionStatsDaily(ctx, db.ListMarketRegionStatsDailyParams{RegionID: 10000002, TypeID: 34})
	if err != nil || len(daily) != 1 {
		t.Fatalf("daily for type 34: rows=%d err=%v, want 1", len(daily), err)
	}
	if daily[0].TypicalSell != 6.0 {
		t.Fatalf("daily typical sell %v, want 6", daily[0].TypicalSell)
	}

	// A second cycle does not re-fetch a fresh region.
	callsBefore := transport.calls.Load()
	stored, limited := app.sweepRegionStats(ctx, &fetchBudget{left: 120})
	if limited || stored != 0 || transport.calls.Load() != callsBefore {
		t.Fatalf("fresh-region cycle: stored=%d limited=%v calls %d->%d, want 0/false/unchanged",
			stored, limited, callsBefore, transport.calls.Load())
	}

	// Type 35 vanishes from the book and type 34 changes; a re-sweep
	// (gate aged past) drops 35's live row, rewrites 34 (still one
	// daily row), and leaves unchanged 36 as it was.
	transport.books[10000002] = [][]esi.MarketOrder{
		{
			{OrderID: 8, TypeID: 34, IsBuyOrder: false, Price: 6.5, VolumeRemain: 10},
			{OrderID: 9, TypeID: 36, IsBuyOrder: false, Price: 40.0, VolumeRemain: 3},
		},
	}
	if err := q.UpsertMarketFetchState(ctx, db.UpsertMarketFetchStateParams{
		Kind: regionSweepKind(10000002), State: fetchStateOK,
		AttemptedAt: time.Now().Add(-2 * time.Hour).UTC(),
	}); err != nil {
		t.Fatalf("age sweep record: %v", err)
	}
	sweepUntilIdle(t, app)

	var live35 int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM market_region_stats WHERE region_id = 10000002 AND type_id = 35`).Scan(&live35); err != nil {
		t.Fatalf("count live type 35: %v", err)
	}
	if live35 != 0 {
		t.Fatalf("vanished type 35 still has %d live rows, want 0", live35)
	}
	daily34, err := q.ListMarketRegionStatsDaily(ctx, db.ListMarketRegionStatsDailyParams{RegionID: 10000002, TypeID: 34})
	if err != nil || len(daily34) != 1 {
		t.Fatalf("daily for type 34 after re-sweep: rows=%d err=%v, want still 1 (upsert by day)", len(daily34), err)
	}
	if daily34[0].TypicalSell != 6.5 {
		t.Fatalf("daily typical sell after re-sweep: %v, want 6.5", daily34[0].TypicalSell)
	}
	rows, err = q.ListMarketRegionStatsByType(ctx, 34)
	if err != nil || len(rows) != 1 || rows[0].TypicalSell != 6.5 {
		t.Fatalf("live stats after re-sweep: %+v err=%v, want typical sell 6.5", rows, err)
	}
	if again := stamp36(); !again.Equal(first36) {
		t.Errorf("unchanged type 36 was rewritten (updated_at %v -> %v), want it left as it was", first36, again)
	}
}

func TestRegionSweepErrorLimitStoresNothing(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}, failWith: 420}
	app, conn, q := buildCorpTestApp(t, transport)
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 1}},
	}

	stored, limited := app.sweepRegionStats(context.Background(), &fetchBudget{left: 120})
	if !limited || stored != 0 {
		t.Fatalf("error-limited sweep: stored=%d limited=%v, want 0/true", stored, limited)
	}
	var live int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM market_region_stats`).Scan(&live); err != nil {
		t.Fatalf("count live stats: %v", err)
	}
	if live != 0 {
		t.Fatalf("error-limited sweep stored %d rows, want 0", live)
	}
	// ESI recovers: the next pass reads the book again and stores.
	transport.failWith = 0
	sweepUntilIdle(t, app)
	rows, err := q.ListMarketRegionStatsByType(context.Background(), 34)
	if err != nil || len(rows) != 1 || rows[0].BestSell != 5.0 {
		t.Fatalf("stats after recovery: %+v err=%v, want best sell 5", rows, err)
	}
}

func TestAttachRegionStatsZeroOutbound(t *testing.T) {
	transport := &countingTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	dropStatPriceSeed(t, conn)
	ctx := context.Background()
	now := time.Now().UTC()
	// The table reads the engine's rows only: value (Mark), buy price
	// (Ask) and sells now for (Bid). A stats row alone is no price.
	for _, seed := range []struct {
		region          int64
		mark, ask, bid  float64
		buyRef, sellRef float64
		at              time.Time
	}{
		{10000002, 5.5, 5.2, 4.1, 4.6, 6.4, now.Add(-12 * time.Minute)},
		{10000042, 9.1, 9.4, 8.2, 8.5, 10.25, now.Add(-3 * time.Hour)},
	} {
		if _, err := app.db.ExecContext(ctx, `INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
			h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
			ask, bid, ask_best, bid_best) VALUES ($1, 34, $2, $3, $4, $5, $6, 0, 0, 0, 0.5, 0.5, 0.5, 3, 3, 10, 'medium', 'region_microstructure', $7, $6, $5, $6, $5)`,
			seed.region, seed.buyRef, seed.sellRef, seed.mark, seed.bid, seed.ask, seed.at); err != nil {
			t.Fatalf("seed item price %d: %v", seed.region, err)
		}
	}
	if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{RegionID: 10000030, TypeID: 34,
		BestSell: 7, TypicalSell: 7, SellBand: 7, SellOrders: 1, SellVolume: 1, UpdatedAt: now}); err != nil {
		t.Fatalf("seed stats: %v", err)
	}

	item := &marketItem{TypeID: 34, RegionID: 10000032}
	app.attachRegionStats(ctx, item)
	if got := transport.calls.Load(); got != 0 {
		t.Fatalf("ribbon attach made %d outbound calls, want 0", got)
	}
	if len(item.RegionStats) != len(marketRegions) {
		t.Fatalf("ribbon rows: %d, want one per hub region (%d)", len(item.RegionStats), len(marketRegions))
	}
	byRegion := map[int64]marketRegionStatRow{}
	for _, row := range item.RegionStats {
		byRegion[row.RegionID] = row
	}
	forge := byRegion[10000002]
	if !forge.HasData || forge.Value != esi.FormatISK(5.5) || forge.FillBuy != esi.FormatISK(5.2) || forge.FillSell != esi.FormatISK(4.1) || forge.Age != "12 minutes ago" {
		t.Fatalf("Forge ribbon row: %+v, want the engine's value, buy price and sells-now figures and a 12-minute age", forge)
	}
	metro := byRegion[10000042]
	if !metro.HasData || metro.Value != esi.FormatISK(9.1) || metro.FillBuy != esi.FormatISK(9.4) || metro.Age != "3 hours ago" {
		t.Fatalf("Metropolis ribbon row: %+v, want the engine's figures and a 3-hour age", metro)
	}
	if current := byRegion[10000032]; !current.Active || current.HasData {
		t.Fatalf("Sinq Laison row: %+v, want Active with no data yet", current)
	}
	if heimatar := byRegion[10000030]; heimatar.HasData || heimatar.Age != "" {
		t.Fatalf("Heimatar row: %+v, want the empty no-data state (a stats row alone is no price)", heimatar)
	}
}

func TestRibbonRendersStoredStats(t *testing.T) {
	transport := &marketStubTransport{}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	if _, err := conn.Exec(`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published) VALUES (34, 'Tritanium', 1, 1, 1)`); err != nil {
		t.Fatalf("seed SDE type: %v", err)
	}
	now := time.Now().UTC()
	for _, seed := range []struct {
		region         int64
		mark, ask, bid float64
		at             time.Time
	}{
		{10000002, 5.5, 6, 3.5, now.Add(-12 * time.Minute)},
		{10000042, 9.5, 10.25, 8.5, now.Add(-3 * time.Hour)},
	} {
		if _, err := conn.Exec(`INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
			h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
			ask, bid, ask_best, bid_best) VALUES ($1, 34, $2, $3, $4, $2, $3, 0, 0, 0, 0.5, 0.5, 0.5, 3, 3, 10, 'medium', 'region_microstructure', $5, $3, $2, $3, $2)`,
			seed.region, seed.bid, seed.ask, seed.mark, seed.at); err != nil {
			t.Fatalf("seed item price %d: %v", seed.region, err)
		}
	}

	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")
	code, body := getPage(t, app, cookie, "/market/?type=34")
	if code != http.StatusOK {
		t.Fatalf("item page: status %d", code)
	}
	mustContain(t, "/market/?type=34 ribbon", body,
		"Prices across the hub regions",
		esi.FormatISK(6.0)+" ISK",   // The Forge buy price, from the engine
		esi.FormatISK(10.25)+" ISK", // Metropolis buy price, from the engine
		"region=10000042",           // region rows link to that region's view
		"12 minutes ago",
		"No data yet", // regions a sweep has not covered yet
	)
}

func TestRegionSweepStoresAvgDailyVolume(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}

	// Type 34: seven recorded days ending today at 10..70, plus
	// an eighth row seven days back that the 7-day window must
	// leave out (9999 would poison the average if it leaked in).
	// Type 35: only three recorded days (90, 60, 30) -- the
	// average runs over the days present, not the calendar span.
	// Type 36: in the book but with no history at all -- 0.
	now := time.Now().UTC()
	seedHistory := func(typeID int64, dayOffset int, volume int64) {
		t.Helper()
		if err := q.UpsertMarketHistory(ctx, db.UpsertMarketHistoryParams{
			RegionID: 10000002, TypeID: typeID,
			Date:    now.AddDate(0, 0, -dayOffset).Format("2006-01-02"),
			Average: 10, Highest: 10, Lowest: 10, Volume: volume, OrderCount: 1,
		}); err != nil {
			t.Fatalf("seed history type %d: %v", typeID, err)
		}
	}
	for i, vol := range []int64{70, 60, 50, 40, 30, 20, 10} {
		seedHistory(34, i, vol)
	}
	seedHistory(34, 7, 9999)
	seedHistory(35, 0, 90)
	seedHistory(35, 1, 60)
	seedHistory(35, 2, 30)

	transport.books[10000002] = [][]esi.MarketOrder{
		{
			{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 100},
			{OrderID: 2, TypeID: 35, IsBuyOrder: false, Price: 100.0, VolumeRemain: 10},
			{OrderID: 3, TypeID: 36, IsBuyOrder: false, Price: 50.0, VolumeRemain: 10},
		},
	}
	sweepUntilIdle(t, app)

	rows, err := regionStats(q.ListMarketRegionStatsByRegion(ctx, 10000002))
	if err != nil {
		t.Fatalf("list region stats: %v", err)
	}
	byType := map[int64]db.MarketRegionStat{}
	for _, r := range rows {
		byType[r.TypeID] = r
	}
	close := func(got, want float64) bool {
		d := got - want
		return d < 1e-9 && d > -1e-9
	}
	if got := byType[34].AvgDailyVolume; !close(got, 40) {
		t.Fatalf("type 34 avg daily volume: %v, want 40 (mean of 10..70 over the newest 7 recorded days)", got)
	}
	if got := byType[35].AvgDailyVolume; !close(got, 60) {
		t.Fatalf("type 35 avg daily volume: %v, want 60 (mean over the 3 recorded days present)", got)
	}
	if got := byType[36].AvgDailyVolume; got != 0 {
		t.Fatalf("type 36 avg daily volume: %v, want 0 (no recorded history)", got)
	}
	// The stored figure must be the render-time window's figure:
	// markethistory.Window over the same rows agrees exactly.
	_, want, ok := markethistory.Window(app.recentHistoryRows(ctx, 10000002, 34, markethistory.ChartRows), 7)
	if !ok {
		t.Fatal("history window empty for seeded type 34")
	}
	if got := byType[34].AvgDailyVolume; !close(got, want) {
		t.Fatalf("stored avg %v disagrees with render-time historyWindow %v", got, want)
	}
}

// A sweep that fetches a type whose orders did not move verifies
// it without rewriting its stats: swept_at advances to the new
// sweep, updated_at keeps the last-changed time. The resident stat
// pack reads the new stamp too, so pricing keeps the own row as
// fresh instead of handing it to the estimate or the fallback.
func TestRegionSweepStampsUnchangedTypesAsVerified(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{
			{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 100},
		},
	}
	sweepUntilIdle(t, app)
	first, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: 10000002, TypeID: 34})
	if err != nil {
		t.Fatalf("read swept row: %v", err)
	}
	if first.SweptAt.IsZero() {
		t.Fatal("first sweep left swept_at unset")
	}

	// Rewind the verified stamps, load them into the resident stat
	// pack, and make The Forge due again (twice the gate old starts
	// at once). The book is unchanged.
	stale := time.Now().UTC().Add(-2 * time.Hour)
	if _, err := conn.ExecContext(ctx, `UPDATE market_region_stats SET swept_at = $1 WHERE region_id = 10000002 AND type_id = 34`, stale); err != nil {
		t.Fatalf("rewind swept_at: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE market_region_sweeps SET swept_at = $1 WHERE region_id = 10000002`, stale); err != nil {
		t.Fatalf("rewind region stamp: %v", err)
	}
	if err := app.buildStatPack(ctx); err != nil {
		t.Fatalf("build stat pack: %v", err)
	}
	if err := q.UpsertMarketFetchState(ctx, db.UpsertMarketFetchStateParams{
		Kind: regionSweepKind(10000002), State: fetchStateOK, AttemptedAt: time.Now().UTC().Add(-11 * time.Minute),
	}); err != nil {
		t.Fatalf("make Forge due: %v", err)
	}
	sweepUntilIdle(t, app)

	second, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: 10000002, TypeID: 34})
	if err != nil {
		t.Fatalf("read re-swept row: %v", err)
	}
	if !second.UpdatedAt.Equal(first.UpdatedAt) {
		t.Errorf("unchanged sweep moved updated_at: %v, want the last-changed %v", second.UpdatedAt, first.UpdatedAt)
	}
	if age := time.Since(second.SweptAt); age < 0 || age > time.Minute {
		t.Errorf("unchanged sweep left swept_at %v old, want a fresh verification stamp", age)
	}
	packs, err := app.loadStatPacks(ctx, 10000002, []int64{34})
	if err != nil {
		t.Fatalf("load stat packs: %v", err)
	}
	if own := packs[34].Own; own == nil {
		t.Fatal("stat pack lost the swept row")
	} else if age := time.Since(own.SweptAt); age < 0 || age > time.Minute {
		t.Errorf("stat pack kept swept_at %v old after an unchanged sweep, want the new sweep's stamp", age)
	}
}

// The hub sweep reads each region once per ESI market window (five
// minutes): stats younger than the gate are left alone, and a region
// past the gate waits for the window to roll over before it starts.
// The constant itself is pinned so a drift fails here first.
func TestRegionSweepWaitsForTheGateAndTheWindowRollover(t *testing.T) {
	if regionSweepGate != 5*time.Minute {
		t.Fatalf("regionSweepGate = %v, want 5m", regionSweepGate)
	}

	transport := &pagedBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()

	stamp := func(at time.Time) {
		t.Helper()
		if err := q.UpsertMarketFetchState(ctx, db.UpsertMarketFetchStateParams{
			Kind: regionSweepKind(10000002), State: fetchStateOK, AttemptedAt: at,
		}); err != nil {
			t.Fatalf("stamp Forge sweep record: %v", err)
		}
	}
	window := func(expiredAgo time.Duration) {
		exp := time.Now().Add(-expiredAgo)
		app.hubBooksMu.Lock()
		app.hubWindows = map[int64]esiWindow{10000002: {lastModified: exp.Add(-5 * time.Minute), expires: exp}}
		app.hubBooksMu.Unlock()
	}
	sweep := func() []int64 {
		t.Helper()
		transport.drainRequests()
		if _, limited := app.sweepRegionStats(ctx, &fetchBudget{left: 1000}); limited {
			t.Fatal("sweep hit the error limit on a healthy stub")
		}
		return transport.pagesFor(10000002)
	}

	// Every other hub is fresh; only The Forge's age is in play.
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 100}},
	}

	// 2 minutes old: inside the gate, nothing is fetched.
	stamp(time.Now().UTC().Add(-2 * time.Minute))
	if pages := sweep(); len(pages) != 0 {
		t.Fatalf("2-minute-old stats were re-swept: fetched pages %v", pages)
	}
	// Past the gate but in the middle of ESI's window: it waits.
	stamp(time.Now().UTC().Add(-6 * time.Minute))
	window(2*time.Minute + 30*time.Second)
	if pages := sweep(); len(pages) != 0 {
		t.Fatalf("a sweep started mid-window: fetched pages %v", pages)
	}
	// Just after the window rolled over: the sweep runs.
	window(10 * time.Second)
	if pages := sweep(); len(pages) == 0 {
		t.Fatal("a due region was not swept just after the window rollover")
	}
}

// The station leaderboard
// distilled from the staged book is written batched alongside
// the other sweep outputs; the stored rows are the per-location
// order counts and open values the leaderboard page ranks by.
func TestRegionSweepStoresStationLeaderboard(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()

	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	orders := []esi.MarketOrder{
		{OrderID: 1, TypeID: 34, LocationID: 60003760, IsBuyOrder: false, Price: 5.0, VolumeRemain: 100},
		{OrderID: 2, TypeID: 34, LocationID: 60003760, IsBuyOrder: true, Price: 4.0, VolumeRemain: 50},
		{OrderID: 3, TypeID: 34, LocationID: 60003761, IsBuyOrder: false, Price: 6.0, VolumeRemain: 10},
		{OrderID: 4, TypeID: 35, LocationID: 60003761, IsBuyOrder: false, Price: 100.0, VolumeRemain: 2},
		// Type 36: 10 normal sells at 100 ISK (station 60003760), plus one
		// low outlier (1 ISK) and one joke sell (1B ISK x 100 = 100B ISK)
		// at 60003761. Low90 and High90 are both 100, so both outliers
		// count as open orders on 60003761 but add 0 to its open value.
		{OrderID: 101, TypeID: 36, LocationID: 60003761, IsBuyOrder: false, Price: 1.0, VolumeRemain: 50},
		{OrderID: 112, TypeID: 36, LocationID: 60003761, IsBuyOrder: false, Price: 1_000_000_000.0, VolumeRemain: 100},
	}
	for i := int64(0); i < 10; i++ {
		orders = append(orders, esi.MarketOrder{
			OrderID: 102 + i, TypeID: 36, LocationID: 60003760, IsBuyOrder: false, Price: 100.0, VolumeRemain: 1,
		})
	}
	transport.books[10000002] = [][]esi.MarketOrder{orders}

	sweepUntilIdle(t, app)

	rows, err := q.ListMarketStationLeaderboardByValue(ctx, db.ListMarketStationLeaderboardByValueParams{
		RegionIds: []int64{10000002},
		RowLimit:  100,
	})
	if err != nil {
		t.Fatalf("list leaderboard: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("leaderboard rows = %+v, want one per location", rows)
	}
	// Value-descending order puts Jita (1700 ISK) ahead of 60003761 (260 ISK)
	// because the 100B joke order at 60003761 sits outside Low90..High90.
	if rows[0].LocationID != 60003760 || rows[1].LocationID != 60003761 {
		t.Fatalf("leaderboard order = [%d, %d], want [60003760, 60003761]", rows[0].LocationID, rows[1].LocationID)
	}
	jita := rows[0]
	if jita.SellOrders != 11 || jita.BuyOrders != 1 || jita.OpenOrders != 12 || jita.SellValue != 1500 || jita.BuyValue != 200 || jita.OpenValue != 1700 {
		t.Errorf("station 60003760 = %+v, want 11 sell / 1 buy (12 open), 1500 / 200 (1700 open)", jita)
	}
	other := rows[1]
	if other.SellOrders != 4 || other.BuyOrders != 0 || other.OpenOrders != 4 || other.SellValue != 260 || other.BuyValue != 0 || other.OpenValue != 260 {
		t.Errorf("station 60003761 = %+v, want 4 sells / 0 buys (4 open), 260 / 0 (260 open; out-of-band orders excluded from value)", other)
	}
}

// TestStationLeaderboardExcludesNPCAndThinBookOutliers verifies that
// 365-day NPC-seeded orders do not count toward station rankings and
// that thin-book outlier prices (fewer than 10 orders, where Low90 to
// High90 trims nothing on its own) cannot push a minor station past a
// trading hub.
func TestStationLeaderboardExcludesNPCAndThinBookOutliers(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()

	const forge, metropolis = int64(10000002), int64(10000042)
	for _, region := range marketRegions {
		if region.ID != forge && region.ID != metropolis {
			markRegionFresh(t, q, region.ID)
		}
	}
	// The Forge: Jita 4-4 has normal player sells for type 34 (10 ISK)
	// and type 35 (100 ISK).
	transport.books[forge] = [][]esi.MarketOrder{{
		{OrderID: 1, TypeID: 34, LocationID: 60003760, Price: 10, VolumeRemain: 100, Duration: 90},
		{OrderID: 2, TypeID: 35, LocationID: 60003760, Price: 100, VolumeRemain: 50, Duration: 90},
	}}
	// Metropolis:
	// - Station 60004588 has an NPC-seeded 365-day BPO order worth 75T ISK.
	// - Station 60004589 has a thin 3-order book on type 34 with one 10B joke sell,
	//   plus a single-order 10B joke sell on type 35 (checked against The Forge median).
	transport.books[metropolis] = [][]esi.MarketOrder{{
		{OrderID: 10, TypeID: 999, LocationID: 60004588, Price: 75_000_000_000, VolumeRemain: 1000, Duration: 365},
		{OrderID: 11, TypeID: 34, LocationID: 60004589, Price: 10, VolumeRemain: 10, Duration: 90},
		{OrderID: 12, TypeID: 34, LocationID: 60004589, Price: 11, VolumeRemain: 10, Duration: 90},
		{OrderID: 13, TypeID: 34, LocationID: 60004589, Price: 10_000_000_000, VolumeRemain: 5, Duration: 90},
		{OrderID: 14, TypeID: 35, LocationID: 60004589, Price: 10_000_000_000, VolumeRemain: 1, Duration: 90},
	}}

	// Sweep Forge first so its held book is populated, then Metropolis.
	markRegionFresh(t, q, metropolis)
	sweepUntilIdle(t, app)
	if _, err := app.db.ExecContext(ctx, `DELETE FROM market_fetch_state WHERE kind = $1`, regionSweepKind(metropolis)); err != nil {
		t.Fatalf("unmark metropolis: %v", err)
	}
	sweepUntilIdle(t, app)

	rows, err := q.ListMarketStationLeaderboardByValue(ctx, db.ListMarketStationLeaderboardByValueParams{
		RegionIds: []int64{forge, metropolis},
		RowLimit:  10,
	})
	if err != nil {
		t.Fatalf("list leaderboard: %v", err)
	}
	// NPC-only station 60004588 must be absent; Jita (6000 ISK) must outrank 60004589 (210 ISK).
	if len(rows) != 2 {
		t.Fatalf("leaderboard rows = %+v, want 2 player-order stations", rows)
	}
	if rows[0].LocationID != 60003760 || rows[0].OpenValue != 6000 {
		t.Errorf("top station = %+v, want Jita 60003760 with open_value 6000", rows[0])
	}
	if rows[1].LocationID != 60004589 || rows[1].OpenOrders != 4 || rows[1].OpenValue != 210 {
		t.Errorf("second station = %+v, want 60004589 with 4 open orders and open_value 210", rows[1])
	}
}

// The swept set is the five hubs plus the global market
// region -- and the global market is not a hub: it must
// never leak into the regions the pages offer as places.
func TestSweptRegionsIncludeGlobalMarket(t *testing.T) {
	seen := map[int64]bool{}
	for _, r := range sweptRegions {
		seen[r.ID] = true
	}
	for _, hub := range marketRegions {
		if !seen[hub.ID] {
			t.Errorf("swept regions missing hub %d", hub.ID)
		}
		if hub.ID == globalMarketRegion {
			t.Errorf("global market region %d listed among the hub regions", hub.ID)
		}
	}
	if !seen[globalMarketRegion] {
		t.Errorf("swept regions missing the global market region %d", globalMarketRegion)
	}
	if len(sweptRegions) != len(marketRegions)+1 {
		t.Errorf("swept regions = %d, want the hubs plus the global market (%d)", len(sweptRegions), len(marketRegions)+1)
	}
}

// A type the engine prices only on the global market (PLEX's
// shape) fills every hub row of the item page's regions table from
// that row, labeled as the global market's figures -- not "no data
// yet" at every hub for the one market the type trades on.
func TestAttachRegionStatsGlobalMarketFill(t *testing.T) {
	transport := &countingTransport{}
	app, _, _ := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := app.db.ExecContext(ctx, `INSERT INTO market_item_prices (region_id, type_id, buy, sell, mark, raw_best_buy, raw_best_sell,
		h_sell, h_buy, h_mid, flow_alpha, sell_trust, buy_trust, sell_near_orders, buy_near_orders, daily_volume_14d, confidence, source, updated_at,
		ask, bid, ask_best, bid_best) VALUES ($1, 44992, 4900000, 5000000, 4950000, 4800000, 5100000, 0, 0, 0, 0.5, 0.5, 0.5, 3, 3, 10, 'medium', 'region_microstructure', $2,
		5100000, 4800000, 5100000, 4800000)`, globalMarketRegion, now.Add(-20*time.Minute)); err != nil {
		t.Fatalf("seed global item price: %v", err)
	}
	item := &marketItem{TypeID: 44992, RegionID: 10000002}
	app.attachRegionStats(ctx, item)
	if len(item.RegionStats) != len(marketRegions) {
		t.Fatalf("ribbon rows: %d, want one per hub region (%d)", len(item.RegionStats), len(marketRegions))
	}
	for _, row := range item.RegionStats {
		if !row.HasData {
			t.Errorf("hub row %d: no data, want the global book's figures", row.RegionID)
			continue
		}
		if row.Value != esi.FormatISK(4950000) || row.FillBuy != esi.FormatISK(5100000) || row.FillSell != esi.FormatISK(4800000) {
			t.Errorf("hub row %d: %q/%q/%q, want the global row's value, buy price and sells-now figures", row.RegionID, row.Value, row.FillBuy, row.FillSell)
		}
		if row.Source != "Global PLEX market" {
			t.Errorf("hub row %d: source %q, want the global market label", row.RegionID, row.Source)
		}
		if row.Age != "20 minutes ago" {
			t.Errorf("hub row %d: age %q, want the global row's age", row.RegionID, row.Age)
		}
	}
}

// A page that goes missing mid-read means ESI's book changed under
// the read: nothing is stored, and the next pass reads the whole
// book again and stores every item.
func TestRegionSweepRereadsAfterAMissingPage(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	var book [][]esi.MarketOrder
	for i := int64(0); i < 10; i++ {
		book = append(book, []esi.MarketOrder{{OrderID: 1 + i, TypeID: 1000 + i, Price: 5, VolumeRemain: 1, LocationID: 60003760, SystemID: 30000142}})
	}
	transport.books[10000002] = book
	transport.failOnce.Store(5)

	count := func() int {
		t.Helper()
		var types int
		if err := app.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM market_region_stats WHERE region_id = 10000002`).Scan(&types); err != nil {
			t.Fatal(err)
		}
		return types
	}
	if _, limited := app.sweepRegionStats(ctx, &fetchBudget{left: 1000}); limited {
		t.Fatal("limited on a 404")
	}
	if n := count(); n != 0 {
		t.Fatalf("a read with a missing page stored %d types, want 0", n)
	}
	sweepUntilIdle(t, app)
	if n := count(); n != 10 {
		t.Fatalf("stored %d types, want all 10 pages' types", n)
	}
}

// The stat pack's trend figures (schema 101) come from the daily
// rows inside the sweep: each change compares against the newest
// daily row inside its window, a type with no row in a window reads
// NULL, and volatility stays NULL under seven daily returns.
func TestRegionSweepStoresStatPackTrends(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	now := time.Now().UTC()
	seedDay := func(typeID int64, dayOffset int, sell float64) {
		t.Helper()
		if err := q.UpsertMarketRegionStatDaily(ctx, db.UpsertMarketRegionStatDailyParams{
			RegionID: 10000002, TypeID: typeID,
			Day:         now.AddDate(0, 0, -dayOffset).Format("2006-01-02"),
			TypicalSell: sell, BestSell: sell, SellOrders: 1,
		}); err != nil {
			t.Fatalf("seed daily type %d: %v", typeID, err)
		}
	}
	// Type 34 now sells at 10: 8 a day back (+25%; 7-day average 9),
	// 5 a week back (+100%), 20 a month back (-50%).
	// Type 35 has only a row 20 days back, outside every comparison window.
	seedDay(34, 1, 8)
	seedDay(34, 7, 5)
	seedDay(34, 30, 20)
	seedDay(35, 20, 50)

	transport.books[10000002] = [][]esi.MarketOrder{{
		{OrderID: 1, TypeID: 34, Price: 10, VolumeRemain: 100},
		{OrderID: 2, TypeID: 35, Price: 50, VolumeRemain: 100},
	}}
	sweepUntilIdle(t, app)

	got, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: 10000002, TypeID: 34})
	if err != nil {
		t.Fatalf("read type 34: %v", err)
	}
	for name, c := range map[string]struct {
		v    sql.NullFloat64
		want float64
	}{"1d": {got.SellChg1d, 25}, "7d": {got.SellChg7d, 100}, "30d": {got.SellChg30d, -50}} {
		if !c.v.Valid || c.v.Float64 < c.want-1e-9 || c.v.Float64 > c.want+1e-9 {
			t.Errorf("type 34 sell change %s = %+v, want %v", name, c.v, c.want)
		}
	}
	if got.SellAvg7d < 9-1e-9 || got.SellAvg7d > 9+1e-9 {
		t.Errorf("type 34 sell_avg_7d = %v, want 9", got.SellAvg7d)
	}
	if got.BuyChg1d.Valid || got.Volatility30d.Valid {
		t.Errorf("type 34: buy change %+v / volatility %+v, want NULL", got.BuyChg1d, got.Volatility30d)
	}
	other, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: 10000002, TypeID: 35})
	if err != nil {
		t.Fatalf("read type 35: %v", err)
	}
	if other.SellChg1d.Valid || other.SellChg7d.Valid || other.SellChg30d.Valid {
		t.Errorf("type 35 changes = %+v %+v %+v, want NULL (no row in any window)", other.SellChg1d, other.SellChg7d, other.SellChg30d)
	}
}

// The change feed (schema 106) compares the 7-day traded median against
// the 30-day traded median from market_history, enforces the shared
// ISK/day and trades/day floors, and scales the move threshold by hub.
func TestRegionSweepDetectsMarketChanges(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	const (
		forge  int64 = 10000002
		domain int64 = 10000043
	)
	for _, region := range marketRegions {
		if region.ID != forge && region.ID != domain {
			markRegionFresh(t, q, region.ID)
		}
	}
	now := time.Now().UTC()
	dayStr := func(offset int) string { return now.AddDate(0, 0, -offset).Format("2006-01-02") }
	today := dayStr(0)

	seedHist := func(regionID, typeID int64, offset int, avg float64, vol, orders int64) {
		t.Helper()
		if err := q.UpsertMarketHistory(ctx, db.UpsertMarketHistoryParams{
			RegionID: regionID, TypeID: typeID, Date: dayStr(offset),
			Average: avg, Highest: avg, Lowest: avg, Volume: vol, OrderCount: orders,
		}); err != nil {
			t.Fatalf("seed history: %v", err)
		}
	}
	// The trigger is the 7-day moving average against the 30-day one
	// (schema 220); a step 7 days back puts MA7 fully at the new level.
	// Forge:
	//  - type 34: 100 -> 150, MA7 150 vs MA30 112.07 (+33.8%), 150M ISK/day -> recorded
	//  - type 35: 100 -> 103 (+2.3%) -> below 10% Forge threshold
	//  - type 36: 100 -> 150, 5M ISK/day -> below 100M Forge floor
	// Domain (20M ISK/day floor, 15% threshold):
	//  - type 37: 100 -> 112 (+8.8%) -> below 15% Domain threshold
	//  - type 38: 100 -> 125, MA7 125 vs MA30 106.03 (+17.9%) -> recorded
	for d := 29; d >= 1; d-- {
		p34, p35, p36 := 100.0, 100.0, 100.0
		p37, p38 := 100.0, 100.0
		if d <= 7 {
			p34, p35, p36 = 150.0, 103.0, 150.0
			p37, p38 = 112.0, 125.0
		}
		seedHist(forge, 34, d, p34, 1_200_000, 20)
		seedHist(forge, 35, d, p35, 1_600_000, 20)
		seedHist(forge, 36, d, p36, 40_000, 20)
		seedHist(forge, 39, d, 150, 1_200_000, 20) // flat, traded; its only buy order is a joke bid
		seedHist(domain, 37, d, p37, 300_000, 15)
		seedHist(domain, 38, d, p38, 300_000, 15)
	}
	var forgeBook, domainBook []esi.MarketOrder
	for i := int64(0); i < 6; i++ {
		forgeBook = append(forgeBook,
			esi.MarketOrder{OrderID: 100 + i, TypeID: 34, Price: 150, VolumeRemain: 1000},
			esi.MarketOrder{OrderID: 200 + i, TypeID: 35, Price: 103, VolumeRemain: 1000},
			esi.MarketOrder{OrderID: 300 + i, TypeID: 36, Price: 150, VolumeRemain: 1000},
			esi.MarketOrder{OrderID: 600 + i, TypeID: 39, Price: 150, VolumeRemain: 1000, LocationID: 60003760, SystemID: 30000142},
		)
		domainBook = append(domainBook,
			esi.MarketOrder{OrderID: 400 + i, TypeID: 37, Price: 112, VolumeRemain: 1000},
			esi.MarketOrder{OrderID: 500 + i, TypeID: 38, Price: 125, VolumeRemain: 1000},
		)
	}
	forgeBook = append(forgeBook, esi.MarketOrder{OrderID: 699, TypeID: 39, Price: 1.04, VolumeRemain: 1000, IsBuyOrder: true, Range: "region", LocationID: 60003760, SystemID: 30000142})
	transport.books[forge] = [][]esi.MarketOrder{forgeBook}
	transport.books[domain] = [][]esi.MarketOrder{domainBook}
	sweepUntilIdle(t, app)

	forgeRows, err := q.ListMarketChangesForRegion(ctx, db.ListMarketChangesForRegionParams{
		RowLimit: 100,
		RegionID: forge, Since: today, MinIsk: 100_000_000, MinTrades: 10,
	})
	if err != nil {
		t.Fatalf("list forge changes: %v", err)
	}
	// A joke bid (1.04 ISK under a 150 ISK item) is no buyer: the feed
	// reports the empty buy side, and no spread percentage is stored
	// for it (the 248,666,566.7% Reinforcer II case).
	var priceUps, buyGaps int
	for _, r := range forgeRows {
		switch {
		case r.TypeID == 34 && r.Kind == "price_up" && math.Abs(r.Before-3250.0/29) <= 1e-6 && math.Abs(r.After-150) <= 1e-6:
			priceUps++
		case r.TypeID == 39 && r.Kind == "buy_gap" && math.Abs(r.After-1.04) <= 1e-9:
			buyGaps++
		default:
			t.Errorf("unexpected forge change %+v", r)
		}
	}
	if priceUps != 1 || buyGaps != 1 {
		t.Fatalf("forge changes = %+v, want a price_up for type 34 (MA30 112.07 to MA7 150) and a buy_gap for type 39", forgeRows)
	}
	if st, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: forge, TypeID: 39}); err != nil || st.SpreadPct.Valid {
		t.Fatalf("type 39 spread_pct = %+v (%v), want none stored for a joke bid", st.SpreadPct, err)
	}

	domainRows, err := q.ListMarketChangesForRegion(ctx, db.ListMarketChangesForRegionParams{
		RowLimit: 100,
		RegionID: domain, Since: today, MinIsk: 20_000_000, MinTrades: 10,
	})
	if err != nil {
		t.Fatalf("list domain changes: %v", err)
	}
	if len(domainRows) != 1 || domainRows[0].TypeID != 38 || domainRows[0].Kind != "price_up" || math.Abs(domainRows[0].Before-3075.0/29) > 1e-6 || math.Abs(domainRows[0].After-125) > 1e-6 {
		t.Fatalf("domain changes = %+v, want one price_up for type 38, MA30 106.03 to MA7 125", domainRows)
	}
}

// TestRegionSweepStoresStationHeat: a sweep whose station bests
// move against the book logs one beat per side (schema 120), and
// the stored heat count follows; an unchanged book logs nothing.
func TestRegionSweepStoresStationHeat(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, region := range marketRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	book := func(sell, buy float64) [][]esi.MarketOrder {
		return [][]esi.MarketOrder{{
			{OrderID: 1, TypeID: 34, LocationID: 60003760, IsBuyOrder: false, Price: sell, VolumeRemain: 100},
			{OrderID: 2, TypeID: 34, LocationID: 60003760, IsBuyOrder: true, Price: buy, VolumeRemain: 50},
		}}
	}
	beats := func() int64 {
		t.Helper()
		var n int64
		if err := conn.QueryRow(`SELECT COUNT(*) FROM market_best_beats WHERE location_id = 60003760 AND type_id = 34`).Scan(&n); err != nil {
			t.Fatalf("count beats: %v", err)
		}
		return n
	}
	heat := func(isBuy int64) int64 {
		t.Helper()
		var n int64
		err := conn.QueryRow(`SELECT beats_12h FROM market_station_heat WHERE location_id = 60003760 AND type_id = 34 AND is_buy_order = $1`, isBuy).Scan(&n)
		if err == sql.ErrNoRows {
			return -1
		}
		if err != nil {
			t.Fatalf("read heat: %v", err)
		}
		return n
	}
	resweep := func() {
		t.Helper()
		if err := q.UpsertMarketFetchState(ctx, db.UpsertMarketFetchStateParams{
			Kind: regionSweepKind(10000002), State: fetchStateOK,
			AttemptedAt: time.Now().Add(-2 * time.Hour).UTC(),
		}); err != nil {
			t.Fatalf("age sweep record: %v", err)
		}
		sweepUntilIdle(t, app)
	}

	// The first sweep sets the bests; nothing was there to beat.
	transport.books[10000002] = book(5.0, 4.0)
	sweepUntilIdle(t, app)
	if got := beats(); got != 0 {
		t.Fatalf("beats after the first sweep = %d, want 0", got)
	}

	// The best sell drops and the best buy rises: one beat a side.
	transport.books[10000002] = book(4.5, 4.25)
	resweep()
	if got := beats(); got != 2 {
		t.Fatalf("beats after the second sweep = %d, want 2", got)
	}
	if got := heat(0); got != 1 {
		t.Fatalf("sell heat = %d, want 1", got)
	}
	if got := heat(1); got != 1 {
		t.Fatalf("buy heat = %d, want 1", got)
	}

	// An unchanged book beats nothing new; the counts hold.
	resweep()
	if got := beats(); got != 2 {
		t.Fatalf("beats after an unchanged sweep = %d, want 2", got)
	}
	if got := heat(0); got != 1 {
		t.Fatalf("sell heat after an unchanged sweep = %d, want 1", got)
	}
}

// expireSweepBackoff moves a region's in-memory backoff expiry
// into the past, so a test can watch the region try again without
// waiting out the real wait.
func expireSweepBackoff(app *Application, regionID int64) {
	app.sweepPaceMu.Lock()
	defer app.sweepPaceMu.Unlock()
	if pace := app.sweepPace[regionID]; pace != nil {
		pace.nextAttempt = time.Now().Add(-time.Minute)
	}
}

// A region whose page fails is not fetched again until its
// backoff expires, spends no fetch allowance while it waits, and
// is fetched (and clears its backoff) once the wait is over.
func TestRegionSweepBackoffHoldsRegionUntilExpiry(t *testing.T) {
	transport := &regionBookTransport{books: map[int64][][]esi.MarketOrder{}, failWith: 500}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, region := range sweptRegions {
		if region.ID != 10000002 {
			markRegionFresh(t, q, region.ID)
		}
	}
	transport.books[10000002] = [][]esi.MarketOrder{
		{{OrderID: 1, TypeID: 34, IsBuyOrder: false, Price: 5.0, VolumeRemain: 1}},
	}

	if stored, limited := app.sweepRegionStats(ctx, &fetchBudget{left: 1000}); stored != 0 || limited {
		t.Fatalf("failing sweep: stored=%d limited=%v, want 0/false", stored, limited)
	}
	if !app.sweepBackedOff(10000002, time.Now()) {
		t.Fatal("region is not in backoff after a failed page")
	}
	calls := transport.calls.Load()
	if calls == 0 {
		t.Fatal("failing sweep made no fetch at all")
	}

	// Still inside the backoff: no fetch, no allowance spent.
	budget := &fetchBudget{left: 100}
	if stored, limited := app.sweepRegionStats(ctx, budget); stored != 0 || limited {
		t.Fatalf("backed-off sweep: stored=%d limited=%v, want 0/false", stored, limited)
	}
	if got := transport.calls.Load(); got != calls {
		t.Fatalf("backed-off region was fetched again: calls %d -> %d", calls, got)
	}
	if budget.left != 100 {
		t.Fatalf("backed-off region spent fetch allowance: left=%d, want 100", budget.left)
	}

	// The route recovers and the wait expires: the region is
	// fetched, completes, and its backoff is cleared.
	transport.failWith = 0
	expireSweepBackoff(app, 10000002)
	sweepUntilIdle(t, app)
	if got := transport.calls.Load(); got <= calls {
		t.Fatalf("region was not fetched after its backoff expired: calls stuck at %d", got)
	}
	if app.sweepBackedOff(10000002, time.Now()) {
		t.Fatal("region is still in backoff after a successful page")
	}
	rows, err := q.ListMarketRegionStatsByType(ctx, 34)
	if err != nil || len(rows) != 1 || rows[0].BestSell != 5.0 {
		t.Fatalf("stats after backoff recovery: %+v err=%v, want best sell 5", rows, err)
	}
}

// Consecutive failures lengthen the wait (doubling from five
// minutes, capped at thirty) and a successful page resets it.
func TestRegionSweepBackoffDoublesAndResets(t *testing.T) {
	want := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	for failures, w := range want {
		if got := sweepBackoffDelay(failures + 1); got != w {
			t.Errorf("sweepBackoffDelay(%d) = %v, want %v", failures+1, got, w)
		}
	}

	app := &Application{}
	now := time.Now()
	if got := app.noteSweepPageFailure(10000002, now); got != 5*time.Minute {
		t.Fatalf("first failure waits %v, want 5m", got)
	}
	if got := app.noteSweepPageFailure(10000002, now); got != 10*time.Minute {
		t.Fatalf("second failure waits %v, want 10m", got)
	}
	if !app.sweepBackedOff(10000002, now.Add(9*time.Minute)) {
		t.Error("region is not backed off 9m after its second failure")
	}
	if app.sweepBackedOff(10000002, now.Add(11*time.Minute)) {
		t.Error("region is still backed off 11m after its second failure")
	}
	app.noteSweepPageSuccess(10000002)
	if app.sweepBackedOff(10000002, now) {
		t.Error("region is still backed off after a successful page")
	}
	if got := app.noteSweepPageFailure(10000002, now); got != 5*time.Minute {
		t.Fatalf("failure after a success waits %v, want the 5m base again", got)
	}
}

// After a failed page the region's window drops to one page, and
// a window that lands clean steps it back toward the full window.
func TestRegionSweepWindowDropsAndRecovers(t *testing.T) {
	if got := (&Application{}).sweepWindow(10000002); got != sweepPageWindow {
		t.Fatalf("untouched region window = %d, want %d", got, sweepPageWindow)
	}
	app := &Application{}
	app.noteSweepPageFailure(10000002, time.Now())
	if got := app.sweepWindow(10000002); got != 1 {
		t.Fatalf("window after a failed page = %d, want 1", got)
	}
	app.noteSweepWindowClean(10000002)
	if got := app.sweepWindow(10000002); got != 2 {
		t.Fatalf("window after a clean window = %d, want 2 (stepping back toward %d)", got, sweepPageWindow)
	}
	for app.sweepWindow(10000002) < sweepPageWindow {
		app.noteSweepWindowClean(10000002)
	}
	app.noteSweepWindowClean(10000002)
	if got := app.sweepWindow(10000002); got != sweepPageWindow {
		t.Fatalf("window grew past the full window: %d, want %d", got, sweepPageWindow)
	}
}

// TestDailyStatsPruneKeeps400Days pins the daily stat window: a prune
// drops a region's rows older than 400 days and keeps younger ones,
// and never touches another region's rows.
func TestDailyStatsPruneKeeps400Days(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &countingTransport{})
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	day := func(back int) string { return now.AddDate(0, 0, -back).Format("2006-01-02") }
	for _, r := range []struct {
		region int64
		day    string
	}{{10000002, day(399)}, {10000002, day(401)}, {10000043, day(500)}} {
		if _, err := app.db.ExecContext(ctx, `INSERT INTO market_region_stats_daily (region_id, type_id, day) VALUES ($1, 34, $2)`, r.region, r.day); err != nil {
			t.Fatalf("seed daily row: %v", err)
		}
	}
	if err := pruneDailyStats(ctx, q, 10000002, now); err != nil {
		t.Fatalf("pruneDailyStats: %v", err)
	}
	var kept []string
	rows, err := app.db.QueryContext(ctx, `SELECT region_id || ':' || day FROM market_region_stats_daily ORDER BY region_id, day`)
	if err != nil {
		t.Fatalf("read daily rows: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatalf("scan: %v", err)
		}
		kept = append(kept, k)
	}
	want := []string{"10000002:" + day(399), "10000043:" + day(500)}
	if strings.Join(kept, ",") != strings.Join(want, ",") {
		t.Fatalf("daily rows after prune = %v, want %v", kept, want)
	}
}
