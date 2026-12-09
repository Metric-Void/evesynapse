package app

// Daily immutable ItemPrice snapshots and cold-start history backfill for
// market_item_price_daily and market_history_anchors (schema 205).
//
// Daily rollup runs once per UTC day at or after 00:05 UTC with
// ON CONFLICT (region_id, type_id, price_date) DO NOTHING so historical
// Killmail valuations remain immutable forever.
//
// Cold-start backfill runs once in the background history lane (never inside
// a schema migration transaction), using in-memory histMem when LOW_RAM_MODE=0
// or bounded 200-type SQL chunks when LOW_RAM_MODE=1.

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	db "evesynapse/internal/db/sqlc"
	"evesynapse/internal/logging"
	"evesynapse/internal/pricing"
)

const (
	itemPriceDailyBackfillKind = "item_price_daily_backfill_v1"
	pricingAnchorsSeedKind     = "pricing_anchors_seed_v1"
	itemPriceDailyKeyPrefix    = "item_price_daily_"
	lowRAMBackfillTypeChunk    = 200
	// outsideFallbackSeedKind records the one copy of the stored outside
	// fallback rows into market_item_prices after schema 205; later
	// downloads write theirs as they land.
	outsideFallbackSeedKind = "outside_fallback_seed_v1"
	// assetValuesRebuildKind records the one re-fold of every
	// character's stored asset values after schema 208, so existing
	// characters gain item-aware abyssal values in asset_location_values
	// (est_value and value_buy) and stored rows in asset_item_values
	// without waiting for a new asset snapshot.
	assetValuesRebuildKind = "asset_values_rebuild_v2"
	// valueDailyBackfillKind records the one fill of the estimated
	// value's daily close (market_region_stats_daily mark, schema 215)
	// on the daily rows stored before it; each region's value moves
	// rewrite (valueMovesSeedKind) waits for it.
	valueDailyBackfillKind = "value_daily_backfill_v1"
)

// dailySnapshotTimeout is the daily price snapshot's statement ceiling.
const dailySnapshotTimeout = "5min"

// snapshotItemPricesDaily writes one UTC date's immutable snapshot from
// market_item_prices into market_item_price_daily (ON CONFLICT DO NOTHING).
// Scoped to the five hubs, Global PLEX (19000001), and aggregates when RAM
// mode is on.
func (app *Application) snapshotItemPricesDaily(ctx context.Context, priceDate time.Time) (int64, error) {
	day := time.Date(priceDate.UTC().Year(), priceDate.UTC().Month(), priceDate.UTC().Day(), 0, 0, 0, 0, time.UTC)
	// About 116k rows into a table of millions: near 20 s on a quiet
	// minute, and it runs at 00:05 while the day's rollover writes
	// are still landing, so the server-wide 30 s statement timeout
	// cancelled the first attempt most nights. It gets its own
	// ceiling, in its own transaction.
	tx, err := app.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // nothing to keep on failure
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '"+dailySnapshotTimeout+"'"); err != nil {
		return 0, err
	}
	n, err := app.queries.WithTx(tx).SnapshotMarketItemPricesDaily(ctx, db.SnapshotMarketItemPricesDailyParams{
		PriceDate: day,
		RegionIds: app.pricingIndexRegionIDs(),
	})
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// maybeSnapshotItemPricesDaily triggers today's immutable daily snapshot once
// per UTC day at or after 00:05 UTC.
func (app *Application) maybeSnapshotItemPricesDaily(ctx context.Context, now time.Time) {
	utc := now.UTC()
	if utc.Hour() == 0 && utc.Minute() < 5 {
		return
	}
	dayNum := histToday(utc)
	if app.dailySnapshotOn.Load() == dayNum {
		return
	}
	dayStr := utc.Format(time.DateOnly)
	key := itemPriceDailyKeyPrefix + dayStr
	if _, err := app.queries.GetMarketFetchState(ctx, key); err == nil {
		app.dailySnapshotOn.Store(dayNum)
		return
	}
	n, err := app.snapshotItemPricesDaily(ctx, utc)
	if err != nil {
		logging.Errorf("pricing: daily snapshot %s: %v", dayStr, err)
		return
	}
	app.recordMarketFetch(ctx, key, fetchStateOK, "")
	app.dailySnapshotOn.Store(dayNum)
	if n > 0 {
		logging.Infof("pricing: daily immutable snapshot %s wrote %d rows", dayStr, n)
	}
}

