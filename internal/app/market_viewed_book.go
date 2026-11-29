package app

// The viewed-item read: a signed-in view of an item whose region's
// held book is past its ESI window reads that one item's book live,
// so a viewed item is as fresh as ESI's copy without its region
// sweeping sooner. The read draws on the same market-order bucket as
// the sweeps, so it is capped (viewedItemReadsPer distinct items per
// viewedItemReadWindow) and stops above the sweeps' token floor.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
)

const (
	// viewedItemReadsPer is how many distinct items may be read live
	// in one viewedItemReadWindow, across every viewer.
	viewedItemReadsPer   = 250
	viewedItemReadWindow = 5 * time.Minute
	// viewedItemPages is the longest book a viewed read takes; a
	// longer one serves the held book.
	viewedItemPages = 5
	// viewedItemFloor is the market-order tokens a viewed read leaves
	// alone: the outer reads' hub reserve and a margin for them.
	viewedItemFloor = outerSweepHubReserve + 1000
	// esiOrdersPerPage is how many orders ESI puts on a page.
	esiOrdersPerPage = 1000
)

// viewedBookReads counts the distinct items read live in the current
// viewedItemReadWindow.
type viewedBookReads struct {
	mu    sync.Mutex
	start time.Time
	keys  map[marketKey]bool
}

// take records a live read of key; false when the window already
// holds viewedItemReadsPer other items.
func (r *viewedBookReads) take(key marketKey, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keys == nil || now.Sub(r.start) >= viewedItemReadWindow {
		r.start, r.keys = now, make(map[marketKey]bool)
	}
	if r.keys[key] {
		return true
	}
	if len(r.keys) >= viewedItemReadsPer {
		return false
	}
	r.keys[key] = true
	return true
}

// viewedItemBook is the item's book read live for a signed-in view,
// or one read for another view since held was swept (app.books). ok
// is false when held should serve instead: its window has not passed,
// the region is made up, the item's book runs past viewedItemPages,
// the read cap or the token floor declined, or the read failed.
func (app *Application) viewedItemBook(ctx context.Context, held *hubBook, regionID, typeID int64, now time.Time) (sells, buys []esi.MarketOrder, ok bool) {
	if held == nil || held.expires.IsZero() || now.Before(held.expires) || isMadeUpMarketRegion(regionID) {
		return nil, nil, false
	}
	key := marketKey{RegionID: regionID, TypeID: typeID}
	if e, hit := app.books.get(key, now); hit && e.at.After(held.sweptAt) && !e.truncated {
		return append([]esi.MarketOrder(nil), e.sells...), append([]esi.MarketOrder(nil), e.buys...), true
	}
	if tb := held.types[typeID]; tb != nil && len(tb.sells)+len(tb.buys) > viewedItemPages*esiOrdersPerPage {
		return nil, nil, false
	}
	label := app.regionLogLabel(regionID)
	if headroom, known := app.esi.RouteHeadroom(http.MethodGet, fmt.Sprintf("/markets/%d/orders/", regionID), now); known && headroom < viewedItemFloor {
		logging.Infof("market: viewed item read of type %d in %s declined: %d tokens free, floor %d", typeID, label, headroom, viewedItemFloor)
		return nil, nil, false
	}
	if !app.viewedReads.take(key, now) {
		logging.Infof("market: viewed item read of type %d in %s declined: %d items read in the last %s", typeID, label, viewedItemReadsPer, shortDuration(viewedItemReadWindow))
		return nil, nil, false
	}
	sells, buys, _, pages, err := app.readTypeBook(ctx, regionID, typeID, viewedItemPages, true)
	if err != nil {
		if !errors.Is(err, errTypeBookLong) && ctx.Err() == nil {
			logging.Warnf("market: viewed item read of type %d in %s: %v", typeID, label, err)
		}
		return nil, nil, false
	}
	app.books.put(key, bookEntry{
		sells: append([]esi.MarketOrder(nil), sells...), buys: append([]esi.MarketOrder(nil), buys...),
		pages: pages, at: time.Now(),
	})
	return sells, buys, true
}
