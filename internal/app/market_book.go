package app

// The order book: reading a region's open orders for one type and
// summarising their prices (best, typical, and the band most of them
// sit in). The Market page reads a book live for the item being
// looked at; the worker's order-health pass and the region sweep use
// the same code.

import (
	"context"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"math"
	"sort"
	"strconv"
	"sync"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/markethistory"
)

// bookCacheTTL is how long a fetched order book is served again
// without asking: ESI itself answers from a five-minute cache, so
// asking sooner returns the same book. That is also what lets a book
// be warmed ahead of the page that shows it (foresight.go).
const (
	bookCacheTTL  = 5 * time.Minute
	bookCacheMost = 400
)

type bookEntry struct {
	sells, buys []esi.MarketOrder
	truncated   bool
	pages       int
	at          time.Time
}

// bookCache holds the order books fetched lately, in memory.
type bookCache struct {
	mu sync.Mutex
	m  map[marketKey]bookEntry
}

func (c *bookCache) get(key marketKey, now time.Time) (bookEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	return e, ok && now.Sub(e.at) < bookCacheTTL
}

// age reports how long ago a book was fetched and how many pages it
// took, whether or not it is still served.
func (c *bookCache) age(key marketKey, now time.Time) (age time.Duration, pages int, held bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	return now.Sub(e.at), e.pages, ok
}

func (c *bookCache) put(key marketKey, e bookEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[marketKey]bookEntry{}
	}
	if len(c.m) >= bookCacheMost {
		for k, old := range c.m {
			if e.at.Sub(old.at) >= bookCacheTTL {
				delete(c.m, k)
			}
		}
		if len(c.m) >= bookCacheMost {
			c.m = map[marketKey]bookEntry{}
		}
	}
	c.m[key] = e
}

// maxOrderPages caps the order-book pagination so a mega-traded
// type in The Forge can't fan out into hundreds of requests; the
// page notes when the cap bites (best prices are then best-within-
// the-pages-read, not global).
const maxOrderPages = 20

// fetchOrderBook reads one region's orders for a type, following
// X-Pages up to maxOrderPages. Split into sides, unsorted. A swept
// hub's book comes from the held hub book (market_hub_book.go), and
// a book fetched in the last bookCacheTTL is served from memory.
func (app *Application) fetchOrderBook(ctx context.Context, regionID, typeID int64) (sells, buys []esi.MarketOrder, truncated bool, err error) {
	if s, b, _, ok := app.hubOrderBook(regionID, typeID); ok {
		return s, b, false, nil // a swept hub: the held book is ESI's latest answer
	}
	if isMadeUpMarketRegion(regionID) {
		return nil, nil, false, errMadeUpRegion
	}
	key := marketKey{RegionID: regionID, TypeID: typeID}
	if held, ok := app.books.get(key, time.Now()); ok {
		return append([]esi.MarketOrder(nil), held.sells...), append([]esi.MarketOrder(nil), held.buys...), held.truncated, nil
	}
	return app.fetchOrderBookFresh(ctx, key, regionID, typeID)
}

// fetchOrderBookFresh reads the book from ESI even when the memory
// cache still holds it (a swept hub still answers from its held
// hub book, which is as fresh as the sweep gate). The order-health pass uses this: its own
// market_fetch_state gate already decided a re-read is due, and the
// memory cache must not shadow that decision. What it fetches is
// still stored, so pages keep serving it warm.
func (app *Application) fetchOrderBookFresh(ctx context.Context, key marketKey, regionID, typeID int64) (sells, buys []esi.MarketOrder, truncated bool, err error) {
	if s, b, _, ok := app.hubOrderBook(regionID, typeID); ok {
		return s, b, false, nil // the sweep read this book within its gate
	}
	if isMadeUpMarketRegion(regionID) {
		return nil, nil, false, errMadeUpRegion
	}
	sells, buys, truncated, bookPages, err := app.readTypeBook(ctx, regionID, typeID, maxOrderPages, false)
	if err != nil {
		return nil, nil, false, err
	}
	app.books.put(key, bookEntry{
		sells: append([]esi.MarketOrder(nil), sells...), buys: append([]esi.MarketOrder(nil), buys...),
		truncated: truncated, pages: bookPages, at: time.Now(),
	})
	return sells, buys, truncated, nil
}

