package app

// The outer-region reader: every K-space region with a market that is
// not a trade hub sweeps on a slower gate, one region at a time, on a
// goroutine beside the hub pass. It never takes the hub pass's lock
// and never spends the rate budget the next hub pass needs, so a hub
// sweeps on its own rhythm whatever the outer reader is doing.

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

const (
	// outerRegionSweepGate is how stale an outer region's stored
	// stats may grow before it sweeps again.
	outerRegionSweepGate = 15 * time.Minute
	// outerRegionsCacheFor is how long the outer region list is
	// kept before it is read from the SDE again.
	outerRegionsCacheFor = 6 * time.Hour
	// outerSweepHubReserve is the market-order tokens an outer read
	// leaves alone for the hubs: a full hub pass is about 1,864.
	outerSweepHubReserve = 2000
	// outerSweepPages bounds one outer read's pages.
	outerSweepPages = 200
)

// marketOuterRegions lists the K-space regions outside the trade hubs,
// by id. The global market is not among them: it sweeps with the
// hubs.
func (app *Application) marketOuterRegions(ctx context.Context) []int64 {
	app.outerRegionsMu.Lock()
	defer app.outerRegionsMu.Unlock()
	if app.outerRegions != nil && time.Since(app.outerRegionsAt) < outerRegionsCacheFor {
		return app.outerRegions
	}
	rows, err := app.queries.ListMapRegions(ctx)
	if err != nil {
		logging.Warnf("worker: outer regions: %v", err)
		return app.outerRegions
	}
	var ids []int64
	for _, r := range rows {
		if !marketHubRegion(r.RegionID) {
			ids = append(ids, r.RegionID)
		}
	}
	// An empty list (the SDE has not loaded yet) is not kept: the
	// next call reads again.
	if len(ids) > 0 {
		app.outerRegions, app.outerRegionsAt = ids, time.Now()
	}
	return ids
}

// marketOuterRegion reports whether id is one of marketOuterRegions.
func (app *Application) marketOuterRegion(ctx context.Context, id int64) bool {
	_, found := slices.BinarySearch(app.marketOuterRegions(ctx), id)
	return found
}

// viewedRegionHold is how long a signed-in reader's view of an outer
// region keeps it on the hubs' gate.
const viewedRegionHold = time.Hour

// noteMarketRegionView records a signed-in reader's view of a region's
// market, so an outer region being read sweeps as often as a hub.
func (app *Application) noteMarketRegionView(regionID int64, now time.Time) {
	if storesHubExtras(regionID) {
		return
	}
	app.outerRegionsMu.Lock()
	defer app.outerRegionsMu.Unlock()
	if app.viewedRegions == nil {
		app.viewedRegions = make(map[int64]time.Time)
	}
	app.viewedRegions[regionID] = now
}

// regionGate is how stale a region's stored stats may grow before it
// sweeps again: regionSweepGate for the hubs, the global market and
// an outer region a signed-in reader viewed within viewedRegionHold,
// outerRegionSweepGate for every other region.
func (app *Application) regionGate(regionID int64, now time.Time) time.Duration {
	if storesHubExtras(regionID) {
		return regionSweepGate
	}
	app.outerRegionsMu.Lock()
	viewed, ok := app.viewedRegions[regionID]
	app.outerRegionsMu.Unlock()
	if ok && now.Sub(viewed) < viewedRegionHold {
		return regionSweepGate
	}
	return outerRegionSweepGate
}

// bookServeMaxAge is how old a held book may be and still serve: two
// of its region's gates and a margin. Past it (the sweeps stopped)
// the surfaces go back to asking ESI.
func bookServeMaxAge(gate time.Duration) time.Duration {
	return 2*gate + 5*time.Minute
}

// heldBookMaxAge is bookServeMaxAge for a region's own gate, before
// any viewed-region speed-up, so a book that served a moment ago
// keeps serving while a reader's view shortens the gate.
func heldBookMaxAge(regionID int64) time.Duration {
	if storesHubExtras(regionID) {
		return bookServeMaxAge(regionSweepGate)
	}
	return bookServeMaxAge(outerRegionSweepGate)
}

// regionSweepCurrent reports whether the region's last sweep stored
// cleanly within two of its own gates, so an item missing from its
// rows has no orders there rather than not being read yet.
func (app *Application) regionSweepCurrent(ctx context.Context, regionID int64, now time.Time) bool {
	state, err := app.queries.GetMarketFetchState(ctx, regionSweepKind(regionID))
	if err != nil || state.State != fetchStateOK {
		return false
	}
	gate := outerRegionSweepGate
	if storesHubExtras(regionID) {
		gate = regionSweepGate
	}
	return now.Sub(state.AttemptedAt) <= 2*gate
}

