package app

import (
	"context"
	"math"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

// memHistoryDay is one fixture day: days before today, average, volume
// and order count.
type memHistoryDay struct {
	ago            int
	avg            float64
	volume, orders int64
}

// TestHistoryFiguresFromMemoryMatchTheQuery pins that the figures the
// in-memory history works out (figuresFromHistory, written through
// SetMarketRegionStatHistoryFigures) are the figures the SQL refresh
// writes: two pairs with the same history and book, one through each
// path, must end with the same stats row, for dense, sparse, stale,
// falling, flat and single-day histories.
func TestHistoryFiguresFromMemoryMatchTheQuery(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &historyCountTransport{calls: map[[2]int64]int{}})
	ctx := context.Background()
	const region int64 = 10000002
	now := time.Now().UTC()

	shapes := map[string][]memHistoryDay{}
	var dense, falling, flat []memHistoryDay
	for i := 0; i < 40; i++ {
		dense = append(dense, memHistoryDay{ago: i, avg: 100 + float64(40-i)*1.7, volume: int64(1000 + 37*i), orders: int64(20 + i%9)})
		falling = append(falling, memHistoryDay{ago: i, avg: 50 - float64(40-i)*0.6, volume: int64(500 + 11*(i%5)), orders: 7})
		flat = append(flat, memHistoryDay{ago: i, avg: 12.5, volume: 300, orders: 4})
	}
	shapes["dense rising"] = dense
	shapes["falling"] = falling
	shapes["flat"] = flat
	shapes["sparse"] = []memHistoryDay{{0, 9.1, 40, 2}, {3, 8.7, 12, 1}, {9, 9.9, 5, 1}, {25, 7.2, 80, 3}, {40, 6.0, 9, 1}}
	shapes["stale"] = []memHistoryDay{{5, 30, 100, 4}, {6, 31, 90, 3}, {8, 29, 120, 5}, {12, 33, 60, 2}, {20, 28, 75, 3}, {29, 27, 66, 2}}
	shapes["single"] = []memHistoryDay{{1, 1500, 2, 1}}
	shapes["zero averages"] = []memHistoryDay{{0, 0, 10, 1}, {1, 4, 20, 1}, {2, 0, 5, 1}, {4, 5, 30, 2}, {10, 6, 8, 1}}

	nextType := int64(920000)
	app.histMem = newHistoryMem()
	if err := app.loadHistoryMem(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	for name, days := range shapes {
		viaSQL, viaMem := nextType, nextType+1
		nextType += 2
		var answer []esi.MarketHistoryDay
		for _, d := range days {
			day := now.AddDate(0, 0, -d.ago).Format(time.DateOnly)
			answer = append(answer, esi.MarketHistoryDay{Date: day, Average: d.avg, Highest: d.avg * 1.1, Lowest: d.avg * 0.9, Volume: d.volume, OrderCount: d.orders})
		}
		for _, typeID := range []int64{viaSQL, viaMem} {
			if err := q.UpsertMarketRegionStat(ctx, db.UpsertMarketRegionStatParams{
				RegionID: region, TypeID: typeID, BestSell: 10, TypicalSell: 10.5, SellBand: 10, BestBuy: 9, TypicalBuy: 9.2,
				SellOrders: 3, BuyOrders: 2, SellVolume: 400, BuyVolume: 350, UpdatedAt: now,
			}); err != nil {
				t.Fatalf("%s: seed stat: %v", name, err)
			}
		}
		if err := q.UpsertMarketHistoryDays(ctx, historyDaysParams(marketKey{RegionID: region, TypeID: viaSQL}, answer)); err != nil {
			t.Fatalf("%s: store SQL pair: %v", name, err)
		}
		if err := q.RefreshMarketRegionStatAvgVolume(ctx, db.RefreshMarketRegionStatAvgVolumeParams{RegionID: region, TypeID: viaSQL}); err != nil {
			t.Fatalf("%s: SQL refresh: %v", name, err)
		}
		if landed, _ := app.storeHistoryReads(ctx, []historyRead{{key: marketKey{RegionID: region, TypeID: viaMem}, rows: answer}}); len(landed) != 1 {
			t.Fatalf("%s: in-memory store landed %d pairs, want 1", name, len(landed))
		}
		if _, err := app.writeHistoryMem(ctx); err != nil {
			t.Fatalf("%s: write: %v", name, err)
		}
		a, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: region, TypeID: viaSQL})
		if err != nil {
			t.Fatalf("%s: read SQL row: %v", name, err)
		}
		b, err := q.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: region, TypeID: viaMem})
		if err != nil {
			t.Fatalf("%s: read memory row: %v", name, err)
		}
		same := func(field string, x, y float64) {
			if math.Abs(x-y) > 1e-9*math.Max(1, math.Max(math.Abs(x), math.Abs(y))) {
				t.Errorf("%s: %s = %v from the query, %v from memory", name, field, x, y)
			}
		}
		nullSame := func(field string, x, y float64, xv, yv bool) {
			if xv != yv {
				t.Errorf("%s: %s set = %v from the query, %v from memory", name, field, xv, yv)
				return
			}
			same(field, x, y)
		}
		same("avg_daily_volume", a.AvgDailyVolume, b.AvgDailyVolume)
		same("avg_daily_volume_30d", a.AvgDailyVolume30d, b.AvgDailyVolume30d)
		same("sell_median_7d", a.SellMedian7d, b.SellMedian7d)
		same("sell_median_30d", a.SellMedian30d, b.SellMedian30d)
		same("isk_traded_7d", a.IskTraded7d, b.IskTraded7d)
		same("avg_orders_7d", a.AvgOrders7d, b.AvgOrders7d)
		same("avg_vol_7d", a.AvgVol7d, b.AvgVol7d)
		same("avg_vol_30d", a.AvgVol30d, b.AvgVol30d)
		same("isk_move_7d", a.IskMove7d, b.IskMove7d)
		same("daily_spread_profit", a.DailySpreadProfit, b.DailySpreadProfit)
		nullSame("mover_chg_7v30", a.MoverChg7v30.Float64, b.MoverChg7v30.Float64, a.MoverChg7v30.Valid, b.MoverChg7v30.Valid)
		nullSame("mover_score", a.MoverScore.Float64, b.MoverScore.Float64, a.MoverScore.Valid, b.MoverScore.Valid)
		if a.MoverHoldDays != b.MoverHoldDays {
			t.Errorf("%s: mover_hold_days = %d from the query, %d from memory", name, a.MoverHoldDays, b.MoverHoldDays)
		}
	}
}

