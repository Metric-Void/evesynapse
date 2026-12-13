package app

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/markethistory"
	"evesynapse/internal/pricing"
	"evesynapse/internal/tradefees"
	"github.com/jackc/pgx/v5"
)

// ---------------------------------------------------------------------------
// Market: public ESI price guide + regional order books. Nothing on
// this page needs a character token, search, prices and orders are
// all unauthenticated endpoints.
// ---------------------------------------------------------------------------

// marketRegionOption is one of the fixed trade regions the page
// offers. IDs/names verified against GET /universe/regions/{id}/.
type marketRegionOption struct {
	ID   int64
	Name string
}

var marketRegions = []marketRegionOption{
	{10000002, "The Forge"},
	{10000043, "Domain"},
	{10000032, "Sinq Laison"},
	{10000030, "Heimatar"},
	{10000042, "Metropolis"},
}

// marketHubStations is each hub region's main trade station
// (defined once in pricing, which reads the hub book's spread).
var marketHubStations = pricing.HubStations

// marketHubSystems is the solar system of each hub station in
// marketHubStations, used to check solarsystem and jump-range buy orders.
var marketHubSystems = map[int64]int64{
	10000002: 30000142, // Jita
	10000043: 30002187, // Amarr
	10000032: 30002659, // Dodixie
	10000030: 30002510, // Rens
	10000042: 30002053, // Hek
}

const defaultMarketRegion = int64(10000002)

// marketHubScopeNames names each hub region's trading scope
// (pricing.HubSystems) for the pages: where the best orders, the
// executable prices and the book walks count orders.
var marketHubScopeNames = map[int64]string{
	10000002: "Jita",
	10000043: "Amarr",
	10000032: "Dodixie",
	10000030: "Rens",
	10000042: "Hek",
}

// marketHubScopeName is regionID's trading scope for page copy: the hub
// systems for a hub region, else the region itself (regionName).
func marketHubScopeName(regionID int64, regionName string) string {
	if name := marketHubScopeNames[regionID]; name != "" {
		return name
	}
	return regionName
}

// hubBestOrder is the first order on one best-first side that a trader
// at hub can use (pricing.InHubScope), skipping buy orders whose
// min_volume exceeds the fill target: the order the engine's AskBest or
// BidBest reads.
func hubBestOrder(orders []esi.MarketOrder, isBuy bool, hub pricing.BuyTarget, fill int64) (esi.MarketOrder, bool) {
	for _, o := range orders {
		po := pricing.Order{Price: o.Price, VolumeRemain: o.VolumeRemain, MinVolume: o.MinVolume,
			LocationID: o.LocationID, SystemID: o.SystemID, Range: o.Range, IsBuy: isBuy}
		if po.MinVolume <= 0 {
			po.MinVolume = 1
		}
		if o.Price <= 0 || o.VolumeRemain <= 0 || !pricing.InHubScope(po, isBuy, hub) {
			continue
		}
		if isBuy && !pricing.IsValidBuyOrder(po, fill) {
			continue
		}
		return o, true
	}
	return esi.MarketOrder{}, false
}

// topMarketOrders is how many orders per side the tables show.
const topMarketOrders = 5

// maxExpandedMarketOrders caps the total orders rendered per side
// when the reader expands the order book table on a live pull.
const maxExpandedMarketOrders = 25

// slowMarketItemView is how long an item view runs before the log
// names the book it read, to tell the slow tail's paths apart.
const slowMarketItemView = 2 * time.Second

// storedBookDepth is how many orders per side a sweep stores for
// each item (market_book_orders): as many as the page can expand to.
const storedBookDepth = maxExpandedMarketOrders

// maxSearchPrefetchWants caps the history wants a rendered
// search notes for its result types (results shown, never more).
const maxSearchPrefetchWants = 50

// globalMarketRegion is ESI's region for EVE's one global market, where
// PLEX has traded since 2021 instead of in any regional market.
const globalMarketRegion = int64(19000001)

// globalMarketTypes trade only on the global market: PLEX.
var globalMarketTypes = map[int64]bool{44992: true}

// marketRegionForType is the region a type's market lives in: the
// global market for a global-market type, whatever was asked for;
// otherwise the region asked for.
func marketRegionForType(typeID, regionID int64) int64 {
	if globalMarketTypes[typeID] {
		return globalMarketRegion
	}
	return regionID
}

// marketHubRegion reports whether id is one of the five trade hubs.
// The global market is not a hub.
func marketHubRegion(id int64) bool {
	switch id {
	case 10000002, 10000043, 10000032, 10000030, 10000042:
		return true
	}
	return false
}

// marketStaticRegionName names a trade hub or the global market from
// constants, with no lookup.
func marketStaticRegionName(id int64) (string, bool) {
	if id == globalMarketRegion {
		return "Global PLEX market", true
	}
	for _, r := range marketRegions {
		if r.ID == id {
			return r.Name, true
		}
	}
	return "", false
}

// marketRegionName names a region the market may show: the five trade
// hubs by their short names, the global PLEX market, every other
// K-space region (marketOuterRegions) by its SDE name, and the two
// made-up regions, Universe and Trade hubs, outside low-RAM mode. The
// bool is false for any other region.
func (app *Application) marketRegionName(ctx context.Context, id int64) (string, bool) {
	if name, ok := marketStaticRegionName(id); ok {
		return name, true
	}
	if name, ok := aggregateName(id); ok {
		return name, !app.cfg.lowRAMMode
	}
	if !app.marketOuterRegion(ctx, id) {
		return "", false
	}
	if name, ok := app.sdeRegion(id); ok && name != "" {
		return name, true
	}
	if row, err := app.queries.GetSDERegion(ctx, id); err == nil && row.Name != "" {
		return row.Name, true
	}
	return "", false
}

// marketMatch is one search result line (links to the item view).
type marketMatch struct {
	ID   int64
	Name string
}

// marketOrderRow is one displayed order: display-ready strings.
type marketOrderRow struct {
	Price   string // esi.FormatISK
	Volume  string // esi.FormatInt of volume_remain
	Loc     placeRef
	VsBest  string // "Best", "+1.2%", "-1.5%"
	Range   string // buy order range label when present
	SecText string // rounded system security ("0.9") when known in SDE
	SecTier int    // 0..10 for .sec-N
	HasSec  bool
	SecBand string // "highsec", "lowsec", "nullsec", or "all"
	// The live order book (livefeed.go) matches rows by Key, the
	// order's price at its location, and slots new rows by PriceRaw.
	Key      string
	PriceRaw float64
	Buy      bool
}

// marketItem is the item view: guide prices from /markets/prices/
// plus the order book for one region, the stored
// price history (chart + changes, from market_history only, the
// worker fills it) and the watch state for "Watch this item".
type marketItem struct {
	TypeID      int64
	Name        string
	Breadcrumbs []marketBrowseCrumb
	// Reactions links the item into the Reactions tools when a
	// reaction makes it or consumes it; nil otherwise or when the
	// module is not built in.
	Reactions *marketReactions
	// Manufactured counts the products whose blueprints consume the
	// item, the Industry tab's "Used in manufacturing" total;
	// ManufacturedHref opens that panel on the item page.
	Manufactured     int64
	ManufacturedText string
	ManufacturedHref string
	// Anonymous: rendered for a visitor without a session. The page
	// is read-only for them: no watch controls, and the order book
	// comes from what is held -- a freshly fetched book, or the
	// stored sweep snapshot (BookStoredAt set) -- never a fetch of
	// their own (BookPending when neither exists, or when the
	// anonymous-market switch is off).
	Anonymous     bool
	BookPending   bool
	BookStoredAt  string    // age of the stored sweep book shown, "" unless it came from one
	BookSweptAt   time.Time // when that sweep ran; the page ticks BookStoredAt from it
	BookStoredTop int       // orders per side the stored rows keep; 0 unless the book came from them
	bookPath      string    // the book this view read (held, live, recent, stored, fetched, pending), for the slow-view log
	// The engine's figures for the selected region (The Forge's when the
	// region has none, labeled): Value is Mark; BuyPrice (Ask) is what
	// buying the fill target costs now and SellsNow (Bid) what selling
	// it fetches now, both at HubScope.
	EstimatedSell     string // Value: esi.FormatISK of Mark, "" when unpriced
	EstimatedSellNote string
	// EstimatedSellFig is EstimatedSell with the engine's value note
	// (pricing.ValueNote, the hub's orders for a no-market item) behind
	// one glyph in the price hover.
	EstimatedSellFig template.HTML
	ValueRaw         float64 // Mark behind EstimatedSell, for the live tile's flash direction
	HubScope         string  // where the executable prices and best orders count: "Jita"
	MarkPrice        string  // flow-neutral fair mark
	FlowBadge        string  // "Buy-dump heavy" or "Ask-lift heavy" when strongly skewed
	PriceConfidence  string  // high | medium | low | fallback
	PriceSourceLabel string  // plain-English provenance label
	RegionID         int64
	RegionName       string
	// Coverage says how many member regions a combined region's
	// figures came from, when some were missing; "" otherwise.
	Coverage        string
	BestSell        string // esi.FormatISK, "" when no sell orders
	BestBuy         string // esi.FormatISK, "" when no buy orders
	BestSellVol     string // volume remaining at best sell
	BestBuyVol      string // volume remaining at best buy
	BestSellLoc     placeRef
	BestBuyLoc      placeRef
	Spread          string // "12.3%", net of broker fees and sales tax; "" unless both sides exist and the book is deep enough
	SpreadGross     string // the raw gap, "14.9%", kept as the card's secondary line
	SpreadAt        string // where the spread is read: "Between best buy and best sell at the hub station"
	SpreadEstimated bool   // the station's fee is not on file, so the net spread used the NPC formula as an estimate
	SpreadBand      string // color band for the spread card: white|pastel|green|blue
	SpreadThin      string // thin-book note for the spread card when a side is too shallow to quote, "" otherwise
	SellOrders      int
	BuyOrders       int
	SellVolume      string // esi.FormatInt of summed volume_remain
	BuyVolume       string
	Truncated       bool // order book capped at maxOrderPages
	Sells           []marketOrderRow
	MoreSells       []marketOrderRow
	Buys            []marketOrderRow
	MoreBuys        []marketOrderRow

	BestSellRaw    float64 // numeric bests behind the formatted strings (0 = none)
	BestBuyRaw     float64
	HubBestSellRaw float64 // the hub's best sell/buy (BestSellRaw/BestBuyRaw) for the trader margin (0 = none)
	HubBestBuyRaw  float64
	HubBookLoaded  bool // true when HubBest* came from the book the view read

	// The depth behind the hub's best orders (the engine's near depth:
	// units and orders within 5% of the best), "" when none:
	// "1,234 units in 5 orders".
	AskNear string
	BidNear string
	Trader  *markethistory.TraderStats // trading snapshot; set by attachHistory

	// Price history (cache-only, from stored rows).
	// HistoryState is computed by attachHistory from the stored
	// rows plus the fetch-state record: markethistory.StatePending (no
	// rows yet, fetch not settled), markethistory.StateEmpty (worker
	// fetched, ESI had no trades), markethistory.StateFew (a few rows,
	// summary only, no chart), or markethistory.StateChart (enough rows
	// for the chart). The template renders a deliberate body for
	// every state; there is no blank state.
	// AvgSparkPoints/AvgSparkArea draw the Average price card's
	// sparkline from the last 30 stored history rows (set by
	// attachHistory); empty until two or more days are stored.
	AvgSparkPoints string
	AvgSparkArea   string

	HistoryState   string
	HistoryPending bool // true only in the pending state
	Chart          *markethistory.PriceChart
	Stats          *markethistory.Stats

	// The chart's range and the account's visualization
	// switches, carried onto the view by vizSetup before
	// attachHistory runs. ChartRange is the raw ?range= value;
	// RangeKey and RangePills are what attachHistory resolves
	// from it for the template.
	ChartRange  string
	HistoryPage string // "item" on Item Details so range pills keep item-page URLs
	RangeKey    string
	RangePills  []vizRangePill
	Viz         vizPrefs
	VizSet      bool
	ShowVizGear bool // signed-in and not a demo account
	// HistoryLastDay is the newest recorded trade day, set when it
	// is older than markethistory.StaleAfterDays so the section can say
	// when trading stopped instead of implying the chart is
	// current.
	HistoryLastDay string
	// ValueSource words what the value-over-time chart draws when the
	// item has too little trade history to chart (HistoryState value):
	// daily value closes in a region, or contract evidence.
	ValueSource    string
	Watched        bool
	WatchThreshold float64
	// ScopeParam is the raw ?scope= value behind the spread
	// and margin figures ("" for all characters), so the
	// live-region poll URLs carry the same scope.
	ScopeParam string

	// RegionStats is the hub-regions strip (P1): one row per hub
	// region from the worker's stored sweep stats, filled by
	// attachRegionStats straight from the database, rendering
	// a region never triggers a fetch. Empty until the item view
	// is built with a type.
	RegionStats []marketRegionStatRow
	// AllRegions: the strip lists every region a stored row speaks
	// for (?regions=all), not just the hubs.
	AllRegions bool
	// Pack is the region's stat pack section (market_trend_view.go).
	Pack *statPackView
}

