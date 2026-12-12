package app

// The item page's stat pack section: the region's stored book
// statistics, its trend figures and the daily book chart, all read
// from stored rows (the stat pack row and its daily copies).
// Nothing here computes a statistic; the sweep did.

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	json "github.com/goccy/go-json"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/pricing"
	"evesynapse/internal/tradefees"
)

// trendFigure is one formatted percent change with its direction
// ("up", "down" or "" for flat or unknown).
type trendFigure struct {
	Text string // "+8.2%", "" when there is no comparison day
	Dir  string
}

func newTrendFigure(v sql.NullFloat64) trendFigure {
	if !v.Valid || math.IsNaN(v.Float64) || math.IsInf(v.Float64, 0) {
		return trendFigure{}
	}
	f := trendFigure{Text: fmt.Sprintf("%+.1f%%", v.Float64)}
	switch rounded := math.Round(v.Float64*10) / 10; {
	case rounded > 0:
		f.Dir = "up"
	case rounded < 0:
		f.Dir = "down"
	}
	return f
}

// statSideRow is one side of the book as the statistics table shows it.
type statSideRow struct {
	Label  string
	Side   string // "sell" or "buy"
	Has    bool   // the side has orders in the region
	Best   string // the hub's best order (AskBest / BidBest)
	Near   string // depth: units and orders within 5% of the hub's best
	Orders string // orders on the side across the whole region
	Volume string // units on the side across the whole region
	// The best now against the hub's daily best 1, 7 and 30 days back,
	// stored at the sweep (market_value_moves ask_chg_* / bid_chg_*,
	// schema 222).
	Chg1, Chg7, Chg30 trendFigure
}

// bookDepthBar is one day's order count for one side of the book,
// as SVG geometry in the depth strip.
type bookDepthBar struct {
	X, Y, W, H string
	Side       string // "sell" or "buy"
	Title      string
}

// bookDay is one day of the book chart's input: its two lines (Sell
// over Buy), the value line, and the day's order counts and units.
// The item page's order book history fills Sell and Buy with the hub's
// best sell and best buy (market_region_stats_daily ask_best and
// bid_best, schema 221) and Value with the estimated value's daily
// close; the basket page fills Sell with its worth at estimated value
// and Buy with what it sells for now.
type bookDay struct {
	Day                                          string
	Sell, Buy, Value                             float64
	SellOrders, BuyOrders, SellVolume, BuyVolume int64
}

// bookDaysFromStats maps the stored daily rows to the order book
// history's input: the hub's best prices and the value close.
func bookDaysFromStats(rows []db.ListMarketRegionStatsDailyRecentRow) []bookDay {
	out := make([]bookDay, len(rows))
	for i, r := range rows {
		out[i] = bookDay{Day: r.Day, Sell: r.AskBest, Buy: r.BidBest, Value: r.Mark,
			SellOrders: r.SellOrders, BuyOrders: r.BuyOrders, SellVolume: r.SellVolume, BuyVolume: r.BuyVolume}
	}
	return out
}

// degenerateBookDay reports a day whose best buy is a joke bid
// (pricing.DegenerateBidRatio of the value, else of the best sell): no
// spread is drawn or quoted for it.
func degenerateBookDay(r bookDay) bool {
	ref := r.Value
	if ref <= 0 {
		ref = r.Sell
	}
	return ref > 0 && r.Buy < pricing.DegenerateBidRatio*ref
}

// bookTrendChart is the daily best sell and best buy at the hub and
// the estimated value's daily close over the stored days, as SVG
// geometry. With Extended set (the account's book_depth switch), it
// also carries the band between the two best prices, a depth strip of
// the per-day order counts, and the daily spread percent series.
type bookTrendChart struct {
	Width, Height int
	SellPoints    string
	BuyPoints     string
	ValuePoints   string // the estimated value's daily close (mark), the engine's line
	High, Low     string // axis labels, ISK
	First, Last   string // date labels
	Days          int

	Extended     bool
	BandPoints   string // polygon between the two best lines
	DepthWidth   int
	DepthHeight  int
	DepthBars    []bookDepthBar
	DepthMax     string // the depth strip's top count, formatted
	SpreadWidth  int
	SpreadHeight int
	SpreadPoints string
	SpreadHigh   string // axis labels, percent
	SpreadLow    string

	// The price plot's marks and words (drawn at its own aspect, like
	// the price history chart, so labels stay crisp): a point per day
	// on each typical line, a hover column per day for the site's chart
	// tip (every figure that day), value gridlines and date labels.
	SellDots   []bookDot
	BuyDots    []bookDot
	ValueDots  []bookDot
	Hits       []pfHit
	PriceTicks []bookTick
	DateTicks  []bookTick
}

