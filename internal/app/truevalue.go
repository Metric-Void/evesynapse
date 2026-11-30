package app

import (
	"context"
	"fmt"
	"sort"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/fitview"
	"evesynapse/internal/logging"
)

// ---------------------------------------------------------------------------
// True values (schema 051): a bottom-up price for manufacturable
// types, computed by the worker (truevalue_worker.go) and read
// here. CCP's adjusted price is a fossil for ships that trade
// by contract instead of on the open market -- it derives from
// market history that barely exists for them, so an Avatar
// "adjusts" to ~65B against a ~600B real value -- and it used to
// be the fallback behind the guide average everywhere a price
// was needed. Prices now resolve in the house order (my
// ruling, 2026-10-17):
//
//     Forge worth  ->  true-value estimated sell  ->  Forge best sell
//     ->  labeled fallback  ->  stale own row  ->  build cost
//     ->  unpriced
//
// The guide's average is banned as a price source outright and
// the adjusted price survives only as the EIV input to CCP's
// job-fee formula. Items with a healthy market never reach the
// estimated-sell tier (the worker stores no estimated sell for
// them): the swept book prices them directly.
//
// The pricing profile is a standard, named here once: build in
// a T2-rigged Sotiyo in null security (the facility the planner
// would quote at those SDE attributes), components researched
// to ME 10, ship hulls at ME 2 (the top of the range hull BPCs
// actually trade at), installation fees at the cost index of a
// major staging system, facility tax at the NPC rate (a player
// structure's real rate is the owner's private setting; the
// public build hubs cluster at this one). profile_version
// stamps every row: bump it when any of this changes and the
// whole table goes stale at once.
// ---------------------------------------------------------------------------

const (
	trueValueProfileVersion = 1

	trueValueComponentME = 10 // components: fully researched
	trueValueShipME      = 2  // hulls: BPCs trade at ME 0-2

	// The facility: a Sotiyo (35827) wearing the T2 material
	// rig the planner uses as its tier representative
	// (37147) -- rig bonuses are uniform across a tier's
	// manufacturing families in the SDE (buildplanner).
	trueValueStructureTypeID = 35827
	trueValueRigTypeID       = 37147

	// The fee reference system: 1DQ1-A (30004759), the game's
	// best-known staging system, read from the stored cost
	// indices with a cluster-median fallback.
	trueValueReferenceSystemID = 30004759

	// A type has a real market when The Forge trades at least
	// this many units a day; below that, contracts are the
	// market.
	trueValueHealthyDailyVolume = 10.0

	// How long the pass trusts its corpus cache before it
	// reads every thin type's contracts afresh: the bound
	// under the signals that keep the cache current.
	trueValueStaleAfter = 48 * time.Hour

	// Renders reload the table at most this often.
	trueValueCacheWindow = 5 * time.Minute
)

// storedTrueValues returns the worker's true values by type,
// reloaded from the table at most once per cache window. Nil
// until the worker's first pass has stored any.
func (app *Application) storedTrueValues(ctx context.Context) map[int64]db.TrueValue {
	app.trueValuesMu.Lock()
	defer app.trueValuesMu.Unlock()
	if app.trueValuesCache != nil && time.Since(app.trueValuesLoaded) < trueValueCacheWindow {
		return app.trueValuesCache
	}
	rows, err := app.queries.ListTrueValues(ctx)
	if err != nil {
		logging.Errorf("true values: load: %v", err)
		return app.trueValuesCache // nil on first failure: "none"
	}
	if len(rows) == 0 {
		app.trueValuesCache, app.trueValuesLoaded = nil, time.Now()
		return nil
	}
	out := make(map[int64]db.TrueValue, len(rows))
	for _, row := range rows {
		out[row.TypeID] = row
	}
	app.trueValuesCache, app.trueValuesLoaded = out, time.Now()
	return out
}

// storedEstimate reads a stored row's estimated sell as a
// price: the figure itself, with ok true only when an
// evidence tier stands behind it (sell_source names the tier
// that spoke). A row whose figure carries no tier is the
// pre-fix anchored shape -- the build cost copied into the
// sell column -- and reads as NO estimate to every consumer:
// an anchored cost is a cost, never a sell price. The worker
// no longer writes such rows; this guard is what makes the
// ones already stored harmless the moment this ships.
func storedEstimate(tv db.TrueValue) (float64, bool) {
	if tv.EstSell.Valid && tv.EstSell.Float64 > 0 && tv.SellSource != "" {
		return tv.EstSell.Float64, true
	}
	return 0, false
}