// spreadBookDepth is the deepest thin book, per side, whose
// spread the item page still refuses to quote: at this many
// orders or fewer, a side's median is one order's price, so
// the spread card names the thin book instead (see loadMarketItem).
const spreadBookDepth = 3

// thinBookNote words the spread card's thin-book state: which
// side is too shallow to quote a spread from, and by how much.
func thinBookNote(sellOrders, buyOrders int) string {
	orders := func(n int, side string) string {
		if n == 1 {
			return "only 1 " + side + " order"
		}
		return fmt.Sprintf("only %d %s orders", n, side)
	}
	switch {
	case sellOrders <= spreadBookDepth && buyOrders <= spreadBookDepth:
		return "Too few orders to quote a spread: " +
			orders(sellOrders, "sell") + " and " + orders(buyOrders, "buy") + "."
	case sellOrders <= spreadBookDepth:
		return "Too few orders to quote a spread: " + orders(sellOrders, "sell") + "."
	default:
		return "Too few orders to quote a spread: " + orders(buyOrders, "buy") + "."
	}
}

// spreadBand names the spread card's color band for a spread
// percentage, banded on the value as displayed (one decimal):
// a crossed book (negative spread) reads red, at or under 1%
// white, through 3% a soft pastel green, through 5% a fuller
// green, beyond that a legible light baby blue.
func spreadBand(pct float64) string {
	switch rounded := math.Round(pct*10) / 10; {
	case rounded < 0:
		return "red"
	case rounded <= 1:
		return "white"
	case rounded <= 3:
		return "pastel"
	case rounded <= 5:
		return "green"
	default:
		return "blue"
	}
}

// TraderPollURL is the trading snapshot's live-region target:
// the region and type (plus viewer scope when set). The fragment
// handler reads stored hub-station prices on the server rather than
// accepting prices from the query string.
func (item *marketItem) TraderPollURL() string {
	url := fmt.Sprintf("/market/trader-fragment?region=%d&type=%d", item.RegionID, item.TypeID)
	if item.ScopeParam != "" {
		url += "&scope=" + item.ScopeParam
	}
	return url
}

// watchlistRow is one watchlist line, display-ready.
type watchlistRow struct {
	TypeID    int64
	Name      string
	RegionID  int64
	Region    string
	Current   string        // the estimated value (Mark), "—" when unknown
	Spark     template.HTML // hover card for Current (storedSparkCard), empty renders plain
	Change7   string        // the value's 7-day move, "+8.2%", "—" when not computable
	Change30  string        // the value's 30-day move
	Traded    string        // traded 7d-vs-30d median move (market history), "—" when none
	Moving    bool          // currently past the user's threshold
	MoveText  string        // "up 8.2% over 7 days", Moving only
	Threshold string
}

// watchlistView is the /market/ watchlist section.
type watchlistView struct {
	Rows          []watchlistRow
	Query         string        // watch-search box value (wq)
	Matches       []marketMatch // local candidates for the watch
	BasketMatches []watchBasketMatch
	BasketRows    []watchlistBasketRow
	NoMatches     bool // a search ran and neither items nor baskets matched
}

// watchBasketMatch is one basket in the watch search results.
type watchBasketMatch struct {
	ID      int64
	Name    string
	Items   int64
	Value   string // latest stored total sell value, em dash before the first sweep prices it
	Watched bool
}

// watchlistBasketRow is one watched basket, display-ready: its
// stored daily total and the moves against the totals a week and a
// month back. Changes show only when both ends priced every item,
// so a basket whose contents changed does not fake a jump.
type watchlistBasketRow struct {
	BasketID  int64
	Name      string
	RegionID  int64
	Region    string
	Current   string
	Change7   string
	Change30  string
	Moving    bool
	MoveText  string
	Threshold string
}

// yourOrderRow is one of the user's open sell orders with its
// worker-computed health.
type yourOrderRow struct {
	Char   string
	CharID int64
	Item   string
	TypeID int64
	Side   string // "Sell" or "Buy"
	Left   string // volume remaining
	Price  string
	Loc    placeRef
	Status string
	Bad    bool // undercut: highlighted
}

// marketView is the Market page body.
type marketView struct {
	Query  string
	Region int64 // active region (search results link into it)
	// RegionPicker switches the page between every swept region; nil
	// on a global-market item (PLEX), whose one market is not a place.
	RegionPicker *module.RegionPicker
	Item         *marketItem
	Watchlist    *watchlistView
	YourOrders   []yourOrderRow
	Browse       *marketBrowseView
	// Selector is the character scope control for the item
	// view's spread and margin figures; nil when anonymous.
	Selector *assetScopeSelector
}

// marketBrowseGroup is one node of the category browser: a
// market group with its ember glyph.
type marketBrowseGroup struct {
	ID       int64
	Name     string
	Icon     template.HTML
	IconKey  string
	HasTypes bool
}

// handleMarket renders the Market page: a name search (local
// type-name cache plus exact ESI resolution) and, with ?type=, the
// item view for one region. Every figure is public ESI data.
func (app *Application) handleMarket(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx := r.Context()
	data := app.publicPage(ctx) // public: anonymous visitors read stored data only

	q := r.URL.Query()
	view := &marketView{
		Query:  strings.TrimSpace(q.Get("q")),
		Region: defaultMarketRegion,
	}
	if rid, err := strconv.ParseInt(q.Get("region"), 10, 64); err == nil {
		if _, ok := app.marketRegionName(ctx, rid); ok {
			view.Region = rid
		}
	}
	data.Market = view
	userID := app.userID(ctx)
	// Anonymous renders never fetch and never queue anything but
	// market wants: search reads the local SDE only, no guesses,
	// but market history wants are theirs to leave too (the public
	// market endpoints carry a huge ESI allowance, and the Market
	// page is a public-facing tool) -- unless the anonymous-market
	// switch is off (market_anon.go), which restores the old rule
	// that a signed-in visit warms what an anonymous one then reads.
	anon := userID == 0
	anonMarket := anon && !app.anonMarketBlocked()
	var bookTook time.Duration // until the item's book was read, for the slow-view log

	typeParam, _ := strconv.ParseInt(q.Get("type"), 10, 64)
	if !globalMarketTypes[typeParam] {
		ids := append(app.marketCombinedRegions(), app.marketAllRegions(ctx)...)
		view.RegionPicker = &module.RegionPicker{Picks: app.regionPicks(ctx, ids, view.Region, module.RegionHref(r, "region"))}
	}
	if typeID, err := strconv.ParseInt(q.Get("type"), 10, 64); err == nil && typeID > 0 {
		view.Region = marketRegionForType(typeID, view.Region)
		if !anon {
			app.foresightOpened(ctx, userID, foresightMarketView(typeID))
		}
		viewer, feeSel, characters := app.tradeFeeViewerForRequest(ctx, q)
		if !anon {
			sel := buildTradeFeeAssetSelector(characters, feeSel, tradeFeeInfoForPath("/market/"), func(s string) string {
				v := url.Values{}
				v.Set("type", strconv.FormatInt(typeID, 10))
				v.Set("region", strconv.FormatInt(view.Region, 10))
				if r := q.Get("range"); r != "" {
					v.Set("range", r)
				}
				if s != "" {
					v.Set("scope", s)
				}
				return withQuery("/market/", v)
			})
			view.Selector = &sel
		}
		item, err := app.loadMarketItem(ctx, typeID, view.Region, anon, viewer)
		bookTook = time.Since(start)
		if err != nil {
			logging.Errorf("market: load type %d in region %d: %v", typeID, view.Region, err)
			data.Error = "Market data unavailable right now. Please try again shortly."
		} else {
			view.Item = item
			view.Item.ScopeParam = feeSel.param()
			// The item view shares with its card; it names no
			// canonical, since /market/ alone is not this view.
			regionName, _ := app.marketRegionName(ctx, view.Region)
			data.HeadMeta = app.HeadMeta(module.PageMeta{
				Title:       item.Name + " · Market",
				Description: item.Name + " in " + regionName + ": swept orders, best prices, spread and price history.",
				ImagePath:   marketCardPath(typeID, view.Region),
			})
		}
		app.vizSetup(ctx, view.Item, q.Get("range"))
		if view.Item != nil || !anon {
			app.attachHistory(ctx, view.Item, typeID, view.Region, userID, viewer)
		}
		if view.Item != nil && q.Get("regions") == "all" {
			view.Item.AllRegions = true
			app.attachAllRegionStats(ctx, view.Item)
		} else {
			app.attachRegionStats(ctx, view.Item)
		}
		app.attachStatPack(ctx, view.Item, viewer)
		app.attachMarketChanges(ctx, view.Item)
		if !anon {
			app.markGuessHit(ctx, pageWantHistory, typeID, view.Region)
		}
		if (!anon || anonMarket) && view.Item != nil && view.Item.HistoryPending {
			app.notePageWant(ctx, pageWantHistory, typeID, view.Region)
		}
	} else if view.Query != "" {
		// A search no longer renders a matches panel: the name
		// filters the category browser's list below instead. The
		// search itself still runs for its side effects: the
		// exact-name lookup starts resolving an unknown name from
		// ESI in the background, and every result's history is
		// wanted now, so a tap on any of them lands on a chart
		// instead of a wait. Anonymous searches prefetch too
		// while the market switch is on.
		matches := app.searchTypes(ctx, view.Query, anon)
		if !anon || anonMarket {
			app.noteSearchHistoryWants(ctx, view.Region, matches)
		}
	}

	// The category browser rides every non-item render: the
	// top-level groups on the landing, or the requested group's
	// children, breadcrumbs and leaf types when ?group= is in
	// play. Pure local SDE reads either way.
	if view.Item == nil {
		browseQuery := q
		if view.Query != "" {
			// The one search bar feeds the browser's name filter.
			browseQuery = q.Clone()
			browseQuery.Set("bq", view.Query)
		}
		view.Browse = app.buildMarketBrowse(ctx, view.Region, browseQuery)
	}

	if userID > 0 {
		view.Watchlist = app.buildWatchlistView(ctx, userID, strings.TrimSpace(q.Get("wq")))
		if view.Item != nil {
			view.YourOrders = app.buildYourOrders(ctx, userID, map[int64]bool{view.Item.TypeID: true})
		}
	}

	app.render(ctx, w, http.StatusOK, "market.html", data)
	if took := time.Since(start); view.Item != nil && took > slowMarketItemView {
		logging.Infof("market: slow item view: type %d in region %d took %s (book %s read by %s, signed in %t)",
			view.Item.TypeID, view.Region, took.Round(time.Millisecond), view.Item.bookPath, bookTook.Round(time.Millisecond), !anon)
	}
}

