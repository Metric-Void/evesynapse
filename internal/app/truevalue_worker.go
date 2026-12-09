package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	json "github.com/goccy/go-json"
	"github.com/jackc/pgx/v5"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"evesynapse/internal/buildplan"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

// ---------------------------------------------------------------------------
// The true-value pass: the worker side of true values
// (truevalue.go). Every manufacturable type is priced
// bottom-up from stored inputs -- SDE blueprints, The Forge's
// house values (worth first), the guide's adjusted prices for job
// fees -- plus contract evidence
// for the types the market cannot price: the stored
// public-contract corpus, exit probes over the corpus's
// departed listings (truevalue_sales.go), and ship types with
// no blueprint at all. Thin non-ship types price from their
// samples by evidence tier; thin ships price the abyssal way,
// by a learned correction over their build cost
// (truevalue_learn.go). An estimated sell is stored only when
// the evidence produces one; a build cost is never stored as
// one. Pages never compute any of this; they read the stored
// rows.
//
// A pass runs when its inputs move (the profile, the guide's
// fetched_at, the Forge sweep's stamp, the SDE import) or when
// contract evidence moves (a listing arrives or leaves, an exit
// probe settles, a sale is harvested). The arithmetic is cheap
// and runs whole; the corpus reads are not, so each type's
// mined contracts are cached and read again only when its
// evidence moves, and only changed rows are written.
// ---------------------------------------------------------------------------

// tvMinePerCycle bounds one cycle's corpus reads: the types
// whose cached contracts are missing. A warm pass reads only
// the types that gained a contract since the last one; a cold
// start (process start, or the cache's renewal) fills over a
// handful of cycles, ship hulls first, since the ship fit
// waits for every hull's evidence.
const tvMinePerCycle = 600

// tvArrivalOverlap is how far each check for newly stored
// contracts reaches back past the newest one already handled,
// so a stamp written by a transaction that committed late is
// still seen. Contracts already handled are skipped by ID.
const tvArrivalOverlap = 10 * time.Minute

// tvPassState is the pass's memory between cycles. Only the
// worker touches it (refreshCycle is serial), so it needs no
// lock of its own.
type tvPassState struct {
	fingerprint   string // inputs the stored rows were last computed under
	evidenceMoved bool   // contract evidence changed since the last pass
	graph         *tvBlueprintGraph
	graphStamp    string // SDE import stamp the graph was loaded under

	// The corpus cache: each thin type's mined live contracts.
	// A type absent from corpus is mined on the next pass; a
	// type whose corpus gained a contract is dropped from it.
	// The cache is emptied at start and again after
	// trueValueStaleAfter, so no missed signal outlives that.
	corpus        map[int64][]*tvCorpusContract
	cacheStarted  time.Time
	arrivalsSince time.Time                                 // newest stored-items stamp handled
	arrivalsSeen  map[int64]time.Time                       // contract -> stamp, inside the overlap
	observed      map[int64]db.TrueValueContractObservation // contract -> observation last written

	// The certain tier (schema 052): sale samples harvested
	// from linked characters' own contracts that ESI reports
	// finished, kept apart from the corpus's listing samples.
	fulfilled     map[int64][]tvContractSample // thin type -> fulfilled-sale samples
	fulfilledSeen map[int64]bool               // contract IDs already harvested
	snapshotSeen  map[int64]time.Time          // character -> contracts snapshot vintage last harvested
}

// tvCorpusContract is one live item exchange the corpus miner
// read for a thin type, kept so later passes can judge it
// again against current prices without reading it again.
// lastSeen follows the contract sweep's sightings
// (refreshTVCorpusLive).
type tvCorpusContract struct {
	id        int64
	regionID  int64
	issuerID  int64 // for the undercut-relist test on its observation
	price     float64
	firstSeen time.Time
	lastSeen  time.Time
	expiresAt time.Time
	items     []tvPublicContractItem
}

// The evidence tiers behind an estimated sell, weakest last
// in this listing but strongest first where they are spent
// (estimatedSellTiered): a recorded sale outranks a watched
// listing that vanished before expiry (likely sold -- an
// issuer can also delete a listing, so it is never certain),
// and both outrank a live listing, which is only an ask.
const (
	tvSampleFulfilled = "fulfilled"
	tvSampleVanished  = "vanished"
	tvSampleListing   = "listing"
	// tvSampleRetiredAsks is the source of the retired contract-ask
	// median (its own side query, outside these tiers); a pass clears
	// any row still carrying it that the tiers do not price again.
	tvSampleRetiredAsks = "contract_asks"

	// tvEvidenceOnlyMinListings: a contract-only item has no build cost
	// to band its samples against, so its live asks alone price it
	// only on at least this many listings. Sales tiers keep the usual
	// two (estimatedSellTiered).
	tvEvidenceOnlyMinListings = 5

	// Blueprint vanished observations stay for 90 days (non-blueprint
	// observations stay at tvEvidenceRetention = 240 days).
	tvBPEvidenceRetention = 90 * 24 * time.Hour
	tvBPObsCursorKind     = "true_value_bp_obs_cursor"

	// Hourly unified blueprint pricing pass: ranks confirmed sales (min 2),
	// likely sales (min 5), and contract asks (min 5, 7d vanished window),
	// keeping stale rows up to 30 days with their original stamp.
	tvBPPriceStampKind  = "true_value_blueprint_prices"
	tvBPPriceRefreshAge = time.Hour
	tvBPAskWindow       = 7 * 24 * time.Hour
	tvBPAskKeepFor      = 30 * 24 * time.Hour
	tvBPMinConfirmed    = 2
	tvBPMinLikely       = 5
	tvBPMinAsk          = 5
)

// tvContractSample is one clean contract observation of a
// thin type: a contract whose shape the sampler accepts,
// reduced to its implied unit price for that type. Whether
// the price agrees with the type's build-cost anchor is the
// estimate step's question, not the sample's. source is its
// evidence tier (the tvSample* constants); contractID is the
// contract it came from (0 when the source does not carry
// one), so the same contract seen by two stores speaks once.
type tvContractSample struct {
	price      float64
	at         time.Time
	source     string
	contractID int64
}

// tvSampleWindow is how stale a live blueprint ask may be
// (tvRuleBlueprint). No other evidence is cut off at a window:
// thin types, contract-only items and ships weight samples by
// age (tvSampleWeight) out to tvEvidenceRetention, and a type's
// last verified estimate is carried when its evidence ages out
// (schema 219).
const tvSampleWindow = 14 * 24 * time.Hour

// tvEvidenceRetention bounds how long evidence is KEPT --
// exited rows in the observation store, samples in the
// pass's memory -- never how long it counts. A confirmed
// sale from weeks ago still counts in a ship fit,
// discounted by its age curve; the horizon sits well past
// the point where the slowest curve (a sale's) reaches its
// floor (~119 days), so evidence lives at its floored
// voice for a long plateau before storage lets it go. It
// is storage hygiene, not an estimate gate.
const tvEvidenceRetention = 240 * 24 * time.Hour

// tvBlueprintGraph is the whole SDE recipe book in memory,
// loaded once per sweep (the SDE changes only on reimport).
type tvBlueprintGraph struct {
	byProduct map[int64]*buildplan.Blueprint
	products  []int64 // product type IDs, ascending
	ships     map[int64]bool
	allShips  []int64 // every SDE ship type ID, ascending
	shipsAll  map[int64]bool
}

func (g *tvBlueprintGraph) BlueprintForProduct(productTypeID int64) (*buildplan.Blueprint, bool) {
	bp, ok := g.byProduct[productTypeID]
	return bp, ok
}

// loadTVBlueprintGraph reads every manufacturing blueprint and
// its materials in three batched queries (the planner's
// prefetch shape), plus the ship set for the hull ME rule.
func (app *Application) loadTVBlueprintGraph(ctx context.Context) (*tvBlueprintGraph, error) {
	rows, err := app.queries.ListSDEBlueprintProducts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list blueprint products: %w", err)
	}
	graph := &tvBlueprintGraph{
		byProduct: make(map[int64]*buildplan.Blueprint, len(rows)),
		ships:     make(map[int64]bool),
	}
	productIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		productIDs = append(productIDs, row.ProductTypeID)
	}
	// A product several blueprints make is listed once.
	slices.Sort(productIDs)
	productIDs = slices.Compact(productIDs)
	graph.products = productIDs

	blueprints, err := app.queries.GetSDEBlueprintsForProducts(ctx, productIDs)
	if err != nil {
		return nil, fmt.Errorf("load blueprints: %w", err)
	}
	blueprintIDs := make([]int64, 0, len(blueprints))
	for _, bp := range blueprints {
		graph.byProduct[bp.ProductTypeID] = &buildplan.Blueprint{
			BlueprintTypeID:    bp.BlueprintTypeID,
			ProductTypeID:      bp.ProductTypeID,
			ProductQuantity:    bp.ProductQuantity,
			MaxProductionLimit: bp.MaxProductionLimit,
			TimeSeconds:        bp.ManufacturingTimeSeconds,
		}
		blueprintIDs = append(blueprintIDs, bp.BlueprintTypeID)
	}
	materials, err := app.queries.ListSDEBlueprintMaterialsForBlueprints(ctx, blueprintIDs)
	if err != nil {
		return nil, fmt.Errorf("load blueprint materials: %w", err)
	}
	byBlueprint := make(map[int64]*buildplan.Blueprint, len(blueprints))
	for _, bp := range graph.byProduct {
		byBlueprint[bp.BlueprintTypeID] = bp
	}
	for _, m := range materials {
		if bp, ok := byBlueprint[m.BlueprintTypeID]; ok {
			bp.Materials = append(bp.Materials, buildplan.Material{TypeID: m.MaterialTypeID, Quantity: m.Quantity})
		}
	}
	if shipIDs, err := app.queries.ListSDEShipTypeIDs(ctx, productIDs); err == nil {
		for _, id := range shipIDs {
			graph.ships[id] = true
		}
	} else {
		logging.Errorf("true values: ship set: %v", err)
	}
	if allShips, err := app.queries.ListAllSDEShipTypeIDs(ctx); err == nil {
		graph.allShips = allShips
		graph.shipsAll = make(map[int64]bool, len(allShips))
		for _, id := range allShips {
			graph.shipsAll[id] = true
		}
	} else {
		logging.Errorf("true values: all-ships set: %v", err)
	}
	return graph, nil
}