// TestHistoryInMemoryWritesOnlyChangedDays pins the in-memory store: a
// read that repeats the stored days writes no row, a read with one
// changed and one new day writes those two only, and the chart reads
// the same days from memory as the table holds.
func TestHistoryInMemoryWritesOnlyChangedDays(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &historyCountTransport{calls: map[[2]int64]int{}})
	ctx := context.Background()
	key := marketKey{RegionID: 10000002, TypeID: 34}
	if err := q.UpsertMarketHistoryDays(ctx, historyDaysParams(key, []esi.MarketHistoryDay{
		{Date: "2026-11-01", Average: 5, Highest: 6, Lowest: 4, Volume: 100, OrderCount: 3},
		{Date: "2026-11-02", Average: 6, Highest: 7, Lowest: 5, Volume: 110, OrderCount: 4},
	})); err != nil {
		t.Fatalf("seed: %v", err)
	}
	app.histMem = newHistoryMem()
	if err := app.loadHistoryMem(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	versions := func() map[string]string {
		t.Helper()
		rows, err := app.db.QueryContext(ctx, `SELECT date, xmin::text FROM market_history WHERE region_id = $1 AND type_id = $2`, key.RegionID, key.TypeID)
		if err != nil {
			t.Fatalf("versions: %v", err)
		}
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var d, x string
			if err := rows.Scan(&d, &x); err != nil {
				t.Fatalf("scan: %v", err)
			}
			out[d] = x
		}
		return out
	}
	store := func(answer []esi.MarketHistoryDay) {
		t.Helper()
		if landed, _ := app.storeHistoryReads(ctx, []historyRead{{key: key, rows: answer}}); len(landed) != 1 {
			t.Fatalf("store landed %d pairs, want 1", len(landed))
		}
		if _, err := app.writeHistoryMem(ctx); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	before := versions()
	store([]esi.MarketHistoryDay{
		{Date: "2026-11-01", Average: 5, Highest: 6, Lowest: 4, Volume: 100, OrderCount: 3},
		{Date: "2026-11-02", Average: 6, Highest: 7, Lowest: 5, Volume: 110, OrderCount: 4},
	})
	if after := versions(); after["2026-11-01"] != before["2026-11-01"] || after["2026-11-02"] != before["2026-11-02"] {
		t.Errorf("a repeated answer rewrote stored days: %v -> %v", before, after)
	}
	store([]esi.MarketHistoryDay{
		{Date: "2026-11-01", Average: 5, Highest: 6, Lowest: 4, Volume: 100, OrderCount: 3},
		{Date: "2026-11-02", Average: 6.5, Highest: 7, Lowest: 5, Volume: 120, OrderCount: 4},
		{Date: "2026-11-03", Average: 7, Highest: 8, Lowest: 6, Volume: 90, OrderCount: 2},
	})
	after := versions()
	if after["2026-11-01"] != before["2026-11-01"] {
		t.Errorf("unchanged day rewritten: %s -> %s", before["2026-11-01"], after["2026-11-01"])
	}
	if after["2026-11-02"] == before["2026-11-02"] || after["2026-11-03"] == "" {
		t.Errorf("changed and new days not written: %v -> %v", before, after)
	}
	table, err := q.ListMarketHistory(ctx, db.ListMarketHistoryParams{RegionID: key.RegionID, TypeID: key.TypeID, RowLimit: 10})
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	chart := app.recentHistoryRows(ctx, key.RegionID, key.TypeID, 10)
	if len(chart) != len(table) {
		t.Fatalf("chart from memory has %d days, the table %d", len(chart), len(table))
	}
	for i := range chart {
		if chart[i] != table[len(table)-1-i] {
			t.Errorf("chart day %d from memory = %+v, table = %+v", i, chart[i], table[len(table)-1-i])
		}
	}
}