// errTypeBookLong is readTypeBook's answer when a whole book was
// asked for and it runs past the pages allowed.
var errTypeBookLong = errors.New("order book longer than the pages allowed")

// readTypeBook reads one region's orders for a type straight from
// ESI, following X-Pages up to maxPages, split into sides, unsorted.
// With whole set, a book longer than maxPages stops after page 1 with
// errTypeBookLong instead of being cut short. pages is how many pages
// were read.
func (app *Application) readTypeBook(ctx context.Context, regionID, typeID int64, maxPages int, whole bool) (sells, buys []esi.MarketOrder, truncated bool, pages int, err error) {
	path := fmt.Sprintf("/markets/%d/orders/?type_id=%d&order_type=all", regionID, typeID)

	var all []esi.MarketOrder
	totalPages := 1
	for page := 1; page <= totalPages && page <= maxPages; page++ {
		body, header, ferr := app.esi.FetchRaw(ctx, "", fmt.Sprintf("%s&page=%d", path, page))
		if ferr != nil {
			return nil, nil, false, 0, ferr
		}
		if page == 1 {
			if xp := header.Get("X-Pages"); xp != "" {
				if n, aerr := strconv.Atoi(xp); aerr == nil && n > 1 {
					totalPages = n
				}
			}
			truncated = totalPages > maxPages
			if truncated && whole {
				return nil, nil, false, 1, errTypeBookLong
			}
		}
		var orders []esi.MarketOrder
		if derr := json.Unmarshal(body, &orders); derr != nil {
			return nil, nil, false, 0, fmt.Errorf("market: decode orders page %d: %w", page, derr)
		}
		all = append(all, orders...)
		pages = page
	}

	for _, o := range all {
		if o.IsBuyOrder {
			buys = append(buys, o)
		} else {
			sells = append(sells, o)
		}
	}
	return sells, buys, truncated, pages, nil
}

// bookStats summarizes one side of a regional order book so the
// item page can quote prices a lone joke order cannot poison:
// the median (typical) order and the band the bulk of orders sit
// in. Prices are per order row, each order counts once,
// whatever its volume.
type bookStats struct {
	Median float64 // typical order price
	Low90  float64 // 9 in 10 orders are at or above this
	High90 float64 // 9 in 10 orders are at or below this
}

// sortedBookStats computes bookStats over one side's orders, already
// sorted best first (sells ascending, buys descending), by index: no
// copy and no sort per view. The median is the trimmed typical around
// anchor (trimSorted); the band counts every order. ok is false for an
// empty side.
func sortedBookStats(orders []esi.MarketOrder, descending bool, anchor float64) (bookStats, bool) {
	n := len(orders)
	if n == 0 {
		return bookStats{}, false
	}
	// at is the i-th lowest price.
	at := func(i int) float64 {
		if descending {
			return orders[n-1-i].Price
		}
		return orders[i].Price
	}
	return bookStats{
		Median: trimSorted(n, func(i int) float64 { return orders[i].Price }, anchor).Median,
		Low90:  at(percentileIndexNR(n, 10)),
		High90: at(percentileIndexNR(n, 90)),
	}, true
}

// typicalBandFactor bounds the orders a typical counts: those within
// [anchor/5, anchor*5] (Nate, 2026-12-01).
const typicalBandFactor = 5

// The far flags a side is stored with (market_region_stats sell_far
// and buy_far, schema 204), as bits.
const (
	farNoneInBand  int16 = 1 // no order inside the band: the side keeps its own median
	farBestOutside int16 = 2 // the best order is outside the band (a bait bid, a far ask)
)

// sideTrim is one side's typical under the trimmed rule.
type sideTrim struct {
	Median        float64 // median of the kept orders; the plain median of all when none are kept
	Kept          int     // orders inside the band
	Anchor        float64 // the anchor used
	Far           bool    // no order inside the band: the side keeps its own figure, flagged
	BestFar       bool    // the best order is outside the band (bait bid, far ask)
	Low90, High90 float64 // the 9-in-10 band of the kept orders (of every order when none are kept)
}