// maybeSeedAnchorsAndBackfillDaily runs the one-time background seed of
// market_history_anchors and cold-start backfill of market_item_price_daily
// from warmed market_history. Idempotent via ON CONFLICT DO NOTHING and
// market_fetch_state gates. Works in both normal mode (in-memory histMem)
// and LOW_RAM_MODE=1 (bounded SQL chunks).
func (app *Application) maybeSeedAnchorsAndBackfillDaily(ctx context.Context, now time.Time) {
	needAnchors := false
	if _, err := app.queries.GetMarketFetchState(ctx, pricingAnchorsSeedKind); errors.Is(err, pgx.ErrNoRows) {
		needAnchors = true
	}
	needDaily := false
	if _, err := app.queries.GetMarketFetchState(ctx, itemPriceDailyBackfillKind); errors.Is(err, pgx.ErrNoRows) {
		needDaily = true
	}
	if !needAnchors && !needDaily {
		return
	}

	regions := app.pricingIndexRegionIDs()
	if app.historyMemOn() {
		if err := app.seedAndBackfillFromMem(ctx, regions, needAnchors, needDaily, now); err != nil {
			if ctx.Err() == nil {
				logging.Errorf("pricing: memory seed/backfill: %v", err)
			}
			return
		}
	} else {
		if err := app.seedAndBackfillFromSQL(ctx, regions, needAnchors, needDaily, now); err != nil {
			if ctx.Err() == nil {
				logging.Errorf("pricing: sql seed/backfill: %v", err)
			}
			return
		}
	}

	if needAnchors {
		app.recordMarketFetch(ctx, pricingAnchorsSeedKind, fetchStateOK, "")
		app.noteRegionSeeded(pricingAnchorsSeedKind)
		if app.anchorStore != nil {
			app.anchorStore.loaded.Store(true)
		}
	}
	if needDaily {
		app.recordMarketFetch(ctx, itemPriceDailyBackfillKind, fetchStateOK, "")
	}
}

// maybeSeedOutsideFallbackPrices copies the stored outside fallback rows
// still inside their expiry into market_item_prices once, so a type the
// next download does not touch still has its labeled fallback row.
func (app *Application) maybeSeedOutsideFallbackPrices(ctx context.Context, now time.Time) {
	if _, err := app.queries.GetMarketFetchState(ctx, outsideFallbackSeedKind); !errors.Is(err, pgx.ErrNoRows) {
		return
	}
	rows, err := app.queries.ListStatPackFallbackStats(ctx)
	if err != nil {
		logging.Errorf("pricing: outside fallback seed: %v", err)
		return
	}
	byRegion := make(map[int64][]pricing.ItemPrice)
	for _, r := range rows {
		if !statPackRegion(r.RegionID) || (r.FivepctSell <= 0 && r.MedianBuy <= 0) || now.Sub(r.SourceAsof) >= pricing.OutsideFallbackHardExpiry {
			continue
		}
		byRegion[r.RegionID] = append(byRegion[r.RegionID],
			pricing.FromOutsideFallback(int32(r.RegionID), int32(r.TypeID), r.FivepctSell, r.MedianBuy, r.SourceAsof))
	}
	n := 0
	for regID, items := range byRegion {
		if err := app.materializeFallbackItemPrices(ctx, regID, items, now); err != nil {
			logging.Errorf("pricing: outside fallback seed region %d: %v", regID, err)
			return
		}
		n += len(items)
	}
	app.recordMarketFetch(ctx, outsideFallbackSeedKind, fetchStateOK, "")
	if n > 0 {
		logging.Infof("pricing: outside fallback seed wrote %d rows", n)
	}
}