// marketBrowseGroupRow adapts one sqlc market-group row to its
// display row, glyph included.
func marketBrowseGroupRow(row db.SdeMarketGroup) marketBrowseGroup {
	return marketBrowseGroup{
		ID:       row.MarketGroupID,
		Name:     row.Name,
		Icon:     marketGroupIconSVG(row.Name, row.MarketGroupID),
		IconKey:  marketGroupIconKey(row.Name, row.MarketGroupID),
		HasTypes: row.HasTypes > 0,
	}
}

// recentHistoryRows loads the most recent `limit` recorded trade rows
// for a (region, type) in date-ascending order. The window is a row
// count, not a calendar span: a sparse item's stored trades are never
// filtered out by an arbitrary cutoff.
func (app *Application) recentHistoryRows(ctx context.Context, regionID, typeID int64, limit int) []db.MarketHistory {
	if app.historyMemOn() {
		return app.recentHistoryMem(marketKey{RegionID: regionID, TypeID: typeID}, limit)
	}
	rows, err := app.queries.ListMarketHistory(ctx, db.ListMarketHistoryParams{
		RegionID: regionID, TypeID: typeID, RowLimit: int64(limit),
	})
	if err != nil {
		logging.Errorf("market: load history for type %d in region %d: %v", typeID, regionID, err)
		return nil
	}
	// The query returns newest first; chart math wants ascending.
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows
}

// vizRangePill is one range choice over the item chart.
type vizRangePill struct {
	Key     string
	Label   string
	URL     string
	FragURL string
	Active  bool
}

// The chart's ranges: key, pill label, displayed days. The
// default is 3m.
var vizRanges = []struct {
	key, label string
	days       int
}{
	{"7d", "7D", 7},
	{"1m", "1M", 30},
	{"3m", "3M", 90},
	{"6m", "6M", 180},
	{"1y", "1Y", 365},
}

// vizRangeDays resolves a range key to its canonical key and
// displayed-day count; anything unrecognized is the default.
func vizRangeDays(key string) (string, int) {
	for _, r := range vizRanges {
		if r.key == key {
			return r.key, r.days
		}
	}
	return "3m", 90
}

// vizWarmupRows ride in front of the displayed window so the
// chart's 7-day and 30-day moving averages and channel are correct
// from the first displayed day.
const vizWarmupRows = 30

// vizSetup carries a request's chart inputs onto an item view:
// the range parameter and, for a signed-in viewer, the account's
// stored switches. The settings gear renders only for a real
// account (never anonymous, never the demo account).
func (app *Application) vizSetup(ctx context.Context, item *marketItem, rangeKey string) {
	if item == nil {
		return
	}
	item.ChartRange = rangeKey
	userID := app.userID(ctx)
	if userID == 0 {
		return
	}
	item.Viz = app.vizPrefsFor(ctx, userID)
	item.VizSet = true
	item.ShowVizGear = !app.isDemoUser(ctx, userID)
}

// attachHistory fills an item view's history section from stored
// rows (never the network) and sets HistoryState, which the
// template turns into a deliberate body:
//
//   - pending: no rows and the worker hasn't settled the fetch,
//     the section says history is on its way, and the view leaves
//     a want for the worker.
//   - empty: the worker fetched and ESI returned no trades at
//     all, the section says so and the want settles (the 20h
//     refetch gate, keyed on the fetch-state record, is what
//     re-checks later; repeat views do not re-arm the want).
//   - few: some trades but not enough to draw, the section shows
//     the summary numbers instead of a chart.
//   - chart: enough rows, the chart plus stats; when the newest
//     row is stale, HistoryLastDay captions when trading stopped.
//
// A nil item (the live item view failed) still records the want,
// noteSearchHistoryWants records history wants for every type a
// search just rendered, so whichever result the user taps has its
// fetch already queued at top priority. Bounded by the number of
// matches shown (capped at maxSearchPrefetchWants); the handler
// only writes rows, the urgent drain and the cycle do the
// fetching, never this.
func (app *Application) noteSearchHistoryWants(ctx context.Context, regionID int64, matches []marketMatch) {
	if isBotRequest(ctx) {
		return
	}
	now := time.Now().UTC()
	noted := 0
	for _, m := range matches {
		if noted >= maxSearchPrefetchWants {
			break
		}
		if m.ID <= 0 {
			continue
		}
		if err := app.queries.UpsertMarketHistoryWant(ctx, db.UpsertMarketHistoryWantParams{
			RegionID: regionID, TypeID: m.ID, LastRequestedAt: now, Priority: viewedPriority(ctx),
		}); err != nil {
			logging.Errorf("market: prefetch want for type %d in region %d: %v", m.ID, regionID, err)
			continue
		}
		app.notePageWant(ctx, pageWantHistory, m.ID, regionID)
		noted++
	}
}

// the user asked about this type either way.
func (app *Application) attachHistory(ctx context.Context, item *marketItem, typeID, regionID, userID int64, viewer *tradeViewer) {
	// The chart's own read: the displayed days plus warmup, so
	// its moving averages and channel are right from the first
	// displayed day. Everything else in this section keeps its
	// current window (the newest ChartRows rows of the read).
	rangeKey, displayDays := vizRangeDays("")
	if item != nil {
		rangeKey, displayDays = vizRangeDays(item.ChartRange)
	}
	read := markethistory.ChartRows
	if displayDays+vizWarmupRows > read {
		read = displayDays + vizWarmupRows
	}
	if read > 395 {
		read = 395
	}
	rows := app.recentHistoryRows(ctx, regionID, typeID, read)
	win := rows
	if len(win) > markethistory.ChartRows {
		win = win[len(win)-markethistory.ChartRows:]
	}
	if item != nil {
		item.RangeKey = rangeKey
		for _, r := range vizRanges {
			pillURL := fmt.Sprintf("/market/?type=%d&region=%d&range=%s", typeID, regionID, r.key)
			fragURL := fmt.Sprintf("/market/history-fragment?region=%d&type=%d&range=%s", regionID, typeID, r.key)
			if item.ScopeParam != "" {
				fragURL += "&scope=" + url.QueryEscape(item.ScopeParam)
			}
			if item.HistoryPage == "item" {
				pillURL = fmt.Sprintf("/items/type/%d/?tab=market&range=%s", typeID, r.key)
				fragURL += "&page=item"
			}
			item.RangePills = append(item.RangePills, vizRangePill{
				Key: r.key, Label: r.label,
				URL:     pillURL,
				FragURL: fragURL,
				Active:  r.key == rangeKey,
			})
		}
		// The trading snapshot rides on whatever rows exist
		// (possibly none yet) plus the hub's best orders, the same
		// pair as the spread card (the engine's when no book was
		// read); missing figures render as dashes, never invented
		// numbers. The margin is net of broker fees and sales tax at
		// the region hub's station, for the viewer.
		var broker, salesTax float64
		hubSell, hubBuy := item.HubBestSellRaw, item.HubBestBuyRaw
		if !item.HubBookLoaded {
			if ip, ok := app.GetItemPrice(ctx, regionID, typeID); ok && int64(ip.RegionID) == regionID {
				hubSell, hubBuy = ip.AskBest, ip.BidBest
			}
		}
		if stationID, ok := marketHubStations[regionID]; ok {
			broker, salesTax, _ = app.tradeRatesFor(ctx, viewer, stationID)
		} else {
			broker, salesTax = app.tradeRatesNoStation(viewer)
		}
		item.Trader = markethistory.BuildTraderStats(win, app.paidAverages(ctx, regionID, typeID, win), regionID, hubSell, hubBuy, broker, salesTax)
	}
	if len(rows) == 0 {
		if item != nil {
			item.HistoryState = markethistory.StatePending
			item.HistoryPending = true
		}
		if app.historyFetchSettled(ctx, regionID, typeID) {
			if item != nil {
				item.HistoryState = markethistory.StateEmpty
				item.HistoryPending = false
				app.attachValueHistory(ctx, item, typeID, regionID)
			}
			return
		}
		if isBotRequest(ctx) || (item != nil && item.Anonymous && app.anonMarketBlocked()) {
			return // bots and blocked anonymous renders queue no work
		}
		if err := app.queries.UpsertMarketHistoryWant(ctx, db.UpsertMarketHistoryWantParams{
			RegionID: regionID, TypeID: typeID,
			LastRequestedAt: time.Now().UTC(), Priority: viewedPriority(ctx),
		}); err != nil {
			logging.Errorf("market: record history want for type %d in region %d: %v", typeID, regionID, err)
		}
		return
	}
	if item == nil {
		return
	}
	defer func() {
		if item.HistoryState == markethistory.StateFew || item.HistoryState == markethistory.StateEmpty {
			app.attachValueHistory(ctx, item, typeID, regionID)
		}
	}()
	// The Average price card's sparkline: the last 30 stored
	// days, from the same rows the chart below is drawn from.
	sparkRows := win
	if len(sparkRows) > 30 {
		sparkRows = sparkRows[len(sparkRows)-30:]
	}
	if points, area, ok := markethistory.Sparkline(sparkRows); ok {
		item.AvgSparkPoints = points
		item.AvgSparkArea = area
	}
	if len(rows) == 1 {
		item.HistoryState = markethistory.StateFew
	} else {
		item.HistoryState = markethistory.StateChart
		chartRows := rows
		if len(chartRows) > displayDays+vizWarmupRows {
			chartRows = chartRows[len(chartRows)-(displayDays+vizWarmupRows):]
		}
		prefs := defaultVizPrefs()
		if item.VizSet {
			prefs = item.Viz
		}
		opts := markethistory.ChartOptions{
			Wicks: prefs.Wicks, MAChannel: prefs.MAChannel, VolumeStrip: prefs.VolumeStrip,
		}
		// The estimated value's daily closes over the same days: one
		// bounded read, drawn as its own line beside ESI's average.
		if marks, err := app.queries.ListMarketRegionStatsDailyMarks(ctx, db.ListMarketRegionStatsDailyMarksParams{
			RegionID: regionID, TypeID: typeID, Since: chartRows[0].Date,
		}); err != nil {
			logging.Errorf("market: value closes for type %d in region %d: %v", typeID, regionID, err)
		} else if len(marks) > 0 {
			opts.Values = make(map[string]float64, len(marks))
			for _, m := range marks {
				opts.Values[m.Day] = m.Mark
			}
		}
		if chart, ok := markethistory.BuildPriceChartRange(chartRows, displayDays, opts); ok {
			c := chart
			item.Chart = &c
		}
	}
	if stats, ok := markethistory.Summarize(win); ok {
		item.Stats = &stats
	}
	if newest, err := time.Parse(markethistory.DateLayout, win[len(win)-1].Date); err == nil &&
		time.Since(newest) > markethistory.StaleAfterDays*24*time.Hour {
		item.HistoryLastDay = win[len(win)-1].Date
	}
	if userID > 0 {
		if entry, err := app.queries.GetWatchlistEntry(ctx, db.GetWatchlistEntryParams{
			UserID: userID, TypeID: typeID, RegionID: regionID,
		}); err == nil {
			item.Watched = true
			item.WatchThreshold = entry.ThresholdPct
		}
	}
}