// flags is the side's far flags as stored.
func (t sideTrim) flags() int16 {
	var f int16
	if t.Far {
		f |= farNoneInBand
	}
	if t.BestFar {
		f |= farBestOutside
	}
	return f
}

// trimSide takes one side's prices sorted best first (sells
// ascending, buys descending) and an anchor (<= 0: none); an empty
// side returns the zero value. It keeps the orders within
// [anchor/5, anchor*5]; with no anchor it anchors on the median of the
// half of the book nearest the spread (the first ceil(n/2)).
func trimSide(prices []float64, anchor float64) sideTrim {
	return trimSorted(len(prices), func(i int) float64 { return prices[i] }, anchor)
}

// trimSorted is trimSide over n prices read best first through at, so
// a held or stored side needs no copy. It is the one place the typical
// rule lives: every typical (the sweep's region and station rows, the
// item page) is its Median. Sorted best first, the kept orders are one
// run, found by binary search.
func trimSorted(n int, at func(int) float64, anchor float64) sideTrim {
	if n == 0 {
		return sideTrim{}
	}
	if anchor <= 0 {
		anchor = medianRun(at, 0, (n+1)/2)
	}
	lo, hi := anchor/typicalBandFactor, anchor*typicalBandFactor
	ascending := at(0) <= at(n-1)
	from := sort.Search(n, func(i int) bool {
		if ascending {
			return at(i) >= lo
		}
		return at(i) <= hi
	})
	to := sort.Search(n, func(i int) bool {
		if ascending {
			return at(i) > hi
		}
		return at(i) < lo
	})
	t := sideTrim{Anchor: anchor, BestFar: at(0) < lo || at(0) > hi}
	if to > from {
		t.Kept = to - from
	} else {
		t.Far = true
		from, to = 0, n
	}
	t.Median = medianRun(at, from, to)
	// rank r is the r-th lowest price of the run.
	rank := func(r int) float64 {
		if ascending {
			return at(from + r)
		}
		return at(to - 1 - r)
	}
	t.Low90, t.High90 = rank(percentileIndexNR(to-from, 10)), rank(percentileIndexNR(to-from, 90))
	return t
}

// medianRun is the median of the sorted prices at [from, to), to > from.
func medianRun(at func(int) float64, from, to int) float64 {
	m := to - from
	mid := from + m/2
	if m%2 == 1 {
		return at(mid)
	}
	return (at(mid-1) + at(mid)) / 2
}

// anchorFigures are the stored figures of one stats row an anchor is
// read from.
type anchorFigures struct {
	iskTraded7d, avgOrders7d, avgVol7d float64
	// value is the engine's estimated value at The Forge, the anchor
	// where the item has no traded one (bookAnchor); never an outside
	// fallback price. Only the fallback figures carry it.
	value float64
}

// figuresOfStat reads a stats row's anchor figures; nil reads as none.
func figuresOfStat(r *db.MarketRegionStat) anchorFigures {
	if r == nil {
		return anchorFigures{}
	}
	return anchorFigures{iskTraded7d: r.IskTraded7d, avgOrders7d: r.AvgOrders7d, avgVol7d: r.AvgVol7d}
}

// tradedAnchor is the 7-day traded average when the item passes the
// shared activity floors in the region (markethistory), else 0.
func (f anchorFigures) tradedAnchor(regionID int64) float64 {
	if f.iskTraded7d < float64(markethistory.DefaultMinISK(regionID)) || f.avgOrders7d < float64(markethistory.DefaultMinTrades) {
		return 0
	}
	return tradedAvg7d(f.iskTraded7d, f.avgVol7d)
}

// anchorSource names where a side's anchor came from.
type anchorSource int

const (
	anchorOwnBook anchorSource = iota // none: the side's own half nearest the spread
	anchorTraded                      // the region's 7-day traded average
	anchorValue                       // the engine's estimated value at The Forge
)

