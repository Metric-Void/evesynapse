package app

// The stat pack read side: one loader every market surface goes
// through for a set of types in one region. It reads the stored
// rows only (the swept stat row with its full statistics set and
// trend figures, the stored true-value estimate, the labeled
// Fuzzwork row) in batch reads and hands each type back with all
// three, ready for the house price order (resolveAppraisalPriceMode).
// Appraisal reads through it today; baskets, the LP store and
// alerts join it, so no surface re-reads the pricing tables its own
// way or re-derives a figure the sweep already stored.
//
// The derived stat pack is held in RAM as an in-memory snapshot,
// following the search index pattern (search_index.go): built
// once at worker startup in the background, resident between
// rebuilds, refreshed on sweep completion, gated by LOW_RAM_MODE=1,
// with the existing Postgres queries serving as the fallback
// before the snapshot lands.

import (
	"context"
	"fmt"
	"time"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
)

// statPackMaxAge is the backstop rebuild age: a snapshot older
// than this is rebuilt in the background on the next read.
// Freshness comes from the sweep that builds the stored table,
// plus invalidation when the stored table changes, so the snapshot
// stays resident and serving between rebuilds.
const statPackMaxAge = 24 * time.Hour

type statPackKey struct {
	regionID int64
	typeID   int64
}

// statPackSnapshot is the in-memory copy of the market derived stat
// pack for the regions statPackRegion names: their swept region
// stats, the true-value estimates and the fallback rows, held in RAM
// and served without touching Postgres on render.
type statPackSnapshot struct {
	regionStats map[statPackKey]db.MarketRegionStat
	// sweptAt is each region's latest completed sweep (schema 198).
	// A sweep that changes nothing rewrites no row, so a held row's
	// SweptAt can be older; loadStatPacks reads the later of the two.
	sweptAt   map[int64]time.Time
	estimates map[int64]db.TrueValue
	fallbacks map[statPackKey]db.MarketStatsFallback
}

// statPackRegion reports whether the resident stat pack holds a
// region: the trade hubs and the global market. Any other region
// reads its stored rows through SQL.
func statPackRegion(id int64) bool {
	return marketHubRegion(id) || id == globalMarketRegion
}

// statPackRegionIDs lists the regions statPackRegion names.
func statPackRegionIDs() []int64 {
	return append(marketHubRegionIDs(), globalMarketRegion)
}

// statPackIndexState holds the Application's resident snapshot and
// build lifecycle.
type statPackIndexState = memSnapshot[statPackSnapshot]

// statPackSnapshot returns the live snapshot, kicking a background
// rebuild when there is none or it has gone stale. It returns nil
// when no snapshot has landed yet or in low-RAM mode (LOW_RAM_MODE=1),
// so callers serve the SQL fallback.
// A render never falls back to SQL just because the snapshot is old
// while one is resident: SQL is the fallback only when no snapshot has
// landed yet.
func (app *Application) statPackSnapshot() *statPackSnapshot {
	if app.cfg.lowRAMMode {
		return nil
	}
	snap, due := app.statPackIdx.current(statPackMaxAge)
	if due {
		app.kickStatPackBuild()
	}
	return snap
}

// kickStatPackBuild starts one background build when none is
// running. It needs the worker context: without one there is no
// background lifecycle and the SQL path serves. In low-RAM mode
// (LOW_RAM_MODE=1) it never starts a build.
func (app *Application) kickStatPackBuild() {
	if ctx, ok := app.snapshotBuildContext(); ok {
		app.statPackIdx.kick(ctx, "stat pack", app.buildStatPack)
	}
}