// attachValueHistory draws the estimated value over time for an item
// with too little trade history in regionID to chart: the value's daily
// closes (market_region_stats_daily mark) in regionID, else The Forge,
// else the global market; else, for contract-only and rare items, the
// daily true value (true_values_daily). Nothing changes when none has
// two days. Bounded reads of stored rows only.
func (app *Application) attachValueHistory(ctx context.Context, item *marketItem, typeID, regionID int64) {
	_, displayDays := vizRangeDays(item.ChartRange)
	since := time.Now().UTC().AddDate(0, 0, -displayDays)
	seen := make(map[int64]bool, 3)
	for _, rid := range []int64{regionID, defaultMarketRegion, globalMarketRegion} {
		if seen[rid] {
			continue
		}
		seen[rid] = true
		marks, err := app.queries.ListMarketRegionStatsDailyMarks(ctx, db.ListMarketRegionStatsDailyMarksParams{
			RegionID: rid, TypeID: typeID, Since: since.Format(markethistory.DateLayout),
		})
		if err != nil {
			logging.Errorf("market: value closes for type %d in region %d: %v", typeID, rid, err)
			continue
		}
		days := make([]markethistory.ValueDay, 0, len(marks))
		for _, m := range marks {
			if m.Mark > 0 {
				days = append(days, markethistory.ValueDay{Date: m.Day, Value: m.Mark})
			}
		}
		if c, ok := markethistory.BuildValueChart(days, displayDays); ok {
			name, _ := app.marketRegionName(ctx, rid)
			item.Chart, item.HistoryState = &c, markethistory.StateValue
			item.ValueSource = "Estimated value, daily close in " + name
			return
		}
	}
	rows, err := app.queries.ListTrueValuesDaily(ctx, db.ListTrueValuesDailyParams{TypeID: typeID, Since: since})
	if err != nil {
		logging.Errorf("market: daily true values for type %d: %v", typeID, err)
		return
	}
	days := make([]markethistory.ValueDay, 0, len(rows))
	seeded := false
	for _, r := range rows {
		days = append(days, markethistory.ValueDay{Date: r.Day.Format(markethistory.DateLayout), Value: r.EstSell})
		seeded = seeded || r.Seeded
	}
	if c, ok := markethistory.BuildValueChart(days, displayDays); ok {
		item.Chart, item.HistoryState = &c, markethistory.StateValue
		item.ValueSource = "Estimated value from contract evidence"
		if seeded {
			item.ValueSource += " (earlier days rebuilt from stored contract sales)"
		}
	}
}

// nearDepthText words the engine's near depth on one side: "1,234 units
// in 5 orders"; "" with none.
func nearDepthText(units int64, orders int) string {
	if units <= 0 || orders <= 0 {
		return ""
	}
	o := "orders"
	if orders == 1 {
		o = "order"
	}
	return esi.FormatInt(units) + " units in " + strconv.Itoa(orders) + " " + o
}

// historyFetchSettled reports whether the worker has ever
// completed a history fetch for this (region, type), the marker
// that distinguishes "ESI has no trades for this" (empty state)
// from "never asked" (pending state).
func (app *Application) historyFetchSettled(ctx context.Context, regionID, typeID int64) bool {
	state, err := app.queries.GetMarketFetchState(ctx, marketFetchKind("history", marketKey{RegionID: regionID, TypeID: typeID}))
	return err == nil && state.State == fetchStateOK
}

// exactTypeLookupRetry is how long a background exact-name
// resolution rests before a later search may set it going again:
// a name already under resolution is not asked twice, and one
// ESI settled as no type (or could not settle) is not re-asked
// on every search.
const exactTypeLookupRetry = 10 * time.Minute

// searchTypes merges exact hits (first) with partial matches
// from the local SDE type table. The exact hits are read from
// the stored type_names cache; a name the cache cannot settle
// is resolved from ESI in the background and stored for the
// next search, so the request thread never waits on the
// lookup. Anonymous searches are the local SDE only, exactly
// as before: no cache read, no lookup noted.
func (app *Application) searchTypes(ctx context.Context, query string, localOnly bool) []marketMatch {
	var matches []marketMatch
	seen := make(map[int64]bool)

	if !localOnly {
		stored, err := app.queries.ListTypeNamesByExactName(ctx, query)
		if err != nil {
			logging.Errorf("market: stored exact lookup for %q: %v", query, err)
		}
		for _, hit := range stored {
			if hit.TypeID <= 0 || hit.Name == "" || seen[hit.TypeID] {
				continue
			}
			seen[hit.TypeID] = true
			matches = append(matches, marketMatch{ID: hit.TypeID, Name: hit.Name})
		}
		if len(matches) == 0 {
			app.noteExactTypeLookup(query)
		}
	}

	rows, err := app.queries.SearchSDETypes(ctx, "%"+query+"%")
	if err != nil {
		logging.Errorf("market: local search for %q: %v", query, err)
		return matches
	}
	if len(rows) == 0 && len(matches) == 0 {
		// Nothing as typed: read it with its misspellings fixed.
		if fix, ok := app.correctSearch(query); ok {
			rows, _ = app.queries.SearchSDETypes(ctx, "%"+fix+"%")
		}
	}
	for _, row := range rows {
		if seen[row.TypeID] {
			continue
		}
		seen[row.TypeID] = true
		matches = append(matches, marketMatch{ID: row.TypeID, Name: row.Name})
	}
	return matches
}

// noteExactTypeLookup sets a background resolution of one exact
// type name going, unless one is already under way or rested
// recently. Writes a memo entry only; the resolution itself runs
// off the request thread.
func (app *Application) noteExactTypeLookup(query string) {
	key := strings.ToLower(strings.Join(strings.Fields(query), " "))
	if key == "" {
		return
	}
	now := time.Now()
	app.typeLookupMu.Lock()
	if app.typeLookupTried == nil {
		app.typeLookupTried = make(map[string]time.Time)
	}
	if len(app.typeLookupTried) >= 2000 {
		for k, tried := range app.typeLookupTried {
			if now.Sub(tried) >= exactTypeLookupRetry {
				delete(app.typeLookupTried, k)
			}
		}
	}
	if tried, ok := app.typeLookupTried[key]; ok && now.Sub(tried) < exactTypeLookupRetry {
		app.typeLookupMu.Unlock()
		return
	}
	app.typeLookupTried[key] = now
	app.typeLookupMu.Unlock()

	ctx := app.workerCtx
	if ctx == nil {
		ctx = context.Background()
	}
	go app.resolveExactTypeName(ctx, query)
}

// resolveExactTypeName asks ESI to settle one exact type name
// and persists the hits to type_names, where later searches
// read them.
func (app *Application) resolveExactTypeName(ctx context.Context, query string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var ids esi.UniverseIDs
	if err := app.esi.PostJSON(ctx, "/universe/ids/", []string{query}, &ids); err != nil {
		logging.Errorf("market: exact lookup for %q: %v", query, err)
		return
	}
	for _, hit := range ids.InventoryTypes {
		if hit.ID <= 0 || hit.Name == "" {
			continue
		}
		if err := app.queries.UpsertTypeName(ctx, db.UpsertTypeNameParams{TypeID: hit.ID, Name: hit.Name}); err != nil {
			logging.Errorf("market: persist type name %d: %v", hit.ID, err)
		}
	}
}

// cachedPrices returns the in-memory /markets/prices/ cache once the
// worker's guide price refresh has filled it, nil before. It never fetches:
// render-path consumers (killmail values) show ", " until the cache
// exists rather than blocking a page on the price guide.
func (app *Application) cachedPrices() map[int64]esi.MarketPrice {
	app.pricesMu.Lock()
	defer app.pricesMu.Unlock()
	if len(app.prices) == 0 {
		return nil
	}
	return app.prices
}

