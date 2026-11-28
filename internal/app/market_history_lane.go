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
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

const (
	// historyLaneTick is how often the history lane runs a pass.
	historyLaneTick = time.Minute
	// historyLaneWindow is how many history reads the lane's walk of
	// every pair runs at once.
	historyLaneWindow = 8
	// historyLaneStateChunk is how many fetch states one read asks for.
	historyLaneStateChunk = 5000
	// historyDeadRetry is how long the walk leaves a pair ESI refused
	// (an item with orders but no history, such as an unpublished
	// blueprint) before asking again: each refusal spends ESI's
	// error limit.
	historyDeadRetry = 7 * 24 * time.Hour
)

// runHistoryLane runs history passes until ctx ends; a pass that
// panics is recovered and the next tick runs again.
func (app *Application) runHistoryLane(ctx context.Context) {
	tick := time.NewTicker(historyLaneTick)
	defer tick.Stop()
	for {
		if !app.esi.HardLimitActive(time.Now()) && !app.esi.ErrorBudgetLow() {
			runGuarded("history lane", func() { app.historyLanePass(ctx, time.Now()) })
		}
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
	if _, limited := app.warmMarketHistory(ctx, &fetchBudget{left: maxHistoryFetchesPerCycle}); limited {
		return
	}
	published := module.HistoryPublishedAt(now)
	app.historyLaneMu.Lock()
	done := app.historyLaneDone.Equal(published)
	app.historyLaneMu.Unlock()
	if done {
		return
	}
	if complete := app.walkHistoryPairs(ctx, now); complete {
		app.historyLaneMu.Lock()
		app.historyLaneDone = published
		app.historyLaneMu.Unlock()
	}
}

// walkHistoryPairs reads the history of every stats pair not read
// since ESI's latest day, historyLaneWindow at a time, and refreshes
// each touched region once at the end. It reports whether it reached
// the end with every pair current (false when ESI's limits or a
// shutdown cut it short).
func (app *Application) walkHistoryPairs(ctx context.Context, now time.Time) bool {
	pairs, err := app.queries.ListMarketRegionStatPairs(ctx, marketHubRegionIDs())
	if err != nil {
		logging.Errorf("worker: history lane: list pairs: %v", err)
		return false
	}
	fetchable := app.historyFetchableTypes(ctx)
	touched := map[int64]bool{}
	complete := true
	defer func() { app.refreshHistoryRegions(ctx, touched) }()
	for start := 0; start < len(pairs); start += historyLaneStateChunk {
		end := min(start+historyLaneStateChunk, len(pairs))
		var due []marketKey
		kinds := make([]string, 0, end-start)
		keys := make([]marketKey, 0, end-start)
		for _, p := range pairs[start:end] {
			// ListMarketRegionStatPairs holds only real regions, so no
			// made-up region id reaches ESI.
			if fetchable != nil && !fetchable[p.TypeID] {
				continue
			}
			k := marketKey{RegionID: p.RegionID, TypeID: p.TypeID}
			keys = append(keys, k)
			kinds = append(kinds, marketFetchKind("history", k))
		}
		states, ok := app.marketFetchStates(ctx, kinds)
		if !ok {
			return false
		}
		for i, k := range keys {
			st, seen := states[kinds[i]]
			if seen && st.State == fetchStateDead && now.Sub(st.AttemptedAt) < historyDeadRetry {
				continue
			}
			if !seen || historyFetchStateDue(st, now) {
				due = append(due, k)
			}
		}
		for w := 0; w < len(due); w += historyLaneWindow {
			if ctx.Err() != nil || app.esi.HardLimitActive(time.Now()) || app.esi.ErrorBudgetLow() {
				return false
			}
			window := due[w:min(w+historyLaneWindow, len(due))]
			app.histFetchMu.Lock()
			landed, limited := app.fetchHistoryWindow(ctx, window)
			app.histFetchMu.Unlock()
			for _, k := range landed {
				touched[k.RegionID] = true
			}
			if limited {
				return false
			}
			if len(landed) < len(window) {
				complete = false
			}
		}
	}
	return complete
}

// refreshHistoryRegions runs the per-region refreshes history ingest
// feeds, once per touched region: the hubs' ranked movers and, when a
// hub was touched, the cross-hub confirmation.
func (app *Application) refreshHistoryRegions(ctx context.Context, touched map[int64]bool) {
	now := time.Now().UTC()
	hub := false
	for regionID := range touched {
		if !storesHubExtras(regionID) {
			continue
		}
		if err := app.refreshMarketMoversRanked(ctx, regionID, now); err != nil {
			logging.Errorf("worker: history lane: ranked movers for region %d: %v", regionID, err)
		}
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