// buildStatPack reads the market derived tables and swaps the
// in-memory snapshot whole.
func (app *Application) buildStatPack(ctx context.Context) error {
	regionRows, err := regionStats(app.queries.ListStatPackRegionStats(ctx, statPackRegionIDs()))
	if err != nil {
		return fmt.Errorf("stat pack: region stats: %w", err)
	}
	tvRows, err := app.queries.ListTrueValues(ctx)
	if err != nil {
		return fmt.Errorf("stat pack: true values: %w", err)
	}
	fbRows, err := app.queries.ListStatPackFallbackStats(ctx)
	if err != nil {
		return fmt.Errorf("stat pack: fallback stats: %w", err)
	}

	snap := &statPackSnapshot{
		regionStats: make(map[statPackKey]db.MarketRegionStat, len(regionRows)),
		sweptAt:     make(map[int64]time.Time),
		estimates:   make(map[int64]db.TrueValue, len(tvRows)),
		fallbacks:   make(map[statPackKey]db.MarketStatsFallback, len(fbRows)),
	}
	for _, r := range regionRows {
		snap.regionStats[statPackKey{regionID: r.RegionID, typeID: r.TypeID}] = r
		if r.SweptAt.After(snap.sweptAt[r.RegionID]) {
			snap.sweptAt[r.RegionID] = r.SweptAt
		}
	}
	for _, tv := range tvRows {
		snap.estimates[tv.TypeID] = tv
	}
	for _, fb := range fbRows {
		snap.fallbacks[statPackKey{regionID: fb.RegionID, typeID: fb.TypeID}] = fb
	}

	app.statPackIdx.swap(snap)
	return nil
}

// refreshStatPackFallbacks updates the resident snapshot's fallback
// stats table after an external fallback import lands.
func (app *Application) refreshStatPackFallbacks(ctx context.Context) {
	if app.cfg.lowRAMMode {
		return
	}
	fbRows, err := app.queries.ListStatPackFallbackStats(ctx)
	if err != nil {
		logging.Warnf("stat pack: refresh fallback stats: %v", err)
		return
	}
	idx := &app.statPackIdx
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.snap == nil {
		return
	}
	idx.snap.fallbacks = make(map[statPackKey]db.MarketStatsFallback, len(fbRows))
	for _, fb := range fbRows {
		idx.snap.fallbacks[statPackKey{regionID: fb.RegionID, typeID: fb.TypeID}] = fb
	}
}

// noteStatPackTrueValue records one newly computed true-value estimate
// directly into the resident snapshot.
func (app *Application) noteStatPackTrueValue(row db.TrueValue) {
	if app.cfg.lowRAMMode {
		return
	}
	idx := &app.statPackIdx
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.snap == nil {
		return
	}
	if idx.snap.estimates == nil {
		idx.snap.estimates = make(map[int64]db.TrueValue)
	}
	idx.snap.estimates[row.TypeID] = row
}

// refreshStatPackRegion updates the resident snapshot with the fresh
// rows for regionID just committed by a completed sweep, so the snapshot
// never serves staler data than SQL even before a full backstop rebuild
// runs.
func (app *Application) refreshStatPackRegion(ctx context.Context, regionID int64) {
	if app.cfg.lowRAMMode || !statPackRegion(regionID) {
		return
	}
	rRows, err := regionStats(app.queries.ListMarketRegionStatsByRegion(ctx, regionID))
	if err != nil {
		logging.Warnf("stat pack: refresh region %d stats: %v", regionID, err)
		return
	}

	idx := &app.statPackIdx
	idx.mu.Lock()
	if idx.snap == nil {
		if !idx.building && app.workerCtx != nil {
			idx.building = true
			go func() {
				defer func() {
					idx.mu.Lock()
					idx.building = false
					idx.mu.Unlock()
				}()
				_ = app.buildStatPack(app.workerCtx)
			}()
		}
		idx.mu.Unlock()
		return
	}

	snap := idx.snap
	for k := range snap.regionStats {
		if k.regionID == regionID {
			delete(snap.regionStats, k)
		}
	}
	for _, r := range rRows {
		snap.regionStats[statPackKey{regionID: r.RegionID, typeID: r.TypeID}] = r
	}
	idx.stale = false
	idx.mu.Unlock()
	// The snapshot is current; fan the refreshed rows out to the
	// live market streams. The publish runs after the unlock so a
	// subscriber can never hold up a reader of the snapshot, and
	// it formats an event only for a row a stream is watching.
	for _, r := range rRows {
		app.publishMarketStatRow(r)
	}
}

