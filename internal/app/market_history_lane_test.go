package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
)

// historyCountTransport answers every history request with one day
// and counts the requests per (region, item).
type historyCountTransport struct {
	mu     sync.Mutex
	calls  map[[2]int64]int
	refuse map[int64]bool // types answered 400 "Type not tradable"
}

func (h *historyCountTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var regionID, typeID int64
	if _, err := fmt.Sscanf(req.URL.Path, "/markets/%d/history/", &regionID); err == nil {
		fmt.Sscanf(req.URL.Query().Get("type_id"), "%d", &typeID)
		h.mu.Lock()
		h.calls[[2]int64{regionID, typeID}]++
		refused := h.refuse[typeID]
		h.mu.Unlock()
		if refused {
			return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":"Type not tradable"}`))}, nil
		}
		day := time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")
		body := `[{"date":"` + day + `","average":5,"highest":6,"lowest":4,"volume":100,"order_count":3}]`
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"not found"}`))}, nil
}

// TestHistoryLaneFetchesEachPairOncePerDay pins the history lane's
// walk: every swept pair in every region is read once after ESI
// publishes a day, a second walk the same day reads none, and a
// made-up region's stats row never becomes an ESI request.
func TestHistoryLaneFetchesEachPairOncePerDay(t *testing.T) {
	transport := &historyCountTransport{calls: map[[2]int64]int{}}
	app, _, _ := buildCorpTestApp(t, transport)
	ctx := context.Background()
	now := time.Now().UTC()
	for _, p := range [][2]int64{{10000002, 34}, {10000060, 35}, {19900001, 34}} {
		seedTFRegionStat(t, app, db.UpsertMarketRegionStatParams{
			RegionID: p[0], TypeID: p[1], BestSell: 5, TypicalSell: 5, SellBand: 5, SellOrders: 1, SellVolume: 10, UpdatedAt: now,
		})
	}

	app.historyLanePass(ctx, time.Now())
	transport.mu.Lock()
	first := map[[2]int64]int{}
	for k, v := range transport.calls {
		first[k] = v
	}
	transport.mu.Unlock()
	if first[[2]int64{10000002, 34}] != 1 || first[[2]int64{10000060, 35}] != 1 {
		t.Fatalf("first pass reads = %v, want The Forge 34 and Delve 35 once each", first)
	}
	if first[[2]int64{19900001, 34}] != 0 {
		t.Errorf("the made-up region was asked for its history")
	}

	if app.walkHistoryPairs(ctx, time.Now()); len(transport.calls) != len(first) {
		t.Errorf("second walk read new pairs: %v", transport.calls)
	}
	for k, v := range transport.calls {
		if v != first[k] {
			t.Errorf("second walk read %v again (%d reads)", k, v)
		}
	}
}

// TestHistoryLaneAsksARefusedTypeOnce pins that ESI's refusal of a
// type is kept for every region: the lane asks about it once, marks
// it, and reads no other region's pair of it, while a tradable type
// is still read in each region.
func TestHistoryLaneAsksARefusedTypeOnce(t *testing.T) {
	const tradable, refused int64 = 34, 98521
	transport := &historyCountTransport{calls: map[[2]int64]int{}, refuse: map[int64]bool{refused: true}}
	app, conn, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO sde_categories (category_id, name) VALUES (900, 'Fixture') ON CONFLICT DO NOTHING`,
		`INSERT INTO sde_groups (group_id, name, category_id) VALUES (910, 'Fixture Goods', 900) ON CONFLICT DO NOTHING`,
		fmt.Sprintf(`INSERT INTO sde_types (type_id, name, group_id, market_group_id, published)
		 SELECT g, 'Fixture ' || g, 910, 2, 1 FROM generate_series(34, %d) g
		 UNION ALL SELECT 98521, 'Fixture Background', 910, 3846, 1
		 ON CONFLICT (type_id) DO UPDATE SET market_group_id = excluded.market_group_id, published = 1`, tradable+historyLaneWindow),
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sde: %v", err)
		}
	}
	now := time.Now().UTC()
	regions := []int64{10000002, 10000043, 10000060}
	// More pairs per region than a window holds, so each region's
	// refused pair (the highest id) lands in a window of its own.
	types := []int64{refused}
	for id := tradable; id <= tradable+historyLaneWindow; id++ {
		types = append(types, id)
	}
	for _, region := range regions {
		for _, typeID := range types {
			seedTFRegionStat(t, app, db.UpsertMarketRegionStatParams{
				RegionID: region, TypeID: typeID, BestSell: 5, TypicalSell: 5, SellBand: 5, SellOrders: 1, SellVolume: 10, UpdatedAt: now,
			})
		}
	}
	app.walkHistoryPairs(ctx, now)
	transport.mu.Lock()
	defer transport.mu.Unlock()
	asked := 0
	for _, region := range regions {
		asked += transport.calls[[2]int64{region, refused}]
		if transport.calls[[2]int64{region, tradable}] != 1 {
			t.Errorf("tradable type in region %d read %d times, want 1", region, transport.calls[[2]int64{region, tradable}])
		}
	}
	if asked != 1 {
		t.Errorf("refused type asked %d times across %d regions, want 1", asked, len(regions))
	}
	ids, err := q.ListHistoryFetchableTypeIDs(ctx)
	if err != nil {
		t.Fatalf("fetchable: %v", err)
	}
	for _, id := range ids {
		if id == refused {
			t.Errorf("refused type %d still listed as fetchable", refused)
		}
	}
}

