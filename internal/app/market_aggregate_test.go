package app

import (
	"context"
	"errors"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// TestAggregateFiguresAreTheUnionOfOrders pins the made-up regions'
// figures: Universe's are the statistics over the union of the
// regions' orders, its top orders keep their stations, Trade hubs
// keeps only the orders at each region's hub station, and the source
// books are not changed.
func TestAggregateFiguresAreTheUnionOfOrders(t *testing.T) {
	order := func(id int64, price float64, loc int64, buy bool) esi.MarketOrder {
		return esi.MarketOrder{OrderID: id, TypeID: 34, Price: price, VolumeRemain: 10, LocationID: loc, IsBuyOrder: buy}
	}
	forge := newHubBook([][]esi.MarketOrder{{order(1, 5, 60003760, false), order(2, 6, 60000001, false), order(3, 3, 60003760, true)}})
	domain := newHubBook([][]esi.MarketOrder{{order(4, 4, 60008494, false), order(5, 100, 60000002, false), order(6, 2, 60000002, true)}})
	books := map[int64]*hubBook{10000002: forge, 10000043: domain}

	// The typical leaves the 100 ISK ask out (trimSide); Far keeps it.
	st, top := typeFigures(aggregateBook(books, false).types[34], typeAnchors{}, 1)
	if st.sell.Median != 5 || st.sell.Best != 4 || st.sell.Far != 100 || st.sell.Orders != 4 {
		t.Errorf("Universe sell side = median %v best %v far %v orders %d, want 5, 4, 100, 4", st.sell.Median, st.sell.Best, st.sell.Far, st.sell.Orders)
	}
	if st.buy.Best != 3 || st.buy.Orders != 2 {
		t.Errorf("Universe buy side = best %v orders %d, want 3, 2", st.buy.Best, st.buy.Orders)
	}
	wantSells := []struct {
		price float64
		loc   int64
	}{{4, 60008494}, {5, 60003760}, {6, 60000001}, {100, 60000002}}
	var sells []bookRow
	for _, r := range top {
		if r.isBuy == 0 {
			sells = append(sells, r)
		}
	}
	if len(sells) != len(wantSells) {
		t.Fatalf("Universe top sells = %+v, want %d rows", sells, len(wantSells))
	}
	for i, w := range wantSells {
		if sells[i].price != w.price || sells[i].locationID != w.loc {
			t.Errorf("Universe top sell %d = %v at %d, want %v at %d", i, sells[i].price, sells[i].locationID, w.price, w.loc)
		}
	}

	hubs := aggregateBook(books, true).types[34]
	if len(hubs.sells) != 2 || hubs.sells[0].Price != 4 || hubs.sells[1].Price != 5 || len(hubs.buys) != 1 || hubs.buys[0].Price != 3 {
		t.Errorf("Trade hubs book = sells %+v buys %+v, want sells 4 and 5, buy 3", hubs.sells, hubs.buys)
	}

	if s := forge.types[34].sells; len(s) != 2 || s[0].Price != 5 || s[1].Price != 6 {
		t.Errorf("The Forge's own book changed: %+v", s)
	}
}

// TestMadeUpRegionsNeverReachESI pins that Universe and Trade hubs
// are never asked of ESI: the history and order book reads refuse
// them before any request, and a history lane pass with a Universe
// want and a Universe stats row asks ESI nothing about them. It also
// pins the Universe history built from the members' rows: summed
// volume and order count, the volume-weighted average, the extremes.
func TestMadeUpRegionsNeverReachESI(t *testing.T) {
	transport := &historyCountTransport{calls: map[[2]int64]int{}}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_regions (region_id, name) VALUES (10000060, 'Delve') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatalf("seed region: %v", err)
	}
	for _, id := range []int64{marketUniverseRegion, marketHubsRegion} {
		if _, err := app.fetchMarketHistory(ctx, marketKey{RegionID: id, TypeID: 34}); !errors.Is(err, errMadeUpRegion) {
			t.Errorf("history read for %d: err %v, want errMadeUpRegion", id, err)
		}
		if _, _, _, err := app.fetchOrderBook(ctx, id, 34); !errors.Is(err, errMadeUpRegion) {
			t.Errorf("order book read for %d: err %v, want errMadeUpRegion", id, err)
		}
	}
	now := time.Now().UTC()
	seedTFRegionStat(t, app, db.UpsertMarketRegionStatParams{RegionID: marketUniverseRegion, TypeID: 34, TypicalSell: 5, UpdatedAt: now})
	seedTFRegionStat(t, app, db.UpsertMarketRegionStatParams{RegionID: 10000002, TypeID: 34, TypicalSell: 5, UpdatedAt: now})
	if err := q.UpsertMarketHistoryWant(ctx, db.UpsertMarketHistoryWantParams{RegionID: marketUniverseRegion, TypeID: 34, LastRequestedAt: now, Priority: wantOrbit}); err != nil {
		t.Fatalf("seed want: %v", err)
	}
	app.historyLanePass(ctx, time.Now())
	transport.mu.Lock()
	for k := range transport.calls {
		if isMadeUpMarketRegion(k[0]) {
			t.Errorf("ESI was asked for %v", k)
		}
	}
	transport.mu.Unlock()

	day := now.AddDate(0, 0, -1).Format("2006-01-02")
	for _, h := range []db.UpsertMarketHistoryParams{
		{RegionID: 10000002, TypeID: 35, Date: day, Average: 10, Highest: 12, Lowest: 9, Volume: 300, OrderCount: 30},
		{RegionID: 10000060, TypeID: 35, Date: day, Average: 20, Highest: 25, Lowest: 8, Volume: 100, OrderCount: 10},
	} {
		if err := q.UpsertMarketHistory(ctx, h); err != nil {
			t.Fatalf("seed history: %v", err)
		}
	}
	app.refreshAggregateHistory(ctx, []int64{35}, now)
	var avg, hi, lo float64
	var vol, orders int64
	if err := app.db.QueryRowContext(ctx, `SELECT average, highest, lowest, volume, order_count FROM market_history WHERE region_id = $1 AND type_id = 35 AND date = $2`,
		marketUniverseRegion, day).Scan(&avg, &hi, &lo, &vol, &orders); err != nil {
		t.Fatalf("read Universe history: %v", err)
	}
	if avg != 12.5 || hi != 25 || lo != 8 || vol != 400 || orders != 40 {
		t.Errorf("Universe history = avg %v high %v low %v volume %d orders %d, want 12.5, 25, 8, 400, 40", avg, hi, lo, vol, orders)
	}
}