// attachEstimatedValue attaches the item's value (Mark), its executable hub
// prices (Ask and Bid), flow badge, and provenance from the region's
// ItemPrice (The Forge's when the region has none). When no swept row is
// stored yet and the page just fetched The Forge's or global market's book
// live, liveBestSell supplies the best sell.
func (app *Application) attachEstimatedValue(ctx context.Context, item *marketItem, liveBestSell float64) {
	if item == nil {
		return
	}
	item.EstimatedSell, item.EstimatedSellNote = app.houseValue(ctx, item.TypeID, item.RegionID, liveBestSell)
	ip, ok := app.GetItemPrice(ctx, item.RegionID, item.TypeID)
	if !ok {
		return
	}
	item.ValueRaw = ip.Mark
	note := pricing.ValueNote(ip)
	if ip.NoMarket {
		// No real market: the hub's stray orders are not what the item
		// costs or fetches; they ride in the value's note instead.
		note = pricing.JoinNotes(note, pricing.BookNote(ip.BidBest, ip.AskBest))
	}
	if item.EstimatedSell != "" {
		item.EstimatedSellFig = priceNoted(item.EstimatedSell, "", note)
	}
	if int64(ip.RegionID) != item.RegionID || item.HubScope == "" {
		name, _ := app.marketRegionName(ctx, int64(ip.RegionID))
		item.HubScope = marketHubScopeName(int64(ip.RegionID), name)
	}
	if ip.Mark > 0 {
		item.MarkPrice = esi.FormatISK(ip.Mark)
	}
	if ip.FlowAlpha > 0 && ip.FlowAlpha < 0.25 {
		item.FlowBadge = "Buy-dump heavy"
	} else if ip.FlowAlpha > 0.75 {
		item.FlowBadge = "Ask-lift heavy"
	}
	item.PriceConfidence = ip.Confidence
	switch ip.Source {
	case "region_microstructure":
		item.PriceSourceLabel = "Regional order book and history"
	case "hub_microstructure":
		item.PriceSourceLabel = "The Forge reference"
	case "contract_history":
		item.PriceSourceLabel = "Contract history"
	case "outside_fallback":
		item.PriceSourceLabel = "Outside aggregate fallback"
	case "build_cost":
		item.PriceSourceLabel = "Material build cost"
	}
}

// houseValue is a type's value (Mark) and provenance note from the unified
// pricing store, for regionID (The Forge when 0 or when the region has no
// row); "" when nothing prices the type. A book's best sell is never a
// value: before the first sweep prices the type, there is none.
func (app *Application) houseValue(ctx context.Context, typeID, regionID int64, _ float64) (string, string) {
	now := time.Now().UTC()
	priceRegion := regionID
	if priceRegion == 0 {
		priceRegion = defaultMarketRegion
	}
	ip, ok := app.GetItemPrice(ctx, priceRegion, typeID)
	if !ok {
		return "", ""
	}
	if ip.Mark <= 0 {
		return "", ""
	}
	value, note := esi.FormatISK(ip.Mark), ""
	switch ip.Source {
	case "region_microstructure", "hub_microstructure":
		place := "The Forge"
		if int64(ip.RegionID) == globalMarketRegion {
			place = "global PLEX market"
		} else if name, ok := app.marketRegionName(ctx, int64(ip.RegionID)); ok && name != "" {
			place = name
		}
		note = "Value in " + place
		if ip.Confidence != "" {
			note += " · " + ip.Confidence + " confidence"
		}
		if !ip.UpdatedAt.IsZero() && now.Sub(ip.UpdatedAt) >= fallbackOwnFresh {
			note += " · " + ageText(now, ip.UpdatedAt)
		}
	case "contract_history":
		if tv, has := app.storedTrueValues(ctx)[typeID]; has {
			note = "Estimated sell · " + trueValueBasis(tv)
			// The age of the newest evidence behind the estimate, not of
			// the pass that last wrote it (schema 219).
			if tv.EstEvidenceAt.Valid && !tv.EstEvidenceAt.Time.IsZero() {
				note += " · last verified " + ageText(now, tv.EstEvidenceAt.Time)
			} else if !tv.ComputedAt.IsZero() {
				note += " · " + ageText(now, tv.ComputedAt)
			}
		} else {
			note = "Estimated sell"
			if !ip.UpdatedAt.IsZero() {
				note += " · " + ageText(now, ip.UpdatedAt)
			}
		}
	case "outside_fallback":
		note = fallbackSourceLabel + " · " + ageText(now, ip.UpdatedAt)
	case "build_cost":
		note = "Build cost"
	}
	return value, note
}

// viewBookAnchor reads the anchor an item view trims its book figures
// around (bookAnchor), for both sides: the region's own row, and the
// engine's estimated value only when the own row gives no traded
// anchor.
func (app *Application) viewBookAnchor(ctx context.Context, regionID, typeID int64) float64 {
	own := app.anchorRow(ctx, regionID, typeID)
	var fallback anchorFigures
	if regionID != marketUniverseRegion && own.tradedAnchor(regionID) <= 0 {
		fallback.value = app.valueAnchors(ctx, []int64{typeID})[typeID]
	}
	anchor, _ := bookAnchor(regionID, own, fallback)
	return anchor
}

// valueAnchors is the engine's estimated value at The Forge for a set
// of types in one read, the book anchor where an item has no traded
// one. An outside fallback price is never an anchor; a type without an
// own value is absent.
func (app *Application) valueAnchors(ctx context.Context, typeIDs []int64) map[int64]float64 {
	out := make(map[int64]float64, len(typeIDs))
	prices, err := app.GetItemPrices(ctx, defaultMarketRegion, typeIDs)
	if err != nil {
		logging.Warnf("market: value anchors: %v", err)
		return out
	}
	for id, p := range prices {
		if p.Mark > 0 && p.Source != pricing.SourceOutsideFallback {
			out[id] = p.Mark
		}
	}
	return out
}

// anchorRow is one stats row's anchor figures: from the resident stat
// pack for the regions it holds, else one stored read. A missing row
// gives none.
func (app *Application) anchorRow(ctx context.Context, regionID, typeID int64) anchorFigures {
	if statPackRegion(regionID) && app.statPackSnapshot() != nil {
		idx := &app.statPackIdx
		idx.mu.RLock()
		snap := idx.snap
		var row db.MarketRegionStat
		var ok bool
		if snap != nil {
			row, ok = snap.regionStats[statPackKey{regionID: regionID, typeID: typeID}]
		}
		idx.mu.RUnlock()
		if snap != nil {
			if !ok {
				return anchorFigures{}
			}
			return figuresOfStat(&row)
		}
	}
	r, err := app.queries.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: regionID, TypeID: typeID})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("market: anchor row for type %d in region %d: %v", typeID, regionID, err)
		}
		return anchorFigures{}
	}
	row := db.MarketRegionStat(r)
	return figuresOfStat(&row)
}

// itemBookFigures are the whole-book figures a market item view shows
// beside its top rows: depth, the hub station's best prices, the best
// sell and the typicals.
type itemBookFigures struct {
	bookTotals
	sellOrders, buyOrders int
	bestSell              float64 // the lowest positive sell
	sell, buy             bookStats
	hasSell, hasBuy       bool
}

// orderFigures reads the figures off a whole book read as rows (sells
// price-ascending, buys price-descending): a live, fetched or recently
// cached book, or the stored top rows. station is the region's hub
// station, 0 for a region without one; the typicals trim around the
// anchors (viewBookAnchor).
func orderFigures(sells, buys []esi.MarketOrder, station int64, sellAnchor, buyAnchor float64) itemBookFigures {
	fig := itemBookFigures{sellOrders: len(sells), buyOrders: len(buys)}
	seen := make(map[int64]bool)
	for _, o := range sells {
		fig.note(seen, station, o.Price, o.LocationID, o.VolumeRemain, false)
		if fig.bestSell == 0 && o.Price > 0 {
			fig.bestSell = o.Price
		}
	}
	for _, o := range buys {
		fig.note(seen, station, o.Price, o.LocationID, o.VolumeRemain, true)
	}
	fig.sell, fig.hasSell = sortedBookStats(sells, false, sellAnchor)
	fig.buy, fig.hasBuy = sortedBookStats(buys, true, buyAnchor)
	return fig
}