// refreshTrueValues runs the pass when its inputs moved. It is
// called from refreshCycle behind the guide refresh and the
// cost-index refresh, whose outputs are its inputs.
//
// Every pass computes every manufacturable type's build cost
// (all in memory: the recipe book, the house values and the
// guide's adjusted prices) and judges every thin type's
// contract evidence from the corpus cache, then writes only
// the rows whose values differ from the stored ones, in one
// statement. The corpus is read again only for the types whose
// evidence moved; that read was the pass's cost, not the math.
func (app *Application) refreshTrueValues(ctx context.Context) {
	meta, ok := app.guideMeta(ctx)
	if !ok {
		return // no guide yet: nothing honest to price from
	}
	st := &app.trueValuePass
	now := time.Now()
	if st.corpus == nil || now.Sub(st.cacheStarted) >= trueValueStaleAfter {
		st.corpus = make(map[int64][]*tvCorpusContract)
		st.observed = make(map[int64]db.TrueValueContractObservation)
		st.arrivalsSeen = make(map[int64]time.Time)
		st.cacheStarted = now
		st.arrivalsSince = now
		st.fingerprint = ""
	}
	if st.fulfilled == nil {
		st.fulfilled = make(map[int64][]tvContractSample)
		st.fulfilledSeen = make(map[int64]bool)
		st.snapshotSeen = make(map[int64]time.Time)
	}

	// Evidence first, every cycle, ahead of the gate: departed
	// listings get their exit probes (ESI remembers an accepted
	// contract only for a while), contracts that left the live
	// set leave the cache, and types whose corpus gained a
	// contract are queued to be mined again.
	app.syncBlueprintObservations(ctx, now)
	app.refreshBlueprintPrices(ctx, now)
	app.probeContractExits(ctx, now)
	app.refreshTVCorpusLive(ctx)
	app.noteTVCorpusArrivals(ctx)

	// The pass runs when its inputs moved: the profile, the
	// guide's vintage, the sweep's stamp, the SDE import, or
	// the contract evidence. Otherwise the cycle idles.
	profile := app.resolveTrueValueProfile(ctx)
	sdeStamp, _ := app.sdeMeta(ctx, "imported_at")
	stamp, err := app.queries.GetMarketRegionStatsStamp(ctx, defaultMarketRegion)
	if err != nil {
		logging.Errorf("true values: forge stats stamp: %v", err)
		return
	}
	var statsStamp time.Time
	if t, ok := stamp.Stamp.(time.Time); ok {
		statsStamp = t
	}
	fingerprint := fmt.Sprintf("%d|%s|%d|%s|%v", trueValueProfileVersion,
		meta.FetchedAt.UTC().Format(time.RFC3339Nano), statsStamp.UnixNano(), sdeStamp, profile)
	if fingerprint == st.fingerprint && !st.evidenceMoved {
		return
	}
	st.evidenceMoved = false

	guide := app.storedGuidePrices(ctx)
	if guide == nil {
		return // no guide yet: nothing honest to price from
	}

	// The input price book is the unified engine's ItemPrice for The
	// Forge (Global PLEX included): Mark, else, behind the stored
	// estimate, Sell. Only the market's own rows count here; the
	// engine's fallback rows are this pass's own estimates and build
	// costs (read from true_values below) or an outside fallback, which
	// is never a build input.
	marketSell := tvMarketSell{worth: make(map[int64]float64), bestSell: make(map[int64]float64)}
	hasMarketPrice := make(map[int64]bool)
	forgeMarket := false
	for typeID, ip := range app.GetAllForgeItemPrices(ctx) {
		if ip.Source != pricing.SourceRegionMicrostructure && ip.Source != pricing.SourceHubMicrostructure {
			continue
		}
		if int64(ip.RegionID) == defaultMarketRegion {
			forgeMarket = true
		}
		if ip.Mark > 0 {
			marketSell.worth[typeID] = ip.Mark
			hasMarketPrice[typeID] = true
		}
		if ip.AskBest > 0 {
			marketSell.bestSell[typeID] = ip.AskBest
			hasMarketPrice[typeID] = true
		}
	}
	// No Forge market row yet (a new install, or a table only the
	// Global sweep has reached): every contract item would look
	// contract-only and every build would lack its inputs. The pass
	// waits, unrecorded, and runs once the Forge sweep lands.
	if !forgeMarket {
		logging.Debugf("true values: waiting for The Forge's market prices")
		return
	}
	// How liquid a type is (thin or not) still reads the swept stats'
	// daily volume: a volume, not a price.
	statsRows, err := app.queries.ListMarketRegionStatsByRegion(ctx, defaultMarketRegion)
	if err != nil {
		logging.Errorf("true values: forge stats: %v", err)
		return
	}
	dailyVolume := make(map[int64]float64, len(statsRows))
	for _, row := range statsRows {
		dailyVolume[row.TypeID] = row.AvgDailyVolume
	}

	if st.graph == nil || st.graphStamp != sdeStamp {
		graph, err := app.loadTVBlueprintGraph(ctx)
		if err != nil {
			logging.Errorf("true values: %v", err)
			return
		}
		if len(graph.products) == 0 {
			return // SDE not imported yet
		}
		st.graph, st.graphStamp = graph, sdeStamp
	}
	graph := st.graph

	existing := make(map[int64]db.TrueValue)
	if rows, err := app.queries.ListTrueValues(ctx); err == nil {
		for _, row := range rows {
			existing[row.TypeID] = row
		}
	} else {
		logging.Errorf("true values: load stored: %v", err)
	}

	// The stored-price lookup the contract sampler nets a
	// fitted contract's other items out at, and the probable
	// tier: watched listings that left before expiry, read
	// back from the observation table.
	priceOf := tvStoredPricerFrom(marketSell, existing)
	vanished := make(map[int64][]tvContractSample)
	if rows, err := app.queries.ListTVObservationSamples(ctx, db.ListTVObservationSamplesParams{
		// Every stored exit: the purge already keeps confirmed sales
		// and each type's newest 15 however old (schema 219), and the
		// rules' windows and age weights decide what counts.
		Blueprints: false, VanishedSince: time.Time{}, IncludeLive: false, AsOf: now,
	}); err == nil {
		for _, row := range rows {
			if s, ok := tvObservationSample(row); ok {
				vanished[row.TypeID] = append(vanished[row.TypeID], s)
			}
		}
	} else {
		logging.Errorf("true values: vanished samples: %v", err)
	}

	// Leaf prices: the stored-price order (tvStoredPricerFrom:
	// Forge worth, the stored estimated sell from the previous
	// pass, the Forge best sell, then the stored build cost -- a
	// COST input only: what a builder pays to make the leaf is the
	// honest basis for a parent's build cost, and it is quoted as
	// nobody's sell price anywhere). The guide's average is banned
	// as a price source (my ruling, 2026-10-17) and the adjusted
	// price is not one either: a leaf no house source knows is
	// unpriced, and whatever builds from it stays unpriced with it,
	// an honest gap, never a fossil. The EIV base for job fees
	// follows the planner and the game: the adjusted price only; an
	// input without one adds nothing to the fee.
	leafPrice := func(typeID int64) (float64, bool) { return priceOf(typeID) }
	adjusted := make(map[int64]float64, len(guide))
	for id, p := range guide {
		if p.AdjustedPrice > 0 {
			adjusted[id] = p.AdjustedPrice
		}
	}
	// One coster for the pass: hulls price through RootCost
	// (their own blueprint at hull ME), everything else
	// through UnitCost (component ME throughout).
	coster := buildplan.NewUnitCoster(graph, leafPrice, adjusted, buildplan.CostProfile{
		RootME:      trueValueShipME,
		ComponentME: trueValueComponentME,
		MatFactor:   profile.matFactor,
		CostFactor:  profile.costFactor,
		CostIndex:   profile.costIndex,
		FacilityTax: buildplan.NPCFacilityTax,
	})

	// The thin set, whole: every type contracts may have to
	// speak for this pass. It is the subject set the corpus
	// miner judges contract shapes against (a second thin
	// type aboard a fitted contract makes its subject
	// ambiguous there too).
	thinSubjects := make(map[int64]bool, len(graph.products))
	for _, id := range graph.products {
		if isThinType(dailyVolume, id) {
			thinSubjects[id] = true
		}
	}
	// Evidence-only types: ships with no manufacturing
	// blueprint (prize hulls, limited-run rewards). The BOM
	// walk can never reach them -- no blueprint, no build
	// cost, no row -- yet contracts price them every day.
	// They join the thin set as sampler subjects and are
	// priced from contract evidence alone below.
	var evidenceTypes []int64
	for _, id := range graph.allShips {
		if _, manufacturable := graph.byProduct[id]; manufacturable {
			continue
		}
		if isThinType(dailyVolume, id) {
			thinSubjects[id] = true
			evidenceTypes = append(evidenceTypes, id)
		}
	}
	// Contract-only items: types public contracts carry that no
	// blueprint makes and no market we sweep prices (SKINs, keys,
	// cards). Like the evidence-only hulls they join the subject set,
	// so the corpus miner and the observation store follow their
	// contracts, and they are priced from that evidence alone below.
	var contractOnly []int64
	if ids, err := app.queries.ListTVContractOnlyCandidates(ctx); err == nil {
		for _, id := range ids {
			if _, made := graph.byProduct[id]; made || graph.shipsAll[id] || hasMarketPrice[id] {
				continue
			}
			thinSubjects[id] = true
			contractOnly = append(contractOnly, id)
		}
	} else {
		logging.Errorf("true values: contract-only candidates: %v", err)
	}

	mined, waiting := app.mineTVCorpus(ctx, thinSubjects, graph.shipsAll)
	observed := make(map[int64]db.TrueValueContractObservation)
	listingsOf := func(typeID int64) ([]tvContractSample, bool) {
		contracts, ok := st.corpus[typeID]
		if !ok {
			return nil, false
		}
		return corpusListingSamples(typeID, contracts, thinSubjects, graph.shipsAll, priceOf, observed), true
	}

	var rows []db.TrueValue
	unpriced := 0
	thinCosts := make(map[int64]float64)
	var pendingShips []int64 // thin hulls owed a row: priced below, by the learned fit
	for _, typeID := range graph.products {
		var buildCost float64
		var ok bool
		if graph.ships[typeID] {
			buildCost, ok = coster.RootCost(typeID)
		} else {
			buildCost, ok = coster.UnitCost(typeID)
		}
		if !ok || buildCost <= 0 {
			unpriced++
			continue
		}
		row := db.TrueValue{
			TypeID:         typeID,
			BuildCost:      buildCost,
			ComputedAt:     now,
			ProfileVersion: trueValueProfileVersion,
		}
		if isThinType(dailyVolume, typeID) {
			thinCosts[typeID] = buildCost
			st.fulfilled[typeID] = retainedContractSamples(st.fulfilled[typeID], now)
			if graph.ships[typeID] {
				// Ships price from the learned fit, not the
				// tiered median: the ship step below writes
				// this hull's row from the family model.
				pendingShips = append(pendingShips, typeID)
				continue
			}
			listings, ok := listingsOf(typeID)
			if !ok {
				continue // its row waits for its corpus to be mined
			}
			// The corpus speaks first; the vanished tier and
			// the fulfilled tier follow. The tiered rules judge the samples
			// that corroborate the build-cost anchor. An
			// estimate is stored only when the evidence
			// produces one -- never the build cost standing
			// in for a price.
			samples := append(retainedContractSamples(listings, now), vanished[typeID]...)
			samples = append(samples, st.fulfilled[typeID]...)
			samples = dedupeSamplesByContract(samples)
			var inBand []tvContractSample
			for _, s := range samples {
				if s.price >= tvContractBandLow*buildCost && s.price <= tvContractBandHigh*buildCost {
					inBand = append(inBand, s)
				}
			}
			est, source, count, ok := rankContractEvidence(inBand, tvRuleBuilt, now)
			if !ok {
				count, source = len(samples), ""
			}
			row.SellSamples = int64(count)
			row.SellSource = source
			if ok {
				row.EstSell = sql.NullFloat64{Float64: est, Valid: true}
				row.EstEvidenceAt = sql.NullTime{Time: newestSampleAt(inBand, source), Valid: true}
			}
		}
		rows = append(rows, row)
	}

	// Thin types the coster cannot price this pass still feed
	// the fit's ladders and the fulfilled harvest's band check
	// at their stored build cost.
	for typeID, row := range existing {
		if _, done := thinCosts[typeID]; !done && row.BuildCost > 0 && isThinType(dailyVolume, typeID) {
			thinCosts[typeID] = row.BuildCost
		}
	}
	shipRows, noBuildFallback := app.priceThinShips(ctx, pendingShips, evidenceTypes, thinSubjects, thinCosts, vanished, graph, listingsOf, now)
	rows = append(rows, shipRows...)
	// Contract-only items, from their contract evidence in the same
	// tiers as every thin type: recorded sales, then likely sales, then
	// live asks (only on tvEvidenceOnlyMinListings of them).
	for _, typeID := range contractOnly {
		listings, ok := listingsOf(typeID)
		if !ok {
			continue // its row waits for its corpus to be mined
		}
		samples := append(retainedContractSamples(listings, now), vanished[typeID]...)
		samples = dedupeSamplesByContract(samples)
		row := db.TrueValue{TypeID: typeID, ComputedAt: now, ProfileVersion: trueValueProfileVersion}
		est, source, count, ok := rankContractEvidence(samples, tvRuleContractOnly, now)
		if !ok {
			if e, src, n, sold := rankContractEvidence(samples, tvRuleAnySale, now); sold {
				est, source, count, ok = e, src, n, true
			}
		}
		row.SellSamples = int64(count)
		row.SellSource = source
		if ok {
			row.EstSell = sql.NullFloat64{Float64: est, Valid: true}
			row.EstEvidenceAt = sql.NullTime{Time: newestSampleAt(samples, source), Valid: true}
		}
		rows = append(rows, row)
	}
	// Rows this pass did not price again lose their estimate when
	// nothing prices them from contracts any more: rows the retired
	// contract-ask median wrote, and contract-only types that have
	// since gained a market price (the market prices them now).
	priced := make(map[int64]bool, len(rows))
	for _, row := range rows {
		priced[row.TypeID] = true
	}
	for typeID, old := range existing {
		if priced[typeID] {
			continue
		}
		_, made := graph.byProduct[typeID]
		gainedMarket := old.EstSell.Valid && !made && !graph.shipsAll[typeID] && hasMarketPrice[typeID]
		if old.SellSource == tvSampleRetiredAsks || gainedMarket {
			rows = append(rows, db.TrueValue{TypeID: typeID, ComputedAt: now, ProfileVersion: trueValueProfileVersion})
		}
	}
	// Proof is never cleared for age alone (schema 219): a type that is
	// still thin or contract-only and whose evidence produced no
	// estimate this pass keeps its last verified one, with the time of
	// the evidence behind it. Newer evidence replaces it; a type that
	// gained a real market drops it (the market prices it now).
	carryVerifiedEstimates(rows, existing, thinSubjects)
	written := app.storeTrueValues(ctx, rows, existing, noBuildFallback, now)
	app.snapshotTrueValuesDaily(ctx, now)
	app.storeTVObservations(ctx, observed)
	if waiting == 0 {
		st.fingerprint = fingerprint
	} else {
		st.evidenceMoved = true // the rest of the corpus is mined next cycle
	}
	if written > 0 || mined > 0 {
		logging.Infof("true values: %d rows changed (%d types unpriced), corpus read for %d types (%d waiting)",
			written, unpriced, mined, waiting)
	}

	app.harvestFulfilledSamples(ctx, thinCosts, graph.ships, priceOf, now)
	app.purgeContractObservations(ctx, now)
	// The live asks behind unpriced types, from the observations
	// the corpus pass just updated: shown beside the gap, never
	// a price.
	if err := app.queries.RefreshTrueValueAsks(ctx); err != nil {
		logging.Errorf("true values: asks: %v", err)
	}
}