type bookDot struct{ X, Y float64 }

// bookTick is one axis label: its gridline's Y and label baseline for
// values, its X and text anchor for dates.
type bookTick struct {
	X, Y, LabelY  float64
	Label, Anchor string
}

// statPackView is the item page's stat pack section.
type statPackView struct {
	HasData      bool
	NoOrders     bool // no row, and a sweep of the region is current: the item has no orders there
	Age          string
	Source       string        // "Global PLEX market" on a global-book row
	HubScope     string        // where the hub figures come from ("Jita 4-4")
	Sides        []statSideRow // sell side, then buy side
	BuySideEmpty bool          // the best buy is a joke bid (pricing.BuySideEmpty)
	// The estimated value's change against its daily close 1, 7 and 30
	// days back (market_value_moves).
	ValueChg1, ValueChg7, ValueChg30 trendFigure
	MATrend                          trendFigure // VWAP (7d) against VWAP (30d)
	HoldDays                         int64       // days of the last 7 that 7d VWAP held on that side of 30d
	Signal                           string      // momentum against the value anchor (markethistory.ReadValueTrend)
	VsValue                          trendFigure // estimated value against VWAP (7d)
	Volatility                       string      // "3.2%": the one volatility figure (swing_30d), "" when none
	ValueNow                         string      // the estimated value, ISK, "" when none
	Read                             string      // a short rule-based read of trend, value and risk (marketRead), "" when too little data
	HistoryDays                      int64
	TradedPerDay                     string // 30-day average traded volume, "" when none recorded
	Chart                            *bookTrendChart
	Changes                          []marketChangeRow // the change feed for this type and region (schema 106)
}

const bookTrendDays = 90

