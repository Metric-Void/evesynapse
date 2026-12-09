package app

// Visualization slice 1: the ranged chart's series math against a
// hand-computed fixture (moving averages, the Donchian channel and
// the wicks, with the warmup rows in front of the displayed
// window), the prefs defaults and parsing, and a save/load round
// trip through the real router. Slice 2 adds the book chart set's
// geometry (best lines, band, depth strip, spread series) and the
// book_depth switch to the same prefs pins.

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/tradefees"
)

func vizFixtureRows() []db.MarketHistory {
	base := time.Date(2026, 8, 28, 0, 0, 0, 0, time.UTC)
	avgs := []float64{200, 204, 208, 212, 216}
	rows := make([]db.MarketHistory, 0, 35)
	for g := 0; g < 35; g++ {
		avg := avgs[g%5]
		if g == 34 {
			avg = 220
		}
		high := avg + 6
		if g == 27 {
			high = avg + 30 // a warmup spike the channel must see
		}
		rows = append(rows, db.MarketHistory{
			RegionID: 10000002, TypeID: 34,
			Date:    base.AddDate(0, 0, g).Format(markethistory.DateLayout),
			Average: avg, Highest: high, Lowest: avg - 6,
			Volume:     int64(1000 + 100*g),
			OrderCount: int64(10 + g),
		})
	}
	return rows
}

func vizPoints(t *testing.T, points string) [][2]int {
	t.Helper()
	var out [][2]int
	for _, p := range strings.Fields(points) {
		xy := strings.Split(p, ",")
		if len(xy) != 2 {
			t.Fatalf("point %q is not x,y", p)
		}
		x, err1 := strconv.Atoi(xy[0])
		y, err2 := strconv.Atoi(xy[1])
		if err1 != nil || err2 != nil {
			t.Fatalf("point %q does not parse: %v %v", p, err1, err2)
		}
		out = append(out, [2]int{x, y})
	}
	return out
}