// TestHistoryKeepsTheDailyStatWindow pins history's retention: an
// answer's days older than marketDailyKeepDays are not stored, and the
// daily prune drops older stored days from the table and from memory,
// leaving the days inside the window.
func TestHistoryKeepsTheDailyStatWindow(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &historyCountTransport{calls: map[[2]int64]int{}})
	ctx := context.Background()
	now := time.Now().UTC()
	key := marketKey{RegionID: 10000002, TypeID: 34}
	day := func(ago int) string { return now.AddDate(0, 0, -ago).Format(time.DateOnly) }
	// A stored day from before the window, as an older install holds.
	if _, err := app.db.ExecContext(ctx, `INSERT INTO market_history (region_id, type_id, date, average, highest, lowest, volume, order_count)
		VALUES ($1, $2, $3, 5, 6, 4, 100, 3)`, key.RegionID, key.TypeID, day(marketDailyKeepDays+5)); err != nil {
		t.Fatalf("seed old day: %v", err)
	}
	app.histMem = newHistoryMem()
	if err := app.loadHistoryMem(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	app.storeHistoryReads(ctx, []historyRead{{key: key, rows: []esi.MarketHistoryDay{
		{Date: day(marketDailyKeepDays + 10), Average: 5, Highest: 6, Lowest: 4, Volume: 100, OrderCount: 3},
		{Date: day(1), Average: 7, Highest: 8, Lowest: 6, Volume: 90, OrderCount: 2},
	}}})
	if _, err := app.writeHistoryMem(ctx); err != nil {
		t.Fatalf("write: %v", err)
	}
	app.pruneMarketHistory(ctx, now)
	rows, err := q.ListMarketHistory(ctx, db.ListMarketHistoryParams{RegionID: key.RegionID, TypeID: key.TypeID, RowLimit: 10})
	if err != nil {
		t.Fatalf("table: %v", err)
	}
	if len(rows) != 1 || rows[0].Date != day(1) {
		t.Errorf("table holds %+v, want only %s", rows, day(1))
	}
	if mem := app.recentHistoryRows(ctx, key.RegionID, key.TypeID, 10); len(mem) != 1 || mem[0].Date != day(1) {
		t.Errorf("memory holds %+v, want only %s", mem, day(1))
	}
}

// TestHistoryWritesOnlyWhatTheTableLacks pins the in-memory history's
// writes: a read lands in memory and is not in the table until the
// writer runs, counting as read meanwhile; the write stores it; and a
// write with nothing new landed (the check at shutdown) changes no row.
func TestHistoryWritesOnlyWhatTheTableLacks(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &historyCountTransport{calls: map[[2]int64]int{}})
	ctx := context.Background()
	key := marketKey{RegionID: 10000002, TypeID: 34}
	app.histMem = newHistoryMem()
	if err := app.loadHistoryMem(ctx); err != nil {
		t.Fatalf("load: %v", err)
	}
	day := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	app.storeHistoryReads(ctx, []historyRead{{key: key, rows: []esi.MarketHistoryDay{
		{Date: day, Average: 7, Highest: 8, Lowest: 6, Volume: 90, OrderCount: 2},
	}}})
	if rows, _ := q.ListMarketHistory(ctx, db.ListMarketHistoryParams{RegionID: key.RegionID, TypeID: key.TypeID, RowLimit: 5}); len(rows) != 0 {
		t.Fatalf("the table has the read before the write: %+v", rows)
	}
	if !app.historyUnwritten(key) {
		t.Fatalf("a landed read that is not in the table yet does not count as read")
	}
	if _, err := app.writeHistoryMem(ctx); err != nil {
		t.Fatalf("write: %v", err)
	}
	if app.historyUnwritten(key) {
		t.Errorf("still unwritten after the write")
	}
	versions := func() string {
		t.Helper()
		var h, f string
		if err := app.db.QueryRowContext(ctx, `SELECT xmin::text FROM market_history WHERE region_id = $1 AND type_id = $2 AND date = $3`, key.RegionID, key.TypeID, day).Scan(&h); err != nil {
			t.Fatalf("history row: %v", err)
		}
		if err := app.db.QueryRowContext(ctx, `SELECT xmin::text FROM market_fetch_state WHERE kind = $1`, marketFetchKind("history", key)).Scan(&f); err != nil {
			t.Fatalf("fetch state: %v", err)
		}
		return h + "/" + f
	}
	before := versions()
	if _, err := app.writeHistoryMem(ctx); err != nil {
		t.Fatalf("second write: %v", err)
	}
	if after := versions(); after != before {
		t.Errorf("a write with nothing landed changed rows: %s -> %s", before, after)
	}
}