// attachStatPack fills the item's stat pack section for its region.
func (app *Application) attachStatPack(ctx context.Context, item *marketItem, viewer *tradeViewer) {
	if item == nil {
		return
	}
	packs, err := app.loadStatPacks(ctx, item.RegionID, []int64{item.TypeID})
	if err != nil {
		logging.Errorf("market: stat pack for type %d: %v", item.TypeID, err)
		return
	}
	p := packs[item.TypeID]
	view := &statPackView{}
	item.Pack = view
	if p == nil || p.Own == nil {
		view.NoOrders = app.regionSweepCurrent(ctx, item.RegionID, time.Now())
		return
	}
	own := p.Own
	view.HasData = true
	view.Age = ageText(time.Now(), own.UpdatedAt)
	if p.FromGlobal {
		view.Source = "Global PLEX market"
	}
	// The hub figures are the engine's (the same as the cards above);
	// the order and unit counts are the whole region's from the sweep.
	view.HubScope = item.HubScope
	ip, hasIP := app.GetItemPrice(ctx, item.RegionID, item.TypeID)
	if hasIP && int64(ip.RegionID) != item.RegionID {
		hasIP = false
	}
	isk := func(v float64) string {
		if v <= 0 {
			return "—"
		}
		return esi.FormatISK(v)
	}
	sell := statSideRow{Label: "Sell orders", Side: "sell", Has: own.SellOrders > 0,
		Best: "—", Orders: esi.FormatInt(own.SellOrders), Volume: esi.FormatInt(own.SellVolume)}
	buy := statSideRow{Label: "Buy orders", Side: "buy", Has: own.BuyOrders > 0,
		Best: "—", Orders: esi.FormatInt(own.BuyOrders), Volume: esi.FormatInt(own.BuyVolume)}
	if hasIP {
		sell.Best, sell.Near = isk(ip.AskBest), nearDepthText(ip.AskNearVol, ip.AskNearOrders)
		buy.Best, buy.Near = isk(ip.BidBest), nearDepthText(ip.BidNearVol, ip.BidNearOrders)
		view.BuySideEmpty = pricing.BuySideEmpty(ip)
	}
	view.Sides = []statSideRow{sell, buy}
	var (
		swing   sql.NullFloat64
		sig     string
		vsValue sql.NullFloat64
		valBand sql.NullFloat64
	)
	if mv, err := app.queries.ListMarketValueMovesForTypes(ctx, db.ListMarketValueMovesForTypesParams{
		RegionID: own.RegionID, TypeIds: []int64{item.TypeID},
	}); err != nil {
		logging.Errorf("market: value moves for type %d: %v", item.TypeID, err)
	} else if len(mv) > 0 {
		view.ValueChg1, view.ValueChg7, view.ValueChg30 = newTrendFigure(mv[0].Chg1d), newTrendFigure(mv[0].Chg7d), newTrendFigure(mv[0].Chg30d)
		swing = mv[0].Swing30d
		sig, vsValue, valBand = mv[0].Signal, mv[0].VsValuePct, mv[0].ValueBand
		view.Sides[0].Chg1, view.Sides[0].Chg7, view.Sides[0].Chg30 = newTrendFigure(mv[0].AskChg1d), newTrendFigure(mv[0].AskChg7d), newTrendFigure(mv[0].AskChg30d)
		view.Sides[1].Chg1, view.Sides[1].Chg7, view.Sides[1].Chg30 = newTrendFigure(mv[0].BidChg1d), newTrendFigure(mv[0].BidChg7d), newTrendFigure(mv[0].BidChg30d)
		if swing.Valid {
			view.Volatility = fmt.Sprintf("%.1f%%", swing.Float64)
		}
	}
	view.MATrend = newTrendFigure(own.MaTrendPct)
	view.HoldDays = own.MoverHoldDays
	if hasIP && ip.Mark > 0 {
		view.ValueNow = esi.FormatISK(ip.Mark)
		view.Signal = sig
		view.VsValue = newTrendFigure(vsValue)
		view.Read = marketRead(ip.UnconstrainedMark(), own.TradedAvg7d, own.TradedAvg30d, ip.AskBest, own.MaTrendPct, swing,
			sig, vsValue, valBand, pricing.BuySideEmpty(ip), own.AvgDailyVolume30d)
	}
	view.HistoryDays = own.HistoryDays
	if own.AvgDailyVolume30d > 0 {
		view.TradedPerDay = esi.FormatInt(int64(math.Round(own.AvgDailyVolume30d)))
	}
	// The book chart's read window: with the account's book_depth
	// switch on, the chart set follows the item page's shared range
	// parameter; off, the read is the standing 90 days, exactly as
	// before.
	days := bookTrendDays
	extended := item.Viz.BookDepth
	if extended {
		_, days = vizRangeDays(item.ChartRange)
	}
	rows, err := app.queries.ListMarketRegionStatsDailyRecent(ctx, db.ListMarketRegionStatsDailyRecentParams{
		RegionID: own.RegionID, TypeID: item.TypeID,
		Since:    time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02"),
		RowLimit: int32(days),
	})
	if err != nil {
		logging.Errorf("market: book trend for type %d: %v", item.TypeID, err)
		return
	}
	// The spread series and the per-day spread tips are net of
	// broker fees and sales tax at the region hub's station, for
	// the viewer: the same rates as the spread card above.
	var broker, salesTax float64
	if stationID, ok := marketHubStations[item.RegionID]; ok {
		broker, salesTax, _ = app.tradeRatesFor(ctx, viewer, stationID)
	} else {
		broker, salesTax = app.tradeRatesNoStation(viewer)
	}
	view.Chart = buildBookChart(bookDaysFromStats(rows), extended, broker, salesTax)
}

