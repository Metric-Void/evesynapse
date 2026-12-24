package reprowatcher

import (
	"context"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pgtest"
)

// TestMain lets the stored-history test use pgtest's shared embedded
// Postgres; unit-only tests never call FreshDSN, so no server starts.
func TestMain(m *testing.M) {
	os.Exit(pgtest.TestMain(m))
}

func floatPtr(v float64) *float64 { return &v }
func int64Ptr(v int64) *int64     { return &v }

func TestHistoryWindowPreviousCompleteUTCDays(t *testing.T) {
	now := time.Date(2026, 12, 24, 23, 59, 59, 0, time.UTC)
	for _, tc := range []struct {
		days     int
		from, to string
	}{
		{1, "2026-12-23", "2026-12-23"},
		{7, "2026-12-17", "2026-12-23"},
		{30, "2026-11-24", "2026-12-23"},
		{0, "2026-12-17", "2026-12-23"}, // default lookback
	} {
		from, to := historyWindow(now, tc.days)
		if from != tc.from || to != tc.to {
			t.Errorf("historyWindow(%d) = %s..%s, want %s..%s", tc.days, from, to, tc.from, tc.to)
		}
	}
	// Across a year boundary, today (Jan 1) is still excluded.
	from, to := historyWindow(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 7)
	if from != "2025-12-25" || to != "2025-12-31" {
		t.Errorf("new-year window = %s..%s, want 2025-12-25..2025-12-31", from, to)
	}
}

func TestEffectiveFilterDays(t *testing.T) {
	for _, days := range []int{1, 7, 30} {
		if got := effectiveFilterDays(days); got != days {
			t.Errorf("effectiveFilterDays(%d) = %d", days, got)
		}
	}
	for _, days := range []int{0, 2, -1, 31} {
		if got := effectiveFilterDays(days); got != 7 {
			t.Errorf("effectiveFilterDays(%d) = %d, want default 7", days, got)
		}
	}
}

func TestTradingTotalVWAP(t *testing.T) {
	total := tradingTotal{Turnover: 2*10 + 1*4, Units: 3}
	avg, ok := total.vwap()
	if !ok || math.Abs(avg-8) > 1e-9 {
		t.Fatalf("weighted vwap = %v (%v), want 8", avg, ok)
	}
	for _, bad := range []tradingTotal{
		{Turnover: 100, Units: 0},
		{Turnover: 0, Units: 100},
		{Turnover: -1, Units: 100},
		{Turnover: math.NaN(), Units: 1},
	} {
		if _, ok := bad.vwap(); ok {
			t.Errorf("tradingTotal %+v must have no selected average", bad)
		}
	}
}

func TestPassesTradingFloorsStrictAndOr(t *testing.T) {
	missing := tradingTotal{}
	if !(settings{}).passesTradingFloors(missing, false) {
		t.Error("disabled floors must pass even a pair without history")
	}
	if (settings{MinUnits: int64Ptr(0)}).passesTradingFloors(missing, false) {
		t.Error("enabled floors must exclude a missing pair")
	}
	// Explicit zero is enabled and strict: only positive values pass.
	zero := settings{MinTurnover: floatPtr(0), MinUnits: int64Ptr(0)}
	for _, tc := range []struct {
		total tradingTotal
		want  bool
	}{
		{tradingTotal{Turnover: 0, Units: 0}, false},
		{tradingTotal{Turnover: 1, Units: 0}, false},
		{tradingTotal{Turnover: 0, Units: 1}, false},
		{tradingTotal{Turnover: 1, Units: 1}, true},
	} {
		if got := zero.passesTradingFloors(tc.total, true); got != tc.want {
			t.Errorf("zero floors and %+v = %v, want %v", tc.total, got, tc.want)
		}
	}

	and := settings{MinTurnover: floatPtr(100), MinUnits: int64Ptr(10), FilterMode: "and"}
	for _, tc := range []struct {
		total tradingTotal
		want  bool
	}{
		{tradingTotal{Turnover: 100, Units: 20}, false}, // strict turnover
		{tradingTotal{Turnover: 200, Units: 10}, false}, // strict units
		{tradingTotal{Turnover: 100.01, Units: 11}, true},
		{tradingTotal{Turnover: 50, Units: 50}, false},
	} {
		if got := and.passesTradingFloors(tc.total, true); got != tc.want {
			t.Errorf("and %+v = %v, want %v", tc.total, got, tc.want)
		}
	}

	or := settings{MinTurnover: floatPtr(100), MinUnits: int64Ptr(10), FilterMode: "or"}
	for _, tc := range []struct {
		total tradingTotal
		want  bool
	}{
		{tradingTotal{Turnover: 101, Units: 0}, true},
		{tradingTotal{Turnover: 0, Units: 11}, true},
		{tradingTotal{Turnover: 100, Units: 10}, false}, // both equal, strict
		{tradingTotal{Turnover: 50, Units: 5}, false},
	} {
		if got := or.passesTradingFloors(tc.total, true); got != tc.want {
			t.Errorf("or %+v = %v, want %v", tc.total, got, tc.want)
		}
	}

	// OR with only one floor enabled still tests only that floor.
	only := settings{MinUnits: int64Ptr(5), FilterMode: "or"}
	if !only.passesTradingFloors(tradingTotal{Turnover: 0, Units: 6}, true) {
		t.Error("units-only OR must pass positive units")
	}
	if only.passesTradingFloors(tradingTotal{Turnover: 1000, Units: 5}, true) {
		t.Error("units-only OR must reject equal units")
	}
}

