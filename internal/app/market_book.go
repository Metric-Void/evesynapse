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

	"evesynapse/internal/esi"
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
// sorted by price (ascending, or descending for a buy side read best
// first), by index: no copy and no sort per view. ok is false for an
// empty side. It gives the same figures as summarizePrices.
func sortedBookStats(orders []esi.MarketOrder, descending bool) (bookStats, bool) {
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
	median := at(n / 2)
	if n%2 == 0 {
		median = (at(n/2-1) + at(n/2)) / 2
	}
	return bookStats{
		Median: median,
		Low90:  at(percentileIndexNR(n, 10)),
		High90: at(percentileIndexNR(n, 90)),
	}, true
}

// summarizePrices is the unsorted form of sortedBookStats: the same
// median / 9-in-10 math over one side's raw order prices, for
// callers that stream a book page by page and never hold whole
// orders (the region sweep, market_region_stats.go). prices is
// sorted in place.
func summarizePrices(prices []float64) bookStats {
	sort.Float64s(prices)
	return bookStats{
		Median: medianPrice(prices),
		Low90:  pricePercentileNR(prices, 10),
		High90: pricePercentileNR(prices, 90),
	}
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
}

// summarizeSide computes the full statistics set over one side's
// raw order prices. prices is sorted in place. The zero value is
// returned for an empty side.
func summarizeSide(prices []float64, buy bool) sideStats {
	n := len(prices)
	if n == 0 {
		return sideStats{}
	}
	out := sideStats{bookStats: summarizePrices(prices), Orders: int64(n)}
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

// medianPrice is the middle of ascending prices, averaging the
// two middle values on an even count.
func medianPrice(sorted []float64) float64 {
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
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
// nearest-rank percentiles as summarizePrices.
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