// loadMarketItem builds the item view for (type, region): house
// valuation plus the best and top orders of the regional book.
// viewer sets the spread card's rates; anonymous renders pass
// the perfect viewer.
func (app *Application) loadMarketItem(ctx context.Context, typeID, regionID int64, anon bool, viewer *tradeViewer) (*marketItem, error) {
	item := &marketItem{
		TypeID:    typeID,
		RegionID:  regionID,
		Anonymous: anon,
	}
	if anon {
		// Names from the local SDE: an anonymous view never asks
		// ESI, so a type the SDE doesn't carry has no page.
		t, ok := app.sdeType(typeID)
		if !ok {
			var err error
			t, err = app.queries.GetSDEType(ctx, typeID)
			if err != nil {
				return nil, fmt.Errorf("market: type %d is not in the local data", typeID)
			}
		}
		item.Name = t.Name
		item.Breadcrumbs = app.marketTypeBreadcrumbs(ctx, t.MarketGroupID)
	} else {
		item.Name = app.esi.TypeName(ctx, typeID)
		if t, ok := app.sdeType(typeID); ok {
			item.Breadcrumbs = app.marketTypeBreadcrumbs(ctx, t.MarketGroupID)
		} else if t, err := app.queries.GetSDEType(ctx, typeID); err == nil {
			item.Breadcrumbs = app.marketTypeBreadcrumbs(ctx, t.MarketGroupID)
		}
	}
	item.RegionName, _ = app.marketRegionName(ctx, regionID)
	item.Reactions = app.marketReactionsFor(ctx, typeID)
	if n, err := app.queries.CountSDEBlueprintsUsingMaterial(ctx, typeID); err == nil && n > 0 {
		item.Manufactured, item.ManufacturedText = n, esi.FormatInt(n)
		item.ManufacturedHref = "/items/type/" + strconv.FormatInt(typeID, 10) + "/?tab=industry#ib-used-in"
	}
	if c, ok := app.marketAggregateCoverage(regionID); ok && c.Used < c.Total {
		item.Coverage = fmt.Sprintf("Prices from %d of %d regions, built %s.", c.Used, c.Total, ageText(time.Now(), c.At))
	}

	var sells, buys []esi.MarketOrder
	var truncated bool
	// fromSnapshot: the book is the stored sweep snapshot (top
	// orders only), so the whole-book figures (depth, typicals,
	// bands) come from the region stats row, not from these rows.
	var fromSnapshot *db.MarketRegionStat
	// presorted: the sides arrive sorted best first (the held book is
	// sorted once by the sweep), so this view does not sort them.
	presorted := false
	// heldView: sells and buys are only the top rows of the held
	// book, and fig holds its whole-book figures.
	var fig itemBookFigures
	heldView := false
	// The held book is served at any age, with its sweep time: the
	// last whole book the sweep read is better than none.
	held := app.heldHubBook(regionID)
	key := marketKey{RegionID: regionID, TypeID: typeID}
	if anon && app.anonMarketBlocked() {
		// The switch is off: only a book a signed-in view fetched lately.
		e, ok := app.books.get(key, time.Now())
		if !ok {
			item.BookPending, item.bookPath = true, "pending"
			app.attachEstimatedValue(ctx, item, 0)
			return item, nil
		}
		sells, buys, truncated = append([]esi.MarketOrder(nil), e.sells...), append([]esi.MarketOrder(nil), e.buys...), e.truncated
		item.bookPath = "recent"
	} else if held != nil {
		// A swept region: the whole book from the held book, or,
		// signed in and once ESI has a newer copy than the sweep
		// read, this one item's book read live (capped: viewedItemBook).
		ls, lb, live := []esi.MarketOrder(nil), []esi.MarketOrder(nil), false
		if !anon {
			ls, lb, live = app.viewedItemBook(ctx, held, regionID, typeID, time.Now())
		}
		if live {
			sells, buys = ls, lb
			item.bookPath = "live"
		} else {
			anchor := app.viewBookAnchor(ctx, regionID, typeID)
			sells, buys, fig = held.itemView(typeID, maxExpandedMarketOrders, anchor, anchor)
			presorted, heldView = true, true
			item.BookStoredAt, item.BookSweptAt = ageText(time.Now(), held.sweptAt), held.sweptAt
			item.bookPath = "held"
		}
	} else if e, ok := app.books.get(key, time.Now()); anon && ok {
		// A book a signed-in view fetched lately.
		sells, buys, truncated = append([]esi.MarketOrder(nil), e.sells...), append([]esi.MarketOrder(nil), e.buys...), e.truncated
		item.bookPath = "recent"
	} else if stored, stat, ok := app.storedBook(ctx, regionID, typeID); ok {
		// No book in memory (a fresh start, or low-RAM mode): the
		// top orders the last sweep stored, with its stats row for
		// the whole-book figures those rows cannot speak for.
		sells, buys = stored.sells, stored.buys
		fromSnapshot = stat
		sweptAt := stat.UpdatedAt
		if stat.SweptAt.After(sweptAt) {
			sweptAt = stat.SweptAt // the row is unchanged since; the sweep confirmed it
		}
		item.BookStoredAt, item.BookSweptAt = ageText(time.Now(), sweptAt), sweptAt
		item.BookStoredTop = storedBookDepth
		item.bookPath = "stored"
	} else if anon || isMadeUpMarketRegion(regionID) {
		// Nothing swept or stored yet; a made-up region has no ESI
		// book to read.
		item.BookPending, item.bookPath = true, "pending"
		app.attachEstimatedValue(ctx, item, 0)
		return item, nil
	} else {
		var err error
		if sells, buys, truncated, err = app.fetchOrderBook(ctx, regionID, typeID); err != nil {
			return nil, err
		}
		item.bookPath = "fetched"
	}
	item.Truncated = truncated
	if !presorted {
		sort.Slice(sells, func(i, j int) bool { return sells[i].Price < sells[j].Price })
		sort.Slice(buys, func(i, j int) bool { return buys[i].Price > buys[j].Price })
	}
	if !heldView {
		// The stored rows' typicals come from their stats row: no
		// anchors needed.
		var sellAnchor, buyAnchor float64
		if fromSnapshot == nil {
			sellAnchor = app.viewBookAnchor(ctx, regionID, typeID)
			buyAnchor = sellAnchor
		}
		fig = orderFigures(sells, buys, marketHubStations[regionID], sellAnchor, buyAnchor)
	}
	if fromSnapshot != nil {
		item.SellOrders = int(fromSnapshot.SellOrders)
		item.BuyOrders = int(fromSnapshot.BuyOrders)
		item.SellVolume = esi.FormatInt(fromSnapshot.SellVolume)
		item.BuyVolume = esi.FormatInt(fromSnapshot.BuyVolume)
	} else {
		item.SellOrders = fig.sellOrders
		item.BuyOrders = fig.buyOrders
		item.SellVolume = esi.FormatInt(fig.sellVolume)
		item.BuyVolume = esi.FormatInt(fig.buyVolume)
	}

	// Locations the book shows join the structure-name queue so
	// the worker resolves their names in the background; this
	// render only ever reads the cache (a queue note, same as the
	// history want an item view leaves).
	if !anon {
		app.noteStructureIDs(ctx, fig.structures...)
	}

	// Places per view: most rows share a few stations, and each place
	// costs name and SDE lookups.
	places := make(map[[2]int64]placeRef, 16)
	placeOf := func(locationID, systemID int64) placeRef {
		k := [2]int64{locationID, systemID}
		if ref, ok := places[k]; ok {
			return ref
		}
		ref := app.orderPlace(ctx, locationID, systemID)
		places[k] = ref
		return ref
	}
	// The best orders are the ones a trader at the hub can use (the hub
	// system, Jita for The Forge, plus buy orders whose range reaches the
	// hub station; the whole book in other regions), margin-scam bids
	// skipped: the same orders the
	// engine's AskBest and BidBest read. The spread card and the trading
	// snapshot read this pair too. The book's own top row may sit
	// outside the hub; the order table below still lists it.
	ip, hasIP := app.GetItemPrice(ctx, regionID, typeID)
	if hasIP && int64(ip.RegionID) != regionID {
		hasIP = false
	}
	item.HubScope = marketHubScopeName(regionID, item.RegionName)
	hub := app.buyWalkTarget(ctx, regionID)
	fill := pricing.TargetFillDepth(ip.DailyVolume14d)
	if o, ok := hubBestOrder(sells, false, hub, fill); ok {
		item.BestSellRaw = o.Price
		item.BestSell = esi.FormatISK(o.Price)
		item.BestSellVol = esi.FormatInt(o.VolumeRemain)
		item.BestSellLoc = placeOf(o.LocationID, o.SystemID)
	} else if hasIP && ip.AskBest > 0 {
		item.BestSellRaw, item.BestSell = ip.AskBest, esi.FormatISK(ip.AskBest)
	}
	if o, ok := hubBestOrder(buys, true, hub, fill); ok {
		item.BestBuyRaw = o.Price
		item.BestBuy = esi.FormatISK(o.Price)
		item.BestBuyVol = esi.FormatInt(o.VolumeRemain)
		item.BestBuyLoc = placeOf(o.LocationID, o.SystemID)
	} else if hasIP && ip.BidBest > 0 {
		item.BestBuyRaw, item.BestBuy = ip.BidBest, esi.FormatISK(ip.BidBest)
	}
	item.HubBestSellRaw, item.HubBestBuyRaw = item.BestSellRaw, item.BestBuyRaw
	item.HubBookLoaded = true
	// The depth behind the hub's best orders, from the engine.
	if hasIP {
		item.AskNear = nearDepthText(ip.AskNearVol, ip.AskNearOrders)
		item.BidNear = nearDepthText(ip.BidNearVol, ip.BidNearOrders)
	}
	app.attachEstimatedValue(ctx, item, fig.bestSell)

	// The spread card: the hub's best buy and sell orders (the pair
	// above), the margin a station trader keeps on them net of broker
	// fees and sales tax for the viewer, with the gross gap under it.
	// A book of three or fewer orders a side names the thin book
	// instead of a percentage two lone orders made, and a crossed pair
	// (best buy at or over the best sell) shows no spread.
	if item.SellOrders > 0 && item.BuyOrders > 0 {
		switch {
		case item.SellOrders <= spreadBookDepth || item.BuyOrders <= spreadBookDepth:
			item.SpreadThin = thinBookNote(item.SellOrders, item.BuyOrders)
		case hasIP && pricing.BuySideEmpty(ip):
			// A joke bid under a tenth of the value is no buyer: say the
			// buy side is empty instead of an exploded percentage.
			item.SpreadThin = "No real buy orders at the hub: the best is " + esi.FormatISK(ip.BidBest) + " ISK against a value of " + esi.FormatISK(ip.Mark) + " ISK"
		default:
			bestBuy, bestSell := item.BestBuyRaw, item.BestSellRaw
			var broker, salesTax float64
			var estimated bool
			if stationID, ok := marketHubStations[regionID]; ok {
				broker, salesTax, estimated = app.tradeRatesFor(ctx, viewer, stationID)
			} else {
				broker, salesTax = app.tradeRatesNoStation(viewer)
			}
			item.SpreadAt = "Best buy and sell orders in " + item.HubScope + ", after fees"
			if bestBuy > 0 && bestSell > bestBuy {
				pct := tradefees.NetSpreadPct(bestBuy, bestSell, broker, salesTax)
				item.Spread = fmt.Sprintf("%.1f%%", tradefees.NetMarginPct(bestBuy, bestSell, broker, salesTax))
				item.SpreadGross = fmt.Sprintf("%.1f%%", tradefees.GrossSpreadPct(bestBuy, bestSell))
				item.SpreadEstimated = estimated
				item.SpreadBand = spreadBand(pct)
			}
		}
	}

	type secInfo struct {
		text string
		tier int
		ok   bool
		band string
	}
	secCache := make(map[int64]secInfo, 16)
	lookupSec := func(systemID int64) secInfo {
		if systemID <= 0 {
			return secInfo{band: "all"}
		}
		if s, seen := secCache[systemID]; seen {
			return s
		}
		text, tier, ok := app.SystemSecurity(ctx, systemID)
		band := "all"
		if ok {
			switch {
			case tier >= 5:
				band = "highsec"
			case tier >= 1:
				band = "lowsec"
			default:
				band = "nullsec"
			}
		}
		s := secInfo{text: text, tier: tier, ok: ok, band: band}
		secCache[systemID] = s
		return s
	}
	buildRow := func(o esi.MarketOrder, best float64, isBuy bool) marketOrderRow {
		sec := lookupSec(o.SystemID)
		var vsBest string
		if best > 0 {
			diffPct := (o.Price - best) / best * 100
			if math.Abs(diffPct) < 0.05 {
				vsBest = "Best"
			} else if isBuy {
				vsBest = fmt.Sprintf("%.1f%%", diffPct)
			} else {
				vsBest = fmt.Sprintf("+%.1f%%", diffPct)
			}
		}
		var rng string
		if isBuy && o.Range != "" {
			switch o.Range {
			case "station":
				rng = "Station"
			case "solarsystem":
				rng = "System"
			case "region":
				rng = "Region"
			case "1":
				rng = "1 jump"
			default:
				rng = o.Range + " jumps"
			}
		}
		return marketOrderRow{
			Price:    esi.FormatISK(o.Price) + " ISK",
			Volume:   esi.FormatInt(o.VolumeRemain),
			Loc:      placeOf(o.LocationID, o.SystemID),
			VsBest:   vsBest,
			Range:    rng,
			SecText:  sec.text,
			SecTier:  sec.tier,
			HasSec:   sec.ok,
			SecBand:  sec.band,
			Key:      strconv.FormatFloat(o.Price, 'f', -1, 64) + "@" + strconv.FormatInt(o.LocationID, 10),
			PriceRaw: o.Price,
			Buy:      isBuy,
		}
	}

	for i, o := range sells {
		if i >= maxExpandedMarketOrders {
			break
		}
		row := buildRow(o, item.BestSellRaw, false)
		if i < topMarketOrders {
			item.Sells = append(item.Sells, row)
		} else {
			item.MoreSells = append(item.MoreSells, row)
		}
	}
	for i, o := range buys {
		if i >= maxExpandedMarketOrders {
			break
		}
		row := buildRow(o, item.BestBuyRaw, true)
		if i < topMarketOrders {
			item.Buys = append(item.Buys, row)
		} else {
			item.MoreBuys = append(item.MoreBuys, row)
		}
	}
	return item, nil
}