// refreshTVCorpusLive brings the corpus cache in line with the
// contract sweep: each cached contract takes the sweep's latest
// sighting as its stamp, the way a fresh read would, and a
// contract that left the live set leaves the cache. A type
// whose cached list was full is mined again, so an older
// contract the cap held back can take the free place.
func (app *Application) refreshTVCorpusLive(ctx context.Context) {
	st := &app.trueValuePass
	byID := make(map[int64][]*tvCorpusContract)
	for _, contracts := range st.corpus {
		for _, c := range contracts {
			byID[c.id] = append(byID[c.id], c)
		}
	}
	if len(byID) == 0 {
		return
	}
	ids := make([]int64, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	live, err := app.queries.ListTVCorpusContractsLive(ctx, ids)
	if err != nil {
		logging.Errorf("true values: corpus sightings: %v", err)
		return
	}
	alive := make(map[int64]bool, len(live))
	for _, row := range live {
		alive[row.ContractID] = true
		for _, c := range byID[row.ContractID] {
			c.lastSeen = row.LastSeen
		}
	}
	if len(alive) == len(byID) {
		return
	}
	for typeID, contracts := range st.corpus {
		kept := contracts[:0]
		for _, c := range contracts {
			if alive[c.id] {
				kept = append(kept, c)
			}
		}
		switch {
		case len(kept) == len(contracts):
			continue
		case len(contracts) >= tvCorpusMaxContracts:
			delete(st.corpus, typeID)
		default:
			st.corpus[typeID] = kept
		}
		st.evidenceMoved = true
	}
	for id := range byID {
		if !alive[id] {
			delete(st.observed, id)
		}
	}
}

// noteTVCorpusArrivals drops from the corpus cache every type
// a newly stored contract carries, so the next pass mines it
// with the new listing among its asks.
func (app *Application) noteTVCorpusArrivals(ctx context.Context) {
	st := &app.trueValuePass
	rows, err := app.queries.ListTVCorpusArrivals(ctx, st.arrivalsSince.Add(-tvArrivalOverlap))
	if err != nil {
		logging.Errorf("true values: corpus arrivals: %v", err)
		return
	}
	for _, row := range rows {
		if _, seen := st.arrivalsSeen[row.ContractID]; seen {
			continue
		}
		st.arrivalsSeen[row.ContractID] = row.StoredAt
		if row.StoredAt.After(st.arrivalsSince) {
			st.arrivalsSince = row.StoredAt
		}
		for _, typeID := range row.TypeIds {
			if _, cached := st.corpus[typeID]; cached {
				delete(st.corpus, typeID)
				st.evidenceMoved = true
			}
		}
	}
	for id, at := range st.arrivalsSeen {
		if at.Before(st.arrivalsSince.Add(-tvArrivalOverlap)) {
			delete(st.arrivalsSeen, id)
		}
	}
}

// mineTVCorpus reads the corpus for the thin types the cache
// lacks, at most tvMinePerCycle of them, hulls first. It
// returns how many it read and how many still wait.
func (app *Application) mineTVCorpus(ctx context.Context, subjects map[int64]bool, ships map[int64]bool) (mined, waiting int) {
	st := &app.trueValuePass
	for typeID := range st.corpus {
		if !subjects[typeID] {
			delete(st.corpus, typeID) // no longer thin: contracts need not speak for it
		}
	}
	var due []int64
	for typeID := range subjects {
		if _, cached := st.corpus[typeID]; !cached {
			due = append(due, typeID)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if ships[due[i]] != ships[due[j]] {
			return ships[due[i]]
		}
		return due[i] < due[j]
	})
	for _, typeID := range due {
		if mined == tvMinePerCycle {
			break
		}
		contracts, err := app.readTVCorpus(ctx, typeID)
		if err != nil {
			logging.Errorf("true values: corpus %d: %v", typeID, err)
			break
		}
		st.corpus[typeID] = contracts
		mined++
	}
	return mined, len(due) - mined
}

// readTVCorpus reads one type's live corpus contracts with
// every stored item line of each (ListTrueValueCorpusContracts).
func (app *Application) readTVCorpus(ctx context.Context, typeID int64) ([]*tvCorpusContract, error) {
	rows, err := app.queries.ListTrueValueCorpusContracts(ctx, db.ListTrueValueCorpusContractsParams{
		TypeID: typeID, Price: tvContractMinPrice, Limit: tvCorpusMaxContracts,
	})
	if err != nil {
		return nil, err
	}
	out := []*tvCorpusContract{}
	var cur *tvCorpusContract
	for _, row := range rows {
		if cur == nil || cur.id != row.ContractID {
			cur = &tvCorpusContract{
				id: row.ContractID, regionID: row.RegionID, issuerID: row.IssuerID, price: row.Price,
				firstSeen: row.FirstSeen, lastSeen: row.LastSeen, expiresAt: row.DateExpired,
			}
			out = append(out, cur)
		}
		cur.items = append(cur.items, tvPublicContractItem{TypeID: row.TypeID, Quantity: row.Quantity, IsIncluded: row.IsIncluded})
	}
	return out, nil
}

// storeTrueValues writes the rows whose values differ from the
// stored ones, in one statement per batch, and returns how
// many it wrote. An unchanged row keeps its stored stamp.
func (app *Application) storeTrueValues(ctx context.Context, rows []db.TrueValue, existing map[int64]db.TrueValue, noBuildFallback map[int64]bool, now time.Time) int {
	const batch = 1000
	written := 0
	var p db.UpsertTrueValuesParams
	flush := func() {
		if len(p.TypeIds) == 0 {
			return
		}
		p.ComputedAt, p.ProfileVersion = now, trueValueProfileVersion
		if err := app.queries.UpsertTrueValues(ctx, p); err != nil {
			logging.Errorf("true values: store %d rows: %v", len(p.TypeIds), err)
		} else {
			written += len(p.TypeIds)
		}
		p = db.UpsertTrueValuesParams{}
	}
	for _, row := range rows {
		if old, ok := existing[row.TypeID]; ok && !tvRowChanged(old, row) {
			continue
		}
		p.TypeIds = append(p.TypeIds, row.TypeID)
		p.BuildCosts = append(p.BuildCosts, row.BuildCost)
		p.EstSells = append(p.EstSells, row.EstSell.Float64)
		p.HasEsts = append(p.HasEsts, row.EstSell.Valid)
		p.SellSamples = append(p.SellSamples, row.SellSamples)
		p.SellSources = append(p.SellSources, row.SellSource)
		p.EvidenceAts = append(p.EvidenceAts, row.EstEvidenceAt.Time)
		p.HasEvidenceAts = append(p.HasEvidenceAts, row.EstEvidenceAt.Valid)
		app.noteStatPackTrueValue(row)
		if len(p.TypeIds) == batch {
			flush()
		}
	}
	flush()
	if written > 0 {
		app.trueValuesMu.Lock()
		app.trueValuesCache = nil
		app.trueValuesMu.Unlock()
		app.clearStaleContractHistoryPrices(ctx)
	}
	if len(noBuildFallback) > 0 {
		ids := make([]int64, 0, len(noBuildFallback))
		for id := range noBuildFallback {
			ids = append(ids, id)
		}
		app.deleteBuildCostItemPrices(ctx, ids)
	}
	// One-way materialization into market_item_prices (contract_history and
	// build_cost fallbacks); never clobbers fresh region_microstructure rows.
	var fallbackItems []pricing.ItemPrice
	for _, row := range rows {
		ts := row.ComputedAt
		if ts.IsZero() {
			ts = now
		}
		if est, ok := storedEstimate(row); ok {
			// An estimate's as-of is its newest evidence, so a carried
			// estimate shows how old its proof is (schema 219).
			if row.EstEvidenceAt.Valid && !row.EstEvidenceAt.Time.IsZero() {
				ts = row.EstEvidenceAt.Time
			}
			cp := pricing.FromContractHistory(int32(defaultMarketRegion), int32(row.TypeID), est, ts)
			cp.Evidence = tvEvidenceLevel(row.SellSource)
			fallbackItems = append(fallbackItems, cp)
		} else if row.BuildCost > 0 && !noBuildFallback[row.TypeID] {
			fallbackItems = append(fallbackItems, pricing.FromBuildCost(int32(defaultMarketRegion), int32(row.TypeID), row.BuildCost, ts))
		}
	}
	if len(fallbackItems) > 0 {
		if err := app.materializeFallbackItemPrices(ctx, defaultMarketRegion, fallbackItems, now); err != nil {
			logging.Errorf("true values: materialize item prices: %v", err)
		}
	}
	return written
}

// tvRowChanged reports whether a computed row says something
// the stored one does not.
func tvRowChanged(old, row db.TrueValue) bool {
	return old.BuildCost != row.BuildCost || old.EstSell != row.EstSell ||
		old.SellSamples != row.SellSamples || old.SellSource != row.SellSource ||
		old.ProfileVersion != row.ProfileVersion ||
		old.EstEvidenceAt.Valid != row.EstEvidenceAt.Valid || !old.EstEvidenceAt.Time.Equal(row.EstEvidenceAt.Time)
}

// carryVerifiedEstimates keeps a type's last verified estimate when this
// pass priced its row without one: the type is still a contract subject
// (thinSubjects) and its stored estimate was verified by evidence. Rows
// the retired contract-ask median wrote are not carried.
func carryVerifiedEstimates(rows []db.TrueValue, existing map[int64]db.TrueValue, thinSubjects map[int64]bool) {
	for i := range rows {
		row := &rows[i]
		if row.EstSell.Valid || !thinSubjects[row.TypeID] {
			continue
		}
		old, ok := existing[row.TypeID]
		if !ok || !old.EstSell.Valid || old.EstSell.Float64 <= 0 || old.SellSource == "" || old.SellSource == tvSampleRetiredAsks {
			continue
		}
		row.EstSell = old.EstSell
		row.SellSource = old.SellSource
		row.SellSamples = old.SellSamples
		row.EstEvidenceAt = old.EstEvidenceAt
		if !row.EstEvidenceAt.Valid {
			row.EstEvidenceAt = sql.NullTime{Time: old.ComputedAt, Valid: true}
		}
	}
}

// trueValuesDailyKeepDays is how long the daily true-value history is
// kept, the same window as the market's daily stats.
const trueValuesDailyKeepDays = 400

// trueValuesDailySeedKind records the one rebuild of past days from the
// stored contract observations (schema 219).
const trueValuesDailySeedKind = "true_values_daily_seed_v1"

// snapshotTrueValuesDaily writes today's estimate of every type that has
// one into true_values_daily (unchanged days are not written again),
// prunes days past the keep window, and seeds past days once.
func (app *Application) snapshotTrueValuesDaily(ctx context.Context, now time.Time) {
	day := now.UTC().Truncate(24 * time.Hour)
	if _, err := app.queries.SnapshotTrueValuesDaily(ctx, day); err != nil {
		logging.Errorf("true values: daily snapshot: %v", err)
		return
	}
	if err := app.queries.PruneTrueValuesDaily(ctx, day.AddDate(0, 0, -trueValuesDailyKeepDays)); err != nil {
		logging.Errorf("true values: prune daily: %v", err)
	}
	if app.regionSeedDue(ctx, trueValuesDailySeedKind, defaultMarketRegion) {
		if err := app.seedTrueValuesDaily(ctx, day); err != nil {
			logging.Errorf("true values: seed daily history: %v", err)
			return
		}
		app.markRegionSeeded(ctx, trueValuesDailySeedKind, defaultMarketRegion)
	}
}

// seedTrueValuesDaily rebuilds the days before today, back to the
// evidence retention, for every type priced from contract evidence: each
// day's estimate is the same tiered, age-weighted ranking the pass uses,
// over the exits (recorded and likely sales) stored by that day's end.
// Live asks are not rebuilt (their history is not stored). Thin built
// types keep the pass's band around their stored build cost. A day the
// pass wrote is never replaced; rebuilt days are marked seeded.
func (app *Application) seedTrueValuesDaily(ctx context.Context, today time.Time) error {
	stored, err := app.queries.ListTrueValues(ctx)
	if err != nil {
		return err
	}
	subjects := make(map[int64]db.TrueValue)
	for _, tv := range stored {
		if tv.EstSell.Valid && tv.EstSell.Float64 > 0 && tv.SellSource != "" {
			subjects[tv.TypeID] = tv
		}
	}
	if len(subjects) == 0 {
		return nil
	}
	rows, err := app.queries.ListTVObservationSamples(ctx, db.ListTVObservationSamplesParams{
		Blueprints: false, VanishedSince: time.Time{}, IncludeLive: false, AsOf: today,
	})
	if err != nil {
		return err
	}
	byType := make(map[int64][]tvContractSample)
	for _, row := range rows {
		tv, ok := subjects[row.TypeID]
		if !ok {
			continue
		}
		smp, ok := tvObservationSample(row)
		if !ok {
			continue
		}
		if tv.BuildCost > 0 && (smp.price < tvContractBandLow*tv.BuildCost || smp.price > tvContractBandHigh*tv.BuildCost) {
			continue
		}
		byType[row.TypeID] = append(byType[row.TypeID], smp)
	}
	first := today.AddDate(0, 0, -int(tvEvidenceRetention/(24*time.Hour)))
	var p db.SeedTrueValuesDailyParams
	flush := func() error {
		if len(p.TypeIds) == 0 {
			return nil
		}
		_, err := app.queries.SeedTrueValuesDaily(ctx, p)
		p = db.SeedTrueValuesDailyParams{}
		return err
	}
	for typeID, samples := range byType {
		samples = dedupeSamplesByContract(samples)
		rule := tvRuleContractOnly
		if subjects[typeID].BuildCost > 0 {
			rule = tvRuleBuilt
		}
		for day := first; day.Before(today); day = day.AddDate(0, 0, 1) {
			end := day.Add(24 * time.Hour)
			var seen []tvContractSample
			for _, smp := range samples {
				if smp.at.Before(end) {
					seen = append(seen, smp)
				}
			}
			if len(seen) == 0 {
				continue
			}
			est, source, count, ok := rankContractEvidence(seen, rule, end)
			if !ok {
				est, source, count, ok = rankContractEvidence(seen, tvRuleAnySale, end)
			}
			if !ok || est <= 0 {
				continue
			}
			p.TypeIds = append(p.TypeIds, typeID)
			p.Days = append(p.Days, day)
			p.EstSells = append(p.EstSells, est)
			p.SellSources = append(p.SellSources, source)
			p.SellSamples = append(p.SellSamples, int64(count))
			if len(p.TypeIds) >= 5000 {
				if err := flush(); err != nil {
					return err
				}
			}
		}
	}
	return flush()
}

// tvObservationSame reports whether two observations of a
// contract record the same thing.
func tvObservationSame(a, b db.TrueValueContractObservation) bool {
	return a.ContractID == b.ContractID && a.RegionID == b.RegionID && a.TypeID == b.TypeID &&
		a.Shape == b.Shape && a.ListedPrice == b.ListedPrice && a.SamplePrice == b.SamplePrice &&
		a.FirstSeenAt.Equal(b.FirstSeenAt) && a.ExpiresAt.Equal(b.ExpiresAt) && a.IssuerID == b.IssuerID
}

// storeTVObservations records the corpus listings the pass
// accepted, writing only those whose shape or sample moved
// since it last wrote them.
func (app *Application) storeTVObservations(ctx context.Context, observed map[int64]db.TrueValueContractObservation) {
	st := &app.trueValuePass
	var p db.UpsertTVContractObservationsParams
	for id, o := range observed {
		if old, ok := st.observed[id]; ok && tvObservationSame(old, o) {
			continue
		}
		p.ContractIds = append(p.ContractIds, o.ContractID)
		p.RegionIds = append(p.RegionIds, o.RegionID)
		p.TypeIds = append(p.TypeIds, o.TypeID)
		p.Shapes = append(p.Shapes, o.Shape)
		p.ListedPrices = append(p.ListedPrices, o.ListedPrice)
		p.SamplePrices = append(p.SamplePrices, o.SamplePrice)
		p.FirstSeenAts = append(p.FirstSeenAts, o.FirstSeenAt)
		p.ExpiresAts = append(p.ExpiresAts, o.ExpiresAt)
		p.IssuerIds = append(p.IssuerIds, o.IssuerID)
	}
	if len(p.ContractIds) == 0 {
		return
	}
	if err := app.queries.UpsertTVContractObservations(ctx, p); err != nil {
		logging.Errorf("true values: observe %d corpus contracts: %v", len(p.ContractIds), err)
		return
	}
	if st.observed == nil {
		st.observed = make(map[int64]db.TrueValueContractObservation)
	}
	for id, o := range observed {
		st.observed[id] = o
	}
}

// isThinType reports whether a type lacks a real market: The
// Forge trades fewer than trueValueHealthyDailyVolume units of it
// a day (none at all when the sweep holds no row for it). Thin
// types are the ones contracts have to speak for. Only our own
// swept and recorded data decides it.
func isThinType(dailyVolume map[int64]float64, typeID int64) bool {
	return dailyVolume[typeID] < trueValueHealthyDailyVolume
}

// retainedContractSamples drops samples past the evidence
// retention horizon (tvEvidenceRetention): storage hygiene
// for the pass's in-memory sets. Ship fits consume samples
// WITHOUT the freshness filter -- age reaches them as a
// weight (tvSampleWeight), never as this or any cutoff.
func retainedContractSamples(samples []tvContractSample, now time.Time) []tvContractSample {
	out := samples[:0]
	for _, s := range samples {
		if now.Sub(s.at) < tvEvidenceRetention {
			out = append(out, s)
		}
	}
	return out
}

// medianSamplePrice is the median of a sample set's prices.
func medianSamplePrice(samples []tvContractSample) float64 {
	prices := make([]float64, 0, len(samples))
	for _, s := range samples {
		prices = append(prices, s.price)
	}
	sort.Float64s(prices)
	mid := len(prices) / 2
	if len(prices)%2 == 1 {
		return prices[mid]
	}
	return (prices[mid-1] + prices[mid]) / 2
}

// weightedMedianSamplePrice is the median of a sample set's prices with
// each sample weighted by its age (tvSampleWeight): newer evidence leads
// and old evidence keeps a floored voice. With equal weights it is the
// plain median (an even set averages its middle two).
func weightedMedianSamplePrice(samples []tvContractSample, now time.Time) float64 {
	type pw struct{ price, weight float64 }
	in := make([]pw, 0, len(samples))
	total := 0.0
	for _, s := range samples {
		w := tvSampleWeight(s, now)
		in = append(in, pw{s.price, w})
		total += w
	}
	sort.Slice(in, func(i, j int) bool { return in[i].price < in[j].price })
	half, eps := total/2, 1e-6*total
	cum := 0.0
	for i, x := range in {
		cum += x.weight
		switch {
		case cum > half+eps:
			return x.price
		case cum >= half-eps:
			// The cumulative weight lands on the middle (equal weights,
			// an even set): average the two prices either side of it.
			if i+1 < len(in) {
				return (x.price + in[i+1].price) / 2
			}
			return x.price
		}
	}
	return in[len(in)-1].price
}

// newestSampleAt is when the newest sample of one evidence tier was
// seen: the as-of of an estimate that tier priced.
func newestSampleAt(samples []tvContractSample, source string) time.Time {
	var newest time.Time
	for _, s := range samples {
		if s.source == source && s.at.After(newest) {
			newest = s.at
		}
	}
	return newest
}

// estimatedSellTiered spends samples by evidence tier: the
// strongest tier holding at least two samples sets the
// estimate -- its median, its name, and its count. A tier
// with a single sample cannot speak, however strong: one
// observation is an anecdote at every tier. When no tier
// speaks, ok is false and the count is every sample (the
// informational count the stored row carries).
func estimatedSellTiered(samples []tvContractSample) (est float64, source string, count int, ok bool) {
	return rankEvidenceTiers(samples, tvRuleBuilt, time.Now())
}

// tvEvidenceRule is how one class of contract evidence becomes a price.
// Every class ranks the same tiers the same way (rankContractEvidence):
// recorded sales, then likely sales, then live asks, the first tier with
// its minimum count of fresh samples speaking. Only the windows and the
// minimums differ by class.
type tvEvidenceRule struct {
	SaleWindow time.Duration // how old a recorded or likely sale may be
	AskWindow  time.Duration // how stale a live ask may be
	MinSold    int
	MinLikely  int
	MinAsk     int
	// Decay weights each sample by its age (tvSampleWeight, the
	// learned fit's curves) and takes the weighted median, so newer
	// evidence leads without a hard cutoff. Off for blueprints.
	Decay bool
}

var (
	// tvRuleBuilt: thin types with a build cost, whose samples are
	// already banded around it.
	tvRuleBuilt = tvEvidenceRule{SaleWindow: tvEvidenceRetention, AskWindow: tvEvidenceRetention, MinSold: 2, MinLikely: 2, MinAsk: 2, Decay: true}
	// tvRuleContractOnly: contract-only items, with no build cost to band
	// their samples, so asks alone need tvEvidenceOnlyMinListings.
	tvRuleContractOnly = tvEvidenceRule{SaleWindow: tvEvidenceRetention, AskWindow: tvEvidenceRetention, MinSold: 2, MinLikely: 2, MinAsk: tvEvidenceOnlyMinListings, Decay: true}
	// tvRuleBlueprint: copies and researched originals (E2 rulings
	// 2026-12-02): sales trade slowly, so likely sales count back to the
	// blueprint evidence retention, and likely sales and asks need 5.
	tvRuleBlueprint = tvEvidenceRule{SaleWindow: tvBPEvidenceRetention, AskWindow: tvSampleWindow, MinSold: tvBPMinConfirmed, MinLikely: tvBPMinLikely, MinAsk: tvBPMinAsk}
	// tvRuleAnySale: the last word for an item with no real market whose
	// stronger rules found too few samples (Nate 2026-12-03): any recorded
	// or likely sale speaks, labeled with its count, before an outside
	// aggregate prices a 600B hull at 1.4M. Asks alone never speak here.
	// Ships and contract-only items only: never blueprints, whose
	// observations do not tell copies, researched and base apart. Any
	// sale on record counts, however old, weighted by its age.
	tvRuleAnySale = tvEvidenceRule{SaleWindow: math.MaxInt64, AskWindow: tvEvidenceRetention, MinSold: 1, MinLikely: 1, MinAsk: math.MaxInt, Decay: true}
)

// rankContractEvidence prices one type's (or blueprint variant's)
// contract samples under rule: the samples outside their tier's window
// drop, then the tiers rank.
// tvObservationSample is one watched listing as evidence: a recorded
// sale when ESI confirmed it accepted (pub_contracts_sales.go), a likely
// sale when it left before expiry, and an ask while it is still live. A
// listing its issuer relisted cheaper within a day (an undercut relist,
// Nate 2026-12-02) is no sale and is dropped.
func tvObservationSample(row db.ListTVObservationSamplesRow) (tvContractSample, bool) {
	s := tvContractSample{price: row.SamplePrice, contractID: row.ContractID}
	switch {
	case row.VanishedAt.Valid && row.Sold:
		s.source, s.at = tvSampleFulfilled, row.VanishedAt.Time
	case row.VanishedAt.Valid && row.UndercutRelist:
		return s, false
	case row.VanishedAt.Valid:
		s.source, s.at = tvSampleVanished, row.VanishedAt.Time
	default:
		s.source, s.at = tvSampleListing, row.LastSeenAt
	}
	return s, true
}

// tvEvidenceLevel names a tier as the engine's evidence level
// (pricing.Evidence*), the word ItemPrice and the deal rule read.
func tvEvidenceLevel(source string) string {
	switch source {
	case tvSampleFulfilled:
		return pricing.EvidenceConfirmedSale
	case tvSampleVanished:
		return pricing.EvidenceLikelySale
	case tvSampleListing, tvSampleRetiredAsks:
		return pricing.EvidenceAskOnly
	default:
		return pricing.EvidenceEstimate
	}
}

func rankContractEvidence(samples []tvContractSample, rule tvEvidenceRule, now time.Time) (est float64, source string, count int, ok bool) {
	fresh := make([]tvContractSample, 0, len(samples))
	for _, s := range samples {
		window := rule.SaleWindow
		if s.source == tvSampleListing {
			window = rule.AskWindow
		}
		if now.Sub(s.at) < window {
			fresh = append(fresh, s)
		}
	}
	return rankEvidenceTiers(fresh, rule, now)
}

// rankEvidenceTiers is the one tier order every true-value price uses:
// recorded sales, then likely sales, then live asks, each speaking only
// on its rule minimum; the first that does gives its median.
func rankEvidenceTiers(samples []tvContractSample, rule tvEvidenceRule, now time.Time) (est float64, source string, count int, ok bool) {
	for _, tier := range []struct {
		source string
		min    int
	}{{tvSampleFulfilled, rule.MinSold}, {tvSampleVanished, rule.MinLikely}, {tvSampleListing, rule.MinAsk}} {
		var in []tvContractSample
		for _, s := range samples {
			if s.source == tier.source {
				in = append(in, s)
			}
		}
		if len(in) > 0 && len(in) >= tier.min {
			if rule.Decay {
				return weightedMedianSamplePrice(in, now), tier.source, len(in), true
			}
			return medianSamplePrice(in), tier.source, len(in), true
		}
	}
	return 0, "", len(samples), false
}

// tvCorpusMaxContracts bounds the corpus contracts mined for
// one type at one evaluation: its newest-seen live asks.
const tvCorpusMaxContracts = 40

// corpusListingSamples judges one thin type's cached corpus
// contracts into its listing-tier samples. The corpus is the
// contract sweep's own store of live contracts (every region,
// continuously), so this reads the evidence the whole market
// is showing. A sample's stamp is its contract's last-seen
// time: the ask stands now. Contracts are judged by the shape
// rules (tvContractSampleShape) at current prices but NOT
// banded: banding is the estimate step's business, against
// the type's current anchor.
//
// An accepted contract is also noted as an observation in
// observed, the pass's longitudinal memory, so when the
// listing leaves the corpus its exit can be probed and the
// sample promoted to a likely or confirmed sale
// (truevalue_sales.go): the corpus connection is what lets
// sale evidence accumulate at corpus scale.
func corpusListingSamples(typeID int64, contracts []*tvCorpusContract, subjects map[int64]bool, ships map[int64]bool, priceOf tvStoredPricer, observed map[int64]db.TrueValueContractObservation) []tvContractSample {
	var out []tvContractSample
	for _, c := range contracts {
		subject, unit, shape, ok := tvContractSampleShape(c.price, c.items, subjects, ships, priceOf)
		if !ok || subject != typeID {
			continue
		}
		out = append(out, tvContractSample{price: unit, at: c.lastSeen, source: tvSampleListing, contractID: c.id})
		if !c.expiresAt.IsZero() {
			observed[c.id] = db.TrueValueContractObservation{
				ContractID: c.id, RegionID: c.regionID, TypeID: typeID, Shape: shape,
				ListedPrice: c.price, SamplePrice: unit, FirstSeenAt: c.firstSeen, ExpiresAt: c.expiresAt,
				IssuerID: c.issuerID,
			}
		}
	}
	return out
}

// dedupeSamplesByContract makes one contract speak once, at
// its strongest tier: the same contract can surface as a
// live ask in the corpus and -- once its exit is probed --
// a likely or confirmed sale in the
// observation store, and counting it at every tier would let
// one contract outvote the market.
func dedupeSamplesByContract(samples []tvContractSample) []tvContractSample {
	strength := func(source string) int {
		switch source {
		case tvSampleFulfilled:
			return 3
		case tvSampleVanished:
			return 2
		}
		return 1
	}
	best := make(map[int64]int) // contract ID -> index into out
	out := samples[:0]
	for _, s := range samples {
		if s.contractID == 0 {
			out = append(out, s)
			continue
		}
		if i, seen := best[s.contractID]; seen {
			if strength(s.source) > strength(out[i].source) {
				out[i] = s
			}
			continue
		}
		best[s.contractID] = len(out)
		out = append(out, s)
	}
	return out
}

// priceThinShips is the ship side of the pass: it fits the
// learned pricing model (truevalue_learn.go) over every thin
// ship type's contract evidence and returns the rows for the
// pass's thin hulls (pending) and the evidence-only types (no
// blueprint, hence no build cost and no ladder: priced by
// their learned level inside the same fit). The fit waits
// until every hull's corpus is in the cache: a family fitted
// on part of its evidence would price its hulls wrong.
//
// Evidence assembly per type mirrors the tiered path's: the
// corpus speaks first, then the vanished/confirmed tier
// read back from the
// observation store, and the fulfilled harvest -- deduped
// by contract at the strongest tier.
// classifyTVShipFamily assigns a thin ship's learned-fit family and reports
// whether its SDE build-cost ladder must be suppressed (forceLevel = true).
// Special Edition hulls (Alliance Tournament, Championship, collector prizes),
// unmarketable promo hulls (market_group_id = 0), and non-Navy Faction Capital
// hulls (Pirate Dreadnoughts, Faction Titans/Carriers/FAXs) owe their value to
// scarcity or ultra-rare BPCs rather than hull minerals, so they must never
// inherit regular ship family factors over build cost.
func classifyTVShipFamily(typeID int64, groupName string, marketGroupID int64, marketPath string) (family string, forceLevel bool) {
	if groupName == "" {
		groupName = fmt.Sprintf("type:%d", typeID)
	}
	if marketGroupID == 0 {
		return fmt.Sprintf("type:%d", typeID), true
	}
	if strings.Contains(marketPath, "Special Edition Ships") {
		return "Special Edition:" + groupName, true
	}
	if strings.Contains(marketPath, "Capital Ships >") &&
		strings.Contains(marketPath, "Faction") &&
		!strings.Contains(marketPath, "Navy Faction") {
		return "Faction Capital:" + groupName, true
	}
	if strings.Contains(marketPath, "Navy Faction") {
		return "Navy Faction:" + groupName, false
	}
	if strings.Contains(marketPath, "Pirate Faction") {
		return "Pirate Faction:" + groupName, false
	}
	return groupName, false
}

func (app *Application) priceThinShips(ctx context.Context, pending []int64, evidenceTypes []int64, subjects map[int64]bool, ladders map[int64]float64, vanished map[int64][]tvContractSample, graph *tvBlueprintGraph, listingsOf func(int64) ([]tvContractSample, bool), now time.Time) ([]db.TrueValue, map[int64]bool) {
	st := &app.trueValuePass
	shipSubjects := make(map[int64]bool, len(subjects))
	subjectIDs := make([]int64, 0, len(subjects))
	for typeID := range subjects {
		if graph.shipsAll[typeID] {
			shipSubjects[typeID] = true
			subjectIDs = append(subjectIDs, typeID)
		}
	}
	if len(shipSubjects) == 0 {
		return nil, nil
	}
	sort.Slice(subjectIDs, func(i, j int) bool { return subjectIDs[i] < subjectIDs[j] })

	samplesByType := make(map[int64][]tvContractSample, len(subjectIDs))
	for _, typeID := range subjectIDs {
		// No freshness filter here, deliberately: hulls
		// move slowly, and the fit ages every sample by
		// weight (tvSampleWeight) -- a confirmed sale from
		// weeks ago still counts, discounted. The 14-day
		// hard window the tiered path keeps is what let
		// real ship estimates lapse.
		samples, ok := listingsOf(typeID)
		if !ok {
			return nil, nil // a hull's corpus is still to be mined
		}
		samples = append(samples, vanished[typeID]...)
		samples = append(samples, st.fulfilled[typeID]...)
		samplesByType[typeID] = dedupeSamplesByContract(samples)
	}

	// Classify each ship by SDE group and market-group tier so Special Edition,
	// unmarketable promo hulls, and non-Navy Faction Capitals never borrow
	// build-cost family factors from regular ships.
	families := make(map[int64]string, len(subjectIDs))
	shipLadders := make(map[int64]float64, len(subjectIDs))
	noBuildFallback := make(map[int64]bool)
	for _, typeID := range subjectIDs {
		families[typeID] = fmt.Sprintf("type:%d", typeID)
		shipLadders[typeID] = ladders[typeID]
	}
	if rows, err := app.queries.ListTVShipClassifications(ctx, subjectIDs); err == nil {
		for _, row := range rows {
			fam, forceLevel := classifyTVShipFamily(row.TypeID, row.GroupName, row.MarketGroupID, row.MarketPath)
			families[row.TypeID] = fam
			if forceLevel {
				shipLadders[row.TypeID] = 0
				noBuildFallback[row.TypeID] = true
			}
		}
	} else {
		logging.Errorf("true values: ship classifications: %v", err)
	}
	pricing := buildTVShipPricing(shipSubjects, shipLadders, samplesByType, families, now)

	rows := make([]db.TrueValue, 0, len(pending)+len(evidenceTypes))
	for _, list := range [][]int64{pending, evidenceTypes} {
		for _, typeID := range list {
			est, source, count, ok := pricing.price(typeID)
			if !ok {
				// Hulls move slowly: any sale on record, however old
				// the fit lets it be, speaks before an outside figure.
				if e, src, n, sold := rankEvidenceTiers(samplesByType[typeID], tvRuleAnySale, now); sold {
					est, source, count, ok = e, src, n, true
				}
			}
			row := db.TrueValue{
				TypeID:         typeID,
				BuildCost:      ladders[typeID],
				ComputedAt:     now,
				ProfileVersion: trueValueProfileVersion,
				SellSamples:    int64(count),
				SellSource:     source,
			}
			if ok {
				row.EstSell = sql.NullFloat64{Float64: est, Valid: true}
				// The fit's as-of is the hull's newest sample of the
				// tier that priced it, else of any tier, else now (a
				// family estimate made this pass).
				at := newestSampleAt(samplesByType[typeID], source)
				if at.IsZero() {
					for _, src := range []string{tvSampleFulfilled, tvSampleVanished, tvSampleListing} {
						if t := newestSampleAt(samplesByType[typeID], src); t.After(at) {
							at = t
						}
					}
				}
				if at.IsZero() {
					at = now
				}
				row.EstEvidenceAt = sql.NullTime{Time: at, Valid: true}
			}
			rows = append(rows, row)
		}
	}
	return rows, noBuildFallback
}

// tvStoredPricer prices a type from stored data alone, in the
// house order's sell side: The Forge's Mark, then the stored
// true-value estimated sell, then The Forge's Sell, then the
// stored build cost (a cost input to the netting arithmetic, quoted
// as nobody's price). CCP's published prices are never a price here.
// The contract sampler nets a fitted contract's other items out at
// these prices; ok=false when none of them knows the type, which
// rejects the sample rather than guessing.
type tvStoredPricer func(typeID int64) (float64, bool)

// tvMarketSell is The Forge's market tiers of the house order, per
// type, from the engine's ItemPrice: the estimated value (Mark) and the
// hub's best sell order (AskBest).
type tvMarketSell struct {
	worth, bestSell map[int64]float64
}

func tvStoredPricerFrom(market tvMarketSell, stored map[int64]db.TrueValue) tvStoredPricer {
	return func(typeID int64) (float64, bool) {
		if v := market.worth[typeID]; v > 0 {
			return v, true
		}
		tv, known := stored[typeID]
		if known {
			if est, ok := storedEstimate(tv); ok {
				return est, true
			}
		}
		if v := market.bestSell[typeID]; v > 0 {
			return v, true
		}
		if known && tv.BuildCost > 0 {
			return tv.BuildCost, true
		}
		return 0, false
	}
}

// ---------------------------------------------------------------------------
// Contracts: the sell-side signal for thin types, in three
// evidence tiers (schema 052). A contract is evidence only in
// context -- public contracts are full of scams, mislabels
// and bundled fits -- so every sample has to earn it: the
// item list must name the thin type cleanly (see
// tvContractSampleShape), and where a build-cost anchor
// exists the price must sit within its band. The listing
// tier's main source is the stored public-contract corpus,
// mined at evaluation time (corpusListingSamples), which
// also records the listings it accepts as observations. The
// public contract sweep owns every fetch of the public
// routes; the pass reads what it stored. A departed listing
// gets one exit probe (probeContractExits), which is how
// listings graduate to the vanished and fulfilled tiers the
// corpus, holding only live contracts, can never see leave. The tiers are the evidence's
// provenance and its weight: thin non-ship types price from
// the strongest tier holding two samples; thin ships feed
// every tier into the learned correction
// (truevalue_learn.go), confirmed sales weighted highest.
//
//   fulfilled -- contracts of linked characters that ESI
//     reports finished: certain sales, harvested from the
//     sync's own stores (harvestFulfilledSamples).
//   vanished -- public listings the corpus accepted and that
//     left before expiry: likely sold. An
//     issuer can delete a listing instead, so this tier is
//     probable, never certain, and is labelled that way.
//   listing -- live public listings: asks, as before.
// ---------------------------------------------------------------------------

const (
	// Below this a contract is parts and noise, not a thin
	// capital or collectible changing hands.
	tvContractMinPrice = 1_000_000
	// The band around build cost a price must sit inside to
	// count -- wide enough for real negotiation, far inside
	// the 10x-and-pray scam range.
	tvContractBandLow  = 0.2
	tvContractBandHigh = 5.0
	// A listing that disappears further than this before its
	// expiry did not merely expire: it sold or was withdrawn,
	// either way an exit the expiry cannot explain. Listings
	// vanishing inside the margin are inconclusive and are
	// forgotten instead of counted.
	tvContractVanishMargin = 24 * time.Hour
)

// tvPublicContractItem is one item row of a public contract,
// as the corpus stores it and ESI's items route answers it.
type tvPublicContractItem struct {
	TypeID     int64 `json:"type_id"`
	Quantity   int64 `json:"quantity"`
	IsIncluded bool  `json:"is_included"`
}

// purgeContractObservations is the observation store's
// housekeeping: a watched listing that expired without ever
// vanishing can never become evidence now, and an exited row
// is kept to the evidence retention horizon -- ship fits
// still count its sale, age-weighted, long after it leaves.
func (app *Application) purgeContractObservations(ctx context.Context, now time.Time) {
	if err := app.queries.PurgeTVContractObservations(ctx, db.PurgeTVContractObservationsParams{
		ExpiredBefore:    now.Add(-tvContractVanishMargin),
		VanishedBefore:   now.Add(-tvEvidenceRetention),
		BpVanishedBefore: now.Add(-tvBPEvidenceRetention),
	}); err != nil {
		logging.Errorf("true values: purge observations: %v", err)
	}
}

// syncBlueprintObservations keeps single-blueprint contract observations in
// sync with pub_contracts using zero ESI calls: a one-time backfill seeds
// currently stored live and vanished-before-expiry single-blueprint contracts,
// subsequent ticks ingest new arrivals incrementally by items_stored_at, and
// one bounded update marks departed-before-expiry contracts vanished.
func (app *Application) syncBlueprintObservations(ctx context.Context, now time.Time) {
	st, err := app.queries.GetMarketFetchState(ctx, tvBPObsCursorKind)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := app.queries.IngestTVBlueprintObservationsBackfill(ctx); err != nil {
			logging.Errorf("true values: blueprint backfill: %v", err)
			return
		}
		app.recordMarketFetchAt(ctx, tvBPObsCursorKind, fetchStateOK, "", now)
	case err != nil:
		logging.Errorf("true values: blueprint cursor: %v", err)
		return
	default:
		since := st.AttemptedAt.Add(-tvArrivalOverlap)
		if _, err := app.queries.IngestTVBlueprintObservationsSince(ctx, since); err != nil {
			logging.Errorf("true values: blueprint incremental ingest: %v", err)
			return
		}
		app.recordMarketFetchAt(ctx, tvBPObsCursorKind, fetchStateOK, "", now)
	}
	if _, err := app.queries.MarkTVBlueprintObservationsVanished(ctx); err != nil {
		logging.Errorf("true values: mark blueprint vanished: %v", err)
	}
}