func TestApplyInputHistoryFiltersMissingAndVWAP(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	keys := []bookKey{
		{region: 1, typeID: 1}, // A: passes both, raw avg present
		{region: 1, typeID: 2}, // B: equal to turnover floor -> strict fail
		{region: 1, typeID: 3}, // C: equal to units floor -> strict fail
		{region: 1, typeID: 4}, // D: missing filter history
		{region: 1, typeID: 5}, // E: filter history present, raw history missing
		{region: 1, typeID: 6}, // F: passes filter, raw units zero -> missing avg
	}
	raws := make(map[bookKey]*rawBests, len(keys))
	for _, key := range keys {
		raws[key] = &rawBests{sell: 8, buy: 7}
	}
	totals := map[bookKey]historyPairTotals{
		{1, 1}: {Filter: tradingTotal{Turnover: 200, Units: 20, Days: 7}, Raw: tradingTotal{Turnover: 50, Units: 10, Days: 1}}, // VWAP 5
		{1, 2}: {Filter: tradingTotal{Turnover: 100, Units: 20, Days: 7}},
		{1, 3}: {Filter: tradingTotal{Turnover: 500, Units: 10, Days: 7}},
		{1, 5}: {Filter: tradingTotal{Turnover: 500, Units: 20, Days: 7}},                                                     // raw missing
		{1, 6}: {Filter: tradingTotal{Turnover: 500, Units: 20, Days: 7}, Raw: tradingTotal{Turnover: 50, Units: 0, Days: 1}}, // no positive average
	}
	s := settings{
		MinTurnover: floatPtr(100), MinUnits: int64Ptr(10), FilterMode: "and",
		FilterDays: 7, RawSide: "avg1",
	}
	out := &runOutcome{}
	avg := applyInputHistory(s, raws, keys, totals, now, out)
	if len(raws) != 1 {
		t.Fatalf("surviving rows = %d, want only A: %+v", len(raws), raws)
	}
	if _, ok := raws[bookKey{1, 1}]; !ok {
		t.Error("row A must survive")
	}
	if len(avg) != 1 || math.Abs(avg[bookKey{1, 1}]-5) > 1e-9 {
		t.Errorf("returned raw VWAPs = %+v, want A=5", avg)
	}
	notes := strings.Join(out.Notes, "\n")
	if !strings.Contains(notes, "no stored history for 1 of 6") || !strings.Contains(notes, "previous 7 complete UTC days") {
		t.Errorf("missing filter history note absent: %s", notes)
	}
	if !strings.Contains(notes, "Historical input average: no positive stored average for 2 of 6") ||
		!strings.Contains(notes, "previous 1 complete UTC days") {
		t.Errorf("missing selected average note absent: %s", notes)
	}
}

