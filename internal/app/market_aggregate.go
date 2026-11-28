package app

// The market's two made-up regions: Universe, every swept region's
// orders taken together, and Trade hubs, the orders at the five hub
// stations. Each is built from the held books (market_hub_book.go)
// as one merged book and stored through storeRegionBook like a real
// region, so its figures are the same statistics over the union of
// the orders, its top orders keep their stations, and its daily rows
// and history build up beside the real regions'. Their ids never
// reach ESI. Low-RAM mode holds no books, so it has neither.

import (
	"context"
	"errors"
	"time"

	"evesynapse/internal/logging"
)

const (
	// marketUniverseRegion is Universe: every swept region's orders.
	marketUniverseRegion = int64(19900001)
	// marketHubsRegion is Trade hubs: the orders at the hub stations.
	marketHubsRegion = int64(19900002)
)

// isMadeUpMarketRegion reports one of the market's made-up regions.
func isMadeUpMarketRegion(id int64) bool {
	return id == marketUniverseRegion || id == marketHubsRegion
}

// errMadeUpRegion refuses an ESI read for a made-up region: ESI knows
// neither id, and asking would only spend its error limit.
var errMadeUpRegion = errors.New("a made-up market region has no ESI market")

// aggregateName names a made-up region; false for any other id.
func aggregateName(id int64) (string, bool) {
	switch id {
	case marketUniverseRegion:
		return "Universe", true
	case marketHubsRegion:
		return "Trade hubs", true
	}
	return "", false
}

// marketCombinedRegions lists the made-up regions this instance
// builds: Universe and Trade hubs, or none in low-RAM mode.
func (app *Application) marketCombinedRegions() []int64 {
	if app.cfg.lowRAMMode {
		return nil
	}
	return []int64{marketUniverseRegion, marketHubsRegion}
}

// aggregateCoverage is how many of a made-up region's member regions
// its last build used, of how many it has, and when.
type aggregateCoverage struct {
	Used, Total int
	At          time.Time
}

// aggregateBook merges books into one: per item, the union of every
// book's orders, each side sorted as a swept book is, or only the
// orders at each region's hub station when hubStationsOnly. An item
// only one book carries shares that book's orders rather than copy
// them; the books are never changed.
func aggregateBook(books map[int64]*hubBook, hubStationsOnly bool) *hubBook {
	out := &hubBook{types: make(map[int64]*typeBook)}
	owned := make(map[int64]bool)
	for regionID, b := range books {
		station := marketHubStations[regionID]
		for typeID, tb := range b.types {
			sells, buys := tb.sells, tb.buys
			if hubStationsOnly {
				sells, buys = ordersAt(sells, station), ordersAt(buys, station)
				if len(sells) == 0 && len(buys) == 0 {
					continue
				}
			}
			out.orders += len(sells) + len(buys)
			cur := out.types[typeID]
			if cur == nil {
				out.types[typeID] = &typeBook{sells: sells, buys: buys}
				owned[typeID] = hubStationsOnly
				continue
			}
			if !owned[typeID] {
				cur.sells = append([]bookOrder(nil), cur.sells...)
				cur.buys = append([]bookOrder(nil), cur.buys...)
				owned[typeID] = true
			}
			cur.sells = append(cur.sells, sells...)
			cur.buys = append(cur.buys, buys...)
		}
	}
	for typeID, mine := range owned {
		if mine {
			sortBookSide(out.types[typeID].sells)
			sortBookSide(out.types[typeID].buys)
		}
	}
	return out
}

// ordersAt is a side's orders at one station, in a new slice.
func ordersAt(side []bookOrder, locationID int64) []bookOrder {
	var out []bookOrder
	for _, o := range side {
		if o.LocationID == locationID {
			out = append(out, o)
		}
	}
	return out
}

// refreshMarketAggregates builds and stores both made-up regions from
// the held books current within their own age limits: Universe from
// every real region's, Trade hubs from the five hubs'. It writes the
// items that changed since the last build (all of them on the first
// build and the first of each UTC day) and records each one's
// coverage.
func (app *Application) refreshMarketAggregates(ctx context.Context) {
	if app.cfg.lowRAMMode {
		return
	}
	now := time.Now()
	all := map[int64]*hubBook{}
	hubs := map[int64]*hubBook{}
	app.hubBooksMu.RLock()
	for id, b := range app.hubBooks {
		if b == nil || isMadeUpMarketRegion(id) || now.Sub(b.sweptAt) > heldBookMaxAge(id) {
			continue
		}
		all[id] = b
		if marketHubRegion(id) {
			hubs[id] = b
		}
	}
	app.hubBooksMu.RUnlock()

	builds := []struct {
		id      int64
		books   map[int64]*hubBook
		total   int
		hubOnly bool
	}{
		{marketUniverseRegion, all, len(app.marketAllRegions(ctx)) + 1, false},
		{marketHubsRegion, hubs, len(marketRegions), true},
	}
	for _, ag := range builds {
		if len(ag.books) == 0 || ctx.Err() != nil {
			continue
		}
		merged := aggregateBook(ag.books, ag.hubOnly)
		app.aggregateMu.Lock()
		res, err := app.storeRegionBook(ctx, ag.id, merged, app.heldHubBook(ag.id))
		app.aggregateMu.Unlock()
		if err != nil {
			logging.Errorf("worker: market aggregate %s: %v", app.regionLogLabel(ag.id), err)
			continue
		}
		app.holdHubBook(ag.id, merged)
		app.outerRegionsMu.Lock()
		if app.aggregateCoverage == nil {
			app.aggregateCoverage = make(map[int64]aggregateCoverage)
		}
		app.aggregateCoverage[ag.id] = aggregateCoverage{Used: len(ag.books), Total: ag.total, At: now}
		app.outerRegionsMu.Unlock()
		logging.Infof("worker: market aggregate %s: %d of %d regions, %d of %d types written, %d orders",
			app.regionLogLabel(ag.id), len(ag.books), ag.total, res.written, len(merged.types), merged.orders)
		app.afterRegionStore(ctx, ag.id, res)
	}
}

// marketAggregateCoverage is a made-up region's last build's coverage.
func (app *Application) marketAggregateCoverage(id int64) (aggregateCoverage, bool) {
	app.outerRegionsMu.Lock()
	defer app.outerRegionsMu.Unlock()
	c, ok := app.aggregateCoverage[id]
	return c, ok
}