// refreshBlueprintPrices runs the unified blueprint pricing pass at most
// once an hour, computing market_blueprint_prices (evidence-ranked medians)
// and blueprint_formula_inputs (precomputed per-type formula inputs), and
// patching the resident blueprintStore when LOW_RAM_MODE is off.
func (app *Application) refreshBlueprintPrices(ctx context.Context, now time.Time) int {
	if st, err := app.queries.GetMarketFetchState(ctx, tvBPPriceStampKind); err == nil && now.Sub(st.AttemptedAt) < tvBPPriceRefreshAge {
		return 0
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logging.Errorf("true values: blueprint prices stamp: %v", err)
		return 0
	}
	written, err := app.recomputeBlueprintPrices(ctx, now)
	if err != nil {
		logging.Errorf("true values: blueprint prices: %v", err)
		return 0
	}
	app.recordMarketFetchAt(ctx, tvBPPriceStampKind, fetchStateOK, "", now.UTC())
	if written > 0 {
		logging.Infof("true values: blueprint pricing updated %d rows", written)
	}
	return written
}

// recomputeBlueprintPrices computes and upserts market_blueprint_prices and
// blueprint_formula_inputs in bounded batches, writing only changed rows,
// pruning expired rows past 30 days, and refreshing blueprintStore in RAM.
func (app *Application) recomputeBlueprintPrices(ctx context.Context, now time.Time) (int, error) {
	now = now.UTC().Truncate(time.Microsecond)
	keepCutoff := now.Add(-tvBPAskKeepFor)

	// 1. Evidence-ranked blueprint variant medians from retained observations.
	existingRows, err := app.queries.ListAllMarketBlueprintPrices(ctx)
	if err != nil {
		return 0, fmt.Errorf("load existing blueprint prices: %w", err)
	}
	existing := make(map[pricing.BlueprintKey]db.MarketBlueprintPrice, len(existingRows))
	for _, r := range existingRows {
		k := pricing.BlueprintKey{
			TypeID: int32(r.TypeID), IsCopy: r.IsCopy, Runs: r.Runs, ME: r.Me, TE: r.Te,
		}
		existing[k] = r
	}

	// Evidence per variant, ranked by the same tiers as every type
	// (rankContractEvidence). A copy's observation also speaks for its
	// ME/TE-pooled variant (me = te = -1).
	obs, err := app.queries.ListTVObservationSamples(ctx, db.ListTVObservationSamplesParams{
		Blueprints: true, VanishedSince: now.Add(-tvBPEvidenceRetention), IncludeLive: true, AsOf: now,
	})
	if err != nil {
		return 0, fmt.Errorf("list blueprint evidence: %w", err)
	}
	byKey := make(map[pricing.BlueprintKey][]tvContractSample)
	for _, r := range obs {
		smp, ok := tvObservationSample(r)
		if !ok {
			continue
		}
		k := pricing.BlueprintKey{TypeID: int32(r.TypeID), IsCopy: r.IsCopy, Runs: r.Runs, ME: r.Me, TE: r.Te}
		byKey[k] = append(byKey[k], smp)
		if r.IsCopy {
			pooled := k
			pooled.ME, pooled.TE = -1, -1
			byKey[pooled] = append(byKey[pooled], smp)
		}
	}
	type bpEvidence struct {
		price    float64
		samples  int
		evidence string
	}
	fresh := make(map[pricing.BlueprintKey]bpEvidence, len(byKey))
	for k, samples := range byKey {
		est, source, n, ok := rankContractEvidence(samples, tvRuleBlueprint, now)
		if !ok || est <= 0 || math.IsNaN(est) || math.IsInf(est, 0) {
			continue
		}
		fresh[k] = bpEvidence{price: est, samples: n, evidence: tvEvidenceLevel(source)}
	}

	var toUpsert []pricing.BlueprintPriceRow
	finalPrices := make([]pricing.BlueprintPriceRow, 0, len(fresh)+len(existing))
	for k, c := range fresh {
		row := pricing.BlueprintPriceRow{
			Key:        k,
			Price:      c.price,
			Samples:    c.samples,
			Evidence:   c.evidence,
			ComputedAt: now,
		}
		old, hasOld := existing[k]
		if !hasOld || old.Price != c.price || old.Samples != int64(c.samples) ||
			old.Evidence != c.evidence || now.Sub(old.ComputedAt.UTC()) >= 24*time.Hour {
			toUpsert = append(toUpsert, row)
		} else {
			row.ComputedAt = old.ComputedAt.UTC()
		}
		finalPrices = append(finalPrices, row)
	}
	// Keep previously stored rows with their original computed_at up to 30 days
	// when fresh samples thin under the floor; older rows are pruned below.
	for k, old := range existing {
		if _, ok := fresh[k]; ok {
			continue
		}
		if !old.ComputedAt.UTC().Before(keepCutoff) {
			finalPrices = append(finalPrices, dbBlueprintPriceToPricing(old))
		}
	}

	written := 0
	for start := 0; start < len(toUpsert); start += sweepBatchSize {
		chunk := toUpsert[start:min(start+sweepBatchSize, len(toUpsert))]
		n := len(chunk)
		p := db.UpsertMarketBlueprintPricesParams{
			TypeIds:     make([]int64, n),
			IsCopies:    make([]bool, n),
			Runs:        make([]int32, n),
			Mes:         make([]int16, n),
			Tes:         make([]int16, n),
			Prices:      make([]float64, n),
			Samples:     make([]int64, n),
			Evidences:   make([]string, n),
			ComputedAts: make([]time.Time, n),
		}
		for i, r := range chunk {
			p.TypeIds[i] = int64(r.Key.TypeID)
			p.IsCopies[i] = r.Key.IsCopy
			p.Runs[i] = r.Key.Runs
			p.Mes[i] = r.Key.ME
			p.Tes[i] = r.Key.TE
			p.Prices[i] = r.Price
			p.Samples[i] = int64(r.Samples)
			p.Evidences[i] = r.Evidence
			p.ComputedAts[i] = r.ComputedAt
		}
		c, err := app.queries.UpsertMarketBlueprintPrices(ctx, p)
		if err != nil {
			return written, fmt.Errorf("upsert blueprint prices: %w", err)
		}
		written += int(c)
	}
	if pruned, err := app.queries.PruneMarketBlueprintPricesBefore(ctx, keepCutoff); err != nil {
		return written, fmt.Errorf("prune blueprint prices: %w", err)
	} else if pruned > 0 {
		written += int(pruned)
	}

	// 2. Precompute per-type blueprint formula inputs from SDE + market prices.
	formulaWritten, finalFormulas, err := app.recomputeBlueprintFormulaInputs(ctx, now)
	if err != nil {
		return written, err
	}
	written += formulaWritten

	// 3. Patch resident blueprintStore atomically when LOW_RAM_MODE is off.
	if !app.cfg.lowRAMMode && app.blueprintStore != nil {
		app.blueprintStore.replaceAll(finalPrices, finalFormulas)
	}
	return written, nil
}