func TestApplyInputHistoryDisabledAndExplicitZero(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	key := bookKey{region: 1, typeID: 1}
	raws := map[bookKey]*rawBests{key: {sell: 8}}
	out := &runOutcome{}
	avg := applyInputHistory(settings{}, raws, []bookKey{key}, nil, now, out)
	if avg != nil || len(raws) != 1 || len(out.Notes) != 0 {
		t.Errorf("disabled filter changed state: avg=%v raws=%d notes=%v", avg, len(raws), out.Notes)
	}

	// Explicit 0 is enabled: zero history is excluded, positive history kept.
	raws = map[bookKey]*rawBests{
		{1, 1}: {sell: 8},
		{1, 2}: {sell: 8},
	}
	keys := sortedBookKeys(raws)
	totals := map[bookKey]historyPairTotals{
		{1, 1}: {Filter: tradingTotal{Turnover: 0, Units: 0, Days: 7}},
		{1, 2}: {Filter: tradingTotal{Turnover: 0.01, Units: 1, Days: 7}},
	}
	s := settings{MinTurnover: floatPtr(0), FilterDays: 7}
	out = &runOutcome{}
	avg = applyInputHistory(s, raws, keys, totals, now, out)
	if avg != nil || len(raws) != 1 {
		t.Fatalf("explicit-zero filter left %d rows, want 1", len(raws))
	}
	if _, ok := raws[bookKey{1, 2}]; !ok {
		t.Error("positive turnover row must survive an explicit zero floor")
	}
}

func TestApplyInputHistoryCoverageNote(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	key := bookKey{region: 1, typeID: 1}
	raws := map[bookKey]*rawBests{key: {sell: 8}}
	s := settings{MinUnits: int64Ptr(1), FilterDays: 7}
	out := &runOutcome{}
	applyInputHistory(s, raws, []bookKey{key},
		map[bookKey]historyPairTotals{key: {Filter: tradingTotal{Turnover: 50, Units: 5, Days: 3}}}, now, out)
	notes := strings.Join(out.Notes, "\n")
	if !strings.Contains(notes, "least: 3 of 7") {
		t.Errorf("partial history coverage note absent: %s", notes)
	}
}

func TestTurnoverDisabledMakesNoQuery(t *testing.T) {
	// A nil queries handle proves disabled paths return before any DB
	// access: book-side quote with no floors, and output history off.
	p := &page{}
	raws := map[bookKey]*rawBests{{1, 1}: {sell: 8}}
	avg, err := p.inputHistory(context.Background(), settings{RawSide: sideSell}, raws, &runOutcome{})
	if err != nil || avg != nil || len(raws) != 1 {
		t.Fatalf("disabled inputHistory = %v, %v; raws=%d", avg, err, len(raws))
	}
	if got, err := p.outputHistory(context.Background(), 0, []int64{1, 2}); err != nil || got != nil {
		t.Fatalf("disabled outputHistory = %v, %v", got, err)
	}
	if got, err := p.outputHistory(context.Background(), 7, nil); err != nil || got != nil {
		t.Fatalf("empty outputHistory = %v, %v", got, err)
	}
}

