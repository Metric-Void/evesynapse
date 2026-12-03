package app

// Unified pricing store (schema 205): resident in-memory indexes for Layer 2
// HistoryAnchor and Layer 3 ItemPrice snapshots when LOW_RAM_MODE=0, with
// bounded primary-key Postgres lookups when LOW_RAM_MODE=1 or before boot load.
//
// Page handlers never compute medians, anchors, or fallback chains on request
// paths: every ItemPrice is precomputed at ingest (history upsert, 5-minute
// order-book sweep, true-value pass, outside fallback poll) and read here.
//
// Dependency direction is strictly one-way: internal/pricing has zero app or
// truevalue imports, and truevalue_worker / market_fallback push materialized
// fallback rows into market_item_prices via materialize*ItemPrices.

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/esi"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

type pricingKey struct {
	regionID int64
	typeID   int64
}

// anchorStore holds Layer 2 HistoryAnchor snapshots in RAM (nil in LOW_RAM_MODE).
type anchorStore struct {
	mu      sync.RWMutex
	anchors map[pricingKey]pricing.HistoryAnchor
	// dirty records (regionID -> set of typeID) whose anchor changed since
	// that region's last Layer 3 sweep, so the next sweep updates them even
	// if their order book did not move.
	dirty  map[int64]map[int64]bool
	loaded atomic.Bool
}

func newAnchorStore() *anchorStore {
	return &anchorStore{
		anchors: make(map[pricingKey]pricing.HistoryAnchor),
		dirty:   make(map[int64]map[int64]bool),
	}
}

func (s *anchorStore) get(regionID, typeID int64) (pricing.HistoryAnchor, bool) {
	if s == nil {
		return pricing.HistoryAnchor{}, false
	}
	s.mu.RLock()
	a, ok := s.anchors[pricingKey{regionID: regionID, typeID: typeID}]
	s.mu.RUnlock()
	return a, ok
}

func (s *anchorStore) put(a pricing.HistoryAnchor, markDirty bool) {
	if s == nil {
		return
	}
	k := pricingKey{regionID: int64(a.RegionID), typeID: int64(a.TypeID)}
	s.mu.Lock()
	s.anchors[k] = a
	if markDirty {
		if s.dirty[k.regionID] == nil {
			s.dirty[k.regionID] = make(map[int64]bool)
		}
		s.dirty[k.regionID][k.typeID] = true
	}
	s.mu.Unlock()
}

func (s *anchorStore) putBatch(anchors []pricing.HistoryAnchor, markDirty bool) {
	if s == nil || len(anchors) == 0 {
		return
	}
	s.mu.Lock()
	for _, a := range anchors {
		k := pricingKey{regionID: int64(a.RegionID), typeID: int64(a.TypeID)}
		s.anchors[k] = a
		if markDirty {
			if s.dirty[k.regionID] == nil {
				s.dirty[k.regionID] = make(map[int64]bool)
			}
			s.dirty[k.regionID][k.typeID] = true
		}
	}
	s.mu.Unlock()
}

func (s *anchorStore) takeDirty(regionID int64) []int64 {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	set := s.dirty[regionID]
	delete(s.dirty, regionID)
	s.mu.Unlock()
	if len(set) == 0 {
		return nil
	}
	out := make([]int64, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	return out
}

func (s *anchorStore) regionMap(regionID int64) map[int64]pricing.HistoryAnchor {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	out := make(map[int64]pricing.HistoryAnchor)
	for k, a := range s.anchors {
		if k.regionID == regionID {
			out[k.typeID] = a
		}
	}
	s.mu.RUnlock()
	return out
}

// priceStore holds Layer 3 ItemPrice snapshots in RAM (nil in LOW_RAM_MODE).
type priceStore struct {
	mu     sync.RWMutex
	prices map[pricingKey]pricing.ItemPrice
	loaded atomic.Bool
}

func newPriceStore() *priceStore {
	return &priceStore{
		prices: make(map[pricingKey]pricing.ItemPrice),
	}
}

func (s *priceStore) patchMicrostructure(regionID int64, items []pricing.ItemPrice, gone []int64, full bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if full {
		for k, existing := range s.prices {
			if k.regionID == regionID && existing.Source == pricing.SourceRegionMicrostructure {
				delete(s.prices, k)
			}
		}
	} else {
		for _, typeID := range gone {
			k := pricingKey{regionID: regionID, typeID: typeID}
			if existing, ok := s.prices[k]; ok && existing.Source == pricing.SourceRegionMicrostructure {
				delete(s.prices, k)
			}
		}
	}
	for _, p := range items {
		k := pricingKey{regionID: int64(p.RegionID), typeID: int64(p.TypeID)}
		if existing, ok := s.prices[k]; ok && existing.Source == pricing.SourceContractHistory && p.NoMarket {
			// Preserve contract_history Sell/Mark/Source while refreshing live book telemetry,
			// capping Buy at contract Sell so stale history never inverts buy > sell.
			// The book does not bound a no-market value: a joke ask or a
			// lowball bid cannot drag it.
			merged := p
			merged.SellRef = existing.SellRef
			merged.Mark = existing.Mark
			if merged.SellRef > 0 && merged.BuyRef > merged.SellRef {
				if merged.RawBestBuy > 0 && merged.RawBestBuy <= merged.SellRef {
					merged.BuyRef = merged.RawBestBuy
				} else {
					merged.BuyRef = merged.SellRef
				}
			}
			merged.Confidence = existing.Confidence
			merged.Source = existing.Source
			merged.UpdatedAt = existing.UpdatedAt
			s.prices[k] = merged
			continue
		}
		s.prices[k] = p
	}
	s.mu.Unlock()
}

func (s *priceStore) patchFallback(items []pricing.ItemPrice, ownStaleCutoff time.Time) {
	if s == nil || len(items) == 0 {
		return
	}
	s.mu.Lock()
	for _, p := range items {
		k := pricingKey{regionID: int64(p.RegionID), typeID: int64(p.TypeID)}
		if existing, ok := s.prices[k]; ok {
			isOwn := existing.Source == pricing.SourceRegionMicrostructure || existing.Source == pricing.SourceHubMicrostructure
			switch p.Source {
			case pricing.SourceContractHistory:
				if isOwn && !existing.NoMarket {
					continue
				}
				merged := existing
				if p.BuyRef > 0 {
					merged.BuyRef = p.BuyRef
				}
				merged.SellRef = p.SellRef
				merged.Mark = p.Mark
				merged.NoMarket = true
				merged.Evidence = p.Evidence
				merged.Samples = p.Samples
				if merged.SellRef > 0 && merged.BuyRef > merged.SellRef {
					if merged.RawBestBuy > 0 && merged.RawBestBuy <= merged.SellRef {
						merged.BuyRef = merged.RawBestBuy
					} else {
						merged.BuyRef = merged.SellRef
					}
				}
				merged.Confidence = p.Confidence
				merged.Source = p.Source
				merged.UpdatedAt = p.UpdatedAt
				s.prices[k] = merged
				continue
			case pricing.SourceOutsideFallback:
				if existing.Source == pricing.SourceContractHistory {
					continue
				}
				// Our own row speaks while it is fresh or still carries
				// the item's real trades (HMid, kept until the history
				// expires): an outside aggregate never replaces our own
				// record of what the item sold for.
				if isOwn && (!existing.UpdatedAt.Before(ownStaleCutoff) || existing.HMid > 0) {
					continue
				}
			case pricing.SourceBuildCost:
				if existing.Source != pricing.SourceBuildCost {
					continue
				}
			}
		}
		s.prices[k] = p
	}
	s.mu.Unlock()
}

// pricingIndexRegionIDs lists the regions held in the resident anchorStore and
// priceStore when LOW_RAM_MODE is off: the five trade hubs, the Global PLEX
// market, and the aggregate regions.
func (app *Application) pricingIndexRegionIDs() []int64 {
	ids := append(marketHubRegionIDs(), globalMarketRegion)
	if !app.cfg.lowRAMMode {
		ids = append(ids, marketUniverseRegion, marketHubsRegion)
	}
	return ids
}

func (app *Application) isIndexedPricingRegion(regionID int64) bool {
	if marketHubRegion(regionID) || regionID == globalMarketRegion {
		return true
	}
	if !app.cfg.lowRAMMode && isMadeUpMarketRegion(regionID) {
		return true
	}
	return false
}

// loadPricingStores loads stored anchors and item prices into RAM once at
// worker startup when LOW_RAM_MODE is off.
func (app *Application) loadPricingStores(ctx context.Context) {
	if app.cfg.lowRAMMode || app.anchorStore == nil || app.priceStore == nil {
		return
	}
	regions := app.pricingIndexRegionIDs()
	if rows, err := app.queries.ListMarketHistoryAnchorsForRegions(ctx, regions); err != nil {
		logging.Warnf("pricing: boot load anchors: %v", err)
	} else {
		anchors := make([]pricing.HistoryAnchor, len(rows))
		for i, r := range rows {
			anchors[i] = dbAnchorToPricing(r)
		}
		app.anchorStore.putBatch(anchors, false)
		app.anchorStore.loaded.Store(true)
	}
	if rows, err := app.queries.ListMarketItemPricesForRegions(ctx, regions); err != nil {
		logging.Warnf("pricing: boot load item prices: %v", err)
	} else {
		app.priceStore.mu.Lock()
		for _, r := range rows {
			p := dbItemPriceToPricing(r)
			app.priceStore.prices[pricingKey{regionID: r.RegionID, typeID: r.TypeID}] = p
		}
		app.priceStore.mu.Unlock()
		app.priceStore.loaded.Store(true)
	}
	if app.blueprintStore != nil {
		bpRows, err1 := app.queries.ListAllMarketBlueprintPrices(ctx)
		fRows, err2 := app.queries.ListAllBlueprintFormulaInputs(ctx)
		if err1 != nil {
			logging.Warnf("pricing: boot load blueprint prices: %v", err1)
		}
		if err2 != nil {
			logging.Warnf("pricing: boot load blueprint formula inputs: %v", err2)
		}
		if err1 == nil && err2 == nil {
			pRows := make([]pricing.BlueprintPriceRow, len(bpRows))
			for i, r := range bpRows {
				pRows[i] = dbBlueprintPriceToPricing(r)
			}
			pFormulas := make([]pricing.BlueprintFormulaInput, len(fRows))
			for i, r := range fRows {
				pFormulas[i] = dbBlueprintFormulaToPricing(r)
			}
			app.blueprintStore.replaceAll(pRows, pFormulas)
		}
	}
}

// loadRegionAnchors returns the Layer 2 HistoryAnchor map for regionID (used
// during a 5-minute sweep). Normal mode reads O(1) from anchorStore; LOW_RAM_MODE
// performs a single region-scoped PK-range SELECT freed when the sweep returns.
func (app *Application) loadRegionAnchors(ctx context.Context, regionID int64) (map[int64]pricing.HistoryAnchor, error) {
	if !app.cfg.lowRAMMode && app.anchorStore != nil && app.anchorStore.loaded.Load() && app.isIndexedPricingRegion(regionID) {
		return app.anchorStore.regionMap(regionID), nil
	}
	rows, err := app.queries.ListMarketHistoryAnchorsByRegion(ctx, regionID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]pricing.HistoryAnchor, len(rows))
	for _, r := range rows {
		out[r.TypeID] = dbAnchorToPricing(r)
	}
	return out, nil
}

