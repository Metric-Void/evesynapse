package tradefinder

// Tradefinder: the cross-region route
// screen. It reads only stored rows -- the worker's per-(region,
// type) book statistics (market_region_stats, schema 031) for both
// ends of the route, the per-(station, type) bests
// (market_station_stats, schema 032) for the best-price hints,
// and the sweeps' stored 7-day average traded volume at the
// destination (schema 035) for the sold-per-day figure. It
// never calls out: rendering is a few small bounded reads --
// the route filtering, margin math, and ranking all happen in
// one SQL query capped at tradefinderRowCap rows, so a page
// load costs the same whether the regions hold ten thousand
// or a hundred thousand stored rows.
//
// Formula (mirrored in the page copy): a haul. Buy from the
// origin's sell orders, carry it over, list it in the destination.
// Both legs pay broker fees (the origin's on the buy, the
// destination's on the sale) and the sale pays sales tax, all at
// the viewer's skills and standings, so the margin is net:
//
//	buy cost       = origin typical sell * (1 + origin broker fee)
//	sell proceeds  = destination typical sell * (1 - sales tax - destination broker fee)
//	margin per item = sell proceeds - buy cost
//	margin %        = margin / buy cost * 100
//	units per day   = min(destination sold per day,
//	                      origin's stock on sale)
//	profit per day  = margin * units per day
//
// What the destination sells a day is how fast listed stock moves;
// the origin's open sell volume is how much there is to buy. A row
// with either at zero cannot move, so it drops out instead of
// showing a fantasy number. A destination price over ten times the
// origin's is a long shot (a thin book, or a price nobody pays), so
// those routes are hidden unless the viewer opts in.
// A route whose destination has no recorded history yet has no
// sold-per-day figure at all (history is fetched per item, and only
// The Forge's liquid core is kept warm without being asked). Those
// routes are not dropped silently: they list apart as pending, and
// a signed-in view queues the destination history for the best of
// them, so they rank into the table as their figures arrive.
// Figures older than three days on EITHER side are excluded: a
// route priced off a stale book is not a route. Routes out of a
// degenerate origin buy book (lowballRoute) are hidden unless the
// viewer opts in: real, but not trade routes.
// An endpoint region with no stored row for a type reads the
// type's row on ESI's global market instead -- the global book
// is that type's own market (PLEX trades there, in no hub) --
// and a region row always wins where both exist.

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/humanize"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/tradefees"
)

// tradefinderRowCap caps how many routes one render lists. The
// sort is by estimated daily profit, so the cap keeps the best
// routes and drops the long tail.
const tradefinderRowCap = 100

// defaultTradefinderMinMarginPct is the floor the margin filter
// starts at: below this the gap rarely survives the trip.
const defaultTradefinderMinMarginPct = 5.0

// tradefinderMaxStatAge is the freshness rule: stats older than
// this on either side of a route exclude the route.
const tradefinderMaxStatAge = 3 * 24 * time.Hour

// tradefinderPendingCap caps the pending list, and with it how many
// destination histories one view queues.
const tradefinderPendingCap = 25

// defaultTradefinderDestination is the default sell-in region:
// Domain (Amarr), the biggest hub outside The Forge.
const defaultTradefinderDestination = int64(10000043)

// tradefinderRow is one route line, display-ready.
type tradefinderRow struct {
	TypeID     int64
	ItemName   string
	BuyPrice   string // esi.FormatISK, origin best sell (what buying costs)
	SellPrice  string // esi.FormatISK, destination best sell (listed) or best buy (instant)
	ProfitItem string // esi.FormatISK, net margin per item
	MarginPct  string // "12.3%", net of broker fees and sales tax
	SoldPerDay string // esi.FormatInt, sold per day at destination
	ProfitDay  string // esi.FormatISK, estimated daily profit
	// BuySpark and SellSpark are the price hover cards for the two
	// prices: each region's stored 30-day typical ask line.
	BuySpark, SellSpark template.HTML

	// Best-price hints from the station grain: where the cheapest
	// sell order in the origin and the highest buy order in the
	// destination actually sit. Empty name = no such order.
	OriginStation module.PlaceRef
	OriginBest    string // esi.FormatISK, "" when no sell order
	DestStation   module.PlaceRef
	DestBest      string // esi.FormatISK, "" when no buy order

	marginPct, profit float64 // net figures, for the re-rank after netting
}