func TestHistoryQueriesStoredArithmeticAndExactPairs(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgtest.FreshDSN(t))
	if err != nil {
		t.Fatalf("pgxpool: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `CREATE TABLE market_history (
		region_id BIGINT NOT NULL, type_id BIGINT NOT NULL, date TEXT NOT NULL,
		average DOUBLE PRECISION NOT NULL DEFAULT 0, highest DOUBLE PRECISION NOT NULL DEFAULT 0,
		lowest DOUBLE PRECISION NOT NULL DEFAULT 0, volume BIGINT NOT NULL DEFAULT 0,
		order_count BIGINT NOT NULL DEFAULT 0, PRIMARY KEY (region_id, type_id, date))`); err != nil {
		t.Fatalf("create market_history: %v", err)
	}
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	day := func(offset int) string { return today.AddDate(0, 0, offset).Format(time.DateOnly) }
	seed := func(region, typ int64, date string, avg float64, volume int64) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO market_history (region_id, type_id, date, average, volume)
			VALUES ($1, $2, $3, $4, $5)`, region, typ, date, avg, volume); err != nil {
			t.Fatalf("seed history: %v", err)
		}
	}
	// Forge type 34: 2 @ 10 + 1 @ 40 = 60/3 = 20 VWAP over the window.
	seed(defaultRegion, 34, day(-7), 10, 2)
	seed(defaultRegion, 34, day(-3), 40, 1)
	// Today and day -8 are outside the previous 7 complete UTC days and
	// must not affect either the totals or the average.
	seed(defaultRegion, 34, day(0), 999, 1000)
	seed(defaultRegion, 34, day(-8), 999, 1000)
	// Forge type 35: one day, VWAP 7.
	seed(defaultRegion, 35, day(-1), 7, 5)
	// Forge type 36: zero average -> no selected average.
	seed(defaultRegion, 36, day(-1), 0, 10)
	// Forge type 37: distinct-window check: 7d VWAP = (20+120)/6,
	// 1d VWAP = 30.
	seed(defaultRegion, 37, day(-7), 10, 2)
	seed(defaultRegion, 37, day(-1), 30, 4)
	// Outer region type 34: must stay out of outputHistory's Forge read.
	seed(10000042, 34, day(-1), 1, 100)

	p := &page{queries: db.New(pool)}
	out, err := p.outputHistory(ctx, 7, []int64{34, 35, 36, 34})
	if err != nil {
		t.Fatalf("outputHistory: %v", err)
	}
	if len(out) != 2 || math.Abs(out[34]-20) > 1e-9 || math.Abs(out[35]-7) > 1e-9 {
		t.Fatalf("outputHistory = %+v, want 34=20 and 35=7", out)
	}
	if _, ok := out[36]; ok {
		t.Error("zero-average material must be absent from outputHistory")
	}
	oneDay, err := p.outputHistory(ctx, 1, []int64{34, 35})
	if err != nil {
		t.Fatalf("outputHistory(1d): %v", err)
	}
	if len(oneDay) != 1 || math.Abs(oneDay[35]-7) > 1e-9 {
		t.Fatalf("outputHistory(1d) = %+v, want only 35=7", oneDay)
	}

	raws := map[bookKey]*rawBests{
		{defaultRegion, 34}: {sell: 8},
		{defaultRegion, 35}: {sell: 8},
		{defaultRegion, 36}: {sell: 8},
		{10000042, 34}:      {sell: 8},
		{10000042, 35}:      {sell: 8}, // no history in this region
	}
	s := settings{MinUnits: int64Ptr(2), FilterDays: 7, RawSide: "avg7"}
	run := &runOutcome{}
	avg, err := p.inputHistory(ctx, s, raws, run)
	if err != nil {
		t.Fatalf("inputHistory: %v", err)
	}
	if _, ok := raws[bookKey{10000042, 35}]; ok {
		t.Error("missing regional history row must be removed")
	}
	if len(raws) != 3 {
		t.Fatalf("surviving raw rows = %d, want 3 (zero average removed): %+v", len(raws), raws)
	}
	for key, want := range map[bookKey]float64{
		{defaultRegion, 34}: 20,
		{defaultRegion, 35}: 7,
		{defaultRegion, 36}: 0, // zero average: filtered below by avg missing
		{10000042, 34}:      1,
	} {
		if want == 0 {
			if _, ok := raws[key]; ok {
				t.Error("zero-average row must be removed")
			}
			continue
		}
		if math.Abs(avg[key]-want) > 1e-9 {
			t.Errorf("raw VWAP[%+v] = %v, want %v", key, avg[key], want)
		}
	}
	notes := strings.Join(run.Notes, "\n")
	if !strings.Contains(notes, "no stored history for 1 of 5") {
		t.Errorf("missing-history note absent: %s", notes)
	}

	// Distinct filter and raw windows ride one exact-pair query with
	// conditional aggregates: type 37 passes the 7-day units floor
	// (6 > 2) and its 1-day raw VWAP is 30, not the 7-day 23.333...
	oneDayRaw := map[bookKey]*rawBests{{defaultRegion, 37}: {sell: 8}}
	run = &runOutcome{}
	avg, err = p.inputHistory(ctx, settings{MinUnits: int64Ptr(2), FilterDays: 7, RawSide: "avg1"}, oneDayRaw, run)
	if err != nil {
		t.Fatalf("inputHistory distinct windows: %v", err)
	}
	if len(oneDayRaw) != 1 {
		t.Fatalf("distinct-window rows = %d, want 1", len(oneDayRaw))
	}
	if got := avg[bookKey{defaultRegion, 37}]; math.Abs(got-30) > 1e-9 {
		t.Errorf("distinct-window raw VWAP = %v, want 30", got)
	}
	// And the 7-day output read still sees the weighted 7-day VWAP.
	sevenDay, err := p.outputHistory(ctx, 7, []int64{37})
	if err != nil || math.Abs(sevenDay[37]-140.0/6.0) > 1e-9 {
		t.Fatalf("outputHistory 7d type 37 = %v (%v), want %v", sevenDay, err, 140.0/6.0)
	}
}
