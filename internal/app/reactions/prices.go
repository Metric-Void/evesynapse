package reactions

import (
	"context"
	"sync"
	"time"

	"evesynapse/internal/app/module"
	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/pricing"
	"evesynapse/internal/reactionplan"
)

// Prices change at most every five minutes (the sweeps), so the
// pages read the engine's prices for the reaction types and CCP's
// adjusted prices once per window instead of on every view.
const priceTTL = 2 * time.Minute

type regionPrices struct {
	at     time.Time
	prices map[int64]pricing.ItemPrice
}

// The caches are per application (module.Deps), so two apps in one
// process (the tests) never share prices.
type priceKey struct {
	deps   module.Deps
	region int64
}

type adjustedEntry struct {
	at time.Time
	m  map[int64]float64
}

var (
	priceMu    sync.Mutex
	priceCache = map[priceKey]regionPrices{}

	adjustedMu    sync.Mutex
	adjustedCache = map[module.Deps]adjustedEntry{}
)

// reactionPrices returns the engine's prices for the reaction types in
// one region, at most priceTTL old. A failed read keeps the last good
// copy.
func reactionPrices(ctx context.Context, deps module.Deps, regionID int64, ids []int64) (map[int64]pricing.ItemPrice, error) {
	key := priceKey{deps, regionID}
	priceMu.Lock()
	c, ok := priceCache[key]
	priceMu.Unlock()
	if ok && time.Since(c.at) < priceTTL {
		return c.prices, nil
	}
	prices, err := deps.GetItemPrices(ctx, regionID, ids)
	if err != nil {
		if ok {
			return c.prices, nil
		}
		return nil, err
	}
	priceMu.Lock()
	priceCache[key] = regionPrices{at: time.Now(), prices: prices}
	priceMu.Unlock()
	return prices, nil
}

// reactionAdjusted is CCP's adjusted price for each reaction type (the
// job fee basis only), at most priceTTL old. A published 0 stays: the
// game charges nothing for that input.
func reactionAdjusted(ctx context.Context, deps module.Deps, g *graph) map[int64]float64 {
	adjustedMu.Lock()
	defer adjustedMu.Unlock()
	if e, ok := adjustedCache[deps]; ok && time.Since(e.at) < priceTTL {
		return e.m
	}
	all := deps.ValuationPrices(ctx)
	out := make(map[int64]float64, len(g.names))
	for id := range g.names {
		if mp, ok := all[id]; ok && mp.AdjustedPrice >= 0 {
			out[id] = mp.AdjustedPrice
		}
	}
	adjustedCache[deps] = adjustedEntry{at: time.Now(), m: out}
	return out
}

// Screener rows depend only on facility, market region, price basis,
// skill level, hauling rate and fee rates, so cache the computed base
// rows for one minute per app instance.
const screenerTTL = time.Minute

type demandEntry struct {
	at   time.Time
	rows map[int64]db.ListReactionDemandRow
}

var (
	demandMu    sync.Mutex
	demandCache = map[priceKey]demandEntry{}
)

// reactionDemand caches 7d/30d market demand rows for every reaction
// product in one region for priceTTL so both the screener and planner
// avoid repeated DB lookups on every render.
func reactionDemand(ctx context.Context, deps module.Deps, regionID int64, g *graph) map[int64]db.ListReactionDemandRow {
	key := priceKey{deps, regionID}
	demandMu.Lock()
	if e, ok := demandCache[key]; ok && time.Since(e.at) < priceTTL {
		demandMu.Unlock()
		return e.rows
	}
	demandMu.Unlock()

	products := make([]int64, 0, len(g.formulas))
	for _, f := range g.formulas {
		products = append(products, f.ProductTypeID)
	}
	out := make(map[int64]db.ListReactionDemandRow, len(products))
	if rows, err := deps.DB().ListReactionDemand(ctx, db.ListReactionDemandParams{RegionID: regionID, TypeIds: products}); err == nil {
		for _, r := range rows {
			out[r.TypeID] = r
		}
	}
	demandMu.Lock()
	demandCache[key] = demandEntry{at: time.Now(), rows: out}
	demandMu.Unlock()
	return out
}

type screenCacheKey struct {
	deps     module.Deps
	regionID int64
	hull     int64
	band     reactionplan.Band
	meRig    reactionplan.RigTier
	teRig    reactionplan.RigTier
	sci      float64
	tax      float64
	inBasis  string
	outBasis string
	level    int
	haul     float64
	broker   float64
	salesTax float64
}

type screenCacheEntry struct {
	at   time.Time
	rows []screenRow
}

var (
	screenMu    sync.Mutex
	screenCache = map[screenCacheKey]screenCacheEntry{}
)

func cachedScreenRows(key screenCacheKey, build func() []screenRow) []screenRow {
	screenMu.Lock()
	if e, ok := screenCache[key]; ok && time.Since(e.at) < screenerTTL {
		screenMu.Unlock()
		out := make([]screenRow, len(e.rows))
		copy(out, e.rows)
		return out
	}
	screenMu.Unlock()

	rows := build()
	cp := make([]screenRow, len(rows))
	copy(cp, rows)

	screenMu.Lock()
	if len(screenCache) > 64 {
		cutoff := time.Now().Add(-screenerTTL)
		for k, v := range screenCache {
			if v.at.Before(cutoff) {
				delete(screenCache, k)
			}
		}
	}
	screenCache[key] = screenCacheEntry{at: time.Now(), rows: cp}
	screenMu.Unlock()
	return rows
}