// tradefinderPendingRow is a route that passes the price rules but
// has no sold-per-day figure at the destination yet.
type tradefinderPendingRow struct {
	TypeID     int64
	ItemName   string
	BuyPrice   string
	SellPrice  string
	ProfitItem string
	MarginPct  string
	BuySpark   template.HTML
	SellSpark  template.HTML
}

// tradefinderView is the /market/tradefinder/ page body.
type tradefinderView struct {
	OriginID      int64
	OriginName    string
	DestID        int64
	DestName      string
	OriginPicker  module.RegionPicker
	DestPicker    module.RegionPicker
	MinMargin     string // margin-% floor as typed (echoed in the form)
	MinISK        int64  // destination 7-day average ISK-traded/day floor
	MinISKParam   string
	MinISKChoices []markethistory.ISKFloorChoice
	MinVolume     int64  // optional sold-per-day floor from ?minvol=
	Scope         string // the raw ?scope= value, carried by the filter form
	Selector      *module.ScopeSelector
	Lowball       bool   // include long-shot routes (hidden by default)
	Instant       bool   // sell at once into the destination's best buy, not listed at its best sell
	FloorText     string // the destination's activity floors, worded ("100M ISK and 10 trades")
	SameRegion    bool   // origin == destination: a valid but empty case
	OriginHasData bool   // a sweep has covered the origin region
	DestHasData   bool   // a sweep has covered the destination region
	OriginAsOf    string // "<region> figures last gathered Oct 4, 3:04 PM", when gathered
	DestAsOf      string
	Rows          []tradefinderRow
	// Pending is the routes still waiting on a destination
	// sold-per-day figure (see the file comment).
	Pending []tradefinderPendingRow
}

// HasData reports whether both ends have any stored figures at
// all. Either end empty is the still-gathering state, never a
// table of nothing.
func (v *tradefinderView) HasData() bool {
	return v != nil && v.OriginHasData && v.DestHasData
}

// handleMarketTradefinder renders the tradefinder from stored
// rows only. Filters ride the query string (origin, destination,
// minmargin, minvol) so a view is shareable and a reload is free.
// No sweep state means the still-gathering state; the page
// never triggers a fetch.
var tradefinderCache = module.NewViewCache[tradefinderView](30*time.Second, 128)

func canonicalTradefinderQuery(q map[string][]string) url.Values {
	out := url.Values{}
	for _, k := range []string{"origin", "destination", "minmargin", "minisk", "minvol", "lowball", "sale", "scope"} {
		if v := module.QueryValue(q, k); v != "" {
			out.Set(k, v)
		}
	}
	return out
}

func (app *page) handleMarketTradefinder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	data := &PageData{ShellData: app.deps.PublicShell(ctx)} // public: stored market data only
	isCSV := r.URL.Query().Get("format") == "csv"
	var view *tradefinderView
	if app.deps.UserID(ctx) == 0 {
		canon := canonicalTradefinderQuery(r.URL.Query())
		key := fmt.Sprintf("%p:%s", app.deps, canon.Encode())
		view = tradefinderCache.GetOrBuild(key, func() (*tradefinderView, bool) {
			v := app.buildTradefinderView(ctx, canon)
			app.attachTradefinderSparks(ctx, v)
			return v, v.HasData() || len(v.Pending) > 0
		})
	} else {
		view = app.buildTradefinderView(ctx, r.URL.Query())
		// Pending routes are wanted, and the history worker brings their
		// sold-per-day figure up to date (refreshWantedAvgVolumes).
		app.queueTradefinderPending(ctx, view)
		if !isCSV {
			app.attachTradefinderSparks(ctx, view)
		}
	}
	if isCSV {
		app.serveTradefinderCSV(w, view)
		return
	}
	data.MarketTradefinder = view
	app.deps.Render(ctx, w, http.StatusOK, "market_tradefinder.html", data)
}

