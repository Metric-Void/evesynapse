package app

// Honest prices: the item page quotes the median and
// 9-in-10 band of the whole regional book alongside the bests,
// so one joke order cannot stand in for the market. Unit tests
// pin the statistics; the page test drives a book with a scam
// order at each extreme and asserts the quoted prices ignore
// them while the bests still report them.

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
)

func bookOrders(prices ...float64) []esi.MarketOrder {
	orders := make([]esi.MarketOrder, len(prices))
	for i, p := range prices {
		orders[i] = esi.MarketOrder{
			OrderID: int64(i + 1), TypeID: 34, LocationID: 60003760,
			SystemID: 30000142, Price: p, VolumeRemain: 100,
		}
	}
	return orders
}

func TestSummarizeBook(t *testing.T) {
	if _, ok := summarizeBook(nil); ok {
		t.Fatal("empty book: ok = true, want false")
	}

	one, ok := summarizeBook(bookOrders(42))
	if !ok || one.Median != 42 || one.Low90 != 42 || one.High90 != 42 {
		t.Fatalf("single order: %+v ok=%v, want all 42", one, ok)
	}

	// Ten orders, the top one a 400 ISK joke among 4–8 ISK asks:
	// the median and the 9-in-10 band must not move for it.
	sells, ok := summarizeBook(bookOrders(4, 4.5, 5, 5.5, 6, 6.5, 7, 7.5, 8, 400))
	if !ok {
		t.Fatal("sell book: ok = false")
	}
	if sells.Median != 6.25 {
		t.Errorf("sell median = %v, want 6.25", sells.Median)
	}
	if sells.High90 != 8 {
		t.Errorf("sell 9-in-10 band = %v, want 8 (joke order excluded)", sells.High90)
	}

	// Five bids with a 500 ISK bait on top: best buy is poisoned
	// by construction; the typical bid must not be.
	buys, ok := summarizeBook(bookOrders(3, 3.5, 4, 4.5, 500))
	if !ok {
		t.Fatal("buy book: ok = false")
	}
	if buys.Median != 4 {
		t.Errorf("buy median = %v, want 4", buys.Median)
	}
	if buys.Low90 != 3 {
		t.Errorf("buy 9-in-10 band = %v, want 3", buys.Low90)
	}
}

// The stat pack's per-side set: extremes on the right ends, the
// five-percent edge on the best side, and the population mean and
// deviation per order row.
func TestSummarizeSide(t *testing.T) {
	if got := summarizeSide(nil, false); got != (sideStats{}) {
		t.Fatalf("empty side = %+v, want zero", got)
	}
	sell := summarizeSide([]float64{8, 4, 6, 2}, false)
	if sell.Best != 2 || sell.Far != 8 || sell.P5 != 2 || sell.Avg != 5 || sell.Orders != 4 {
		t.Errorf("sell side = %+v", sell)
	}
	if want := math.Sqrt(5); math.Abs(sell.StdDev-want) > 1e-9 {
		t.Errorf("sell stddev = %v, want %v", sell.StdDev, want)
	}
	buy := summarizeSide([]float64{2, 8, 4, 6}, true)
	if buy.Best != 8 || buy.Far != 2 || buy.P5 != 8 || buy.Median != 5 {
		t.Errorf("buy side = %+v", buy)
	}
}

// honestBookTransport serves the price guide and one regional
// order book; everything else fails loudly.
type honestBookTransport struct{ calls atomic.Int64 }

func (s *honestBookTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.calls.Add(1)
	respond := func(v any) *http.Response {
		b, _ := json.Marshal(v)
		return &http.Response{
			StatusCode: http.StatusOK, Header: make(http.Header),
			Body: io.NopCloser(strings.NewReader(string(b))),
		}
	}
	switch req.URL.Path {
	case "/markets/prices/":
		return respond([]esi.MarketPrice{
			{TypeID: 34, AveragePrice: 5.9, AdjustedPrice: 5},
		}), nil
	case "/markets/10000002/orders/":
		book := bookOrders(4, 4.5, 5, 5.5, 6, 6.5, 7, 7.5, 8, 400)
		for i, p := range []float64{3, 3.5, 4, 4.5, 500} {
			o := esi.MarketOrder{
				OrderID: int64(100 + i), TypeID: 34, LocationID: 60003760,
				SystemID: 30000142, Price: p, VolumeRemain: 50, IsBuyOrder: true,
			}
			book = append(book, o)
		}
		return respond(book), nil
	}
	return &http.Response{
		StatusCode: http.StatusInternalServerError, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(`{"error":"fixture"}`)),
	}, nil
}