func (app *Application) recomputeBlueprintFormulaInputs(ctx context.Context, now time.Time) (int, []pricing.BlueprintFormulaInput, error) {
	existingRows, err := app.queries.ListAllBlueprintFormulaInputs(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("load blueprint formula inputs: %w", err)
	}
	existing := make(map[int32]db.BlueprintFormulaInput, len(existingRows))
	for _, r := range existingRows {
		existing[int32(r.TypeID)] = r
	}

	bps, err := app.queries.ListSDEBlueprintsForPricing(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("list sde blueprints for pricing: %w", err)
	}
	if len(bps) == 0 {
		// SDE not imported yet: preserve any existing rows as stored.
		kept := make([]pricing.BlueprintFormulaInput, len(existingRows))
		for i, r := range existingRows {
			kept[i] = dbBlueprintFormulaToPricing(r)
		}
		return 0, kept, nil
	}

	matRows, err := app.queries.ListAllSDEBlueprintMaterialsForPricing(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("list sde blueprint materials: %w", err)
	}
	invRows, err := app.queries.ListAllSDEInventionRecipes(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("list sde invention recipes: %w", err)
	}
	invMatRows, err := app.queries.ListAllSDEInventionMaterials(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("list sde invention materials: %w", err)
	}

	matsByBP := make(map[int64][]db.SdeBlueprintMaterial, len(bps))
	for _, m := range matRows {
		matsByBP[m.BlueprintTypeID] = append(matsByBP[m.BlueprintTypeID], m)
	}
	invByProduct := make(map[int64][]db.SdeInvention, len(invRows))
	for _, r := range invRows {
		invByProduct[r.ProductTypeID] = append(invByProduct[r.ProductTypeID], r)
	}
	invMatsByT1 := make(map[int64][]db.SdeInventionMaterial, len(invRows))
	for _, m := range invMatRows {
		invMatsByT1[m.BlueprintTypeID] = append(invMatsByT1[m.BlueprintTypeID], m)
	}

	// Any-region BPO prices (Forge prioritized, then deepest near-order book).
	bpTypeIDs := make([]int64, len(bps))
	for i, bp := range bps {
		bpTypeIDs[i] = bp.BlueprintTypeID
	}
	bpoPriceByType := make(map[int64]float64, len(bps))
	for start := 0; start < len(bpTypeIDs); start += sweepBatchSize {
		chunk := bpTypeIDs[start:min(start+sweepBatchSize, len(bpTypeIDs))]
		rows, err := app.queries.ListAnyRegionMicrostructurePricesForTypes(ctx, chunk)
		if err != nil {
			return 0, nil, fmt.Errorf("any-region bpo prices: %w", err)
		}
		for _, r := range rows {
			if r.Mark > 0 {
				bpoPriceByType[r.TypeID] = r.Mark
			}
		}
	}

	// Forge ItemPrices for products, manufacturing materials, and invention datacores.
	forgeSeen := make(map[int64]bool, len(bps)*2)
	forgeIDs := make([]int64, 0, len(bps)*2)
	addForgeID := func(id int64) {
		if id > 0 && !forgeSeen[id] {
			forgeSeen[id] = true
			forgeIDs = append(forgeIDs, id)
		}
	}
	for _, bp := range bps {
		addForgeID(bp.ProductTypeID)
	}
	for _, m := range matRows {
		addForgeID(m.MaterialTypeID)
	}
	for _, m := range invMatRows {
		addForgeID(m.MaterialTypeID)
	}
	forgePrices, err := app.GetItemPrices(ctx, defaultMarketRegion, forgeIDs)
	if err != nil {
		return 0, nil, fmt.Errorf("forge item prices for blueprints: %w", err)
	}

	adjusted := make(map[int64]float64)
	if guide := app.storedGuidePrices(ctx); guide != nil {
		for id, p := range guide {
			if p.AdjustedPrice > 0 {
				adjusted[id] = p.AdjustedPrice
			}
		}
	}
	tvMap := app.storedTrueValues(ctx)

	forgeMark := func(typeID int64) float64 {
		ip, ok := forgePrices[typeID]
		if !ok {
			return 0
		}
		return ip.Mark
	}

	finalFormulas := make([]pricing.BlueprintFormulaInput, 0, len(bps))
	var toUpsert []pricing.BlueprintFormulaInput
	for _, bp := range bps {
		mats := matsByBP[bp.BlueprintTypeID]
		var eiv, bomCost float64
		bomOK := len(mats) > 0
		for _, m := range mats {
			if adj := adjusted[m.MaterialTypeID]; adj > 0 {
				eiv += float64(m.Quantity) * adj
			}
			mp := forgeMark(m.MaterialTypeID)
			if mp <= 0 && tvMap != nil {
				if tv, ok := tvMap[m.MaterialTypeID]; ok && tv.BuildCost > 0 {
					mp = tv.BuildCost
				}
			}
			if mp <= 0 {
				bomOK = false
			} else {
				bomCost += float64(m.Quantity) * mp
			}
		}

		copyTime := bp.CopyingTimeSeconds
		if copyTime <= 0 && bp.ManufacturingTimeSeconds > 0 {
			copyTime = int64(float64(bp.ManufacturingTimeSeconds) * 0.80)
		}
		resMETime := bp.ResearchMeTimeSeconds
		if resMETime <= 0 && bp.ManufacturingTimeSeconds > 0 {
			resMETime = int64(float64(bp.ManufacturingTimeSeconds) * 0.35)
		}
		resTETime := bp.ResearchTeTimeSeconds
		if resTETime <= 0 && bp.ManufacturingTimeSeconds > 0 {
			resTETime = int64(float64(bp.ManufacturingTimeSeconds) * 0.35)
		}

		bpoPrice := bpoPriceByType[bp.BlueprintTypeID]
		invRecs := invByProduct[bp.BlueprintTypeID]

		var (
			bpClass          = pricing.BPClassNone
			productNetMargin float64
			productLiquid    bool
			invExpectedCost  float64
			invBaseRuns      int32
		)
		switch {
		case len(invRecs) > 0:
			bpClass = pricing.BPClassT2Invented
			for _, ir := range invRecs {
				ims := invMatsByT1[ir.BlueprintTypeID]
				if len(ims) == 0 {
					continue
				}
				var dcCost float64
				dcOK := true
				for _, im := range ims {
					p := forgeMark(im.MaterialTypeID)
					if p <= 0 {
						dcOK = false
						break
					}
					dcCost += float64(im.Quantity) * p
				}
				if !dcOK || dcCost <= 0 {
					continue
				}
				prob := ir.Probability
				if prob <= 0 {
					prob = 0.22
				}
				cost := (dcCost / prob) + 0.02*eiv*0.06
				baseRuns := int32(min(max(ir.Runs, int64(1)), int64(math.MaxInt32)))
				if invExpectedCost == 0 || cost < invExpectedCost {
					invExpectedCost = cost
					invBaseRuns = baseRuns
				}
			}
		case bpoPrice > 0:
			bpClass = pricing.BPClassT1BPO
		case bp.ProductTypeID > 0:
			bpClass = pricing.BPClassDropMargin
			if prodIP, ok := forgePrices[bp.ProductTypeID]; ok && bomOK && bp.ProductQuantity > 0 &&
				prodIP.Source == pricing.SourceRegionMicrostructure &&
				(prodIP.Confidence == pricing.ConfidenceHigh || prodIP.Confidence == pricing.ConfidenceMedium) &&
				prodIP.DailyVolume14d >= 1 &&
				prodIP.SellNearOrders >= 5 {
				prodMark := prodIP.Mark
				netMargin := prodMark*float64(bp.ProductQuantity) - bomCost - 0.05*eiv
				if netMargin > 0 {
					productLiquid = true
					productNetMargin = netMargin
				}
			}
		}

		maxRuns := int32(min(max(bp.MaxProductionLimit, int64(0)), int64(math.MaxInt32)))
		next := pricing.BlueprintFormulaInput{
			TypeID:           int32(bp.BlueprintTypeID),
			BPClass:          bpClass,
			BPOPrice:         sanitizeFloat(bpoPrice),
			MaxRuns:          maxRuns,
			CopyTimeSec:      copyTime,
			ResMETimeSec:     resMETime,
			ResTETimeSec:     resTETime,
			EIV:              sanitizeFloat(eiv),
			ProductNetMargin: sanitizeFloat(productNetMargin),
			ProductLiquid:    productLiquid,
			InvExpectedCost:  sanitizeFloat(invExpectedCost),
			InvBaseRuns:      invBaseRuns,
			UpdatedAt:        now,
		}
		if old, hasOld := existing[next.TypeID]; hasOld && !blueprintFormulaChanged(old, next) {
			next.UpdatedAt = old.UpdatedAt.UTC()
		} else {
			toUpsert = append(toUpsert, next)
		}
		finalFormulas = append(finalFormulas, next)
	}

	written := 0
	for start := 0; start < len(toUpsert); start += sweepBatchSize {
		chunk := toUpsert[start:min(start+sweepBatchSize, len(toUpsert))]
		n := len(chunk)
		p := db.UpsertBlueprintFormulaInputsParams{
			TypeIds:           make([]int64, n),
			BpClasses:         make([]string, n),
			BpoPrices:         make([]float64, n),
			MaxRuns:           make([]int32, n),
			CopyTimeSecs:      make([]int64, n),
			ResMeTimeSecs:     make([]int64, n),
			ResTeTimeSecs:     make([]int64, n),
			Eivs:              make([]float64, n),
			ProductNetMargins: make([]float64, n),
			ProductLiquids:    make([]bool, n),
			InvExpectedCosts:  make([]float64, n),
			InvBaseRuns:       make([]int32, n),
			UpdatedAt:         now,
		}
		for i, f := range chunk {
			p.TypeIds[i] = int64(f.TypeID)
			p.BpClasses[i] = f.BPClass
			p.BpoPrices[i] = f.BPOPrice
			p.MaxRuns[i] = f.MaxRuns
			p.CopyTimeSecs[i] = f.CopyTimeSec
			p.ResMeTimeSecs[i] = f.ResMETimeSec
			p.ResTeTimeSecs[i] = f.ResTETimeSec
			p.Eivs[i] = f.EIV
			p.ProductNetMargins[i] = f.ProductNetMargin
			p.ProductLiquids[i] = f.ProductLiquid
			p.InvExpectedCosts[i] = f.InvExpectedCost
			p.InvBaseRuns[i] = f.InvBaseRuns
		}
		c, err := app.queries.UpsertBlueprintFormulaInputs(ctx, p)
		if err != nil {
			return written, nil, fmt.Errorf("upsert blueprint formula inputs: %w", err)
		}
		written += int(c)
	}
	return written, finalFormulas, nil
}