// TrueValues is the fit foundation's view of the table
// (fitview.Env): estimated sell by type, only where one is
// stored -- healthy-market types are absent by design.
func (app *Application) TrueValues(ctx context.Context) map[int64]float64 {
	rows := app.storedTrueValues(ctx)
	if len(rows) == 0 {
		return nil
	}
	out := make(map[int64]float64, len(rows))
	for id, tv := range rows {
		if est, ok := storedEstimate(tv); ok {
			out[id] = est
		}
	}
	return out
}

// AskEvidence reads the stored live asks behind an unpriced
// type (schema 137) from the cached true-value rows.
func (app *Application) AskEvidence(ctx context.Context, typeID int64) (module.AskEvidence, bool) {
	tv, ok := app.storedTrueValues(ctx)[typeID]
	if !ok || tv.AskCount <= 0 || !tv.AskLow.Valid || !tv.AskHigh.Valid {
		return module.AskEvidence{}, false
	}
	if _, priced := storedEstimate(tv); priced || tv.BuildCost > 0 {
		return module.AskEvidence{}, false
	}
	return module.AskEvidence{Low: tv.AskLow.Float64, High: tv.AskHigh.Float64, Count: tv.AskCount}, true
}

// houseValuations returns one unit's value per type in the
// appraisal tool's house order, sell side (resolveAppraisalPriceMode):
// The Forge's worth while fresh, then the stored estimated sell,
// then the best sell while fresh, then the labeled outside fallback
// while inside its expiry, then the worth or best sell however old,
// then the stored build cost. A type The Forge carries no row for reads its global-market
// row (a global-market type's book is its market everywhere). Types
// no tier prices are absent: CCP's guide average never prices
// anything. Assets, net worth, profit and every other valuation read
// this one map, so they agree with the appraisal tool.
//
// Cached on the true-value window. Bounded read: the region stats
// table holds one row per type traded in The Forge (plus a handful
// of global rows), and the fallback table one row per type and hub,
// the same whole-table reads the stat pack build makes.
func (app *Application) houseValuations(ctx context.Context) map[int64]float64 {
	values, _ := app.houseValueSet(ctx)
	return values
}

// HouseValues is the house order with its tier and as-of per type
// (fitview.Env, module.Deps): what fits, the fit shopping list, the
// implant solver, the PI planner and the build planner price from, so
// they agree with appraisals, assets and net worth. Same cache as
// houseValuations.
func (app *Application) HouseValues(ctx context.Context) map[int64]fitview.HouseValue {
	_, full := app.houseValueSet(ctx)
	return full
}

// houseValueSet builds both views of the house order (sell mode) over
// The Forge's rows, global-market rows where The Forge has none, the
// stored estimates and The Forge's outside fallback, cached on
// trueValueCacheWindow: the unit price per type, and the same with its
// tier and as-of.
func (app *Application) houseValueSet(ctx context.Context) (map[int64]float64, map[int64]fitview.HouseValue) {
	app.houseValuesMu.Lock()
	defer app.houseValuesMu.Unlock()
	if app.houseValuesCache != nil && time.Since(app.houseValuesLoaded) < trueValueCacheWindow {
		return app.houseValuesCache, app.houseValuesFull
	}
	own := map[int64]*db.MarketRegionStat{}
	rows, err := regionStats(app.queries.ListMarketRegionStatsByRegion(ctx, defaultMarketRegion))
	if err != nil {
		logging.Errorf("prices: house valuations: forge rows: %v", err)
		return app.houseValuesCache, app.houseValuesFull
	}
	for i := range rows {
		own[rows[i].TypeID] = &rows[i]
	}
	gRows, err := regionStats(app.queries.ListMarketRegionStatsByRegion(ctx, globalMarketRegion))
	if err != nil {
		logging.Errorf("prices: house valuations: global rows: %v", err)
	} else {
		for i := range gRows {
			if own[gRows[i].TypeID] == nil {
				own[gRows[i].TypeID] = &gRows[i]
			}
		}
	}
	fallbacks := map[int64]*db.MarketStatsFallback{}
	fbRows, err := app.queries.ListStatPackFallbackStats(ctx)
	if err != nil {
		logging.Errorf("prices: house valuations: fallback rows: %v", err)
	} else {
		for i := range fbRows {
			if fbRows[i].RegionID == defaultMarketRegion {
				fallbacks[fbRows[i].TypeID] = &fbRows[i]
			}
		}
	}
	trueValues := app.storedTrueValues(ctx)

	now := time.Now()
	out := make(map[int64]float64, len(own)+len(trueValues))
	full := make(map[int64]fitview.HouseValue, len(own)+len(trueValues))
	price := func(typeID int64) {
		if _, done := out[typeID]; done {
			return
		}
		var tv *db.TrueValue
		if row, ok := trueValues[typeID]; ok {
			tv = &row
		}
		if p := resolveAppraisalPriceMode(own[typeID], tv, fallbacks[typeID], now, module.AppraisalModeSell); p.ok && p.unit > 0 {
			out[typeID] = p.unit
			full[typeID] = fitview.HouseValue{
				Unit: p.unit, Tier: p.tier, AsOf: p.asOf,
				Build: p.tier == module.AppraisalTierBuildCost, Estimate: p.tier == module.AppraisalTierEstimate,
			}
		}
	}
	for id := range own {
		price(id)
	}
	for id := range trueValues {
		price(id)
	}
	for id := range fallbacks {
		price(id)
	}
	// Nothing priced yet (a fresh install) is not cached: the next
	// read sees the first sweep's rows instead of waiting out the
	// window.
	if len(out) > 0 {
		app.houseValuesCache, app.houseValuesFull, app.houseValuesLoaded = out, full, now
	}
	return out, full
}