// valueDailyBackfilled reports whether the one value daily backfill has
// run; a done answer is kept in memory.
func (app *Application) valueDailyBackfilled(ctx context.Context) bool {
	app.regionSeededMu.Lock()
	done := app.regionSeeded[valueDailyBackfillKind]
	app.regionSeededMu.Unlock()
	if done {
		return true
	}
	if _, err := app.queries.GetMarketFetchState(ctx, valueDailyBackfillKind); err != nil {
		return false
	}
	app.noteRegionSeeded(valueDailyBackfillKind)
	return true
}

// maybeBackfillDailyValues fills the estimated value's daily close
// (schema 215) on the daily stat rows stored before the sweep began
// writing it, once, region by region under each region's sweep lock: a
// region with daily value snapshots (the hubs and the global market)
// takes each day's snapshot Mark; every row still without one takes the
// value its market history gives that day, from the same rolling series
// the hubs' cold-start snapshots came from. History is read in bounded
// type chunks from the table, so it runs the same in LOW_RAM_MODE.
func (app *Application) maybeBackfillDailyValues(ctx context.Context, now time.Time) {
	if app.valueDailyBackfilled(ctx) {
		return
	}
	regions, err := app.queries.ListStatsDailyRegions(ctx)
	if err != nil {
		logging.Errorf("pricing: value daily backfill regions: %v", err)
		return
	}
	// 75 days of history cover the value moves' 30-35 day window, the
	// rolling series' warm-up and the 30-day line.
	since := histDateString(histToday(now.AddDate(0, 0, -75)))
	var filled int64
	for _, regionID := range regions {
		if ctx.Err() != nil {
			return
		}
		n, err := app.backfillRegionDailyValues(ctx, regionID, since)
		if err != nil {
			if ctx.Err() == nil {
				logging.Errorf("pricing: value daily backfill %s: %v", marketRegionLabel(regionID), err)
			}
			return
		}
		filled += n
	}
	app.recordMarketFetch(ctx, valueDailyBackfillKind, fetchStateOK, "")
	app.noteRegionSeeded(valueDailyBackfillKind)
	logging.Infof("pricing: value daily backfill filled %d daily rows in %d regions", filled, len(regions))
}

// backfillRegionDailyValues is maybeBackfillDailyValues for one region.
func (app *Application) backfillRegionDailyValues(ctx context.Context, regionID int64, since string) (int64, error) {
	lock := app.regionStatLock(regionID)
	lock.Lock()
	defer lock.Unlock()
	filled, err := app.queries.BackfillStatsDailyMarksFromItemDaily(ctx, regionID)
	if err != nil {
		return 0, err
	}
	var afterType int64
	for {
		if ctx.Err() != nil {
			return filled, ctx.Err()
		}
		typeIDs, err := app.queries.ListMarketHistoryTypeIDsAfter(ctx, db.ListMarketHistoryTypeIDsAfterParams{
			RegionID: regionID, AfterTypeID: afterType, BatchLimit: lowRAMBackfillTypeChunk,
		})
		if err != nil {
			return filled, err
		}
		if len(typeIDs) == 0 {
			return filled, nil
		}
		maxType := typeIDs[len(typeIDs)-1]
		rows, err := app.queries.ListMarketHistoryTypeChunk(ctx, db.ListMarketHistoryTypeChunkParams{
			RegionID: regionID, AfterTypeID: afterType, MaxTypeID: maxType, SinceDate: since,
		})
		if err != nil {
			return filled, err
		}
		byType := make(map[int64][]db.MarketHistory, len(typeIDs))
		for _, r := range rows {
			byType[r.TypeID] = append(byType[r.TypeID], r)
		}
		var ids []int64
		var days []string
		var marks []float64
		for _, tID := range typeIDs {
			for _, pt := range pricing.ComputeRollingDailySeries(int32(regionID), int32(tID), dbHistoryToPricingBars(byType[tID])) {
				if pt.Mark > 0 {
					ids = append(ids, tID)
					days = append(days, pt.PriceDate.UTC().Format(time.DateOnly))
					marks = append(marks, pt.Mark)
				}
			}
		}
		for start := 0; start < len(ids); start += sweepBatchSize {
			end := min(start+sweepBatchSize, len(ids))
			n, err := app.queries.SetStatsDailyMarksBatch(ctx, db.SetStatsDailyMarksBatchParams{
				RegionID: regionID, TypeIds: ids[start:end], Days: days[start:end], Marks: marks[start:end],
			})
			if err != nil {
				return filled, err
			}
			filled += n
		}
		afterType = maxType
	}
}