// serveTradefinderCSV writes the tradefinder's route rows as a CSV download.
func (app *page) serveTradefinderCSV(w http.ResponseWriter, view *tradefinderView) {
	sellHead := "Sell at best sell"
	if view.Instant {
		sellHead = "Sell at best buy"
	}
	header := []string{"Item", "Buy region", "Buy at best sell", "Sell region", sellHead, "Profit per item", "Margin %", "Sold per day", "Profit per day", "Cheapest origin station", "Origin best", "Best dest station", "Dest best"}
	rows := make([][]string, 0, len(view.Rows))
	for _, row := range view.Rows {
		rows = append(rows, []string{
			row.ItemName,
			view.OriginName,
			row.BuyPrice,
			view.DestName,
			row.SellPrice,
			row.ProfitItem,
			row.MarginPct,
			row.SoldPerDay,
			row.ProfitDay,
			row.OriginStation.Name,
			row.OriginBest,
			row.DestStation.Name,
			row.DestBest,
		})
	}
	app.deps.ServeCSV(w, "tradefinder", header, rows)
}

// buildTradefinderView assembles the tradefinder page for one
// origin/destination pair from stored region stats. Daily volume
// at the destination comes from the sweep's stored per-type
// average (market_region_stats, schema 035) -- ESI's recorded
// daily trades, averaged at sweep time over the newest seven
// recorded days (the same window the spread scanner uses).
// tradefinderISKChoices drops the ISK-traded choices under the
// destination's activity floor: every route must clear that floor, so
// a lower choice would change nothing.
func tradefinderISKChoices(choices []markethistory.ISKFloorChoice, destID int64) []markethistory.ISKFloorChoice {
	floor := markethistory.DefaultMinISK(destID)
	out := choices[:0]
	for _, c := range choices {
		if n, err := strconv.ParseInt(c.Value, 10, 64); err == nil && n < floor && !c.Active {
			continue
		}
		out = append(out, c)
	}
	return out
}

