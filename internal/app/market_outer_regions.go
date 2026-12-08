package app

// The outer-region reader: every K-space region with a market that is
// not a trade hub sweeps on a slower gate, two regions at a time, on
// goroutines beside the hub pass. It never takes the hub pass's lock
// and never spends the rate budget the next hub pass needs, so a hub
// sweeps on its own rhythm whatever the outer reader is doing.

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"evesynapse/internal/app/module"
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
	// outerSweepWorkers is how many outer regions read at once.
	outerSweepWorkers = 2
	// outerRegionLateBy is how far past its gate an outer region's
	// last sweep may be before the freshness row counts it late.
	outerRegionLateBy = 2 * time.Minute
)

// nonMarketRegion reports whether id is a CCP-only or Jove region
// where players cannot trade, or a non-K-space region outside the
// global market.
func nonMarketRegion(id int64) bool {
	if id >= 11000000 && id != globalMarketRegion {
		return true
	}
	switch id {
	case 10000004, // UUA-F4 (Jove / Polaris / CCP)
		10000017, // J7HZ-F (Jove / CCP)
		10000019: // A821-A (Jove / CCP)
		return true
	}
	return false
}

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
		if !marketHubRegion(r.RegionID) && !nonMarketRegion(r.RegionID) {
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

// regionGate is how stale a region's stored stats may grow before it
// sweeps again: regionSweepGate for the hubs and the global market,
// outerRegionSweepGate for every other region. A reader's view never
// changes it: a viewed item reads its own book instead
// (viewedItemBook).
func regionGate(regionID int64) time.Duration {
	if storesHubExtras(regionID) {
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

// heldBookMaxAge is bookServeMaxAge for a region's own gate.
func heldBookMaxAge(regionID int64) time.Duration {
	return bookServeMaxAge(regionGate(regionID))
}

// regionSweepCurrent reports whether the region's last sweep stored
// cleanly within two of its own gates, so an item missing from its
// rows has no orders there rather than not being read yet.
func (app *Application) regionSweepCurrent(ctx context.Context, regionID int64, now time.Time) bool {
	state, err := app.queries.GetMarketFetchState(ctx, regionSweepKind(regionID))
	if err != nil || state.State != fetchStateOK {
		return false
	}
	return now.Sub(state.AttemptedAt) <= 2*regionGate(regionID)
}

// runMarketLaneStep is one tick of the market lane: the outer reads
// start on their own goroutines when none are running, then the hub pass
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
	// The made-up regions rebuild from the held books at most once a
	// hub gate, on their own goroutine.
	if now := time.Now(); now.Unix()-app.aggregateAt.Load() >= int64(regionSweepGate/time.Second) && app.aggregateBusy.CompareAndSwap(false, true) {
		app.aggregateAt.Store(now.Unix())
		go func() {
			defer app.aggregateBusy.Store(false)
			defer recoverWorkerPanic("market aggregate")
			app.refreshMarketAggregates(ctx)
		}()
	}
}

// sweepOuterRegion reads the due outer regions, outerSweepWorkers at
// a time, stalest first, each at most once per call, each with its
// own page allowance and error-limit flag. The workers share one
// token claim that starts at the hub reserve, so together they never
// spend what the hubs need. It stops when none is due, when a read is
// held back by the rate budget or the error limit, or when ctx ends.
func (app *Application) sweepOuterRegion(ctx context.Context) {
	var (
		mu      sync.Mutex
		tried   = make(map[int64]bool)
		stopped atomic.Bool
		claims  = &sweepTokenClaims{claimed: outerSweepHubReserve}
		wg      sync.WaitGroup
	)
	next := func() int64 {
		mu.Lock()
		defer mu.Unlock()
		if stopped.Load() {
			return 0
		}
		id := app.nextOuterRegion(ctx, time.Now(), tried)
		if id != 0 {
			tried[id] = true // also keeps the other worker off it
		}
		return id
	}
	for range outerSweepWorkers {
		wg.Go(func() {
			defer recoverWorkerPanic("outer region sweep worker")
			for ctx.Err() == nil && !stopped.Load() {
				if app.esi.HardLimitActive(time.Now()) || app.esi.ErrorBudgetLow() {
					stopped.Store(true)
					return
				}
				regionID := next()
				if regionID == 0 {
					return
				}
				var limitHit atomic.Bool
				if out := app.sweepRegion(ctx, regionID, &fetchBudget{left: outerSweepPages}, &limitHit, claims); out.limited {
					stopped.Store(true)
					return
				}
			}
		})
	}
	wg.Wait()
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
// many succeeded within two of their gates, how many are late (last
// successful sweep more than outerRegionLateBy past their gate), and
// both ends (newest and oldest successful sweep), from one bounded read
// of market_region_sweeps.
func (app *Application) outerRegionsReading(ctx context.Context, now time.Time) freshReading {
	r := freshReading{name: "Market orders · other regions", cad: cadenceOuterMarketOrders}
	regions := app.marketOuterRegions(ctx)
	if len(regions) == 0 {
		return r
	}
	rows, err := app.queries.StatsRegionSweepsByRegions(ctx, regions)
	if err != nil {
		logging.Errorf("freshness: outer region sweeps: %v", err)
		return r
	}
	swept := make(map[int64]time.Time, len(rows))
	for _, row := range rows {
		swept[row.RegionID] = row.SweptAt
	}
	current, late := 0, 0
	for _, id := range regions {
		t, ok := swept[id]
		if !ok {
			continue
		}
		if now.Sub(t) <= 2*outerRegionSweepGate {
			current++
		}
		if now.Sub(t) > outerRegionSweepGate+outerRegionLateBy {
			late++
		}
		if !r.ok || t.Before(r.at) {
			r.at = t
		}
		if !r.ok || t.After(r.newest) {
			r.newest = t
		}
		r.ok = true
	}
	r.never = !r.ok
	r.detailPrefix = fmt.Sprintf("%d of %d current, %d late", current, len(regions), late)
	switch {
	case r.never || current == 0 || current*2 < len(regions):
		r.stateOverride = "bad"
	case current < len(regions) || late > 0:
		r.stateOverride = "warn"
	default:
		r.stateOverride = "ok"
	}
	return r
}

// hubPickTags are the words that find each trade hub in a region
// picker besides its region's name: its trade system.
var hubPickTags = map[int64]string{
	10000002: "Jita",
	10000043: "Amarr",
	10000032: "Dodixie",
	10000030: "Rens",
	10000042: "Hek",
}

// marketAllRegions lists every region the market sweeps for items:
// the trade hubs, then the outer regions. The global market is not
// among them; it carries only its own items.
func (app *Application) marketAllRegions(ctx context.Context) []int64 {
	return append(marketHubRegionIDs(), app.marketOuterRegions(ctx)...)
}

// regionPicks builds a region picker's options for ids: Universe and
// Trade hubs when given, then the hubs in the given order, then every
// other region by name. current is active; href, when given, is each
// option's address (link mode).
func (app *Application) regionPicks(ctx context.Context, ids []int64, current int64, href func(regionID int64) string) []module.RegionPick {
	var combined, hubs, others []module.RegionPick
	for _, id := range ids {
		name, ok := app.marketRegionName(ctx, id)
		if !ok {
			continue
		}
		p := module.RegionPick{ID: id, Name: name, Active: id == current}
		if href != nil {
			p.Href = href(id)
		}
		switch id {
		case marketUniverseRegion:
			p.Note, p.Tags = "All regions combined", "all every combined"
			combined = append(combined, p)
			continue
		case marketHubsRegion:
			p.Note, p.Tags = "The five hub stations combined", "hub hubs combined"
			combined = append(combined, p)
			continue
		}
		if system, hub := hubPickTags[id]; hub {
			p.Note, p.Tags = "Trade hub, "+system, "hub "+system
			hubs = append(hubs, p)
			continue
		}
		if n, known := app.regionTypeCount(id); known && n == 0 {
			p.Note = "No public orders"
		}
		others = append(others, p)
	}
	sort.SliceStable(others, func(i, j int) bool { return others[i].Name < others[j].Name })
	return append(append(combined, hubs...), others...)
}

// noteRegionTypeCount records how many items a region's last sweep
// found orders for, so a picker can say a region has none without
// counting rows at render.
func (app *Application) noteRegionTypeCount(regionID int64, n int) {
	app.outerRegionsMu.Lock()
	defer app.outerRegionsMu.Unlock()
	if app.regionTypeCounts == nil {
		app.regionTypeCounts = make(map[int64]int)
	}
	app.regionTypeCounts[regionID] = n
}

// regionTypeCount is noteRegionTypeCount's figure; known is false
// before the region's first sweep since start.
func (app *Application) regionTypeCount(regionID int64) (n int, known bool) {
	app.outerRegionsMu.Lock()
	defer app.outerRegionsMu.Unlock()
	n, known = app.regionTypeCounts[regionID]
	return n, known
}

// namedRegionPicker is a field-mode region picker over a page's own
// region list, ids with their names in the page's order, for a filter
// form outside the market: anywhere (the page's "no region" wording)
// comes first, and a pick submits the form under field.
func namedRegionPicker(field, anywhere string, current int64, ids []int64, names []string) module.RegionPicker {
	p := module.RegionPicker{Field: field, Value: current, Label: "Region", Submit: true}
	p.Picks = append(p.Picks, module.RegionPick{Name: anywhere, Tags: "any all anywhere", Active: current == 0})
	for i, id := range ids {
		p.Picks = append(p.Picks, module.RegionPick{ID: id, Name: names[i], Active: id == current})
	}
	return p
}

// killOptRegionPicker is namedRegionPicker over a killboard page's
// region options (the selected one is current).
func killOptRegionPicker(opts []killOpt, anywhere string) module.RegionPicker {
	var current int64
	ids := make([]int64, 0, len(opts))
	names := make([]string, 0, len(opts))
	for _, o := range opts {
		id, err := strconv.ParseInt(o.Value, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		ids, names = append(ids, id), append(names, o.Label)
		if o.Selected {
			current = id
		}
	}
	return namedRegionPicker("region", anywhere, current, ids, names)
}