// TestHistoryDaysWriteOnlyNewAndChangedDays pins the history store:
// a day already stored as ESI sends it is not rewritten, a day whose
// figures changed is updated, and a new day is added.
func TestHistoryDaysWriteOnlyNewAndChangedDays(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &historyCountTransport{calls: map[[2]int64]int{}})
	ctx := context.Background()
	const region, item int64 = 10000002, 34
	days := func(dates []string, averages []float64) db.UpsertMarketHistoryDaysParams {
		p := db.UpsertMarketHistoryDaysParams{RegionID: region, TypeID: item}
		for i, d := range dates {
			p.Dates = append(p.Dates, d)
			p.Averages = append(p.Averages, averages[i])
			p.Highests = append(p.Highests, averages[i]+1)
			p.Lowests = append(p.Lowests, averages[i]-1)
			p.Volumes = append(p.Volumes, 100)
			p.OrderCounts = append(p.OrderCounts, 3)
		}
		return p
	}
	if err := q.UpsertMarketHistoryDays(ctx, days([]string{"2026-11-01", "2026-11-02"}, []float64{5, 6})); err != nil {
		t.Fatalf("first store: %v", err)
	}
	version := func(date string) (xmin string, average float64) {
		t.Helper()
		if err := app.db.QueryRowContext(ctx,
			`SELECT xmin::text, average FROM market_history WHERE region_id = $1 AND type_id = $2 AND date = $3`,
			region, item, date).Scan(&xmin, &average); err != nil {
			t.Fatalf("read %s: %v", date, err)
		}
		return xmin, average
	}
	same0, _ := version("2026-11-01")
	changed0, _ := version("2026-11-02")
	if err := q.UpsertMarketHistoryDays(ctx, days([]string{"2026-11-01", "2026-11-02", "2026-11-03"}, []float64{5, 7, 8})); err != nil {
		t.Fatalf("second store: %v", err)
	}
	if same1, _ := version("2026-11-01"); same1 != same0 {
		t.Errorf("unchanged day rewritten: xmin %s -> %s", same0, same1)
	}
	if changed1, avg := version("2026-11-02"); changed1 == changed0 || avg != 7 {
		t.Errorf("changed day: xmin %s -> %s, average %v, want a new row version with average 7", changed0, changed1, avg)
	}
	if _, avg := version("2026-11-03"); avg != 8 {
		t.Errorf("new day average = %v, want 8", avg)
	}
}