// maybeRebuildAssetValues re-folds every character's stored asset
// values once, after The Forge's full ItemPrice rewrite that follows the
// Layer 2 anchor seed, so existing rows gain value_buy and the
// Mark-based est_value. Characters without an asset snapshot return at
// once.
func (app *Application) maybeRebuildAssetValues(ctx context.Context) {
	if !app.regionSeedDue(ctx, assetValuesRebuildKind, defaultMarketRegion) {
		return
	}
	// The Forge's full rewrite after the anchor seed: its prices are in
	// and anchored.
	if app.regionSeedDue(ctx, pricingAnchorRewriteKind, defaultMarketRegion) {
		return
	}
	chars, err := app.queries.ListAllCharacters(ctx)
	if err != nil {
		logging.Errorf("pricing: asset values rebuild: %v", err)
		return
	}
	began := time.Now()
	for _, ch := range chars {
		if ctx.Err() != nil {
			return
		}
		app.foldAssetLocationValues(ctx, ch, true)
	}
	app.markRegionSeeded(ctx, assetValuesRebuildKind, defaultMarketRegion)
	logging.Infof("pricing: asset values rebuilt for %d characters in %s", len(chars), time.Since(began).Round(time.Millisecond))
}

func (app *Application) seedAndBackfillFromMem(ctx context.Context, regions []int64, needAnchors, needDaily bool, now time.Time) error {
	regSet := make(map[int64]bool, len(regions))
	for _, r := range regions {
		regSet[r] = true
	}
	byRegion := make(map[int64][]marketKey, len(regions))
	app.histMem.mu.RLock()
	for k, days := range app.histMem.series {
		if len(days) == 0 {
			continue
		}
		if needAnchors || regSet[k.RegionID] {
			byRegion[k.RegionID] = append(byRegion[k.RegionID], k)
		}
	}
	app.histMem.mu.RUnlock()

	regIDs := make([]int64, 0, len(byRegion))
	for r := range byRegion {
		regIDs = append(regIDs, r)
	}
	sort.Slice(regIDs, func(i, j int) bool { return regIDs[i] < regIDs[j] })

	for _, regionID := range regIDs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		keys := byRegion[regionID]
		var anchors []pricing.HistoryAnchor
		var dailyBuf []pricing.DailyPricePoint
		doDaily := needDaily && regSet[regionID]

		for _, k := range keys {
			days := app.histMem.get(k)
			if len(days) == 0 {
				continue
			}
			bars := histDaysToPricingBars(days)
			if needAnchors {
				if a, ok := pricing.ComputeHistoryAnchor(int32(k.RegionID), int32(k.TypeID), bars, now); ok {
					anchors = append(anchors, a)
				}
			}
			if doDaily {
				dailyBuf = append(dailyBuf, pricing.ComputeRollingDailySeries(int32(k.RegionID), int32(k.TypeID), bars)...)
				if len(dailyBuf) >= sweepBatchSize {
					if err := app.insertDailyPricePoints(ctx, regionID, dailyBuf); err != nil {
						return err
					}
					dailyBuf = dailyBuf[:0]
				}
			}
		}
		if needAnchors && len(anchors) > 0 {
			if err := upsertHistoryAnchorsTx(ctx, app.queries, regionID, anchors, now); err != nil {
				return err
			}
			if app.anchorStore != nil && app.isIndexedPricingRegion(regionID) {
				app.anchorStore.putBatch(anchors, true)
			}
		}
		if doDaily && len(dailyBuf) > 0 {
			if err := app.insertDailyPricePoints(ctx, regionID, dailyBuf); err != nil {
				return err
			}
		}
	}
	return nil
}

