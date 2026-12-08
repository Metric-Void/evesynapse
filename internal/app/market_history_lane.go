package app

// The history lane: on a goroutine of its own beside the market lane,
// it keeps the daily price history of every (region, item) the sweeps
// hold a stats row for current, so a page never waits for a history
// fetch. Each minute it first serves the pairs people are waiting on
// (page wants, watchlists, open orders, the liquid core: the pass the
// one-minute cycle used to run), then, until every pair has been read
// since ESI last published a day, walks the rest: hubs first, up to
// historyLaneWindow reads at a time. It stops for ESI's error limit
// and resumes on the next tick.

import (
	"context"
	"net/http"
	"sort"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

const (
	// historyLaneTick is how often the history lane runs a pass.
	historyLaneTick = time.Minute
	// historyLaneWindow is the maximum number of history reads the
	// lane's walk runs concurrently when ESI answers unthrottled.
	historyLaneWindow = 64
	// historyLaneStartWindow is the initial concurrency a walk opens
	// with before AIMD ramps up, avoiding a 64-connection cold burst
	// straight into post-downtime origin throttling.
	historyLaneStartWindow = 16
	// historyLaneMinWindow is the floor AIMD concurrency drops to when
	// ESI rate-limits or times out history reads.
	historyLaneMinWindow = 4
	// historyWalkPassBudget bounds one walkHistoryPairs pass so the
	// history lane yields periodically to warmMarketHistory, aggregate
	// history refreshes, ranked movers, and daily snapshots.
	historyWalkPassBudget = 10 * time.Minute
	// historyMaxFailedBatches is how many consecutive all-failed
	// batches (e.g. HTTP timeouts) abort the pass so the lane stops
	// hammering ESI and holding histFetchMu.
	historyMaxFailedBatches = 3
	// historyLaneInitPace and historyLaneMaxPace bound the per-request
	// pacing delay engaged when ESI returns 429 without bucket headers.
	historyLaneInitPace = 200 * time.Millisecond
	historyLaneMaxPace  = time.Second
	// historyPairRateRetries caps per-pair retries after 429 within a
	// single walk so a persistently rejected pair cannot loop forever.
	historyPairRateRetries = 3
	// historyWalkFlushEvery flushes touched regions mid-walk so Market
	// Trends and hub confirmations update progressively while a full
	// post-downtime refresh runs steadily to completion.
	historyWalkFlushEvery = 2000
	// historyRouteSample is the normalized path used to query the
	// market-history route's rate-limit bucket and Retry-After hold.
	historyRouteSample = "/markets/0/history/"
	// historyPoolConns caps the history client's connections: the
	// walk's window, plus room for the waited-on pass and the urgent
	// drain reading beside it.
	historyPoolConns = historyLaneWindow + 8
	// historyLaneStateChunk is how many fetch states one read asks for.
	historyLaneStateChunk = 5000
	// historyDeadRetry is how long the walk leaves a pair ESI refused
	// for a reason other than the type itself before asking again:
	// each refusal spends ESI's error limit. A refused type is marked
	// for every region instead (markHistoryUntradable), and types
	// that are unpublished or off the market are never asked.
	historyDeadRetry = 7 * 24 * time.Hour
)

// runHistoryLane runs history passes until ctx ends; a pass that
// panics is recovered and the next tick runs again.
func (app *Application) runHistoryLane(ctx context.Context) {
	if app.histMem != nil {
		defer app.histMem.markDone()
	}
	// Load resident Layer 2 anchors and Layer 3 prices (no-op in LOW_RAM_MODE).
	app.loadPricingStores(ctx)
	// Reconcile thin/buy-only market rows against stored contract estimates
	// (e.g. Titans, Supercarriers, AT ships) on boot in both RAM and LOW_RAM modes.
	runGuarded("pricing contract handoff", func() { app.syncTrueValueItemPrices(ctx) })
	runGuarded("pricing outside fallback seed", func() { app.maybeSeedOutsideFallbackPrices(ctx, time.Now()) })
	// The estimated value's daily close on the daily rows stored before
	// schema 215, once; each region's value moves rewrite waits for it.
	runGuarded("value daily backfill", func() { app.maybeBackfillDailyValues(ctx, time.Now()) })
	// Stored history into memory first; pages read the table until it
	// is in. A failed load leaves the per-read SQL path in use.
	if err := app.loadHistoryMem(ctx); err != nil {
		logging.Errorf("history lane: load history into memory: %v", err)
		app.histMem.giveUp()
	} else if app.histMem != nil {
		go app.runHistoryWriter(ctx)
	}
	// One-time background seed of Layer 2 anchors and cold-start daily backfill.
	runGuarded("pricing seed", func() { app.maybeSeedAnchorsAndBackfillDaily(ctx, time.Now()) })
	tick := time.NewTicker(historyLaneTick)
	defer tick.Stop()
	for {
		runGuarded("pricing daily snapshot", func() { app.maybeSnapshotItemPricesDaily(ctx, time.Now()) })
		runGuarded("asset values rebuild", func() { app.maybeRebuildAssetValues(ctx) })
		if !app.esi.HardLimitActive(time.Now()) && !app.esi.ErrorBudgetLow() {
			runGuarded("history lane", func() { app.historyLanePass(ctx, time.Now()) })
		}
		// The ranked movers history ingest left out of date: one place,
		// at most once per region per moversRebuildGap.
		runGuarded("ranked movers", func() { app.rebuildDirtyMovers(ctx, time.Now()) })
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// historyLanePass is one pass: the waited-on pairs, then, unless every
// pair is already current for ESI's latest day, the walk of every pair.
func (app *Application) historyLanePass(ctx context.Context, now time.Time) {
	app.pruneMarketHistory(ctx, now)
	if _, limited := app.warmMarketHistory(ctx, &fetchBudget{left: maxHistoryFetchesPerCycle}); limited {
		// Only a hard application error limit (420 / ErrorBudgetLow)
		// aborts the pass; a per-route rate limit lets walkHistoryPairs
		// pace smoothly past the hold and finish the day's refresh.
		if app.esi.HardLimitActive(time.Now()) || app.esi.ErrorBudgetLow() {
			return
		}
	}
	// Paused warming (admin_switches.go) skips the walk of every pair;
	// the pairs visitors wait on above still fetch.
	if app.warmingPaused() {
		return
	}
	published := module.HistoryPublishedAt(now)
	app.historyLaneMu.Lock()
	done := app.historyLaneDone.Equal(published)
	app.historyLaneMu.Unlock()
	if done {
		return
	}
	// The made-up regions' first full year builds from the stored
	// history before the walk, so it never waits hours behind it.
	app.refreshAggregateHistory(ctx, nil, now)
	complete, types := app.walkHistoryPairs(ctx, now)
	app.refreshAggregateHistory(ctx, types, now)
	if complete {
		app.historyLaneMu.Lock()
		app.historyLaneDone = published
		app.historyLaneMu.Unlock()
	}
}

// walkHistoryPairs reads the history of every stats pair, and of
// every pair historyHeldPairs lists, not read since ESI's latest day, historyLaneWindow at a time, and refreshes
// each touched region once at the end. It reports whether it reached
// the end with every pair current (false when ESI's limits, a failed
// read or a shutdown cut it short), and the items whose history
// landed.
func (app *Application) walkHistoryPairs(ctx context.Context, now time.Time) (complete bool, types []int64) {
	statPairs, err := app.queries.ListMarketRegionStatPairs(ctx, marketHubRegionIDs())
	if err != nil {
		logging.Errorf("worker: history lane: list pairs: %v", err)
		return false, nil
	}
	seenPair := make(map[marketKey]bool, len(statPairs))
	pairs := make([]marketKey, 0, len(statPairs))
	addPair := func(k marketKey) {
		if seenPair[k] {
			return
		}
		seenPair[k] = true
		pairs = append(pairs, k)
	}
	for _, p := range statPairs {
		addPair(marketKey{RegionID: p.RegionID, TypeID: p.TypeID})
	}
	for _, k := range app.historyHeldPairs(ctx, now, pairs) {
		addPair(k)
	}
	if candidates, _, err := app.collectHistoryCandidates(ctx); err != nil {
		logging.Errorf("worker: history lane: collect candidates: %v", err)
	} else {
		for _, k := range candidates {
			addPair(k)
		}
	}
	// Prioritize hubs first, then highest recent daily trade worth
	// (DailyVolume14d * HMid) so high-traffic items and Market Trends refresh
	// first after daily ESI rollover.
	hubs := map[int64]bool{}
	for _, id := range marketHubRegionIDs() {
		hubs[id] = true
	}
	sort.Slice(pairs, func(i, j int) bool {
		a, b := pairs[i], pairs[j]
		if hubs[a.RegionID] != hubs[b.RegionID] {
			return hubs[a.RegionID]
		}
		if a.RegionID != b.RegionID {
			return a.RegionID < b.RegionID
		}
		if app.anchorStore != nil {
			aa, oka := app.anchorStore.get(a.RegionID, a.TypeID)
			ab, okb := app.anchorStore.get(b.RegionID, b.TypeID)
			wa, wb := aa.DailyVolume14d*aa.HMid, ab.DailyVolume14d*ab.HMid
			if oka && okb && wa != wb {
				return wa > wb
			}
			if oka != okb {
				return oka
			}
		}
		return a.TypeID < b.TypeID
	})
	fetchable := app.historyFetchableTypes(ctx)
	touched := map[int64]bool{}
	landedTypes := map[int64]bool{}
	missed := false
	defer func() {
		app.refreshHistoryRegions(ctx, touched)
		for t := range landedTypes {
			types = append(types, t)
		}
	}()
	// Adaptive AIMD window and smooth pacing carried across chunks:
	// when ESI has headroom, run up to historyLaneWindow concurrently;
	// when a bucket nears its reserve or ESI returns 429 after
	// downtime, shrink the batch, wait out the refill/Retry-After,
	// retry the limited pairs, and stream steadily to completion
	// instead of aborting.
	win := historyLaneStartWindow
	var pacePerReq time.Duration
	cleanStreak := 0
	failedBatches := 0
	landedSinceFlush := 0
	passDeadline := time.Now().Add(historyWalkPassBudget)
	sleepCtx := func(d time.Duration) bool {
		if d <= 0 {
			return true
		}
		if time.Now().Add(d).After(passDeadline) {
			return false
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	for start := 0; start < len(pairs); start += historyLaneStateChunk {
		if time.Now().After(passDeadline) {
			return false, nil
		}
		end := min(start+historyLaneStateChunk, len(pairs))
		var due []marketKey
		kinds := make([]string, 0, end-start)
		keys := make([]marketKey, 0, end-start)
		for _, k := range pairs[start:end] {
			// Both pair lists hold only real regions, so no made-up
			// region id reaches ESI.
			if fetchable != nil && !fetchable[k.TypeID] {
				continue
			}
			keys = append(keys, k)
			kinds = append(kinds, marketFetchKind("history", k))
		}
		states, ok := app.marketFetchStates(ctx, kinds)
		if !ok {
			return false, nil
		}
		for i, k := range keys {
			st, seen := states[kinds[i]]
			if seen && historyStateDeadHeld(st, now) {
				continue
			}
			if app.historyUnwritten(k) {
				continue // read: it landed in memory, not yet in the table
			}
			if !seen || historyFetchStateDue(st, now) {
				due = append(due, k)
			}
		}
		retries := map[marketKey]int{}
		var retryQueue []marketKey
		nextIdx := 0
		for nextIdx < len(due) || len(retryQueue) > 0 {
			if ctx.Err() != nil || time.Now().After(passDeadline) || app.esi.HardLimitActive(time.Now()) || app.esi.ErrorBudgetLow() {
				return false, nil
			}
			var batchCap int
			for {
				batchCap = app.esi.RouteBurstCap(http.MethodGet, historyRouteSample, win, time.Now())
				if batchCap < 1 {
					batchCap = 1
				}
				wait := app.esi.RoutePaceWait(http.MethodGet, historyRouteSample, batchCap*2, time.Now())
				if wait <= 0 {
					break
				}
				if !sleepCtx(wait) {
					return false, nil
				}
				if app.esi.HardLimitActive(time.Now()) || app.esi.ErrorBudgetLow() {
					return false, nil
				}
			}
			var rawBatch []marketKey
			if len(retryQueue) > 0 {
				take := min(batchCap, len(retryQueue))
				rawBatch = append(rawBatch, retryQueue[:take]...)
				retryQueue = retryQueue[take:]
			}
			if rem := batchCap - len(rawBatch); rem > 0 && nextIdx < len(due) {
				take := min(rem, len(due)-nextIdx)
				rawBatch = append(rawBatch, due[nextIdx:nextIdx+take]...)
				nextIdx += take
			}
			window := app.stillFetchable(ctx, rawBatch)
			if len(window) == 0 {
				continue
			}
			batchStart := time.Now()
			app.histFetchMu.Lock()
			landed, rateLimited, hardLimited := app.fetchHistoryWindowDetailed(ctx, window)
			app.histFetchMu.Unlock()
			for _, k := range landed {
				touched[k.RegionID] = true
				landedTypes[k.TypeID] = true
			}
			landedSinceFlush += len(landed)
			if landedSinceFlush >= historyWalkFlushEvery {
				app.refreshHistoryRegions(ctx, touched)
				clear(touched)
				landedSinceFlush = 0
			}
			if hardLimited {
				return false, nil
			}
			if len(rateLimited) > 0 {
				cleanStreak = 0
				failedBatches = 0
				if win > historyLaneMinWindow {
					win = max(historyLaneMinWindow, win/2)
				}
				for _, k := range rateLimited {
					if retries[k] < historyPairRateRetries {
						retries[k]++
						retryQueue = append(retryQueue, k)
					} else {
						missed = true
					}
				}
				wait := app.esi.RoutePaceWait(http.MethodGet, historyRouteSample, win*2, time.Now())
				if _, known := app.esi.RouteHeadroom(http.MethodGet, historyRouteSample, time.Now()); !known {
					// Route sends no X-Ratelimit-* headers: engage smooth
					// per-request pacing even when a 429 Retry-After hold is
					// active, so subsequent batches stay under the origin cap
					// instead of bursting into another 429.
					if pacePerReq == 0 {
						pacePerReq = historyLaneInitPace
					} else {
						pacePerReq = min(historyLaneMaxPace, pacePerReq*2)
					}
					if paceWait := time.Duration(win) * pacePerReq; paceWait > wait {
						wait = paceWait
					}
				}
				if !sleepCtx(wait) {
					return false, nil
				}
				continue
			}
			if len(landed) < len(window) {
				missed = true
				cleanStreak = 0
				if len(landed) == 0 {
					failedBatches++
					if win > historyLaneMinWindow {
						win = max(historyLaneMinWindow, win/2)
					}
					if pacePerReq == 0 {
						pacePerReq = historyLaneInitPace
					} else {
						pacePerReq = min(historyLaneMaxPace, pacePerReq*2)
					}
					if failedBatches >= historyMaxFailedBatches {
						return false, nil
					}
					if !sleepCtx(time.Duration(win) * pacePerReq) {
						return false, nil
					}
					continue
				}
				failedBatches = 0
				if len(landed)*2 < len(window) && win > historyLaneMinWindow {
					win = max(historyLaneMinWindow, win/2)
				}
			} else {
				failedBatches = 0
				cleanStreak++
				if cleanStreak >= 5 {
					cleanStreak = 0
					if win < historyLaneWindow {
						win = min(historyLaneWindow, win+2)
					}
					if pacePerReq > 0 {
						pacePerReq /= 2
						if pacePerReq < 25*time.Millisecond {
							pacePerReq = 0
						}
					}
				}
			}
			if pacePerReq > 0 {
				target := time.Duration(len(window)) * pacePerReq
				if rem := target - time.Since(batchStart); rem > 0 {
					if !sleepCtx(rem) {
						return false, nil
					}
				}
			}
		}
	}
	return !missed, nil
}

// historyHeldDays is how far back a traded day keeps a pair with no
// stats row in the history walk.
const historyHeldDays = 30

// historyHeldPairs lists the real-region pairs with a traded day in
// the last historyHeldDays and no stats row: items with no open
// orders, whose history no sweep would otherwise keep current. It is
// built once per ESI publish day, from the history held in memory or,
// without it, one scan of the table. statPairs is the walk's stats
// pair list.
func (app *Application) historyHeldPairs(ctx context.Context, now time.Time, statPairs []marketKey) []marketKey {
	published := module.HistoryPublishedAt(now)
	app.historyLaneMu.Lock()
	if app.historyHeldDay.Equal(published) {
		held := app.historyHeld
		app.historyLaneMu.Unlock()
		return held
	}
	app.historyLaneMu.Unlock()

	var held []marketKey
	if app.historyMemOn() {
		stats := make(map[marketKey]bool, len(statPairs))
		for _, k := range statPairs {
			stats[k] = true
		}
		cutoff := histToday(now) - historyHeldDays
		app.histMem.mu.RLock()
		for k, days := range app.histMem.series {
			// K-space and the global market: the regions ESI has a
			// market for.
			if stats[k] || (k.RegionID >= 11000000 && k.RegionID != globalMarketRegion) {
				continue
			}
			for _, d := range daysFrom(days, cutoff) {
				if d.volume > 0 {
					held = append(held, k)
					break
				}
			}
		}
		app.histMem.mu.RUnlock()
	} else {
		since := now.UTC().AddDate(0, 0, -historyHeldDays).Format(time.DateOnly)
		rows, err := app.queries.ListMarketHistoryPairsWithoutStats(ctx, since)
		if err != nil {
			// Kept empty for the day: the scan is too heavy to retry
			// every pass.
			logging.Errorf("worker: history lane: list held pairs: %v", err)
		}
		for _, r := range rows {
			held = append(held, marketKey{RegionID: r.RegionID, TypeID: r.TypeID})
		}
	}
	app.historyLaneMu.Lock()
	app.historyHeldDay, app.historyHeld = published, held
	app.historyLaneMu.Unlock()
	if len(held) > 0 {
		logging.Infof("worker: history lane: %d pairs with recent trades and no open orders join the walk", len(held))
	}
	return held
}

// stillFetchable drops the pairs whose type ESI refused since the walk
// began (markHistoryUntradable takes it out of the cached set), so a
// refused type is not asked about again in the next region.
func (app *Application) stillFetchable(ctx context.Context, keys []marketKey) []marketKey {
	set := app.historyFetchableTypes(ctx)
	if set == nil {
		return keys
	}
	out := keys[:0:0]
	for _, k := range keys {
		if set[k.TypeID] {
			out = append(out, k)
		}
	}
	return out
}

// refreshHistoryRegions runs the per-region refreshes history ingest
// feeds, once per touched region: the hubs' ranked movers and, when a
// hub was touched, the cross-hub confirmation.
func (app *Application) refreshHistoryRegions(ctx context.Context, touched map[int64]bool) {
	// These refreshes read the table: what landed in memory goes in
	// first. The movers rebuild on the lane's tick (rebuildDirtyMovers).
	app.writeHistoryBeforeTableReads(ctx)
	hub := false
	for regionID := range touched {
		if !storesHubExtras(regionID) {
			continue
		}
		app.markMoversDirty(regionID)
		hub = hub || marketHubRegion(regionID)
	}
	if !hub {
		return
	}
	app.hubConfirmMu.Lock()
	defer app.hubConfirmMu.Unlock()
	if _, err := app.queries.RefreshMarketHubConfirmation(ctx, db.RefreshMarketHubConfirmationParams{
		HubRegions: marketHubRegionIDs(), TypeIds: []int64{},
	}); err != nil {
		logging.Errorf("worker: history lane: hub confirmation: %v", err)
	}
}

// aggregateHistorySeedKind is the fetch-state record of the made-up
// regions' full-year history build: absent, the next pass builds every
// item's year from the members' rows (a fresh install).
const aggregateHistorySeedKind = "aggregate_history_seed"

// aggregateHistoryChunk is how many items one aggregate history
// statement covers.
const aggregateHistoryChunk = 200

// refreshAggregateHistory builds the made-up regions' daily history
// from their members' rows: Universe from every real region, Trade
// hubs from the five hub regions (history is per region, not per
// station). The given items rebuild from three days back, the days a
// pass can change; once per database, every item's whole kept year
// does. Each rebuilt item's traded figures then refresh. Low-RAM mode
// has no made-up regions.
func (app *Application) refreshAggregateHistory(ctx context.Context, types []int64, now time.Time) {
	if app.cfg.lowRAMMode {
		return
	}
	mem := app.historyMemOn()
	if !mem {
		// Built from the members' rows in the table: what landed in
		// memory goes in first.
		app.writeHistoryBeforeTableReads(ctx)
	}
	since := now.UTC().AddDate(0, 0, -3).Format("2006-01-02")
	seeding := false
	if _, err := app.queries.GetMarketFetchState(ctx, aggregateHistorySeedKind); err != nil {
		all, err := app.queries.ListMarketStatTypeIDs(ctx)
		if err != nil {
			logging.Errorf("worker: aggregate history: list items: %v", err)
			return
		}
		types, since, seeding = all, now.UTC().AddDate(0, 0, -marketDailyKeepDays).Format("2006-01-02"), true
	}
	if len(types) == 0 {
		return
	}
	members := map[int64][]int64{
		marketUniverseRegion: append([]int64{globalMarketRegion}, app.marketAllRegions(ctx)...),
		marketHubsRegion:     marketHubRegionIDs(),
	}
	if mem {
		from, _ := histDate(since)
		for id, m := range members {
			app.aggregateHistoryMem(id, m, types, from, now)
		}
		// The full year counts as built once the table has it.
		if seeding {
			if _, err := app.writeHistoryMem(ctx); err != nil {
				logging.Errorf("worker: aggregate history: write the built year: %v", err)
				return
			}
			app.recordMarketFetch(ctx, aggregateHistorySeedKind, fetchStateOK, "")
		}
		return
	}
	for id, m := range members {
		for start := 0; start < len(types); start += aggregateHistoryChunk {
			if ctx.Err() != nil {
				return
			}
			chunk := types[start:min(start+aggregateHistoryChunk, len(types))]
			if err := app.refreshAggregateHistoryChunk(ctx, id, m, chunk, since); err != nil {
				logging.Errorf("worker: aggregate history for %s: %v", app.regionLogLabel(id), err)
				return
			}
		}
	}
	if seeding {
		app.recordMarketFetch(ctx, aggregateHistorySeedKind, fetchStateOK, "")
	}
}

// refreshAggregateHistoryChunk rebuilds one chunk of a made-up
// region's items: their history from the members' rows, then their
// traded figures, under aggregateMu so the region's store never
// rewrites the same rows at once.
func (app *Application) refreshAggregateHistoryChunk(ctx context.Context, id int64, members, types []int64, since string) error {
	app.aggregateMu.Lock()
	defer app.aggregateMu.Unlock()
	if _, err := app.queries.RefreshAggregateHistory(ctx, db.RefreshAggregateHistoryParams{
		RegionID: id, MemberIds: members, TypeIds: types, Since: since,
	}); err != nil {
		return err
	}
	_, err := app.refreshAvgVolumesFromTable(ctx, id, types)
	return err
}