func blueprintFormulaChanged(old db.BlueprintFormulaInput, next pricing.BlueprintFormulaInput) bool {
	return old.BpClass != next.BPClass ||
		old.BpoPrice != next.BPOPrice ||
		old.MaxRuns != next.MaxRuns ||
		old.CopyTimeSec != next.CopyTimeSec ||
		old.ResMeTimeSec != next.ResMETimeSec ||
		old.ResTeTimeSec != next.ResTETimeSec ||
		old.Eiv != next.EIV ||
		old.ProductNetMargin != next.ProductNetMargin ||
		old.ProductLiquid != next.ProductLiquid ||
		old.InvExpectedCost != next.InvExpectedCost ||
		old.InvBaseRuns != next.InvBaseRuns
}

func sanitizeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// tvVanishedBeforeExpiry reports whether a listing seen gone
// at `now` disappeared too long before its expiry for the
// expiry itself to explain the exit.
func tvVanishedBeforeExpiry(now, expiresAt time.Time) bool {
	return now.Before(expiresAt.Add(-tvContractVanishMargin))
}

// The shapes tvContractSampleFor accepts.
const (
	tvContractShapeSingle     = "single"
	tvContractShapeFitted     = "fitted"
	tvContractShapeBPCopy     = "bp_copy"
	tvContractShapeBPResearch = "bp_research"
)