func (app *Application) seedAndBackfillFromSQL(ctx context.Context, regions []int64, needAnchors, needDaily bool, now time.Time) error {
	since := histDateString(historyCutoff(now))
	for _, regionID := range regions {
		var afterType int64
		for {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			typeIDs, err := app.queries.ListMarketHistoryTypeIDsAfter(ctx, db.ListMarketHistoryTypeIDsAfterParams{
				RegionID:    regionID,
				AfterTypeID: afterType,
				BatchLimit:  lowRAMBackfillTypeChunk,
			})
			if err != nil {
				return err
			}
			if len(typeIDs) == 0 {
				break
			}
			maxType := typeIDs[len(typeIDs)-1]
			rows, err := app.queries.ListMarketHistoryTypeChunk(ctx, db.ListMarketHistoryTypeChunkParams{
				RegionID:    regionID,
				AfterTypeID: afterType,
				MaxTypeID:   maxType,
				SinceDate:   since,
			})
			if err != nil {
				return err
			}
			byType := make(map[int64][]db.MarketHistory, len(typeIDs))
			for _, r := range rows {
				byType[r.TypeID] = append(byType[r.TypeID], r)
			}
			var anchors []pricing.HistoryAnchor
			var dailyBuf []pricing.DailyPricePoint
			for _, tID := range typeIDs {
				bars := dbHistoryToPricingBars(byType[tID])
				if len(bars) == 0 {
					continue
				}
				if needAnchors {
					if a, ok := pricing.ComputeHistoryAnchor(int32(regionID), int32(tID), bars, now); ok {
						anchors = append(anchors, a)
					}
				}
				if needDaily {
					dailyBuf = append(dailyBuf, pricing.ComputeRollingDailySeries(int32(regionID), int32(tID), bars)...)
				}
			}
			if needAnchors && len(anchors) > 0 {
				if err := upsertHistoryAnchorsTx(ctx, app.queries, regionID, anchors, now); err != nil {
					return err
				}
				if app.anchorStore != nil && app.isIndexedPricingRegion(regionID) {
					app.anchorStore.putBatch(anchors, true)
				}
			}
			if needDaily && len(dailyBuf) > 0 {
				if err := app.insertDailyPricePoints(ctx, regionID, dailyBuf); err != nil {
					return err
				}
			}
			afterType = maxType
		}
	}
	return nil
}

func (app *Application) insertDailyPricePoints(ctx context.Context, regionID int64, pts []pricing.DailyPricePoint) error {
	for start := 0; start < len(pts); start += sweepBatchSize {
		chunk := pts[start:min(start+sweepBatchSize, len(pts))]
		n := len(chunk)
		p := db.InsertMarketItemPriceDailyBatchParams{
			PriceDates:   make([]time.Time, n),
			RegionID:     regionID,
			TypeIds:      make([]int64, n),
			Buys:         make([]float64, n),
			Sells:        make([]float64, n),
			Marks:        make([]float64, n),
			HMids:        make([]float64, n),
			FlowAlphas:   make([]float64, n),
			DailyVolumes: make([]float64, n),
			Confidences:  make([]string, n),
			Sources:      make([]string, n),
		}
		for i, pt := range chunk {
			p.PriceDates[i] = pt.PriceDate
			p.TypeIds[i] = int64(pt.TypeID)
			p.Buys[i] = pt.Buy
			p.Sells[i] = pt.Sell
			p.Marks[i] = pt.Mark
			p.HMids[i] = pt.HMid
			p.FlowAlphas[i] = pt.FlowAlpha
			p.DailyVolumes[i] = pt.DailyVolume
			p.Confidences[i] = pt.Confidence
			p.Sources[i] = pt.Source
		}
		if err := app.queries.InsertMarketItemPriceDailyBatch(ctx, p); err != nil {
			return err
		}
	}
	return nil
}