// refreshStatPackTypes updates the resident snapshot after a sweep
// that wrote only some items: the written items' region rows are
// read back (their trend figures are derived in SQL) and the removed
// items leave. The rest of the snapshot is untouched.
func (app *Application) refreshStatPackTypes(ctx context.Context, regionID int64, changed, gone []int64) {
	if app.cfg.lowRAMMode || !statPackRegion(regionID) {
		return
	}
	var rRows []db.MarketRegionStat
	if len(changed) > 0 {
		rows, err := app.queries.ListMarketRegionStatsForTypes(ctx, db.ListMarketRegionStatsForTypesParams{RegionID: regionID, Column2: changed})
		if err != nil {
			logging.Warnf("stat pack: refresh region %d types: %v", regionID, err)
			app.statPackIdx.markStale()
			return
		}
		rRows = make([]db.MarketRegionStat, 0, len(rows))
		for _, r := range rows {
			rRows = append(rRows, db.MarketRegionStat(r))
		}
	}

	if !app.patchStatPackTypes(regionID, gone, rRows) {
		return // no snapshot yet: the first build reads the stored rows whole
	}
	// As after a full region refresh: fan the written rows out to the
	// live market streams, after the unlock.
	for _, r := range rRows {
		app.publishMarketStatRow(r)
	}
}

// patchStatPackTypes applies refreshStatPackTypes' rows to the
// resident snapshot under its lock, reporting false when no snapshot
// has landed yet.
func (app *Application) patchStatPackTypes(regionID int64, gone []int64, rRows []db.MarketRegionStat) bool {
	idx := &app.statPackIdx
	idx.mu.Lock()
	defer idx.mu.Unlock()
	snap := idx.snap
	if snap == nil {
		return false
	}
	for _, t := range gone {
		delete(snap.regionStats, statPackKey{regionID: regionID, typeID: t})
	}
	for _, r := range rRows {
		snap.regionStats[statPackKey{regionID: r.RegionID, typeID: r.TypeID}] = r
	}
	return true
}

// noteStatPackSweep records a region's completed sweep in the resident
// snapshot. It runs for every stored sweep, changed or not: a sweep
// that rewrote no row still verified every row of the region.
func (app *Application) noteStatPackSweep(regionID int64, at time.Time) {
	if at.IsZero() || app.cfg.lowRAMMode || !statPackRegion(regionID) {
		return
	}
	idx := &app.statPackIdx
	idx.mu.Lock()
	defer idx.mu.Unlock()
	snap := idx.snap
	if snap == nil {
		return // no snapshot yet: the first build reads the stored stamps
	}
	if snap.sweptAt == nil {
		snap.sweptAt = make(map[int64]time.Time)
	}
	if at.After(snap.sweptAt[regionID]) {
		snap.sweptAt[regionID] = at
	}
}

// statPack is one type's canonical market figures in one region.
type statPack struct {
	TypeID int64
	// Own is the swept stat row (nil when the region's sweep has no
	// row for the type). For a type whose market is ESI's global
	// book it is the global row, and FromGlobal says so.
	Own        *db.MarketRegionStat
	FromGlobal bool
	Estimate   *db.TrueValue
	Fallback   *db.MarketStatsFallback
}

// statPackSet is a loaded set, keyed by type.
type statPackSet map[int64]*statPack