// tvContractSampleFor is the strict filter, run on a contract's
// item list: the shape test (tvContractSampleShape), plus the
// band around the subject's build cost. The fulfilled harvest
// admits samples through it; the stored-corpus miner runs the
// shape test alone and leaves
// banding to the estimate step, which is what lets contract
// evidence that flatly contradicts an anchor (or a type with
// no anchor at all) still be heard there.
func tvContractSampleFor(price float64, items []tvPublicContractItem, thinCosts map[int64]float64, ships map[int64]bool, priceOf tvStoredPricer) (typeID int64, unitPrice float64, shape string, ok bool) {
	subjects := make(map[int64]bool, len(thinCosts))
	for id := range thinCosts {
		subjects[id] = true
	}
	typeID, unitPrice, shape, ok = tvContractSampleShape(price, items, subjects, ships, priceOf)
	if !ok {
		return 0, 0, "", false
	}
	anchor := thinCosts[typeID]
	if unitPrice < tvContractBandLow*anchor || unitPrice > tvContractBandHigh*anchor {
		return 0, 0, "", false
	}
	return typeID, unitPrice, shape, true
}

// tvContractSampleShape judges a contract's structure alone.
// Two shapes earn a sample:
//
//   - single: the contract is exactly one thin type (a single
//     unit of it, for a ship hull).
//   - fitted: the contract carries exactly one unit of one
//     thin ship hull plus other items -- the way titans
//     actually trade, never bare. The other items are netted
//     out at their stored prices (priceOf) and the residual
//     is the hull's implied price. A second thin type aboard
//     makes the subject ambiguous and rejects the contract,
//     as does any item stored prices cannot value: the
//     residual must be arithmetic, never a guess.
//
// subjects is the thin set the subject must belong to.
func tvContractSampleShape(price float64, items []tvPublicContractItem, subjects map[int64]bool, ships map[int64]bool, priceOf tvStoredPricer) (typeID int64, unitPrice float64, shape string, ok bool) {
	byType := make(map[int64]int64)
	for _, it := range items {
		if !it.IsIncluded || it.Quantity <= 0 {
			continue
		}
		byType[it.TypeID] += it.Quantity
	}
	if len(byType) == 0 {
		return 0, 0, "", false
	}
	if len(byType) == 1 {
		for id, qty := range byType {
			if !subjects[id] {
				return 0, 0, "", false
			}
			if ships[id] && qty != 1 {
				return 0, 0, "", false
			}
			return id, price / float64(qty), tvContractShapeSingle, true
		}
	}
	// Fitted shape: one candidate hull, everything else
	// netted away.
	var hull int64
	for id, qty := range byType {
		if subjects[id] {
			if hull != 0 || !ships[id] || qty != 1 {
				return 0, 0, "", false
			}
			hull = id
		}
	}
	if hull == 0 {
		return 0, 0, "", false
	}
	net := 0.0
	for id, qty := range byType {
		if id == hull {
			continue
		}
		unit, priced := priceOf(id)
		if !priced {
			return 0, 0, "", false
		}
		net += unit * float64(qty)
	}
	return hull, price - net, tvContractShapeFitted, true
}