// storedForgeMarks returns The Forge's stored own-book Mark for typeIDs
// (region_microstructure rows only): from RAM when the resident store is
// loaded, else one bounded read. Ingest uses it as an outside reference.
func (app *Application) storedForgeMarks(ctx context.Context, typeIDs []int64) map[int64]float64 {
	out := make(map[int64]float64, len(typeIDs))
	if len(typeIDs) == 0 {
		return out
	}
	if !app.cfg.lowRAMMode && app.priceStore != nil && app.priceStore.loaded.Load() {
		app.priceStore.mu.RLock()
		for _, id := range typeIDs {
			if p, ok := app.priceStore.prices[pricingKey{regionID: defaultMarketRegion, typeID: id}]; ok && p.Source == pricing.SourceRegionMicrostructure && p.Mark > 0 {
				out[id] = p.Mark
			}
		}
		app.priceStore.mu.RUnlock()
		return out
	}
	rows, err := app.queries.ListMarketItemPricesForTypes(ctx, db.ListMarketItemPricesForTypesParams{
		RegionID: defaultMarketRegion, TypeIds: typeIDs,
	})
	if err != nil {
		logging.Warnf("pricing: forge marks: %v", err)
		return out
	}
	for _, r := range rows {
		if r.Source == pricing.SourceRegionMicrostructure && r.Mark > 0 {
			out[r.TypeID] = r.Mark
		}
	}
	return out
}

// GetItemPrice returns the canonical precomputed ItemPrice for one (region, type)
// pair. Zero calculation on request paths; serves O(1) from RAM when
// LOW_RAM_MODE=0 or via bounded PK lookup in LOW_RAM_MODE=1.
func (app *Application) GetItemPrice(ctx context.Context, regionID, typeID int64) (pricing.ItemPrice, bool) {
	m, err := app.GetItemPrices(ctx, regionID, []int64{typeID})
	if err != nil {
		return pricing.ItemPrice{}, false
	}
	p, ok := m[typeID]
	return p, ok
}