// bestMoves is a hub best price now against its stored daily best 1,
// 7 and 30 days back: the day itself, else up to 2 days earlier, so a
// day the sweep missed does not blank the figure. skip leaves out days
// whose figure is no price (a joke bid). Empty until the history holds
// the day (hub bests are stored from schema 221 on).
// marketRead words a short read of where the item stands, from rules
// over stored figures (no model): the trend (VWAP (7d) against VWAP
// (30d)), the estimated value as the anchor (recent trades against
// it), the Best Sell against both, and the risk (volatility, buyers,
// volume). "" when there is no trade history to read.
func marketRead(value, vwap7, vwap30, bestSell float64, trend, swing sql.NullFloat64, signal string, vsValue, valueBand sql.NullFloat64, noBuyers bool, dailyVol float64) string {
	if !vsValue.Valid || !valueBand.Valid {
		return ""
	}
	tr := trend.Float64
	if !trend.Valid && vwap7 > 0 && vwap30 > 0 {
		tr = (vwap7 - vwap30) / vwap30 * 100
	}
	vt := markethistory.ValueTrend{Label: signal, Trend: tr, Gap: vsValue.Float64, Band: valueBand.Float64, HasTrend: signal != ""}
	anchor := "the estimated value is in line with VWAP (7d)"
	switch {
	case vt.Gap > vt.Band:
		anchor = fmt.Sprintf("the estimated value is %.1f%% above VWAP (7d)", vt.Gap)
	case vt.Gap < -vt.Band:
		anchor = fmt.Sprintf("the estimated value is %.1f%% under VWAP (7d)", -vt.Gap)
	}
	var out []string
	switch vt.Label {
	case "Stretched":
		out = append(out, fmt.Sprintf("Uptrend running ahead of trades: VWAP (7d) is %.1f%% above VWAP (30d) and %s, so the move may be stretched.", vt.Trend, anchor))
	case "Supported":
		out = append(out, fmt.Sprintf("Uptrend backed by trades: VWAP (7d) is %.1f%% above VWAP (30d) and %s.", vt.Trend, anchor))
	case "Pullback":
		out = append(out, fmt.Sprintf("Uptrend with the price pulled back: VWAP (7d) is %.1f%% above VWAP (30d) and %s.", vt.Trend, anchor))
	case "Rebound":
		out = append(out, fmt.Sprintf("Downtrend with the price bouncing: VWAP (7d) is %.1f%% under VWAP (30d) and %s.", -vt.Trend, anchor))
	case "Discount":
		out = append(out, fmt.Sprintf("Downtrend into a discount: VWAP (7d) is %.1f%% under VWAP (30d) and %s.", -vt.Trend, anchor))
	case "Falling":
		out = append(out, fmt.Sprintf("Downtrend: VWAP (7d) is %.1f%% under VWAP (30d), %s.", -vt.Trend, anchor))
	case "Range":
		out = append(out, "Range-bound: VWAP (7d) is within 2% of VWAP (30d), "+anchor+".")
	default:
		out = append(out, "Against recent trades, "+anchor+".")
	}
	switch {
	case bestSell > 1.1*vwap7 && bestSell > 1.1*value:
		out = append(out, fmt.Sprintf("Best Sell is %.1f%% above recent trades, a premium that tends to revert.", (bestSell-vwap7)/vwap7*100))
	case noBuyers:
		out = append(out, "No real buy orders at the hub.")
	}
	switch {
	case swing.Valid && swing.Float64 >= 8:
		out = append(out, fmt.Sprintf("Volatile: Volatility (30d) is %.1f%%.", swing.Float64))
	case dailyVol > 0 && dailyVol < 5:
		out = append(out, fmt.Sprintf("Thin: about %s units trade a day.", esi.FormatInt(int64(math.Round(dailyVol)))))
	case swing.Valid && swing.Float64 <= 1.5:
		out = append(out, fmt.Sprintf("Steady: Volatility (30d) is %.1f%%.", swing.Float64))
	}
	return strings.Join(out, " ")
}

// buildBookTrendChart shapes the daily rows into two polylines on a
// shared price scale; nil under two days. The rates are zero, so the
// per-day spread tips read the raw gap: the basket value chart
// reuses this shape for holdings, not for a round trip at a
// station, and its gap is not a trade spread.
func buildBookTrendChart(rows []bookDay) *bookTrendChart {
	return buildBookChart(rows, false, 0, 0)
}