// ---------------------------------------------------------------------------
// Fulfilled contracts: the certain tier. The public corpus can
// only ever see asks; a sale is visible exactly once -- in
// the contract lists of the characters involved, which the
// sync already stores. A finished item_exchange contract
// whose item list the sampler accepts (single, or fitted with
// the fit netted out at stored prices) is a recorded sale of
// its thin subject at the sampled price. The samples are
// aggregate evidence only: they feed est-sell medians and are
// never displayed per user.
// ---------------------------------------------------------------------------

// tvFulfilledStatuses are ESI's completed-sale statuses: the
// contract ran to completion, as opposed to deleted,
// cancelled, rejected or expired outcomes, which say nothing
// about a price anyone paid.
var tvFulfilledStatuses = map[string]bool{
	"finished":            true,
	"finished_issuer":     true,
	"finished_contractor": true,
}

// harvestFulfilledSamples scans the contracts snapshots that
// changed since the last pass for finished sales of thin
// types and records them as certain-tier samples. A contract
// is harvested once; its sample then ages like any other.
func (app *Application) harvestFulfilledSamples(ctx context.Context, thinCosts map[int64]float64, ships map[int64]bool, priceOf tvStoredPricer, now time.Time) {
	st := &app.trueValuePass
	snaps, err := app.queries.ListSnapshotsByKind(ctx, esi.SnapContracts)
	if err != nil {
		logging.Errorf("true values: fulfilled harvest: list snapshots: %v", err)
		return
	}
	var bpIDs []int64
	var bpCompleted []time.Time
	seenBP := make(map[int64]bool)
	for _, snap := range snaps {
		if seen, ok := st.snapshotSeen[snap.CharacterID]; ok && seen.Equal(snap.FetchedAt) {
			continue
		}
		st.snapshotSeen[snap.CharacterID] = snap.FetchedAt
		var contracts esi.Contracts
		if err := json.Unmarshal([]byte(snap.Payload), &contracts); err != nil {
			continue
		}
		// Fulfilled sales whose items to read: one query per
		// snapshot reads them all.
		type fulfilledSale struct {
			c         esi.Contract
			completed time.Time
		}
		var due []fulfilledSale
		var dueIDs []int64
		for _, c := range contracts {
			completed := tvContractCompletedAt(c)
			if !completed.IsZero() && !completed.After(now) && now.Sub(completed) < tvBPEvidenceRetention &&
				tvFulfilledBlueprintSale(c, snap.CharacterID) && !seenBP[c.ContractID] {
				seenBP[c.ContractID] = true
				bpIDs = append(bpIDs, c.ContractID)
				bpCompleted = append(bpCompleted, completed)
			}
			if st.fulfilledSeen[c.ContractID] {
				continue
			}
			if !tvFulfilledSale(c, snap.CharacterID) {
				continue
			}
			if completed.IsZero() || now.Sub(completed) >= tvEvidenceRetention || completed.After(now) {
				continue
			}
			due = append(due, fulfilledSale{c, completed})
			dueIDs = append(dueIDs, c.ContractID)
		}
		payloads, err := app.contractDetailPayloads(ctx, dueIDs)
		if err != nil {
			logging.Errorf("true values: fulfilled harvest: contract items: %v", err)
			continue
		}
		for _, d := range due {
			c, completed := d.c, d.completed
			payload, ok := payloads[c.ContractID]
			if !ok {
				continue // items not warmed yet; a later snapshot vintage retries
			}
			var stored esi.ContractItems
			if err := json.Unmarshal([]byte(payload), &stored); err != nil {
				continue
			}
			items := make([]tvPublicContractItem, 0, len(stored))
			for _, it := range stored {
				items = append(items, tvPublicContractItem{TypeID: it.TypeID, Quantity: it.Quantity, IsIncluded: it.IsIncluded})
			}
			if typeID, unit, _, ok := tvContractSampleFor(c.Price, items, thinCosts, ships, priceOf); ok {
				st.fulfilled[typeID] = append(st.fulfilled[typeID], tvContractSample{
					price: unit, at: completed, source: tvSampleFulfilled, contractID: c.ContractID,
				})
				st.fulfilledSeen[c.ContractID] = true
				st.evidenceMoved = true
			}
		}
	}
	if len(bpIDs) > 0 {
		if _, err := app.queries.MarkTVBlueprintObservationsSold(ctx, db.MarkTVBlueprintObservationsSoldParams{
			ContractIds:  bpIDs,
			CompletedAts: bpCompleted,
		}); err != nil {
			logging.Errorf("true values: fulfilled blueprint harvest: %v", err)
		}
	}
}

// tvFulfilledBlueprintSale checks whether a linked character's finished
// contract is a positive-price item exchange they issued or accepted.
// Unlike thin-hull fulfilled sales, blueprint copies routinely trade
// below tvContractMinPrice.
func tvFulfilledBlueprintSale(c esi.Contract, characterID int64) bool {
	if c.Type != "item_exchange" || !tvFulfilledStatuses[c.Status] {
		return false
	}
	if c.Price <= 0 {
		return false
	}
	return c.IssuerID == characterID || c.AcceptorID == characterID
}

// tvFulfilledSale reports whether a synced contract is a
// completed sale our own user took part in: an item exchange
// ESI reports finished, with the snapshot's character as its
// issuer or its acceptor. Assignee-only visibility (a
// contract addressed to the character but sold between
// others) is not participation and does not count.
func tvFulfilledSale(c esi.Contract, characterID int64) bool {
	if c.Type != "item_exchange" || !tvFulfilledStatuses[c.Status] {
		return false
	}
	if c.Price < tvContractMinPrice {
		return false
	}
	return c.IssuerID == characterID || c.AcceptorID == characterID
}

// tvContractCompletedAt reads a finished contract's
// completion time, falling back to its acceptance time.
func tvContractCompletedAt(c esi.Contract) time.Time {
	for _, s := range []string{c.DateCompleted, c.DateAccepted} {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}