func TestMarketPageHonestPrices(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &honestBookTransport{})
	ctx := context.Background()

	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	if err := q.UpsertTypeName(ctx, db.UpsertTypeNameParams{TypeID: 34, Name: "Tritanium"}); err != nil {
		t.Fatalf("seed type name: %v", err)
	}

	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")
	code, body := getPage(t, app, cookie, "/market/?type=34&region=10000002")
	if code != http.StatusOK {
		t.Fatalf("market page: status %d", code)
	}
	mustContain(t, "/market/ honest prices", body,
		`class="charselector regionselector"`,
		`class="info-link" href="/items/type/34/"`,
		`class="kpis mkt-kpis"`,
		`kpi-k">Best sell`,
		"4.00 <small>ISK</small>",
		`kpi-k">Best buy`,
		"500.00 <small>ISK</small>",
		"Typical sell <b>6.25</b>",
		"9 in 10 sell orders at or under 8.00 ISK",
		"Typical buy <b>4.00</b>",
		"9 in 10 buy orders at or over 3.00 ISK",
		// The spread is priced from those typicals, so the joke
		// 500 bid -- still shown as the best buy, a fact of the
		// book -- does not cross the card: (6.25-4)/4 = 56.2%,
		// not the -99.2% the best orders would give.
		`class="kpi sp-blue"`,
		"56.2%",
		`kpi-k">Average price paid`,
		`kpi-k">Estimated value`,
		// Nothing has traded, so the value is the live best sell.
		"Best sell, The Forge",
	)
	// The guide average is never a price on this page.
	if strings.Contains(body, "5.90") {
		t.Error("market page quotes the CCP guide average (5.90)")
	}
}

// TestMarketPagesKeepAnyMarketRegion pins the item page on a region
// outside the hubs: Delve's page names Delve, prices from Delve's own
// row, and points its history and trader fragments at Delve; a
// wormhole region falls back to The Forge; and a region swept with no
// row for the item says it has no orders there.
func TestMarketPagesKeepAnyMarketRegion(t *testing.T) {
	app, _, q := buildCorpTestApp(t, &honestBookTransport{})
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	seedCharacter(t, q, user.ID, fixtureCharA, "Fixture Alpha")
	if err := q.UpsertTypeName(ctx, db.UpsertTypeNameParams{TypeID: 34, Name: "Tritanium"}); err != nil {
		t.Fatalf("seed type name: %v", err)
	}
	for _, r := range []struct {
		id   int64
		name string
	}{{10000060, "Delve"}, {10000023, "Pure Blind"}, {11000001, "A-R00001"}} {
		if _, err := app.db.ExecContext(ctx, `INSERT INTO sde_regions (region_id, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, r.id, r.name); err != nil {
			t.Fatalf("seed region: %v", err)
		}
	}
	now := time.Now().UTC()
	seedTFRegionStat(t, app, db.UpsertMarketRegionStatParams{
		RegionID: 10000060, TypeID: 34, BestSell: 7, TypicalSell: 7, SellBand: 7, SellOrders: 1, SellVolume: 10, UpdatedAt: now,
	})
	markRegionFresh(t, q, 10000060)
	markRegionFresh(t, q, 10000023)
	// The books a sweep of each region would hold.
	delve := newHubBook([][]esi.MarketOrder{{{OrderID: 1, TypeID: 34, LocationID: 60008494, SystemID: 30004759, Price: 7, VolumeRemain: 10}}})
	delve.sweptAt = time.Now()
	app.holdHubBook(10000060, delve)
	pure := newHubBook([][]esi.MarketOrder{{}})
	pure.sweptAt = time.Now()
	app.holdHubBook(10000023, pure)
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture Alpha")

	code, body := getPage(t, app, cookie, "/market/?type=34&region=10000060")
	if code != http.StatusOK {
		t.Fatalf("Delve market page: status %d", code)
	}
	mustContain(t, "Delve market page", body,
		"Delve",
		`data-live-side="sell"`,
		"7.00",
		"history-fragment?region=10000060&amp;type=34",
		"trader-fragment?region=10000060&amp;type=34",
	)

	// The region picker offers Delve with the page's other choices kept,
	// and marks the region shown.
	_, body = getPage(t, app, cookie, "/market/?type=34&region=10000002&range=30")
	mustContain(t, "region picker", body,
		`href="/market/?range=30&amp;region=10000060&amp;type=34" class="charselector-option" data-name="Delve"`,
		`class="charselector-option active" data-name="The Forge"`,
	)

	_, body = getPage(t, app, cookie, "/market/?type=34&region=11000001")
	mustContain(t, "wormhole region falls back", body, "trader-fragment?region=10000002&amp;type=34")

	_, body = getPage(t, app, cookie, "/market/?type=34&region=10000023")
	mustContain(t, "swept region without the item", body, "No orders for this item in Pure Blind.")
}

func TestSpreadBand(t *testing.T) {
	for _, tc := range []struct {
		pct  float64
		want string
	}{
		{-99.2, "red"}, // crossed book
		{-0.1, "red"},
		{0, "white"},
		{0.4, "white"},
		{1.0, "white"},
		{1.1, "pastel"},
		{3.0, "pastel"},
		{3.1, "green"},
		{5.0, "green"},
		{5.1, "blue"},
		{12.3, "blue"},
	} {
		if got := spreadBand(tc.pct); got != tc.want {
			t.Errorf("spreadBand(%v) = %q, want %q", tc.pct, got, tc.want)
		}
	}
}