// marketTypeBreadcrumbs walks an item's SDE market-group chain up
// to the root category so the item header can render clickable
// category breadcrumbs.
// marketReactions is the market page's line into the Reactions tools.
type marketReactions struct {
	PlanHref string // set when a reaction formula makes the item
	UsedIn   int64  // reaction formulas that consume it
	UsesHref string
}

// marketReactionsFor reads whether a reaction makes the type and how
// many consume it: one indexed read.
func (app *Application) marketReactionsFor(ctx context.Context, typeID int64) *marketReactions {
	if !app.ModuleEnabled("reactions") {
		return nil
	}
	row, err := app.queries.GetReactionUses(ctx, typeID)
	if err != nil || (!row.Reacted && row.UsedIn == 0) {
		return nil
	}
	r := &marketReactions{UsedIn: row.UsedIn}
	id := strconv.FormatInt(typeID, 10)
	if row.Reacted {
		r.PlanHref = "/industry/reactions/plan/?target=" + id
	}
	if row.UsedIn > 0 {
		r.UsesHref = "/industry/reactions/?uses=" + id
	}
	return r
}

func (app *Application) marketTypeBreadcrumbs(ctx context.Context, marketGroupID int64) []marketBrowseCrumb {
	if marketGroupID <= 0 {
		return nil
	}
	var crumbs []marketBrowseCrumb
	seen := make(map[int64]bool, 8)
	for gid := marketGroupID; gid > 0 && !seen[gid] && len(crumbs) < 16; {
		seen[gid] = true
		g, ok := app.sdeMarketGroup(gid)
		if !ok {
			var err error
			g, err = app.queries.GetSDEMarketGroup(ctx, gid)
			if err != nil {
				break
			}
		}
		crumbs = append([]marketBrowseCrumb{{ID: g.MarketGroupID, Name: g.Name}}, crumbs...)
		gid = g.ParentGroupID
	}
	return crumbs
}

// storedBook is one type's stored sweep book: the top orders the
// last completed region sweep kept (market_book_orders), split
// into sides in display order, plus the sweep's region stats row
// (the whole-book figures those top rows cannot speak for). ok is
// false when no sweep has stored a book for this region+type --
// a stats row alone is not a book.
type storedBook struct {
	sells, buys []esi.MarketOrder
}

func (app *Application) storedBook(ctx context.Context, regionID, typeID int64) (storedBook, *db.MarketRegionStat, bool) {
	stat, err := app.queries.GetMarketRegionStat(ctx, db.GetMarketRegionStatParams{RegionID: regionID, TypeID: typeID})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			logging.Errorf("market: region stat for type %d in region %d: %v", typeID, regionID, err)
		}
		return storedBook{}, nil, false
	}
	rows, err := app.queries.ListMarketBookOrders(ctx, db.ListMarketBookOrdersParams{RegionID: regionID, TypeID: typeID})
	if err != nil {
		logging.Errorf("market: stored book for type %d in region %d: %v", typeID, regionID, err)
		return storedBook{}, nil, false
	}
	if len(rows) == 0 {
		return storedBook{}, nil, false
	}
	book := storedBook{}
	for _, row := range rows {
		o := esi.MarketOrder{
			TypeID: typeID, Price: row.Price, VolumeRemain: row.VolumeRemain,
			MinVolume: row.MinVolume, Range: row.OrderRange,
			LocationID: row.LocationID, SystemID: row.SystemID, IsBuyOrder: row.IsBuyOrder == 1,
		}
		if o.IsBuyOrder {
			book.buys = append(book.buys, o)
		} else {
			book.sells = append(book.sells, o)
		}
	}
	own := db.MarketRegionStat(stat)
	return book, &own, true
}

// orderPlace is orderLocation classified for the link policy: an
// NPC station or system the SDE knows links to its page; a player
// structure stays text. Cache-only on top of orderLocation's own
// resolution.
func (app *Application) orderPlace(ctx context.Context, locationID, systemID int64) placeRef {
	id := locationID
	if id == 0 {
		id = systemID
	}
	return app.linkPlace(ctx, id, app.orderLocation(ctx, locationID, systemID))
}

// orderLocation renders where an order sits: the NPC station name
// when the location is one, the solar-system name for system-level
// orders (and as fallback), and for player structures the name
// the worker has resolved (structures.go) or a
// "Structure #<id>" until it lands. Station/system names reuse
// the shared place-name cache. Cache-only: never fetches.
func (app *Application) orderLocation(ctx context.Context, locationID, systemID int64) string {
	// Upwell structure IDs live up around 1e12, far above the
	// station (6e7) and system (3e7) ranges.
	if locationID > 1_000_000_000 {
		if name := app.resolvedStructureTitle(ctx, locationID); name != "" {
			return name
		}
		return fmt.Sprintf("Structure #%d", locationID)
	}
	if locationID != 0 && locationID != systemID {
		if name := app.esi.PlaceName(ctx, fmt.Sprintf("/universe/stations/%d/", locationID), locationID, ""); name != "" {
			return name
		}
	}
	return app.esi.PlaceName(ctx, fmt.Sprintf("/universe/systems/%d/", systemID), systemID, fmt.Sprintf("System #%d", systemID))
}

// marketRegionLabel names a region for display: a market region by
// marketRegionName, anything else from the SDE region names (memory,
// then the table), and a placeholder for ids neither knows.
func (app *Application) marketRegionLabel(ctx context.Context, regionID int64) string {
	if name, ok := app.marketRegionName(ctx, regionID); ok {
		return name
	}
	if name, ok := app.sdeRegion(regionID); ok && name != "" {
		return name
	}
	if row, err := app.queries.GetSDERegion(ctx, regionID); err == nil && row.Name != "" {
		return row.Name
	}
	return fmt.Sprintf("Region #%d", regionID)
}

// buildWatchlistView assembles the watchlist section: the user's
// watched types with their current average and 7/30-day moves,
// plus local search matches when the watch search box was used.
// Stored rows only.
func (app *Application) buildWatchlistView(ctx context.Context, userID int64, watchQuery string) *watchlistView {
	view := &watchlistView{Query: watchQuery}
	watchedBaskets, err := app.queries.ListWatchlistBasketsByUser(ctx, userID)
	if err != nil {
		logging.Errorf("market: list basket watchlist for user %d: %v", userID, err)
		watchedBaskets = nil
	}
	view.BasketRows = app.watchlistBasketRows(ctx, watchedBaskets)
	if len(watchQuery) >= 2 {
		if rows, err := app.queries.SuggestSDETypes(ctx, watchQuery); err != nil {
			logging.Errorf("market: watch search %q: %v", watchQuery, err)
		} else {
			for _, row := range rows {
				view.Matches = append(view.Matches, marketMatch{ID: row.TypeID, Name: row.Name})
			}
			// Prefetch, same as the main search: a tap on any
			// match should land on a chart.
			app.noteSearchHistoryWants(ctx, defaultMarketRegion, view.Matches)
		}
		// Baskets match by name next to the items: the player's own
		// and the presets, the same set the baskets page lists.
		watched := make(map[int64]bool, len(watchedBaskets))
		for _, wb := range watchedBaskets {
			watched[wb.BasketID] = true
		}
		if baskets, err := app.queries.ListMarketBasketsFor(ctx, userID); err != nil {
			logging.Errorf("market: watch basket search for user %d: %v", userID, err)
		} else {
			q := strings.ToLower(watchQuery)
			for _, b := range baskets {
				if !strings.Contains(strings.ToLower(b.Name), q) {
					continue
				}
				m := watchBasketMatch{ID: b.ID, Name: b.Name, Items: b.ItemCount, Value: "—", Watched: watched[b.ID]}
				if b.ValueDay != "" && b.PricedItems == b.ItemCount && b.ItemCount > 0 {
					m.Value = esi.FormatISK(b.ValueSell)
				}
				view.BasketMatches = append(view.BasketMatches, m)
			}
		}
	}
	if watchQuery != "" && len(view.Matches) == 0 && len(view.BasketMatches) == 0 {
		view.NoMatches = true
	}
	entries, err := app.queries.ListWatchlistByUser(ctx, userID)
	if err != nil {
		logging.Errorf("market: list watchlist for user %d: %v", userID, err)
		return view
	}
	view.Rows = app.watchlistRows(ctx, entries, app.entryWatchMove, app.vizPrefsFor(ctx, userID).SparkHover)
	return view
}

// watchlistBasketRows renders watched baskets from their stored
// daily totals. Each basket's values read once, bounded to the
// recent window the two changes need.
func (app *Application) watchlistBasketRows(ctx context.Context, watched []db.ListWatchlistBasketsByUserRow) []watchlistBasketRow {
	// Each basket's stored figures (schema 123): one read for the
	// list, the changes the Baskets pages show.
	ids := make([]int64, len(watched))
	for i, wb := range watched {
		ids[i] = wb.BasketID
	}
	figs := make(map[int64]db.ListMarketBasketSummariesRow, len(ids))
	if len(ids) > 0 {
		if sums, err := app.queries.ListMarketBasketSummaries(ctx, ids); err != nil {
			logging.Errorf("market: basket watch figures: %v", err)
		} else {
			for _, s := range sums {
				figs[s.BasketID] = s
			}
		}
	}
	var out []watchlistBasketRow
	for _, wb := range watched {
		row := watchlistBasketRow{
			BasketID:  wb.BasketID,
			Name:      wb.Name,
			RegionID:  wb.RegionID,
			Region:    app.marketRegionLabel(ctx, wb.RegionID),
			Current:   "—",
			Change7:   "—",
			Change30:  "—",
			Threshold: fmt.Sprintf("%g", wb.ThresholdPct),
		}
		if s, ok := figs[wb.BasketID]; ok && s.ItemCount > 0 && s.PricedItems == s.ItemCount {
			row.Current = esi.FormatISK(s.ValueSell)
			if s.Chg7d.Valid {
				row.Change7 = markethistory.FormatChangePct(s.Chg7d.Float64)
				if math.Abs(s.Chg7d.Float64) >= wb.ThresholdPct {
					row.Moving = true
					row.MoveText = markethistory.ChangeDirection(s.Chg7d.Float64) + " over 7 days"
				}
			}
			if s.Chg30d.Valid {
				row.Change30 = markethistory.FormatChangePct(s.Chg30d.Float64)
			}
		}
		out = append(out, row)
	}
	return out
}