func (app *page) buildTradefinderView(ctx context.Context, q map[string][]string) *tradefinderView {
	originID := app.deps.DefaultMarketRegion()
	if raw := module.QueryValue(q, "origin"); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if _, ok := app.deps.MarketRegionName(ctx, id); ok {
				originID = id
			}
		}
	}
	destID := defaultTradefinderDestination
	if raw := module.QueryValue(q, "destination"); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if _, ok := app.deps.MarketRegionName(ctx, id); ok {
				destID = id
			}
		}
	}
	originName, _ := app.deps.MarketRegionName(ctx, originID)
	destName, _ := app.deps.MarketRegionName(ctx, destID)

	minMargin := defaultTradefinderMinMarginPct
	if raw := module.QueryValue(q, "minmargin"); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && v >= 0 {
			minMargin = v
		}
	}
	minISK, minISKParam := markethistory.ResolveMinISK(module.QueryValue(q, "minisk"), destID)
	minVolume := int64(0)
	if raw := module.QueryValue(q, "minvol"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v >= 0 {
			minVolume = v
		}
	}
	// Long-shot routes (destination over ten times the origin) stay
	// hidden unless the viewer opts in; the flag echoes in the form.
	includeLowball := module.QueryValue(q, "lowball") == "1"
	// The sale: listed at the destination's best sell (default), or
	// sold at once into its best buy.
	instant := module.QueryValue(q, "sale") == "instant"

	view := &tradefinderView{
		OriginID:      originID,
		OriginName:    originName,
		DestID:        destID,
		DestName:      destName,
		SameRegion:    originID == destID,
		MinMargin:     strconv.FormatFloat(minMargin, 'f', -1, 64),
		MinISK:        minISK,
		MinISKParam:   minISKParam,
		MinISKChoices: tradefinderISKChoices(markethistory.ISKFloorChoices(minISKParam), destID),
		MinVolume:     minVolume,
		Lowball:       includeLowball,
		Instant:       instant,
		FloorText:     humanize.ISKCompact(float64(markethistory.DefaultMinISK(destID))) + " ISK and " + strconv.FormatInt(markethistory.DefaultMinTrades, 10) + " trades",
		Scope:         module.QueryValue(q, "scope"),
	}
	// The pricer resolves the viewer once for the render: the
	// scope control above the list, and the per-leg rates below.
	// Anonymous readers get perfect skills and relations.
	pricer := app.deps.TradePricer(ctx, q, "/market/tradefinder/")
	view.Selector = pricer.ScopeControl()
	// Each picker's links keep the other's choice and the filters.
	all := app.deps.MarketAllRegions(ctx)
	view.OriginPicker = module.RegionPicker{Label: "Buy in", Picks: app.deps.RegionPicks(ctx, all, originID, module.RegionQueryHref("/market/tradefinder/", q, "origin"))}
	view.DestPicker = module.RegionPicker{Label: "Sell in", Picks: app.deps.RegionPicks(ctx, all, destID, module.RegionQueryHref("/market/tradefinder/", q, "destination"))}

	originStats, err := app.queries.GetMarketRegionStatsStamp(ctx, originID)
	if err != nil {
		logging.Errorf("tradefinder: region stats stamp for origin %d: %v", originID, err)
		return view
	}
	destStats, err := app.queries.GetMarketRegionStatsStamp(ctx, destID)
	if err != nil {
		logging.Errorf("tradefinder: region stats stamp for destination %d: %v", destID, err)
		return view
	}
	view.OriginHasData = originStats.RowCount > 0
	view.DestHasData = destStats.RowCount > 0
	if at, ok := originStats.Stamp.(time.Time); ok {
		view.OriginAsOf = "figures last gathered " + at.UTC().Format("Jan 2, 3:04 PM")
	}
	if at, ok := destStats.Stamp.(time.Time); ok {
		view.DestAsOf = "figures last gathered " + at.UTC().Format("Jan 2, 3:04 PM")
	}
	if !view.HasData() || view.SameRegion {
		return view // still-gathering state, or the same-region empty case
	}

	typeNames := make(map[int64]string)
	itemNameFor := func(typeID int64) string {
		if name, ok := typeNames[typeID]; ok {
			return name
		}
		name := app.deps.TypeName(ctx, typeID)
		typeNames[typeID] = name
		return name
	}

	// The route math, margin math, freshness rule, and ranking
	// all happen in one bounded SQL query (ListTradefinderRoutes);
	// Go only formats the displayed rows. The SQL margin floor
	// is on the gross gap, a superset of the net floor, so no
	// row the net filter would keep is ever cut upstream; Go
	// nets each row, drops the ones whose net margin falls under
	// the floor, and re-ranks by net daily profit.
	lowballParam, instantParam := int64(0), int64(0)
	if includeLowball {
		lowballParam = 1
	}
	if instant {
		instantParam = 1
	}
	routes, err := app.queries.ListTradefinderRoutes(ctx, db.ListTradefinderRoutesParams{
		Instant:        instantParam,
		FloorIsk:       float64(markethistory.DefaultMinISK(destID)),
		FloorTrades:    float64(markethistory.DefaultMinTrades),
		DestRegion:     destID,
		GlobalRegion:   app.deps.GlobalMarketRegion(),
		OriginRegion:   originID,
		IncludeLowball: lowballParam,
		MinMargin:      minMargin,
		MinVolume:      minVolume,
		MinIsk:         float64(minISK),
		Cutoff:         time.Now().UTC().Add(-tradefinderMaxStatAge),
		RowCap:         int64(tradefinderRowCap),
	})
	if err != nil {
		logging.Errorf("tradefinder: list routes %d -> %d: %v", originID, destID, err)
		return view
	}

	// Best-price hints: the cheapest sell station in the origin
	// and the highest buy station in the destination, resolved
	// only for the displayed routes -- never the whole region.
	originCheapest := make(map[int64]db.ListCheapestSellStationsRow, len(routes))
	destBestBuy := make(map[int64]db.ListBestBuyStationsRow, len(routes))
	if len(routes) > 0 {
		typeIDs := make([]int64, 0, len(routes))
		for _, r := range routes {
			typeIDs = append(typeIDs, r.TypeID)
		}
		if hints, herr := app.queries.ListCheapestSellStations(ctx, db.ListCheapestSellStationsParams{RegionID: originID, TypeIds: typeIDs}); herr != nil {
			logging.Errorf("tradefinder: cheapest-sell hints for region %d: %v", originID, herr)
		} else {
			for _, h := range hints {
				originCheapest[h.TypeID] = h
			}
		}
		if hints, herr := app.queries.ListBestBuyStations(ctx, db.ListBestBuyStationsParams{RegionID: destID, TypeIds: typeIDs}); herr != nil {
			logging.Errorf("tradefinder: best-buy hints for region %d: %v", destID, herr)
		} else {
			for _, h := range hints {
				destBestBuy[h.TypeID] = h
			}
		}
	}

	// The legs pay at the destination's hub station: buying from
	// sell orders costs no broker fee; a listed sale pays the
	// destination hub's broker fee plus sales tax, an instant sale
	// into buy orders only the sales tax.
	destStation, _ := app.deps.MarketHubStation(destID)
	destBroker, destTax, _ := pricer.Rates(ctx, destStation)
	if instant {
		destBroker = 0
	}

	// Walk the origin sell book (and destination buy or sell book) for the
	// bounded displayed routes to capture real multi-tier execution slippage.
	walkQtys := make(map[int64]int64, len(routes))
	for _, r := range routes {
		size := r.DestDailyVolume
		if float64(r.OriginSellVolume) < size {
			size = float64(r.OriginSellVolume)
		}
		if q := int64(math.Max(1, math.Ceil(0.25*size))); q > walkQtys[r.TypeID] {
			walkQtys[r.TypeID] = q
		}
	}
	originWalks, _ := app.deps.WalkBooks(ctx, originID, "sell", walkQtys)
	destSide := "sell"
	if instant {
		destSide = "buy"
	}
	destWalks, _ := app.deps.WalkBooks(ctx, destID, destSide, walkQtys)

	stationMemo := make(map[int64]module.PlaceRef)
	for _, r := range routes {
		execOrigin, execDest := r.OriginPrice, r.DestPrice
		if wo := originWalks[r.TypeID]; wo.FilledQty > 0 && wo.AvgUnitPrice > 0 {
			execOrigin = wo.AvgUnitPrice
		}
		if wd := destWalks[r.TypeID]; wd.FilledQty > 0 && wd.AvgUnitPrice > 0 {
			execDest = wd.AvgUnitPrice
		}
		if execOrigin <= 0 || execDest <= execOrigin {
			continue
		}
		// The margin is net: buy cost against sell proceeds,
		// after both legs' broker fees and the sales tax. A
		// route whose net margin falls under the floor drops
		// out: the SQL floor is on the gross gap, so a thin net
		// gap can still arrive here.
		margin, buyCost := tradefees.NetHaul(execOrigin, execDest, 0, destBroker, destTax)
		marginPct := 0.0
		if buyCost > 0 {
			marginPct = margin / buyCost * 100
		}
		if marginPct < minMargin {
			continue
		}
		// Sold per day at the destination: the stored 7-day average
		// on the destination's region row -- no per-type history
		// reads at render time.
		vol := r.DestDailyVolume
		// The movable size is whichever runs out first: what the
		// destination sells each day, or the stock on sale in the
		// origin.
		size := vol
		if float64(r.OriginSellVolume) < size {
			size = float64(r.OriginSellVolume)
		}
		profit := margin * size
		row := tradefinderRow{
			TypeID:     r.TypeID,
			ItemName:   itemNameFor(r.TypeID),
			BuyPrice:   esi.FormatISK(execOrigin),
			SellPrice:  esi.FormatISK(execDest),
			ProfitItem: esi.FormatISK(margin),
			MarginPct:  fmt.Sprintf("%.1f%%", marginPct),
			SoldPerDay: esi.FormatInt(int64(math.Round(vol))),
			ProfitDay:  esi.FormatISK(profit),
			marginPct:  marginPct,
			profit:     profit,
		}
		if hint, ok := originCheapest[r.TypeID]; ok {
			row.OriginStation = app.deps.StationRef(ctx, stationMemo, hint.LocationID)
			row.OriginBest = esi.FormatISK(hint.BestSell)
		}
		if hint, ok := destBestBuy[r.TypeID]; ok {
			row.DestStation = app.deps.StationRef(ctx, stationMemo, hint.LocationID)
			row.DestBest = esi.FormatISK(hint.BestBuy)
		}
		view.Rows = append(view.Rows, row)
	}
	// Net re-ranks: the SQL ranked by gross profit, and a route
	// with a wide gross gap can net worse than a narrower one.
	sort.SliceStable(view.Rows, func(i, j int) bool { return view.Rows[i].profit > view.Rows[j].profit })

	// Routes with no sold-per-day figure at the destination yet:
	// listed apart, and their destination history queued.
	pending, err := app.queries.ListTradefinderPendingRoutes(ctx, db.ListTradefinderPendingRoutesParams{
		Instant:        instantParam,
		DestRegion:     destID,
		GlobalRegion:   app.deps.GlobalMarketRegion(),
		OriginRegion:   originID,
		IncludeLowball: lowballParam,
		MinMargin:      minMargin,
		Cutoff:         time.Now().UTC().Add(-tradefinderMaxStatAge),
		RowCap:         tradefinderPendingCap,
	})
	if err != nil {
		logging.Errorf("tradefinder: list pending routes %d -> %d: %v", originID, destID, err)
		return view
	}
	for _, r := range pending {
		margin, buyCost := tradefees.NetHaul(r.OriginPrice, r.DestPrice, 0, destBroker, destTax)
		marginPct := 0.0
		if buyCost > 0 {
			marginPct = margin / buyCost * 100
		}
		if marginPct < minMargin {
			continue
		}
		view.Pending = append(view.Pending, tradefinderPendingRow{
			TypeID:     r.TypeID,
			ItemName:   itemNameFor(r.TypeID),
			BuyPrice:   esi.FormatISK(r.OriginPrice),
			SellPrice:  esi.FormatISK(r.DestPrice),
			ProfitItem: esi.FormatISK(margin),
			MarginPct:  fmt.Sprintf("%.1f%%", marginPct),
		})
	}
	return view
}