func TestVizChartMathAndPrefs(t *testing.T) {
	rows := vizFixtureRows()
	all := markethistory.ChartOptions{Wicks: true, MAChannel: true, VolumeStrip: true}
	chart, ok := markethistory.BuildPriceChartRange(rows, 5, all)
	if !ok {
		t.Fatal("ranged chart not built")
	}
	// Displayed days are rows 30..34; the price scale spans their
	// wick extents: lowest 194 (day 30), highest 226 (day 34).
	// Band: TopY 12, BaseY 131, so y(v) = 131 - (v-194)/32*119.
	if chart.TopY != 12 || chart.BaseY != 131 {
		t.Fatalf("band: TopY %d BaseY %d, want 12/131", chart.TopY, chart.BaseY)
	}
	if chart.From != rows[30].Date || chart.To != rows[34].Date {
		t.Fatalf("range labels: %s to %s, want %s to %s", chart.From, chart.To, rows[30].Date, rows[34].Date)
	}

	// Wicks: one per displayed day, from highest to lowest.
	if len(chart.Wicks) != 5 {
		t.Fatalf("wicks: got %d, want 5", len(chart.Wicks))
	}
	if w := chart.Wicks[4]; w.X != 719 || w.Top != 12 || w.Bottom != 57 {
		t.Fatalf("last wick: %+v, want x=719 top=12 bottom=57", w)
	}
	if w := chart.Wicks[0]; w.X != 0 || w.Top != 87 || w.Bottom != 131 {
		t.Fatalf("first wick: %+v, want x=0 top=87 bottom=131", w)
	}

	// MA30 exists from the first displayed day only because the
	// 30 warmup rows are read (day 30 averages days 1..30 = 208
	// -> y 79), and each dot carries both 7-day and 30-day averages.
	ma30 := vizPoints(t, chart.MA30Points)
	if len(ma30) != 5 || ma30[0] != [2]int{0, 79} {
		t.Fatalf("MA30 points: %v, want 5 points starting 0,79 (warmup boundary)", ma30)
	}
	if chart.Dots[0].MA7 == "" || chart.Dots[0].MA30 != "208.00" {
		t.Fatalf("first dot moving averages: MA7=%q MA30=%q, want non-empty MA7 and MA30=208.00", chart.Dots[0].MA7, chart.Dots[0].MA30)
	}

	// Donchian: the first displayed day's upper edge is the
	// warmup spike on day 27 (highest 238, above the displayed
	// scale), not anything inside the displayed window: it is held
	// at the band's top edge (y 12) instead of drawing outside it.
	band := vizPoints(t, chart.ChannelPoints)
	if len(band) != 10 {
		t.Fatalf("channel polygon: got %d points, want 10", len(band))
	}
	if band[0] != [2]int{0, 12} || band[1] != [2]int{179, 12} || band[2] != [2]int{359, 27} {
		t.Fatalf("channel upper edge: %v..., want 0,12 179,12 359,27", band[:3])
	}

	// The strip: volume bars plus the orders line on its own
	// scale (max order count 44 on day 34 -> the band's top).
	if len(chart.Bars) != 5 {
		t.Fatalf("volume bars: got %d, want 5", len(chart.Bars))
	}
	orders := vizPoints(t, chart.OrdersPoints)
	if len(orders) != 5 || orders[0] != [2]int{0, 148} || orders[4] != [2]int{719, 141} {
		t.Fatalf("orders points: %v, want 5 points from 0,148 to 719,141", orders)
	}
	// The recent-days table keeps its full span: newest 14 of all
	// rows read, not just the 5 displayed.
	if len(chart.Recent) != 14 || chart.Recent[0].Date != rows[34].Date || chart.Recent[13].Date != rows[21].Date {
		t.Fatalf("recent table: %d rows from %v, want 14 ending at %s", len(chart.Recent), chart.Recent, rows[21].Date)
	}

	// Range selector resolves 7d, 1m, 3m, 6m, 1y cleanly.
	if k, d := vizRangeDays("7d"); k != "7d" || d != 7 {
		t.Fatalf("vizRangeDays(7d) = (%q, %d), want (7d, 7)", k, d)
	}

	// Every layer off: only the average line remains, and the
	// price band takes the whole plot height.
	bare, ok := markethistory.BuildPriceChartRange(rows, 5, markethistory.ChartOptions{})
	if !ok || bare.Points == "" {
		t.Fatal("bare chart: not built or no average line")
	}
	if len(bare.Wicks) != 0 || bare.MA30Points != "" ||
		bare.ChannelPoints != "" || bare.OrdersPoints != "" || len(bare.Bars) != 0 {
		t.Fatal("bare chart: a switched-off layer still drew")
	}
	if bare.BaseY != 214 {
		t.Fatalf("bare chart BaseY: got %d, want 214 (full plot height)", bare.BaseY)
	}

	// Prefs: defaults, explicit offs, unknown keys, corrupt input.
	if p := parseVizPrefs(""); p != defaultVizPrefs() {
		t.Fatalf("empty prefs: got %+v, want defaults", p)
	}
	if p := parseVizPrefs(`{"wicks": false, "later_slice": true}`); p.Wicks || !p.MAChannel || !p.VolumeStrip || p.BookDepth {
		t.Fatalf("stored prefs: got %+v, want only wicks off", p)
	}
	if p := parseVizPrefs(`{"book_depth": true}`); !p.BookDepth || !p.MAChannel {
		t.Fatalf("book depth prefs: got %+v, want book_depth on over the defaults", p)
	}
	if p := parseVizPrefs(`{"spark_hover": false}`); p.SparkHover || !p.MAChannel {
		t.Fatalf("spark prefs: got %+v, want spark_hover off over the defaults", p)
	}
	if p := parseVizPrefs("{not json"); p != defaultVizPrefs() {
		t.Fatalf("corrupt prefs: got %+v, want defaults", p)
	}

	// Save/load round trip through the real router.
	transport := &countingTransport{}
	app, _, q := buildCorpTestApp(t, transport)
	ctx := context.Background()
	user, err := q.CreateUser(ctx)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	cookie := sessionCookie(t, app, user.ID, fixtureCharA, "Fixture")
	code, _ := postForm(t, app, cookie, "/settings/visualizations", url.Values{
		"ma_channel": {"1"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save prefs: status %d, want 303", code)
	}
	// The chart form sets the chart switches only; the settings page's
	// hologram switch keeps its default.
	if got := app.vizPrefsFor(ctx, user.ID); got != (vizPrefs{MAChannel: true, Hologram: true}) {
		t.Fatalf("round trip: got %+v, want only ma_channel of the charts on", got)
	}
	code, _ = postForm(t, app, cookie, "/settings/visualizations", url.Values{
		"ma_channel": {"1"}, "wicks": {"1"}, "volume_strip": {"1"}, "spark_hover": {"1"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save all-on prefs: status %d, want 303", code)
	}
	if got := app.vizPrefsFor(ctx, user.ID); got != defaultVizPrefs() {
		t.Fatalf("round trip all-on: got %+v, want defaults", got)
	}
	code, _ = postForm(t, app, cookie, "/settings/visualizations", url.Values{
		"ma_channel": {"1"}, "wicks": {"1"}, "volume_strip": {"1"}, "book_depth": {"1"},
	})
	if code != http.StatusSeeOther {
		t.Fatalf("save book depth prefs: status %d, want 303", code)
	}
	if got := app.vizPrefsFor(ctx, user.ID); got != (vizPrefs{MAChannel: true, Wicks: true, VolumeStrip: true, BookDepth: true, Hologram: true}) {
		t.Fatalf("round trip book depth: got %+v, want every switch on", got)
	}
}

// Slice 2: the extended book chart set against a hand-computed
// fixture: the hub's best sell and best buy per day, on the price
// scale 80 to 130, y(v) = 10 + (130-v)/50*168.
func vizBookFixtureRows() []bookDay {
	return []bookDay{
		{Day: "2026-10-01", Sell: 110, Buy: 90, SellOrders: 10, BuyOrders: 20},
		{Day: "2026-10-02", Sell: 120, Buy: 100, SellOrders: 30, BuyOrders: 10},
		{Day: "2026-10-03", Sell: 100, Buy: 80, SellOrders: 0, BuyOrders: 40},
		{Day: "2026-10-04", Sell: 130, Buy: 110, SellOrders: 20, BuyOrders: 0},
	}
}

func TestVizBookChartSet(t *testing.T) {
	rows := vizBookFixtureRows()

	chart := buildBookChart(rows, true, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax())
	if chart == nil || !chart.Extended {
		t.Fatal("extended book chart not built")
	}
	if chart.Days != 4 || chart.First != "2026-10-01" || chart.Last != "2026-10-04" {
		t.Fatalf("chart span: %d days, %s to %s", chart.Days, chart.First, chart.Last)
	}
	if chart.SellPoints != "6.0,77.2 242.0,43.6 478.0,110.8 714.0,10.0" {
		t.Fatalf("best sell: got %s", chart.SellPoints)
	}
	if chart.BuyPoints != "6.0,144.4 242.0,110.8 478.0,178.0 714.0,77.2" {
		t.Fatalf("best buy: got %s", chart.BuyPoints)
	}
	// The band runs forward along the best sell and back along
	// the best buy.
	if chart.BandPoints != "6.0,77.2 242.0,43.6 478.0,110.8 714.0,10.0 714.0,77.2 478.0,178.0 242.0,110.8 6.0,144.4" {
		t.Fatalf("band: got %s", chart.BandPoints)
	}

	// Depth strip: paired bars on one count scale (max 40).
	// Zero-count sides draw no bar, so 6 bars for 4 days.
	if len(chart.DepthBars) != 6 {
		t.Fatalf("depth bars: got %d, want 6", len(chart.DepthBars))
	}
	if b := chart.DepthBars[0]; b.X != "12.0" || b.Y != "60.0" || b.W != "57.0" || b.H != "18.0" ||
		b.Side != "sell" || b.Title != "2026-10-01: 10 sell orders" {
		t.Fatalf("first depth bar: got %+v", b)
	}
	if b := chart.DepthBars[4]; b.X != "381.0" || b.Y != "6.0" || b.H != "72.0" || b.Side != "buy" {
		t.Fatalf("full-height depth bar: got %+v", b)
	}
	if chart.DepthMax != "40" {
		t.Fatalf("depth max: got %q, want 40", chart.DepthMax)
	}

	// Spread percent on its own scale, net of broker fees and
	// sales tax at perfect rates (11.9% to 18.3%). The points
	// match the gross shape: netting shifts the scale, not the
	// relative positions.
	if chart.SpreadPoints != "0.0,27.2 200.0,44.1 400.0,6.0 600.0,58.0" {
		t.Fatalf("spread points: got %s", chart.SpreadPoints)
	}
	if chart.SpreadHigh != "18.3%" || chart.SpreadLow != "11.9%" {
		t.Fatalf("spread labels: got %s to %s", chart.SpreadLow, chart.SpreadHigh)
	}

	// Off: the plain chart is the two best lines and nothing
	// else, on the same geometry.
	plain := buildBookTrendChart(rows)
	if plain == nil || plain.Extended {
		t.Fatal("plain book chart not built")
	}
	if plain.SellPoints != chart.SellPoints || plain.BuyPoints != chart.BuyPoints {
		t.Fatal("plain chart best lines differ from the extended chart's")
	}
	if plain.BandPoints != "" || plain.SpreadPoints != "" || len(plain.DepthBars) != 0 {
		t.Fatal("plain chart carries part of the extended set")
	}

	// A day with no bests drops out of the best lines and the
	// band closes over the gap; a day whose best buy is a joke bid
	// (under a tenth of the value) drops out of the band and the
	// spread. Scale here: 80 to 120.
	gap := []bookDay{
		{Day: "2026-11-01", Sell: 110, Buy: 90, SellOrders: 5, BuyOrders: 5},
		{Day: "2026-11-02", SellOrders: 5, BuyOrders: 5},
		{Day: "2026-11-03", Sell: 120, Buy: 80, SellOrders: 5, BuyOrders: 5},
	}
	g := buildBookChart(gap, true, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax())
	if g.SellPoints != "6.0,52.0 714.0,10.0" {
		t.Fatalf("gap best sell: got %s", g.SellPoints)
	}
	if g.BandPoints != "6.0,52.0 714.0,10.0 714.0,178.0 6.0,136.0" {
		t.Fatalf("gap band: got %s", g.BandPoints)
	}
	joke := append([]bookDay(nil), gap...)
	joke[1] = bookDay{Day: "2026-11-02", Sell: 100, Buy: 1, Value: 100, SellOrders: 5, BuyOrders: 5}
	if j := buildBookChart(joke, true, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax()); j.BandPoints != g.BandPoints || strings.Count(j.SpreadPoints, ",") != 2 {
		t.Fatalf("joke bid day: band %q spread %q, want the day left out of both", j.BandPoints, j.SpreadPoints)
	}

	// A flat spread (the same ratio every day, differing only in
	// float noise) draws as a flat line at the strip's middle,
	// with the labels at the true value.
	flat := []bookDay{
		{Day: "2026-12-01", Sell: 110, Buy: 100},
		{Day: "2026-12-02", Sell: 220, Buy: 200},
		{Day: "2026-12-03", Sell: 55, Buy: 50},
	}
	f := buildBookChart(flat, true, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax())
	if f.SpreadPoints != "0.0,32.0 300.0,32.0 600.0,32.0" {
		t.Fatalf("flat spread points: got %s", f.SpreadPoints)
	}
	if f.SpreadHigh != "4.1%" || f.SpreadLow != "4.1%" {
		t.Fatalf("flat spread labels: got %s to %s", f.SpreadLow, f.SpreadHigh)
	}

	if buildBookChart(rows[:1], true, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax()) != nil {
		t.Fatal("one row built a chart")
	}
}

// TestBookChartEndsOnARoundingSpan: an item whose prices differ only
// by float rounding once grew the price-axis ticks without end, until
// the server ran out of memory (2026-12-08). The chart now comes back
// with a handful of ticks.
func TestBookChartEndsOnARoundingSpan(t *testing.T) {
	hi := math.Nextafter(4, 5)
	rows := []bookDay{
		{Day: "2026-12-01", Value: 4, Sell: 4, Buy: 4},
		{Day: "2026-12-02", Value: hi, Sell: hi, Buy: 4},
	}
	chart := buildBookChart(rows, false, tradefees.PerfectBrokerFee(), tradefees.PerfectSalesTax())
	if chart == nil {
		t.Fatal("no chart for a near-flat series")
	}
	if n := len(chart.PriceTicks); n == 0 || n > maxAxisTicks {
		t.Fatalf("price ticks: %d, want between 1 and %d", n, maxAxisTicks)
	}
}