// bookAnchor picks one side's anchor, first available: the region's
// own 7-day traded average when the item passes the activity floors
// there; the pricing engine's estimated value at The Forge (fallback's
// value, never an outside fallback price); else 0, and trimSide
// anchors on the side's own orders. Both sides take the same anchor:
// the band around it is 5x wide each way. own is the region's row;
// fallback carries the value (ignored for the Universe region itself).
func bookAnchor(regionID int64, own, fallback anchorFigures) (float64, anchorSource) {
	if p := own.tradedAnchor(regionID); p > 0 {
		return p, anchorTraded
	}
	if regionID == marketUniverseRegion {
		return 0, anchorOwnBook
	}
	if fallback.value > 0 {
		return fallback.value, anchorValue
	}
	return 0, anchorOwnBook
}

// sideStats is the full order-book statistics set for one side of
// a book, the stat pack's per-side figures (schema 101). Every
// figure is per order row, like bookStats. Best is the near
// extreme (lowest sell, highest buy) and Far the other one; P5 is
// the five-percent edge on the best side (5 in 100 sells at or
// under it, 5 in 100 buys at or over it).
type sideStats struct {
	bookStats
	Avg, Best, Far, P5, StdDev float64
	Orders                     int64
	Trim                       sideTrim // the typical (Median) and its far flags
}

// summarizeSide computes the full statistics set over one side's
// raw order prices, its median trimmed around anchor (trimSorted).
// prices is sorted in place. The zero value is returned for an empty
// side.
func summarizeSide(prices []float64, buy bool, anchor float64) sideStats {
	n := len(prices)
	if n == 0 {
		return sideStats{}
	}
	sort.Float64s(prices)
	bestFirst := func(i int) float64 { return prices[i] }
	if buy {
		bestFirst = func(i int) float64 { return prices[n-1-i] }
	}
	trim := trimSorted(n, bestFirst, anchor)
	out := sideStats{
		bookStats: bookStats{Median: trim.Median, Low90: pricePercentileNR(prices, 10), High90: pricePercentileNR(prices, 90)},
		Orders:    int64(n),
		Trim:      trim,
	}
	var sum float64
	for _, p := range prices {
		sum += p
	}
	out.Avg = sum / float64(n)
	var sq float64
	for _, p := range prices {
		d := p - out.Avg
		sq += d * d
	}
	out.StdDev = math.Sqrt(sq / float64(n))
	if buy {
		out.Best, out.Far = prices[n-1], prices[0]
		out.P5 = pricePercentileNR(prices, 95)
	} else {
		out.Best, out.Far = prices[0], prices[n-1]
		out.P5 = pricePercentileNR(prices, 5)
	}
	return out
}

// percentileIndexNR returns the nearest-rank index for the p-th
// percentile of a non-empty ascending slice of length n.
func percentileIndexNR(n int, p float64) int {
	idx := int(math.Ceil(p/100*float64(n))) - 1
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

// pricePercentileNR returns the nearest-rank p-th percentile of
// ascending prices: the smallest price at least p% of orders are
// at or below, so a "9 in 10 orders" label is exactly true.
func pricePercentileNR(sorted []float64, p float64) float64 {
	return sorted[percentileIndexNR(len(sorted), p)]
}

// bookSideBand90 returns the Low90 and High90 price bounds for a
// non-empty price-ascending slice of bookOrder, using the exact same
// nearest-rank percentiles as summarizeSide.
func bookSideBand90(side []bookOrder) (low90, high90 float64) {
	return side[percentileIndexNR(len(side), 10)].Price, side[percentileIndexNR(len(side), 90)].Price
}

// medianBookPrice returns the median order price of a non-empty
// price-ascending slice of bookOrder.
func medianBookPrice(side []bookOrder) float64 {
	n := len(side)
	if n%2 == 1 {
		return side[n/2].Price
	}
	return (side[n/2-1].Price + side[n/2].Price) / 2
}

// filterPlayerOrders keeps orders whose duration does not exceed
// maxDays (player market orders cap at 90 days; CCP NPC-seeded orders
// carry 365-day durations). Returns the original slice when every
// order already qualifies.
func filterPlayerOrders(side []bookOrder, maxDays int32) []bookOrder {
	allPlayer := true
	for _, o := range side {
		if o.Duration > maxDays {
			allPlayer = false
			break
		}
	}
	if allPlayer {
		return side
	}
	out := make([]bookOrder, 0, len(side))
	for _, o := range side {
		if o.Duration <= maxDays {
			out = append(out, o)
		}
	}
	return out
}