// entryWatchMove is watchMove for one watchlist entry.
func (app *Application) entryWatchMove(ctx context.Context, e db.MarketWatchlist) watchMove {
	return app.watchMove(ctx, e.TypeID, marketRegionForType(e.TypeID, e.RegionID))
}

// watchlistRows renders stored watchlist entries: latest
// average, 7/30-day moves, and the moving flag past the user's
// line. Split from buildWatchlistView so Home's watchlist widget
// renders the render's shared fetch instead of asking again.
func (app *Application) watchlistRows(ctx context.Context, entries []db.MarketWatchlist, move func(context.Context, db.MarketWatchlist) watchMove, sparkOn bool) []watchlistRow {
	var out []watchlistRow
	for _, e := range entries {
		row := watchlistRow{
			TypeID:    e.TypeID,
			Name:      app.typeNameOrID(ctx, e.TypeID),
			RegionID:  e.RegionID,
			Region:    app.marketRegionLabel(ctx, marketRegionForType(e.TypeID, e.RegionID)),
			Current:   "—",
			Change7:   "—",
			Change30:  "—",
			Traded:    "—",
			Threshold: fmt.Sprintf("%g", e.ThresholdPct),
		}
		// The estimated value and its moves (watchMove): the same
		// figures the watch alerts fire on, with the traded move beside.
		m := move(ctx, e)
		if m.Has {
			row.Current = esi.FormatISK(m.Current)
		}
		if m.Has7 {
			row.Change7 = markethistory.FormatChangePct(m.Chg7)
			if math.Abs(m.Chg7) >= e.ThresholdPct {
				row.Moving = true
				row.MoveText = markethistory.ChangeDirection(m.Chg7) + " over 7 days"
			}
		}
		if m.Has30 {
			row.Change30 = markethistory.FormatChangePct(m.Chg30)
		}
		if m.HasTraded {
			row.Traded = markethistory.FormatChangePct(m.Traded)
		}
		out = append(out, row)
	}
	// Hover cards read the stat pack's stored 30-day lines, one
	// read per region for the whole list.
	if sparkOn {
		keys := make([]sparkKey, len(out))
		for i, r := range out {
			keys[i] = sparkKey{RegionID: r.RegionID, TypeID: r.TypeID}
		}
		cards := app.priceSparks(ctx, keys)
		for i := range out {
			if out[i].Current != "—" {
				out[i].Spark = cards[keys[i]]
			}
		}
	}
	return out
}

// applyWatchBasketChange applies one basket watch change: add or
// update sets the alert threshold, remove clears the watch. Only
// baskets the player can see (their own, or a preset) can be
// watched; anything else is ignored. Thresholds clamp like the
// item watch's, 1 to 50 percent.
func (app *Application) applyWatchBasketChange(ctx context.Context, userID, basketID int64, action, thresholdText string) {
	switch action {
	case "add-basket", "update-basket":
		basket, err := app.queries.GetMarketBasket(ctx, basketID)
		if err != nil || (basket.UserID.Valid && basket.UserID.Int64 != userID) {
			return
		}
		threshold := 5.0
		if v, err := strconv.ParseFloat(thresholdText, 64); err == nil && !math.IsNaN(v) {
			threshold = v
		}
		if threshold < 1 {
			threshold = 1
		}
		if threshold > 50 {
			threshold = 50
		}
		if err := app.queries.UpsertWatchlistBasket(ctx, db.UpsertWatchlistBasketParams{
			UserID: userID, BasketID: basketID, ThresholdPct: threshold,
		}); err != nil {
			logging.Errorf("market: basket watch upsert basket %d for user %d: %v", basketID, userID, err)
		}
	case "remove-basket":
		if err := app.queries.DeleteWatchlistBasket(ctx, db.DeleteWatchlistBasketParams{
			UserID: userID, BasketID: basketID,
		}); err != nil {
			logging.Errorf("market: basket watch remove basket %d for user %d: %v", basketID, userID, err)
		}
	}
}

// buildYourOrders assembles the "Your orders" section for the page's
// items (one on an item page, a basket's on a basket page): every open
// order of those types across the user's characters, sells with the
// health verdict the worker computed (or a "not checked yet" line
// before the first book pass lands).
func (app *Application) buildYourOrders(ctx context.Context, userID int64, types map[int64]bool) []yourOrderRow {
	if len(types) == 0 {
		return nil
	}
	chars, err := app.queries.ListCharactersByUser(ctx, userID)
	if err != nil {
		logging.Errorf("market: your orders: list characters for user %d: %v", userID, err)
		return nil
	}
	health := make(map[int64]db.OrderHealth)
	if rows, err := app.queries.ListOrderHealthByUser(ctx, userID); err != nil {
		logging.Errorf("market: your orders: list health for user %d: %v", userID, err)
	} else {
		for _, h := range rows {
			health[h.OrderID] = h
		}
	}
	var out []yourOrderRow
	for _, ch := range chars {
		orders, ok := app.loadOrdersSnapshot(ctx, ch.CharacterID)
		if !ok {
			continue
		}
		sort.SliceStable(orders, func(i, j int) bool {
			if orders[i].TypeID != orders[j].TypeID {
				return orders[i].TypeID < orders[j].TypeID
			}
			return orders[i].OrderID < orders[j].OrderID
		})
		for _, o := range orders {
			if o.VolumeRemain <= 0 || !types[o.TypeID] {
				continue
			}
			row := yourOrderRow{
				Char:   ch.Name,
				CharID: ch.CharacterID,
				Item:   app.typeNameOrID(ctx, o.TypeID),
				TypeID: o.TypeID,
				Side:   "Sell",
				Left:   esi.FormatInt(o.VolumeRemain),
				Price:  esi.FormatISK(o.Price) + " ISK",
				Loc:    app.linkPlace(ctx, o.LocationID, app.econLocationTitle(ctx, o.LocationID)),
				Status: "Not checked against the order book yet",
			}
			if o.IsBuyOrder {
				row.Side, row.Status = "Buy", "Buying"
			} else if h, ok := health[o.OrderID]; ok && h.CharacterID == ch.CharacterID {
				row.Status, row.Bad = orderHealthText(h.MyPrice, h.Status, h.StationBest, h.RegionBest)
			}
			out = append(out, row)
		}
	}
	return out
}

// orderHealthText turns a stored verdict into the user's line.
// Prices are display-ready; percents are against the order's own
// price.
func orderHealthText(myPrice float64, status string, stationBest, regionBest float64) (string, bool) {
	undercutBy := func(best float64) string {
		if best <= 0 || myPrice <= 0 {
			return ""
		}
		return fmt.Sprintf(" by %s ISK (%.1f%%)", esi.FormatISK(myPrice-best), (myPrice-best)/myPrice*100)
	}
	switch status {
	case "undercut_station":
		return "Undercut" + undercutBy(stationBest) + " at this station", true
	case "undercut_region":
		return "Undercut" + undercutBy(regionBest) + " elsewhere in the region", true
	case "best_region_cheaper":
		text := "Best price here"
		if regionBest > 0 {
			text += fmt.Sprintf(", cheaper in the region (best %s ISK)", esi.FormatISK(regionBest))
		}
		return text, false
	default: // "best"
		return "Best price here", false
	}
}

// handleMarketWatch applies one watchlist change (POST
// /market/watch): add (from an item page or the watch search),
// threshold update, or removal. Thresholds clamp to 1–50, the
// number users type is a percent, and a 0 would alert on every
// flicker while 500 would never fire.
func (app *Application) handleMarketWatch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := app.userID(ctx)
	next := "/market/"
	if err := r.ParseForm(); err == nil {
		if n := r.Form.Get("next"); safeLocalNext(n) {
			next = n
		}
		if userID > 0 {
			if basketID, _ := strconv.ParseInt(r.Form.Get("basket"), 10, 64); basketID > 0 && strings.HasSuffix(r.Form.Get("action"), "-basket") {
				app.applyWatchBasketChange(ctx, userID, basketID, r.Form.Get("action"), r.Form.Get("threshold"))
				http.Redirect(w, r, next, http.StatusSeeOther)
				return
			}
			typeID, _ := strconv.ParseInt(r.Form.Get("type"), 10, 64)
			regionID, _ := strconv.ParseInt(r.Form.Get("region"), 10, 64)
			if regionID <= 0 {
				regionID = defaultMarketRegion
			}
			if r.Form.Get("action") != "remove" {
				regionID = marketRegionForType(typeID, regionID)
			}
			switch r.Form.Get("action") {
			case "add", "update":
				threshold := 5.0
				if v, err := strconv.ParseFloat(r.Form.Get("threshold"), 64); err == nil && !math.IsNaN(v) {
					threshold = v
				}
				if threshold < 1 {
					threshold = 1
				}
				if threshold > 50 {
					threshold = 50
				}
				if typeID > 0 {
					if err := app.queries.UpsertWatchlistEntry(ctx, db.UpsertWatchlistEntryParams{
						UserID: userID, TypeID: typeID, RegionID: regionID,
						ThresholdPct: threshold,
						CreatedAt:    time.Now().UTC(),
					}); err != nil {
						logging.Errorf("market: watch upsert type %d for user %d: %v", typeID, userID, err)
					}
				}
			case "remove":
				if typeID > 0 {
					if err := app.queries.DeleteWatchlistEntry(ctx, db.DeleteWatchlistEntryParams{
						UserID: userID, TypeID: typeID, RegionID: regionID,
					}); err != nil {
						logging.Errorf("market: watch remove type %d for user %d: %v", typeID, userID, err)
					}
				}
			}
		}
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// yourOrdersBlock is what the shared "your-orders" partial renders:
// the page's orders, whether to name the item on each (a basket's
// several), and the viewer's characters for the character links.
type yourOrdersBlock struct {
	Orders      []yourOrderRow
	ShowItem    bool
	ViewerChars map[int64]bool
}

// YourOrdersBlock hands the market item page's orders to the partial.
func (d pageData) YourOrdersBlock() yourOrdersBlock {
	if d.Market == nil {
		return yourOrdersBlock{}
	}
	return yourOrdersBlock{Orders: d.Market.YourOrders, ViewerChars: d.ViewerChars}
}

// BasketOrdersBlock hands a basket page's orders to the partial.
func (d pageData) BasketOrdersBlock() yourOrdersBlock {
	if d.MarketBaskets == nil {
		return yourOrdersBlock{}
	}
	return yourOrdersBlock{Orders: d.MarketBaskets.YourOrders, ShowItem: true, ViewerChars: d.ViewerChars}
}