// healPendingVolumes recomputes the destination sold-per-day figure
// for the view's pending routes from their stored history, reporting
// whether any changed. No ESI: only rows already held.
// queueTradefinderPending asks the worker for the destination history
// of the view's pending routes, so they can rank in. Queue writes
// only: nothing is fetched here.
func (app *page) queueTradefinderPending(ctx context.Context, view *tradefinderView) {
	for _, r := range view.Pending {
		if err := app.deps.QueueHistoryWant(ctx, view.DestID, r.TypeID); err != nil {
			logging.Errorf("tradefinder: queue history for type %d in region %d: %v", r.TypeID, view.DestID, err)
		}
	}
}

// attachTradefinderSparks gives every route's two typical prices
// their hover cards: the origin's line for what buying costs, the
// destination's for what selling brings. Stored lines only, one
// read per region for the page.
func (app *page) attachTradefinderSparks(ctx context.Context, v *tradefinderView) {
	var keys []module.SparkKey
	for _, r := range v.Rows {
		keys = append(keys, module.SparkKey{RegionID: v.OriginID, TypeID: r.TypeID}, module.SparkKey{RegionID: v.DestID, TypeID: r.TypeID})
	}
	for _, r := range v.Pending {
		keys = append(keys, module.SparkKey{RegionID: v.OriginID, TypeID: r.TypeID}, module.SparkKey{RegionID: v.DestID, TypeID: r.TypeID})
	}
	cards := app.deps.PriceSparks(ctx, keys)
	if len(cards) == 0 {
		return
	}
	for i := range v.Rows {
		v.Rows[i].BuySpark = cards[module.SparkKey{RegionID: v.OriginID, TypeID: v.Rows[i].TypeID}]
		v.Rows[i].SellSpark = cards[module.SparkKey{RegionID: v.DestID, TypeID: v.Rows[i].TypeID}]
	}
	for i := range v.Pending {
		v.Pending[i].BuySpark = cards[module.SparkKey{RegionID: v.OriginID, TypeID: v.Pending[i].TypeID}]
		v.Pending[i].SellSpark = cards[module.SparkKey{RegionID: v.DestID, TypeID: v.Pending[i].TypeID}]
	}
}