// buildBookChart is buildBookTrendChart plus, when extended, the
// best-price lines and band (the price scale widens to the daily
// bests so the band fits), the depth strip and the spread series.
// broker and salesTax are the round-trip rates for the viewer at
// the region hub's station; the spread series and the per-day
// spread tips are net of them.
func buildBookChart(rows []bookDay, extended bool, broker, salesTax float64) *bookTrendChart {
	if len(rows) < 2 {
		return nil
	}
	const w, h, padTop, padBottom, padX = 720, 200, 10, 22, 6
	lo, hi := math.Inf(1), math.Inf(-1)
	consider := func(v float64) {
		if v > 0 {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	// The scale follows the estimated value when the rows carry it: a
	// best price within 3 times of the value's range widens it, one
	// further out (a joke ask or bid) is drawn clipped at the edge
	// instead of flattening every other line. Without values the best
	// prices set the scale.
	vlo, vhi := math.Inf(1), math.Inf(-1)
	for _, r := range rows {
		if r.Value > 0 {
			vlo, vhi = math.Min(vlo, r.Value), math.Max(vhi, r.Value)
		}
	}
	hasValue := !math.IsInf(vlo, 0)
	near := func(v float64) bool { return !hasValue || (v >= vlo/3 && v <= vhi*3) }
	for _, r := range rows {
		consider(r.Value)
		if near(r.Sell) {
			consider(r.Sell)
		}
		if near(r.Buy) {
			consider(r.Buy)
		}
	}
	if math.IsInf(lo, 0) {
		return nil
	}
	// A flat series, or one whose ends differ only by float rounding
	// (an averaged value a unit in the last place apart), gets a
	// visible band around it.
	if hi-lo <= math.Abs(hi)*1e-9 {
		hi, lo = hi*1.01+1, lo*0.99
	}
	n := len(rows)
	x := func(i int) float64 { return padX + float64(i)*float64(w-2*padX)/float64(n-1) }
	y := func(v float64) float64 {
		v = math.Max(lo, math.Min(hi, v)) // a far best price clips at the edge
		return padTop + (hi-v)/(hi-lo)*float64(h-padTop-padBottom)
	}
	line := func(pick func(bookDay) float64) string {
		var b strings.Builder
		for i, r := range rows {
			v := pick(r)
			if v <= 0 {
				continue
			}
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(strconv.FormatFloat(x(i), 'f', 1, 64))
			b.WriteByte(',')
			b.WriteString(strconv.FormatFloat(y(v), 'f', 1, 64))
		}
		return b.String()
	}
	chart := &bookTrendChart{
		Width: w, Height: h, Days: n,
		SellPoints:  line(func(r bookDay) float64 { return r.Sell }),
		BuyPoints:   line(func(r bookDay) float64 { return r.Buy }),
		ValuePoints: line(func(r bookDay) float64 { return r.Value }),
		High:        esi.FormatISK(hi), Low: esi.FormatISK(lo),
		First: rows[0].Day, Last: rows[n-1].Day,
		Extended: extended,
	}
	decorateBookChart(chart, rows, x, y, lo, hi, extended, w, h, broker, salesTax)
	if !extended {
		return chart
	}
	chart.BandPoints = bookBandPoints(rows, x, y)
	chart.DepthWidth, chart.DepthHeight, chart.DepthBars, chart.DepthMax = bookDepthStrip(rows)
	chart.SpreadWidth, chart.SpreadHeight, chart.SpreadPoints, chart.SpreadHigh, chart.SpreadLow = bookSpreadSeries(rows, broker, salesTax)
	return chart
}

// bookBandPoints is the polygon between the daily best sell and
// best buy lines: forward along the best sell, back along the best
// buy. Only days carrying both bests, and no joke bid, take part;
// under two such days there is no band.
func bookBandPoints(rows []bookDay, x func(int) float64, y func(float64) float64) string {
	var top, bottom []string
	for i, r := range rows {
		if r.Sell <= 0 || r.Buy <= 0 || degenerateBookDay(r) {
			continue
		}
		pt := func(v float64) string {
			return strconv.FormatFloat(x(i), 'f', 1, 64) + "," + strconv.FormatFloat(y(v), 'f', 1, 64)
		}
		top = append(top, pt(r.Sell))
		bottom = append(bottom, pt(r.Buy))
	}
	if len(top) < 2 {
		return ""
	}
	for i, j := 0, len(bottom)-1; i < j; i, j = i+1, j-1 {
		bottom[i], bottom[j] = bottom[j], bottom[i]
	}
	return strings.Join(append(top, bottom...), " ")
}

// bookDepthStrip shapes the per-day order counts into paired bars,
// sell then buy for each day, on one shared count scale.
func bookDepthStrip(rows []bookDay) (int, int, []bookDepthBar, string) {
	const w, h, pad = 600, 84, 6
	var maxCount int64
	for _, r := range rows {
		maxCount = max(maxCount, r.SellOrders, r.BuyOrders)
	}
	if maxCount <= 0 {
		return w, h, nil, ""
	}
	n := len(rows)
	slot := float64(w) / float64(n)
	barW := slot * 0.38
	base := float64(h - pad)
	plot := float64(h - 2*pad)
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	bars := make([]bookDepthBar, 0, 2*n)
	for i, r := range rows {
		bar := func(side string, count int64, xOff float64) bookDepthBar {
			bh := float64(count) / float64(maxCount) * plot
			return bookDepthBar{
				X: num(float64(i)*slot + xOff), Y: num(base - bh),
				W: num(barW), H: num(bh),
				Side:  side,
				Title: fmt.Sprintf("%s: %s %s orders", r.Day, esi.FormatInt(count), side),
			}
		}
		if r.SellOrders > 0 {
			bars = append(bars, bar("sell", r.SellOrders, slot*0.08))
		}
		if r.BuyOrders > 0 {
			bars = append(bars, bar("buy", r.BuyOrders, slot*0.54))
		}
	}
	return w, h, bars, esi.FormatInt(maxCount)
}

// bookSpreadSeries is the daily spread percent between the day's
// best buy and best sell, net of broker fees and sales tax at the
// given rates, across the days carrying both and no joke bid, drawn
// on its own scale. The series prices each day at the current rates:
// the rates of the day itself are not stored.
func bookSpreadSeries(rows []bookDay, broker, salesTax float64) (int, int, string, string, string) {
	const w, h, pad = 600, 64, 6
	vals := make([]float64, len(rows))
	ok := make([]bool, len(rows))
	lo, hi := math.Inf(1), math.Inf(-1)
	count := 0
	for i, r := range rows {
		if r.Sell <= 0 || r.Buy <= 0 || degenerateBookDay(r) {
			continue
		}
		v := tradefees.NetSpreadPct(r.Buy, r.Sell, broker, salesTax)
		vals[i], ok[i] = v, true
		lo, hi = math.Min(lo, v), math.Max(hi, v)
		count++
	}
	if count < 2 {
		return w, h, "", "", ""
	}
	// The plot scale spans at least two tenths of a point: a
	// series flatter than that is a flat line at the middle, not
	// float noise stretched over the whole strip. The labels keep
	// the true extremes.
	slo, shi := lo, hi
	if shi-slo < 0.2 {
		mid := (hi + lo) / 2
		shi, slo = mid+0.1, mid-0.1
	}
	n := len(rows)
	num := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	var b strings.Builder
	for i := range rows {
		if !ok[i] {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(num(float64(i) * float64(w) / float64(n-1)))
		b.WriteByte(',')
		b.WriteString(num(pad + (shi-vals[i])/(shi-slo)*float64(h-2*pad)))
	}
	return w, h, b.String(), fmt.Sprintf("%.1f%%", hi), fmt.Sprintf("%.1f%%", lo)
}

// allRegionsCap bounds the all-regions strip.
const allRegionsCap = 100

// attachAllRegionStats fills the regions table with every region the
// engine prices this type in (its own sweeps and the labeled fallback),
// cheapest buy price first, regions with no hub sell order last.
func (app *Application) attachAllRegionStats(ctx context.Context, item *marketItem) {
	ipByRegion := make(map[int64]pricing.ItemPrice)
	if ipRows, err := app.GetItemPricesByType(ctx, item.TypeID); err == nil {
		for _, ip := range ipRows {
			ipByRegion[int64(ip.RegionID)] = ip
		}
	}
	sweptAt := make(map[int64]time.Time)
	if rows, err := regionStats(app.queries.ListMarketRegionStatsByType(ctx, item.TypeID)); err != nil {
		logging.Errorf("market: region stats for type %d: %v", item.TypeID, err)
	} else {
		for i := range rows {
			sweptAt[rows[i].RegionID] = rows[i].SweptAt
		}
	}
	ids := make([]int64, 0, len(ipByRegion))
	for id := range ipByRegion {
		if id != globalMarketRegion && !isMadeUpMarketRegion(id) && !nonMarketRegion(id) {
			ids = append(ids, id)
		}
	}
	names := map[int64]string{}
	if rows, err := app.queries.ListSDERegionNames(ctx, ids); err == nil {
		for _, r := range rows {
			names[r.RegionID] = r.Name
		}
	}
	now := time.Now().UTC()
	closes := app.valueChanges7(ctx, item.TypeID, ids, now)
	out := make([]marketRegionStatRow, 0, len(ids))
	for _, id := range ids {
		name := names[id]
		if name == "" {
			name = "Region " + strconv.FormatInt(id, 10)
		}
		_, market := app.marketRegionName(ctx, id)
		row := marketRegionStatRow{TypeID: item.TypeID, RegionID: id, RegionName: name, Market: market, Active: id == item.RegionID}
		if regionPriceRow(&row, ipByRegion[id], closes[id], sweptAt[id], now) {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.ask > 0) != (b.ask > 0) {
			return a.ask > 0
		}
		if a.ask != b.ask {
			return a.ask < b.ask
		}
		return a.RegionName < b.RegionName
	})
	if len(out) > allRegionsCap {
		out = out[:allRegionsCap]
	}
	item.RegionStats = append(item.RegionStats[:0], out...)
}

// decorateBookChart adds the price plot's points, per-day hover
// columns (the site's chart tip: every figure that day), round value
// gridlines and first, middle and last date labels.
func decorateBookChart(c *bookTrendChart, rows []bookDay, x func(int) float64, y func(float64) float64, lo, hi float64, extended bool, w, h int, broker, salesTax float64) {
	n := len(rows)
	for i, r := range rows {
		xi := x(i)
		if r.Sell > 0 {
			c.SellDots = append(c.SellDots, bookDot{X: xi, Y: y(r.Sell)})
		}
		if r.Buy > 0 {
			c.BuyDots = append(c.BuyDots, bookDot{X: xi, Y: y(r.Buy)})
		}
		if r.Value > 0 {
			c.ValueDots = append(c.ValueDots, bookDot{X: xi, Y: y(r.Value)})
		}
		rowsTip := []pfTipRow{}
		if r.Value > 0 {
			rowsTip = append(rowsTip, pfTipRow{"Estimated value", esi.FormatISK(r.Value) + " ISK", "mt-swatch-value"})
		}
		if r.Sell > 0 {
			rowsTip = append(rowsTip, pfTipRow{"Best Sell", esi.FormatISK(r.Sell) + " ISK", "mt-swatch-sell"})
		}
		if r.Buy > 0 {
			rowsTip = append(rowsTip, pfTipRow{"Best Buy", esi.FormatISK(r.Buy) + " ISK", "mt-swatch-buy"})
		}
		switch {
		case r.Sell > 0 && r.Buy > 0 && degenerateBookDay(r):
			rowsTip = append(rowsTip, pfTipRow{"Spread %", "no real buyers", "mt-swatch-spread"})
		case r.Sell > 0 && r.Buy > 0:
			rowsTip = append(rowsTip, pfTipRow{"Spread %", fmt.Sprintf("%.1f%%", tradefees.NetSpreadPct(r.Buy, r.Sell, broker, salesTax)), "mt-swatch-spread"})
		}
		rowsTip = append(rowsTip,
			pfTipRow{"Sell orders", esi.FormatInt(r.SellOrders) + " for " + esi.FormatInt(r.SellVolume) + " units", ""},
			pfTipRow{"Buy orders", esi.FormatInt(r.BuyOrders) + " for " + esi.FormatInt(r.BuyVolume) + " units", ""})
		cells := make([][3]string, len(rowsTip))
		for k, t := range rowsTip {
			cells[k] = [3]string{t.Label, t.Value, t.Class}
		}
		js, _ := json.Marshal(cells)
		left, right := 0.0, float64(w)
		if i > 0 {
			left = (x(i-1) + xi) / 2
		}
		if i < n-1 {
			right = (xi + x(i+1)) / 2
		}
		heading := r.Day
		if d, err := time.Parse("2006-01-02", r.Day); err == nil {
			heading = d.Format("Mon, Jan 2 2006")
		}
		c.Hits = append(c.Hits, pfHit{X: left, W: right - left, Date: heading, Label: heading, Rows: string(js)})
	}
	step := niceStep((hi - lo) / 4)
	for _, v := range tickRange(math.Ceil(lo/step)*step, hi+step*1e-9, step) {
		yy := y(v)
		c.PriceTicks = append(c.PriceTicks, bookTick{Y: yy, LabelY: yy - 3, Label: pfShortISK(v)})
	}
	for k, i := range []int{0, n / 2, n - 1} {
		if k == 1 && (i == 0 || i == n-1) {
			continue
		}
		label := rows[i].Day
		if d, err := time.Parse("2006-01-02", rows[i].Day); err == nil {
			label = d.Format("Jan 2")
		}
		anchor := []string{"start", "middle", "end"}[k]
		c.DateTicks = append(c.DateTicks, bookTick{X: x(i), LabelY: float64(h - 6), Label: label, Anchor: anchor})
	}
}