// loadStatPacks reads the stat pack for typeIDs in regionID. A type
// the region carries no swept row for reads its global-market row
// instead (a global-market type's book IS its market everywhere);
// a type the region does carry keeps its own row. Duplicate ids are
// read once. Callers pass bounded sets (a basket, one LP store's
// offers, an appraisal's lines, a page of rows).
func (app *Application) loadStatPacks(ctx context.Context, regionID int64, typeIDs []int64) (statPackSet, error) {
	if regionID == 0 {
		regionID = defaultMarketRegion
	}
	out := make(statPackSet, len(typeIDs))
	ids := make([]int64, 0, len(typeIDs))
	for _, id := range typeIDs {
		if id > 0 && out[id] == nil {
			out[id] = &statPack{TypeID: id}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}

	// The pack holds only statPackRegion's regions; SQL serves any
	// other region whole.
	servedFromMem := false
	var snap *statPackSnapshot
	if statPackRegion(regionID) {
		snap = app.statPackSnapshot()
	}
	if snap != nil {
		idx := &app.statPackIdx
		idx.mu.RLock()
		if s := idx.snap; s != nil {
			servedFromMem = true
			for _, id := range ids {
				if r, ok := s.regionStats[statPackKey{regionID: regionID, typeID: id}]; ok {
					rowCopy := r
					if at := s.sweptAt[regionID]; at.After(rowCopy.SweptAt) {
						rowCopy.SweptAt = at
					}
					out[id].Own = &rowCopy
				}
				if tv, ok := s.estimates[id]; ok {
					tvCopy := tv
					out[id].Estimate = &tvCopy
				}
				if fb, ok := s.fallbacks[statPackKey{regionID: regionID, typeID: id}]; ok {
					fbCopy := fb
					out[id].Fallback = &fbCopy
				}
			}
			if regionID != globalMarketRegion {
				for _, id := range ids {
					if out[id].Own == nil {
						if g, ok := s.regionStats[statPackKey{regionID: globalMarketRegion, typeID: id}]; ok {
							rowCopy := g
							if at := s.sweptAt[globalMarketRegion]; at.After(rowCopy.SweptAt) {
								rowCopy.SweptAt = at
							}
							out[id].Own = &rowCopy
							out[id].FromGlobal = true
						}
					}
				}
			}
		}
		idx.mu.RUnlock()
	}

	if !servedFromMem {
		ownRows, err := regionStats(app.queries.ListMarketRegionStatsForTypes(ctx, db.ListMarketRegionStatsForTypesParams{
			RegionID: regionID, Column2: ids,
		}))
		if err != nil {
			return nil, fmt.Errorf("stat pack: swept rows: %w", err)
		}
		for i := range ownRows {
			out[ownRows[i].TypeID].Own = &ownRows[i]
		}
		if regionID != globalMarketRegion {
			var missing []int64
			for _, id := range ids {
				if out[id].Own == nil {
					missing = append(missing, id)
				}
			}
			if len(missing) > 0 {
				gRows, err := regionStats(app.queries.ListMarketRegionStatsForTypes(ctx, db.ListMarketRegionStatsForTypesParams{
					RegionID: globalMarketRegion, Column2: missing,
				}))
				if err != nil {
					return nil, fmt.Errorf("stat pack: global rows: %w", err)
				}
				for i := range gRows {
					p := out[gRows[i].TypeID]
					p.Own, p.FromGlobal = &gRows[i], true
				}
			}
		}
		tvRows, err := app.queries.ListTrueValuesForTypes(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("stat pack: estimates: %w", err)
		}
		for i := range tvRows {
			if p := out[tvRows[i].TypeID]; p != nil {
				p.Estimate = &tvRows[i]
			}
		}
		fbRows, err := app.queries.ListMarketStatsFallbackForTypes(ctx, db.ListMarketStatsFallbackForTypesParams{
			RegionID: regionID, Column2: ids,
		})
		if err != nil {
			return nil, fmt.Errorf("stat pack: fallback: %w", err)
		}
		for i := range fbRows {
			out[fbRows[i].TypeID].Fallback = &fbRows[i]
		}
	}
	return out, nil
}