// GetItemPrices returns canonical precomputed ItemPrice rows for a bounded set
// of types in regionID, applying the strict labeled fallback order:
//
//	region_microstructure (or global PLEX 19000001)
//	-> hub_microstructure (The Forge)
//	-> contract_history (pre-materialized TrueValue est_sell)
//	-> outside_fallback (48h expiry checked)
//	-> stale own floor rule
//	-> build_cost
func (app *Application) GetItemPrices(ctx context.Context, regionID int64, typeIDs []int64) (map[int64]pricing.ItemPrice, error) {
	if regionID == 0 {
		regionID = defaultMarketRegion
	}
	seen := make(map[int64]bool, len(typeIDs))
	ids := make([]int64, 0, len(typeIDs))
	for _, id := range typeIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	out := make(map[int64]pricing.ItemPrice, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	now := time.Now().UTC()

	vt := app.regionVerifiedTimes(ctx, regionID, defaultMarketRegion, globalMarketRegion)

	// Fast O(1) RAM path when resident priceStore is loaded and region is indexed.
	if !app.cfg.lowRAMMode && app.priceStore != nil && app.priceStore.loaded.Load() && app.isIndexedPricingRegion(regionID) {
		app.priceStore.mu.RLock()
		for _, id := range ids {
			if p, ok := resolvePriceFromMap(app.priceStore.prices, regionID, id, now, vt); ok {
				out[id] = p
			}
		}
		app.priceStore.mu.RUnlock()
		app.enrichContractHistoryEvidence(ctx, out)
		return out, nil
	}

	// Bounded Postgres path (LOW_RAM_MODE=1, non-indexed outer region, or before boot load).
	regionRows, err := app.queries.ListMarketItemPricesForTypes(ctx, db.ListMarketItemPricesForTypesParams{
		RegionID: regionID, TypeIds: ids,
	})
	if err != nil {
		return nil, err
	}
	byKey := make(map[pricingKey]pricing.ItemPrice, len(regionRows)*2)
	for _, r := range regionRows {
		byKey[pricingKey{regionID: r.RegionID, typeID: r.TypeID}] = dbItemPriceToPricing(r)
	}

	// Identify types needing global PLEX or Forge hub/fallback resolution.
	var needFallback []int64
	for _, id := range ids {
		p, ok := byKey[pricingKey{regionID: regionID, typeID: id}]
		if ok && p.Source == pricing.SourceRegionMicrostructure && now.Sub(vt.lift(p).UpdatedAt) < pricing.OwnFreshWindow {
			continue
		}
		needFallback = append(needFallback, id)
	}
	if len(needFallback) > 0 && regionID != globalMarketRegion {
		if gRows, err := app.queries.ListMarketItemPricesForTypes(ctx, db.ListMarketItemPricesForTypesParams{
			RegionID: globalMarketRegion, TypeIds: needFallback,
		}); err == nil {
			for _, r := range gRows {
				byKey[pricingKey{regionID: r.RegionID, typeID: r.TypeID}] = dbItemPriceToPricing(r)
			}
		}
	}
	if len(needFallback) > 0 && regionID != defaultMarketRegion {
		if hRows, err := app.queries.ListMarketItemPricesForTypes(ctx, db.ListMarketItemPricesForTypesParams{
			RegionID: defaultMarketRegion, TypeIds: needFallback,
		}); err == nil {
			for _, r := range hRows {
				byKey[pricingKey{regionID: r.RegionID, typeID: r.TypeID}] = dbItemPriceToPricing(r)
			}
		}
	}

	for _, id := range ids {
		if p, ok := resolvePriceFromMap(byKey, regionID, id, now, vt); ok {
			out[id] = p
		}
	}
	// Bounded cold-start / fixture bootstrap: if any requested IDs have no
	// row in market_item_prices yet (e.g., first seconds after upgrading to
	// schema 205 before sweeps land, or tests seeding legacy tables directly),
	// perform a bounded PK lookup for ONLY the still-missing IDs.
	if len(out) < len(ids) {
		var stillMissing []int64
		for _, id := range ids {
			if _, ok := out[id]; !ok {
				stillMissing = append(stillMissing, id)
			}
		}
		if len(stillMissing) > 0 {
			boot, berr := app.bootstrapMissingItemPrices(ctx, regionID, stillMissing, now)
			if berr == nil {
				for id, p := range boot {
					out[id] = p
				}
			}
		}
	}
	app.enrichContractHistoryEvidence(ctx, out)
	return out, nil
}

// enrichContractHistoryEvidence fills Evidence on contract_history rows from
// storedTrueValues when market_item_prices did not carry it (e.g. cold boot or
// LOW_RAM_MODE=1 reads).
func (app *Application) enrichContractHistoryEvidence(ctx context.Context, out map[int64]pricing.ItemPrice) {
	var tvMap map[int64]db.TrueValue
	for id, p := range out {
		if p.Source == pricing.SourceContractHistory && (p.Evidence == "" || p.Samples == 0) {
			if tvMap == nil {
				tvMap = app.storedTrueValues(ctx)
			}
			if tv, ok := tvMap[id]; ok {
				if p.Evidence == "" {
					p.Evidence = tvEvidenceLevel(tv.SellSource)
				}
				p.Samples = int(tv.SellSamples)
			} else if p.Evidence == "" {
				p.Evidence = pricing.EvidenceEstimate
			}
			out[id] = p
		}
	}
}

// bootstrapMissingItemPrices resolves bounded fallback ItemPrices strictly for
// IDs absent from market_item_prices (never whole-table scans, never CCP guide
// average). Once sweeps and fallback workers materialize market_item_prices,
// this path is never entered.
func (app *Application) bootstrapMissingItemPrices(ctx context.Context, regionID int64, typeIDs []int64, now time.Time) (map[int64]pricing.ItemPrice, error) {
	out := make(map[int64]pricing.ItemPrice)
	if len(typeIDs) == 0 {
		return out, nil
	}
	packs, err := app.loadStatPacks(ctx, regionID, typeIDs)
	if err != nil {
		return out, err
	}
	for _, id := range typeIDs {
		sp := packs[id]
		if sp == nil {
			continue
		}
		var in pricing.FallbackInputs
		in.RegionID = int32(regionID)
		in.TypeID = int32(id)
		if sp.Own != nil {
			sell := sp.Own.BestSell
			if sp.Own.SellFar&farBestOutside != 0 {
				sell = 0
			}
			if sell <= 0 && sp.Own.TypicalSell > 0 {
				sell = sp.Own.TypicalSell
			}
			buy := sp.Own.TypicalBuy
			if sp.Own.BuyFar&farNoneInBand != 0 {
				buy = 0
			}
			mark := sell
			if sp.Own.Worth.Valid && sp.Own.Worth.Float64 > 0 {
				mark = sp.Own.Worth.Float64
			} else if sell > 0 && buy > 0 && buy >= 0.25*sell {
				mark = (sell + buy) / 2.0
			}
			if mark > 0 || sell > 0 || buy > 0 {
				// A row whose 7-day trades set its worth is traded even
				// before the longer volume average lands.
				dailyVol := sp.Own.AvgDailyVolume
				if dailyVol <= 0 {
					dailyVol = sp.Own.AvgVol7d
				}
				if sell <= 0 && mark > 0 {
					sell = mark
				}
				if buy > 0 && sell > 0 && buy > sell {
					buy = sell
				}
				src := pricing.SourceRegionMicrostructure
				if sp.Own.RegionID != regionID && sp.Own.RegionID != globalMarketRegion {
					src = pricing.SourceHubMicrostructure
				}
				ip := pricing.ItemPrice{
					RegionID:    int32(sp.Own.RegionID),
					TypeID:      int32(id),
					BuyRef:      buy,
					SellRef:     sell,
					Mark:        mark,
					RawBestBuy:  sp.Own.BestBuy,
					RawBestSell: sp.Own.BestSell,
					// Until the sweep writes the full row, the stats
					// row's best orders (real orders from our own
					// sweep) stand as the executable prices.
					AskBest:        sp.Own.BestSell,
					BidBest:        sp.Own.BestBuy,
					Ask:            sp.Own.BestSell,
					Bid:            sp.Own.BestBuy,
					HSell:          sp.Own.TypicalSell,
					HBuy:           sp.Own.TypicalBuy,
					HMid:           mark,
					FlowAlpha:      0.5,
					SellNearOrders: int(sp.Own.SellOrders),
					BuyNearOrders:  int(sp.Own.BuyOrders),
					DailyVolume14d: dailyVol,
					Confidence:     pricing.ConfidenceMedium,
					Source:         src,
					UpdatedAt:      ownVerifiedAt(sp.Own),
				}
				in.RegionMicro = &ip
			}
		}
		if sp.Estimate != nil {
			if est, ok := storedEstimate(*sp.Estimate); ok {
				cp := pricing.FromContractHistory(int32(regionID), int32(id), est, sp.Estimate.ComputedAt)
				cp.Evidence = tvEvidenceLevel(sp.Estimate.SellSource)
				in.ContractEst = &cp
			} else if sp.Estimate.BuildCost > 0 {
				cp := pricing.FromBuildCost(int32(regionID), int32(id), sp.Estimate.BuildCost, sp.Estimate.ComputedAt)
				in.BuildCost = &cp
			}
		}
		if sp.Fallback != nil && (sp.Fallback.FivepctSell > 0 || sp.Fallback.MedianBuy > 0) {
			cp := pricing.FromOutsideFallback(int32(regionID), int32(id), sp.Fallback.FivepctSell, sp.Fallback.MedianBuy, sp.Fallback.SourceAsof)
			in.OutsideFB = &cp
		}
		if p, ok := pricing.ResolveFallback(in, now); ok {
			out[id] = p
		}
	}
	return out, nil
}

// GetAllForgeItemPrices returns canonical Forge (+ Global PLEX) ItemPrices for
// whole-table background workers (such as repriceFittings or fit cost maps).
// Normal mode reads O(1) from resident priceStore; LOW_RAM_MODE reads directly
// from Postgres without retaining an un-gated RAM cache.
func (app *Application) GetAllForgeItemPrices(ctx context.Context) map[int64]pricing.ItemPrice {
	now := time.Now().UTC()
	vt := app.regionVerifiedTimes(ctx, defaultMarketRegion, globalMarketRegion)
	out := make(map[int64]pricing.ItemPrice)
	if !app.cfg.lowRAMMode && app.priceStore != nil && app.priceStore.loaded.Load() {
		app.priceStore.mu.RLock()
		ids := make(map[int64]bool)
		for k := range app.priceStore.prices {
			if k.regionID == defaultMarketRegion || k.regionID == globalMarketRegion {
				ids[k.typeID] = true
			}
		}
		for id := range ids {
			if p, ok := resolvePriceFromMap(app.priceStore.prices, defaultMarketRegion, id, now, vt); ok {
				out[id] = p
			}
		}
		app.priceStore.mu.RUnlock()
		if len(out) > 0 {
			return out
		}
	}
	byKey := make(map[pricingKey]pricing.ItemPrice)
	typeSet := make(map[int64]bool)
	for _, regID := range []int64{defaultMarketRegion, globalMarketRegion} {
		if rows, err := app.queries.ListMarketItemPricesByRegion(ctx, regID); err == nil {
			for _, r := range rows {
				byKey[pricingKey{regionID: r.RegionID, typeID: r.TypeID}] = dbItemPriceToPricing(r)
				typeSet[r.TypeID] = true
			}
		}
	}
	for id := range typeSet {
		if p, ok := resolvePriceFromMap(byKey, defaultMarketRegion, id, now, vt); ok {
			out[id] = p
		}
	}
	if len(out) > 0 {
		return out
	}
	// Cold-start / legacy fixture bootstrap when market_item_prices is empty.
	var ids []int64
	seen := map[int64]bool{}
	for _, regID := range []int64{defaultMarketRegion, globalMarketRegion} {
		if rows, err := regionStats(app.queries.ListMarketRegionStatsByRegion(ctx, regID)); err == nil {
			for _, r := range rows {
				if !seen[r.TypeID] {
					seen[r.TypeID] = true
					ids = append(ids, r.TypeID)
				}
			}
		}
	}
	if tvRows, err := app.queries.ListTrueValues(ctx); err == nil {
		for _, r := range tvRows {
			if !seen[r.TypeID] {
				seen[r.TypeID] = true
				ids = append(ids, r.TypeID)
			}
		}
	}
	if fbRows, err := app.queries.ListStatPackFallbackStats(ctx); err == nil {
		for _, r := range fbRows {
			if r.RegionID == defaultMarketRegion && !seen[r.TypeID] {
				seen[r.TypeID] = true
				ids = append(ids, r.TypeID)
			}
		}
	}
	if len(ids) > 0 {
		if boot, err := app.bootstrapMissingItemPrices(ctx, defaultMarketRegion, ids, now); err == nil {
			return boot
		}
	}
	return out
}

// pricingTierForItemPrice maps a canonical ItemPrice.Source onto EveSynapse's
// display tier constants.
func pricingTierForItemPrice(p pricing.ItemPrice, side string) string {
	switch p.Source {
	case pricing.SourceContractHistory:
		return module.AppraisalTierEstimate
	case pricing.SourceOutsideFallback:
		return module.AppraisalTierFallback
	case pricing.SourceBuildCost:
		return module.AppraisalTierBuildCost
	default:
		switch side {
		case module.AppraisalModeBuy:
			return module.AppraisalTierTypicalBuy
		case module.AppraisalModeSell:
			return module.AppraisalTierBestSell
		default:
			return module.AppraisalTierWorth
		}
	}
}

// resolvePriceFromMap applies the exact fallback precedence over precomputed
// ItemPrice rows already loaded in m (either RAM priceStore or bounded SQL map).
func resolvePriceFromMap(m map[pricingKey]pricing.ItemPrice, regionID, typeID int64, now time.Time, vt verifiedTimes) (pricing.ItemPrice, bool) {
	var in pricing.FallbackInputs
	in.RegionID = int32(regionID)
	in.TypeID = int32(typeID)

	assign := func(p pricing.ItemPrice, isLocal bool) {
		// An own row is as fresh as its region's last verified sweep.
		p = vt.lift(p)
		switch p.Source {
		case pricing.SourceRegionMicrostructure:
			if isLocal {
				cp := p
				in.RegionMicro = &cp
			} else if in.HubMicro == nil {
				cp := p
				in.HubMicro = &cp
			}
		case pricing.SourceHubMicrostructure:
			if in.HubMicro == nil {
				cp := p
				in.HubMicro = &cp
			}
		case pricing.SourceContractHistory:
			if in.ContractEst == nil {
				cp := p
				in.ContractEst = &cp
			}
		case pricing.SourceOutsideFallback:
			if in.OutsideFB == nil {
				cp := p
				in.OutsideFB = &cp
			}
		case pricing.SourceBuildCost:
			if in.BuildCost == nil {
				cp := p
				in.BuildCost = &cp
			}
		}
	}

	if p, ok := m[pricingKey{regionID: regionID, typeID: typeID}]; ok {
		assign(p, true)
	}
	// Global PLEX market (19000001) is the item's native market everywhere.
	if regionID != globalMarketRegion {
		if gp, ok := m[pricingKey{regionID: globalMarketRegion, typeID: typeID}]; ok {
			assign(gp, in.RegionMicro == nil)
		}
	}
	// Hub / Forge fallback for non-Forge regions.
	if regionID != defaultMarketRegion {
		if hp, ok := m[pricingKey{regionID: defaultMarketRegion, typeID: typeID}]; ok {
			assign(hp, false)
		}
	}
	return pricing.ResolveFallback(in, now)
}

// GetItemPricesByType returns precomputed ItemPrice rows across all regions
// for a single typeID (used by the Market item page region comparison strip).
func (app *Application) GetItemPricesByType(ctx context.Context, typeID int64) ([]pricing.ItemPrice, error) {
	rows, err := app.queries.ListMarketItemPricesByType(ctx, typeID)
	if err != nil {
		return nil, err
	}
	out := make([]pricing.ItemPrice, 0, len(rows))
	now := time.Now().UTC()
	for _, r := range rows {
		p := dbItemPriceToPricing(r)
		if p.Source == pricing.SourceOutsideFallback && now.Sub(p.UpdatedAt) >= pricing.OutsideFallbackHardExpiry {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// GetDailyPricesAtDate returns immutable historical ItemPrice snapshots for
// typeIDs on or before date (within a 14-day lookback window) for Killmail
// valuation. Checks regionID, then globalMarketRegion (PLEX), and for today's
// date before the 00:05 UTC snapshot runs falls back to live market_item_prices.
func (app *Application) GetDailyPricesAtDate(ctx context.Context, regionID int64, typeIDs []int64, date time.Time) (map[int64]pricing.ItemPrice, error) {
	if regionID == 0 {
		regionID = defaultMarketRegion
	}
	seen := make(map[int64]bool, len(typeIDs))
	ids := make([]int64, 0, len(typeIDs))
	for _, id := range typeIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	out := make(map[int64]pricing.ItemPrice, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	dayUTC := time.Date(date.UTC().Year(), date.UTC().Month(), date.UTC().Day(), 0, 0, 0, 0, time.UTC)
	minDate := dayUTC.AddDate(0, 0, -14)

	fillRegion := func(regID int64, want []int64) error {
		rows, err := app.queries.ListMarketItemPriceDailyAtDate(ctx, db.ListMarketItemPriceDailyAtDateParams{
			RegionID:  regID,
			TypeIds:   want,
			PriceDate: dayUTC,
			MinDate:   minDate,
		})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if _, exists := out[r.TypeID]; exists {
				continue
			}
			out[r.TypeID] = pricing.ItemPrice{
				RegionID:       int32(r.RegionID),
				TypeID:         int32(r.TypeID),
				BuyRef:         r.Buy,
				SellRef:        r.Sell,
				Mark:           r.Mark,
				HMid:           r.HMid,
				FlowAlpha:      r.FlowAlpha,
				DailyVolume14d: r.DailyVolume,
				Confidence:     r.Confidence,
				Source:         r.Source,
				UpdatedAt:      r.PriceDate,
			}
		}
		return nil
	}

	if err := fillRegion(regionID, ids); err != nil {
		return nil, err
	}
	var missing []int64
	for _, id := range ids {
		if _, ok := out[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 && regionID != globalMarketRegion {
		if err := fillRegion(globalMarketRegion, missing); err != nil {
			return nil, err
		}
	}
	// Re-check missing: for live kills on today's UTC date before the 00:05 UTC
	// rollup or for contract-only items (capitals/thin items), read canonical
	// ItemPrice so Killmails stay priced consistently.
	missing = missing[:0]
	for _, id := range ids {
		if _, ok := out[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		live, err := app.GetItemPrices(ctx, regionID, missing)
		if err != nil {
			return nil, err
		}
		for id, p := range live {
			out[id] = p
		}
	}
	return out, nil
}

// WalkBook executes a deterministic Layer 1 order-book walk for one item on
// side ("sell" to buy from asks, "buy" to sell into bids). Reads from held
// in-memory hubBook when LOW_RAM_MODE=0, or bounded top-25 market_book_orders
// (with min_volume) when LOW_RAM_MODE=1.
func (app *Application) WalkBook(ctx context.Context, regionID, typeID int64, side string, qty int64) (pricing.BookWalkResult, error) {
	res, err := app.WalkBooks(ctx, regionID, side, map[int64]int64{typeID: qty})
	if err != nil {
		return pricing.BookWalkResult{}, err
	}
	return res[typeID], nil
}

// WalkBooks executes Layer 1 order-book walks for a batch of items in regionID.
func (app *Application) WalkBooks(ctx context.Context, regionID int64, side string, qtys map[int64]int64) (map[int64]pricing.BookWalkResult, error) {
	if regionID == 0 {
		regionID = defaultMarketRegion
	}
	out := make(map[int64]pricing.BookWalkResult, len(qtys))
	if len(qtys) == 0 {
		return out, nil
	}
	typeIDs := make([]int64, 0, len(qtys))
	for id, q := range qtys {
		if id > 0 && q > 0 {
			typeIDs = append(typeIDs, id)
		}
	}
	if len(typeIDs) == 0 {
		return out, nil
	}
	isBuy := side == "buy"
	slices, err := app.loadPricingBookSlices(ctx, regionID, typeIDs, isBuy)
	if err != nil {
		return nil, err
	}
	// Both sides walk the hub's scope: the same orders the engine's Ask
	// and Bid read.
	targets := make(map[int64]pricing.BuyTarget, 2)
	for _, id := range typeIDs {
		sl := slices[id]
		reg := sl.sourceRegionID
		if reg == 0 {
			reg = regionID
		}
		t, ok := targets[reg]
		if !ok {
			t = app.buyWalkTarget(ctx, reg)
			targets[reg] = t
		}
		out[id] = pricing.WalkBook(sl.orders, side, qtys[id], t)
	}
	return out, nil
}

const maxOrderJumpRange = 40

// buyWalkTarget returns regionID's hub: its trading scope (HubSystems),
// its station, and a cached stargate distance lookup for buy-order reach
// checks. The engine's executable prices and every book walk use it, so
// both read the same orders. Non-hub and global regions return a zero
// target: the whole book counts.
func (app *Application) buyWalkTarget(ctx context.Context, regionID int64) pricing.BuyTarget {
	stationID := marketHubStations[regionID]
	systemID := marketHubSystems[regionID]
	if stationID == 0 && systemID == 0 {
		return pricing.BuyTarget{}
	}
	t := pricing.BuyTarget{
		StationID: stationID,
		SystemID:  systemID,
		Systems:   pricing.HubScope(regionID),
	}
	if dists := app.hubJumpDistances(ctx, systemID); dists != nil {
		t.JumpsFrom = func(sysID int64) (int, bool) {
			d, ok := dists[sysID]
			return d, ok
		}
	}
	return t
}

// hubJumpDistances returns stargate jump counts up to maxOrderJumpRange from
// hubSystemID, cached per hub system for the process's life. Returns nil when
// the SDE stargate table is empty.
func (app *Application) hubJumpDistances(ctx context.Context, hubSystemID int64) map[int64]int {
	if hubSystemID == 0 {
		return nil
	}
	app.gateGraphMu.Lock()
	if d, ok := app.hubJumps[hubSystemID]; ok {
		app.gateGraphMu.Unlock()
		return d
	}
	app.gateGraphMu.Unlock()

	graph := app.gateGraphLoad(ctx)
	if len(graph) == 0 {
		return nil
	}
	dists := map[int64]int{hubSystemID: 0}
	frontier := []int64{hubSystemID}
	for depth := 1; depth <= maxOrderJumpRange; depth++ {
		var next []int64
		for _, sys := range frontier {
			for _, nb := range graph[sys] {
				if _, seen := dists[nb]; seen {
					continue
				}
				dists[nb] = depth
				next = append(next, nb)
			}
		}
		if len(next) == 0 {
			break
		}
		frontier = next
	}
	app.gateGraphMu.Lock()
	if app.hubJumps == nil {
		app.hubJumps = make(map[int64]map[int64]int, len(marketHubSystems))
	}
	app.hubJumps[hubSystemID] = dists
	app.gateGraphMu.Unlock()
	return dists
}

// pricingBookSlice holds one side's best-first orders and metadata for walking.
type pricingBookSlice struct {
	orders         []pricing.Order
	asOf           time.Time
	sourceRegionID int64
	storedCap      bool
}

// loadPricingBookSlices reads best-first sorted pricing.Order slices and
// metadata for typeIDs on one side of regionID (falling back to
// globalMarketRegion for global types like PLEX). Uses heldHubBook in memory
// when available, else bounded Postgres market_book_orders (carrying min_volume).
func (app *Application) loadPricingBookSlices(ctx context.Context, regionID int64, typeIDs []int64, isBuy bool) (map[int64]pricingBookSlice, error) {
	out := make(map[int64]pricingBookSlice, len(typeIDs))
	if len(typeIDs) == 0 {
		return out, nil
	}
	loadReg := func(regID int64, want []int64) error {
		if hb := app.heldHubBook(regID); hb != nil {
			for _, id := range want {
				tb := hb.types[id]
				if tb == nil {
					continue
				}
				orders := bookOrdersToPricing(tb, isBuy)
				if len(orders) > 0 {
					out[id] = pricingBookSlice{
						orders:         orders,
						asOf:           hb.sweptAt,
						sourceRegionID: regID,
					}
				}
			}
			return nil
		}
		var flag int64
		if isBuy {
			flag = 1
		}
		rows, err := app.queries.ListMarketBookSideOrdersForTypes(ctx, db.ListMarketBookSideOrdersForTypesParams{
			RegionID:   regID,
			TypeIds:    want,
			IsBuyOrder: flag,
		})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if r.Price <= 0 || r.VolumeRemain <= 0 {
				continue
			}
			minVol := r.MinVolume
			if minVol <= 0 {
				minVol = 1
			}
			sl := out[r.TypeID]
			sl.orders = append(sl.orders, pricing.Order{
				Price:        r.Price,
				VolumeRemain: r.VolumeRemain,
				MinVolume:    minVol,
				LocationID:   r.LocationID,
				SystemID:     r.SystemID,
				Range:        r.OrderRange,
				IsBuy:        isBuy,
			})
			if r.UpdatedAt.After(sl.asOf) {
				sl.asOf = r.UpdatedAt
			}
			sl.sourceRegionID = regID
			sl.storedCap = true
			out[r.TypeID] = sl
		}
		return nil
	}

	if err := loadReg(regionID, typeIDs); err != nil {
		return nil, err
	}
	if regionID != globalMarketRegion {
		var missing []int64
		for _, id := range typeIDs {
			if len(out[id].orders) == 0 {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			if err := loadReg(globalMarketRegion, missing); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// loadPricingBookOrders reads best-first sorted pricing.Order slices for
// typeIDs on one side of regionID.
// bookOrdersToPricing converts one side of a typeBook into best-first
// pricing.Order slices (sells ascending, buys descending).
func bookOrdersToPricing(tb *typeBook, isBuy bool) []pricing.Order {
	if tb == nil {
		return nil
	}
	if !isBuy {
		if len(tb.sells) == 0 {
			return nil
		}
		out := make([]pricing.Order, len(tb.sells))
		for i, o := range tb.sells {
			minVol := o.MinVolume
			if minVol <= 0 {
				minVol = 1
			}
			out[i] = pricing.Order{
				Price:        o.Price,
				VolumeRemain: o.VolumeRemain,
				MinVolume:    minVol,
				Duration:     o.Duration,
				LocationID:   o.LocationID,
				SystemID:     o.SystemID,
				Range:        orderRanges[o.Range],
				IsBuy:        false,
			}
		}
		return out
	}
	n := len(tb.buys)
	if n == 0 {
		return nil
	}
	out := make([]pricing.Order, n)
	for i := 0; i < n; i++ {
		o := tb.buys[n-1-i]
		minVol := o.MinVolume
		if minVol <= 0 {
			minVol = 1
		}
		out[i] = pricing.Order{
			Price:        o.Price,
			VolumeRemain: o.VolumeRemain,
			MinVolume:    minVol,
			Duration:     o.Duration,
			LocationID:   o.LocationID,
			SystemID:     o.SystemID,
			Range:        orderRanges[o.Range],
			IsBuy:        true,
		}
	}
	return out
}

// materializeFallbackItemPrices persists pre-resolved fallback rows
// (contract_history, outside_fallback, build_cost) into market_item_prices
// without clobbering fresh region_microstructure or hub_microstructure rows,
// and patches the resident priceStore when LOW_RAM_MODE is off.
func (app *Application) materializeFallbackItemPrices(ctx context.Context, regionID int64, items []pricing.ItemPrice, now time.Time) error {
	if len(items) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	// Our own rows are stale only once the region's sweep is (an unchanged
	// row was verified by the last sweep): while it runs, none is.
	ownStaleCutoff := app.ownStaleCutoff(ctx, regionID, now)
	// The region's sweep writes these rows inside its own transaction
	// under this lock: taking it keeps the two from locking rows in
	// opposite orders (a deadlock on a full rewrite).
	lock := app.regionStatLock(regionID)
	lock.Lock()
	defer lock.Unlock()
	for start := 0; start < len(items); start += sweepBatchSize {
		chunk := items[start:min(start+sweepBatchSize, len(items))]
		n := len(chunk)
		p := db.UpsertMarketItemPricesFallbackParams{
			RegionID:       regionID,
			TypeIds:        make([]int64, n),
			Buys:           make([]float64, n),
			Sells:          make([]float64, n),
			Marks:          make([]float64, n),
			Confidences:    make([]string, n),
			Sources:        make([]string, n),
			UpdatedAts:     make([]time.Time, n),
			OwnStaleCutoff: ownStaleCutoff,
		}
		for i, it := range chunk {
			p.TypeIds[i] = int64(it.TypeID)
			p.Buys[i] = it.BuyRef
			p.Sells[i] = it.SellRef
			p.Marks[i] = it.Mark
			p.Confidences[i] = it.Confidence
			p.Sources[i] = it.Source
			ts := it.UpdatedAt
			if ts.IsZero() {
				ts = now
			}
			p.UpdatedAts[i] = ts
		}
		if err := app.queries.UpsertMarketItemPricesFallback(ctx, p); err != nil {
			return err
		}
	}
	if app.priceStore != nil {
		app.priceStore.patchFallback(items, ownStaleCutoff)
	}
	return nil
}

// eachItemPriceRegion runs fn for every region market_item_prices holds
// rows for, one region at a time under that region's sweep lock: the
// sweep writes a region's rows inside its own transaction under the same
// lock, so a maintenance write never interleaves with it and the two can
// never lock rows in opposite orders.
func (app *Application) eachItemPriceRegion(ctx context.Context, fn func(regionID int64)) {
	regions, err := app.queries.ListMarketItemPriceRegions(ctx)
	if err != nil {
		logging.Errorf("pricing: list item price regions: %v", err)
		return
	}
	for _, regionID := range regions {
		if ctx.Err() != nil {
			return
		}
		lock := app.regionStatLock(regionID)
		lock.Lock()
		fn(regionID)
		lock.Unlock()
	}
}

// clearStaleContractHistoryPrices removes or demotes contract_history rows in
// market_item_prices (and the resident priceStore) whose true_values estimate
// has been withdrawn or invalidated.
func (app *Application) clearStaleContractHistoryPrices(ctx context.Context) {
	app.eachItemPriceRegion(ctx, func(regionID int64) {
		if err := app.queries.DeleteEmptyStaleContractHistoryPrices(ctx, regionID); err != nil {
			logging.Errorf("pricing: delete empty stale contract_history in region %d: %v", regionID, err)
		}
		if err := app.queries.ClearStaleContractHistoryPrices(ctx, regionID); err != nil {
			logging.Errorf("pricing: clear stale contract_history in region %d: %v", regionID, err)
		}
	})
	if app.priceStore == nil {
		return
	}
	tvRows, err := app.queries.ListTrueValues(ctx)
	if err != nil {
		logging.Errorf("pricing: reload true_values for stale contract cleanup: %v", err)
		return
	}
	validEst := make(map[int64]bool, len(tvRows))
	for _, row := range tvRows {
		if _, ok := storedEstimate(row); ok {
			validEst[row.TypeID] = true
		}
	}
	app.priceStore.mu.Lock()
	for k, p := range app.priceStore.prices {
		if p.Source != pricing.SourceContractHistory || validEst[k.typeID] {
			continue
		}
		if p.RawBestSell <= 0 && p.RawBestBuy <= 0 {
			delete(app.priceStore.prices, k)
			continue
		}
		p.SellRef = p.RawBestSell
		p.Mark = p.RawBestSell
		p.BuyRef = p.RawBestBuy
		p.Source = pricing.SourceRegionMicrostructure
		p.Confidence = pricing.ConfidenceLow
		app.priceStore.prices[k] = p
	}
	app.priceStore.mu.Unlock()
}

// deleteBuildCostItemPrices removes materialized build_cost rows for ship
// classes whose SDE recipes do not reflect market value.
func (app *Application) deleteBuildCostItemPrices(ctx context.Context, typeIDs []int64) {
	if len(typeIDs) == 0 {
		return
	}
	app.eachItemPriceRegion(ctx, func(regionID int64) {
		if err := app.queries.DeleteBuildCostItemPricesForTypes(ctx, db.DeleteBuildCostItemPricesForTypesParams{RegionID: regionID, TypeIds: typeIDs}); err != nil {
			logging.Errorf("pricing: delete build_cost fallback rows in region %d: %v", regionID, err)
		}
	})
	if app.priceStore == nil {
		return
	}
	skip := make(map[int64]bool, len(typeIDs))
	for _, id := range typeIDs {
		skip[id] = true
	}
	app.priceStore.mu.Lock()
	for k, p := range app.priceStore.prices {
		if p.Source == pricing.SourceBuildCost && skip[k.typeID] {
			delete(app.priceStore.prices, k)
		}
	}
	app.priceStore.mu.Unlock()
}

// syncTrueValueItemPrices runs once at worker boot (in both normal and
// LOW_RAM_MODE=1) to clear unbacked buy-only Fair Marks, clear expired (>90d)
// history-only carry-forwards, clear withdrawn contract_history rows, and
// ensure every stored true_values contract estimate upgrades thin/buy-only
// regional rows (Titans, Supercarriers, Alliance Tournament ships) in
// market_item_prices.
func (app *Application) syncTrueValueItemPrices(ctx context.Context) {
	now := time.Now().UTC()
	anchorCutoff := now.AddDate(0, 0, -int(pricing.MaxAnchorCarryDays))
	app.eachItemPriceRegion(ctx, func(regionID int64) {
		if err := app.queries.ClearBuyOnlyUnbackedMarks(ctx, regionID); err != nil {
			logging.Errorf("pricing: clear buy-only marks in region %d: %v", regionID, err)
		}
		if err := app.queries.ClearExpiredHistoryOnlyPrices(ctx, db.ClearExpiredHistoryOnlyPricesParams{RegionID: regionID, CutoffDate: anchorCutoff}); err != nil {
			logging.Errorf("pricing: clear expired history-only prices in region %d: %v", regionID, err)
		}
	})
	if app.priceStore != nil {
		app.priceStore.mu.Lock()
		for k, p := range app.priceStore.prices {
			if p.Source != pricing.SourceRegionMicrostructure && p.Source != pricing.SourceHubMicrostructure {
				continue
			}
			if p.SellRef <= 0 && p.HMid <= 0 && p.Mark > 0 {
				p.Mark = 0
				app.priceStore.prices[k] = p
			}
			if p.RawBestSell <= 0 && (p.SellRef > 0 || p.Mark > 0 || p.HMid > 0) && app.anchorStore != nil {
				if a, ok := app.anchorStore.get(k.regionID, k.typeID); ok && !a.LastHistoryDate.IsZero() && a.LastHistoryDate.Before(anchorCutoff) {
					p.SellRef = 0
					p.Mark = 0
					p.BuyRef = p.RawBestBuy
					p.HSell = 0
					p.HBuy = 0
					p.HMid = 0
					app.priceStore.prices[k] = p
				}
			}
		}
		app.priceStore.mu.Unlock()
	}
	app.clearStaleContractHistoryPrices(ctx)
	rows, err := app.queries.ListTrueValues(ctx)
	if err != nil {
		logging.Errorf("pricing: load true_values for handoff: %v", err)
		return
	}
	typeIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		typeIDs = append(typeIDs, row.TypeID)
	}
	noBuildFallback := make(map[int64]bool)
	var noBuildIDs []int64
	if len(typeIDs) > 0 {
		if classRows, err := app.queries.ListTVShipClassifications(ctx, typeIDs); err == nil {
			for _, cr := range classRows {
				if _, forceLevel := classifyTVShipFamily(cr.TypeID, cr.GroupName, cr.MarketGroupID, cr.MarketPath); forceLevel {
					noBuildFallback[cr.TypeID] = true
					noBuildIDs = append(noBuildIDs, cr.TypeID)
				}
			}
		} else {
			logging.Errorf("pricing: classify true_values ships: %v", err)
		}
	}
	if len(noBuildIDs) > 0 {
		app.deleteBuildCostItemPrices(ctx, noBuildIDs)
	}
	var items []pricing.ItemPrice
	for _, row := range rows {
		ts := row.ComputedAt
		if ts.IsZero() {
			ts = now
		}
		if est, ok := storedEstimate(row); ok {
			items = append(items, pricing.FromContractHistory(int32(defaultMarketRegion), int32(row.TypeID), est, ts))
		} else if row.BuildCost > 0 && !noBuildFallback[row.TypeID] {
			items = append(items, pricing.FromBuildCost(int32(defaultMarketRegion), int32(row.TypeID), row.BuildCost, ts))
		}
	}
	if len(items) > 0 {
		if err := app.materializeFallbackItemPrices(ctx, defaultMarketRegion, items, now); err != nil {
			logging.Errorf("pricing: sync true_values handoff: %v", err)
		}
	}
}

// upsertHistoryAnchorsTx batch-upserts Layer 2 HistoryAnchor rows inside an
// existing transaction.
func upsertHistoryAnchorsTx(ctx context.Context, qtx *db.Queries, regionID int64, anchors []pricing.HistoryAnchor, now time.Time) error {
	if len(anchors) == 0 {
		return nil
	}
	sort.Slice(anchors, func(i, j int) bool { return anchors[i].TypeID < anchors[j].TypeID })
	for start := 0; start < len(anchors); start += sweepBatchSize {
		chunk := anchors[start:min(start+sweepBatchSize, len(anchors))]
		n := len(chunk)
		p := db.UpsertMarketHistoryAnchorsParams{
			RegionID:     regionID,
			TypeIds:      make([]int64, n),
			HSells:       make([]float64, n),
			HBuys:        make([]float64, n),
			HMids:        make([]float64, n),
			MadLogSells:  make([]float64, n),
			MadLogBuys:   make([]float64, n),
			DailyVolumes: make([]float64, n),
			FlowAlphas:   make([]float64, n),
			RecentHighs:  make([]float64, n),
			RecentLows:   make([]float64, n),
			LastDates:    make([]time.Time, n),
			UpdatedAt:    now.UTC(),
			TradePoses:   make([]float64, n),
		}
		for i, a := range chunk {
			p.TypeIds[i] = int64(a.TypeID)
			p.HSells[i] = a.HSell
			p.HBuys[i] = a.HBuy
			p.HMids[i] = a.HMid
			p.MadLogSells[i] = a.MadLogSell
			p.MadLogBuys[i] = a.MadLogBuy
			p.DailyVolumes[i] = a.DailyVolume14d
			p.FlowAlphas[i] = a.FlowAlpha
			p.RecentHighs[i] = a.RecentHigh2d
			p.RecentLows[i] = a.RecentLow2d
			p.LastDates[i] = a.LastHistoryDate
			p.TradePoses[i] = a.TradePos
		}
		if err := qtx.UpsertMarketHistoryAnchors(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// upsertItemPricesTx batch-upserts Layer 3 ItemPrice rows inside an existing
// sweep transaction.
func upsertItemPricesTx(ctx context.Context, qtx *db.Queries, regionID int64, items []pricing.ItemPrice, now time.Time) error {
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].TypeID < items[j].TypeID })
	for start := 0; start < len(items); start += sweepBatchSize {
		chunk := items[start:min(start+sweepBatchSize, len(items))]
		n := len(chunk)
		p := db.UpsertMarketItemPricesParams{
			RegionID:       regionID,
			TypeIds:        make([]int64, n),
			Buys:           make([]float64, n),
			Sells:          make([]float64, n),
			Marks:          make([]float64, n),
			RawBestBuys:    make([]float64, n),
			RawBestSells:   make([]float64, n),
			AskBests:       make([]float64, n),
			BidBests:       make([]float64, n),
			Asks:           make([]float64, n),
			Bids:           make([]float64, n),
			AskNearVols:    make([]int64, n),
			BidNearVols:    make([]int64, n),
			AskNearOrders:  make([]int32, n),
			BidNearOrders:  make([]int32, n),
			HSells:         make([]float64, n),
			HBuys:          make([]float64, n),
			HMids:          make([]float64, n),
			FlowAlphas:     make([]float64, n),
			SellTrusts:     make([]float64, n),
			BuyTrusts:      make([]float64, n),
			SellNearOrders: make([]int32, n),
			BuyNearOrders:  make([]int32, n),
			DailyVolumes:   make([]float64, n),
			Confidences:    make([]string, n),
			Sources:        make([]string, n),
			NoMarkets:      make([]bool, n),
			Seededs:        make([]bool, n),
			UpdatedAt:      now.UTC(),
		}
		for i, it := range chunk {
			p.TypeIds[i] = int64(it.TypeID)
			p.Buys[i] = it.BuyRef
			p.Sells[i] = it.SellRef
			p.Marks[i] = it.Mark
			p.RawBestBuys[i] = it.RawBestBuy
			p.RawBestSells[i] = it.RawBestSell
			p.AskBests[i] = it.AskBest
			p.BidBests[i] = it.BidBest
			p.Asks[i] = it.Ask
			p.Bids[i] = it.Bid
			p.AskNearVols[i] = it.AskNearVol
			p.BidNearVols[i] = it.BidNearVol
			p.AskNearOrders[i] = int32(it.AskNearOrders)
			p.BidNearOrders[i] = int32(it.BidNearOrders)
			p.HSells[i] = it.HSell
			p.HBuys[i] = it.HBuy
			p.HMids[i] = it.HMid
			p.FlowAlphas[i] = it.FlowAlpha
			p.SellTrusts[i] = it.SellTrust
			p.BuyTrusts[i] = it.BuyTrust
			p.SellNearOrders[i] = int32(it.SellNearOrders)
			p.BuyNearOrders[i] = int32(it.BuyNearOrders)
			p.DailyVolumes[i] = it.DailyVolume14d
			p.Confidences[i] = it.Confidence
			p.Sources[i] = it.Source
			p.NoMarkets[i] = it.NoMarket
			p.Seededs[i] = it.Seeded
		}
		if err := qtx.UpsertMarketItemPrices(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func histDaysToPricingBars(days []histDay) []pricing.HistoryBar {
	if len(days) == 0 {
		return nil
	}
	out := make([]pricing.HistoryBar, len(days))
	for i, d := range days {
		out[i] = pricing.HistoryBar{
			Date:       time.Unix(int64(d.date)*86400, 0).UTC(),
			Average:    d.average,
			Highest:    d.highest,
			Lowest:     d.lowest,
			Volume:     d.volume,
			OrderCount: int64(d.orders),
		}
	}
	return out
}

func esiHistoryToPricingBars(rows []esi.MarketHistoryDay) []pricing.HistoryBar {
	if len(rows) == 0 {
		return nil
	}
	out := make([]pricing.HistoryBar, 0, len(rows))
	for _, r := range rows {
		t, err := time.Parse(time.DateOnly, r.Date)
		if err != nil {
			continue
		}
		out = append(out, pricing.HistoryBar{
			Date:       t.UTC(),
			Average:    r.Average,
			Highest:    r.Highest,
			Lowest:     r.Lowest,
			Volume:     r.Volume,
			OrderCount: r.OrderCount,
		})
	}
	return out
}

func dbHistoryToPricingBars(rows []db.MarketHistory) []pricing.HistoryBar {
	if len(rows) == 0 {
		return nil
	}
	out := make([]pricing.HistoryBar, 0, len(rows))
	for _, r := range rows {
		t, err := time.Parse(time.DateOnly, r.Date)
		if err != nil {
			continue
		}
		out = append(out, pricing.HistoryBar{
			Date:       t.UTC(),
			Average:    r.Average,
			Highest:    r.Highest,
			Lowest:     r.Lowest,
			Volume:     r.Volume,
			OrderCount: r.OrderCount,
		})
	}
	return out
}

func dbAnchorToPricing(r db.MarketHistoryAnchor) pricing.HistoryAnchor {
	return pricing.HistoryAnchor{
		RegionID:        int32(r.RegionID),
		TypeID:          int32(r.TypeID),
		HSell:           r.HSell,
		HBuy:            r.HBuy,
		HMid:            r.HMid,
		MadLogSell:      r.MadLogSell,
		MadLogBuy:       r.MadLogBuy,
		DailyVolume14d:  r.DailyVolume14d,
		FlowAlpha:       r.FlowAlpha,
		TradePos:        r.TradePos,
		RecentHigh2d:    r.RecentHigh2d,
		RecentLow2d:     r.RecentLow2d,
		LastHistoryDate: r.LastHistoryDate.UTC(),
		UpdatedAt:       r.UpdatedAt.UTC(),
	}
}

func dbItemPriceToPricing(r db.MarketItemPrice) pricing.ItemPrice {
	var evidence string
	switch r.Source {
	case pricing.SourceRegionMicrostructure, pricing.SourceHubMicrostructure:
		evidence = pricing.EvidenceOrderBook
	case pricing.SourceOutsideFallback, pricing.SourceBuildCost:
		evidence = pricing.EvidenceEstimate
	}
	return pricing.ItemPrice{
		RegionID:       int32(r.RegionID),
		TypeID:         int32(r.TypeID),
		BuyRef:         r.Buy,
		SellRef:        r.Sell,
		Mark:           r.Mark,
		RawBestBuy:     r.RawBestBuy,
		RawBestSell:    r.RawBestSell,
		AskBest:        r.AskBest,
		BidBest:        r.BidBest,
		Ask:            r.Ask,
		Bid:            r.Bid,
		AskNearVol:     r.AskNearVol,
		BidNearVol:     r.BidNearVol,
		AskNearOrders:  int(r.AskNearOrders),
		BidNearOrders:  int(r.BidNearOrders),
		HSell:          r.HSell,
		HBuy:           r.HBuy,
		HMid:           r.HMid,
		FlowAlpha:      r.FlowAlpha,
		SellTrust:      r.SellTrust,
		BuyTrust:       r.BuyTrust,
		SellNearOrders: int(r.SellNearOrders),
		BuyNearOrders:  int(r.BuyNearOrders),
		DailyVolume14d: r.DailyVolume14d,
		Confidence:     r.Confidence,
		Source:         r.Source,
		Evidence:       evidence,
		NoMarket:       r.NoMarket || r.Source == pricing.SourceContractHistory,
		Seeded:         r.Seeded,
		UpdatedAt:      r.UpdatedAt.UTC(),
	}
}

// blueprintStore holds stored market_blueprint_prices and
// blueprint_formula_inputs in RAM (nil in LOW_RAM_MODE).
type blueprintStore struct {
	mu      sync.RWMutex
	byKey   map[pricing.BlueprintKey]pricing.BlueprintPriceRow
	byType  map[int32][]pricing.BlueprintPriceRow
	formula map[int32]pricing.BlueprintFormulaInput
	loaded  atomic.Bool
}

func newBlueprintStore() *blueprintStore {
	return &blueprintStore{
		byKey:   make(map[pricing.BlueprintKey]pricing.BlueprintPriceRow),
		byType:  make(map[int32][]pricing.BlueprintPriceRow),
		formula: make(map[int32]pricing.BlueprintFormulaInput),
	}
}

func (s *blueprintStore) replaceAll(rows []pricing.BlueprintPriceRow, formulas []pricing.BlueprintFormulaInput) {
	if s == nil {
		return
	}
	byKey := make(map[pricing.BlueprintKey]pricing.BlueprintPriceRow, len(rows))
	byType := make(map[int32][]pricing.BlueprintPriceRow, len(rows)/2+1)
	for _, r := range rows {
		byKey[r.Key] = r
		byType[r.Key.TypeID] = append(byType[r.Key.TypeID], r)
	}
	fMap := make(map[int32]pricing.BlueprintFormulaInput, len(formulas))
	for _, f := range formulas {
		fMap[f.TypeID] = f
	}
	s.mu.Lock()
	s.byKey = byKey
	s.byType = byType
	s.formula = fMap
	s.mu.Unlock()
	s.loaded.Store(true)
}

func dbBlueprintPriceToPricing(r db.MarketBlueprintPrice) pricing.BlueprintPriceRow {
	return pricing.BlueprintPriceRow{
		Key: pricing.BlueprintKey{
			TypeID: int32(r.TypeID),
			IsCopy: r.IsCopy,
			Runs:   r.Runs,
			ME:     r.Me,
			TE:     r.Te,
		},
		Price:      r.Price,
		Samples:    int(r.Samples),
		Evidence:   r.Evidence,
		ComputedAt: r.ComputedAt.UTC(),
	}
}

func dbBlueprintFormulaToPricing(r db.BlueprintFormulaInput) pricing.BlueprintFormulaInput {
	return pricing.BlueprintFormulaInput{
		TypeID:           int32(r.TypeID),
		BPClass:          r.BpClass,
		BPOPrice:         r.BpoPrice,
		MaxRuns:          r.MaxRuns,
		CopyTimeSec:      r.CopyTimeSec,
		ResMETimeSec:     r.ResMeTimeSec,
		ResTETimeSec:     r.ResTeTimeSec,
		EIV:              r.Eiv,
		ProductNetMargin: r.ProductNetMargin,
		ProductLiquid:    r.ProductLiquid,
		InvExpectedCost:  r.InvExpectedCost,
		InvBaseRuns:      r.InvBaseRuns,
		UpdatedAt:        r.UpdatedAt.UTC(),
	}
}

// GetBlueprintPrices resolves canonical prices for a bounded batch of
// blueprint copy or researched-original keys with full RAM / LOW_RAM_MODE=1
// parity. Resolution order per key:
//  1. Exact (type, is_copy, runs, me, te) in market_blueprint_prices
//  2. Pooled copy (type, true, runs, -1, -1) in market_blueprint_prices
//  3. Same-type copy runs scaling (pricing.EstimateCopyRuns)
//  4. Precomputed formula fallback (pricing.EstimateBlueprintFormula)
//  5. Honest gap (unpriced; researched originals never fall back to unresearched)
func (app *Application) GetBlueprintPrices(ctx context.Context, keys []pricing.BlueprintKey) (map[pricing.BlueprintKey]pricing.ItemPrice, error) {
	uniqKeys := make([]pricing.BlueprintKey, 0, len(keys))
	seenKey := make(map[pricing.BlueprintKey]bool, len(keys))
	typeIDs := make([]int64, 0, len(keys))
	seenType := make(map[int32]bool, len(keys))
	for _, k := range keys {
		if k.TypeID <= 0 || seenKey[k] {
			continue
		}
		seenKey[k] = true
		uniqKeys = append(uniqKeys, k)
		if !seenType[k.TypeID] {
			seenType[k.TypeID] = true
			typeIDs = append(typeIDs, int64(k.TypeID))
		}
	}
	out := make(map[pricing.BlueprintKey]pricing.ItemPrice, len(uniqKeys))
	if len(uniqKeys) == 0 {
		return out, nil
	}

	// Fast O(1) RAM path when blueprintStore is loaded.
	if !app.cfg.lowRAMMode && app.blueprintStore != nil && app.blueprintStore.loaded.Load() {
		app.blueprintStore.mu.RLock()
		for _, k := range uniqKeys {
			f, hasF := app.blueprintStore.formula[k.TypeID]
			if ip, ok := resolveBlueprintKey(k, app.blueprintStore.byKey, app.blueprintStore.byType[k.TypeID], f, hasF); ok {
				out[k] = ip
			}
		}
		app.blueprintStore.mu.RUnlock()
		return out, nil
	}

	// Bounded Postgres path (LOW_RAM_MODE=1 or before boot load): two PK/ANY queries.
	bpRows, err := app.queries.ListMarketBlueprintPricesForTypes(ctx, typeIDs)
	if err != nil {
		return nil, fmt.Errorf("blueprint prices: %w", err)
	}
	fRows, err := app.queries.ListBlueprintFormulaInputsForTypes(ctx, typeIDs)
	if err != nil {
		return nil, fmt.Errorf("blueprint formula inputs: %w", err)
	}
	byKey := make(map[pricing.BlueprintKey]pricing.BlueprintPriceRow, len(bpRows))
	byType := make(map[int32][]pricing.BlueprintPriceRow, len(typeIDs))
	for _, r := range bpRows {
		pr := dbBlueprintPriceToPricing(r)
		byKey[pr.Key] = pr
		byType[pr.Key.TypeID] = append(byType[pr.Key.TypeID], pr)
	}
	fMap := make(map[int32]pricing.BlueprintFormulaInput, len(fRows))
	for _, r := range fRows {
		f := dbBlueprintFormulaToPricing(r)
		fMap[f.TypeID] = f
	}
	for _, k := range uniqKeys {
		f, hasF := fMap[k.TypeID]
		if ip, ok := resolveBlueprintKey(k, byKey, byType[k.TypeID], f, hasF); ok {
			out[k] = ip
		}
	}
	return out, nil
}

func resolveBlueprintKey(
	k pricing.BlueprintKey,
	byKey map[pricing.BlueprintKey]pricing.BlueprintPriceRow,
	typeRows []pricing.BlueprintPriceRow,
	formula pricing.BlueprintFormulaInput,
	hasFormula bool,
) (pricing.ItemPrice, bool) {
	if k.IsCopy && k.Runs <= 0 {
		return pricing.ItemPrice{}, false
	}
	if !k.IsCopy && k.ME <= 0 && k.TE <= 0 {
		return pricing.ItemPrice{}, false
	}
	// 1. Exact variant match in market_blueprint_prices.
	if row, ok := byKey[k]; ok && row.Price > 0 {
		return pricing.BlueprintRowToItemPrice(row), true
	}
	// 2. Pooled copy match (me = -1, te = -1).
	if k.IsCopy {
		pooledKey := pricing.BlueprintKey{TypeID: k.TypeID, IsCopy: true, Runs: k.Runs, ME: -1, TE: -1}
		if row, ok := byKey[pooledKey]; ok && row.Price > 0 {
			return pricing.BlueprintRowToItemPrice(row), true
		}
		// 3. Same-type runs scaling (same ME/TE first, else pooled).
		bpClass := ""
		if hasFormula {
			bpClass = formula.BPClass
		}
		if ip, ok := pricing.EstimateCopyRuns(k, typeRows, bpClass); ok {
			return ip, true
		}
	}
	// 4. Calibrated formula fallback from precomputed inputs.
	if hasFormula {
		if ip, ok := pricing.EstimateBlueprintFormula(k, formula); ok {
			return ip, true
		}
	}
	// 5. Honest gap.
	return pricing.ItemPrice{}, false
}