// houseValueOf looks one type up in a houseValuations map.
func houseValueOf(values map[int64]float64, typeID int64) (float64, bool) {
	v, ok := values[typeID]
	return v, ok
}

// trueValueBasis is the estimated sell's provenance in plain
// end-user words, tier by tier: recorded sales are sales,
// vanished listings are only ever "likely" sales (a listing
// can also have been withdrawn), live listings are asks. It
// renders only for rows an evidence tier stands behind
// (storedEstimate); the fallback names the anchor for any
// older row that still carries one.
func trueValueBasis(tv db.TrueValue) string {
	if tv.SellSamples >= 2 {
		switch tv.SellSource {
		case tvSampleFulfilled:
			return fmt.Sprintf("from %d recorded sales", tv.SellSamples)
		case tvSampleVanished:
			return fmt.Sprintf("from %d likely sales", tv.SellSamples)
		default:
			return fmt.Sprintf("from %d public contracts", tv.SellSamples)
		}
	}
	return "anchored to build cost"
}

// trueValueProfile is the resolved facility + fee state one
// pricing pass runs under.
type trueValueProfile struct {
	matFactor  float64 // structure role bonus x T2 rig, null band
	costFactor float64 // structure cost bonus (rigs do not touch it)
	costIndex  float64 // reference system's manufacturing index
}

// resolveTrueValueProfile reads the profile's game data from
// the local SDE and the stored cost indices, the same way the
// planner resolves a facility (buildplanner/payload.go): the
// structure's role bonuses are straight multipliers (dogma
// 2600/2601), the rig publishes a percent decrease (2594) and
// per-band effectiveness multipliers (null = 2357). Anything
// missing degrades that term to neutral, never to a guess.
func (app *Application) resolveTrueValueProfile(ctx context.Context) trueValueProfile {
	profile := trueValueProfile{matFactor: 1, costFactor: 1}
	attrs := make(map[int64]map[int64]float64)
	if rows, err := app.queries.ListSDETypeAttributesByIDs(ctx, []int64{trueValueStructureTypeID, trueValueRigTypeID}); err == nil {
		for _, row := range rows {
			if attrs[row.TypeID] == nil {
				attrs[row.TypeID] = make(map[int64]float64)
			}
			attrs[row.TypeID][row.AttributeID] = row.Value
		}
	} else {
		logging.Errorf("true values: facility attributes: %v", err)
	}
	get := func(typeID, attr int64, def float64) float64 {
		if v, ok := attrs[typeID][attr]; ok && v != 0 {
			return v
		}
		return def
	}
	profile.matFactor = get(trueValueStructureTypeID, 2600, 1) *
		(1 + get(trueValueRigTypeID, 2594, 0)/100*get(trueValueRigTypeID, 2357, 1))
	profile.costFactor = get(trueValueStructureTypeID, 2601, 1)

	if row, err := app.queries.GetIndustryCostIndex(ctx, db.GetIndustryCostIndexParams{
		SolarSystemID: trueValueReferenceSystemID, Activity: "manufacturing",
	}); err == nil && row.CostIndex > 0 {
		profile.costIndex = row.CostIndex
		return profile
	}
	// Fallback: the cluster median of every stored
	// manufacturing index -- a typical system's fee level
	// when the reference system has none on file.
	if rows, err := app.queries.ListIndustryCostIndices(ctx); err == nil {
		var values []float64
		for _, row := range rows {
			if row.Activity == "manufacturing" && row.CostIndex > 0 {
				values = append(values, row.CostIndex)
			}
		}
		if len(values) > 0 {
			sort.Float64s(values)
			profile.costIndex = values[len(values)/2]
		}
	}
	return profile
}