// runMarketLaneStep is one tick of the market lane: an outer read
// starts on its own goroutine when none is running, then the hub pass
// runs as before.
func (app *Application) runMarketLaneStep(ctx context.Context) {
	if app.outerSweepBusy.CompareAndSwap(false, true) {
		go func() {
			defer app.outerSweepBusy.Store(false)
			defer recoverWorkerPanic("outer region sweep")
			app.sweepOuterRegion(ctx)
		}()
	}
	app.sweepRegionStats(ctx, &fetchBudget{left: marketLanePagesPerPass})
}

// sweepOuterRegion reads the due outer regions one after another,
// stalest first, each at most once per call, with its own page
// allowance and error-limit flag, claiming rate tokens only past the
// hub reserve. It stops when none is due, when a read is held back by
// the rate budget or the error limit, or when ctx ends.
func (app *Application) sweepOuterRegion(ctx context.Context) {
	tried := make(map[int64]bool)
	for ctx.Err() == nil {
		if app.esi.HardLimitActive(time.Now()) || app.esi.ErrorBudgetLow() {
			return
		}
		regionID := app.nextOuterRegion(ctx, time.Now(), tried)
		if regionID == 0 {
			return
		}
		tried[regionID] = true
		var limitHit atomic.Bool
		claims := &sweepTokenClaims{claimed: outerSweepHubReserve}
		if out := app.sweepRegion(ctx, regionID, &fetchBudget{left: outerSweepPages}, &limitHit, claims); out.limited {
			return
		}
	}
}

// nextOuterRegion picks the outer region to read now: one never swept
// first, then the one whose last attempt is oldest, among those whose
// gate and window allow a start and that skip does not name. It
// returns 0 when none is due.
func (app *Application) nextOuterRegion(ctx context.Context, now time.Time, skip map[int64]bool) int64 {
	regions := app.marketOuterRegions(ctx)
	if len(regions) == 0 {
		return 0
	}
	kinds := make([]string, len(regions))
	for i, id := range regions {
		kinds[i] = regionSweepKind(id)
	}
	rows, err := app.queries.ListMarketFetchStatesByKinds(ctx, kinds)
	if err != nil {
		logging.Warnf("worker: outer regions: fetch states: %v", err)
		return 0
	}
	states := make(map[string]*db.MarketFetchState, len(rows))
	for i := range rows {
		states[rows[i].Kind] = &rows[i]
	}
	var pick int64
	var pickAt time.Time
	for _, id := range regions {
		if skip[id] || app.sweepBackedOff(id, now) {
			continue
		}
		st := states[regionSweepKind(id)]
		if !app.sweepResumable(id, now) && !app.sweepDueFrom(id, st, now) {
			continue
		}
		at := time.Time{}
		if st != nil {
			at = st.AttemptedAt
		}
		if pick == 0 || at.Before(pickAt) {
			pick, pickAt = id, at
		}
	}
	return pick
}

// outerRegionsReading is the freshness row for the outer regions: how
// many were swept within two of their gates, and the oldest sweep
// among them, from one bounded read of their fetch states.
func (app *Application) outerRegionsReading(ctx context.Context, now time.Time) freshReading {
	r := freshReading{name: "Market orders · other regions", cad: cadenceOuterMarketOrders}
	regions := app.marketOuterRegions(ctx)
	if len(regions) == 0 {
		return r
	}
	kinds := make([]string, len(regions))
	for i, id := range regions {
		kinds[i] = regionSweepKind(id)
	}
	rows, err := app.queries.StatsFetchStatesByKinds(ctx, kinds)
	if err != nil {
		logging.Errorf("freshness: outer region fetch states: %v", err)
		return r
	}
	at := make(map[string]time.Time, len(rows))
	for _, row := range rows {
		at[row.Kind] = row.AttemptedAt
	}
	current := 0
	for _, id := range regions {
		t, ok := at[regionSweepKind(id)]
		if !ok {
			continue
		}
		if now.Sub(t) <= 2*outerRegionSweepGate {
			current++
		}
		if !r.ok || t.Before(r.at) {
			r.at, r.ok = t, true
		}
	}
	r.never = !r.ok
	r.name = fmt.Sprintf("Market orders · other regions (%d of %d current)", current, len(regions))
	return r
}
